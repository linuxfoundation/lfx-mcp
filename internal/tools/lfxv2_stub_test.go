// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stubMCPToken is the raw MCP bearer token the tests present to handlers.
const stubMCPToken = "mcp-user-token"

// stubExchangedToken is the LFX API token the fake token endpoint issues in
// exchange for stubMCPToken. Handlers must reach the API with this token.
const stubExchangedToken = "exchanged-lfx-token"

// stubTokenPath is the path the fake token endpoint is served on.
const stubTokenPath = "/oauth/token"

// stubAPIRequest is one request the fake LFX API observed.
type stubAPIRequest struct {
	Method string
	Path   string
	Query  url.Values
	// RawQuery is the query string as sent, for tests that pin request bytes.
	RawQuery      string
	Authorization string
	Header        http.Header
	Body          []byte
}

// stubAPIResponse is a canned response for one API request.
type stubAPIResponse struct {
	Status int
	Body   string
	// Header carries extra response headers (an ETag, for example).
	Header map[string]string
}

// stubLFXAPI is a fake LFX API domain plus token endpoint. It records every
// API request and answers with the responses queued per path via Respond, in
// FIFO order; when a path has no queued response it replies 404 so a test
// that forgot to script a call fails loudly rather than silently succeeding.
type stubLFXAPI struct {
	t      *testing.T
	mu     sync.Mutex
	server *httptest.Server
	queues map[string][]stubAPIResponse
	// handlers answer requests keyed by "METHOD path" from the request itself
	// (see Handle); a queued response for the path takes precedence.
	handlers map[string]func(r stubAPIRequest) stubAPIResponse
	reqs     []stubAPIRequest
	Clients  *lfxv2.Clients

	// accessGrants, when non-nil, makes the fake answer POST /access-check
	// from the request body: each relation request maps to its granted flag
	// (absent means false), in the service's "<request>@user:u\ttrue" line
	// format. accessStatus, when non-zero, makes it answer that status with
	// an empty body instead. Queued responses for the path take precedence.
	accessGrants map[string]bool
	accessStatus int
	accessBodies [][]string

	// typeResponses answers every query-service request whose type
	// parameter is a key, ahead of the queue (see RespondByType).
	typeResponses map[string]func(stubAPIRequest) stubAPIResponse
}

// RespondByType answers every query-service request for resourceType with a
// 200 and body, ahead of any queued response, so a lookup of one record type
// does not take a page queued for another.
func (s *stubLFXAPI) RespondByType(resourceType, body string) {
	s.RespondByTypeFunc(resourceType, func(stubAPIRequest) stubAPIResponse {
		return stubAPIResponse{Status: http.StatusOK, Body: body}
	})
}

// RespondByTypeFunc is RespondByType with the answer built from the request.
func (s *stubLFXAPI) RespondByTypeFunc(resourceType string, fn func(stubAPIRequest) stubAPIResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.typeResponses == nil {
		s.typeResponses = map[string]func(stubAPIRequest) stubAPIResponse{}
	}
	s.typeResponses[resourceType] = fn
}

// answerMeetingRecordsOpen makes every v1_meeting and v1_past_meeting query
// read, for each id it asks for (a meeting_id tag, a
// meeting_and_occurrence_id filter), a public record that is not set to
// "Invited guests only": the materials rule then narrows nothing.
func answerMeetingRecordsOpen(s *stubLFXAPI) {
	echo := func(resourceType, param, prefix, idField string) {
		s.RespondByTypeFunc(resourceType, func(r stubAPIRequest) stubAPIResponse {
			var docs []string
			for _, term := range r.Query[param] {
				id, ok := strings.CutPrefix(term, prefix)
				if !ok {
					continue
				}
				docs = append(docs, `{"type": "`+resourceType+`", "id": "`+id+`", "data": {"`+idField+`": "`+id+`", "visibility": "public", "restricted": false}}`)
			}
			body, _ := json.Marshal(map[string]any{"resources": json.RawMessage("[" + strings.Join(docs, ",") + "]")})
			return stubAPIResponse{Status: http.StatusOK, Body: string(body)}
		})
	}
	echo(meetingResourceType, "tags", meetingIDTagPrefix, "id")
	echo(pastMeetingResourceType, "filters_or", "meeting_and_occurrence_id:", "meeting_and_occurrence_id")
}

