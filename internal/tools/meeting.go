// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	meetingservice "github.com/linuxfoundation/lfx-v2-meeting-service/gen/meeting_service"
	querysvc "github.com/linuxfoundation/lfx-v2-query-service/gen/query_svc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// meetingResourceType is the resource type filter for meeting queries.
const meetingResourceType = "v1_meeting"

// meetingRegistrantResourceType is the resource type filter for meeting registrant queries.
const meetingRegistrantResourceType = "v1_meeting_registrant"

// pastMeetingParticipantResourceType is the resource type filter for past meeting participant queries.
const pastMeetingParticipantResourceType = "v1_past_meeting_participant"

// pastMeetingSummaryResourceType is the resource type filter for past meeting summary queries.
const pastMeetingSummaryResourceType = "v1_past_meeting_summary"

// pastMeetingResourceType is the resource type filter for past meeting queries.
const pastMeetingResourceType = "v1_past_meeting"

// pastMeetingRecordingResourceType is the resource type filter for past meeting recording queries.
const pastMeetingRecordingResourceType = "v1_past_meeting_recording"

// pastMeetingTranscriptResourceType is the resource type filter for past meeting transcript queries.
const pastMeetingTranscriptResourceType = "v1_past_meeting_transcript"

// Lookup-tag prefixes the meeting service writes on its index documents so a
// record can be fetched by id. Meeting and summary documents carry `id`, not
// `uid`, so a `uid:` filter never matches them. The tag alone is not enough
// either: the meeting id tag is also written on other document types that
// refer to the same meeting, so every lookup keeps its `Type` filter.
const (
	meetingIDTagPrefix            = "meeting_id:"
	pastMeetingSummaryIDTagPrefix = "past_meeting_summary_id:"
)

// registrantScopeRefusal is the tool error for a caller without full view who
// names no meeting: LFX Self Serve shows registrants per meeting, to its
// organizers and registrants, and has no cross-meeting list for anyone else.
const registrantScopeRefusal = "Error: registrants are available per meeting as LFX Self Serve shows them to you: set meeting_id."

// registrantFilterRefusal is the tool error for a name filter from a caller
// without full view on a meeting they do not organize.
const registrantFilterRefusal = "Error: name is available for meetings you organize: set meeting_id to a meeting you organize."

// resourceLookup selects how a single record is fetched from the query
// service. A non-empty tagPrefix looks the record up by its lookup tag
// (`<tagPrefix><uid>`); an empty one keeps the `uid:` field filter that
// registrant and participant documents are matched by.
type resourceLookup struct {
	tagPrefix string
}

// payload builds the single-record query for uid of the given resource type.
func (l resourceLookup) payload(resourceType, uid string) *querysvc.QueryResourcesPayload {
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		PageSize: 1,
		Sort:     "name_asc",
	}
	if l.tagPrefix != "" {
		payload.TagsAll = []string{l.tagPrefix + uid}
	} else {
		payload.Filters = []string{fmt.Sprintf("uid:%s", uid)}
	}
	return payload
}

// MeetingConfig holds configuration shared by meeting tools.
type MeetingConfig struct {
	// Clients is the shared LFX v2 API client instance. It must be created once
	// at startup so that its token cache persists across requests.
	Clients *lfxv2.Clients
}

var meetingConfig *MeetingConfig

// SetMeetingConfig sets the configuration for meeting tools.
func SetMeetingConfig(cfg *MeetingConfig) {
	meetingConfig = cfg
}

// RegisterSearchMeetings registers the search_meetings tool with the MCP server.
// When asGroups is true, the tool description uses group-oriented language and
// the committee_uid parameter is renamed to group_uid; otherwise the standard
// committee terminology is used.
func RegisterSearchMeetings(server *mcp.Server, asGroups bool) {
	if asGroups {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "search_meetings",
			Description: "Search for LFX meetings (group calls, also called committee calls, working group sessions) using the query service. Returns the meetings visible to the caller, as in LFX Self Serve. Set only_mine for the meetings you are registered for, as in LFX Self Serve's My Meetings. Events (conferences, registrations, attendees, speakers, sponsorships) are standard metrics: when query_lfx_standard_metrics is available to you, read read_lfx_standard_metrics_guidance and use it.",
			Annotations: &mcp.ToolAnnotations{
				Title:        "Search Meetings",
				ReadOnlyHint: true,
			},
		}, handleSearchMeetingsGroupMode)
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_meetings",
		Description: "Search for LFX meetings (committee calls, working group sessions) using the query service. Returns the meetings visible to the caller, as in LFX Self Serve. Set only_mine for the meetings you are registered for, as in LFX Self Serve's My Meetings. Events (conferences, registrations, attendees, speakers, sponsorships) are standard metrics: when query_lfx_standard_metrics is available to you, read read_lfx_standard_metrics_guidance and use it.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Search Meetings",
			ReadOnlyHint: true,
		},
	}, handleSearchMeetings)
}

// RegisterGetMeeting registers the get_meeting tool with the MCP server.
func RegisterGetMeeting(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_meeting",
		Description: "Get an LFX meeting by its UID using the query service.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Get Meeting",
			ReadOnlyHint: true,
		},
	}, handleGetMeeting)
}

// RegisterSearchMeetingRegistrants registers the search_meeting_registrants tool with the MCP server.
// When asGroups is true, the tool description uses group-oriented language and
// the committee_uid parameter is renamed to group_uid; otherwise the standard
// committee terminology is used.
func RegisterSearchMeetingRegistrants(server *mcp.Server, asGroups bool) {
	if asGroups {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "search_meeting_registrants",
			Description: "Search for LFX meeting registrants using the query service. Supports filtering by meeting ID or group UID (also known as committee UID) and by registrant name, with paging. You get, per meeting_id, the registrant list LFX Self Serve shows you: the full list for meetings you organize, the guest list without e-mail for meetings you are registered for, nothing for others.",
			Annotations: &mcp.ToolAnnotations{
				Title:        "Search Meeting Registrants",
				ReadOnlyHint: true,
			},
		}, handleSearchMeetingRegistrantsGroupMode)
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_meeting_registrants",
		Description: "Search for LFX meeting registrants using the query service. Supports filtering by meeting ID or committee UID and by registrant name, with paging. You get, per meeting_id, the registrant list LFX Self Serve shows you: the full list for meetings you organize, the guest list without e-mail for meetings you are registered for, nothing for others.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Search Meeting Registrants",
			ReadOnlyHint: true,
		},
	}, handleSearchMeetingRegistrants)
}

// RegisterGetMeetingRegistrant registers the get_meeting_registrant tool with the MCP server.
func RegisterGetMeetingRegistrant(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_meeting_registrant",
		Description: "Get an LFX meeting registrant by its UID using the query service.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Get Meeting Registrant",
			ReadOnlyHint: true,
		},
	}, handleGetMeetingRegistrant)
}

