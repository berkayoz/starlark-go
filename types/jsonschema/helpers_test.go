// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"go.starlark.net/types"
	"go.starlark.net/types/iface"
	"go.starlark.net/types/jsonschema"
)

// A fixture is a generated module, loaded.
type fixture struct {
	t   *testing.T
	gen *jsonschema.Module
	mod *iface.Module
}

// generate maps the exports (name => JSON pointer, with an optional
// "#patch" suffix holding a merge patch) of a schema document, and
// loads the result. Labels in loads resolve to the stub files, by
// label.
func generate(t *testing.T, dialect jsonschema.Dialect, doc string, exports map[string]string, opts *jsonschema.Options, stubs map[string]string) *fixture {
	t.Helper()
	src, err := jsonschema.Load("schema.yaml", []byte(doc), dialect)
	if err != nil {
		t.Fatal(err)
	}
	refs := make(map[string]jsonschema.Ref)
	for name, ptr := range exports {
		ptr, patch, _ := strings.Cut(ptr, "#patch")
		r := jsonschema.Ref{Source: src, Pointer: ptr}
		if patch != "" {
			r.Patch = []byte(patch)
		}
		refs[name] = r
	}
	if opts == nil {
		opts = new(jsonschema.Options)
	}
	gen, err := jsonschema.Generate(refs, opts)
	if err != nil {
		t.Fatal(err)
	}
	return load(t, gen, stubs)
}

func load(t *testing.T, gen *jsonschema.Module, stubs map[string]string) *fixture {
	t.Helper()
	l := &iface.Loader{
		Resolve: func(from, module string) (string, error) { return module + ".stari", nil },
		ReadFile: func(name string) ([]byte, error) {
			if s, ok := stubs[strings.TrimSuffix(name, ".stari")]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		},
	}
	mod, err := gen.Load(l)
	if err != nil {
		t.Fatalf("%v\n%s", err, numbered(gen.Source))
	}
	return &fixture{t, gen, mod}
}

func numbered(src []byte) string {
	var b strings.Builder
	for i, line := range strings.Split(string(src), "\n") {
		fmt.Fprintf(&b, "%3d  %s\n", i+1, line)
	}
	return b.String()
}

func (f *fixture) source() string { return numbered(f.gen.Source) }

// record returns the record of the named export.
func (f *fixture) record(name string) *types.Record {
	f.t.Helper()
	r, ok := types.Nullary(f.mod.ExportConstructor(name)).(*types.Record)
	if !ok {
		f.t.Fatalf("%s is %v, not a record\n%s", name, f.mod.ExportConstructor(name), f.source())
	}
	return r
}

// shape returns the dict shape of the named export.
func (f *fixture) shape(name string) *types.DictShape {
	f.t.Helper()
	s, ok := types.Nullary(f.mod.ExportConstructor(name)).(*types.DictShape)
	if !ok {
		f.t.Fatalf("%s is %v, not a dict shape\n%s", name, f.mod.ExportConstructor(name), f.source())
	}
	return s
}

// alias returns the type denoted by the named alias.
func (f *fixture) alias(name string) string {
	f.t.Helper()
	c := f.mod.ExportConstructor(name)
	if c == nil {
		f.t.Fatalf("no export %s\n%s", name, f.source())
	}
	if t, ok := types.AliasType(c); ok {
		return t.String()
	}
	return types.Nullary(c).String()
}

// field describes a field of a record: "read; assign" (with "ro" for
// read-only), plus " (required)".
func (f *fixture) field(rec, name string) string {
	f.t.Helper()
	r := f.record(rec)
	fd := r.FieldByName(name)
	if fd == nil {
		f.t.Fatalf("%s has no field %s\n%s", rec, name, f.source())
	}
	s := fd.Type.String() + "; "
	switch {
	case fd.ReadOnly:
		s += "ro"
	case fd.AssignType != nil:
		s += fd.AssignType.String()
	default:
		s += fd.Type.String()
	}
	if fd.Required {
		s += " (required)"
	}
	return s
}

// key describes a key of a dict shape: its type, plus " (required)".
func (f *fixture) key(shape, name string) string {
	f.t.Helper()
	k := f.shape(shape).Key(name)
	if k == nil {
		f.t.Fatalf("%s has no key %s\n%s", shape, name, f.source())
	}
	s := k.Type.String()
	if k.Required {
		s += " (required)"
	}
	return s
}

func (f *fixture) want(what, got, want string) {
	f.t.Helper()
	if got != want {
		f.t.Errorf("%s = %s, want %s\n%s", what, got, want, f.source())
	}
}
