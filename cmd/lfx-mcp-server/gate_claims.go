// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"github.com/lestrrat-go/jwx/v2/jwt"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
)

// gateClaims are the custom claims newServer's registration gates read from
// TokenInfo.Extra. They are copied as-is so a non-boolean value fails the
// gate's type check instead of being coerced into a pass.
var gateClaims = []string{tools.ClaimLFStaff, tools.ClaimMCPBeta}

func copyGateClaims(token jwt.Token, extra map[string]any) {
	for _, name := range gateClaims {
		if value, ok := token.Get(name); ok {
			extra[name] = value
		}
	}
}
