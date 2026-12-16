// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var guidanceTools = []string{"read_lfx_semantic_layer_guidance", "read_lfx_standard_metrics_guidance"}

// guidanceTexts calls every guidance tool the server lists and returns each
// result's text by tool name.
func guidanceTexts(t *testing.T, cfg Config, token *auth.TokenInfo, suites map[string]bool) map[string]string {
	t.Helper()
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	server := newServerWithSuites(cfg, "test", token, suites)
	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect failed: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	texts := map[string]string{}
	for _, tool := range list.Tools {
		if !strings.HasPrefix(tool.Name, "read_lfx_") {
			continue
		}
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("calling %s: %v", tool.Name, err)
		}
		texts[tool.Name] = res.Content[0].(*mcp.TextContent).Text
	}
	return texts
}

// TestNewServer_GuidanceRoutesToInsightsOnlyWhenListed: the guidance sends
// the model to query_lfx_insights only on a server that lists it, so a staff
// caller who has not selected the insights-tools suite, or whose token has
// no signed-in person behind it, reads the guidance as before.
func TestNewServer_GuidanceRoutesToInsightsOnlyWhenListed(t *testing.T) {
	staff := &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true}}
	staffMachine := &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true, tools.ClaimLFStaff: true}}
	insightsTools := []string{"query_lfx_insights", "explore_lfx_insights"}
	withGuidance := func(extra ...string) Config {
		return Config{Mode: "http", Tools: append(append([]string{}, guidanceTools...), extra...)}
	}

	cases := []struct {
		name        string
		configured  bool
		cfg         Config
		token       *auth.TokenInfo
		suites      map[string]bool
		wantRouting bool
	}{
		{"staff, suite selected", true, withGuidance(insightsTools...), staff, insightsSuite, true},
		{"staff, no suite", true, withGuidance(insightsTools...), staff, nil, false},
		{"staff, suite selected, Insights API not configured", false, withGuidance(insightsTools...), staff, insightsSuite, false},
		{"staff, suite selected, only explore enabled", true, withGuidance("explore_lfx_insights"), staff, insightsSuite, false},
		{"staff, suite selected, only query enabled", true, withGuidance("query_lfx_insights"), staff, insightsSuite, true},
		{"staff machine account, suite selected", true, withGuidance(insightsTools...), staffMachine, insightsSuite, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.configured {
				withInsightsConfigured(t)
			}
			texts := guidanceTexts(t, tc.cfg, tc.token, tc.suites)
			if len(texts) != len(guidanceTools) {
				t.Fatalf("listed guidance tools %v, want %v", texts, guidanceTools)
			}
			for name, text := range texts {
				routed := strings.Contains(text, "query_lfx_insights")
				if routed != tc.wantRouting {
					t.Errorf("%s routes to query_lfx_insights = %v, want %v", name, routed, tc.wantRouting)
				}
				if !tc.wantRouting && strings.Contains(text, "Insights") {
					t.Errorf("%s names Insights on a server that does not list query_lfx_insights", name)
				}
				if !slices.Contains(tc.cfg.Tools, "explore_lfx_insights") && strings.Contains(text, "explore_lfx_insights") {
					t.Errorf("%s names explore_lfx_insights on a server that does not list it", name)
				}
			}
		})
	}
}

// TestNewServer_GuidanceRoutesToInsightsInStdioWithLocalToken covers the
// local development path: a stdio server with the developer's own
// insights_token routes to Insights only when its suites setting selects
// insights-tools, the same rule as an HTTP request.
func TestNewServer_GuidanceRoutesToInsightsInStdioWithLocalToken(t *testing.T) {
	cfg, err := newInsightsConfig(localInsightsConfig(newInsightsStubs(t)), nil)
	if err != nil || cfg == nil {
		t.Fatalf("newInsightsConfig = %v, %v", cfg, err)
	}
	tools.SetInsightsConfig(cfg)
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })

	enabled := append(append([]string{}, guidanceTools...), insightsTools...)
	for _, tc := range []struct {
		name        string
		suites      []string
		wantRouting bool
	}{
		{"suites setting selects insights-tools", []string{tools.SuiteInsightsTools}, true},
		{"no suites setting", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdio := Config{Mode: "stdio", Tools: enabled, Suites: tc.suites}
			texts := guidanceTexts(t, stdio, nil, stdioSuites(stdio))
			if len(texts) != len(guidanceTools) {
				t.Fatalf("listed guidance tools %v, want %v", texts, guidanceTools)
			}
			for name, text := range texts {
				if routed := strings.Contains(text, "query_lfx_insights"); routed != tc.wantRouting {
					t.Errorf("%s routes to query_lfx_insights = %v, want %v", name, routed, tc.wantRouting)
				}
			}
		})
	}
}
