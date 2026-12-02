// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package otel provides OpenTelemetry initialisation helpers for the LFX MCP server.
package otel

import (
	"context"
	"crypto/rand"
	"fmt"

	oteltrace "go.opentelemetry.io/otel/trace"
)

// Traceparent returns the W3C traceparent header value for a request made
// under ctx: the trace context of the span in ctx, or, when ctx carries none
// (tracing is off), that of a new trace that is not sampled, so that a
// downstream request always carries one. It writes the header itself rather
// than through the configured propagators: a caller of an upstream that
// takes no caller data forwards the trace context and nothing else, such as
// baggage.
func Traceparent(ctx context.Context) string {
	if sc := oteltrace.SpanContextFromContext(ctx); sc.IsValid() {
		return fmt.Sprintf("00-%s-%s-%02x", sc.TraceID(), sc.SpanID(), byte(sc.TraceFlags()&oteltrace.FlagsSampled))
	}
	var ids [24]byte
	if _, err := rand.Read(ids[:]); err != nil {
		return ""
	}
	return fmt.Sprintf("00-%x-%x-00", ids[:16], ids[16:])
}
