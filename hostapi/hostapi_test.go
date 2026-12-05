// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hostapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"go.starlark.net/syntax"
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
      "repoDefault": "lib.star",
      "predeclared": [
        {"files": "tests/**/*.star", "interface": "env/test.stari"},
        {"files": "**/*.star", "interface": "env/app.stari"}
      ],
      "dialect": {"checkUntypedCalls": true, "set": true}
    },
    {"name": "@dep", "root": "dep"}
  ]
}`

func TestParseDescription(t *testing.T) {
	d, err := ParseDescription("/w/starlark.json", []byte(example))
	if err != nil {
		t.Fatal(err)
	}
	app := d.Packages[0]
	// Paths are as written.
	if app.Root != "app" || app.Labels["@dep"] != "dep" || app.Labels["@host"] != "/abs/host" || app.Predeclared[0].Interface != "env/test.stari" {
		t.Errorf("paths changed: %+v", app)
	}
	if _, ok := app.Labels["//"]; ok {
		t.Errorf("// added to labels")
	}
	opts := app.Dialect.Options()
	if !opts.TypeSyntax || !opts.StaticTypeCheck || !opts.CheckUntypedCalls || !opts.Set || opts.While {
		t.Errorf("dialect = %+v", opts)
	}
	for _, test := range []struct{ data, want string }{
		{`{"version": 2, "packages": [{"root": "."}]}`, "unsupported version 2"},
		{`{"version": 1, "packages": []}`, "no packages"},
		{`{"version": 1}`, "no packages"},
		{`{"version": 1, "packages": [null]}`, "packages[0]: null"},
		{`{"version": 1, "packages": [{"root": "."}], "extra": 1}`, `unknown field "extra"`},
		{`{"version": 1, "packages": [{"root": "."}], "inputs": ["x"]}`, `unknown field "inputs"`},
		{`{"version": 1, "packages": [{"root": "."}], "command": ["x"]}`, `unknown field "command"`},
		{`{"version": 1, "packages": [{"root": "."}]} {}`, "unexpected data"},
		{`{"version": 1, "packages": [{"name": "x"}]}`, "packages[0]: missing root"},
		{`{"version": 1, "packages": [{"root": ".", "labels": {"dep": "x"}}]}`, `invalid label key "dep"`},
		{`{"version": 1, "packages": [{"root": ".", "labels": {"@a b": "x"}}]}`, `invalid label key "@a b"`},
		{`{"version": 1, "packages": [{"root": ".", "labels": {"@a": ""}}]}`, `empty directory`},
		{`{"version": 1, "packages": [{"root": ".", "predeclared": [{"files": "*.star"}]}]}`, "predeclared[0]: want files and interface"},
		{`{"version": 1, "packages": [{"root": ".", "predeclared": [{"files": "[", "interface": "x"}]}]}`, "invalid glob"},
		{`{"version": 1, "packages": [{"root": ".", "include": ["/abs/*.star"]}]}`, "include: invalid glob"},
		{`{"version": 1, "packages": [{"root": ".", "exclude": [""]}]}`, "exclude: invalid glob"},
		{`{"version": 1, "packages": [{"root": ".", "repoDefault": "../x.star"}]}`, "invalid repoDefault"},
		{`{"version": 1, "packages": [{"root": ".", "repoDefault": "a//b"}]}`, "invalid repoDefault"},
		{`{"version": 1, "packages": [{"root": ".", "repoDefault": "./x"}]}`, "invalid repoDefault"},
		{`{"version": 1, "packages": [{"root": ".", "repoDefault": "/abs.star"}]}`, "invalid repoDefault"},
	} {
		_, err := ParseDescription("/w/p.json", []byte(test.data))
		if err == nil || !strings.Contains(err.Error(), test.want) || !strings.HasPrefix(err.Error(), "/w/p.json: ") {
			t.Errorf("ParseDescription(%s) = %v, want error containing %q", test.data, err, test.want)
		}
	}
}

func TestDialect(t *testing.T) {
	var nilDialect *Dialect
	def := nilDialect.Options()
	if !def.TypeSyntax || !def.StaticTypeCheck || def.CheckUntypedCalls || def.Set {
		t.Errorf("default dialect = %+v", def)
	}
	if d := DialectOf(def); !reflect.DeepEqual(d, &Dialect{}) {
		t.Errorf("DialectOf(defaults) = %+v, want empty", d)
	}
	if DialectOf(nil) != nil {
		t.Errorf("DialectOf(nil) != nil")
	}
	opts := &syntax.FileOptions{Set: true, While: true, Recursion: true, TypeSyntax: false, StaticTypeCheck: true, CheckUntypedCalls: true}
	d := DialectOf(opts)
	if got := d.Options(); !reflect.DeepEqual(got, opts) {
		t.Errorf("DialectOf(opts).Options() = %+v, want %+v", got, opts)
	}
	data, _ := json.Marshal(d)
	if want := `{"set":true,"while":true,"recursion":true,"typeSyntax":false,"checkUntypedCalls":true}`; string(data) != want {
		t.Errorf("DialectOf(opts) = %s, want %s", data, want)
	}
}

func TestParseManifest(t *testing.T) {
	m, err := ParseManifest("/etc/piri.json", []byte(`{"version": 1, "name": "piri", "markers": ["piri.yaml"], "command": ["piri", "lsp-driver"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Path != "/etc/piri.json" || m.Name != "piri" || !reflect.DeepEqual(m.Command, []string{"piri", "lsp-driver"}) {
		t.Errorf("manifest = %+v", m)
	}
	abs := "/usr/bin/piri"
	if runtime.GOOS == "windows" {
		abs = `C:\\bin\\piri.exe`
	}
	if _, err := ParseManifest("m.json", []byte(`{"version": 1, "name": "a.b_c-1", "markers": ["A.yaml", "x"], "command": ["`+abs+`"]}`)); err != nil {
		t.Errorf("valid manifest: %v", err)
	}
	for _, test := range []struct{ data, want string }{
		{`{"version": 2, "name": "x", "markers": ["m"], "command": ["c"]}`, "unsupported version 2"},
		{`{"version": 1, "name": "", "markers": ["m"], "command": ["c"]}`, "invalid name"},
		{`{"version": 1, "name": "Piri", "markers": ["m"], "command": ["c"]}`, "invalid name"},
		{`{"version": 1, "name": "-x", "markers": ["m"], "command": ["c"]}`, "invalid name"},
		{`{"version": 1, "name": "a/b", "markers": ["m"], "command": ["c"]}`, "invalid name"},
		{`{"version": 1, "name": "x", "markers": [], "command": ["c"]}`, "no markers"},
		{`{"version": 1, "name": "x", "command": ["c"]}`, "no markers"},
		{`{"version": 1, "name": "x", "markers": ["a/m"], "command": ["c"]}`, "invalid marker"},
		{`{"version": 1, "name": "x", "markers": ["*.yaml"], "command": ["c"]}`, "invalid marker"},
		{`{"version": 1, "name": "x", "markers": [".."], "command": ["c"]}`, "invalid marker"},
		{`{"version": 1, "name": "x", "markers": [""], "command": ["c"]}`, "invalid marker"},
		{`{"version": 1, "name": "x", "markers": ["m"], "command": []}`, "missing command"},
		{`{"version": 1, "name": "x", "markers": ["m"], "command": [""]}`, "missing command"},
		{`{"version": 1, "name": "x", "markers": ["m"], "command": ["./bin/c"]}`, "invalid command"},
		{`{"version": 1, "name": "x", "markers": ["m"], "command": ["c"], "env": {}}`, `unknown field "env"`},
		{`{"version": 1, "name": "x", "markers": ["m"], "command": ["c"], "path": "p"}`, `unknown field "path"`},
		{`[]`, "cannot unmarshal"},
	} {
		_, err := ParseManifest("m.json", []byte(test.data))
		if err == nil || !strings.Contains(err.Error(), test.want) || !strings.HasPrefix(err.Error(), "m.json: ") {
			t.Errorf("ParseManifest(%s) = %v, want error containing %q", test.data, err, test.want)
		}
	}
}

func TestManifestDirs(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("XDG directories are Unix-only")
	}
	t.Setenv("STARLARK_HOSTS_PATH", "/one"+string(os.PathListSeparator)+string(os.PathListSeparator)+"/two")
	t.Setenv("HOME", "/home/u")
	t.Setenv("XDG_CONFIG_HOME", "/home/u/cfg")
	t.Setenv("XDG_CONFIG_DIRS", "/etc/a::/etc/b")
	got := ManifestDirs()
	want := []string{"/one", "/two", "/home/u/cfg/starlark/hosts", "/etc/a/starlark/hosts", "/etc/b/starlark/hosts"}
	if runtime.GOOS == "darwin" {
		want[2] = "/home/u/Library/Application Support/starlark/hosts"
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ManifestDirs = %q, want %q", got, want)
	}
	if dir, err := UserManifestDir(); err != nil || dir != want[2] {
		t.Errorf("UserManifestDir = %q, %v", dir, err)
	}

	// Defaults, and duplicates removed.
	t.Setenv("STARLARK_HOSTS_PATH", "/etc/xdg/starlark/hosts")
	t.Setenv("XDG_CONFIG_DIRS", "")
	got = ManifestDirs()
	want = []string{"/etc/xdg/starlark/hosts", want[2]}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ManifestDirs = %q, want %q", got, want)
	}
}

