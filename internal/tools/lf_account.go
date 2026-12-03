// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
//
// This file holds the two LF account tools, which are two steps: find, then
// retrieve. search_lf_accounts finds an LF username from a name or an e-mail
// address, and get_lf_account returns the account of a username. They are
// brokered lookups: the auth service's account subjects are for trusted
// internal services and verify no caller token, so this server authorizes
// the person, and the registration gate (IsStaffClaimCaller) is that
// authorization. The tools are registered for a signed-in person with the
// lf_staff claim, and in stdio mode, and for no other caller.
//
// get_lf_account also shows the e-mail address the person chose for meeting
// invitations, which is stored in LFX v1: it asks the v1 sync helper for it
// on the same bus, under the same authorization. That part is an interim: it
// is removed when the preference has a v2 store
// (linuxfoundation/lfx-self-serve-ops#2128).
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Limits of the two account tools.
const (
	// lfAccountCallBudget bounds one call of either tool. A search makes one
	// request and a get at most two, the account read and the meeting-invite
	// lookup, each with its own 12 s time-out; nothing is retried.
	lfAccountCallBudget = 30 * time.Second

	maxLFAccountUsernameRunes = 128

	minLFAccountSearchRunes = 3
	maxLFAccountSearchRunes = 200
	maxLFAccountSearchLimit = 10
)

// Caller-facing texts of get_lf_account. They are pinned by value in
// lf_account_test.go.
const (
	getLFAccountDescription = "Retrieve step: get one LF account (LFID) live by its exact LF username: the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username), the organization, job title and country from the person's profile (self-entered, not verified), whether an administrator blocked the account, whether sign-in is blocked after failed attempts (from at least one address; absent when not known), and the address chosen for meeting invitations. If you have a name or an e-mail address and not the username, find it first with search_lf_accounts."

	lfAccountNoAccountMessage = "No LF account was found with this username. Usernames are matched exactly, including case. To find a username from a name or an e-mail address, use search_lf_accounts."

	lfAccountNotConfiguredError = "Error: LF account lookup is not configured on this server"
	lfAccountFailedError        = "Error: LF account lookup could not be completed. This says nothing about whether the account exists. Try again later."
	// The refusal of a username never quotes it.
	lfAccountBadUsernameError = "Error: username is not an LF username"

	// The notes of the meeting_invite_email block, one per status.
	lfAccountMeetingEmailSetNote         = "The address the person chose for meeting invitations, as stored in LFX v1. It is not verified and need not be one of the e-mails listed above."
	lfAccountMeetingEmailNotSetNote      = "No meeting-invite address is stored in LFX v1 for this person."
	lfAccountMeetingEmailNoV1UserNote    = "No LFX v1 user was found for this LF username, so no meeting-invite address could be looked up."
	lfAccountMeetingEmailUnavailableNote = "The meeting-invite address could not be read. This says nothing about whether one is set. Try again later."
)

// Caller-facing texts of search_lf_accounts. They are pinned by value in
// lf_account_test.go.
const (
	searchLFAccountsDescription = "Find step: resolve a name or an e-mail address to LF usernames (LFID), live. Use it when you do not know the LF username. The query is a name, the start of an LF username, or an e-mail address or its start: up to 10 matches, each with the LF username and the name on the account's sign-in record. A match found by e-mail is a lead, not proof that the address belongs to the account: it can be unverified or come from a sign-in provider's profile. Then retrieve the account with get_lf_account, which shows each e-mail with its verified mark."

	// lfAccountSearchNextStep goes with every match: the next step.
	lfAccountSearchNextStep = "Retrieve an account with get_lf_account and its username."
	// lfAccountSearchEmptyWarning goes with an empty list: the search does
	// not find every account, so an empty list is not "no such account".
	lfAccountSearchEmptyWarning = "Nothing matched this search. Try the start of a name or of an LF username, or a full e-mail address; get_lf_account takes an exact LF username."
	// lfAccountSearchLimitWarning goes with a list as long as the limit. The
	// matches listed are some of the matches, in no order of closeness.
	lfAccountSearchLimitWarning = "More accounts may match this search than are listed. Add a word to narrow it, or give the exact LF username to get_lf_account."

	lfAccountSearchFailedError = "Error: LF account search could not be completed. This says nothing about whether any account matches. Try again later."
	lfAccountSearchLengthError = "Error: query must be 3 to 200 characters"
	lfAccountSearchLimitError  = "Error: limit must be between 1 and 10"
	// lfAccountSearchRefusedError is the answer when the auth service does
	// not accept a query that passed this tool's own checks. The term rules
	// are the service's and are not restated here.
	lfAccountSearchRefusedError = "Error: this search was not accepted. Search with the start of a name or of an LF username, or with an e-mail address, in fewer or longer words."
)

