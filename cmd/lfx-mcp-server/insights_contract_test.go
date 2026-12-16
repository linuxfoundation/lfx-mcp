// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/insightstest"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The contract tests run the HTTP MCP server as runHTTPServer assembles it
// (bearer verification, the manage-scope check, the per-request server of
// newRequestServer), on a URL that selects the insights-tools suite,
// against stubs of the Auth0 token endpoint and the Insights Worker that
// answer with the prod response shapes in internal/insightstest. There is no
// Insights API outside prod, so this is the only end-to-end check before it.

const (
	contractAudience     = "https://api.insights.example/"
	contractClientID     = "mcp-client"
	contractClientSecret = "mcp-secret"
	contractPublicURL    = "https://mcp.example/mcp"
	contractSpecPath     = "/v1-alpha/openapi.json"
	contractSpecFile     = "../../internal/tools/testdata/insights_openapi.json"
	aliceMCPToken        = "alice-mcp-token"
	bobMCPToken          = "bob-mcp-token"
	machineMCPToken      = "machine-mcp-token"
	apiKeyBearer         = "lfx-static-api-key"
)

// contractCallers are the bearers the stub verifier knows, mapped to the
// TokenInfo runHTTPServer's verifier builds for such a token.
var contractCallers = map[string]map[string]any{
	aliceMCPToken:   {"raw_token": aliceMCPToken, "username": "alice"},
	bobMCPToken:     {"raw_token": bobMCPToken, "username": "bob"},
	machineMCPToken: {"raw_token": machineMCPToken, lfxauth.MachineAccountExtraKey: true},
	apiKeyBearer:    {lfxauth.APIKeyAuthExtraKey: true},
}

type insightsContract struct {
	auth0  *insightstest.TokenEndpoint
	worker *insightstest.Worker
	mcpURL string
}

func newInsightsContract(t *testing.T) *insightsContract {
	t.Helper()
	spec, err := os.ReadFile(contractSpecFile)
	if err != nil {
		t.Fatal(err)
	}
	prevLogger := logger
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Cleanup(func() { logger = prevLogger })

	c := &insightsContract{
		auth0:  insightstest.NewTokenEndpoint(t),
		worker: insightstest.NewWorker(t),
	}
	c.worker.VerifyWith(c.auth0.Issued)
	c.worker.RespondJSON(contractSpecPath, spec)

	cfg := Config{
		Mode:                "http",
		Tools:               slices.Concat(defaultTools, insightsTools),
		TokenEndpoint:       c.auth0.URL,
		ClientID:            contractClientID,
		ClientSecret:        contractClientSecret,
		MCPAPI:              MCPAPIConfig{PublicURL: contractPublicURL},
		InsightsAPIURL:      c.worker.URL,
		InsightsAPIAudience: contractAudience,
	}
	insights, err := newInsightsConfig(cfg, nil)
	if err != nil || insights == nil {
		t.Fatalf("newInsightsConfig = %v, %v", insights, err)
	}
	tools.SetInsightsConfig(insights)
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })

	verify := func(_ context.Context, bearer string, _ *http.Request) (*auth.TokenInfo, error) {
		extra, ok := contractCallers[bearer]
		if !ok {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{
			UserID:     "contract-caller",
			Scopes:     []string{tools.ScopeRead},
			Expiration: time.Now().Add(time.Hour),
			Extra:      extra,
		}, nil
	}
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return newRequestServer(cfg, "test", r)
	}, &mcp.StreamableHTTPOptions{Stateless: true})
	mcpServer := httptest.NewServer(auth.RequireBearerToken(verify, nil)(requireManageScopeHTTP(cfg, "", handler)))
	t.Cleanup(mcpServer.Close)
	c.mcpURL = mcpServer.URL + "?" + tools.SuitesQueryParam + "=" + tools.SuiteInsightsTools
	return c
}

