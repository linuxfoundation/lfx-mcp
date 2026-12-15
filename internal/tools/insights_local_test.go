// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package tools provides MCP tool implementations for the LFX MCP server.
package tools

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

func TestIsInsightsLocalCaller(t *testing.T) {
	cases := []struct {
		name   string
		config *InsightsConfig
		caller *auth.TokenInfo
		want   bool
	}{
		{name: "stdio with a local token", config: &InsightsConfig{LocalToken: true}, want: true},
		{name: "no Insights config", config: nil},
		{name: "Insights config without a local token", config: &InsightsConfig{}},
		{name: "signed-in caller", config: &InsightsConfig{LocalToken: true}, caller: &auth.TokenInfo{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			previous := insightsConfig
			t.Cleanup(func() { insightsConfig = previous })
			SetInsightsConfig(tc.config)

			if got := IsInsightsLocalCaller(tc.caller); got != tc.want {
				t.Errorf("IsInsightsLocalCaller = %v, want %v", got, tc.want)
			}
		})
	}
}
