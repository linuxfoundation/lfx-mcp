// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package tools

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The materials of a meeting set to "Invited guests only" (restricted) are
// shown to a caller without full view only with LFX Self Serve's full
// access: an organizer; a host, invitee or attendee of the past meeting; a
// member of one of its committees; or registered for its meeting. These
// tests pin that rule on every tool that returns a material, and that it
// changes nothing for a meeting that is not restricted or for a caller with
// full view.

// restrictedPastMeetingBody is the meeting service's record of past meeting
// past-1, an occurrence of meeting m-1, public and set to "Invited guests
// only", with committee c-1 (a uuid).
const restrictedPastMeetingBody = `{"id": "past-1", "title": "Board", "meeting_id": "m-1", "occurrence_id": "1700", "visibility": "public", "restricted": true, "committees": [{"uid": "66666666-6666-4666-8666-666666666666"}]}`

// openPastMeetingBody is restrictedPastMeetingBody without the setting.
const openPastMeetingBody = `{"id": "past-1", "title": "Board", "meeting_id": "m-1", "occurrence_id": "1700", "visibility": "public", "restricted": false, "committees": [{"uid": "66666666-6666-4666-8666-666666666666"}]}`

// pastMeetingIndexDoc is the query-service record of a past meeting of
// meeting m-1 with committee c-1 (a uuid), restricted or not.
func pastMeetingIndexDoc(id string, restricted bool) string {
	r := "false"
	if restricted {
		r = "true"
	}
	return `{"type": "v1_past_meeting", "id": "` + id + `", "data": {"meeting_and_occurrence_id": "` + id + `", "meeting_id": "m-1", "visibility": "public", "restricted": ` + r + `, "committee_uid": "66666666-6666-4666-8666-666666666666"}}`
}

// meetingIndexDoc is the query-service record of a meeting, restricted or not.
func meetingIndexDoc(id string, restricted bool) string {
	r := "false"
	if restricted {
		r = "true"
	}
	return `{"type": "v1_meeting", "id": "` + id + `", "data": {"id": "` + id + `", "visibility": "public", "restricted": ` + r + `}}`
}

// registeredForM1 is a registrant page holding the caller's registration for
// meeting m-1.
var registeredForM1 = page([]string{`{"type": "v1_meeting_registrant", "id": "r-1", "data": {"uid": "r-1", "meeting_id": "m-1", "username": "stub-user"}}`}, "")

