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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The texts below are pinned by value: they are what a caller reads. Each
// description's ceiling is its measured size.
const (
	wantGetLFAccountsDescription      = "Look up LF accounts (LFID) live by exact e-mail address or exact LF username: up to 10 per call across emails and usernames. Each identifier gets one result with status found, no_account or lookup_failed. found returns the LF username, the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username) and whether an administrator blocked the account. To find an account by name, use search_lf_accounts."
	wantGetLFAccountsDescriptionBytes = 450
	wantGetLFAccountsEmailsParam      = "E-mail addresses to look up, each matched exactly against the verified primary or linked e-mails of an account"
	wantGetLFAccountsUsernamesParam   = "LF usernames to look up, each matched exactly, including case"
	wantLFAccountNoAccountEmail       = "No LF account was found with this e-mail as a verified primary or linked address. An account that holds it unverified is not matched."
	wantLFAccountNoAccountUsername    = "No LF account was found with this username. Usernames are matched exactly, including case."
	wantLFAccountLookupFailed         = "The lookup could not be completed. This says nothing about whether an account exists; try again."
	wantLFAccountPartialWarning       = "Some lookups could not be completed (status lookup_failed). They say nothing about whether those accounts exist; try them again."
	wantLFAccountAllFailedError       = "Error: LF account lookup could not be completed. This says nothing about whether any account exists. Try again later."
	wantLFAccountNotConfigured        = "Error: LF account lookup is not configured on this server"
	wantLFAccountNoIdentifiers        = "Error: provide at least one e-mail address in emails or one LF username in usernames"
	wantLFAccountTooMany              = "Error: at most 10 identifiers per call (emails and usernames together); split the list into several calls"

	wantSearchLFAccountsDescription      = "Search LF accounts (LFID) live by name: matches the start of an account's name, given name, family name or LF username. Returns up to 10 matches, each with the LF username and the name on the account's sign-in record. get_lf_accounts takes a username and shows the account, with its display name. No search by e-mail address: get_lf_accounts takes an exact e-mail."
	wantSearchLFAccountsDescriptionBytes = 364
	wantSearchLFAccountsNameParam        = "The start of a name, given name, family name or LF username: 3 to 200 characters, not an e-mail address"
	wantSearchLFAccountsLimitParam       = "Maximum number of matches to return, 1 to 10 (default 10)"
	wantLFAccountSearchEmpty             = "Nothing matched this search. get_lf_accounts takes an exact LF username or e-mail address."
	wantLFAccountSearchLimit             = "More accounts may match this search than are listed. Add a word to narrow it, or give the exact LF username to get_lf_accounts."
	wantLFAccountSearchFailed            = "Error: LF account search could not be completed. This says nothing about whether any account matches. Try again later."
	wantLFAccountSearchEmail             = "Error: name does not take an e-mail address. get_lf_accounts takes an exact e-mail address."
	wantLFAccountSearchLength            = "Error: name must be 3 to 200 characters"
	wantLFAccountSearchLimitRefusal      = "Error: limit must be between 1 and 10"
	wantLFAccountSearchRefused           = "Error: this search was not accepted. Search with the start of a name, given name, family name or LF username, in fewer or longer words. get_lf_accounts takes an exact LF username or e-mail address."
)

// lfAccountCallerFacingTexts is every text a caller of the two tools can
// read, apart from the positions in the two per-identifier refusals.
var lfAccountCallerFacingTexts = []string{
	wantGetLFAccountsDescription, wantGetLFAccountsEmailsParam, wantGetLFAccountsUsernamesParam,
	wantLFAccountNoAccountEmail, wantLFAccountNoAccountUsername, wantLFAccountLookupFailed,
	wantLFAccountPartialWarning, wantLFAccountAllFailedError, wantLFAccountNotConfigured,
	wantLFAccountNoIdentifiers, wantLFAccountTooMany,
	"Error: emails[0] is not an e-mail address", "Error: usernames[0] is not an LF username",
	wantSearchLFAccountsDescription, wantSearchLFAccountsNameParam, wantSearchLFAccountsLimitParam,
	wantLFAccountSearchEmpty, wantLFAccountSearchLimit, wantLFAccountSearchFailed,
	wantLFAccountSearchEmail, wantLFAccountSearchLength, wantLFAccountSearchLimitRefusal,
	wantLFAccountSearchRefused,
}

// lfAccountLookupCall is one lookup the fake received.
type lfAccountLookupCall struct {
	Kind  string // "email", "username" or "search"
	Value string
	Limit int // search only
}

// fakeLFAccountLookup stands in for the auth-service client. It knows the
// accounts in byEmail and byUsername and answers authsvc.ErrNoAccount for
// any other identifier; fail[kind+" "+value] replaces one answer with an
// error. It records every lookup.
type fakeLFAccountLookup struct {
	byEmail    map[string]authsvc.UserAccount // lower-cased e-mail
	byUsername map[string]authsvc.UserAccount
	matches    []authsvc.UserAccountMatch
	fail       map[string]error
	calls      []lfAccountLookupCall
}

func (f *fakeLFAccountLookup) AccountByEmail(ctx context.Context, email string) (authsvc.UserAccount, error) {
	f.calls = append(f.calls, lfAccountLookupCall{Kind: "email", Value: email})
	if err := ctx.Err(); err != nil {
		return authsvc.UserAccount{}, &authsvc.LookupError{Subject: "test.email_to_sub", Reason: authsvc.ReasonBus, Err: err}
	}
	if err, ok := f.fail["email "+email]; ok {
		return authsvc.UserAccount{}, err
	}
	if account, ok := f.byEmail[strings.ToLower(email)]; ok {
		return account, nil
	}
	return authsvc.UserAccount{}, authsvc.ErrNoAccount
}

func (f *fakeLFAccountLookup) AccountByUsername(ctx context.Context, username string) (authsvc.UserAccount, error) {
	f.calls = append(f.calls, lfAccountLookupCall{Kind: "username", Value: username})
	if err := ctx.Err(); err != nil {
		return authsvc.UserAccount{}, &authsvc.LookupError{Subject: "test.user_account.read", Reason: authsvc.ReasonBus, Err: err}
	}
	if err, ok := f.fail["username "+username]; ok {
		return authsvc.UserAccount{}, err
	}
	if account, ok := f.byUsername[username]; ok {
		return account, nil
	}
	return authsvc.UserAccount{}, authsvc.ErrNoAccount
}

