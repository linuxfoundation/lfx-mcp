// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The texts below are pinned by value: they are what a caller reads. Each
// description's ceiling is its measured size.
const (
	wantGetLFAccountDescription      = "Retrieve step: get one LF account (LFID) live by its exact LF username: the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username), the organization, job title and country from the person's profile (self-entered, not verified), whether an administrator blocked the account, whether sign-in is blocked after failed attempts (from at least one address; absent when not known), and the address chosen for meeting invitations. If you have a name or an e-mail address and not the username, find it first with search_lf_accounts."
	wantGetLFAccountDescriptionBytes = 577
	wantGetLFAccountUsernameParam    = "The exact LF username of the account, matched including case"
	wantLFAccountNoAccount           = "No LF account was found with this username. Usernames are matched exactly, including case. To find a username from a name or an e-mail address, use search_lf_accounts."
	wantLFAccountFailed              = "Error: LF account lookup could not be completed. This says nothing about whether the account exists. Try again later."
	wantLFAccountNotConfigured       = "Error: LF account lookup is not configured on this server"
	wantLFAccountBadUsername         = "Error: username is not an LF username"

	wantLFAccountMeetingEmailSetNote         = "The address the person chose for meeting invitations, as stored in LFX v1. It is not verified and need not be one of the e-mails listed above."
	wantLFAccountMeetingEmailNotSetNote      = "No meeting-invite address is stored in LFX v1 for this person."
	wantLFAccountMeetingEmailNoV1UserNote    = "No LFX v1 user was found for this LF username, so no meeting-invite address could be looked up."
	wantLFAccountMeetingEmailUnavailableNote = "The meeting-invite address could not be read. This says nothing about whether one is set. Try again later."

	wantSearchLFAccountsDescription      = "Find step: resolve a name or an e-mail address to LF usernames (LFID), live. Use it when you do not know the LF username. The query is a name, the start of an LF username, or an e-mail address or its start: up to 10 matches, each with the LF username and the name on the account's sign-in record. A match found by e-mail is a lead, not proof that the address belongs to the account: it can be unverified or come from a sign-in provider's profile. Then retrieve the account with get_lf_account, which shows each e-mail with its verified mark."
	wantSearchLFAccountsDescriptionBytes = 541
	wantSearchLFAccountsQueryParam       = "A name, the start of an LF username, or an e-mail address or its start (3 to 200 characters)"
	wantSearchLFAccountsLimitParam       = "Maximum number of matches to return, 1 to 10 (default 10)"
	wantLFAccountSearchNextStep          = "Retrieve an account with get_lf_account and its username."
	wantLFAccountSearchEmpty             = "Nothing matched this search. Try the start of a name or of an LF username, or a full e-mail address; get_lf_account takes an exact LF username."
	wantLFAccountSearchLimit             = "More accounts may match this search than are listed. Add a word to narrow it, or give the exact LF username to get_lf_account."
	wantLFAccountSearchFailed            = "Error: LF account search could not be completed. This says nothing about whether any account matches. Try again later."
	wantLFAccountSearchLength            = "Error: query must be 3 to 200 characters"
	wantLFAccountSearchLimitRefusal      = "Error: limit must be between 1 and 10"
	wantLFAccountSearchRefused           = "Error: this search was not accepted. Search with the start of a name or of an LF username, or with an e-mail address, in fewer or longer words."
)

// lfAccountCallerFacingTexts is every text a caller of the two tools can
// read.
var lfAccountCallerFacingTexts = []string{
	wantGetLFAccountDescription, wantGetLFAccountUsernameParam, wantLFAccountNoAccount,
	wantLFAccountFailed, wantLFAccountNotConfigured, wantLFAccountBadUsername,
	wantLFAccountMeetingEmailSetNote, wantLFAccountMeetingEmailNotSetNote,
	wantLFAccountMeetingEmailNoV1UserNote, wantLFAccountMeetingEmailUnavailableNote,
	wantSearchLFAccountsDescription, wantSearchLFAccountsQueryParam, wantSearchLFAccountsLimitParam,
	wantLFAccountSearchNextStep, wantLFAccountSearchEmpty, wantLFAccountSearchLimit,
	wantLFAccountSearchFailed, wantLFAccountSearchLength,
	wantLFAccountSearchLimitRefusal, wantLFAccountSearchRefused,
}

// lfAccountLookupCall is one lookup the fake received.
type lfAccountLookupCall struct {
	Kind  string // "username", "search" or "meeting"
	Value string
	Limit int // search only
}

// fakeLFAccountLookup stands in for the message bus client. It knows the
// accounts in byUsername and answers authsvc.ErrNoAccount for any other; the
// meeting-invite address of a username is the one in meetingEmails, and ""
// (not set) for any other; fail[kind+" "+value] replaces one answer with an
// error. It records every lookup.
type fakeLFAccountLookup struct {
	byUsername    map[string]authsvc.UserAccount
	matches       []authsvc.UserAccountMatch
	meetingEmails map[string]string
	fail          map[string]error
	calls         []lfAccountLookupCall
}

func (f *fakeLFAccountLookup) MeetingInviteEmail(_ context.Context, username string) (string, error) {
	f.calls = append(f.calls, lfAccountLookupCall{Kind: "meeting", Value: username})
	if err, ok := f.fail["meeting "+username]; ok {
		return "", err
	}
	return f.meetingEmails[username], nil
}

