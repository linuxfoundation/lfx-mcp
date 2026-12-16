// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package insightstest provides response fixtures and stub servers for
// testing the LFX Insights tools without the Insights API or Auth0.
package insightstest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func workerGet(t *testing.T, w *Worker, path, bearer string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, w.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test response
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func TestWorkerServesTheRoutedFixture(t *testing.T) {
	w := NewWorker(t)
	w.Respond("/v1-alpha/projects/kuberntes", ProjectNotFound)

	resp, body := workerGet(t, w, "/v1-alpha/projects/kuberntes?x=1", "token")
	want := MustLoad(t, ProjectNotFound)
	if resp.StatusCode != want.StatusCode || string(body) != string(want.Body) {
		t.Errorf("got %d %s, want the %s fixture", resp.StatusCode, body, ProjectNotFound)
	}

	reqs := w.Requests()
	if len(reqs) != 1 {
		t.Fatalf("recorded %d requests, want 1", len(reqs))
	}
	got := reqs[0]
	if got.Method != http.MethodGet || got.Path != "/v1-alpha/projects/kuberntes" || got.Query.Get("x") != "1" || got.Authorization != "Bearer token" {
		t.Errorf("recorded %+v", got)
	}
}

func TestWorkerFallsBackToProjectOK(t *testing.T) {
	w := NewWorker(t)
	resp, body := workerGet(t, w, "/v1-alpha/projects/kubernetes", "token")
	if resp.StatusCode != http.StatusOK || string(body) != string(MustLoad(t, ProjectOK).Body) {
		t.Errorf("got %d %s, want the %s fixture", resp.StatusCode, body, ProjectOK)
	}
}

func TestWorkerRespondAllOverridesRoutes(t *testing.T) {
	w := NewWorker(t)
	w.Respond("/v1-alpha/projects/kubernetes", ProjectOK)
	w.RespondAll(RateLimited)

	resp, _ := workerGet(t, w, "/v1-alpha/projects/kubernetes", "token")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Errorf("got %d Retry-After=%q, want the %s fixture", resp.StatusCode, resp.Header.Get("Retry-After"), RateLimited)
	}
}