// RegisterSearchPastMeetingParticipants registers the search_past_meeting_participants tool with the MCP server.
// When asGroups is true, the tool description uses group-oriented language and
// the committee_uid parameter is renamed to group_uid; otherwise the standard
// committee terminology is used.
func RegisterSearchPastMeetingParticipants(server *mcp.Server, asGroups bool) {
	if asGroups {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "search_past_meeting_participants",
			Description: "Search for LFX past meeting participants. Filter by past meeting ID (meeting_and_occurrence_id), group UID (also known as committee UID) or project UID, by name, by meeting start date range (date_from/date_to, resolved through the past meetings of that project or group), attended_only, and exact stored org_name. People are de-duplicated by identity like LFX Self Serve: LFX username when both records have one, else e-mail, else normalised name; dedupe=false returns raw records. count_only returns the record count with complete and visibility. Results cover only the meetings and participant records visible to the caller. Per past_meeting_id or date range you get what LFX Self Serve shows you: the full list for past meetings you organize; hosts' names and your own record for public unrestricted ones and ones you hosted, were invited to, attended or whose group you belong to; else only yours. truncated_records=true means the search reached the record cap before all meetings were checked.",
			Annotations: &mcp.ToolAnnotations{
				Title:        "Search Past Meeting Participants",
				ReadOnlyHint: true,
			},
		}, handleSearchPastMeetingParticipantsGroupMode)
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_past_meeting_participants",
		Description: "Search for LFX past meeting participants. Filter by past meeting ID (meeting_and_occurrence_id), committee UID or project UID, by name, by meeting start date range (date_from/date_to, resolved through the past meetings of that project or committee), attended_only, and exact stored org_name. People are de-duplicated by identity like LFX Self Serve: LFX username when both records have one, else e-mail, else normalised name; dedupe=false returns raw records. count_only returns the record count with complete and visibility. Results cover only the meetings and participant records visible to the caller. Per past_meeting_id or date range you get what LFX Self Serve shows you: the full list for past meetings you organize; hosts' names and your own record for public unrestricted ones and ones you hosted, were invited to, attended or whose committee you belong to; else only yours. truncated_records=true means the search reached the record cap before all meetings were checked.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Search Past Meeting Participants",
			ReadOnlyHint: true,
		},
	}, handleSearchPastMeetingParticipants)
}

// RegisterGetPastMeetingParticipant registers the get_past_meeting_participant tool with the MCP server.
func RegisterGetPastMeetingParticipant(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_past_meeting_participant",
		Description: "Get an LFX past meeting participant by its UID using the query service.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Get Past Meeting Participant",
			ReadOnlyHint: true,
		},
	}, handleGetPastMeetingParticipant)
}

// RegisterSearchPastMeetingSummaries registers the search_past_meeting_summaries tool with the MCP server.
func RegisterSearchPastMeetingSummaries(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_past_meeting_summaries",
		Description: "Search for LFX past meeting summaries using the query service. Supports filtering by past meeting ID (the meeting_and_occurrence_id value, e.g. 91461158520-1771596000000), project UID, and name. A non-empty edited_content supersedes the generated content; present it.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Search Past Meeting Summaries",
			ReadOnlyHint: true,
		},
	}, handleSearchPastMeetingSummaries)
}

// RegisterSearchPastMeetings registers the search_past_meetings tool with the MCP server.
// When asGroups is true, the tool description uses group-oriented language and
// the committee_uid parameter is renamed to group_uid; otherwise the standard
// committee terminology is used.
func RegisterSearchPastMeetings(server *mcp.Server, asGroups bool) {
	if asGroups {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "search_past_meetings",
			Description: "Search for LFX past meetings (v1_past_meeting) using the query service. Supports filtering by project, group (also known as committee), meeting ID, date range, and name. Returns the past meetings visible to the caller. Set only_mine for the past meetings you were invited to or attended, as in LFX Self Serve's My Meetings. Filters combine with AND: a record must match every filter given.",
			Annotations: &mcp.ToolAnnotations{
				Title:        "Search Past Meetings",
				ReadOnlyHint: true,
			},
		}, handleSearchPastMeetingsGroupMode)
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_past_meetings",
		Description: "Search for LFX past meetings using the query service. Supports filtering by project, committee, meeting ID, date range, and name. Returns the past meetings visible to the caller. Set only_mine for the past meetings you were invited to or attended, as in LFX Self Serve's My Meetings. Filters combine with AND: a record must match every filter given.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Search Past Meetings",
			ReadOnlyHint: true,
		},
	}, handleSearchPastMeetings)
}

// RegisterGetPastMeeting registers the get_past_meeting tool with the MCP server.
func RegisterGetPastMeeting(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_past_meeting",
		Description: "Get an LFX past meeting by its UID, with its recording and transcript (with links) and its materials: AI summary and attachments, each with the kind and material_uid read_meeting_material takes (the transcript: kind transcript, this UID). What is absent or inaccessible to you is omitted.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Get Past Meeting",
			ReadOnlyHint: true,
		},
	}, handleGetPastMeeting)
}

