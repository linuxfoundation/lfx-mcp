// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the LFX auth service on
// the platform message bus (NATS request/reply). See conn.go.
//
// This file restates the auth service's subjects, reply strings and wire
// types. Their owner is github.com/linuxfoundation/lfx-v2-auth-service; they
// were copied from its branch feat/user-account-lookup at commit 2296a8c.
// The copy exists because that module declares a newer Go version than this
// one: when lfx-mcp's Go version reaches the module's, an import of its
// pkg/api and pkg/constants replaces this file.
package authsvc

// The three request subjects: UserEmailToSubSubject, UserAccountReadSubject
// and UserAccountSearchSubject in pkg/constants/subjects.go at 2296a8c.
const (
	subjectEmailToSub    = "lfx.auth-service.email_to_sub"
	subjectAccountRead   = "lfx.auth-service.user_account.read"
	subjectAccountSearch = "lfx.auth-service.user_account.search"
)

// The fixed error strings of the account subjects: ErrInvalidRequest,
// ErrUserNotFound, ErrUserAccountReadUnavailable and
// ErrUserAccountSearchUnavailable in pkg/api/user_account.go at 2296a8c. The
// e-mail lookup replies "user not found" too (docs/subjects/email_lookups.md).
const (
	replyInvalidRequest    = "invalid request"
	replyUserNotFound      = "user not found"
	replyReadUnavailable   = "user account read is unavailable"
	replySearchUnavailable = "user account search is unavailable"
)

// accountReadRequest is UserAccountReadRequest in pkg/api/user_account.go at
// 2296a8c. Exactly one field is set.
type accountReadRequest struct {
	UserID   string `json:"user_id,omitempty"`
	Username string `json:"username,omitempty"`
}

// accountReadResponse is UserAccountReadResponse in pkg/api/user_account.go
// at 2296a8c.
type accountReadResponse struct {
	Success bool         `json:"success"`
	Data    *UserAccount `json:"data,omitempty"`
	Error   string       `json:"error,omitempty"`
}

// UserAccount is one LF account as the account read returns it: UserAccount
// in pkg/api/user_account.go at 2296a8c.
type UserAccount struct {
	Username string             `json:"username,omitempty"`
	Name     string             `json:"name,omitempty"`
	Blocked  *bool              `json:"blocked,omitempty"`
	Emails   []UserAccountEmail `json:"emails"`
	Logins   []UserAccountLogin `json:"logins"`
}

// UserAccountEmail is one e-mail address of an account: UserAccountEmail in
// pkg/api/user_account.go at 2296a8c.
type UserAccountEmail struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// UserAccountLogin is one login linked to an account: UserAccountLogin in
// pkg/api/user_account.go at 2296a8c.
type UserAccountLogin struct {
	Provider string `json:"provider"`
	Handle   string `json:"handle,omitempty"`
}

// accountSearchRequest is UserAccountSearchRequest in pkg/api/user_account.go
// at 2296a8c.
type accountSearchRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

// accountSearchResponse is UserAccountSearchResponse in
// pkg/api/user_account.go at 2296a8c.
type accountSearchResponse struct {
	Success bool               `json:"success"`
	Users   []UserAccountMatch `json:"users,omitzero"`
	Error   string             `json:"error,omitempty"`
}

// UserAccountMatch is one account a search matched: UserAccountMatch in
// pkg/api/user_account.go at 2296a8c.
type UserAccountMatch struct {
	Username string `json:"username"`
	Name     string `json:"name,omitempty"`
}
