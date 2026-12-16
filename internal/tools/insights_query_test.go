// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testdata/insights_openapi.json is a subset of the /v1-alpha/openapi.json the
// Insights API serves, exported with `pnpm openapi:export` from
// linuxfoundation/insights, keeping each operation's summary, description and
// parameters.
const insightsSpecFixture = "testdata/insights_openapi.json"

const (
	insightsTestMCPToken      = "caller-mcp-token"
	insightsTestExchanged     = "exchanged-insights-token"
	insightsTestBearer        = "Bearer " + insightsTestExchanged
	insightsTestTokenAudience = "https://insights.example/api"
)

// insightsCaller is the request a signed-in LFID's tool call arrives with
// over HTTP: the receiving middleware puts the raw MCP token in TokenInfo.
func insightsCaller() *mcp.CallToolRequest {
	return &mcp.CallToolRequest{Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{
		Extra: map[string]any{"raw_token": insightsTestMCPToken, "username": "caller"},
	}}}
}

// insightsAuth0Stub answers RFC 8693 exchanges with insightsTestExchanged
// and records each subject token.
type insightsAuth0Stub struct {
	server *httptest.Server

	mu       sync.Mutex
	subjects []string
}

func newInsightsAuth0Stub(t *testing.T) *insightsAuth0Stub {
	t.Helper()
	a := &insightsAuth0Stub{}
	a.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		a.subjects = append(a.subjects, r.PostForm.Get("subject_token"))
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600,"issued_token_type":"urn:ietf:params:oauth:token-type:access_token"}`, insightsTestExchanged)
	}))
	t.Cleanup(a.server.Close)
	return a
}

func (a *insightsAuth0Stub) exchanges() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.subjects...)
}

type insightsRequest struct {
	method string
	path   string
	query  url.Values
	auth   string
}

// insightsStub serves the spec fixture at /v1-alpha/openapi.json and answers
// every other path with respond, recording each request.
type insightsStub struct {
	t       *testing.T
	server  *httptest.Server
	spec    []byte
	respond func(w http.ResponseWriter, r *http.Request)

	specStatus int
	auth0      *insightsAuth0Stub

	mu       sync.Mutex
	requests []insightsRequest
}

// newInsightsStub wires the tools to the stub through the same
// UserTokenSource the server uses, so a call reaches the API only when the
// handler puts the caller's MCP token in ctx.
func newInsightsStub(t *testing.T) *insightsStub {
	t.Helper()
	spec, err := os.ReadFile(insightsSpecFixture)
	if err != nil {
		t.Fatalf("read spec fixture: %v", err)
	}
	s := &insightsStub{t: t, spec: spec, specStatus: http.StatusOK, auth0: newInsightsAuth0Stub(t)}
	s.respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)

	exchanger, err := lfxv2.NewTokenExchangeClient(lfxv2.TokenExchangeConfig{
		TokenEndpoint:    s.auth0.server.URL,
		ClientID:         "mcp-client",
		ClientSecret:     "mcp-secret",
		SubjectTokenType: "https://mcp.example/mcp",
		Audience:         insightsTestTokenAudience,
		HTTPClient:       s.auth0.server.Client(),
	})
	if err != nil {
		t.Fatalf("new token exchange client: %v", err)
	}
	tokens, err := lfxv2.NewUserTokenSource(exchanger)
	if err != nil {
		t.Fatalf("new user token source: %v", err)
	}
	client, err := serviceapi.NewClient(serviceapi.Config{
		BaseURL:     s.server.URL + InsightsAPIVersionPath,
		TokenSource: tokens,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	SetInsightsConfig(&InsightsConfig{APIURL: s.server.URL, Client: client})
	t.Cleanup(func() { SetInsightsConfig(nil) })
	return s
}

func (s *insightsStub) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, insightsRequest{
		method: r.Method,
		path:   r.URL.EscapedPath(),
		query:  r.URL.Query(),
		auth:   r.Header.Get("Authorization"),
	})
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == InsightsAPIVersionPath+"/openapi.json" {
		w.WriteHeader(s.specStatus)
		if s.specStatus == http.StatusOK {
			_, _ = w.Write(s.spec)
		}
		return
	}
	s.respond(w, r)
}

func (s *insightsStub) all() []insightsRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]insightsRequest(nil), s.requests...)
}

// dataRequests are the requests other than the spec fetch.
func (s *insightsStub) dataRequests() []insightsRequest {
	var out []insightsRequest
	for _, r := range s.all() {
		if r.path != InsightsAPIVersionPath+"/openapi.json" {
			out = append(out, r)
		}
	}
	return out
}

func (s *insightsStub) specFetches() int {
	return len(s.all()) - len(s.dataRequests())
}

func fixInsightsClock(t *testing.T, now time.Time) {
	t.Helper()
	prev := insightsNow
	insightsNow = func() time.Time { return now }
	t.Cleanup(func() { insightsNow = prev })
}

// testInsightsNow is a Monday afternoon, so "today" and "tomorrow" in UTC are
// unambiguous.
var testInsightsNow = time.Date(2026, 12, 14, 15, 4, 5, 0, time.UTC)

func queryInsights(t *testing.T, args QueryLFXInsightsArgs) *mcp.CallToolResult {
	t.Helper()
	return queryInsightsAs(t, insightsCaller(), args)
}

func queryInsightsAs(t *testing.T, req *mcp.CallToolRequest, args QueryLFXInsightsArgs) *mcp.CallToolResult {
	t.Helper()
	result, _, err := handleQueryLFXInsights(context.Background(), req, args)
	if err != nil {
		t.Fatalf("handler returned a protocol error: %v", err)
	}
	if result == nil {
		t.Fatal("handler returned no result")
	}
	return result
}

func insightsResultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range result.Content {
		tc, ok := c.(*mcp.TextContent)
		if !ok {
			t.Fatalf("content is %T, want text", c)
		}
		b.WriteString(tc.Text)
	}
	return b.String()
}

type insightsQueryOutput struct {
	Endpoint   string            `json:"endpoint"`
	Summary    string            `json:"summary"`
	Definition string            `json:"definition"`
	Project    map[string]string `json:"project"`
	Collection map[string]string `json:"collection"`
	Window     *struct {
		StartDate        string `json:"startDate"`
		EndDate          string `json:"endDate"`
		EndDateExclusive bool   `json:"endDateExclusive"`
	} `json:"window"`
	Params        map[string]any  `json:"params"`
	Data          json.RawMessage `json:"data"`
	Truncated     bool            `json:"truncated"`
	PartialData   string          `json:"partialData"`
	ResponseBytes int             `json:"responseBytes"`
	Note          string          `json:"note"`
}

func decodeInsightsOutput(t *testing.T, result *mcp.CallToolResult) insightsQueryOutput {
	t.Helper()
	text := insightsResultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected tool error: %s", text)
	}
	var out insightsQueryOutput
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("result is not JSON: %v\n%s", err, text)
	}
	return out
}

func TestQueryLFXInsights_RefusesInvalidPaths(t *testing.T) {
	cases := []struct {
		name string
		path string
		want string
	}{
		{"unlisted endpoint", "/projects/kubernetes/nope", "not an endpoint"},
		{"parent traversal", "/projects/kubernetes/../../openapi.json", "not an endpoint"},
		{"traversal into another endpoint", "/projects/../collections/cncf/contributors/active-contributors", "not an endpoint"},
		{"dot segment", "/projects/./kubernetes", "not an endpoint"},
		{"encoded slash in a parameter", "/projects/a%2Fb", "not an endpoint"},
		{"encoded traversal", "/projects/%2e%2e", "not an endpoint"},
		{"backslash", `/projects/kubernetes\..\x`, "not an endpoint"},
		{"empty segment", "/projects//contributors/active-contributors", "not an endpoint"},
		{"trailing slash", "/projects/kubernetes/", "not an endpoint"},
		{"query string in the path", "/projects?search=kube", "params"},
		{"fragment in the path", "/projects/kubernetes#x", "not an endpoint"},
		{"absolute URL", "https://example.com/v1-alpha/projects", "not an endpoint"},
		{"scheme-relative URL", "//example.com/v1-alpha/projects", "not an endpoint"},
		{"relative path", "projects/kubernetes", "not an endpoint"},
		{"the spec itself", "/openapi.json", "not an endpoint"},
		{"another API version", "/v1/projects/kubernetes", "not an endpoint"},
		{"control character", "/projects/kube\nrnetes", "not an endpoint"},
		{"path parameter outside its enum", "/leaderboards/bogus", "type"},
		{"empty path", "", "path is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)

			result := queryInsights(t, QueryLFXInsightsArgs{Path: tc.path})
			text := insightsResultText(t, result)
			if !result.IsError {
				t.Fatalf("want a tool error, got %s", text)
			}
			if !strings.Contains(text, tc.want) {
				t.Errorf("error %q does not mention %q", text, tc.want)
			}
			if got := stub.dataRequests(); len(got) != 0 {
				t.Errorf("sent %d data requests, want none: %+v", len(got), got)
			}
		})
	}
}

func TestQueryLFXInsights_RefusesInvalidParams(t *testing.T) {
	const activeContributors = "/projects/kubernetes/contributors/active-contributors"
	cases := []struct {
		name   string
		path   string
		params map[string]any
		want   []string
	}{
		{"undeclared parameter", activeContributors, map[string]any{"granularity": "monthly", "limit": 5}, []string{`"limit"`, "granularity", "repos"}},
		{"parameter of another endpoint", "/projects", map[string]any{"granularity": "monthly"}, []string{`"granularity"`}},
		{"missing required parameter", activeContributors, nil, []string{"granularity", "required"}},
		{"value outside the enum", activeContributors, map[string]any{"granularity": "hourly"}, []string{"granularity", "daily", "monthly"}},
		{"integer that is not a number", "/projects", map[string]any{"pageSize": "many"}, []string{"pageSize", "integer"}},
		{"integer with a fraction", "/projects", map[string]any{"pageSize": 1.5}, []string{"pageSize", "integer"}},
		{"integer above the maximum", "/projects", map[string]any{"pageSize": 500}, []string{"pageSize", "at most 200"}},
		{"integer below the minimum", "/projects", map[string]any{"pageSize": 0}, []string{"pageSize", "at least 1"}},
		{"string over maxLength", "/projects", map[string]any{"search": strings.Repeat("k", 201)}, []string{"search", "at most 200 characters"}},
		{"string under minLength", "/projects", map[string]any{"sourceId": ""}, []string{"sourceId", "at least 1 characters"}},
		{"boolean that is not one", activeContributors, map[string]any{"granularity": "monthly", "includeCollaborations": "yes"}, []string{"includeCollaborations", "boolean"}},
		{"value the spec excludes", "/projects/kubernetes/contributors/contributor-leaderboard", map[string]any{"platform": "all"}, []string{"platform", `"all"`}},
		{"value outside the pattern", "/projects/kubernetes/contributors/contributor-leaderboard", map[string]any{"platform": "git hub"}, []string{"platform", "pattern"}},
		{"list for a single-value parameter", activeContributors, map[string]any{"granularity": []any{"monthly", "yearly"}}, []string{"granularity", "one value"}},
		{"object value", activeContributors, map[string]any{"granularity": map[string]any{"x": 1}}, []string{"granularity"}},
		{"list of objects", activeContributors, map[string]any{"granularity": "monthly", "repos": []any{map[string]any{"x": 1}}}, []string{"repos"}},
		{"startDate as a parameter", activeContributors, map[string]any{"granularity": "monthly", "startDate": "2026-01-01"}, []string{"start_date"}},
		{"endDate as a parameter", activeContributors, map[string]any{"granularity": "monthly", "endDate": "2026-01-01"}, []string{"end_date"}},
		{"path parameter as a query parameter", activeContributors, map[string]any{"granularity": "monthly", "slug": "other"}, []string{`"slug"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)

			result := queryInsights(t, QueryLFXInsightsArgs{Path: tc.path, Params: tc.params})
			text := insightsResultText(t, result)
			if !result.IsError {
				t.Fatalf("want a tool error, got %s", text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("error %q does not mention %s", text, want)
				}
			}
			if got := stub.dataRequests(); len(got) != 0 {
				t.Errorf("sent %d data requests, want none: %+v", len(got), got)
			}
		})
	}
}

