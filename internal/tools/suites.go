// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"net/http"
	"net/url"
	"strings"
)

// A tool suite is a named set of tools that a caller sees only when its
// request selects the suite, with the `suites` query parameter on the MCP
// endpoint URL (`/mcp?suites=insights-tools`) or the X-LFX-MCP-Suites header.
// Suites let tools be tried by the people who install them before every
// caller sees them.
//
// A suite only hides tools. Selecting one never lets a caller past any other
// check: the deployment's tools setting, the scope, staff and staff-claim
// gates and the people-data rule all still apply, on every request.
// Tools in no suite are listed exactly as they would be without suites.

// SuiteInsightsTools is the suite of the LFX Insights tools while they are
// tried before general release.
const SuiteInsightsTools = "insights-tools"

// ToolSuites maps a tool's name (committee-mode, the canonical form) to the
// suite it belongs to. A tool in no suite is not in the map. This map is the
// only place suite membership lives:
//   - to put a tool in a suite, add its line;
//   - to move it into the normal tool list, delete its line;
//   - to retire a suite, delete all its lines: a URL that still names it
//     behaves as if it named no suite.
var ToolSuites = map[string]string{
	"explore_lfx_insights": SuiteInsightsTools,
	"query_lfx_insights":   SuiteInsightsTools,
}

const (
	// SuitesQueryParam is the MCP endpoint's query parameter that selects
	// suites, as a comma-separated list.
	SuitesQueryParam = "suites"
	// SuitesHeader selects suites for clients that cannot change the URL,
	// with the same syntax as the query parameter.
	SuitesHeader = "X-LFX-MCP-Suites"

	maxSelectedSuites = 16
	maxSuiteNameLen   = 64
)

// ParseSuites returns the suite names a request selects: the union of every
// `suites` query parameter and every X-LFX-MCP-Suites header, each a
// comma-separated list. Whitespace around a name is trimmed and empty
// entries are skipped. A name that is not lower-case letters, digits and
// hyphens, or is longer than 64 bytes, is ignored, and at most 16 names are
// read. Names that are no suite are returned too; they select nothing.
// It returns nil when the request selects no suite.
func ParseSuites(query url.Values, header http.Header) map[string]bool {
	var selected map[string]bool
	lists := append(append([]string{}, query[SuitesQueryParam]...), header.Values(SuitesHeader)...)
	read := 0
	for _, list := range lists {
		for _, name := range strings.Split(list, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if read == maxSelectedSuites {
				return selected
			}
			read++
			if !isSuiteName(name) {
				continue
			}
			if selected == nil {
				selected = map[string]bool{}
			}
			selected[name] = true
		}
	}
	return selected
}

// IsKnownSuite reports whether any tool belongs to the suite name.
func IsKnownSuite(name string) bool {
	for _, suite := range ToolSuites {
		if suite == name {
			return true
		}
	}
	return false
}

func isSuiteName(name string) bool {
	if name == "" || len(name) > maxSuiteNameLen {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}