// SearchMeetingsArgs defines the input parameters for the search_meetings tool.
type SearchMeetingsArgs struct {
	Name         string `json:"name,omitempty" jsonschema:"Name or partial name of the meeting to search for"`
	ProjectUID   string `json:"project_uid,omitempty" jsonschema:"Filter meetings by project UID (ignored when committee_uid is set)"`
	CommitteeUID string `json:"committee_uid,omitempty" jsonschema:"Filter meetings by committee UID"`
	DateField    string `json:"date_field,omitempty" jsonschema:"Date field to filter on (default start_time when date_from or date_to is set)"`
	DateFrom     string `json:"date_from,omitempty" jsonschema:"Start date inclusive in ISO 8601 format (e.g. 2025-01-01)"`
	DateTo       string `json:"date_to,omitempty" jsonschema:"End date inclusive in ISO 8601 format (e.g. 2025-12-31)"`
	Sort         string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc"`
	OnlyMine     bool   `json:"only_mine,omitempty" jsonschema:"When true, return only the meetings you are registered for (as host or participant) under your LFX login, as LFX Self Serve's My Meetings lists them. Needs a personal login. An empty page means none of them matches the other filters or this page, not that none exist; follow page_token when present"`
	PageSize     int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken    string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// SearchMeetingsGroupArgs is the groups-mode variant of SearchMeetingsArgs.
type SearchMeetingsGroupArgs struct {
	Name       string `json:"name,omitempty" jsonschema:"Name or partial name of the meeting to search for"`
	ProjectUID string `json:"project_uid,omitempty" jsonschema:"Filter meetings by project UID (ignored when group_uid is set)"`
	GroupUID   string `json:"group_uid,omitempty" jsonschema:"Filter meetings by group UID (also known as committee UID)"`
	DateField  string `json:"date_field,omitempty" jsonschema:"Date field to filter on (default start_time when date_from or date_to is set)"`
	DateFrom   string `json:"date_from,omitempty" jsonschema:"Start date inclusive in ISO 8601 format (e.g. 2025-01-01)"`
	DateTo     string `json:"date_to,omitempty" jsonschema:"End date inclusive in ISO 8601 format (e.g. 2025-12-31)"`
	Sort       string `json:"sort,omitempty" jsonschema:"Sort order for results (default name_asc),enum=name_asc,enum=name_desc,enum=updated_asc,enum=updated_desc"`
	OnlyMine   bool   `json:"only_mine,omitempty" jsonschema:"When true, return only the meetings you are registered for (as host or participant) under your LFX login, as LFX Self Serve's My Meetings lists them. Needs a personal login. An empty page means none of them matches the other filters or this page, not that none exist; follow page_token when present"`
	PageSize   int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken  string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// GetMeetingArgs defines the input parameters for the get_meeting tool.
type GetMeetingArgs struct {
	UID string `json:"uid" jsonschema:"The UID of the meeting to retrieve"`
}

// SearchMeetingRegistrantsArgs defines the input parameters for the search_meeting_registrants tool.
type SearchMeetingRegistrantsArgs struct {
	MeetingID    string `json:"meeting_id,omitempty" jsonschema:"Filter registrants by meeting ID"`
	CommitteeUID string `json:"committee_uid,omitempty" jsonschema:"Filter registrants by committee UID (ignored when meeting_id is set)"`
	Name         string `json:"name,omitempty" jsonschema:"Name or partial name of the registrant to search for"`
	Sort         string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc"`
	PageSize     int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken    string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// SearchMeetingRegistrantsGroupArgs is the groups-mode variant of SearchMeetingRegistrantsArgs.
type SearchMeetingRegistrantsGroupArgs struct {
	MeetingID string `json:"meeting_id,omitempty" jsonschema:"Filter registrants by meeting ID"`
	GroupUID  string `json:"group_uid,omitempty" jsonschema:"Filter registrants by group UID (also known as committee UID; ignored when meeting_id is set)"`
	Name      string `json:"name,omitempty" jsonschema:"Name or partial name of the registrant to search for"`
	Sort      string `json:"sort,omitempty" jsonschema:"Sort order for results (default name_asc),enum=name_asc,enum=name_desc,enum=updated_asc,enum=updated_desc"`
	PageSize  int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// GetMeetingRegistrantArgs defines the input parameters for the get_meeting_registrant tool.
type GetMeetingRegistrantArgs struct {
	UID string `json:"uid" jsonschema:"The UID of the meeting registrant to retrieve"`
}

// SearchPastMeetingParticipantsArgs defines the input parameters for the search_past_meeting_participants tool.
// The handler lives in past_meeting_participants.go.
type SearchPastMeetingParticipantsArgs struct {
	PastMeetingID string `json:"past_meeting_id,omitempty" jsonschema:"Filter participants by past meeting ID (the meeting_and_occurrence_id value, e.g. 91461158520-1771596000000); takes precedence over committee_uid and project_uid"`
	CommitteeUID  string `json:"committee_uid,omitempty" jsonschema:"Filter participants by committee UID (ignored when past_meeting_id is set; takes precedence over project_uid)"`
	ProjectUID    string `json:"project_uid,omitempty" jsonschema:"Filter participants by project UID (ignored when past_meeting_id or committee_uid is set)"`
	Name          string `json:"name,omitempty" jsonschema:"Name or partial name of the participant to search for"`
	DateFrom      string `json:"date_from,omitempty" jsonschema:"Only participants of past meetings that started on or after this ISO 8601 date (e.g. 2026-06-01); requires project_uid or committee_uid, resolved via that scope's past meetings"`
	DateTo        string `json:"date_to,omitempty" jsonschema:"Only participants of past meetings that started on or before this ISO 8601 date (e.g. 2026-06-30)"`
	MaxMeetings   int    `json:"max_meetings,omitempty" jsonschema:"With a date range: maximum past meetings to expand (default 50, max 200), earliest first (past meetings sort chronologically); truncated_meetings=true in the result when the cap was hit"`
	AttendedOnly  bool   `json:"attended_only,omitempty" jsonschema:"Only participants who attended (is_attended:true)"`
	OrgName       string `json:"org_name,omitempty" jsonschema:"Exact stored organisation name, case-sensitive (copy it from a participant record)"`
	CountOnly     bool   `json:"count_only,omitempty" jsonschema:"Return only {count, complete, visibility, note}: the number of participant records (not people or attendances) matching the filters"`
	Dedupe        *bool  `json:"dedupe,omitempty" jsonschema:"People are de-duplicated by identity like LFX Self Serve: LFX username when both records have one, else e-mail, else normalised name; dedupe=false returns raw records. default true; applies within the returned page (or the whole date range)"`
	Sort          string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc; with a date range the sort applies within each meeting and meetings are listed earliest first"`
	PageSize      int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100); ignored with a date range. truncated_records=true means the search reached the record cap before all meetings were checked"`
	PageToken     string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response (not usable with a date range)"`
}

// SearchPastMeetingParticipantsGroupArgs is the groups-mode variant of SearchPastMeetingParticipantsArgs.
type SearchPastMeetingParticipantsGroupArgs struct {
	PastMeetingID string `json:"past_meeting_id,omitempty" jsonschema:"Filter participants by past meeting ID (the meeting_and_occurrence_id value, e.g. 91461158520-1771596000000); takes precedence over group_uid and project_uid"`
	GroupUID      string `json:"group_uid,omitempty" jsonschema:"Filter participants by group UID (also known as committee UID) (ignored when past_meeting_id is set; takes precedence over project_uid)"`
	ProjectUID    string `json:"project_uid,omitempty" jsonschema:"Filter participants by project UID (ignored when past_meeting_id or group_uid is set)"`
	Name          string `json:"name,omitempty" jsonschema:"Name or partial name of the participant to search for"`
	DateFrom      string `json:"date_from,omitempty" jsonschema:"Only participants of past meetings that started on or after this ISO 8601 date (e.g. 2026-06-01); requires project_uid or group_uid, resolved via that scope's past meetings"`
	DateTo        string `json:"date_to,omitempty" jsonschema:"Only participants of past meetings that started on or before this ISO 8601 date (e.g. 2026-06-30)"`
	MaxMeetings   int    `json:"max_meetings,omitempty" jsonschema:"With a date range: maximum past meetings to expand (default 50, max 200), earliest first (past meetings sort chronologically); truncated_meetings=true in the result when the cap was hit"`
	AttendedOnly  bool   `json:"attended_only,omitempty" jsonschema:"Only participants who attended (is_attended:true)"`
	OrgName       string `json:"org_name,omitempty" jsonschema:"Exact stored organisation name, case-sensitive (copy it from a participant record)"`
	CountOnly     bool   `json:"count_only,omitempty" jsonschema:"Return only {count, complete, visibility, note}: the number of participant records (not people or attendances) matching the filters"`
	Dedupe        *bool  `json:"dedupe,omitempty" jsonschema:"People are de-duplicated by identity like LFX Self Serve: LFX username when both records have one, else e-mail, else normalised name; dedupe=false returns raw records. default true; applies within the returned page (or the whole date range)"`
	Sort          string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc; with a date range the sort applies within each meeting and meetings are listed earliest first"`
	PageSize      int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100); ignored with a date range. truncated_records=true means the search reached the record cap before all meetings were checked"`
	PageToken     string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response (not usable with a date range)"`
}

// GetPastMeetingParticipantArgs defines the input parameters for the get_past_meeting_participant tool.
type GetPastMeetingParticipantArgs struct {
	UID string `json:"uid" jsonschema:"The UID of the past meeting participant to retrieve"`
}

// SearchPastMeetingSummariesArgs defines the input parameters for the search_past_meeting_summaries tool.
type SearchPastMeetingSummariesArgs struct {
	PastMeetingID string `json:"past_meeting_id,omitempty" jsonschema:"Filter summaries by past meeting ID (the meeting_and_occurrence_id value, e.g. 91461158520-1771596000000)"`
	ProjectUID    string `json:"project_uid,omitempty" jsonschema:"Filter summaries by project UID (ignored when past_meeting_id is set)"`
	Name          string `json:"name,omitempty" jsonschema:"Name or partial name of the summary to search for"`
	Sort          string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc"`
	PageSize      int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken     string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// handleSearchMeetings implements the search_meetings tool logic.
func handleSearchMeetings(ctx context.Context, req *mcp.CallToolRequest, args SearchMeetingsArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return nil, resourceSearchResult{}, toolError("Error: meeting tools not configured")
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to extract MCP token: %v", err))
	}

	clients := meetingConfig.Clients

	pageSize := args.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}

	sort := args.Sort
	if sort == "" {
		sort = "name_asc"
	}

	resourceType := meetingResourceType
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		PageSize: pageSize,
		Sort:     sort,
	}

	if args.Name != "" {
		payload.Name = &args.Name
	}

	// committee_uid takes precedence over project_uid when both are provided
	// because committee resolves to a more specific filter.
	if args.CommitteeUID != "" {
		parentRef := "committee:" + args.CommitteeUID
		payload.Parent = &parentRef
	} else if args.ProjectUID != "" {
		parentRef := "project:" + args.ProjectUID
		payload.Parent = &parentRef
	}

	if args.DateFrom != "" || args.DateTo != "" {
		dateField := args.DateField
		if dateField == "" {
			dateField = "start_time"
		}
		payload.DateField = &dateField
		if args.DateFrom != "" {
			payload.DateFrom = &args.DateFrom
		}
		if args.DateTo != "" {
			payload.DateTo = &args.DateTo
		}
	}

	if args.PageToken != "" {
		payload.PageToken = &args.PageToken
	}

	if args.OnlyMine {
		if err := applyOnlyMine(payload, tokenInfo); err != nil {
			return nil, resourceSearchResult{}, err
		}
	}

	logger.InfoContext(ctx, "searching meetings", "name", args.Name, "project_uid", args.ProjectUID, "committee_uid", args.CommitteeUID, "only_mine", args.OnlyMine, "page_size", pageSize)

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		logger.ErrorContext(ctx, "QueryResources failed", "error", err)
		return nil, resourceSearchResult{}, toolError(friendlyAPIError("failed to search meetings", err))
	}

	for _, res := range result.Resources {
		if res != nil {
			res.Data = trimMeetingResultFields(res.Data)
		}
	}
	if !HasFullView(ctx) {
		trimResourcesData(result.Resources, trimMeetingPeopleFields)
	}

	out := newResourceSearchResult("meetings", result, pageSize, args.PageToken != "")

	omitted := fitMeetingOccurrences(out.Resources, occurrenceWindowFor(args), meetingSearchNow())
	if omitted > 0 {
		out.Warnings = append(out.Warnings, occurrenceNote)
	}

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal search result", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to format result: %v", err))
	}

	logger.InfoContext(ctx, "search_meetings succeeded", "count", len(result.Resources), "occurrences_omitted", omitted)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, out, nil
}