func (f *fakeLFAccountLookup) SearchAccounts(ctx context.Context, query string, limit int) ([]authsvc.UserAccountMatch, error) {
	f.calls = append(f.calls, lfAccountLookupCall{Kind: "search", Value: query, Limit: limit})
	if err := ctx.Err(); err != nil {
		return nil, &authsvc.LookupError{Subject: "test.user_account.search", Reason: authsvc.ReasonBus, Err: err}
	}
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
		byEmail: map[string]authsvc.UserAccount{
			"fixture.one@example.org": fixtureOne,
			"fixture.two@example.org": fixtureTwo,
		},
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

// assertOneTextBlock holds a successful result to the result contract:
// exactly one TextContent, the indented JSON of the structured output.
func assertOneTextBlock(t *testing.T, res *mcp.CallToolResult, out any) {
	t.Helper()
	if res == nil || len(res.Content) != 1 {
		t.Fatalf("want exactly one content block, got %+v", res)
	}
	if res.IsError {
		t.Fatalf("a successful call must not be an error result: %s", resultText(t, res))
	}
	want, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatalf("marshal output: %v", err)
	}
	if got := resultText(t, res); got != string(want) {
		t.Errorf("the text block must be the indented JSON of the structured output:\n got %s\nwant %s", got, want)
	}
}

// callGetLFAccounts calls the handler and holds its result to the contract:
// a failure returns no result and the zero output next to its error.
func callGetLFAccounts(ctx context.Context, t *testing.T, args GetLFAccountsArgs) (lfAccountsResult, error) {
	t.Helper()
	res, out, err := handleGetLFAccounts(ctx, &mcp.CallToolRequest{}, args)
	if err != nil {
		if res != nil {
			t.Errorf("a failed call must return no result next to its error, got %+v", res)
		}
		if !reflect.DeepEqual(out, lfAccountsResult{}) {
			t.Errorf("a failed call must return the zero output, got %+v", out)
		}
		return out, err
	}
	assertOneTextBlock(t, res, out)
	return out, nil
}

func callSearchLFAccounts(ctx context.Context, t *testing.T, args SearchLFAccountsArgs) (lfAccountSearchResult, error) {
	t.Helper()
	res, out, err := handleSearchLFAccounts(ctx, &mcp.CallToolRequest{}, args)
	if err != nil {
		if res != nil {
			t.Errorf("a failed call must return no result next to its error, got %+v", res)
		}
		if !reflect.DeepEqual(out, lfAccountSearchResult{}) {
			t.Errorf("a failed call must return the zero output, got %+v", out)
		}
		return out, err
	}
	assertOneTextBlock(t, res, out)
	return out, nil
}

var (
	wantFixtureOneByEmail = lfAccountEntry{
		Identifier: "fixture.one@example.org",
		Kind:       "email",
		Status:     "found",
		Username:   "fixture-one",
		Name:       "Fixture One",
		Blocked:    boolValue(true),
		Emails: []lfAccountEmail{
			{Email: "fixture.one@example.org", Primary: true, Verified: true},
			{Email: "fixture.one@old.example.org", Primary: false, Verified: false},
		},
		Logins: []lfAccountLogin{
			{Provider: "github", Handle: "fixture-one-gh"},
			{Provider: "google-oauth2"},
		},
	}
	wantFixtureTwoByUsername = lfAccountEntry{
		Identifier: "fixture-two",
		Kind:       "username",
		Status:     "found",
		Username:   "fixture-two",
		Emails:     []lfAccountEmail{},
		Logins:     []lfAccountLogin{},
	}
)

// TestGetLFAccounts_FoundByEmailAndByUsername pins the found outcome (B-2,
// B-3, B-9): the entry holds exactly what the auth service returned, copied;
// results come e-mails first, each list as given; one lookup per identifier.
func TestGetLFAccounts_FoundByEmailAndByUsername(t *testing.T) {
	lookup := newFakeLFAccountLookup()
	setupLFAccountTest(t, lookup)

	out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{
		Emails:    []string{"fixture.one@example.org"},
		Usernames: []string{"fixture-two"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := lfAccountsResult{
		Results:  []lfAccountEntry{wantFixtureOneByEmail, wantFixtureTwoByUsername},
		Warnings: []string{},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("result:\n got %+v\nwant %+v", out, want)
	}
	wantCalls := []lfAccountLookupCall{
		{Kind: "email", Value: "fixture.one@example.org"},
		{Kind: "username", Value: "fixture-two"},
	}
	if !reflect.DeepEqual(lookup.calls, wantCalls) {
		t.Errorf("lookups:\n got %v\nwant %v", lookup.calls, wantCalls)
	}

	// The text a caller reads, key by key.
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	const wantJSON = `{"results":[` +
		`{"identifier":"fixture.one@example.org","kind":"email","status":"found","username":"fixture-one","name":"Fixture One","blocked":true,` +
		`"emails":[{"email":"fixture.one@example.org","primary":true,"verified":true},{"email":"fixture.one@old.example.org","primary":false,"verified":false}],` +
		`"logins":[{"provider":"github","handle":"fixture-one-gh"},{"provider":"google-oauth2"}]},` +
		`{"identifier":"fixture-two","kind":"username","status":"found","username":"fixture-two","emails":[],"logins":[]}` +
		`],"warnings":[]}`
	if string(raw) != wantJSON {
		t.Errorf("result JSON:\n got %s\nwant %s", raw, wantJSON)
	}
}

// TestGetLFAccounts_NoAccount pins the no_account outcome for both kinds
// (B-4), its texts, and that it carries no account field.
func TestGetLFAccounts_NoAccount(t *testing.T) {
	lookup := newFakeLFAccountLookup()
	setupLFAccountTest(t, lookup)

	out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{
		Emails:    []string{"nobody@example.org"},
		Usernames: []string{"no-such-user"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := lfAccountsResult{
		Results: []lfAccountEntry{
			{Identifier: "nobody@example.org", Kind: "email", Status: "no_account", Message: wantLFAccountNoAccountEmail},
			{Identifier: "no-such-user", Kind: "username", Status: "no_account", Message: wantLFAccountNoAccountUsername},
		},
		Warnings: []string{},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("result:\n got %+v\nwant %+v", out, want)
	}
	if len(lookup.calls) != 2 {
		t.Errorf("want one lookup per identifier, got %v", lookup.calls)
	}
}

// lfAccountFailures is every kind of failure a lookup can return. None of
// them is an answer about the account. unreachable says whether the failure
// ends the list.
var lfAccountFailures = []struct {
	name        string
	err         error
	unreachable bool
}{
	{"bus error", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonBus, Err: errors.New("nats: no responders available for request")}, true},
	{"time-out", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonTimeout, Err: context.DeadlineExceeded}, true},
	{"unavailable", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonUnavailable}, true},
	{"invalid request or another service error", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonService}, false},
	{"a reply that is not JSON, has no success key, or is a success with no data", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonMalformed}, false},
	{"user not found on the read after a found e-mail", &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonInconsistent}, false},
	{"an error of an unknown kind", errors.New("unexpected"), true},
}

