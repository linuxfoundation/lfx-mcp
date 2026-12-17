// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"errors"

	"github.com/linuxfoundation/lfx-mcp/internal/lfxv2"
)

// meetingServiceMaterialText reads material text through the meeting
// service's text routes, with the clients the meeting tools are configured
// with.
type meetingServiceMaterialText struct{}

// textClient returns the configured meeting text client.
func (meetingServiceMaterialText) textClient() (*lfxv2.MeetingTextClient, error) {
	if meetingConfig == nil || meetingConfig.Clients == nil || meetingConfig.Clients.MeetingText == nil {
		return nil, errMaterialTextUnavailable
	}
	return meetingConfig.Clients.MeetingText, nil
}

// PastMeetingTranscript reads one page of a past meeting's transcript.
func (m meetingServiceMaterialText) PastMeetingTranscript(ctx context.Context, pastMeetingID string, offset, limit int) (*transcriptPage, error) {
	client, err := m.textClient()
	if err != nil {
		return nil, err
	}
	page, err := client.PastMeetingTranscript(ctx, pastMeetingID, offset, limit)
	if err != nil {
		return nil, asMaterialReadError(err)
	}
	turns := make([]transcriptTurn, 0, len(page.Turns))
	for _, t := range page.Turns {
		turns = append(turns, transcriptTurn{Session: t.Session, Offset: t.Offset, Speaker: t.Speaker, Text: t.Text})
	}
	return &transcriptPage{
		TotalTurns: page.TotalTurns,
		Offset:     page.Offset,
		NextOffset: page.NextOffset,
		Truncated:  page.Truncated,
		Speakers:   page.Speakers,
		Turns:      turns,
	}, nil
}

// AttachmentText reads one page of a file attachment's text.
func (m meetingServiceMaterialText) AttachmentText(ctx context.Context, past bool, parentID, attachmentID string, offset, limit int) (*attachmentTextPage, error) {
	client, err := m.textClient()
	if err != nil {
		return nil, err
	}
	page, err := client.AttachmentText(ctx, past, parentID, attachmentID, offset, limit)
	if err != nil {
		return nil, asMaterialReadError(err)
	}
	return &attachmentTextPage{
		Name:            page.Name,
		FileContentType: page.FileContentType,
		PageCount:       page.PageCount,
		TotalChars:      page.TotalChars,
		Offset:          page.Offset,
		NextOffset:      page.NextOffset,
		Truncated:       page.Truncated,
		Text:            page.Text,
	}, nil
}

// asMaterialReadError turns a text route's status answer into the
// *materialReadError the tool renders. Any other error (a transport failure)
// is returned unchanged.
func asMaterialReadError(err error) error {
	var routeErr *lfxv2.MeetingTextError
	if errors.As(err, &routeErr) {
		return &materialReadError{Status: routeErr.Status, Message: routeErr.Message}
	}
	return err
}
