// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxfoundation/lfx-mcp/internal/authsvc"
	localOtel "github.com/linuxfoundation/lfx-mcp/internal/otel"
	"github.com/linuxfoundation/lfx-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// busRequest is one request the fake message bus received.
type busRequest struct {
	Subject string
	Payload string
}

// fakeMessageBus stands in for the platform message bus and the services
// behind it, on a loopback listener: internal/authsvc is the only package
// that can reach the bus, and it takes an address. It speaks just enough of
// the bus's wire protocol for that one client: the greeting, the keep-alive,
// the client's reply inbox, and a reply to each request, which answer gives.
type fakeMessageBus struct {
	listener net.Listener

	mu       sync.Mutex
	answer   func(subject, payload string) string
	requests []busRequest
}

func newFakeMessageBus(t *testing.T) *fakeMessageBus {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	bus := &fakeMessageBus{listener: listener}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go bus.serve(conn)
		}
	}()
	return bus
}

func (b *fakeMessageBus) address() string { return "nats://" + b.listener.Addr().String() }

func (b *fakeMessageBus) setAnswer(answer func(subject, payload string) string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answer, b.requests = answer, nil
}

func (b *fakeMessageBus) received() []busRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]busRequest{}, b.requests...)
}

// serve answers one client until it hangs up. A request arrives as
// "PUB <subject> <reply> <size>" or, with headers, as
// "HPUB <subject> <reply> <header size> <size>", followed by its bytes; the
// reply goes to the client's inbox subscription.
func (b *fakeMessageBus) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, `INFO {"server_id":"fake","version":"2.10.0","proto":1,"headers":true,"max_payload":1048576}`+"\r\n"); err != nil {
		return
	}
	reader := bufio.NewReader(conn)
	inbox := ""
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "PING":
			if _, err := io.WriteString(conn, "PONG\r\n"); err != nil {
				return
			}
		case "SUB":
			inbox = fields[len(fields)-1]
		case "PUB", "HPUB":
			if len(fields) < 4 {
				return
			}
			size, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				return
			}
			headerSize := 0
			if fields[0] == "HPUB" {
				if headerSize, err = strconv.Atoi(fields[len(fields)-2]); err != nil || headerSize > size {
					return
				}
			}
			body := make([]byte, size+len("\r\n"))
			if _, err := io.ReadFull(reader, body); err != nil {
				return
			}
			subject, payload := fields[1], string(body[headerSize:size])
			b.mu.Lock()
			b.requests = append(b.requests, busRequest{Subject: subject, Payload: payload})
			reply := b.answer(subject, payload)
			b.mu.Unlock()
			if _, err := fmt.Fprintf(conn, "MSG %s %s %d\r\n%s\r\n", fields[2], inbox, len(reply), reply); err != nil {
				return
			}
		}
	}
}