func TestQueryLFXInsights_SendsValidatedRequest(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		params    map[string]any
		wantPath  string
		wantQuery url.Values
	}{
		{
			name:     "project endpoint without a period",
			path:     "/projects/kubernetes",
			wantPath: "/v1-alpha/projects/kubernetes",
		},
		{
			name:     "version prefix is accepted",
			path:     "/v1-alpha/projects/kubernetes",
			wantPath: "/v1-alpha/projects/kubernetes",
		},
		{
			name:      "project lookup by sourceId",
			path:      "/projects",
			params:    map[string]any{"sourceId": "a0941000002wBz9AAE"},
			wantPath:  "/v1-alpha/projects",
			wantQuery: url.Values{"sourceId": {"a0941000002wBz9AAE"}},
		},
		{
			name:      "literal segment wins over a path parameter",
			path:      "/projects/kubernetes/security/vulnerabilities/summary",
			wantPath:  "/v1-alpha/projects/kubernetes/security/vulnerabilities/summary",
			wantQuery: url.Values{},
		},
		{
			name:      "enum path parameter",
			path:      "/leaderboards/stars",
			params:    map[string]any{"pageSize": float64(10)},
			wantPath:  "/v1-alpha/leaderboards/stars",
			wantQuery: url.Values{"pageSize": {"10"}},
		},
		{
			name:     "path parameter is escaped, never forwarded raw",
			path:     "/projects/kube%20rnetes%3Fx=1",
			wantPath: "/v1-alpha/projects/kube%20rnetes%3Fx=1",
		},
		{
			name: "typed values and repeated array values",
			path: "/projects/kubernetes/contributors/active-contributors",
			params: map[string]any{
				"granularity":           "monthly",
				"includeCollaborations": true,
				"repos":                 []any{"https://github.com/kubernetes/kubernetes", "https://github.com/kubernetes/website"},
			},
			wantPath: "/v1-alpha/projects/kubernetes/contributors/active-contributors",
			wantQuery: url.Values{
				"granularity":           {"monthly"},
				"includeCollaborations": {"true"},
				"repos":                 {"https://github.com/kubernetes/kubernetes", "https://github.com/kubernetes/website"},
				"startDate":             {"2025-12-14"},
				"endDate":               {"2026-12-14"},
			},
		},
		{
			name:     "single value for an array parameter",
			path:     "/projects/kubernetes/contributors/active-contributors",
			params:   map[string]any{"granularity": "yearly", "repos": "https://github.com/kubernetes/kubernetes"},
			wantPath: "/v1-alpha/projects/kubernetes/contributors/active-contributors",
			wantQuery: url.Values{
				"granularity": {"yearly"},
				"repos":       {"https://github.com/kubernetes/kubernetes"},
				"startDate":   {"2025-12-14"},
				"endDate":     {"2026-12-14"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)

			decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: tc.path, Params: tc.params}))

			got := stub.dataRequests()
			if len(got) != 1 {
				t.Fatalf("sent %d data requests, want 1: %+v", len(got), got)
			}
			req := got[0]
			if req.method != http.MethodGet {
				t.Errorf("method = %s, want GET", req.method)
			}
			if req.auth != insightsTestBearer {
				t.Errorf("Authorization = %q, want the user's exchanged token", req.auth)
			}
			if req.path != tc.wantPath {
				t.Errorf("path = %s, want %s", req.path, tc.wantPath)
			}
			if len(req.query) != 0 || len(tc.wantQuery) != 0 {
				if fmt.Sprint(req.query) != fmt.Sprint(tc.wantQuery) {
					t.Errorf("query = %v, want %v", req.query, tc.wantQuery)
				}
			}
		})
	}
}

