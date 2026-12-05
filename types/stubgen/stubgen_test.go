// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stubgen_test

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
	"go.starlark.net/types/stubgen"
)

var update = flag.Bool("update", false, "update the golden files")

// A made-up host, with two modules: //meta.stari declares metadata
// types, and //api.stari the API, which uses them.
var (
	strOrNone = types.Union(types.Str, types.None)
	intOrNone = types.Union(types.Int, types.None)

	// //meta.stari
	metaT     = types.NewRecord("Meta")
	phaseT    = types.Literals("pending", "running", "done")
	labelsT   = types.Dict(types.Str, types.Str)
	condDictT = types.NewDictShape("ConditionDict")

	// //api.stari
	probeT     = types.NewRecord("Probe")
	probeDictT = types.NewDictShape("ProbeDict")
	httpGetT   = types.NewRecord("HTTPGetAction")
	httpDictT  = types.NewDictShape("HTTPGetActionDict")
	nodeT      = types.NewRecord("Node")
	itemT      = types.NewRecord("Item")
	weirdT     = types.NewDictShape("Weird")
	openT      = types.NewRecord("Open")
	openDictT  = types.NewDictShape("OpenDict")
	closedT    = types.NewDictShape("ClosedDict")
	labelsDict = types.NewDictShape("LabelsDict")
	amountT    = types.NewRecord("Amount")
	kindT      = types.Literals("http", "tcp", "exec")
	colorT     = func() types.Type {
		var values []string
		for i := range 200 {
			values = append(values, fmt.Sprintf("color%03d", i))
		}
		return types.Literals(values...)
	}()
)

