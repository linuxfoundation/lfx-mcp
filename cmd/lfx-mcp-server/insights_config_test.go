// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

type insightsStubs struct {
	auth0Calls  atomic.Int32
	workerCalls atomic.Int32
	lastAuth    atomic.Value
	lastPath    atomic.Value
	cfg         Config
}

func newInsightsStubs(t *testing.T) *insightsStubs {
	t.Helper()
	stubs := &insightsStubs{}

	auth0 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		stubs.auth0Calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(lfxv2.TokenExchangeResponse{
			AccessToken: "insights-user-token",
			TokenType:   "Bearer",
			ExpiresIn:   3600,
		})
	}))
	t.Cleanup(auth0.Close)

	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stubs.workerCalls.Add(1)
		stubs.lastAuth.Store(r.Header.Get("Authorization"))
		stubs.lastPath.Store(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"slug":"kubernetes"}`))
	}))
	t.Cleanup(worker.Close)

	stubs.cfg = Config{
		Mode:                "http",
		TokenEndpoint:       auth0.URL,
		ClientID:            "mcp-client",
		ClientSecret:        "mcp-secret",
		InsightsAPIURL:      worker.URL + "/",
		InsightsAPIAudience: "https://insights.example/api",
	}
	return stubs
}

func TestNewInsightsConfigNotConfigured(t *testing.T) {
	insights, err := newInsightsConfig(Config{Mode: "http"}, nil)
	if err != nil {
		t.Fatalf("newInsightsConfig: %v", err)
	}
	if insights != nil {
		t.Errorf("insights config = %+v, want nil when the Insights API is not configured", insights)
	}
}

func TestInsightsClientSendsExchangedToken(t *testing.T) {
	stubs := newInsightsStubs(t)
	insights, err := newInsightsConfig(stubs.cfg, nil)
	if err != nil {
		t.Fatalf("newInsightsConfig: %v", err)
	}
	if insights == nil || insights.Client == nil {
		t.Fatalf("insights config = %+v, want a client", insights)
	}

	ctx := lfxv2.WithMCPToken(context.Background(), "signed-in-user-mcp-token")
	body, status, err := insights.Client.Get(ctx, "/projects/kubernetes", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if status != http.StatusOK || string(body) != `{"slug":"kubernetes"}` {
		t.Errorf("Get = %d %s, want 200 with the Worker's body", status, body)
	}
	if got := stubs.lastAuth.Load(); got != "Bearer insights-user-token" {
		t.Errorf("Authorization = %q, want the exchanged Insights token", got)
	}
	if got := stubs.lastPath.Load(); got != "/v1-alpha/projects/kubernetes" {
		t.Errorf("path = %q, want /v1-alpha/projects/kubernetes", got)
	}
}

func TestInsightsClientRefusesCallersWithoutUser(t *testing.T) {
	apiKeyToken, err := lfxv2.ExtractMCPToken(&auth.TokenInfo{Extra: map[string]any{"api_key_auth": true}})
	if err != nil {
		t.Fatalf("ExtractMCPToken: %v", err)
	}

	cases := []struct {
		name string
		ctx  context.Context
	}{
		{name: "no MCP token", ctx: context.Background()},
		{name: "static API key", ctx: lfxv2.WithMCPToken(context.Background(), apiKeyToken)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubs := newInsightsStubs(t)
			insights, err := newInsightsConfig(stubs.cfg, nil)
			if err != nil {
				t.Fatalf("newInsightsConfig: %v", err)
			}

			_, _, err = insights.Client.Get(tc.ctx, "/projects/kubernetes", nil)
			if !errors.Is(err, lfxv2.ErrNoUserToken) {
				t.Errorf("Get error = %v, want ErrNoUserToken", err)
			}
			if n := stubs.auth0Calls.Load(); n != 0 {
				t.Errorf("Auth0 called %d times, want none", n)
			}
			if n := stubs.workerCalls.Load(); n != 0 {
				t.Errorf("Worker called %d times, want none", n)
			}
		})
	}
}

func TestNewInsightsTokenSource(t *testing.T) {
	configured := Config{
		Mode:                "http",
		TokenEndpoint:       "https://auth.example/oauth/token",
		ClientID:            "mcp-client",
		ClientSecret:        "mcp-secret",
		InsightsAPIURL:      "https://insights.example/api",
		InsightsAPIAudience: "https://insights.example/api",
	}

	without := func(edit func(*Config)) Config {
		cfg := configured
		edit(&cfg)
		return cfg
	}

	cases := []struct {
		name       string
		cfg        Config
		wantSource bool
		wantErr    bool
	}{
		{name: "fully configured HTTP server", cfg: configured, wantSource: true},
		{name: "stdio never exchanges", cfg: without(func(c *Config) { c.Mode = "stdio" })},
		{name: "stdio with a local token", cfg: without(func(c *Config) { c.Mode = "stdio"; c.InsightsToken = testInsightsPAT }), wantSource: true},
		{name: "HTTP with a local token", cfg: without(func(c *Config) { c.InsightsToken = testInsightsPAT }), wantErr: true},
		{name: "no Insights URL", cfg: without(func(c *Config) { c.InsightsAPIURL = "" })},
		{name: "no Insights audience", cfg: without(func(c *Config) { c.InsightsAPIAudience = "" })},
		{name: "no token endpoint", cfg: without(func(c *Config) { c.TokenEndpoint = "" }), wantErr: true},
		{name: "no client ID", cfg: without(func(c *Config) { c.ClientID = "" }), wantErr: true},
		{name: "no client credential", cfg: without(func(c *Config) { c.ClientSecret = "" }), wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, err := newInsightsTokenSource(tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if (src != nil) != tc.wantSource {
				t.Errorf("token source = %v, want one: %v", src, tc.wantSource)
			}
		})
	}
}

const testInsightsPAT = "lfi_test-personal-access-token"

func TestValidateInsightsToken(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "no token", cfg: Config{Mode: "http"}},
		{name: "stdio", cfg: Config{Mode: "stdio", InsightsAPIURL: "https://insights.example", InsightsToken: testInsightsPAT}},
		{name: "HTTP", cfg: Config{Mode: "http", InsightsAPIURL: "https://insights.example", InsightsToken: testInsightsPAT}, wantErr: true},
		{name: "stdio without API URL", cfg: Config{Mode: "stdio", InsightsToken: testInsightsPAT}, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateInsightsToken(tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), testInsightsPAT) {
				t.Errorf("error reveals the token: %v", err)
			}
		})
	}
}

func localInsightsConfig(stubs *insightsStubs) Config {
	cfg := stubs.cfg
	cfg.Mode = "stdio"
	cfg.InsightsAPIAudience = ""
	cfg.InsightsToken = testInsightsPAT
	return cfg
}

func TestInsightsClientSendsLocalTokenAsIs(t *testing.T) {
	stubs := newInsightsStubs(t)
	insights, err := newInsightsConfig(localInsightsConfig(stubs), nil)
	if err != nil {
		t.Fatalf("newInsightsConfig: %v", err)
	}
	if insights == nil || !insights.LocalToken {
		t.Fatalf("insights config = %+v, want a client marked LocalToken", insights)
	}

	if _, _, err := insights.Client.Get(context.Background(), "/projects/kubernetes", nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got := stubs.lastAuth.Load(); got != "Bearer "+testInsightsPAT {
		t.Errorf("Authorization = %q, want the personal access token as-is", got)
	}
	if n := stubs.auth0Calls.Load(); n != 0 {
		t.Errorf("Auth0 called %d times, want none", n)
	}
}

func TestInsightsLocalTokenNeverLogged(t *testing.T) {
	stubs := newInsightsStubs(t)
	var logs bytes.Buffer
	debugLogger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	insights, err := newInsightsConfig(localInsightsConfig(stubs), debugLogger)
	if err != nil {
		t.Fatalf("newInsightsConfig: %v", err)
	}
	if _, _, err := insights.Client.Get(context.Background(), "/projects/kubernetes", nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	debugLogger.Info("insights config", "config", insights)

	if logs.Len() == 0 {
		t.Fatal("nothing logged; the test would pass vacuously")
	}
	if strings.Contains(logs.String(), testInsightsPAT) {
		t.Errorf("logs reveal the token:\n%s", logs.String())
	}
}
