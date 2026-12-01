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
	// lfAccountCallBudget bounds one call of either tool. A call makes one
	// lookup, of one request or, for a search by e-mail, two, each with its
	// own 12 s time-out; nothing is retried.
	lfAccountCallBudget = 30 * time.Second

	maxLFAccountEmailBytes    = 254
	maxLFAccountUsernameRunes = 128

	minLFAccountSearchRunes = 3
	maxLFAccountSearchRunes = 200
	maxLFAccountSearchLimit = 10
)

// Caller-facing texts of get_lf_account. They are pinned by value in
// lf_account_test.go.
const (
	getLFAccountDescription = "Retrieve step: get one LF account (LFID) live by its exact LF username: the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username) and whether an administrator blocked the account. If you have a name or an e-mail address and not the username, find it first with search_lf_accounts."

	lfAccountNoAccountMessage = "No LF account was found with this username. Usernames are matched exactly, including case. To find a username from a name or an e-mail address, use search_lf_accounts."

	lfAccountNotConfiguredError = "Error: LF account lookup is not configured on this server"
	lfAccountFailedError        = "Error: LF account lookup could not be completed. This says nothing about whether the account exists. Try again later."
	// The refusal of a username never quotes it.
	lfAccountBadUsernameError = "Error: username is not an LF username"
)

// Caller-facing texts of search_lf_accounts. They are pinned by value in
// lf_account_test.go.
const (
	searchLFAccountsDescription = "Find step: resolve a name or an e-mail address to LF usernames (LFID), live. Use it when you do not know the LF username. A name matches the start of an account's name, given name, family name or LF username: up to 10 matches, each with the LF username and the name on the account's sign-in record. An exact e-mail address returns the LF username of the account that holds it as a verified primary or linked address. Then retrieve the account with get_lf_account."

	// lfAccountSearchNextStep goes with every match: the next step.
	lfAccountSearchNextStep = "Retrieve an account with get_lf_account and its username."
	// lfAccountSearchEmptyWarning goes with an empty list of a search by
	// name: that search does not find every account, so an empty list is not
	// "no such account".
	lfAccountSearchEmptyWarning = "Nothing matched this search. An exact e-mail address finds the account that holds it, and get_lf_account takes an exact LF username."
	// lfAccountSearchNoEmailWarning goes with an empty list of a search by
	// e-mail: it says what an e-mail matches.
	lfAccountSearchNoEmailWarning = "No LF account was found with this e-mail as a verified primary or linked address. An account that holds it unverified is not matched."
	// lfAccountSearchLimitWarning goes with a list as long as the limit. The
	// matches listed are some of the matches, in no order of closeness.
	lfAccountSearchLimitWarning = "More accounts may match this search than are listed. Add a word to narrow it, or give the exact LF username to get_lf_account."

	lfAccountSearchFailedError = "Error: LF account search could not be completed. This says nothing about whether any account matches. Try again later."
	lfAccountSearchEmailError  = "Error: a query with an @ must be one e-mail address"
	lfAccountSearchLengthError = "Error: query must be 3 to 200 characters"
	lfAccountSearchLimitError  = "Error: limit must be between 1 and 10"
	// lfAccountSearchRefusedError is the answer when the auth service does
	// not accept a query that passed this tool's own checks. The term rules
	// are the service's and are not restated here.
	lfAccountSearchRefusedError = "Error: this search was not accepted. Search with the start of a name, given name, family name or LF username, in fewer or longer words, or with an exact e-mail address."
)

const (
	lfAccountStatusFound     = "found"
	lfAccountStatusNoAccount = "no_account"
)

// lfAccountLookup is what the two tools ask of the auth-service client.
// *authsvc.Client implements it; the tests pass a fake.
type lfAccountLookup interface {
	AccountByEmail(ctx context.Context, email string) (authsvc.UserAccount, error)
	AccountByUsername(ctx context.Context, username string) (authsvc.UserAccount, error)
	SearchAccounts(ctx context.Context, query string, limit int) ([]authsvc.UserAccountMatch, error)
}

