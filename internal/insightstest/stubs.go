// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package insightstest provides response fixtures and stub servers for
// testing the LFX Insights tools without the Insights API or Auth0.
package insightstest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TokenExchangeGrantType is the RFC 8693 grant the MCP sends to Auth0.
const TokenExchangeGrantType = "urn:ietf:params:oauth:grant-type:token-exchange"

// insightsTokenLifetime is what Auth0 grants for the Insights audience
// (ADR-0027 in linuxfoundation/insights).
const insightsTokenLifetime = 3600

// WorkerRequest is a request the Worker stub received.
type WorkerRequest struct {
	Method        string
	Path          string
	Query         url.Values
	Authorization string
}

// Worker stubs the Insights API gateway, a Cloudflare Worker in prod. It
// answers each request with a fixture: the one routed to its path, else
// ProjectOK. Like the real Worker, it answers Unauthorized to a request
// without a bearer, or with one its verifier rejects.
type Worker struct {
	// URL is the Insights API base URL, without the version path.
	URL string

	t            testing.TB
	unauthorized Fixture
	fallback     Fixture
	mu           sync.Mutex
	routes       map[string]Fixture
	all          *Fixture
	verify       func(token string) bool
	requests     []WorkerRequest
}

// NewWorker starts a Worker stub that is closed when t ends.
func NewWorker(t testing.TB) *Worker {
	t.Helper()
	// Loaded here because serve runs on the server's goroutines, where
	// t.Fatal must not be called.
	w := &Worker{
		t:            t,
		unauthorized: MustLoad(t, Unauthorized),
		fallback:     MustLoad(t, ProjectOK),
		routes:       map[string]Fixture{},
	}
	server := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(server.Close)
	w.URL = server.URL
	return w
}

// Respond answers requests for path, such as /v1-alpha/projects/kubernetes,
// with the named fixture.
func (w *Worker) Respond(path, fixture string) {
	f := MustLoad(w.t, fixture)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.routes[path] = f
}

// RespondJSON answers requests for path with 200 and body, for responses no
// fixture covers, such as the OpenAPI spec.
func (w *Worker) RespondJSON(path string, body []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.routes[path] = Fixture{
		Name:       path,
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       slices.Clone(body),
	}
}

// RespondAll answers every authorized request with the named fixture,
// whatever its path.
func (w *Worker) RespondAll(fixture string) {
	f := MustLoad(w.t, fixture)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.all = &f
}

// VerifyWith makes the Worker accept only bearer tokens verify accepts, such
// as TokenEndpoint.Issued.
func (w *Worker) VerifyWith(verify func(token string) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.verify = verify
}

// Requests returns every request received so far, rejected ones included.
func (w *Worker) Requests() []WorkerRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.requests)
}

// Calls returns how many requests the Worker received.
func (w *Worker) Calls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.requests)
}

func (w *Worker) serve(rw http.ResponseWriter, r *http.Request) {
	authorization := r.Header.Get("Authorization")

	w.mu.Lock()
	w.requests = append(w.requests, WorkerRequest{
		Method:        r.Method,
		Path:          r.URL.Path,
		Query:         r.URL.Query(),
		Authorization: authorization,
	})
	verify := w.verify
	f, routed := w.routes[r.URL.Path]
	if w.all != nil {
		f, routed = *w.all, true
	}
	w.mu.Unlock()

	token, isBearer := strings.CutPrefix(authorization, "Bearer ")
	if !isBearer || token == "" || (verify != nil && !verify(token)) {
		f, routed = w.unauthorized, true
	}
	if !routed {
		f = w.fallback
	}
	f.WriteTo(rw)
}

// TokenEndpoint stubs the Auth0 token endpoint for the RFC 8693 exchange of
// an MCP token for an Insights token. Like Auth0, it issues a new token on
// every exchange.
type TokenEndpoint struct {
	// URL is the token endpoint URL.
	URL string

	mu        sync.Mutex
	expiresIn int
	issued    map[string]string
	latest    map[string]string
	exchanges map[string]int
	requests  []url.Values
}

// NewTokenEndpoint starts a TokenEndpoint stub that is closed when t ends.
func NewTokenEndpoint(t testing.TB) *TokenEndpoint {
	t.Helper()
	e := &TokenEndpoint{
		expiresIn: insightsTokenLifetime,
		issued:    map[string]string{},
		latest:    map[string]string{},
		exchanges: map[string]int{},
	}
	server := httptest.NewServer(http.HandlerFunc(e.serve))
	t.Cleanup(server.Close)
	e.URL = server.URL
	return e
}

// SetExpiresIn sets the lifetime, in seconds, of tokens issued from now on.
func (e *TokenEndpoint) SetExpiresIn(seconds int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.expiresIn = seconds
}

// Issued reports whether token was issued by an exchange.
func (e *TokenEndpoint) Issued(token string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.issued[token]
	return ok
}

// TokenFor returns the token last issued for the MCP token subject.
func (e *TokenEndpoint) TokenFor(subject string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.latest[subject]
}

// Exchanges returns how many times the MCP token subject was exchanged.
func (e *TokenEndpoint) Exchanges(subject string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exchanges[subject]
}

// TotalExchanges returns how many exchanges succeeded, for every subject.
func (e *TokenEndpoint) TotalExchanges() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.issued)
}

// Requests returns the form of every request received so far, rejected
// ones included.
func (e *TokenEndpoint) Requests() []url.Values {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.requests)
}

func (e *TokenEndpoint) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, "invalid_request")
		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, r.PostForm)

	if r.PostForm.Get("grant_type") != TokenExchangeGrantType {
		writeOAuthError(w, "unsupported_grant_type")
		return
	}
	subject := r.PostForm.Get("subject_token")
	if subject == "" {
		writeOAuthError(w, "invalid_request")
		return
	}

	token := fmt.Sprintf("insights-token-%d", len(e.issued)+1)
	e.issued[token] = subject
	e.latest[subject] = token
	e.exchanges[subject]++

	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":      token,
		"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		"token_type":        "Bearer",
		"expires_in":        e.expiresIn,
	})
}

func writeOAuthError(w http.ResponseWriter, code string) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
