// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	querysvc "github.com/linuxfoundation/lfx-v2-query-service/gen/query_svc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The kinds of material read_meeting_material reads, and the kinds a
// materials list names. A recording or a link is listed and never read.
const (
	materialKindTranscript = "transcript"
	materialKindSummary    = "summary"
	materialKindAttachment = "attachment"
)

// The states a listed material is in. Whether Zoom still serves a transcript
// is known only when it is read, so no list says "expired".
const (
	materialStateAvailable = "available"
	materialStateDeleted   = "deleted"
)

// The scopes of a listed attachment: the past meeting's own, one occurrence
// of the meeting, or the whole series.
const (
	attachmentScopePastMeeting = "past_meeting"
	attachmentScopeOccurrence  = "occurrence"
	attachmentScopeSeries      = "series"
)

// materialListPageSize is how many records of one kind a materials list reads.
// A list that has more says so and points to search_meeting_attachments.
const materialListPageSize = 50

// meetingMaterial is one item of a materials list. Record carries an
// attachment's index record with file_url dropped and, without full view,
// its people fields removed; a summary carries no record (its text is read
// with read_meeting_material).
type meetingMaterial struct {
	Kind             string         `json:"kind"`
	MaterialUID      string         `json:"material_uid"`
	Name             string         `json:"name,omitempty"`
	State            string         `json:"state"`
	Readable         bool           `json:"readable"`
	Scope            string         `json:"scope,omitempty"`
	AwaitingApproval bool           `json:"awaiting_approval,omitempty"`
	Record           map[string]any `json:"record,omitempty"`
}

// materialListTruncatedNote is the warning a materials list adds when a
// source holds more records than it reads.
func materialListTruncatedNote(what string) string {
	return fmt.Sprintf("NOTE: this past meeting has more %s than are listed here; use search_meeting_attachments to page through them.", what)
}

// stringField returns data[key] as a string, or "".
func stringField(data map[string]any, key string) string {
	if v, ok := data[key].(string); ok {
		return v
	}
	return ""
}

// boolField returns data[key] as a bool, or false.
func boolField(data map[string]any, key string) bool {
	v, _ := data[key].(bool)
	return v
}

// materialState is "deleted" for a record with a deletion time, else
// "available".
func materialState(data map[string]any) string {
	if stringField(data, "deleted_at") != "" {
		return materialStateDeleted
	}
	return materialStateAvailable
}

// queryMaterialRecords reads up to materialListPageSize records of one type
// under one parent ref, as the caller. It reports whether more remain.
func queryMaterialRecords(ctx context.Context, resourceType, parentRef string) ([]*querysvc.Resource, bool, error) {
	payload := &querysvc.QueryResourcesPayload{
		Version:  "1",
		Type:     &resourceType,
		Parent:   &parentRef,
		PageSize: materialListPageSize,
		Sort:     "name_asc",
	}
	result, err := meetingConfig.Clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		return nil, false, err
	}
	more := result.PageToken != nil && *result.PageToken != ""
	return result.Resources, more, nil
}

// summaryMaterials turns summary records into list items.
func summaryMaterials(records []*querysvc.Resource) []meetingMaterial {
	var out []meetingMaterial
	for _, r := range records {
		data, _ := r.Data.(map[string]any)
		// Summary documents carry `id`, not `uid`.
		uid := stringField(data, "id")
		if uid == "" && r.ID != nil {
			uid = *r.ID
		}
		state := materialState(data)
		out = append(out, meetingMaterial{
			Kind:             materialKindSummary,
			MaterialUID:      uid,
			Name:             stringField(data, "summary_title"),
			State:            state,
			Readable:         state == materialStateAvailable && (strings.TrimSpace(stringField(data, "edited_content")) != "" || strings.TrimSpace(stringField(data, "content")) != ""),
			AwaitingApproval: boolField(data, "requires_approval") && !boolField(data, "approved"),
		})
	}
	return out
}