// TestGetLFAccounts_FailureIsNeverNoAccount pins the rule the tool exists
// under (B-5, B-6): a lookup that could not be completed reads
// lookup_failed, with no account field, next to the results of the lookups
// that did complete, and never reads no_account or found.
func TestGetLFAccounts_FailureIsNeverNoAccount(t *testing.T) {
	for _, mode := range lfAccountFailures {
		for _, kind := range []string{"email", "username"} {
			t.Run(mode.name+", by "+kind, func(t *testing.T) {
				lookup := newFakeLFAccountLookup()
				setupLFAccountTest(t, lookup)
				// The failing identifier comes last, so a failure that ends
				// the list still leaves the first result standing.
				args := GetLFAccountsArgs{Emails: []string{"fixture.one@example.org"}, Usernames: []string{"failing-user"}}
				failed := lfAccountEntry{Identifier: "failing-user", Kind: "username", Status: "lookup_failed", Message: wantLFAccountLookupFailed}
				lookup.fail["username failing-user"] = mode.err
				wantResults := []lfAccountEntry{wantFixtureOneByEmail, failed}
				if kind == "email" {
					args = GetLFAccountsArgs{Emails: []string{"fixture.one@example.org", "failing@example.org"}}
					failed = lfAccountEntry{Identifier: "failing@example.org", Kind: "email", Status: "lookup_failed", Message: wantLFAccountLookupFailed}
					lookup.fail["email failing@example.org"] = mode.err
					wantResults = []lfAccountEntry{wantFixtureOneByEmail, failed}
				}

				out, err := callGetLFAccounts(context.Background(), t, args)
				if err != nil {
					t.Fatalf("a partial failure must not fail the call: %v", err)
				}
				want := lfAccountsResult{Results: wantResults, Warnings: []string{wantLFAccountPartialWarning}}
				if !reflect.DeepEqual(out, want) {
					t.Errorf("result:\n got %+v\nwant %+v", out, want)
				}
			})
		}
	}
}

// TestGetLFAccounts_StopsAtTheFirstUnreachableFailure pins what happens to
// the rest of a list (B-7): after a failure that says the auth service
// cannot be asked (the bus, a time-out, an unavailable reply) the remaining
// identifiers are marked lookup_failed without being asked; after any other
// failure the list goes on. Nothing is retried.
func TestGetLFAccounts_StopsAtTheFirstUnreachableFailure(t *testing.T) {
	for _, mode := range lfAccountFailures {
		t.Run("first of three: "+mode.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			lookup.fail["username failing-user"] = mode.err
			setupLFAccountTest(t, lookup)

			out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{
				Usernames: []string{"failing-user", "fixture-one", "fixture-two"},
			})
			if mode.unreachable {
				if err == nil || err.Error() != wantLFAccountAllFailedError {
					t.Errorf("error = %v, want %q", err, wantLFAccountAllFailedError)
				}
				if want := []lfAccountLookupCall{{Kind: "username", Value: "failing-user"}}; !reflect.DeepEqual(lookup.calls, want) {
					t.Errorf("lookups:\n got %v\nwant %v (nothing asked after the failure, nothing retried)", lookup.calls, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(lookup.calls) != 3 {
				t.Errorf("want three lookups, got %v", lookup.calls)
			}
			statuses := []string{out.Results[0].Status, out.Results[1].Status, out.Results[2].Status}
			if want := []string{"lookup_failed", "found", "found"}; !reflect.DeepEqual(statuses, want) {
				t.Errorf("statuses = %v, want %v", statuses, want)
			}
		})
	}

	t.Run("second of three: unavailable", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		lookup.fail["username failing-user"] = &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonUnavailable}
		setupLFAccountTest(t, lookup)

		out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{
			Usernames: []string{"fixture-two", "failing-user", "fixture-one"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := lfAccountsResult{
			Results: []lfAccountEntry{
				wantFixtureTwoByUsername,
				{Identifier: "failing-user", Kind: "username", Status: "lookup_failed", Message: wantLFAccountLookupFailed},
				{Identifier: "fixture-one", Kind: "username", Status: "lookup_failed", Message: wantLFAccountLookupFailed},
			},
			Warnings: []string{wantLFAccountPartialWarning},
		}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("result:\n got %+v\nwant %+v", out, want)
		}
		if len(lookup.calls) != 2 {
			t.Errorf("the third identifier must not be asked, got %v", lookup.calls)
		}
	})
}

