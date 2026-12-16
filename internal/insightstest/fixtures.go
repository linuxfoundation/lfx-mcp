// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package insightstest provides response fixtures and stub servers for
// testing the LFX Insights tools without the Insights API or Auth0.
//
// There is no Insights API outside prod, so the stubs answer with fixtures
// that follow the prod response shapes. Each fixture is a raw HTTP response
// in testdata/<name>.http, so a response recorded with `curl -si` replaces a
// hand-made one as is (see testdata/README.md).
package insightstest

import (
	"bufio"
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/textproto"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Fixture names, one per response shape the Insights tools must handle.
const (
	ProjectOK           = "project_200"
	Unauthorized        = "unauthorized_401"
	TierForbidden       = "tier_forbidden_403"
	ProjectNotFound     = "project_not_found_404"
	RateLimited         = "rate_limited_429"
	UpstreamUnavailable = "upstream_unavailable_503"
)

const fixtureExt = ".http"

//go:embed testdata/*.http
var fixtureFS embed.FS

// framingHeaders describe the recorded bytes on the wire, not the body kept
// in the fixture: curl decodes a compressed body, and scrubbing changes its
// length. Serving them with the kept body would break the client.
var framingHeaders = []string{"Content-Length", "Content-Encoding", "Transfer-Encoding", "Connection"}

// Fixture is a recorded or hand-made Insights response.
type Fixture struct {
	Name       string
	StatusCode int
	Header     http.Header
	Body       []byte
}

// Names returns the name of every fixture, sorted.
func Names() []string {
	entries, err := fs.ReadDir(fixtureFS, "testdata")
	if err != nil {
		panic(err)
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), fixtureExt); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func fixturePath(name string) string {
	return path.Join("testdata", name+fixtureExt)
}

// Load returns the fixture called name.
func Load(name string) (Fixture, error) {
	raw, err := fixtureFS.ReadFile(fixturePath(name))
	if err != nil {
		return Fixture{}, fmt.Errorf("fixture %s: %w", name, err)
	}
	return parseFixture(name, raw)
}

// MustLoad returns the fixture called name, failing t if it can't.
func MustLoad(t testing.TB, name string) Fixture {
	t.Helper()
	f, err := Load(name)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// WriteTo sends the fixture as the response to an HTTP request.
func (f Fixture) WriteTo(w http.ResponseWriter) {
	for key, values := range f.Header {
		w.Header()[key] = slices.Clone(values)
	}
	w.WriteHeader(f.StatusCode)
	_, _ = w.Write(f.Body)
}

// parseFixture reads a raw HTTP response, as `curl -si` prints it, after
// any leading comment lines starting with #. http.ReadResponse is not used
// because it rejects curl's "HTTP/2" status line and trusts a
// Content-Length that a scrubbed body no longer matches.
func parseFixture(name string, raw []byte) (Fixture, error) {
	r := bufio.NewReader(bytes.NewReader(raw))

	var statusLine string
	for {
		line, err := r.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			statusLine = trimmed
			break
		}
		if err != nil {
			return Fixture{}, fmt.Errorf("fixture %s: no status line", name)
		}
	}

	status, err := parseStatusLine(statusLine)
	if err != nil {
		return Fixture{}, fmt.Errorf("fixture %s: %w", name, err)
	}

	header, err := textproto.NewReader(r).ReadMIMEHeader()
	if err != nil && !errors.Is(err, io.EOF) {
		return Fixture{}, fmt.Errorf("fixture %s: headers: %w", name, err)
	}
	h := http.Header(header)
	for _, key := range framingHeaders {
		h.Del(key)
	}

	body, err := io.ReadAll(r)
	if err != nil {
		return Fixture{}, fmt.Errorf("fixture %s: body: %w", name, err)
	}

	return Fixture{
		Name:       name,
		StatusCode: status,
		Header:     h,
		Body:       bytes.TrimRight(body, "\r\n"),
	}, nil
}

func parseStatusLine(line string) (int, error) {
	proto, rest, _ := strings.Cut(line, " ")
	if !strings.HasPrefix(proto, "HTTP/") {
		return 0, fmt.Errorf("status line %q is not HTTP", line)
	}
	code, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	status, err := strconv.Atoi(code)
	if err != nil || status < 100 || status > 599 {
		return 0, fmt.Errorf("status line %q has no status code", line)
	}
	return status, nil
}
