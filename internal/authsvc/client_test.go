// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the LFX auth service on
// the platform message bus (NATS request/reply). See conn.go.
package authsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

// The owner's replies, byte for byte: the account read's reply and the
// search's reply as lfx-v2-auth-service pins them (pkg/api/user_account_test.go
// at 2296a8c). The copy in wire.go is held to them, not only to itself.
const (
	ownerAccountReply = `{"success":true,"data":{"username":"jdoe","name":"Jo Doe","blocked":false,` +
		`"emails":[{"email":"jdoe@example.test","primary":true,"verified":true},{"email":"j.doe@example.test","primary":false,"verified":false}],` +
		`"logins":[{"provider":"github","handle":"jdoe-gh"}]}}`
	ownerSearchReply = `{"success":true,"users":[{"username":"jdoe","name":"Jo Doe"},{"username":"jroe"}]}`

	notFoundReply = `{"success":false,"error":"user not found"}`
)

func ownerAccount() UserAccount {
	blocked := false
	return UserAccount{
		Username: "jdoe",
		Name:     "Jo Doe",
		Blocked:  &blocked,
		Emails: []UserAccountEmail{
			{Email: "jdoe@example.test", Primary: true, Verified: true},
			{Email: "j.doe@example.test", Primary: false, Verified: false},
		},
		Logins: []UserAccountLogin{{Provider: "github", Handle: "jdoe-gh"}},
	}
}

// busRequest is one request the fake bus received.
type busRequest struct {
	Subject string
	Payload string
}

// fakeBus stands in for the platform message bus and the auth service behind
// it. It records every request and answers with reply.
type fakeBus struct {
	reply    func(subject, payload string) ([]byte, error)
	requests []busRequest
	headers  []nats.Header
	timeouts []time.Duration // time left on each request's context
}

func (b *fakeBus) request(ctx context.Context, msg *nats.Msg) (*nats.Msg, error) {
	b.requests = append(b.requests, busRequest{Subject: msg.Subject, Payload: string(msg.Data)})
	b.headers = append(b.headers, msg.Header)
	left := time.Duration(-1)
	if deadline, ok := ctx.Deadline(); ok {
		left = time.Until(deadline)
	}
	b.timeouts = append(b.timeouts, left)
	data, err := b.reply(msg.Subject, string(msg.Data))
	if err != nil {
		return nil, err
	}
	return &nats.Msg{Subject: msg.Subject, Data: data}, nil
}

// knownAccountBus answers as an auth service that knows one account: the
// e-mail jdoe@example.test, the user id auth0|jdoe and the username jdoe.
// override[subject] replaces the reply of one subject.
func knownAccountBus(override map[string]func() ([]byte, error)) *fakeBus {
	return &fakeBus{reply: func(subject, payload string) ([]byte, error) {
		if reply, ok := override[subject]; ok {
			return reply()
		}
		switch {
		case subject == subjectEmailToSub && payload == "jdoe@example.test":
			return []byte("auth0|jdoe"), nil
		case subject == subjectAccountRead && (payload == `{"user_id":"auth0|jdoe"}` || payload == `{"username":"jdoe"}`):
			return []byte(ownerAccountReply), nil
		case subject == subjectAccountSearch:
			return []byte(ownerSearchReply), nil
		}
		return []byte(notFoundReply), nil
	}}
}

func reply(text string) func() ([]byte, error) {
	return func() ([]byte, error) { return []byte(text), nil }
}

func fail(err error) func() ([]byte, error) {
	return func() ([]byte, error) { return nil, err }
}

