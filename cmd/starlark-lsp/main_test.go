// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain lets the test binary act as a host command: with
// STARLARK_LSP_TEST_HOST set, it prints an answer with one package
// rooted at the marker's directory, which excludes vendor/**.
func TestMain(m *testing.M) {
	if os.Getenv("STARLARK_LSP_TEST_HOST") != "" {
		fmt.Print(`{"version": 1, "packages": [{"root": ".", "exclude": ["vendor/**"]}]}`)
		return
	}
	os.Exit(m.Run())
}

func TestCheckHost(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("STARLARK_LSP_TEST_HOST", "1")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tool.yaml"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "bad.star"), []byte("y = nope\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "vendor"), 0o755)
	os.WriteFile(filepath.Join(dir, "vendor", "v.star"), []byte("z = nope\n"), 0o644)
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--host-command", fmt.Sprintf("'%s' -test.run=^$ {dir}", exe), "--host-marker", "tool.yaml", dir}, nil, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d: %s%s", code, stdout.String(), stderr.String())
	}
	if out := stdout.String(); !strings.Contains(out, "bad.star:1:5: undefined: nope") || strings.Contains(out, "v.star") {
		t.Errorf("output: %s", out)
	}
	// The flags go together.
	stderr.Reset()
	if code := run([]string{"check", "--host-marker", "tool.yaml", dir}, nil, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "go together") {
		t.Errorf("--host-marker alone: exit %d: %s", code, stderr.String())
	}
	// A failed query.
	stderr.Reset()
	if code := run([]string{"check", "--host-command", "false", "--host-marker", "tool.yaml", dir}, nil, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "host query") {
		t.Errorf("failed query: exit %d: %s", code, stderr.String())
	}
}

func TestSplitWords(t *testing.T) {
	for _, test := range []struct {
		in   string
		want []string
	}{
		{"tool starlark-query {dir}", []string{"tool", "starlark-query", "{dir}"}},
		{`  a  'b c' "d \"e\" f" g\ h `, []string{"a", "b c", `d "e" f`, "g h"}},
		{`'a'"b"c`, []string{"abc"}},
		{"", nil},
	} {
		got, err := splitWords(test.in)
		if err != nil || strings.Join(got, "|") != strings.Join(test.want, "|") {
			t.Errorf("splitWords(%q) = %q, %v, want %q", test.in, got, err, test.want)
		}
	}
	for _, bad := range []string{`'a`, `"a`} {
		if _, err := splitWords(bad); err == nil {
			t.Errorf("splitWords(%q): no error", bad)
		}
	}
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ok.star"), []byte("x = 1\n"), 0o644)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"check", dir}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("check of a good file: exit %d: %s%s", code, stdout.String(), stderr.String())
	}
	os.WriteFile(filepath.Join(dir, "bad.star"), []byte("y = nope\n"), 0o644)
	stdout.Reset()
	if code := run([]string{"check", dir}, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("check of a bad file: exit %d", code)
	}
	if want := "bad.star:1:5: undefined: nope"; !strings.Contains(stdout.String(), want) {
		t.Errorf("output %q does not contain %q", stdout.String(), want)
	}
}

func frame(s string) string { return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(s), s) }

func TestServe(t *testing.T) {
	in := strings.NewReader(
		frame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`) +
			frame(`{"jsonrpc":"2.0","method":"initialized","params":{}}`) +
			frame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`) +
			frame(`{"jsonrpc":"2.0","method":"exit"}`))
	var out, stderr bytes.Buffer
	if code := run([]string{"--stdio"}, in, &out, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{`"positionEncoding":"utf-16"`, `"id":2,"result":null`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output does not contain %s:\n%s", want, out.String())
		}
	}
}
