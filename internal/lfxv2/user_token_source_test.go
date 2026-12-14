// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package lfxv2 provides client utilities for interacting with LFX v2 APIs, including OAuth2 token exchange.
package lfxv2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwt"
)

const insightsTestAudience = "https://insights.example/api"

type stubTokenEndpoint struct {
	server    *httptest.Server
	calls     atomic.Int32
	expiresIn int
	status    atomic.Int32
	lastForm  atomic.Value
}

func newStubTokenEndpoint(t *testing.T, expiresIn int) *stubTokenEndpoint {
	t.Helper()
	return newGatedStubTokenEndpoint(t, expiresIn, nil)
}

// newGatedStubTokenEndpoint holds every exchange until gate is closed, so a
// test can pile up concurrent callers before any exchange completes.
func newGatedStubTokenEndpoint(t *testing.T, expiresIn int, gate <-chan struct{}) *stubTokenEndpoint {
	t.Helper()
	stub := &stubTokenEndpoint{expiresIn: expiresIn}
	stub.status.Store(http.StatusOK)
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := stub.calls.Add(1)
		if gate != nil {
			<-gate
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("token endpoint could not parse the form: %v", err)
		}
		stub.lastForm.Store(r.PostForm)
		if status := int(stub.status.Load()); status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"access_denied"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TokenExchangeResponse{
			AccessToken: "insights-token-" + strconv.Itoa(int(n)),
			TokenType:   "Bearer",
			ExpiresIn:   stub.expiresIn,
		})
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

func (s *stubTokenEndpoint) form() url.Values {
	form, _ := s.lastForm.Load().(url.Values)
	return form
}

func newTestUserTokenSource(t *testing.T, stub *stubTokenEndpoint) *UserTokenSource {
	t.Helper()
	exchanger, err := NewTokenExchangeClient(TokenExchangeConfig{
		TokenEndpoint:    stub.server.URL,
		ClientID:         "mcp-client",
		ClientSecret:     "mcp-secret",
		SubjectTokenType: "https://mcp.example/mcp",
		Audience:         insightsTestAudience,
		HTTPClient:       stub.server.Client(),
	})
	if err != nil {
		t.Fatalf("NewTokenExchangeClient: %v", err)
	}
	src, err := NewUserTokenSource(exchanger)
	if err != nil {
		t.Fatalf("NewUserTokenSource: %v", err)
	}
	return src
}

func signedTestJWT(t *testing.T, subject string) string {
	t.Helper()
	tok, err := jwt.NewBuilder().Subject(subject).Build()
	if err != nil {
		t.Fatalf("build JWT: %v", err)
	}
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.HS256, []byte("test-signing-key")))
	if err != nil {
		t.Fatalf("sign JWT: %v", err)
	}
	return string(signed)
}

func TestUserTokenSource_ExchangesUserTokenForItsAudience(t *testing.T) {
	stub := newStubTokenEndpoint(t, 3600)
	src := newTestUserTokenSource(t, stub)
	userToken := signedTestJWT(t, "auth0|jdoe")

	got, err := src.GetToken(WithMCPToken(context.Background(), userToken))
	if err != nil {
		t.Fatalf("GetToken: %v", err)
	}
	if got != "insights-token-1" {
		t.Errorf("GetToken must return the exchanged token, got %q", got)
	}

	form := stub.form()
	want := map[string]string{
		"grant_type":    "urn:ietf:params:oauth:grant-type:token-exchange",
		"subject_token": userToken,
		"audience":      insightsTestAudience,
	}
	for key, value := range want {
		if got := form[key]; len(got) != 1 || got[0] != value {
			t.Errorf("token request %s = %v, want %q", key, got, value)
		}
	}
}

func TestUserTokenSource_CachesPerMCPToken(t *testing.T) {
	stub := newStubTokenEndpoint(t, 3600)
	src := newTestUserTokenSource(t, stub)
	alice := WithMCPToken(context.Background(), signedTestJWT(t, "auth0|alice"))
	bob := WithMCPToken(context.Background(), signedTestJWT(t, "auth0|bob"))

	first, err := src.GetToken(alice)
	if err != nil {
		t.Fatalf("GetToken alice: %v", err)
	}
	again, err := src.GetToken(alice)
	if err != nil {
		t.Fatalf("GetToken alice again: %v", err)
	}
	if again != first || stub.calls.Load() != 1 {
		t.Errorf("a second call with the same MCP token must reuse the cached token: got %q then %q after %d exchanges", first, again, stub.calls.Load())
	}

	other, err := src.GetToken(bob)
	if err != nil {
		t.Fatalf("GetToken bob: %v", err)
	}
	if other == first || stub.calls.Load() != 2 {
		t.Errorf("a different MCP token must get its own exchange, never another caller's token: got %q for both after %d exchanges", other, stub.calls.Load())
	}
}

func waitForExchanges(t *testing.T, stub *stubTokenEndpoint, n int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for stub.calls.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d exchanges, saw %d", n, stub.calls.Load())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestUserTokenSource_ConcurrentCallersShareOneExchange(t *testing.T) {
	gate := make(chan struct{})
	stub := newGatedStubTokenEndpoint(t, 3600, gate)
	src := newTestUserTokenSource(t, stub)
	ctx := WithMCPToken(context.Background(), signedTestJWT(t, "auth0|jdoe"))

	const callers = 10
	tokens := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := src.GetToken(ctx)
			if err != nil {
				errs <- err
				return
			}
			tokens <- token
		}()
	}

	waitForExchanges(t, stub, 1)
	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(tokens)
	close(errs)

	for err := range errs {
		t.Errorf("GetToken: %v", err)
	}
	for token := range tokens {
		if token != "insights-token-1" {
			t.Errorf("token = %q, want every caller to get the one shared exchange's token", token)
		}
	}
	if n := stub.calls.Load(); n != 1 {
		t.Errorf("%d exchanges for one MCP token, want 1", n)
	}
}

