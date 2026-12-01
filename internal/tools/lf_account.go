// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
//
// This file holds the two LF account tools, get_lf_accounts and
// search_lf_accounts. They are brokered lookups: the auth service's account
// subjects are for trusted internal services and verify no caller token, so
// this server authorizes the person, and the registration gate
// (IsStaffClaimCaller) is that authorization. The tools are registered for a
// signed-in person with the lf_staff claim, and in stdio mode, and for no
// other caller.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Limits of the two account tools.
const (
	// maxLFAccountIdentifiers caps one get_lf_accounts call. Identifiers are
	// looked up one at a time and never retried, and the auth service bounds
	// its own requests in flight and their rate, so the cap is the server's
	// whole part in how much one call can ask of it.
	maxLFAccountIdentifiers = 10
	// lfAccountCallBudget bounds one call of either tool, however many
	// requests it makes.
	lfAccountCallBudget = 60 * time.Second

	maxLFAccountEmailBytes    = 254
	maxLFAccountUsernameRunes = 128

	minLFAccountSearchRunes = 3
	maxLFAccountSearchRunes = 200
	maxLFAccountSearchLimit = 10
)

// Caller-facing texts of get_lf_accounts. They are pinned by value in
// lf_account_test.go.
const (
	getLFAccountsDescription = "Look up LF accounts (LFID) live by exact e-mail address or exact LF username: up to 10 per call across emails and usernames. Each identifier gets one result with status found, no_account or lookup_failed. found returns the LF username, the display name, every e-mail with its primary and verified marks, the linked logins (with the GitHub username) and whether an administrator blocked the account. To find an account by name, use search_lf_accounts."

	lfAccountNoAccountEmailMessage    = "No LF account was found with this e-mail as a verified primary or linked address. An account that holds it unverified is not matched."
	lfAccountNoAccountUsernameMessage = "No LF account was found with this username. Usernames are matched exactly, including case."
	lfAccountLookupFailedMessage      = "The lookup could not be completed. This says nothing about whether an account exists; try again."
	lfAccountPartialWarning           = "Some lookups could not be completed (status lookup_failed). They say nothing about whether those accounts exist; try them again."

	lfAccountNotConfiguredError = "Error: LF account lookup is not configured on this server"
	lfAccountAllFailedError     = "Error: LF account lookup could not be completed. This says nothing about whether any account exists. Try again later."
	lfAccountNoIdentifiersError = "Error: provide at least one e-mail address in emails or one LF username in usernames"
	lfAccountTooManyError       = "Error: at most 10 identifiers per call (emails and usernames together); split the list into several calls"
	// The two refusals of one identifier name its position, never its value.
	lfAccountBadEmailErrorFormat    = "Error: emails[%d] is not an e-mail address"
	lfAccountBadUsernameErrorFormat = "Error: usernames[%d] is not an LF username"
)

// Caller-facing texts of search_lf_accounts. They are pinned by value in
// lf_account_test.go.
const (
	searchLFAccountsDescription = "Search LF accounts (LFID) live by name: matches the start of an account's name, given name, family name or LF username. Returns up to 10 matches, each with the LF username and the name on the account's sign-in record. get_lf_accounts takes a username and shows the account, with its display name. No search by e-mail address: get_lf_accounts takes an exact e-mail."

	// lfAccountSearchEmptyWarning goes with an empty list: the search does
	// not find every account, so an empty list is not "no such account".
	lfAccountSearchEmptyWarning = "Nothing matched this search. get_lf_accounts takes an exact LF username or e-mail address."
	// lfAccountSearchLimitWarning goes with a list as long as the limit. The
	// matches listed are some of the matches, in no order of closeness.
	lfAccountSearchLimitWarning = "More accounts may match this search than are listed. Add a word to narrow it, or give the exact LF username to get_lf_accounts."

	lfAccountSearchFailedError = "Error: LF account search could not be completed. This says nothing about whether any account matches. Try again later."
	lfAccountSearchEmailError  = "Error: name does not take an e-mail address. get_lf_accounts takes an exact e-mail address."
	lfAccountSearchLengthError = "Error: name must be 3 to 200 characters"
	lfAccountSearchLimitError  = "Error: limit must be between 1 and 10"
	// lfAccountSearchRefusedError is the answer when the auth service does
	// not accept a query that passed this tool's own two checks. The term
	// rules are the service's and are not restated here.
	lfAccountSearchRefusedError = "Error: this search was not accepted. Search with the start of a name, given name, family name or LF username, in fewer or longer words. get_lf_accounts takes an exact LF username or e-mail address."
)

