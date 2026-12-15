// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	lfxauth "github.com/linuxfoundation/lfx-mcp/internal/auth"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testSuite is a suite the tests put existing tools in, so the mechanism is
// proven on registered tools: query_lfx_lens is staff-only, search_projects
// is listed for any reader.
const testSuite = "test-suite"

// withToolSuites replaces tools.ToolSuites for the test.
func withToolSuites(t *testing.T, membership map[string]string) {
	t.Helper()
	saved := tools.ToolSuites
	tools.ToolSuites = membership
	t.Cleanup(func() { tools.ToolSuites = saved })
}

// suiteCallers are the kinds of caller whose tool lists the suite tests
// compare.
func suiteCallers() map[string]*auth.TokenInfo {
	return map[string]*auth.TokenInfo{
		"no token":    nil,
		"reader":      {Scopes: []string{tools.ScopeRead}},
		"manager":     {Scopes: []string{tools.ScopeRead, tools.ScopeManage}},
		"staff":       {Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true}},
		"machine":     {Scopes: []string{tools.ScopeRead}, Extra: map[string]any{lfxauth.MachineAccountExtraKey: true}},
		"API key":     {Scopes: []string{tools.ScopeRead, tools.ScopeManage}, Extra: map[string]any{lfxauth.APIKeyAuthExtraKey: true}},
		"no scope":    {},
		"staff, http": {Scopes: []string{tools.ScopeRead}, Extra: map[string]any{tools.ClaimLFStaff: true, "username": "someone"}},
	}
}

// everyTool is every tool name the tests know newServer can register.
func everyTool() []string {
	all := map[string]bool{}
	for _, list := range [][]string{defaultTools, staffOnlyTools, nonPeopleTools, tools.PeopleToolNames, staffClaimOnlyTools} {
		for _, name := range list {
			all[name] = true
		}
	}
	return slices.Sorted(maps.Keys(all))
}

// suiteConfigs are the deployments the suite tests compare: every tool, in
// both terminology modes, over HTTP and in stdio mode, and the default tools
// setting. The suite filter decides per tool name, so every tool covers the
// smaller settings; the default one is kept as the setting most deployments
// run.
func suiteConfigs() map[string]Config {
	return map[string]Config{
		"every tool, http":         {Mode: "http", Tools: everyTool()},
		"every tool, http, groups": {Mode: "http", Tools: everyTool(), CommitteesAsGroups: true},
		"every tool, stdio":        {Mode: "stdio", Tools: everyTool()},
		"default tools, http":      {Mode: "http", Tools: defaultTools},
	}
}

// listedTool is one tool of a tools/list, as the client received it.
type listedTool struct {
	name string
	json string
	desc int
}

// toolList is the tools/list, in the order sent, that a caller holding token
// gets from a server built for cfg and the selected suites.
func toolList(t *testing.T, cfg Config, token *auth.TokenInfo, suites map[string]bool) []listedTool {
	t.Helper()
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	server := newServerWithSuites(cfg, "test", token, suites)
	return listTools(t, server)
}

func listTools(t *testing.T, server *mcp.Server) []listedTool {
	t.Helper()
	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect failed: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })
	res, err := clientSession.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	listed := make([]listedTool, 0, len(res.Tools))
	for _, tool := range res.Tools {
		b, err := json.Marshal(tool)
		if err != nil {
			t.Fatalf("marshal %s: %v", tool.Name, err)
		}
		listed = append(listed, listedTool{name: tool.Name, json: string(b), desc: len(tool.Description)})
	}
	return listed
}

func toolNames(list []listedTool) []string {
	names := make([]string, len(list))
	for i, tool := range list {
		names[i] = tool.name
	}
	return names
}

// without returns list without the tools named in drop, in order.
func without(list []listedTool, drop map[string]bool) []listedTool {
	out := make([]listedTool, 0, len(list))
	for _, tool := range list {
		if !drop[tool.name] {
			out = append(out, tool)
		}
	}
	return out
}