// handleGetMeeting implements the get_meeting tool logic.
func handleGetMeeting(ctx context.Context, req *mcp.CallToolRequest, args GetMeetingArgs) (*mcp.CallToolResult, any, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "Error: meeting tools not configured"},
			},
			IsError: true,
		}, nil, nil
	}

	if args.UID == "" {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "Error: uid is required"},
			},
			IsError: true,
		}, nil, nil
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Error: failed to extract MCP token: %v", err)},
			},
			IsError: true,
		}, nil, nil
	}

	clients := meetingConfig.Clients

	logger.InfoContext(ctx, "fetching meeting", "uid", args.UID)

	resourceType := meetingResourceType
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		TagsAll:  []string{meetingIDTagPrefix + args.UID},
		PageSize: 1,
		Sort:     "name_asc",
	}

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		logger.ErrorContext(ctx, "QueryResources failed", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: friendlyAPIError("failed to get meeting", err)},
			},
			IsError: true,
		}, nil, nil
	}

	if len(result.Resources) == 0 {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: lookupNotVisibleMessage("meeting", args.UID)},
			},
			IsError: true,
		}, nil, nil
	}

	result.Resources[0].Data = trimMeetingResultFields(result.Resources[0].Data)
	if !HasFullView(ctx) {
		trimMeetingPeopleFields(result.Resources[0].Data)
	}

	prettyJSON, err := json.MarshalIndent(result.Resources[0], "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal meeting result", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Error: failed to format result: %v", err)},
			},
			IsError: true,
		}, nil, nil
	}

	logger.InfoContext(ctx, "get_meeting succeeded", "uid", args.UID)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, nil, nil
}

// handleSearchMeetingRegistrants implements the search_meeting_registrants tool logic.
func handleSearchMeetingRegistrants(ctx context.Context, req *mcp.CallToolRequest, args SearchMeetingRegistrantsArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return nil, resourceSearchResult{}, toolError("Error: meeting tools not configured")
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to extract MCP token: %v", err))
	}

	clients := meetingConfig.Clients

	pageSize := args.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}

	sort := args.Sort
	if sort == "" {
		sort = "name_asc"
	}

	resourceType := meetingRegistrantResourceType
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		PageSize: pageSize,
		Sort:     sort,
	}

	// meeting_id takes precedence over committee_uid because only one filter
	// of this type can be set; prefer the more specific filter.
	if args.MeetingID != "" {
		parentRef := "meeting:" + args.MeetingID
		payload.Parent = &parentRef
	} else if args.CommitteeUID != "" {
		parentRef := "committee:" + args.CommitteeUID
		payload.Parent = &parentRef
	}

	if args.Name != "" {
		payload.Name = &args.Name
	}

	if args.PageToken != "" {
		payload.PageToken = &args.PageToken
	}

	logger.InfoContext(ctx, "searching meeting registrants", "meeting_id", args.MeetingID, "committee_uid", args.CommitteeUID, "name", args.Name, "page_size", pageSize)

	// Without full view, the result follows what LFX Self Serve shows the
	// caller of one meeting (people_visibility_meetings.go): meeting_id is
	// required, since Self Serve has no cross-meeting registrant list for
	// anyone but a meeting's organizers; the view is decided before the
	// query, so a meeting that shows the caller nothing is not read at all
	// and no page token can span its registrants; name, which can probe for
	// a person, is accepted only when the caller organizes the meeting.
	fullView := HasFullView(ctx)
	var views map[string]registrantView
	if !fullView {
		if args.MeetingID == "" {
			return nil, resourceSearchResult{}, toolError(registrantScopeRefusal)
		}
		views, err = registrantViews(ctx, clients, tokenInfo, []string{args.MeetingID})
		if err != nil {
			logger.ErrorContext(ctx, "registrant visibility check failed", "error", err)
			return nil, resourceSearchResult{}, toolError(peopleVisibilityUnavailableMessage)
		}
		if args.Name != "" && views[args.MeetingID] != registrantOrganizer {
			return nil, resourceSearchResult{}, toolError(registrantFilterRefusal)
		}
	}

	result := &querysvc.QueryResourcesResult{}
	if fullView || views[args.MeetingID] != registrantHidden {
		result, err = clients.QuerySvc.QueryResources(ctx, payload)
		if err != nil {
			logger.ErrorContext(ctx, "QueryResources failed", "error", err)
			return nil, resourceSearchResult{}, toolError(friendlyAPIError("failed to search meeting registrants", err))
		}
	}

	if !fullView {
		result.Resources = filterRegistrants(result.Resources, views, tokenInfo)
	}

	out := newResourceSearchResult("meeting registrants", result, pageSize, args.PageToken != "")

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal search result", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to format result: %v", err))
	}

	logger.InfoContext(ctx, "search_meeting_registrants succeeded", "count", len(result.Resources))

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, out, nil
}