func (f *fakeLFAccountLookup) AccountByUsername(_ context.Context, username string) (authsvc.UserAccount, error) {
	f.calls = append(f.calls, lfAccountLookupCall{Kind: "username", Value: username})
	if err, ok := f.fail["username "+username]; ok {
		return authsvc.UserAccount{}, err
	}
	if account, ok := f.byUsername[username]; ok {
		return account, nil
	}
	return authsvc.UserAccount{}, authsvc.ErrNoAccount
}

func (f *fakeLFAccountLookup) SearchAccounts(_ context.Context, query string, limit int) ([]authsvc.UserAccountMatch, error) {
	f.calls = append(f.calls, lfAccountLookupCall{Kind: "search", Value: query, Limit: limit})
	if err, ok := f.fail["search "+query]; ok {
		return nil, err
	}
	matches := f.matches
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return append([]authsvc.UserAccountMatch{}, matches...), nil
}

func boolValue(b bool) *bool { return &b }

func intValue(n int) *int { return &n }

// fixtureOne has two e-mail addresses, a GitHub login with a handle, a
// Google login without one and an administrator block; fixtureTwo has no
// name, no block mark, no linked e-mail and no linked login.
var (
	fixtureOne = authsvc.UserAccount{
		Username: "fixture-one",
		Name:     "Fixture One",
		Blocked:  boolValue(true),
		Emails: []authsvc.UserAccountEmail{
			{Email: "fixture.one@example.org", Primary: true, Verified: true},
			{Email: "fixture.one@old.example.org", Primary: false, Verified: false},
		},
		Logins: []authsvc.UserAccountLogin{
			{Provider: "github", Handle: "fixture-one-gh"},
			{Provider: "google-oauth2"},
		},
	}
	fixtureTwo = authsvc.UserAccount{Username: "fixture-two"}
)

func newFakeLFAccountLookup() *fakeLFAccountLookup {
	return &fakeLFAccountLookup{
		byUsername: map[string]authsvc.UserAccount{
			"fixture-one": fixtureOne,
			"fixture-two": fixtureTwo,
		},
		fail: map[string]error{},
	}
}

// setupLFAccountTest points the tools at lookup and restores the previous
// one on cleanup. Tests using it must not run in parallel: the lookup is a
// package-level variable.
func setupLFAccountTest(t *testing.T, lookup lfAccountLookup) {
	t.Helper()
	prev := lfAccounts
	lfAccounts = lookup
	t.Cleanup(func() { lfAccounts = prev })
}

// lfAccountCall is the outcome of one handler call, held to the result
// contract: a success is exactly one text block, the indented JSON of the
// structured output; a failure returns no result and the zero output next
// to its error.
type lfAccountCall struct {
	json string // the structured output, compact; "" on an error
	err  string // the tool error's text; "" on success
}

func checkLFAccountCall(t *testing.T, res *mcp.CallToolResult, out, zero any, err error) lfAccountCall {
	t.Helper()
	if err != nil {
		if res != nil || !reflect.DeepEqual(out, zero) {
			t.Errorf("a failed call must return no result and the zero output next to its error, got %+v and %+v", res, out)
		}
		return lfAccountCall{err: err.Error()}
	}
	if res == nil || len(res.Content) != 1 || res.IsError {
		t.Fatalf("want exactly one content block and no error result, got %+v", res)
	}
	indented, mErr := json.MarshalIndent(out, "", "  ")
	if mErr != nil {
		t.Fatalf("marshal output: %v", mErr)
	}
	if got := resultText(t, res); got != string(indented) {
		t.Errorf("the text block must be the indented JSON of the structured output:\n got %s\nwant %s", got, indented)
	}
	compact, _ := json.Marshal(out)
	return lfAccountCall{json: string(compact)}
}

func callGetLFAccount(ctx context.Context, t *testing.T, username string) lfAccountCall {
	t.Helper()
	res, out, err := handleGetLFAccount(ctx, &mcp.CallToolRequest{}, GetLFAccountArgs{Username: username})
	return checkLFAccountCall(t, res, out, lfAccountResult{}, err)
}

func callSearchLFAccounts(ctx context.Context, t *testing.T, args SearchLFAccountsArgs) lfAccountCall {
	t.Helper()
	res, out, err := handleSearchLFAccounts(ctx, &mcp.CallToolRequest{}, args)
	return checkLFAccountCall(t, res, out, lfAccountSearchResult{}, err)
}

// lfAccountFailures is every kind of failure a lookup can return. None of
// them is an answer about an account.
var lfAccountFailures = []struct {
	name string
	err  error
}{
	{"bus error", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonBus, Err: errors.New("nats: no responders available for request")}},
	{"time-out", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonTimeout, Err: context.DeadlineExceeded}},
	{"unavailable", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonUnavailable}},
	{"invalid request or another service error", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonService}},
	{"a reply that is not JSON, has no success key, or is a success with no data", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonMalformed}},
	{"an error of an unknown kind", errors.New("unexpected")},
}

