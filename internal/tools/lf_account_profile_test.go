// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// lfAccountProfileKeys are the four keys a found account carries only when
// the auth service's reply has them: the three profile fields and the
// sign-in block.
var lfAccountProfileKeys = []string{"organization", "job_title", "country", "sign_in_blocked"}

// profileAccount is an account with the three profile fields and a sign-in
// block, and no administrator block.
var profileAccount = authsvc.UserAccount{
	Username:      "jdoe",
	Name:          "Jo Doe",
	Organization:  "Example Corp",
	JobTitle:      "Engineer",
	Country:       "Spain",
	Blocked:       boolValue(false),
	SignInBlocked: boolValue(true),
	Emails:        []authsvc.UserAccountEmail{{Email: "jdoe@example.org", Primary: true, Verified: true}},
	Logins:        []authsvc.UserAccountLogin{{Provider: "github", Handle: "jdoe-gh"}},
}

// The end of every found account below: its lists and, as the fake has no
// meeting-invite address, the block that says none is set.
const profileAccountTail = `"emails":[{"email":"jdoe@example.org","primary":true,"verified":true}],` +
	`"logins":[{"provider":"github","handle":"jdoe-gh"}],` +
	`"meeting_invite_email":{"status":"not_set","note":"` + wantLFAccountMeetingEmailNotSetNote + `"}}`

// getLFAccountWithText calls get_lf_account, holds the call to the result
// contract, and returns it with the text block a client reads; the text is
// empty on a tool error.
func getLFAccountWithText(t *testing.T, username string) (lfAccountCall, string) {
	t.Helper()
	res, out, err := handleGetLFAccount(context.Background(), &mcp.CallToolRequest{}, GetLFAccountArgs{Username: username})
	call := checkLFAccountCall(t, res, out, lfAccountResult{}, err)
	if err != nil {
		return call, ""
	}
	return call, resultText(t, res)
}

// lfAccountResultKeys returns the keys of a result's JSON object.
func lfAccountResultKeys(t *testing.T, result string) map[string]json.RawMessage {
	t.Helper()
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result), &keys); err != nil {
		t.Fatalf("the result is not a JSON object: %s", result)
	}
	return keys
}

// TestGetLFAccount_ProfileFieldsAndSignInBlock pins M-3 and M-4: a found
// account carries organization, job_title, country and sign_in_blocked
// exactly as the auth service's reply does, in the service's order. The
// values are passed on unchanged, inner and surrounding white space
// included: the service shapes them, and the tool trims and maps nothing.
// Each of the four is present only when the reply has it, so an account
// with none has none of the keys, and a sign_in_blocked of false is false:
// absent is never turned into false, and false is never left out.
func TestGetLFAccount_ProfileFieldsAndSignInBlock(t *testing.T) {
	const head = `{"status":"found","username":"jdoe","name":"Jo Doe",`
	spaced := profileAccount
	spaced.Organization, spaced.JobTitle, spaced.Country = "  Example  Corp ", " Engineer", "Spain  "
	none := profileAccount
	none.Organization, none.JobTitle, none.Country, none.SignInBlocked = "", "", "", nil
	notBlocked := none
	notBlocked.SignInBlocked = boolValue(false)

	for _, tc := range []struct {
		name     string
		account  authsvc.UserAccount
		want     string
		wantText []string // lines of the text block
		wantKeys []string // which of the four keys the result has
	}{
		{name: "M-3 the four are copied", account: profileAccount,
			want: head + `"organization":"Example Corp","job_title":"Engineer","country":"Spain","blocked":false,"sign_in_blocked":true,` + profileAccountTail,
			wantText: []string{
				`  "organization": "Example Corp",`, `  "job_title": "Engineer",`, `  "country": "Spain",`, `  "sign_in_blocked": true,`,
			},
			wantKeys: lfAccountProfileKeys},
		{name: "M-3 white space is passed on unchanged", account: spaced,
			want: head + `"organization":"  Example  Corp ","job_title":" Engineer","country":"Spain  ","blocked":false,"sign_in_blocked":true,` + profileAccountTail,
			wantText: []string{
				`  "organization": "  Example  Corp ",`, `  "job_title": " Engineer",`, `  "country": "Spain  ",`, `  "sign_in_blocked": true,`,
			},
			wantKeys: lfAccountProfileKeys},
		{name: "M-4 none of the four", account: none,
			want: head + `"blocked":false,` + profileAccountTail},
		{name: "M-4 sign_in_blocked false only", account: notBlocked,
			want:     head + `"blocked":false,"sign_in_blocked":false,` + profileAccountTail,
			wantText: []string{`  "sign_in_blocked": false,`},
			wantKeys: []string{"sign_in_blocked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := &fakeLFAccountLookup{byUsername: map[string]authsvc.UserAccount{"jdoe": tc.account}, fail: map[string]error{}}
			setupLFAccountTest(t, lookup)

			got, text := getLFAccountWithText(t, "jdoe")
			if want := (lfAccountCall{json: tc.want}); got != want {
				t.Fatalf("result:\n got %+v\nwant %+v", got, want)
			}
			lines := strings.Split(text, "\n")
			for _, want := range tc.wantText {
				found := false
				for _, line := range lines {
					found = found || line == want
				}
				if !found {
					t.Errorf("the text block must hold the line %q:\n%s", want, text)
				}
			}
			keys := lfAccountResultKeys(t, got.json)
			for _, key := range lfAccountProfileKeys {
				_, has := keys[key]
				want := false
				for _, wantKey := range tc.wantKeys {
					want = want || wantKey == key
				}
				if has != want {
					t.Errorf("key %s present = %v, want %v: %s", key, has, want, got.json)
				}
			}
		})
	}
}