const (
	lfAccountKindEmail    = "email"
	lfAccountKindUsername = "username"

	lfAccountStatusFound        = "found"
	lfAccountStatusNoAccount    = "no_account"
	lfAccountStatusLookupFailed = "lookup_failed"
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

// GetLFAccountsArgs defines the input of get_lf_accounts.
type GetLFAccountsArgs struct {
	Emails    []string `json:"emails,omitempty" jsonschema:"E-mail addresses to look up, each matched exactly against the verified primary or linked e-mails of an account"`
	Usernames []string `json:"usernames,omitempty" jsonschema:"LF usernames to look up, each matched exactly, including case"`
}

// lfAccountsResult is the output of get_lf_accounts: one entry per
// identifier, e-mails first, each list in the order given.
type lfAccountsResult struct {
	Results  []lfAccountEntry `json:"results"`
	Warnings []string         `json:"warnings"` // never nil; empty unless a lookup failed
}

// lfAccountEntry is the outcome of one identifier. A found entry carries the
// account, copied field by field from the auth service's reply; the other
// two carry a message. The set of fields is fixed: a field the auth service
// adds is not passed on until it is added here.
type lfAccountEntry struct {
	Identifier string           `json:"identifier"`        // as given, trimmed
	Kind       string           `json:"kind"`              // "email" or "username"
	Status     string           `json:"status"`            // "found", "no_account" or "lookup_failed"
	Message    string           `json:"message,omitempty"` // no_account and lookup_failed only
	Username   string           `json:"username,omitempty"`
	Name       string           `json:"name,omitempty"`
	Blocked    *bool            `json:"blocked,omitempty"` // absent where the account service has no such mark
	Emails     []lfAccountEmail `json:"emails,omitzero"`   // found: never nil, may be empty
	Logins     []lfAccountLogin `json:"logins,omitzero"`   // found: never nil, may be empty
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
	Name string `json:"name" jsonschema:"The start of a name, given name, family name or LF username: 3 to 200 characters, not an e-mail address"`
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
	Warnings     []string         `json:"warnings,omitempty"`
}

// lfAccountMatch is one account a search matched. RecordName is the name on
// the account's sign-in record, which is what the search reads. It is not
// called name: get_lf_accounts returns the account's display name as name,
// and the two can differ.
type lfAccountMatch struct {
	Username   string `json:"username"`
	RecordName string `json:"record_name,omitempty"`
}

// RegisterGetLFAccounts registers the get_lf_accounts tool.
func RegisterGetLFAccounts(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_lf_accounts",
		Description: getLFAccountsDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:        "Get LF Accounts",
			ReadOnlyHint: true,
		},
	}, handleGetLFAccounts)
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

// lfAccountUse is the use record of one call of either tool: who called
// which tool, how much was asked and how it ended, in numbers. It holds no
// identifier, no query text and nothing the auth service returned.
type lfAccountUse struct {
	tool        string
	caller      string
	identifiers int
	outcome     string
	counts      []any // alternating keys and values, numbers and booleans only
}

const (
	lfAccountOutcomeOK            = "ok"
	lfAccountOutcomePartial       = "partial"
	lfAccountOutcomeFailed        = "failed"
	lfAccountOutcomeRefused       = "refused"
	lfAccountOutcomeNotConfigured = "not_configured"
)

func (u *lfAccountUse) log(ctx context.Context, logger *slog.Logger) {
	attrs := append([]any{
		"tool", u.tool,
		"caller", u.caller,
		"identifiers", u.identifiers,
		"outcome", u.outcome,
	}, u.counts...)
	logger.InfoContext(ctx, "LF account tool used", attrs...)
}

// lfAccountCaller returns the LF username of the person calling, from the
// token; "" in stdio mode, which has none.
func lfAccountCaller(req *mcp.CallToolRequest) string {
	var tokenInfo *auth.TokenInfo
	if req != nil && req.Extra != nil {
		tokenInfo = req.Extra.TokenInfo
	}
	return callerUsername(tokenInfo)
}

// lfAccountIdentifier is one identifier to look up.
type lfAccountIdentifier struct {
	value    string // as given, trimmed
	kind     string
	position int // zero-based, in its own list as given
}