const (
	lfAccountStatusFound     = "found"
	lfAccountStatusNoAccount = "no_account"
)

// The statuses of the meeting_invite_email block of a found account.
const (
	lfAccountMeetingEmailSet         = "set"
	lfAccountMeetingEmailNotSet      = "not_set"
	lfAccountMeetingEmailNoV1User    = "no_v1_user"
	lfAccountMeetingEmailUnavailable = "unavailable"
)

// The texts of the ERROR record of a lookup that could not be completed.
const (
	lfAccountLookupFailedMessage = "LF account lookup failed"
	// lfAccountEmptyUsernameReason is the reason for a found account that
	// has no username: the auth service sent a malformed account, and there
	// is nothing to ask the v1 sync helper with. The other reasons are
	// internal/authsvc's.
	lfAccountEmptyUsernameReason = "empty_username"
)

// lfAccountLookup is what the two tools ask of the message bus client.
// *authsvc.Client implements it; the tests pass a fake.
type lfAccountLookup interface {
	AccountByUsername(ctx context.Context, username string) (authsvc.UserAccount, error)
	SearchAccounts(ctx context.Context, query string, limit int) ([]authsvc.UserAccountMatch, error)
	MeetingInviteEmail(ctx context.Context, username string) (string, error)
}

// LFAccountConfig holds the configuration of the LF account tools.
type LFAccountConfig struct {
	// Client is the server's client on the platform message bus.
	Client *authsvc.Client
}

// lfAccounts is the lookup the two tools use; nil when the server has no
// message bus address, in which case they answer "not configured".
var lfAccounts lfAccountLookup

// SetLFAccountConfig sets the configuration of the LF account tools. A nil
// configuration, or one with no client, leaves them not configured.
func SetLFAccountConfig(cfg *LFAccountConfig) {
	if cfg == nil || cfg.Client == nil {
		lfAccounts = nil
		return
	}
	lfAccounts = cfg.Client
}

// GetLFAccountArgs defines the input of get_lf_account.
type GetLFAccountArgs struct {
	Username string `json:"username" jsonschema:"The exact LF username of the account, matched including case"`
}

// lfAccountResult is the output of get_lf_account: the account, copied field
// by field from the auth service's reply, with the meeting-invite address of
// the v1 sync helper's reply, or the answer that there is none. The set of
// fields is fixed: a field the auth service adds is not passed on until it
// is added here.
type lfAccountResult struct {
	Status        string           `json:"status"`            // "found" or "no_account"
	Message       string           `json:"message,omitempty"` // no_account only
	Username      string           `json:"username,omitempty"`
	Name          string           `json:"name,omitempty"`
	Organization  string           `json:"organization,omitempty"`
	JobTitle      string           `json:"job_title,omitempty"`
	Country       string           `json:"country,omitempty"`
	Blocked       *bool            `json:"blocked,omitempty"`         // absent where the account service has no such mark
	SignInBlocked *bool            `json:"sign_in_blocked,omitempty"` // absent when the account service does not know it; absent is not false
	Emails        []lfAccountEmail `json:"emails,omitzero"`           // found: never nil, may be empty
	Logins        []lfAccountLogin `json:"logins,omitzero"`           // found: never nil, may be empty

	// A plain type and not a pointer, so that the published output schema
	// says an object and not a nullable one; the zero value is left out.
	MeetingInviteEmail lfAccountMeetingEmail `json:"meeting_invite_email,omitzero"` // found: always present
}

