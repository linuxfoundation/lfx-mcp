// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// insightsMaxResponseBytes keeps one result well inside what MCP clients pass
// to the model (Claude Code warns at 10,000 tokens and cuts at 25,000): 64 KiB
// of JSON is about 16,000 tokens.
const insightsMaxResponseBytes = 64 << 10

// insightsMaxReadBytes bounds what one call buffers from Insights, so a large
// reply, or several in parallel, cannot exhaust a pod shared by every caller.
// It is far above insightsMaxResponseBytes so most oversized replies still
// report their full size.
const insightsMaxReadBytes = 8 << 20

const (
	insightsDateLayout  = "2006-01-02"
	insightsStartParam  = "startDate"
	insightsEndParam    = "endDate"
	insightsEarliestDay = "2000-01-01"
)

const queryLFXInsightsDescription = `Run one GET endpoint of the LFX Insights API as the signed-in user and return its JSON. Find endpoints and their parameters with explore_lfx_insights first.

Which source: LF staff also see the LFX warehouse tools (query_lfx_standard_metrics, query_lfx_semantic_layer). When they are listed, they answer staff and internal questions first (memberships, foundations, Salesforce accounts, events, training); this API answers collections, Insights metrics such as the health score, projects as LFX Insights shows them, and what the warehouse tools cannot. Without them, this API is the only source. Say which concept an answer used: a collection is not a foundation, and an organization here is a CDP organization, not a Salesforce account.

path is the endpoint path with its parameters filled in, such as /projects/k8s/contributors/active-contributors or /projects. params holds query parameters, such as {"granularity": "monthly"}; a list sends a multi-value one, such as repos. A path or parameter the spec doesn't list is refused before any call.

Slugs can differ from names (Kubernetes is k8s). Metric endpoints answer an unknown slug with zeros or nulls, not an error: confirm it via /projects/{slug}, which suggests close slugs, or /projects with search.

Endpoints with a period always get explicit whole UTC days: start_date is inclusive and end_date is exclusive, the day after the last day counted. Without them the period is the 12 months before today; today is left out because its data is still arriving. Weekly buckets run Sunday to Saturday.

The result echoes the endpoint, its definition from the spec, the project or collection, the period and the parameters sent: state them with the answer, and take metric definitions from the definition. Responses over 64 KiB are cut: ask for a shorter period, a coarser granularity, fewer repos or a smaller pageSize.

Make calls one at a time: the rate limit is per user per second and shared with the user's own API tokens. Organization endpoints need an LFX membership (the premium tier).`

// QueryLFXInsightsArgs defines the input for query_lfx_insights.
type QueryLFXInsightsArgs struct {
	Path      string         `json:"path" jsonschema:"Endpoint path with its parameters filled in, as explore_lfx_insights lists it, such as /projects/k8s/contributors/active-contributors. No query string: put query parameters in params. (required)"`
	Params    map[string]any `json:"params,omitempty" jsonschema:"Query parameters the endpoint lists, by name, such as {\"granularity\": \"monthly\"}. A list sends a parameter that takes several values, such as repos. The period goes in start_date and end_date, not here."`
	StartDate string         `json:"start_date,omitempty" jsonschema:"First day of the period, YYYY-MM-DD in UTC, inclusive. Only for endpoints with a period. Default: 12 months before end_date."`
	EndDate   string         `json:"end_date,omitempty" jsonschema:"Day after the last day of the period, YYYY-MM-DD in UTC: exclusive, so 2026-01-01 ends the period on 2025-12-31. At most tomorrow, to take in today so far. Only for endpoints with a period. Default: today."`
}

type insightsWindow struct {
	StartDate        string `json:"startDate"`
	EndDate          string `json:"endDate"`
	EndDateExclusive bool   `json:"endDateExclusive"`
}