// TestWireCopy_MatchesTheOwner pins the restated subjects and wire types to
// the auth service's: the three subject names, the JSON of each request, and
// every field of the owner's two replies arriving in the copy. A field
// renamed upstream fails here instead of showing as an empty field.
func TestWireCopy_MatchesTheOwner(t *testing.T) {
	bus := knownAccountBus(nil)
	client := &Client{bus: bus}
	ctx := context.Background()

	byEmail, err := client.AccountByEmail(ctx, "jdoe@example.test")
	if err != nil {
		t.Fatalf("by e-mail: %v", err)
	}
	byUsername, err := client.AccountByUsername(ctx, "jdoe")
	if err != nil {
		t.Fatalf("by username: %v", err)
	}
	for _, got := range []UserAccount{byEmail, byUsername} {
		if want := ownerAccount(); !reflect.DeepEqual(got, want) {
			t.Errorf("account:\n got %+v\nwant %+v", got, want)
		}
	}
	// Nothing in the owner's reply is lost or renamed on the way back out.
	raw, err := json.Marshal(accountReadResponse{Success: true, Data: &byEmail})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != ownerAccountReply {
		t.Errorf("account read reply, re-encoded:\n got %s\nwant %s", raw, ownerAccountReply)
	}

	matches, err := client.SearchAccounts(ctx, "jo doe", 3)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if want := []UserAccountMatch{{Username: "jdoe", Name: "Jo Doe"}, {Username: "jroe"}}; !reflect.DeepEqual(matches, want) {
		t.Errorf("matches:\n got %+v\nwant %+v", matches, want)
	}
	raw, err = json.Marshal(accountSearchResponse{Success: true, Users: matches})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != ownerSearchReply {
		t.Errorf("search reply, re-encoded:\n got %s\nwant %s", raw, ownerSearchReply)
	}

	// The requests: the three subjects by value and no other, the address as
	// plain text, then the read by the user id that came back.
	wantRequests := []busRequest{
		{"lfx.auth-service.email_to_sub", "jdoe@example.test"},
		{"lfx.auth-service.user_account.read", `{"user_id":"auth0|jdoe"}`},
		{"lfx.auth-service.user_account.read", `{"username":"jdoe"}`},
		{"lfx.auth-service.user_account.search", `{"query":"jo doe","limit":3}`},
	}
	if !reflect.DeepEqual(bus.requests, wantRequests) {
		t.Errorf("requests:\n got %v\nwant %v", bus.requests, wantRequests)
	}
}

// lookupFailures is every way one request can fail to complete. None of
// them is an answer about an account. The unavailable text is the account
// read's own, so on the e-mail lookup it is one more service error.
var lookupFailures = []struct {
	name                    string
	reply                   func() ([]byte, error)
	emailReason, readReason string
}{
	{"bus error", fail(nats.ErrNoResponders), ReasonBus, ReasonBus},
	{"time-out of the bus", fail(nats.ErrTimeout), ReasonTimeout, ReasonTimeout},
	{"time-out of the context", fail(context.DeadlineExceeded), ReasonTimeout, ReasonTimeout},
	{"unavailable", reply(`{"success":false,"error":"user account read is unavailable"}`), ReasonService, ReasonUnavailable},
	{"invalid request", reply(`{"success":false,"error":"invalid request"}`), ReasonService, ReasonService},
	{"the provider's own error text", reply(`{"success":false,"error":"failed to search user"}`), ReasonService, ReasonService},
	{"an error that only contains the not-found words", reply(`{"success":false,"error":"user not found in the index yet"}`), ReasonService, ReasonService},
	{"failure with no error text", reply(`{"success":false}`), ReasonService, ReasonService},
	{"no success key: unknown subject", reply(`{"error":"unknown subject"}`), ReasonMalformed, ReasonMalformed},
	{"no success key: the not-found words", reply(`{"error":"user not found"}`), ReasonMalformed, ReasonMalformed},
	{"not JSON", reply(`{`), ReasonMalformed, ReasonMalformed},
	{"success with no data", reply(`{"success":true}`), ReasonMalformed, ReasonMalformed},
}

