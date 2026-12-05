// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Tests of the host query through the server.

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/protocol"
)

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
