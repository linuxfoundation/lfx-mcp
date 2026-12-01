// Copyright The Linux Foundation and contributors.
// SPDX-License-Identifier: MIT

package authsvc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// natsModulePrefix is the import path every package of the NATS client
// library starts with.
const natsModulePrefix = "github.com/nats-io/"

// natsClientImport is the one NATS package this package may import: the core
// client. Its JetStream and key-value packages are not among them.
const natsClientImport = "github.com/nats-io/nats.go"

// bannedBusCalls are the methods of the NATS client that receive from, or
// publish to, the bus, or open a stream or a key-value store. This package
// calls none of them: it only sends requests and waits for their replies.
var bannedBusCalls = map[string]bool{
	"Subscribe": true, "SubscribeSync": true, "QueueSubscribe": true, "QueueSubscribeSync": true,
	"ChanSubscribe": true, "ChanQueueSubscribe": true, "QueueSubscribeSyncWithChan": true,
	"Publish": true, "PublishMsg": true, "PublishRequest": true,
	"JetStream": true, "KeyValue": true, "CreateKeyValue": true,
	"ObjectStore": true, "CreateObjectStore": true,
	// The other request forms: every request goes through the one bus
	// method, which uses RequestMsgWithContext.
	"Request": true, "RequestMsg": true, "RequestWithContext": true,
}

// TestOnlyThisPackageImportsTheBusLibrary pins the containment of the bus:
// no other package of this server, test files included, imports the NATS
// client library, so none can open a connection or send on a subject.
func TestOnlyThisPackageImportsTheBusLibrary(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "bin") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || filepath.Dir(path) == here {
			return nil
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		checked++
		for _, imp := range file.Imports {
			if importPath, _ := strconv.Unquote(imp.Path.Value); strings.HasPrefix(importPath, natsModulePrefix) {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s imports %s: only internal/authsvc may use the message bus", rel, importPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the module: %v", err)
	}
	if checked < 50 {
		t.Fatalf("only %d Go files were checked outside this package; the walk did not cover the module", checked)
	}
}

// TestThisPackageOnlySendsRequests pins what this package does on the bus:
// it imports the core client only, and calls nothing that subscribes,
// publishes or opens a stream or a key-value store. The only request it
// makes is RequestMsgWithContext, in one place.
func TestThisPackageOnlySendsRequests(t *testing.T) {
	fset, files := packageSource(t)
	requests := 0
	for name, file := range files {
		for _, imp := range file.Imports {
			importPath, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(importPath, natsModulePrefix) && importPath != natsClientImport {
				t.Errorf("%s imports %s: only %s is allowed", name, importPath, natsClientImport)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			sel, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if bannedBusCalls[sel.Sel.Name] {
				t.Errorf("%s uses %s: this package only sends requests through its one bus method",
					fset.Position(sel.Pos()), sel.Sel.Name)
			}
			if sel.Sel.Name == "RequestMsgWithContext" {
				requests++
			}
			return true
		})
	}
	if requests != 1 {
		t.Errorf("RequestMsgWithContext is used in %d places, want exactly one (the bus method)", requests)
	}
}

// packageSource parses this package's source files, test files left out.
func packageSource(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		files[name] = file
	}
	if len(files) == 0 {
		t.Fatal("found no source file to check")
	}
	return fset, files
}
