// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

func TestRecordAPI(t *testing.T) {
	var names []string
	for _, f := range childRecT.Fields() {
		names = append(names, f.Name)
	}
	if got, want := strings.Join(names, " "), "label id"; got != want {
		t.Errorf("ChildRec fields = %s, want %s (own, then inherited)", got, want)
	}
	if f := childRecT.FieldByName("id"); f == nil || f.Type != types.Int || !f.Required {
		t.Errorf("ChildRec.id = %+v, want inherited required int", f)
	}
	if got, want := types.Signature(probeT.ConstructorType()),
		"(*, name: str, initialDelaySeconds: [int | None], httpGet: [HTTPGetAction | HTTPGetActionDict | None], kind: [Literal[\"exec\", \"http\", \"tcp\"] | None]) -> Probe"; got != want {
		t.Errorf("Probe constructor = %s, want %s", got, want)
	}
	if got := probeT.Class().String(); got != "type[Probe]" {
		t.Errorf("Probe class = %s", got)
	}
	if !probeT.Indexable() || httpGetT.Indexable() {
		t.Errorf("Indexable: Probe=%t HTTPGetAction=%t", probeT.Indexable(), httpGetT.Indexable())
	}
	if got := probeT.FieldNames(); slices.Contains(got, "failure-threshold") || !slices.Contains(got, "describe") {
		t.Errorf("Probe.FieldNames() = %v; want identifiers only, including methods", got)
	}
	if probeT.DictShape() != probeDictT {
		t.Errorf("Probe.DictShape() = %v", probeT.DictShape())
	}

	// docs and required flags (A5)
	if got := types.DocOf(probeT); got != "Probe describes a health check." {
		t.Errorf("DocOf(Probe) = %q", got)
	}
	if got := types.DocOf(probeT.Class()); got != "Probe describes a health check." {
		t.Errorf("DocOf(type[Probe]) = %q", got)
	}
	if got := types.FieldDocOf(probeT, "httpGet", nil); got != "The HTTP request to perform." {
		t.Errorf("FieldDocOf(Probe, httpGet) = %q", got)
	}
	if !types.IsRequired(probeT, "name") || types.IsRequired(probeT, "httpGet") {
		t.Errorf("IsRequired(Probe): wrong")
	}
	ctor := probeT.ConstructorType().(*types.DocumentedCallable)
	if ctor.Name() != "Probe" || ctor.ParamDoc("name") != "The name of the probe." {
		t.Errorf("constructor doc: name=%q param doc=%q", ctor.Name(), ctor.ParamDoc("name"))
	}

	// A record may not be modified once used.
	defer func() {
		if recover() == nil {
			t.Errorf("AddField after use did not panic")
		}
	}()
	probeT.AddField(types.RecordField{Name: "late", Type: types.Int})
}

func TestRecordPositions(t *testing.T) {
	file := "api.stari"
	pos := syntax.MakePosition(&file, 3, 1)
	fpos := syntax.MakePosition(&file, 4, 5)
	r := types.NewRecord("R").SetPosition(pos).
		AddField(types.RecordField{Name: "f", Type: types.Int, Pos: fpos})
	if types.PositionOf(r) != pos || r.FieldPosition("f") != fpos {
		t.Errorf("positions: %v %v", types.PositionOf(r), r.FieldPosition("f"))
	}
	if types.PositionOf(r.Class()) != pos {
		t.Errorf("class position: %v", types.PositionOf(r.Class()))
	}
}

func TestRecordExplicitConstructor(t *testing.T) {
	r := types.NewRecord("Pt")
	r.AddField(types.RecordField{Name: "x", Type: types.Int, Required: true})
	init := types.NewCallable([]string{"x"}, []types.Type{types.Int}, 0, 1, []bool{true}, nil, nil, r)
	r.SetConstructor(init)
	if r.ConstructorType() != types.CallableType(init) {
		t.Errorf("explicit constructor not used: %s", r.ConstructorType())
	}
}

func TestDocumentedCallable(t *testing.T) {
	c := types.NewCallable([]string{"x"}, []types.Type{types.Int}, 0, 1, []bool{true}, nil, nil, types.Str)
	d := types.Document(c, types.CallableDoc{Name: "f", Doc: "F does it.", ParamDocs: map[string]string{"x": "The x."}})
	if !types.AssignableFrom(c, d, nil) || !types.AssignableFrom(d, c, nil) {
		t.Errorf("documented callable not equivalent to its signature")
	}
	if d.String() != c.String() {
		t.Errorf("String = %s, want %s", d, c)
	}
	d2 := d.WithResultType(types.Int).(*types.DocumentedCallable)
	if d2.Doc() != "F does it." || d2.ResultType() != types.Int {
		t.Errorf("WithResultType lost the doc or result: %q %s", d2.Doc(), d2.ResultType())
	}
	var _ types.HasParamDocs = d
	if types.Document(d, types.CallableDoc{Name: "g"}).Callable() != types.CallableType(c) {
		t.Errorf("Document of a documented callable should wrap its signature")
	}
}

