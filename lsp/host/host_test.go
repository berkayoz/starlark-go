// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package host_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.starlark.net/lsp/host"
)

// TestMain lets the test binary act as a host command: with
// HOST_TEST_MODE set, it prints the answer in HOST_TEST_ANSWER (after
// the directory it was given and its working directory are checked),
// fails, or sleeps.
func TestMain(m *testing.M) {
	switch os.Getenv("HOST_TEST_MODE") {
	case "":
		os.Exit(m.Run())
	case "answer":
		wd, _ := os.Getwd()
		if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "dir="+wd {
			fmt.Fprintf(os.Stderr, "args %q, working directory %s\n", os.Args, wd)
			os.Exit(3)
		}
		fmt.Print(os.Getenv("HOST_TEST_ANSWER"))
	case "fail":
		fmt.Fprintln(os.Stderr, "tool.yaml:3: unknown key")
		os.Exit(1)
	case "sleep":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func command(t *testing.T, mode, answer string) *host.Config {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("HOST_TEST_MODE", mode)
	t.Setenv("HOST_TEST_ANSWER", answer)
	return &host.Config{Command: []string{exe, "-test.run=^$", "dir={dir}"}, Markers: []string{"tool.yaml"}}
}

const answer = `{
  "version": 1,
  "packages": [
    {
      "name": "//",
      "root": "app",
      "labels": {"@lib": "lib", "@values": {"schema": "values"}},
      "predeclared": [{"files": "**/*.star", "interface": "/shipped/env.stari"}]
    }
  ],
  "schemas": {
    "modules": {
      "values": {"exports": {"Values": {"file": "values.yaml", "pointer": "/$defs/Values"}}}
    },
    "rewrites": {"x-acme-int-or-string": {"anyOf": [{"type": "integer"}, {"type": "string"}]}}
  },
  "dataSchemas": [{"files": "garden/*.yaml", "schema": {"schema": {"type": "object"}, "location": {"file": "main.go", "line": 7}}}],
  "watch": ["tool.yaml", "../shared/**"]
}`

func TestQueryCommand(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	a, err := command(t, "answer", answer).Query(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	// File names are absolute.
	if got := a.Schemas.Modules["values"].Exports["Values"].File; got != filepath.Join(dir, "values.yaml") {
		t.Errorf("schema file = %s", got)
	}
	if got := a.DataSchemas[0].Schema.Location.File; got != filepath.Join(dir, "main.go") {
		t.Errorf("location = %s", got)
	}
	proj, err := a.Project(dir)
	if err != nil {
		t.Fatal(err)
	}
	pkg := proj.Packages[0]
	if pkg.Root != filepath.Join(dir, "app") || pkg.Labels["@lib"] != filepath.Join(dir, "lib") || pkg.Schemas["@values"] != "values" {
		t.Errorf("package = %+v", pkg)
	}
	if !proj.MatchWatch(filepath.Join(filepath.Dir(dir), "shared", "x.star")) || !proj.MatchWatch(filepath.Join(dir, "tool.yaml")) {
		t.Errorf("watch globs do not match")
	}
	if got := a.Files(); len(got) != 1 || got[0] != filepath.Join(dir, "values.yaml") {
		t.Errorf("Files = %v", got)
	}
	if d := a.DataSchemaFor(dir, filepath.Join(dir, "garden", "a.yaml")); d == nil {
		t.Errorf("no data schema for garden/a.yaml")
	}
	if d := a.DataSchemaFor(dir, filepath.Join(dir, "other.yaml")); d != nil {
		t.Errorf("a data schema for other.yaml")
	}
}

func TestQueryErrors(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for _, test := range []struct {
		mode, answer, err string
	}{
		{"fail", "", "tool.yaml:3: unknown key"},
		{"answer", "{", "invalid answer"},
		{"answer", `{"version": 1, "packages": [{"root": "."}]} {}`, "more than one JSON value"},
		{"answer", `{"version": 2, "packages": [{"root": "."}]}`, "unsupported version 2"},
		{"answer", `{"version": 1, "packages": [{"root": "."}], "extra": 1}`, "unknown field"},
		{"answer", `{"version": 1, "packages": [{"root": ".", "labels": {"@v": {"schema": "nope"}}}]}`, `unknown schema module "nope"`},
		{"answer", `{"version": 1, "packages": [{"root": ".", "labels": {"@v": {"file": "x"}}}]}`, `want a directory or {"schema": "module"}`},
		{"answer", `{"version": 1, "packages": [{"root": "."}], "schemas": {"modules": {"m": {"exports": {"A": {}}}}}}`, "want either file or schema"},
		{"answer", `{"version": 1, "packages": [{"root": "."}], "schemas": {"modules": {"m": {"exports": {"A": {"file": "a", "dialect": "draft-04"}}}}}}`, "unknown schema dialect"},
		{"answer", `{"version": 1, "packages": [{"root": "."}], "watch": ["a/../b"]}`, "invalid glob"},
	} {
		_, err := command(t, test.mode, test.answer).Query(context.Background(), dir)
		if err == nil || !strings.Contains(err.Error(), test.err) {
			t.Errorf("%s %s: err = %v, want %q", test.mode, test.answer, err, test.err)
		}
	}
	// A run longer than the context's deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := command(t, "sleep", "").Query(ctx, dir); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("sleep: err = %v", err)
	}
}

func TestFindMarker(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for _, f := range []string{"ws/tool.yaml", "ws/a/b/x.star", "tool.yaml"} {
		name := filepath.Join(dir, f)
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, nil, 0o644)
	}
	cfg := &host.Config{Command: []string{"tool"}, Markers: []string{"tool.yaml"}}
	ws := filepath.Join(dir, "ws")
	if got := cfg.FindMarker(filepath.Join(ws, "a", "b"), ws, host.Exists); got != ws {
		t.Errorf("FindMarker = %s, want %s", got, ws)
	}
	// It stops at the folder.
	os.Remove(filepath.Join(ws, "tool.yaml"))
	if got := cfg.FindMarker(filepath.Join(ws, "a", "b"), ws, host.Exists); got != "" {
		t.Errorf("FindMarker past the folder = %s", got)
	}
	// Outside the folder, it walks up to the root.
	if got := cfg.FindMarker(filepath.Join(ws, "a", "b"), "/elsewhere", host.Exists); got != dir {
		t.Errorf("FindMarker outside the folder = %s, want %s", got, dir)
	}
	if (&host.Config{Markers: []string{"tool.yaml"}}).Enabled() {
		t.Errorf("a configuration without a command is enabled")
	}
}

func TestFunc(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	cfg := &host.Config{Markers: []string{"tool.yaml"}, Func: func(ctx context.Context, d string) (*host.Answer, error) {
		return host.Parse([]byte(answer), d)
	}}
	a, err := cfg.Query(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Packages[0].Root != "app" {
		// Parse keeps the package model relative; Project resolves it.
		t.Errorf("root = %s", a.Packages[0].Root)
	}
	cfg.Func = func(ctx context.Context, d string) (*host.Answer, error) { return &host.Answer{Version: 3}, nil }
	if _, err := cfg.Query(context.Background(), dir); err == nil {
		t.Errorf("an invalid in-process answer was accepted")
	}
}