// handleGetMeetingRegistrant implements the get_meeting_registrant tool logic.
func handleGetMeetingRegistrant(ctx context.Context, req *mcp.CallToolRequest, args GetMeetingRegistrantArgs) (*mcp.CallToolResult, any, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "Error: meeting tools not configured"},
			},
			IsError: true,
		}, nil, nil
	}

	if args.UID == "" {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "Error: uid is required"},
			},
			IsError: true,
		}, nil, nil
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Error: failed to extract MCP token: %v", err)},
			},
			IsError: true,
		}, nil, nil
	}

	clients := meetingConfig.Clients

	logger.InfoContext(ctx, "fetching meeting registrant", "uid", args.UID)

	resourceType := meetingRegistrantResourceType
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		Filters:  []string{fmt.Sprintf("uid:%s", args.UID)},
		PageSize: 1,
		Sort:     "name_asc",
	}

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		logger.ErrorContext(ctx, "QueryResources failed", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: friendlyAPIError("failed to get meeting registrant", err)},
			},
			IsError: true,
		}, nil, nil
	}

	if len(result.Resources) == 0 {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: lookupNotVisibleMessage("meeting registrant", args.UID)},
			},
			IsError: true,
		}, nil, nil
	}

	// Without full view, the record follows what LFX Self Serve shows the
	// caller of its meeting; a record it does not show reads like one that
	// is not visible at all.
	if !HasFullView(ctx) {
		views, err := registrantViews(ctx, clients, tokenInfo, dataStrings(result.Resources[:1], "meeting_id"))
		if err != nil {
			logger.ErrorContext(ctx, "registrant visibility check failed", "error", err)
			return errorResult(peopleVisibilityUnavailableMessage), nil, nil
		}
		shown := filterRegistrants(result.Resources[:1], views, tokenInfo)
		if len(shown) == 0 {
			return errorResult(lookupNotVisibleMessage("meeting registrant", args.UID)), nil, nil
		}
		result.Resources[0] = shown[0]
	}

	prettyJSON, err := json.MarshalIndent(result.Resources[0], "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal meeting registrant result", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Error: failed to format result: %v", err)},
			},
			IsError: true,
		}, nil, nil
	}

	logger.InfoContext(ctx, "get_meeting_registrant succeeded", "uid", args.UID)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, nil, nil
}

// handleGetPastMeetingParticipant implements the get_past_meeting_participant tool logic.
func handleGetPastMeetingParticipant(ctx context.Context, req *mcp.CallToolRequest, args GetPastMeetingParticipantArgs) (*mcp.CallToolResult, any, error) {
	return handleGetPastMeetingResource(ctx, req, pastMeetingParticipantResourceType, "past meeting participant", args.UID, resourceLookup{})
}

// handleSearchPastMeetingSummaries implements the search_past_meeting_summaries tool logic.
func handleSearchPastMeetingSummaries(ctx context.Context, req *mcp.CallToolRequest, args SearchPastMeetingSummariesArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return nil, resourceSearchResult{}, toolError("Error: meeting tools not configured")
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to extract MCP token: %v", err))
	}

	clients := meetingConfig.Clients

	pageSize := args.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}

	sort := args.Sort
	if sort == "" {
		sort = "name_asc"
	}

	resourceType := pastMeetingSummaryResourceType
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		PageSize: pageSize,
		Sort:     sort,
	}

	// past_meeting_id takes precedence over project_uid; only one filter of this type can be set.
	if args.PastMeetingID != "" {
		parentRef := "past_meeting:" + args.PastMeetingID
		payload.Parent = &parentRef
	} else if args.ProjectUID != "" {
		parentRef := "project:" + args.ProjectUID
		payload.Parent = &parentRef
	}

	if args.Name != "" {
		payload.Name = &args.Name
	}

	if args.PageToken != "" {
		payload.PageToken = &args.PageToken
	}

	logger.InfoContext(ctx, "searching past meeting summaries",
		"past_meeting_id", args.PastMeetingID,
		"project_uid", args.ProjectUID,
		"name", args.Name,
		"page_size", pageSize,
	)

	// Known gap: the summaries of a meeting set to "Invited guests only" are
	// shown only with full access, as LFX Self Serve shows them (see
	// pastMeetingMaterialsWithheld). A past meeting named is decided before
	// the query, and one withheld is answered with an empty page, as one with
	// no summary visible; a wider search drops the withheld past meetings'
	// summaries from the page it reads.
	// Self Serve applies it in hasMeetingFullAccess and
	// checkPastMeetingAccess; remove it with the gap in
	// meeting_material_access.go.
	fullView := HasFullView(ctx)
	if !fullView && args.PastMeetingID != "" {
		withheld, err := withheldPastMeetings(ctx, clients, tokenInfo, []string{args.PastMeetingID})
		if err != nil {
			logger.ErrorContext(ctx, "checking access to the past meeting's summaries failed", "error", err)
			return nil, resourceSearchResult{}, toolError(peopleVisibilityUnavailableMessage)
		}
		if withheld[args.PastMeetingID] {
			return summarySearchResponse(ctx, logger, args, &querysvc.QueryResourcesResult{}, pageSize)
		}
	}

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		logger.ErrorContext(ctx, "QueryResources failed", "error", err)
		return nil, resourceSearchResult{}, toolError(friendlyAPIError("failed to search past meeting summaries", err))
	}

	if !fullView {
		if args.PastMeetingID == "" {
			withheld, err := withheldPastMeetings(ctx, clients, tokenInfo, dataStrings(result.Resources, "meeting_and_occurrence_id"))
			if err != nil {
				logger.ErrorContext(ctx, "checking access to the summaries' past meetings failed", "error", err)
				return nil, resourceSearchResult{}, toolError(peopleVisibilityUnavailableMessage)
			}
			result.Resources = dropWithheldResources(result.Resources, "meeting_and_occurrence_id", withheld)
		}
		trimResourcesData(result.Resources, trimSummaryPeopleFields)
	}

	return summarySearchResponse(ctx, logger, args, result, pageSize)
}

