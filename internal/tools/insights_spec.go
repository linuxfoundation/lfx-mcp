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
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const insightsSpecPath = "/openapi.json"

// insightsSpecTTL bounds how long a pod keeps serving a spec after Insights
// ships new routes or parameters.
const insightsSpecTTL = time.Hour

// insightsSpecRetryDelay spaces refresh attempts after a failed one, while the
// spec already held is served: a slow spec endpoint would otherwise add its
// time-out to every query.
const insightsSpecRetryDelay = time.Minute

var insightsNow = time.Now

// insightsSpec is the set of GET operations the Insights OpenAPI spec lists
// under InsightsAPIVersionPath. Nothing else can be called.
type insightsSpec struct {
	routes []*insightsRoute
}

type insightsRoute struct {
	// template is the spec's path, such as /v1-alpha/projects/{slug}.
	template    string
	segments    []insightsSegment
	literals    int
	summary     string
	description string
	tag         string
	pathParams  map[string]insightsParam
	queryParams []insightsParam
	// response is the application/json schema of the 200 response, or nil.
	response *insightsSchema
}

type insightsSegment struct {
	literal string
	param   string
}

type insightsParam struct {
	Name        string         `json:"name"`
	In          string         `json:"in"`
	Required    bool           `json:"required"`
	Description string         `json:"description"`
	Schema      insightsSchema `json:"schema"`
}

type insightsSchema struct {
	Type        string                     `json:"type"`
	Format      string                     `json:"format"`
	Description string                     `json:"description"`
	Enum        []any                      `json:"enum"`
	Default     any                        `json:"default"`
	Nullable    bool                       `json:"nullable"`
	Pattern     string                     `json:"pattern"`
	MinLength   *int                       `json:"minLength"`
	MaxLength   *int                       `json:"maxLength"`
	Minimum     *float64                   `json:"minimum"`
	Maximum     *float64                   `json:"maximum"`
	Items       *insightsSchema            `json:"items"`
	Not         *insightsSchema            `json:"not"`
	Properties  map[string]*insightsSchema `json:"properties"`
	Required    []string                   `json:"required"`

	pattern *regexp.Regexp
}

type insightsOperation struct {
	Summary     string          `json:"summary"`
	Description string          `json:"description"`
	Tags        []string        `json:"tags"`
	Parameters  []insightsParam `json:"parameters"`
	Responses   map[string]struct {
		Content map[string]struct {
			Schema *insightsSchema `json:"schema"`
		} `json:"content"`
	} `json:"responses"`
}

type insightsSpecCache struct {
	mu        sync.Mutex
	spec      *insightsSpec
	fetchedAt time.Time
	retryAt   time.Time
}

// get returns the cached spec, fetching it as the caller when it is missing
// or older than insightsSpecTTL. Concurrent misses each fetch rather than wait
// on one another: a shared fetch would run on one caller's token and
// cancellation, and a miss happens once an hour per pod.
func (c *insightsSpecCache) get(ctx context.Context, logger *slog.Logger, client *serviceapi.Client) (*insightsSpec, *mcp.CallToolResult) {
	c.mu.Lock()
	held, fetchedAt, retryAt := c.spec, c.fetchedAt, c.retryAt
	c.mu.Unlock()
	now := insightsNow()
	if held != nil && (now.Sub(fetchedAt) < insightsSpecTTL || now.Before(retryAt)) {
		return held, nil
	}

	fresh, failure := fetchInsightsSpec(ctx, logger, client)
	if failure != nil {
		if held != nil {
			c.mu.Lock()
			c.retryAt = insightsNow().Add(insightsSpecRetryDelay)
			c.mu.Unlock()
			logger.WarnContext(ctx, "insights spec refresh failed; keeping the spec already held", "fetched_at", fetchedAt)
			return held, nil
		}
		return nil, failure
	}

	c.mu.Lock()
	c.spec, c.fetchedAt = fresh, insightsNow()
	c.mu.Unlock()
	return fresh, nil
}

func fetchInsightsSpec(ctx context.Context, logger *slog.Logger, client *serviceapi.Client) (*insightsSpec, *mcp.CallToolResult) {
	resp, err := client.GetResponseLimit(ctx, insightsSpecPath, nil, insightsMaxReadBytes)
	if failure := insightsErrorResult(ctx, logger, insightsSpecPath, resp, err); failure != nil {
		return nil, failure
	}
	if resp.Truncated {
		logger.WarnContext(ctx, "insights spec is over the read limit", "limit_bytes", insightsMaxReadBytes)
		return nil, errorResult(insightsUnavailableMessage)
	}
	spec, err := parseInsightsSpec(resp.Body)
	if err != nil {
		logger.WarnContext(ctx, "insights spec is unusable", "error", err)
		return nil, errorResult(insightsUnavailableMessage)
	}
	return spec, nil
}

