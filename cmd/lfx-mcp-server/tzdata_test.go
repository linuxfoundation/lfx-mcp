// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package main

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestBinaryEmbedsTimeZoneDatabase pins that the server binary carries the
// IANA time zone database. The published image has no zone files, so without
// it time.LoadLocation fails for every zone but UTC in production while it
// still works on a machine that has them. A test of LoadLocation cannot catch
// that: LoadLocation falls back to the system's zone files whatever ZONEINFO
// says. So this test checks that the main package imports time/tzdata.
func TestBinaryEmbedsTimeZoneDatabase(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range file.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == "time/tzdata" {
				return
			}
		}
	}
	if checked == 0 {
		t.Fatal("no non-test Go files found in the main package")
	}
	t.Fatal("the main package must import time/tzdata: the published image has no zone files")
}