// TestAccountLookups pins how a reply is read. "No account" is only the
// exact reply "user not found" to the first request of a lookup, after which
// nothing more is asked. The same reply to the read that follows a found
// e-mail, and every reply that is not an answer, is a LookupError with its
// reason, never ErrNoAccount and never an account.
func TestAccountLookups(t *testing.T) {
	byEmail := func(c *Client) (UserAccount, error) {
		return c.AccountByEmail(context.Background(), "jdoe@example.test")
	}
	byUsername := func(c *Client) (UserAccount, error) {
		return c.AccountByUsername(context.Background(), "jdoe")
	}
	type testCase struct {
		name         string
		lookup       func(*Client) (UserAccount, error)
		override     map[string]func() ([]byte, error)
		wantNoAcct   bool
		wantSubject  string // of the LookupError
		wantReason   string
		wantRequests int
	}
	cases := []testCase{
		{name: "e-mail the service does not know", lookup: byEmail,
			override:   map[string]func() ([]byte, error){subjectEmailToSub: reply(notFoundReply)},
			wantNoAcct: true, wantRequests: 1},
		{name: "username the service does not know", lookup: byUsername,
			override:   map[string]func() ([]byte, error){subjectAccountRead: reply(notFoundReply)},
			wantNoAcct: true, wantRequests: 1},
		{name: "e-mail found, then the read does not find the account", lookup: byEmail,
			override:    map[string]func() ([]byte, error){subjectAccountRead: reply(notFoundReply)},
			wantSubject: subjectAccountRead, wantReason: ReasonInconsistent, wantRequests: 2},
		{name: "the error envelope is read before the body", lookup: byUsername,
			override:    map[string]func() ([]byte, error){subjectAccountRead: reply(`{"success":false,"error":"user account read is unavailable","data":{"username":"jdoe"}}`)},
			wantSubject: subjectAccountRead, wantReason: ReasonUnavailable, wantRequests: 1},
	}
	// A found account always carries its two lists: one that is missing or
	// null is not an account with no e-mails or no logins.
	for _, account := range []struct{ name, data string }{
		{"no emails", `{"username":"jdoe","logins":[]}`},
		{"null emails", `{"username":"jdoe","emails":null,"logins":[]}`},
		{"no logins", `{"username":"jdoe","emails":[]}`},
		{"null logins", `{"username":"jdoe","emails":[],"logins":null}`},
	} {
		malformed := map[string]func() ([]byte, error){subjectAccountRead: reply(`{"success":true,"data":` + account.data + `}`)}
		cases = append(cases,
			testCase{name: "by username: an account with " + account.name, lookup: byUsername, override: malformed,
				wantSubject: subjectAccountRead, wantReason: ReasonMalformed, wantRequests: 1},
			testCase{name: "by e-mail, the read: an account with " + account.name, lookup: byEmail, override: malformed,
				wantSubject: subjectAccountRead, wantReason: ReasonMalformed, wantRequests: 2},
		)
	}
	for _, mode := range lookupFailures {
		cases = append(cases,
			testCase{name: "by username: " + mode.name, lookup: byUsername,
				override:    map[string]func() ([]byte, error){subjectAccountRead: mode.reply},
				wantSubject: subjectAccountRead, wantReason: mode.readReason, wantRequests: 1},
			testCase{name: "by e-mail, the user id: " + mode.name, lookup: byEmail,
				override:    map[string]func() ([]byte, error){subjectEmailToSub: mode.reply},
				wantSubject: subjectEmailToSub, wantReason: mode.emailReason, wantRequests: 1},
			testCase{name: "by e-mail, the read: " + mode.name, lookup: byEmail,
				override:    map[string]func() ([]byte, error){subjectAccountRead: mode.reply},
				wantSubject: subjectAccountRead, wantReason: mode.readReason, wantRequests: 2},
		)
	}
	for _, userID := range []string{"", "auth0|jdoe extra", "auth0|jdoe\x00", strings.Repeat("a", maxUserIDBytes+1)} {
		cases = append(cases, testCase{name: "by e-mail, a malformed user id", lookup: byEmail,
			override:    map[string]func() ([]byte, error){subjectEmailToSub: reply(userID)},
			wantSubject: subjectEmailToSub, wantReason: ReasonMalformed, wantRequests: 1})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bus := knownAccountBus(tc.override)
			got, err := tc.lookup(&Client{bus: bus})
			if !reflect.DeepEqual(got, UserAccount{}) {
				t.Errorf("want no account, got %+v", got)
			}
			if len(bus.requests) != tc.wantRequests {
				t.Errorf("want %d requests, got %v", tc.wantRequests, bus.requests)
			}
			if errors.Is(err, ErrNoAccount) != tc.wantNoAcct {
				t.Fatalf("error = %v, want ErrNoAccount: %v", err, tc.wantNoAcct)
			}
			if tc.wantNoAcct {
				return
			}
			var failure *LookupError
			if !errors.As(err, &failure) {
				t.Fatalf("error = %v (%T), want a *LookupError", err, err)
			}
			if failure.Subject != tc.wantSubject || failure.Reason != tc.wantReason {
				t.Errorf("failure = %s on %s, want %s on %s", failure.Reason, failure.Subject, tc.wantReason, tc.wantSubject)
			}
		})
	}
}

