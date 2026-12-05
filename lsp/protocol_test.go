// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Protocol tests: diagnostics, progress, watched files,
// workspace folders, cancellation, and the rebuild command.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.starlark.net/lsp/internal/jsonrpc2"
	"go.starlark.net/lsp/protocol"
)

func tempDir(t *testing.T) string {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func (c *client) waitDiagnostics(name string, n int) []protocol.Diagnostic {
	c.t.Helper()
	var diags []protocol.Diagnostic
	c.waitFor(fmt.Sprintf("%d diagnostics of %s", n, name), func() bool {
		d, ok := c.diags[name]
		diags = d
		return ok && len(d) == n
	})
	return diags
}

func TestPushDiagnostics(t *testing.T) {
	dir := tempDir(t)
	name := filepath.Join(dir, "a.star")
	writeFiles(t, dir, []archiveFile{{"a.star", "x = 1\n"}})
	c := newClient(t, dir, clientOptions{})
	c.open(name, "x = undefined\n")
	diags := c.waitDiagnostics(name, 1)
	if !strings.Contains(diags[0].Message, "undefined: undefined") {
		t.Errorf("got %q", diags[0].Message)
	}
	c.change(name, 2, "x = 1\n")
	c.waitDiagnostics(name, 0)
	// A file outside any project has the defaults: Mapping is known,
	// and annotated code is checked.
	c.change(name, 3, "x: Mapping[str, Any] = {}\ny: int = \"s\"\n")
	diags = c.waitDiagnostics(name, 1)
	if !strings.Contains(diags[0].Message, "cannot assign") {
		t.Errorf("got %q", diags[0].Message)
	}
}

func TestProgressAndWatchers(t *testing.T) {
	dir := tempDir(t)
	envDir := tempDir(t) // outside the workspace
	writeFiles(t, dir, []archiveFile{
		{"starlark-host.json", fmt.Sprintf(`{"version": 1, "packages": [{"root": ".", "predeclared": [{"files": "**/*.star", "interface": %q}]}],
			"watch": ["schema/**", "../shared/*.yaml"]}`, filepath.Join(envDir, "env.stari"))},
		{"a.star", "x = 1\n"},
		{"b.star", "y = 2\n"},
	})
	writeFiles(t, envDir, []archiveFile{{"env.stari", "def old() -> None: ...\n"}})
	c := newClient(t, dir, clientOptions{progress: true, watch: true, host: fileHost})
	// The host's answer, then the loading of its project.
	c.waitFor("progress of loading", func() bool {
		for i, p := range c.progress {
			if strings.HasPrefix(p, "begin:Loading") && slices.Contains(c.progress[i:], "end:") {
				return true
			}
		}
		return false
	})
	c.mu.Lock()
	if !strings.HasPrefix(c.progress[0], "begin:Updating project") {
		t.Errorf("progress = %v", c.progress)
	}
	c.mu.Unlock()
	// The watchers registered after the answer.
	var reg protocol.Registration
	c.waitFor("watcher registration", func() bool {
		if len(c.registered) == 0 {
			return false
		}
		reg = c.registered[len(c.registered)-1]
		data, _ := json.Marshal(reg.RegisterOptions)
		return strings.Contains(string(data), "schema")
	})
	if reg.Method != protocol.MethodWorkspaceDidChangeWatchedFiles {
		t.Fatalf("registered %s", reg.Method)
	}
	data, _ := json.Marshal(reg.RegisterOptions)
	for _, want := range []string{"**/starlark-host.json", "**/*.stari", "**/*.star",
		string(pathToURI(filepath.Join(dir, "schema"))) + `","pattern":"**"`,
		string(pathToURI(filepath.Join(filepath.Dir(dir), "shared"))) + `","pattern":"*.yaml"`,
		string(pathToURI(envDir))} {
		if !strings.Contains(string(data), want) {
			t.Errorf("watchers %s do not include %q", data, want)
		}
	}

	// A change on disk to the environment, reported by the client,
	// changes the diagnostics of an open file.
	a := filepath.Join(dir, "a.star")
	c.open(a, "old()\nnew()\n")
	c.waitDiagnostics(a, 1)
	writeFiles(t, envDir, []archiveFile{{"env.stari", "def old() -> None: ...\ndef new() -> None: ...\n"}})
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{map[string]any{"uri": pathToURI(filepath.Join(envDir, "env.stari")), "type": protocol.FileChangeTypeChanged}},
	})
	c.waitDiagnostics(a, 0)
}

