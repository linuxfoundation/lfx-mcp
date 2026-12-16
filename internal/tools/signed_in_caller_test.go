// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

func TestIsSignedInPersonCaller(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token *auth.TokenInfo
		want  bool
	}{
		{"no token", nil, false},
		{"plain reader", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}}, true},
		{"reader with nil Extra", &auth.TokenInfo{Scopes: []string{ScopeRead}}, true},
		{"lf_staff", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{ClaimLFStaff: true}}, true},
		{"machine account", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false},
		{"machine account with lf_staff", &auth.TokenInfo{Scopes: []string{ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true, ClaimLFStaff: true}}, false},
		{"static API key", &auth.TokenInfo{Scopes: []string{ScopeRead, ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSignedInPersonCaller(tc.token); got != tc.want {
				t.Errorf("IsSignedInPersonCaller = %v, want %v", got, tc.want)
			}
		})
	}
}
