// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main is the entry point for the LFX MCP server.
package main

import (
	"slices"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// TestExploreLFXInsightsIsNotServedYet pins that the tool ships inactive, like
// query_lfx_insights: the test-group gate (lfx-cdp-insights-ops#1439) is what
// registers it, so until then no caller lists it, even with it named in the
// enabled tools.
func TestExploreLFXInsightsIsNotServedYet(t *testing.T) {
	if slices.Contains(defaultTools, "explore_lfx_insights") {
		t.Error("explore_lfx_insights must never be in defaultTools")
	}
	callers := map[string]*auth.TokenInfo{
		"stdio":    nil,
		"reader":   {Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}},
		"lf_staff": {Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "staff", tools.ClaimLFStaff: true}},
		"manager":  {Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{"raw_token": "x", "username": "manager"}},
	}
	for name, token := range callers {
		mode := "http"
		if token == nil {
			mode = "stdio"
		}
		listed := listedToolsForConfig(t, Config{Mode: mode, Tools: []string{"explore_lfx_insights"}}, token)
		if listed["explore_lfx_insights"] {
			t.Errorf("%s: explore_lfx_insights is listed before the test-group gate exists", name)
		}
	}
}
