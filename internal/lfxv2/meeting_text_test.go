// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package lfxv2

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMeetingTextClient_EscapesPathsAndDecodes(t *testing.T) {
	var gotPath, gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.EscapedPath(), r.URL.RawQuery
		_, _ = w.Write([]byte(`{"name": "a.txt", "total_chars": 3, "offset": 1, "next_offset": 2, "text": "b"}`))
	}))
	defer server.Close()

	page, err := NewMeetingTextClient(server.URL+"/", server.Client()).AttachmentText(context.Background(), false, "m/1", "a 1", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/itx/meetings/m%2F1/attachments/a%201/text" {
		t.Errorf("path %q", gotPath)
	}
	if gotQuery != "offset=1&v=1" {
		t.Errorf("query %q", gotQuery)
	}
	if page.Text != "b" || page.NextOffset == nil || *page.NextOffset != 2 || page.TotalChars != 3 {
		t.Errorf("page %+v", page)
	}
}

func TestMeetingTextClient_StatusAnswers(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{http.StatusGone, `{"code": "410", "message": "this file is no longer stored"}`, "this file is no longer stored"},
		{http.StatusForbidden, `<html>denied</html>`, ""},
		{http.StatusTooManyRequests, `{"message": " too many requests; please try again shortly "}`, "too many requests; please try again shortly"},
		{http.StatusNotFound, `{"message": "no\u001b[31m readable\nfile"}`, "no [31m readable file"},
		{http.StatusInternalServerError, `{"message": "` + strings.Repeat("é", 400) + `"}`, strings.Repeat("é", meetingTextMaxMessage) + "..."},
		{http.StatusBadGateway, `{"message": "` + strings.Repeat("x", meetingTextMaxErrorBody) + `"}`, ""},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		_, err := NewMeetingTextClient(server.URL, server.Client()).PastMeetingTranscript(context.Background(), "p-1", 0, 10)
		server.Close()
		var routeErr *MeetingTextError
		if !errors.As(err, &routeErr) || routeErr.Status != tc.status || routeErr.Message != tc.want {
			t.Errorf("status %d: got %v", tc.status, err)
		}
	}
}

func TestMeetingTextClient_RefusesAnOversizedAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"text": "` + strings.Repeat("x", meetingTextMaxBody) + `"}`))
	}))
	defer server.Close()
	_, err := NewMeetingTextClient(server.URL, server.Client()).PastMeetingTranscript(context.Background(), "p-1", 0, 0)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("got %v", err)
	}
}
