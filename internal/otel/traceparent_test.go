// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package otel provides OpenTelemetry initialisation helpers for the LFX MCP server.
package otel

import (
	"context"
	"regexp"
	"testing"

	"go.opentelemetry.io/otel/baggage"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// TestTraceparent pins the header a request to an upstream carries: the
// trace context of the call and nothing else of it, and a new, unsampled
// trace when the call has none.
func TestTraceparent(t *testing.T) {
	traceID, _ := oteltrace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := oteltrace.SpanIDFromHex("00f067aa0ba902b7")
	member, _ := baggage.NewMember("user", "marker")
	bag, _ := baggage.New(member)
	for _, tc := range []struct {
		name  string
		flags oteltrace.TraceFlags
		want  string
	}{
		{"sampled", oteltrace.FlagsSampled, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		{"not sampled", 0, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"},
	} {
		ctx := oteltrace.ContextWithSpanContext(baggage.ContextWithBaggage(context.Background(), bag),
			oteltrace.NewSpanContext(oteltrace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: tc.flags}))
		if got := Traceparent(ctx); got != tc.want {
			t.Errorf("%s: Traceparent = %q, want %q", tc.name, got, tc.want)
		}
	}

	wellFormed := regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-00$`)
	first, second := Traceparent(context.Background()), Traceparent(context.Background())
	if !wellFormed.MatchString(first) || !wellFormed.MatchString(second) || first == second {
		t.Errorf("a call with no trace context must get a new unsampled trace each time, got %q and %q", first, second)
	}
}
