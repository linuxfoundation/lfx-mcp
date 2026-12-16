// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/insightstest"
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type staticToken string

func (s staticToken) GetToken(context.Context) (string, error) { return string(s), nil }

// TestInsightsFixturesMapToToolResults sends each prod response shape through
// the real service API client, so the mapping sees the status, headers and
// body exactly as they come off the wire, Retry-After included.
func TestInsightsFixturesMapToToolResults(t *testing.T) {
	cases := []struct {
		fixture string
		path    string
		wantNil bool
		want    []string
		wantLog string
	}{
		{
			fixture: insightstest.ProjectOK,
			path:    "/projects/kubernetes",
			wantNil: true,
		},
		{
			fixture: insightstest.Unauthorized,
			path:    "/projects/kubernetes",
			want:    []string{"unauthorized", "retrying won't help"},
			wantLog: "insights API rejected the exchanged token",
		},
		{
			fixture: insightstest.TierForbidden,
			path:    "/organizations/acme/contributions",
			want:    []string{"premium tier", insightsTierDocsURL},
		},
		{
			fixture: insightstest.ProjectNotFound,
			path:    "/projects/kuberntes",
			want:    []string{"Project not found", "k8s (Kubernetes), kuberay (KubeRay)", "Retry with one of these slugs"},
		},
		{
			fixture: insightstest.RateLimited,
			path:    "/projects/kubernetes",
			want:    []string{"rate limit", "Wait 1 second (Retry-After)", "one at a time"},
		},
		{
			fixture: insightstest.UpstreamUnavailable,
			path:    "/projects/kubernetes",
			want:    []string{insightsUnavailableMessage},
			wantLog: "insights API unavailable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			worker := insightstest.NewWorker(t)
			worker.RespondAll(tc.fixture)
			client, err := serviceapi.NewClient(serviceapi.Config{
				BaseURL:     worker.URL + "/v1-alpha",
				TokenSource: staticToken("insights-token"),
				HTTPClient:  &http.Client{},
			})
			if err != nil {
				t.Fatal(err)
			}

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			resp, err := client.GetResponse(context.Background(), tc.path, nil)
			result := insightsErrorResult(context.Background(), logger, tc.path, resp, err)

			if tc.wantNil {
				if result != nil {
					t.Fatalf("result = %+v, want nil for a success", result)
				}
				return
			}
			if result == nil || !result.IsError {
				t.Fatalf("result = %+v, want a tool error", result)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("result %q does not contain %q", text, want)
				}
			}
			if !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("logs %q, want %q", logs.String(), tc.wantLog)
			}
			if strings.Contains(logs.String(), "insights-token") {
				t.Errorf("the bearer token reached the log: %s", logs.String())
			}
		})
	}
}
