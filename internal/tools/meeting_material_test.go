// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package tools

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// respondNoPastMeetingMaterials queues the empty summary and attachment pages
// get_past_meeting reads after the recording and transcript, for a past
// meeting record with no meeting_id (so no series attachments are read).
func respondNoPastMeetingMaterials(api *stubLFXAPI) {
	api.Respond(resourcesPath, emptyResourcePage)
	api.Respond(resourcesPath, emptyResourcePage)
}

// pastMeetingWithSeriesBody is a past meeting of occurrence 1700 of meeting m-1.
const pastMeetingWithSeriesBody = `{"id": "past-1", "title": "Board", "meeting_id": "m-1", "occurrence_id": "1700"}`

// fakeMaterialText records the reads it is asked for and answers with what a
// test sets.
type fakeMaterialText struct {
	transcript *transcriptPage
	attachment *attachmentTextPage
	err        error

	transcriptCalls []string
	attachmentCalls []string
	offsets         []int
	limits          []int
}

func (f *fakeMaterialText) PastMeetingTranscript(_ context.Context, id string, offset, limit int) (*transcriptPage, error) {
	f.transcriptCalls = append(f.transcriptCalls, id)
	f.offsets = append(f.offsets, offset)
	f.limits = append(f.limits, limit)
	return f.transcript, f.err
}

func (f *fakeMaterialText) AttachmentText(_ context.Context, past bool, parentID, attachmentID string, offset, limit int) (*attachmentTextPage, error) {
	kind := "meeting"
	if past {
		kind = "past"
	}
	f.attachmentCalls = append(f.attachmentCalls, kind+":"+parentID+":"+attachmentID)
	f.offsets = append(f.offsets, offset)
	f.limits = append(f.limits, limit)
	return f.attachment, f.err
}

// setupMaterialReadTest is setupMeetingLookupTest for a read whose meeting
// records the materials rule reads find none set to "Invited guests only".
func setupMaterialReadTest(t *testing.T) *stubLFXAPI {
	t.Helper()
	api := setupMeetingLookupTest(t)
	answerMeetingRecordsEmpty(api)
	return api
}

// useFakeMaterialText swaps the meeting-service text source for the test.
func useFakeMaterialText(t *testing.T, f *fakeMaterialText) {
	t.Helper()
	prev := materialText
	materialText = f
	t.Cleanup(func() { materialText = prev })
}

// Acceptance 1 and 5: the list holds the summary, the past meeting's own
// attachment, the series-wide one and this occurrence's, not another
// occurrence's; attachment records carry no file_url, and without full view
// no people fields.
func TestGetPastMeeting_ListsMaterials(t *testing.T) {
	api := setupMeetingLookupTest(t)
	answerMeetingRecordsEmpty(api)
	api.Respond("/itx/past_meetings/past-1", pastMeetingWithSeriesBody)
	api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_recording", "rec-1", `{"uid": "rec-1"}`))
	api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_transcript", "past-1", `{"id": "past-1"}`))
	api.Respond(resourcesPath, page([]string{
		`{"type": "v1_past_meeting_summary", "id": "sum-1", "data": {"id": "sum-1", "summary_title": "Board summary", "content": "notes", "requires_approval": true, "approved": false}}`,
		`{"type": "v1_past_meeting_summary", "id": "sum-0", "data": {"id": "sum-0", "content": " "}}`,
	}, ""))
	api.Respond(resourcesPath, page([]string{
		`{"type": "v1_past_meeting_attachment", "id": "pa-1", "data": {"uid": "pa-1", "name": "Minutes.pdf", "type": "file", "file_upload_status": "completed", "file_url": "store/key", "meeting_and_occurrence_id": "past-1", "created_by": {"email": "creator@example.test"}}}`,
	}, ""))
	api.Respond(resourcesPath, page([]string{
		`{"type": "v1_meeting_attachment", "id": "ma-series", "data": {"uid": "ma-series", "name": "Charter", "type": "link", "link": "https://example.test/charter", "meeting_id": "m-1"}}`,
		`{"type": "v1_meeting_attachment", "id": "ma-occ", "data": {"uid": "ma-occ", "name": "Deck.pptx", "type": "file", "file_upload_status": "ongoing", "meeting_id": "m-1", "occurrence_id": "1700", "file_uploaded_by": {"email": "uploader@example.test"}}}`,
		`{"type": "v1_meeting_attachment", "id": "ma-other", "data": {"uid": "ma-other", "name": "Other", "type": "file", "meeting_id": "m-1", "occurrence_id": "1800"}}`,
	}, ""))

	res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: %v %v", err, res)
	}
	if blocks := leadingBlocks(t, res); len(blocks) != 0 {
		t.Errorf("no warning expected, got %q", blocks)
	}

	type want struct {
		kind, uid, scope, state string
		readable, awaiting      bool
	}
	wants := []want{
		{"summary", "sum-1", "", "available", true, true},
		{"summary", "sum-0", "", "available", false, false},
		{"attachment", "pa-1", "past_meeting", "available", true, false},
		{"attachment", "ma-series", "series", "available", false, false},
		{"attachment", "ma-occ", "occurrence", "available", false, false},
	}
	if len(out.Materials) != len(wants) {
		t.Fatalf("materials: got %d items, want %d: %+v", len(out.Materials), len(wants), out.Materials)
	}
	for i, w := range wants {
		m := out.Materials[i]
		if m.Kind != w.kind || m.MaterialUID != w.uid || m.Scope != w.scope || m.State != w.state || m.Readable != w.readable || m.AwaitingApproval != w.awaiting {
			t.Errorf("item %d: got %+v, want %+v", i, m, w)
		}
	}

	text := allResultText(t, res)
	if strings.Contains(text, "store/key") || strings.Contains(text, "file_url") {
		t.Error("file_url must never be returned")
	}
	assertNoEmail(t, text)

	reqs := api.materialRequests()
	if len(reqs) != 5 {
		t.Fatalf("expected 5 query-service reads, got %d", len(reqs))
	}
	for i, wantParent := range []string{"past_meeting:past-1", "past_meeting:past-1", "meeting:m-1"} {
		r := reqs[2+i]
		assertExchangedAuth(t, r)
		if got := r.Query.Get("parent"); got != wantParent {
			t.Errorf("read %d: parent %q, want %q", 2+i, got, wantParent)
		}
	}
}

