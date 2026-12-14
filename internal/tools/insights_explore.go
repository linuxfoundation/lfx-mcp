// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/linuxfoundation/lfx-mcp/internal/insightsspec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The description stays under the 2048-byte schema budget, and it alone has
// to explain both arguments: clients that compact schemas replace optional
// parameter descriptions with a generated summary (see the note on
// QuerySemanticLayerArgs).
const exploreLFXInsightsDescription = `Find LFX Insights API endpoints and how to call them. The API covers open source projects and collections tracked by LFX Insights: contributors and organizations (active, leaderboards, retention, dependency, geography), development (commits, pull requests, code reviews, issues, merge and review times), popularity (stars, forks, packages, mailing lists, search queries), security (assessment, vulnerabilities), health score, badges, leaderboards, organizations and the OSS Index. All endpoints are GET; query_lfx_insights runs them.

- No arguments: every endpoint, grouped by area, with its summary and required query parameters.
- search: words that must all appear in an endpoint's path, summary or area, e.g. 'leaderboard' or 'review time'.
- path: one endpoint in full: what it returns, every parameter with its type, allowed values, default and whether it is required, and every response field. Give the template (/v1-alpha/projects/{slug}/development/active-days) or a concrete path.

Describe an endpoint before its first query_lfx_insights call; never guess parameter names or values. Most routes take a project slug (/projects/{slug}/...) and have a collection twin (/collections/{slug}/...) that takes no repos filter. Periods are whole UTC days, startDate inclusive and endDate exclusive.

Known limit: when a project joins a collection, its history shows up in the collection's figures only after a manual backfill, so a recently added project can be missing or undercounted.`

// ExploreLFXInsightsArgs defines the input for explore_lfx_insights.
type ExploreLFXInsightsArgs struct {
	Path   string `json:"path,omitempty" jsonschema:"One endpoint to describe in full, as its template (/v1-alpha/projects/{slug}/development/active-days) or a concrete path (/v1-alpha/projects/kubernetes/development/active-days). The /v1-alpha prefix is optional. Takes precedence over search."`
	Search string `json:"search,omitempty" jsonschema:"Words that must all appear in an endpoint's path, summary or area, e.g. 'leaderboard' or 'review time'. Omit both arguments to list every endpoint."`
}

// RegisterExploreLFXInsights registers the explore_lfx_insights tool. It is
// not in defaultTools and newServer does not call it: the Insights tools are
// registered together, for signed-in users only, behind the test-group gate.
func RegisterExploreLFXInsights(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "explore_lfx_insights",
		Description: exploreLFXInsightsDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:        "Explore LFX Insights API",
			ReadOnlyHint: true,
			// Closed-world: the tool reads only the OpenAPI snapshot compiled
			// into the binary and never calls the Insights API.
			OpenWorldHint: boolPtr(false),
		},
	}, handleExploreLFXInsights)
}

func handleExploreLFXInsights(_ context.Context, _ *mcp.CallToolRequest, args ExploreLFXInsightsArgs) (*mcp.CallToolResult, any, error) {
	spec, err := insightsspec.V1Alpha()
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(args.Path) != "" {
		return describeInsightsEndpoint(spec, args.Path), nil, nil
	}
	return listInsightsEndpoints(spec, args.Search), nil, nil
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func listInsightsEndpoints(spec *insightsspec.Spec, search string) *mcp.CallToolResult {
	words := strings.Fields(strings.ToLower(search))
	byTag := map[string][]*insightsspec.Operation{}
	matched := 0
	for _, op := range spec.Operations {
		haystack := strings.ToLower(op.Path + " " + op.Summary + " " + op.Tag)
		if !containsAll(haystack, words) {
			continue
		}
		byTag[op.Tag] = append(byTag[op.Tag], op)
		matched++
	}

	total := len(spec.Operations)
	if matched == 0 {
		return textResult(fmt.Sprintf("No endpoint matches %q. Try fewer or broader words, or call explore_lfx_insights without search to list all %d.", search, total))
	}

	var b strings.Builder
	if len(words) == 0 {
		fmt.Fprintf(&b, "LFX Insights API %s: %d GET endpoints.", spec.Version, total)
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
		fmt.Fprintf(&b, "\n%s\n", tag)
		for _, op := range byTag[tag] {
			fmt.Fprintf(&b, "  GET %s - %s", op.Path, op.Summary)
			if required := requiredQueryParams(op); len(required) > 0 {
				fmt.Fprintf(&b, " (required: %s)", strings.Join(required, ", "))
			}
			b.WriteString("\n")
		}
	}
	return textResult(b.String())
}

func containsAll(haystack string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(haystack, w) {
			return false
		}
	}
	return true
}

