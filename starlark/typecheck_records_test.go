// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

// Tests of records, dict shapes, and literal types, in static checks
// that use the methods of the built-in types, and in dynamic checks.

import (
	"strings"
	"testing"

	"go.starlark.net/types"
)

// A typeName is a predeclared value that names a type: it may be used
// in type expressions, and has the given type as a value.
type typeName struct {
	ctor types.Constructor
	typ  types.Type
}

func (v typeName) String() string                     { return v.ctor.String() }
func (v typeName) Type() string                       { return "type" }
func (v typeName) Freeze()                            {}
func (v typeName) Truth() Bool                        { return True }
func (v typeName) Hash() (uint32, error)              { return hashString(v.ctor.String()), nil }
func (v typeName) TypeConstructor() types.Constructor { return v.ctor }
func (v typeName) StarlarkType() types.Type           { return v.typ }

var (
	recHTTPDict = types.NewDictShape("HTTPDict").
			AddKey(types.ShapeKey{Name: "path", Type: types.Str, Required: true}).
			AddKey(types.ShapeKey{Name: "port", Type: types.Union(types.Int, types.None)})
	recProbeDict = types.NewDictShape("ProbeDict").
			AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
			AddKey(types.ShapeKey{Name: "kind", Type: types.Literals("http", "tcp")}).
			AddKey(types.ShapeKey{Name: "http", Type: types.Union(recHTTPDict, types.None)})
	recCheckType = types.Document(
		types.NewCallable([]string{"p"}, []types.Type{recProbeDict}, 0, 1, []bool{true}, nil, nil, types.Str),
		types.CallableDoc{Name: "check", Doc: "Check checks a probe.", ParamDocs: map[string]string{"p": "The probe."}})
)

func recordsPredeclared() StringDict {
	return StringDict{
		"HTTPDict":  typeName{recHTTPDict, recHTTPDict.Class()},
		"ProbeDict": typeName{recProbeDict, recProbeDict.Class()},
		"check": NewTypedBuiltin("check", func(thread *Thread, b *Builtin, args Tuple, kwargs []Tuple) (Value, error) {
			return String("ok"), nil
		}, recCheckType),
	}
}

func TestRecordsStatic(t *testing.T) {
	predeclared := recordsPredeclared()
	for _, test := range []struct{ src, want string }{
		{`
def f(d: ProbeDict, xs: list[ProbeDict], k: Literal["a", "b"]) -> str:
    for key, v in d.items():
        pass
    xs.append({"name": "a", "kind": "tcp"})
    return d.get("name") or k.upper()
`, ""},
		{`
def f(xs: list[ProbeDict]) -> None:
    xs.append({"nme": "a"})
`, `dict literal of type 'ProbeDict' has unknown key "nme" (did you mean "name"?)`},
		{`
def f(d: ProbeDict) -> None:
    d.nmae()
`, `does not have field 'nmae'`},
		{`
x = check({"name": "a", "http": {"path": 1}})
`, `in dict literal of type 'HTTPDict', key "path" got value of type 'int', want 'str'`},
		{`
x = check(p = {"name": "a", "kind": "udp"})
`, `key "kind" got value of type 'Literal["udp"]', want 'Literal["http", "tcp"]'`},
	} {
		opts := staticOpts()
		opts.CheckUntypedCalls = true
		f, err := opts.Parse("test.star", test.src, 0)
		if err == nil {
			_, err = FileProgramEnv(f, predeclared)
		}
		got := ""
		if err != nil {
			got = err.Error()
		}
		if test.want == "" && got != "" || !strings.Contains(got, test.want) {
			t.Errorf("in %s:\ngot error %q, want %q", test.src, got, test.want)
		}
	}
}