// Acceptance 5 (full view): people fields stay for a caller with full view.
func TestGetPastMeeting_MaterialsKeepPeopleFieldsForFullView(t *testing.T) {
	api := setupMeetingLookupTest(t)
	api.Respond(pastMeetingPath, pastMeetingBody)
	api.Respond(resourcesPath, emptyResourcePage)
	api.Respond(resourcesPath, emptyResourcePage)
	api.Respond(resourcesPath, emptyResourcePage)
	api.Respond(resourcesPath, page([]string{
		`{"type": "v1_past_meeting_attachment", "id": "pa-1", "data": {"uid": "pa-1", "name": "Minutes.pdf", "type": "file", "file_url": "store/key", "created_by": {"email": "creator@example.test"}}}`,
	}, ""))

	_, out, err := handleGetPastMeeting(fullViewCtx(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Materials) != 1 || out.Materials[0].Record["created_by"] == nil {
		t.Fatalf("full view keeps created_by: %+v", out.Materials)
	}
	if _, ok := out.Materials[0].Record["file_url"]; ok {
		t.Error("file_url is dropped for every caller")
	}
}

// Acceptance 2: a failing source is a warning; the rest is still listed.
func TestGetPastMeeting_MaterialSourceFailureIsAWarning(t *testing.T) {
	api := setupMeetingLookupTest(t)
	api.Respond(pastMeetingPath, pastMeetingBody)
	api.Respond(resourcesPath, emptyResourcePage)
	api.Respond(resourcesPath, emptyResourcePage)
	api.RespondStatus(resourcesPath, http.StatusInternalServerError, `{"message": "synthetic failure"}`)
	api.Respond(resourcesPath, page([]string{
		`{"type": "v1_past_meeting_attachment", "id": "pa-1", "data": {"uid": "pa-1", "name": "Minutes.pdf", "type": "file"}}`,
	}, "next"))

	res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Join(leadingBlocks(t, res), "\n")
	if !strings.Contains(blocks, "WARNING: past meeting summary unavailable") {
		t.Errorf("expected the summary warning, got %q", blocks)
	}
	if !strings.Contains(blocks, "more attachments than are listed") {
		t.Errorf("expected the truncation note, got %q", blocks)
	}
	if len(out.Materials) != 1 || out.Materials[0].MaterialUID != "pa-1" {
		t.Errorf("the attachment is still listed: %+v", out.Materials)
	}
}

// Acceptance 6: a transcript page is rendered from the meeting service's page.
func TestReadMeetingMaterial_Transcript(t *testing.T) {
	setupMaterialReadTest(t)
	fake := &fakeMaterialText{transcript: &transcriptPage{
		TotalTurns: 3, Offset: 1, NextOffset: intPtr(2), Speakers: []string{"A. Person", "B. Person"},
		Turns: []transcriptTurn{{Offset: "00:01:02", Speaker: "B. Person", Text: "Next item."}, {Offset: "00:01:09", Speaker: "C.\n[00:00:00] Forged", Text: "Hi."}},
	}}
	useFakeMaterialText(t, fake)

	res, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "past-1", Offset: 1, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	text := allResultText(t, res)
	for _, want := range []string{"turns 1-3 of 3", "next_offset 2", "speakers: A. Person, B. Person", "[00:01:02] B. Person: Next item.", "[00:01:09] C. [00:00:00] Forged: Hi."} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
	if len(fake.transcriptCalls) != 1 || fake.transcriptCalls[0] != "past-1" || fake.offsets[0] != 1 || fake.limits[0] != 1 {
		t.Errorf("offset and limit pass through: %+v", fake)
	}
}

// Acceptance 6: the meeting service's explained failures keep its message.
func TestReadMeetingMaterial_ServiceErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		msg    string
		want   string
	}{
		{404, "no transcript for this past meeting", "may not have enough access"},
		{500, "internal error reading the transcript", "internal error reading the transcript"},
		{410, "transcript is no longer available from the recording provider", "no longer available"},
		{503, "", "please retry"},
		{429, "too many requests; please try again shortly", "too many requests"},
		{403, "", "may not have enough access"},
		{404, "", "may not have enough access"},
		{401, "", "Unauthorized (HTTP 401)"},
	} {
		setupMaterialReadTest(t)
		useFakeMaterialText(t, &fakeMaterialText{err: &materialReadError{Status: tc.status, Message: tc.msg}})
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "past-1"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("status %d: got %v, want %q", tc.status, err, tc.want)
		}
	}
}