func init() {
	metaT.SetDoc("Meta holds the metadata of an object.\n\nIt is common to all objects.").
		AddField(types.RecordField{Name: "name", Type: types.Str, Required: true, Doc: "The name."}).
		AddField(types.RecordField{Name: "labels", Type: labelsT, Doc: "The labels."}).
		AddField(types.RecordField{Name: "phase", Type: types.Union(phaseT, types.None), ReadOnly: true, Doc: "The phase, set by the host."})
	condDictT.SetDoc("A condition.").
		AddKey(types.ShapeKey{Name: "type", Type: types.Str, Required: true}).
		AddKey(types.ShapeKey{Name: "status", Type: types.Literals("True", "False", "Unknown"), Required: true}).
		AddKey(types.ShapeKey{Name: "reason", Type: strOrNone})

	httpGetT.SetDoc("HTTPGetAction describes an HTTP request.").
		AddField(types.RecordField{Name: "path", Type: types.Str, Required: true, Doc: "The path to request."}).
		AddField(types.RecordField{Name: "port", Type: intOrNone, Doc: "The port."})
	httpDictT.SetDoc("The dict form of HTTPGetAction.").
		AddKey(types.ShapeKey{Name: "path", Type: types.Str, Required: true, Doc: "The path to request."}).
		AddKey(types.ShapeKey{Name: "port", Type: intOrNone, Doc: "The port."})

	describe := types.Document(
		types.NewCallable([]string{"verbose", "indent"}, []types.Type{types.Bool, types.Int}, 0, 1, []bool{false, false}, nil, nil, types.Str),
		types.CallableDoc{Doc: "Describe describes the probe.", ParamDocs: map[string]string{"verbose": "Whether to say more.", "indent": "The indentation,\nin spaces."}})
	probeT.SetDoc("Probe describes a health check.").
		SetSupertypes(types.Mapping(types.Str, types.Any)).
		AddField(types.RecordField{Name: "meta", Type: metaT, Required: true, Doc: "The metadata."}).
		AddField(types.RecordField{Name: "initialDelaySeconds", Type: intOrNone, Doc: "Seconds after the container starts before the probe runs."}).
		AddField(types.RecordField{
			Name:       "httpGet",
			Type:       types.Union(httpGetT, types.None),
			AssignType: types.Union(httpGetT, httpDictT, types.None),
			Doc:        "The HTTP request to perform.",
		}).
		AddField(types.RecordField{Name: "kind", Type: types.Union(kindT, types.None)}).
		AddField(types.RecordField{Name: "color", Type: colorT}).
		AddField(types.RecordField{Name: "failure-threshold", Type: intOrNone, Doc: "A key that is not an identifier."}).
		AddField(types.RecordField{Name: "x-y", Type: types.Str, AssignType: types.Union(types.Str, types.Int)}).
		AddField(types.RecordField{Name: "z-z", Type: types.Int, ReadOnly: true}).
		AddField(types.RecordField{Name: "uid", Type: types.Str, ReadOnly: true, Doc: "Assigned by the host."}).
		AddField(types.RecordField{Name: "conditions", Type: types.List(condDictT)}).
		AddField(types.RecordField{Name: "describe", Type: describe, Method: true}).
		AddClassField(types.RecordField{Name: "type", Type: types.Document(
			types.NewCallable([]string{"path"}, []types.Type{types.Literals("meta", "httpGet")}, 0, 1, []bool{true}, nil, nil, types.AnyCallable),
			types.CallableDoc{Doc: "Type returns the constructor of the type at a path.", ParamDocs: map[string]string{"path": "A path within a probe."}})}).
		AddClassField(types.RecordField{Name: "named", Type: types.NewCallable([]string{"name"}, []types.Type{types.Str}, 0, 1, []bool{true}, nil, nil, probeT), Doc: "Named returns the probe of that name."})
	probeDictT.
		AddKey(types.ShapeKey{Name: "meta", Type: metaT, Required: true}).
		AddKey(types.ShapeKey{Name: "initialDelaySeconds", Type: intOrNone}).
		AddKey(types.ShapeKey{Name: "httpGet", Type: types.Union(httpGetT, httpDictT, types.None)}).
		AddKey(types.ShapeKey{Name: "kind", Type: types.Union(kindT, types.None)})

	nodeT.SetSupertypes(metaT).
		AddField(types.RecordField{Name: "children", Type: types.List(nodeT)}).
		AddField(types.RecordField{Name: "parent", Type: types.Union(nodeT, types.None)})
	itemT.AddField(types.RecordField{Name: "name", Type: types.Str, Required: true}).
		AddField(types.RecordField{Name: "tags", Type: types.Set(types.Str)}).
		SetConstructor(types.Document(
			types.NewCallable([]string{"name", "tags"}, []types.Type{types.Str, types.Collection(types.Str)}, 0, 1, []bool{true, false}, nil, nil, itemT),
			types.CallableDoc{Doc: "Creates an item.", ParamDocs: map[string]string{"name": "The name."}}))
	openT.SetDoc("Open accepts any other field.").
		AddField(types.RecordField{Name: "name", Type: types.Str, Required: true}).
		SetExtraFields(types.Any, types.Union(types.Str, types.Int))
	openDictT.AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		SetExtraItems(types.Any)
	closedT.AddKey(types.ShapeKey{Name: "name", Type: types.Str}).
		SetExtraItems(types.Never)
	labelsDict.AddKey(types.ShapeKey{Name: "app.name", Type: types.Str}).
		SetExtraItems(types.Str)
	num := types.Union(types.Int, types.Float)
	amountT.SetDoc("An Amount is a number with a unit.").
		AddField(types.RecordField{Name: "unit", Type: types.Str}).
		AddOperator(syntax.PLUS, amountT, amountT, false).
		AddOperator(syntax.STAR, num, amountT, false).
		AddOperator(syntax.STAR, amountT, types.Float, false).
		AddOperator(syntax.STAR, num, amountT, true).
		AddOperator(syntax.SLASHSLASH, types.Int, amountT, false).
		AddOperator(syntax.PERCENT, types.Int, amountT, false).
		AddOperator(syntax.LE, amountT, types.Bool, false).
		AddUnaryOperator(syntax.MINUS, amountT).
		AddUnaryOperator(syntax.PLUS, amountT)
	weirdT.SetDoc("Weird has keys that are not identifiers.").
		AddKey(types.ShapeKey{Name: "a-b", Type: types.Int}).
		AddKey(types.ShapeKey{Name: "c.d", Type: types.Str, Required: true})
}

// resolver maps the types of each module to it.
func resolver(self string) stubgen.Resolver {
	modules := map[types.Type][2]string{
		metaT:     {"//meta.stari", "Meta"},
		phaseT:    {"//meta.stari", "Phase"},
		labelsT:   {"//meta.stari", "Labels"},
		condDictT: {"//meta.stari", "ConditionDict"},
	}
	return func(t types.Type) (string, string, bool) {
		if m, ok := modules[t]; ok && m[0] != self {
			return m[0], m[1], true
		}
		return "", "", false
	}
}