func TestWorkerRespondJSON(t *testing.T) {
	w := NewWorker(t)
	w.RespondJSON("/v1-alpha/openapi.json", []byte(`{"openapi":"3.0.3"}`))

	resp, body := workerGet(t, w, "/v1-alpha/openapi.json", "token")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" || string(body) != `{"openapi":"3.0.3"}` {
		t.Errorf("got %d %q %s, want 200 JSON with the body", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if resp, _ := workerGet(t, w, "/v1-alpha/openapi.json", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no bearer: got %d, want 401", resp.StatusCode)
	}
}

func TestWorkerRejectsRequestsWithoutAValidBearer(t *testing.T) {
	w := NewWorker(t)
	w.VerifyWith(func(token string) bool { return token == "good" })

	for name, bearer := range map[string]string{"no bearer": "", "unknown bearer": "forged"} {
		resp, body := workerGet(t, w, "/v1-alpha/projects/kubernetes", bearer)
		if resp.StatusCode != http.StatusUnauthorized || string(body) != string(MustLoad(t, Unauthorized).Body) {
			t.Errorf("%s: got %d %s, want the %s fixture", name, resp.StatusCode, body, Unauthorized)
		}
	}
	if resp, _ := workerGet(t, w, "/v1-alpha/projects/kubernetes", "good"); resp.StatusCode != http.StatusOK {
		t.Errorf("verified bearer: got %d, want 200", resp.StatusCode)
	}
	if n := w.Calls(); n != 3 {
		t.Errorf("Calls() = %d, want 3: rejected requests count too", n)
	}
}

func exchange(t *testing.T, e *TokenEndpoint, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(e.URL, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test response
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func exchangeForm(subject string) url.Values {
	return url.Values{
		"grant_type":         {TokenExchangeGrantType},
		"subject_token":      {subject},
		"subject_token_type": {"https://mcp.example/mcp"},
		"audience":           {"https://insights.example/api"},
		"client_id":          {"mcp-client"},
	}
}

func TestTokenEndpointIssuesATokenPerExchange(t *testing.T) {
	e := NewTokenEndpoint(t)

	status, body := exchange(t, e, exchangeForm("alice-mcp-token"))
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	token, _ := body["access_token"].(string)
	if token == "" || body["token_type"] != "Bearer" || body["expires_in"] != float64(3600) {
		t.Errorf("response %v, want a Bearer token for 3600 seconds", body)
	}
	if !e.Issued(token) || e.Issued("forged") {
		t.Errorf("Issued(%q) = %v, Issued(forged) = %v", token, e.Issued(token), e.Issued("forged"))
	}
	if e.TokenFor("alice-mcp-token") != token {
		t.Errorf("TokenFor = %q, want %q", e.TokenFor("alice-mcp-token"), token)
	}
	if strings.Contains(token, "alice") {
		t.Errorf("token %q carries the subject token", token)
	}

	_, again := exchange(t, e, exchangeForm("alice-mcp-token"))
	exchange(t, e, exchangeForm("bob-mcp-token"))
	if again["access_token"] == token {
		t.Error("a second exchange returned the same token; Auth0 issues a new one each time")
	}
	if e.Exchanges("alice-mcp-token") != 2 || e.Exchanges("bob-mcp-token") != 1 || e.TotalExchanges() != 3 {
		t.Errorf("exchanges alice=%d bob=%d total=%d, want 2, 1, 3", e.Exchanges("alice-mcp-token"), e.Exchanges("bob-mcp-token"), e.TotalExchanges())
	}
	if got := e.Requests(); len(got) != 3 || got[0].Get("audience") != "https://insights.example/api" {
		t.Errorf("recorded requests %v", got)
	}
}

func TestTokenEndpointExpiresIn(t *testing.T) {
	e := NewTokenEndpoint(t)
	e.SetExpiresIn(60)
	if _, body := exchange(t, e, exchangeForm("alice-mcp-token")); body["expires_in"] != float64(60) {
		t.Errorf("expires_in %v, want 60", body["expires_in"])
	}
}

func TestTokenEndpointRejectsOtherRequests(t *testing.T) {
	e := NewTokenEndpoint(t)

	clientCredentials := exchangeForm("alice-mcp-token")
	clientCredentials.Set("grant_type", "client_credentials")
	noSubject := exchangeForm("")

	for name, form := range map[string]url.Values{"client_credentials grant": clientCredentials, "no subject token": noSubject} {
		if status, body := exchange(t, e, form); status != http.StatusBadRequest || body["error"] == "" {
			t.Errorf("%s: got %d %v, want 400 with an OAuth error", name, status, body)
		}
	}
	if n := e.TotalExchanges(); n != 0 {
		t.Errorf("TotalExchanges() = %d, want 0", n)
	}
	if n := len(e.Requests()); n != 2 {
		t.Errorf("recorded %d requests, want 2: rejected ones count too", n)
	}
}

func TestStubsAreSafeForParallelCalls(t *testing.T) {
	e := NewTokenEndpoint(t)
	w := NewWorker(t)
	w.VerifyWith(e.Issued)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.PostForm(e.URL, exchangeForm("alice-mcp-token"))
			if err != nil {
				t.Error(err)
				return
			}
			var body struct {
				AccessToken string `json:"access_token"`
			}
			err = json.NewDecoder(resp.Body).Decode(&body)
			_ = resp.Body.Close()
			if err != nil {
				t.Error(err)
				return
			}
			req, _ := http.NewRequest(http.MethodGet, w.URL+"/v1-alpha/projects/kubernetes", nil)
			req.Header.Set("Authorization", "Bearer "+body.AccessToken)
			got, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			_ = got.Body.Close()
			if got.StatusCode != http.StatusOK {
				t.Errorf("worker status %d, want 200 for an issued token", got.StatusCode)
			}
		}()
	}
	wg.Wait()
	if e.TotalExchanges() != 8 || w.Calls() != 8 {
		t.Errorf("exchanges %d, worker calls %d, want 8 each", e.TotalExchanges(), w.Calls())
	}
}