// summarySearchResponse renders a search_past_meeting_summaries page.
func summarySearchResponse(ctx context.Context, logger *slog.Logger, args SearchPastMeetingSummariesArgs, result *querysvc.QueryResourcesResult, pageSize int) (*mcp.CallToolResult, resourceSearchResult, error) {
	out := newResourceSearchResult("past-meeting summaries", result, pageSize, args.PageToken != "")

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal search result", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to format result: %v", err))
	}

	logger.InfoContext(ctx, "search past meeting summaries succeeded", "past_meeting_id", args.PastMeetingID, "project_uid", args.ProjectUID, "count", len(result.Resources))

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, out, nil
}

// handleGetPastMeetingResource is a shared implementation for getting a past meeting resource by UID.
func handleGetPastMeetingResource(ctx context.Context, req *mcp.CallToolRequest, resourceType, resourceLabel, uid string, lookup resourceLookup) (*mcp.CallToolResult, any, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "Error: meeting tools not configured"},
			},
			IsError: true,
		}, nil, nil
	}

	if uid == "" {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "Error: uid is required"},
			},
			IsError: true,
		}, nil, nil
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Error: failed to extract MCP token: %v", err)},
			},
			IsError: true,
		}, nil, nil
	}

	clients := meetingConfig.Clients

	logger.InfoContext(ctx, "fetching "+resourceLabel, "uid", uid)

	payload := lookup.payload(resourceType, uid)

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		logger.ErrorContext(ctx, "QueryResources failed", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: friendlyAPIError("failed to get "+resourceLabel, err)},
			},
			IsError: true,
		}, nil, nil
	}

	if len(result.Resources) == 0 {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: lookupNotVisibleMessage(resourceLabel, uid)},
			},
			IsError: true,
		}, nil, nil
	}

	// Without full view, the record follows what LFX Self Serve shows the
	// caller (people_visibility_meetings.go): a participant record it does
	// not show reads like one that is not visible at all.
	if !HasFullView(ctx) {
		switch resourceType {
		case pastMeetingParticipantResourceType:
			views, err := participantViews(ctx, clients, dataStrings(result.Resources[:1], "meeting_and_occurrence_id"), nil)
			if err != nil {
				logger.ErrorContext(ctx, "participant visibility check failed", "error", err)
				return errorResult(peopleVisibilityUnavailableMessage), nil, nil
			}
			shown := filterParticipants(result.Resources[:1], views, tokenInfo)
			if len(shown) == 0 {
				return errorResult(lookupNotVisibleMessage(resourceLabel, uid)), nil, nil
			}
			result.Resources[0] = shown[0]
		}
	}

	prettyJSON, err := json.MarshalIndent(result.Resources[0], "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal result", "error", err)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Error: failed to format result: %v", err)},
			},
			IsError: true,
		}, nil, nil
	}

	logger.InfoContext(ctx, "get "+resourceLabel+" succeeded", "uid", uid)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, nil, nil
}