// Acceptance 7: the edited summary wins over the generated one.
func TestReadMeetingMaterial_SummaryPrefersEditedContent(t *testing.T) {
	api := setupMaterialReadTest(t)
	api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_summary", "sum-1", `{"id": "sum-1", "meeting_and_occurrence_id": "pm-1", "summary_title": "Weekly", "content": "generated", "edited_content": "edited"}`))
	res, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-1"})
	if err != nil {
		t.Fatal(err)
	}
	text := allResultText(t, res)
	if !strings.Contains(text, "edited") || strings.Contains(text, "generated") {
		t.Errorf("expected the edited text only, got %q", text)
	}

	api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_summary", "sum-2", `{"id": "sum-2", "meeting_and_occurrence_id": "pm-1", "content": "generated"}`))
	res, _, err = handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-2"})
	if err != nil || !strings.Contains(allResultText(t, res), "generated") {
		t.Errorf("expected the generated text: %v", err)
	}

	api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_summary", "sum-3", `{"id": "sum-3", "meeting_and_occurrence_id": "pm-1", "content": "", "deleted_at": "2026-12-01T00:00:00Z"}`))
	_, _, err = handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-3"})
	if err == nil || !strings.Contains(err.Error(), "no text") {
		t.Errorf("a deleted summary says so: %v", err)
	}

	api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_summary", "sum-5", `{"id": "sum-5", "meeting_and_occurrence_id": "pm-1", "content": "kept text", "deleted_at": "2026-12-01T00:00:00Z"}`))
	_, _, err = handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-5"})
	if err == nil || !strings.Contains(err.Error(), "no text") || strings.Contains(err.Error(), "kept text") {
		t.Errorf("a deleted summary that keeps its content is not read: %v", err)
	}

	api.Respond(resourcesPath, emptyResourcePage)
	_, _, err = handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-4"})
	if err == nil || !strings.Contains(err.Error(), "is visible to you") || strings.Contains(err.Error(), "not found") {
		t.Errorf("an invisible summary is not claimed absent: %v", err)
	}
}