func TestRecordsDynamic(t *testing.T) {
	ev := newDynEval(t)
	ev.globals = recordsPredeclared()
	ev.exec(`
def f(p: ProbeDict) -> str:
    return p["name"]

def g(k: Literal["a", "b"] | None) -> None:
    pass
`)
	ev.exec(`f({"name": "a"})`)
	ev.exec(`f({"name": "a", "kind": "http", "http": {"path": "/", "port": 80}})`)
	ev.exec(`f({"name": "a", "http": None})`)
	ev.exec(`g("a")`, `g(None)`)
	const want = "in call to f(), parameter 'p' got value of type 'dict[str, str]', want 'ProbeDict'"
	ev.assertExecThrows(want, `f({"name": "a", "nme": "b"})`)
	ev.assertExecThrows("in call to f(), parameter 'p' got value of type 'dict[str, int]', want 'ProbeDict'", `f({"port": 1})`)
	ev.assertExecThrows(want, `f({"name": "a", "kind": "udp"})`)
	ev.assertExecThrows("in call to f(), parameter 'p' got value of type 'dict[str, dict[str, str] | str]', want 'ProbeDict'",
		`f({"name": "a", "http": {"path": "/", "port": "x"}})`)
	ev.assertExecThrows("in call to g(), parameter 'k' got value of type 'str', want 'Literal[\"a\", \"b\"] | None'", `g("c")`)
}

func TestTypedBuiltinDocumented(t *testing.T) {
	b := recordsPredeclared()["check"].(*Builtin)
	d, ok := b.StarlarkType().(*types.DocumentedCallable)
	if !ok || d.Doc() != "Check checks a probe." || d.ParamDoc("p") != "The probe." {
		t.Errorf("StarlarkType of a documented built-in = %v", b.StarlarkType())
	}
	if !isInstance(b, types.SimpleCallable([]types.Type{recProbeDict}, false, types.Str)) {
		t.Errorf("documented built-in is not an instance of its signature")
	}
}

// Dict shapes nested within collections, for dynamic checks of
// nested values.
var (
	recBedDict = types.NewDictShape("BedDict").
			AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
			AddKey(types.ShapeKey{Name: "soil", Type: types.Literals("loam", "clay")})
	recPlantDict = types.NewDictShape("PlantDict").
			AddKey(types.ShapeKey{Name: "kind", Type: types.Str, Required: true}).
			AddKey(types.ShapeKey{Name: "beds", Type: types.List(recBedDict)}).
			AddKey(types.ShapeKey{Name: "byName", Type: types.Dict(types.Str, types.Union(recBedDict, types.None))})
)

