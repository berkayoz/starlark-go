// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package iface_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// hostLoader returns a loader for the made-up host of testdata/host,
// whose labels //x are relative to root, and other labels to the
// loading file. Its .star files have the predeclared environment
// declared by env.stari.
func hostLoader(t testing.TB, root string) *iface.Loader {
	l := &iface.Loader{
		Resolve: func(from, module string) (string, error) {
			if rest, ok := strings.CutPrefix(module, "//"); ok {
				return filepath.Join(root, rest), nil
			}
			if strings.HasPrefix(module, "@") {
				return "", fmt.Errorf("unknown repository in %s", module)
			}
			return filepath.Join(filepath.Dir(from), module), nil
		},
	}
	l.Env = func(name string) (*iface.Env, error) {
		if strings.HasSuffix(name, iface.Ext) {
			return nil, nil
		}
		m, err := l.Load(filepath.Join(root, "env.stari"))
		if err != nil {
			return nil, err
		}
		if err := m.Err(); err != nil {
			t.Errorf("env.stari: %v", err)
		}
		return iface.NewEnv(m), nil
	}
	return l
}

func mustLoad(t *testing.T, l *iface.Loader, name string) *iface.Module {
	t.Helper()
	m, err := l.Load(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range m.Errors() {
		t.Errorf("%s", err)
	}
	return m
}

func TestHostInterface(t *testing.T) {
	l := hostLoader(t, "testdata/host")
	m := mustLoad(t, l, "testdata/host/api.stari")

	if got, want := m.Doc, "The API of a made-up host: widgets, and their probes."; got != want {
		t.Errorf("module doc = %q, want %q", got, want)
	}
	if got, want := fmt.Sprint(m.Exports()), "[Amount DEFAULT_PORT HTTPGetAction HTTPGetActionDict Item ItemName Node Probe ProbeDict ProbeKind Quantity Weird Widget WidgetSpec make_probe]"; got != want {
		t.Errorf("exports = %s, want %s", got, want)
	}

	// Records.
	probe, ok := types.Nullary(m.ExportConstructor("Probe")).(*types.Record)
	if !ok {
		t.Fatalf("Probe is %v, not a record", m.ExportConstructor("Probe"))
	}
	if probe.Doc() != "Probe describes a health check." || probe.Position().Line != 10 {
		t.Errorf("Probe doc %q at %v", probe.Doc(), probe.Position())
	}
	for _, test := range []struct {
		field, read, assign, doc string
		required, readOnly       bool
		line                     int32
	}{
		{"name", "str", "str", "The name of the probe.", true, false, 13},
		{"initialDelaySeconds", "int | None", "int | None", "Seconds after the container starts before the probe runs.", false, false, 16},
		{"httpGet", "HTTPGetAction | None", "HTTPGetAction | HTTPGetActionDict | None", "The HTTP request to perform.", false, false, 20},
		{"kind", `Literal["exec", "http", "tcp"] | None`, `Literal["exec", "http", "tcp"] | None`, "", false, false, 25},
		{"uid", "str", "str", "The unique ID, assigned by the host.", false, true, 28},
	} {
		f := probe.FieldByName(test.field)
		if f == nil {
			t.Errorf("Probe has no field %s", test.field)
			continue
		}
		assign := f.Type
		if f.AssignType != nil {
			assign = f.AssignType
		}
		if got := fmt.Sprintf("%s|%s|%q|%t|%t|%d", f.Type, assign, f.Doc, f.Required, f.ReadOnly, f.Pos.Line); got !=
			fmt.Sprintf("%s|%s|%q|%t|%t|%d", test.read, test.assign, test.doc, test.required, test.readOnly, test.line) {
			t.Errorf("Probe.%s: got %s", test.field, got)
		}
	}
	describe := probe.FieldByName("describe")
	if describe == nil || !describe.Method {
		t.Fatalf("Probe.describe is not a method: %+v", describe)
	}
	if d, ok := describe.Type.(*types.DocumentedCallable); !ok || d.ParamDoc("verbose") != "Whether to describe it in detail." ||
		types.Signature(d) != "(verbose: [bool]) -> str" {
		t.Errorf("Probe.describe has type %v", describe.Type)
	}
	if !probe.Indexable() {
		t.Errorf("Probe is not indexable")
	}
	if got, want := types.Signature(probe.ConstructorType()), "(*, name: str, initialDelaySeconds: [int | None], httpGet: [HTTPGetAction | HTTPGetActionDict | None], kind: [Literal[\"exec\", \"http\", \"tcp\"] | None]) -> Probe"; got != want {
		t.Errorf("Probe constructor:\ngot  %s\nwant %s", got, want)
	}

	// Inheritance from a loaded record, and fields of later classes.
	widget := types.Nullary(m.ExportConstructor("Widget")).(*types.Record)
	if f := widget.FieldByName("labels"); f == nil || f.Doc != "The labels of the object." || f.Pos.Filename() != "testdata/host/common.stari" {
		t.Errorf("Widget.labels = %+v", f)
	}
	if got := widget.FieldByName("size").Type.String(); got != "int | str | None" {
		t.Errorf("Widget.size has type %s", got)
	}

	// Static methods and class methods are members of the class.
	if got := fmt.Sprint(widget.Class().FieldNames()); got != "[type named]" {
		t.Errorf("Widget class fields = %s", got)
	}
	if widget.FieldByName("type") != nil || widget.FieldByName("named") != nil {
		t.Errorf("Widget's class fields are also fields of its instances")
	}
	if strings.Contains(types.Signature(widget.ConstructorType()), "type") {
		t.Errorf("Widget's constructor %s has a class field as a parameter", types.Signature(widget.ConstructorType()))
	}
	typ := widget.ClassFieldByName("type")
	if d, ok := typ.Type.(*types.DocumentedCallable); !ok || d.ParamDoc("path") != "A path within a widget." ||
		types.Signature(d) != `(path: Literal["spec", "spec.items[]"]) -> Callable[..., Any]` || typ.Pos.Line != 68 ||
		widget.Class().FieldDoc("type") != typ.Doc || !strings.HasPrefix(typ.Doc, "Type returns") {
		t.Errorf("Widget.type = %+v (%s)", typ, types.Signature(typ.Type.(types.CallableType)))
	}
	if got := types.Signature(widget.ClassFieldByName("named").Type.(types.CallableType)); got != "(name: str) -> Widget" {
		t.Errorf("Widget.named has signature %s", got)
	}
	if got := widget.Class().FieldPosition("named"); got.Line != 76 {
		t.Errorf("Widget.named declared at %v", got)
	}

	// Operators are not fields.
	amount := types.Nullary(m.ExportConstructor("Amount")).(*types.Record)
	var ops []string
	for _, o := range amount.Operators() {
		ops = append(ops, fmt.Sprintf("%s(%v)->%v", o.Method(), o.Other, o.Result))
	}
	if got, want := strings.Join(ops, " "), "__add__(Amount)->Amount __sub__(Amount)->Amount __mul__(float | int)->Amount __mul__(Amount)->float __rmul__(float | int)->Amount __truediv__(float | int)->Amount __lt__(Amount)->bool __neg__(<nil>)->Amount"; got != want {
		t.Errorf("Amount operators:\ngot  %s\nwant %s", got, want)
	}
	if got := fmt.Sprint(amount.FieldNames()); got != "[unit]" {
		t.Errorf("Amount fields = %s", got)
	}

	// An explicit constructor.
	item := types.Nullary(m.ExportConstructor("Item")).(*types.Record)
	if got, want := types.Signature(item.ConstructorType()), "(name: str, *, color: [str]) -> Item"; got != want {
		t.Errorf("Item constructor = %s, want %s", got, want)
	}

	// A path type alias of a later class.
	if got := types.Nullary(m.ExportConstructor("ItemName")); got != types.Str {
		t.Errorf("ItemName = %v", got)
	}
	if got := types.DocOf(m.ExportConstructor("ProbeKind")); got != "The kind of a probe." {
		t.Errorf("ProbeKind doc = %q", got)
	}

	// Dict shapes.
	pd := types.Nullary(m.ExportConstructor("ProbeDict")).(*types.DictShape)
	if got := fmt.Sprint(pd.RequiredKeys(), pd.KeyNames()); got != "[name] [httpGet initialDelaySeconds kind name]" {
		t.Errorf("ProbeDict keys: %s", got)
	}
	weird := types.Nullary(m.ExportConstructor("Weird")).(*types.DictShape)
	if got := fmt.Sprint(weird.KeyNames(), weird.Key("a-b").Type, weird.Key("a-b").Pos); got != "[a-b c.d] int testdata/host/api.stari:59:29" {
		t.Errorf("Weird: %s", got)
	}

	// Cycles.
	node := types.Nullary(m.ExportConstructor("Node")).(*types.Record)
	if got := node.FieldByName("children").Type; got != types.List(node) {
		t.Errorf("Node.children has type %v", got)
	}

	// Functions and variables.
	mp, ok := m.ExportType("make_probe").(*types.DocumentedCallable)
	if !ok || mp.ParamDoc("probe") != "A probe to copy." || !strings.HasPrefix(mp.Doc(), "Make_probe makes a probe.") {
		t.Errorf("make_probe has type %v", m.ExportType("make_probe"))
	}
	if got := m.ExportPosition("make_probe"); got.Line != 95 {
		t.Errorf("make_probe declared at %v", got)
	}
	if m.ExportType("DEFAULT_PORT") != types.Int || m.ExportDoc("DEFAULT_PORT") != "The default port." {
		t.Errorf("DEFAULT_PORT: %v %q", m.ExportType("DEFAULT_PORT"), m.ExportDoc("DEFAULT_PORT"))
	}
	// A re-export of a loaded alias.
	if got := types.Nullary(m.ExportConstructor("Quantity")); got.String() != "int | str" {
		t.Errorf("Quantity = %v", got)
	}
}

// TestHostCheck checks Starlark files of the made-up host statically,
// against its interface files and predeclared environment.
func TestHostCheck(t *testing.T) {
	l := hostLoader(t, "testdata/host")
	mustLoad(t, l, "testdata/host/main.star")

	m, err := l.Load("testdata/host/bad.star")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, err := range m.Errors() {
		got = append(got, err.Error())
	}
	want := []string{
		`testdata/host/bad.star:1:43: module '//api' does not contain symbol 'Prob' (did you mean 'Probe'?)`,
		`testdata/host/bad.star:4:18: dict literal of type 'HTTPGetActionDict' has unknown key "pth" (did you mean "path"?)`,
		`testdata/host/bad.star:4:17: dict literal of type 'HTTPGetActionDict' is missing required key: "path"`,
		`testdata/host/bad.star:5:6: field 'uid' of 'p' of type 'Probe' is read-only`,
		`testdata/host/bad.star:6:13: 'p' of type 'Probe' does not have field 'nme' (did you mean 'name'?)`,
		`testdata/host/bad.star:8:20: in call to 'make_probe()', parameter 'kind' got value of type 'Literal["udp"]', want 'Literal["exec", "http", "tcp"]'`,
		`testdata/host/bad.star:9:30: dict literal of type 'ProbeDict' has unknown key "knd" (did you mean "kind"?)`,
		`testdata/host/bad.star:10:18: in call to 'emit()', parameter 'kind' got value of type 'Literal["widgets"]', want 'Literal["probe", "widget"]'`,
		`testdata/host/bad.star:11:7: 'Widget' of type 'type[Widget]' does not have field 'typ' (did you mean 'type'?)`,
		`testdata/host/bad.star:12:13: in call to 'Widget.type()', parameter 'path' got value of type 'Literal["status"]', want 'Literal["spec", "spec.items[]"]'`,
		`testdata/host/bad.star:13:14: 'Widget.named()' got unexpected keyword argument: cls`,
		`testdata/host/bad.star:15:10: in call to 'describe()', parameter 's' got value of type 'struct[{"name": int}]', want 'struct[{"name": str}, ...]'`,
		`testdata/host/bad.star:16:1: cannot assign type 'struct[{"text": str}]' to 't' of type 'struct[{"text": int}]'`,
		`testdata/host/bad.star:17:14: operator '+' cannot be applied to types 'Amount' and 'int'`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
