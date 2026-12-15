// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
)

// The bodies below are the shapes the Insights API and its Worker send, from
// api/src/lib/errors.ts, api/src/versions/v1-alpha/projects.ts and
// workers/api-gateway/src/index.ts in linuxfoundation/insights.
const (
	workerUnauthorizedBody  = `{"statusCode":401,"code":"unauthorized","error":"Unauthorized","message":"A valid personal access token or LFX access token is required"}`
	tierForbiddenBody       = `{"statusCode":403,"code":"tier_forbidden","error":"Forbidden","message":"This endpoint requires the premium tier"}`
	projectNotFoundBody     = `{"statusCode":404,"code":"not_found","error":"Not Found","message":"Project not found","candidates":[{"slug":"k8s","name":"Kubernetes"},{"slug":"kubeflow","name":"Kubeflow"}]}`
	noCandidatesBody        = `{"statusCode":404,"code":"not_found","error":"Not Found","message":"Project not found","candidates":[]}`
	routeNotFoundBody       = `{"message":"Route GET:/v1-alpha/nope not found","error":"Not Found","statusCode":404}`
	rateLimitedBody         = `{"statusCode":429,"code":"rate_limit_exceeded","error":"Too Many Requests","message":"Rate limit of 5 requests per second exceeded"}`
	upstreamUnavailableBody = `{"statusCode":503,"code":"upstream_unavailable","error":"Service Unavailable","message":"An upstream data source is unavailable"}`
	internalErrorBody       = `{"statusCode":500,"error":"Internal Server Error","message":"connect ECONNREFUSED 10.0.0.12:7181"}`
	invalidRequestBody      = `{"statusCode":400,"code":"invalid_request","error":"Bad Request","message":"querystring must have required property 'startDate'"}`
	unknownForbiddenBody    = `{"statusCode":403,"code":"org_suspended","error":"Forbidden","message":"This organization is suspended"}`
)

func insightsResponse(status int, body string, header ...string) *serviceapi.Response {
	h := http.Header{}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	return &serviceapi.Response{StatusCode: status, Header: h, Body: []byte(body)}
}

