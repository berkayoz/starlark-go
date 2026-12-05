// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Tests of the host query through the server.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/protocol"
)

// TestMain lets the test binary act as a host command: with
// STARLARK_LSP_TEST_HOST set, it prints the file starlark-host.json
// of the directory named by its last argument, or fails if that file
// says "fail".
func TestMain(m *testing.M) {
	if os.Getenv("STARLARK_LSP_TEST_HOST") != "" {
		data, err := os.ReadFile(filepath.Join(os.Args[len(os.Args)-1], "starlark-host.json"))
		if err != nil || strings.TrimSpace(string(data)) == "fail" {
			fmt.Fprintln(os.Stderr, "starlark-host.json: cannot answer", err)
			os.Exit(1)
		}
		os.Stdout.Write(data)
		return
	}
	os.Exit(m.Run())
}

// commandHost returns a host whose command is the test binary acting
// as a host (see TestMain).
func commandHost(t *testing.T) *host.Config {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("STARLARK_LSP_TEST_HOST", "1")
	return &host.Config{Command: []string{exe, "-test.run=^$", "{dir}"}, Markers: []string{"starlark-host.json"}}
}

// A fakeHost answers queries in process with an answer that a test
// changes.
type fakeHost struct {
	mu     sync.Mutex
	answer string // JSON; "" means failure
	err    string
	calls  []string // the directories asked about
}

func (h *fakeHost) set(answer, err string) {
	h.mu.Lock()
	h.answer, h.err = answer, err
	h.mu.Unlock()
}

func (h *fakeHost) config(markers ...string) *host.Config {
	return &host.Config{Markers: markers, Func: func(ctx context.Context, dir string) (*host.Answer, error) {
		h.mu.Lock()
		h.calls = append(h.calls, dir)
		answer, err := h.answer, h.err
		h.mu.Unlock()
		if err != "" {
			return nil, errors.New(err)
		}
		return host.Parse([]byte(answer), dir)
	}}
}

func TestHostQuery(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"tool.yaml", "name: app\n"},
		{"schema/fns.txt", "old_fn\n"},
		{"env/old.stari", "def old_fn() -> None: ...\n"},
		{"env/new.stari", "def new_fn() -> None: ...\n"},
		{"app/main.star", "old_fn()\n"},
	})
	answer := func(env string) string {
		return `{"version": 1, "watch": ["schema/**"], "packages": [{"root": "app", "predeclared": [{"files": "**/*.star", "interface": "env/` + env + `.stari"}]}]}`
	}
	fh := new(fakeHost)
	fh.set(answer("old"), "")
	c := newClient(t, dir, clientOptions{progress: true, host: fh.config("tool.yaml")})
	main := filepath.Join(dir, "app", "main.star")

	// An answer on open: old_fn is predeclared.
	c.open(main, "old_fn()\n")
	c.waitDiagnostics(main, 0)
	fh.mu.Lock()
	if len(fh.calls) != 1 || fh.calls[0] != dir {
		t.Errorf("host asked about %q, want [%s]", fh.calls, dir)
	}
	fh.mu.Unlock()

	// A watched change: a new answer, and new diagnostics.
	touch := func(file string) {
		c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
			"changes": []any{map[string]any{"uri": pathToURI(filepath.Join(dir, file)), "type": protocol.FileChangeTypeChanged}},
		})
	}
	fh.set(answer("new"), "")
	touch("schema/fns.txt")
	diags := c.waitDiagnostics(main, 1)
	if !strings.Contains(diags[0].Message, "undefined: old_fn") {
		t.Errorf("after the new answer: %q", diags[0].Message)
	}
	c.mu.Lock()
	progress := strings.Join(c.progress, ",")
	c.mu.Unlock()
	if !strings.Contains(progress, "begin:Updating project") {
		t.Errorf("no progress: %s", progress)
	}

	// A file that is not watched changes nothing.
	n := c.server.hosts.runCount()
	touch("other.txt")
	time.Sleep(100 * time.Millisecond)
	if got := c.server.hosts.runCount(); got != n {
		t.Errorf("an unwatched file triggered a query")
	}

	// A failure is reported, and the last good answer is kept.
	fh.set("", "tool.yaml: invalid configuration")
	touch("schema/fns.txt")
	c.waitFor("an error message", func() bool {
		for _, m := range c.messages {
			if strings.Contains(m, "invalid configuration") {
				return true
			}
		}
		return false
	})
	fns := filepath.Join(dir, "schema", "fns.txt")
	diags = c.waitDiagnostics(fns, 1)
	if !strings.Contains(diags[0].Message, "tool.yaml: invalid configuration") || diags[0].Range.Start.Line != 0 {
		t.Errorf("diagnostic of the triggering file: %+v", diags[0])
	}
	if d := c.pushedDiagnostics(main); len(d) != 1 || !strings.Contains(d[0].Message, "undefined: old_fn") {
		t.Errorf("the last good answer was lost: %v", d)
	}
	// The marker is watched too; a good answer clears the error.
	fh.set(answer("old"), "")
	touch("tool.yaml")
	c.waitDiagnostics(main, 0)
	c.waitDiagnostics(fns, 0)
}

