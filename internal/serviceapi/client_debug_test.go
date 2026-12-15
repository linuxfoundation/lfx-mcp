// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package serviceapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// stubRoundTripper answers every request with one canned response.
type stubRoundTripper struct {
	resp *http.Response
}

func (s *stubRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return s.resp, nil
}

// failingBody yields prefix and then fails with err, the way a transport
// read error surfaces part-way through a response body.
type failingBody struct {
	prefix io.Reader
	err    error
	closed bool
}

func (f *failingBody) Read(p []byte) (int, error) {
	n, err := f.prefix.Read(p)
	if err == io.EOF {
		return n, f.err
	}
	return n, err
}

func (f *failingBody) Close() error {
	f.closed = true
	return nil
}

// newDebugClientForTest builds a Client whose HTTP transport is rt, with the
// debug transport enabled and its DEBUG-level log lines captured in the
// returned buffer.
func newDebugClientForTest(t *testing.T, rt http.RoundTripper) (*Client, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	client, err := NewClient(Config{
		BaseURL:     "https://service.example.test",
		TokenSource: staticToken("token"),
		HTTPClient:  &http.Client{Transport: rt},
		DebugLogger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client, &logs
}

func TestServiceDebugTransport_BodyReadErrorIsReturned(t *testing.T) {
	readErr := errors.New("connection reset by peer")
	body := &failingBody{prefix: strings.NewReader(`{"items": [`), err: readErr}
	client, _ := newDebugClientForTest(t, &stubRoundTripper{resp: &http.Response{
		StatusCode: http.StatusOK,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       body,
	}})

	got, status, err := client.Get(context.Background(), "/v1/onboarding/status", nil)
	if err == nil {
		t.Fatalf("a body read error must fail the call as this request's error; got status %d body %q", status, got)
	}
	if got != nil {
		t.Errorf("no body must be returned alongside the error, got %q", got)
	}
	if !errors.Is(err, readErr) {
		t.Errorf("the transport error must be wrapped, got %v", err)
	}
	if !strings.Contains(err.Error(), "/v1/onboarding/status") {
		t.Errorf("the error must name the request path, got %v", err)
	}
	if !body.closed {
		t.Error("the upstream body must be closed after the failed read")
	}
}

func TestServiceDebugTransport_BodyReadErrorKeepsStatusAndHeaders(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			readErr := errors.New("connection reset by peer")
			client, _ := newDebugClientForTest(t, &stubRoundTripper{resp: &http.Response{
				StatusCode: status,
				Proto:      "HTTP/1.1",
				ProtoMajor: 1,
				ProtoMinor: 1,
				Header:     http.Header{"Retry-After": []string{"2"}},
				Body:       &failingBody{prefix: strings.NewReader(`{"code":`), err: readErr},
			}})

			resp, err := client.GetResponse(context.Background(), "/v1-alpha/projects/k8s", nil)
			if !errors.Is(err, readErr) {
				t.Errorf("error = %v, want the body read error", err)
			}
			if err != nil && !strings.Contains(err.Error(), "/v1-alpha/projects/k8s") {
				t.Errorf("the error must name the request path, got %v", err)
			}
			if resp == nil {
				t.Fatal("response = nil, want the status and headers kept")
			}
			if resp.StatusCode != status {
				t.Errorf("StatusCode = %d, want %d", resp.StatusCode, status)
			}
			if got := resp.Header.Get("Retry-After"); got != "2" {
				t.Errorf("Retry-After = %q, want 2", got)
			}
		})
	}
}

type recordingRoundTripper struct {
	auth string
	body string
}

func (r *recordingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.auth = req.Header.Get("Authorization")
	if req.Body != nil {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		r.body = string(body)
	}
	return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Body: http.NoBody}, nil
}

func TestServiceDebugTransport_RedactsBearerToken(t *testing.T) {
	const secret = "exchanged-user-token-d41d8cd9"
	upstream := &recordingRoundTripper{}
	var logs bytes.Buffer
	client, err := NewClient(Config{
		BaseURL:     "https://service.example.test",
		TokenSource: staticToken(secret),
		HTTPClient:  &http.Client{Transport: upstream},
		DebugLogger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if _, _, err := client.PostJSON(context.Background(), "/v1/things", map[string]int{"count": 7}); err != nil {
		t.Fatalf("PostJSON: %v", err)
	}

	if upstream.auth != "Bearer "+secret {
		t.Errorf("upstream Authorization = %q, want the real bearer token", upstream.auth)
	}
	if upstream.body != `{"count":7}` {
		t.Errorf("upstream body = %q, want the full request body", upstream.body)
	}
	if strings.Contains(logs.String(), secret) {
		t.Errorf("debug logs carry the bearer token:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "serviceapi outbound request") || !strings.Contains(logs.String(), `{\"count\":7}`) {
		t.Errorf("the debug dump must still carry the request body, got logs:\n%s", logs.String())
	}
}

func TestServiceDebugTransport_HealthyBodyReachesCallerIntact(t *testing.T) {
	const payload = `{"items": [{"uid": "m-1"}], "total": 1}`
	body := &failingBody{prefix: strings.NewReader(payload), err: io.EOF}
	client, logs := newDebugClientForTest(t, &stubRoundTripper{resp: &http.Response{
		StatusCode:    http.StatusOK,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		ContentLength: int64(len(payload)),
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          body,
	}})

	got, status, err := client.Get(context.Background(), "/v1/onboarding/status", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != http.StatusOK {
		t.Errorf("status must pass through unchanged, got %d", status)
	}
	if string(got) != payload {
		t.Errorf("caller must read the complete body: want %q got %q", payload, got)
	}
	if !body.closed {
		t.Error("the upstream body must be closed once it has been read")
	}
	if !strings.Contains(logs.String(), "serviceapi inbound response") || !strings.Contains(logs.String(), `\"total\": 1`) {
		t.Errorf("the debug dump must still carry the response body, got logs:\n%s", logs.String())
	}
}

func TestServiceDebugTransport_NilBodyIsTolerated(t *testing.T) {
	client, logs := newDebugClientForTest(t, &stubRoundTripper{resp: &http.Response{
		StatusCode: http.StatusNoContent,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     http.Header{},
		Body:       nil,
	}})

	got, status, err := client.Get(context.Background(), "/v1/onboarding/ping", nil)
	if err != nil {
		t.Fatalf("a nil body from a non-standard transport must not fail the call: %v", err)
	}
	if status != http.StatusNoContent || len(got) != 0 {
		t.Errorf("want 204 with an empty body, got %d %q", status, got)
	}
	if !strings.Contains(logs.String(), "serviceapi inbound response") {
		t.Errorf("the response must still be dumped, got logs:\n%s", logs.String())
	}
}