func TestRecordsDynamicNested(t *testing.T) {
	ev := newDynEval(t)
	ev.globals = recordsPredeclared()
	ev.globals["BedDict"] = typeName{recBedDict, recBedDict.Class()}
	ev.globals["PlantDict"] = typeName{recPlantDict, recPlantDict.Class()}
	ev.exec(`
def ret(beds) -> PlantDict:
    return {"kind": "tomato", "beds": beds}

def arg(p: PlantDict, beds: list[BedDict], m: Mapping[str, Sequence[BedDict]] | None = None) -> int:
    return len(beds)

def tup(t: tuple[BedDict, int], h: tuple[BedDict, ...], s: Collection[Literal["a", "b"]]) -> None:
    pass

def dflt(beds: list[BedDict] = [{"name": "a"}], m: dict[str, list[BedDict]] = {"x": [{"name": "b", "soil": "clay"}]}) -> int:
    return len(beds)

def union(x: list[BedDict] | list[int] | str) -> None:
    pass
`)
	// Return values.
	ev.exec(`ret([{"name": "a"}])`)
	ev.exec(`ret([{"name": "a", "soil": "loam"}, {"name": "b"}])`)
	ev.exec(`ret([])`)
	ev.assertExecThrows("ret(): returns value of type 'dict[str, list[dict[str, str]] | str]', declares 'PlantDict'",
		`ret([{"name": "a", "soil": "sand"}])`)
	ev.assertExecThrows("ret(): returns value of type 'dict[str, list[dict[str, str]] | str]', declares 'PlantDict'",
		`ret([{"nme": "a"}])`)
	ev.assertExecThrows("ret(): returns value of type 'dict[str, list[int] | str]', declares 'PlantDict'", `ret([1])`)

	// Arguments.
	ev.exec(`arg({"kind": "k", "beds": [{"name": "a"}], "byName": {"a": {"name": "a"}, "b": None}}, [{"name": "x"}])`)
	ev.exec(`arg({"kind": "k"}, [], {"a": [{"name": "a"}], "b": ({"name": "b"},)})`)
	ev.assertExecThrows("in call to arg(), parameter 'beds' got value of type 'list[dict[str, int]]', want 'list[BedDict]'",
		`arg({"kind": "k"}, [{"name": 1}])`)
	ev.assertExecThrows("in call to arg(), parameter 'm' got value of type 'dict[str, list[dict[str, int]]]', want 'Mapping[str, Sequence[BedDict]] | None'",
		`arg({"kind": "k"}, [], {"a": [{"name": 1}]})`)
	ev.assertExecThrows("in call to arg(), parameter 'p' got value of type 'dict[str, dict[str, dict[str, str]] | str]', want 'PlantDict'",
		`arg({"kind": "k", "byName": {"a": {"x": "y"}}}, [])`)
	ev.exec(`tup(({"name": "a"}, 1), ({"name": "a"}, {"name": "b"}), ["a", "b"])`)
	ev.exec(`tup(({"name": "a"}, 1), (), set(["a"]))`)
	ev.assertExecThrows("in call to tup(), parameter 't' got value of type 'tuple[dict[str, str], int, int]', want 'tuple[BedDict, int]'",
		`tup(({"name": "a"}, 1, 2), (), [])`)
	ev.assertExecThrows(`in call to tup(), parameter 's' got value of type 'list[str]', want 'Collection[Literal["a", "b"]]'`,
		`tup(({"name": "a"}, 1), (), ["a", "c"])`)
	ev.exec(`union([{"name": "a"}])`, `union([1])`, `union("s")`)
	ev.assertExecThrows("in call to union(), parameter 'x' got value of type 'list[dict[str, str] | int]', want 'list[BedDict] | list[int] | str'",
		`union([{"name": "a"}, 1])`)

	// Default values (checked when the def statement executes).
	ev.exec(`dflt()`)
	ev.assertExecThrows("bad(): parameter 'beds' has default value of type 'list[dict[str, str]]', declares 'list[BedDict]'", `
def bad(beds: list[BedDict] = [{"nme": "a"}]) -> None:
    pass
`)

	// Frozen values (globals of an earlier chunk) are checked the same way.
	ev.exec(`frozen = [{"name": "a"}]`)
	ev.exec(`arg({"kind": "k", "beds": frozen}, frozen)`)
}

func TestRecordsDynamicExtraItems(t *testing.T) {
	ints := types.NewDictShape("IntsDict").
		AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		SetExtraItems(types.Int)
	closed := types.NewDictShape("ClosedDict").
		AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		SetExtraItems(types.Never)
	ev := newDynEval(t)
	ev.globals = StringDict{
		"IntsDict":   typeName{ints, ints.Class()},
		"ClosedDict": typeName{closed, closed.Class()},
	}
	ev.exec(`
def f(d: IntsDict) -> None:
    pass

def g(d: ClosedDict, ds: list[IntsDict] = []) -> None:
    pass
`)
	ev.exec(`f({"name": "a", "x": 1, "y": 2})`, `g({"name": "a"}, [{"name": "b", "z": 3}])`)
	ev.assertExecThrows("in call to f(), parameter 'd' got value of type 'dict[str, str]', want 'IntsDict'", `f({"name": "a", "x": "s"})`)
	ev.assertExecThrows("in call to g(), parameter 'd' got value of type 'dict[str, int | str]', want 'ClosedDict'", `g({"name": "a", "x": 1})`)
}