// A caller can miss the cache, then start a flight only after an earlier
// flight for the same MCP token has finished and cached its token. The flight
// must reuse that token instead of exchanging again.
func TestUserTokenSource_FlightReusesATokenCachedAfterTheCacheMiss(t *testing.T) {
	stub := newStubTokenEndpoint(t, 3600)
	src := newTestUserTokenSource(t, stub)
	mcpToken := signedTestJWT(t, "auth0|jdoe")

	first, err := src.GetToken(WithMCPToken(context.Background(), mcpToken))
	if err != nil {
		t.Fatalf("GetToken: %v", err)
	}

	again, err := src.cachedOrExchange(context.Background(), mcpToken)
	if err != nil {
		t.Fatalf("cachedOrExchange: %v", err)
	}
	if again != first {
		t.Errorf("token = %q, want the cached %q", again, first)
	}
	if n := stub.calls.Load(); n != 1 {
		t.Errorf("%d exchanges, want 1", n)
	}
}

func TestUserTokenSource_CancelledCallerDoesNotFailASharedExchange(t *testing.T) {
	gate := make(chan struct{})
	stub := newGatedStubTokenEndpoint(t, 3600, gate)
	src := newTestUserTokenSource(t, stub)
	mcpToken := signedTestJWT(t, "auth0|jdoe")

	first, cancelFirst := context.WithCancel(WithMCPToken(context.Background(), mcpToken))
	firstErr := make(chan error, 1)
	go func() {
		_, err := src.GetToken(first)
		firstErr <- err
	}()
	waitForExchanges(t, stub, 1)

	secondToken := make(chan string, 1)
	secondErr := make(chan error, 1)
	go func() {
		token, err := src.GetToken(WithMCPToken(context.Background(), mcpToken))
		secondToken <- token
		secondErr <- err
	}()
	time.Sleep(20 * time.Millisecond)

	cancelFirst()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled caller error = %v, want context.Canceled", err)
	}

	close(gate)
	if err := <-secondErr; err != nil {
		t.Fatalf("the other caller must still get the shared exchange's token: %v", err)
	}
	if token := <-secondToken; token != "insights-token-1" {
		t.Errorf("token = %q, want insights-token-1", token)
	}
	if n := stub.calls.Load(); n != 1 {
		t.Errorf("%d exchanges, want 1", n)
	}
}

func TestUserTokenSource_DoesNotCacheTokensInsideTheExpiryBuffer(t *testing.T) {
	stub := newStubTokenEndpoint(t, 60)
	src := newTestUserTokenSource(t, stub)
	ctx := WithMCPToken(context.Background(), signedTestJWT(t, "auth0|jdoe"))

	for range 2 {
		if _, err := src.GetToken(ctx); err != nil {
			t.Fatalf("GetToken: %v", err)
		}
	}
	if stub.calls.Load() != 2 {
		t.Errorf("a token that expires within the refresh buffer must not be cached, got %d exchanges for 2 calls", stub.calls.Load())
	}
}

func TestUserTokenSource_RefusesCallersWithoutAUserToken(t *testing.T) {
	cases := map[string]context.Context{
		"stdio (no MCP token)": context.Background(),
		"static API key":       WithMCPToken(context.Background(), apiKeyMCPToken),
		"M2M token":            WithMCPToken(context.Background(), signedTestJWT(t, "svc-client@clients")),
	}
	for name, ctx := range cases {
		t.Run(name, func(t *testing.T) {
			stub := newStubTokenEndpoint(t, 3600)
			src := newTestUserTokenSource(t, stub)

			_, err := src.GetToken(ctx)
			if !errors.Is(err, ErrNoUserToken) {
				t.Errorf("GetToken error = %v, want ErrNoUserToken", err)
			}
			if stub.calls.Load() != 0 {
				t.Errorf("a caller without a user token must never reach the token endpoint, got %d calls", stub.calls.Load())
			}
		})
	}
}

func TestUserTokenSource_ExchangeFailureIsReturnedAndNotCached(t *testing.T) {
	stub := newStubTokenEndpoint(t, 3600)
	stub.status.Store(http.StatusForbidden)
	src := newTestUserTokenSource(t, stub)
	ctx := WithMCPToken(context.Background(), signedTestJWT(t, "auth0|jdoe"))

	if _, err := src.GetToken(ctx); err == nil {
		t.Fatal("a refused exchange must return an error")
	}
	stub.status.Store(http.StatusOK)
	got, err := src.GetToken(ctx)
	if err != nil {
		t.Fatalf("GetToken after recovery: %v", err)
	}
	if got != "insights-token-2" {
		t.Errorf("a failed exchange must not be cached: got %q", got)
	}
}

func TestNewUserTokenSource_RequiresAnExchanger(t *testing.T) {
	if _, err := NewUserTokenSource(nil); err == nil {
		t.Error("NewUserTokenSource(nil) must fail")
	}
}
