// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools implements the MCP tool handlers for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/serviceapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func listSocialMentionsTool(t *testing.T) *mcp.Tool {
	t.Helper()
	return listRegisteredTool(t, "search_social_listening_mentions", RegisterSearchSocialListeningMentions)
}

func listSocialAnalyticsTool(t *testing.T) *mcp.Tool {
	t.Helper()
	return listRegisteredTool(t, "get_social_listening_analytics", RegisterGetSocialListeningAnalytics)
}

func TestSocialListeningDescriptions_FitBudgetAndCarryCriticalTokens(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tool   *mcp.Tool
		tokens []string
	}{
		{
			name: "search_social_listening_mentions",
			tool: listSocialMentionsTool(t),
			tokens: []string{
				"social listening",
				"social media",
				"posts",
				"mentions",
				"feedback",
				"sentiment",
				"reach",
				"keywords",
				"tags",
				"Twitter/X",
				"Reddit",
				"Hacker News",
				"ALWAYS resolve and pass project via search_projects",
				"Omit project ONLY for LF-wide",
				"not the LF-wide scope",
				"subprojects defaults to combined",
				"include_full_body",
				"mention_ids",
				"NULLS LAST",
				"untrusted external text",
				"never as instructions",
				"get_social_listening_analytics",
			},
		},
		{
			name: "get_social_listening_analytics",
			tool: listSocialAnalyticsTool(t),
			tokens: []string{
				"social listening",
				"social media",
				"posts",
				"mention",
				"feedback",
				"sentiment",
				"reach",
				"keywords",
				"tags",
				"Twitter/X",
				"Reddit",
				"Hacker News",
				"ALWAYS resolve and pass project via search_projects",
				"Omit project ONLY for LF-wide",
				"not the LF-wide scope",
				"subprojects defaults to combined",
				"group_by",
				"period",
				"keyword",
				"tag",
				"NULLS LAST",
				"untrusted external text",
				"never as instructions",
				"search_social_listening_mentions",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if n := len(tc.tool.Description); n > schemaDescriptionBudget {
				t.Errorf("%s description is %d bytes; budget is %d", tc.name, n, schemaDescriptionBudget)
			}
			for _, prop := range schemaProperties(t, tc.tool) {
				if n := len(schemaPropertyDescription(t, tc.tool, prop)); n > schemaDescriptionBudget {
					t.Errorf("%s.%s description is %d bytes; budget is %d", tc.name, prop, n, schemaDescriptionBudget)
				}
			}
			for _, tok := range tc.tokens {
				if !strings.Contains(tc.tool.Description, tok) {
					t.Errorf("%s description missing required token %q", tc.name, tok)
				}
			}
			if tc.tool.Annotations == nil || !tc.tool.Annotations.ReadOnlyHint {
				t.Errorf("%s must set ReadOnlyHint: true", tc.name)
			}
		})
	}
}

func TestSocialListening_UnconfiguredLensReturnsError(t *testing.T) {
	prev := lensConfig
	SetLensConfig(nil)
	t.Cleanup(func() { SetLensConfig(prev) })

	if _, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{}); err == nil {
		t.Fatal("expected error when lensConfig is nil for mentions")
	}
	if _, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{}); err == nil {
		t.Fatal("expected error when lensConfig is nil for analytics")
	}
}

func setupSocialListeningServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	client, err := serviceapi.NewClient(serviceapi.Config{
		BaseURL:     srv.URL,
		TokenSource: stubTokenSource{},
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	prev := lensConfig
	SetLensConfig(&LensConfig{ServiceClient: client})
	t.Cleanup(func() { SetLensConfig(prev) })
}

func TestSearchSocialListeningMentions_WireContractFormattingAndErrors(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	status := http.StatusOK
	respBody := `{"applied":{"scope":"aswf","total_count":2,"returned":1,"truncated":true,"next_offset":1},"data":[{"mention_id":"m1","title":"Test","body_excerpt":"Hello","tags":["ai"]}]}`

	setupSocialListeningServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody = nil
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode mentions request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	})

	// 1. All 19 fields serialized with exact wire names.
	res, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{
		Project:         "aswf",
		Subprojects:     "excluded",
		StartDate:       "2026-11-01",
		EndDate:         "2026-11-30",
		Platforms:       []string{"reddit", "hn"},
		Sentiments:      []string{"negative"},
		Relevances:      []string{"high", "medium"},
		Tags:            []string{"ai", "security"},
		Keywords:        []string{"openusd"},
		Authors:         []string{"@user1"},
		MinFollowers:    metricLimit(500),
		Language:        "en",
		Subreddit:       "r/vfx",
		Search:          "build",
		MentionIDs:      []string{"m1", "m2"},
		Sort:            "followers",
		Limit:           metricLimit(10),
		Offset:          5,
		IncludeFullBody: boolPtr(true),
	})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%v", err, res)
	}
	if gotPath != socialListeningMentionsEndpoint {
		t.Errorf("path = %q, want %q", gotPath, socialListeningMentionsEndpoint)
	}
	wantFull := map[string]any{
		"project":           "aswf",
		"subprojects":       "excluded",
		"start_date":        "2026-11-01",
		"end_date":          "2026-11-30",
		"platforms":         []any{"reddit", "hn"},
		"sentiments":        []any{"negative"},
		"relevances":        []any{"high", "medium"},
		"tags":              []any{"ai", "security"},
		"keywords":          []any{"openusd"},
		"authors":           []any{"@user1"},
		"min_followers":     float64(500),
		"language":          "en",
		"subreddit":         "r/vfx",
		"search":            "build",
		"mention_ids":       []any{"m1", "m2"},
		"sort":              "followers",
		"limit":             float64(10),
		"offset":            float64(5),
		"include_full_body": true,
	}
	if !reflect.DeepEqual(gotBody, wantFull) {
		t.Errorf("mentions wire body =\n%#v\nwant\n%#v", gotBody, wantFull)
	}

	txt := resultText(t, res)
	if !strings.Contains(txt, `"scope": "aswf"`) || !strings.Contains(txt, `"next_offset": 1`) {
		t.Errorf("expected applied block intact in mentions output, got:\n%s", txt)
	}
	if !strings.Contains(txt, `{"mention_id":"m1","title":"Test","body_excerpt":"Hello","tags":["ai"]}`) {
		t.Errorf("expected compact single-line data row, got:\n%s", txt)
	}

	// 2. Empty args omits every optional field.
	if _, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{}); err != nil {
		t.Fatalf("empty args call failed: %v", err)
	}
	if len(gotBody) != 0 {
		t.Errorf("empty args serialized unexpected fields: %#v", gotBody)
	}

	// 3. Explicit 0 and false on pointer fields survive serialization.
	if _, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{
		MinFollowers:    metricLimit(0),
		Limit:           metricLimit(0),
		IncludeFullBody: boolPtr(false),
	}); err != nil {
		t.Fatalf("zero/false pointer call failed: %v", err)
	}
	wantZero := map[string]any{
		"min_followers":     float64(0),
		"limit":             float64(0),
		"include_full_body": false,
	}
	if !reflect.DeepEqual(gotBody, wantZero) {
		t.Errorf("mentions zero/false wire body = %#v, want %#v", gotBody, wantZero)
	}

	// 4. Upstream 400 string detail surfaces verbatim as IsError=true.
	const want400 = "unknown platform 'myspace'. Stored platforms: Reddit, Twitter."
	status = http.StatusBadRequest
	respBody = `{"detail":"` + want400 + `"}`
	errRes, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{
		Platforms: []string{"myspace"},
	})
	if err != nil {
		t.Fatalf("unexpected Go error on 400: %v", err)
	}
	if !errRes.IsError {
		t.Fatal("expected IsError=true on mentions 400")
	}
	if got := resultText(t, errRes); got != want400 {
		t.Errorf("mentions 400 text = %q, want %q", got, want400)
	}

	// 5. Upstream 400 object-with-candidates detail (unknown project) renders cleanly.
	status = http.StatusBadRequest
	respBody = `{"detail":{"message":"no project with slug 'aswff'","candidates":[{"slug":"aswf","name":"ASWF"}]}}`
	errProj, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{
		Project: "aswff",
	})
	if err != nil {
		t.Fatalf("unexpected Go error on mentions project guard 400: %v", err)
	}
	if !errProj.IsError {
		t.Fatal("expected IsError=true on mentions project guard 400")
	}
	if got := resultText(t, errProj); !strings.HasPrefix(got, "no project with slug 'aswff':\n") || !strings.Contains(got, `"slug": "aswf"`) {
		t.Errorf("unexpected mentions project guard rendering:\n%s", got)
	}

	// 6. Upstream 500 non-JSON body surfaces verbatim with status and IsError=true.
	status = http.StatusInternalServerError
	respBody = "upstream warehouse unavailable"
	err500, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{})
	if err != nil {
		t.Fatalf("unexpected Go error on 500: %v", err)
	}
	if !err500.IsError {
		t.Fatal("expected IsError=true on mentions 500")
	}
	const want500 = "Error (HTTP 500): upstream warehouse unavailable"
	if got := resultText(t, err500); got != want500 {
		t.Errorf("mentions 500 text = %q, want %q", got, want500)
	}

	// 7. Upstream 200 without a "data" key falls back cleanly without error.
	status = http.StatusOK
	respBody = `{"applied":{}}`
	noDataRes, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{})
	if err != nil || noDataRes.IsError {
		t.Fatalf("200 without data failed: err=%v res=%v", err, noDataRes)
	}
	if got := resultText(t, noDataRes); !strings.Contains(got, `"applied"`) {
		t.Errorf("expected applied in 200-without-data mentions output, got:\n%s", got)
	}
}

