// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const insightsTierDocsURL = "https://insights.linuxfoundation.org/docs/api/authentication#what-determines-your-rate-limit"

const insightsUnavailableMessage = "LFX Insights is temporarily unavailable. Try again later."

type insightsErrorBody struct {
	Code       string              `json:"code"`
	Message    string              `json:"message"`
	Candidates []insightsCandidate `json:"candidates"`
}

type insightsCandidate struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// insightsErrorResult maps an Insights API response to a tool error, or
// returns nil when the call succeeded. It never retries: pods are stateless,
// and a request sleeping on Retry-After would hold one for nothing. The lfxv2
// rule that turns 404 into access denied does not apply, because Insights
// answers 404 only for things that don't exist.
func insightsErrorResult(ctx context.Context, logger *slog.Logger, path string, resp *serviceapi.Response, err error) *mcp.CallToolResult {
	if errors.Is(err, lfxv2.ErrNoUserToken) {
		return errorResult("LFX Insights data is only available to a signed-in LFX user. Sign in to the LFX MCP with your LFID; API keys, service accounts and local stdio mode can't reach Insights.")
	}
	succeeded := resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300
	// A body that fails to read still leaves the status and headers, and a
	// 401 or a 429's Retry-After matters more than the lost body.
	if err != nil && (resp == nil || succeeded) {
		logger.WarnContext(ctx, "insights API request failed", "path", path, "error", err)
		return errorResult(insightsUnavailableMessage)
	}
	if succeeded {
		return nil
	}

	// Bodies that aren't JSON, such as an edge proxy's HTML error page, leave
	// body empty and are mapped by status alone.
	var body insightsErrorBody
	_ = json.Unmarshal(resp.Body, &body)

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		// The token was just exchanged for this user, so a 401 points at the
		// MCP's Auth0 client or the Worker's allow-list, not at the caller.
		logger.ErrorContext(ctx, "insights API rejected the exchanged token", "path", path, "status", resp.StatusCode, "code", body.Code)
		return errorResult("LFX Insights rejected this request as unauthorized. It has been logged for the LFX MCP team; retrying won't help.")

	case resp.StatusCode == http.StatusForbidden && body.Code == "tier_forbidden":
		return errorResult("This LFX Insights data needs an LFX membership (the premium tier), and the signed-in user's organization doesn't have one. Tiers are explained at " + insightsTierDocsURL + ".")

	case resp.StatusCode == http.StatusNotFound:
		return errorResult(insightsNotFoundMessage(body))

	case resp.StatusCode == http.StatusTooManyRequests:
		return errorResult("The LFX Insights rate limit was hit. " + insightsRetryAfterAdvice(resp.Header.Get("Retry-After")) + ", then make Insights calls one at a time, not in parallel: the limit is per user per second.")

	case resp.StatusCode >= 500:
		logger.WarnContext(ctx, "insights API unavailable", "path", path, "status", resp.StatusCode, "code", body.Code)
		return errorResult(insightsUnavailableMessage)

	default:
		return errorResult(insightsStatusMessage(resp.StatusCode, body))
	}
}

func insightsNotFoundMessage(body insightsErrorBody) string {
	msg := "Not found in LFX Insights"
	if body.Message != "" {
		msg += ": " + body.Message
	}
	msg += "."

	// candidates is set only by the project route, as a possibly empty list,
	// so nil means a 404 that has nothing to suggest.
	if body.Candidates == nil {
		return msg
	}
	if len(body.Candidates) == 0 {
		return msg + " No project has a close slug."
	}
	matches := make([]string, len(body.Candidates))
	for i, c := range body.Candidates {
		matches[i] = fmt.Sprintf("%s (%s)", c.Slug, c.Name)
	}
	return msg + " Close matches, closest first: " + strings.Join(matches, ", ") + ". Retry with one of these slugs."
}

func insightsRetryAfterAdvice(retryAfter string) string {
	seconds, err := strconv.Atoi(strings.TrimSpace(retryAfter))
	switch {
	case err != nil || seconds < 0:
		return "Wait a few seconds"
	case seconds == 1:
		return "Wait 1 second (Retry-After)"
	default:
		return fmt.Sprintf("Wait %d seconds (Retry-After)", seconds)
	}
}

func insightsStatusMessage(status int, body insightsErrorBody) string {
	msg := fmt.Sprintf("LFX Insights returned HTTP %d", status)
	if body.Code != "" {
		msg += " (" + body.Code + ")"
	}
	if body.Message != "" {
		msg += ": " + body.Message
	}
	return msg + "."
}
