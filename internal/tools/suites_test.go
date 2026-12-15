// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestParseSuites(t *testing.T) {
	long := strings.Repeat("a", 65)
	many := make([]string, 0, 20)
	for i := range 20 {
		many = append(many, "s"+string(rune('a'+i)))
	}

	cases := []struct {
		name   string
		query  url.Values
		header http.Header
		want   map[string]bool
	}{
		{name: "nothing", want: nil},
		{name: "empty parameter", query: url.Values{"suites": {""}}, want: nil},
		{name: "only commas", query: url.Values{"suites": {",,"}}, want: nil},
		{name: "one suite", query: url.Values{"suites": {"insights-tools"}}, want: map[string]bool{"insights-tools": true}},
		{name: "list with spaces", query: url.Values{"suites": {" a , b ,"}}, want: map[string]bool{"a": true, "b": true}},
		{name: "repeated parameter", query: url.Values{"suites": {"a", "b"}}, want: map[string]bool{"a": true, "b": true}},
		{name: "header", header: http.Header{"X-Lfx-Mcp-Suites": {"a,b"}}, want: map[string]bool{"a": true, "b": true}},
		{name: "parameter and header", query: url.Values{"suites": {"a"}}, header: http.Header{"X-Lfx-Mcp-Suites": {"b"}}, want: map[string]bool{"a": true, "b": true}},
		{name: "upper case is not a name", query: url.Values{"suites": {"INSIGHTS-TOOLS"}}, want: nil},
		{name: "other characters", query: url.Values{"suites": {"a_b,a.b,a b,a/b,ok"}}, want: map[string]bool{"ok": true}},
		{name: "over 64 bytes", query: url.Values{"suites": {long + ",ok"}}, want: map[string]bool{"ok": true}},
		{name: "64 bytes", query: url.Values{"suites": {long[:64]}}, want: map[string]bool{long[:64]: true}},
		{name: "unknown names are returned", query: url.Values{"suites": {"nope"}}, want: map[string]bool{"nope": true}},
		{name: "repeated header", header: http.Header{"X-Lfx-Mcp-Suites": {"a", "b"}}, want: map[string]bool{"a": true, "b": true}},
		{name: "header with invalid names", header: http.Header{"X-Lfx-Mcp-Suites": {"A,b_c, ok"}}, want: map[string]bool{"ok": true}},
		{name: "repeats count towards the 16", query: url.Values{"suites": {strings.Repeat("a,", 16) + "ok"}}, want: map[string]bool{"a": true}},
		{name: "other parameters", query: url.Values{"suite": {"a"}, "toolsets": {"b"}}, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header := tc.header
			if header == nil {
				header = http.Header{}
			}
			if got := ParseSuites(tc.query, header); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseSuites = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("at most 16 names are read", func(t *testing.T) {
		got := ParseSuites(url.Values{"suites": {strings.Join(many, ",")}}, http.Header{})
		if len(got) != 16 {
			t.Fatalf("read %d names, want 16", len(got))
		}
		for _, name := range many[16:] {
			if got[name] {
				t.Errorf("%s was read after the first 16 names", name)
			}
		}
	})

	t.Run("the 16 are read across parameter and header", func(t *testing.T) {
		got := ParseSuites(url.Values{"suites": {strings.Join(many[:10], ",")}}, http.Header{"X-Lfx-Mcp-Suites": {strings.Join(many[10:], ",")}})
		if len(got) != 16 || !got[many[15]] || got[many[16]] {
			t.Errorf("ParseSuites = %v, want the first 16 names: 10 from the parameter, then 6 from the header", got)
		}
	})

	t.Run("invalid names count towards the 16", func(t *testing.T) {
		list := strings.Repeat("BAD,", 16) + "ok"
		if got := ParseSuites(url.Values{"suites": {list}}, http.Header{}); got != nil {
			t.Errorf("ParseSuites = %v, want nil: the 17th name is not read", got)
		}
	})
}

// TestToolSuites_InsightsTools pins the Insights tools to their suite, so
// that the tools land hidden: when they are registered, a caller sees them
// only with ?suites=insights-tools until their lines here are deleted.
func TestToolSuites_InsightsTools(t *testing.T) {
	for _, name := range []string{"explore_lfx_insights", "query_lfx_insights"} {
		if got := ToolSuites[name]; got != SuiteInsightsTools {
			t.Errorf("ToolSuites[%q] = %q, want %q", name, got, SuiteInsightsTools)
		}
	}
	if !IsKnownSuite(SuiteInsightsTools) {
		t.Errorf("%s is not a known suite", SuiteInsightsTools)
	}
	if IsKnownSuite("nope") {
		t.Error("an unused name is reported as a known suite")
	}
}

// TestToolSuites_NamesCanBeSelected pins that every suite in ToolSuites can
// be selected: a suite whose name ParseSuites would drop could never be
// installed.
func TestToolSuites_NamesCanBeSelected(t *testing.T) {
	for tool, suite := range ToolSuites {
		if got := ParseSuites(url.Values{"suites": {suite}}, http.Header{}); !got[suite] {
			t.Errorf("suite %q of %s cannot be selected", suite, tool)
		}
	}
}