// lfAccountMeetingEmail is the e-mail address a found account's person chose
// for meeting invitations, as LFX v1 stores it, or why there is none to
// show. Only the status "set" carries an address.
type lfAccountMeetingEmail struct {
	Status string `json:"status"`          // "set", "not_set", "no_v1_user" or "unavailable"
	Email  string `json:"email,omitempty"` // set only
	Note   string `json:"note"`
}

// lfAccountEmail is one e-mail address of a found account.
type lfAccountEmail struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// lfAccountLogin is one linked login of a found account.
type lfAccountLogin struct {
	Provider string `json:"provider"`
	Handle   string `json:"handle,omitempty"`
}

// SearchLFAccountsArgs defines the input of search_lf_accounts.
type SearchLFAccountsArgs struct {
	Query string `json:"query" jsonschema:"A name, the start of an LF username, or an e-mail address or its start (3 to 200 characters)"`
	// Limit is a pointer so that a limit left out, which takes the default,
	// can be told from one given as 0, which is refused.
	Limit *int `json:"limit,omitempty" jsonschema:"Maximum number of matches to return, 1 to 10 (default 10)"`
}

// lfAccountSearchResult is the output of search_lf_accounts. There is no
// total and no paging: when LimitReached is true the matches are some of the
// accounts that match, in no order of closeness.
type lfAccountSearchResult struct {
	Matches      []lfAccountMatch `json:"matches"` // never nil
	LimitReached bool             `json:"limit_reached"`
	NextStep     string           `json:"next_step,omitempty"` // with a match: what to do with it
	Warnings     []string         `json:"warnings,omitempty"`
}

// lfAccountMatch is one account a search matched. RecordName is the name on
// the account's sign-in record, which is what the search reads. It is not
// called name: get_lf_account returns the account's display name as name,
// and the two can differ.
type lfAccountMatch struct {
	Username   string `json:"username"`
	RecordName string `json:"record_name,omitempty"`
}

// RegisterGetLFAccount registers the get_lf_account tool.
func RegisterGetLFAccount(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_lf_account",
		Description: getLFAccountDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:        "Get LF Account",
			ReadOnlyHint: true,
		},
	}, handleGetLFAccount)
}

// RegisterSearchLFAccounts registers the search_lf_accounts tool.
func RegisterSearchLFAccounts(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_lf_accounts",
		Description: searchLFAccountsDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:        "Search LF Accounts",
			ReadOnlyHint: true,
		},
	}, handleSearchLFAccounts)
}

// lfAccountUse is the use record of one call of either tool: which tool and
// how it ended, with the search's numbers and, for a found account, whether
// the meeting-invite lookup failed. It holds no username, no query, no
// address and nothing a service returned. It has no key of its own for the
// caller: the server's middleware binds the caller's username to the logger
// of every tool call, and the record is written through that logger.
type lfAccountUse struct {
	tool    string
	outcome string
	counts  []any // alternating keys and values, numbers and booleans only
}

const (
	lfAccountOutcomeOK            = "ok"
	lfAccountOutcomeFailed        = "failed"
	lfAccountOutcomeRefused       = "refused"
	lfAccountOutcomeNotConfigured = "not_configured"
)

func (u *lfAccountUse) log(ctx context.Context, logger *slog.Logger) {
	attrs := append([]any{"tool", u.tool, "outcome", u.outcome}, u.counts...)
	logger.InfoContext(ctx, "LF account tool used", attrs...)
}

// logLFAccountFailure writes the ERROR record of a lookup that could not be
// completed: the subject, the reason and, for a bus error, the transport's
// own text. It never writes a username, a query, an address or text of the
// auth service or of the v1 sync helper.
func logLFAccountFailure(ctx context.Context, logger *slog.Logger, err error) {
	var failure *authsvc.LookupError
	if !errors.As(err, &failure) {
		logger.ErrorContext(ctx, lfAccountLookupFailedMessage, "reason", "unknown")
		return
	}
	attrs := []any{"subject", failure.Subject, "reason", failure.Reason}
	if failure.Err != nil {
		attrs = append(attrs, "error", failure.Err.Error())
	}
	logger.ErrorContext(ctx, lfAccountLookupFailedMessage, attrs...)
}