func requiredQueryParams(op *insightsspec.Operation) []string {
	var names []string
	for _, p := range op.Parameters {
		if p.In == "query" && p.Required {
			names = append(names, p.Name)
		}
	}
	return names
}

func describeInsightsEndpoint(spec *insightsspec.Spec, rawPath string) *mcp.CallToolResult {
	path := normalizeInsightsPath(rawPath)
	op, params, ok := spec.Match("GET", path)
	if !ok {
		return errorResult(unknownInsightsPathMessage(spec, rawPath, path))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "GET %s\nArea: %s\n", op.Path, op.Tag)
	if path != op.Path {
		fmt.Fprintf(&b, "Matched with %s.\n", formatPathParams(params))
	}
	fmt.Fprintf(&b, "Summary: %s\n", op.Summary)
	if op.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", op.Description)
	}

	if len(op.Parameters) > 0 {
		b.WriteString("\nParameters:\n")
		for _, p := range sortedParameters(op.Parameters) {
			fmt.Fprintf(&b, "- %s (%s)", p.Name, strings.Join(parameterTraits(p), ", "))
			writeDescription(&b, p.Description)
		}
	}

	if op.Response != nil {
		b.WriteString("\nResponse fields:\n")
		writeSchemaFields(&b, "", op.Response)
	}

	b.WriteString("\nCall query_lfx_insights with this path, its path parameters filled in, and the query parameters you need.\n")
	return textResult(b.String())
}

// normalizeInsightsPath accepts what a model is likely to paste: a method
// prefix, a full URL, a query string or a path without the version prefix.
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
	path, _, _ = strings.Cut(path, "#")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if path != "/v1-alpha" && !strings.HasPrefix(path, "/v1-alpha/") {
		path = "/v1-alpha" + path
	}
	return path
}

const maxInsightsPathSuggestions = 8

func unknownInsightsPathMessage(spec *insightsspec.Spec, rawPath, path string) string {
	msg := fmt.Sprintf("No /v1-alpha endpoint matches %q.", rawPath)
	last := path[strings.LastIndex(path, "/")+1:]
	var near []string
	if last != "" && last != "." && last != ".." {
		for _, op := range spec.Operations {
			if strings.HasSuffix(op.Path, "/"+last) || strings.Contains(op.Path, "/"+last+"/") {
				near = append(near, op.Path)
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

func formatPathParams(params map[string]string) string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	pairs := make([]string, 0, len(names))
	for _, name := range names {
		pairs = append(pairs, name+"="+params[name])
	}
	return strings.Join(pairs, ", ")
}

func sortedParameters(params []insightsspec.Parameter) []insightsspec.Parameter {
	rank := func(p insightsspec.Parameter) int {
		switch {
		case p.In == "path":
			return 0
		case p.Required:
			return 1
		default:
			return 2
		}
	}
	out := slices.Clone(params)
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

func parameterTraits(p insightsspec.Parameter) []string {
	traits := []string{p.In}
	if p.Required {
		traits = append(traits, "required")
	}
	if p.Schema == nil {
		return traits
	}
	traits = append(traits, schemaTypeName(p.Schema))
	if p.Schema.Format != "" {
		traits = append(traits, p.Schema.Format)
	}
	if len(p.Schema.Enum) > 0 {
		traits = append(traits, "one of: "+joinValues(p.Schema.Enum))
	}
	if r := numericRange(p.Schema); r != "" {
		traits = append(traits, r)
	}
	if p.Schema.Default != nil {
		traits = append(traits, "default "+formatValue(p.Schema.Default))
	}
	return traits
}

func schemaTypeName(s *insightsspec.Schema) string {
	if s.Type == "array" && s.Items != nil && s.Items.Type != "" {
		return "array of " + s.Items.Type
	}
	return s.Type
}

func numericRange(s *insightsspec.Schema) string {
	switch {
	case s.Minimum != nil && s.Maximum != nil:
		return formatValue(*s.Minimum) + " to " + formatValue(*s.Maximum)
	case s.Minimum != nil:
		return ">= " + formatValue(*s.Minimum)
	case s.Maximum != nil:
		return "<= " + formatValue(*s.Maximum)
	}
	return ""
}

func joinValues(values []any) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, formatValue(v))
	}
	return strings.Join(parts, ", ")
}

func formatValue(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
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
func writeSchemaFields(b *strings.Builder, prefix string, s *insightsspec.Schema) {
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
		traits := []string{schemaTypeName(field)}
		if field.Format != "" {
			traits = append(traits, field.Format)
		}
		if len(field.Enum) > 0 {
			traits = append(traits, "one of: "+joinValues(field.Enum))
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