// SearchPastMeetingsArgs defines the input parameters for the search_past_meetings tool.
type SearchPastMeetingsArgs struct {
	Name         string `json:"name,omitempty" jsonschema:"Name or partial name of the past meeting to search for"`
	ProjectUID   string `json:"project_uid,omitempty" jsonschema:"Filter past meetings by project UID"`
	CommitteeUID string `json:"committee_uid,omitempty" jsonschema:"Filter past meetings by committee UID"`
	MeetingID    string `json:"meeting_id,omitempty" jsonschema:"Filter past meetings by meeting ID"`
	DateField    string `json:"date_field,omitempty" jsonschema:"Date field to filter on (default start_time when date_from or date_to is set); also accepts end_time"`
	DateFrom     string `json:"date_from,omitempty" jsonschema:"Start date inclusive in ISO 8601 format (e.g. 2025-01-01)"`
	DateTo       string `json:"date_to,omitempty" jsonschema:"End date inclusive in ISO 8601 format (e.g. 2025-12-31)"`
	Sort         string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc"`
	OnlyMine     bool   `json:"only_mine,omitempty" jsonschema:"When true, return only the past meetings you were invited to or attended (as host, invitee or attendee) under your LFX login, as LFX Self Serve's My Meetings lists them. Needs a personal login. An empty page means none of them matches the other filters or this page, not that none exist; follow page_token when present"`
	PageSize     int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken    string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// GetPastMeetingArgs defines the input parameters for the get_past_meeting tool.
type GetPastMeetingArgs struct {
	UID string `json:"uid" jsonschema:"The UID of the past meeting to retrieve"`
}

// SearchPastMeetingsGroupArgs is the groups-mode variant of SearchPastMeetingsArgs.
type SearchPastMeetingsGroupArgs struct {
	Name       string `json:"name,omitempty" jsonschema:"Name or partial name of the past meeting to search for"`
	ProjectUID string `json:"project_uid,omitempty" jsonschema:"Filter past meetings by project UID"`
	GroupUID   string `json:"group_uid,omitempty" jsonschema:"Filter past meetings by group UID (also known as committee UID)"`
	MeetingID  string `json:"meeting_id,omitempty" jsonschema:"Filter past meetings by meeting ID"`
	DateField  string `json:"date_field,omitempty" jsonschema:"Date field to filter on (default start_time when date_from or date_to is set); also accepts end_time"`
	DateFrom   string `json:"date_from,omitempty" jsonschema:"Start date inclusive in ISO 8601 format (e.g. 2025-01-01)"`
	DateTo     string `json:"date_to,omitempty" jsonschema:"End date inclusive in ISO 8601 format (e.g. 2025-12-31)"`
	Sort       string `json:"sort,omitempty" jsonschema:"Sort order: name_asc (default), name_desc, updated_asc, updated_desc"`
	OnlyMine   bool   `json:"only_mine,omitempty" jsonschema:"When true, return only the past meetings you were invited to or attended (as host, invitee or attendee) under your LFX login, as LFX Self Serve's My Meetings lists them. Needs a personal login. An empty page means none of them matches the other filters or this page, not that none exist; follow page_token when present"`
	PageSize   int    `json:"page_size,omitempty" jsonschema:"Number of results per page (default 10, max 100)"`
	PageToken  string `json:"page_token,omitempty" jsonschema:"Opaque pagination token from a previous search response"`
}

// handleSearchMeetingsGroupMode adapts group-mode args to the meetings handler.
func handleSearchMeetingsGroupMode(ctx context.Context, req *mcp.CallToolRequest, args SearchMeetingsGroupArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	return handleSearchMeetings(ctx, req, SearchMeetingsArgs{
		Name:         args.Name,
		ProjectUID:   args.ProjectUID,
		CommitteeUID: args.GroupUID,
		DateField:    args.DateField,
		DateFrom:     args.DateFrom,
		DateTo:       args.DateTo,
		Sort:         args.Sort,
		OnlyMine:     args.OnlyMine,
		PageSize:     args.PageSize,
		PageToken:    args.PageToken,
	})
}

// handleSearchMeetingRegistrantsGroupMode adapts group-mode args to the meeting registrants handler.
func handleSearchMeetingRegistrantsGroupMode(ctx context.Context, req *mcp.CallToolRequest, args SearchMeetingRegistrantsGroupArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	return handleSearchMeetingRegistrants(ctx, req, SearchMeetingRegistrantsArgs{
		MeetingID:    args.MeetingID,
		CommitteeUID: args.GroupUID,
		Name:         args.Name,
		Sort:         args.Sort,
		PageSize:     args.PageSize,
		PageToken:    args.PageToken,
	})
}

// handleSearchPastMeetingParticipantsGroupMode adapts group-mode args to the past meeting participants handler.
func handleSearchPastMeetingParticipantsGroupMode(ctx context.Context, req *mcp.CallToolRequest, args SearchPastMeetingParticipantsGroupArgs) (*mcp.CallToolResult, any, error) {
	return handleSearchPastMeetingParticipants(ctx, req, SearchPastMeetingParticipantsArgs{
		PastMeetingID: args.PastMeetingID,
		CommitteeUID:  args.GroupUID,
		ProjectUID:    args.ProjectUID,
		Name:          args.Name,
		DateFrom:      args.DateFrom,
		DateTo:        args.DateTo,
		MaxMeetings:   args.MaxMeetings,
		AttendedOnly:  args.AttendedOnly,
		OrgName:       args.OrgName,
		CountOnly:     args.CountOnly,
		Dedupe:        args.Dedupe,
		Sort:          args.Sort,
		PageSize:      args.PageSize,
		PageToken:     args.PageToken,
	})
}

// handleSearchPastMeetingsGroupMode adapts group-mode args to the past meetings handler.
func handleSearchPastMeetingsGroupMode(ctx context.Context, req *mcp.CallToolRequest, args SearchPastMeetingsGroupArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	return handleSearchPastMeetings(ctx, req, SearchPastMeetingsArgs{
		Name:         args.Name,
		ProjectUID:   args.ProjectUID,
		CommitteeUID: args.GroupUID,
		MeetingID:    args.MeetingID,
		DateField:    args.DateField,
		DateFrom:     args.DateFrom,
		DateTo:       args.DateTo,
		Sort:         args.Sort,
		OnlyMine:     args.OnlyMine,
		PageSize:     args.PageSize,
		PageToken:    args.PageToken,
	})
}

// handleSearchPastMeetings implements the search_past_meetings tool logic.
func handleSearchPastMeetings(ctx context.Context, req *mcp.CallToolRequest, args SearchPastMeetingsArgs) (*mcp.CallToolResult, resourceSearchResult, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return nil, resourceSearchResult{}, toolError("Error: meeting tools not configured")
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to extract MCP token: %v", err))
	}

	clients := meetingConfig.Clients

	pageSize := args.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}

	sort := args.Sort
	if sort == "" {
		sort = "name_asc"
	}

	resourceType := pastMeetingResourceType
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		PageSize: pageSize,
		Sort:     sort,
	}

	if args.Name != "" {
		payload.Name = &args.Name
	}

	// project_uid uses parent_ref; committee_uid and meeting_id use tags_all: both must match.
	if args.ProjectUID != "" {
		parentRef := "project:" + args.ProjectUID
		payload.Parent = &parentRef
	}

	var tags []string
	if args.CommitteeUID != "" {
		tags = append(tags, fmt.Sprintf("committee_uid:%s", args.CommitteeUID))
	}
	if args.MeetingID != "" {
		tags = append(tags, fmt.Sprintf("meeting_id:%s", args.MeetingID))
	}
	if len(tags) > 0 {
		payload.TagsAll = tags
	}

	if args.DateFrom != "" || args.DateTo != "" {
		dateField := args.DateField
		if dateField == "" {
			dateField = "start_time"
		}
		payload.DateField = &dateField
		if args.DateFrom != "" {
			payload.DateFrom = &args.DateFrom
		}
		if args.DateTo != "" {
			payload.DateTo = &args.DateTo
		}
	}

	if args.PageToken != "" {
		payload.PageToken = &args.PageToken
	}

	if args.OnlyMine {
		if err := applyOnlyMine(payload, tokenInfo); err != nil {
			return nil, resourceSearchResult{}, err
		}
	}

	logger.InfoContext(ctx, "searching past meetings",
		"name", args.Name,
		"project_uid", args.ProjectUID,
		"committee_uid", args.CommitteeUID,
		"meeting_id", args.MeetingID,
		"only_mine", args.OnlyMine,
		"page_size", pageSize,
	)

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		logger.ErrorContext(ctx, "QueryResources failed", "error", err)
		return nil, resourceSearchResult{}, toolError(friendlyAPIError("failed to search past meetings", err))
	}

	for _, res := range result.Resources {
		if res != nil {
			res.Data = trimMeetingResultFields(res.Data)
		}
	}
	if !HasFullView(ctx) {
		trimResourcesData(result.Resources, trimPastMeetingPeopleFields)
	}

	out := newResourceSearchResult("past meetings", result, pageSize, args.PageToken != "")

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal search result", "error", err)
		return nil, resourceSearchResult{}, toolError(fmt.Sprintf("Error: failed to format result: %v", err))
	}

	logger.InfoContext(ctx, "search_past_meetings succeeded", "count", len(result.Resources))

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(prettyJSON)},
		},
	}, out, nil
}

// pastMeetingGetResult is the output type for the get_past_meeting tool. It nests
// the base past meeting alongside its recording and transcript, mirroring the
// shape of get_project's { base, settings }. The recording and transcript are
// omitted when absent or inaccessible; the text result then carries a note or
// a warning saying so.
type pastMeetingGetResult struct {
	Meeting    *meetingservice.ITXPastZoomMeeting `json:"meeting"`
	Recording  *querysvc.Resource                 `json:"recording,omitempty"`
	Transcript *querysvc.Resource                 `json:"transcript,omitempty"`
	// Materials lists the past meeting's AI summary and attachments, each
	// with what read_meeting_material takes; absent when none is visible.
	Materials []meetingMaterial `json:"materials,omitempty"`
}