// TestGetLFAccounts_NoAccountInTheMiddleDoesNotStopTheList pins B-8: three
// identifiers, the second unknown to the auth service: three lookups, the
// statuses found, no_account, found, and no warning.
func TestGetLFAccounts_NoAccountInTheMiddleDoesNotStopTheList(t *testing.T) {
	lookup := newFakeLFAccountLookup()
	setupLFAccountTest(t, lookup)

	out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{
		Usernames: []string{"fixture-one", "no-such-user", "fixture-two"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(lookup.calls) != 3 {
		t.Errorf("want three lookups, got %v", lookup.calls)
	}
	var statuses []string
	for _, entry := range out.Results {
		statuses = append(statuses, entry.Status)
	}
	if want := []string{"found", "no_account", "found"}; !reflect.DeepEqual(statuses, want) {
		t.Errorf("statuses = %v, want %v", statuses, want)
	}
	if out.Warnings == nil || len(out.Warnings) != 0 {
		t.Errorf("want an empty warnings list, got %#v", out.Warnings)
	}
}

// TestGetLFAccounts_AllFailedIsAToolError pins what a caller sees when no
// lookup of the call could be completed: a tool error and no result, so
// nothing reads as an answer.
func TestGetLFAccounts_AllFailedIsAToolError(t *testing.T) {
	for _, mode := range lfAccountFailures {
		t.Run(mode.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			lookup.fail["email fixture.one@example.org"] = mode.err
			setupLFAccountTest(t, lookup)

			_, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{Emails: []string{"fixture.one@example.org"}})
			if err == nil || err.Error() != wantLFAccountAllFailedError {
				t.Errorf("error = %v, want %q", err, wantLFAccountAllFailedError)
			}
		})
	}
	t.Run("a cancelled call", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		setupLFAccountTest(t, lookup)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := callGetLFAccounts(ctx, t, GetLFAccountsArgs{
			Emails:    []string{"fixture.one@example.org", "nobody@example.org"},
			Usernames: []string{"fixture-two"},
		})
		if err == nil || err.Error() != wantLFAccountAllFailedError {
			t.Errorf("error = %v, want %q", err, wantLFAccountAllFailedError)
		}
		if len(lookup.calls) != 1 {
			t.Errorf("want one lookup, got %v", lookup.calls)
		}
	})
	t.Run("a no_account next to a failure is not all failed", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		lookup.fail["email fixture.one@example.org"] = &authsvc.LookupError{Subject: "test.subject", Reason: authsvc.ReasonMalformed}
		setupLFAccountTest(t, lookup)
		out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{Emails: []string{"fixture.one@example.org", "nobody@example.org"}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := lfAccountsResult{
			Results: []lfAccountEntry{
				{Identifier: "fixture.one@example.org", Kind: "email", Status: "lookup_failed", Message: wantLFAccountLookupFailed},
				{Identifier: "nobody@example.org", Kind: "email", Status: "no_account", Message: wantLFAccountNoAccountEmail},
			},
			Warnings: []string{wantLFAccountPartialWarning},
		}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("result:\n got %+v\nwant %+v", out, want)
		}
	})
}