func TestQueryLFXInsights_DateWindow(t *testing.T) {
	const activeContributors = "/projects/kubernetes/contributors/active-contributors"
	cases := []struct {
		name      string
		path      string
		start     string
		end       string
		wantStart string
		wantEnd   string
		wantErr   string
	}{
		{name: "default is the 12 months before today", path: activeContributors, wantStart: "2025-12-14", wantEnd: "2026-12-14"},
		{name: "explicit window is passed through", path: activeContributors, start: "2024-01-01", end: "2025-01-01", wantStart: "2024-01-01", wantEnd: "2025-01-01"},
		{name: "start only ends today", path: activeContributors, start: "2026-06-01", wantStart: "2026-06-01", wantEnd: "2026-12-14"},
		{name: "end only starts 12 months earlier", path: activeContributors, end: "2026-07-01", wantStart: "2025-07-01", wantEnd: "2026-07-01"},
		{name: "end may be tomorrow, to take in today", path: activeContributors, start: "2026-12-01", end: "2026-12-15", wantStart: "2026-12-01", wantEnd: "2026-12-15"},
		{name: "one-day window", path: activeContributors, start: "2026-12-13", end: "2026-12-14", wantStart: "2026-12-13", wantEnd: "2026-12-14"},
		{name: "end after tomorrow", path: activeContributors, start: "2026-12-01", end: "2026-12-16", wantErr: "2026-12-15"},
		{name: "end equal to start", path: activeContributors, start: "2026-01-01", end: "2026-01-01", wantErr: "exclusive"},
		{name: "end before start", path: activeContributors, start: "2026-02-01", end: "2026-01-01", wantErr: "before"},
		{name: "start before 2000", path: activeContributors, start: "1999-12-31", end: "2001-01-01", wantErr: "2000-01-01"},
		{name: "start not a date", path: activeContributors, start: "2026/01/01", wantErr: "YYYY-MM-DD"},
		{name: "impossible day", path: activeContributors, start: "2026-02-30", wantErr: "YYYY-MM-DD"},
		{name: "date with a time", path: activeContributors, end: "2026-12-01T00:00:00Z", wantErr: "YYYY-MM-DD"},
		{name: "dates on an endpoint without a period", path: "/projects/kubernetes", start: "2026-01-01", wantErr: "no period"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)

			var params map[string]any
			if tc.path == activeContributors {
				params = map[string]any{"granularity": "monthly"}
			}
			result := queryInsights(t, QueryLFXInsightsArgs{Path: tc.path, Params: params, StartDate: tc.start, EndDate: tc.end})

			if tc.wantErr != "" {
				text := insightsResultText(t, result)
				if !result.IsError || !strings.Contains(text, tc.wantErr) {
					t.Fatalf("want a tool error mentioning %q, got %s", tc.wantErr, text)
				}
				if got := stub.dataRequests(); len(got) != 0 {
					t.Errorf("sent %d data requests, want none", len(got))
				}
				return
			}

			out := decodeInsightsOutput(t, result)
			got := stub.dataRequests()
			if len(got) != 1 {
				t.Fatalf("sent %d data requests, want 1", len(got))
			}
			if s, e := got[0].query.Get("startDate"), got[0].query.Get("endDate"); s != tc.wantStart || e != tc.wantEnd {
				t.Errorf("sent startDate=%s endDate=%s, want %s and %s", s, e, tc.wantStart, tc.wantEnd)
			}
			if out.Window == nil || out.Window.StartDate != tc.wantStart || out.Window.EndDate != tc.wantEnd || !out.Window.EndDateExclusive {
				t.Errorf("echoed window = %+v, want %s to %s, end exclusive", out.Window, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

func TestQueryLFXInsights_NoWindowWithoutPeriod(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)

	out := decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))
	if out.Window != nil {
		t.Errorf("window = %+v, want none for an endpoint without a period", out.Window)
	}
	if q := stub.dataRequests()[0].query; len(q) != 0 {
		t.Errorf("query = %v, want none", q)
	}
}

func TestQueryLFXInsights_EchoesScopeAndDefinition(t *testing.T) {
	cases := []struct {
		name           string
		path           string
		params         map[string]any
		wantEndpoint   string
		wantSummary    string
		wantDefinition string
		wantProject    map[string]string
		wantCollection map[string]string
	}{
		{
			name:           "project metric",
			path:           "/projects/kubernetes/contributors/active-contributors",
			params:         map[string]any{"granularity": "monthly"},
			wantEndpoint:   "GET /v1-alpha/projects/{slug}/contributors/active-contributors",
			wantSummary:    "Get active contributors",
			wantDefinition: "An active contributor is a person with at least one activity in the period",
			wantProject:    map[string]string{"slug": "kubernetes"},
		},
		{
			name:         "project by sourceId",
			path:         "/projects",
			params:       map[string]any{"sourceId": "a0941000002wBz9AAE"},
			wantEndpoint: "GET /v1-alpha/projects",
			wantProject:  map[string]string{"sourceId": "a0941000002wBz9AAE"},
		},
		{
			name:           "collection metric",
			path:           "/collections/cncf/contributors/active-contributors",
			params:         map[string]any{"granularity": "yearly"},
			wantEndpoint:   "GET /v1-alpha/collections/{slug}/contributors/active-contributors",
			wantCollection: map[string]string{"slug": "cncf"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)

			out := decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: tc.path, Params: tc.params}))
			if out.Endpoint != tc.wantEndpoint {
				t.Errorf("endpoint = %q, want %q", out.Endpoint, tc.wantEndpoint)
			}
			if tc.wantSummary != "" && out.Summary != tc.wantSummary {
				t.Errorf("summary = %q, want %q", out.Summary, tc.wantSummary)
			}
			if !strings.Contains(out.Definition, tc.wantDefinition) {
				t.Errorf("definition %q does not carry %q", out.Definition, tc.wantDefinition)
			}
			if fmt.Sprint(out.Project) != fmt.Sprint(tc.wantProject) {
				t.Errorf("project = %v, want %v", out.Project, tc.wantProject)
			}
			if fmt.Sprint(out.Collection) != fmt.Sprint(tc.wantCollection) {
				t.Errorf("collection = %v, want %v", out.Collection, tc.wantCollection)
			}
			for name, value := range tc.params {
				if fmt.Sprint(out.Params[name]) != fmt.Sprint(value) {
					t.Errorf("echoed params[%s] = %v, want %v", name, out.Params[name], value)
				}
			}
		})
	}
}

