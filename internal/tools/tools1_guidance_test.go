// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"regexp"
	"strings"
	"testing"
)

func TestTools1GuidanceRoutesDirectoryProjectCounts(t *testing.T) {
	_, routing, found := strings.Cut(semanticLayerGuidance, "## Routing\n")
	if !found {
		t.Fatal("guidance is missing its routing section")
	}
	routing, _, found = strings.Cut(routing, "\n## Protocol")
	if !found {
		t.Fatal("guidance is missing its protocol section after routing")
	}
	const want = "How many projects a foundation or parent has: this layer's pcc_project_count counts the authoritative project directory, and it is THE count for projects — never project_count: a second count on another model; search_projects and count_lfx_resources count only projects onboarded into LFX v2 and can be lower — use the tools to resolve names and slugs, the layer for the number. Unless the question names another status, count Active projects that are not internal (project__project_status = 'Active' AND project__is_internal_project = false) and say so. One foundation's projects: filter project__foundation_slug AND leave out the foundation's own row with project__slug <> that slug — a filter, never a subtraction from the result. Projects NEW or ACTIVE in a period: filter project__project_start_date (the formation date) — see \"New and active projects in a period\" below."
	if !strings.Contains(strings.Join(strings.Fields(routing), " "), want) {
		t.Error("routing must distinguish directory project counts from onboarded v2 project lookups, " +
			"default to Active projects that are not internal, and leave a foundation's own row out of its count by a filter")
	}
}

// TestTools1GuidanceDistinguishesCountsFromPagedListings pins the tool
// contracts in recipe 12: the listing route is not a count/completeness API.
func TestTools1GuidanceDistinguishesCountsFromPagedListings(t *testing.T) {
	text := strings.Join(strings.Fields(semanticLayerGuidance), " ")
	for _, want := range []string{
		"TWO ROUTES, TWO DEFINITIONS.",
		"search_past_meetings returns a paged listing.",
		"count_lfx_resources provides meeting counts",
		"search_past_meeting_participants with count_only=true provides participant RECORD counts — not people and not attendances",
		"one person can hold more than one record at one occurrence",
		"its listing's people field is the de-duplicated people",
		"Both count tools count what the caller's identity may see",
		"and say whether the count is complete",
		"An unscoped long-window count can time out: scope by project or committee and read month windows",
		"On participant records, an unknown date_field or date_field=start_time returns a silent 0",
		"created_at is the record's creation, not the meeting's",
		"For a meeting-date window use search_past_meeting_participants with a project or committee and date_from/date_to",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("recipe 12 missing %q", want)
		}
	}
	if strings.Contains(text, "count_lfx_resources, search_past_meetings and search_past_meeting_participants count") {
		t.Error("recipe 12 must not promise counts or completeness from search_past_meetings")
	}
}

func TestGuidanceCommitteeCountsAndSources(t *testing.T) {
	text := strings.Join(strings.Fields(semanticLayerGuidance), " ")
	for _, want := range []string{
		"page to the end to read every row",
		"Count members with count_lfx_resources type=committee_member",
		"one committee parent=committee:<uid>",
		"one project tags_all project_uid:<uid>",
		"committee members carry no project parent: parent=project:<uid> counts 0",
		"one organisation tags_all organization_id:<SFID>",
		"A filter on a field the record lacks also counts 0",
		"filters_all takes data fields (organization.name), tags_all takes tags (organization_name:, organization_id:, committee_category:)",
		"Read the complete flag; an incomplete count is a lower bound",
		"count each candidate organisation with count_lfx_resources (type=committee_member, tags_all organization_id:<SFID>, plus committee_category:Board for board seats)",
		"seats visible to you in LFX v2",
		"Never route a committee-seats question to this layer or query_lfx_lens: the committee tools answer seats.",
		"This layer has no committee metric: committees appear only as slices on the meeting models",
		"meeting_and_occurrence_id__committee_name / meeting_and_occurrence_id__committee_type on occurrences",
		"primary_key__committee_name / primary_key__committee_type on attendance",
		"on occurrences: meeting_and_occurrence_id__committee_type, meeting_and_occurrence_id__committee_name",
		"this layer carries no committee seats",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("committee guidance missing %q", want)
		}
	}
	for _, gone := range []string{
		"this layer's committee and maintainer models",
		"the committee models in this layer",
		"An open LF-wide ranking over every organisation is query_lfx_lens",
		"The only warehouse reading of committee seats is query_lfx_lens",
		"warehouse copy of the v1 committee records",
	} {
		if strings.Contains(text, gone) {
			t.Errorf("committee guidance still claims %q", gone)
		}
	}
}