type insightsQueryResult struct {
	Endpoint      string            `json:"endpoint"`
	Summary       string            `json:"summary,omitempty"`
	Definition    string            `json:"definition,omitempty"`
	Project       map[string]string `json:"project,omitempty"`
	Collection    map[string]string `json:"collection,omitempty"`
	Organization  map[string]string `json:"organization,omitempty"`
	PathParams    map[string]string `json:"pathParams,omitempty"`
	Window        *insightsWindow   `json:"window,omitempty"`
	Params        map[string]any    `json:"params,omitempty"`
	ResponseBytes int               `json:"responseBytes"`
	Data          json.RawMessage   `json:"data,omitempty"`
	Truncated     bool              `json:"truncated,omitempty"`
	PartialData   string            `json:"partialData,omitempty"`
	Note          string            `json:"note,omitempty"`
}

// RegisterQueryLFXInsights registers the query_lfx_insights tool.
func RegisterQueryLFXInsights(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "query_lfx_insights",
		Description: queryLFXInsightsDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:        "Query LFX Insights",
			ReadOnlyHint: true,
		},
	}, handleQueryLFXInsights)
}

func handleQueryLFXInsights(ctx context.Context, req *mcp.CallToolRequest, args QueryLFXInsightsArgs) (*mcp.CallToolResult, any, error) {
	ctx = insightsCallContext(ctx, req)
	logger := newToolLogger(ctx, req)

	cfg := insightsConfig
	if cfg == nil || cfg.Client == nil {
		return errorResult("LFX Insights is not configured on this server."), nil, nil
	}
	if strings.TrimSpace(args.Path) == "" {
		return errorResult("path is required: the endpoint path, such as /projects/k8s. Find endpoints with explore_lfx_insights."), nil, nil
	}
	if strings.Contains(args.Path, "?") {
		return errorResult("Put query parameters in params, not in path."), nil, nil
	}

	segments, err := insightsPathSegments(args.Path)
	if err != nil {
		return errorResult(insightsNotAnEndpoint(args.Path, err.Error())), nil, nil
	}

	spec, failure := cfg.specs.get(ctx, logger, cfg.Client)
	if failure != nil {
		return failure, nil, nil
	}
	route, pathValues := spec.match(segments)
	if route == nil {
		return errorResult(insightsNotAnEndpoint(args.Path, "the API's OpenAPI spec lists no GET endpoint with this path")), nil, nil
	}
	endpoint := "GET " + route.template

	for name, value := range pathValues {
		if _, err := route.pathParams[name].Schema.value(value); err != nil {
			return errorResult(fmt.Sprintf("Path parameter %q of %s %s.", name, endpoint, err)), nil, nil
		}
	}

	query, sent, msg := insightsQuery(route, endpoint, args.Params)
	if msg != "" {
		return errorResult(msg), nil, nil
	}
	window, msg := insightsQueryWindow(route, endpoint, args.StartDate, args.EndDate)
	if msg != "" {
		return errorResult(msg), nil, nil
	}
	if window != nil {
		query.Set(insightsStartParam, window.StartDate)
		query.Set(insightsEndParam, window.EndDate)
	}

	requestPath := route.requestPath(pathValues)
	resp, err := cfg.Client.GetResponseLimit(ctx, requestPath, query, insightsMaxReadBytes)
	if failure := insightsErrorResult(ctx, logger, route.template, resp, err); failure != nil {
		if unknown := insightsUnknownProjectFailure(ctx, logger, cfg.Client, route, pathValues, resp); unknown != nil {
			return unknown, nil, nil
		}
		return failure, nil, nil
	}

	out := insightsQueryResult{
		Endpoint:      endpoint,
		Summary:       route.summary,
		Definition:    route.description,
		PathParams:    pathValues,
		Window:        window,
		Params:        sent,
		ResponseBytes: len(resp.Body),
	}
	insightsEchoScope(&out, route, pathValues, sent)
	insightsSetData(&out, resp.Body, resp.Truncated)

	logger.InfoContext(ctx, "insights query", "endpoint", route.template, "response_bytes", len(resp.Body), "truncated", out.Truncated)
	text, err := insightsMarshal(out)
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal insights result", "error", err)
		return errorResult("Error: failed to format the LFX Insights result."), nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}

