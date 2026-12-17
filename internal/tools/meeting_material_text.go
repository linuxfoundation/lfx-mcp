// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// transcriptTurn is one speaker turn of a transcript page, as the meeting
// service returns it.
type transcriptTurn struct {
	Session int
	Offset  string
	Speaker string
	Text    string
}

// transcriptPage is one page of a past meeting's transcript.
type transcriptPage struct {
	TotalTurns int
	Offset     int
	NextOffset *int
	Truncated  bool
	Speakers   []string
	Turns      []transcriptTurn
}

// attachmentTextPage is one page of a file attachment's text.
type attachmentTextPage struct {
	Name            string
	FileContentType string
	PageCount       *int
	TotalChars      int
	Offset          int
	NextOffset      *int
	Truncated       bool
	Text            string
}

// materialTextSource reads material text from the meeting service, with the
// caller's token on ctx. A failure the service explains (no transcript, a
// file type it cannot read, a file no longer stored, a retry) comes back as a
// *materialReadError carrying the service's own message.
type materialTextSource interface {
	PastMeetingTranscript(ctx context.Context, pastMeetingID string, offset, limit int) (*transcriptPage, error)
	AttachmentText(ctx context.Context, past bool, parentID, attachmentID string, offset, limit int) (*attachmentTextPage, error)
}

// materialText is the source read_meeting_material reads through. Tests
// replace it.
var materialText materialTextSource = meetingServiceMaterialText{}

// errMaterialTextUnavailable is returned when no meeting-service client is
// configured.
var errMaterialTextUnavailable = errors.New("meeting service client not configured")

// materialReadError is a failure the meeting service explained: its HTTP
// status and its message, which is shown to the caller as written.
type materialReadError struct {
	Status  int
	Message string
}

func (e *materialReadError) Error() string {
	return fmt.Sprintf("meeting service answered %d: %s", e.Status, e.Message)
}

// Text is what the caller is told: the service's own message where it gave
// one. A 401 is the shared unauthorized message, as for every upstream call;
// a 403 or a 404 with no message (a gateway refusal) is the shared access
// message; a 503 with none says the read can be retried.
func (e *materialReadError) Text() string {
	msg := strings.TrimSpace(e.Message)
	switch {
	case e.Status == http.StatusUnauthorized:
		return unauthorizedMessage
	case msg == "" && (e.Status == http.StatusForbidden || e.Status == http.StatusNotFound):
		return accessDeniedMessage
	case msg == "" && e.Status == http.StatusServiceUnavailable:
		return "the material could not be retrieved; please retry."
	case msg == "":
		return fmt.Sprintf("the meeting service could not read this material (HTTP %d).", e.Status)
	}
	return msg
}

// endOrNext renders the paging part of a header line.
func endOrNext(next *int) string {
	if next == nil {
		return "end of text"
	}
	return fmt.Sprintf("next_offset %d", *next)
}

// renderTranscriptPage renders a transcript page as one header line, then one
// "[HH:MM:SS] Speaker: text" line per turn. A turn with no speaker is shown
// without one.
func renderTranscriptPage(p *transcriptPage) string {
	var b strings.Builder
	shown := len(p.Turns)
	fmt.Fprintf(&b, "Transcript: turns %d-%d of %d; %s", p.Offset, p.Offset+shown, p.TotalTurns, endOrNext(p.NextOffset))
	if len(p.Speakers) > 0 {
		speakers := make([]string, 0, len(p.Speakers))
		for _, s := range p.Speakers {
			speakers = append(speakers, oneLine(s))
		}
		b.WriteString("; speakers: " + strings.Join(speakers, ", "))
	}
	if p.Truncated {
		b.WriteString("; the transcript file was cut at the service's size limit")
	}
	b.WriteString("\n")
	for _, t := range p.Turns {
		// One line per turn: a speaker name never breaks it.
		t.Speaker = oneLine(t.Speaker)
		if t.Speaker == "" {
			fmt.Fprintf(&b, "\n[%s] %s", t.Offset, t.Text)
			continue
		}
		fmt.Fprintf(&b, "\n[%s] %s: %s", t.Offset, t.Speaker, t.Text)
	}
	return b.String()
}

// renderAttachmentTextPage renders a page of a file's text as one header line
// and the text.
func renderAttachmentTextPage(p *attachmentTextPage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "File: %s", oneLine(p.Name))
	if ct := oneLine(p.FileContentType); ct != "" {
		b.WriteString(" (" + ct + ")")
	}
	if p.PageCount != nil {
		fmt.Fprintf(&b, "; %d pages or slides", *p.PageCount)
	}
	shown := len([]rune(p.Text))
	fmt.Fprintf(&b, "; characters %d-%d of %d; %s", p.Offset, p.Offset+shown, p.TotalChars, endOrNext(p.NextOffset))
	if p.Truncated {
		b.WriteString("; the text was cut at the service's size limit")
	}
	b.WriteString("\n\n")
	b.WriteString(p.Text)
	return b.String()
}

// oneLine collapses s's whitespace, line breaks included, to single spaces,
// so a name from a record never breaks a header or a turn line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