func sameList(a, b []listedTool) bool {
	return slices.EqualFunc(a, b, func(x, y listedTool) bool { return x.name == y.name && x.json == y.json })
}

// TestToolSuites_NoSelectionIsUnchanged pins that a request selecting no
// suite gets the list it would get if no tool were in a suite, minus the
// suites' own tools, byte for byte and in the same order; and that selecting
// every suite gives the list with no tool in a suite. It runs on a test
// membership, so it holds before any real suite tool is registered: two
// suites, one of them holding a committee tool so that group mode, where the
// tool is listed as get_group, is covered too. It holds for every kind of
// caller and deployment in suiteConfigs, and whatever the request names that
// is not a suite.
func TestToolSuites_NoSelectionIsUnchanged(t *testing.T) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	type listKey struct{ cfg, caller string }

	// The lists with no tool in a suite, read before the test membership is
	// installed: the parallel subtests below only read tools.ToolSuites.
	withToolSuites(t, map[string]string{})
	inNoSuite := map[listKey][]listedTool{}
	for cfgName, cfg := range suiteConfigs() {
		for callerName, token := range suiteCallers() {
			inNoSuite[listKey{cfgName, callerName}] = toolList(t, cfg, token, nil)
		}
	}

	tools.ToolSuites = map[string]string{
		"query_lfx_lens":  testSuite,
		"search_projects": testSuite,
		"get_committee":   "other-suite",
	}
	everySuite := map[string]bool{testSuite: true, "other-suite": true}
	// The members as they are listed, in both terminology modes.
	members := map[string]bool{}
	for name := range tools.ToolSuites {
		members[name] = true
		if group, ok := committeeToGroupToolNames[name]; ok {
			members[group] = true
		}
	}

	for cfgName, cfg := range suiteConfigs() {
		for callerName, token := range suiteCallers() {
			free := inNoSuite[listKey{cfgName, callerName}]
			t.Run(cfgName+"/"+callerName, func(t *testing.T) {
				t.Parallel()
				noSelection := toolList(t, cfg, token, nil)
				if want := without(free, members); !sameList(noSelection, want) {
					t.Errorf("no selection differs from the list with no tool in a suite, minus the suites' tools:\n got %v\nwant %v", toolNames(noSelection), toolNames(want))
				}
				if got := listTools(t, newServer(cfg, "test", token)); !sameList(got, noSelection) {
					t.Errorf("newServer and newServerWithSuites(nil) differ:\n got %v\nwant %v", toolNames(got), toolNames(noSelection))
				}
				other := map[string]bool{"nope": true, "insights": true, "all": true}
				if got := toolList(t, cfg, token, other); !sameList(got, noSelection) {
					t.Errorf("naming no suite (%v) changed the list:\n got %v\nwant %v", other, toolNames(got), toolNames(noSelection))
				}
				if got := toolList(t, cfg, token, everySuite); !sameList(got, free) {
					t.Errorf("selecting every suite differs from the list with no tool in a suite:\n got %v\nwant %v", toolNames(got), toolNames(free))
				}

				// Not vacuous: every caller who can read has a member hidden.
				if callerName != "no scope" && len(noSelection) == len(free) {
					t.Errorf("no tool was hidden from %s: the test membership is not exercised", callerName)
				}
				if cfg.CommitteesAsGroups && callerName == "reader" {
					if !slices.Contains(toolNames(free), "get_group") || slices.Contains(toolNames(noSelection), "get_group") {
						t.Error("get_group, the group-mode name of a suite tool, is not hidden without its suite")
					}
				}
			})
		}
	}
}