// TestGetLFAccount pins the tool's outcomes (S-1 to S-4, B-9): one account
// read, by username, of the trimmed username, and for a found account one
// meeting-invite lookup, whose block TestGetLFAccount_MeetingInviteEmail
// pins; a found account copied field by field; the exact answer that there
// is none as a result, not an error,
// with a text that points back to the search; every lookup that could not
// be completed as a tool error, never as "no account"; and the username
// rule, which is the auth service's and nothing more: an empty username, one
// with a control character or one over 128 characters is refused before any
// lookup, with a text that does not quote it, and any other is sent.
func TestGetLFAccount(t *testing.T) {
	// The fake has no meeting-invite address for the fixtures.
	const meetingEmailNotSet = `"meeting_invite_email":{"status":"not_set","note":"` + wantLFAccountMeetingEmailNotSetNote + `"}`
	const found = `{"status":"found","username":"fixture-one","name":"Fixture One","blocked":true,` +
		`"emails":[{"email":"fixture.one@example.org","primary":true,"verified":true},{"email":"fixture.one@old.example.org","primary":false,"verified":false}],` +
		`"logins":[{"provider":"github","handle":"fixture-one-gh"},{"provider":"google-oauth2"}],` + meetingEmailNotSet + `}`
	type testCase struct {
		name      string
		username  string
		fail      error
		want      lfAccountCall
		wantCalls []lfAccountLookupCall
	}
	cases := []testCase{
		{name: "found", username: "  fixture-one ", want: lfAccountCall{json: found},
			wantCalls: []lfAccountLookupCall{{Kind: "username", Value: "fixture-one"}, {Kind: "meeting", Value: "fixture-one"}}},
		{name: "found, with no name, block mark, e-mail or login", username: "fixture-two",
			want:      lfAccountCall{json: `{"status":"found","username":"fixture-two","emails":[],"logins":[],` + meetingEmailNotSet + `}`},
			wantCalls: []lfAccountLookupCall{{Kind: "username", Value: "fixture-two"}, {Kind: "meeting", Value: "fixture-two"}}},
		{name: "no account", username: "no-such-user",
			want:      lfAccountCall{json: `{"status":"no_account","message":"` + wantLFAccountNoAccount + `"}`},
			wantCalls: []lfAccountLookupCall{{Kind: "username", Value: "no-such-user"}}},
	}
	for _, mode := range lfAccountFailures {
		cases = append(cases, testCase{name: "failed: " + mode.name, username: "fixture-one", fail: mode.err,
			want: lfAccountCall{err: wantLFAccountFailed}, wantCalls: []lfAccountLookupCall{{Kind: "username", Value: "fixture-one"}}})
	}
	for _, username := range []string{"", "   ", "fixture\none", "fixture\x00one", strings.Repeat("a", 129), "fixture\xffone"} {
		cases = append(cases, testCase{name: "refused: " + username, username: username, want: lfAccountCall{err: wantLFAccountBadUsername}})
	}
	for _, username := range []string{
		"a+b", "o'neil", "first.middle.last", "user@example.org", "Ünïcode9", strings.Repeat("a", 128),
		"fixture/one", "fixture one", `fixture "one"`, "auth0|fixture-one",
	} {
		cases = append(cases, testCase{name: "sent: " + username, username: username,
			want:      lfAccountCall{json: `{"status":"no_account","message":"` + wantLFAccountNoAccount + `"}`},
			wantCalls: []lfAccountLookupCall{{Kind: "username", Value: username}}})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			if tc.fail != nil {
				lookup.fail["username "+tc.username] = tc.fail
			}
			setupLFAccountTest(t, lookup)
			if got := callGetLFAccount(context.Background(), t, tc.username); got != tc.want {
				t.Errorf("result:\n got %+v\nwant %+v", got, tc.want)
			}
			if !reflect.DeepEqual(lookup.calls, tc.wantCalls) {
				t.Errorf("lookups:\n got %v\nwant %v", lookup.calls, tc.wantCalls)
			}
		})
	}
}

