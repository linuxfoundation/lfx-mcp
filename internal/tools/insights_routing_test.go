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
// (api/docs/arch/adr/0028-insights-data-in-the-lfx-mcp.md): each question
// has one source, chosen by what it is about, with no fallback from one to
// the other; Insights is the only source for callers who are not staff; an
// answer names its source, sets both sources' figures together only when asked
// for both, each labelled with its source and window, names a difference in
// concept only then or when asked why the sources differ, and never works out
// a gap between them.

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
		"This session also lists query_lfx_insights, which reads the LFX Insights API.",
		// one source per question, by topic, never the other as a fallback
		"Choose the source by what the question is about, before the first call.",
		"never try the other one when the first cannot answer; say what it could not answer instead.",
		// the warehouse's topics
		"Activity on LF projects and foundations: contributors, contributions, contributing organizations, participants, maintainers, and their trends, including by country or region.",
		"Memberships, revenue, Salesforce accounts, events, training, meetings and committees.",
		"The average health of a foundation's projects.",
		// Insights' topics
		"For a foundation, use its curated collection (/collections/cncf)",
		"does not represent the foundation.",
		"One project's health score and its breakdown",
		"Development: pull requests, issues, code reviews, merge and review times, active days; and contributor retention.",
		"open source projects outside the LF.",
		"Anything the user asks of LFX Insights by name.",
		// one source per figure; a difference named only as a concept
		"Answer each figure from one source, and name it.",
		`Name it in the answer itself, in the reader's words: "the LFX warehouse" or "LFX Insights".`,
		"the source is the one note on how a figure was made that every answer carries, whatever the guidance below says about leaving tools out.",
		"never work out a gap between two figures.",
		"in the warehouse it includes its subprojects; in LFX Insights it is that one project",
		"An organization in LFX Insights is a CDP organization",
		"an account in the warehouse is a Salesforce account",
		"LFX Insights weeks run Sunday to Saturday, the standard metrics' Monday to Sunday",
		"without dates, the standard metrics end today and query_lfx_insights leaves today out.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Insights routing guidance missing %q", want)
		}
	}
}

// TestInsightsRoutingNeverReconciles holds the decision that
// TestGuidanceNamesNoOtherSurface pins for the documents themselves: the
// routing names LFX Insights as a source to answer from, never as a figure
// to explain away or a second try. Both sources' figures stand together only
// when the reader asks for both, each labelled.
func TestInsightsRoutingNeverReconciles(t *testing.T) {
	text := strings.ToLower(flattened(insightsRoutingGuidance))
	for _, banned := range []string{"reconcil", "compare", "cross-check", "check against", "should match", "explain the difference", "fallback"} {
		if strings.Contains(text, banned) {
			t.Errorf("Insights routing guidance says %q: it routes between sources, it never reconciles them or falls back from one to the other", banned)
		}
	}
	if !strings.Contains(text, "never work out a gap between two figures") {
		t.Error("Insights routing guidance must forbid working out a gap between the two sources' figures")
	}
	if !strings.Contains(text, "set a warehouse figure beside an lfx insights figure only when the reader asks for both: then label each with its source and window, and name the differences in concept below.") {
		t.Error("Insights routing guidance must put the two sources' figures together only when the reader asks for both, each labelled with its source and window, with the differences in concept")
	}
}

// TestInsightsDescriptions_Route pins the routing in the Insights tools'
// own descriptions, which are all a caller who is not staff reads: it must
// read right with and without the warehouse tools in the list.
func TestInsightsDescriptions_Route(t *testing.T) {
	query := flattened(queryLFXInsightsDescription)
	for _, want := range []string{
		"if query_lfx_semantic_layer or query_lfx_standard_metrics is listed, their guidance routes each question: read it BEFORE the first metrics call.",
		"They answer activity on LF projects and foundations (contributors, contributions, organizations, maintainers), memberships, accounts, events, training and meetings;",
		"this tool answers collections, a project's health score, badges, security, packages, development (PRs, issues, review times), retention, the OSS Index, non-LF projects, and anything asked of Insights by name.",
		"If neither is listed, this tool answers that activity too.",
		"For a foundation, use its curated collection (/collections/cncf): /projects/cncf is only the foundation's own repos, not the foundation.",
		"Organizations here are CDP organizations, not Salesforce accounts.",
		"start_date inclusive, end_date exclusive",
		"Weekly buckets run Sunday to Saturday.",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query_lfx_insights description missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(query), "fallback") {
		t.Error("query_lfx_insights description must not offer a fallback between sources")
	}
	explore := flattened(exploreLFXInsightsDescription)
	if want := "query_lfx_insights runs them, and says which questions this API answers."; !strings.Contains(explore, want) {
		t.Errorf("explore_lfx_insights description missing %q", want)
	}
}
