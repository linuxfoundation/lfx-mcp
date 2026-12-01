// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the LFX auth service on
// the platform message bus (NATS request/reply). See conn.go.
package authsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
)

// requestTimeout bounds one request. The auth service replies within 10 s of
// starting a request, so a caller's time-out must be longer than that.
const requestTimeout = 12 * time.Second

// maxUserIDBytes bounds the user id the e-mail lookup replies with.
const maxUserIDBytes = 255

// ErrNoAccount is the answer "no LF account matches": the auth service
// replied exactly "user not found" to the first request of a lookup.
var ErrNoAccount = errors.New("no LF account matches")

// ErrSearchRefused is the auth service's refusal of a search query. It is an
// answer about the query, not a failure of the search.
var ErrSearchRefused = errors.New("the auth service refused the search query")

// Reasons a lookup could not be completed.
const (
	ReasonBus          = "bus_error"          // not sent or not answered: not connected, no responder, cancelled
	ReasonTimeout      = "timeout"            // no reply within the request's time-out or the call's budget
	ReasonUnavailable  = "unavailable"        // the auth service replied that the lookup is unavailable
	ReasonService      = "service_error"      // the auth service replied with any other failure
	ReasonMalformed    = "malformed_reply"    // the reply is not what the subject documents
	ReasonInconsistent = "inconsistent_reply" // the e-mail resolved to an account the read did not find
)

// LookupError is every outcome of a lookup other than an answer. It says
// nothing about whether an account exists. Its text holds the subject, the
// reason and, for a bus error or a time-out, the transport's own error text;
// it never holds the request payload or text the auth service returned.
type LookupError struct {
	Subject string
	Reason  string
	Err     error // the transport's error: ReasonBus and ReasonTimeout only
}

func (e *LookupError) Error() string {
	text := "auth service lookup failed: " + e.Reason + " on " + e.Subject
	if e.Err != nil {
		text += ": " + e.Err.Error()
	}
	return text
}

func (e *LookupError) Unwrap() error { return e.Err }

// Unreachable reports whether the failure says the auth service cannot be
// asked right now: the bus failed, the request timed out, or the service
// replied that the lookup is unavailable. A caller with more to look up stops
// asking: the service bounds its own load and nothing here retries.
func (e *LookupError) Unreachable() bool {
	return e.Reason == ReasonBus || e.Reason == ReasonTimeout || e.Reason == ReasonUnavailable
}

// Client is the client of the auth service on the platform message bus.
// Connect makes it. It logs nothing.
type Client struct {
	bus      bus
	closeBus func()
}

// envelope is the part of every JSON reply that says whether it is an error.
// It is read before the body. A reply with no success key is not an answer.
type envelope struct {
	Success *bool  `json:"success"`
	Error   string `json:"error"`
}

// readEnvelope returns the error text of a failure reply, and ok when the
// reply is a success. A reply that is not a JSON envelope is malformed.
func readEnvelope(subject string, reply []byte) (failure string, ok bool, err error) {
	var env envelope
	if json.Unmarshal(reply, &env) != nil || env.Success == nil {
		return "", false, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	return env.Error, *env.Success, nil
}

// headerCarrier adapts a request's headers to the trace propagator.
type headerCarrier nats.Header

func (c headerCarrier) Get(key string) string { return nats.Header(c).Get(key) }

func (c headerCarrier) Set(key, value string) { nats.Header(c).Set(key, value) }

func (c headerCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for key := range c {
		keys = append(keys, key)
	}
	return keys
}

// send makes one request and returns the reply's payload. The request
// carries the caller's trace context in its headers.
func (c *Client) send(ctx context.Context, subject string, payload []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	msg := nats.NewMsg(subject)
	msg.Data = payload
	otel.GetTextMapPropagator().Inject(ctx, headerCarrier(msg.Header))

	reply, err := c.bus.request(ctx, msg)
	if err != nil {
		reason := ReasonBus
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nats.ErrTimeout) {
			reason = ReasonTimeout
		}
		return nil, &LookupError{Subject: subject, Reason: reason, Err: err}
	}
	return reply.Data, nil
}