func TestHostQueryErrors(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"tool.yaml", ""},
		{"app/main.star", "x: Mapping[str, int] = {}\n"},
		{"plain/other.star", "y = undefined\n"},
	})
	fh := new(fakeHost)
	fh.set(`{"version": 2, "packages": []}`, "")
	c := newClient(t, dir, clientOptions{host: fh.config("tool.yaml")})
	main := filepath.Join(dir, "app", "main.star")
	// An invalid answer, on open: an error at the top of the file,
	// and the defaults.
	c.open(main, "x: Mapping[str, int] = {}\n")
	diags := c.waitDiagnostics(main, 1)
	if !strings.Contains(diags[0].Message, "unsupported version 2") || diags[0].Range.Start.Line != 0 {
		t.Errorf("diagnostic = %+v", diags[0])
	}
	// No marker: the defaults, without asking the host.
	other := t.TempDir()
	other, _ = filepath.EvalSymlinks(other)
	writeFiles(t, other, []archiveFile{{"x.star", "y = undefined\n"}})
	name := filepath.Join(other, "x.star")
	c.open(name, "y = undefined\n")
	diags = c.waitDiagnostics(name, 1)
	if !strings.Contains(diags[0].Message, "undefined: undefined") {
		t.Errorf("without a marker: %q", diags[0].Message)
	}
	fh.mu.Lock()
	if len(fh.calls) != 1 {
		t.Errorf("host asked %d times, want 1", len(fh.calls))
	}
	fh.mu.Unlock()
}