// TestRefreshWithoutWatchers checks that, if the client does not
// watch files, the server notices changes on disk when a file is
// saved and before requests about the whole workspace.
func TestRefreshWithoutWatchers(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"a.star", ""},
		{"b.star", "def old() -> None: pass\n"},
	})
	c := newClient(t, dir, clientOptions{})
	a := filepath.Join(dir, "a.star")
	c.open(a, "load(\"b.star\", \"old\", \"new\")\n")
	c.waitDiagnostics(a, 1)

	writeFiles(t, dir, []archiveFile{{"b.star", "def old() -> None: pass\ndef new() -> None: pass\n"}})
	c.conn.Notify(protocol.MethodTextDocumentDidSave, map[string]any{"textDocument": map[string]any{"uri": pathToURI(a)}})
	c.waitDiagnostics(a, 0)

	writeFiles(t, dir, []archiveFile{{"b.star", "def new() -> None: pass\n"}})
	var syms []protocol.SymbolInformation
	c.call(protocol.MethodWorkspaceSymbol, map[string]any{"query": "new"}, &syms)
	c.waitDiagnostics(a, 1)
}

// TestDirectoryIndex checks that workspace requests reuse the listings
// of the directories that have not changed, and notice new files.
func TestDirectoryIndex(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"a.star", "def alpha() -> None: pass\n"},
		{"sub/b.star", "def beta() -> None: pass\n"},
		{"sub/deep/c.star", "def gamma() -> None: pass\n"},
	})
	// Make the directories look old, so that their listings are
	// trusted (see staleDirs).
	old := time.Now().Add(-time.Hour)
	for _, d := range []string{"sub/deep", "sub", "."} {
		if err := os.Chtimes(filepath.Join(dir, d), old, old); err != nil {
			t.Fatal(err)
		}
	}
	c := newClient(t, dir, clientOptions{})
	symbols := func(q string) []string {
		var syms []protocol.SymbolInformation
		c.call(protocol.MethodWorkspaceSymbol, map[string]any{"query": q}, &syms)
		var names []string
		for _, s := range syms {
			names = append(names, s.Name)
		}
		return names
	}
	if got := symbols("gamma"); !slices.Contains(got, "gamma") {
		t.Fatalf("symbols = %v, want gamma", got)
	}
	reads := c.server.session.dirReads.Load()
	symbols("gamma")
	if n := c.server.session.dirReads.Load(); n != reads {
		t.Errorf("a second request read %d directories, want 0", n-reads)
	}
	// A new file, not reported by the client, is found; only its
	// directory is read again.
	writeFiles(t, dir, []archiveFile{{"sub/deep/d.star", "def delta() -> None: pass\n"}})
	if got := symbols("delta"); !slices.Contains(got, "delta") {
		t.Errorf("symbols = %v, want delta", got)
	}
	if n := c.server.session.dirReads.Load(); n != reads+1 {
		t.Errorf("after a new file, read %d directories, want 1", n-reads)
	}
	// A file open in the editor but not saved is found too.
	c.open(filepath.Join(dir, "sub/e.star"), "def epsilon() -> None: pass\n")
	if got := symbols("epsilon"); !slices.Contains(got, "epsilon") {
		t.Errorf("symbols = %v, want epsilon", got)
	}
}

// TestForgetRemovedFiles checks that the session does not retain the
// modules of files that no longer exist.
func TestForgetRemovedFiles(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{{"a.star", "x = 1\n"}})
	c := newClient(t, dir, clientOptions{})
	a, b := filepath.Join(dir, "a.star"), filepath.Join(dir, "b.star")
	c.open(a, "x = undefined\n")
	c.open(b, "y = undefined\n") // never saved
	c.waitDiagnostics(a, 1)
	c.waitDiagnostics(b, 1)
	latest := func(name string) bool {
		s := c.server.session
		s.latestMu.Lock()
		defer s.latestMu.Unlock()
		return s.latest[name] != nil
	}
	if !latest(a) || !latest(b) {
		t.Fatalf("open files not loaded")
	}
	c.conn.Notify(protocol.MethodTextDocumentDidClose, map[string]any{"textDocument": map[string]any{"uri": pathToURI(b)}})
	c.conn.Notify(protocol.MethodTextDocumentDidClose, map[string]any{"textDocument": map[string]any{"uri": pathToURI(a)}})
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{map[string]any{"uri": pathToURI(a), "type": protocol.FileChangeTypeDeleted}},
	})
	c.waitFor("removed files forgotten", func() bool { return !latest(a) && !latest(b) })
}

