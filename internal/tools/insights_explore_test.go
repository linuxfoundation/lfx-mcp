// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func exploreInsights(t *testing.T, args ExploreLFXInsightsArgs) (string, bool) {
	t.Helper()
	return exploreInsightsAs(t, insightsCaller(), args)
}

func exploreInsightsAs(t *testing.T, req *mcp.CallToolRequest, args ExploreLFXInsightsArgs) (string, bool) {
	t.Helper()
	res, _, err := handleExploreLFXInsights(context.Background(), req, args)
	if err != nil {
		t.Fatalf("handler returned a protocol error: %v", err)
	}
	return insightsResultText(t, res), res.IsError
}

func insightsFixtureTemplates(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(insightsSpecFixture)
	if err != nil {
		t.Fatalf("read spec fixture: %v", err)
	}
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse spec fixture: %v", err)
	}
	templates := make([]string, 0, len(doc.Paths))
	for template := range doc.Paths {
		templates = append(templates, template)
	}
	slices.Sort(templates)
	return templates
}

func TestExploreLFXInsightsRegistration(t *testing.T) {
	tool := listRegisteredTool(t, "explore_lfx_insights", RegisterExploreLFXInsights)

	if n := len(tool.Description); n > schemaDescriptionBudget {
		t.Errorf("description is %d bytes; budget is %d", n, schemaDescriptionBudget)
	}
	if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
		t.Error("explore_lfx_insights must be ReadOnlyHint")
	}
	if tool.Annotations != nil && tool.Annotations.OpenWorldHint != nil && !*tool.Annotations.OpenWorldHint {
		t.Error("explore_lfx_insights fetches the spec from the Insights API, so it is open-world")
	}
	if required := schemaRequired(t, tool); len(required) != 0 {
		t.Errorf("no argument should be required, got %v", required)
	}
	properties := schemaProperties(t, tool)
	slices.Sort(properties)
	if !slices.Equal(properties, []string{"path", "search"}) {
		t.Errorf("properties = %v, want [path search]", properties)
	}

	// Optional parameter descriptions are replaced by generated summaries in
	// clients that compact schemas, so the description alone must carry how
	// to use both arguments and what to do next.
	for _, want := range []string{
		"query_lfx_insights",
		"path:",
		"search:",
		"/projects/{slug}",
		"/collections/{slug}",
		"start_date (inclusive)",
		"end_date (exclusive)",
		"backfill",
	} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("description missing %q", want)
		}
	}
}