// handleGetLFAccounts implements get_lf_accounts. Nothing is asked of the
// auth service until every identifier has passed validation. Identifiers are
// then looked up one at a time, e-mails first, and never retried.
func handleGetLFAccounts(ctx context.Context, req *mcp.CallToolRequest, args GetLFAccountsArgs) (*mcp.CallToolResult, lfAccountsResult, error) {
	logger := newToolLogger(ctx, req)
	use := &lfAccountUse{
		tool:        "get_lf_accounts",
		caller:      lfAccountCaller(req),
		identifiers: len(args.Emails) + len(args.Usernames),
		outcome:     lfAccountOutcomeRefused,
		counts:      []any{"found", 0, "no_account", 0, "lookup_failed", 0},
	}
	defer use.log(ctx, logger)

	if lfAccounts == nil {
		use.outcome = lfAccountOutcomeNotConfigured
		return nil, lfAccountsResult{}, toolError(lfAccountNotConfiguredError)
	}
	identifiers, refusal := lfAccountIdentifiers(args)
	if refusal != "" {
		return nil, lfAccountsResult{}, toolError(refusal)
	}

	ctx, cancel := context.WithTimeout(ctx, lfAccountCallBudget)
	defer cancel()

	out := lfAccountsResult{Results: make([]lfAccountEntry, 0, len(identifiers)), Warnings: []string{}}
	var found, noAccount, failed int
	// stopped: the auth service could not be reached, or said it is
	// unavailable. The rest of the list is not asked.
	stopped := false
	for _, id := range identifiers {
		entry := lfAccountEntry{Identifier: id.value, Kind: id.kind}
		account, err := lookUpLFAccount(ctx, id, stopped)
		switch {
		case err == nil:
			found++
			entry.Status = lfAccountStatusFound
			entry.fill(account)
		case errors.Is(err, authsvc.ErrNoAccount):
			noAccount++
			entry.Status = lfAccountStatusNoAccount
			entry.Message = lfAccountNoAccountUsernameMessage
			if id.kind == lfAccountKindEmail {
				entry.Message = lfAccountNoAccountEmailMessage
			}
		default:
			failed++
			entry.Status = lfAccountStatusLookupFailed
			entry.Message = lfAccountLookupFailedMessage
			if !stopped {
				stopped = logLFAccountFailure(ctx, logger, err, "kind", id.kind, "position", id.position)
			}
		}
		out.Results = append(out.Results, entry)
	}
	use.counts = []any{"found", found, "no_account", noAccount, "lookup_failed", failed}

	if failed == len(identifiers) {
		use.outcome = lfAccountOutcomeFailed
		return nil, lfAccountsResult{}, toolError(lfAccountAllFailedError)
	}
	use.outcome = lfAccountOutcomeOK
	if failed > 0 {
		use.outcome = lfAccountOutcomePartial
		out.Warnings = []string{lfAccountPartialWarning}
	}

	prettyJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		use.outcome = lfAccountOutcomeFailed
		logger.ErrorContext(ctx, "failed to format the LF account result")
		return nil, lfAccountsResult{}, toolError("Error: failed to format result")
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(prettyJSON)}},
	}, out, nil
}

// errLFAccountNotAsked is the failure of an identifier that was not looked
// up because the auth service could not be reached for an earlier one.
var errLFAccountNotAsked = errors.New("not asked")

// lookUpLFAccount makes the one lookup of id, unless the list has stopped.
func lookUpLFAccount(ctx context.Context, id lfAccountIdentifier, stopped bool) (authsvc.UserAccount, error) {
	if stopped {
		return authsvc.UserAccount{}, errLFAccountNotAsked
	}
	if id.kind == lfAccountKindEmail {
		return lfAccounts.AccountByEmail(ctx, id.value)
	}
	return lfAccounts.AccountByUsername(ctx, id.value)
}

// logLFAccountFailure writes the ERROR record of one failed lookup or
// search: the subject, the reason and, for a bus error, the transport's own
// text, with the attrs the caller adds. It never writes an identifier or
// text of the auth service. It reports whether the failure says the auth
// service cannot be asked right now; an error of an unknown kind does.
func logLFAccountFailure(ctx context.Context, logger *slog.Logger, err error, attrs ...any) (unreachable bool) {
	var failure *authsvc.LookupError
	if !errors.As(err, &failure) {
		logger.ErrorContext(ctx, "LF account lookup failed", append(attrs, "reason", "unknown")...)
		return true
	}
	attrs = append(attrs, "subject", failure.Subject, "reason", failure.Reason)
	if failure.Err != nil {
		attrs = append(attrs, "error", failure.Err.Error())
	}
	logger.ErrorContext(ctx, "LF account lookup failed", attrs...)
	return failure.Unreachable()
}

// fill copies the account the auth service returned into the entry, field by
// field. The lists are the service's own, in its order.
func (e *lfAccountEntry) fill(account authsvc.UserAccount) {
	e.Username = account.Username
	e.Name = account.Name
	e.Blocked = account.Blocked
	e.Emails = make([]lfAccountEmail, 0, len(account.Emails))
	for _, email := range account.Emails {
		e.Emails = append(e.Emails, lfAccountEmail{Email: email.Email, Primary: email.Primary, Verified: email.Verified})
	}
	e.Logins = make([]lfAccountLogin, 0, len(account.Logins))
	for _, login := range account.Logins {
		e.Logins = append(e.Logins, lfAccountLogin{Provider: login.Provider, Handle: login.Handle})
	}
}

