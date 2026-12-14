// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"reflect"
	"slices"
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// insightsTools are the tools newServer registers only for a caller that
// tools.IsMCPBetaCaller admits, with a read or manage scope, on a server with
// the Insights API configured.
var insightsTools = []string{
	"query_lfx_insights",
	"explore_lfx_insights",
}

// insightsGateCases is every kind of caller newServer can be handed, with
// whether the Insights tools must be listed for it. explore_lfx_insights
// serves a cached spec without asking upstream who the caller is, so the
// registration gate is the only thing keeping it from a caller with no
// signed-in person behind it.
var insightsGateCases = []struct {
	name  string
	mode  string
	token *auth.TokenInfo
	want  bool
}{
	{"no token, stdio mode", "stdio", nil, false},
	{"no token on an HTTP server (no auth servers)", "http", nil, false},
	{"no token, mode not set", "", nil, false},
	{"mcp_beta with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimMCPBeta: true}}, true},
	{"mcp_beta with manage", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeManage}, Extra: map[string]any{tools.ClaimMCPBeta: true}}, true},
	{"mcp_beta and lf_staff with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimMCPBeta: true, tools.ClaimLFStaff: true}}, true},
	{"mcp_beta without a read or manage scope", "http", &auth.TokenInfo{Scopes: []string{}, Extra: map[string]any{tools.ClaimMCPBeta: true}}, false},
	{"mcp_beta claim false", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimMCPBeta: false}}, false},
	{"mcp_beta claim as a string", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimMCPBeta: "true"}}, false},
	{"lf_staff without mcp_beta", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true}}, false},
	{"plain reader", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}}, false},
	{"plain manager", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}}, false},
	{"machine account with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false},
	{"machine account carrying mcp_beta", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true, tools.ClaimMCPBeta: true}}, false},
	{"static API key", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}}, false},
	{"static API key carrying mcp_beta", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true, tools.ClaimMCPBeta: true}}, false},
}

var betaReader = &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x", tools.ClaimMCPBeta: true}}

func withInsightsConfigured(t *testing.T) {
	t.Helper()
	cfg, err := newInsightsConfig(newInsightsStubs(t).cfg, nil)
	if err != nil || cfg == nil {
		t.Fatalf("newInsightsConfig = %v, %v", cfg, err)
	}
	tools.SetInsightsConfig(cfg)
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })
}

func TestInsightsToolsAreNeverDefault(t *testing.T) {
	for _, name := range insightsTools {
		if slices.Contains(defaultTools, name) {
			t.Errorf("%s must never be in defaultTools", name)
		}
	}
}

// TestNewServer_InsightsToolsAreBetaClaimOnly pins the gate in both
// terminology modes: the tools are listed for a signed-in person with the
// mcp_beta claim and a read or manage scope, and for no other caller.
func TestNewServer_InsightsToolsAreBetaClaimOnly(t *testing.T) {
	withInsightsConfigured(t)
	for _, groups := range []bool{false, true} {
		for _, tc := range insightsGateCases {
			listed := listedToolsForConfig(t, Config{Mode: tc.mode, Tools: insightsTools, CommitteesAsGroups: groups}, tc.token)
			for _, name := range insightsTools {
				if listed[name] != tc.want {
					t.Errorf("groups=%v, %s: %s listed = %v, want %v", groups, tc.name, name, listed[name], tc.want)
				}
			}
			if !tc.want && len(listed) != 0 {
				t.Errorf("groups=%v, %s: want nothing listed, got %v", groups, tc.name, listed)
			}
		}
	}
}

func TestNewServer_InsightsToolsNeedTheAPIConfigured(t *testing.T) {
	tools.SetInsightsConfig(nil)
	if listed := listedToolsForConfig(t, Config{Mode: "http", Tools: insightsTools}, betaReader); len(listed) != 0 {
		t.Errorf("Insights API not configured: want nothing listed, got %v", listed)
	}
	tools.SetInsightsConfig(&tools.InsightsConfig{APIURL: "https://insights.example"})
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })
	if listed := listedToolsForConfig(t, Config{Mode: "http", Tools: insightsTools}, betaReader); len(listed) != 0 {
		t.Errorf("Insights config without a client: want nothing listed, got %v", listed)
	}
}

func TestNewServer_InsightsToolsAreEnabledByName(t *testing.T) {
	withInsightsConfigured(t)
	for _, name := range insightsTools {
		listed := listedToolsForConfig(t, Config{Mode: "http", Tools: []string{name}}, betaReader)
		if want := map[string]bool{name: true}; !reflect.DeepEqual(listed, want) {
			t.Errorf("enabling only %s: listed %v, want %v", name, listed, want)
		}
	}
	if listed := listedToolsForConfig(t, Config{Mode: "http", Tools: defaultTools}, betaReader); listed["query_lfx_insights"] || listed["explore_lfx_insights"] {
		t.Errorf("default tools list an Insights tool: %v", listed)
	}
}

// TestNewServer_InsightsToolsChangeNoOtherListing pins that, for every
// caller, enabling the Insights tools adds at most those two tools and
// leaves every other tool's listing byte for byte as it was.
func TestNewServer_InsightsToolsChangeNoOtherListing(t *testing.T) {
	withInsightsConfigured(t)
	all := slices.Concat(defaultTools, staffOnlyTools)
	for _, tc := range insightsGateCases {
		with := listedToolJSONForConfig(t, Config{Mode: tc.mode, Tools: slices.Concat(all, insightsTools)}, tc.token)
		without := listedToolJSONForConfig(t, Config{Mode: tc.mode, Tools: all}, tc.token)
		for _, name := range insightsTools {
			if _, listed := with[name]; listed != tc.want {
				t.Errorf("%s: %s listed = %v, want %v", tc.name, name, listed, tc.want)
			}
			delete(with, name)
		}
		if !reflect.DeepEqual(with, without) {
			t.Errorf("%s: enabling the Insights tools changed another tool's listing", tc.name)
		}
	}
}
