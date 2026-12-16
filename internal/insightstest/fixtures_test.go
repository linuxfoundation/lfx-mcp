// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package insightstest provides response fixtures and stub servers for
// testing the LFX Insights tools without the Insights API or Auth0.
package insightstest

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var everyShape = []struct {
	name   string
	status int
}{
	{ProjectOK, http.StatusOK},
	{Unauthorized, http.StatusUnauthorized},
	{TierForbidden, http.StatusForbidden},
	{ProjectNotFound, http.StatusNotFound},
	{RateLimited, http.StatusTooManyRequests},
	{UpstreamUnavailable, http.StatusServiceUnavailable},
}

func TestFixturesCoverEveryShape(t *testing.T) {
	names := Names()
	for _, shape := range everyShape {
		if !slices.Contains(names, shape.name) {
			t.Errorf("no fixture %s, have %v", shape.name, names)
			continue
		}
		f := MustLoad(t, shape.name)
		if f.StatusCode != shape.status {
			t.Errorf("%s: status %d, want %d", shape.name, f.StatusCode, shape.status)
		}
		if !strings.HasPrefix(f.Header.Get("Content-Type"), "application/json") {
			t.Errorf("%s: Content-Type %q, want JSON", shape.name, f.Header.Get("Content-Type"))
		}
		if !json.Valid(f.Body) {
			t.Errorf("%s: body is not JSON: %s", shape.name, f.Body)
		}
	}
	if len(names) != len(everyShape) {
		t.Errorf("fixtures %v, want exactly the %d shapes the tools handle", names, len(everyShape))
	}
}

