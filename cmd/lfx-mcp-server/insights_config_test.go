// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package main provides the LFX MCP server binary with support for stdio and HTTP transports.
package main

import "testing"

func TestNewInsightsTokenSource(t *testing.T) {
	configured := Config{
		Mode:                "http",
		TokenEndpoint:       "https://auth.example/oauth/token",
		ClientID:            "mcp-client",
		ClientSecret:        "mcp-secret",
		InsightsAPIURL:      "https://insights.example/api",
		InsightsAPIAudience: "https://insights.example/api",
	}

	without := func(edit func(*Config)) Config {
		cfg := configured
		edit(&cfg)
		return cfg
	}

	cases := []struct {
		name       string
		cfg        Config
		wantSource bool
		wantErr    bool
	}{
		{name: "fully configured HTTP server", cfg: configured, wantSource: true},
		{name: "stdio never exchanges", cfg: without(func(c *Config) { c.Mode = "stdio" })},
		{name: "no Insights URL", cfg: without(func(c *Config) { c.InsightsAPIURL = "" })},
		{name: "no Insights audience", cfg: without(func(c *Config) { c.InsightsAPIAudience = "" })},
		{name: "no token endpoint", cfg: without(func(c *Config) { c.TokenEndpoint = "" }), wantErr: true},
		{name: "no client ID", cfg: without(func(c *Config) { c.ClientID = "" }), wantErr: true},
		{name: "no client credential", cfg: without(func(c *Config) { c.ClientSecret = "" }), wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, err := newInsightsTokenSource(tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if (src != nil) != tc.wantSource {
				t.Errorf("token source = %v, want one: %v", src, tc.wantSource)
			}
		})
	}
}