// TestSearchLFAccounts pins the tool's outcomes (B-12 to B-14, B-17 to B-19,
// F-1 to F-3). Every query is ONE search of the auth service with the query
// as given, an e-mail address or part of one included: the server routes
// nothing. Matches carry the sign-in record's name; an empty list and
// limit_reached each carry their text; the service's refusal of a query is
// kept apart from a failure; and a failure is a tool error, never an empty
// list. Nothing is asked twice.
func TestSearchLFAccounts(t *testing.T) {
	three := []authsvc.UserAccountMatch{
		{Username: "fixture-one", Name: "Fixture One"},
		{Username: "fixture-two"},
		{Username: "fixture-three", Name: "Fix Ture"},
	}
	search := func(query string, limit int) []lfAccountLookupCall {
		return []lfAccountLookupCall{{Kind: "search", Value: query, Limit: limit}}
	}
	const nextStep = `,"next_step":"` + wantLFAccountSearchNextStep + `"`
	type testCase struct {
		name      string
		args      SearchLFAccountsArgs
		matches   []authsvc.UserAccountMatch
		fail      error
		want      lfAccountCall
		wantCalls []lfAccountLookupCall
	}
	cases := []testCase{
		{name: "a name with two matches", args: SearchLFAccountsArgs{Query: "  fixture  "}, matches: three[:2],
			want:      lfAccountCall{json: `{"matches":[{"username":"fixture-one","record_name":"Fixture One"},{"username":"fixture-two"}],"limit_reached":false` + nextStep + `}`},
			wantCalls: search("fixture", 10)},
		{name: "a name with no match", args: SearchLFAccountsArgs{Query: "nobody"},
			want:      lfAccountCall{json: `{"matches":[],"limit_reached":false,"warnings":["` + wantLFAccountSearchEmpty + `"]}`},
			wantCalls: search("nobody", 10)},
		{name: "limit 3 with three matches", args: SearchLFAccountsArgs{Query: "fix", Limit: intValue(3)}, matches: three,
			want: lfAccountCall{json: `{"matches":[{"username":"fixture-one","record_name":"Fixture One"},{"username":"fixture-two"},{"username":"fixture-three","record_name":"Fix Ture"}],` +
				`"limit_reached":true` + nextStep + `,"warnings":["` + wantLFAccountSearchLimit + `"]}`},
			wantCalls: search("fix", 3)},
		{name: "a name of three characters with no match", args: SearchLFAccountsArgs{Query: "ünï", Limit: intValue(1)}, matches: nil,
			want:      lfAccountCall{json: `{"matches":[],"limit_reached":false,"warnings":["` + wantLFAccountSearchEmpty + `"]}`},
			wantCalls: search("ünï", 1)},
		{name: "a name of 200 characters", args: SearchLFAccountsArgs{Query: strings.Repeat("ü", 200), Limit: intValue(10)}, matches: three[:1],
			want:      lfAccountCall{json: `{"matches":[{"username":"fixture-one","record_name":"Fixture One"}],"limit_reached":false` + nextStep + `}`},
			wantCalls: search(strings.Repeat("ü", 200), 10)},
		{name: "a query the service refuses", args: SearchLFAccountsArgs{Query: "li na"}, fail: authsvc.ErrSearchRefused,
			want: lfAccountCall{err: wantLFAccountSearchRefused}, wantCalls: search("li na", 10)},

		// An e-mail address, or part of one, is sent like any other query.
		{name: "an e-mail address", args: SearchLFAccountsArgs{Query: " fixture.one@example.org "}, matches: three[:1],
			want:      lfAccountCall{json: `{"matches":[{"username":"fixture-one","record_name":"Fixture One"}],"limit_reached":false` + nextStep + `}`},
			wantCalls: search("fixture.one@example.org", 10)},
		{name: "the start of an e-mail address", args: SearchLFAccountsArgs{Query: "fixture.one@", Limit: intValue(2)}, matches: three,
			want: lfAccountCall{json: `{"matches":[{"username":"fixture-one","record_name":"Fixture One"},{"username":"fixture-two"}],` +
				`"limit_reached":true` + nextStep + `,"warnings":["` + wantLFAccountSearchLimit + `"]}`},
			wantCalls: search("fixture.one@", 2)},
		{name: "an e-mail address no account holds", args: SearchLFAccountsArgs{Query: "nobody@example.org"},
			want:      lfAccountCall{json: `{"matches":[],"limit_reached":false,"warnings":["` + wantLFAccountSearchEmpty + `"]}`},
			wantCalls: search("nobody@example.org", 10)},
		{name: "a name and an e-mail address together", args: SearchLFAccountsArgs{Query: "jo doe <jo@example.org>"}, matches: three[:1],
			want:      lfAccountCall{json: `{"matches":[{"username":"fixture-one","record_name":"Fixture One"}],"limit_reached":false` + nextStep + `}`},
			wantCalls: search("jo doe <jo@example.org>", 10)},
	}
	for _, mode := range lfAccountFailures {
		cases = append(cases,
			testCase{name: "a name, failed: " + mode.name, args: SearchLFAccountsArgs{Query: "fixture"}, matches: three, fail: mode.err,
				want: lfAccountCall{err: wantLFAccountSearchFailed}, wantCalls: search("fixture", 10)},
			testCase{name: "an e-mail address, failed: " + mode.name, args: SearchLFAccountsArgs{Query: "fixture.one@example.org"}, matches: three, fail: mode.err,
				want: lfAccountCall{err: wantLFAccountSearchFailed}, wantCalls: search("fixture.one@example.org", 10)})
	}
	for _, query := range []string{"", "fi", "  fi   ", strings.Repeat("a", 201)} {
		cases = append(cases, testCase{name: "refused, length: " + query, args: SearchLFAccountsArgs{Query: query},
			want: lfAccountCall{err: wantLFAccountSearchLength}})
	}
	for _, limit := range []int{0, 11, -1} {
		cases = append(cases, testCase{name: "refused, limit", args: SearchLFAccountsArgs{Query: "fixture", Limit: intValue(limit)},
			want: lfAccountCall{err: wantLFAccountSearchLimitRefusal}})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			lookup.matches = tc.matches
			if tc.fail != nil {
				lookup.fail[tc.wantCalls[0].Kind+" "+tc.wantCalls[0].Value] = tc.fail
			}
			setupLFAccountTest(t, lookup)
			if got := callSearchLFAccounts(context.Background(), t, tc.args); got != tc.want {
				t.Errorf("result:\n got %+v\nwant %+v", got, tc.want)
			}
			if !reflect.DeepEqual(lookup.calls, tc.wantCalls) {
				t.Errorf("lookups:\n got %v\nwant %v", lookup.calls, tc.wantCalls)
			}
		})
	}
}