var (
	metaModule = &stubgen.Module{
		Doc: "Metadata types.",
		Entries: []stubgen.Entry{
			{Name: "Phase", Kind: stubgen.TypeKind, Type: phaseT, Doc: "The phase of an object."},
			stubgen.TypeEntry("Labels", labelsT),
			stubgen.TypeEntry("Meta", metaT),
			stubgen.TypeEntry("ConditionDict", condDictT),
		},
		Resolve: resolver("//meta.stari"),
	}
	apiModule = &stubgen.Module{
		Doc: "The API of a made-up host.",
		Entries: []stubgen.Entry{
			{Name: "Kind", Kind: stubgen.TypeKind, Type: kindT, Doc: "The kind of a probe."},
			stubgen.TypeEntry("Probe", probeT),
			stubgen.TypeEntry("ProbeDict", probeDictT),
			stubgen.TypeEntry("HTTPGetAction", httpGetT),
			stubgen.TypeEntry("HTTPGetActionDict", httpDictT),
			stubgen.TypeEntry("Node", nodeT),
			stubgen.TypeEntry("Item", itemT),
			stubgen.TypeEntry("Weird", weirdT),
			stubgen.TypeEntry("Open", openT),
			stubgen.TypeEntry("OpenDict", openDictT),
			stubgen.TypeEntry("ClosedDict", closedT),
			stubgen.TypeEntry("LabelsDict", labelsDict),
			stubgen.TypeEntry("Amount", amountT),
			stubgen.TypeEntry("Meta", metaT), // a re-export
			stubgen.ValueEntry("make_probe", types.Document(
				types.NewCallable([]string{"src", "kind", "probe", "strict"},
					[]types.Type{types.Any, kindT, types.Union(probeT, probeDictT, types.None), types.Bool},
					1, 1, []bool{true, true, false, false}, types.Str, types.Int, probeT),
				types.CallableDoc{
					Name:      "make_probe",
					Doc:       "Make_probe makes a probe.",
					ParamDocs: map[string]string{"kind": "The kind of probe.", "probe": "A probe to copy."},
				})),
			stubgen.ValueEntry("on_change", types.SimpleCallable([]types.Type{probeT}, false, types.None)),
			{Name: "DEFAULT_PORT", Kind: stubgen.ValueKind, Type: types.Int, Doc: "The default port."},
			stubgen.ValueEntry("callback", types.Union(types.SimpleCallable([]types.Type{types.Str}, false, types.Bool), types.None)),
			stubgen.ValueEntry("pair", types.Tuple(types.Int, types.Union(phaseT, types.None))),
			stubgen.ValueEntry("Item", itemT.Class()), // declared by the entry of Item
			stubgen.ValueEntry("ProbeType", probeT.Class()),
			{Name: "struct", Kind: stubgen.ValueKind, Type: types.StructFunction, Doc: "The struct function."},
			stubgen.ValueEntry("config", types.Struct(map[string]types.Type{"name": types.Str, "port": intOrNone, "meta": types.PartialStruct(map[string]types.Type{"owner": types.Str})})),
			stubgen.ValueEntry("anything", types.AnyStruct),
			stubgen.ValueEntry("make_config", types.SimpleCallable([]types.Type{types.Str}, false, types.EmptyStruct)),
		},
		Resolve: resolver("//api.stari"),
	}
)