func TestQueryLFXInsights_ResponseCap(t *testing.T) {
	// A record of 10 bytes with a two-byte rune at its end, so a cut at the
	// cap can land inside a rune.
	record := `"abcdefgé",`
	fill := func(n int) string {
		var b strings.Builder
		b.WriteString(`{"data":[`)
		for b.Len() < n-len(`""]}`)-len(record) {
			b.WriteString(record)
		}
		b.WriteString(`""]}`)
		return b.String()
	}
	under := fill(insightsMaxResponseBytes - 64)
	over := fill(insightsMaxResponseBytes * 3)

	cases := []struct {
		name          string
		body          string
		wantTruncated bool
	}{
		{"under the cap", under, false},
		{"over the cap", over, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)
			stub.respond = func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}

			result := queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"})
			out := decodeInsightsOutput(t, result)
			if out.Truncated != tc.wantTruncated {
				t.Fatalf("truncated = %v, want %v", out.Truncated, tc.wantTruncated)
			}
			if out.ResponseBytes != len(tc.body) {
				t.Errorf("responseBytes = %d, want %d", out.ResponseBytes, len(tc.body))
			}
			if !tc.wantTruncated {
				if string(out.Data) != tc.body {
					t.Error("data is not the response body")
				}
				return
			}
			if out.Data != nil {
				t.Error("a truncated response must not be returned as data")
			}
			// The quotes in the body grow when encoded, so the cap holds for
			// partialData as the model receives it.
			encoded, err := json.Marshal(out.PartialData)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(encoded) - 2; n > insightsMaxResponseBytes || n < insightsMaxResponseBytes-6 {
				t.Errorf("partialData encodes to %d bytes, want just under %d", n, insightsMaxResponseBytes)
			}
			if !utf8.ValidString(out.PartialData) {
				t.Error("partialData cuts a rune")
			}
			if !strings.HasPrefix(tc.body, out.PartialData) {
				t.Error("partialData is not a prefix of the response")
			}
			for _, want := range []string{"cut", "granularity", "window"} {
				if !strings.Contains(out.Note, want) {
					t.Errorf("note %q does not mention %q", out.Note, want)
				}
			}
			if len(insightsResultText(t, result)) > insightsMaxResponseBytes+4096 {
				t.Errorf("result is %d bytes, want the cap plus a small envelope", len(insightsResultText(t, result)))
			}
		})
	}
}

