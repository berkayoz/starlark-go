// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/drivertest"
)

// The test binary is also the fake driver of the tests, and the
// tests see no manifest of the developer's.
func TestMain(m *testing.M) { drivertest.Main(m) }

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

// TestCheckContexts checks that a file of project b loaded by a file
// of project a is checked in project a, whose label @t names other
// interface files than b's (see "Finding the project of a file" in
// doc/lsp.md).
func TestCheckContexts(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"ta/t.stari":      "class Foo:\n    x: int\n",
		"tb/t.stari":      "class Foo:\n    x: int\n",
		"b/starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@t": "../tb"}}]}`,
		"b/lib.star":      "load(\"@t//t.stari\", \"Foo\")\n\ndef make(foo: Foo) -> Foo:\n    return foo\n",
		"a/starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@b": "../b", "@t": "../ta"}}]}`,
		"a/main.star":     "load(\"@b//lib.star\", \"make\")\nload(\"@t//t.stari\", \"Foo\")\n\ndef f(foo: Foo) -> Foo:\n    return make(foo)\n",
	} {
		name = filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, []byte(data), 0o644)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"check", filepath.Join(dir, "a"), filepath.Join(dir, "b")}, nil, &stdout, &stderr); code != 0 {
		t.Errorf("check: exit %d: %s%s", code, stdout.String(), stderr.String())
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

// TestCheckHost checks the check command with a host given by -host:
// the driver's error diagnostics are errors, and a failing driver
// makes it exit with status 2.
func TestCheckHost(t *testing.T) {
	root, cache, mdir := t.TempDir(), t.TempDir(), t.TempDir()
	manifest, err := drivertest.Manifest("garden", "garden.yaml").Write(mdir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(cache, "env.stari"), []byte("def plant(name: str) -> int: ...\n"), 0o644)
	os.WriteFile(filepath.Join(root, "garden.yaml"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "main.star"), []byte("x: int = plant(\"rose\")\n"), 0o644)
	resp := &hostapi.Response{
		Packages: []*hostapi.Package{{Root: ".", Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: filepath.Join(cache, "env.stari")}}}},
	}
	drivertest.WriteControl(t, root, &drivertest.Control{Response: resp})
	var stdout, stderr bytes.Buffer
	if code := run([]string{"check", "-host", manifest, root}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("check: exit %d: %s%s", code, stdout.String(), stderr.String())
	}
	// Without the host, plant is undefined.
	stdout.Reset()
	if code := run([]string{"check", root}, nil, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), "undefined: plant") {
		t.Fatalf("check without the host: exit %d: %s", code, stdout.String())
	}
	// The driver's diagnostics.
	resp.Diagnostics = []hostapi.Diagnostic{{Line: 2, Col: 3, Message: "no beds"}, {Severity: "info", Message: "not an error"}}
	drivertest.WriteControl(t, root, &drivertest.Control{Response: resp})
	stdout.Reset()
	if code := run([]string{"check", "-host", manifest, root}, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("check with a driver diagnostic: exit %d", code)
	}
	if got, want := stdout.String(), filepath.Join(root, "garden.yaml")+":2:3: no beds\n"; got != want {
		t.Errorf("output %q, want %q", got, want)
	}
	// A failing driver.
	drivertest.WriteControl(t, root, &drivertest.Control{Fail: "the garden is flooded"})
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"check", "-host", manifest, root}, nil, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "the garden is flooded") {
		t.Errorf("check with a failing driver: exit %d: %s", code, stderr.String())
	}
	// An invalid manifest.
	bad := filepath.Join(mdir, "bad.json")
	os.WriteFile(bad, []byte(`{"version": 1}`), 0o644)
	if code := run([]string{"check", "-host", bad, root}, nil, &stdout, &stderr); code != 2 {
		t.Errorf("check with an invalid manifest: exit %d", code)
	}
}

func TestHosts(t *testing.T) {
	root, mdir := t.TempDir(), t.TempDir()
	m := drivertest.Manifest("garden", "garden.yaml")
	if _, err := m.Write(mdir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARLARK_HOSTS_PATH", mdir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"hosts"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("hosts: exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{"\t" + mdir + "\n", "\tgarden\n", "markers: garden.yaml", "command: " + strings.Join(m.Command, " "), "file: " + filepath.Join(mdir, "garden.json")} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output does not contain %q:\n%s", want, stdout.String())
		}
	}
	// A bad manifest is reported.
	os.WriteFile(filepath.Join(mdir, "bad.json"), []byte("{"), 0o644)
	stdout.Reset()
	if code := run([]string{"hosts"}, nil, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "bad.json") {
		t.Errorf("hosts with a bad manifest: exit %d: %s", code, stderr.String())
	}
	os.Remove(filepath.Join(mdir, "bad.json"))
	// So is a driver program that no longer exists.
	gone := &hostapi.Manifest{Version: 1, Name: "gone", Markers: []string{"gone.yaml"}, Command: []string{filepath.Join(root, "bin", "gone"), "driver"}}
	if _, err := gone.Write(mdir); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run([]string{"hosts"}, nil, &stdout, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "driver program "+filepath.Join(root, "bin", "gone")+" does not exist; it is named by the manifest "+filepath.Join(mdir, "gone.json")+"; run the host's install command again") {
		t.Errorf("hosts with a missing driver: exit %d: %s", code, stderr.String())
	}
	os.Remove(filepath.Join(mdir, "gone.json"))

	// A directory: the project found, and the driver's response.
	os.WriteFile(filepath.Join(root, "garden.yaml"), nil, 0o644)
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	drivertest.WriteControl(t, root, &drivertest.Control{Response: &hostapi.Response{Packages: []*hostapi.Package{{Root: "."}}, Inputs: []string{"garden.yaml"}}})
	stdout.Reset()
	if code := run([]string{"hosts", filepath.Join(root, "sub")}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("hosts dir: exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "host project: "+root+" (host garden, marker garden.yaml)") {
		t.Errorf("output: %s", out)
	}
	var resp hostapi.Response
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &resp); err != nil || resp.Inputs[0] != "garden.yaml" || resp.InterfaceVersion != 1 {
		t.Errorf("response %+v (%v) in %s", resp, err, out)
	}
	// A failing driver.
	drivertest.WriteControl(t, root, &drivertest.Control{Fail: "no"})
	if code := run([]string{"hosts", root}, nil, &stdout, &stderr); code != 2 {
		t.Errorf("hosts dir with a failing driver: exit %d", code)
	}
	// A directory outside any project.
	other := t.TempDir()
	stdout.Reset()
	if code := run([]string{"hosts", other}, nil, &stdout, &stderr); code != 0 || stdout.String() != "default project: "+other+"\n" {
		t.Errorf("hosts of a default project: exit %d: %s", code, stdout.String())
	}
	os.WriteFile(filepath.Join(other, "starlark.json"), []byte(`{"version": 1, "packages": [{"root": "."}]}`), 0o644)
	stdout.Reset()
	if code := run([]string{"hosts", other}, nil, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "static project: ") {
		t.Errorf("hosts of a static project: exit %d: %s", code, stdout.String())
	}
}
