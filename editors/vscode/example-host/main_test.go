// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/hostapi"
	"go.starlark.net/hostapi/hosttest"
	"go.starlark.net/types/stubgen"
)

// TestDriver runs the driver in process on the sample project, and
// checks that the interface files it writes declare the Go types and
// that the project's files check against them.
func TestDriver(t *testing.T) {
	cache := t.TempDir()
	req, err := hosttest.Request("project", marker)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := driver(cache)(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Diagnostics) != 0 {
		t.Errorf("diagnostics: %v", resp.Diagnostics)
	}
	dir := resp.Packages[0].Labels["@garden"]
	if !strings.HasPrefix(dir, cache) {
		t.Errorf("interface files in %s, not in the cache %s", dir, cache)
	}

	// The interface files declare the Go types.
	l, err := hosttest.Loader(req, resp)
	if err != nil {
		t.Fatal(err)
	}
	kindsMod, envMod := modules([]string{"tomato", "basil", "mint"})
	for name, want := range map[string]*stubgen.Module{"kinds.stari": kindsMod, "env.stari": envMod} {
		m, err := l.Load(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if errs := m.Errors(); len(errs) > 0 {
			t.Errorf("%s: %v", name, errs)
		}
		for _, d := range stubgen.CompareModule(want, m) {
			t.Errorf("%s: %s", name, d)
		}
	}

	// The sample project checks.
	errs, err := hosttest.Check(req, resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range errs {
		t.Errorf("%s", e)
	}

	// A mistake in a file of the project.
	bad := t.TempDir()
	os.WriteFile(filepath.Join(bad, marker), []byte(`{"kinds": ["tomato"]}`), 0o644)
	os.WriteFile(filepath.Join(bad, "main.star"), []byte("p: Plant = plant(\"b1\", \"basil\")\n"), 0o644)
	req2, _ := hosttest.Request(bad, marker)
	resp2, err := driver(cache)(context.Background(), req2)
	if err != nil {
		t.Fatal(err)
	}
	errs, err = hosttest.Check(req2, resp2)
	if err != nil || len(errs) != 1 || !strings.Contains(errs[0].Msg, `'Literal["basil"]'`) {
		t.Errorf("check of a bad call: %v, %v", errs, err)
	}

	// An invalid marker fails, and an empty one is a warning.
	os.WriteFile(filepath.Join(bad, marker), []byte(`{"kind": []}`), 0o644)
	if _, err := driver(cache)(context.Background(), req2); err == nil || !strings.Contains(err.Error(), `unknown field "kind"`) {
		t.Errorf("invalid marker: %v", err)
	}
	os.WriteFile(filepath.Join(bad, marker), []byte(`{}`), 0o644)
	resp2, err = driver(cache)(context.Background(), req2)
	if err != nil || len(resp2.Diagnostics) != 1 || resp2.Diagnostics[0].Severity != "warning" {
		t.Errorf("empty marker: %v, %v", resp2, err)
	}
}

// TestInstall checks the manifest that install writes.
func TestInstall(t *testing.T) {
	dir := t.TempDir()
	if err := install(true, dir); err != nil {
		t.Fatal(err)
	}
	ms, errs := hostapi.LoadManifests([]string{dir})
	if len(errs) > 0 || len(ms) != 1 {
		t.Fatalf("manifests: %v, %v", ms, errs)
	}
	exe, _ := os.Executable()
	if m := ms[0]; m.Name != hostName || fmt.Sprint(m.Markers) != "["+marker+"]" || fmt.Sprint(m.Command) != fmt.Sprint([]string{exe, "driver"}) {
		t.Errorf("manifest = %+v", m)
	}
	if err := install(false, dir); err != nil {
		t.Fatal(err)
	}
	if ms, _ := hostapi.LoadManifests([]string{dir}); len(ms) != 0 {
		t.Errorf("after uninstall: %v", ms)
	}
}
