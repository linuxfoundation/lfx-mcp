// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
)

// meetingEmailAccount is the account the meeting-invite cases read: the auth
// service knows it under the username jdoe, which is not the argument the
// caller gives.
var meetingEmailAccount = authsvc.UserAccount{
	Username: "jdoe",
	Name:     "Jo Doe",
	Emails:   []authsvc.UserAccountEmail{{Email: "jdoe@example.org", Primary: true, Verified: true}},
	Logins:   []authsvc.UserAccountLogin{{Provider: "github", Handle: "jdoe-gh"}},
}

// The account above as the tool returns it, up to its meeting-invite block.
const meetingEmailAccountJSON = `{"status":"found","username":"jdoe","name":"Jo Doe",` +
	`"emails":[{"email":"jdoe@example.org","primary":true,"verified":true}],` +
	`"logins":[{"provider":"github","handle":"jdoe-gh"}],"meeting_invite_email":`

// meetingEmailFailure is a meeting-invite lookup that could not be
// completed, as internal/authsvc returns it.
func meetingEmailFailure(reason string, transport error) error {
	return &authsvc.LookupError{Subject: "test.meeting_email.by_username", Reason: reason, Err: transport}
}

// lfAccountLogRecords returns the INFO and the ERROR records of a JSON log,
// without their time, level and message.
func lfAccountLogRecords(t *testing.T, logs string) (info, failures []map[string]any) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %s", line)
		}
		level, msg := record["level"], record["msg"]
		for _, key := range []string{"time", "level", "msg"} {
			delete(record, key)
		}
		switch {
		case level == "INFO" && msg == lfAccountUseMessage:
			info = append(info, record)
		case level == "ERROR" && msg == "LF account lookup failed":
			failures = append(failures, record)
		default:
			t.Errorf("unexpected log record: %s", line)
		}
	}
	return info, failures
}

