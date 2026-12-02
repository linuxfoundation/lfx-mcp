// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the platform message bus
// (NATS request/reply). See conn.go.
package authsvc

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

// meetingEmailBus answers the meeting-invite lookup with reply and every
// other subject as knownAccountBus does.
func meetingEmailBus(reply func() ([]byte, error)) *fakeBus {
	return knownAccountBus(map[string]func() ([]byte, error){subjectMeetingEmailByUsername: reply})
}

// TestMeetingInviteEmail_Request pins C-1, what the meeting-invite lookup
// sends: one request on the v1 sync helper's subject, by value, whose
// payload is exactly the bytes of the username and not JSON, with the
// traceparent header and no other, under a context with a deadline.
func TestMeetingInviteEmail_Request(t *testing.T) {
	const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	bus := meetingEmailBus(reply("person@example.org"))
	client := &Client{bus: bus, traceparent: func(context.Context) string { return traceparent }}

	if _, err := client.MeetingInviteEmail(context.Background(), "jdoe"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []busRequest{{Subject: "lfx.lookup_v1_user_meeting_email.by_username", Payload: "jdoe"}}
	if !reflect.DeepEqual(bus.requests, want) {
		t.Fatalf("requests:\n got %v\nwant %v", bus.requests, want)
	}
	if want := (nats.Header{"traceparent": {traceparent}}); !reflect.DeepEqual(bus.headers[0], want) {
		t.Errorf("headers = %v, want %v", bus.headers[0], want)
	}
	// The fake records -1 for a context with no deadline.
	if left := bus.timeouts[0]; left <= 11*time.Second || left > requestTimeout {
		t.Errorf("%v left on the request's context, want a deadline just under %v", left, requestTimeout)
	}
}

// TestMeetingInviteEmail_Replies pins how the meeting-invite lookup's reply
// is read (C-2 to C-7). The reply is plain text: an address is returned
// unchanged, the empty reply is the answer "not set", and exactly
// "error: user_not_found" is ErrNoV1User. Every other outcome is a
// LookupError on the helper's subject with its reason: the ambiguous code,
// any other reply that starts with "error: " (whose text is never kept), a
// reply that cannot be an address, a bus error and a time-out. One request
// is made in every case, and this package logs nothing.
func TestMeetingInviteEmail_Replies(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	const domain = "@example.org"
	longest := strings.Repeat("a", 320-len(domain)) + domain
	for _, tc := range []struct {
		name       string
		reply      func() ([]byte, error)
		wantEmail  string
		wantNoUser bool
		wantReason string
	}{
		{name: "C-2 an address", reply: reply("person@example.org"), wantEmail: "person@example.org"},
		{name: "C-3 not set", reply: reply("")},
		{name: "C-4 no v1 user", reply: reply("error: user_not_found"), wantNoUser: true},

		{name: "C-5 ambiguous", reply: reply("error: ambiguous_user"), wantReason: "ambiguous_user"},
		{name: "C-5 the helper's failure", reply: reply("error: lookup_failed"), wantReason: "service_error"},
		{name: "C-5 an error text of the helper's own", reply: reply("error: permission denied for table x"), wantReason: "service_error"},
		{name: "C-5 a code that only starts as the not-found code", reply: reply("error: user_not_found_yet"), wantReason: "service_error"},

		{name: "C-6 invalid UTF-8", reply: reply("person\xff@example.org"), wantReason: "malformed_reply"},
		{name: "C-6 two lines", reply: reply("a@example.org\nb@example.org"), wantReason: "malformed_reply"},
		{name: "C-6 a control character", reply: reply("person\x00@example.org"), wantReason: "malformed_reply"},
		{name: "C-6 a line separator", reply: reply("a@example.org\u2028b@example.org"), wantReason: "malformed_reply"},
		{name: "C-6 321 bytes", reply: reply("a" + longest), wantReason: "malformed_reply"},
		{name: "C-6 exactly 320 bytes", reply: reply(longest), wantEmail: longest},

		{name: "C-7 no responder", reply: fail(nats.ErrNoResponders), wantReason: "bus_error"},
		{name: "C-7 time-out of the bus", reply: fail(nats.ErrTimeout), wantReason: "timeout"},
		{name: "C-7 time-out of the context", reply: fail(context.DeadlineExceeded), wantReason: "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := meetingEmailBus(tc.reply)
			got, err := (&Client{bus: bus}).MeetingInviteEmail(context.Background(), "jdoe")
			if len(bus.requests) != 1 {
				t.Errorf("want 1 request, got %v", bus.requests)
			}
			if got != tc.wantEmail {
				t.Errorf("address = %q, want %q", got, tc.wantEmail)
			}
			if errors.Is(err, ErrNoV1User) != tc.wantNoUser {
				t.Fatalf("error = %v, want ErrNoV1User: %v", err, tc.wantNoUser)
			}
			if tc.wantReason == "" {
				if !tc.wantNoUser && err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			var failure *LookupError
			if !errors.As(err, &failure) {
				t.Fatalf("error = %v (%T), want a *LookupError", err, err)
			}
			if failure.Subject != "lfx.lookup_v1_user_meeting_email.by_username" || failure.Reason != tc.wantReason {
				t.Errorf("failure = %s on %s, want %s on the helper's subject", failure.Reason, failure.Subject, tc.wantReason)
			}
			// Neither the username nor any text of the helper is kept.
			for _, hidden := range []string{"permission denied", "lookup_failed", "user_not_found", "jdoe", "example.org"} {
				if strings.Contains(err.Error(), hidden) {
					t.Errorf("%q must not appear in the error: %v", hidden, err)
				}
			}
		})
	}
	if logs.Len() != 0 {
		t.Errorf("the package must log nothing, got:\n%s", logs.String())
	}
}
