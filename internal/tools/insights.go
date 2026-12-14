// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
)

// InsightsConfig holds configuration shared by the LFX Insights tools.
type InsightsConfig struct {
	APIURL string
	// TokenSource yields the signed-in caller's Insights-audience token. It
	// refuses stdio, API-key and M2M callers (ADR-0027).
	TokenSource serviceapi.TokenSource
}

var insightsConfig *InsightsConfig

// SetInsightsConfig sets the configuration for the LFX Insights tools.
func SetInsightsConfig(cfg *InsightsConfig) {
	insightsConfig = cfg
}
