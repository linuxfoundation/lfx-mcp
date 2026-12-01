// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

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

// staffClaimOnlyTools are the tools newServer registers only for a caller
// that tools.IsStaffClaimCaller admits: a signed-in person whose token
// carries the lf_staff claim, or no token at all in stdio mode. Unlike
// staffOnlyTools they are never registered for a machine account. They
// return data about any LF account. A tool this list grows by is gated the
// day it is added.
var staffClaimOnlyTools = []string{
	"get_lf_accounts",
	"search_lf_accounts",
}

// lfAccountGateCases is every kind of caller newServer can be handed, with
// whether the staff-claim-only tools must be listed for it. mode is the
// server's transport mode; a token only ever arrives on an HTTP server.
var lfAccountGateCases = []struct {
	name  string
	mode  string
	token *auth.TokenInfo
	want  bool
}{
	{"no token, stdio mode", "stdio", nil, true},
	{"no token on an HTTP server (no auth servers)", "http", nil, false},
	{"no token, mode not set", "", nil, false},
	{"lf_staff with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true}}, true},
	{"lf_staff with manage", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeManage}, Extra: map[string]any{tools.ClaimLFStaff: true}}, true},
	{"lf_staff without a read or manage scope", "http", &auth.TokenInfo{Scopes: []string{}, Extra: map[string]any{tools.ClaimLFStaff: true}}, false},
	{"lf_staff claim false", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: false}}, false},
	{"lf_staff claim as a string", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: "true"}}, false},
	{"plain reader", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{"raw_token": "x", "username": "reader"}}, false},
	{"plain manager", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}}, false},
	{"machine account with read", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false},
	{"machine account with manage", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}}, false},
	{"static API key", "http", &auth.TokenInfo{Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}}, false},
}

