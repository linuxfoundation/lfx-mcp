// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// TestIsStaffClaimCaller pins the predicate behind the staff-claim-only
// tools: the lf_staff claim as a boolean true on a signed-in person's token,
// or no token at all on a server in stdio mode. A machine account is staff
// for IsStaffCaller and is not for this one, a static API key is neither,
// and no token on an HTTP server does not pass.
func TestIsStaffClaimCaller(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token *auth.TokenInfo
		stdio bool
		want  bool
	}{
		{"no token, stdio mode", nil, true, true},
		{"no token, HTTP server (no auth servers)", nil, false, false},
		{"lf_staff claim", &auth.TokenInfo{Extra: map[string]any{ClaimLFStaff: true}}, false, true},
		{"lf_staff claim false", &auth.TokenInfo{Extra: map[string]any{ClaimLFStaff: false}}, false, false},
		{"lf_staff claim as a string", &auth.TokenInfo{Extra: map[string]any{ClaimLFStaff: "true"}}, false, false},
		{"machine account", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false, false},
		{"machine account carrying the claim", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true, ClaimLFStaff: true}}, false, false},
		{"static API key", &auth.TokenInfo{Scopes: []string{ScopeRead, ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}}, false, false},
		{"static API key carrying the claim", &auth.TokenInfo{Scopes: []string{ScopeRead, ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true, ClaimLFStaff: true}}, false, false},
		{"plain reader", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}}, false, false},
		{"reader with nil Extra", &auth.TokenInfo{Scopes: []string{ScopeRead}}, false, false},
		// A token is judged by its claim in either mode: stdio widens
		// nothing for a caller that has one.
		{"plain reader, stdio flag set", &auth.TokenInfo{Scopes: []string{ScopeRead}}, true, false},
		{"machine account, stdio flag set", &auth.TokenInfo{Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsStaffClaimCaller(tc.token, tc.stdio); got != tc.want {
				t.Errorf("IsStaffClaimCaller = %v, want %v", got, tc.want)
			}
			if tc.want && !IsStaffCaller(tc.token) {
				t.Error("a staff-claim caller must also be a staff caller")
			}
		})
	}
}