func (c *insightsContract) connect(t *testing.T, bearer string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "contract-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   c.mcpURL,
		HTTPClient: &http.Client{Transport: bearerTransport{bearer: bearer}},
	}, nil)
	if err != nil {
		t.Fatalf("connect as %s: %v", bearer, err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callInsights(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s %v: %v", tool, args, err)
	}
	text := ""
	for _, content := range res.Content {
		if tc, ok := content.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	return text, res.IsError
}

func (c *insightsContract) workerCallsTo(path string) []insightstest.WorkerRequest {
	var calls []insightstest.WorkerRequest
	for _, r := range c.worker.Requests() {
		if r.Path == path {
			calls = append(calls, r)
		}
	}
	return calls
}

func TestInsightsContract_ExchangesOncePerUserThenCaches(t *testing.T) {
	c := newInsightsContract(t)
	c.worker.Respond("/v1-alpha/projects/k8s", insightstest.ProjectOK)

	alice := c.connect(t, aliceMCPToken)
	for range 3 {
		if text, isErr := callInsights(t, alice, "query_lfx_insights", map[string]any{"path": "/projects/kubernetes"}); isErr {
			t.Fatalf("alice query failed: %s", text)
		}
	}
	if text, isErr := callInsights(t, alice, "explore_lfx_insights", map[string]any{"search": "contributors"}); isErr {
		t.Fatalf("alice explore failed: %s", text)
	}
	bob := c.connect(t, bobMCPToken)
	for range 2 {
		if text, isErr := callInsights(t, bob, "query_lfx_insights", map[string]any{"path": "/projects/k8s"}); isErr {
			t.Fatalf("bob query failed: %s", text)
		}
	}

	if got := c.auth0.Exchanges(aliceMCPToken); got != 1 {
		t.Errorf("alice exchanged %d times, want once, then the cache", got)
	}
	if got := c.auth0.Exchanges(bobMCPToken); got != 1 {
		t.Errorf("bob exchanged %d times, want once, then the cache", got)
	}
	if got := c.auth0.TotalExchanges(); got != 2 {
		t.Errorf("%d exchanges in all, want one per user", got)
	}
	for _, form := range c.auth0.Requests() {
		if form.Get("grant_type") != insightstest.TokenExchangeGrantType || form.Get("audience") != contractAudience || form.Get("client_id") != contractClientID {
			t.Errorf("exchange request grant_type=%q audience=%q client_id=%q, want an RFC 8693 exchange for the Insights audience by the MCP client",
				form.Get("grant_type"), form.Get("audience"), form.Get("client_id"))
		}
		if got := form.Get("subject_token_type"); got != contractPublicURL {
			t.Errorf("exchange subject_token_type = %q, want the MCP public URL %q", got, contractPublicURL)
		}
		if form.Get("client_secret") != contractClientSecret {
			t.Error("exchange request does not carry the configured client secret")
		}
	}

	aliceBearer := "Bearer " + c.auth0.TokenFor(aliceMCPToken)
	bobBearer := "Bearer " + c.auth0.TokenFor(bobMCPToken)
	for path, want := range map[string]string{"/v1-alpha/projects/kubernetes": aliceBearer, "/v1-alpha/projects/k8s": bobBearer} {
		calls := c.workerCallsTo(path)
		if len(calls) == 0 {
			t.Errorf("no Worker call to %s", path)
		}
		for _, r := range calls {
			if r.Authorization != want {
				t.Errorf("%s sent %q, want the caller's own exchanged token %q", path, r.Authorization, want)
			}
		}
	}
	if got := len(c.workerCallsTo(contractSpecPath)); got != 1 {
		t.Errorf("spec fetched %d times, want once for the pod", got)
	}
}

func TestInsightsContract_FixturesMapToToolResults(t *testing.T) {
	const (
		knownEndpoint   = "/v1-alpha/projects/kubernetes/contributors/active-contributors"
		unknownProject  = "/v1-alpha/projects/kuberntes"
		unknownEndpoint = unknownProject + "/contributors/active-contributors"
	)
	monthly := map[string]any{"granularity": "monthly"}

	cases := []struct {
		name      string
		routes    map[string]string
		path      string
		params    map[string]any
		wantError bool
		want      []string
		// wantCalls is every Worker call the query makes after the spec fetch.
		wantCalls []string
	}{
		{
			name:      "200 project",
			routes:    map[string]string{"/v1-alpha/projects/kubernetes": insightstest.ProjectOK},
			path:      "/projects/kubernetes",
			want:      []string{"kubernetes/kubernetes", "Production-grade container orchestration"},
			wantCalls: []string{"/v1-alpha/projects/kubernetes"},
		},
		{
			name:      "401 from the Worker",
			routes:    map[string]string{"/v1-alpha/projects/kubernetes": insightstest.Unauthorized},
			path:      "/projects/kubernetes",
			wantError: true,
			want:      []string{"unauthorized", "retrying won't help"},
			wantCalls: []string{"/v1-alpha/projects/kubernetes"},
		},
		{
			name:      "403 tier_forbidden",
			routes:    map[string]string{"/v1-alpha/organizations/acme/metrics": insightstest.TierForbidden},
			path:      "/organizations/acme/metrics",
			wantError: true,
			want:      []string{"premium tier", "https://insights.linuxfoundation.org/docs/api/authentication"},
			wantCalls: []string{"/v1-alpha/organizations/acme/metrics"},
		},
		{
			name:      "404 with candidates on the project route",
			routes:    map[string]string{unknownProject: insightstest.ProjectNotFound},
			path:      "/projects/kuberntes",
			wantError: true,
			want:      []string{"Project not found", "k8s (Kubernetes), kuberay (KubeRay)"},
			wantCalls: []string{unknownProject},
		},
		{
			name:      "503 under an unknown slug looks the slug up for candidates",
			routes:    map[string]string{unknownEndpoint: insightstest.UpstreamUnavailable, unknownProject: insightstest.ProjectNotFound},
			path:      "/projects/kuberntes/contributors/active-contributors",
			params:    monthly,
			wantError: true,
			want:      []string{"k8s (Kubernetes), kuberay (KubeRay)", "Retry with one of these slugs"},
			wantCalls: []string{unknownEndpoint, unknownProject},
		},
		{
			name:      "503 under a known slug stays unavailable",
			routes:    map[string]string{knownEndpoint: insightstest.UpstreamUnavailable, "/v1-alpha/projects/kubernetes": insightstest.ProjectOK},
			path:      "/projects/kubernetes/contributors/active-contributors",
			params:    monthly,
			wantError: true,
			want:      []string{"temporarily unavailable"},
			wantCalls: []string{knownEndpoint, "/v1-alpha/projects/kubernetes"},
		},
		{
			name:      "429 with Retry-After",
			routes:    map[string]string{knownEndpoint: insightstest.RateLimited},
			path:      "/projects/kubernetes/contributors/active-contributors",
			params:    monthly,
			wantError: true,
			want:      []string{"rate limit", "Wait 1 second (Retry-After)", "one at a time"},
			wantCalls: []string{knownEndpoint},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newInsightsContract(t)
			for path, fixture := range tc.routes {
				c.worker.Respond(path, fixture)
			}
			args := map[string]any{"path": tc.path}
			if tc.params != nil {
				args["params"] = tc.params
			}

			text, isErr := callInsights(t, c.connect(t, aliceMCPToken), "query_lfx_insights", args)

			if isErr != tc.wantError {
				t.Fatalf("IsError = %v, want %v: %s", isErr, tc.wantError, text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("result does not contain %q:\n%s", want, text)
				}
			}
			var calls []string
			for _, r := range c.worker.Requests() {
				if r.Path != contractSpecPath {
					calls = append(calls, r.Path)
				}
			}
			if !slices.Equal(calls, tc.wantCalls) {
				t.Errorf("Worker calls %v, want %v", calls, tc.wantCalls)
			}
			if token := c.auth0.TokenFor(aliceMCPToken); token != "" && strings.Contains(text, token) {
				t.Errorf("the exchanged token reached the result: %s", text)
			}
		})
	}
}

func TestInsightsContract_CallersWithoutAPersonReachNothing(t *testing.T) {
	for name, bearer := range map[string]string{
		"machine account": machineMCPToken,
		"static API key":  apiKeyBearer,
	} {
		t.Run(name, func(t *testing.T) {
			c := newInsightsContract(t)
			session := c.connect(t, bearer)

			listed, err := session.ListTools(context.Background(), nil)
			if err != nil {
				t.Fatalf("tools/list: %v", err)
			}
			if len(listed.Tools) == 0 {
				t.Fatal("tools/list is empty; the caller should still see the default tools")
			}
			for _, tool := range listed.Tools {
				if slices.Contains(insightsTools, tool.Name) {
					t.Errorf("%s is listed", tool.Name)
				}
			}

			for _, tool := range insightsTools {
				res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"path": "/projects/kubernetes"}})
				if err == nil && !res.IsError {
					t.Errorf("%s answered: %+v", tool, res.Content)
				}
			}

			if n := len(c.auth0.Requests()); n != 0 {
				t.Errorf("Auth0 received %d requests, want none", n)
			}
			if n := c.worker.Calls(); n != 0 {
				t.Errorf("the Worker received %d requests, want none", n)
			}
		})
	}
}