func TestQueryLFXInsights_NonJSONBodyIsText(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)
	stub.respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}

	out := decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))
	if string(out.Data) != `"not json"` {
		t.Errorf("data = %s, want the body as a JSON string", out.Data)
	}
}

func TestQueryLFXInsights_NonJSONBodyCapIsTheEncodedSize(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)
	body := strings.Repeat(`"`, insightsMaxResponseBytes*5/8)
	stub.respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}

	result := queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"})
	out := decodeInsightsOutput(t, result)
	if !out.Truncated || out.Data != nil {
		t.Fatalf("a body of %d bytes that encodes over the cap: truncated %v, data %d bytes", len(body), out.Truncated, len(out.Data))
	}
	if len(insightsResultText(t, result)) > insightsMaxResponseBytes+4096 {
		t.Errorf("result is %d bytes, want the cap plus a small envelope", len(insightsResultText(t, result)))
	}
}

func TestQueryLFXInsights_ReadStopsAtTheReadLimit(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)
	stub.respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", insightsMaxReadBytes+1024)))
	}

	out := decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))
	if !out.Truncated || out.ResponseBytes != insightsMaxReadBytes {
		t.Fatalf("truncated %v, responseBytes %d, want a read cut at %d bytes", out.Truncated, out.ResponseBytes, insightsMaxReadBytes)
	}
	if !strings.Contains(out.Note, fmt.Sprintf("over %d bytes", insightsMaxReadBytes)) {
		t.Errorf("note %q does not say the size is a lower bound", out.Note)
	}
}

