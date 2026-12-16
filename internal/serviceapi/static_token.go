// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package serviceapi provides an HTTP client for internal LFX service APIs.
package serviceapi

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

const redactedToken = "[REDACTED]"

// StaticTokenSource sends one fixed bearer token on every request, such as a
// developer's personal access token in local stdio mode.
type StaticTokenSource struct {
	token string
}

// NewStaticTokenSource returns a StaticTokenSource for token.
func NewStaticTokenSource(token string) (*StaticTokenSource, error) {
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("static token is empty")
	}
	return &StaticTokenSource{token: token}, nil
}

// GetToken implements TokenSource.
func (s StaticTokenSource) GetToken(context.Context) (string, error) {
	return s.token, nil
}

// String, GoString and LogValue keep the token out of any log line or error
// message that prints the source, since fmt and slog would otherwise print
// the struct field.
func (s StaticTokenSource) String() string { return redactedToken }

// GoString implements fmt.GoStringer.
func (s StaticTokenSource) GoString() string { return redactedToken }

// LogValue implements slog.LogValuer.
func (s StaticTokenSource) LogValue() slog.Value { return slog.StringValue(redactedToken) }