// fetchPastMeetingChildResource fetches a single child resource (recording or
// transcript) of a past meeting from the query service, scoped by the parent
// reference "past_meeting:<meeting_and_occurrence_id>".
//
// NOTE: This is a non-idiomatic stand-in for a real "get by ID" call. Unlike the
// base past-meeting object — fetched via the meeting-service GetItxPastMeeting Goa
// endpoint — v1_past_meeting_recording and v1_past_meeting_transcript have no
// dedicated meeting-service get endpoint today, so we filter the query-service
// index by parent ref instead. A direct meeting-service Itx get endpoint for these
// two resource types would be preferable and should be a follow-up.
//
// Returns the resource when present, or (nil, nil) when absent.
func fetchPastMeetingChildResource(ctx context.Context, clients *lfxv2.Clients, resourceType, parentRef string) (*querysvc.Resource, error) {
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		Parent:   &parentRef,
		PageSize: 1,
		Sort:     "name_asc",
	}

	result, err := clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		return nil, err
	}
	if len(result.Resources) == 0 {
		return nil, nil
	}

	return result.Resources[0], nil
}

// pastMeetingChildNotVisibleNote is the get_past_meeting note for a recording
// or transcript the query service did not return. It says only that none is
// visible to the caller, never that one exists.
func pastMeetingChildNotVisibleNote(what string) string {
	return "NOTE: " + notVisibleText(what+" of this past meeting") + "."
}

// handleGetPastMeeting implements the get_past_meeting tool logic. It fetches the
// base past meeting via the meeting-service GetItxPastMeeting Goa endpoint, then
// nests the recording and transcript sub-objects (fetched from the query service,
// parent-ref scoped). Missing or inaccessible recording/transcript data yields a
// partial result plus a note or warning rather than a hard failure, matching
// get_project.
func handleGetPastMeeting(ctx context.Context, req *mcp.CallToolRequest, args GetPastMeetingArgs) (*mcp.CallToolResult, pastMeetingGetResult, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return nil, pastMeetingGetResult{}, toolError("Error: meeting tools not configured")
	}

	if args.UID == "" {
		return nil, pastMeetingGetResult{}, toolError("Error: uid is required")
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return nil, pastMeetingGetResult{}, toolError(fmt.Sprintf("Error: failed to extract MCP token: %v", err))
	}

	clients := meetingConfig.Clients

	logger.InfoContext(ctx, "fetching past meeting", "uid", args.UID)

	// Base object (hard failure). Fetched via the meeting-service Goa client rather
	// than the query service. BearerToken is left nil: the shared auth interceptor
	// injects the exchanged LFX token on every outbound request.
	version := "1"
	meeting, err := clients.Meeting.GetItxPastMeeting(ctx, &meetingservice.GetItxPastMeetingPayload{
		Version:       &version,
		PastMeetingID: args.UID,
	})
	if err != nil {
		logger.ErrorContext(ctx, "GetItxPastMeeting failed", "error", err, "uid", args.UID)
		return nil, pastMeetingGetResult{}, toolError(friendlyAPIError("failed to get past meeting", err))
	}

	out := pastMeetingGetResult{Meeting: meeting}
	var warnings []string

	// Known gap: the materials of a meeting set to "Invited guests only" are
	// shown only with full access, as LFX Self Serve shows them (see
	// pastMeetingMaterialsWithheld). A past meeting whose materials are
	// withheld reads as one with none visible: the same notes, no materials.
	// Self Serve applies it in hasMeetingFullAccess and
	// checkPastMeetingAccess; remove it with the gap in
	// meeting_material_access.go.
	withheld, err := pastMeetingMaterialsWithheld(ctx, clients, tokenInfo, map[string]pastMeetingAccessDoc{args.UID: pastMeetingDocFromRecord(meeting)})
	if err != nil {
		logger.ErrorContext(ctx, "checking access to the past meeting's materials failed", "error", err, "uid", args.UID)
		return nil, pastMeetingGetResult{}, toolError(peopleVisibilityUnavailableMessage)
	}
	if withheld[args.UID] {
		warnings = append(warnings, pastMeetingChildNotVisibleNote("recording"), pastMeetingChildNotVisibleNote("transcript"))
		return pastMeetingGetResponse(ctx, logger, args.UID, out, warnings)
	}

	// The recording/transcript objects live in the query-service index, scoped to
	// the past_meeting parent ref. The input uid is the meeting_and_occurrence_id.
	parentRef := "past_meeting:" + args.UID

	// Recording (soft failure): warn when the fetch fails; note when the query
	// returns none, since the query service leaves out records the caller
	// cannot view and an absent recording may exist but not be shared.
	recording, err := fetchPastMeetingChildResource(ctx, clients, pastMeetingRecordingResourceType, parentRef)
	switch {
	case err != nil:
		warnings = append(warnings, "WARNING: past meeting recording unavailable - "+apiErrorDetail(err))
		logger.ErrorContext(ctx, "getting past meeting recording failed, returning without it", "error", err, "uid", args.UID)
	case recording == nil:
		warnings = append(warnings, pastMeetingChildNotVisibleNote("recording"))
	default:
		out.Recording = recording
	}

	// Transcript (soft failure): same handling as recording.
	transcript, err := fetchPastMeetingChildResource(ctx, clients, pastMeetingTranscriptResourceType, parentRef)
	switch {
	case err != nil:
		warnings = append(warnings, "WARNING: past meeting transcript unavailable - "+apiErrorDetail(err))
		logger.ErrorContext(ctx, "getting past meeting transcript failed, returning without it", "error", err, "uid", args.UID)
	case transcript == nil:
		warnings = append(warnings, pastMeetingChildNotVisibleNote("transcript"))
	default:
		out.Transcript = transcript
	}

	// The summary and the attachments, after the recording and transcript.
	var meetingID, occurrenceID string
	if meeting.MeetingID != nil {
		meetingID = *meeting.MeetingID
	}
	if meeting.OccurrenceID != nil {
		occurrenceID = *meeting.OccurrenceID
	}
	materials, materialWarnings := fetchPastMeetingMaterials(ctx, tokenInfo, args.UID, meetingID, occurrenceID)
	out.Materials = materials
	warnings = append(warnings, materialWarnings...)

	// No screen renders the host or editors of a recording or transcript.
	if !HasFullView(ctx) {
		if out.Recording != nil {
			trimPastMeetingArtifactPeopleFields(out.Recording.Data)
		}
		if out.Transcript != nil {
			trimPastMeetingArtifactPeopleFields(out.Transcript.Data)
		}
	}

	return pastMeetingGetResponse(ctx, logger, args.UID, out, warnings)
}

// pastMeetingGetResponse renders the get_past_meeting result: each warning
// as its own text block, then the indented JSON of out.
func pastMeetingGetResponse(ctx context.Context, logger *slog.Logger, uid string, out pastMeetingGetResult, warnings []string) (*mcp.CallToolResult, pastMeetingGetResult, error) {
	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "failed to marshal past meeting result", "error", err)
		return nil, pastMeetingGetResult{}, toolError(fmt.Sprintf("Error: failed to format result: %v", err))
	}

	logger.InfoContext(ctx, "get past meeting succeeded", "uid", uid)

	content := []mcp.Content{}
	for _, w := range warnings {
		content = append(content, &mcp.TextContent{Text: w})
	}
	content = append(content, &mcp.TextContent{Text: string(prettyJSON)})

	return &mcp.CallToolResult{Content: content}, out, nil
}