// TestGetLFAccounts_RefusesBeforeAnyRequest pins the validation (B-11): a
// call with no identifier, too many, or one that is not an e-mail address
// or an LF username is refused whole, naming the position and never the
// value, and nothing is asked of the auth service.
func TestGetLFAccounts_RefusesBeforeAnyRequest(t *testing.T) {
	eleven := make([]string, 11)
	for i := range eleven {
		eleven[i] = fmt.Sprintf("user-%d", i)
	}
	for _, tc := range []struct {
		name string
		args GetLFAccountsArgs
		want string
	}{
		{"no identifier", GetLFAccountsArgs{}, wantLFAccountNoIdentifiers},
		{"empty lists", GetLFAccountsArgs{Emails: []string{}, Usernames: []string{}}, wantLFAccountNoIdentifiers},
		{"eleven usernames", GetLFAccountsArgs{Usernames: eleven}, wantLFAccountTooMany},
		{"eleven across both lists", GetLFAccountsArgs{Emails: []string{"a@example.org"}, Usernames: eleven[:10]}, wantLFAccountTooMany},
		{"blank e-mail", GetLFAccountsArgs{Emails: []string{"  "}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail with no at sign", GetLFAccountsArgs{Emails: []string{"a@example.org", "fixture-one"}}, "Error: emails[1] is not an e-mail address"},
		{"e-mail with two at signs", GetLFAccountsArgs{Emails: []string{"a@@example.org"}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail with no local part", GetLFAccountsArgs{Emails: []string{"@example.org"}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail with no domain", GetLFAccountsArgs{Emails: []string{"a@"}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail with a space", GetLFAccountsArgs{Emails: []string{"a b@example.org"}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail with a pipe", GetLFAccountsArgs{Emails: []string{"auth0|a@example.org"}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail with a control character", GetLFAccountsArgs{Emails: []string{"a\x00@example.org"}}, "Error: emails[0] is not an e-mail address"},
		{"e-mail over 254 bytes", GetLFAccountsArgs{Emails: []string{strings.Repeat("a", 243) + "@example.org"}}, "Error: emails[0] is not an e-mail address"},
		{"blank username", GetLFAccountsArgs{Usernames: []string{"fixture-one", ""}}, "Error: usernames[1] is not an LF username"},
		{"username with a slash", GetLFAccountsArgs{Usernames: []string{"fixture/one"}}, "Error: usernames[0] is not an LF username"},
		{"username with a space", GetLFAccountsArgs{Usernames: []string{"fixture one"}}, "Error: usernames[0] is not an LF username"},
		{"username with a newline", GetLFAccountsArgs{Usernames: []string{"fixture\none"}}, "Error: usernames[0] is not an LF username"},
		{"a user ID, not a username", GetLFAccountsArgs{Usernames: []string{"auth0|fixture-one"}}, "Error: usernames[0] is not an LF username"},
		{"a signed token, not a username", GetLFAccountsArgs{Usernames: []string{"aaaa.bbbb.cc=="}}, "Error: usernames[0] is not an LF username"},
		{"username over 128 characters", GetLFAccountsArgs{Usernames: []string{strings.Repeat("a", 129)}}, "Error: usernames[0] is not an LF username"},
		{"username that is not valid text", GetLFAccountsArgs{Usernames: []string{"fixture\xffone"}}, "Error: usernames[0] is not an LF username"},
		{"a refused username after valid e-mails", GetLFAccountsArgs{Emails: []string{"fixture.one@example.org"}, Usernames: []string{"fixture-two", "a b"}}, "Error: usernames[1] is not an LF username"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			setupLFAccountTest(t, lookup)
			_, err := callGetLFAccounts(context.Background(), t, tc.args)
			if err == nil || err.Error() != tc.want {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if len(lookup.calls) != 0 {
				t.Errorf("a refused call must ask nothing of the auth service, got %v", lookup.calls)
			}
		})
	}
}

// TestGetLFAccounts_AcceptsTheUsernameCharacters pins the characters an LF
// username may hold: letters, digits and . _ - + ' @, up to 128 of them.
func TestGetLFAccounts_AcceptsTheUsernameCharacters(t *testing.T) {
	lookup := newFakeLFAccountLookup()
	setupLFAccountTest(t, lookup)
	usernames := []string{"a+b", "a-b", "o'neil", "first.middle.last", "under_score", "user@example.org", "Ünïcode9", strings.Repeat("a", 128)}
	out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{Usernames: usernames})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out.Results) != len(usernames) || len(lookup.calls) != len(usernames) {
		t.Errorf("want %d results and lookups, got %d and %d", len(usernames), len(out.Results), len(lookup.calls))
	}
	for i, call := range lookup.calls {
		if call.Value != usernames[i] {
			t.Errorf("lookup %d asked for %q, want %q unchanged", i, call.Value, usernames[i])
		}
	}
}

// TestGetLFAccounts_AcceptsTenAndTrimsAndDeduplicates pins the cap from the
// inside (ten identifiers are accepted), that surrounding white space is
// dropped, and that a repeated identifier is looked up and reported once:
// e-mails compare without case, usernames with it.
func TestGetLFAccounts_AcceptsTenAndTrimsAndDeduplicates(t *testing.T) {
	lookup := newFakeLFAccountLookup()
	setupLFAccountTest(t, lookup)

	ten := make([]string, 10)
	for i := range ten {
		ten[i] = fmt.Sprintf("no-such-user-%d", i)
	}
	out, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{Usernames: ten})
	if err != nil {
		t.Fatalf("ten identifiers must be accepted: %v", err)
	}
	if len(out.Results) != 10 {
		t.Errorf("want 10 results, got %d", len(out.Results))
	}

	// Twelve given, three distinct: the cap counts the distinct ones.
	lookup.calls = nil
	out, err = callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{
		Emails:    []string{"  nobody@example.org ", "NOBODY@example.org", "nobody@example.org", "nobody@example.org", "nobody@example.org", "nobody@example.org"},
		Usernames: []string{" no-such-user", "no-such-user", "No-Such-User", "no-such-user", "no-such-user", "no-such-user"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := lfAccountsResult{
		Results: []lfAccountEntry{
			{Identifier: "nobody@example.org", Kind: "email", Status: "no_account", Message: wantLFAccountNoAccountEmail},
			{Identifier: "no-such-user", Kind: "username", Status: "no_account", Message: wantLFAccountNoAccountUsername},
			{Identifier: "No-Such-User", Kind: "username", Status: "no_account", Message: wantLFAccountNoAccountUsername},
		},
		Warnings: []string{},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("result:\n got %+v\nwant %+v", out, want)
	}
	if len(lookup.calls) != 3 {
		t.Errorf("want 3 lookups (one per distinct identifier), got %v", lookup.calls)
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
		_, err := callGetLFAccounts(context.Background(), t, GetLFAccountsArgs{Usernames: []string{"fixture-one"}})
		if err == nil || err.Error() != wantLFAccountNotConfigured {
			t.Errorf("get_lf_accounts: error = %v, want %q", err, wantLFAccountNotConfigured)
		}
		_, err = callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Name: "fixture"})
		if err == nil || err.Error() != wantLFAccountNotConfigured {
			t.Errorf("search_lf_accounts: error = %v, want %q", err, wantLFAccountNotConfigured)
		}
	}
}

// TestLFAccountResultTypes_AreFixed pins the result types field by field
// (B-10, B-20): a field the auth service adds is not passed on until it is
// added here and to this test; fields are only ever added. The search's
// match has no field called name: the auth service's name is carried as
// record_name.
func TestLFAccountResultTypes_AreFixed(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  []string
	}{
		{lfAccountsResult{}, []string{"results", "warnings"}},
		{lfAccountEntry{}, []string{"identifier", "kind", "status", "message,omitempty", "username,omitempty", "name,omitempty", "blocked,omitempty", "emails,omitzero", "logins,omitzero"}},
		{lfAccountEmail{}, []string{"email", "primary", "verified"}},
		{lfAccountLogin{}, []string{"provider", "handle,omitempty"}},
		{lfAccountSearchResult{}, []string{"matches", "limit_reached", "warnings,omitempty"}},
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
	for _, typ := range []reflect.Type{reflect.TypeOf(lfAccountSearchResult{}), reflect.TypeOf(lfAccountMatch{})} {
		for i := range typ.NumField() {
			if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); name == "name" {
				t.Errorf("%s.%s is published as name: the search carries the sign-in record's name as record_name", typ.Name(), typ.Field(i).Name)
			}
		}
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
		"is_social", "isSocial", "identities", "connection",
	}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(file)
		for line := 1; scanner.Scan(); line++ {
			// Code only: a comment may name what the code must not.
			text, _, _ := strings.Cut(scanner.Text(), "//")
			for _, word := range banned {
				// "connection" also names the bus connection; only the
				// identity provider's is banned, which comes as a field.
				if word == "connection" && !strings.Contains(text, `"connection"`) && !strings.Contains(text, ".Connection") {
					continue
				}
				if strings.Contains(text, word) {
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

// TestSearchLFAccounts_Matches pins the search result (B-12, B-18, B-19):
// matches with the username and the sign-in record's name; an empty list
// with the constant text that points to get_lf_accounts; and, when the
// service returned as many matches as were asked for, limit_reached with
// the text that more accounts may match.
func TestSearchLFAccounts_Matches(t *testing.T) {
	three := []authsvc.UserAccountMatch{
		{Username: "fixture-one", Name: "Fixture One"},
		{Username: "fixture-two"},
		{Username: "fixture-three", Name: "Fix Ture"},
	}

	t.Run("two matches", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		lookup.matches = three[:2]
		setupLFAccountTest(t, lookup)
		out, err := callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Name: "  fixture  "})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := lfAccountSearchResult{Matches: []lfAccountMatch{
			{Username: "fixture-one", RecordName: "Fixture One"},
			{Username: "fixture-two"},
		}}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("result:\n got %+v\nwant %+v", out, want)
		}
		raw, _ := json.Marshal(out)
		const wantJSON = `{"matches":[{"username":"fixture-one","record_name":"Fixture One"},{"username":"fixture-two"}],"limit_reached":false}`
		if string(raw) != wantJSON {
			t.Errorf("result JSON:\n got %s\nwant %s", raw, wantJSON)
		}
		// One request: the name trimmed, the default limit.
		if want := []lfAccountLookupCall{{Kind: "search", Value: "fixture", Limit: 10}}; !reflect.DeepEqual(lookup.calls, want) {
			t.Errorf("lookups:\n got %v\nwant %v", lookup.calls, want)
		}
	})

	t.Run("no match", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		setupLFAccountTest(t, lookup)
		out, err := callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Name: "nobody"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := lfAccountSearchResult{Matches: []lfAccountMatch{}, Warnings: []string{wantLFAccountSearchEmpty}}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("result:\n got %+v\nwant %+v", out, want)
		}
		raw, _ := json.Marshal(out)
		if !strings.HasPrefix(string(raw), `{"matches":[],"limit_reached":false,`) {
			t.Errorf("an empty search must carry an empty list, not a missing or null one: %s", raw)
		}
		if !strings.Contains(wantLFAccountSearchEmpty, "get_lf_accounts") {
			t.Error("the empty-search text must point to get_lf_accounts")
		}
	})

	t.Run("limit 3 with three matches", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		lookup.matches = three
		setupLFAccountTest(t, lookup)
		out, err := callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Name: "fix", Limit: intValue(3)})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Matches) != 3 || !out.LimitReached {
			t.Errorf("want three matches and limit_reached, got %+v", out)
		}
		if !reflect.DeepEqual(out.Warnings, []string{wantLFAccountSearchLimit}) {
			t.Errorf("warnings = %v, want the limit text", out.Warnings)
		}
		if want := []lfAccountLookupCall{{Kind: "search", Value: "fix", Limit: 3}}; !reflect.DeepEqual(lookup.calls, want) {
			t.Errorf("lookups:\n got %v\nwant %v", lookup.calls, want)
		}
	})

	t.Run("fewer matches than the limit", func(t *testing.T) {
		lookup := newFakeLFAccountLookup()
		lookup.matches = three
		setupLFAccountTest(t, lookup)
		out, err := callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Name: "fix", Limit: intValue(4)})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Matches) != 3 || out.LimitReached || out.Warnings != nil {
			t.Errorf("want three matches, no limit_reached and no warning, got %+v", out)
		}
	})
}

