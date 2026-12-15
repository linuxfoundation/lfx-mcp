// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"os"
	"reflect"
	"slices"
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// insightsTools are the tools newServerWithSuites registers only for a
// request that selects the insights-tools suite, from a signed-in person
// (tools.IsSignedInPersonCaller) with a read or manage scope, on a server
// with the Insights API configured.
var insightsTools = []string{
	"query_lfx_insights",
	"explore_lfx_insights",
}

// insightsGateCases is every kind of caller newServer can be handed, with
// whether the Insights tools must be listed for it. explore_lfx_insights
// serves a cached spec without asking upstream who the caller is, so the
// registration gate is the only thing keeping it from a caller with no
// signed-in person behind it.
var insightsGateCases = []struct {
	name  string
	mode  string
	token *auth.TokenInfo
	want  bool
}{
	{"no token, stdio mode", "stdio", nil, false},
	{"no token on an HTTP server (no auth servers)", "http", nil, false},
	{"no token, mode not set", "", nil, false},
	{"plain reader", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}}, true},
	{"plain manager", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}}, true},
	{"manage scope only", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeManage}}, true},
	{"lf_staff with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true}}, true},
	{"signed in without a read or manage scope", "http", &auth.TokenInfo{Scopes: []string{}}, false},
	{"machine account with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false},
	{"machine account with lf_staff", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true, tools.ClaimLFStaff: true}}, false},
	{"static API key", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}}, false},
}

var insightsSuite = map[string]bool{tools.SuiteInsightsTools: true}

var signedInReader = &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x"}}

func withInsightsConfigured(t *testing.T) {
	t.Helper()
	cfg, err := newInsightsConfig(newInsightsStubs(t).cfg, nil)
	if err != nil || cfg == nil {
		t.Fatalf("newInsightsConfig = %v, %v", cfg, err)
	}
	tools.SetInsightsConfig(cfg)
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })
}

// TestInsightsToolsAreDefault pins that a deployment on the default tools
// list needs no tools setting for the Insights tools: the suite and the
// Insights API configuration decide whether they are listed.
func TestInsightsToolsAreDefault(t *testing.T) {
	for _, name := range insightsTools {
		if !slices.Contains(defaultTools, name) {
			t.Errorf("%s is not in defaultTools", name)
		}
	}
}

// TestNewServer_InsightsToolsAreSignedInOnly pins the gate in both
// terminology modes: the tools are listed for a signed-in person with a read
// or manage scope, and for no other caller.
func TestNewServer_InsightsToolsAreSignedInOnly(t *testing.T) {
	withInsightsConfigured(t)
	for _, groups := range []bool{false, true} {
		for _, tc := range insightsGateCases {
			listed := listedToolsForSuites(t, Config{Mode: tc.mode, Tools: insightsTools, CommitteesAsGroups: groups}, tc.token, insightsSuite)
			for _, name := range insightsTools {
				if listed[name] != tc.want {
					t.Errorf("groups=%v, %s: %s listed = %v, want %v", groups, tc.name, name, listed[name], tc.want)
				}
			}
			if !tc.want && len(listed) != 0 {
				t.Errorf("groups=%v, %s: want nothing listed, got %v", groups, tc.name, listed)
			}
		}
	}
}

func TestNewServer_InsightsToolsNeedTheAPIConfigured(t *testing.T) {
	tools.SetInsightsConfig(nil)
	if listed := listedToolsForSuites(t, Config{Mode: "http", Tools: insightsTools}, signedInReader, insightsSuite); len(listed) != 0 {
		t.Errorf("Insights API not configured: want nothing listed, got %v", listed)
	}
	tools.SetInsightsConfig(&tools.InsightsConfig{APIURL: "https://insights.example"})
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })
	if listed := listedToolsForSuites(t, Config{Mode: "http", Tools: insightsTools}, signedInReader, insightsSuite); len(listed) != 0 {
		t.Errorf("Insights config without a client: want nothing listed, got %v", listed)
	}
}

func TestNewServer_InsightsToolsAreEnabledByName(t *testing.T) {
	withInsightsConfigured(t)
	for _, name := range insightsTools {
		listed := listedToolsForSuites(t, Config{Mode: "http", Tools: []string{name}}, signedInReader, insightsSuite)
		if want := map[string]bool{name: true}; !reflect.DeepEqual(listed, want) {
			t.Errorf("enabling only %s: listed %v, want %v", name, listed, want)
		}
	}
	withSuite := listedToolsForSuites(t, Config{Mode: "http", Tools: defaultTools}, signedInReader, insightsSuite)
	withoutSuite := listedToolsForSuites(t, Config{Mode: "http", Tools: defaultTools}, signedInReader, nil)
	for _, name := range insightsTools {
		if !withSuite[name] {
			t.Errorf("default tools with the suite: %s not listed", name)
		}
		if withoutSuite[name] {
			t.Errorf("default tools without the suite: %s listed", name)
		}
	}
}