func parseInsightsSpec(body []byte) (*insightsSpec, error) {
	var doc struct {
		OpenAPI string                                `json:"openapi"`
		Paths   map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode spec: %w", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		return nil, fmt.Errorf("unsupported openapi version %q", doc.OpenAPI)
	}

	prefix := InsightsAPIVersionPath + "/"
	spec := &insightsSpec{}
	for template, item := range doc.Paths {
		rawGet, ok := item["get"]
		if !ok || !strings.HasPrefix(template, prefix) {
			continue
		}
		var op insightsOperation
		if err := json.Unmarshal(rawGet, &op); err != nil {
			return nil, fmt.Errorf("decode GET %s: %w", template, err)
		}
		var shared []insightsParam
		if rawShared, ok := item["parameters"]; ok {
			if err := json.Unmarshal(rawShared, &shared); err != nil {
				return nil, fmt.Errorf("decode parameters of %s: %w", template, err)
			}
		}
		route, ok := newInsightsRoute(template, op, shared)
		if ok {
			spec.routes = append(spec.routes, route)
		}
	}
	if len(spec.routes) == 0 {
		return nil, errors.New("spec lists no GET operations")
	}
	sort.Slice(spec.routes, func(i, j int) bool { return spec.routes[i].template < spec.routes[j].template })
	return spec, nil
}

// newInsightsRoute reports false for a template it can't match safely, such
// as a parameter that shares its segment with literal text.
func newInsightsRoute(template string, op insightsOperation, shared []insightsParam) (*insightsRoute, bool) {
	route := &insightsRoute{
		template:    template,
		summary:     op.Summary,
		description: op.Description,
		pathParams:  map[string]insightsParam{},
	}
	if len(op.Tags) > 0 {
		route.tag = op.Tags[0]
	}
	if ok, found := op.Responses["200"]; found {
		route.response = ok.Content["application/json"].Schema
	}

	params := map[string]insightsParam{}
	var order []string
	for _, p := range append(shared, op.Parameters...) {
		key := p.In + "\x00" + p.Name
		if _, seen := params[key]; !seen {
			order = append(order, key)
		}
		p.Schema.compile()
		params[key] = p
	}
	for _, key := range order {
		p := params[key]
		switch p.In {
		case "path":
			route.pathParams[p.Name] = p
		case "query":
			route.queryParams = append(route.queryParams, p)
		}
	}

	for _, part := range strings.Split(strings.TrimPrefix(template, InsightsAPIVersionPath+"/"), "/") {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			name := part[1 : len(part)-1]
			if _, declared := route.pathParams[name]; !declared {
				route.pathParams[name] = insightsParam{Name: name, In: "path", Required: true, Schema: insightsSchema{Type: "string"}}
			}
			route.segments = append(route.segments, insightsSegment{param: name})
			continue
		}
		if part == "" || strings.ContainsAny(part, "{}") {
			return nil, false
		}
		route.segments = append(route.segments, insightsSegment{literal: part})
		route.literals++
	}
	return route, true
}

func (s *insightsSchema) compile() {
	if s.Pattern != "" {
		// Patterns are ECMAScript; one RE2 can't compile is left to the
		// API's own validation.
		s.pattern, _ = regexp.Compile(s.Pattern)
	}
	if s.Items != nil {
		s.Items.compile()
	}
}

// match returns the route whose template fits segments, preferring the one
// with the most literal segments, and the path parameter values it binds.
func (s *insightsSpec) match(segments []string) (*insightsRoute, map[string]string) {
	var best *insightsRoute
	var bestValues map[string]string
	for _, route := range s.routes {
		values, ok := route.bind(segments)
		if ok && (best == nil || route.literals > best.literals) {
			best, bestValues = route, values
		}
	}
	return best, bestValues
}

func (r *insightsRoute) bind(segments []string) (map[string]string, bool) {
	if len(segments) != len(r.segments) {
		return nil, false
	}
	values := map[string]string{}
	for i, seg := range r.segments {
		if seg.param != "" {
			values[seg.param] = segments[i]
			continue
		}
		if seg.literal != segments[i] {
			return nil, false
		}
	}
	return values, true
}

// requestPath is the route's path below InsightsAPIVersionPath with values
// escaped into its parameters, so no caller text reaches the URL unescaped.
func (r *insightsRoute) requestPath(values map[string]string) string {
	var b strings.Builder
	for _, seg := range r.segments {
		b.WriteByte('/')
		if seg.param != "" {
			b.WriteString(url.PathEscape(values[seg.param]))
		} else {
			b.WriteString(url.PathEscape(seg.literal))
		}
	}
	return b.String()
}

func (r *insightsRoute) queryParam(name string) (insightsParam, bool) {
	for _, p := range r.queryParams {
		if p.Name == name {
			return p, true
		}
	}
	return insightsParam{}, false
}

