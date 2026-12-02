// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package authsvc is the LFX MCP server's client of the platform message bus
// (NATS request/reply). See conn.go.
package authsvc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go"
)

// requestTimeout bounds one request. The auth service replies within 10 s of
// starting a request, and the v1 sync helper has one 10 s deadline for its
// lookup, so a caller's time-out must be longer than that.
const requestTimeout = 12 * time.Second

// ErrNoAccount is the answer "no LF account matches": the auth service
// replied exactly "user not found" to the account read.
var ErrNoAccount = errors.New("no LF account matches")

// ErrSearchRefused is the auth service's refusal of a search query. It is an
// answer about the query, not a failure of the search.
var ErrSearchRefused = errors.New("the auth service refused the search query")

// Reasons a lookup could not be completed.
const (
	ReasonBus         = "bus_error"       // not sent or not answered: not connected, no responder, cancelled
	ReasonTimeout     = "timeout"         // no reply within the request's time-out or the call's budget
	ReasonUnavailable = "unavailable"     // the auth service replied that the lookup is unavailable
	ReasonService     = "service_error"   // the service replied with any other failure
	ReasonMalformed   = "malformed_reply" // the reply is not what the subject documents
	ReasonAmbiguous   = "ambiguous_user"  // the v1 sync helper replied that more than one v1 user has the username
)

// LookupError is every outcome of a lookup other than an answer. It says
// nothing about whether an account exists. Its text holds the subject, the
// reason and, for a bus error or a time-out, the transport's own error text;
// it never holds the request payload or text the service returned.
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

// Client is the client of the auth service and of the v1 sync helper on the
// platform message bus. Connect makes it. It logs nothing.
type Client struct {
	bus         bus
	closeBus    func()
	traceparent func(context.Context) string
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

// send makes one request and returns the reply's payload. traceparent is the
// only header a request carries: nothing else of the caller's request is
// forwarded.
func (c *Client) send(ctx context.Context, subject string, payload []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	msg := nats.NewMsg(subject)
	msg.Data = payload
	if c.traceparent != nil {
		if value := c.traceparent(ctx); value != "" {
			msg.Header.Set("traceparent", value)
		}
	}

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

// AccountByUsername returns the LF account with exactly this LF username. It
// returns ErrNoAccount when there is none, and a *LookupError for every other
// outcome.
func (c *Client) AccountByUsername(ctx context.Context, username string) (UserAccount, error) {
	const subject = subjectAccountRead
	payload, err := json.Marshal(accountReadRequest{Username: username})
	if err != nil {
		return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	reply, err := c.send(ctx, subjectAccountRead, payload)
	if err != nil {
		return UserAccount{}, err
	}
	failure, ok, err := readEnvelope(subject, reply)
	if err != nil {
		return UserAccount{}, err
	}
	if !ok {
		switch failure {
		case replyUserNotFound:
			return UserAccount{}, ErrNoAccount
		case replyReadUnavailable:
			return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonUnavailable}
		}
		return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonService}
	}
	var body accountReadResponse
	if err := json.Unmarshal(reply, &body); err != nil || body.Data == nil || body.Data.Emails == nil || body.Data.Logins == nil {
		// A found account always carries both lists, [] when it has none: a
		// reply without one is not the answer "no e-mails" or "no logins".
		return UserAccount{}, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	return *body.Data, nil
}

// SearchAccounts returns up to limit LF accounts that the auth service
// matches to query: by name, by the start of an LF username or by e-mail
// address, as its search subject documents. The query is passed as given. An
// empty list means nothing matched. It
// returns ErrSearchRefused when the auth service refuses the query, and a
// *LookupError for every other outcome.
func (c *Client) SearchAccounts(ctx context.Context, query string, limit int) ([]UserAccountMatch, error) {
	const subject = subjectAccountSearch
	payload, err := json.Marshal(accountSearchRequest{Query: query, Limit: limit})
	if err != nil {
		return nil, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	reply, err := c.send(ctx, subjectAccountSearch, payload)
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
	if err := json.Unmarshal(reply, &body); err != nil || body.Users == nil {
		// A success always carries the list, [] when nothing matched: a
		// reply without it is not the answer "nothing matched".
		return nil, &LookupError{Subject: subject, Reason: ReasonMalformed}
	}
	return body.Users, nil
}