// lfAccountIdentifiers validates, trims and de-duplicates the identifiers of
// a call, e-mails first, each list in the order given. It returns the
// refusal text when the call must be refused: no identifier, one that is not
// an e-mail address or an LF username (named by its position, never by its
// value), or more than the cap once repeats are dropped. E-mails are
// compared without case, usernames with it.
func lfAccountIdentifiers(args GetLFAccountsArgs) ([]lfAccountIdentifier, string) {
	if len(args.Emails)+len(args.Usernames) == 0 {
		return nil, lfAccountNoIdentifiersError
	}
	identifiers := make([]lfAccountIdentifier, 0, len(args.Emails)+len(args.Usernames))
	seen := make(map[string]bool, len(args.Emails)+len(args.Usernames))
	for i, raw := range args.Emails {
		email := strings.TrimSpace(raw)
		if !isLFAccountEmail(email) {
			return nil, fmt.Sprintf(lfAccountBadEmailErrorFormat, i)
		}
		if key := lfAccountKindEmail + " " + strings.ToLower(email); !seen[key] {
			seen[key] = true
			identifiers = append(identifiers, lfAccountIdentifier{value: email, kind: lfAccountKindEmail, position: i})
		}
	}
	for i, raw := range args.Usernames {
		username := strings.TrimSpace(raw)
		if !isLFAccountUsername(username) {
			return nil, fmt.Sprintf(lfAccountBadUsernameErrorFormat, i)
		}
		if key := lfAccountKindUsername + " " + username; !seen[key] {
			seen[key] = true
			identifiers = append(identifiers, lfAccountIdentifier{value: username, kind: lfAccountKindUsername, position: i})
		}
	}
	if len(identifiers) > maxLFAccountIdentifiers {
		return nil, lfAccountTooManyError
	}
	return identifiers, ""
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
// looked up as an LF username: 1 to 128 characters, each a letter, a digit
// or one of . _ - + ' @. A user id or a token is neither.
func isLFAccountUsername(username string) bool {
	if username == "" || !utf8.ValidString(username) || utf8.RuneCountInString(username) > maxLFAccountUsernameRunes {
		return false
	}
	return !strings.ContainsFunc(username, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-+'@", r)
	})
}

// handleSearchLFAccounts implements search_lf_accounts: one request to the
// auth service, never retried. A search that could not be completed is a
// tool error, never an empty list.
func handleSearchLFAccounts(ctx context.Context, req *mcp.CallToolRequest, args SearchLFAccountsArgs) (*mcp.CallToolResult, lfAccountSearchResult, error) {
	logger := newToolLogger(ctx, req)
	limit := maxLFAccountSearchLimit
	if args.Limit != nil {
		limit = *args.Limit
	}
	use := &lfAccountUse{
		tool:        "search_lf_accounts",
		caller:      lfAccountCaller(req),
		identifiers: 1,
		outcome:     lfAccountOutcomeRefused,
		counts:      []any{"matches", 0, "limit", limit, "limit_reached", false},
	}
	defer use.log(ctx, logger)

	if lfAccounts == nil {
		use.outcome = lfAccountOutcomeNotConfigured
		return nil, lfAccountSearchResult{}, toolError(lfAccountNotConfiguredError)
	}
	name := strings.TrimSpace(args.Name)
	if strings.Contains(name, "@") {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchEmailError)
	}
	if n := utf8.RuneCountInString(name); n < minLFAccountSearchRunes || n > maxLFAccountSearchRunes {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchLengthError)
	}
	if limit < 1 || limit > maxLFAccountSearchLimit {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchLimitError)
	}

	ctx, cancel := context.WithTimeout(ctx, lfAccountCallBudget)
	defer cancel()

	matches, err := lfAccounts.SearchAccounts(ctx, name, limit)
	if errors.Is(err, authsvc.ErrSearchRefused) {
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchRefusedError)
	}
	if err != nil {
		use.outcome = lfAccountOutcomeFailed
		logLFAccountFailure(ctx, logger, err)
		return nil, lfAccountSearchResult{}, toolError(lfAccountSearchFailedError)
	}
	out := lfAccountSearchResult{
		Matches:      make([]lfAccountMatch, 0, len(matches)),
		LimitReached: len(matches) >= limit,
	}
	for _, match := range matches {
		out.Matches = append(out.Matches, lfAccountMatch{Username: match.Username, RecordName: match.Name})
	}
	switch {
	case len(out.Matches) == 0:
		out.Warnings = []string{lfAccountSearchEmptyWarning}
	case out.LimitReached:
		out.Warnings = []string{lfAccountSearchLimitWarning}
	}
	use.outcome = lfAccountOutcomeOK
	use.counts = []any{"matches", len(out.Matches), "limit", limit, "limit_reached", out.LimitReached}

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
