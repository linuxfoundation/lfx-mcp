// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package insightsspec holds an embedded snapshot of the LFX Insights API's
// /v1-alpha OpenAPI document and the parts of it the MCP tools read.
package insightsspec

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

func loadV1Alpha(t *testing.T) *Spec {
	t.Helper()
	spec, err := V1Alpha()
	if err != nil {
		t.Fatalf("V1Alpha: %v", err)
	}
	return spec
}

func TestV1AlphaSnapshotIsTheVersionedGetSurface(t *testing.T) {
	spec := loadV1Alpha(t)
	if spec.Version != "1.0.0-alpha" {
		t.Errorf("version = %q, want 1.0.0-alpha", spec.Version)
	}
	if len(spec.Operations) < 50 {
		t.Fatalf("only %d operations; the snapshot looks truncated", len(spec.Operations))
	}
	paths := make([]string, 0, len(spec.Operations))
	for _, op := range spec.Operations {
		paths = append(paths, op.Path)
		if op.Method != "GET" {
			t.Errorf("%s %s: only GET is expected", op.Method, op.Path)
		}
		if !strings.HasPrefix(op.Path, "/v1-alpha/") {
			t.Errorf("%s is outside /v1-alpha/", op.Path)
		}
		if op.Summary == "" || op.Tag == "" {
			t.Errorf("%s has no summary or tag", op.Path)
		}
		if op.Response == nil || op.Response.Type != "object" {
			t.Errorf("%s has no JSON object response schema", op.Path)
		}
	}
	if !sort.StringsAreSorted(paths) {
		t.Error("operations are not sorted by path")
	}
}

func TestV1AlphaReturnsTheSameParsedSpec(t *testing.T) {
	if loadV1Alpha(t) != loadV1Alpha(t) {
		t.Error("V1Alpha parsed the snapshot twice")
	}
}

func TestV1AlphaSourceNamesAnInsightsCommit(t *testing.T) {
	raw, err := os.ReadFile("v1-alpha.source")
	if err != nil {
		t.Fatalf("read v1-alpha.source: %v", err)
	}
	if !regexp.MustCompile(`^linuxfoundation/insights@[0-9a-f]{40}\n$`).Match(raw) {
		t.Errorf("v1-alpha.source = %q, want linuxfoundation/insights@<sha>", raw)
	}
}

func TestMatch(t *testing.T) {
	spec := loadV1Alpha(t)
	for _, tc := range []struct {
		name       string
		method     string
		path       string
		wantPath   string
		wantParams map[string]string
	}{
		{"list route", "GET", "/v1-alpha/projects", "/v1-alpha/projects", map[string]string{}},
		{"concrete slug", "GET", "/v1-alpha/projects/kubernetes", "/v1-alpha/projects/{slug}", map[string]string{"slug": "kubernetes"}},
		{"template itself", "GET", "/v1-alpha/projects/{slug}/development/active-days", "/v1-alpha/projects/{slug}/development/active-days", map[string]string{"slug": "{slug}"}},
		{"collection route", "GET", "/v1-alpha/collections/cncf/contributors/active-contributors", "/v1-alpha/collections/{slug}/contributors/active-contributors", map[string]string{"slug": "cncf"}},
		{"literal beats param", "GET", "/v1-alpha/repositories/collections", "/v1-alpha/repositories/collections", map[string]string{}},
		{"lowercase method", "get", "/v1-alpha/leaderboards", "/v1-alpha/leaderboards", map[string]string{}},
		{"unknown route", "GET", "/v1-alpha/projects/kubernetes/nope", "", nil},
		{"other version", "GET", "/v1/projects", "", nil},
		{"write method", "POST", "/v1-alpha/projects", "", nil},
		{"empty param segment", "GET", "/v1-alpha/projects//collections", "", nil},
		{"trailing slash", "GET", "/v1-alpha/projects/", "", nil},
		{"dot-dot param", "GET", "/v1-alpha/projects/../collections", "", nil},
		{"dot param", "GET", "/v1-alpha/projects/./collections", "", nil},
		{"query string is not stripped", "GET", "/v1-alpha/projects?search=k8s", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op, params, ok := spec.Match(tc.method, tc.path)
			if tc.wantPath == "" {
				if ok {
					t.Fatalf("matched %s, want no match", op.Path)
				}
				return
			}
			if !ok {
				t.Fatalf("no match, want %s", tc.wantPath)
			}
			if op.Path != tc.wantPath {
				t.Errorf("matched %s, want %s", op.Path, tc.wantPath)
			}
			if !reflect.DeepEqual(params, tc.wantParams) {
				t.Errorf("params = %v, want %v", params, tc.wantParams)
			}
		})
	}
}

func TestParametersCarryTheirConstraints(t *testing.T) {
	spec := loadV1Alpha(t)
	op, _, ok := spec.Match("GET", "/v1-alpha/projects/x/contributors/contributor-leaderboard")
	if !ok {
		t.Fatal("contributor leaderboard not in the snapshot")
	}
	byName := map[string]Parameter{}
	for _, p := range op.Parameters {
		byName[p.Name] = p
	}
	for _, tc := range []struct {
		name  string
		check func(Parameter) bool
	}{
		{"slug", func(p Parameter) bool { return p.In == "path" && p.Required }},
		{"repos", func(p Parameter) bool {
			return p.In == "query" && p.Schema.Type == "array" && p.Schema.Items.Type == "string"
		}},
		{"startDate", func(p Parameter) bool { return p.Schema.Format == "date" && p.Description != "" }},
		{"pageSize", func(p Parameter) bool {
			return *p.Schema.Minimum == 1 && *p.Schema.Maximum == 200 && p.Schema.Default == float64(50)
		}},
		{"includeCollaborations", func(p Parameter) bool { return p.Schema.Default == false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := byName[tc.name]
			if !ok {
				t.Fatalf("no %s parameter", tc.name)
			}
			if !tc.check(p) {
				t.Errorf("%s = %+v (schema %+v)", tc.name, p, p.Schema)
			}
		})
	}

	active, _, _ := spec.Match("GET", "/v1-alpha/projects/x/development/active-days")
	for _, p := range active.Parameters {
		if p.Name == "granularity" {
			if !p.Required || !reflect.DeepEqual(p.Schema.Enum, []any{"daily", "weekly", "monthly", "quarterly", "yearly"}) {
				t.Errorf("granularity = %+v (schema %+v)", p, p.Schema)
			}
			return
		}
	}
	t.Error("active-days has no granularity parameter")
}

func TestResponseSchemaKeepsNestedFields(t *testing.T) {
	spec := loadV1Alpha(t)
	op, _, _ := spec.Match("GET", "/v1-alpha/projects/x/contributors/contributor-leaderboard")
	data, ok := op.Response.Properties["data"]
	if !ok || data.Type != "array" || data.Items == nil {
		t.Fatalf("data = %+v, want an array", data)
	}
	name, ok := data.Items.Properties["name"]
	if !ok || name.Type != "string" || name.Description == "" {
		t.Errorf("data[].name = %+v", name)
	}
	if !slices.Contains(op.Response.Required, "nextCursor") {
		t.Errorf("required = %v, want nextCursor", op.Response.Required)
	}
}
