// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/insightsspec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func callExploreLFXInsights(t *testing.T, args ExploreLFXInsightsArgs) (string, bool) {
	t.Helper()
	res, _, err := handleExploreLFXInsights(context.Background(), &mcp.CallToolRequest{}, args)
	if err != nil {
		t.Fatalf("handler returned a protocol error: %v", err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("got %d content items, want 1", len(res.Content))
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want text", res.Content[0])
	}
	return text.Text, res.IsError
}

// withoutInsightsConfig proves the tool reads only the embedded snapshot: it
// must answer before a caller is signed in or the API client is configured.
func withoutInsightsConfig(t *testing.T) {
	t.Helper()
	saved := insightsConfig
	insightsConfig = nil
	t.Cleanup(func() { insightsConfig = saved })
}

func TestExploreLFXInsightsRegistration(t *testing.T) {
	tool := listRegisteredTool(t, "explore_lfx_insights", RegisterExploreLFXInsights)

	if n := len(tool.Description); n > schemaDescriptionBudget {
		t.Errorf("description is %d bytes; budget is %d", n, schemaDescriptionBudget)
	}
	if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
		t.Error("explore_lfx_insights must be ReadOnlyHint")
	}
	if tool.Annotations == nil || tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
		t.Error("explore_lfx_insights reads an embedded snapshot and must set OpenWorldHint false")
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
		"endDate exclusive",
		"backfill",
	} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("description missing %q", want)
		}
	}
}

func TestExploreLFXInsightsResults(t *testing.T) {
	withoutInsightsConfig(t)
	spec, err := insightsspec.V1Alpha()
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	endpointCount := len(spec.Operations)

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
				"GET /v1-alpha/projects/{slug}/development/active-days - Get active days (required: granularity)",
				"GET /v1-alpha/collections/{slug}/contributors/contributor-leaderboard",
				"GET /v1-alpha/organizations/{slug}",
			},
		},
		{
			name:    "search narrows the list",
			args:    ExploreLFXInsightsArgs{Search: "leaderboard"},
			want:    []string{"/v1-alpha/projects/{slug}/contributors/contributor-leaderboard", "/v1-alpha/leaderboards/{type}"},
			notWant: []string{"/popularity/stars", "/v1-alpha/projects - "},
		},
		{
			name:    "search words must all match, in any case",
			args:    ExploreLFXInsightsArgs{Search: "Organization LEADERBOARD"},
			want:    []string{"/contributors/organization-leaderboard"},
			notWant: []string{"/contributors/contributor-leaderboard"},
		},
		{
			name:    "search matches the area name",
			args:    ExploreLFXInsightsArgs{Search: "security"},
			want:    []string{"/security/assessment", "/security/vulnerabilities/by-severity"},
			notWant: []string{"/development/"},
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
				"- startDate (query, string, date): Start of the period",
				"- pageSize (query, integer, 1 to 200, default 50)",
				"- includeCollaborations (query, boolean, default false)",
				"Response fields:",
				"- data (array of object, required)",
				"- data[].name (string, required): The contributor's display name.",
				"- nextCursor",
			},
		},
		{
			name: "enum parameters list their values",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/{slug}/development/active-days"},
			want: []string{
				"- granularity (query, required, string, one of: daily, weekly, monthly, quarterly, yearly)",
				"- summary.percentageChange (number, nullable, required)",
			},
		},
		{
			name: "concrete path resolves to its template",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/kubernetes/popularity/stars"},
			want: []string{
				"GET /v1-alpha/projects/{slug}/popularity/stars\n",
				"Matched with slug=kubernetes.",
			},
		},
		{
			name: "path without the version prefix, a method or a query string",
			args: ExploreLFXInsightsArgs{Path: "GET projects/kubernetes/popularity/stars?granularity=monthly"},
			want: []string{"GET /v1-alpha/projects/{slug}/popularity/stars\n", "Matched with slug=kubernetes."},
		},
		{
			name: "literal route is not taken for a parameter",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/repositories/collections"},
			want: []string{"GET /v1-alpha/repositories/collections\n", "- url (query, required, string"},
		},
		{
			name:    "unknown path is an error that points at near routes",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/kubernetes/stars"},
			wantErr: true,
			want:    []string{"No /v1-alpha endpoint matches", "/v1-alpha/projects/{slug}/popularity/stars"},
		},
		{
			name:    "unknown path with no near route says how to list",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/zzzz"},
			wantErr: true,
			want:    []string{"No /v1-alpha endpoint matches", "without path"},
		},
		{
			name:    "traversal never matches",
			args:    ExploreLFXInsightsArgs{Path: "/v1-alpha/projects/../collections"},
			wantErr: true,
			want:    []string{"No /v1-alpha endpoint matches"},
		},
		{
			name: "path wins over search",
			args: ExploreLFXInsightsArgs{Path: "/v1-alpha/projects", Search: "stars"},
			want: []string{"GET /v1-alpha/projects\n", "Area: Projects"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, isErr := callExploreLFXInsights(t, tc.args)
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
		text, _ := callExploreLFXInsights(t, ExploreLFXInsightsArgs{})
		if got := strings.Count(text, "\n  GET /v1-alpha/"); got != endpointCount {
			t.Errorf("listed %d endpoints, want %d", got, endpointCount)
		}
	})
}

// TestExploreLFXInsightsDescribesEveryEndpoint keeps a refreshed snapshot
// honest: every route must describe without error, name every parameter and
// stay small enough to read in one tool result.
func TestExploreLFXInsightsDescribesEveryEndpoint(t *testing.T) {
	withoutInsightsConfig(t)
	spec, err := insightsspec.V1Alpha()
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	const maxDescribeBytes = 24 << 10
	for _, op := range spec.Operations {
		t.Run(op.Path, func(t *testing.T) {
			text, isErr := callExploreLFXInsights(t, ExploreLFXInsightsArgs{Path: op.Path})
			if isErr {
				t.Fatalf("describe failed: %s", text)
			}
			if !strings.HasPrefix(text, "GET "+op.Path+"\n") {
				t.Errorf("described the wrong route:\n%s", text)
			}
			for _, p := range op.Parameters {
				if !strings.Contains(text, "- "+p.Name+" ("+p.In) {
					t.Errorf("parameter %s missing", p.Name)
				}
			}
			if len(text) > maxDescribeBytes {
				t.Errorf("description is %d bytes; cap is %d", len(text), maxDescribeBytes)
			}
		})
	}
}
