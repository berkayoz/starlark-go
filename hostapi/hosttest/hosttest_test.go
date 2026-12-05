// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hosttest_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/hostapi"
	"go.starlark.net/hostapi/hosttest"
	"go.starlark.net/types/iface"
	"go.starlark.net/types/stubgen"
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

func lines(errs []iface.Error) string {
	var out []string
	for _, e := range errs {
		out = append(out, fmt.Sprintf("%s:%d: %s", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg))
	}
	return strings.Join(out, "\n")
}

// TestCheck checks a host project: labels, the predeclared
// environment, the driver's diagnostics, a dependency with a marker
// of its own, and files that are not in the project.
func TestCheck(t *testing.T) {
	root, cache := tempDir(t), tempDir(t)
	writeFiles(t, cache, map[string]string{
		"kinds.stari": "type Kind = Literal[\"rose\", \"tulip\"]\n",
		"env.stari":   "load(\"//kinds.stari\", \"Kind\")\n\ndef plant(kind: Kind) -> int: ...\n",
	})
	writeFiles(t, root, map[string]string{
		"garden.yaml":     "",
		"main.star":       "load(\"@garden//kinds\", \"Kind\")\nload(\"@dep//dep.star\", \"k\")\n\nx: Kind = \"rose\"\ny: str = plant(k)\n",
		"dep/garden.yaml": "", // a dependency, with a marker of its own
		"dep/dep.star":    "load(\"@garden//kinds\", \"Kind\")\n\nk: Kind = \"tulip\"\n",
	})
	req, err := hosttest.Request(root, "garden.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if req.Version != hostapi.Version || len(req.InterfaceVersions) == 0 {
		t.Errorf("request = %+v", req)
	}
	resp := &hostapi.Response{
		Packages: []*hostapi.Package{{
			Root:        ".",
			Labels:      map[string]string{"@garden": cache, "@dep": "dep"},
			Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: filepath.Join(cache, "env.stari")}},
		}},
		Diagnostics: []hostapi.Diagnostic{
			{Line: 1, Message: "no beds"},
			{File: "main.star", Line: 1, Severity: "warning", Message: "not an error"},
		},
	}
	errs, err := hosttest.Check(req, resp, filepath.Join(root, "main.star"))
	if err != nil {
		t.Fatal(err)
	}
	want := "garden.yaml:1: no beds\nmain.star:5: cannot assign type 'int' to 'y' of type 'str'"
	if got := lines(errs); got != want {
		t.Errorf("Check:\n%s\nwant\n%s", got, want)
	}
	// The whole root: dep is the root of another project of the host,
	// which has no description here.
	if _, err := hosttest.Check(req, resp); err == nil || !strings.Contains(err.Error(), "root of another project") {
		t.Errorf("Check of the root: %v", err)
	}
	// An interface file in the cache, which belongs to the project.
	if errs, err := hosttest.Check(req, resp, filepath.Join(cache, "env.stari")); err != nil || lines(errs) != "garden.yaml:1: no beds" {
		t.Errorf("Check of env.stari: %v, %v", errs, err)
	}
	// Invalid requests and responses.
	bad := *req
	bad.Root = "rel"
	if _, err := hosttest.Check(&bad, resp); err == nil {
		t.Errorf("Check with a relative root: no error")
	}
	if _, err := hosttest.Check(req, &hostapi.Response{InterfaceVersion: 99, Packages: resp.Packages}); err == nil || !strings.Contains(err.Error(), "interface version 99") {
		t.Errorf("Check with interface version 99: %v", err)
	}
	if _, err := hosttest.Check(req, &hostapi.Response{Packages: []*hostapi.Package{{Root: ""}}}); err == nil {
		t.Errorf("Check with an invalid package: no error")
	}
}

// TestLoader checks that a loader loads the files of a host project as
// the server does, and that the comparison of a generated interface
// file with the Go types finds differences.
func TestLoader(t *testing.T) {
	cache, root := tempDir(t), tempDir(t)
	writeFiles(t, root, map[string]string{"garden.yaml": "", "main.star": "rose: int = plant(\"rose\")\n"})
	req, _ := hosttest.Request(root, "garden.yaml")
	resp, err := handle(cache)(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	l, err := hosttest.Loader(req, resp)
	if err != nil {
		t.Fatal(err)
	}
	env, err := l.Load(filepath.Join(cache, "env.stari"))
	if err != nil {
		t.Fatal(err)
	}
	if d := stubgen.CompareModule(envModule, env); len(d) != 0 {
		t.Errorf("differences: %v", d)
	}
	// A stale interface file differs.
	writeFiles(t, cache, map[string]string{"env.stari": "class Plant:\n    name: str\n"})
	l, _ = hosttest.Loader(req, resp)
	if env, err = l.Load(filepath.Join(cache, "env.stari")); err != nil {
		t.Fatal(err)
	}
	if d := stubgen.CompareModule(envModule, env); len(d) == 0 {
		t.Errorf("no differences with a stale interface file")
	}
	// A file of the project gets its environment.
	writeFiles(t, cache, map[string]string{"env.stari": "def plant(name: str) -> int: ...\n"})
	l, _ = hosttest.Loader(req, resp)
	m, err := l.Load(filepath.Join(root, "main.star"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Errors()) != 0 {
		t.Errorf("main.star: %v", m.Errors())
	}
}

// TestStatic checks CheckStatic and StaticLoader.
func TestStatic(t *testing.T) {
	root := tempDir(t)
	writeFiles(t, root, map[string]string{
		"starlark.json": `{"version": 1, "packages": [{"root": ".", "labels": {"@t": "types"}, "predeclared": [{"files": "**/*.star", "interface": "env.stari"}]}]}`,
		"env.stari":     "def plant(name: str) -> int: ...\n",
		"types/t.stari": "type Kind = Literal[\"a\"]\n",
		"main.star":     "load(\"@t//t.stari\", \"Kind\")\n\nk: Kind = \"b\"\nn: int = plant(\"x\")\n",
	})
	file := filepath.Join(root, "starlark.json")
	errs, err := hosttest.CheckStatic(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := lines(errs); !strings.HasPrefix(got, "main.star:3: cannot assign type") || strings.Contains(got, "\n") {
		t.Errorf("CheckStatic: %s", got)
	}
	l, err := hosttest.StaticLoader(file)
	if err != nil {
		t.Fatal(err)
	}
	m, err := l.Load(filepath.Join(root, "main.star"))
	if err != nil || len(m.Errors()) != 1 {
		t.Errorf("StaticLoader: main.star: %v, %v", m, err)
	}
	if _, err := hosttest.CheckStatic(filepath.Join(root, "missing.json")); err == nil {
		t.Errorf("CheckStatic of a missing file: no error")
	}
}