// handleGetLFAccount implements get_lf_account: one account read by
// username, never retried, and for a found account one meeting-invite
// lookup. An account read that could not be completed is a tool error, never
// the answer that there is no account. The account is returned whatever the
// meeting-invite lookup does: its failure is a status of its block.
func handleGetLFAccount(ctx context.Context, req *mcp.CallToolRequest, args GetLFAccountArgs) (*mcp.CallToolResult, lfAccountResult, error) {
	logger := newToolLogger(ctx, req)
	use := &lfAccountUse{tool: "get_lf_account", outcome: lfAccountOutcomeRefused}
	defer use.log(ctx, logger)

	if lfAccounts == nil {
		use.outcome = lfAccountOutcomeNotConfigured
		return nil, lfAccountResult{}, toolError(lfAccountNotConfiguredError)
	}
	username := strings.TrimSpace(args.Username)
	if !isLFAccountUsername(username) {
		return nil, lfAccountResult{}, toolError(lfAccountBadUsernameError)
	}

	ctx, cancel := context.WithTimeout(ctx, lfAccountCallBudget)
	defer cancel()

	var out lfAccountResult
	account, err := lfAccounts.AccountByUsername(ctx, username)
	switch {
	case err == nil:
		use.outcome = lfAccountStatusFound
		out = foundLFAccount(account)
		out.MeetingInviteEmail = lfAccountMeetingInviteEmail(ctx, logger, account.Username)
		use.counts = []any{"meeting_email_failed", out.MeetingInviteEmail.Status == lfAccountMeetingEmailUnavailable}
	case errors.Is(err, authsvc.ErrNoAccount):
		use.outcome = lfAccountStatusNoAccount
		out = lfAccountResult{Status: lfAccountStatusNoAccount, Message: lfAccountNoAccountMessage}
	default:
		use.outcome = lfAccountOutcomeFailed
		logLFAccountFailure(ctx, logger, err)
		return nil, lfAccountResult{}, toolError(lfAccountFailedError)
	}

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		use.outcome = lfAccountOutcomeFailed
		logger.ErrorContext(ctx, "failed to format the LF account result")
		return nil, lfAccountResult{}, toolError("Error: failed to format result")
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(prettyJSON)}},
	}, out, nil
}

// foundLFAccount copies the account the auth service returned, field by
// field and unchanged: the service shapes the values, so nothing is trimmed
// or mapped here. The lists are the service's own, in its order.
func foundLFAccount(account authsvc.UserAccount) lfAccountResult {
	out := lfAccountResult{
		Status:        lfAccountStatusFound,
		Username:      account.Username,
		Name:          account.Name,
		Organization:  account.Organization,
		JobTitle:      account.JobTitle,
		Country:       account.Country,
		Blocked:       account.Blocked,
		SignInBlocked: account.SignInBlocked,
		Emails:        make([]lfAccountEmail, 0, len(account.Emails)),
		Logins:        make([]lfAccountLogin, 0, len(account.Logins)),
	}
	for _, email := range account.Emails {
		out.Emails = append(out.Emails, lfAccountEmail{Email: email.Email, Primary: email.Primary, Verified: email.Verified})
	}
	for _, login := range account.Logins {
		out.Logins = append(out.Logins, lfAccountLogin{Provider: login.Provider, Handle: login.Handle})
	}
	return out
}