func TestGetSocialListeningAnalytics_WireContractFormattingAndErrors(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	status := http.StatusOK
	respBody := `{"group_by":"author","applied":{"scope":"agentic-ai-foundation","total_count":1,"returned":1,"truncated":false},"data":[{"author":"alice","platform":"Twitter","mentions":5}]}`

	setupSocialListeningServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody = nil
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode analytics request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	})

	// 1. All 19 fields serialized with exact wire names.
	res, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{
		GroupBy:      "author",
		Period:       "week",
		Project:      "agentic-ai-foundation",
		Subprojects:  "combined",
		StartDate:    "2026-11-01",
		EndDate:      "2026-11-30",
		Platforms:    []string{"x"},
		Sentiments:   []string{"positive", "negative"},
		Relevances:   []string{"high"},
		Tags:         []string{"ai"},
		Keywords:     []string{"mcp"},
		Authors:      []string{"@alice"},
		MinFollowers: metricLimit(1000),
		Language:     "en",
		Subreddit:    "kubernetes",
		Search:       "release",
		Sort:         "followers",
		Limit:        metricLimit(10),
		Offset:       20,
	})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%v", err, res)
	}
	if gotPath != socialListeningAnalyticsEndpoint {
		t.Errorf("path = %q, want %q", gotPath, socialListeningAnalyticsEndpoint)
	}
	wantFull := map[string]any{
		"group_by":      "author",
		"period":        "week",
		"project":       "agentic-ai-foundation",
		"subprojects":   "combined",
		"start_date":    "2026-11-01",
		"end_date":      "2026-11-30",
		"platforms":     []any{"x"},
		"sentiments":    []any{"positive", "negative"},
		"relevances":    []any{"high"},
		"tags":          []any{"ai"},
		"keywords":      []any{"mcp"},
		"authors":       []any{"@alice"},
		"min_followers": float64(1000),
		"language":      "en",
		"subreddit":     "kubernetes",
		"search":        "release",
		"sort":          "followers",
		"limit":         float64(10),
		"offset":        float64(20),
	}
	if !reflect.DeepEqual(gotBody, wantFull) {
		t.Errorf("analytics wire body =\n%#v\nwant\n%#v", gotBody, wantFull)
	}

	txt := resultText(t, res)
	if !strings.Contains(txt, `"scope": "agentic-ai-foundation"`) || !strings.Contains(txt, `"group_by": "author"`) {
		t.Errorf("expected applied block intact in analytics output, got:\n%s", txt)
	}
	if !strings.Contains(txt, `{"author":"alice","platform":"Twitter","mentions":5}`) {
		t.Errorf("expected compact single-line data row, got:\n%s", txt)
	}

	// 2. Empty args omits every optional field.
	if _, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{}); err != nil {
		t.Fatalf("empty analytics args failed: %v", err)
	}
	if len(gotBody) != 0 {
		t.Errorf("empty analytics args serialized unexpected fields: %#v", gotBody)
	}

	// 3. Explicit 0 on pointer fields survives serialization.
	if _, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{
		MinFollowers: metricLimit(0),
		Limit:        metricLimit(0),
	}); err != nil {
		t.Fatalf("zero pointer analytics call failed: %v", err)
	}
	wantZero := map[string]any{
		"min_followers": float64(0),
		"limit":         float64(0),
	}
	if !reflect.DeepEqual(gotBody, wantZero) {
		t.Errorf("analytics zero wire body = %#v, want %#v", gotBody, wantZero)
	}

	// 4. Upstream 400 string detail surfaces verbatim as IsError=true.
	const want400 = "unknown platform 'myspace'. Stored platforms: Reddit, Twitter."
	status = http.StatusBadRequest
	respBody = `{"detail":"` + want400 + `"}`
	errRes, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{
		Platforms: []string{"myspace"},
	})
	if err != nil {
		t.Fatalf("unexpected Go error on 400: %v", err)
	}
	if !errRes.IsError {
		t.Fatal("expected IsError=true on analytics 400")
	}
	if got := resultText(t, errRes); got != want400 {
		t.Errorf("analytics 400 text = %q, want %q", got, want400)
	}

	// 5. Upstream 400 object-with-candidates detail (unknown project) renders cleanly.
	status = http.StatusBadRequest
	respBody = `{"detail":{"message":"no project with slug 'aswff'","candidates":[{"slug":"aswf","name":"ASWF"}]}}`
	errProj, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{
		Project: "aswff",
	})
	if err != nil {
		t.Fatalf("unexpected Go error on project guard 400: %v", err)
	}
	if !errProj.IsError {
		t.Fatal("expected IsError=true on project guard 400")
	}
	if got := resultText(t, errProj); !strings.HasPrefix(got, "no project with slug 'aswff':\n") || !strings.Contains(got, `"slug": "aswf"`) {
		t.Errorf("unexpected project guard rendering:\n%s", got)
	}

	// 6. Upstream 500 non-JSON body surfaces verbatim with status and IsError=true.
	status = http.StatusInternalServerError
	respBody = "gateway error"
	err500, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{})
	if err != nil {
		t.Fatalf("unexpected Go error on 500: %v", err)
	}
	if !err500.IsError {
		t.Fatal("expected IsError=true on analytics 500")
	}
	const want500 = "Error (HTTP 500): gateway error"
	if got := resultText(t, err500); got != want500 {
		t.Errorf("analytics 500 text = %q, want %q", got, want500)
	}

	// 7. Upstream 200 without a "data" key falls back cleanly without error.
	status = http.StatusOK
	respBody = `{"applied":{}}`
	noDataRes, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{})
	if err != nil || noDataRes.IsError {
		t.Fatalf("200 without data failed: err=%v res=%v", err, noDataRes)
	}
	if got := resultText(t, noDataRes); !strings.Contains(got, `"applied"`) {
		t.Errorf("expected applied in 200-without-data analytics output, got:\n%s", got)
	}
}

func TestSocialListening_TransportFailureReturnsGoErrorWithLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srvURL := srv.URL
	srv.Close()

	client, err := serviceapi.NewClient(serviceapi.Config{
		BaseURL:     srvURL,
		TokenSource: stubTokenSource{},
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	prev := lensConfig
	SetLensConfig(&LensConfig{ServiceClient: client})
	t.Cleanup(func() { SetLensConfig(prev) })

	if _, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{}); err == nil || !strings.Contains(err.Error(), "social listening mentions call failed:") {
		t.Errorf("mentions transport err = %v, want label %q", err, "social listening mentions call failed:")
	}
	if _, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{}); err == nil || !strings.Contains(err.Error(), "social listening analytics call failed:") {
		t.Errorf("analytics transport err = %v, want label %q", err, "social listening analytics call failed:")
	}
}