func TestExploreLFXInsightsResults(t *testing.T) {
	newInsightsStub(t)
	routeCount := len(insightsFixtureTemplates(t))

	for _, tc := range []struct {
		name    string
		args    ExploreLFXInsightsArgs
		wantErr bool
		want    []string
		notWant []string
	}{
		{
			name: "no arguments lists every endpoint by area",
			args: ExploreLFXInsightsArgs{},
			want: []string{
				"GET endpoints",
				"Contributors\n",
				"Collections\n",
				"GET /v1-alpha/projects - List projects",
				"GET /v1-alpha/projects/{slug}/contributors/active-contributors - Get active contributors (required: granularity)",
				"GET /v1-alpha/organizations/{slug}/metrics",
			},
		},
		{
			name:    "search narrows the list",
			args:    ExploreLFXInsightsArgs{Search: "leaderboard"},
			want:    []string{"/v1-alpha/projects/{slug}/contributors/contributor-leaderboard", "/v1-alpha/leaderboards/{type}"},
			notWant: []string{"/security/", "/v1-alpha/projects - "},
		},
		{
			name:    "search words must all match, in any case",
			args:    ExploreLFXInsightsArgs{Search: "Contributor LEADERBOARD"},
			want:    []string{"/contributors/contributor-leaderboard"},
			notWant: []string{"/v1-alpha/leaderboards/{type}"},
		},
		{
			name:    "search matches the area name",
			args:    ExploreLFXInsightsArgs{Search: "security"},
			want:    []string{"/security/vulnerabilities/summary", "/security/vulnerabilities - "},
			notWant: []string{"/contributors/"},
		},
		{
			name:    "search without a match says how to recover",
			args:    ExploreLFXInsightsArgs{Search: "zzzz-nothing"},
			want:    []string{`No endpoint matches "zzzz-nothing"`, "without search"},
			notWant: []string{"GET /v1-alpha/"},
		},
		{
			name: "template path describes the endpoint",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/{slug}/contributors/contributor-leaderboard"},
			want: []string{
				"GET /v1-alpha/projects/{slug}/contributors/contributor-leaderboard\n",
				"Area: Contributors",
				"Get the contributor leaderboard",
				"ranked by their contributions",
				"Parameters:",
				"- slug (path, required, string)",
				"- repos (query, array of string): Repository URLs to filter by.",
				"\nPeriod: set it with query_lfx_insights' start_date and end_date, not in params.",
				"12 months before today, not the API's own default.",
				"- pageSize (query, integer, 1 to 200, default 50)",
				"- includeCollaborations (query, boolean, default false)",
				"Response fields:",
				"- data (array of object, required)",
				"- data[].name (string, required): The contributor's display name.",
				"- nextCursor",
			},
			notWant: []string{"Matched with", "- startDate", "- endDate"},
		},
		{
			name: "enum parameters list their values",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/{slug}/contributors/active-contributors"},
			want: []string{
				"- granularity (query, required, string, one of: daily, weekly, monthly, quarterly, yearly)",
				"(number, nullable, required)",
			},
		},
		{
			name: "concrete path resolves to its template",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/kubernetes/contributors/active-contributors"},
			want: []string{
				"GET /v1-alpha/projects/{slug}/contributors/active-contributors\n",
				"Matched with slug=kubernetes.",
			},
		},
		{
			name: "path without the version prefix, a method or a query string",
			args: ExploreLFXInsightsArgs{Path: "GET projects/kubernetes/contributors/active-contributors?granularity=monthly"},
			want: []string{"GET /v1-alpha/projects/{slug}/contributors/active-contributors\n", "Matched with slug=kubernetes."},
		},
		{
			name:    "endpoint without a period has no period note",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/{slug}/security/vulnerabilities/summary"},
			want:    []string{"GET /v1-alpha/projects/{slug}/security/vulnerabilities/summary\n"},
			notWant: []string{"Period:", "start_date"},
		},
		{
			name: "full URL",
			args: ExploreLFXInsightsArgs{Path: "https://api.example.org/v1-alpha/leaderboards"},
			want: []string{"GET /v1-alpha/leaderboards\n"},
		},
		{
			name:    "unknown path is an error that points at near routes",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/kubernetes/vulnerabilities"},
			wantErr: true,
			want:    []string{"No /v1-alpha endpoint matches", "/v1-alpha/projects/{slug}/security/vulnerabilities"},
		},
		{
			name:    "unknown path with no near route says how to list",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/zzzz"},
			wantErr: true,
			want:    []string{"No /v1-alpha endpoint matches", "without path"},
		},
		{
			name:    "traversal never matches",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/../leaderboards"},
			wantErr: true,
			want:    []string{"No /v1-alpha endpoint matches"},
		},
		{
			name: "path wins over search",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects", Search: "security"},
			want: []string{"GET /v1-alpha/projects\n", "Area: Projects"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, isErr := exploreInsights(t, tc.args)
			if isErr != tc.wantErr {
				t.Fatalf("IsError = %v, want %v; text:\n%s", isErr, tc.wantErr, text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in:\n%s", want, text)
				}
			}
			for _, notWant := range tc.notWant {
				if strings.Contains(text, notWant) {
					t.Errorf("unexpected %q in:\n%s", notWant, text)
				}
			}
		})
	}

	t.Run("full list counts every endpoint", func(t *testing.T) {
		text, _ := exploreInsights(t, ExploreLFXInsightsArgs{})
		if got := strings.Count(text, "\n  GET /v1-alpha/"); got != routeCount {
			t.Errorf("listed %d endpoints, want %d", got, routeCount)
		}
	})
}

