// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The description stays under the 2048-byte schema budget, and it alone has
// to explain both arguments: clients that compact schemas replace optional
// parameter descriptions with a generated summary (see the note on
// QuerySemanticLayerArgs).
const exploreLFXInsightsDescription = `Find LFX Insights API endpoints and how to call them. The API covers open source projects and collections tracked by LFX Insights: contributors and organizations (active, leaderboards, retention, dependency, geography), development (commits, pull requests, code reviews, issues, merge and review times), popularity (stars, forks, packages, mailing lists, search queries), security (assessment, vulnerabilities), health score, badges, leaderboards, organizations and the OSS Index. All endpoints are GET; query_lfx_insights runs them, and says which questions this API answers.

- No arguments: every endpoint, grouped by area, with its summary and required query parameters.
- search: words that must all appear in an endpoint's path, summary or area, e.g. 'leaderboard' or 'review time'.
- path: one endpoint in full: what it returns, every parameter with its type, allowed values, default and whether it is required, and every response field. Give the template (/v1-alpha/projects/{slug}/development/active-days) or a concrete path.

Describe an endpoint before its first query_lfx_insights call; never guess parameter names or values. Most routes take a project slug (/projects/{slug}/...) and have a collection twin (/collections/{slug}/...) that takes no repos filter. A period is never a query parameter: set it with query_lfx_insights' start_date (inclusive) and end_date (exclusive), whole UTC days.

Known limit: when a project joins a collection, its history shows up in the collection's figures only after a manual backfill, so a recently added project can be missing or undercounted.`

// ExploreLFXInsightsArgs defines the input for explore_lfx_insights.
type ExploreLFXInsightsArgs struct {
	Path   string `json:"path,omitempty" jsonschema:"One endpoint to describe in full, as its template (/v1-alpha/projects/{slug}/development/active-days) or a concrete path (/v1-alpha/projects/kubernetes/development/active-days). The /v1-alpha prefix is optional. Takes precedence over search."`
	Search string `json:"search,omitempty" jsonschema:"Words that must all appear in an endpoint's path, summary or area, e.g. 'leaderboard' or 'review time'. Omit both arguments to list every endpoint."`
}

// RegisterExploreLFXInsights registers the explore_lfx_insights tool. Its
// handler serves the cached spec without checking the caller, so callers must
// register it only for those that pass IsSignedInPersonCaller, as newServer
// does; the insights-tools suite only decides whether it is listed.
func RegisterExploreLFXInsights(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "explore_lfx_insights",
		Description: exploreLFXInsightsDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:        "Explore LFX Insights API",
			ReadOnlyHint: true,
		},
	}, handleExploreLFXInsights)
}

// handleExploreLFXInsights reads the same per-pod spec cache as
// query_lfx_insights, so what explore lists is exactly what query accepts.
func handleExploreLFXInsights(ctx context.Context, req *mcp.CallToolRequest, args ExploreLFXInsightsArgs) (*mcp.CallToolResult, any, error) {
	ctx = insightsCallContext(ctx, req)
	logger := newToolLogger(ctx, req)

	cfg := insightsConfig
	if cfg == nil || cfg.Client == nil {
		return errorResult("LFX Insights is not configured on this server."), nil, nil
	}
	spec, failure := cfg.specs.get(ctx, logger, cfg.Client)
	if failure != nil {
		return failure, nil, nil
	}
	if strings.TrimSpace(args.Path) != "" {
		return describeInsightsEndpoint(spec, args.Path), nil, nil
	}
	return listInsightsEndpoints(spec, args.Search), nil, nil
}

func insightsTextResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func listInsightsEndpoints(spec *insightsSpec, search string) *mcp.CallToolResult {
	words := strings.Fields(strings.ToLower(search))
	byTag := map[string][]*insightsRoute{}
	matched := 0
	for _, route := range spec.routes {
		haystack := strings.ToLower(route.template + " " + route.summary + " " + route.tag)
		if !containsAllWords(haystack, words) {
			continue
		}
		byTag[route.tag] = append(byTag[route.tag], route)
		matched++
	}

	total := len(spec.routes)
	if matched == 0 {
		return insightsTextResult(fmt.Sprintf("No endpoint matches %q. Try fewer or broader words, or call explore_lfx_insights without search to list all %d.", search, total))
	}

	var b strings.Builder
	if len(words) == 0 {
		fmt.Fprintf(&b, "LFX Insights API %s: %d GET endpoints.", InsightsAPIVersionPath, total)
	} else {
		fmt.Fprintf(&b, "%d of %d GET endpoints match %q.", matched, total, search)
	}
	b.WriteString(" Describe one with path before calling query_lfx_insights.\n")

	tags := make([]string, 0, len(byTag))
	for tag := range byTag {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		heading := tag
		if heading == "" {
			heading = "Other"
		}
		fmt.Fprintf(&b, "\n%s\n", heading)
		for _, route := range byTag[tag] {
			fmt.Fprintf(&b, "  GET %s - %s", route.template, route.summary)
			if required := requiredQueryParams(route); len(required) > 0 {
				fmt.Fprintf(&b, " (required: %s)", strings.Join(required, ", "))
			}
			b.WriteString("\n")
		}
	}
	return insightsTextResult(b.String())
}