// lfAccountMeetingInviteEmail asks the v1 sync helper for the address the
// person chose for meeting invitations and returns the block of a found
// account. It makes one request, never retried, inside the call's budget,
// with the username of the auth service's reply and never the caller's
// argument. A lookup that could not be completed is the status
// "unavailable" and one ERROR record, never a tool error. So is an account
// with no username, which the auth service should never send: no request is
// made, and its ERROR record holds the reason empty_username and nothing
// else.
func lfAccountMeetingInviteEmail(ctx context.Context, logger *slog.Logger, username string) lfAccountMeetingEmail {
	unavailable := lfAccountMeetingEmail{Status: lfAccountMeetingEmailUnavailable, Note: lfAccountMeetingEmailUnavailableNote}
	if username == "" {
		logger.ErrorContext(ctx, lfAccountLookupFailedMessage, "reason", lfAccountEmptyUsernameReason)
		return unavailable
	}
	email, err := lfAccounts.MeetingInviteEmail(ctx, username)
	switch {
	case errors.Is(err, authsvc.ErrNoV1User):
		return lfAccountMeetingEmail{Status: lfAccountMeetingEmailNoV1User, Note: lfAccountMeetingEmailNoV1UserNote}
	case err != nil:
		logLFAccountFailure(ctx, logger, err)
		return unavailable
	case email == "":
		return lfAccountMeetingEmail{Status: lfAccountMeetingEmailNotSet, Note: lfAccountMeetingEmailNotSetNote}
	}
	return lfAccountMeetingEmail{Status: lfAccountMeetingEmailSet, Email: email, Note: lfAccountMeetingEmailSetNote}
}

// isLFAccountUsername reports whether username, already trimmed, can be
// looked up as an LF username. It is the auth service's own rule for the
// account read, and nothing more: 1 to 128 characters of valid UTF-8 with no
// control character. Usernames issued long ago hold spaces and other marks.
func isLFAccountUsername(username string) bool {
	if username == "" || !utf8.ValidString(username) || utf8.RuneCountInString(username) > maxLFAccountUsernameRunes {
		return false
	}
	return !strings.ContainsFunc(username, unicode.IsControl)
}

// handleSearchLFAccounts implements search_lf_accounts: one request to the
// auth service's search, never retried. The query is passed as given: the
// service decides what a name, the start of a username or an e-mail address
// matches, and this server restates none of it. A search that could not be
// completed is a tool error, never an empty list.
func handleSearchLFAccounts(ctx context.Context, req *mcp.CallToolRequest, args SearchLFAccountsArgs) (*mcp.CallToolResult, lfAccountSearchResult, error) {
	logger := newToolLogger(ctx, req)
	query := strings.TrimSpace(args.Query)
	limit := maxLFAccountSearchLimit
	if args.Limit != nil {
		limit = *args.Limit
	}
	out := lfAccountSearchResult{Matches: []lfAccountMatch{}}
	use := &lfAccountUse{tool: "search_lf_accounts", outcome: lfAccountOutcomeRefused}
	defer func() {
		use.counts = []any{"matches", len(out.Matches), "limit", limit, "limit_reached", out.LimitReached}
		use.log(ctx, logger)
	}()

	if lfAccounts == nil {
		use.outcome = lfAccountOutcomeNotConfigured
		return nil, lfAccountSearchResult{}, toolError(lfAccountNotConfiguredError)
	}
	if n := utf8.RuneCountInString(query); n < minLFAccountSearchRunes || n > maxLFAccountSearchRunes {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchLengthError)
	}
	if limit < 1 || limit > maxLFAccountSearchLimit {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchLimitError)
	}

	lookupCtx, cancel := context.WithTimeout(ctx, lfAccountCallBudget)
	defer cancel()

	found, err := lfAccounts.SearchAccounts(lookupCtx, query, limit)
	if errors.Is(err, authsvc.ErrSearchRefused) {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchRefusedError)
	}
	if err != nil {
		use.outcome = lfAccountOutcomeFailed
		logLFAccountFailure(ctx, logger, err)
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchFailedError)
	}
	for _, match := range found {
		out.Matches = append(out.Matches, lfAccountMatch{Username: match.Username, RecordName: match.Name})
	}
	use.outcome = lfAccountOutcomeOK
	switch {
	case len(out.Matches) == 0:
		out.Warnings = []string{lfAccountSearchEmptyWarning}
	default:
		out.NextStep = lfAccountSearchNextStep
		if len(out.Matches) >= limit {
			out.LimitReached = true
			out.Warnings = []string{lfAccountSearchLimitWarning}
		}
	}

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		use.outcome = lfAccountOutcomeFailed
		logger.ErrorContext(ctx, "failed to format the LF account search result")
		return nil, lfAccountSearchResult{}, toolError("Error: failed to format result")
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(prettyJSON)}},
	}, out, nil
}
