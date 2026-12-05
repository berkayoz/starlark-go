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

// TestMain lets the test binary act as the rebuild command of
// TestRebuild: with STARLARK_LSP_REBUILD set, it rewrites an interface
// file instead of running the tests.
func TestMain(m *testing.M) {
	if out := os.Getenv("STARLARK_LSP_REBUILD"); out != "" {
		rebuildHelper(out)
		return
	}
	os.Exit(m.Run())
}

// rebuildHelper is the rebuild command: it reads the watched file
// schema.star, and declares each name it lists (one per line) as a
// function in the interface file out. A line "fail" makes it fail.
func rebuildHelper(out string) {
	data, err := os.ReadFile("schema.star")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var b strings.Builder
	b.WriteString("\"\"\"Generated.\"\"\"\n")
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if line == "fail" {
			fmt.Fprintln(os.Stderr, "schema.star: the schema is invalid")
			os.Exit(1)
		}
		if line != "" {
			fmt.Fprintf(&b, "def %s() -> None: ...\n", line)
		}
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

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
		{"starlark-project.json", fmt.Sprintf(`{"version": 1, "packages": [{"root": ".", "predeclared": [{"files": "**/*.star", "interface": %q}]}],
			"rebuild": {"command": ["true"], "watch": ["schema/**", "../shared/*.yaml"]}}`, filepath.Join(envDir, "env.stari"))},
		{"a.star", "x = 1\n"},
		{"b.star", "y = 2\n"},
	})
	writeFiles(t, envDir, []archiveFile{{"env.stari", "def old() -> None: ...\n"}})
	c := newClient(t, dir, clientOptions{progress: true, watch: true})
	c.waitFor("progress end", func() bool {
		for _, p := range c.progress {
			if strings.HasPrefix(p, "end:") {
				return true
			}
		}
		return false
	})
	c.mu.Lock()
	if len(c.progress) < 2 || !strings.HasPrefix(c.progress[0], "begin:Loading") {
		t.Errorf("progress = %v", c.progress)
	}
	c.mu.Unlock()
	c.waitFor("watcher registration", func() bool { return len(c.registered) > 0 })
	c.mu.Lock()
	reg := c.registered[0]
	c.mu.Unlock()
	if reg.Method != protocol.MethodWorkspaceDidChangeWatchedFiles {
		t.Fatalf("registered %s", reg.Method)
	}
	data, _ := json.Marshal(reg.RegisterOptions)
	for _, want := range []string{"starlark-project.json", "**/*.stari", "**/*.star",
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
	writeFiles(t, one, []archiveFile{{"starlark-project.json", `{"version": 1, "packages": [{"root": "."}]}`}, {"one.star", "def alpha(): pass\n"}})
	writeFiles(t, two, []archiveFile{{"starlark-project.json", `{"version": 1, "packages": [{"root": "."}]}`}, {"two.star", "def alpine(): pass\n"}})
	writeFiles(t, three, []archiveFile{{"starlark-project.json", `{"version": 1, "packages": [{"root": "."}]}`}, {"three.star", "def alps(): pass\n"}})
	c := newClient(t, one, clientOptions{folders: []string{one, two}})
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

func TestRebuild(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	dir := tempDir(t)
	env := filepath.Join(dir, "gen", "env.stari")
	writeFiles(t, dir, []archiveFile{
		{"starlark-project.json", fmt.Sprintf(`{
			"version": 1,
			"packages": [{"root": "app", "predeclared": [{"files": "**/*.star", "interface": "gen/env.stari"}]}],
			"rebuild": {"command": [%q, "-test.run=^$"], "watch": ["schema.star"]}
		}`, exe)},
		{"schema.star", "# old_fn\n"},
		{"gen/env.stari", "def old_fn() -> None: ...\n"},
		{"app/main.star", "x = 1\n"},
	})
	t.Setenv("STARLARK_LSP_REBUILD", env)
	c := newClient(t, dir, clientOptions{progress: true})
	main := filepath.Join(dir, "app", "main.star")
	c.open(main, "_fn\n")
	labels := func() map[string]bool {
		var list protocol.CompletionList
		c.call(protocol.MethodTextDocumentCompletion, map[string]any{
			"textDocument": map[string]any{"uri": pathToURI(main)},
			"position":     protocol.Position{Line: 0, Character: 0},
		}, &list)
		got := make(map[string]bool)
		for _, it := range list.Items {
			got[it.Label] = true
		}
		return got
	}
	if got := labels(); !got["old_fn"] || got["new_fn"] {
		t.Fatalf("before the rebuild: old_fn=%v new_fn=%v", got["old_fn"], got["new_fn"])
	}
	touch := func(content string) {
		writeFiles(t, dir, []archiveFile{{"schema.star", content}})
		c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
			"changes": []any{map[string]any{"uri": pathToURI(filepath.Join(dir, "schema.star")), "type": protocol.FileChangeTypeChanged}},
		})
	}
	waitRuns := func(n int) {
		t.Helper()
		r := c.server.rebuild
		deadline := time.Now().Add(20 * time.Second)
		timer := time.AfterFunc(20*time.Second, func() {
			r.mu.Lock()
			r.runsCond.Broadcast()
			r.mu.Unlock()
		})
		defer timer.Stop()
		r.mu.Lock()
		defer r.mu.Unlock()
		for r.runs < n {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %d rebuild runs (got %d)", n, r.runs)
			}
			r.runsCond.Wait()
		}
	}
	// The watched file changes: the command runs, rewrites the
	// interface file, and the completions change.
	touch("# old_fn\n# new_fn\n")
	waitRuns(1)
	deadline := time.Now().Add(5 * time.Second)
	for got := labels(); !got["new_fn"]; got = labels() {
		if time.Now().After(deadline) {
			t.Fatalf("after the rebuild, no completion new_fn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A failing command keeps the last good state and reports its
	// output, as a message and as a diagnostic of the triggering file.
	touch("# old_fn\n# new_fn\n# fail\n")
	waitRuns(2)
	c.waitFor("an error message", func() bool {
		for _, m := range c.messages {
			if strings.Contains(m, "the schema is invalid") {
				return true
			}
		}
		return false
	})
	if got := labels(); !got["new_fn"] {
		t.Errorf("after a failed rebuild, the last good state was lost")
	}
	schema := filepath.Join(dir, "schema.star")
	diags := c.waitDiagnostics(schema, 1)
	if !strings.Contains(diags[0].Message, "the schema is invalid") {
		t.Errorf("diagnostic of schema.star: %q", diags[0].Message)
	}
	c.mu.Lock()
	progress := strings.Join(c.progress, ",")
	c.mu.Unlock()
	if !strings.Contains(progress, "begin:Rebuilding") {
		t.Errorf("no rebuild progress: %s", progress)
	}
	// A successful run clears the error.
	touch("# old_fn\n# new_fn\n")
	waitRuns(3)
	c.waitDiagnostics(schema, 0)
}

func TestCheck(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"starlark-project.json", `{"version": 1, "packages": [{"root": ".", "exclude": ["vendor/**"]}]}`},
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
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A single file, and one outside any project.
	errs, err = Check([]string{filepath.Join(dir, "vendor", "v.star")}, nil)
	if err != nil || len(errs) != 1 {
		t.Errorf("checking an excluded file: %v, %v", errs, err)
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

// TestLabelDirOutsideProject checks that interface and source files
// in a directory outside the workspace, with no project file above
// them, belong to the project that maps a label (or a package root)
// to their directory: their "//" labels resolve against that
// directory, and a package rooted there gives them its predeclared
// environment. This holds both in the server and in the check command
// without -project.
func TestLabelDirOutsideProject(t *testing.T) {
	dir := tempDir(t)
	cache := tempDir(t) // outside the workspace; no project file above it
	writeFiles(t, cache, []archiveFile{
		{"std/env.stari", "class Ctx:\n    name: str\n"},
		{"std/types.stari", "type Kind = Literal[\"a\", \"b\"]\n"},
		{"std/names.star", "load(\"//types.stari\", \"Kind\")\n\ndef name(c: Ctx, k: Kind) -> str:\n    return c.name + k\n"},
		{"lib/helper.stari", "load(\"//other.stari\", \"Other\")\n\ndef helper() -> Other: ...\n"},
		{"lib/other.stari", "class Other:\n    x: int\n"},
	})
	writeFiles(t, dir, []archiveFile{
		{"starlark-project.json", fmt.Sprintf(`{"version": 1, "packages": [
			{"root": ".", "labels": {"@std": %q, "@lib": %q}},
			{"name": "@std", "root": %q, "predeclared": [{"files": "**/*.star", "interface": %q}]}
		]}`, filepath.Join(cache, "std"), filepath.Join(cache, "lib"), filepath.Join(cache, "std"), filepath.Join(cache, "std", "env.stari"))},
		{"main.star", "load(\"@std//names\", \"name\")\nload(\"@lib//helper\", \"helper\")\n\nx: str = name\ny: int = helper().x\n"},
	})

	errs, err := Check([]string{dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range errs {
		got = append(got, fmt.Sprintf("%s:%d: %s", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg))
	}
	// Only the deliberate error: no "undefined: Ctx", and //types.stari
	// and //other.stari resolve in the cache directories.
	want := []string{`main.star:4: cannot assign type '<def (c: Ctx, k: Literal["a", "b"]) -> str>' to 'x' of type 'str'`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("check: got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Checking the loaded file directly needs the project that maps
	// it, which the check of main.star made known.
	names := filepath.Join(cache, "std", "names.star")
	sess := newSession()
	snap := sess.snapshot()
	if _, err := snap.Load(filepath.Join(dir, "main.star")); err != nil {
		t.Fatal(err)
	}
	if p, _ := snap.Project(names); p.Path != filepath.Join(dir, "starlark-project.json") {
		t.Errorf("project of %s = %q", names, p.Path)
	}

	// In the server, opening the file in the cache directory gives
	// no diagnostics, once the workspace's project is known.
	c := newClient(t, dir, clientOptions{})
	main := filepath.Join(dir, "main.star")
	c.open(main, "load(\"@std//names\", \"name\")\nload(\"@lib//helper\", \"helper\")\n\nx: str = name(None, \"a\")\n")
	if diags := c.waitDiagnostics(main, 1); !strings.Contains(diags[0].Message, "want 'Ctx'") {
		t.Errorf("main.star: got %q", diags[0].Message)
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
