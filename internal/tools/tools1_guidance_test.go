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
	const want = "How many projects a foundation or parent has: this layer's pcc_project_count counts the authoritative project directory, and it is THE count for projects — never project_count: a second count on another model, with another date; search_projects and count_lfx_resources count only projects onboarded into LFX v2 and can be lower — use the tools to resolve names and slugs, the layer for the number. Projects NEW in a period: filter project__project_start_date (the formation date), never metric_time — recipe 18."
	if !strings.Contains(strings.Join(strings.Fields(routing), " "), want) {
		t.Error("routing must distinguish directory project counts from onboarded v2 project lookups")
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
		"An open LF-wide ranking over every organisation is query_lfx_lens as the last resort, labelled generated SQL over the warehouse copy of the v1 committee records",
		"active seats only (end date empty or in the future), LF staff and unaffiliated seats set aside",
		"never combine or reconcile the two",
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
	for _, gone := range []string{"this layer's committee and maintainer models", "the committee models in this layer"} {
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

// TestSemanticLayerGuidanceNewProjectsDateField pins recipe 18: "new
// projects in a period" is counted by the formation date
// (project__project_start_date), never by metric_time, which on
// pcc_project_count is the directory creation date and answers "added to the
// directory". Two sessions that picked the date themselves returned two
// different counts for one question; the recipe, the routing bullet, the
// Windows section and the worked example each name the field.
func TestSemanticLayerGuidanceNewProjectsDateField(t *testing.T) {
	text := strings.Join(strings.Fields(semanticLayerGuidance), " ")
	for _, want := range []string{
		// the routing bullet, the Windows section and the recipe name the field
		"Projects NEW in a period: filter project__project_start_date (the formation date), never metric_time — recipe 18.",
		"New projects in a period are NOT a metric_time window: filter project__project_start_date, the formation date (recipe 18).",
		"18. NEW PROJECTS IN A PERIOD",
		"THE DATE FIELD IS project__project_start_date, the project's start date in the directory. It is the formation date: the day the project became officially associated with the Linux Foundation or the respective entity.",
		// the two dates it must not use, and what they answer
		"NOT metric_time and NOT project__created_date: on pcc_project_count both of those are the day the directory record was created",
		`they answer a different question ("projects added to the directory") with a different figure`,
		// the call, whole
		"THE CALL: pcc_project_count where {{ Dimension('project__project_status') }} = 'Active' AND {{ Dimension('project__is_internal_project') }} = false AND {{ TimeDimension('project__project_start_date','DAY') }} >= '<start>' AND {{ TimeDimension('project__project_start_date','DAY') }} <= '<end>'",
		"THE COUNT IS pcc_project_count, never project_count.",
		"No metric_time anywhere in this call: not in where, not in group_by",
		"For a trend group by project__project_start_date__month",
		"Use metric_time on pcc_project_count only when the question is when a project was added to the directory",
		// what the figure is, said in the answer
		"Say in the answer that the figure counts by formation date",
		"status as of today, not as of the period",
		"a project with no formation date is in no period",
		"SCOPE: the whole Linux Foundation — put no project or foundation filter in this call.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("recipe 18 (new projects) missing %q", want)
		}
	}
	// The worked example carries the whole call on the formation date.
	const example = "New projects that became active in a year (recipe 18):\n" +
		"  metrics=pcc_project_count\n" +
		"  where={{ Dimension('project__project_status') }} = 'Active' AND {{ Dimension('project__is_internal_project') }} = false AND {{ TimeDimension('project__project_start_date','DAY') }} >= '2026-01-01' AND {{ TimeDimension('project__project_start_date','DAY') }} <= '2026-12-31'\n"
	if !strings.Contains(semanticLayerGuidance, example) {
		t.Error("the worked example for new projects must carry the whole call on project__project_start_date")
	}
	// The recipe itself never builds its window on metric_time.
	_, recipe, found := strings.Cut(semanticLayerGuidance, "18. NEW PROJECTS IN A PERIOD")
	if !found {
		t.Fatal("guidance is missing recipe 18")
	}
	recipe, _, _ = strings.Cut(recipe, "\n## Worked examples")
	if strings.Contains(recipe, "TimeDimension('metric_time'") {
		t.Error("recipe 18 must not show a window on metric_time")
	}
	// What the figure means, inside the recipe itself: each of these changes
	// how a reader takes the count, so none may drop out unnoticed.
	recipe = strings.Join(strings.Fields(recipe), " ")
	for _, want := range []string{
		"WHAT IT COUNTS: every level of the hierarchy, a foundation and its sub-projects alike",
		"so a past period leaves out projects archived since and the figure for a closed period can still move",
		`The layer holds no date on which a status changed: "became active in a period" is read by the formation date, and the answer says so`,
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("recipe 18 (new projects) must say what the figure means: missing %q", want)
		}
	}
}

// TestGuidanceNamesOnlyTheDirectoryProjectCount pins which count answers
// project questions: pcc_project_count. The semantic layer also carries a
// second count, project_count, on another model with another date; the
// semantic-layer guidance names it only to say "never project_count", and no
// other guidance surface names it at all.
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
	for _, want := range []string{
		"this layer's pcc_project_count counts the authoritative project directory, and it is THE count for projects — never project_count: a second count on another model, with another date;",
		"THE COUNT IS pcc_project_count, never project_count.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("semantic layer guidance must say which project count to use: missing %q", want)
		}
	}
	// Every mention of the second count is a warning against it, and the
	// recipe offers no foundation or project scope.
	warned := strings.ReplaceAll(text, "never project_count", "")
	if m := bare.FindString(warned); m != "" {
		t.Errorf("semantic layer guidance names project_count outside a \"never project_count\" warning (%q)", m)
	}
	_, recipe, found := strings.Cut(semanticLayerGuidance, "18. NEW PROJECTS IN A PERIOD")
	if !found {
		t.Fatal("guidance is missing recipe 18")
	}
	recipe, _, _ = strings.Cut(recipe, "\n## Worked examples")
	for _, scoped := range []string{"project__foundation_slug", "project__project_path", "project__slug", "project__parent_project_slug"} {
		if strings.Contains(recipe, scoped) {
			t.Errorf("recipe 18 must offer no project or foundation scope, but names %s", scoped)
		}
	}
}