func TestQueryLFXInsights_MapsErrors(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		header     []string
		specStatus int
		want       []string
	}{
		{name: "tier forbidden", status: http.StatusForbidden, body: tierForbiddenBody, want: []string{"LFX membership", insightsTierDocsURL}},
		{name: "unknown project with candidates", status: http.StatusNotFound, body: projectNotFoundBody, want: []string{"k8s (Kubernetes)", "Retry with one of these slugs"}},
		{name: "rate limited", status: http.StatusTooManyRequests, body: rateLimitedBody, header: []string{"Retry-After", "2"}, want: []string{"Wait 2 seconds", "one at a time"}},
		{name: "unauthorized", status: http.StatusUnauthorized, body: workerUnauthorizedBody, want: []string{"unauthorized", "retrying won't help"}},
		{name: "server error", status: http.StatusInternalServerError, body: internalErrorBody, want: []string{insightsUnavailableMessage}},
		{name: "invalid request", status: http.StatusBadRequest, body: invalidRequestBody, want: []string{"HTTP 400", "invalid_request"}},
		{name: "spec unavailable", specStatus: http.StatusServiceUnavailable, want: []string{insightsUnavailableMessage}},
		{name: "spec unauthorized", specStatus: http.StatusUnauthorized, want: []string{"unauthorized"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)
			if tc.specStatus != 0 {
				stub.specStatus = tc.specStatus
			}
			stub.respond = func(w http.ResponseWriter, _ *http.Request) {
				for i := 0; i+1 < len(tc.header); i += 2 {
					w.Header().Set(tc.header[i], tc.header[i+1])
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}

			result := queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"})
			text := insightsResultText(t, result)
			if !result.IsError {
				t.Fatalf("want a tool error, got %s", text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("error %q does not carry %q", text, want)
				}
			}
			if tc.specStatus != 0 && len(stub.dataRequests()) != 0 {
				t.Error("sent a data request without a spec")
			}
		})
	}
}