// accessCheckPath is the V2 access-check route.
const accessCheckPath = "/access-check"

// GrantRelations makes POST /access-check grant exactly the given relation
// requests ("object:id#relation") and deny every other one asked.
func (s *stubLFXAPI) GrantRelations(granted ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessGrants = make(map[string]bool, len(granted))
	for _, g := range granted {
		s.accessGrants[g] = true
	}
}

// FailAccessCheck makes POST /access-check answer status with no body.
func (s *stubLFXAPI) FailAccessCheck(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessStatus = status
}

// AccessCheckBodies returns the relation requests of every access-check
// call seen, one slice per call.
func (s *stubLFXAPI) AccessCheckBodies() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]string, len(s.accessBodies))
	copy(out, s.accessBodies)
	return out
}

// newStubLFXAPI starts the fake API and builds a real lfxv2.Clients against
// it, with a real TokenExchangeClient pointed at the fake token endpoint, so
// the auth interceptor and the exchanged Authorization header are exercised
// for real rather than bypassed.
func newStubLFXAPI(t *testing.T) *stubLFXAPI {
	t.Helper()
	s := &stubLFXAPI{t: t, queues: map[string][]stubAPIResponse{}}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)

	tokenClient, err := lfxv2.NewTokenExchangeClient(lfxv2.TokenExchangeConfig{
		TokenEndpoint:    s.server.URL + stubTokenPath,
		ClientID:         "test-client",
		ClientSecret:     "test-secret",
		SubjectTokenType: "urn:test:mcp",
		Audience:         "urn:test:lfx",
	})
	if err != nil {
		t.Fatalf("token exchange client: %v", err)
	}
	clients, err := lfxv2.NewClients(context.Background(), lfxv2.ClientConfig{
		APIDomain:           s.server.URL,
		TokenExchangeClient: tokenClient,
	})
	if err != nil {
		t.Fatalf("lfxv2 clients: %v", err)
	}
	s.Clients = clients
	return s
}

func (s *stubLFXAPI) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == stubTokenPath {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": stubExchangedToken,
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
		return
	}

	rawBody, _ := io.ReadAll(r.Body)
	seen := stubAPIRequest{
		Method:        r.Method,
		Path:          r.URL.Path,
		Query:         r.URL.Query(),
		RawQuery:      r.URL.RawQuery,
		Authorization: r.Header.Get("Authorization"),
		Header:        r.Header.Clone(),
		Body:          rawBody,
	}

	s.mu.Lock()
	s.reqs = append(s.reqs, seen)
	queue := s.queues[r.URL.Path]
	handler := s.handlers[r.Method+" "+r.URL.Path]
	typed, isTyped := s.typeResponses[r.URL.Query().Get("type")]
	var resp stubAPIResponse
	switch {
	case isTyped && r.URL.Path == resourcesPath:
		// Run it outside the lock, as a handler is.
		s.mu.Unlock()
		resp = typed(seen)
		s.mu.Lock()
	case len(queue) > 0:
		resp = queue[0]
		s.queues[r.URL.Path] = queue[1:]
	case handler != nil:
		// Run the handler outside the lock so it may inspect the fake.
		s.mu.Unlock()
		resp = handler(seen)
		s.mu.Lock()
	case r.URL.Path == accessCheckPath && (s.accessGrants != nil || s.accessStatus != 0):
		var body struct {
			Requests []string `json:"requests"`
		}
		_ = json.Unmarshal(rawBody, &body)
		s.accessBodies = append(s.accessBodies, body.Requests)
		if s.accessStatus != 0 {
			resp = stubAPIResponse{Status: s.accessStatus, Body: ""}
			break
		}
		lines := make([]string, 0, len(body.Requests))
		for _, req := range body.Requests {
			lines = append(lines, fmt.Sprintf("%s@user:stub-user\t%t", req, s.accessGrants[req]))
		}
		encoded, _ := json.Marshal(map[string]any{"results": lines})
		resp = stubAPIResponse{Status: http.StatusOK, Body: string(encoded)}
	default:
		resp = stubAPIResponse{Status: http.StatusNotFound, Body: `{"message":"no stubbed response for ` + r.URL.Path + `"}`}
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	for k, v := range resp.Header {
		w.Header().Set(k, v)
	}
	w.WriteHeader(resp.Status)
	_, _ = w.Write([]byte(resp.Body))
}

