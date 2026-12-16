// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// insightsProjectPath is the project route for slug. Insights requires only a
// nonempty slug, so the slug is escaped as one path segment rather than held
// to a format of its own; what still cannot be one segment of /projects/{slug}
// (empty, a dot segment, a separator, a control character) is refused by the
// same checks a query_lfx_insights path passes.
func insightsProjectPath(slug string) (string, bool) {
	path := "/projects/" + url.PathEscape(slug)
	segments, err := insightsPathSegments(path)
	if err != nil || len(segments) != 2 || segments[1] != slug {
		return "", false
	}
	return path, true
}

type insightsProject struct {
	Slug     string
	Name     string
	SourceID string
}

// resolveInsightsProject looks a slug up on the Insights project route.
// unknown is true when Insights has no project with that slug; failure then
// lists the close candidates Insights suggests. It never retries with a
// candidate: a candidate is a guess, and the model, or the user, picks it.
func resolveInsightsProject(ctx context.Context, logger *slog.Logger, client *serviceapi.Client, slug string) (project *insightsProject, unknown bool, failure *mcp.CallToolResult) {
	path, ok := insightsProjectPath(slug)
	if !ok {
		return nil, false, errorResult("Not a valid LFX Insights project slug: use the slug as Insights shows it, such as kubernetes.")
	}

	resp, err := client.GetResponseLimit(ctx, path, nil, insightsMaxReadBytes)
	if failure := insightsErrorResult(ctx, logger, path, resp, err); failure != nil {
		return nil, resp != nil && resp.StatusCode == http.StatusNotFound, failure
	}

	var body struct {
		Slug     string  `json:"slug"`
		Name     string  `json:"name"`
		SourceID *string `json:"sourceId"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil || body.Slug == "" {
		logger.WarnContext(ctx, "insights API returned an unreadable project", "path", path, "error", err)
		return nil, false, errorResult(insightsUnavailableMessage)
	}
	project = &insightsProject{Slug: body.Slug, Name: body.Name}
	if body.SourceID != nil {
		project.SourceID = *body.SourceID
	}
	return project, false, nil
}

// insightsUnknownProjectFailure checks, after a project endpoint failed,
// whether its slug is unknown. Only GET /projects/{slug} answers an unknown
// slug with candidates: the endpoints below it have no project check, and a
// warehouse query for a missing project comes back as 503
// upstream_unavailable. Looking the slug up only after a 404 or 503 keeps
// successful queries at one call against the per-user rate limit. It returns
// nil when the slug is known, or when the lookup can't tell, so the caller
// keeps the endpoint's own error.
func insightsUnknownProjectFailure(ctx context.Context, logger *slog.Logger, client *serviceapi.Client, route *insightsRoute, pathValues map[string]string, resp *serviceapi.Response) *mcp.CallToolResult {
	if resp == nil || (resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable) {
		return nil
	}
	if len(route.segments) < 3 || route.segments[0].literal != "projects" || route.segments[1].param != "slug" {
		return nil
	}
	_, unknown, failure := resolveInsightsProject(ctx, logger, client, pathValues["slug"])
	if !unknown {
		return nil
	}
	return failure
}