func TestQueryLFXInsights_CallsAsTheSignedInCaller(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)

	decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))

	if got := stub.auth0.exchanges(); len(got) != 1 || got[0] != insightsTestMCPToken {
		t.Errorf("exchanged subject tokens %v, want the caller's MCP token once", got)
	}
	for _, req := range stub.all() {
		if req.auth != insightsTestBearer {
			t.Errorf("%s sent Authorization %q, want the exchanged token", req.path, req.auth)
		}
	}
}

// insightsCallersWithoutAUser are the requests that carry no signed-in
// person: stdio never sets Extra, and a static API key has no bearer token.
var insightsCallersWithoutAUser = map[string]*mcp.CallToolRequest{
	"nil request":                 nil,
	"stdio, no request extra":     {},
	"no token info":               {Extra: &mcp.RequestExtra{}},
	"token info without extra":    {Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{}}},
	"token info without a token":  {Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{Extra: map[string]any{"username": "caller"}}}},
	"static API key":              {Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{Extra: map[string]any{"api_key_auth": true}}}},
	"static API key with a token": {Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{Extra: map[string]any{"api_key_auth": true, "raw_token": insightsTestMCPToken}}}},
}

func TestQueryLFXInsights_RefusesCallersWithoutAUserBeforeAnyRequest(t *testing.T) {
	for name, req := range insightsCallersWithoutAUser {
		for _, warm := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, spec cached %v", name, warm), func(t *testing.T) {
				stub := newInsightsStub(t)
				fixInsightsClock(t, testInsightsNow)
				if warm {
					decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))
				}
				requests, exchanges := len(stub.all()), len(stub.auth0.exchanges())

				result := queryInsightsAs(t, req, QueryLFXInsightsArgs{Path: "/projects/kubernetes"})
				if text := insightsResultText(t, result); !result.IsError || !strings.Contains(text, "signed-in") {
					t.Fatalf("want the signed-in user error, got %s", text)
				}
				if got := len(stub.all()); got != requests {
					t.Errorf("sent %d requests to the API, want none", got-requests)
				}
				if got := len(stub.auth0.exchanges()); got != exchanges {
					t.Errorf("made %d token exchanges, want none", got-exchanges)
				}
			})
		}
	}
}

func TestInsightsCallContext_LeavesContextAloneWithoutAToken(t *testing.T) {
	ctx := context.Background()
	for name, req := range insightsCallersWithoutAUser {
		if name == "static API key" || name == "static API key with a token" {
			continue
		}
		if got := insightsCallContext(ctx, req); got != ctx {
			t.Errorf("%s: context changed", name)
		}
	}
}

func TestQueryLFXInsights_NotConfigured(t *testing.T) {
	SetInsightsConfig(nil)
	result := queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"})
	if text := insightsResultText(t, result); !result.IsError || !strings.Contains(text, "not configured") {
		t.Fatalf("want a not configured error, got %s", text)
	}
}