// TestNewServer_LFAccountToolsAreStaffClaimOnly pins the gate of the two
// account tools in both terminology modes: they are listed for a signed-in
// person with the lf_staff claim and a read or manage scope, and in stdio
// mode; they are absent for every other caller: a community member, a
// machine account, a static API key, and a request with no token on an HTTP
// server.
func TestNewServer_LFAccountToolsAreStaffClaimOnly(t *testing.T) {
	for _, groups := range []bool{false, true} {
		for _, tc := range lfAccountGateCases {
			listed := listedToolsForConfig(t, Config{Mode: tc.mode, Tools: staffClaimOnlyTools, CommitteesAsGroups: groups}, tc.token)
			for _, name := range staffClaimOnlyTools {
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

// TestNewServer_LFAccountToolsChangeNoOtherListing pins the contract with
// every other caller and every other tool: with the account tools enabled,
// a caller who does not get them sees the very tools/list served without
// them, byte for byte, and a caller who does get them sees that same list
// plus the two tools, which list identically in both terminology modes.
func TestNewServer_LFAccountToolsChangeNoOtherListing(t *testing.T) {
	for _, name := range staffClaimOnlyTools {
		if !slices.Contains(defaultTools, name) {
			t.Fatalf("%s is not in defaultTools", name)
		}
	}
	all := append(append([]string{}, defaultTools...), staffOnlyTools...)
	var without []string
	for _, tool := range all {
		if !slices.Contains(staffClaimOnlyTools, tool) {
			without = append(without, tool)
		}
	}
	if len(without) != len(all)-len(staffClaimOnlyTools) {
		t.Fatalf("want %d tools without the account tools, got %d", len(all)-len(staffClaimOnlyTools), len(without))
	}
	for _, groups := range []bool{false, true} {
		for _, tc := range lfAccountGateCases {
			with := listedToolJSONForConfig(t, Config{Mode: tc.mode, Tools: all, CommitteesAsGroups: groups}, tc.token)
			rest := listedToolJSONForConfig(t, Config{Mode: tc.mode, Tools: without, CommitteesAsGroups: groups}, tc.token)
			for _, name := range staffClaimOnlyTools {
				if _, listed := with[name]; listed != tc.want {
					t.Errorf("groups=%v, %s: %s listed = %v, want %v", groups, tc.name, name, listed, tc.want)
				}
				delete(with, name)
			}
			if !reflect.DeepEqual(with, rest) {
				t.Errorf("groups=%v, %s: enabling the account tools changed another tool's listing", groups, tc.name)
			}
		}
	}
	// The same listing under both modes: nothing in the tools names a
	// committee or a group.
	staff := &auth.TokenInfo{Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true}}
	committeeMode := listedToolJSONForConfig(t, Config{Tools: staffClaimOnlyTools}, staff)
	groupMode := listedToolJSONForConfig(t, Config{Tools: staffClaimOnlyTools, CommitteesAsGroups: true}, staff)
	for _, name := range staffClaimOnlyTools {
		if committeeMode[name] == "" || committeeMode[name] != groupMode[name] {
			t.Errorf("%s must list identically in both modes:\n%s\n%s", name, committeeMode[name], groupMode[name])
		}
	}
}

// TestNewServer_StaffOnlyToolsExcludeTheStaffClaimOnlyTools keeps the two
// lists apart: a name in both would be asserted listed for a machine account
// by TestNewServer_LensToolsAreStaffOnly_MachineAccounts and absent for it
// here. staffOnlyTools keeps its six names.
func TestNewServer_StaffOnlyToolsExcludeTheStaffClaimOnlyTools(t *testing.T) {
	for _, name := range staffClaimOnlyTools {
		if slices.Contains(staffOnlyTools, name) {
			t.Errorf("%s is in both staffOnlyTools and staffClaimOnlyTools", name)
		}
	}
	wantStaffOnly := []string{
		"query_lfx_lens", "explore_lfx_semantic_layer", "query_lfx_semantic_layer",
		"query_lfx_standard_metrics", "read_lfx_semantic_layer_guidance", "read_lfx_standard_metrics_guidance",
	}
	if !reflect.DeepEqual(staffOnlyTools, wantStaffOnly) {
		t.Errorf("staffOnlyTools:\n got %v\nwant %v", staffOnlyTools, wantStaffOnly)
	}
}

// TestLoadConfig_MessageBusAddress pins that the address of the platform
// message bus reaches the configuration from its flag and from its
// environment variable, that the variable wins, and that it is empty by
// default.
func TestLoadConfig_MessageBusAddress(t *testing.T) {
	// Unset for the first two checks; t.Setenv restores the variable after
	// the test.
	t.Setenv("LFXMCP_NATS_URL", "")
	if err := os.Unsetenv("LFXMCP_NATS_URL"); err != nil {
		t.Fatal(err)
	}
	if got := loadConfig(nil).NATSURL; got != "" {
		t.Errorf("default NATSURL = %q, want empty", got)
	}
	if got := loadConfig([]string{"-nats_url", "nats://flag.example.test:4222"}).NATSURL; got != "nats://flag.example.test:4222" {
		t.Errorf("NATSURL from the flag = %q", got)
	}
	t.Setenv("LFXMCP_NATS_URL", "nats://env.example.test:4222")
	if got := loadConfig(nil).NATSURL; got != "nats://env.example.test:4222" {
		t.Errorf("NATSURL from the environment = %q", got)
	}
	if got := loadConfig([]string{"-nats_url", "nats://flag.example.test:4222"}).NATSURL; got != "nats://env.example.test:4222" {
		t.Errorf("the environment variable must override the flag, got %q", got)
	}
}

// TestAccountLookupWired pins when the server connects the account tools to
// the message bus: with an address, in stdio mode or on an HTTP server that
// verifies its callers. An HTTP server with no auth servers registers the
// tools for nobody and does not use the bus.
func TestAccountLookupWired(t *testing.T) {
	const address = "nats://bus.example.test:4222"
	for _, tc := range []struct {
		name string
		cfg  Config
		want bool
	}{
		{"no address", Config{Mode: "http", MCPAPI: MCPAPIConfig{AuthServers: []string{"https://sso.example.test/"}}}, false},
		{"stdio with an address", Config{Mode: "stdio", NATSURL: address}, true},
		{"HTTP with auth servers and an address", Config{Mode: "http", NATSURL: address, MCPAPI: MCPAPIConfig{AuthServers: []string{"https://sso.example.test/"}}}, true},
		{"HTTP with no auth servers", Config{Mode: "http", NATSURL: address}, false},
		{"HTTP with an empty auth server list", Config{Mode: "http", NATSURL: address, MCPAPI: MCPAPIConfig{AuthServers: []string{}}}, false},
	} {
		if got := accountLookupWired(tc.cfg); got != tc.want {
			t.Errorf("%s: accountLookupWired = %v, want %v", tc.name, got, tc.want)
		}
	}
}