func TestInsightsErrorResult(t *testing.T) {
	cases := []struct {
		name       string
		resp       *serviceapi.Response
		err        error
		wantNil    bool
		want       []string
		wantAbsent []string
		wantLog    string
	}{
		{
			name:    "success is not an error",
			resp:    insightsResponse(http.StatusOK, `{"slug":"kubernetes"}`),
			wantNil: true,
		},
		{
			name:       "caller without a signed-in user",
			err:        fmt.Errorf("failed to get bearer token: %w", lfxv2.ErrNoUserToken),
			want:       []string{"signed-in", "Sign in"},
			wantAbsent: []string{"temporarily unavailable"},
		},
		{
			name:    "token exchange or network failure",
			err:     errors.New("request failed: dial tcp: i/o timeout"),
			want:    []string{"temporarily unavailable"},
			wantLog: "WARN",
		},
		{
			name:       "401 from the Worker",
			resp:       insightsResponse(http.StatusUnauthorized, workerUnauthorizedBody, "WWW-Authenticate", "Bearer"),
			want:       []string{"unauthorized", "retrying won't help"},
			wantAbsent: []string{"personal access token"},
			wantLog:    "ERROR",
		},
		{
			name: "403 tier_forbidden",
			resp: insightsResponse(http.StatusForbidden, tierForbiddenBody),
			want: []string{"LFX membership", "premium tier", insightsTierDocsURL},
		},
		{
			name:       "403 with an unknown code is treated as any 403",
			resp:       insightsResponse(http.StatusForbidden, unknownForbiddenBody),
			want:       []string{"403", "This organization is suspended"},
			wantAbsent: []string{"LFX membership", insightsTierDocsURL},
		},
		{
			name: "404 for an unknown project slug passes the candidates through",
			resp: insightsResponse(http.StatusNotFound, projectNotFoundBody),
			want: []string{"Project not found", "k8s (Kubernetes)", "kubeflow (Kubeflow)"},
		},
		{
			name:       "404 with no close slug",
			resp:       insightsResponse(http.StatusNotFound, noCandidatesBody),
			want:       []string{"Project not found", "No project has a close slug"},
			wantAbsent: []string{"Close matches"},
		},
		{
			name:       "404 for a path that matches no route has no code",
			resp:       insightsResponse(http.StatusNotFound, routeNotFoundBody),
			want:       []string{"Route GET:/v1-alpha/nope not found"},
			wantAbsent: []string{"Close matches", "No project has a close slug", "access"},
		},
		{
			name: "429 with Retry-After",
			resp: insightsResponse(http.StatusTooManyRequests, rateLimitedBody, "Retry-After", "2"),
			want: []string{"rate limit", "Wait 2 seconds", "one at a time", "not in parallel"},
		},
		{
			name: "429 with a one-second Retry-After",
			resp: insightsResponse(http.StatusTooManyRequests, rateLimitedBody, "Retry-After", "1"),
			want: []string{"Wait 1 second ", "not in parallel"},
		},
		{
			name: "429 without Retry-After",
			resp: insightsResponse(http.StatusTooManyRequests, rateLimitedBody),
			want: []string{"Wait a few seconds", "not in parallel"},
		},
		{
			name:       "503 upstream_unavailable",
			resp:       insightsResponse(http.StatusServiceUnavailable, upstreamUnavailableBody),
			want:       []string{"temporarily unavailable"},
			wantAbsent: []string{"upstream data source"},
			wantLog:    "WARN",
		},
		{
			name:       "500 does not leak the server's message",
			resp:       insightsResponse(http.StatusInternalServerError, internalErrorBody),
			want:       []string{"temporarily unavailable"},
			wantAbsent: []string{"ECONNREFUSED", "10.0.0.12"},
			wantLog:    "WARN",
		},
		{
			name:    "502 from the edge with a non-JSON body",
			resp:    insightsResponse(http.StatusBadGateway, `<html><body>502 Bad Gateway</body></html>`),
			want:    []string{"temporarily unavailable"},
			wantLog: "WARN",
		},
		{
			name:       "401 whose body could not be read is still a 401",
			resp:       &serviceapi.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}},
			err:        errors.New("failed to read response body: unexpected EOF"),
			want:       []string{"unauthorized", "retrying won't help"},
			wantAbsent: []string{"temporarily unavailable"},
			wantLog:    "ERROR",
		},
		{
			name: "429 whose body could not be read keeps Retry-After",
			resp: &serviceapi.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"2"}}},
			err:  errors.New("failed to read response body: unexpected EOF"),
			want: []string{"Wait 2 seconds", "not in parallel"},
		},
		{
			name:    "2xx whose body could not be read is a failure",
			resp:    &serviceapi.Response{StatusCode: http.StatusOK, Header: http.Header{}},
			err:     errors.New("failed to read response body: unexpected EOF"),
			want:    []string{"temporarily unavailable"},
			wantLog: "WARN",
		},
		{
			name: "other 4xx carries the API's code and message",
			resp: insightsResponse(http.StatusBadRequest, invalidRequestBody),
			want: []string{"400", "invalid_request", "required property 'startDate'"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

			result := insightsErrorResult(context.Background(), logger, "/projects/kubernets", tc.resp, tc.err)

			if tc.wantNil {
				if result != nil {
					t.Fatalf("result = %+v, want nil", result)
				}
				return
			}
			if result == nil {
				t.Fatal("result = nil, want a tool error")
			}
			if !result.IsError {
				t.Error("IsError = false, want true")
			}
			text := resultText(t, result)
			for _, s := range tc.want {
				if !strings.Contains(text, s) {
					t.Errorf("tool error %q does not contain %q", text, s)
				}
			}
			for _, s := range tc.wantAbsent {
				if strings.Contains(text, s) {
					t.Errorf("tool error %q contains %q", text, s)
				}
			}

			gotLog := logLevels(t, logs.Bytes())
			if tc.wantLog == "" && len(gotLog) > 0 {
				t.Errorf("logged %v, want nothing", gotLog)
			}
			if tc.wantLog != "" && (len(gotLog) != 1 || gotLog[0] != tc.wantLog) {
				t.Errorf("logged %v, want one %s record", gotLog, tc.wantLog)
			}
		})
	}
}

func logLevels(t *testing.T, logs []byte) []string {
	t.Helper()
	var levels []string
	for _, line := range bytes.Split(bytes.TrimSpace(logs), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var record struct {
			Level string `json:"level"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		levels = append(levels, record.Level)
	}
	return levels
}