// TestToolSuites_SelectedSuiteAddsOnlyItsTools pins that selecting a suite
// adds that suite's tools, and only those the caller's own checks allow,
// leaving every other tool byte for byte as without the suite.
func TestToolSuites_SelectedSuiteAddsOnlyItsTools(t *testing.T) {
	withToolSuites(t, map[string]string{"query_lfx_lens": testSuite, "search_projects": testSuite})
	members := map[string]bool{"query_lfx_lens": true, "search_projects": true}

	// What each caller is allowed without suites, per tools/list today.
	wantAdded := map[string][]string{
		"no token":    {"query_lfx_lens", "search_projects"},
		"reader":      {"search_projects"},
		"manager":     {"search_projects"},
		"staff":       {"query_lfx_lens", "search_projects"},
		"machine":     {"query_lfx_lens", "search_projects"},
		"API key":     {"search_projects"},
		"no scope":    nil,
		"staff, http": {"query_lfx_lens", "search_projects"},
	}
	cfg := Config{Mode: "http", Tools: everyTool()}
	for callerName, token := range suiteCallers() {
		t.Run(callerName, func(t *testing.T) {
			noSelection := toolList(t, cfg, token, nil)
			for _, tool := range noSelection {
				if members[tool.name] {
					t.Errorf("%s is listed without its suite", tool.name)
				}
			}
			selected := toolList(t, cfg, token, map[string]bool{testSuite: true})
			if rest := without(selected, members); !sameList(rest, noSelection) {
				t.Errorf("selecting the suite changed other tools:\n got %v\nwant %v", toolNames(rest), toolNames(noSelection))
			}
			var added []string
			for _, tool := range selected {
				if members[tool.name] {
					added = append(added, tool.name)
				}
			}
			slices.Sort(added)
			if !slices.Equal(added, wantAdded[callerName]) {
				t.Errorf("suite added %v, want %v", added, wantAdded[callerName])
			}

			both := toolList(t, cfg, token, map[string]bool{testSuite: true, "nope": true})
			if !sameList(both, selected) {
				t.Errorf("an unknown name next to the suite changed the list:\n got %v\nwant %v", toolNames(both), toolNames(selected))
			}
		})
	}

	t.Run("group mode: a member enabled by its group name", func(t *testing.T) {
		withToolSuites(t, map[string]string{"get_committee": testSuite})
		reader := suiteCallers()["reader"]
		cfg := Config{Mode: "http", Tools: []string{"user_info", "get_group"}, CommitteesAsGroups: true}
		if got := toolNames(toolList(t, cfg, reader, nil)); slices.Contains(got, "get_group") {
			t.Errorf("get_group is listed without its suite: %v", got)
		}
		if got := toolNames(toolList(t, cfg, reader, map[string]bool{testSuite: true})); !slices.Contains(got, "get_group") {
			t.Errorf("get_group is not listed with its suite: %v", got)
		}
	})

	t.Run("the staff-claim gate still applies", func(t *testing.T) {
		withToolSuites(t, map[string]string{"get_lf_account": testSuite})
		cfg := Config{Mode: "http", Tools: staffClaimOnlyTools}
		selected := map[string]bool{testSuite: true}
		for callerName, want := range map[string]bool{"reader": false, "staff": true, "machine": false, "API key": false, "staff, http": true} {
			got := slices.Contains(toolNames(toolList(t, cfg, suiteCallers()[callerName], selected)), "get_lf_account")
			if got != want {
				t.Errorf("%s with the suite selected: get_lf_account listed = %v, want %v", callerName, got, want)
			}
		}
	})

	t.Run("the deployment's tools setting still applies", func(t *testing.T) {
		staff := suiteCallers()["staff"]
		cfg := Config{Mode: "http", Tools: []string{"user_info", "query_lfx_lens"}}
		got := toolNames(toolList(t, cfg, staff, map[string]bool{testSuite: true}))
		if want := []string{"query_lfx_lens", "user_info"}; !slices.Equal(sortedCopy(got), want) {
			t.Errorf("listed %v, want %v: search_projects is not enabled in the deployment", got, want)
		}
	})
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}

