// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.starlark.net/hostapi"
)

const example = `{
  "version": 1,
  "packages": [
    {
      "name": "//",
      "root": "app",
      "include": ["**/*.star"],
      "exclude": ["vendor/**"],
      "labels": {"@dep": "dep", "@host": "/abs/host"},
      "predeclared": [
        {"files": "tests/**/*.star", "interface": "env/test.stari"},
        {"files": "**/*.star", "interface": "env/app.stari"}
      ],
      "dialect": {"checkUntypedCalls": true, "set": true}
    },
    {"name": "inner", "root": "app/inner"},
    {"name": "@dep", "root": "dep"}
  ]
}`

func parseExample(t *testing.T) *Project {
	p, err := ParseStatic("/w/starlark.json", []byte(example))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseStatic(t *testing.T) {
	p := parseExample(t)
	if p.Kind != KindStatic || p.Key != "/w/starlark.json" || p.File != "/w/starlark.json" || p.Root != "/w" || p.Host != "" {
		t.Errorf("project = %+v", p)
	}
	app := p.Packages[0]
	if app.Root != "/w/app" || app.Labels["//"] != "/w/app" || app.Labels["@dep"] != "/w/dep" || app.Labels["@host"] != "/abs/host" {
		t.Errorf("paths not made absolute: %+v", app)
	}
	if app.Predeclared[0].Interface != "/w/env/test.stari" {
		t.Errorf("interface not made absolute: %+v", app.Predeclared)
	}
	opts := app.Options()
	if !opts.TypeSyntax || !opts.StaticTypeCheck || !opts.CheckUntypedCalls || !opts.Set || opts.While {
		t.Errorf("dialect = %+v", opts)
	}
	def := p.Packages[1].Options()
	if !def.TypeSyntax || !def.StaticTypeCheck || def.CheckUntypedCalls {
		t.Errorf("default dialect = %+v", def)
	}
	if p.MatchWatch("/w/app/x.star") || len(p.WatchPatterns()) != 0 {
		t.Errorf("a static project has inputs")
	}
	// A package's name defaults to its root.
	q, err := ParseStatic("/w/starlark.json", []byte(`{"version": 1, "packages": [{"root": "a/b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if q.Packages[0].Name != "/w/a/b" {
		t.Errorf("default name = %q", q.Packages[0].Name)
	}
	// Errors are those of hostapi.ParseDescription, prefixed by the file name.
	for _, bad := range []string{
		`{"version": 2, "packages": [{"root": "."}]}`,
		`{"version": 1, "packages": []}`,
		`{"version": 1, "packages": [{"root": "."}], "extra": 1}`,
		`{"version": 1, "packages": [{"root": ".", "labels": {"dep": "x"}}]}`,
	} {
		if _, err := ParseStatic("/w/p.json", []byte(bad)); err == nil || !strings.HasPrefix(err.Error(), "/w/p.json: ") {
			t.Errorf("ParseStatic(%s) = %v", bad, err)
		}
	}
	if _, err := Static("/w/starlark.json", &hostapi.Description{Version: 1}); err == nil {
		t.Errorf("Static of an invalid description succeeded")
	}
}

func TestDefault(t *testing.T) {
	p := Default("/w/x")
	if p.Kind != KindDefault || p.Key != "default:/w/x" || p.File != "" || p.Root != "/w/x" || len(p.Packages) != 1 {
		t.Fatalf("Default = %+v", p)
	}
	pkg := p.Packages[0]
	if pkg.Name != "//" || pkg.Root != "/w/x" || pkg.Labels["//"] != "/w/x" || pkg.Interface("/w/x/a.star") != "" {
		t.Errorf("default package = %+v", pkg)
	}
	if got, _ := pkg.Resolve("/w/x/a.star", "//b/c.star"); got != "/w/x/b/c.star" {
		t.Errorf("Resolve = %q", got)
	}
}

func TestFindStatic(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"starlark.json", "a/b/x.star", "a/starlark.json/keep", "c/starlark.json", "c/d/x.star"} {
		name = filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, nil, 0o644)
	}
	for _, test := range []struct{ dir, want string }{
		{"a/b", "starlark.json"}, // a/starlark.json is a directory
		{"c/d", "c/starlark.json"},
		{"c", "c/starlark.json"},
		{".", "starlark.json"},
	} {
		if got := FindStatic(filepath.Join(dir, test.dir), nil); got != filepath.Join(dir, test.want) {
			t.Errorf("FindStatic(%s) = %s, want %s", test.dir, got, test.want)
		}
	}
	// A custom exists function, such as one that sees unsaved files.
	exists := func(name string) bool { return name == filepath.Join(dir, "a", "b", "starlark.json") }
	if got := FindStatic(filepath.Join(dir, "a", "b"), exists); got != filepath.Join(dir, "a", "b", "starlark.json") {
		t.Errorf("FindStatic with exists = %s", got)
	}
	if got := FindStatic(filepath.Join(dir, "a"), func(string) bool { return false }); got != "" {
		t.Errorf("FindStatic of nothing = %s", got)
	}
}

func TestHost(t *testing.T) {
	req := &hostapi.Request{Version: 1, Root: "/w/p", Marker: "piri.yaml", InterfaceVersions: []int{1}}
	resp := &hostapi.Response{
		Version:          1,
		InterfaceVersion: 1,
		Packages: []*hostapi.Package{{
			Root:        ".",
			Labels:      map[string]string{"@piri": "/cache/piri/v1", "@dep": "../dep"},
			Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: "/cache/piri/env.stari"}},
		}},
		Inputs:      []string{"piri.yaml", "../dep/**/*.yaml"},
		Diagnostics: []hostapi.Diagnostic{{Message: "in marker"}, {File: "sub/x.yaml", Line: 2, Message: "in x"}, {File: "/abs/y", Message: "abs"}},
	}
	p, err := Host("piri", req, resp)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != KindHost || p.Key != "host:piri:/w/p" || p.Root != "/w/p" || p.File != "/w/p/piri.yaml" || p.Host != "piri" {
		t.Errorf("project = %+v", p)
	}
	pkg := p.Packages[0]
	if pkg.Root != "/w/p" || pkg.Labels["@dep"] != "/w/dep" || pkg.Labels["@piri"] != "/cache/piri/v1" || pkg.Interface("/w/p/a.star") != "/cache/piri/env.stari" {
		t.Errorf("package = %+v", pkg)
	}
	var files []string
	for _, d := range p.Diagnostics {
		files = append(files, d.File)
	}
	if want := []string{"/w/p/piri.yaml", "/w/p/sub/x.yaml", "/abs/y"}; !reflect.DeepEqual(files, want) {
		t.Errorf("diagnostic files = %q, want %q", files, want)
	}
	if resp.Diagnostics[0].File != "" {
		t.Errorf("Host modified the response")
	}
	if !p.MatchWatch("/w/p/piri.yaml") || !p.MatchWatch("/w/dep/a/b.yaml") || p.MatchWatch("/w/p/sub/piri.yaml") {
		t.Errorf("MatchWatch is wrong")
	}
	resp.Version = 2
	if _, err := Host("piri", req, resp); err == nil || !strings.Contains(err.Error(), "host piri: invalid response") {
		t.Errorf("Host of an invalid response: %v", err)
	}
}

func TestPackageOf(t *testing.T) {
	p := parseExample(t)
	for _, test := range []struct{ file, want string }{
		{"/w/app/x.star", "//"},
		{"/w/app/inner/x.star", "inner"}, // innermost root
		{"/w/app/innerx/x.star", "//"},   // not a path prefix
		{"/w/dep/d.star", "@dep"},        // its own package
		{"/abs/host/v1/api.stari", "//"}, // a label directory of //
		{"/elsewhere/x.star", ""},
	} {
		pkg := p.PackageOf(test.file)
		got := ""
		if pkg != nil {
			got = pkg.Name
		}
		if got != test.want {
			t.Errorf("PackageOf(%s) = %q, want %q", test.file, got, test.want)
		}
	}
	// In a label directory, "//" is the label's directory.
	pkg := p.PackageOf("/abs/host/v1/api.stari")
	if got, _ := pkg.Resolve("/abs/host/v1/api.stari", "//common.stari"); got != "/abs/host/common.stari" {
		t.Errorf("label in a label directory resolves to %s", got)
	}
}

func TestResolve(t *testing.T) {
	p := parseExample(t).Packages[0]
	from := "/w/app/sub/main.star"
	for _, test := range []struct{ label, want string }{
		{"//lib/x.star", "/w/app/lib/x.star"},
		{"//lib:x.star", "/w/app/lib/x.star"},
		{"//:x.star", "/w/app/x.star"},
		{"//lib/x", "/w/app/lib/x"},
		{"@dep//d.star", "/w/dep/d.star"},
		{"@dep//pkg:d.star", "/w/dep/pkg/d.star"},
		{"@//lib/x.star", "/w/app/lib/x.star"},
		{":y.star", "/w/app/sub/y.star"},
		{"y.star", "/w/app/sub/y.star"},
		{"z/y.star", "/w/app/sub/z/y.star"},
		{"@nope//x.star", "error: unknown repository @nope"},
		{"@dep", "error: invalid label"},
		{"//../x.star", "error: invalid label"},
		{"//a//b.star", "error: invalid label"},
		{"//lib/", "error: invalid label"},
	} {
		got, err := p.Resolve(from, test.label)
		if err != nil {
			got = "error: " + err.Error()
		}
		if got != test.want && !(strings.HasPrefix(test.want, "error: ") && strings.HasPrefix(got, test.want)) {
			t.Errorf("Resolve(%q) = %q, want %q", test.label, got, test.want)
		}
	}
	if got := p.Label(from, "/w/dep/d.star"); got != "@dep//d.star" {
		t.Errorf("Label = %q", got)
	}
	if got := p.Label(from, "/w/app/lib/x.star"); got != "//lib/x.star" {
		t.Errorf("Label = %q", got)
	}
	if got := p.Repos(); !reflect.DeepEqual(got, []string{"//", "@dep", "@host"}) {
		t.Errorf("Repos = %q", got)
	}
}

func TestPredeclaredAndContains(t *testing.T) {
	app := parseExample(t).Packages[0]
	for _, test := range []struct{ file, want string }{
		{"/w/app/tests/a/b_test.star", "/w/env/test.stari"},
		{"/w/app/main.star", "/w/env/app.stari"},
		{"/w/app/x.stari", ""},
	} {
		if got := app.Interface(test.file); got != test.want {
			t.Errorf("Interface(%s) = %q, want %q", test.file, got, test.want)
		}
	}
	if !app.Contains("/w/app/a/b.star") || app.Contains("/w/app/vendor/x/y.star") || app.Contains("/w/app/x.txt") {
		t.Errorf("Contains is wrong")
	}
}

func TestMatch(t *testing.T) {
	for _, test := range []struct {
		pattern, name string
		want          bool
	}{
		{"**/*.star", "a.star", true},
		{"**/*.star", "a/b/c.star", true},
		{"**/*.star", "a/b/c.stari", false},
		{"tests/**/*.star", "tests/x.star", true},
		{"tests/**/*.star", "x/tests/x.star", false},
		{"*.star", "a/b.star", false},
		{"vendor/**", "vendor/a/b", true},
		{"a/?/c", "a/b/c", true},
	} {
		if got := Match(test.pattern, test.name); got != test.want {
			t.Errorf("Match(%q, %q) = %v", test.pattern, test.name, got)
		}
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.star", "b/c.star", "inner/d.star", ".hidden/e.star", "vendor/f.star", "g.txt"} {
		name = filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, nil, 0o644)
	}
	p, err := ParseStatic(filepath.Join(dir, hostapi.StaticFileName), []byte(`{"version": 1, "packages": [
		{"root": ".", "exclude": ["vendor/**"]}, {"root": "inner"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	files, err := p.Files()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, name := range files {
		rel, _ := filepath.Rel(dir, name)
		got = append(got, filepath.ToSlash(rel))
	}
	want := []string{"a.star", "b/c.star", "inner/d.star"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Files = %v, want %v", got, want)
	}
}

func TestRepoDefault(t *testing.T) {
	p, err := ParseStatic("/w/starlark.json", []byte(`{"version": 1, "packages": [
		{"root": "app", "labels": {"@redis": "deps/redis", "@lib": "deps/lib"}, "repoDefault": "lib.star"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	pkg := p.Packages[0]
	from := "/w/app/main.star"
	for _, test := range []struct{ label, want string }{
		{"@redis", "/w/deps/redis/lib.star"},
		{"@redis//x.star", "/w/deps/redis/x.star"},
		{"@nope", "error: unknown repository @nope"},
		{"@", "error: invalid label"},
		{"@a b", "error: invalid label"},
	} {
		got, err := pkg.Resolve(from, test.label)
		if err != nil {
			got = "error: " + err.Error()
		}
		if got != test.want && !(strings.HasPrefix(test.want, "error: ") && strings.HasPrefix(got, test.want)) {
			t.Errorf("Resolve(%q) = %q, want %q", test.label, got, test.want)
		}
	}
	for _, test := range []struct{ name, want string }{
		{"/w/deps/redis/lib.star", "@redis"},
		{"/w/deps/redis/lib.stari", "@redis//lib.stari"}, // (Label does not consult the file system)
		{"/w/deps/redis/x.star", "@redis//x.star"},
		{"/w/app/lib.star", "//lib.star"},
	} {
		if got := pkg.Label(from, test.name); got != test.want {
			t.Errorf("Label(%s) = %q, want %q", test.name, got, test.want)
		}
	}

	// Without repoDefault, @name is invalid, and never written.
	q := parseExample(t).Packages[0]
	if _, err := q.Resolve(from, "@dep"); err == nil || !strings.Contains(err.Error(), "want @name//path") {
		t.Errorf("Resolve(@dep) without repoDefault: %v", err)
	}
	if got := q.RepoLabel(from, "/w/dep/lib.star"); got != "" {
		t.Errorf("RepoLabel without repoDefault = %q", got)
	}
}

// TestWatchOutside checks the matching of input globs, which may name
// files outside the project root.
func TestWatchOutside(t *testing.T) {
	req := &hostapi.Request{Version: 1, Root: "/w/p", Marker: "m", InterfaceVersions: []int{1}}
	resp := &hostapi.Response{Version: 1, InterfaceVersion: 1,
		Packages: []*hostapi.Package{{Root: ".", Labels: map[string]string{"@dep": "../dep"}}},
		Inputs:   []string{"schema/*.star", "../dep/**/*.yaml", "../../top.txt", "/abs/cfg/*.json"},
	}
	p, err := Host("h", req, resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		want bool
	}{
		{"/w/p/schema/a.star", true},
		{"/w/p/other/a.star", false},
		{"/w/dep/x/s.yaml", true},
		{"/w/dep/s.yaml", true},
		{"/w/dep/s.star", false},
		{"/w/p/dep/s.yaml", false}, // not "../dep"
		{"/top.txt", true},
		{"/w/top.txt", false},
		{"/abs/cfg/a.json", true},
		{"/abs/cfg/sub/a.json", false},
	} {
		if got := p.MatchWatch(test.name); got != test.want {
			t.Errorf("MatchWatch(%s) = %t, want %t", test.name, got, test.want)
		}
	}
	var got []string
	for _, w := range p.WatchPatterns() {
		got = append(got, filepath.ToSlash(w.Base)+" "+w.Pattern)
	}
	want := []string{"/w/p/schema *.star", "/w/dep **/*.yaml", "/ top.txt", "/abs/cfg *.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("WatchPatterns = %q, want %q", got, want)
	}
	for _, bad := range []string{"../", "a/../b", "../x/./y", ""} {
		resp.Inputs = []string{bad}
		if _, err := Host("h", req, resp); err == nil || !strings.Contains(err.Error(), "invalid glob") {
			t.Errorf("input %q: got %v", bad, err)
		}
	}
}