// TestSearchLFAccounts_LimitAsAClientSendsIt pins the limit on raw MCP
// arguments, where a limit left out and a limit of 0 differ: the first
// takes the default of 10, the second is refused before any request, and
// the bounds 1 and 10 are accepted.
func TestSearchLFAccounts_LimitAsAClientSendsIt(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "0.0.1"}, nil)
	RegisterSearchLFAccounts(server)
	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect failed: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	for _, tc := range []struct {
		arguments string
		wantLimit int // 0: refused, no request
	}{
		{`{"query":"fixture"}`, 10},
		{`{"query":"fixture","limit":1}`, 1},
		{`{"query":"fixture","limit":10}`, 10},
		{`{"query":"fixture","limit":0}`, 0},
		{`{"query":"fixture","limit":11}`, 0},
	} {
		lookup := newFakeLFAccountLookup()
		setupLFAccountTest(t, lookup)
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_lf_accounts", Arguments: json.RawMessage(tc.arguments)})
		if err != nil {
			t.Fatalf("%s: CallTool: %v", tc.arguments, err)
		}
		if tc.wantLimit == 0 {
			if !res.IsError || resultText(t, res) != wantLFAccountSearchLimitRefusal || len(lookup.calls) != 0 {
				t.Errorf("%s: want the limit refusal and no request, got %q and %v", tc.arguments, resultText(t, res), lookup.calls)
			}
			continue
		}
		if want := []lfAccountLookupCall{{Kind: "search", Value: "fixture", Limit: tc.wantLimit}}; res.IsError || !reflect.DeepEqual(lookup.calls, want) {
			t.Errorf("%s: lookups = %v (error: %v), want %v", tc.arguments, lookup.calls, res.IsError, want)
		}
	}
}

// TestLFAccountTools_NotConfigured pins the answer of both tools on a server
// started with no message bus address.
func TestLFAccountTools_NotConfigured(t *testing.T) {
	prev := lfAccounts
	t.Cleanup(func() { lfAccounts = prev })
	for _, cfg := range []*LFAccountConfig{nil, {}} {
		SetLFAccountConfig(cfg)
		if lfAccounts != nil {
			t.Fatalf("SetLFAccountConfig(%+v) must leave the tools not configured", cfg)
		}
		if got := callGetLFAccount(context.Background(), t, "fixture-one"); got.err != wantLFAccountNotConfigured {
			t.Errorf("get_lf_account: %+v, want %q", got, wantLFAccountNotConfigured)
		}
		if got := callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Query: "fixture"}); got.err != wantLFAccountNotConfigured {
			t.Errorf("search_lf_accounts: %+v, want %q", got, wantLFAccountNotConfigured)
		}
	}
}

// TestLFAccountResultTypes_AreFixed pins the result types field by field
// (B-10, B-20): a field the auth service adds is not passed on until it is
// added here and to this test; fields are only ever added. The search's
// match has no field called name: the auth service's name is carried as
// record_name. The meeting-invite block is a plain struct, left out when it
// is zero, and not a pointer: a pointer is published as a nullable object.
// The three profile fields are plain strings, left out when they are empty,
// and the sign-in block is, like the administrator block, a pointer, so
// that a block that is not known is left out and false is not (M-8).
func TestLFAccountResultTypes_AreFixed(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  []string
	}{
		{lfAccountResult{}, []string{"status", "message,omitempty", "username,omitempty", "name,omitempty", "organization,omitempty", "job_title,omitempty", "country,omitempty", "blocked,omitempty", "sign_in_blocked,omitempty", "emails,omitzero", "logins,omitzero", "meeting_invite_email,omitzero"}},
		{lfAccountMeetingEmail{}, []string{"status", "email,omitempty", "note"}},
		{lfAccountEmail{}, []string{"email", "primary", "verified"}},
		{lfAccountLogin{}, []string{"provider", "handle,omitempty"}},
		{lfAccountSearchResult{}, []string{"matches", "limit_reached", "next_step,omitempty", "warnings,omitempty"}},
		{lfAccountMatch{}, []string{"username", "record_name,omitempty"}},
	} {
		typ := reflect.TypeOf(tc.value)
		var got []string
		for i := range typ.NumField() {
			got = append(got, typ.Field(i).Tag.Get("json"))
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s JSON fields:\n got %v\nwant %v", typ.Name(), got, tc.want)
		}
	}
	block, ok := reflect.TypeOf(lfAccountResult{}).FieldByName("MeetingInviteEmail")
	if !ok || block.Type != reflect.TypeOf(lfAccountMeetingEmail{}) {
		t.Errorf("lfAccountResult.MeetingInviteEmail must be a plain lfAccountMeetingEmail, got %v", block.Type)
	}
	for _, name := range []string{"Organization", "JobTitle", "Country"} {
		if field, ok := reflect.TypeOf(lfAccountResult{}).FieldByName(name); !ok || field.Type.Kind() != reflect.String {
			t.Errorf("lfAccountResult.%s must be a string, got %v", name, field.Type)
		}
	}
	blocked, _ := reflect.TypeOf(lfAccountResult{}).FieldByName("Blocked")
	if signIn, ok := reflect.TypeOf(lfAccountResult{}).FieldByName("SignInBlocked"); !ok || signIn.Type != blocked.Type || signIn.Type != reflect.TypeOf((*bool)(nil)) {
		t.Errorf("lfAccountResult.SignInBlocked must be a *bool, as Blocked is, got %v", signIn.Type)
	}
}

