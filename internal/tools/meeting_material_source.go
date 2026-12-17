// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
)

// meetingServiceMaterialText reads material text through the meeting
// service's generated client.
//
// TODO(gh-7293): wire GetItxPastMeetingTranscript and the two attachment text
// methods once go.mod points at a meeting-service version that has them. This
// placeholder must not reach review.
type meetingServiceMaterialText struct{}

// PastMeetingTranscript reads one page of a past meeting's transcript.
func (meetingServiceMaterialText) PastMeetingTranscript(_ context.Context, _ string, _, _ int) (*transcriptPage, error) {
	return nil, errMaterialTextUnavailable
}

// AttachmentText reads one page of a file attachment's text.
func (meetingServiceMaterialText) AttachmentText(_ context.Context, _ bool, _, _ string, _, _ int) (*attachmentTextPage, error) {
	return nil, errMaterialTextUnavailable
}