// TestGetLFAccount_NoProfileWithoutAnAccount pins M-5: the three profile
// fields and the sign-in block are a found account's alone. The answer that
// there is no account and every tool error carry none of the four keys and
// none of the values, although the lookup holds an account that has them.
func TestGetLFAccount_NoProfileWithoutAnAccount(t *testing.T) {
	type testCase struct {
		name     string
		username string
		fail     error
		noBus    bool
		want     lfAccountCall
	}
	cases := []testCase{
		{name: "no account", username: "no-such-user",
			want: lfAccountCall{json: `{"status":"no_account","message":"` + wantLFAccountNoAccount + `"}`}},
		{name: "error: the username is refused", username: "j\ndoe", want: lfAccountCall{err: wantLFAccountBadUsername}},
		{name: "error: not configured", username: "jdoe", noBus: true, want: lfAccountCall{err: wantLFAccountNotConfigured}},
	}
	for _, mode := range lfAccountFailures {
		cases = append(cases, testCase{name: "error: the lookup failed: " + mode.name, username: "jdoe", fail: mode.err,
			want: lfAccountCall{err: wantLFAccountFailed}})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := &fakeLFAccountLookup{byUsername: map[string]authsvc.UserAccount{"jdoe": profileAccount}, fail: map[string]error{}}
			if tc.fail != nil {
				lookup.fail["username "+tc.username] = tc.fail
			}
			if tc.noBus {
				setupLFAccountTest(t, nil)
			} else {
				setupLFAccountTest(t, lookup)
			}

			got, text := getLFAccountWithText(t, tc.username)
			if got != tc.want {
				t.Fatalf("result:\n got %+v\nwant %+v", got, tc.want)
			}
			if got.json != "" {
				keys := lfAccountResultKeys(t, got.json)
				for _, key := range lfAccountProfileKeys {
					if _, has := keys[key]; has {
						t.Errorf("a result with no account must not have the key %s: %s", key, got.json)
					}
				}
			}
			for _, hidden := range append([]string{"Example Corp", "Engineer", "Spain"}, lfAccountProfileKeys...) {
				if strings.Contains(got.json+got.err+text, hidden) {
					t.Errorf("%q must not appear in a result with no account: %+v", hidden, got)
				}
			}
		})
	}

	// The zero result, which goes with every tool error, has none of the
	// four keys either.
	zero, err := json.Marshal(lfAccountResult{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range lfAccountProfileKeys {
		if strings.Contains(string(zero), key) {
			t.Errorf("the zero result must have no %s key: %s", key, zero)
		}
	}
}

// TestGetLFAccount_ProfileAndSignInBlockTexts pins M-6: the description by
// value and at its measured size, that it is the one the tool lists, and
// the tool's row in the README. The description says the profile values
// are self-entered and not verified, and that the sign-in block is absent
// when it is not known.
func TestGetLFAccount_ProfileAndSignInBlockTexts(t *testing.T) {
	const (
		description = "Retrieve step: get one LF account (LFID) live by its exact LF username: the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username), the organization, job title and country from the person's profile (self-entered, not verified), whether an administrator blocked the account, whether sign-in is blocked after failed attempts (from at least one address; absent when not known), and the address chosen for meeting invitations. If you have a name or an e-mail address and not the username, find it first with search_lf_accounts."
		readmeRow   = "Retrieve step: get one LF account by its exact LF username: display name, e-mails, linked logins, organization, job title, country, the administrator block, the sign-in block and the meeting-invite address"
	)
	if getLFAccountDescription != description {
		t.Errorf("description:\n got %q\nwant %q", getLFAccountDescription, description)
	}
	if n := len(getLFAccountDescription); n != 577 {
		t.Errorf("the description is %d bytes; its measured size, and its ceiling, is 577", n)
	}
	if tool := listRegisteredTool(t, "get_lf_account", RegisterGetLFAccount); tool.Description != description {
		t.Errorf("get_lf_account lists another description: %q", tool.Description)
	}

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, line := range strings.Split(string(readme), "\n") {
		// A row of the tool tables: "| `name` | what it does |".
		cells := strings.Split(line, "|")
		if len(cells) != 4 || strings.TrimSpace(cells[1]) != "`get_lf_account`" {
			continue
		}
		rows++
		if got := strings.TrimSpace(cells[2]); got != readmeRow {
			t.Errorf("README row:\n got %s\nwant %s", got, readmeRow)
		}
	}
	if rows != 1 {
		t.Errorf("want one get_lf_account row in the README, got %d", rows)
	}
}
