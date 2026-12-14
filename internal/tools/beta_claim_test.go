// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// TestIsMCPBetaCaller pins the predicate behind the beta-gated tools: the
// mcp_beta claim as a boolean true on a signed-in person's token. Unlike
// IsStaffClaimCaller, no token passes in any mode, and lf_staff alone is not
// enough.
func TestIsMCPBetaCaller(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token *auth.TokenInfo
		want  bool
	}{
		{"no token", nil, false},
		{"mcp_beta claim", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{ClaimMCPBeta: true}}, true},
		{"mcp_beta claim with lf_staff", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{ClaimMCPBeta: true, ClaimLFStaff: true}}, true},
		{"mcp_beta claim false", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{ClaimMCPBeta: false}}, false},
		{"mcp_beta claim as a string", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{ClaimMCPBeta: "true"}}, false},
		{"lf_staff without mcp_beta", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{ClaimLFStaff: true}}, false},
		{"machine account", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false},
		{"machine account carrying the claim", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true, ClaimMCPBeta: true}}, false},
		{"static API key", &auth.TokenInfo{Scopes: []string{ScopeRead, ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}}, false},
		{"static API key carrying the claim", &auth.TokenInfo{Scopes: []string{ScopeRead, ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true, ClaimMCPBeta: true}}, false},
		{"plain reader", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}}, false},
		{"reader with nil Extra", &auth.TokenInfo{Scopes: []string{ScopeRead}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsMCPBetaCaller(tc.token); got != tc.want {
				t.Errorf("IsMCPBetaCaller = %v, want %v", got, tc.want)
			}
		})
	}
}
