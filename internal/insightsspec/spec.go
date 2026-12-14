// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

// Package insightsspec holds an embedded snapshot of the LFX Insights API's
// /v1-alpha OpenAPI document and the parts of it the MCP tools read.
//
// The served /v1-alpha/openapi.json needs a bearer token, so the document is
// generated from the Insights source instead (make insights-openapi) and
// committed with the commit it came from in v1-alpha.source.
package insightsspec

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

//go:embed v1-alpha.json
var v1AlphaDocument []byte

// Spec is the subset of an OpenAPI document the tools need.
type Spec struct {
	Title      string
	Version    string
	Operations []*Operation
}

// Operation is one method on one path template.
type Operation struct {
	Method      string
	Path        string
	Tag         string
	Summary     string
	Description string
	Parameters  []Parameter
	// Response is the application/json schema of the 200 response.
	Response *Schema
}

// Parameter is one path or query parameter of an operation.
type Parameter struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Description string  `json:"description"`
	Required    bool    `json:"required"`
	Schema      *Schema `json:"schema"`
}

// Schema is the subset of an OpenAPI 3.0 schema object the snapshot uses.
type Schema struct {
	Type        string             `json:"type"`
	Format      string             `json:"format"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Pattern     string             `json:"pattern"`
	Enum        []any              `json:"enum"`
	Default     any                `json:"default"`
	Minimum     *float64           `json:"minimum"`
	Maximum     *float64           `json:"maximum"`
	MinLength   *int               `json:"minLength"`
	MaxLength   *int               `json:"maxLength"`
	MaxItems    *int               `json:"maxItems"`
	Nullable    bool               `json:"nullable"`
	Items       *Schema            `json:"items"`
	Properties  map[string]*Schema `json:"properties"`
	Required    []string           `json:"required"`
}

type document struct {
	Info struct {
		Title   string `json:"title"`
		Version string `json:"version"`
	} `json:"info"`
	Paths map[string]map[string]struct {
		Tags        []string    `json:"tags"`
		Summary     string      `json:"summary"`
		Description string      `json:"description"`
		Parameters  []Parameter `json:"parameters"`
		Responses   map[string]struct {
			Content map[string]struct {
				Schema *Schema `json:"schema"`
			} `json:"content"`
		} `json:"responses"`
	} `json:"paths"`
}

var (
	v1AlphaOnce sync.Once
	v1AlphaSpec *Spec
	v1AlphaErr  error
)

// V1Alpha returns the parsed snapshot. It is parsed once per process and
// shared, so callers must not modify it.
func V1Alpha() (*Spec, error) {
	v1AlphaOnce.Do(func() {
		v1AlphaSpec, v1AlphaErr = parse(v1AlphaDocument)
	})
	return v1AlphaSpec, v1AlphaErr
}

func parse(raw []byte) (*Spec, error) {
	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse insights openapi snapshot: %w", err)
	}
	spec := &Spec{Title: doc.Info.Title, Version: doc.Info.Version}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			operation := &Operation{
				Method:      strings.ToUpper(method),
				Path:        path,
				Summary:     op.Summary,
				Description: op.Description,
				Parameters:  op.Parameters,
			}
			if len(op.Tags) > 0 {
				operation.Tag = op.Tags[0]
			}
			if ok, found := op.Responses["200"]; found {
				if content, found := ok.Content["application/json"]; found {
					operation.Response = content.Schema
				}
			}
			spec.Operations = append(spec.Operations, operation)
		}
	}
	sort.Slice(spec.Operations, func(i, j int) bool {
		a, b := spec.Operations[i], spec.Operations[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Method < b.Method
	})
	return spec, nil
}

// Match finds the operation whose path template matches a concrete request
// path, and returns the values of its path parameters. The path must not
// carry a query string. When several templates match, the one with more
// literal segments wins, so /v1-alpha/leaderboards/{type} never shadows a
// literal sibling route.
func (s *Spec) Match(method, path string) (*Operation, map[string]string, bool) {
	method = strings.ToUpper(method)
	segments := strings.Split(path, "/")
	var best *Operation
	var bestParams map[string]string
	bestLiterals := -1
	for _, op := range s.Operations {
		if op.Method != method {
			continue
		}
		params, literals, ok := matchTemplate(strings.Split(op.Path, "/"), segments)
		if ok && literals > bestLiterals {
			best, bestParams, bestLiterals = op, params, literals
		}
	}
	return best, bestParams, best != nil
}

func matchTemplate(template, segments []string) (map[string]string, int, bool) {
	if len(template) != len(segments) {
		return nil, 0, false
	}
	params := map[string]string{}
	literals := 0
	for i, part := range template {
		if name, isParam := strings.CutPrefix(part, "{"); isParam {
			value := segments[i]
			// A path parameter is one opaque segment; "." and ".." would let
			// a caller walk the URL out of the route it was validated against.
			if value == "" || value == "." || value == ".." || strings.ContainsAny(value, "?#") {
				return nil, 0, false
			}
			params[strings.TrimSuffix(name, "}")] = value
			continue
		}
		if part != segments[i] {
			return nil, 0, false
		}
		literals++
	}
	return params, literals, true
}