// Respond queues a 200 response for path.
func (s *stubLFXAPI) Respond(path, body string) {
	s.RespondStatus(path, http.StatusOK, body)
}

// Handle answers every request with the given method and path from the
// request itself, so a fake can validate a body the way a real service would.
// Queued responses for the path still take precedence.
func (s *stubLFXAPI) Handle(method, path string, fn func(r stubAPIRequest) stubAPIResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handlers == nil {
		s.handlers = map[string]func(r stubAPIRequest) stubAPIResponse{}
	}
	s.handlers[method+" "+path] = fn
}

// RespondStatus queues a response with an explicit status for path.
func (s *stubLFXAPI) RespondStatus(path string, status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queues[path] = append(s.queues[path], stubAPIResponse{Status: status, Body: body})
}

// Requests returns every API request seen so far, in order (token endpoint
// calls excluded).
func (s *stubLFXAPI) Requests() []stubAPIRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]stubAPIRequest, len(s.reqs))
	copy(out, s.reqs)
	return out
}

// materialRequests returns the query-service requests that are not a read of
// a v1_meeting or v1_past_meeting record: those the materials rule makes.
func (s *stubLFXAPI) materialRequests() []stubAPIRequest {
	var out []stubAPIRequest
	for _, r := range s.RequestsTo(resourcesPath) {
		if t := r.Query.Get("type"); t != meetingResourceType && t != pastMeetingResourceType {
			out = append(out, r)
		}
	}
	return out
}

// RequestsTo returns the API requests for one path.
func (s *stubLFXAPI) RequestsTo(path string) []stubAPIRequest {
	var out []stubAPIRequest
	for _, r := range s.Requests() {
		if r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// LastRequest returns the most recent API request, failing when none was made.
func (s *stubLFXAPI) LastRequest() stubAPIRequest {
	s.t.Helper()
	reqs := s.Requests()
	if len(reqs) == 0 {
		s.t.Fatal("expected at least one API request")
	}
	return reqs[len(reqs)-1]
}

// stubCallerUsername and stubCallerEmail are the identity of the caller
// stubCallToolRequest presents: a signed-in person without full view.
const (
	stubCallerUsername = "stub-user"
	stubCallerEmail    = "Stub.User@example.test"
)

// stubCallToolRequest builds a CallToolRequest carrying stubMCPToken the way
// the HTTP auth middleware does, so lfxv2.ExtractMCPToken succeeds. The
// caller is a plain signed-in person: no staff claim, so handlers reached
// with a bare context treat it as a caller without full view.
func stubCallToolRequest() *mcp.CallToolRequest {
	return &mcp.CallToolRequest{
		Extra: &mcp.RequestExtra{
			TokenInfo: &auth.TokenInfo{
				Extra: map[string]any{
					"raw_token": stubMCPToken,
					"username":  stubCallerUsername,
					ClaimEmail:  stubCallerEmail,
				},
			},
		},
	}
}

// fullViewCtx is the context a handler runs under for a caller with full
// view: what the receiving middleware sets for staff, machine and API-key
// callers.
func fullViewCtx() context.Context {
	return WithFullView(context.Background(), true)
}

// assertExchangedAuth fails unless the request reached the API with the
// exchanged LFX token, not the raw MCP token.
func assertExchangedAuth(t *testing.T, r stubAPIRequest) {
	t.Helper()
	if r.Authorization != "Bearer "+stubExchangedToken {
		t.Errorf("expected Authorization %q, got %q", "Bearer "+stubExchangedToken, r.Authorization)
	}
	if strings.Contains(r.Authorization, stubMCPToken) {
		t.Errorf("raw MCP token leaked to the API: %q", r.Authorization)
	}
}

// resultJSON parses the last text content block of a tool result as JSON.
func resultJSON(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("expected a result with content")
	}
	text, ok := res.Content[len(res.Content)-1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[len(res.Content)-1])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text.Text), &out); err != nil {
		t.Fatalf("result is not JSON: %v\n%s", err, text.Text)
	}
	return out
}

// allResultText concatenates every text content block of a tool result.
func allResultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil {
		t.Fatal("expected a result")
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
			sb.WriteString("\n")
		}
	}
	return sb.String()
}