// TestSearchLFAccounts_RefusesBeforeAnyRequest pins the tool's own checks
// (B-13): an e-mail address is pointed to get_lf_accounts, a name must be 3
// to 200 characters and a limit 1 to 10, and nothing is asked of the auth
// service.
func TestSearchLFAccounts_RefusesBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		args SearchLFAccountsArgs
		want string
	}{
		{"an e-mail address", SearchLFAccountsArgs{Name: "fixture.one@example.org"}, wantLFAccountSearchEmail},
		{"an at sign in a short name", SearchLFAccountsArgs{Name: "a@"}, wantLFAccountSearchEmail},
		{"two characters", SearchLFAccountsArgs{Name: "fi"}, wantLFAccountSearchLength},
		{"two characters and white space", SearchLFAccountsArgs{Name: "  fi   "}, wantLFAccountSearchLength},
		{"empty", SearchLFAccountsArgs{}, wantLFAccountSearchLength},
		{"201 characters", SearchLFAccountsArgs{Name: strings.Repeat("a", 201)}, wantLFAccountSearchLength},
		{"limit 0", SearchLFAccountsArgs{Name: "fixture", Limit: intValue(0)}, wantLFAccountSearchLimitRefusal},
		{"limit 11", SearchLFAccountsArgs{Name: "fixture", Limit: intValue(11)}, wantLFAccountSearchLimitRefusal},
		{"limit below 1", SearchLFAccountsArgs{Name: "fixture", Limit: intValue(-1)}, wantLFAccountSearchLimitRefusal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			lookup.matches = []authsvc.UserAccountMatch{{Username: "fixture-one"}}
			setupLFAccountTest(t, lookup)
			_, err := callSearchLFAccounts(context.Background(), t, tc.args)
			if err == nil || err.Error() != tc.want {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if len(lookup.calls) != 0 {
				t.Errorf("a refused search must ask nothing of the auth service, got %v", lookup.calls)
			}
		})
	}
	if !strings.Contains(wantLFAccountSearchEmail, "get_lf_accounts") {
		t.Error("the e-mail refusal must point to get_lf_accounts")
	}

	// The bounds from the inside: 3 and 200 characters (not bytes) and the
	// limits 1 and 10 are accepted.
	for _, args := range []SearchLFAccountsArgs{
		{Name: "fix"}, {Name: "ünï"}, {Name: strings.Repeat("ü", 200)}, {Name: "fixture", Limit: intValue(1)}, {Name: "fixture", Limit: intValue(10)},
	} {
		lookup := newFakeLFAccountLookup()
		setupLFAccountTest(t, lookup)
		if _, err := callSearchLFAccounts(context.Background(), t, args); err != nil {
			t.Errorf("%+v must be accepted: %v", args, err)
		}
		if len(lookup.calls) != 1 {
			t.Errorf("%+v: want one request, got %v", args, lookup.calls)
		}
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
		{`{"name":"fixture"}`, 10},
		{`{"name":"fixture","limit":1}`, 1},
		{`{"name":"fixture","limit":10}`, 10},
		{`{"name":"fixture","limit":0}`, 0},
		{`{"name":"fixture","limit":11}`, 0},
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

// TestSearchLFAccounts_FailureIsAToolError pins B-14: a search that could
// not be completed is a tool error with no result, never an empty list, and
// it is not asked again.
func TestSearchLFAccounts_FailureIsAToolError(t *testing.T) {
	for _, mode := range lfAccountFailures {
		t.Run(mode.name, func(t *testing.T) {
			lookup := newFakeLFAccountLookup()
			lookup.matches = []authsvc.UserAccountMatch{{Username: "fixture-one"}}
			lookup.fail["search fixture"] = mode.err
			setupLFAccountTest(t, lookup)
			_, err := callSearchLFAccounts(context.Background(), t, SearchLFAccountsArgs{Name: "fixture"})
			if err == nil || err.Error() != wantLFAccountSearchFailed {
				t.Errorf("error = %v, want %q", err, wantLFAccountSearchFailed)
			}
			if len(lookup.calls) != 1 {
				t.Errorf("a failed search must not be asked again, got %v", lookup.calls)
			}
		})
	}
}

// TestSearchLFAccounts_AQueryTheServiceRefuses pins B-17: a query that
// passed the tool's own checks and that the auth service does not accept is
// answered with the constant refusal that says how to ask. It is not the
// failure text, it is not logged as a failure, and it is not asked again.
func TestSearchLFAccounts_AQueryTheServiceRefuses(t *testing.T) {
	var logs bytes.Buffer
	ctx := WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	lookup := newFakeLFAccountLookup()
	lookup.fail["search li na"] = authsvc.ErrSearchRefused
	setupLFAccountTest(t, lookup)

	_, err := callSearchLFAccounts(ctx, t, SearchLFAccountsArgs{Name: "li na"})
	if err == nil || err.Error() != wantLFAccountSearchRefused {
		t.Errorf("error = %v, want %q", err, wantLFAccountSearchRefused)
	}
	if len(lookup.calls) != 1 {
		t.Errorf("a refused query must not be asked again, got %v", lookup.calls)
	}
	for _, record := range logRecords(t, &logs) {
		if record["level"] == "ERROR" {
			t.Errorf("a refused query is not a failure, but an ERROR record was written: %v", record)
		}
		if record["msg"] == lfAccountUseMessage && record["outcome"] != "refused" {
			t.Errorf("use record outcome = %v, want refused", record["outcome"])
		}
	}
	for _, word := range []string{"3", "three", "term"} {
		if strings.Contains(wantLFAccountSearchRefused, word) {
			t.Errorf("the refusal must not restate a term rule of the auth service (%q)", word)
		}
	}
}

// lfAccountUseMessage is the message of the use record.
const lfAccountUseMessage = "LF account tool used"

// logRecords parses the JSON log records written to logs.
func logRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %s", line)
		}
		records = append(records, record)
	}
	return records
}