// TestGetLFAccount_MeetingInviteEmail pins the meeting_invite_email block of
// a found account (T-1 to T-5, T-8, T-9). The tool asks once, with the
// username of the auth service's reply and never the caller's argument. The
// answer is one of four statuses, each with its note; only "set" carries an
// address. The account is returned whatever the lookup does: a lookup that
// could not be completed is the status "unavailable", one ERROR record with
// the subject and the reason, and meeting_email_failed in the use record,
// never a tool error and never "no account". Nothing is looked up for an
// account that was not found, for an account read that failed, or for an
// account with no username; the last is a malformed account, and writes one
// ERROR record with the reason empty_username and nothing else. The block
// is a found account's alone: no other result has the key. No log record
// holds the argument, the username, the address or the status.
func TestGetLFAccount_MeetingInviteEmail(t *testing.T) {
	const (
		argument    = "JDoe"
		set         = `{"status":"set","email":"person@example.org","note":"` + wantLFAccountMeetingEmailSetNote + `"}}`
		notSet      = `{"status":"not_set","note":"` + wantLFAccountMeetingEmailNotSetNote + `"}}`
		noV1User    = `{"status":"no_v1_user","note":"` + wantLFAccountMeetingEmailNoV1UserNote + `"}}`
		unavailable = `{"status":"unavailable","note":"` + wantLFAccountMeetingEmailUnavailableNote + `"}}`
	)
	read := lfAccountLookupCall{Kind: "username", Value: argument}
	asked := []lfAccountLookupCall{read, {Kind: "meeting", Value: "jdoe"}}
	found := func(failed bool) map[string]any {
		return map[string]any{"tool": "get_lf_account", "outcome": "found", "meeting_email_failed": failed}
	}
	failure := func(reason string) map[string]any {
		return map[string]any{"subject": "test.meeting_email.by_username", "reason": reason}
	}

	type testCase struct {
		name        string
		account     *authsvc.UserAccount // the account read's answer; nil: no account
		readErr     error
		email       string
		meetingErr  error
		want        lfAccountCall
		wantCalls   []lfAccountLookupCall
		wantUse     map[string]any
		wantFailure map[string]any // the one ERROR record; nil: none
	}
	cases := []testCase{
		{name: "T-1 set", account: &meetingEmailAccount, email: "person@example.org",
			want: lfAccountCall{json: meetingEmailAccountJSON + set}, wantCalls: asked, wantUse: found(false)},
		{name: "T-2 not set", account: &meetingEmailAccount,
			want: lfAccountCall{json: meetingEmailAccountJSON + notSet}, wantCalls: asked, wantUse: found(false)},
		{name: "T-3 no v1 user", account: &meetingEmailAccount, meetingErr: authsvc.ErrNoV1User,
			want: lfAccountCall{json: meetingEmailAccountJSON + noV1User}, wantCalls: asked, wantUse: found(false)},

		{name: "T-5 no account",
			want:      lfAccountCall{json: `{"status":"no_account","message":"` + wantLFAccountNoAccount + `"}`},
			wantCalls: []lfAccountLookupCall{read}, wantUse: map[string]any{"tool": "get_lf_account", "outcome": "no_account"}},
		{name: "T-5 the account read fails", readErr: &authsvc.LookupError{Subject: "test.user_account.read", Reason: authsvc.ReasonTimeout},
			want:      lfAccountCall{err: wantLFAccountFailed},
			wantCalls: []lfAccountLookupCall{read}, wantUse: map[string]any{"tool": "get_lf_account", "outcome": "failed"},
			wantFailure: map[string]any{"subject": "test.user_account.read", "reason": "timeout"}},

		{name: "T-9 an account with no username", account: &authsvc.UserAccount{Name: "Jo Doe", Emails: meetingEmailAccount.Emails},
			want: lfAccountCall{json: `{"status":"found","name":"Jo Doe","emails":[{"email":"jdoe@example.org","primary":true,"verified":true}],"logins":[],` +
				`"meeting_invite_email":` + unavailable},
			wantCalls: []lfAccountLookupCall{read}, wantUse: found(true),
			wantFailure: map[string]any{"reason": "empty_username"}},
	}
	for _, reason := range []string{"timeout", "service_error", "ambiguous_user", "malformed_reply"} {
		cases = append(cases, testCase{name: "T-4 unavailable: " + reason, account: &meetingEmailAccount,
			email: "person@example.org", meetingErr: meetingEmailFailure(reason, nil),
			want: lfAccountCall{json: meetingEmailAccountJSON + unavailable}, wantCalls: asked, wantUse: found(true), wantFailure: failure(reason)})
	}
	cases = append(cases,
		testCase{name: "T-4 unavailable: bus_error, with the transport's text", account: &meetingEmailAccount,
			meetingErr: meetingEmailFailure("bus_error", errors.New("nats: no responders available for request")),
			want:       lfAccountCall{json: meetingEmailAccountJSON + unavailable}, wantCalls: asked, wantUse: found(true),
			wantFailure: map[string]any{"subject": "test.meeting_email.by_username", "reason": "bus_error",
				"error": "nats: no responders available for request"}},
		testCase{name: "T-4 unavailable: an error of an unknown kind", account: &meetingEmailAccount,
			meetingErr: errors.New("unexpected: jdoe person@example.org"),
			want:       lfAccountCall{json: meetingEmailAccountJSON + unavailable}, wantCalls: asked, wantUse: found(true),
			wantFailure: map[string]any{"reason": "unknown"}},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := &fakeLFAccountLookup{
				byUsername:    map[string]authsvc.UserAccount{},
				meetingEmails: map[string]string{"jdoe": tc.email},
				fail:          map[string]error{},
			}
			if tc.account != nil {
				lookup.byUsername[argument] = *tc.account
			}
			if tc.readErr != nil {
				lookup.fail["username "+argument] = tc.readErr
			}
			if tc.meetingErr != nil {
				lookup.fail["meeting jdoe"] = tc.meetingErr
			}
			setupLFAccountTest(t, lookup)
			var logs bytes.Buffer
			ctx := WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

			if got := callGetLFAccount(ctx, t, argument); got != tc.want {
				t.Errorf("result:\n got %+v\nwant %+v", got, tc.want)
			} else if got.json != "" {
				var keys map[string]json.RawMessage
				if err := json.Unmarshal([]byte(got.json), &keys); err != nil {
					t.Fatalf("the result is not a JSON object: %s", got.json)
				}
				if _, has := keys["meeting_invite_email"]; has != (tc.wantUse["outcome"] == "found") {
					t.Errorf("a found account, and no other result, has the meeting_invite_email key: %s", got.json)
				}
			}
			if !reflect.DeepEqual(lookup.calls, tc.wantCalls) {
				t.Errorf("lookups:\n got %v\nwant %v", lookup.calls, tc.wantCalls)
			}

			use, failures := lfAccountLogRecords(t, logs.String())
			if len(use) != 1 || !reflect.DeepEqual(use[0], tc.wantUse) {
				t.Errorf("use record:\n got %v\nwant %v", use, tc.wantUse)
			}
			var wantFailures []map[string]any
			if tc.wantFailure != nil {
				wantFailures = []map[string]any{tc.wantFailure}
			}
			if !reflect.DeepEqual(failures, wantFailures) {
				t.Errorf("ERROR records:\n got %v\nwant %v", failures, wantFailures)
			}
			for _, data := range []string{
				"jdoe", "JDoe", "Jo Doe", "example.org", "person",
				`"set"`, "not_set", "no_v1_user", `"unavailable"`,
			} {
				if strings.Contains(logs.String(), data) {
					t.Errorf("%q must not appear in a log record:\n%s", data, logs.String())
				}
			}
		})
	}

	// The zero result, which goes with every tool error, has no block either.
	if zero, err := json.Marshal(lfAccountResult{}); err != nil || strings.Contains(string(zero), "meeting_invite_email") {
		t.Errorf("the zero result must have no meeting_invite_email key: %s (%v)", zero, err)
	}
}