func TestCheckHost(t *testing.T) {
	dir := tempDir(t)
	cache := tempDir(t) // outside every package root; no marker above it
	writeFiles(t, cache, []archiveFile{
		{"std/env.stari", "class Ctx:\n    name: str\n"},
		{"std/names.star", "def name(c: Ctx) -> str:\n    return c.name\n"},
		{"lib/helper.stari", "load(\"//other.stari\", \"Other\")\n\ndef helper() -> Other: ...\n"},
		{"lib/other.stari", "class Other:\n    x: int\n"},
	})
	writeFiles(t, dir, []archiveFile{
		{"starlark-host.json", fmt.Sprintf(`{"version": 1, "packages": [
			{"root": ".", "exclude": ["vendor/**"], "labels": {"@std": %q, "@lib": %q}},
			{"name": "@std", "root": %q, "predeclared": [{"files": "**/*.star", "interface": %q}]}
		]}`, filepath.Join(cache, "std"), filepath.Join(cache, "lib"), filepath.Join(cache, "std"), filepath.Join(cache, "std", "env.stari"))},
		{"ok.star", "x: int = 1\n"},
		{"bad.star", "load(\"//ok.star\", \"x\", \"nope\")\ny: str = x\n"},
		{"main.star", "load(\"@std//names.star\", \"name\")\nload(\"@lib//helper\", \"helper\")\n\nz: str = name\nw: int = helper().x\n"},
		{"vendor/v.star", "z = undefined\n"},
	})
	want := []string{
		`bad.star:1: module '//ok.star' does not contain symbol 'nope'`,
		`bad.star:2: cannot assign type 'int' to 'y' of type 'str'`,
		// Only the deliberate error: no "undefined: Ctx" in names.star,
		// whose package gives it its environment, and //other.stari
		// resolves in the directory of @lib.
		`main.star:4: cannot assign type '<def (c: Ctx) -> str>' to 'z' of type 'str'`,
	}
	for _, test := range []struct {
		name string
		host *host.Config
	}{
		{"in process", fileHost},
		{"command", commandHost(t)},
	} {
		t.Run(test.name, func(t *testing.T) {
			errs, err := Check([]string{dir}, &CheckOptions{Host: test.host})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range errs {
				got = append(got, fmt.Sprintf("%s:%d: %s", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg))
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			// An excluded file, checked by itself.
			errs, err = Check([]string{filepath.Join(dir, "vendor", "v.star")}, &CheckOptions{Host: test.host})
			if err != nil || len(errs) != 1 {
				t.Errorf("checking an excluded file: %v, %v", errs, err)
			}
		})
	}

	// A failed query is an error.
	writeFiles(t, dir, []archiveFile{{"starlark-host.json", "fail"}})
	if _, err := Check([]string{dir}, &CheckOptions{Host: commandHost(t)}); err == nil || !strings.Contains(err.Error(), "cannot answer") {
		t.Errorf("failed query: err = %v", err)
	}
	// Without a marker: the defaults.
	other := tempDir(t)
	writeFiles(t, other, []archiveFile{{"a.star", "x: Mapping[str, int] = {}\n"}})
	if errs, err := Check([]string{other}, &CheckOptions{Host: commandHost(t)}); err != nil || len(errs) != 0 {
		t.Errorf("without a marker: %v, %v", errs, err)
	}
}

func TestDataSchemaFor(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, []archiveFile{
		{"starlark-host.json", `{"version": 1, "packages": [{"root": "."}],
			"schemas": {"rewrites": {"x-garden-size": {"type": null, "anyOf": [{"type": "integer"}, {"type": "string"}]}}},
			"dataSchemas": [
				{"files": "beds/*.yaml", "schema": {"file": "bed.schema.yaml", "patch": {"required": ["name"]}}},
				{"files": "inline.yaml", "schema": {"schema": {"type": "object"}}}
			]}`},
		{"bed.schema.yaml", "type: object\nproperties:\n  name: {type: string}\n  size: {type: string, x-garden-size: true}\n"},
		{"beds/a.yaml", "name: a\n"},
	})
	c := newClient(t, dir, clientOptions{host: fileHost})
	ask := func(file string) *dataSchemaResult {
		var res *dataSchemaResult
		c.call(methodDataSchemaFor, map[string]any{"uri": pathToURI(filepath.Join(dir, file))}, &res)
		return res
	}
	// The first request waits for the host's answer.
	res := ask("beds/a.yaml")
	if res == nil {
		t.Fatal("no schema for beds/a.yaml")
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(res.Content), &schema); err != nil {
		t.Fatal(err)
	}
	size, _ := json.Marshal(schema["properties"].(map[string]any)["size"])
	if req, _ := json.Marshal(schema["required"]); string(req) != `["name"]` || string(size) != `{"anyOf":[{"type":"integer"},{"type":"string"}]}` {
		t.Errorf("schema = %s", res.Content)
	}
	if res.Name != "bed.schema.yaml" || res.ID == "" {
		t.Errorf("name, id = %q, %q", res.Name, res.ID)
	}
	if res := ask("inline.yaml"); res == nil || res.Content == "" {
		t.Errorf("no inline schema")
	}
	if res := ask("other.yaml"); res != nil {
		t.Errorf("a schema for other.yaml: %+v", res)
	}
}