func TestGuidanceRepresentationWithoutOrganizationGrant(t *testing.T) {
	for name, guidance := range map[string]string{
		"semantic layer":   semanticLayerGuidance,
		"standard metrics": standardMetricsGuidance,
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Join(strings.Fields(guidance), " ")
			for _, want := range []string{
				"Without the organisation grant, get_org_committee_seats refuses",
				"contacts either",
				"search_members → get_membership_key_contacts",
				"search_committee_members or count_lfx_resources, both \"visible to you\"",
				"a refusal is the gate, never 'no seats'",
				"an empty side is what you can see, not an absence",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("no-grant branch missing %q", want)
				}
			}
		})
	}
}

func TestGuidanceMeetingAccountCoverage(t *testing.T) {
	text := strings.Join(strings.Fields(semanticLayerGuidance), " ")
	for _, want := range []string{
		"Speakers carry no account entity; meeting attendance does",
		"ORGANIZATIONS (attendance model only): the account entity",
		"account__top_parent_name for the whole company at any depth",
		"account__account_name for one account (recipe 6)",
		"primary_key__account_name, the spelling as stored",
		"account__account_name NULL (no account, or a stored account that does not resolve)",
		"account__is_placeholder_account = true",
		"report both, and treat a company figure as a floor",
		"The occurrences model carries no account: distinct meetings a company's people attended has no named metric — query_lfx_lens, labelled generated SQL",
		"company (attendance only)",
		"never reconcile one against the other",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("meeting guidance missing %q", want)
		}
	}
	for _, gone := range []string{
		"Speakers and meeting attendance carry no account entity",
		"there is no account entity, so no rollup",
		"count_only=true provides participant counts",
	} {
		if strings.Contains(text, gone) {
			t.Errorf("meeting guidance still claims %q", gone)
		}
	}
}

// newProjectsSection returns the guidance's "New and active projects in a period"
// section, from its heading to the next one.
func newProjectsSection(t *testing.T) string {
	t.Helper()
	_, section, found := strings.Cut(semanticLayerGuidance, "## New and active projects in a period\n")
	if !found {
		t.Fatal(`guidance is missing its "New and active projects in a period" section`)
	}
	section, _, found = strings.Cut(section, "\n## ")
	if !found {
		t.Fatal(`guidance has no section after "New and active projects in a period"`)
	}
	return section
}