func containsAllWords(haystack string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(haystack, w) {
			return false
		}
	}
	return true
}

func requiredQueryParams(route *insightsRoute) []string {
	var names []string
	for _, p := range route.queryParams {
		if p.Required && !isInsightsPeriodParam(p.Name) {
			names = append(names, p.Name)
		}
	}
	return names
}

func isInsightsPeriodParam(name string) bool {
	return name == insightsStartParam || name == insightsEndParam
}

// insightsPeriodNote replaces the API's startDate and endDate in an endpoint's
// description: query_lfx_insights refuses them in params and sends its own
// period, whose default differs from the API's.
const insightsPeriodNote = "\nPeriod: set it with query_lfx_insights' start_date and end_date, not in params. They are whole UTC days, YYYY-MM-DD: start_date inclusive, end_date exclusive and at most tomorrow. Without them the period is the 12 months before today, not the API's own default.\n"

func describeInsightsEndpoint(spec *insightsSpec, rawPath string) *mcp.CallToolResult {
	path := normalizeInsightsPath(rawPath)
	segments, err := insightsPathSegments(path)
	var route *insightsRoute
	var values map[string]string
	if err == nil {
		route, values = spec.match(segments)
	}
	if route == nil {
		return errorResult(unknownInsightsPathMessage(spec, rawPath, path))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "GET %s\n", route.template)
	if route.tag != "" {
		fmt.Fprintf(&b, "Area: %s\n", route.tag)
	}
	if bound := boundPathParams(values); bound != "" {
		fmt.Fprintf(&b, "Matched with %s.\n", bound)
	}
	fmt.Fprintf(&b, "Summary: %s\n", route.summary)
	if route.description != "" {
		fmt.Fprintf(&b, "\n%s\n", route.description)
	}

	params := describedParams(route)
	if len(params) > 0 {
		b.WriteString("\nParameters:\n")
		for _, p := range params {
			fmt.Fprintf(&b, "- %s (%s)", p.Name, strings.Join(parameterTraits(p), ", "))
			writeDescription(&b, p.Description)
		}
	}
	if hasInsightsPeriod(route) {
		b.WriteString(insightsPeriodNote)
	}

	if route.response != nil {
		b.WriteString("\nResponse fields:\n")
		writeSchemaFields(&b, "", route.response)
	}

	b.WriteString("\nCall query_lfx_insights with this path, its path parameters filled in, and the query parameters you need.\n")
	return insightsTextResult(b.String())
}

