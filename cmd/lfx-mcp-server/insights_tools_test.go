// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import (
	"slices"
	"testing"
)

// The Insights tools reach only signed-in users behind the test-group gate,
// and prod enables them by name, so none may ride in on the default list.
func TestInsightsToolsAreNotDefault(t *testing.T) {
	for _, name := range []string{
		"explore_lfx_insights",
	} {
		t.Run(name, func(t *testing.T) {
			if slices.Contains(defaultTools, name) {
				t.Errorf("%s is in defaultTools", name)
			}
		})
	}
}