// answerPastMeetingChildren answers get_past_meeting's reads of past-1's
// recording, transcript, summary and attachments by record type.
func answerPastMeetingChildren(api *stubLFXAPI) {
	api.RespondByType(pastMeetingRecordingResourceType, singleResourcePage(pastMeetingRecordingResourceType, "re66666666-6666-4666-8666-666666666666", `{"uid": "re66666666-6666-4666-8666-666666666666"}`))
	api.RespondByType(pastMeetingTranscriptResourceType, singleResourcePage(pastMeetingTranscriptResourceType, "past-1", `{"id": "past-1"}`))
	api.RespondByType(pastMeetingSummaryResourceType, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "content": "notes"}`))
	api.RespondByType(pastMeetingAttachmentResourceType, singleResourcePage(pastMeetingAttachmentResourceType, "pa-1", `{"uid": "pa-1", "name": "Minutes.pdf", "type": "file", "meeting_and_occurrence_id": "past-1"}`))
	api.RespondByType(meetingAttachmentResourceType, emptyResourcePage)
	api.RespondByType(meetingResourceType, emptyResourcePage)
}

// queriedTypes returns the record type of every query-service read made.
func queriedTypes(api *stubLFXAPI) []string {
	var out []string
	for _, r := range api.RequestsTo(resourcesPath) {
		out = append(out, r.Query.Get("type"))
	}
	return out
}

// assertNoMaterialRead fails when any recording, transcript, summary or
// attachment record was queried.
func assertNoMaterialRead(t *testing.T, api *stubLFXAPI) {
	t.Helper()
	for _, typ := range queriedTypes(api) {
		switch typ {
		case pastMeetingRecordingResourceType, pastMeetingTranscriptResourceType, pastMeetingSummaryResourceType,
			pastMeetingAttachmentResourceType, meetingAttachmentResourceType:
			t.Errorf("a withheld meeting's %s was queried", typ)
		}
	}
}

func TestGetPastMeeting_RestrictedMeetingWithheldWithoutFullAccess(t *testing.T) {
	api := setupMeetingLookupTest(t)
	api.Respond("/itx/past_meetings/past-1", restrictedPastMeetingBody)
	api.GrantRelations()
	api.RespondByType(meetingRegistrantResourceType, emptyResourcePage)
	answerPastMeetingChildren(api)

	res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: %v %v", err, res)
	}
	if out.Meeting == nil || out.Recording != nil || out.Transcript != nil || out.Materials != nil {
		t.Errorf("the meeting record only: %+v", out)
	}
	want := []string{pastMeetingChildNotVisibleNote("recording"), pastMeetingChildNotVisibleNote("transcript")}
	if got := leadingBlocks(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("notes: got %q, want %q", got, want)
	}
	assertNoMaterialRead(t, api)

	bodies := api.AccessCheckBodies()
	if len(bodies) != 1 {
		t.Fatalf("one access-check batch, got %d", len(bodies))
	}
	wantRelations := []string{
		"v1_past_meeting:past-1#organizer", "v1_past_meeting:past-1#host",
		"v1_past_meeting:past-1#invitee", "v1_past_meeting:past-1#attendee", "committee:66666666-6666-4666-8666-666666666666#member",
	}
	if !reflect.DeepEqual(bodies[0], wantRelations) {
		t.Errorf("relations: got %v, want %v", bodies[0], wantRelations)
	}
	if n := len(api.materialRequests()); n != 2 {
		t.Errorf("the registrant lookup by e-mail and by username only, got %d reads: %v", n, queriedTypes(api))
	}
}

func TestGetPastMeeting_RestrictedMeetingShownWithFullAccess(t *testing.T) {
	for _, tc := range []struct {
		name       string
		grant      []string
		registered bool
	}{
		{"organizer", []string{"v1_past_meeting:past-1#organizer"}, false},
		{"host", []string{"v1_past_meeting:past-1#host"}, false},
		{"invitee", []string{"v1_past_meeting:past-1#invitee"}, false},
		{"attendee", []string{"v1_past_meeting:past-1#attendee"}, false},
		{"committee member", []string{"committee:66666666-6666-4666-8666-666666666666#member"}, false},
		{"registrant", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := setupMeetingLookupTest(t)
			api.Respond("/itx/past_meetings/past-1", restrictedPastMeetingBody)
			api.GrantRelations(tc.grant...)
			registrants := emptyResourcePage
			if tc.registered {
				registrants = registeredForM1
			}
			api.RespondByType(meetingRegistrantResourceType, registrants)
			answerPastMeetingChildren(api)

			res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
			if err != nil || res.IsError {
				t.Fatalf("unexpected failure: %v %v", err, res)
			}
			if out.Recording == nil || out.Transcript == nil || len(out.Materials) != 2 {
				t.Errorf("everything is shown: %+v", out)
			}
			if blocks := leadingBlocks(t, res); len(blocks) != 0 {
				t.Errorf("no note expected, got %q", blocks)
			}
			if tc.registered {
				return
			}
			for _, typ := range queriedTypes(api) {
				if typ == meetingRegistrantResourceType {
					t.Error("a relation that admits needs no registrant lookup")
				}
			}
		})
	}
}

func TestGetPastMeeting_MaterialsRuleChecksNothingWhenItCannotNarrow(t *testing.T) {
	t.Run("not restricted", func(t *testing.T) {
		api := setupMeetingLookupTest(t)
		api.Respond("/itx/past_meetings/past-1", openPastMeetingBody)
		api.GrantRelations()
		answerPastMeetingChildren(api)
		_, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
		if err != nil || out.Recording == nil || out.Transcript == nil || len(out.Materials) != 2 {
			t.Fatalf("everything is shown: %v %+v", err, out)
		}
		if n := len(api.AccessCheckBodies()); n != 0 {
			t.Errorf("no access check for a meeting that is not restricted, got %d", n)
		}
	})
	t.Run("full view", func(t *testing.T) {
		api := setupMeetingLookupTest(t)
		api.Respond("/itx/past_meetings/past-1", restrictedPastMeetingBody)
		api.GrantRelations()
		answerPastMeetingChildren(api)
		_, out, err := handleGetPastMeeting(fullViewCtx(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
		if err != nil || out.Recording == nil || out.Transcript == nil || len(out.Materials) != 2 {
			t.Fatalf("everything is shown: %v %+v", err, out)
		}
		if n := len(api.AccessCheckBodies()); n != 0 {
			t.Errorf("no access check with full view, got %d", n)
		}
		for _, typ := range queriedTypes(api) {
			if typ == meetingRegistrantResourceType || typ == pastMeetingResourceType {
				t.Errorf("no %s lookup with full view", typ)
			}
		}
	})
}

func TestGetPastMeeting_SeriesAttachmentsFollowTheMeeting(t *testing.T) {
	setup := func(t *testing.T) *stubLFXAPI {
		t.Helper()
		api := setupMeetingLookupTest(t)
		api.Respond("/itx/past_meetings/past-1", openPastMeetingBody)
		api.GrantRelations()
		api.RespondByType(meetingRegistrantResourceType, emptyResourcePage)
		answerPastMeetingChildren(api)
		api.RespondByType(meetingResourceType, page([]string{meetingIndexDoc("m-1", true)}, ""))
		api.RespondByType(meetingAttachmentResourceType, singleResourcePage(meetingAttachmentResourceType, "ma-1", `{"uid": "ma-1", "name": "Charter", "type": "link", "link": "https://example.test/charter", "meeting_id": "m-1"}`))
		return api
	}
	uids := func(out pastMeetingGetResult) []string {
		var got []string
		for _, m := range out.Materials {
			got = append(got, m.MaterialUID)
		}
		return got
	}
	t.Run("withheld when the meeting is restricted", func(t *testing.T) {
		api := setup(t)
		res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
		if err != nil || res.IsError {
			t.Fatalf("unexpected failure: %v %v", err, res)
		}
		if got := uids(out); !reflect.DeepEqual(got, []string{"sum-1", "pa-1"}) {
			t.Errorf("the past meeting's own materials only, got %v", got)
		}
		if blocks := leadingBlocks(t, res); len(blocks) != 0 {
			t.Errorf("no note, as for none visible: %q", blocks)
		}
		for _, typ := range queriedTypes(api) {
			if typ == meetingAttachmentResourceType {
				t.Error("the series' attachments are not queried")
			}
		}
	})
	t.Run("shown to the meeting's organizer", func(t *testing.T) {
		api := setup(t)
		api.GrantRelations("v1_meeting:m-1#organizer")
		_, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
		if err != nil || !reflect.DeepEqual(uids(out), []string{"sum-1", "pa-1", "ma-1"}) {
			t.Errorf("all three: %v %v", err, uids(out))
		}
	})
	t.Run("a failed check lists none, with a warning", func(t *testing.T) {
		api := setup(t)
		api.FailAccessCheck(500)
		res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
		if err != nil || !reflect.DeepEqual(uids(out), []string{"sum-1", "pa-1"}) {
			t.Errorf("own materials only: %v %v", err, uids(out))
		}
		if blocks := leadingBlocks(t, res); len(blocks) != 1 || !strings.HasPrefix(blocks[0], "WARNING: meeting series attachments unavailable") {
			t.Errorf("one warning: %q", blocks)
		}
	})
	t.Run("full view checks nothing", func(t *testing.T) {
		api := setup(t)
		_, out, err := handleGetPastMeeting(fullViewCtx(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
		if err != nil || len(out.Materials) != 3 || len(api.AccessCheckBodies()) != 0 {
			t.Errorf("all three, no check: %v %v %v", err, uids(out), api.AccessCheckBodies())
		}
	})
}

func TestGetPastMeeting_MaterialsRuleFailsClosed(t *testing.T) {
	api := setupMeetingLookupTest(t)
	api.Respond("/itx/past_meetings/past-1", restrictedPastMeetingBody)
	api.FailAccessCheck(500)
	answerPastMeetingChildren(api)

	res, out, err := handleGetPastMeeting(context.Background(), stubCallToolRequest(), GetPastMeetingArgs{UID: "past-1"})
	if err == nil || err.Error() != peopleVisibilityUnavailableMessage {
		t.Errorf("got %v", err)
	}
	if res != nil || !reflect.DeepEqual(out, pastMeetingGetResult{}) {
		t.Errorf("a failure carries no result: %v %+v", res, out)
	}
	assertNoMaterialRead(t, api)
}

func TestReadMeetingMaterial_RestrictedMeeting(t *testing.T) {
	withheld := func(t *testing.T) *stubLFXAPI {
		t.Helper()
		api := setupMeetingLookupTest(t)
		api.RespondByType(pastMeetingResourceType, page([]string{pastMeetingIndexDoc("past-1", true)}, ""))
		api.RespondByType(meetingResourceType, page([]string{meetingIndexDoc("m-1", true)}, ""))
		api.RespondByType(meetingRegistrantResourceType, emptyResourcePage)
		api.GrantRelations()
		return api
	}
	read := func(kind, uid string) error {
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: kind, MaterialUID: uid})
		return err
	}

	t.Run("transcript withheld reads as the route's 404", func(t *testing.T) {
		withheld(t)
		fake := &fakeMaterialText{transcript: &transcriptPage{TotalTurns: 1}}
		useFakeMaterialText(t, fake)
		if err := read("transcript", "past-1"); err == nil || err.Error() != "Error: "+accessDeniedMessage {
			t.Errorf("got %v", err)
		}
		if len(fake.transcriptCalls) != 0 {
			t.Error("a withheld transcript is not read")
		}
	})
	t.Run("transcript shown to an attendee", func(t *testing.T) {
		api := withheld(t)
		api.GrantRelations("v1_past_meeting:past-1#attendee")
		fake := &fakeMaterialText{transcript: &transcriptPage{TotalTurns: 1, Turns: []transcriptTurn{{Speaker: "A", Text: "hello"}}}}
		useFakeMaterialText(t, fake)
		if err := read("transcript", "past-1"); err != nil {
			t.Fatal(err)
		}
		if len(fake.transcriptCalls) != 1 {
			t.Error("the transcript is read")
		}
	})
	t.Run("summary withheld reads as one not visible", func(t *testing.T) {
		api := withheld(t)
		api.Respond(resourcesPath, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "private notes"}`))
		err := read("summary", "sum-1")
		if err == nil || err.Error() != "Error: "+materialNotVisibleText("summary", "sum-1") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("summary shown to a registrant", func(t *testing.T) {
		api := withheld(t)
		api.RespondByType(meetingRegistrantResourceType, registeredForM1)
		api.Respond(resourcesPath, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "notes"}`))
		if err := read("summary", "sum-1"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("past meeting attachment withheld", func(t *testing.T) {
		api := withheld(t)
		fake := &fakeMaterialText{attachment: &attachmentTextPage{Text: "x"}}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, singleResourcePage(pastMeetingAttachmentResourceType, "pa-1", `{"uid": "pa-1", "meeting_and_occurrence_id": "past-1"}`))
		if err := read("attachment", "pa-1"); err == nil || err.Error() != "Error: "+materialNotVisibleText("attachment", "pa-1") {
			t.Errorf("got %v", err)
		}
		if len(fake.attachmentCalls) != 0 {
			t.Error("a withheld attachment is not read")
		}
	})
	t.Run("meeting attachment withheld", func(t *testing.T) {
		api := withheld(t)
		fake := &fakeMaterialText{attachment: &attachmentTextPage{Text: "x"}}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, emptyResourcePage)
		api.Respond(resourcesPath, singleResourcePage(meetingAttachmentResourceType, "ma-1", `{"uid": "ma-1", "meeting_id": "m-1"}`))
		if err := read("attachment", "ma-1"); err == nil || err.Error() != "Error: "+materialNotVisibleText("attachment", "ma-1") {
			t.Errorf("got %v", err)
		}
		if len(fake.attachmentCalls) != 0 {
			t.Error("a withheld attachment is not read")
		}
		if got := api.AccessCheckBodies(); len(got) != 1 || !reflect.DeepEqual(got[0], []string{"v1_meeting:m-1#organizer"}) {
			t.Errorf("the organizer check of the meeting: %v", got)
		}
	})
	t.Run("meeting attachment shown to its organizer", func(t *testing.T) {
		api := withheld(t)
		api.GrantRelations("v1_meeting:m-1#organizer")
		fake := &fakeMaterialText{attachment: &attachmentTextPage{Text: "x"}}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, emptyResourcePage)
		api.Respond(resourcesPath, singleResourcePage(meetingAttachmentResourceType, "ma-1", `{"uid": "ma-1", "meeting_id": "m-1"}`))
		if err := read("attachment", "ma-1"); err != nil {
			t.Fatal(err)
		}
		if len(fake.attachmentCalls) != 1 {
			t.Error("the attachment is read")
		}
	})
	t.Run("a failed check fails closed", func(t *testing.T) {
		api := withheld(t)
		api.FailAccessCheck(500)
		fake := &fakeMaterialText{transcript: &transcriptPage{TotalTurns: 1}}
		useFakeMaterialText(t, fake)
		if err := read("transcript", "past-1"); err == nil || err.Error() != peopleVisibilityUnavailableMessage {
			t.Errorf("got %v", err)
		}
		if len(fake.transcriptCalls) != 0 {
			t.Error("nothing is read when the check fails")
		}
	})
}

func TestSearchPastMeetingSummaries_RestrictedMeeting(t *testing.T) {
	setup := func(t *testing.T) *stubLFXAPI {
		t.Helper()
		api := setupMeetingLookupTest(t)
		api.RespondByType(pastMeetingResourceType, page([]string{pastMeetingIndexDoc("past-1", true), pastMeetingIndexDoc("past-2", false)}, ""))
		api.RespondByType(meetingRegistrantResourceType, emptyResourcePage)
		api.GrantRelations()
		return api
	}
	t.Run("a withheld past meeting named gets an empty page without a query", func(t *testing.T) {
		api := setup(t)
		_, out, err := handleSearchPastMeetingSummaries(context.Background(), stubCallToolRequest(), SearchPastMeetingSummariesArgs{PastMeetingID: "past-1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Resources) != 0 || out.PageToken != "" {
			t.Errorf("an empty page: %+v", out)
		}
		assertNoMaterialRead(t, api)
	})
	t.Run("a project search drops the withheld meeting's summaries", func(t *testing.T) {
		api := setup(t)
		api.Respond(resourcesPath, page([]string{
			`{"type": "v1_past_meeting_summary", "id": "sum-1", "data": {"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "a"}}`,
			`{"type": "v1_past_meeting_summary", "id": "sum-2", "data": {"id": "sum-2", "meeting_and_occurrence_id": "past-2", "content": "b"}}`,
		}, "next"))
		_, out, err := handleSearchPastMeetingSummaries(context.Background(), stubCallToolRequest(), SearchPastMeetingSummariesArgs{ProjectUID: "p-1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Resources) != 1 || out.Resources[0].ID != "sum-2" || out.PageToken != "next" {
			t.Errorf("only sum-2, with the page token kept: %+v", out)
		}
	})
	t.Run("a failed check fails closed", func(t *testing.T) {
		api := setup(t)
		api.FailAccessCheck(500)
		api.Respond(resourcesPath, page([]string{
			`{"type": "v1_past_meeting_summary", "id": "sum-1", "data": {"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "a"}}`,
		}, ""))
		for _, args := range []SearchPastMeetingSummariesArgs{{PastMeetingID: "past-1"}, {ProjectUID: "p-1"}} {
			res, out, err := handleSearchPastMeetingSummaries(context.Background(), stubCallToolRequest(), args)
			if err == nil || err.Error() != peopleVisibilityUnavailableMessage || res != nil || !reflect.DeepEqual(out, resourceSearchResult{}) {
				t.Errorf("%+v: got %v %+v", args, err, out)
			}
		}
	})
	t.Run("full view is unchanged", func(t *testing.T) {
		api := setup(t)
		api.Respond(resourcesPath, page([]string{
			`{"type": "v1_past_meeting_summary", "id": "sum-1", "data": {"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "a"}}`,
		}, ""))
		_, out, err := handleSearchPastMeetingSummaries(fullViewCtx(), stubCallToolRequest(), SearchPastMeetingSummariesArgs{PastMeetingID: "past-1"})
		if err != nil || len(out.Resources) != 1 {
			t.Fatalf("the summary is shown: %v %+v", err, out)
		}
		if got := queriedTypes(api); !reflect.DeepEqual(got, []string{pastMeetingSummaryResourceType}) {
			t.Errorf("one query with full view, got %v", got)
		}
	})
}