// normalizeInsightsPath accepts what a model is likely to paste: a method
// prefix, a full URL, a query string or a path without a leading slash.
// insightsPathSegments still applies every safety check afterwards.
func normalizeInsightsPath(raw string) string {
	path := strings.TrimSpace(raw)
	if method, rest, found := strings.Cut(path, " "); found && strings.EqualFold(method, "GET") {
		path = strings.TrimSpace(rest)
	}
	if _, afterScheme, found := strings.Cut(path, "://"); found {
		if slash := strings.Index(afterScheme, "/"); slash >= 0 {
			path = afterScheme[slash:]
		} else {
			path = "/"
		}
	}
	path, _, _ = strings.Cut(path, "?")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

const maxInsightsPathSuggestions = 8

func unknownInsightsPathMessage(spec *insightsSpec, rawPath, path string) string {
	msg := fmt.Sprintf("No %s endpoint matches %q.", InsightsAPIVersionPath, rawPath)
	last := path[strings.LastIndex(path, "/")+1:]
	var near []string
	if last != "" && last != "." && last != ".." {
		for _, route := range spec.routes {
			if strings.HasSuffix(route.template, "/"+last) || strings.Contains(route.template, "/"+last+"/") {
				near = append(near, route.template)
			}
			if len(near) == maxInsightsPathSuggestions {
				break
			}
		}
	}
	if len(near) == 0 {
		return msg + " Call explore_lfx_insights without path to list every endpoint, or with search to find one."
	}
	return msg + " Similar routes: " + strings.Join(near, ", ") + ". Describe one of them, or call explore_lfx_insights with search."
}

// boundPathParams skips a value that is the template's own placeholder, so
// describing a template does not claim it matched a concrete path.
func boundPathParams(values map[string]string) string {
	names := make([]string, 0, len(values))
	for name, value := range values {
		if value != "{"+name+"}" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	pairs := make([]string, 0, len(names))
	for _, name := range names {
		pairs = append(pairs, name+"="+values[name])
	}
	return strings.Join(pairs, ", ")
}

func describedParams(route *insightsRoute) []insightsParam {
	pathNames := make([]string, 0, len(route.pathParams))
	for name := range route.pathParams {
		pathNames = append(pathNames, name)
	}
	sort.Strings(pathNames)
	params := make([]insightsParam, 0, len(pathNames)+len(route.queryParams))
	for _, name := range pathNames {
		params = append(params, route.pathParams[name])
	}
	query := slices.DeleteFunc(slices.Clone(route.queryParams), func(p insightsParam) bool { return isInsightsPeriodParam(p.Name) })
	sort.SliceStable(query, func(i, j int) bool { return query[i].Required && !query[j].Required })
	return append(params, query...)
}

func parameterTraits(p insightsParam) []string {
	traits := []string{p.In}
	if p.Required {
		traits = append(traits, "required")
	}
	traits = append(traits, insightsTypeName(&p.Schema))
	if p.Schema.Format != "" {
		traits = append(traits, p.Schema.Format)
	}
	if len(p.Schema.Enum) > 0 {
		traits = append(traits, "one of: "+strings.Join(insightsEnumStrings(p.Schema.Enum), ", "))
	}
	if r := numericRange(&p.Schema); r != "" {
		traits = append(traits, r)
	}
	if p.Schema.Default != nil {
		traits = append(traits, "default "+formatDefault(p.Schema.Default))
	}
	return traits
}

func insightsTypeName(s *insightsSchema) string {
	if s.Type == "array" && s.Items != nil && s.Items.Type != "" {
		return "array of " + s.Items.Type
	}
	if s.Type == "" {
		return "any"
	}
	return s.Type
}

func numericRange(s *insightsSchema) string {
	switch {
	case s.Minimum != nil && s.Maximum != nil:
		return insightsFormatNumber(*s.Minimum) + " to " + insightsFormatNumber(*s.Maximum)
	case s.Minimum != nil:
		return ">= " + insightsFormatNumber(*s.Minimum)
	case s.Maximum != nil:
		return "<= " + insightsFormatNumber(*s.Maximum)
	}
	return ""
}

func formatDefault(v any) string {
	if n, ok := v.(float64); ok {
		return insightsFormatNumber(n)
	}
	return fmt.Sprint(v)
}

func writeDescription(b *strings.Builder, description string) {
	if description != "" {
		b.WriteString(": ")
		b.WriteString(description)
	}
	b.WriteString("\n")
}

// writeSchemaFields flattens an object schema into one line per field, named
// by its path from the response root (data[].name), so nested fields read
// without indentation the model would have to track.
func writeSchemaFields(b *strings.Builder, prefix string, s *insightsSchema) {
	names := make([]string, 0, len(s.Properties))
	for name := range s.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		field := s.Properties[name]
		if field == nil {
			continue
		}
		fullName := prefix + name
		traits := []string{insightsTypeName(field)}
		if field.Format != "" {
			traits = append(traits, field.Format)
		}
		if len(field.Enum) > 0 {
			traits = append(traits, "one of: "+strings.Join(insightsEnumStrings(field.Enum), ", "))
		}
		if field.Nullable {
			traits = append(traits, "nullable")
		}
		if slices.Contains(s.Required, name) {
			traits = append(traits, "required")
		}
		fmt.Fprintf(b, "- %s (%s)", fullName, strings.Join(traits, ", "))
		writeDescription(b, field.Description)

		switch {
		case field.Type == "object":
			writeSchemaFields(b, fullName+".", field)
		case field.Type == "array" && field.Items != nil && field.Items.Type == "object":
			writeSchemaFields(b, fullName+"[].", field.Items)
		}
	}
}
