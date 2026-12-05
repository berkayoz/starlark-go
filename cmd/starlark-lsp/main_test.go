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