func TestLoadManifests(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	write := func(dir, name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := func(name, marker string) string {
		return `{"version": 1, "name": "` + name + `", "markers": ["` + marker + `"], "command": ["` + name + `"]}`
	}
	write(one, "b.json", manifest("b", "b1.yaml"))
	write(one, "a.json", manifest("a", "a1.yaml"))
	write(one, "bad.json", `{"version": 1}`)
	write(one, "notes.txt", "not a manifest")
	write(one, ".a.json.tmp123", "partial")
	write(two, "a.json", manifest("a", "a2.yaml"))     // shadowed by one/a.json
	write(two, "other.json", manifest("c", "c2.yaml")) // file name need not match
	write(two, "z.json", manifest("b", "b2.yaml"))     // shadowed by one/b.json
	missing := filepath.Join(one, "does-not-exist")
	ms, errs := LoadManifests([]string{missing, one, two})
	var got []string
	for _, m := range ms {
		got = append(got, m.Name+":"+m.Markers[0]+":"+filepath.Base(m.Path))
	}
	want := []string{"a:a1.yaml:a.json", "b:b1.yaml:b.json", "c:c2.yaml:other.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LoadManifests = %q, want %q", got, want)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "bad.json") || !strings.Contains(errs[0].Error(), "invalid name") {
		t.Errorf("errors = %v, want one for bad.json", errs)
	}
}

