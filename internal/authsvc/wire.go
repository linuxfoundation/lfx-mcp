// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the platform message bus
// (NATS request/reply). See conn.go.
//
// This file restates the auth service's two subjects, reply strings and wire
// types. Their owner is github.com/linuxfoundation/lfx-v2-auth-service; they
// were copied from its release v0.5.26.
// The copy exists because that module declares a newer Go version than this
// one: when lfx-mcp's Go version reaches the module's, an import of its
// pkg/api and pkg/constants replaces this file. The package's third subject,
// the v1 sync helper's, is in synchelper.go.
package authsvc

// The auth service's two request subjects: UserAccountReadSubject and
// UserAccountSearchSubject in pkg/constants/subjects.go at v0.5.26.
const (
	subjectAccountRead   = "lfx.auth-service.user_account.read"
	subjectAccountSearch = "lfx.auth-service.user_account.search"
)

// The fixed error strings of the account subjects: ErrInvalidRequest,
// ErrUserNotFound, ErrUserAccountReadUnavailable and
// ErrUserAccountSearchUnavailable in pkg/api/user_account.go at v0.5.26.
const (
	replyInvalidRequest    = "invalid request"
	replyUserNotFound      = "user not found"
	replyReadUnavailable   = "user account read is unavailable"
	replySearchUnavailable = "user account search is unavailable"
)

// accountReadRequest is the part of UserAccountReadRequest in
// pkg/api/user_account.go at v0.5.26 that this server sends: it reads an
// account by username only, so the owner's user_id field is not restated.
type accountReadRequest struct {
	Username string `json:"username,omitempty"`
}

// accountReadResponse is UserAccountReadResponse in pkg/api/user_account.go
// at v0.5.26.
type accountReadResponse struct {
	Success bool         `json:"success"`
	Data    *UserAccount `json:"data,omitempty"`
	Error   string       `json:"error,omitempty"`
}

// UserAccount is one LF account as the account read returns it: UserAccount
// in pkg/api/user_account.go, with its fields in the owner's order. Username,
// Name, Blocked, Emails and Logins are restated at v0.5.26. Organization,
// JobTitle and Country are restated at v0.6.0
// (linuxfoundation/lfx-v2-auth-service#128). SignInBlocked is restated from
// linuxfoundation/lfx-v2-auth-service#129, which no release holds yet, and
// is to be named here by its release when it exists.
//
// Organization, JobTitle and Country are the account's profile values as the
// person entered them: not verified, and Country in no standard form.
// SignInBlocked says whether sign-in is blocked after failed attempts, from
// at least one address. It is nil when the service does not know, and nil
// never means false. It is not an administrator's block, which is Blocked.
type UserAccount struct {
	Username      string             `json:"username,omitempty"`
	Name          string             `json:"name,omitempty"`
	Organization  string             `json:"organization,omitempty"`
	JobTitle      string             `json:"job_title,omitempty"`
	Country       string             `json:"country,omitempty"`
	Blocked       *bool              `json:"blocked,omitempty"`
	SignInBlocked *bool              `json:"sign_in_blocked,omitempty"`
	Emails        []UserAccountEmail `json:"emails"`
	Logins        []UserAccountLogin `json:"logins"`
}

// UserAccountEmail is one e-mail address of an account: UserAccountEmail in
// pkg/api/user_account.go at v0.5.26.
type UserAccountEmail struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// UserAccountLogin is one login linked to an account: UserAccountLogin in
// pkg/api/user_account.go at v0.5.26.
type UserAccountLogin struct {
	Provider string `json:"provider"`
	Handle   string `json:"handle,omitempty"`
}

// accountSearchRequest is UserAccountSearchRequest in pkg/api/user_account.go
// at v0.5.26.
type accountSearchRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

// accountSearchResponse is UserAccountSearchResponse in
// pkg/api/user_account.go at v0.5.26.
type accountSearchResponse struct {
	Success bool               `json:"success"`
	Users   []UserAccountMatch `json:"users,omitzero"`
	Error   string             `json:"error,omitempty"`
}

// UserAccountMatch is one account a search matched: UserAccountMatch in
// pkg/api/user_account.go at v0.5.26.
type UserAccountMatch struct {
	Username string `json:"username"`
	Name     string `json:"name,omitempty"`
}