// attachmentMaterials turns attachment records into list items, keeping the
// record as search_meeting_attachments returns it. keep, when non-nil, selects
// the records to list and names each one's scope.
func attachmentMaterials(ctx context.Context, records []*querysvc.Resource, keep func(map[string]any) (string, bool)) []meetingMaterial {
	trimResourcesData(records, dropAttachmentFields)
	if !HasFullView(ctx) {
		trimResourcesData(records, trimAttachmentPeopleFields)
	}
	var out []meetingMaterial
	for _, r := range records {
		data, _ := r.Data.(map[string]any)
		scope, ok := keep(data)
		if !ok {
			continue
		}
		uid := stringField(data, "uid")
		if uid == "" && r.ID != nil {
			uid = *r.ID
		}
		state := materialState(data)
		status := stringField(data, "file_upload_status")
		readable := state == materialStateAvailable &&
			stringField(data, "type") == attachmentTypeFile &&
			(status == "" || status == "completed")
		out = append(out, meetingMaterial{
			Kind:        materialKindAttachment,
			MaterialUID: uid,
			Name:        stringField(data, "name"),
			State:       state,
			Readable:    readable,
			Scope:       scope,
			Record:      data,
		})
	}
	return out
}

// fetchPastMeetingMaterials lists a past meeting's summary and attachments:
// its own attachments, then the series' that apply to it (series-wide, or of
// its occurrence). The recording and transcript are not repeated here: the
// past meeting result already carries them. Each source is read as the caller
// and fails softly: its failure is a warning and the rest are still listed.
// The reads run one after another, after the recording and transcript.
func fetchPastMeetingMaterials(ctx context.Context, tokenInfo *auth.TokenInfo, uid, meetingID, occurrenceID string) ([]meetingMaterial, []string) {
	logger := loggerFromContext(ctx)
	parentRef := "past_meeting:" + uid
	materials := []meetingMaterial{}
	var warnings []string

	summaries, _, err := queryMaterialRecords(ctx, pastMeetingSummaryResourceType, parentRef)
	if err != nil {
		warnings = append(warnings, "WARNING: past meeting summary unavailable - "+apiErrorDetail(err))
		logger.ErrorContext(ctx, "listing past meeting summaries failed", "error", err, "uid", uid)
	} else {
		materials = append(materials, summaryMaterials(summaries)...)
	}

	own, more, err := queryMaterialRecords(ctx, pastMeetingAttachmentResourceType, parentRef)
	if err != nil {
		warnings = append(warnings, "WARNING: past meeting attachments unavailable - "+apiErrorDetail(err))
		logger.ErrorContext(ctx, "listing past meeting attachments failed", "error", err, "uid", uid)
	} else {
		materials = append(materials, attachmentMaterials(ctx, own, func(map[string]any) (string, bool) {
			return attachmentScopePastMeeting, true
		})...)
		if more {
			warnings = append(warnings, materialListTruncatedNote("attachments"))
		}
	}

	if meetingID == "" {
		return materials, warnings
	}
	// Known gap: the series' attachments are the meeting's, so they follow
	// the meeting's own "Invited guests only" setting too, as
	// read_meeting_material and search_meeting_attachments decide them (see
	// meetingMaterialsWithheld). Withheld, they are not listed, as none
	// visible; a failed check lists none, with a warning.
	// Self Serve applies it in hasMeetingFullAccess and
	// checkPastMeetingAccess; remove it with the gap in
	// meeting_material_access.go.
	withheld, err := meetingMaterialsWithheld(ctx, meetingConfig.Clients, tokenInfo, []string{meetingID})
	if err != nil {
		warnings = append(warnings, "WARNING: meeting series attachments unavailable - "+strings.TrimPrefix(peopleVisibilityUnavailableMessage, "Error: "))
		logger.ErrorContext(ctx, "checking access to the meeting series attachments failed", "error", err, "uid", uid)
		return materials, warnings
	}
	if withheld[meetingID] {
		return materials, warnings
	}
	series, more, err := queryMaterialRecords(ctx, meetingAttachmentResourceType, "meeting:"+meetingID)
	if err != nil {
		warnings = append(warnings, "WARNING: meeting series attachments unavailable - "+apiErrorDetail(err))
		logger.ErrorContext(ctx, "listing meeting series attachments failed", "error", err, "uid", uid)
		return materials, warnings
	}
	materials = append(materials, attachmentMaterials(ctx, series, func(data map[string]any) (string, bool) {
		switch stringField(data, "occurrence_id") {
		case "":
			return attachmentScopeSeries, true
		case occurrenceID:
			return attachmentScopeOccurrence, true
		default:
			return "", false
		}
	})...)
	if more {
		// The series is read whole and filtered here, so attachments of this
		// occurrence may be among those not read.
		warnings = append(warnings, "NOTE: the meeting series has more attachments than were read, so some series-wide or occurrence attachments may be missing here; use search_meeting_attachments to page through them.")
	}
	return materials, warnings
}