// lockedLog is a log sink that the server and the bus client's own
// goroutines write to while the test reads it.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// TestGetLFAccount_RequestPathLogsAndTracesNoMeetingInviteEmail pins T-7 on
// the request path TestLFAccountTools_RequestPathLogsAndTracesNothingLookedUp
// uses, here with an account that is found: get_lf_account is driven
// through newServer, its middleware and the bus client, with the server's
// logger at debug level and every span recorded. Whether the meeting-invite
// lookup answers with an address (T-1) or fails (T-4), the account is
// returned, and neither the username nor the address reaches a log line or
// a span: not from the handler, the bus client, the middleware or the SDK's
// own logger. The same holds for the organization, the job title and the
// country of the account (M-7): the result carries the three, and no log
// line and no span does.
func TestGetLFAccount_RequestPathLogsAndTracesNoMeetingInviteEmail(t *testing.T) {
	const (
		username = "jdoe-t7"
		address  = "person-t7@example.org"

		organization = "Example Corp-m7"
		jobTitle     = "Engineer-m7"
		country      = "Spain-m7"

		accountSubject = "lfx.auth-service.user_account.read"
		meetingSubject = "lfx.lookup_v1_user_meeting_email.by_username"
		accountReply   = `{"success":true,"data":{"username":"` + username + `",` +
			`"organization":"` + organization + `","job_title":"` + jobTitle + `","country":"` + country + `",` +
			`"sign_in_blocked":true,"emails":[],"logins":[]}}`
	)
	// What every found account of this test carries, whatever the
	// meeting-invite lookup does.
	profile := []string{
		`"organization": "` + organization + `"`, `"job_title": "` + jobTitle + `"`, `"country": "` + country + `"`,
		`"sign_in_blocked": true`,
	}
	hiddenValues := []string{username, address, "example.org", organization, jobTitle, country}

	logs := &lockedLog{}
	prevLogger := logger
	logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	t.Cleanup(func() { logger = prevLogger })

	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	// The bus client, connected as main connects it.
	bus := newFakeMessageBus(t)
	accountClient, err := authsvc.Connect(bus.address(), logger, localOtel.Traceparent)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	tools.SetLFAccountConfig(&tools.LFAccountConfig{Client: accountClient})
	t.Cleanup(func() {
		tools.SetLFAccountConfig(nil)
		accountClient.Close()
	})
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(logs.String(), "message bus connected"); {
		if time.Now().After(deadline) {
			t.Fatalf("the client did not connect to the fake message bus:\n%s", logs.String())
		}
		time.Sleep(time.Millisecond)
	}

	server := newServer(Config{Mode: "stdio", Tools: staffClaimOnlyTools}, "test", nil)
	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect failed: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	for _, tc := range []struct {
		name         string
		meetingReply string
		wantInResult []string
		wantUse      string
		wantFailures int
	}{
		{name: "T-1 set", meetingReply: address,
			wantInResult: []string{`"status": "found"`, `"username": "` + username + `"`, `"status": "set"`, `"email": "` + address + `"`},
			wantUse:      `"outcome":"found","meeting_email_failed":false`},
		{name: "T-4 unavailable", meetingReply: "error: lookup_failed for " + username + " <" + address + ">",
			wantInResult: []string{`"status": "found"`, `"username": "` + username + `"`, `"status": "unavailable"`},
			wantUse:      `"outcome":"found","meeting_email_failed":true`, wantFailures: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus.setAnswer(func(subject, _ string) string {
				if subject == meetingSubject {
					return tc.meetingReply
				}
				return accountReply
			})
			before := len(logs.String())

			res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_lf_account", Arguments: map[string]any{"username": username}})
			if err != nil {
				t.Fatalf("CallTool: %v", err)
			}
			if res.IsError || len(res.Content) != 1 {
				t.Fatalf("want the account, got %+v", res)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			for _, want := range slices.Concat(tc.wantInResult, profile) {
				if !strings.Contains(text, want) {
					t.Errorf("the result must hold %s:\n%s", want, text)
				}
			}
			wantRequests := []busRequest{
				{Subject: accountSubject, Payload: `{"username":"` + username + `"}`},
				{Subject: meetingSubject, Payload: username},
			}
			if got := bus.received(); !reflect.DeepEqual(got, wantRequests) {
				t.Errorf("requests on the bus:\n got %v\nwant %v", got, wantRequests)
			}

			written := logs.String()[before:]
			if got := strings.Count(written, `"msg":"LF account tool used"`); got != 1 || !strings.Contains(written, tc.wantUse) {
				t.Errorf("want one use record with %s, got:\n%s", tc.wantUse, written)
			}
			failures := 0
			for _, line := range strings.Split(written, "\n") {
				if !strings.Contains(line, `"level":"ERROR"`) {
					continue
				}
				failures++
				if !strings.Contains(line, `"subject":"`+meetingSubject+`"`) || !strings.Contains(line, `"reason":"service_error"`) {
					t.Errorf("the ERROR record must hold the subject and the reason: %s", line)
				}
			}
			if failures != tc.wantFailures {
				t.Errorf("want %d ERROR record(s), got:\n%s", tc.wantFailures, written)
			}
		})
	}

	for _, hidden := range hiddenValues {
		if strings.Contains(logs.String(), hidden) {
			t.Errorf("%q reached the log:\n%s", hidden, logs.String())
		}
	}
	spans := recorder.Ended()
	if len(spans) < 2 {
		t.Fatalf("want a span per call, got %d", len(spans))
	}
	for _, span := range spans {
		text := span.Name()
		for _, attr := range span.Attributes() {
			text += " " + string(attr.Key) + "=" + attr.Value.String()
		}
		for _, event := range span.Events() {
			text += " " + event.Name
			for _, attr := range event.Attributes {
				text += " " + string(attr.Key) + "=" + attr.Value.String()
			}
		}
		for _, hidden := range hiddenValues {
			if strings.Contains(text, hidden) {
				t.Errorf("%q reached a span: %s", hidden, text)
			}
		}
	}
}