// TestLFAccountSource_HoldsNoModelOfTheIdentityProvider pins B-9's other
// half: the account is copied, so the server's source names no connection
// and no login provider of the identity provider.
func TestLFAccountSource_HoldsNoModelOfTheIdentityProvider(t *testing.T) {
	paths := []string{"lf_account.go"}
	bus, err := filepath.Glob(filepath.Join("..", "authsvc", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range bus {
		if !strings.HasSuffix(path, "_test.go") {
			paths = append(paths, path)
		}
	}
	if len(paths) < 3 {
		t.Fatalf("found only %v to check", paths)
	}
	banned := []string{
		"Username-Password-Authentication", "google-oauth2", `"github"`, `"oauth2"`, `"auth0"`, "auth0|",
		"is_social", "isSocial", "identities", `"connection"`, ".Connection",
	}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(file)
		for line := 1; scanner.Scan(); line++ {
			// Code only: a comment may name what the code must not.
			code, _, _ := strings.Cut(scanner.Text(), "//")
			for _, word := range banned {
				if strings.Contains(code, word) {
					t.Errorf("%s:%d names %s: the account is copied from the auth service, with no model of the identity provider", path, line, word)
				}
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
	}
}

// lfAccountUseMessage is the message of the use record.
const lfAccountUseMessage = "LF account tool used"

// TestLFAccountTools_UseRecord pins B-15: every call of either tool writes
// exactly one INFO use record with the tool and how it ended, and for a
// search its numbers. No log
// line at debug level, the failures included, holds a username, an e-mail, a
// query, a result or text of the auth service. The record has no key of its
// own for the caller: it carries the caller as the middleware binds it to
// the call's logger, which the server's request-path test holds. A found
// account with the three profile fields and the sign-in block writes the
// record of any found account: none of the four adds a key or a value (M-9).
func TestLFAccountTools_UseRecord(t *testing.T) {
	newLookup := func() *fakeLFAccountLookup {
		lookup := newFakeLFAccountLookup()
		lookup.matches = []authsvc.UserAccountMatch{{Username: "fixture-one", Name: "Fixture One"}, {Username: "fixture-two"}}
		lookup.byUsername["jdoe"] = profileAccount
		lookup.fail["username failing-user"] = &authsvc.LookupError{Subject: "test.user_account.read", Reason: authsvc.ReasonMalformed}
		lookup.fail["search down@example.org"] = &authsvc.LookupError{Subject: "test.user_account.search", Reason: authsvc.ReasonBus, Err: errors.New("nats: no responders available for request")}
		lookup.fail["search broken query"] = &authsvc.LookupError{Subject: "test.user_account.search", Reason: authsvc.ReasonUnavailable}
		lookup.fail["search li na"] = authsvc.ErrSearchRefused
		return lookup
	}
	search := func(outcome string, matches, limit float64, limitReached bool) map[string]any {
		return map[string]any{"tool": "search_lf_accounts", "outcome": outcome, "matches": matches, "limit": limit, "limit_reached": limitReached}
	}
	get := func(outcome string) map[string]any {
		return map[string]any{"tool": "get_lf_account", "outcome": outcome}
	}

	for _, tc := range []struct {
		name       string
		get        string // the username of a get call
		search     *SearchLFAccountsArgs
		noBus      bool
		wantErrors int // ERROR records
		want       map[string]any
	}{
		{name: "get, found", get: "fixture-one", want: map[string]any{"tool": "get_lf_account", "outcome": "found", "meeting_email_failed": false}},
		// M-9: the profile fields and the sign-in block add no key.
		{name: "get, found, with the profile fields and the sign-in block", get: "jdoe", want: map[string]any{"tool": "get_lf_account", "outcome": "found", "meeting_email_failed": false}},
		{name: "get, no account", get: "no-such-user", want: get("no_account")},
		{name: "get, failed", get: "failing-user", wantErrors: 1, want: get("failed")},
		{name: "get, refused", get: "fixture\none", want: get("refused")},
		{name: "get, not configured", get: "fixture-one", noBus: true, want: get("not_configured")},
		{name: "search by name", search: &SearchLFAccountsArgs{Query: "fixture"}, want: search("ok", 2, 10, false)},
		{name: "search by name, limit reached", search: &SearchLFAccountsArgs{Query: "fixture", Limit: intValue(2)}, want: search("ok", 2, 2, true)},
		{name: "search by name, failed", search: &SearchLFAccountsArgs{Query: "broken query"}, wantErrors: 1, want: search("failed", 0, 10, false)},
		{name: "search by name, refused by the service", search: &SearchLFAccountsArgs{Query: "li na", Limit: intValue(5)}, want: search("refused", 0, 5, false)},
		{name: "search by e-mail", search: &SearchLFAccountsArgs{Query: "fixture.one@example.org"}, want: search("ok", 2, 10, false)},
		{name: "search by e-mail, failed", search: &SearchLFAccountsArgs{Query: "down@example.org"}, wantErrors: 1, want: search("failed", 0, 10, false)},
		{name: "search, too short", search: &SearchLFAccountsArgs{Query: "fi"}, want: search("refused", 0, 10, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			ctx := WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			if tc.noBus {
				setupLFAccountTest(t, nil)
			} else {
				setupLFAccountTest(t, newLookup())
			}

			var err error
			if tc.search != nil {
				_, _, err = handleSearchLFAccounts(ctx, &mcp.CallToolRequest{}, *tc.search)
			} else {
				_, _, err = handleGetLFAccount(ctx, &mcp.CallToolRequest{}, GetLFAccountArgs{Username: tc.get})
			}

			var use []map[string]any
			errorRecords := 0
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				var record map[string]any
				if jErr := json.Unmarshal([]byte(line), &record); jErr != nil {
					t.Fatalf("log line is not JSON: %s", line)
				}
				switch record["level"] {
				case "INFO":
					use = append(use, record)
				case "ERROR":
					errorRecords++
				}
			}
			if len(use) != 1 || use[0]["msg"] != lfAccountUseMessage {
				t.Fatalf("want exactly one INFO record, the use record, got:\n%s", logs.String())
			}
			for _, key := range []string{"time", "level", "msg"} {
				delete(use[0], key)
			}
			if !reflect.DeepEqual(use[0], tc.want) {
				t.Errorf("use record:\n got %v\nwant %v", use[0], tc.want)
			}
			if errorRecords != tc.wantErrors {
				t.Errorf("want %d ERROR record(s), got %d:\n%s", tc.wantErrors, errorRecords, logs.String())
			}

			texts := []string{logs.String()}
			if err != nil {
				texts = append(texts, err.Error())
			}
			for _, text := range texts {
				for _, data := range []string{
					"fixture", "Fixture One", "no-such-user", "failing-user", "down@",
					"example.org", "broken query", "li na", "google",
					"jdoe", "Jo Doe", "Example Corp", "Engineer", "Spain",
				} {
					if strings.Contains(text, data) {
						t.Errorf("%q must not appear in a log record or an error:\n%s", data, text)
					}
				}
			}
		})
	}
}

// TestLFAccountTools_Listing pins what a client reads in tools/list for
// both tools: the name, the read-only hint, the title, the description and
// the parameter texts by value, each description at its measured size, the
// required parameters, an output schema, and that the two descriptions name
// their step and each other. The meeting-invite block of get_lf_account is
// published as an object, not a nullable one, and is not required: only a
// found account has it. The three profile fields of get_lf_account are
// published as strings and the sign-in block with the very schema of the
// administrator block; none of the four is required (M-8).
func TestLFAccountTools_Listing(t *testing.T) {
	for _, tc := range []struct {
		tool        *mcp.Tool
		title       string
		step        string
		description string
		bytes       int
		params      map[string]string
		required    []string
		outputKeys  []string
		objects     []string    // output-schema entries that are an object only, and not required
		stringKeys  []string    // output-schema entries that are a string only, and not required
		sameSchema  [][2]string // output-schema entries with the schema of another entry, and not required
		names       string      // the other tool
	}{
		{
			tool: listRegisteredTool(t, "get_lf_account", RegisterGetLFAccount), title: "Get LF Account", step: "Retrieve step:",
			description: wantGetLFAccountDescription, bytes: wantGetLFAccountDescriptionBytes,
			params:     map[string]string{"username": wantGetLFAccountUsernameParam},
			required:   []string{"username"},
			outputKeys: []string{`"status"`, `"message"`, `"username"`, `"name"`, `"organization"`, `"job_title"`, `"country"`, `"blocked"`, `"sign_in_blocked"`, `"emails"`, `"primary"`, `"verified"`, `"logins"`, `"provider"`, `"handle"`, `"meeting_invite_email"`, `"note"`},
			objects:    []string{"meeting_invite_email"},
			stringKeys: []string{"organization", "job_title", "country"},
			sameSchema: [][2]string{{"sign_in_blocked", "blocked"}},
			names:      "search_lf_accounts",
		},
		{
			tool: listRegisteredTool(t, "search_lf_accounts", RegisterSearchLFAccounts), title: "Search LF Accounts", step: "Find step:",
			description: wantSearchLFAccountsDescription, bytes: wantSearchLFAccountsDescriptionBytes,
			params:     map[string]string{"query": wantSearchLFAccountsQueryParam, "limit": wantSearchLFAccountsLimitParam},
			required:   []string{"query"},
			outputKeys: []string{`"matches"`, `"limit_reached"`, `"username"`, `"record_name"`, `"next_step"`, `"warnings"`},
			names:      "get_lf_account",
		},
	} {
		name := tc.tool.Name
		if tc.tool.Annotations == nil || !tc.tool.Annotations.ReadOnlyHint || tc.tool.Annotations.Title != tc.title {
			t.Errorf("%s must be registered read-only with the title %q, got %+v", name, tc.title, tc.tool.Annotations)
		}
		if tc.tool.Description != tc.description {
			t.Errorf("%s description:\n got %q\nwant %q", name, tc.tool.Description, tc.description)
		}
		if n := len(tc.tool.Description); n != tc.bytes {
			t.Errorf("%s description is %d bytes; its measured size, and its ceiling, is %d", name, n, tc.bytes)
		}
		if !strings.HasPrefix(tc.tool.Description, tc.step) || !strings.Contains(tc.tool.Description, tc.names) {
			t.Errorf("%s description must open with %q and name %s", name, tc.step, tc.names)
		}
		for param, want := range tc.params {
			if got := schemaPropertyDescription(t, tc.tool, param); got != want {
				t.Errorf("%s.%s: %q", name, param, got)
			}
		}
		if props := schemaProperties(t, tc.tool); len(props) != len(tc.params) {
			t.Errorf("%s: want exactly the parameters %v, got %v", name, tc.params, props)
		}
		if required := schemaRequired(t, tc.tool); !reflect.DeepEqual(required, tc.required) {
			t.Errorf("%s: required = %v, want %v", name, required, tc.required)
		}
		rawOut, err := json.Marshal(tc.tool.OutputSchema)
		if err != nil {
			t.Fatalf("marshal output schema: %v", err)
		}
		for _, key := range tc.outputKeys {
			if !strings.Contains(string(rawOut), key) {
				t.Errorf("%s: the published output schema must describe %s: %s", name, key, rawOut)
			}
		}
		if name == "search_lf_accounts" && strings.Contains(string(rawOut), `"name"`) {
			t.Errorf("search_lf_accounts must publish no field called name: %s", rawOut)
		}
		var output struct {
			Properties map[string]struct {
				Type json.RawMessage `json:"type"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(rawOut, &output); err != nil {
			t.Fatalf("parse output schema: %v", err)
		}
		for _, key := range tc.objects {
			if got := string(output.Properties[key].Type); got != `"object"` {
				t.Errorf("%s: the output schema's %s must be of type object only, got %s", name, key, got)
			}
			if slices.Contains(output.Required, key) {
				t.Errorf("%s: the output schema must not require %s: %v", name, key, output.Required)
			}
		}
		for _, key := range tc.stringKeys {
			if got := string(output.Properties[key].Type); got != `"string"` {
				t.Errorf("%s: the output schema's %s must be of type string only, got %s", name, key, got)
			}
			if slices.Contains(output.Required, key) {
				t.Errorf("%s: the output schema must not require %s: %v", name, key, output.Required)
			}
		}
		var schemas struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(rawOut, &schemas); err != nil {
			t.Fatalf("parse output schema: %v", err)
		}
		for _, pair := range tc.sameSchema {
			key, other := pair[0], pair[1]
			if got, want := string(schemas.Properties[key]), string(schemas.Properties[other]); got == "" || got != want {
				t.Errorf("%s: the output schema's %s must have the schema of %s:\n got %s\nwant %s", name, key, other, got, want)
			}
			if slices.Contains(output.Required, key) || slices.Contains(output.Required, other) {
				t.Errorf("%s: the output schema must require neither %s nor %s: %v", name, key, other, output.Required)
			}
		}
	}
}

// TestLFAccountTexts_SayWhatTheToolsDoAndNothingElse pins every
// caller-facing text of the two tools against the words they must not use:
// none says who may call the tools, none calls a list of matches the top
// ones (the search returns some of the matches, in no order of closeness),
// and the refusal of a query restates no term rule of the auth service. The
// texts follow the two steps: no account on a get points back to the search,
// and a match points on to the get.
func TestLFAccountTexts_SayWhatTheToolsDoAndNothingElse(t *testing.T) {
	got := []string{
		getLFAccountDescription, lfAccountNoAccountMessage, lfAccountNotConfiguredError,
		lfAccountFailedError, lfAccountBadUsernameError,
		lfAccountMeetingEmailSetNote, lfAccountMeetingEmailNotSetNote,
		lfAccountMeetingEmailNoV1UserNote, lfAccountMeetingEmailUnavailableNote,
		searchLFAccountsDescription, lfAccountSearchNextStep, lfAccountSearchEmptyWarning,
		lfAccountSearchLimitWarning, lfAccountSearchFailedError,
		lfAccountSearchLengthError, lfAccountSearchLimitError, lfAccountSearchRefusedError,
	}
	pinned := map[string]bool{}
	for _, text := range lfAccountCallerFacingTexts {
		pinned[text] = true
	}
	for _, text := range got {
		if !pinned[text] {
			t.Errorf("a caller-facing text is not pinned by value in this file: %q", text)
		}
	}

	banned := regexp.MustCompile(`(?i)\b(staff|contractors?|employees?|top|best|closest|insights)\b|%`)
	for _, text := range lfAccountCallerFacingTexts {
		if hit := banned.FindString(text); hit != "" {
			t.Errorf("caller-facing text must not contain %q: %q", hit, text)
		}
	}
	for _, word := range []string{"3", "three", "term"} {
		if strings.Contains(wantLFAccountSearchRefused, word) {
			t.Errorf("the refusal must not restate a term rule of the auth service (%q)", word)
		}
	}
	if !strings.Contains(wantLFAccountNoAccount, "search_lf_accounts") || !strings.Contains(wantLFAccountSearchNextStep, "get_lf_account") {
		t.Error("no account on a get must point to search_lf_accounts, and a match to get_lf_account")
	}
	// The search is broad on purpose: its description must not let a match by
	// e-mail read as proof that the address belongs to the account.
	for _, phrase := range []string{"not proof", "unverified", "verified mark"} {
		if !strings.Contains(wantSearchLFAccountsDescription, phrase) {
			t.Errorf("the search description must say a match by e-mail is a lead, not proof (%q)", phrase)
		}
	}
}