func TestQueryLFXInsights_SpecIsCachedPerPod(t *testing.T) {
	stub := newInsightsStub(t)
	now := testInsightsNow
	insightsNowPrev := insightsNow
	insightsNow = func() time.Time { return now }
	t.Cleanup(func() { insightsNow = insightsNowPrev })

	call := func() {
		t.Helper()
		decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))
	}

	call()
	call()
	if got := stub.specFetches(); got != 1 {
		t.Fatalf("fetched the spec %d times for two calls, want 1", got)
	}

	now = now.Add(insightsSpecTTL + time.Second)
	call()
	if got := stub.specFetches(); got != 2 {
		t.Fatalf("fetched the spec %d times after the TTL, want 2", got)
	}

	// A failed refresh keeps serving the spec already held.
	now = now.Add(insightsSpecTTL + time.Second)
	stub.specStatus = http.StatusServiceUnavailable
	call()
	if got := stub.specFetches(); got != 3 {
		t.Fatalf("fetched the spec %d times, want a refresh attempt", got)
	}

	// And waits before the next attempt, so queries do not each wait on it.
	call()
	if got := stub.specFetches(); got != 3 {
		t.Fatalf("fetched the spec %d times right after a failed refresh, want no new attempt", got)
	}
	now = now.Add(insightsSpecRetryDelay)
	stub.specStatus = http.StatusOK
	call()
	if got := stub.specFetches(); got != 4 {
		t.Fatalf("fetched the spec %d times after the retry delay, want another attempt", got)
	}
	call()
	if got := stub.specFetches(); got != 4 {
		t.Fatalf("fetched the spec %d times after a successful refresh, want the cache", got)
	}
}

func TestQueryLFXInsights_RejectsASpecThatIsNotOpenAPI(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)
	stub.spec = []byte(`{"paths":"nope"}`)

	result := queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"})
	if text := insightsResultText(t, result); !result.IsError || !strings.Contains(text, insightsUnavailableMessage) {
		t.Fatalf("want the unavailable error, got %s", text)
	}
	if len(stub.dataRequests()) != 0 {
		t.Error("sent a data request without a usable spec")
	}
}

func TestQueryLFXInsights_SpecOnlyAllowsGET(t *testing.T) {
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)
	stub.spec = []byte(`{"openapi":"3.0.3","paths":{
		"/v1-alpha/projects/{slug}":{"get":{"summary":"x","parameters":[{"name":"slug","in":"path","required":true,"schema":{"type":"string"}}]}},
		"/v1-alpha/projects/{slug}/delete-me":{"post":{"summary":"x","parameters":[{"name":"slug","in":"path","required":true,"schema":{"type":"string"}}]}}}}`)

	result := queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes/delete-me"})
	if text := insightsResultText(t, result); !result.IsError || !strings.Contains(text, "not an endpoint") {
		t.Fatalf("want a tool error for a non-GET operation, got %s", text)
	}
	if len(stub.dataRequests()) != 0 {
		t.Error("sent a request to a non-GET operation")
	}
}

func TestRegisterQueryLFXInsights(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	RegisterQueryLFXInsights(server)

	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close() //nolint:errcheck // test teardown

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "query_lfx_insights" {
		t.Fatalf("tools = %+v, want query_lfx_insights alone", list.Tools)
	}
	tool := list.Tools[0]
	if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
		t.Error("query_lfx_insights must be ReadOnlyHint")
	}
	if tool.Annotations != nil && tool.Annotations.OpenWorldHint != nil {
		t.Error("OpenWorldHint must stay at its default: the tool calls an external API")
	}
	if n := len(tool.Description); n > 2048 {
		t.Errorf("description is %d bytes, over the 2048-byte client budget", n)
	}
	schema, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"path"`, `"params"`, `"start_date"`, `"end_date"`} {
		if !strings.Contains(string(schema), field) {
			t.Errorf("input schema lacks %s", field)
		}
	}
}

// TestQueryLFXInsightsDescription_SlugGuidance pins the slug rule: metric
// endpoints answer an unknown slug with zeros or nulls instead of an error,
// so the description must send the model to confirm the slug first, and its
// examples must use a slug Insights knows.
func TestQueryLFXInsightsDescription_SlugGuidance(t *testing.T) {
	text := flattened(queryLFXInsightsDescription)
	for _, want := range []string{
		"Kubernetes is k8s",
		"Metric endpoints answer an unknown slug with zeros or nulls, not an error: confirm it via /projects/{slug}, which suggests close slugs",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("query_lfx_insights description missing %q", want)
		}
	}
	for name, text := range map[string]string{
		"query_lfx_insights":   queryLFXInsightsDescription,
		"explore_lfx_insights": exploreLFXInsightsDescription,
	} {
		if strings.Contains(text, "/projects/kubernetes") {
			t.Errorf("%s description uses /projects/kubernetes, a slug Insights does not know", name)
		}
	}
}