// LFAccountConfig holds the configuration of the LF account tools.
type LFAccountConfig struct {
	// Client is the auth-service client on the platform message bus.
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
// by field from the auth service's reply, or the answer that there is none.
// The set of fields is fixed: a field the auth service adds is not passed on
// until it is added here.
type lfAccountResult struct {
	Status   string           `json:"status"`            // "found" or "no_account"
	Message  string           `json:"message,omitempty"` // no_account only
	Username string           `json:"username,omitempty"`
	Name     string           `json:"name,omitempty"`
	Blocked  *bool            `json:"blocked,omitempty"` // absent where the account service has no such mark
	Emails   []lfAccountEmail `json:"emails,omitzero"`   // found: never nil, may be empty
	Logins   []lfAccountLogin `json:"logins,omitzero"`   // found: never nil, may be empty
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
	Query string `json:"query" jsonschema:"The start of a name, given name, family name or LF username (3 to 200 characters), or one exact e-mail address"`
	// Limit is a pointer so that a limit left out, which takes the default,
	// can be told from one given as 0, which is refused.
	Limit *int `json:"limit,omitempty" jsonschema:"Maximum number of matches to return for a name, 1 to 10 (default 10)"`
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
// the account's sign-in record, which is what a search by name reads. It is
// not called name: get_lf_account returns the account's display name as
// name, and the two can differ. A match by e-mail carries no RecordName: that
// lookup reads the account, not its sign-in record.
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
// how it ended, with the search's numbers. It holds no username, no query
// and nothing the auth service returned. It has no key of its own for the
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
// own text. It never writes a username, a query or text of the auth service.
func logLFAccountFailure(ctx context.Context, logger *slog.Logger, err error) {
	var failure *authsvc.LookupError
	if !errors.As(err, &failure) {
		reason := "unknown"
		if errors.Is(err, errLFAccountNoUsername) {
			reason = "no_username"
		}
		logger.ErrorContext(ctx, "LF account lookup failed", "reason", reason)
		return
	}
	attrs := []any{"subject", failure.Subject, "reason", failure.Reason}
	if failure.Err != nil {
		attrs = append(attrs, "error", failure.Err.Error())
	}
	logger.ErrorContext(ctx, "LF account lookup failed", attrs...)
}

// handleGetLFAccount implements get_lf_account: one account read by
// username, never retried. A lookup that could not be completed is a tool
// error, never the answer that there is no account.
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
// field. The lists are the service's own, in its order.
func foundLFAccount(account authsvc.UserAccount) lfAccountResult {
	out := lfAccountResult{
		Status:   lfAccountStatusFound,
		Username: account.Username,
		Name:     account.Name,
		Blocked:  account.Blocked,
		Emails:   make([]lfAccountEmail, 0, len(account.Emails)),
		Logins:   make([]lfAccountLogin, 0, len(account.Logins)),
	}
	for _, email := range account.Emails {
		out.Emails = append(out.Emails, lfAccountEmail{Email: email.Email, Primary: email.Primary, Verified: email.Verified})
	}
	for _, login := range account.Logins {
		out.Logins = append(out.Logins, lfAccountLogin{Provider: login.Provider, Handle: login.Handle})
	}
	return out
}

// isLFAccountEmail reports whether email, already trimmed, can be looked up
// as an e-mail address: at most 254 bytes, no white space, control character
// or "|", and exactly one "@" with text on both sides.
func isLFAccountEmail(email string) bool {
	if email == "" || len(email) > maxLFAccountEmailBytes {
		return false
	}
	if strings.ContainsFunc(email, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == '|'
	}) {
		return false
	}
	local, domain, ok := strings.Cut(email, "@")
	return ok && local != "" && domain != "" && !strings.Contains(domain, "@")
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

// handleSearchLFAccounts implements search_lf_accounts: one lookup, never
// retried. A query that holds an @ is looked up as an e-mail address; any
// other is searched as a name. A search that could not be completed is a
// tool error, never an empty list.
func handleSearchLFAccounts(ctx context.Context, req *mcp.CallToolRequest, args SearchLFAccountsArgs) (*mcp.CallToolResult, lfAccountSearchResult, error) {
	logger := newToolLogger(ctx, req)
	query := strings.TrimSpace(args.Query)
	byEmail := strings.Contains(query, "@")
	limit := maxLFAccountSearchLimit
	if args.Limit != nil {
		limit = *args.Limit
	}
	out := lfAccountSearchResult{Matches: []lfAccountMatch{}}
	use := &lfAccountUse{tool: "search_lf_accounts", outcome: lfAccountOutcomeRefused}
	defer func() {
		use.counts = []any{"matches", len(out.Matches), "limit", limit, "limit_reached", out.LimitReached, "by_email", byEmail}
		use.log(ctx, logger)
	}()

	if lfAccounts == nil {
		use.outcome = lfAccountOutcomeNotConfigured
		return nil, lfAccountSearchResult{}, toolError(lfAccountNotConfiguredError)
	}
	switch {
	case byEmail && !isLFAccountEmail(query):
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchEmailError)
	case !byEmail && (utf8.RuneCountInString(query) < minLFAccountSearchRunes || utf8.RuneCountInString(query) > maxLFAccountSearchRunes):
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchLengthError)
	case limit < 1 || limit > maxLFAccountSearchLimit:
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchLimitError)
	}

	lookupCtx, cancel := context.WithTimeout(ctx, lfAccountCallBudget)
	defer cancel()

	var err error
	if byEmail {
		out.Matches, err = lfAccountByEmail(lookupCtx, query)
	} else {
		out.Matches, err = lfAccountsByName(lookupCtx, query, limit)
	}
	if errors.Is(err, authsvc.ErrSearchRefused) {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchRefusedError)
	}
	if err != nil {
		use.outcome = lfAccountOutcomeFailed
		logLFAccountFailure(ctx, logger, err)
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchFailedError)
	}
	use.outcome = lfAccountOutcomeOK
	switch {
	case len(out.Matches) == 0 && byEmail:
		out.Warnings = []string{lfAccountSearchNoEmailWarning}
	case len(out.Matches) == 0:
		out.Warnings = []string{lfAccountSearchEmptyWarning}
	default:
		out.NextStep = lfAccountSearchNextStep
		if !byEmail && len(out.Matches) >= limit {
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

// errLFAccountNoUsername is the failure of an e-mail lookup whose account
// carries no LF username: there is nothing to return for it.
var errLFAccountNoUsername = errors.New("the account has no LF username")

// lfAccountByEmail returns the one match of an exact e-mail address: the LF
// username of the account that holds it, and nothing else of the account.
// No account is an empty list.
func lfAccountByEmail(ctx context.Context, email string) ([]lfAccountMatch, error) {
	account, err := lfAccounts.AccountByEmail(ctx, email)
	switch {
	case errors.Is(err, authsvc.ErrNoAccount):
		return []lfAccountMatch{}, nil
	case err != nil:
		return nil, err
	case account.Username == "":
		return nil, errLFAccountNoUsername
	}
	return []lfAccountMatch{{Username: account.Username}}, nil
}

// lfAccountsByName returns the matches of a search by name, each with the
// name on its sign-in record.
func lfAccountsByName(ctx context.Context, name string, limit int) ([]lfAccountMatch, error) {
	found, err := lfAccounts.SearchAccounts(ctx, name, limit)
	if err != nil {
		return nil, err
	}
	matches := make([]lfAccountMatch, 0, len(found))
	for _, match := range found {
		matches = append(matches, lfAccountMatch{Username: match.Username, RecordName: match.Name})
	}
	return matches, nil
}