// ReadMeetingMaterialArgs defines the input parameters for the
// read_meeting_material tool.
type ReadMeetingMaterialArgs struct {
	Kind        string `json:"kind" jsonschema:"(required) transcript, summary or attachment"`
	MaterialUID string `json:"material_uid" jsonschema:"(required) for a transcript, the past meeting's uid; for a summary or an attachment, the material_uid that get_past_meeting or search_meeting_attachments lists"`
	Offset      int    `json:"offset,omitempty" jsonschema:"Where to start: pass the next_offset of the previous page (default 0)"`
	Limit       int    `json:"limit,omitempty" jsonschema:"A smaller page than the default (the meeting service sets the default and the maximum)"`
}

// The tool errors of read_meeting_material. Each names the accepted form.
const (
	materialKindRefusal    = "Error: kind must be transcript, summary or attachment. Recordings and links are listed by get_past_meeting and cannot be read as text."
	materialUIDRefusal     = "Error: material_uid is required."
	materialUIDFormRefusal = "Error: material_uid must be a uid as get_past_meeting lists it."
	materialOffsetRefusal  = "Error: offset and limit must not be negative."
)

// materialUIDPattern is the form of every material uid: a UUID, or a past
// meeting's meeting_and_occurrence_id (digits and a hyphen). It goes into a
// URL path segment, and admits no character a path or a query gives meaning
// to.
var materialUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// validMaterialUID reports whether uid has a material uid's form.
func validMaterialUID(uid string) bool {
	return materialUIDPattern.MatchString(uid)
}

// materialNotVisibleText is what read_meeting_material says when the summary
// or attachment named is not visible to the caller.
func materialNotVisibleText(kind, uid string) string {
	return fmt.Sprintf("No %s with material_uid %s is visible to you: it may not exist, or it may not be shared with you. Check the material_uid that get_past_meeting lists.", kind, uid)
}

// RegisterReadMeetingMaterial registers the read_meeting_material tool. The
// tool has one name in both terminology modes: nothing in it names a
// committee.
func RegisterReadMeetingMaterial(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "read_meeting_material",
		Description: "Read one page of a past meeting's transcript (kind transcript, material_uid the past meeting's UID), AI summary or file attachment (PDF, Word, PowerPoint, text), by the kind and material_uid get_past_meeting or search_meeting_attachments list. Returns what LFX Self Serve shows you. For the next page pass next_offset as offset.",
		Annotations: &mcp.ToolAnnotations{
			Title:        "Read Meeting Material",
			ReadOnlyHint: true,
		},
	}, handleReadMeetingMaterial)
}

// handleReadMeetingMaterial implements the read_meeting_material tool. The
// transcript and attachment text are read and paged by the meeting service,
// which checks access; the summary is read whole from the query service,
// which admits it on its own access setting. For a caller without full view
// the tool adds one rule, LFX Self Serve's, before any text is read: the
// materials of a meeting set to "Invited guests only" are read only with full
// access (meeting_material_access.go). It adds no paging of its own.
func handleReadMeetingMaterial(ctx context.Context, req *mcp.CallToolRequest, args ReadMeetingMaterialArgs) (*mcp.CallToolResult, any, error) {
	logger := newToolLogger(ctx, req)

	if meetingConfig == nil {
		logger.ErrorContext(ctx, "meeting tools not configured")
		return nil, nil, toolError("Error: meeting tools not configured")
	}

	switch args.Kind {
	case materialKindTranscript, materialKindSummary, materialKindAttachment:
	default:
		return nil, nil, toolError(materialKindRefusal)
	}
	uid := strings.TrimSpace(args.MaterialUID)
	if uid == "" {
		return nil, nil, toolError(materialUIDRefusal)
	}
	if !validMaterialUID(uid) {
		return nil, nil, toolError(materialUIDFormRefusal)
	}
	if args.Offset < 0 || args.Limit < 0 {
		return nil, nil, toolError(materialOffsetRefusal)
	}

	var tokenInfo *auth.TokenInfo
	if req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	ctx, err := meetingConfig.Clients.TokenFromRequest(ctx, tokenInfo)
	if err != nil {
		logger.ErrorContext(ctx, "failed to resolve LFX authentication", "error", err)
		return nil, nil, toolError(fmt.Sprintf("Error: failed to extract MCP token: %v", err))
	}

	logger.InfoContext(ctx, "reading meeting material", "kind", args.Kind, "material_uid", uid, "offset", args.Offset, "limit", args.Limit)

	var text string
	switch args.Kind {
	case materialKindSummary:
		text, err = readSummaryMaterial(ctx, tokenInfo, uid)
	case materialKindTranscript:
		text, err = readTranscriptMaterial(ctx, tokenInfo, uid, args.Offset, args.Limit)
	case materialKindAttachment:
		text, err = readAttachmentMaterial(ctx, tokenInfo, uid, args.Offset, args.Limit)
	}
	if err != nil {
		logger.ErrorContext(ctx, "reading meeting material failed", "error", err, "kind", args.Kind, "material_uid", uid)
		return nil, nil, toolError(materialErrorText(args.Kind, uid, err))
	}

	logger.InfoContext(ctx, "read meeting material succeeded", "kind", args.Kind, "material_uid", uid)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}

