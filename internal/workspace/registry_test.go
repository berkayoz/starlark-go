// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/hostapi"
)

func writeTree(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		name = filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func manifest(name string, markers ...string) *hostapi.Manifest {
	return &hostapi.Manifest{Version: 1, Name: name, Markers: markers, Command: []string{"/bin/" + name}}
}

func TestRegistry(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	if _, err := manifest("piri", "piri.yaml").Write(d1); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest("garden", "garden.toml").Write(d1); err != nil {
		t.Fatal(err)
	}
	other := manifest("garden", "other")
	if _, err := other.Write(d2); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(d2, "bad.json"), []byte(`{"version": 1}`), 0o644)

	explicit := []*hostapi.Manifest{manifest("piri", "explicit.yaml"), {Version: 1, Name: "Bad"}}
	r := NewRegistry(explicit, []string{d1, d2, filepath.Join(d1, "missing")})
	var names []string
	for _, m := range r.Hosts {
		names = append(names, m.Name+":"+m.Markers[0])
	}
	if got, want := strings.Join(names, " "), "piri:explicit.yaml garden:garden.toml"; got != want {
		t.Errorf("hosts = %s, want %s", got, want)
	}
	if r.Host("garden").Path != filepath.Join(d1, "garden.json") || r.Host("piri").Path != "" || r.Host("nope") != nil {
		t.Errorf("Host is wrong")
	}
	if len(r.Errors) != 2 || !strings.Contains(r.Errors[0].Error(), `host "Bad": invalid name`) || !strings.Contains(r.Errors[1].Error(), "bad.json") {
		t.Errorf("errors = %v", r.Errors)
	}
	if got := strings.Join(r.Markers(), " "); got != "explicit.yaml garden.toml" {
		t.Errorf("markers = %s", got)
	}
	if !r.IsMarker("garden.toml") || r.IsMarker("piri.yaml") {
		t.Errorf("IsMarker is wrong")
	}
	var nilReg *Registry
	if nilReg.Host("x") != nil || nilReg.Markers() != nil || nilReg.Find("/", func(string) bool { return false }).Kind != KindDefault {
		t.Errorf("nil registry is not empty")
	}

	// LoadRegistry uses the manifest directories of the environment.
	t.Setenv("STARLARK_HOSTS_PATH", d2)
	if r := LoadRegistry(nil); r.Host("garden") == nil || r.Host("garden").Markers[0] != "other" || r.Dirs[0] != d2 {
		t.Errorf("LoadRegistry: %+v", r)
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir,
		"a/piri.yaml", "a/b/c/x.star", // a host marker above
		"s/starlark.json", "s/piri.yaml", "s/x.star", // static wins at the same level
		"s/t/piri.yaml",                                    // the nearest wins
		"n/piri.yaml", "n/m/starlark.json", "n/m/k/x.star", // the nearest wins
		"two/garden.toml", "two/piri.yaml", // two hosts: the earlier wins
		"alt/Piri.yml", // a host's second marker
	)
	r := &Registry{Hosts: []*hostapi.Manifest{manifest("piri", "piri.yaml", "Piri.yml"), manifest("garden", "garden.toml")}}
	for _, test := range []struct {
		dir, kind, file, host, ignored string
	}{
		{"a/b/c", "host", "a/piri.yaml", "piri", ""},
		{"a", "host", "a/piri.yaml", "piri", ""},
		{"s", "static", "s/starlark.json", "", ""},
		{"s/t", "host", "s/t/piri.yaml", "piri", ""},
		{"n/m/k", "static", "n/m/starlark.json", "", ""},
		{"two", "host", "two/piri.yaml", "piri", "two/garden.toml"},
		{"alt", "host", "alt/Piri.yml", "piri", ""},
	} {
		loc := r.Find(filepath.Join(dir, test.dir), nil)
		var ignored []string
		for _, ig := range loc.Ignored {
			rel, _ := filepath.Rel(dir, ig.File)
			ignored = append(ignored, filepath.ToSlash(rel))
		}
		rel, _ := filepath.Rel(dir, loc.File)
		host := ""
		if loc.Host != nil {
			host = loc.Host.Name
		}
		if loc.Kind.String() != test.kind || filepath.ToSlash(rel) != test.file || host != test.host || strings.Join(ignored, " ") != test.ignored ||
			loc.Root != filepath.Dir(loc.File) {
			t.Errorf("Find(%s) = %s %s %s ignoring %v, want %s %s %s ignoring %s", test.dir, loc.Kind, rel, host, ignored, test.kind, test.file, test.host, test.ignored)
		}
	}
	loc := r.Find(filepath.Join(dir, "two"), nil)
	if msg := loc.Conflict(); !strings.Contains(msg, "host piri (marker piri.yaml), which takes precedence over garden.toml (host garden); ignoring it") {
		t.Errorf("conflict = %q", msg)
	}
	if loc.Marker() != "piri.yaml" {
		t.Errorf("Marker = %q", loc.Marker())
	}
	// Garden first: garden wins.
	r2 := &Registry{Hosts: []*hostapi.Manifest{r.Hosts[1], r.Hosts[0]}}
	if loc := r2.Find(filepath.Join(dir, "two"), nil); loc.Host.Name != "garden" {
		t.Errorf("garden first: %s", loc.Host.Name)
	}
	// Nothing found.
	if loc := r.Find(filepath.Join(dir, "n", "m", "k"), func(string) bool { return false }); loc.Kind != KindDefault || loc.Root != filepath.Join(dir, "n", "m", "k") || loc.File != "" {
		t.Errorf("default = %+v", loc)
	}
}