func TestWriteManifest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "hosts")
	m := &Manifest{Version: Version, Name: "piri", Markers: []string{"piri.yaml"}, Command: []string{"piri", "driver"}, Path: "ignored"}
	name, err := m.Write(dir)
	if err != nil {
		t.Fatal(err)
	}
	if name != filepath.Join(dir, "piri.json") {
		t.Errorf("Write returned %s", name)
	}
	ms, errs := LoadManifests([]string{dir})
	if len(errs) > 0 || len(ms) != 1 {
		t.Fatalf("LoadManifests = %v, %v", ms, errs)
	}
	m.Path = name
	if !reflect.DeepEqual(ms[0], m) {
		t.Errorf("read back %+v, want %+v", ms[0], m)
	}
	// Overwriting leaves no temporary files.
	m.Markers = []string{"piri.yaml", "piri.yml"}
	if _, err := m.Write(dir); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("directory has %d entries, want 1", len(entries))
	}
	if _, err := (&Manifest{Version: Version, Name: "x"}).Write(dir); err == nil {
		t.Errorf("Write of an invalid manifest succeeded")
	}
}

func TestServe(t *testing.T) {
	req := `{"version": 1, "root": "/w/proj", "marker": "piri.yaml", "interfaceVersions": [1, 2]}`
	var got *Request
	handle := func(ctx context.Context, r *Request) (*Response, error) {
		got = r
		return &Response{
			Packages:    []*Package{{Root: ".", Labels: map[string]string{"@piri": "/cache/piri/stubs"}}},
			Inputs:      []string{"piri.yaml", "../shared/**/*.star"},
			Diagnostics: []Diagnostic{{Line: 3, Message: "unknown key"}},
		}, nil
	}
	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(req), &out, handle); err != nil {
		t.Fatal(err)
	}
	want := &Request{Version: 1, Root: "/w/proj", Marker: "piri.yaml", InterfaceVersions: []int{1, 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("handle got %+v, want %+v", got, want)
	}
	resp, err := ParseResponse(out.Bytes())
	if err != nil {
		t.Fatalf("ParseResponse(%s): %v", out.String(), err)
	}
	if resp.Version != Version || resp.InterfaceVersion != InterfaceVersion || resp.Packages[0].Labels["@piri"] != "/cache/piri/stubs" ||
		len(resp.Inputs) != 2 || resp.Diagnostics[0].Message != "unknown key" {
		t.Errorf("round trip: %+v", resp)
	}

	// Errors write nothing.
	for _, test := range []struct {
		req    string
		handle func(context.Context, *Request) (*Response, error)
		want   string
	}{
		{`{"version": 2, "root": "/w", "marker": "m", "interfaceVersions": [1]}`, handle, "unsupported version 2"},
		{`{"version": 1, "root": "/w", "marker": "m", "interfaceVersions": [1], "x": 1}`, handle, `unknown field "x"`},
		{`{"version": 1, "marker": "m", "interfaceVersions": [1]}`, handle, "missing root"},
		{`not json`, handle, "invalid request"},
		{`{"version": 1, "root": "/w", "marker": "m", "interfaceVersions": [2, 3]}`, handle,
			"this host writes interface version 1, and the language server reads only versions [2 3]"},
		{`{"version": 1, "root": "/w", "marker": "m"}`, handle, "reads only versions []"},
		{req, func(context.Context, *Request) (*Response, error) { return nil, errors.New("piri.yaml: bad") }, "piri.yaml: bad"},
		{req, func(context.Context, *Request) (*Response, error) { return nil, nil }, "no response"},
		{req, func(context.Context, *Request) (*Response, error) { return &Response{}, nil }, "invalid response: no packages"},
		{req, func(context.Context, *Request) (*Response, error) {
			return &Response{Version: 3, Packages: []*Package{{Root: "."}}}, nil
		}, "unsupported version 3"},
	} {
		out.Reset()
		err := Serve(context.Background(), strings.NewReader(test.req), &out, test.handle)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("Serve(%s) = %v, want error containing %q", test.req, err, test.want)
		}
		if out.Len() > 0 {
			t.Errorf("Serve(%s) wrote %q after an error", test.req, out.String())
		}
	}
}