// errorBody is the error shape every Insights API and Worker error shares
// (api/docs/site/errors.md in linuxfoundation/insights).
type errorBody struct {
	StatusCode int    `json:"statusCode"`
	Code       string `json:"code"`
	Error      string `json:"error"`
	Message    string `json:"message"`
	Candidates *[]struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"candidates"`
}

func TestErrorFixturesFollowTheDocumentedShape(t *testing.T) {
	wantCode := map[string]string{
		Unauthorized:        "unauthorized",
		TierForbidden:       "tier_forbidden",
		ProjectNotFound:     "not_found",
		RateLimited:         "rate_limit_exceeded",
		UpstreamUnavailable: "upstream_unavailable",
	}
	for name, code := range wantCode {
		f := MustLoad(t, name)
		var body errorBody
		if err := json.Unmarshal(f.Body, &body); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if body.StatusCode != f.StatusCode {
			t.Errorf("%s: statusCode %d in a %d response", name, body.StatusCode, f.StatusCode)
		}
		if body.Code != code {
			t.Errorf("%s: code %q, want %q", name, body.Code, code)
		}
		if body.Error != http.StatusText(f.StatusCode) {
			t.Errorf("%s: error %q, want the reason phrase %q", name, body.Error, http.StatusText(f.StatusCode))
		}
		if body.Message == "" {
			t.Errorf("%s: no message", name)
		}
	}
}

func TestProjectNotFoundFixtureListsCandidates(t *testing.T) {
	var body errorBody
	if err := json.Unmarshal(MustLoad(t, ProjectNotFound).Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Candidates == nil || len(*body.Candidates) == 0 {
		t.Fatalf("candidates = %v, want close matches", body.Candidates)
	}
	for _, c := range *body.Candidates {
		if c.Slug == "" || c.Name == "" {
			t.Errorf("candidate %+v, want a slug and a name", c)
		}
	}
}

func TestRateLimitedFixtureCarriesRetryAfter(t *testing.T) {
	f := MustLoad(t, RateLimited)
	seconds, err := strconv.Atoi(f.Header.Get("Retry-After"))
	if err != nil || seconds < 0 {
		t.Errorf("Retry-After %q, want a number of seconds", f.Header.Get("Retry-After"))
	}
}

func TestUnauthorizedFixtureChallengesForABearer(t *testing.T) {
	if got := MustLoad(t, Unauthorized).Header.Get("WWW-Authenticate"); got != "Bearer" {
		t.Errorf("WWW-Authenticate %q, want Bearer, as the Worker sends", got)
	}
}

func TestProjectOKFixtureIsAProject(t *testing.T) {
	var body struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		Repositories []any  `json:"repositories"`
	}
	if err := json.Unmarshal(MustLoad(t, ProjectOK).Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Slug == "" || body.Name == "" || len(body.Repositories) == 0 {
		t.Errorf("project %+v, want a slug, a name and repositories", body)
	}
}

// secretPatterns are what a response recorded with a real token could leak.
// Recorded fixtures replace the hand-made ones, so this guards them too.
var secretPatterns = map[string]*regexp.Regexp{
	"personal access token": regexp.MustCompile(`lfi_[A-Za-z0-9]`),
	"JWT":                   regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.`),
	"bearer credential":     regexp.MustCompile(`(?i)bearer[ \t]+[A-Za-z0-9._~+/=-]{8,}`),
	"request header":        regexp.MustCompile(`(?im)^(authorization|cookie):`),
	"cookie":                regexp.MustCompile(`(?im)^set-cookie:`),
	"e-mail address":        regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z0-9.-]+`),
}

func TestFixturesHoldNoSecrets(t *testing.T) {
	for _, name := range Names() {
		raw, err := fixtureFS.ReadFile(fixturePath(name))
		if err != nil {
			t.Fatal(err)
		}
		for what, pattern := range secretPatterns {
			if loc := pattern.FindIndex(raw); loc != nil {
				t.Errorf("%s holds a %s at byte %d; scrub it before committing", name, what, loc[0])
			}
		}
	}
}

func TestSecretPatternsSpareABareBearerChallenge(t *testing.T) {
	bareChallenge := "HTTP/2 401 \r\n" +
		"www-authenticate: Bearer\r\n" +
		"content-type: application/json; charset=utf-8\r\n" +
		"\r\n" +
		`{"statusCode":401,"code":"unauthorized"}`
	if loc := secretPatterns["bearer credential"].FindStringIndex(bareChallenge); loc != nil {
		t.Errorf("bare challenge matched as a credential: %q", bareChallenge[loc[0]:loc[1]])
	}
	if !secretPatterns["bearer credential"].MatchString("authorization: Bearer abcdefgh12345") {
		t.Error("a bearer credential on one line is not caught")
	}
}

func TestParseFixtureReadsCurlOutput(t *testing.T) {
	recorded := "HTTP/2 429 \r\n" +
		"content-type: application/json; charset=utf-8\r\n" +
		"content-length: 999\r\n" +
		"content-encoding: gzip\r\n" +
		"retry-after: 1\r\n" +
		"x-ratelimit-remaining: 0\r\n" +
		"\r\n" +
		`{"statusCode":429,"code":"rate_limit_exceeded"}`

	f, err := parseFixture("recorded", []byte(recorded))
	if err != nil {
		t.Fatalf("parseFixture: %v", err)
	}
	if f.StatusCode != http.StatusTooManyRequests {
		t.Errorf("status %d, want 429", f.StatusCode)
	}
	if f.Header.Get("Retry-After") != "1" || f.Header.Get("X-Ratelimit-Remaining") != "0" {
		t.Errorf("headers %v, want Retry-After and X-RateLimit-Remaining kept", f.Header)
	}
	for _, framing := range []string{"Content-Length", "Content-Encoding"} {
		if f.Header.Get(framing) != "" {
			t.Errorf("%s kept; it no longer matches a scrubbed or decoded body", framing)
		}
	}
	if string(f.Body) != `{"statusCode":429,"code":"rate_limit_exceeded"}` {
		t.Errorf("body %q", f.Body)
	}
}

func TestParseFixtureSkipsLeadingComments(t *testing.T) {
	handMade := "# Source: somewhere\n#\n\nHTTP/1.1 200 OK\ncontent-type: application/json\n\n{\"slug\":\"kubernetes\"}\n"

	f, err := parseFixture("hand-made", []byte(handMade))
	if err != nil {
		t.Fatalf("parseFixture: %v", err)
	}
	if f.StatusCode != http.StatusOK || string(f.Body) != `{"slug":"kubernetes"}` {
		t.Errorf("got %d %q, want 200 and the body without its trailing newline", f.StatusCode, f.Body)
	}
}

func TestParseFixtureRejectsMalformedResponses(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":           "",
		"only comments":   "# nothing here\n",
		"no status code":  "HTTP/1.1 OK\n\n{}",
		"not HTTP":        "200 OK\n\n{}",
		"status too high": "HTTP/1.1 1200 Nope\n\n{}",
	} {
		if _, err := parseFixture(name, []byte(raw)); err == nil {
			t.Errorf("%s: parsed, want an error", name)
		}
	}
}

func TestLoadUnknownFixture(t *testing.T) {
	if _, err := Load("no_such_fixture"); err == nil {
		t.Error("Load of a missing fixture succeeded")
	}
}