// TestExploreLFXInsightsDescribesEveryEndpoint: every route must describe
// without error, name every parameter and stay small enough to read in one
// tool result.
func TestExploreLFXInsightsDescribesEveryEndpoint(t *testing.T) {
	newInsightsStub(t)
	const maxDescribeBytes = 24 << 10
	for _, template := range insightsFixtureTemplates(t) {
		t.Run(template, func(t *testing.T) {
			text, isErr := exploreInsights(t, ExploreLFXInsightsArgs{Path: template})
			if isErr {
				t.Fatalf("describe failed: %s", text)
			}
			if !strings.HasPrefix(text, "GET "+template+"\n") {
				t.Errorf("described the wrong route:\n%s", text)
			}
			if !strings.Contains(text, "Response fields:\n") {
				t.Error("no response fields")
			}
			if len(text) > maxDescribeBytes {
				t.Errorf("description is %d bytes; cap is %d", len(text), maxDescribeBytes)
			}
		})
	}
}

// The spec is fetched from the API as the caller, so explore and query share
// one cached copy per pod and fail the same way.
func TestExploreLFXInsightsSpecSource(t *testing.T) {
	t.Run("shares the cached spec with query_lfx_insights", func(t *testing.T) {
		stub := newInsightsStub(t)
		fixInsightsClock(t, testInsightsNow)
		_, _ = exploreInsights(t, ExploreLFXInsightsArgs{})
		_, _ = exploreInsights(t, ExploreLFXInsightsArgs{Path: "/v1-alpha/projects"})
		decodeInsightsOutput(t, queryInsights(t, QueryLFXInsightsArgs{Path: "/projects/kubernetes"}))
		if got := stub.specFetches(); got != 1 {
			t.Errorf("fetched the spec %d times, want 1", got)
		}
	})

	t.Run("fetches the spec as the signed-in caller", func(t *testing.T) {
		stub := newInsightsStub(t)
		text, isErr := exploreInsights(t, ExploreLFXInsightsArgs{})
		if isErr {
			t.Fatalf("explore failed for a signed-in caller: %s", text)
		}
		if got := stub.auth0.exchanges(); len(got) != 1 || got[0] != insightsTestMCPToken {
			t.Errorf("exchanged subject tokens %v, want the caller's MCP token once", got)
		}
		for _, req := range stub.all() {
			if req.auth != insightsTestBearer {
				t.Errorf("%s sent Authorization %q, want the exchanged token", req.path, req.auth)
			}
		}
	})

	for name, req := range insightsCallersWithoutAUser {
		t.Run("refuses "+name+" before any request", func(t *testing.T) {
			stub := newInsightsStub(t)
			text, isErr := exploreInsightsAs(t, req, ExploreLFXInsightsArgs{})
			if !isErr || !strings.Contains(text, "signed-in") {
				t.Fatalf("want the signed-in user error, got %s", text)
			}
			if got := stub.all(); len(got) != 0 {
				t.Errorf("sent %d requests to the API, want none", len(got))
			}
			if got := stub.auth0.exchanges(); len(got) != 0 {
				t.Errorf("made %d token exchanges, want none", len(got))
			}
		})
	}

	t.Run("spec outage is a tool error", func(t *testing.T) {
		stub := newInsightsStub(t)
		stub.specStatus = http.StatusServiceUnavailable
		text, isErr := exploreInsights(t, ExploreLFXInsightsArgs{})
		if !isErr || !strings.Contains(text, "temporarily unavailable") {
			t.Fatalf("want the unavailable error, got %s", text)
		}
	})

	t.Run("not configured", func(t *testing.T) {
		SetInsightsConfig(nil)
		text, isErr := exploreInsights(t, ExploreLFXInsightsArgs{})
		if !isErr || !strings.Contains(text, "not configured") {
			t.Fatalf("want a not configured error, got %s", text)
		}
	})
}
