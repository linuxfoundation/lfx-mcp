// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// InsightsConfigured reports whether the Insights tools have an API client to
// call. newServer registers them only then, so a server without the Insights
// API lists no tool that could only answer "not configured".
func InsightsConfigured() bool {
	return insightsConfig != nil && insightsConfig.Client != nil
}

// SetInsightsConfig sets the configuration for the LFX Insights tools.
func SetInsightsConfig(cfg *InsightsConfig) {
	if cfg != nil && cfg.specs == nil {
		cfg.specs = &insightsSpecCache{}
	}
	insightsConfig = cfg
}

// insightsCallContext attaches the caller's MCP token to ctx, because the
// Insights client's lfxv2.UserTokenSource exchanges only the token it finds
// there. A request without one (stdio, no TokenInfo) keeps ctx as it is, and
// the token source then refuses it with lfxv2.ErrNoUserToken, as it does an
// API-key caller.
func insightsCallContext(ctx context.Context, req *mcp.CallToolRequest) context.Context {
	if req == nil || req.Extra == nil {
		return ctx
	}
	token, err := lfxv2.ExtractMCPToken(req.Extra.TokenInfo)
	if err != nil {
		return ctx
	}
	return lfxv2.WithMCPToken(ctx, token)
}