func TestLiteralTypes(t *testing.T) {
	if types.Literal("a") != types.Literal("a") {
		t.Errorf("literal types not interned")
	}
	for _, test := range []struct{ expr, want string }{
		{`Literal["b", "a"]`, `Literal["a", "b"]`},
		{`Literal["a"] | None`, `Literal["a"] | None`},
		{`Literal["a"] | int | Literal["b"]`, `int | Literal["a", "b"]`},
		{`Literal["a", Literal["b"]]`, `Literal["a", "b"]`},
		{`Literal`, `str`},
		{`list[Literal["x"]]`, `list[Literal["x"]]`},
	} {
		if got := mustParseType(t, test.expr).String(); got != test.want {
			t.Errorf("%s = %s, want %s", test.expr, got, test.want)
		}
	}
	if _, err := types.ParseType(`Literal[int]`, nil); err == nil || !strings.Contains(err.Error(), "expected a string literal") {
		t.Errorf("Literal[int]: got %v", err)
	}
	ab := mustParseType(t, `Literal["a", "b"]`)
	for _, test := range []struct {
		lhs, rhs types.Type
		want     bool
	}{
		{types.Str, types.Literal("a"), true},
		{types.Literal("a"), types.Str, false},
		{ab, types.Literal("a"), true},
		{ab, types.Literal("c"), false},
		{types.Literal("a"), ab, false},
		{types.Union(ab, types.None), ab, true},
		{types.Sequence(types.Str), types.List(ab), true}, // covariant
		{types.List(types.Str), types.List(ab), false},    // invariant
	} {
		if got := types.AssignableFrom(test.lhs, test.rhs, nil); got != test.want {
			t.Errorf("AssignableFrom(%s, %s) = %t, want %t", test.lhs, test.rhs, got, test.want)
		}
	}
	if got := types.WidenLiterals(types.Union(ab, types.None)); got != types.Union(types.Str, types.None) {
		t.Errorf("WidenLiterals = %s", got)
	}
	if got := types.LiteralValues(types.Union(ab, types.None)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("LiteralValues = %v", got)
	}
	data, err := types.EncodeType(types.Union(ab, types.None))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := types.DecodeType(data); err != nil || got != types.Union(ab, types.None) {
		t.Errorf("decode = %v, %v", got, err)
	}
}

// TestLargeLiteralUnion checks that unions of hundreds of literal
// types are handled quickly: the membership test of a union uses a
// map, so that checking such a union against another is linear.
func TestLargeLiteralUnion(t *testing.T) {
	var values []string
	for i := range 500 {
		values = append(values, fmt.Sprintf("v%d", i))
	}
	big := types.Literals(values...)
	half := types.Literals(values[:250]...)
	for range 1000 {
		if !types.AssignableFrom(big, half, nil) || types.AssignableFrom(half, big, nil) {
			t.Fatal("wrong assignability")
		}
	}
}

func BenchmarkLargeLiteralUnion(b *testing.B) {
	var values []string
	for i := range 500 {
		values = append(values, fmt.Sprintf("v%d", i))
	}
	big := types.Literals(values...)
	half := types.Literals(values[:250]...)
	for b.Loop() {
		types.AssignableFrom(big, half, nil)
	}
}

func TestPathType(t *testing.T) {
	for _, test := range []struct {
		t    types.Type
		path string
		want types.Type
	}{
		{probeT, "httpGet", httpGetT},
		{probeT, "httpGet.port", types.Int},
		{probeT, "failure-threshold", types.Int},
		{widgetT, "spec.items[]", itemT},
		{widgetT, "spec.items[].color", colorT},
		{widgetT, "spec.probes[].httpGet", httpGetT},
		{probeDictT, "httpGet", types.Union(httpGetT, httpGetDictT)},
		{probeDictT, "httpGet.path", types.Str},
		{nodeT, "children[].parent.children[]", nodeT},
		{weirdT, "a-b", types.Int},
		{types.List(types.List(itemT)), "", nil},
	} {
		got, err := types.PathType(test.t, test.path, nil)
		if test.want == nil {
			if err == nil {
				t.Errorf("PathType(%s, %q) succeeded unexpectedly", test.t, test.path)
			}
			continue
		}
		if err != nil {
			t.Errorf("PathType(%s, %q): %v", test.t, test.path, err)
		} else if got != test.want {
			t.Errorf("PathType(%s, %q) = %s, want %s", test.t, test.path, got, test.want)
		}
	}
	_, err := types.PathType(probeT, "describe", nil)
	if err == nil || !strings.Contains(err.Error(), `has no field "describe"`) {
		t.Errorf("a method is not a path: %v", err)
	}
}