func insightsNotAnEndpoint(path, reason string) string {
	return fmt.Sprintf("%q is not an endpoint of the LFX Insights API: %s. Paths look like /projects/k8s/contributors/active-contributors; find them with explore_lfx_insights.", path, reason)
}

func insightsQuery(route *insightsRoute, endpoint string, params map[string]any) (url.Values, map[string]any, string) {
	query := url.Values{}
	sent := map[string]any{}
	for name, value := range params {
		switch name {
		case insightsStartParam:
			return nil, nil, "Set the period with start_date, not params.startDate."
		case insightsEndParam:
			return nil, nil, "Set the period with end_date, not params.endDate."
		}
		param, ok := route.queryParam(name)
		if !ok {
			return nil, nil, fmt.Sprintf("Parameter %q is not accepted by %s. %s", name, endpoint, insightsAcceptedParams(route))
		}
		values, err := param.Schema.values(value)
		if err != nil {
			return nil, nil, fmt.Sprintf("Parameter %s of %s %s.", name, endpoint, err)
		}
		query[name] = values
		if param.Schema.Type == "array" {
			sent[name] = values
		} else {
			sent[name] = values[0]
		}
	}
	for _, param := range route.queryParams {
		if _, given := query[param.Name]; param.Required && !given {
			hint := ""
			if len(param.Schema.Enum) > 0 {
				hint = ": one of " + strings.Join(insightsEnumStrings(param.Schema.Enum), ", ")
			}
			return nil, nil, fmt.Sprintf("Parameter %s is required by %s%s.", param.Name, endpoint, hint)
		}
	}
	return query, sent, ""
}

func insightsAcceptedParams(route *insightsRoute) string {
	var names []string
	period := false
	for _, p := range route.queryParams {
		if p.Name == insightsStartParam || p.Name == insightsEndParam {
			period = true
			continue
		}
		names = append(names, p.Name)
	}
	var b strings.Builder
	if len(names) == 0 {
		b.WriteString("It takes no query parameters")
	} else {
		b.WriteString("It takes: " + strings.Join(names, ", "))
	}
	if period {
		b.WriteString(", and start_date and end_date for its period")
	}
	b.WriteString(".")
	return b.String()
}

// insightsQueryWindow returns the period to send, or nil for an endpoint that
// has none. Insights defaults a missing date to the start of its data in 2010
// and an open end, which no answer should depend on silently
// (lfx-cdp-insights-ops#1188).
func insightsQueryWindow(route *insightsRoute, endpoint, start, end string) (*insightsWindow, string) {
	if !hasInsightsPeriod(route) {
		if start != "" || end != "" {
			return nil, fmt.Sprintf("%s takes no period; drop start_date and end_date.", endpoint)
		}
		return nil, ""
	}

	now := insightsNow().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	tomorrow := today.AddDate(0, 0, 1)
	earliest, _ := time.Parse(insightsDateLayout, insightsEarliestDay)

	endDay := today
	if end != "" {
		parsed, ok := insightsParseDay(end)
		if !ok {
			return nil, fmt.Sprintf("end_date must be a UTC calendar day as YYYY-MM-DD, got %q.", end)
		}
		endDay = parsed
	}
	startDay := endDay.AddDate(-1, 0, 0)
	if startDay.Before(earliest) {
		startDay = earliest
	}
	if start != "" {
		parsed, ok := insightsParseDay(start)
		if !ok {
			return nil, fmt.Sprintf("start_date must be a UTC calendar day as YYYY-MM-DD, got %q.", start)
		}
		startDay = parsed
	}

	switch {
	case startDay.Before(earliest):
		return nil, "start_date can be no earlier than " + insightsEarliestDay + "."
	case endDay.After(tomorrow):
		return nil, fmt.Sprintf("end_date can be at most %s: tomorrow in UTC, which takes in today so far.", tomorrow.Format(insightsDateLayout))
	case !startDay.Before(endDay):
		return nil, fmt.Sprintf("start_date must be before end_date. end_date is exclusive: a period of only %s ends on %s.", startDay.Format(insightsDateLayout), startDay.AddDate(0, 0, 1).Format(insightsDateLayout))
	}
	return &insightsWindow{
		StartDate:        startDay.Format(insightsDateLayout),
		EndDate:          endDay.Format(insightsDateLayout),
		EndDateExclusive: true,
	}, ""
}