// errMaterialNotVisible is returned when the query service shows the caller
// no summary or attachment with the uid named.
var errMaterialNotVisible = errors.New("material not visible")

// errSummaryEmpty is returned for a summary whose text is empty (a deleted
// summary keeps its record with no content).
var errSummaryEmpty = errors.New("summary has no text")

// errMaterialAccessUnconfirmed is returned when the check of the materials
// rule for a meeting set to "Invited guests only" fails; the read fails
// closed.
var errMaterialAccessUnconfirmed = errors.New("access to the meeting's materials could not be confirmed")

// errTranscriptWithheld is returned for the transcript of a past meeting
// whose materials the caller is not shown. It renders as the transcript
// route's 404 does, so a withheld transcript reads as one not visible.
var errTranscriptWithheld = &materialReadError{Status: http.StatusNotFound}

// materialErrorText renders a read failure for the caller.
func materialErrorText(kind, uid string, err error) string {
	var readErr *materialReadError
	switch {
	case errors.Is(err, errMaterialAccessUnconfirmed):
		return peopleVisibilityUnavailableMessage
	case errors.Is(err, errMaterialNotVisible):
		return "Error: " + materialNotVisibleText(kind, uid)
	case errors.Is(err, errSummaryEmpty):
		return "Error: this summary has no text: it was deleted or is empty."
	case errors.As(err, &readErr) && kind == materialKindTranscript && readErr.Status == http.StatusNotFound:
		// The transcript's uid reaches the meeting service with no index
		// lookup first, so its 404 gets the shared text: it cannot tell a
		// past meeting that does not exist from one the caller may not see.
		return "Error: " + accessDeniedMessage
	case errors.As(err, &readErr):
		return "Error: " + readErr.Text()
	default:
		return friendlyAPIError("failed to read the "+kind, err)
	}
}

// readSummaryMaterial returns a summary's title and text, the edited text
// when there is one, else the generated text.
func readSummaryMaterial(ctx context.Context, tokenInfo *auth.TokenInfo, uid string) (string, error) {
	payload := resourceLookup{tagPrefix: pastMeetingSummaryIDTagPrefix}.payload(pastMeetingSummaryResourceType, uid)
	result, err := meetingConfig.Clients.QuerySvc.QueryResources(ctx, payload)
	if err != nil {
		return "", err
	}
	if len(result.Resources) == 0 {
		return "", errMaterialNotVisible
	}
	data, _ := result.Resources[0].Data.(map[string]any)
	// Known gap: the summary of a meeting set to "Invited guests only" is
	// shown only with full access (see pastMeetingMaterialsWithheld); one
	// withheld reads as one not visible.
	// Self Serve applies it in hasMeetingFullAccess and
	// checkPastMeetingAccess; remove it with the gap in
	// meeting_material_access.go.
	if err := pastMeetingMaterialWithheld(ctx, tokenInfo, stringField(data, "meeting_and_occurrence_id"), errMaterialNotVisible); err != nil {
		return "", err
	}
	if materialState(data) == materialStateDeleted {
		return "", errSummaryEmpty
	}
	content := strings.TrimSpace(stringField(data, "edited_content"))
	if content == "" {
		content = strings.TrimSpace(stringField(data, "content"))
	}
	if content == "" {
		return "", errSummaryEmpty
	}
	var b strings.Builder
	if title := stringField(data, "summary_title"); title != "" {
		b.WriteString("AI summary: " + title + "\n\n")
	}
	b.WriteString(content)
	return b.String(), nil
}