// TestAccountRead_DropsWhatTheWireTypeDoesNotHave pins that a field the
// reply carries beyond the wire type goes no further than this package.
func TestAccountRead_DropsWhatTheWireTypeDoesNotHave(t *testing.T) {
	bus := knownAccountBus(map[string]func() ([]byte, error){
		subjectAccountRead: reply(`{"success":true,"created_at":"2020-01-02","data":{"username":"jdoe","user_id":"auth0|jdoe","phone_number":"+00-HIDDEN","emails":[{"email":"jdoe@example.test","primary":true,"verified":true,"identity_id":"HIDDEN-ID"}],"logins":[{"provider":"github","handle":"jdoe-gh","connection":"HIDDEN-CONNECTION","is_social":true}]}}`),
	})
	got, err := (&Client{bus: bus}).AccountByUsername(context.Background(), "jdoe")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"username":"jdoe","emails":[{"email":"jdoe@example.test","primary":true,"verified":true}],"logins":[{"provider":"github","handle":"jdoe-gh"}]}`
	if string(raw) != want {
		t.Errorf("account:\n got %s\nwant %s", raw, want)
	}
}

// TestAccountRead_TakesEmptyLists pins that an account with no e-mails and no
// logins, which the service sends as two empty lists, is a found account.
func TestAccountRead_TakesEmptyLists(t *testing.T) {
	bus := knownAccountBus(map[string]func() ([]byte, error){
		subjectAccountRead: reply(`{"success":true,"data":{"username":"jdoe","emails":[],"logins":[]}}`),
	})
	got, err := (&Client{bus: bus}).AccountByUsername(context.Background(), "jdoe")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Username != "jdoe" || got.Emails == nil || len(got.Emails) != 0 || got.Logins == nil || len(got.Logins) != 0 {
		t.Errorf("account = %+v, want jdoe with two empty lists", got)
	}
}

// TestSearchAccounts pins how the search's reply is read: an explicit empty
// list is the answer "nothing matched", the service's refusal of a query is
// ErrSearchRefused, and every other outcome, a success with no list
// included, is a LookupError, never an empty list. Nothing is asked twice.
func TestSearchAccounts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		reply       func() ([]byte, error)
		wantMatches int // -1: an error
		wantRefused bool
		wantReason  string
	}{
		{name: "nothing matched", reply: reply(`{"success":true,"users":[]}`), wantMatches: 0},
		{name: "a success with no list", reply: reply(`{"success":true}`), wantMatches: -1, wantReason: ReasonMalformed},
		{name: "a success with a null list", reply: reply(`{"success":true,"users":null}`), wantMatches: -1, wantReason: ReasonMalformed},
		{name: "the service refuses the query", reply: reply(`{"success":false,"error":"invalid request"}`), wantMatches: -1, wantRefused: true},
		{name: "unavailable", reply: reply(`{"success":false,"error":"user account search is unavailable"}`), wantMatches: -1, wantReason: ReasonUnavailable},
		{name: "bus error", reply: fail(nats.ErrNoResponders), wantMatches: -1, wantReason: ReasonBus},
		{name: "time-out", reply: fail(context.DeadlineExceeded), wantMatches: -1, wantReason: ReasonTimeout},
		{name: "another service error", reply: reply(`{"success":false,"error":"user not found"}`), wantMatches: -1, wantReason: ReasonService},
		{name: "no success key", reply: reply(`{"error":"unknown subject"}`), wantMatches: -1, wantReason: ReasonMalformed},
		{name: "not JSON", reply: reply(`<html>`), wantMatches: -1, wantReason: ReasonMalformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := knownAccountBus(map[string]func() ([]byte, error){subjectAccountSearch: tc.reply})
			got, err := (&Client{bus: bus}).SearchAccounts(context.Background(), "jo doe", 3)
			if len(bus.requests) != 1 {
				t.Errorf("want one request, got %v", bus.requests)
			}
			if tc.wantMatches >= 0 {
				if err != nil || got == nil || len(got) != tc.wantMatches {
					t.Errorf("got %#v, %v; want a list of %d and no error", got, err, tc.wantMatches)
				}
				return
			}
			if got != nil {
				t.Errorf("a search that did not complete must return no list, got %#v", got)
			}
			var failure *LookupError
			if errors.Is(err, ErrSearchRefused) != tc.wantRefused || errors.As(err, &failure) == tc.wantRefused {
				t.Fatalf("error = %v, want ErrSearchRefused: %v", err, tc.wantRefused)
			}
			if !tc.wantRefused && failure.Reason != tc.wantReason {
				t.Errorf("failure = %s, want %s", failure.Reason, tc.wantReason)
			}
		})
	}
}

// TestRequests_CarryATraceparentAndATimeout pins what every request on the
// bus carries: the traceparent header and no other, and a time-out of 12 s,
// or the caller's own when that is shorter.
func TestRequests_CarryATraceparentAndATimeout(t *testing.T) {
	const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	type callKey struct{}
	ctx := context.WithValue(context.Background(), callKey{}, traceparent)

	bus := knownAccountBus(nil)
	client := &Client{bus: bus, traceparent: func(ctx context.Context) string {
		value, _ := ctx.Value(callKey{}).(string)
		return value
	}}
	if _, err := client.AccountByEmail(ctx, "jdoe@example.test"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := client.SearchAccounts(ctx, "jo doe", 10); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(bus.requests) != 3 {
		t.Fatalf("want 3 requests, got %v", bus.requests)
	}
	for i, req := range bus.requests {
		if want := (nats.Header{"traceparent": {traceparent}}); !reflect.DeepEqual(bus.headers[i], want) {
			t.Errorf("%s: headers = %v, want %v", req.Subject, bus.headers[i], want)
		}
		if left := bus.timeouts[i]; left <= 11*time.Second || left > requestTimeout {
			t.Errorf("%s: %v left on its context, want just under %v", req.Subject, left, requestTimeout)
		}
	}

	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := client.AccountByUsername(short, "jdoe"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if left := bus.timeouts[3]; left <= 0 || left > 2*time.Second {
		t.Errorf("a caller's shorter time-out must hold: %v left", left)
	}
}

// lockedBuffer is a log sink a background goroutine can write to while the
// test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestConnect_NeverWaitsForTheBus pins that the bus is not a start-up
// dependency: Connect returns while the first connection attempt is still
// stalled, a lookup made then, or while the connection is down, fails at
// once as a bus error, Close does not wait either, and neither an error nor
// a log line holds the address.
func TestConnect_NeverWaitsForTheBus(t *testing.T) {
	var logs lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	const address = "nats://user:marker-word@bus.marker-host.test:4222"

	release, returned := make(chan struct{}), make(chan struct{})
	prev := dial
	dial = func(string, ...nats.Option) (*nats.Conn, error) {
		<-release
		defer close(returned)
		return nil, errors.New("dial " + address + ": stalled")
	}
	t.Cleanup(func() { dial = prev })

	start := time.Now()
	client, err := Connect(address, logger, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, lookupErr := client.AccountByUsername(context.Background(), "jdoe")
	var failure *LookupError
	if !errors.As(lookupErr, &failure) || failure.Reason != ReasonBus {
		t.Errorf("a lookup before the connection is up: error = %v, want a bus error", lookupErr)
	}
	client.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Connect, a lookup and Close took %v with the connection attempt stalled", elapsed)
	}
	close(release)
	<-returned
	// The background attempt reports its failure once, without the address.
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(logs.String(), "could not be set up"); {
		if time.Now().After(deadline) {
			t.Fatal("the failed connection attempt was not logged")
		}
		time.Sleep(time.Millisecond)
	}

	// A connection that exists and is not up (it never connected, or it is
	// reconnecting) is not asked either.
	down := &Client{bus: &natsBus{nc: &nats.Conn{}}}
	start = time.Now()
	_, downErr := down.AccountByUsername(context.Background(), "jdoe")
	if !errors.As(downErr, &failure) || failure.Reason != ReasonBus || time.Since(start) > time.Second {
		t.Errorf("a lookup while the connection is down: error = %v after %v, want a bus error at once", downErr, time.Since(start))
	}

	for _, bad := range []string{"", "nats://", "nats://bus.marker-host.test:4222,", "://marker-host"} {
		if client, err := Connect(bad, logger, nil); err == nil || client != nil {
			t.Errorf("Connect(%q) = %v, %v; want an error", bad, client, err)
		} else if bad != "" && strings.Contains(err.Error(), "marker") {
			t.Errorf("the error must not hold the address: %v", err)
		}
	}
	if text := logs.String() + lookupErr.Error(); strings.Contains(text, "marker") {
		t.Errorf("no log line or error may hold the address:\n%s", text)
	}
}

// TestLookups_KeepIdentifiersOutOfErrorsAndLogs pins that a failed lookup's
// error names the subject and the reason and never the identifier, the user
// id or the text the auth service wrote, and that this package logs nothing.
func TestLookups_KeepIdentifiersOutOfErrorsAndLogs(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	const serviceText = "failed to get user jdoe <jdoe@example.test> auth0|jdoe"
	for _, failure := range []func() ([]byte, error){
		reply(`{"success":false,"error":"` + serviceText + `"}`),
		reply(`{"error":"` + serviceText + `"}`),
		reply(serviceText + " {"),
		fail(nats.ErrNoResponders),
	} {
		for _, subject := range []string{subjectEmailToSub, subjectAccountRead, subjectAccountSearch} {
			bus := knownAccountBus(map[string]func() ([]byte, error){subject: failure})
			client := &Client{bus: bus}
			_, err := client.AccountByEmail(context.Background(), "jdoe@example.test")
			if subject == subjectAccountSearch {
				_, err = client.SearchAccounts(context.Background(), "jo doe", 10)
			}
			if err == nil || !strings.Contains(err.Error(), subject) {
				t.Fatalf("%s: want an error naming the subject, got %v", subject, err)
			}
			for _, hidden := range []string{"jdoe", "example.test", "auth0", "jo doe", "failed to get user"} {
				if strings.Contains(err.Error(), hidden) {
					t.Errorf("%q must not appear in the error: %v", hidden, err)
				}
			}
		}
	}
	if logs.Len() != 0 {
		t.Errorf("the package must log nothing, got:\n%s", logs.String())
	}
}
