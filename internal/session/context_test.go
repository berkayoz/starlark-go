// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package session_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/internal/session"
	"go.starlark.net/types/iface"
)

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

// twoProjects are two static projects, a and b, that map the label @t
// to different directories of identical interface files; a loads a
// file of b through the label @b.
var twoProjects = map[string]string{
	"ta/t.stari":      "class Foo:\n    x: int\n",
	"tb/t.stari":      "class Foo:\n    x: int\n",
	"b/starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@t": "../tb"}}]}`,
	"b/lib.star":      "load(\"@t//t.stari\", \"Foo\")\n\ndef make(foo: Foo) -> Foo:\n    return foo\n",
	"a/starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@b": "../b", "@t": "../ta"}}]}`,
	"a/main.star":     "load(\"@b//lib.star\", \"make\")\nload(\"@t//t.stari\", \"Foo\")\n\ndef f(foo: Foo) -> Foo:\n    return make(foo)\n",
	"c/plain.star":    "load(\"//t.stari\", \"Foo\")\n",
	"c/t.stari":       "class Foo:\n    x: int\n",
}

func mustLoad(t *testing.T, snap *session.Snapshot, root, name string) *iface.Module {
	t.Helper()
	m, err := snap.LoadIn(root, name)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestContexts checks that a file loaded on behalf of a file of
// another project is interpreted in the project of that file.
func TestContexts(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, twoProjects)
	main := filepath.Join(dir, "a", "main.star")
	lib := filepath.Join(dir, "b", "lib.star")
	snap := session.New(nil).Snapshot()

	m := mustLoad(t, snap, main, main)
	if errs := m.Errors(); len(errs) != 0 {
		t.Errorf("a/main.star: %v", errs)
	}
	// b/lib.star as a dependency of a/main.star loads a's @t, and as a
	// root file, b's.
	inA := m.Loads[0].Module
	if got := inA.Loads[0].Path; got != filepath.Join(dir, "ta", "t.stari") {
		t.Errorf("b/lib.star in a loads %s", got)
	}
	if got := mustLoad(t, snap, main, lib); got != inA {
		t.Errorf("LoadIn(main, lib) is not the module that main loads")
	}
	inB := mustLoad(t, snap, lib, lib)
	if inB == inA {
		t.Fatal("b/lib.star: same module in both contexts")
	}
	if errs := inB.Errors(); len(errs) != 0 {
		t.Errorf("b/lib.star: %v", errs)
	}
	if got := inB.Loads[0].Path; got != filepath.Join(dir, "tb", "t.stari") {
		t.Errorf("b/lib.star in b loads %s", got)
	}
	if p, _ := snap.PackageIn(main, lib); p.File != filepath.Join(dir, "a", "starlark.json") {
		t.Errorf("PackageIn(main, lib): project %s", p.Key)
	}
	if p, _ := snap.Package(lib); p.File != filepath.Join(dir, "b", "starlark.json") {
		t.Errorf("Package(lib): project %s", p.Key)
	}
	// A file that a knows nothing about falls back to its own project
	// (here, the default project of its directory).
	plain := filepath.Join(dir, "c", "plain.star")
	if m := mustLoad(t, snap, main, plain); len(m.Errors()) != 0 || len(m.Loads) != 1 || m.Loads[0].Err != nil {
		t.Errorf("c/plain.star loaded from a: %v", m.Errors())
	}
	if p, _ := snap.PackageIn(main, plain); p.Root != filepath.Join(dir, "c") {
		t.Errorf("PackageIn(main, plain): project %s", p.Key)
	}
}

// TestContextRetain checks that the session retains the modules of a
// file in each context in which it is used, and drops the old
// versions when it is edited.
func TestContextRetain(t *testing.T) {
	dir := tempDir(t)
	writeFiles(t, dir, twoProjects)
	main := filepath.Join(dir, "a", "main.star")
	lib := filepath.Join(dir, "b", "lib.star")
	sess := session.New(nil)
	base, _ := os.ReadFile(lib)
	edit := func(i int) *session.Snapshot {
		content := string(base) + strings.Repeat("\n", i) + "x = 1\n"
		snap := sess.Update(session.Change{Overlays: map[string]*session.Overlay{
			lib:  {Content: []byte(content), Version: int32(i + 1)},
			main: {Content: []byte(twoProjects["a/main.star"]), Version: 1},
		}})
		for _, name := range []string{main, lib} {
			if m := mustLoad(t, snap, name, name); len(m.Errors()) != 0 {
				t.Fatalf("%s: %v", name, m.Errors())
			}
		}
		sess.Retain(snap)
		return snap
	}
	edit(0)
	n := sess.CachedModules()
	// main.star, lib.star twice, t.stari twice.
	if n != 5 {
		t.Errorf("cache holds %d modules, want 5", n)
	}
	for i := 1; i < 5; i++ {
		snap := edit(i)
		if got := sess.CachedModules(); got != n {
			t.Errorf("after edit %d, cache holds %d modules, want %d", i, got, n)
		}
		// The dependency in a's context is the edited version.
		dep := mustLoad(t, snap, main, main).Loads[0].Module
		last := dep.File.Stmts[len(dep.File.Stmts)-1]
		if start, _ := last.Span(); start.Line != int32(5+i) {
			t.Errorf("after edit %d, a/main.star loads a version of b/lib.star whose last statement is at line %d", i, start.Line)
		}
	}
	sess.Forget(main, lib)
	sess.Retain(sess.Update(session.Change{Overlays: map[string]*session.Overlay{main: nil, lib: nil}}))
	if sess.Retained(main) || sess.Retained(lib) {
		t.Errorf("closed files retained")
	}
	if got := sess.CachedModules(); got != 0 {
		t.Errorf("after forgetting the files, cache holds %d modules", got)
	}
}
