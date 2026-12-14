// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"reflect"
	"testing"

	"github.com/lestrrat-go/jwx/v2/jwt"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
)

// TestCopyGateClaims pins that the registration gates see the verified
// token's lf_staff and mcp_beta claims exactly as Auth0 set them, and see
// no claim the token does not carry.
func TestCopyGateClaims(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims map[string]any
		want   map[string]any
	}{
		{"no gate claims", map[string]any{"sub": "auth0|reader"}, map[string]any{}},
		{"lf_staff only", map[string]any{tools.ClaimLFStaff: true}, map[string]any{tools.ClaimLFStaff: true}},
		{"mcp_beta only", map[string]any{tools.ClaimMCPBeta: true}, map[string]any{tools.ClaimMCPBeta: true}},
		{"both", map[string]any{tools.ClaimLFStaff: true, tools.ClaimMCPBeta: true}, map[string]any{tools.ClaimLFStaff: true, tools.ClaimMCPBeta: true}},
		{"mcp_beta false is kept false", map[string]any{tools.ClaimMCPBeta: false}, map[string]any{tools.ClaimMCPBeta: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := jwt.New()
			for name, value := range tc.claims {
				if err := token.Set(name, value); err != nil {
					t.Fatalf("set %s: %v", name, err)
				}
			}
			extra := map[string]any{}
			copyGateClaims(token, extra)
			if !reflect.DeepEqual(extra, tc.want) {
				t.Errorf("extra = %v, want %v", extra, tc.want)
			}
		})
	}
}
