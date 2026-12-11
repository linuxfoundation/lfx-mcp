// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
				"get_social_listening_analytics",
			},
		},
		{
			name: "get_social_listening_analytics",
			tool: listSocialAnalyticsTool(t),
			tokens: []string{
				"social listening",
				"Twitter/X",
				"Reddit",
				"ALWAYS resolve and pass project via search_projects",
				"Omit project ONLY for LF-wide",
				"not the LF-wide scope",
				"subprojects defaults to combined",
				"group_by",
				"period",
				"keyword",
				"tag",
				"NULLS LAST",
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

func TestSearchSocialListeningMentions_WireContractAndFormatting(t *testing.T) {
	var gotPath string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"applied":{"scope":"aswf","total_count":2,"returned":1,"truncated":true,"next_offset":1},"data":[{"mention_id":"m1","title":"Test","body_excerpt":"Hello","tags":["ai"]}]}`))
	}))
	defer srv.Close()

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

	res, _, err := handleSearchSocialListeningMentions(context.Background(), nil, SearchSocialListeningMentionsArgs{
		Project:         "aswf",
		Platforms:       []string{"reddit", "hn"},
		Sentiments:      []string{"negative"},
		MinFollowers:    metricLimit(0),
		Limit:           metricLimit(0),
		IncludeFullBody: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", resultText(t, res))
	}
	if gotPath != socialListeningMentionsEndpoint {
		t.Errorf("path = %q, want %q", gotPath, socialListeningMentionsEndpoint)
	}
	// Explicit 0 and false must be preserved; omitted optional fields absent.
	if gotBody["min_followers"] != float64(0) {
		t.Errorf("min_followers = %#v, want 0", gotBody["min_followers"])
	}
	if gotBody["limit"] != float64(0) {
		t.Errorf("limit = %#v, want 0", gotBody["limit"])
	}
	if gotBody["include_full_body"] != false {
		t.Errorf("include_full_body = %#v, want false", gotBody["include_full_body"])
	}
	if _, present := gotBody["search"]; present {
		t.Errorf("omitted search field should not be serialized: %#v", gotBody)
	}

	txt := resultText(t, res)
	if !strings.Contains(txt, `{"mention_id":"m1","title":"Test","body_excerpt":"Hello","tags":["ai"]}`) {
		t.Errorf("expected compact single-line data row, got:\n%s", txt)
	}
}

func TestGetSocialListeningAnalytics_WireContractAndUpstreamErrors(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	status := http.StatusOK
	respBody := `{"group_by":"author","applied":{"scope":"agentic-ai-foundation","total_count":1,"returned":1,"truncated":false},"data":[{"author":"alice","platform":"Twitter","mentions":5}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody = nil
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()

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

	res, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{
		GroupBy:   "author",
		Period:    "week",
		Project:   "agentic-ai-foundation",
		Platforms: []string{"x"},
		Sort:      "followers",
		Limit:     metricLimit(10),
	})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%v", err, res)
	}
	if gotPath != socialListeningAnalyticsEndpoint {
		t.Errorf("path = %q, want %q", gotPath, socialListeningAnalyticsEndpoint)
	}
	if gotBody["group_by"] != "author" || gotBody["period"] != "week" || gotBody["sort"] != "followers" {
		t.Errorf("unexpected wire body: %#v", gotBody)
	}

	// Upstream 400 with FastAPI string detail surfaces verbatim as IsError=true.
	status = http.StatusBadRequest
	respBody = `{"detail":"unknown platform 'myspace'. Stored platforms: Reddit, Twitter."}`
	errRes, _, err := handleGetSocialListeningAnalytics(context.Background(), nil, GetSocialListeningAnalyticsArgs{
		Platforms: []string{"myspace"},
	})
	if err != nil {
		t.Fatalf("unexpected Go error on 400: %v", err)
	}
	if !errRes.IsError {
		t.Fatal("expected IsError=true on 400")
	}
	if got := resultText(t, errRes); !strings.Contains(got, "unknown platform 'myspace'") {
		t.Errorf("expected verbatim lens error, got %q", got)
	}
}
