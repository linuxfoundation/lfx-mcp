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
)

const kubernetesProjectBody = `{"slug":"kubernetes","name":"Kubernetes","sourceId":"a0941000002wBz9AAE","description":null,"logoUrl":null,"softwareValue":null,"tags":[],"maturity":"Graduated","links":{"website":null,"linkedin":null,"github":null,"twitter":null},"repositories":[],"connectedPlatforms":["github"]}`

func respondWith(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func dataPaths(stub *insightsStub) []string {
	var paths []string
	for _, r := range stub.dataRequests() {
		paths = append(paths, r.path)
	}
	return paths
}

func TestResolveInsightsProject(t *testing.T) {
	cases := []struct {
		name        string
		slug        string
		status      int
		body        string
		wantSlug    string
		wantName    string
		wantSource  string
		wantUnknown bool
		wantPaths   []string
		want        []string
		wantAbsent  []string
		wantLog     string
	}{
		{
			name:       "known slug resolves to the Insights project",
			slug:       "kubernetes",
			status:     http.StatusOK,
			body:       kubernetesProjectBody,
			wantSlug:   "kubernetes",
			wantName:   "Kubernetes",
			wantSource: "a0941000002wBz9AAE",
			wantPaths:  []string{"/v1-alpha/projects/kubernetes"},
		},
		{
			name:        "unknown slug returns the candidates without retrying",
			slug:        "kubernets",
			status:      http.StatusNotFound,
			body:        projectNotFoundBody,
			wantUnknown: true,
			wantPaths:   []string{"/v1-alpha/projects/kubernets"},
			want:        []string{"Project not found", "k8s (Kubernetes)", "kubeflow (Kubeflow)", "Retry with one of these slugs"},
		},
		{
			name:        "unknown slug with no close project",
			slug:        "zzzz",
			status:      http.StatusNotFound,
			body:        noCandidatesBody,
			wantUnknown: true,
			wantPaths:   []string{"/v1-alpha/projects/zzzz"},
			want:        []string{"Project not found", "No project has a close slug"},
			wantAbsent:  []string{"Close matches"},
		},
		{
			name:      "an outage is not an unknown project",
			slug:      "kubernetes",
			status:    http.StatusServiceUnavailable,
			body:      upstreamUnavailableBody,
			wantPaths: []string{"/v1-alpha/projects/kubernetes"},
			want:      []string{"temporarily unavailable"},
			wantLog:   "WARN",
		},
		{
			name:      "a 200 that isn't a project is a failure",
			slug:      "kubernetes",
			status:    http.StatusOK,
			body:      `<html>maintenance</html>`,
			wantPaths: []string{"/v1-alpha/projects/kubernetes"},
			want:      []string{"temporarily unavailable"},
			wantLog:   "WARN",
		},
		{
			name: "empty slug is refused before any call",
			slug: "",
			want: []string{"project slug"},
		},
		{
			name: "slug with a path separator is refused before any call",
			slug: "../collections",
			want: []string{"project slug"},
		},
		{
			name: "dot segment is refused before any call",
			slug: "..",
			want: []string{"project slug"},
		},
		{
			name:        "a query is escaped into the slug, never sent as a query",
			slug:        "kubernetes?sourceId=x",
			status:      http.StatusNotFound,
			body:        noCandidatesBody,
			wantUnknown: true,
			wantPaths:   []string{"/v1-alpha/projects/kubernetes%3FsourceId=x"},
			want:        []string{"Project not found"},
		},
		{
			name:        "a non-ASCII slug is escaped and looked up",
			slug:        "kubernétes",
			status:      http.StatusNotFound,
			body:        projectNotFoundBody,
			wantUnknown: true,
			wantPaths:   []string{"/v1-alpha/projects/kubern%C3%A9tes"},
			want:        []string{"k8s (Kubernetes)"},
		},
		{
			name:        "a slug with a space is escaped and looked up",
			slug:        "kube rnetes",
			status:      http.StatusNotFound,
			body:        projectNotFoundBody,
			wantUnknown: true,
			wantPaths:   []string{"/v1-alpha/projects/kube%20rnetes"},
			want:        []string{"k8s (Kubernetes)"},
		},
		{
			name: "a control character is refused before any call",
			slug: "kube\nrnetes",
			want: []string{"project slug"},
		},
		{
			name: "invalid UTF-8 is refused before any call",
			slug: "kube\xffrnetes",
			want: []string{"project slug"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			stub.respond = respondWith(tc.status, tc.body)
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

			project, unknown, result := resolveInsightsProject(insightsCallContext(context.Background(), insightsCaller()), logger, insightsConfig.Client, tc.slug)

			if got := dataPaths(stub); strings.Join(got, ",") != strings.Join(tc.wantPaths, ",") {
				t.Errorf("requested %v, want %v", got, tc.wantPaths)
			}
			if unknown != tc.wantUnknown {
				t.Errorf("unknown = %v, want %v", unknown, tc.wantUnknown)
			}

			if tc.wantSlug != "" {
				if result != nil {
					t.Fatalf("result = %q, want a project", resultText(t, result))
				}
				if project.Slug != tc.wantSlug || project.Name != tc.wantName || project.SourceID != tc.wantSource {
					t.Errorf("project = %+v, want slug %q, name %q, sourceId %q", project, tc.wantSlug, tc.wantName, tc.wantSource)
				}
				return
			}

			if project != nil {
				t.Errorf("project = %+v, want nil", project)
			}
			if result == nil || !result.IsError {
				t.Fatalf("result = %+v, want a tool error", result)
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

func TestResolveInsightsProjectNullSourceID(t *testing.T) {
	stub := newInsightsStub(t)
	stub.respond = respondWith(http.StatusOK, `{"slug":"tiny","name":"Tiny","sourceId":null}`)

	project, _, result := resolveInsightsProject(insightsCallContext(context.Background(), insightsCaller()), slog.New(slog.DiscardHandler), insightsConfig.Client, "tiny")

	if result != nil {
		t.Fatalf("result = %q, want a project", resultText(t, result))
	}
	if project.SourceID != "" {
		t.Errorf("SourceID = %q, want empty for a project with no LFX identifier", project.SourceID)
	}
}

func TestQueryLFXInsights_UnknownProjectReturnsCandidates(t *testing.T) {
	const (
		metricPath  = "/projects/kubernets/contributors/active-contributors"
		metricURL   = "/v1-alpha/projects/kubernets/contributors/active-contributors"
		projectURL  = "/v1-alpha/projects/kubernets"
		collMetric  = "/collections/cncf/contributors/active-contributors"
		collURL     = "/v1-alpha/collections/cncf/contributors/active-contributors"
		projectPath = "/projects/kubernets"
	)
	cases := []struct {
		name          string
		path          string
		metricStatus  int
		metricBody    string
		projectStatus int
		projectBody   string
		wantPaths     []string
		want          []string
		wantAbsent    []string
	}{
		{
			name:          "a metric for an unknown slug fails upstream: the candidates come back",
			path:          metricPath,
			metricStatus:  http.StatusServiceUnavailable,
			metricBody:    upstreamUnavailableBody,
			projectStatus: http.StatusNotFound,
			projectBody:   projectNotFoundBody,
			wantPaths:     []string{metricURL, projectURL},
			want:          []string{"Project not found", "k8s (Kubernetes)", "Retry with one of these slugs"},
			wantAbsent:    []string{"temporarily unavailable"},
		},
		{
			name:          "a metric 404 without candidates gets them from the project route",
			path:          metricPath,
			metricStatus:  http.StatusNotFound,
			metricBody:    `{"statusCode":404,"code":"not_found","error":"Not Found","message":"Not found"}`,
			projectStatus: http.StatusNotFound,
			projectBody:   projectNotFoundBody,
			wantPaths:     []string{metricURL, projectURL},
			want:          []string{"k8s (Kubernetes)", "kubeflow (Kubeflow)"},
		},
		{
			name:          "an unknown slug with no close project says so",
			path:          metricPath,
			metricStatus:  http.StatusServiceUnavailable,
			metricBody:    upstreamUnavailableBody,
			projectStatus: http.StatusNotFound,
			projectBody:   noCandidatesBody,
			wantPaths:     []string{metricURL, projectURL},
			want:          []string{"No project has a close slug"},
		},
		{
			name:          "a known project keeps the metric's own error",
			path:          metricPath,
			metricStatus:  http.StatusServiceUnavailable,
			metricBody:    upstreamUnavailableBody,
			projectStatus: http.StatusOK,
			projectBody:   kubernetesProjectBody,
			wantPaths:     []string{metricURL, projectURL},
			want:          []string{insightsUnavailableMessage},
			wantAbsent:    []string{"Close matches"},
		},
		{
			name:          "the project route down too keeps the metric's own error",
			path:          metricPath,
			metricStatus:  http.StatusServiceUnavailable,
			metricBody:    upstreamUnavailableBody,
			projectStatus: http.StatusServiceUnavailable,
			projectBody:   upstreamUnavailableBody,
			wantPaths:     []string{metricURL, projectURL},
			want:          []string{insightsUnavailableMessage},
		},
		{
			name:         "the project route's own 404 already carries candidates: no second call",
			path:         projectPath,
			metricStatus: http.StatusNotFound,
			metricBody:   projectNotFoundBody,
			wantPaths:    []string{projectURL},
			want:         []string{"k8s (Kubernetes)"},
		},
		{
			name:         "a rate limit is not a reason to look the project up",
			path:         metricPath,
			metricStatus: http.StatusTooManyRequests,
			metricBody:   rateLimitedBody,
			wantPaths:    []string{metricURL},
			want:         []string{"rate limit"},
		},
		{
			name:         "a membership error is not a reason to look the project up",
			path:         metricPath,
			metricStatus: http.StatusForbidden,
			metricBody:   tierForbiddenBody,
			wantPaths:    []string{metricURL},
			want:         []string{"LFX membership"},
		},
		{
			name:         "collections are not looked up as projects",
			path:         collMetric,
			metricStatus: http.StatusServiceUnavailable,
			metricBody:   upstreamUnavailableBody,
			wantPaths:    []string{collURL},
			want:         []string{insightsUnavailableMessage},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newInsightsStub(t)
			fixInsightsClock(t, testInsightsNow)
			stub.respond = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() == projectURL && tc.path != projectPath {
					respondWith(tc.projectStatus, tc.projectBody)(w, r)
					return
				}
				respondWith(tc.metricStatus, tc.metricBody)(w, r)
			}

			params := map[string]any{"granularity": "monthly"}
			if tc.path == projectPath {
				params = nil
			}
			result := queryInsights(t, QueryLFXInsightsArgs{Path: tc.path, Params: params})

			text := insightsResultText(t, result)
			if !result.IsError {
				t.Fatalf("want a tool error, got %s", text)
			}
			if got := dataPaths(stub); strings.Join(got, ",") != strings.Join(tc.wantPaths, ",") {
				t.Errorf("requested %v, want %v", got, tc.wantPaths)
			}
			for _, r := range stub.dataRequests() {
				if r.auth != insightsTestBearer {
					t.Errorf("%s sent Authorization %q, want the caller's exchanged token", r.path, r.auth)
				}
			}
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
		})
	}
}

// TestQueryLFXInsights_EncodedSlugTypoReturnsCandidates pins that a typo
// with an escaped non-ASCII character, which passes path validation, gets the
// project's candidates rather than the sub-path's outage.
func TestQueryLFXInsights_EncodedSlugTypoReturnsCandidates(t *testing.T) {
	const (
		metricURL  = "/v1-alpha/projects/kubern%C3%A9tes/contributors/active-contributors"
		projectURL = "/v1-alpha/projects/kubern%C3%A9tes"
	)
	stub := newInsightsStub(t)
	fixInsightsClock(t, testInsightsNow)
	stub.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == projectURL {
			respondWith(http.StatusNotFound, projectNotFoundBody)(w, r)
			return
		}
		respondWith(http.StatusServiceUnavailable, upstreamUnavailableBody)(w, r)
	}

	result := queryInsights(t, QueryLFXInsightsArgs{
		Path:   "/projects/kubern%C3%A9tes/contributors/active-contributors",
		Params: map[string]any{"granularity": "monthly"},
	})

	text := insightsResultText(t, result)
	if !result.IsError {
		t.Fatalf("want a tool error, got %s", text)
	}
	if got, want := strings.Join(dataPaths(stub), ","), metricURL+","+projectURL; got != want {
		t.Errorf("requested %s, want %s", got, want)
	}
	if !strings.Contains(text, "k8s (Kubernetes)") || strings.Contains(text, "temporarily unavailable") {
		t.Errorf("tool error %q, want the candidates and no outage", text)
	}
}