func TestSearchMeetingAttachments_RestrictedMeeting(t *testing.T) {
	setup := func(t *testing.T) *stubLFXAPI {
		t.Helper()
		api := setupMeetingLookupTest(t)
		api.RespondByType(pastMeetingResourceType, page([]string{pastMeetingIndexDoc("past-1", true), pastMeetingIndexDoc("past-2", false)}, ""))
		api.RespondByType(meetingResourceType, page([]string{meetingIndexDoc("m-1", true), meetingIndexDoc("m-2", false)}, ""))
		api.RespondByType(meetingRegistrantResourceType, emptyResourcePage)
		api.GrantRelations()
		return api
	}
	search := func(ctx context.Context, args SearchMeetingAttachmentsArgs) resourceSearchResult {
		t.Helper()
		_, out, err := handleSearchMeetingAttachments(ctx, stubCallToolRequest(), args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Run("a withheld meeting named gets an empty page without a query", func(t *testing.T) {
		api := setup(t)
		if out := search(context.Background(), SearchMeetingAttachmentsArgs{MeetingKind: "upcoming", MeetingID: "m-1"}); len(out.Resources) != 0 {
			t.Errorf("an empty page: %+v", out)
		}
		if out := search(context.Background(), SearchMeetingAttachmentsArgs{MeetingKind: "past", PastMeetingID: "past-1"}); len(out.Resources) != 0 {
			t.Errorf("an empty page: %+v", out)
		}
		assertNoMaterialRead(t, api)
	})
	t.Run("a project search drops the withheld meetings' attachments", func(t *testing.T) {
		api := setup(t)
		api.Respond(resourcesPath, page([]string{
			`{"type": "v1_past_meeting_attachment", "id": "pa-1", "data": {"uid": "pa-1", "meeting_and_occurrence_id": "past-1"}}`,
			`{"type": "v1_past_meeting_attachment", "id": "pa-2", "data": {"uid": "pa-2", "meeting_and_occurrence_id": "past-2"}}`,
		}, ""))
		out := search(context.Background(), SearchMeetingAttachmentsArgs{MeetingKind: "past", ProjectUID: "p-1"})
		if len(out.Resources) != 1 || out.Resources[0].ID != "pa-2" {
			t.Errorf("only pa-2: %+v", out)
		}
		api.Respond(resourcesPath, page([]string{
			`{"type": "v1_meeting_attachment", "id": "ma-1", "data": {"uid": "ma-1", "meeting_id": "m-1"}}`,
			`{"type": "v1_meeting_attachment", "id": "ma-2", "data": {"uid": "ma-2", "meeting_id": "m-2"}}`,
		}, ""))
		out = search(context.Background(), SearchMeetingAttachmentsArgs{MeetingKind: "upcoming", ProjectUID: "p-1"})
		if len(out.Resources) != 1 || out.Resources[0].ID != "ma-2" {
			t.Errorf("only ma-2: %+v", out)
		}
	})
	t.Run("a registrant of the meeting is shown its attachments", func(t *testing.T) {
		api := setup(t)
		api.RespondByType(meetingRegistrantResourceType, registeredForM1)
		api.Respond(resourcesPath, page([]string{`{"type": "v1_meeting_attachment", "id": "ma-1", "data": {"uid": "ma-1", "meeting_id": "m-1"}}`}, ""))
		if out := search(context.Background(), SearchMeetingAttachmentsArgs{MeetingKind: "upcoming", MeetingID: "m-1"}); len(out.Resources) != 1 {
			t.Errorf("ma-1 is shown: %+v", out)
		}
	})
	t.Run("a failed check fails closed", func(t *testing.T) {
		api := setup(t)
		api.FailAccessCheck(500)
		_, _, err := handleSearchMeetingAttachments(context.Background(), stubCallToolRequest(), SearchMeetingAttachmentsArgs{MeetingKind: "upcoming", MeetingID: "m-1"})
		if err == nil || err.Error() != peopleVisibilityUnavailableMessage {
			t.Errorf("got %v", err)
		}
	})
}

func TestCountLFXResources_RestrictedMeetingAttachments(t *testing.T) {
	setup := func(t *testing.T) *stubLFXAPI {
		t.Helper()
		api := setupCountTest(t)
		api.RespondByType(pastMeetingResourceType, page([]string{pastMeetingIndexDoc("past-1", true)}, ""))
		api.RespondByType(meetingResourceType, page([]string{meetingIndexDoc("m-1", true)}, ""))
		api.RespondByType(meetingRegistrantResourceType, emptyResourcePage)
		api.GrantRelations()
		return api
	}
	// Every way a count can name the restricted meeting m-1 or its past
	// meeting past-1, on both attachment types.
	var named []CountLFXResourcesArgs
	for _, typ := range []string{meetingAttachmentResourceType, pastMeetingAttachmentResourceType} {
		named = append(named,
			CountLFXResourcesArgs{Type: typ, Parent: "past_meeting:past-1"},
			CountLFXResourcesArgs{Type: typ, Parent: "meeting:m-1"},
			CountLFXResourcesArgs{Type: typ, Tags: []string{"project_uid:P1", "meeting_id:m-1"}},
			CountLFXResourcesArgs{Type: typ, TagsAll: []string{"meeting_and_occurrence_id:past-1"}},
			CountLFXResourcesArgs{Type: typ, FiltersAll: []string{"meeting_and_occurrence_id:past-1"}},
			CountLFXResourcesArgs{Type: typ, Parent: "project:P1", FiltersOr: []string{"type:file", " meeting_id : m-1 "}},
		)
	}
	for _, args := range named {
		t.Run("withheld "+args.Type+" "+args.Parent+strings.Join(append(append(append(args.Tags, args.TagsAll...), args.FiltersOr...), args.FiltersAll...), ","), func(t *testing.T) {
			api := setup(t)
			res, _, _ := handleCountLFXResources(context.Background(), stubCallToolRequest(), args)
			text := strings.TrimSpace(allResultText(t, res))
			if !res.IsError || text != countRefusal(args.Type, attachmentCountWithheldAllowed) {
				t.Errorf("the count refusal: %s", text)
			}
			if strings.Contains(text, "Invited guests only") || strings.Contains(text, "restricted") {
				t.Errorf("the refusal does not name the setting: %s", text)
			}
			if n := len(api.RequestsTo(countPath)); n != 0 {
				t.Errorf("nothing is counted, got %d counts", n)
			}
		})
		t.Run("registrant "+args.Type+" "+args.Parent, func(t *testing.T) {
			api := setup(t)
			api.RespondByType(meetingRegistrantResourceType, registeredForM1)
			api.Respond(countPath, `{"count": 1, "has_more": false}`)
			res, _, _ := handleCountLFXResources(context.Background(), stubCallToolRequest(), args)
			if res.IsError {
				t.Errorf("the count runs: %s", allResultText(t, res))
			}
		})
	}
	t.Run("a count naming no meeting checks nothing", func(t *testing.T) {
		api := setup(t)
		api.Respond(countPath, `{"count": 1, "has_more": false}`)
		res, _, _ := handleCountLFXResources(context.Background(), stubCallToolRequest(), CountLFXResourcesArgs{Type: pastMeetingAttachmentResourceType, Parent: "project:P1"})
		if res.IsError {
			t.Errorf("the count runs: %s", allResultText(t, res))
		}
		if n := len(api.AccessCheckBodies()); n != 0 {
			t.Errorf("no access check, got %d", n)
		}
	})
	t.Run("a failed check fails closed", func(t *testing.T) {
		api := setup(t)
		api.FailAccessCheck(500)
		res, _, _ := handleCountLFXResources(context.Background(), stubCallToolRequest(), CountLFXResourcesArgs{Type: meetingAttachmentResourceType, Parent: "meeting:m-1"})
		if !res.IsError || strings.TrimSpace(allResultText(t, res)) != peopleCountUnavailableMessage(meetingAttachmentResourceType) {
			t.Errorf("got %s", allResultText(t, res))
		}
		if n := len(api.RequestsTo(countPath)); n != 0 {
			t.Errorf("nothing is counted, got %d counts", n)
		}
	})
}

func TestMeetingMaterials_UndecidableRecords(t *testing.T) {
	t.Run("a summary without its past meeting's id is not read", func(t *testing.T) {
		api := setupMeetingLookupTest(t)
		answerMeetingRecordsOpen(api)
		api.Respond(resourcesPath, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "content": "notes"}`))
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-1"})
		if err == nil || err.Error() != "Error: "+materialNotVisibleText("summary", "sum-1") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a search drops a record without its parent id", func(t *testing.T) {
		api := setupMeetingLookupTest(t)
		answerMeetingRecordsOpen(api)
		api.Respond(resourcesPath, page([]string{
			`{"type": "v1_past_meeting_summary", "id": "sum-1", "data": {"id": "sum-1", "content": "a"}}`,
			`{"type": "v1_past_meeting_summary", "id": "sum-2", "data": {"id": "sum-2", "meeting_and_occurrence_id": "past-2", "content": "b"}}`,
		}, ""))
		_, out, err := handleSearchPastMeetingSummaries(context.Background(), stubCallToolRequest(), SearchPastMeetingSummariesArgs{ProjectUID: "p-1"})
		if err != nil || len(out.Resources) != 1 || out.Resources[0].ID != "sum-2" {
			t.Errorf("only sum-2: %v %+v", err, out)
		}
	})
	unreadable := func(t *testing.T) *stubLFXAPI {
		t.Helper()
		api := setupMeetingLookupTest(t)
		api.RespondByType(pastMeetingResourceType, emptyResourcePage)
		api.RespondByType(meetingResourceType, emptyResourcePage)
		api.GrantRelations()
		return api
	}
	t.Run("the transcript of a past meeting the caller cannot read is not read", func(t *testing.T) {
		api := unreadable(t)
		fake := &fakeMaterialText{transcript: &transcriptPage{TotalTurns: 1}}
		useFakeMaterialText(t, fake)
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "transcript", MaterialUID: "past-1"})
		if err == nil || err.Error() != "Error: "+accessDeniedMessage {
			t.Errorf("the route's 404 text: %v", err)
		}
		if len(fake.transcriptCalls) != 0 || len(api.AccessCheckBodies()) != 0 {
			t.Errorf("nothing read, nothing checked: calls %v, checks %v", fake.transcriptCalls, api.AccessCheckBodies())
		}
	})
	t.Run("a summary of a past meeting the caller cannot read is not shown", func(t *testing.T) {
		api := unreadable(t)
		api.Respond(resourcesPath, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "notes"}`))
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-1"})
		if err == nil || err.Error() != "Error: "+materialNotVisibleText("summary", "sum-1") {
			t.Errorf("got %v", err)
		}
		api.Respond(resourcesPath, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "meeting_and_occurrence_id": "past-1", "content": "notes"}`))
		_, out, err := handleSearchPastMeetingSummaries(context.Background(), stubCallToolRequest(), SearchPastMeetingSummariesArgs{ProjectUID: "p-1"})
		if err != nil || len(out.Resources) != 0 {
			t.Errorf("dropped from a project page: %v %+v", err, out)
		}
	})
	t.Run("an attachment of a meeting the caller cannot read is not read", func(t *testing.T) {
		api := unreadable(t)
		fake := &fakeMaterialText{attachment: &attachmentTextPage{Text: "x"}}
		useFakeMaterialText(t, fake)
		api.Respond(resourcesPath, emptyResourcePage)
		api.Respond(resourcesPath, singleResourcePage(meetingAttachmentResourceType, "ma-1", `{"uid": "ma-1", "meeting_id": "m-1"}`))
		_, _, err := handleReadMeetingMaterial(context.Background(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "attachment", MaterialUID: "ma-1"})
		if err == nil || err.Error() != "Error: "+materialNotVisibleText("attachment", "ma-1") || len(fake.attachmentCalls) != 0 {
			t.Errorf("got %v, calls %v", err, fake.attachmentCalls)
		}
	})
	t.Run("full view reads a summary without its parent id", func(t *testing.T) {
		api := setupMeetingLookupTest(t)
		api.Respond(resourcesPath, singleResourcePage(pastMeetingSummaryResourceType, "sum-1", `{"id": "sum-1", "content": "notes"}`))
		if _, _, err := handleReadMeetingMaterial(fullViewCtx(), stubCallToolRequest(), ReadMeetingMaterialArgs{Kind: "summary", MaterialUID: "sum-1"}); err != nil {
			t.Fatal(err)
		}
	})
}

// TestMeetingMaterials_KnownGapComments keeps the marker the repository uses
// to find every rule a tool applies in place of the owning service (see
// "Known gaps" in AGENTS.md) on every place the materials rule is applied.
func TestMeetingMaterials_KnownGapComments(t *testing.T) {
	for file, want := range map[string]int{
		"meeting_material_access.go": 1,
		"meeting.go":                 2,
		"meeting_material.go":        3,
		"meeting_attachment.go":      1,
		"people_visibility.go":       1,
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if n := strings.Count(string(src), "// Known gap: "); n < want {
			t.Errorf("%s: want the Known gap marker at least %d times, found %d", file, want, n)
		}
	}
}
