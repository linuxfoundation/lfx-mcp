// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
//
// This file holds the rule for the materials of a meeting set to "Invited
// guests only": its recording, transcript, AI summary and attachments.
package tools

import (
	"context"
	"sort"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
	meetingservice "github.com/linuxfoundation/lfx-v2-meeting-service/gen/meeting_service"
	querysvc "github.com/linuxfoundation/lfx-v2-query-service/gen/query_svc"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// Known gap: the meeting tools show the materials (recording, transcript, AI
// summary and attachments) of a meeting set to "Invited guests only"
// (restricted) only to a caller with full access to that meeting, and no
// material of a meeting whose record the caller cannot read (LFX Self Serve
// shows the materials of a meeting only to a caller with full access to it).
// withheldPastMeetings, pastMeetingMaterialsWithheld and
// meetingMaterialsWithheld apply the rule.
// LFX Self Serve applies it in its own code: hasMeetingFullAccess in
// packages/shared/src/utils/meeting-details.utils.ts, and on its server
// checkPastMeetingAccess in apps/lfx-one/src/server/helpers/meeting.helper.ts.
// Remove these functions, and the places marked with this comment that call
// them, when the meeting service applies the setting to the materials.
//
// The rule only narrows: a meeting that the caller can read and that is not
// restricted, public or private, is untouched (Self Serve's full-access rule
// also covers private meetings the caller can read; this rule does not), a
// caller with full view is shown everything and nothing is checked, and a
// meeting whose record the caller cannot read, an index lag included, is
// treated as one the caller is not shown.

// pastMeetingMaterialsWithheld returns the past meetings, among docs (keyed by
// meeting_and_occurrence_id), whose materials the caller is not shown: those
// set to "Invited guests only" that the caller has no full access to. Full
// access is LFX Self Serve's (checkPastMeetingAccess): an organizer; a host,
// invitee or attendee of the past meeting; a member of one of its committees;
// or registered for its meeting, matched on the e-mail or the username as
// LFX Self Serve matches them (callerRegistrantMeetings). The relations go in
// one access-check batch, and the registrant query runs only for the past
// meetings no relation admits.
func pastMeetingMaterialsWithheld(ctx context.Context, clients *lfxv2.Clients, tokenInfo *auth.TokenInfo, docs map[string]pastMeetingAccessDoc) (map[string]bool, error) {
	withheld := make(map[string]bool)
	if HasFullView(ctx) {
		return withheld, nil
	}
	var ids []string
	for id, doc := range docs {
		if doc.restricted {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return withheld, nil
	}
	sort.Strings(ids)
	var reqs []string
	for _, id := range ids {
		reqs = append(reqs,
			"v1_past_meeting:"+id+"#organizer",
			"v1_past_meeting:"+id+"#host",
			"v1_past_meeting:"+id+"#invitee",
			"v1_past_meeting:"+id+"#attendee",
		)
		for _, c := range docs[id].committees {
			reqs = append(reqs, "committee:"+c+"#member")
		}
	}
	relations, err := clients.CheckRelations(ctx, reqs)
	if err != nil {
		return nil, err
	}
	var remaining, seriesIDs []string
	for _, id := range ids {
		if relations["v1_past_meeting:"+id+"#organizer"] ||
			relations["v1_past_meeting:"+id+"#host"] ||
			relations["v1_past_meeting:"+id+"#invitee"] ||
			relations["v1_past_meeting:"+id+"#attendee"] ||
			anyCommitteeMember(relations, docs[id].committees) {
			continue
		}
		remaining = append(remaining, id)
		if m := docs[id].meetingID; m != "" {
			seriesIDs = append(seriesIDs, m)
		}
	}
	if len(remaining) == 0 {
		return withheld, nil
	}
	registered := map[string]bool{}
	if len(seriesIDs) > 0 {
		registered, err = callerRegistrantMeetings(ctx, clients, tokenInfo, dedupeStrings(seriesIDs))
		if err != nil {
			return nil, err
		}
	}
	for _, id := range remaining {
		if m := docs[id].meetingID; m == "" || !registered[m] {
			withheld[id] = true
		}
	}
	return withheld, nil
}

// withheldPastMeetings reads the past-meeting records of ids, as the caller,
// and returns those whose materials the caller is not shown: those whose
// record the caller cannot read, and those pastMeetingMaterialsWithheld
// withholds. A caller with full view, or no ids, makes no upstream call.
func withheldPastMeetings(ctx context.Context, clients *lfxv2.Clients, tokenInfo *auth.TokenInfo, ids []string) (map[string]bool, error) {
	ids = dedupeStrings(ids)
	if HasFullView(ctx) || len(ids) == 0 {
		return map[string]bool{}, nil
	}
	docs, err := pastMeetingAccessDocs(ctx, clients, ids, nil)
	if err != nil {
		return nil, err
	}
	withheld, err := pastMeetingMaterialsWithheld(ctx, clients, tokenInfo, docs)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := docs[id]; !ok {
			withheld[id] = true
		}
	}
	return withheld, nil
}

// pastMeetingDocFromRecord is the access doc of a past meeting read from the
// meeting service, with the fields the materials rule needs.
func pastMeetingDocFromRecord(m *meetingservice.ITXPastZoomMeeting) pastMeetingAccessDoc {
	var doc pastMeetingAccessDoc
	if m == nil {
		return doc
	}
	if m.Restricted != nil {
		doc.restricted = *m.Restricted
	}
	if m.Visibility != nil {
		doc.public = *m.Visibility == "public" && !doc.restricted
	}
	if m.MeetingID != nil {
		doc.meetingID = *m.MeetingID
	}
	for _, c := range m.Committees {
		if c != nil && c.UID != nil && *c.UID != "" {
			doc.committees = append(doc.committees, *c.UID)
		}
	}
	doc.committees = dedupeStrings(doc.committees)
	return doc
}

// meetingMaterialsWithheld returns the meetings, among meetingIDs, whose
// attachments the caller is not shown: those whose record the caller cannot
// read, and those set to "Invited guests only" that the caller has no full
// access to. For an upcoming meeting LFX Self Serve's full access is an
// organizer or a registrant (registrantViews). The meeting records are read
// as the caller; a caller with full view, or no ids, makes no upstream call.
func meetingMaterialsWithheld(ctx context.Context, clients *lfxv2.Clients, tokenInfo *auth.TokenInfo, meetingIDs []string) (map[string]bool, error) {
	withheld := make(map[string]bool)
	ids := dedupeStrings(meetingIDs)
	if HasFullView(ctx) || len(ids) == 0 {
		return withheld, nil
	}
	readable, restricted, err := meetingRecordStates(ctx, clients, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !readable[id] {
			withheld[id] = true
		}
	}
	if len(restricted) == 0 {
		return withheld, nil
	}
	views, err := registrantViews(ctx, clients, tokenInfo, restricted)
	if err != nil {
		return nil, err
	}
	for _, id := range restricted {
		if views[id] == registrantHidden {
			withheld[id] = true
		}
	}
	return withheld, nil
}

// meetingRecordStates reads the v1_meeting records of ids, as the caller, by
// their meeting_id tag in chunks of peopleFilterChunk, and returns which of
// them the caller can read and the ids of those set to "Invited guests only".
func meetingRecordStates(ctx context.Context, clients *lfxv2.Clients, ids []string) (map[string]bool, []string, error) {
	resourceType := meetingResourceType
	readable := make(map[string]bool)
	var restricted []string
	for _, chunk := range chunkStrings(ids, peopleFilterChunk) {
		tags := make([]string, 0, len(chunk))
		for _, id := range chunk {
			tags = append(tags, meetingIDTagPrefix+id)
		}
		var pageToken *string
		for pages := 0; ; pages++ {
			if pages >= peopleLookupMaxPages {
				return nil, nil, errPeopleVisibilityCap
			}
			result, err := clients.QuerySvc.QueryResources(ctx, &querysvc.QueryResourcesPayload{
				Version:   "1",
				Type:      &resourceType,
				Tags:      tags,
				PageSize:  peopleLookupPageSize,
				Sort:      "name_asc",
				PageToken: pageToken,
			})
			if err != nil {
				return nil, nil, err
			}
			for _, r := range result.Resources {
				data := resourceData(r)
				id := dataString(data, "id")
				if id == "" {
					continue
				}
				readable[id] = true
				if isRestricted, _ := data["restricted"].(bool); isRestricted {
					restricted = append(restricted, id)
				}
			}
			if !hasPageToken(result.PageToken) {
				break
			}
			pageToken = result.PageToken
		}
	}
	return readable, dedupeStrings(restricted), nil
}

// dropWithheldResources returns resources without those whose parent id, in
// the data field named, is withheld or missing: a record without its parent
// id cannot be decided, so it is not shown. The meeting service's indexer
// contract (docs/indexer-contract.md) publishes the parent id on every
// summary and attachment, and does not index a past meeting's attachment
// without its parent, so a missing id is not expected. Order is kept. It runs only for a
// caller without full view.
func dropWithheldResources(resources []*querysvc.Resource, field string, withheld map[string]bool) []*querysvc.Resource {
	out := resources[:0:0]
	for _, r := range resources {
		if id := dataString(resourceData(r), field); id == "" || withheld[id] {
			continue
		}
		out = append(out, r)
	}
	return out
}
