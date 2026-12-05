// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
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
  ],
  "rebuild": {"command": ["tool", "write"], "watch": ["**/tool.yaml", "schema.star"]}
}`

func parseExample(t *testing.T) *File {
	f, err := Parse("/w/starlark-project.json", []byte(example))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestParse(t *testing.T) {
	f := parseExample(t)
	app := f.Packages[0]
	if app.Root != "/w/app" || app.Labels["//"] != "/w/app" || app.Labels["@dep"] != "/w/dep" || app.Labels["@host"] != "/abs/host" {
		t.Errorf("paths not made absolute: %+v", app)
	}
	if f.Rebuild.Cwd != "/w" {
		t.Errorf("rebuild cwd = %q", f.Rebuild.Cwd)
	}
	opts := app.Options()
	if !opts.TypeSyntax || !opts.StaticTypeCheck || !opts.CheckUntypedCalls || !opts.Set || opts.While {
		t.Errorf("dialect = %+v", opts)
	}
	def := f.Packages[1].Options()
	if !def.TypeSyntax || !def.StaticTypeCheck || def.CheckUntypedCalls {
		t.Errorf("default dialect = %+v", def)
	}
	for _, bad := range []string{
		`{"version": 2, "packages": [{"root": "."}]}`,
		`{"version": 1, "packages": []}`,
		`{"version": 1, "packages": [{"root": "."}], "extra": 1}`,
		`{"version": 1, "packages": [{"root": ".", "labels": {"dep": "x"}}]}`,
		`{"version": 1, "packages": [{"root": ".", "predeclared": [{"files": "*.star"}]}]}`,
		`{"version": 1, "packages": [{"root": "."}], "rebuild": {"command": []}}`,
	} {
		if _, err := Parse("/w/p.json", []byte(bad)); err == nil {
			t.Errorf("Parse(%s) succeeded", bad)
		}
	}
}

func TestPackageOf(t *testing.T) {
	f := parseExample(t)
	for _, test := range []struct{ file, want string }{
		{"/w/app/x.star", "//"},
		{"/w/app/inner/x.star", "inner"}, // innermost root
		{"/w/app/innerx/x.star", "//"},   // not a path prefix
		{"/w/dep/d.star", "@dep"},        // its own package
		{"/abs/host/v1/api.stari", "//"}, // a label directory of //
		{"/elsewhere/x.star", ""},
	} {
		p := f.PackageOf(test.file)
		got := ""
		if p != nil {
			got = p.Name
		}
		if got != test.want {
			t.Errorf("PackageOf(%s) = %q, want %q", test.file, got, test.want)
		}
	}
	// In a label directory, "//" is the label's directory.
	p := f.PackageOf("/abs/host/v1/api.stari")
	if got, _ := p.Resolve("/abs/host/v1/api.stari", "//common.stari"); got != "/abs/host/common.stari" {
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
}

func TestPredeclaredAndContains(t *testing.T) {
	f := parseExample(t)
	app := f.Packages[0]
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
	if !f.MatchWatch("/w/a/b/tool.yaml") || !f.MatchWatch("/w/schema.star") || f.MatchWatch("/w/app/schema.star") {
		t.Errorf("MatchWatch is wrong")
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
	f, err := Parse(filepath.Join(dir, FileName), []byte(`{"version": 1, "packages": [
		{"root": ".", "exclude": ["vendor/**"]}, {"root": "inner"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	files, err := f.Files()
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

// TestSchema checks that the JSON Schema describes the same properties
// as the Go types.
func TestSchema(t *testing.T) {
	data, err := os.ReadFile("starlark-project.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	props := func(m any) []string {
		var names []string
		for k := range m.(map[string]any)["properties"].(map[string]any) {
			names = append(names, k)
		}
		sort.Strings(names)
		return names
	}
	jsonNames := func(v any) []string {
		var names []string
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
			if tag != "" && tag != "-" {
				names = append(names, tag)
			}
		}
		sort.Strings(names)
		return names
	}
	defs := schema["$defs"].(map[string]any)
	for _, test := range []struct {
		schema any
		value  any
	}{
		{schema, File{}},
		{defs["package"], Package{}},
		{defs["predeclared"], Predeclared{}},
		{defs["dialect"], Dialect{}},
		{defs["rebuild"], Rebuild{}},
	} {
		if got, want := props(test.schema), jsonNames(test.value); !reflect.DeepEqual(got, want) {
			t.Errorf("schema of %T has properties %v, want %v", test.value, got, want)
		}
	}
}

func TestRepoDefault(t *testing.T) {
	f, err := Parse("/w/starlark-project.json", []byte(`{"version": 1, "packages": [
		{"root": "app", "labels": {"@redis": "deps/redis", "@lib": "deps/lib"}, "repoDefault": "lib.star"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := f.Packages[0]
	from := "/w/app/main.star"
	for _, test := range []struct{ label, want string }{
		{"@redis", "/w/deps/redis/lib.star"},
		{"@redis//x.star", "/w/deps/redis/x.star"},
		{"@nope", "error: unknown repository @nope"},
		{"@", "error: invalid label"},
		{"@a b", "error: invalid label"},
	} {
		got, err := p.Resolve(from, test.label)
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
		if got := p.Label(from, test.name); got != test.want {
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

	for _, bad := range []string{"../x.star", "/abs.star", "a//b", "./x"} {
		_, err := Parse("/w/starlark-project.json", []byte(`{"version": 1, "packages": [{"root": ".", "repoDefault": "`+bad+`"}]}`))
		if err == nil || !strings.Contains(err.Error(), "invalid repoDefault") {
			t.Errorf("repoDefault %q: got %v", bad, err)
		}
	}
}

func TestWatchOutside(t *testing.T) {
	f, err := Parse("/w/p/starlark-project.json", []byte(`{"version": 1, "packages": [{"root": ".", "labels": {"@dep": "../dep"}}],
		"rebuild": {"command": ["x"], "watch": ["schema/*.star", "../dep/**/*.yaml", "../../top.txt", "/abs/cfg/*.json"]}}`))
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
		if got := f.MatchWatch(test.name); got != test.want {
			t.Errorf("MatchWatch(%s) = %t, want %t", test.name, got, test.want)
		}
	}
	var got []string
	for _, w := range f.WatchPatterns() {
		got = append(got, filepath.ToSlash(w.Base)+" "+w.Pattern)
	}
	want := []string{"/w/p/schema *.star", "/w/dep **/*.yaml", "/ top.txt", "/abs/cfg *.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("WatchPatterns = %q, want %q", got, want)
	}
	for _, bad := range []string{"../", "a/../b", "../x/./y", ""} {
		_, err := Parse("/w/p/starlark-project.json", []byte(`{"version": 1, "packages": [{"root": "."}], "rebuild": {"command": ["x"], "watch": ["`+bad+`"]}}`))
		if err == nil || !strings.Contains(err.Error(), "invalid glob") {
			t.Errorf("watch %q: got %v", bad, err)
		}
	}
}

func TestSchemaLabels(t *testing.T) {
	var pkgs []*Package
	if err := json.Unmarshal([]byte(`[{"root": "app", "labels": {"@lib": "lib", "@values": {"schema": "app/values"}}, "repoDefault": "lib.star"}]`), &pkgs); err != nil {
		t.Fatal(err)
	}
	f, err := New("/w", pkgs, []string{"tool.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	p := f.Packages[0]
	file := p.SchemaFile("@values")
	if filepath.Dir(file) != f.SchemaDir() || !strings.HasSuffix(file, ".stari") {
		t.Errorf("SchemaFile = %s", file)
	}
	if m, ok := f.SchemaModule(file); !ok || m != "app/values" {
		t.Errorf("SchemaModule(%s) = %q, %v", file, m, ok)
	}
	if got, err := p.Resolve("/w/app/x.star", "@values"); err != nil || got != file {
		t.Errorf("Resolve(@values) = %s, %v", got, err)
	}
	if _, err := p.Resolve("/w/app/x.star", "@values//x.star"); err == nil || !strings.Contains(err.Error(), "schema-backed") {
		t.Errorf("Resolve(@values//x.star): err = %v", err)
	}
	if got := p.Label("/w/app/x.star", file); got != "@values" {
		t.Errorf("Label = %s", got)
	}
	if got := strings.Join(p.Repos(), ","); got != "//,@lib" {
		t.Errorf("Repos = %s", got)
	}
	// JSON round trip.
	data, err := json.Marshal(pkgs[0])
	if err != nil {
		t.Fatal(err)
	}
	var back Package
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Schemas["@values"] != "app/values" || back.Labels["@lib"] != "/w/lib" {
		t.Errorf("round trip: %s", data)
	}
	for _, bad := range []string{
		`[{"root": ".", "labels": {"//": {"schema": "m"}}}]`,
		`[{"root": ".", "labels": {"@v": {"schema": ""}}}]`,
		`[{"root": ".", "labels": {"@v": 1}}]`,
	} {
		var pkgs []*Package
		err := json.Unmarshal([]byte(bad), &pkgs)
		if err == nil {
			_, err = New("/w", pkgs, nil)
		}
		if err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}

func TestOutside(t *testing.T) {
	var pkgs []*Package
	json.Unmarshal([]byte(`[{"root": "app", "labels": {"@host": "/host/v1"}, "predeclared": [{"files": "**", "interface": "/env/env.stari"}]}]`), &pkgs)
	f, err := New("/w", pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := f.Packages[0]
	if f.RootPackage("/host/v1/a.stari") != nil || f.LabelPackage("/host/v1/a.stari") != p {
		t.Errorf("RootPackage/LabelPackage of a label directory")
	}
	// In a label directory, "//" is the directory.
	if q := p.Outside("/host/v1/sub/a.stari"); q.Labels["//"] != "/host/v1" || q.Predeclared != nil || q.Labels["@host"] != "/host/v1" {
		t.Errorf("Outside(label directory) = %+v", q)
	}
	// Elsewhere, "//" is the file's directory.
	if q := p.Outside("/env/env.stari"); q.Labels["//"] != "/env" {
		t.Errorf("Outside(env) = %+v", q)
	}
}