// AccountByEmail returns the LF account that holds email as a verified
// primary or linked address. It asks for the account's user id, then reads
// the account by that id; the user id does not leave this package. It returns
// ErrNoAccount when no account holds the address, and a *LookupError for
// every other outcome.
func (c *Client) AccountByEmail(ctx context.Context, email string) (UserAccount, error) {
	reply, err := c.send(ctx, subjectEmailToSub, []byte(email))
	if err != nil {
		return UserAccount{}, err
	}
	userID, err := readUserID(reply)
	if err != nil {
		return UserAccount{}, err
	}
	// The account was found a moment ago: "user not found" now is not an
	// answer about the address.
	return c.readAccount(ctx, accountReadRequest{UserID: userID}, false)
}

// AccountByUsername returns the LF account with exactly this LF username. It
// returns ErrNoAccount when there is none, and a *LookupError for every other
// outcome.
func (c *Client) AccountByUsername(ctx context.Context, username string) (UserAccount, error) {
	return c.readAccount(ctx, accountReadRequest{Username: username}, true)
}

// SearchAccounts returns up to limit LF accounts whose name or LF username
// the auth service matches to query; an empty list when nothing matched. It
// returns ErrSearchRefused when the auth service refuses the query, and a
// *LookupError for every other outcome.
func (c *Client) SearchAccounts(ctx context.Context, query string, limit int) ([]UserAccountMatch, error) {
	const subject = subjectAccountSearch
	payload, err := json.Marshal(accountSearchRequest{Query: query, Limit: limit})
	if err != nil {
		return nil, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	reply, err := c.send(ctx, subject, payload)
	if err != nil {
		return nil, err
	}
	failure, ok, err := readEnvelope(subject, reply)
	if err != nil {
		return nil, err
	}
	if !ok {
		switch failure {
		case replyInvalidRequest:
			return nil, ErrSearchRefused
		case replySearchUnavailable:
			return nil, &LookupError{Subject: subject, Reason: ReasonUnavailable}
		}
		return nil, &LookupError{Subject: subject, Reason: ReasonService}
	}
	var body accountSearchResponse
	if err := json.Unmarshal(reply, &body); err != nil {
		return nil, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	if body.Users == nil {
		return []UserAccountMatch{}, nil
	}
	return body.Users, nil
}

// readAccount makes the account read. Only on the first request of a lookup
// is "user not found" the answer ErrNoAccount.
func (c *Client) readAccount(ctx context.Context, req accountReadRequest, first bool) (UserAccount, error) {
	const subject = subjectAccountRead
	payload, err := json.Marshal(req)
	if err != nil {
		return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	reply, err := c.send(ctx, subject, payload)
	if err != nil {
		return UserAccount{}, err
	}
	failure, ok, err := readEnvelope(subject, reply)
	if err != nil {
		return UserAccount{}, err
	}
	if !ok {
		switch {
		case failure == replyUserNotFound && first:
			return UserAccount{}, ErrNoAccount
		case failure == replyUserNotFound:
			return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonInconsistent}
		case failure == replyReadUnavailable:
			return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonUnavailable}
		}
		return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonService}
	}
	var body accountReadResponse
	if err := json.Unmarshal(reply, &body); err != nil || body.Data == nil {
		return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	return *body.Data, nil
}

// readUserID reads the reply of the e-mail lookup: the user id as plain
// text, or the error envelope.
func readUserID(reply []byte) (string, error) {
	const subject = subjectEmailToSub
	text := strings.TrimSpace(string(reply))
	if strings.HasPrefix(text, "{") {
		failure, ok, err := readEnvelope(subject, []byte(text))
		switch {
		case err != nil:
			return "", err
		case ok:
			// A success envelope where a user id belongs.
			return "", &LookupError{Subject: subject, Reason: ReasonMalformed}
		case failure == replyUserNotFound:
			return "", ErrNoAccount
		}
		return "", &LookupError{Subject: subject, Reason: ReasonService}
	}
	if text == "" || len(text) > maxUserIDBytes || strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return "", &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	return text, nil
}