func hasInsightsPeriod(route *insightsRoute) bool {
	_, hasStart := route.queryParam(insightsStartParam)
	_, hasEnd := route.queryParam(insightsEndParam)
	return hasStart && hasEnd
}

func insightsParseDay(s string) (time.Time, bool) {
	if len(s) != len(insightsDateLayout) {
		return time.Time{}, false
	}
	day, err := time.Parse(insightsDateLayout, s)
	return day, err == nil
}

// insightsEchoScope names the project, collection or organization the
// endpoint was called for, so the answer states its scope.
func insightsEchoScope(out *insightsQueryResult, route *insightsRoute, pathValues map[string]string, sent map[string]any) {
	if len(route.segments) == 0 || route.segments[0].literal == "" {
		return
	}
	scope := map[string]string{}
	if len(route.segments) > 1 && route.segments[1].param == "slug" {
		scope["slug"] = pathValues["slug"]
	} else if sourceID, ok := sent["sourceId"].(string); ok && len(route.segments) == 1 {
		scope["sourceId"] = sourceID
	}
	if len(scope) == 0 {
		return
	}
	switch route.segments[0].literal {
	case "projects":
		out.Project = scope
	case "collections":
		out.Collection = scope
	case "organizations":
		out.Organization = scope
	}
}

// insightsSetData applies the cap to what the model receives: a body that is
// not JSON is sent as a string, whose escapes can make it larger than the
// body. cut reports a body whose read stopped at insightsMaxReadBytes.
func insightsSetData(out *insightsQueryResult, body []byte, cut bool) {
	if len(body) == 0 {
		return
	}
	if !cut && len(body) <= insightsMaxResponseBytes && json.Valid(body) {
		out.Data = body
		return
	}
	prefix, whole := insightsJSONStringPrefix(body, insightsMaxResponseBytes)
	if whole && !cut {
		if encoded, err := insightsMarshal(prefix); err == nil {
			out.Data = json.RawMessage(encoded)
			return
		}
	}
	size := fmt.Sprintf("%d bytes", len(body))
	if cut {
		size = fmt.Sprintf("over %d bytes", len(body))
	}
	out.Truncated = true
	out.PartialData = prefix
	out.Note = fmt.Sprintf("The response is %s, over the %d-byte cap, so it was cut: partialData is its first part and is not valid JSON. Ask for less: a shorter period (window), a coarser granularity, fewer repos or a smaller pageSize.", size, insightsMaxResponseBytes)
}

// insightsJSONStringPrefix returns the longest whole-rune prefix of body that
// takes at most budget bytes once encoded as a JSON string, so the cap holds
// for what the model receives, not for the raw bytes; whole reports that the
// prefix is all of body.
func insightsJSONStringPrefix(body []byte, budget int) (prefix string, whole bool) {
	used, i := 0, 0
	for i < len(body) {
		r, size := utf8.DecodeRune(body[i:])
		cost := size
		switch {
		case r == utf8.RuneError && size == 1:
			cost = len(`�`)
		case r == '"' || r == '\\' || r == '\n' || r == '\r' || r == '\t':
			cost = 2
		case r < 0x20 || r == ' ' || r == ' ':
			cost = len(`\u0000`)
		}
		if used+cost > budget {
			break
		}
		used += cost
		i += size
	}
	return strings.ToValidUTF8(string(body[:i]), "�"), i == len(body)
}

// insightsMarshal leaves <, > and & unescaped, which would otherwise grow
// partialData past its budget.
func insightsMarshal(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}