// TestToolSuites_PromotionAndRetirement pins the two one-line changes:
// deleting a tool's membership lists it with or without the suite, and a
// request that names a suite nobody belongs to any more gets the list it
// would get naming nothing.
func TestToolSuites_PromotionAndRetirement(t *testing.T) {
	cfg := Config{Mode: "http", Tools: everyTool()}
	reader := suiteCallers()["reader"]

	withToolSuites(t, map[string]string{"search_projects": testSuite})
	if slices.Contains(toolNames(toolList(t, cfg, reader, nil)), "search_projects") {
		t.Fatal("search_projects is listed without its suite")
	}

	tools.ToolSuites = map[string]string{}
	noSelection := toolList(t, cfg, reader, nil)
	if !slices.Contains(toolNames(noSelection), "search_projects") {
		t.Error("a promoted tool is not listed without a suite")
	}
	if got := toolList(t, cfg, reader, map[string]bool{testSuite: true}); !sameList(got, noSelection) {
		t.Errorf("a URL naming the retired suite differs from naming none:\n got %v\nwant %v", toolNames(got), toolNames(noSelection))
	}
}

// TestToolSuites_CallsAreCheckedPerRequest pins that a tool in a suite can
// only be called on a request that selects the suite and whose caller passes
// the tool's own gate: on any other request the server has no such tool, so
// the SDK answers "unknown tool" and no handler is reached.
func TestToolSuites_CallsAreCheckedPerRequest(t *testing.T) {
	withToolSuites(t, map[string]string{"search_projects": testSuite, "query_lfx_lens": testSuite})
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg := Config{Mode: "http", Tools: everyTool()}
	reader := suiteCallers()["reader"]

	cases := []struct {
		name   string
		tool   string
		suites map[string]bool
	}{
		{name: "suite not selected", tool: "search_projects"},
		{name: "suite selected, caller fails the staff gate", tool: "query_lfx_lens", suites: map[string]bool{testSuite: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newServerWithSuites(cfg, "test", reader, tc.suites)
			ctx := context.Background()
			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			serverSession, err := server.Connect(ctx, serverTransport, nil)
			if err != nil {
				t.Fatalf("server connect failed: %v", err)
			}
			t.Cleanup(func() { _ = serverSession.Close() })
			session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
			if err != nil {
				t.Fatalf("client connect failed: %v", err)
			}
			t.Cleanup(func() { _ = session.Close() })

			_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: map[string]any{}})
			if err == nil || !strings.Contains(err.Error(), "unknown tool") {
				t.Errorf("calling %s: err = %v, want the SDK's unknown-tool error", tc.tool, err)
			}
		})
	}
}

// headerTransport adds one header to every request.
type headerTransport struct {
	name, value string
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(h.name, h.value)
	return http.DefaultTransport.RoundTrip(r)
}

// TestToolSuites_SelectedOverHTTP pins the selection on the real request
// path: the `suites` query parameter and the X-LFX-MCP-Suites header reach
// the server on every request of a session, and a session with neither gets
// the list it gets today.
func TestToolSuites_SelectedOverHTTP(t *testing.T) {
	withToolSuites(t, map[string]string{"search_projects": testSuite})
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg := Config{Mode: "http", Tools: everyTool()}
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return newRequestServer(cfg, "test", r)
	}, &mcp.StreamableHTTPOptions{Stateless: true})
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	listOver := func(t *testing.T, endpoint string, transport http.RoundTripper) []string {
		t.Helper()
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   endpoint,
			HTTPClient: &http.Client{Transport: transport},
		}, nil)
		if err != nil {
			t.Fatalf("client connect failed: %v", err)
		}
		t.Cleanup(func() { _ = session.Close() })
		res, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
		if err != nil {
			t.Fatalf("ListTools failed: %v", err)
		}
		names := make([]string, len(res.Tools))
		for i, tool := range res.Tools {
			names[i] = tool.Name
		}
		return names
	}

	plain := listOver(t, ts.URL, http.DefaultTransport)
	if slices.Contains(plain, "search_projects") {
		t.Error("search_projects is listed on the plain URL")
	}
	if want := toolNames(toolList(t, cfg, nil, nil)); !slices.Equal(plain, want) {
		t.Errorf("plain URL lists %v, want %v", plain, want)
	}
	withSuite := append(slices.Clone(plain), "search_projects")
	slices.Sort(withSuite)

	for name, got := range map[string][]string{
		"query parameter":  listOver(t, ts.URL+"?suites="+testSuite, http.DefaultTransport),
		"header":           listOver(t, ts.URL, headerTransport{tools.SuitesHeader, testSuite}),
		"both":             listOver(t, ts.URL+"?suites="+testSuite, headerTransport{tools.SuitesHeader, testSuite}),
		"each names half":  listOver(t, ts.URL+"?suites=nope", headerTransport{tools.SuitesHeader, testSuite}),
		"unknown and real": listOver(t, ts.URL+"?suites=nope,"+testSuite, http.DefaultTransport),
	} {
		if !slices.Equal(sortedCopy(got), withSuite) {
			t.Errorf("%s: listed %v, want the plain list plus search_projects", name, got)
		}
	}
	if got := listOver(t, ts.URL+"?suites=nope", http.DefaultTransport); !slices.Equal(got, plain) {
		t.Errorf("an unknown suite lists %v, want the plain list %v", got, plain)
	}
}

