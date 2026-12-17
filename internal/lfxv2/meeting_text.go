// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package lfxv2 provides client utilities for interacting with LFX v2 APIs, including OAuth2 token exchange.
package lfxv2

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// meetingTextMaxBody bounds how much of a text route's answer is read. A page
// is at most the service's maximum limit of characters, each at most four
// bytes in UTF-8, plus its JSON framing; this leaves ample room above that.
const meetingTextMaxBody = 16 << 20

// meetingTextMaxErrorBody bounds how much of an error answer is read, and
// meetingTextMaxMessage how many characters of its message are kept: the
// service's messages are one short sentence, and the message reaches the
// caller.
const (
	meetingTextMaxErrorBody = 4 << 10
	meetingTextMaxMessage   = 300
)

// MeetingTextClient reads a past meeting's transcript and an attachment's
// text from the meeting service's text routes. It is written by hand, as the
// access-check client is, so that reading these routes needs no newer
// meeting-service module than the one the other meeting tools use. Its HTTP
// client is the one the generated clients use, which adds the caller's
// exchanged token.
type MeetingTextClient struct {
	apiURL     string
	httpClient *http.Client
}

// MeetingTranscriptTurn is one speaker turn of a transcript page.
type MeetingTranscriptTurn struct {
	Session int    `json:"session"`
	Offset  string `json:"offset"`
	Speaker string `json:"speaker"`
	Text    string `json:"text"`
}

// MeetingTranscriptPage is the meeting service's answer to
// GET /itx/past_meetings/{past_meeting_id}/transcript.
type MeetingTranscriptPage struct {
	MeetingAndOccurrenceID string                  `json:"meeting_and_occurrence_id"`
	TotalTurns             int                     `json:"total_turns"`
	Offset                 int                     `json:"offset"`
	NextOffset             *int                    `json:"next_offset"`
	Truncated              bool                    `json:"truncated"`
	Speakers               []string                `json:"speakers"`
	Turns                  []MeetingTranscriptTurn `json:"turns"`
}

// MeetingAttachmentTextPage is the meeting service's answer to the two
// attachment text routes.
type MeetingAttachmentTextPage struct {
	AttachmentID    string `json:"attachment_id"`
	Name            string `json:"name"`
	FileContentType string `json:"file_content_type"`
	PageCount       *int   `json:"page_count"`
	TotalChars      int    `json:"total_chars"`
	Offset          int    `json:"offset"`
	NextOffset      *int   `json:"next_offset"`
	Truncated       bool   `json:"truncated"`
	Text            string `json:"text"`
}

// MeetingTextError is a text route's answer other than 200: its status and
// the message of its error body, empty when the body carries none (a gateway
// refusal, or a route not yet deployed).
type MeetingTextError struct {
	Status  int
	Message string
}

func (e *MeetingTextError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("meeting service text route returned status %d", e.Status)
	}
	return fmt.Sprintf("meeting service text route returned status %d: %s", e.Status, e.Message)
}

// NewMeetingTextClient returns a client for the meeting service's text routes
// at apiURL, the LFX API's root (the meeting service's paths have no prefix).
func NewMeetingTextClient(apiURL string, httpClient *http.Client) *MeetingTextClient {
	return &MeetingTextClient{apiURL: strings.TrimSuffix(apiURL, "/"), httpClient: httpClient}
}

// PastMeetingTranscript reads one page of a past meeting's transcript. A
// limit of 0 leaves the page size to the service.
func (c *MeetingTextClient) PastMeetingTranscript(ctx context.Context, pastMeetingID string, offset, limit int) (*MeetingTranscriptPage, error) {
	path := "/itx/past_meetings/" + url.PathEscape(pastMeetingID) + "/transcript"
	var page MeetingTranscriptPage
	if err := c.get(ctx, path, offset, limit, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// AttachmentText reads one page of an attachment's text: a past meeting's
// attachment when past is true (parentID is its meeting_and_occurrence_id),
// otherwise a meeting's (parentID is its meeting_id). A limit of 0 leaves the
// page size to the service.
func (c *MeetingTextClient) AttachmentText(ctx context.Context, past bool, parentID, attachmentID string, offset, limit int) (*MeetingAttachmentTextPage, error) {
	parent := "/itx/meetings/"
	if past {
		parent = "/itx/past_meetings/"
	}
	path := parent + url.PathEscape(parentID) + "/attachments/" + url.PathEscape(attachmentID) + "/text"
	var page MeetingAttachmentTextPage
	if err := c.get(ctx, path, offset, limit, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// get calls a text route and decodes its 200 answer into out, or returns a
// *MeetingTextError for any other status.
func (c *MeetingTextClient) get(ctx context.Context, path string, offset, limit int, out any) error {
	query := url.Values{}
	query.Set("v", "1")
	query.Set("offset", strconv.Itoa(offset))
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiURL+path+"?"+query.Encode(), nil)
	if err != nil {
		return fmt.Errorf("failed to create meeting text request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("meeting text request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // Response body close errors are not actionable after reading.

	if resp.StatusCode != http.StatusOK {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, meetingTextMaxErrorBody))
		if readErr != nil {
			return &MeetingTextError{Status: resp.StatusCode}
		}
		var errBody struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &errBody) != nil {
			// Not the service's JSON error (a gateway page, or a body cut
			// at the limit): no message to show.
			return &MeetingTextError{Status: resp.StatusCode}
		}
		return &MeetingTextError{Status: resp.StatusCode, Message: cleanServiceMessage(errBody.Message)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, meetingTextMaxBody+1))
	if err != nil {
		return fmt.Errorf("failed to read meeting text response: %w", err)
	}
	if len(body) > meetingTextMaxBody {
		return fmt.Errorf("meeting text response exceeds %d bytes", meetingTextMaxBody)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("failed to parse meeting text response: %w", err)
	}
	return nil
}

// cleanServiceMessage keeps a service error message fit to show: control
// characters become spaces, runs of spaces one, and it is cut at
// meetingTextMaxMessage characters.
func cleanServiceMessage(msg string) string {
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	msg = strings.Join(strings.Fields(msg), " ")
	if runes := []rune(msg); len(runes) > meetingTextMaxMessage {
		msg = string(runes[:meetingTextMaxMessage]) + "..."
	}
	return msg
}
