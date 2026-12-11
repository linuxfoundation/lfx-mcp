// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// staffClaimOnlyTools are the tools newServer registers only for a caller
// that tools.IsStaffClaimCaller admits: a signed-in person whose token
// carries the lf_staff claim, or no token at all in stdio mode. Unlike
// staffOnlyTools they are never registered for a machine account. They
// return data about any LF account. A tool this list grows by is gated the
// day it is added.
var staffClaimOnlyTools = []string{
	"get_lf_account",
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
			if _, listed := listedToolJSONForConfig(t, Config{Mode: tc.mode, Tools: slices.Concat(all, []string{"get_lf_accounts"}), CommitteesAsGroups: groups}, tc.token)["get_lf_accounts"]; listed {
				t.Errorf("groups=%v, %s: get_lf_accounts is listed; the tool is get_lf_account", groups, tc.name)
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
// here. staffOnlyTools keeps the Lens-backed tools and their guidance only.
func TestNewServer_StaffOnlyToolsExcludeTheStaffClaimOnlyTools(t *testing.T) {
	for _, name := range staffClaimOnlyTools {
		if slices.Contains(staffOnlyTools, name) {
			t.Errorf("%s is in both staffOnlyTools and staffClaimOnlyTools", name)
		}
	}
	wantStaffOnly := []string{
		"query_lfx_lens", "explore_lfx_semantic_layer", "query_lfx_semantic_layer",
		"query_lfx_standard_metrics", "search_social_listening_mentions", "get_social_listening_analytics",
		"read_lfx_semantic_layer_guidance", "read_lfx_standard_metrics_guidance",
	}
	if !reflect.DeepEqual(staffOnlyTools, wantStaffOnly) {
		t.Errorf("staffOnlyTools:\n got %v\nwant %v", staffOnlyTools, wantStaffOnly)
	}
}

// TestNewServer_LFAccountToolsDecideOnPeopleData pins the registry decision
// for the two tools in stdio mode, the one caller without a token that gets
// them: each is declared in nonPeopleTools and is not a people tool.
func TestNewServer_LFAccountToolsDecideOnPeopleData(t *testing.T) {
	listed := listedToolsForConfig(t, Config{Mode: "stdio", Tools: defaultTools}, nil)
	for _, name := range staffClaimOnlyTools {
		if !listed[name] {
			t.Errorf("%s is not listed in stdio mode", name)
		}
		if !slices.Contains(nonPeopleTools, name) || slices.Contains(tools.PeopleToolNames, name) {
			t.Errorf("%s must be declared in nonPeopleTools and not in tools.PeopleToolNames", name)
		}
	}
}

// TestLFAccountTools_RequestPathLogsAndTracesNothingLookedUp drives both
// tools through newServer and its middleware, with the server's logger at
// debug level and every span recorded, and pins that no username, e-mail or
// query of a call reaches a log line or a span: not from the handlers, the
// middleware or the SDK's own logger.
func TestLFAccountTools_RequestPathLogsAndTracesNothingLookedUp(t *testing.T) {
	var logs bytes.Buffer
	prevLogger := logger
	logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	t.Cleanup(func() { logger = prevLogger })

	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	server := newServer(Config{Mode: "stdio", Tools: staffClaimOnlyTools}, "test", nil)
	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect failed: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	for _, call := range []*mcp.CallToolParams{
		{Name: "get_lf_account", Arguments: map[string]any{"username": "marker-user"}},
		{Name: "get_lf_account", Arguments: map[string]any{"username": "marker/user"}},
		{Name: "search_lf_accounts", Arguments: map[string]any{"query": "marker query"}},
		{Name: "search_lf_accounts", Arguments: map[string]any{"query": "marker.person@example.test"}},
	} {
		res, err := session.CallTool(ctx, call)
		if err != nil {
			t.Fatalf("CallTool %s: %v", call.Name, err)
		}
		if !res.IsError {
			t.Fatalf("%s: want a tool error from a server with no message bus", call.Name)
		}
	}

	if got := strings.Count(logs.String(), `"msg":"LF account tool used"`); got != 4 {
		t.Errorf("want 4 use records, got %d:\n%s", got, logs.String())
	}
	if strings.Contains(logs.String(), "marker") {
		t.Errorf("a looked-up username, e-mail or query reached the log:\n%s", logs.String())
	}
	spans := recorder.Ended()
	if len(spans) < 4 {
		t.Fatalf("want a span per call, got %d", len(spans))
	}
	for _, span := range spans {
		text := span.Name()
		for _, attr := range span.Attributes() {
			text += " " + string(attr.Key) + "=" + attr.Value.String()
		}
		for _, event := range span.Events() {
			text += " " + event.Name
			for _, attr := range event.Attributes {
				text += " " + string(attr.Key) + "=" + attr.Value.String()
			}
		}
		if strings.Contains(text, "marker") {
			t.Errorf("a looked-up username, e-mail or query reached a span: %s", text)
		}
	}
}

// bearerTransport adds a bearer value to every request.
type bearerTransport struct{ bearer string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.bearer)
	return http.DefaultTransport.RoundTrip(r)
}

// TestLFAccountTools_UseRecordCarriesTheCaller pins who the use record says
// called, on the real request path: over HTTP, through the bearer check, the
// per-request server and its middleware, the record carries the username of
// the caller's token as the middleware binds it, with the counts, and has
// no key of its own for the caller. In stdio mode there is no token: the
// record is still written, with no username.
func TestLFAccountTools_UseRecordCarriesTheCaller(t *testing.T) {
	const username = "staff-caller"
	callBothTools := func(t *testing.T, session *mcp.ClientSession) {
		t.Helper()
		for _, call := range []*mcp.CallToolParams{
			{Name: "get_lf_account", Arguments: map[string]any{"username": "marker-user"}},
			{Name: "search_lf_accounts", Arguments: map[string]any{"query": "marker.person@example.test", "limit": 3}},
		} {
			if _, err := session.CallTool(context.Background(), call); err != nil {
				t.Fatalf("CallTool %s: %v", call.Name, err)
			}
		}
	}
	useRecords := func(t *testing.T, logs *lockedLog) []map[string]any {
		t.Helper()
		var records []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatalf("log line is not JSON: %s", line)
			}
			if record["msg"] == "LF account tool used" {
				for _, key := range []string{"time", "level", "msg", "mcp.session.id", "mcp.method.name"} {
					delete(record, key)
				}
				records = append(records, record)
			}
		}
		return records
	}
	// The log sink is locked: the server's connection goroutine writes its
	// last record while the test reads the use records.
	captureLogs := func(t *testing.T) *lockedLog {
		t.Helper()
		logs := &lockedLog{}
		prev := logger
		logger = slog.New(slog.NewJSONHandler(logs, nil))
		t.Cleanup(func() { logger = prev })
		return logs
	}

	t.Run("a signed-in caller over HTTP", func(t *testing.T) {
		logs := captureLogs(t)
		cfg := Config{Mode: "http", Tools: staffClaimOnlyTools}
		verifyToken := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
			return &auth.TokenInfo{
				Scopes:     []string{tools.ScopeRead},
				Expiration: time.Now().Add(time.Hour),
				Extra:      map[string]any{"username": username, tools.ClaimLFStaff: true},
			}, nil
		}
		handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
			return newServer(cfg, "test", auth.TokenInfoFromContext(r.Context()))
		}, &mcp.StreamableHTTPOptions{Stateless: true})
		ts := httptest.NewServer(auth.RequireBearerToken(verifyToken, nil)(handler))
		t.Cleanup(ts.Close)

		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
		session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   ts.URL,
			HTTPClient: &http.Client{Transport: bearerTransport{bearer: "any"}},
		}, nil)
		if err != nil {
			t.Fatalf("client connect failed: %v", err)
		}
		t.Cleanup(func() { _ = session.Close() })
		callBothTools(t, session)

		want := []map[string]any{
			{"username": username, "tool": "get_lf_account", "outcome": "not_configured"},
			{"username": username, "tool": "search_lf_accounts", "outcome": "not_configured", "matches": 0.0, "limit": 3.0, "limit_reached": false},
		}
		if got := useRecords(t, logs); !reflect.DeepEqual(got, want) {
			t.Errorf("use records:\n got %v\nwant %v", got, want)
		}
	})

	t.Run("stdio, no token", func(t *testing.T) {
		logs := captureLogs(t)
		server := newServer(Config{Mode: "stdio", Tools: staffClaimOnlyTools}, "test", nil)
		clientTransport, serverTransport := mcp.NewInMemoryTransports()
		serverSession, err := server.Connect(context.Background(), serverTransport, nil)
		if err != nil {
			t.Fatalf("server connect failed: %v", err)
		}
		t.Cleanup(func() { _ = serverSession.Close() })
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
		session, err := client.Connect(context.Background(), clientTransport, nil)
		if err != nil {
			t.Fatalf("client connect failed: %v", err)
		}
		t.Cleanup(func() { _ = session.Close() })
		callBothTools(t, session)

		want := []map[string]any{
			{"tool": "get_lf_account", "outcome": "not_configured"},
			{"tool": "search_lf_accounts", "outcome": "not_configured", "matches": 0.0, "limit": 3.0, "limit_reached": false},
		}
		if got := useRecords(t, logs); !reflect.DeepEqual(got, want) {
			t.Errorf("use records:\n got %v\nwant %v", got, want)
		}
	})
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