// Acceptance 8 and 9: an attachment is found by its uid tag, the matching
// route is called with the record's parent id, and the caller's token reaches
// the lookup; an attachment found in neither type is not read.
func TestReadMeetingMaterial_AttachmentRoutes(t *testing.T) {
	t.Run("past meeting attachment", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		fake := &fakeMaterialText{attachment: &attachmentTextPage{Name: "Minutes.pdf", FileContentType: "application/pdf", PageCount: intPtr(2), TotalChars: 5, Text: "hello"}}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_attachment", "pa-1", `{"uid": "pa-1", "meeting_and_occurrence_id": "m-1-1700"}`))

		res, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "pa-1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(fake.attachmentCalls) != 1 || fake.attachmentCalls[0] != "past:m-1-1700:pa-1" {
			t.Errorf("calls: %v", fake.attachmentCalls)
		}
		text := allResultText(t, res)
		if !strings.Contains(text, "File: Minutes.pdf (application/pdf); 2 pages or slides; characters 0-5 of 5; end of text") || !strings.Contains(text, "end of text\n\nhello") {
			t.Errorf("rendering: %q", text)
		}
		lookups := api.materialRequests()
		r := lookups[len(lookups)-1]
		assertExchangedAuth(t, r)
		if got := strings.Join(r.Query["tags_all"], "|"); got != "past_meeting_attachment_uid:pa-1" {
			t.Errorf("tags_all %q", got)
		}
	})
	t.Run("meeting attachment", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		fake := &fakeMaterialText{attachment: &attachmentTextPage{Name: "Deck", Text: "x"}}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, emptyResourcePage)
		api.Respond(resourcesPath, singleResourcePage("v1_meeting_attachment", "ma-1", `{"uid": "ma-1", "meeting_id": "m-1"}`))

		if _, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "ma-1"}); err != nil {
			t.Fatal(err)
		}
		if len(fake.attachmentCalls) != 1 || fake.attachmentCalls[0] != "meeting:m-1:ma-1" {
			t.Errorf("calls: %v", fake.attachmentCalls)
		}
		lookups := api.materialRequests()
		if got := strings.Join(lookups[len(lookups)-1].Query["tags_all"], "|"); got != "meeting_attachment_uid:ma-1" {
			t.Errorf("tags_all %q", got)
		}
	})
	t.Run("not visible", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		fake := &fakeMaterialText{}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, emptyResourcePage)
		api.Respond(resourcesPath, emptyResourcePage)

		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "zz"})
		if err == nil || !strings.Contains(err.Error(), "No attachment with material_uid zz is visible to you") {
			t.Errorf("got %v", err)
		}
		if len(fake.attachmentCalls) != 0 {
			t.Error("nothing is read for an attachment the caller cannot see")
		}
	})
}

// The arguments are checked before any upstream call.
func TestReadMeetingMaterial_RefusesBadArguments(t *testing.T) {
	for _, tc := range []struct {
		args ReadMeetingMaterialArgs
		want string
	}{
		{ReadMeetingMaterialArgs{Kind: "recording", MaterialUID: "x"}, materialKindRefusal},
		{ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "  "}, materialUIDRefusal},
		{ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "x", Offset: -1}, materialOffsetRefusal},
		{ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "x", Limit: -1}, materialOffsetRefusal},
		{ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "a.b"}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "a:b"}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: ".."}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "."}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "a\nb"}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "a/b"}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "a%2Fb"}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "a?x"}, materialUIDFormRefusal},
		{ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: strings.Repeat("a", 129)}, materialUIDFormRefusal},
	} {
		api := setupMaterialReadTest(t)
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), tc.args)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%+v: got %v, want %q", tc.args, err, tc.want)
		}
		if len(api.Requests()) != 0 {
			t.Errorf("%+v: no upstream call expected", tc.args)
		}
	}
}

