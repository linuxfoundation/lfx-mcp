// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"strings"
	"testing"
)

// The routing between the warehouse tools and the Insights tools follows
// ADR-0028 in linuxfoundation/insights
// (api/docs/arch/adr/0028-insights-data-in-the-lfx-mcp.md): the warehouse
// answers LF staff and internal questions first; Insights answers Insights
// questions, is the fallback, and is the only source for callers who are not
// staff; answers name the concept they used.

func flattened(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// TestInsightsRouting_ServedOnlyWhenInsightsIsListed keeps both guidance
// documents byte for byte as they were for every caller whose server does
// not list query_lfx_insights, and puts the routing first for the others.
func TestInsightsRouting_ServedOnlyWhenInsightsIsListed(t *testing.T) {
	for name, document := range map[string]string{
		"semantic layer guidance":  semanticLayerGuidance,
		"standard metric guidance": standardMetricsGuidance,
	} {
		if got := withInsightsRouting(document, false); got != document {
			t.Errorf("%s changed for a server without query_lfx_insights", name)
		}
		got := withInsightsRouting(document, true)
		if !strings.HasPrefix(got, insightsRoutingGuidance) || !strings.HasSuffix(got, document) {
			t.Errorf("%s with query_lfx_insights listed must be the routing, then the document", name)
		}
	}
}

// TestInsightsRoutingGuidanceContent pins the routing ADR-0028 sets, so a
// rewording that drops a route fails here.
func TestInsightsRoutingGuidanceContent(t *testing.T) {
	text := flattened(insightsRoutingGuidance)
	for _, want := range []string{
		"This session also lists query_lfx_insights. It reads the LFX Insights API",
		// staff and internal questions: the warehouse first
		"Staff and internal questions: the warehouse tools, first.",
		"Salesforce accounts, foundations and the LF project hierarchy",
		// Insights questions: Insights
		"Insights questions: the Insights tools. Collections, Insights metrics such as the health score",
		"a project as LFX Insights shows it",
		// the fallback
		"Fallback: when no warehouse tool covers the question, try the Insights tools, and say the figure came from LFX Insights.",
		// one source per figure, the concept named
		"Answer each figure from one source.",
		"name the source and the concept the figure used",
		"It is not a foundation, even when it carries a foundation's name",
		"An organization in LFX Insights is a CDP organization",
		"An account in the warehouse is a Salesforce account",
		// reading the figures
		"weekly buckets run Sunday to Saturday",
		"whole UTC days",
		"only after a manual backfill",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Insights routing guidance missing %q", want)
		}
	}
}

// TestInsightsRoutingNeverReconciles holds the decision that
// TestGuidanceNamesNoOtherSurface pins for the documents themselves: the
// routing names LFX Insights as a source to answer from, never as a figure
// to compare with or explain away.
func TestInsightsRoutingNeverReconciles(t *testing.T) {
	text := strings.ToLower(flattened(insightsRoutingGuidance))
	for _, banned := range []string{"reconcil", "compare", "cross-check", "check against", "should match", "explain the difference"} {
		if strings.Contains(text, banned) {
			t.Errorf("Insights routing guidance says %q: it routes between sources, it never reconciles them", banned)
		}
	}
	if !strings.Contains(text, "never explain a gap between them") {
		t.Error("Insights routing guidance must forbid explaining a gap between the two sources")
	}
}

// TestInsightsDescriptions_Route pins the routing in the Insights tools'
// own descriptions, which are all a caller who is not staff reads: it must
// read right with and without the warehouse tools in the list.
func TestInsightsDescriptions_Route(t *testing.T) {
	query := flattened(queryLFXInsightsDescription)
	for _, want := range []string{
		"LF staff also see the LFX warehouse tools (query_lfx_standard_metrics, query_lfx_semantic_layer). When they are listed, they answer staff and internal questions first",
		"this API answers collections, Insights metrics such as the health score, projects as LFX Insights shows them, and what the warehouse tools cannot.",
		"Without them, this API is the only source.",
		"Say which concept an answer used: a collection is not a foundation, and an organization here is a CDP organization, not a Salesforce account.",
		"Weekly buckets run Sunday to Saturday.",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query_lfx_insights description missing %q", want)
		}
	}
	explore := flattened(exploreLFXInsightsDescription)
	for _, want := range []string{"query_lfx_insights runs them, and says which questions this API answers.", "manual backfill"} {
		if !strings.Contains(explore, want) {
			t.Errorf("explore_lfx_insights description missing %q", want)
		}
	}
}
