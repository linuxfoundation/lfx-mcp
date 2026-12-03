// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the platform message bus
// (NATS request/reply). See conn.go.
//
// This file holds everything of the v1 sync helper's subject: the lookup of
// the e-mail address a person chose for meeting invitations, which is stored
// in LFX v1. It is an interim: the subject, MeetingInviteEmail and what
// get_lf_account shows of it are removed when the preference has a v2 store
// (linuxfoundation/lfx-self-serve-ops#2128).
package authsvc

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// subjectMeetingEmailByUsername is the v1 sync helper's lookup of a person's
// meeting-invite address by LF username. Its owner is
// github.com/linuxfoundation/lfx-v1-sync-helper: the subject is
// lookupUserMeetingEmailByUsernameSubject in cmd/lfx-v1-sync-helper/main.go
// and it is served by cmd/lfx-v1-sync-helper/lookup_handler.go. The constant
// is restated here because the owner declares it unexported in a main
// package, so it cannot be imported.
const subjectMeetingEmailByUsername = "lfx.lookup_v1_user_meeting_email.by_username"

// The replies of the meeting-invite lookup that are not an address. The
// reply is plain text, not the auth service's JSON envelope. A failure
// starts with replyErrorPrefix; this server tells two of the codes apart and
// reads every other one as a failure of the helper.
const (
	replyErrorPrefix   = "error: "
	replyNoV1User      = "error: user_not_found"
	replyAmbiguousUser = "error: ambiguous_user"
)

// maxMeetingEmailBytes is the longest reply read as an address.
const maxMeetingEmailBytes = 320

// ErrNoV1User is the answer "no live LFX v1 user has this LF username": the
// v1 sync helper replied exactly "error: user_not_found".
var ErrNoV1User = errors.New("no v1 user has this LF username")

// MeetingInviteEmail returns the e-mail address the person with this LF
// username chose for meeting invitations, as LFX v1 stores it, and "" when a
// v1 user has the username and no such preference. It returns ErrNoV1User
// when no live v1 user has the username, and a *LookupError for every other
// outcome. It makes one request, whose payload is the username as plain
// text, and never retries. No token is sent: the caller authorizes.
func (c *Client) MeetingInviteEmail(ctx context.Context, username string) (string, error) {
	const subject = subjectMeetingEmailByUsername
	reply, err := c.send(ctx, subjectMeetingEmailByUsername, []byte(username))
	if err != nil {
		return "", err
	}
	text := string(reply)
	switch {
	case text == replyNoV1User:
		return "", ErrNoV1User
	case text == replyAmbiguousUser:
		return "", &LookupError{Subject: subject, Reason: ReasonAmbiguous}
	case strings.HasPrefix(text, replyErrorPrefix):
		// The text after the prefix is the helper's own and is never kept.
		return "", &LookupError{Subject: subject, Reason: ReasonService}
	case text == "":
		return "", nil
	case !isStoredAddress(text):
		return "", &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	return text, nil
}

// isStoredAddress reports whether a reply can be passed on as an address. It
// is data from a database, so it is held to a form and not to a meaning:
// valid UTF-8 of at most 320 bytes with no control character and no line
// break.
func isStoredAddress(text string) bool {
	if !utf8.ValidString(text) || len(text) > maxMeetingEmailBytes {
		return false
	}
	return !strings.ContainsFunc(text, func(r rune) bool {
		// The line and paragraph separators break a line and are not
		// control characters.
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})
}