// TestNewServer_InsightsToolsChangeNoOtherListing pins that, for every
// caller, enabling the Insights tools adds at most those two tools and
// leaves every other tool's listing byte for byte as it was.
func TestNewServer_InsightsToolsChangeNoOtherListing(t *testing.T) {
	withInsightsConfigured(t)
	all := slices.DeleteFunc(slices.Concat(defaultTools, staffOnlyTools), func(name string) bool { return slices.Contains(insightsTools, name) })
	for _, tc := range insightsGateCases {
		with := listedToolJSONForSuites(t, Config{Mode: tc.mode, Tools: slices.Concat(all, insightsTools)}, tc.token, insightsSuite)
		without := listedToolJSONForSuites(t, Config{Mode: tc.mode, Tools: all}, tc.token, insightsSuite)
		for _, name := range insightsTools {
			if _, listed := with[name]; listed != tc.want {
				t.Errorf("%s: %s listed = %v, want %v", tc.name, name, listed, tc.want)
			}
			delete(with, name)
		}
		if !reflect.DeepEqual(with, without) {
			t.Errorf("%s: enabling the Insights tools changed another tool's listing", tc.name)
		}
	}
}

// TestNewServer_InsightsToolsNeedTheirSuite pins that a request that does
// not select insights-tools gets neither tool, even from a caller and a
// deployment that pass every other check.
func TestNewServer_InsightsToolsNeedTheirSuite(t *testing.T) {
	withInsightsConfigured(t)
	for _, suites := range []map[string]bool{nil, {"other-suite": true}} {
		if listed := listedToolsForSuites(t, Config{Mode: "http", Tools: insightsTools}, signedInReader, suites); len(listed) != 0 {
			t.Errorf("suites %v: want nothing listed, got %v", suites, listed)
		}
	}
}

// TestNewServer_InsightsToolsListedForStdioWithLocalToken pins the
// insights_token exception: a stdio server lists the tools only with the
// developer's own token and the insights-tools suite in its suites setting,
// and no HTTP caller ever gets them through that token.
func TestNewServer_InsightsToolsListedForStdioWithLocalToken(t *testing.T) {
	cfg, err := newInsightsConfig(localInsightsConfig(newInsightsStubs(t)), nil)
	if err != nil || cfg == nil {
		t.Fatalf("newInsightsConfig = %v, %v", cfg, err)
	}
	tools.SetInsightsConfig(cfg)
	t.Cleanup(func() { tools.SetInsightsConfig(nil) })

	stdio := Config{Mode: "stdio", Tools: insightsTools, Suites: []string{tools.SuiteInsightsTools}}
	listed := listedToolsForSuites(t, stdio, nil, stdioSuites(stdio))
	for _, name := range insightsTools {
		if !listed[name] {
			t.Errorf("stdio with insights_token: %s not listed, got %v", name, listed)
		}
	}
	noSuite := Config{Mode: "stdio", Tools: insightsTools}
	if listed := listedToolsForSuites(t, noSuite, nil, stdioSuites(noSuite)); len(listed) != 0 {
		t.Errorf("stdio with insights_token and no suites setting: want nothing listed, got %v", listed)
	}

	for _, tc := range insightsGateCases {
		if tc.mode == "stdio" {
			continue
		}
		listed := listedToolsForSuites(t, Config{Mode: tc.mode, Tools: insightsTools}, tc.token, insightsSuite)
		for _, name := range insightsTools {
			if listed[name] != tc.want {
				t.Errorf("%s with a local token configured: %s listed = %v, want %v", tc.name, name, listed[name], tc.want)
			}
		}
	}
}

func TestValidateSuites(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"none, http", Config{Mode: "http"}, false},
		{"none, stdio", Config{Mode: "stdio"}, false},
		{"stdio", Config{Mode: "stdio", Suites: []string{tools.SuiteInsightsTools}}, false},
		{"http", Config{Mode: "http", Suites: []string{tools.SuiteInsightsTools}}, true},
	} {
		if err := validateSuites(tc.cfg); (err != nil) != tc.wantErr {
			t.Errorf("%s: validateSuites = %v, want error %v", tc.name, err, tc.wantErr)
		}
	}
}

func TestLoadConfig_SuitesTakeBlankEntries(t *testing.T) {
	want := map[string]bool{tools.SuiteInsightsTools: true}
	t.Setenv("LFXMCP_SUITES", "")
	if err := os.Unsetenv("LFXMCP_SUITES"); err != nil {
		t.Fatal(err)
	}
	if got := stdioSuites(loadConfig([]string{"-suites", "insights-tools,"})); !reflect.DeepEqual(got, want) {
		t.Errorf("-suites 'insights-tools,' selects %v, want %v", got, want)
	}
	t.Setenv("LFXMCP_SUITES", " ,insights-tools, ")
	if got := stdioSuites(loadConfig(nil)); !reflect.DeepEqual(got, want) {
		t.Errorf("LFXMCP_SUITES ' ,insights-tools, ' selects %v, want %v", got, want)
	}
	t.Setenv("LFXMCP_SUITES", "")
	if got := loadConfig([]string{"-suites", "insights-tools"}).Suites; len(got) != 0 {
		t.Errorf("an empty LFXMCP_SUITES gives %q, want no entries", got)
	}
}

func TestStdioSuites_FollowsTheRequestRules(t *testing.T) {
	got := stdioSuites(Config{Suites: []string{" insights-tools ", "", "Not-A-Suite", "other"}})
	want := map[string]bool{tools.SuiteInsightsTools: true, "other": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stdioSuites = %v, want %v", got, want)
	}
	if got := stdioSuites(Config{}); got != nil {
		t.Errorf("stdioSuites with no setting = %v, want nil", got)
	}
}
