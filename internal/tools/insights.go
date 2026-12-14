// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
)

// InsightsAPIVersionPath stays on /v1-alpha until the Insights API ships /v1
// and announces the move with Deprecation and Sunset headers. The OpenAPI
// spec lists its paths under it, so the client's base URL and the spec's
// paths must agree on it.
const InsightsAPIVersionPath = "/v1-alpha"

// InsightsConfig holds configuration shared by the LFX Insights tools.
type InsightsConfig struct {
	APIURL string
	// Client calls the versioned Insights API as the signed-in caller. It
	// refuses stdio, API-key and M2M callers before sending anything
	// (ADR-0027).
	Client *serviceapi.Client

	specs *insightsSpecCache
}

var insightsConfig *InsightsConfig

// SetInsightsConfig sets the configuration for the LFX Insights tools.
func SetInsightsConfig(cfg *InsightsConfig) {
	if cfg != nil && cfg.specs == nil {
		cfg.specs = &insightsSpecCache{}
	}
	insightsConfig = cfg
}