// readTranscriptMaterial reads one page of a past meeting's transcript from
// the meeting service and renders it as a header line and one line per turn.
func readTranscriptMaterial(ctx context.Context, tokenInfo *auth.TokenInfo, pastMeetingID string, offset, limit int) (string, error) {
	// Known gap: the transcript of a meeting set to "Invited guests only" is
	// shown only with full access (see pastMeetingMaterialsWithheld); one
	// withheld reads as the transcript route's 404.
	// Self Serve applies it in hasMeetingFullAccess and
	// checkPastMeetingAccess; remove it with the gap in
	// meeting_material_access.go.
	if err := pastMeetingMaterialWithheld(ctx, tokenInfo, pastMeetingID, errTranscriptWithheld); err != nil {
		return "", err
	}
	page, err := materialText.PastMeetingTranscript(ctx, pastMeetingID, offset, limit)
	if err != nil {
		return "", err
	}
	return renderTranscriptPage(page), nil
}

// readAttachmentMaterial finds the attachment in the index, as the caller, to
// learn which meeting or past meeting it belongs to, then reads one page of
// its text from the matching meeting-service route.
func readAttachmentMaterial(ctx context.Context, tokenInfo *auth.TokenInfo, attachmentID string, offset, limit int) (string, error) {
	past, parentID, err := lookupAttachmentParent(ctx, attachmentID)
	if err != nil {
		return "", err
	}
	// Known gap: the attachments of a meeting set to "Invited guests only"
	// are shown only with full access (see pastMeetingMaterialsWithheld and
	// meetingMaterialsWithheld); one withheld reads as one not visible.
	// Self Serve applies it in hasMeetingFullAccess and
	// checkPastMeetingAccess; remove it with the gap in
	// meeting_material_access.go.
	if past {
		err = pastMeetingMaterialWithheld(ctx, tokenInfo, parentID, errMaterialNotVisible)
	} else {
		var withheld map[string]bool
		withheld, err = meetingMaterialsWithheld(ctx, meetingConfig.Clients, tokenInfo, []string{parentID})
		switch {
		case err != nil:
			err = errMaterialAccessUnconfirmed
		case withheld[parentID]:
			err = errMaterialNotVisible
		}
	}
	if err != nil {
		return "", err
	}
	page, err := materialText.AttachmentText(ctx, past, parentID, attachmentID, offset, limit)
	if err != nil {
		return "", err
	}
	return renderAttachmentTextPage(page), nil
}

// pastMeetingMaterialWithheld returns notShown when the past meeting's
// materials are withheld from the caller (withheldPastMeetings),
// errMaterialAccessUnconfirmed when that cannot be checked, and nil otherwise.
// Without full view an empty id cannot be decided and returns notShown.
func pastMeetingMaterialWithheld(ctx context.Context, tokenInfo *auth.TokenInfo, pastMeetingID string, notShown error) error {
	if HasFullView(ctx) {
		return nil
	}
	if pastMeetingID == "" {
		return notShown
	}
	withheld, err := withheldPastMeetings(ctx, meetingConfig.Clients, tokenInfo, []string{pastMeetingID})
	if err != nil {
		return errMaterialAccessUnconfirmed
	}
	if withheld[pastMeetingID] {
		return notShown
	}
	return nil
}

// lookupAttachmentParent finds an attachment by its uid tag, the past
// meeting's attachments first, then the meeting's, and returns whether it is
// a past meeting's and the id of its parent.
func lookupAttachmentParent(ctx context.Context, attachmentID string) (bool, string, error) {
	for _, lookup := range []struct {
		past         bool
		resourceType string
		tagPrefix    string
		parentField  string
	}{
		{true, pastMeetingAttachmentResourceType, "past_meeting_attachment_uid:", "meeting_and_occurrence_id"},
		{false, meetingAttachmentResourceType, "meeting_attachment_uid:", "meeting_id"},
	} {
		payload := resourceLookup{tagPrefix: lookup.tagPrefix}.payload(lookup.resourceType, attachmentID)
		result, err := meetingConfig.Clients.QuerySvc.QueryResources(ctx, payload)
		if err != nil {
			return false, "", err
		}
		if len(result.Resources) == 0 {
			continue
		}
		data, _ := result.Resources[0].Data.(map[string]any)
		parentID := stringField(data, lookup.parentField)
		if parentID == "" {
			return false, "", fmt.Errorf("attachment record has no %s", lookup.parentField)
		}
		return lookup.past, parentID, nil
	}
	return false, "", errMaterialNotVisible
}
