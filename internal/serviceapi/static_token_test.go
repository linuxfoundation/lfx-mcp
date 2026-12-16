// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package serviceapi provides an HTTP client for internal LFX service APIs.
package serviceapi

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testPAT = "lfi_test-personal-access-token"

func TestNewStaticTokenSourceRefusesEmptyToken(t *testing.T) {
	for _, token := range []string{"", "   "} {
		if _, err := NewStaticTokenSource(token); err == nil {
			t.Errorf("NewStaticTokenSource(%q) succeeded, want an error", token)
		}
	}
}

func TestStaticTokenSourceSendsTokenAsIs(t *testing.T) {
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	tokens, err := NewStaticTokenSource(testPAT)
	if err != nil {
		t.Fatalf("NewStaticTokenSource: %v", err)
	}
	client, err := NewClient(Config{BaseURL: server.URL, TokenSource: tokens})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if _, _, err := client.Get(context.Background(), "/projects/kubernetes", nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if want := "Bearer " + testPAT; gotAuth != want {
		t.Errorf("Authorization = %q, want %q", gotAuth, want)
	}
}

func TestStaticTokenSourceNeverPrintsToken(t *testing.T) {
	tokens, err := NewStaticTokenSource(testPAT)
	if err != nil {
		t.Fatalf("NewStaticTokenSource: %v", err)
	}

	var logs bytes.Buffer
	handlers := []slog.Handler{
		slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}),
		slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}),
	}
	for _, h := range handlers {
		logger := slog.New(h)
		logger.Info("token source", "source", tokens)
		logger.Info("token source value", "source", *tokens)
	}

	printed := []string{
		logs.String(),
		fmt.Sprintf("%v %+v %s %#v", tokens, tokens, tokens, tokens),
		fmt.Sprintf("%v %+v %s %#v", *tokens, *tokens, *tokens, *tokens),
	}
	for _, out := range printed {
		if strings.Contains(out, testPAT) {
			t.Errorf("output reveals the token: %s", out)
		}
	}
}

func TestStaticTokenSourceStaysOutOfDebugTrafficLog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"slug":"kubernetes"}`))
	}))
	t.Cleanup(server.Close)

	tokens, err := NewStaticTokenSource(testPAT)
	if err != nil {
		t.Fatalf("NewStaticTokenSource: %v", err)
	}
	var logs bytes.Buffer
	client, err := NewClient(Config{
		BaseURL:     server.URL,
		TokenSource: tokens,
		DebugLogger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if _, _, err := client.Get(context.Background(), "/projects/kubernetes", nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if logs.Len() == 0 {
		t.Fatal("debug transport logged nothing; the test would pass vacuously")
	}
	if strings.Contains(logs.String(), testPAT) {
		t.Errorf("debug traffic log reveals the token:\n%s", logs.String())
	}
}