// TestSemanticLayerGuidanceNewProjectsDateField pins the "New projects in a
// period" section: the question is counted by the project start date (the
// formation date), on new_project_count, which has Active status and
// not-internal built in, or on pcc_project_count with those two filters.
// Both calls name the field (project__project_start_date) itself, so they
// are right whichever date a count's metric_time carries. The section says
// what the start date is, never to use the day the
// directory record was created (project__created_date) for these questions,
// what that date is, and the one question it answers: "added to the
// directory". Two sessions that picked the date themselves returned two
// different counts for one question. Active and not internal is the default
// status. The section sits before the recipes, with the other rules on
// windows, and the routing bullet points at it.
func TestSemanticLayerGuidanceNewProjectsDateField(t *testing.T) {
	section := newProjectsSection(t)
	// The two calls, whole and literal, on the formation date: the count with
	// the filters built in, then the directory's count with the two filters.
	const window = "{{ TimeDimension('project__project_start_date','DAY') }} >= '<start>' AND {{ TimeDimension('project__project_start_date','DAY') }} <= '<end>'\n"
	const builtIn = "  metrics=new_project_count\n" +
		"  where=" + window
	const filtered = "  metrics=pcc_project_count\n" +
		"  where={{ Dimension('project__project_status') }} = 'Active' AND {{ Dimension('project__is_internal_project') }} = false AND " + window
	first, second := strings.Index(section, builtIn), strings.Index(section, filtered)
	if first < 0 {
		t.Error("the section must carry the whole call on new_project_count, windowed on project__project_start_date with both bounds")
	}
	if second < 0 {
		t.Error("the section must carry the whole call on pcc_project_count, with the two filters and both bounds on project__project_start_date")
	}
	if first >= 0 && second >= 0 && first > second {
		t.Error("the section must name new_project_count before the pcc_project_count form")
	}
	text := strings.Join(strings.Fields(section), " ")
	for _, want := range []string{
		// which date, and what it is
		"count by the project START DATE, project__project_start_date — the formation date: the day the project became officially associated with the Linux Foundation or the respective entity, not the day the project itself began.",
		// which count, and its equivalent
		"Use new_project_count, which has Active status and not-internal built in:",
		"or pcc_project_count with the two filters, the same figure:",
		// the date it must not use, and what that date is
		"NEVER project__created_date for these questions: it is the day the directory RECORD was created, often before the project joined, or long after for projects entered late, and it gives a different figure.",
		// the one use of that date
		"Use it only when the person asks when projects were ADDED TO THE DIRECTORY, or about projects still in formation, most of which have no formation date.",
		// the default status
		"Active and not internal is the default: for another status use pcc_project_count with that status, only when the question names it.",
		// which count
		"NEVER project_count.",
		"For a trend group by project__project_start_date__month.",
		// totals: up to a date, and today's; and the two readings of "active in a period"
		`TOTAL active up to a date ("active projects by the end of the year"): the same call with only the <= bound — the projects formed by that date that are Active today, not the total that was Active then.`,
		"Today's total: no window at all.",
		`When "active projects in a period" can mean the new ones or the total, give both and name each.`,
		// the questions the section answers
		`"New projects this year", "projects set to active this year", "projects launched", "projects that joined", "active projects in a year": count by the project START DATE,`,
		// the scope and what the figure means
		"SCOPE: the whole Linux Foundation, no project or foundation filter.",
		"It counts every level of the hierarchy, the foundations themselves included, with status as of today, so the figure for a closed period can still move;",
		"a project with no formation date is in no period.",
		"State the window and the status, and say that the figure counts by formation date: the layer holds no status-change date.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the new-projects section is missing %q", want)
		}
	}
	// The window is on the named field: no window on metric_time, and none on
	// the record's creation date.
	for _, other := range []string{"TimeDimension('metric_time'", "TimeDimension('project__created_date'"} {
		if strings.Contains(section, other) {
			t.Errorf("the new-projects section must show its window on project__project_start_date only, but carries %s", other)
		}
	}
	// It sits with the rules on windows, before the recipes.
	windows := strings.Index(semanticLayerGuidance, "\n## Windows\n")
	here := strings.Index(semanticLayerGuidance, "\n## New and active projects in a period\n")
	recipes := strings.Index(semanticLayerGuidance, "\n## Worked recipes\n")
	if windows < 0 || here < 0 || recipes < 0 || windows >= here || here >= recipes {
		t.Error(`"New and active projects in a period" must sit after Windows and before the worked recipes`)
	}
	// The worked example carries the same call with dates.
	const example = "New projects that became active in a year (New and active projects in a period):\n" +
		"  metrics=new_project_count\n" +
		"  where={{ TimeDimension('project__project_start_date','DAY') }} >= '2026-01-01' AND {{ TimeDimension('project__project_start_date','DAY') }} <= '2026-12-31'\n"
	if !strings.Contains(semanticLayerGuidance, example) {
		t.Error("the worked example for new projects must carry the whole call on new_project_count, windowed on project__project_start_date")
	}
}

// TestGuidanceNamesOnlyTheDirectoryProjectCount pins which count answers
// project questions: pcc_project_count, and new_project_count, which is that
// count with Active status and not-internal built in. The semantic layer
// also carries another count, project_count, on another model; the
// semantic-layer guidance names it only to say never to use it, and no other
// guidance surface names it at all. The new-projects section offers no
// project or foundation scope: a foundation's count, with the foundation's
// own row left out, is the routing bullet's.
func TestGuidanceNamesOnlyTheDirectoryProjectCount(t *testing.T) {
	bare := regexp.MustCompile(`(^|[^A-Za-z_])project_count([^A-Za-z_]|$)`)
	for name, text := range map[string]string{
		"standard metric guidance": standardMetricsGuidance,
		"tool description":         standardMetricsDescription,
	} {
		if m := bare.FindString(text); m != "" {
			t.Errorf("%s names project_count (%q); the project count is pcc_project_count", name, m)
		}
	}
	text := strings.Join(strings.Fields(semanticLayerGuidance), " ")
	const routing = "this layer's pcc_project_count counts the authoritative project directory, and it is THE count for projects — never project_count: a second count on another model;"
	if !strings.Contains(text, routing) {
		t.Errorf("semantic layer guidance must say which project count to use: missing %q", routing)
	}
	// Every mention of the second count is a warning against it.
	warned := strings.ReplaceAll(strings.ReplaceAll(text, "never project_count", ""), "NEVER project_count", "")
	if m := bare.FindString(warned); m != "" {
		t.Errorf("semantic layer guidance names project_count outside a warning against it (%q)", m)
	}
	section := newProjectsSection(t)
	for _, scoped := range []string{"project__foundation_slug", "project__project_path", "project__slug", "project__parent_project_slug"} {
		if strings.Contains(section, scoped) {
			t.Errorf("the new-projects section must offer no project or foundation scope, but names %s", scoped)
		}
	}
}