func TestMultipleFolders(t *testing.T) {
	one, two, three := tempDir(t), tempDir(t), tempDir(t)
	writeFiles(t, one, []archiveFile{{"starlark-host.json", `{"version": 1, "packages": [{"root": "."}]}`}, {"one.star", "def alpha(): pass\n"}})
	writeFiles(t, two, []archiveFile{{"starlark-host.json", `{"version": 1, "packages": [{"root": "."}]}`}, {"two.star", "def alpine(): pass\n"}})
	writeFiles(t, three, []archiveFile{{"starlark-host.json", `{"version": 1, "packages": [{"root": "."}]}`}, {"three.star", "def alps(): pass\n"}})
	c := newClient(t, one, clientOptions{folders: []string{one, two}, host: fileHost})
	c.waitHosts()
	symbols := func() map[string]bool {
		var syms []protocol.SymbolInformation
		c.call(protocol.MethodWorkspaceSymbol, map[string]any{"query": "alp"}, &syms)
		got := make(map[string]bool)
		for _, s := range syms {
			got[s.Name] = true
		}
		return got
	}
	if got := symbols(); !got["alpha"] || !got["alpine"] || got["alps"] {
		t.Errorf("symbols = %v, want alpha and alpine", got)
	}
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWorkspaceFolders, map[string]any{"event": map[string]any{
		"added":   []any{map[string]any{"uri": pathToURI(three), "name": "three"}},
		"removed": []any{map[string]any{"uri": pathToURI(one), "name": "one"}},
	}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := symbols()
		if got["alps"] && got["alpine"] && !got["alpha"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after changing folders, symbols = %v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCancellation(t *testing.T) {
	// A request whose handler waits for cancellation is answered
	// with RequestCancelled after $/cancelRequest.
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	server := jsonrpc2.NewConn(c2sR, s2cW)
	go server.Run(context.Background(), func(ctx context.Context, req *jsonrpc2.Request, reply jsonrpc2.Replier) {
		go func() {
			<-ctx.Done()
			reply(nil, ctx.Err())
		}()
	})
	cl := jsonrpc2.NewConn(s2cR, c2sW)
	go cl.Run(context.Background(), func(ctx context.Context, req *jsonrpc2.Request, reply jsonrpc2.Replier) {})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- cl.Call(ctx, "slow", nil, nil) }()
	time.Sleep(20 * time.Millisecond)
	cancel() // sends $/cancelRequest
	if err := <-errc; err != context.Canceled {
		t.Fatalf("Call returned %v", err)
	}

	// The same, observed as the raw response.
	errc2 := make(chan error, 1)
	go func() {
		errc2 <- cl.Call(context.Background(), "slow2", nil, nil)
	}()
	time.Sleep(20 * time.Millisecond)
	cl.Notify("$/cancelRequest", map[string]any{"id": 2})
	err := <-errc2
	rpcErr, ok := err.(*jsonrpc2.Error)
	if !ok || rpcErr.Code != jsonrpc2.RequestCancelled {
		t.Fatalf("got %v, want RequestCancelled", err)
	}

	// The server honours cancellation: a request cancelled before it
	// runs fails with RequestCancelled, and the server keeps working.
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{{"a.star", "x = 1\n"}})
	c := newClient(t, dir, clientOptions{})
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if err := c.conn.Call(ctx, protocol.MethodWorkspaceSymbol, map[string]any{"query": "x"}, nil); err != context.Canceled {
		t.Errorf("cancelled call returned %v", err)
	}
	var syms []protocol.SymbolInformation
	c.call(protocol.MethodWorkspaceSymbol, map[string]any{"query": "x"}, &syms)
	if len(syms) != 1 {
		t.Errorf("symbols = %v", syms)
	}
}

func TestCheck(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"ok.star", "x: int = 1\n"},
		{"bad.star", "load(\"//ok.star\", \"x\", \"nope\")\ny: str = x\n"},
		{"vendor/v.star", "z = undefined\n"},
	})
	errs, err := Check([]string{dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range errs {
		got = append(got, fmt.Sprintf("%s:%d: %s", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg))
	}
	want := []string{
		`bad.star:1: module '//ok.star' does not contain symbol 'nope'`,
		`bad.star:2: cannot assign type 'int' to 'y' of type 'str'`,
		`v.star:1: undefined: undefined`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A single file.
	errs, err = Check([]string{filepath.Join(dir, "vendor", "v.star")}, nil)
	if err != nil || len(errs) != 1 {
		t.Errorf("checking a file: %v, %v", errs, err)
	}
}

// TestCompletionEverywhere requests completion at every position of a
// few files, including the end of files without a final newline, and
// checks that none fails.
func TestCompletionEverywhere(t *testing.T) {
	dir := tempDir(t)
	c := newClient(t, dir, clientOptions{})
	contents := []string{
		"",
		"x",
		"x = ",
		"x = 1\ny = x.",
		"x = 1\ny = 1.",
		"def f(a, *, b = 2):\n    return a\n\nf(1, ",
		"load(\"",
		"s = \"abc",
		"d = {\"a\": 1}\nd[\"",
		"z: list[",
		"# comment",
		"x = (\n",
	}
	for i, content := range contents {
		name := filepath.Join(dir, fmt.Sprintf("f%d.star", i))
		c.open(name, content)
		line, char := 0, 0
		for off := 0; off <= len(content); off++ {
			var items any
			err := c.tryCall(protocol.MethodTextDocumentCompletion, map[string]any{
				"textDocument": map[string]any{"uri": pathToURI(name)},
				"position":     map[string]any{"line": line, "character": char},
			}, &items)
			if err != nil {
				t.Errorf("%q at %d:%d: %v", content, line, char, err)
			}
			if off < len(content) && content[off] == '\n' {
				line, char = line+1, 0
			} else {
				char++
			}
		}
	}
}

// TestFilesOutsideRoots checks that interface and source files in a
// directory outside the workspace, with no marker above them, belong
// to the package that loads them, among the hosts' answers (D0b):
// their "//" labels resolve against their directory, and a package
// rooted there gives them its predeclared environment.
func TestFilesOutsideRoots(t *testing.T) {
	dir := tempDir(t)
	cache := tempDir(t) // outside the workspace; no marker above it
	writeFiles(t, cache, []archiveFile{
		{"std/env.stari", "class Ctx:\n    name: str\n"},
		{"std/types.stari", "type Kind = Literal[\"a\", \"b\"]\n"},
		{"std/names.star", "load(\"//types.stari\", \"Kind\")\n\ndef name(c: Ctx, k: Kind) -> str:\n    return c.name + k\n"},
		{"lib/helper.stari", "load(\"//other.stari\", \"Other\")\n\ndef helper() -> Other: ...\n"},
		{"lib/other.stari", "class Other:\n    x: int\n"},
	})
	writeFiles(t, dir, []archiveFile{
		{"starlark-host.json", fmt.Sprintf(`{"version": 1, "packages": [
			{"root": ".", "labels": {"@std": %q, "@lib": %q}},
			{"name": "@std", "root": %q, "predeclared": [{"files": "**/*.star", "interface": %q}]}
		]}`, filepath.Join(cache, "std"), filepath.Join(cache, "lib"), filepath.Join(cache, "std"), filepath.Join(cache, "std", "env.stari"))},
		{"main.star", "load(\"@std//names\", \"name\")\nload(\"@lib//helper\", \"helper\")\n\nx: str = name\ny: int = helper().x\n"},
	})

	// In the server, opening the file in the cache directory gives
	// no diagnostics, once the workspace's host has answered.
	c := newClient(t, dir, clientOptions{host: fileHost})
	main := filepath.Join(dir, "main.star")
	c.open(main, "load(\"@std//names\", \"name\")\nload(\"@lib//helper\", \"helper\")\n\nx: str = name(None, \"a\")\n")
	if diags := c.waitDiagnostics(main, 1); !strings.Contains(diags[0].Message, "want 'Ctx'") {
		t.Errorf("main.star: got %q", diags[0].Message)
	}
	names := filepath.Join(cache, "std", "names.star")
	if p := c.server.session.snapshot().Project(names); !p.Host || p.Dir != dir {
		t.Errorf("project of %s = %+v", names, p)
	}
	data, _ := os.ReadFile(names)
	c.open(names, string(data)+"z: int = undefined_name\n")
	if diags := c.waitDiagnostics(names, 1); !strings.Contains(diags[0].Message, "undefined: undefined_name") {
		t.Errorf("names.star: got %q", diags[0].Message)
	}
	helper := filepath.Join(cache, "lib", "helper.stari")
	data, _ = os.ReadFile(helper)
	c.open(helper, string(data))
	c.waitDiagnostics(helper, 0)
}