// TestLFAccountTools_UseRecord pins B-15: every call of either tool writes
// exactly one INFO use record with the tool, the caller's username from the
// token and the counts, and no log line at debug level, the failures
// included, holds an identifier, a query, a result or text of the auth
// service.
func TestLFAccountTools_UseRecord(t *testing.T) {
	const caller = "staff-caller"
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{
		Extra: map[string]any{"username": caller, ClaimLFStaff: true},
	}}}
	serviceText := errors.New("nats: no responders available for request")

	newLookup := func() *fakeLFAccountLookup {
		lookup := newFakeLFAccountLookup()
		lookup.matches = []authsvc.UserAccountMatch{{Username: "fixture-one", Name: "Fixture One"}, {Username: "fixture-two"}}
		lookup.fail["username failing-user"] = &authsvc.LookupError{Subject: "test.user_account.read", Reason: authsvc.ReasonMalformed}
		lookup.fail["email down@example.org"] = &authsvc.LookupError{Subject: "test.email_to_sub", Reason: authsvc.ReasonBus, Err: serviceText}
		lookup.fail["search broken query"] = &authsvc.LookupError{Subject: "test.user_account.search", Reason: authsvc.ReasonUnavailable}
		lookup.fail["search li na"] = authsvc.ErrSearchRefused
		return lookup
	}

	for _, tc := range []struct {
		name    string
		get     *GetLFAccountsArgs
		search  *SearchLFAccountsArgs
		noBus   bool
		wantErr bool
		want    map[string]any // the use record, without time and level
	}{
		{
			name: "found, no_account and a failure",
			get: &GetLFAccountsArgs{
				Emails:    []string{"fixture.one@example.org", "nobody@example.org"},
				Usernames: []string{"fixture-two", "failing-user", "no-such-user"},
			},
			want: map[string]any{"tool": "get_lf_accounts", "caller": caller, "identifiers": 5.0, "outcome": "partial", "found": 2.0, "no_account": 2.0, "lookup_failed": 1.0},
		},
		{
			name: "all found",
			get:  &GetLFAccountsArgs{Usernames: []string{"fixture-one", "fixture-two"}},
			want: map[string]any{"tool": "get_lf_accounts", "caller": caller, "identifiers": 2.0, "outcome": "ok", "found": 2.0, "no_account": 0.0, "lookup_failed": 0.0},
		},
		{
			name:    "the first of three cannot be asked",
			get:     &GetLFAccountsArgs{Emails: []string{"down@example.org"}, Usernames: []string{"fixture-one", "fixture-two"}},
			wantErr: true,
			want:    map[string]any{"tool": "get_lf_accounts", "caller": caller, "identifiers": 3.0, "outcome": "failed", "found": 0.0, "no_account": 0.0, "lookup_failed": 3.0},
		},
		{
			name:    "a refused call",
			get:     &GetLFAccountsArgs{Emails: []string{"fixture.one@example.org", "fixture-one"}},
			wantErr: true,
			want:    map[string]any{"tool": "get_lf_accounts", "caller": caller, "identifiers": 2.0, "outcome": "refused", "found": 0.0, "no_account": 0.0, "lookup_failed": 0.0},
		},
		{
			name:    "not configured",
			get:     &GetLFAccountsArgs{Usernames: []string{"fixture-one"}},
			noBus:   true,
			wantErr: true,
			want:    map[string]any{"tool": "get_lf_accounts", "caller": caller, "identifiers": 1.0, "outcome": "not_configured", "found": 0.0, "no_account": 0.0, "lookup_failed": 0.0},
		},
		{
			name:   "a search with two matches",
			search: &SearchLFAccountsArgs{Name: "fixture"},
			want:   map[string]any{"tool": "search_lf_accounts", "caller": caller, "identifiers": 1.0, "outcome": "ok", "matches": 2.0, "limit": 10.0, "limit_reached": false},
		},
		{
			name:   "a search that reaches its limit",
			search: &SearchLFAccountsArgs{Name: "fixture", Limit: intValue(2)},
			want:   map[string]any{"tool": "search_lf_accounts", "caller": caller, "identifiers": 1.0, "outcome": "ok", "matches": 2.0, "limit": 2.0, "limit_reached": true},
		},
		{
			name:    "a failed search",
			search:  &SearchLFAccountsArgs{Name: "broken query"},
			wantErr: true,
			want:    map[string]any{"tool": "search_lf_accounts", "caller": caller, "identifiers": 1.0, "outcome": "failed", "matches": 0.0, "limit": 10.0, "limit_reached": false},
		},
		{
			name:    "a query the service refuses",
			search:  &SearchLFAccountsArgs{Name: "li na", Limit: intValue(5)},
			wantErr: true,
			want:    map[string]any{"tool": "search_lf_accounts", "caller": caller, "identifiers": 1.0, "outcome": "refused", "matches": 0.0, "limit": 5.0, "limit_reached": false},
		},
		{
			name:    "a search for an e-mail address",
			search:  &SearchLFAccountsArgs{Name: "fixture.one@example.org"},
			wantErr: true,
			want:    map[string]any{"tool": "search_lf_accounts", "caller": caller, "identifiers": 1.0, "outcome": "refused", "matches": 0.0, "limit": 10.0, "limit_reached": false},
		},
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
			if tc.get != nil {
				_, _, err = handleGetLFAccounts(ctx, req, *tc.get)
			} else {
				_, _, err = handleSearchLFAccounts(ctx, req, *tc.search)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want an error: %v", err, tc.wantErr)
			}

			var use []map[string]any
			for _, record := range logRecords(t, &logs) {
				if record["level"] == "INFO" {
					use = append(use, record)
				}
			}
			if len(use) != 1 {
				t.Fatalf("want exactly one INFO record, got %d:\n%s", len(use), logs.String())
			}
			got := use[0]
			if got["msg"] != lfAccountUseMessage {
				t.Errorf("msg = %v, want %q", got["msg"], lfAccountUseMessage)
			}
			delete(got, "time")
			delete(got, "level")
			delete(got, "msg")
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("use record:\n got %v\nwant %v", got, tc.want)
			}

			texts := []string{logs.String()}
			if err != nil {
				texts = append(texts, err.Error())
			}
			for _, text := range texts {
				for _, data := range []string{
					"fixture.one", "fixture-one", "Fixture One", "fixture.two", "fixture-two", "fixture",
					"nobody@", "no-such-user", "failing-user", "down@", "example.org",
					"broken query", "li na", "fixture-one-gh", "google",
				} {
					if strings.Contains(text, data) {
						t.Errorf("%q must not appear in a log record or an error:\n%s", data, text)
					}
				}
			}
		})
	}

	// A call with no token (stdio mode) still writes its record, with no
	// caller.
	var logs bytes.Buffer
	ctx := WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	setupLFAccountTest(t, newLookup())
	if _, _, err := handleGetLFAccounts(ctx, &mcp.CallToolRequest{}, GetLFAccountsArgs{Usernames: []string{"fixture-one"}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	records := logRecords(t, &logs)
	if len(records) != 1 || records[0]["caller"] != "" {
		t.Errorf("want one record with an empty caller, got %v", records)
	}
}

// TestLFAccountTools_Listing pins what a client reads in tools/list for
// both tools: the name, the read-only hint, the title, the description and
// the parameter texts by value, each description at its measured size, an
// output schema, and that the two descriptions name each other.
func TestLFAccountTools_Listing(t *testing.T) {
	get := listRegisteredTool(t, "get_lf_accounts", RegisterGetLFAccounts)
	search := listRegisteredTool(t, "search_lf_accounts", RegisterSearchLFAccounts)

	for _, tc := range []struct {
		tool        *mcp.Tool
		title       string
		description string
		bytes       int
		params      map[string]string
		required    []string
		outputKeys  []string
		names       string // the other tool
	}{
		{
			tool: get, title: "Get LF Accounts",
			description: wantGetLFAccountsDescription, bytes: wantGetLFAccountsDescriptionBytes,
			params:     map[string]string{"emails": wantGetLFAccountsEmailsParam, "usernames": wantGetLFAccountsUsernamesParam},
			outputKeys: []string{`"results"`, `"warnings"`, `"status"`, `"emails"`, `"primary"`, `"verified"`, `"logins"`, `"provider"`, `"handle"`, `"blocked"`},
			names:      "search_lf_accounts",
		},
		{
			tool: search, title: "Search LF Accounts",
			description: wantSearchLFAccountsDescription, bytes: wantSearchLFAccountsDescriptionBytes,
			params:     map[string]string{"name": wantSearchLFAccountsNameParam, "limit": wantSearchLFAccountsLimitParam},
			required:   []string{"name"},
			outputKeys: []string{`"matches"`, `"limit_reached"`, `"username"`, `"record_name"`, `"warnings"`},
			names:      "get_lf_accounts",
		},
	} {
		name := tc.tool.Name
		if tc.tool.Annotations == nil || !tc.tool.Annotations.ReadOnlyHint {
			t.Errorf("%s must be registered read-only", name)
		}
		if tc.tool.Annotations != nil && tc.tool.Annotations.Title != tc.title {
			t.Errorf("%s: title = %q", name, tc.tool.Annotations.Title)
		}
		if tc.tool.Description != tc.description {
			t.Errorf("%s description:\n got %q\nwant %q", name, tc.tool.Description, tc.description)
		}
		if n := len(tc.tool.Description); n != tc.bytes {
			t.Errorf("%s description is %d bytes; its measured size, and its ceiling, is %d", name, n, tc.bytes)
		}
		if !strings.Contains(tc.tool.Description, tc.names) {
			t.Errorf("%s description must name %s", name, tc.names)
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
	}
}

// TestLFAccountTexts_SayWhatTheToolsDoAndNothingElse pins every
// caller-facing text of the two tools against the words they must not use:
// none says who may call the tools, and none calls a list of matches the
// top ones (the search returns some of the matches, in no order of
// closeness).
func TestLFAccountTexts_SayWhatTheToolsDoAndNothingElse(t *testing.T) {
	got := []string{
		getLFAccountsDescription, lfAccountNoAccountEmailMessage, lfAccountNoAccountUsernameMessage,
		lfAccountLookupFailedMessage, lfAccountPartialWarning, lfAccountNotConfiguredError,
		lfAccountAllFailedError, lfAccountNoIdentifiersError, lfAccountTooManyError,
		fmt.Sprintf(lfAccountBadEmailErrorFormat, 0), fmt.Sprintf(lfAccountBadUsernameErrorFormat, 0),
		searchLFAccountsDescription, lfAccountSearchEmptyWarning, lfAccountSearchLimitWarning,
		lfAccountSearchFailedError, lfAccountSearchEmailError, lfAccountSearchLengthError,
		lfAccountSearchLimitError, lfAccountSearchRefusedError,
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
}