func TestParseResponse(t *testing.T) {
	ok := `{"version": 1, "interfaceVersion": 1, "packages": [{"root": "."}]`
	if _, err := ParseResponse([]byte(ok + `, "inputs": ["a/**/*.star", "../../x", "/abs/*.json"], "diagnostics": [{"message": "m", "severity": "warning", "file": "a", "line": 1, "col": 2}]}`)); err != nil {
		t.Errorf("valid response: %v", err)
	}
	for _, test := range []struct{ tail, want string }{
		{`, "inputs": ["a/../b"]}`, "invalid glob"},
		{`, "inputs": ["../"]}`, "invalid glob"},
		{`, "inputs": [""]}`, "invalid glob"},
		{`, "inputs": ["x/./y"]}`, "invalid glob"},
		{`, "diagnostics": [{"file": "x"}]}`, "missing message"},
		{`, "diagnostics": [{"message": "m", "severity": "fatal"}]}`, "invalid severity"},
		{`, "diagnostics": [{"message": "m", "line": -1}]}`, "negative position"},
		{`, "diagnostics": [{"message": "m", "col": 3}]}`, "column without line"},
		{`, "command": ["x"]}`, `unknown field "command"`},
	} {
		if _, err := ParseResponse([]byte(ok + test.tail)); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("ParseResponse(...%s) = %v, want error containing %q", test.tail, err, test.want)
		}
	}
	if _, err := ParseResponse([]byte(`{"version": 1, "packages": [{"root": "."}]}`)); err == nil || !strings.Contains(err.Error(), "missing interfaceVersion") {
		t.Errorf("response without interfaceVersion: %v", err)
	}
}