func TestDictShapeAPI(t *testing.T) {
	if got := probeDictT.RequiredKeys(); !slices.Equal(got, []string{"name"}) {
		t.Errorf("RequiredKeys = %v", got)
	}
	if got := probeDictT.Class().ConstructorType(); types.Signature(got) !=
		`(*, name: str, initialDelaySeconds: [int | None], httpGet: [HTTPGetAction | HTTPGetActionDict | None], kind: [Literal["exec", "http", "tcp"] | None]) -> ProbeDict` {
		t.Errorf("ProbeDict constructor = %s", types.Signature(got))
	}
	// Weird's keys are not identifiers, so they are not parameters.
	if got := weirdT.Class().ConstructorType().NumNonResidualParams(); got != 0 {
		t.Errorf("Weird constructor has %d params", got)
	}
	anon := types.NewDictShape("").AddKey(types.ShapeKey{Name: "x", Type: types.Int})
	if got := anon.String(); got != `TypedDict({"x": int})` {
		t.Errorf("anonymous shape = %s", got)
	}
	for _, test := range []struct {
		lhs, rhs types.Type
		want     bool
	}{
		{treeDictT, otherTreeDictT, true},
		{otherTreeDictT, treeDictT, true},
		{treeDictT, looseTreeDictT, false},
		{types.Mapping(types.Str, types.Object), probeDictT, true},
		{types.Mapping(types.Str, types.Any), probeDictT, true},
		{types.Dict(types.Str, types.Any), probeDictT, false},
		{probeDictT, types.Dict(types.Str, types.Any), false},
		{types.Collection(types.Str), probeDictT, true},
		{types.List(treeDictT), types.List(otherTreeDictT), true},
	} {
		if got := types.AssignableFrom(test.lhs, test.rhs, nil); got != test.want {
			t.Errorf("AssignableFrom(%s, %s) = %t, want %t", test.lhs, test.rhs, got, test.want)
		}
	}
}

func TestExpectedTypes(t *testing.T) {
	h := newHarness(t)
	useRecordsModule(h)
	f, table := h.check(`
x: list[ProbeDict] = [{"name": "a", "httpGet": {"path": "/"}}]
`)
	if errs := table.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	var got []string
	syntax.Walk(f, func(n syntax.Node) bool {
		if e, ok := n.(syntax.Expr); ok {
			if want := table.ExpectedType(e); want != nil {
				got = append(got, fmt.Sprintf("%s: %s", strings.TrimSpace(exprText(e)), want))
			}
		}
		return true
	})
	want := []string{
		`[...]: list[ProbeDict]`,
		`{...}: ProbeDict`,
		`"a": str`,
		`{...}: HTTPGetAction | HTTPGetActionDict | None`,
		`"/": str`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("expected types:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// exprText returns a short description of e.
func exprText(e syntax.Expr) string {
	switch e := e.(type) {
	case *syntax.ListExpr:
		return "[...]"
	case *syntax.DictExpr:
		return "{...}"
	case *syntax.Literal:
		return e.Raw
	}
	return fmt.Sprintf("%T", e)
}

func TestRecordClassFields(t *testing.T) {
	file := "api.stari"
	pos := syntax.MakePosition(&file, 7, 9)
	typ := types.Document(
		types.NewCallable([]string{"path"}, []types.Type{types.Literals("spec", "spec.beds[]")}, 0, 1, []bool{true}, nil, nil, types.AnyCallable),
		types.CallableDoc{Name: "type", Doc: "Type returns a constructor."})
	base := types.NewRecord("Base").
		AddClassField(types.RecordField{Name: "named", Type: types.SimpleCallable([]types.Type{types.Str}, false, types.Any)})
	r := types.NewRecord("Garden").SetSupertypes(base).
		AddField(types.RecordField{Name: "spec", Type: types.Str}).
		AddClassField(types.RecordField{Name: "type", Type: typ, Pos: pos, Method: true, ReadOnly: true})
	cl := r.Class()
	if got := fmt.Sprint(cl.FieldNames()); got != "[type named]" {
		t.Errorf("class field names = %s (own, then inherited)", got)
	}
	if cl.Field("type", nil) != typ || cl.Field("spec", nil) != nil || types.Field(cl, "named", nil) == nil {
		t.Errorf("class fields: type=%v spec=%v", cl.Field("type", nil), cl.Field("spec", nil))
	}
	if r.FieldByName("type") != nil || slices.Contains(r.FieldNames(), "type") {
		t.Errorf("a class field is a field of instances")
	}
	if got := types.Signature(r.ConstructorType()); got != "(*, spec: [str]) -> Garden" {
		t.Errorf("constructor = %s", got)
	}
	if cl.FieldDoc("type") != "Type returns a constructor." || cl.FieldPosition("type") != pos {
		t.Errorf("class field doc %q, position %v", cl.FieldDoc("type"), cl.FieldPosition("type"))
	}
	if f := r.ClassFieldByName("type"); f.Method || f.ReadOnly || len(r.OwnClassFields()) != 1 {
		t.Errorf("class field = %+v", f)
	}
	defer func() {
		if recover() == nil {
			t.Errorf("AddClassField of a field's name did not panic")
		}
	}()
	types.NewRecord("R").AddField(types.RecordField{Name: "x", Type: types.Int}).
		AddClassField(types.RecordField{Name: "x", Type: types.Int})
}