// insightsPathSegments splits a caller's path into decoded segments below
// InsightsAPIVersionPath. It refuses anything that could address a URL other
// than the one the matched route rebuilds: other hosts, dot segments, encoded
// separators and control characters.
func insightsPathSegments(raw string) ([]string, error) {
	switch {
	case !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//"):
		return nil, errors.New("a path starts with a single /")
	case strings.ContainsAny(raw, "#\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0:
		return nil, errors.New("a path has no #, backslash or control characters")
	}
	if raw == InsightsAPIVersionPath || strings.HasPrefix(raw, InsightsAPIVersionPath+"/") {
		raw = strings.TrimPrefix(raw, InsightsAPIVersionPath)
	}
	parts := strings.Split(strings.TrimPrefix(raw, "/"), "/")
	segments := make([]string, len(parts))
	for i, part := range parts {
		decoded, err := url.PathUnescape(part)
		switch {
		case err != nil:
			return nil, fmt.Errorf("segment %q is not valid percent-encoding", part)
		case decoded == "":
			return nil, errors.New("a path has no empty segments or trailing /")
		case decoded == "." || decoded == "..":
			return nil, errors.New("a path has no . or .. segments")
		case strings.ContainsAny(decoded, "/\\") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 || !utf8.ValidString(decoded):
			return nil, fmt.Errorf("segment %q encodes a separator or control character", part)
		}
		segments[i] = decoded
	}
	return segments, nil
}

func (s insightsSchema) values(v any) ([]string, error) {
	if s.Type != "array" {
		if _, isList := v.([]any); isList {
			return nil, errors.New("takes one value, not a list")
		}
		one, err := s.value(v)
		if err != nil {
			return nil, err
		}
		return []string{one}, nil
	}

	items := insightsSchema{Type: "string"}
	if s.Items != nil {
		items = *s.Items
	}
	list, isList := v.([]any)
	if !isList {
		list = []any{v}
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		one, err := items.value(item)
		if err != nil {
			return nil, fmt.Errorf("each value %s", err)
		}
		out = append(out, one)
	}
	return out, nil
}

func (s insightsSchema) value(v any) (string, error) {
	text, err := s.scalar(v)
	if err != nil {
		return "", err
	}
	if len(s.Enum) > 0 && !insightsEnumHas(s.Enum, text) {
		return "", fmt.Errorf("must be one of: %s", strings.Join(insightsEnumStrings(s.Enum), ", "))
	}
	if s.Not != nil && len(s.Not.Enum) > 0 && insightsEnumHas(s.Not.Enum, text) {
		return "", fmt.Errorf("must not be %q", text)
	}
	if s.Type == "string" || s.Type == "" {
		n := utf8.RuneCountInString(text)
		if s.MinLength != nil && n < *s.MinLength {
			return "", fmt.Errorf("must be at least %d characters", *s.MinLength)
		}
		if s.MaxLength != nil && n > *s.MaxLength {
			return "", fmt.Errorf("must be at most %d characters", *s.MaxLength)
		}
		if s.pattern != nil && !s.pattern.MatchString(text) {
			return "", fmt.Errorf("must match the pattern %s", s.Pattern)
		}
	}
	return text, nil
}

func (s insightsSchema) scalar(v any) (string, error) {
	switch s.Type {
	case "integer", "number":
		n, err := insightsNumber(v)
		if err != nil || (s.Type == "integer" && n != float64(int64(n))) {
			return "", fmt.Errorf("must be %s", map[string]string{"integer": "an integer", "number": "a number"}[s.Type])
		}
		if s.Minimum != nil && n < *s.Minimum {
			return "", fmt.Errorf("must be at least %s", insightsFormatNumber(*s.Minimum))
		}
		if s.Maximum != nil && n > *s.Maximum {
			return "", fmt.Errorf("must be at most %s", insightsFormatNumber(*s.Maximum))
		}
		return insightsFormatNumber(n), nil
	case "boolean":
		switch b := v.(type) {
		case bool:
			return strconv.FormatBool(b), nil
		case string:
			if b == "true" || b == "false" {
				return b, nil
			}
		}
		return "", errors.New("must be a boolean")
	default:
		switch x := v.(type) {
		case string:
			return x, nil
		case float64:
			return insightsFormatNumber(x), nil
		case bool:
			return strconv.FormatBool(x), nil
		}
		return "", errors.New("must be a string")
	}
}

func insightsNumber(v any) (float64, error) {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case json.Number:
		parsed, err := x.Float64()
		if err != nil {
			return 0, err
		}
		n = parsed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0, err
		}
		n = parsed
	default:
		return 0, errors.New("not a number")
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, errors.New("not a finite number")
	}
	return n, nil
}

func insightsFormatNumber(n float64) string {
	return strconv.FormatFloat(n, 'f', -1, 64)
}

func insightsEnumHas(enum []any, text string) bool {
	for _, s := range insightsEnumStrings(enum) {
		if s == text {
			return true
		}
	}
	return false
}

func insightsEnumStrings(enum []any) []string {
	out := make([]string, 0, len(enum))
	for _, e := range enum {
		switch x := e.(type) {
		case string:
			out = append(out, x)
		case float64:
			out = append(out, insightsFormatNumber(x))
		case bool:
			out = append(out, strconv.FormatBool(x))
		}
	}
	return out
}
