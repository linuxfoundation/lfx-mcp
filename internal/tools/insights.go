// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// InsightsConfig holds configuration shared by the LFX Insights tools.
type InsightsConfig struct {
	APIURL string
	// Client calls the versioned Insights API as the signed-in caller. It
	// refuses stdio, API-key and M2M callers before sending anything
	// (ADR-0027), unless LocalToken is set.
	Client *serviceapi.Client
	// LocalToken is true when Client sends a developer's personal access
	// token on every call (insights_token, stdio mode only). The stdio caller
	// has no MCP token, so this is what lets the tools register for it.
	LocalToken bool
}

var insightsConfig *InsightsConfig

// SetInsightsConfig sets the configuration for the LFX Insights tools.
func SetInsightsConfig(cfg *InsightsConfig) {
	insightsConfig = cfg
}

// IsInsightsLocalCaller reports whether a caller without an MCP token may use
// the Insights tools. That holds only when insights_token is set, which the
// server accepts in stdio mode alone, so an unauthenticated HTTP caller never
// gets through.
func IsInsightsLocalCaller(callerToken *auth.TokenInfo) bool {
	return callerToken == nil && insightsConfig != nil && insightsConfig.LocalToken
}