// TestGetLFAccount_MeetingInviteEmailTexts pins T-6: the four statuses with
// their notes and the description, by value, and that the description is
// the one the tool lists.
func TestGetLFAccount_MeetingInviteEmailTexts(t *testing.T) {
	for _, tc := range []struct{ name, got, want string }{
		{"status set", lfAccountMeetingEmailSet, "set"},
		{"status not_set", lfAccountMeetingEmailNotSet, "not_set"},
		{"status no_v1_user", lfAccountMeetingEmailNoV1User, "no_v1_user"},
		{"status unavailable", lfAccountMeetingEmailUnavailable, "unavailable"},
		{"set", lfAccountMeetingEmailSetNote, "The address the person chose for meeting invitations, as stored in LFX v1. It is not verified and need not be one of the e-mails listed above."},
		{"not_set", lfAccountMeetingEmailNotSetNote, "No meeting-invite address is stored in LFX v1 for this person."},
		{"no_v1_user", lfAccountMeetingEmailNoV1UserNote, "No LFX v1 user was found for this LF username, so no meeting-invite address could be looked up."},
		{"unavailable", lfAccountMeetingEmailUnavailableNote, "The meeting-invite address could not be read. This says nothing about whether one is set. Try again later."},
		{"description", getLFAccountDescription, "Retrieve step: get one LF account (LFID) live by its exact LF username: the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username), the organization, job title and country from the person's profile (self-entered, not verified), whether an administrator blocked the account, whether sign-in is blocked after failed attempts (from at least one address; absent when not known), and the address chosen for meeting invitations. If you have a name or an e-mail address and not the username, find it first with search_lf_accounts."},
	} {
		if tc.got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, tc.got, tc.want)
		}
	}
	if tool := listRegisteredTool(t, "get_lf_account", RegisterGetLFAccount); tool.Description != getLFAccountDescription {
		t.Errorf("get_lf_account lists another description: %q", tool.Description)
	}
}