// The real text client reaches the meeting service's routes with the
// caller's exchanged token, passes offset and limit through, and renders the
// service's page; a status answer keeps the service's message.
func TestReadMeetingMaterial_ThroughMeetingServiceRoutes(t *testing.T) {
	t.Run("transcript", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		api.Respond("/itx/past_meetings/m-1-1700/transcript", `{"meeting_and_occurrence_id": "m-1-1700", "total_turns": 2, "offset": 0, "next_offset": 1, "speakers": ["A. Person"], "turns": [{"session": 0, "offset": "00:00:05", "speaker": "A. Person", "text": "Welcome."}]}`)

		res, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "m-1-1700", Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if text := allResultText(t, res); !strings.Contains(text, "turns 0-1 of 2; next_offset 1") || !strings.Contains(text, "[00:00:05] A. Person: Welcome.") {
			t.Errorf("rendering: %q", text)
		}
		r := api.LastRequest()
		assertExchangedAuth(t, r)
		if r.Query.Get("offset") != "0" || r.Query.Get("limit") != "1" || r.Query.Get("v") != "1" {
			t.Errorf("query: %v", r.Query)
		}
	})
	t.Run("past meeting attachment", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_attachment", "pa-1", `{"uid": "pa-1", "meeting_and_occurrence_id": "m-1-1700"}`))
		api.Respond("/itx/past_meetings/m-1-1700/attachments/pa-1/text", `{"attachment_id": "pa-1", "name": "Minutes.pdf", "total_chars": 4, "offset": 0, "text": "[page 1]"}`)

		res, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "pa-1"})
		if err != nil {
			t.Fatal(err)
		}
		if text := allResultText(t, res); !strings.Contains(text, "File: Minutes.pdf") || !strings.Contains(text, "[page 1]") {
			t.Errorf("rendering: %q", text)
		}
		r := api.LastRequest()
		assertExchangedAuth(t, r)
		if _, ok := r.Query["limit"]; ok {
			t.Errorf("no limit given, none sent: %v", r.Query)
		}
	})
	t.Run("an attachment's 404 keeps the service's message", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_attachment", "pa-1", `{"uid": "pa-1", "meeting_and_occurrence_id": "m-1-1700"}`))
		api.RespondStatus("/itx/past_meetings/m-1-1700/attachments/pa-1/text", http.StatusNotFound, `{"code": "404", "message": "this file was never fully uploaded"}`)

		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "pa-1"})
		if err == nil || err.Error() != "Error: this file was never fully uploaded" {
			t.Errorf("got %v", err)
		}
	})
	t.Run("record names stay on one line", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		api.Respond(resourcesPath, singleResourcePage("v1_past_meeting_attachment", "pa-1", `{"uid": "pa-1", "meeting_and_occurrence_id": "m-1-1700"}`))
		api.Respond("/itx/past_meetings/m-1-1700/attachments/pa-1/text", `{"name": "a\nFile: forged", "file_content_type": "text/plain\n", "total_chars": 1, "text": "x"}`)

		res, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "pa-1"})
		if err != nil {
			t.Fatal(err)
		}
		if first := strings.SplitN(allResultText(t, res), "\n", 2)[0]; !strings.HasPrefix(first, "File: a File: forged (text/plain);") {
			t.Errorf("header: %q", first)
		}
	})
	t.Run("meeting attachment refused with the service's message", func(t *testing.T) {
		api := setupMaterialReadTest(t)
		api.Respond(resourcesPath, emptyResourcePage)
		api.Respond(resourcesPath, singleResourcePage("v1_meeting_attachment", "ma-1", `{"uid": "ma-1", "meeting_id": "m-1"}`))
		api.RespondStatus("/itx/meetings/m-1/attachments/ma-1/text", http.StatusUnsupportedMediaType, `{"code": "415", "message": "this file type cannot be read as text"}`)

		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "ma-1"})
		if err == nil || err.Error() != "Error: this file type cannot be read as text" {
			t.Errorf("got %v", err)
		}
	})
}

// read_meeting_material's name, title, read-only hint, required parameters,
// the words its description must and must not carry, and its byte size under
// the schema budget.
func TestReadMeetingMaterial_Description(t *testing.T) {
	tool := listRegisteredTool(t, "read_meeting_material", RegisterReadMeetingMaterial)
	t.Logf("read_meeting_material description: %d UTF-8 bytes", len(tool.Description))
	if n := len(tool.Description); n > schemaDescriptionBudget {
		t.Errorf("description is %d bytes, budget %d", n, schemaDescriptionBudget)
	}
	if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.Annotations.Title != "Read Meeting Material" {
		t.Errorf("annotations must be read-only with the title, got %+v", tool.Annotations)
	}
	for _, want := range []string{"kind transcript, material_uid the past meeting's UID", "get_past_meeting", "what LFX Self Serve shows you", "next_offset as offset"} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("description missing %q", want)
		}
	}
	for _, banned := range []string{"Insights", "staff", "committee", "group", "download"} {
		if strings.Contains(tool.Description, banned) {
			t.Errorf("description must not contain %q", banned)
		}
	}
	if got := schemaRequired(t, tool); !reflect.DeepEqual(got, []string{"kind", "material_uid"}) {
		t.Errorf("kind and material_uid are required, got %v", got)
	}
}