// write writes the module's interface file, comparing it with the
// golden file of the specified name.
func write(t *testing.T, m *stubgen.Module, golden string) string {
	t.Helper()
	data, err := stubgen.Write(m)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if again, _ := stubgen.Write(m); string(again) != string(data) {
		t.Errorf("Write is not deterministic")
	}
	file := "testdata/" + golden
	if *update {
		if err := os.WriteFile(file, data, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(want) {
		t.Errorf("Write: got\n%s\nwant (%s):\n%s", data, file, want)
	}
	return string(data)
}

// TestRoundTrip checks that Go types -> interface file -> loaded
// types yields equivalent types.
func TestRoundTrip(t *testing.T) {
	files := map[string]string{
		"meta.stari": write(t, metaModule, "meta.stari"),
		"api.stari":  write(t, apiModule, "api.stari"),
	}
	l := &iface.Loader{
		Resolve: func(from, module string) (string, error) { return strings.TrimPrefix(module, "//"), nil },
		ReadFile: func(name string) ([]byte, error) {
			if s, ok := files[name]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		},
		Strict: true,
	}
	for _, test := range []struct {
		name string
		m    *stubgen.Module
	}{
		{"meta.stari", metaModule},
		{"api.stari", apiModule},
	} {
		loaded, err := l.Load(test.name)
		if err != nil {
			t.Fatal(err)
		}
		if err := loaded.Err(); err != nil {
			for _, e := range loaded.Errors() {
				t.Errorf("%s", e)
			}
			continue
		}
		if loaded.Doc != test.m.Doc {
			t.Errorf("%s: module doc %q", test.name, loaded.Doc)
		}
		for _, d := range stubgen.CompareModule(test.m, loaded) {
			t.Errorf("%s: %s", test.name, d)
		}
	}
}

func TestCompare(t *testing.T) {
	// Each difference of a record is reported.
	other := types.NewRecord("HTTPGetAction").SetDoc("Different.").
		AddField(types.RecordField{Name: "path", Type: types.Str, Doc: "The path to request."}).
		AddField(types.RecordField{Name: "port", Type: types.Int, ReadOnly: true, Doc: "The port."}).
		AddField(types.RecordField{Name: "host", Type: types.Str}).
		AddClassField(types.RecordField{Name: "of", Type: types.SimpleCallable(nil, false, types.Str)})
	var got []string
	for _, d := range stubgen.Compare(httpGetT, other) {
		got = append(got, d.String())
	}
	want := []string{
		`HTTPGetAction: has doc "HTTPGetAction describes an HTTP request." in Go, but "Different." in the interface file`,
		`HTTPGetAction: has fields [path port] in Go, but [path port host] in the interface file`,
		`HTTPGetAction.path: is required in Go, but not in the interface file`,
		`HTTPGetAction.port: read type is int | None in Go, but int in the interface file`,
		`HTTPGetAction.port: is not read-only in Go, but in the interface file`,
		`HTTPGetAction.__init__: has signature (*, path: str, port: [int | None]) -> HTTPGetAction in Go, but (*, path: [str], host: [str]) -> HTTPGetAction in the interface file`,
		`HTTPGetAction: has static methods [] in Go, but [of] in the interface file`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Compare:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Extra fields and extra items.
	open2 := types.NewRecord("Open").SetDoc("Open accepts any other field.").
		AddField(types.RecordField{Name: "name", Type: types.Str, Required: true}).
		SetExtraFields(types.Any, nil)
	openDict2 := types.NewDictShape("OpenDict").
		AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true})
	got = nil
	for _, d := range append(stubgen.Compare(openT, open2), stubgen.Compare(openDictT, openDict2)...) {
		got = append(got, d.String())
	}
	want = []string{
		`Open.__init__: has signature (*, name: str, **kwargs: int | str) -> Open in Go, but (*, name: str) -> Open in the interface file`,
		`Open.__setattr__: has extra fields accepting type int | str in Go, but none in the interface file`,
		`OpenDict: has extra items of type Any in Go, but none in the interface file`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Compare:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Operators.
	amount2 := types.NewRecord("Amount").SetDoc("An Amount is a number with a unit.").
		AddField(types.RecordField{Name: "unit", Type: types.Str}).
		AddOperator(syntax.PLUS, amountT, amountT, false)
	got = nil
	for _, d := range stubgen.Compare(amount2, types.NewRecord("Amount").SetDoc("An Amount is a number with a unit.").
		AddField(types.RecordField{Name: "unit", Type: types.Str}).
		AddOperator(syntax.MINUS, amountT, amountT, false)) {
		got = append(got, d.String())
	}
	if want := "Amount: has operators [__add__(record Amount) -> record Amount] in Go, but [__sub__(record Amount) -> record Amount] in the interface file"; strings.Join(got, "\n") != want {
		t.Errorf("Compare operators:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}

	// Equivalent types, with unions in different orders.
	a := types.Union(probeT, types.Str, types.None)
	b := types.Union(types.None, types.NewRecord("Probe"), types.Str)
	if d := stubgen.Compare(a, b); d != nil {
		t.Errorf("Compare(%s, %s) = %v", a, b, d)
	}
	if d := stubgen.Compare(types.List(types.Int), types.List(types.Str)); len(d) != 1 {
		t.Errorf("Compare(list[int], list[str]) = %v", d)
	}
}

func TestWriteErrors(t *testing.T) {
	undeclared := types.NewRecord("Undeclared")
	r := types.NewRecord("R").AddField(types.RecordField{Name: "u", Type: undeclared})
	for _, test := range []struct {
		entry stubgen.Entry
		want  string
	}{
		{stubgen.ValueEntry("x", undeclared), "x: type Undeclared is not declared by this module, nor resolved to another"},
		{stubgen.TypeEntry("R", r), "R.u: type Undeclared is not declared"},
		{stubgen.ValueEntry("f", types.Union(types.NewCallable([]string{"a"}, nil, 0, 1, []bool{true}, nil, nil, types.Int), types.None)),
			"f: cannot express the callable type (a: Any) -> int in an annotation"},
		{stubgen.ValueEntry("f", types.NewCallable([]string{"a", "b"}, nil, 0, 2, []bool{false, true}, nil, nil, types.Int)),
			"f: cannot express a mandatory positional parameter (b) that follows an optional one"},
		{stubgen.ValueEntry("c", types.List(probeT.Class())), "c: cannot express the type type[Probe] in an annotation"},
		{stubgen.TypeEntry("Other", httpGetT), "Other: record HTTPGetAction is declared with a different name"},
	} {
		_, err := stubgen.Write(&stubgen.Module{Entries: []stubgen.Entry{test.entry}})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("Write(%s): got error %v, want %q", test.entry.Name, err, test.want)
		}
	}
}