// TestSchemas checks that the JSON Schemas describe the same
// properties as the Go types, and that the definitions shared by the
// description and response schemas are the same.
func TestSchemas(t *testing.T) {
	load := func(name string) map[string]any {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if schema["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s: $schema = %v", name, schema["$schema"])
		}
		return schema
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
	desc := load("description.schema.json")
	resp := load("response.schema.json")
	manifest := load("manifest.schema.json")
	descDefs := desc["$defs"].(map[string]any)
	respDefs := resp["$defs"].(map[string]any)
	for _, test := range []struct {
		name   string
		schema any
		value  any
	}{
		{"description", desc, Description{}},
		{"description package", descDefs["package"], Package{}},
		{"description predeclared", descDefs["predeclared"], Predeclared{}},
		{"description dialect", descDefs["dialect"], Dialect{}},
		{"response", resp, Response{}},
		{"response package", respDefs["package"], Package{}},
		{"response predeclared", respDefs["predeclared"], Predeclared{}},
		{"response dialect", respDefs["dialect"], Dialect{}},
		{"response diagnostic", respDefs["diagnostic"], Diagnostic{}},
		{"manifest", manifest, Manifest{}},
	} {
		if got, want := props(test.schema), jsonNames(test.value); !reflect.DeepEqual(got, want) {
			t.Errorf("schema of %s (%T) has properties %v, want %v", test.name, test.value, got, want)
		}
	}
	for name, def := range descDefs {
		if !reflect.DeepEqual(def, respDefs[name]) {
			t.Errorf("$defs.%s differs between description.schema.json and response.schema.json", name)
		}
	}
	// The required properties are the fields without omitempty.
	required := func(m map[string]any) []string {
		var names []string
		for _, r := range m["required"].([]any) {
			names = append(names, r.(string))
		}
		sort.Strings(names)
		return names
	}
	requiredFields := func(v any) []string {
		var names []string
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")
			if tag[0] != "" && tag[0] != "-" && len(tag) == 1 {
				names = append(names, tag[0])
			}
		}
		sort.Strings(names)
		return names
	}
	for _, test := range []struct {
		name   string
		schema map[string]any
		value  any
	}{
		{"description", desc, Description{}},
		{"response", resp, Response{}},
		{"manifest", manifest, Manifest{}},
		{"package", descDefs["package"].(map[string]any), Package{}},
		{"predeclared", descDefs["predeclared"].(map[string]any), Predeclared{}},
		{"diagnostic", respDefs["diagnostic"].(map[string]any), Diagnostic{}},
	} {
		if got, want := required(test.schema), requiredFields(test.value); !reflect.DeepEqual(got, want) {
			t.Errorf("schema of %s requires %v, want %v", test.name, got, want)
		}
	}
}
