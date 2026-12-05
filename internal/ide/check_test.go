// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

// Tests of Check, the engine of the check command. (The features are
// tested through the server, by the tests of package lsp.)

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/drivertest"
	"go.starlark.net/internal/session"
)

// The test binary is also the fake driver of the tests, and the
// tests see no manifest of the developer's.
func TestMain(m *testing.M) { drivertest.Main(m) }

func tempDir(t *testing.T) string {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// writeFiles writes files, by slash-separated name, under root.
func writeFiles(t *testing.T, root string, files map[string]string) {
	for name, data := range files {
		name := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// checkLines runs Check, and formats the errors as "base:line: message".
func checkLines(t *testing.T, paths []string, opts *CheckOptions) ([]string, error) {
	t.Helper()
	errs, err := Check(paths, opts)
	var got []string
	for _, e := range errs {
		got = append(got, fmt.Sprintf("%s:%d: %s", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg))
	}
	return got, err
}

func TestCheck(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, map[string]string{
		"starlark.json": `{"version": 1, "packages": [{"root": ".", "exclude": ["vendor/**"]}]}`,
		"ok.star":       "x: int = 1\n",
		"bad.star":      "load(\"//ok.star\", \"x\", \"nope\")\ny: str = x\n",
		"vendor/v.star": "z = undefined\n",
	})
	got, err := checkLines(t, []string{dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`bad.star:1: module '//ok.star' does not contain symbol 'nope'`,
		`bad.star:2: cannot assign type 'int' to 'y' of type 'str'`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A single file, and one outside any project.
	errs, err := Check([]string{filepath.Join(dir, "vendor", "v.star")}, nil)
	if err != nil || len(errs) != 1 {
		t.Errorf("checking an excluded file: %v, %v", errs, err)
	}
}

// TestCheckInvalidDescription checks that an invalid static
// description is an error of Check.
func TestCheckInvalidDescription(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, map[string]string{
		"starlark.json": `{"version": 1, "packages": [{"root": "."}], "command": ["x"]}`,
		"a.star":        "x: Mapping[str, int] = {}\n",
	})
	if _, err := Check([]string{dir}, nil); err == nil || !strings.Contains(err.Error(), "starlark.json") {
		t.Errorf("Check of an invalid description: %v", err)
	}
}

// TestCheckLabelDirOutsideProject checks that interface and source
// files in a directory outside the workspace, with no project file
// above them, belong to the project that maps a label (or a package
// root) to their directory: their "//" labels resolve against that
// directory, and a package rooted there gives them its predeclared
// environment. (TestLabelDirOutsideProject of package lsp checks the
// same in the server.)
func TestCheckLabelDirOutsideProject(t *testing.T) {
	dir := tempDir(t)
	cache := tempDir(t) // outside the workspace; no project file above it
	writeFiles(t, cache, map[string]string{
		"std/env.stari":    "class Ctx:\n    name: str\n",
		"std/types.stari":  "type Kind = Literal[\"a\", \"b\"]\n",
		"std/names.star":   "load(\"//types.stari\", \"Kind\")\n\ndef name(c: Ctx, k: Kind) -> str:\n    return c.name + k\n",
		"lib/helper.stari": "load(\"//other.stari\", \"Other\")\n\ndef helper() -> Other: ...\n",
		"lib/other.stari":  "class Other:\n    x: int\n",
	})
	writeFiles(t, dir, map[string]string{
		"starlark.json": fmt.Sprintf(`{"version": 1, "packages": [
			{"root": ".", "labels": {"@std": %q, "@lib": %q}},
			{"name": "@std", "root": %q, "predeclared": [{"files": "**/*.star", "interface": %q}]}
		]}`, filepath.Join(cache, "std"), filepath.Join(cache, "lib"), filepath.Join(cache, "std"), filepath.Join(cache, "std", "env.stari")),
		"main.star": "load(\"@std//names\", \"name\")\nload(\"@lib//helper\", \"helper\")\n\nx: str = name\ny: int = helper().x\n",
	})

	got, err := checkLines(t, []string{dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Only the deliberate error: no "undefined: Ctx", and //types.stari
	// and //other.stari resolve in the cache directories.
	want := []string{`main.star:4: cannot assign type '<def (c: Ctx, k: Literal["a", "b"]) -> str>' to 'x' of type 'str'`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("check: got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Checking the loaded file directly needs the project that maps
	// it, which loading main.star makes known.
	names := filepath.Join(cache, "std", "names.star")
	snap := session.New(nil).Snapshot()
	if _, err := snap.Load(filepath.Join(dir, "main.star")); err != nil {
		t.Fatal(err)
	}
	if p, _ := snap.Project(names); p.File != filepath.Join(dir, "starlark.json") {
		t.Errorf("project of %s = %q", names, p.Key)
	}
}

// TestCheckHost checks that Check runs the driver of a host project
// once, reports its error diagnostics, and fails if it fails.
func TestCheckHost(t *testing.T) {
	root := tempDir(t)
	cache := tempDir(t)
	writeFiles(t, cache, map[string]string{
		"plants.stari": "class Plant:\n    \"A plant.\"\n    name: str\n    height: int\n",
		"env.stari":    "load(\"//plants.stari\", \"Plant\")\n\ndef plant(name: str) -> Plant:\n    \"Plants a plant.\"\n",
	})
	writeFiles(t, root, map[string]string{
		"garden.yaml": "",
		"main.star":   "load(\"@garden//plants\", \"Plant\")\n\ndef height(p: Plant) -> int:\n    return p.height\n\nx = plant(\"rose\")\ny: str = height(plant(\"a\"))\n",
	})
	resp := &hostapi.Response{
		Packages: []*hostapi.Package{{
			Root:        ".",
			Labels:      map[string]string{"@garden": cache},
			Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: filepath.Join(cache, "env.stari")}},
		}},
		Inputs: []string{"garden.yaml", "beds/*.txt"},
		Diagnostics: []hostapi.Diagnostic{
			{Line: 1, Message: "no beds"},
			{File: "main.star", Line: 2, Severity: "warning", Message: "a warning is not an error"},
		},
	}
	drivertest.WriteControl(t, root, &drivertest.Control{Response: resp})
	opts := &CheckOptions{Hosts: []*hostapi.Manifest{drivertest.Manifest("garden", "garden.yaml")}}
	got, err := checkLines(t, []string{root}, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"garden.yaml:1: no beds",
		"main.star:7: cannot assign type 'int' to 'y' of type 'str'",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := drivertest.Starts(root); n != 1 {
		t.Errorf("driver ran %d times, want 1", n)
	}
	drivertest.WriteControl(t, root, &drivertest.Control{Fail: "no garden"})
	if _, err := Check([]string{filepath.Join(root, "main.star")}, opts); err == nil || !strings.Contains(err.Error(), "no garden") {
		t.Errorf("Check with a failing driver: %v", err)
	}
	// Without the host, the default project applies.
	errs, err := Check([]string{root}, nil)
	if err != nil || len(errs) < 2 {
		t.Errorf("Check without the host: %v, %v", errs, err)
	}
}

// TestCheckContexts checks that a file loaded on behalf of a file of
// another project is checked in the project of that file: here a and
// b map @t to different directories of identical interface files, so
// their Foo types are distinct, and a calls a function of b with its
// own Foo. (The marker test testdata/contexts.txtar of package lsp
// checks the same in the server, and TestHostDependency, with hosts.)
func TestCheckContexts(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, map[string]string{
		"ta/t.stari":      "class Foo:\n    x: int\n",
		"tb/t.stari":      "class Foo:\n    x: int\n",
		"b/starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@t": "../tb"}}]}`,
		"b/lib.star":      "load(\"@t//t.stari\", \"Foo\")\n\ndef make(foo: Foo) -> Foo:\n    return foo\n",
		"a/starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@b": "../b", "@t": "../ta"}}]}`,
		"a/main.star":     "load(\"@b//lib.star\", \"make\")\nload(\"@t//t.stari\", \"Foo\")\n\ndef f(foo: Foo) -> Foo:\n    return make(foo)\n",
	})
	for _, paths := range [][]string{{"a"}, {"b"}, {"a", "b"}, {"b/lib.star", "a/main.star"}} {
		var abs []string
		for _, p := range paths {
			abs = append(abs, filepath.Join(dir, p))
		}
		got, err := checkLines(t, abs, nil)
		if err != nil || len(got) > 0 {
			t.Errorf("check %v: %v, %v", paths, got, err)
		}
	}
}

// TestCheckHostDependency is TestCheckContexts with host projects: the
// driver gives each root its own directory of interface files.
func TestCheckHostDependency(t *testing.T) {
	ws, cacheApp, cacheLib := tempDir(t), tempDir(t), tempDir(t)
	for _, cache := range []string{cacheApp, cacheLib} {
		writeFiles(t, cache, map[string]string{"plants.stari": "class Plant:\n    height: int\n"})
	}
	writeFiles(t, ws, map[string]string{
		"app/garden.yaml": "",
		"app/main.star":   "load(\"@garden//plants\", \"Plant\")\nload(\"@lib//lib.star\", \"tall\")\n\ndef f(p: Plant) -> bool:\n    return tall(p)\n",
		"lib/garden.yaml": "",
		"lib/lib.star":    "load(\"@garden//plants\", \"Plant\")\n\ndef tall(p: Plant) -> bool:\n    return p.height > 1\n",
	})
	resp := func(cache string, labels map[string]string) *hostapi.Response {
		labels["@garden"] = cache
		return &hostapi.Response{Packages: []*hostapi.Package{{Root: ".", Labels: labels}}}
	}
	drivertest.WriteControl(t, filepath.Join(ws, "app"), &drivertest.Control{Response: resp(cacheApp, map[string]string{"@lib": "../lib"})})
	drivertest.WriteControl(t, filepath.Join(ws, "lib"), &drivertest.Control{Response: resp(cacheLib, map[string]string{})})
	opts := &CheckOptions{Hosts: []*hostapi.Manifest{drivertest.Manifest("garden", "garden.yaml")}}
	got, err := checkLines(t, []string{ws}, opts)
	if err != nil || len(got) > 0 {
		t.Errorf("check: %v, %v", got, err)
	}
	if n := drivertest.Starts(filepath.Join(ws, "app")) + drivertest.Starts(filepath.Join(ws, "lib")); n != 2 {
		t.Errorf("drivers ran %d times, want 2", n)
	}
	// Checking app alone does not need lib's description: app's
	// describes the file of lib that it loads.
	os.Remove(filepath.Join(ws, "lib", drivertest.LogFile))
	if got, err := checkLines(t, []string{filepath.Join(ws, "app")}, opts); err != nil || len(got) > 0 {
		t.Errorf("check app: %v, %v", got, err)
	}
	if n := drivertest.Starts(filepath.Join(ws, "lib")); n != 0 {
		t.Errorf("checking app ran lib's driver %d times", n)
	}
}