// TestToolSuites_DescriptionBytes reports what each suite adds to the
// description bytes of tools/list for the callers who select it, and holds
// each suite tool to the per-tool description budget (2048 bytes, as
// schemaDescriptionBudget in internal/tools). Callers who select no suite
// pay nothing.
func TestToolSuites_DescriptionBytes(t *testing.T) {
	withInsightsConfigured(t)
	suites := map[string]bool{}
	for _, suite := range tools.ToolSuites {
		suites[suite] = true
	}
	for _, caller := range []string{"reader", "staff"} {
		token := suiteCallers()[caller]
		for _, cfgName := range []string{"default tools, http", "every tool, http"} {
			cfg := suiteConfigs()[cfgName]
			base := 0
			for _, tool := range toolList(t, cfg, token, nil) {
				base += tool.desc
			}
			for suite := range suites {
				added, count := 0, 0
				for _, tool := range toolList(t, cfg, token, map[string]bool{suite: true}) {
					if tools.ToolSuites[tool.name] != suite {
						continue
					}
					count++
					added += tool.desc
					// 2048 is schemaDescriptionBudget (internal/tools/lens_test.go),
					// which a test file of another package cannot import.
					if tool.desc > 2048 {
						t.Errorf("%s: description is %d bytes, over the 2048-byte budget", tool.name, tool.desc)
					}
				}
				if count == 0 {
					t.Errorf("%s, %s: %s adds no tools, so no description is checked", caller, cfgName, suite)
				}
				t.Logf("%s, %s: %d description bytes without suites; %s adds %d tools, %d bytes", caller, cfgName, base, suite, count, added)
			}
		}
	}
}

// TestToolSuites_InsightsToolsAreNeverListedWithoutTheirSuite guards the
// Insights tools while they are tried: with every tool enabled, no request
// that does not select insights-tools lists a tool named for Insights. A
// tool added under another name than the two in tools.ToolSuites fails
// here until it is put in the suite or the suite is retired.
func TestToolSuites_InsightsToolsAreNeverListedWithoutTheirSuite(t *testing.T) {
	if !tools.IsKnownSuite(tools.SuiteInsightsTools) {
		t.Skip("the insights-tools suite is retired")
	}
	withInsightsConfigured(t)
	if listed := toolList(t, suiteConfigs()["default tools, http"], suiteCallers()["reader"], map[string]bool{tools.SuiteInsightsTools: true}); !slices.ContainsFunc(listed, func(tool listedTool) bool { return strings.Contains(tool.name, "insights") }) {
		t.Fatal("no Insights tool is listed even with insights-tools, so this guard would pass vacuously")
	}
	for cfgName, cfg := range suiteConfigs() {
		for callerName, token := range suiteCallers() {
			for _, tool := range toolList(t, cfg, token, nil) {
				if strings.Contains(tool.name, "insights") {
					t.Errorf("%s/%s: %s is listed without insights-tools", cfgName, callerName, tool.name)
				}
			}
		}
	}
}
