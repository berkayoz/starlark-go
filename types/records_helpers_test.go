// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

// A made-up application module of records, dict shapes, and literal
// types, for the tests of records_test.go and testdata/checker.star
// (option:records).

import (
	"fmt"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

var (
	strOrNone = types.Union(types.Str, types.None)
	intOrNone = types.Union(types.Int, types.None)

	// HTTPGetAction is a record; HTTPGetActionDict is its dict shape.
	httpGetT     = types.NewRecord("HTTPGetAction")
	httpGetDictT = types.NewDictShape("HTTPGetActionDict")

	// Probe is an indexable record whose field httpGet reads as
	// HTTPGetAction | None but also accepts an HTTPGetActionDict.
	probeT     = types.NewRecord("Probe")
	probeDictT = types.NewDictShape("ProbeDict")

	// Widget, WidgetSpec, and Item have nested fields, for paths.
	widgetT     = types.NewRecord("Widget")
	widgetSpecT = types.NewRecord("WidgetSpec")
	itemT       = types.NewRecord("Item")

	// Node refers to itself; Base and Derived (via Node) test inheritance.
	nodeT     = types.NewRecord("Node")
	baseRecT  = types.NewRecord("BaseRec")
	childRecT = types.NewRecord("ChildRec")

	// TreeDict and OtherTreeDict are distinct, structurally equal,
	// recursive dict shapes.
	treeDictT      = types.NewDictShape("TreeDict")
	otherTreeDictT = types.NewDictShape("OtherTreeDict")
	// LooseTreeDict differs from TreeDict in the required-ness of a key.
	looseTreeDictT = types.NewDictShape("LooseTreeDict")

	// Weird has keys that are not identifiers.
	weirdT = types.NewDictShape("Weird")

	// OpenObj is an indexable record with extra fields of any type
	// (like Python's __getattr__ and __setattr__); OpenObjDict is its
	// dict shape, with extra items of any type (PEP 728).
	// ReadExtra has read-only extra fields of type int.
	openObjT     = types.NewRecord("OpenObj")
	openObjDictT = types.NewDictShape("OpenObjDict")
	readExtraT   = types.NewRecord("ReadExtra")

	// IntsDict has extra items of type int; ClosedDict is closed;
	// NameDict is open (the default). All have a key name: str.
	intsDictT   = types.NewDictShape("IntsDict")
	closedDictT = types.NewDictShape("ClosedDict")
	nameDictT   = types.NewDictShape("NameDict")
	// IntsSubDict has IntsDict's keys, plus a non-required int key;
	// IntsReqDict, a required one.
	intsSubDictT = types.NewDictShape("IntsSubDict")
	intsReqDictT = types.NewDictShape("IntsReqDict")

	// Quantity is an amount with a unit, with arithmetic and
	// ordering operators.
	quantityT = types.NewRecord("Quantity")

	// ProbeKind is a small union of literals; Color a large one.
	probeKindT = types.Literals("http", "tcp", "exec")
	colorT     = func() types.Type {
		var values []string
		for i := range 300 {
			values = append(values, fmt.Sprintf("color%03d", i))
		}
		return types.Literals(values...)
	}()
)

func init() {
	httpGetT.SetDoc("HTTPGetAction describes an HTTP request.").
		AddField(types.RecordField{Name: "path", Type: types.Str, Required: true, Doc: "The path to request."}).
		AddField(types.RecordField{Name: "port", Type: intOrNone, Doc: "The port."}).
		SetDictShape(httpGetDictT)
	httpGetDictT.SetDoc("The dict form of HTTPGetAction.").
		AddKey(types.ShapeKey{Name: "path", Type: types.Str, Required: true, Doc: "The path to request."}).
		AddKey(types.ShapeKey{Name: "port", Type: intOrNone, Doc: "The port."})

	probeT.SetDoc("Probe describes a health check.").
		SetSupertypes(types.Mapping(types.Str, types.Any)).
		AddField(types.RecordField{Name: "name", Type: types.Str, Required: true, Doc: "The name of the probe."}).
		AddField(types.RecordField{Name: "initialDelaySeconds", Type: intOrNone, Doc: "Seconds after the container starts before the probe runs."}).
		AddField(types.RecordField{
			Name:       "httpGet",
			Type:       types.Union(httpGetT, types.None),
			AssignType: types.Union(httpGetT, httpGetDictT, types.None),
			Doc:        "The HTTP request to perform.",
		}).
		AddField(types.RecordField{Name: "kind", Type: types.Union(probeKindT, types.None)}).
		AddField(types.RecordField{Name: "failure-threshold", Type: intOrNone, Doc: "A key that is not an identifier."}).
		AddField(types.RecordField{Name: "uid", Type: types.Str, ReadOnly: true}).
		AddField(types.RecordField{
			Name:   "describe",
			Type:   types.NewCallable(nil, nil, 0, 0, nil, nil, nil, types.Str),
			Method: true,
		}).
		SetDictShape(probeDictT)
	probeDictT.
		AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		AddKey(types.ShapeKey{Name: "initialDelaySeconds", Type: intOrNone}).
		AddKey(types.ShapeKey{Name: "httpGet", Type: types.Union(httpGetT, httpGetDictT, types.None)}).
		AddKey(types.ShapeKey{Name: "kind", Type: types.Union(probeKindT, types.None)})

	widgetT.AddField(types.RecordField{Name: "spec", Type: types.Union(widgetSpecT, types.None)}).
		AddField(types.RecordField{Name: "labels", Type: types.Dict(types.Str, types.Str)})
	widgetSpecT.AddField(types.RecordField{Name: "items", Type: types.Union(types.List(itemT), types.None)}).
		AddField(types.RecordField{Name: "probes", Type: types.Dict(types.Str, probeT)})
	itemT.AddField(types.RecordField{Name: "name", Type: types.Str, Required: true}).
		AddField(types.RecordField{Name: "color", Type: colorT})

	nodeT.AddField(types.RecordField{Name: "children", Type: types.List(nodeT)}).
		AddField(types.RecordField{Name: "parent", Type: types.Union(nodeT, types.None)})
	baseRecT.AddField(types.RecordField{Name: "id", Type: types.Int, Required: true})
	childRecT.SetSupertypes(baseRecT).
		AddField(types.RecordField{Name: "label", Type: types.Str})

	treeDictT.AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		AddKey(types.ShapeKey{Name: "children", Type: types.List(treeDictT)})
	otherTreeDictT.AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		AddKey(types.ShapeKey{Name: "children", Type: types.List(otherTreeDictT)})
	looseTreeDictT.AddKey(types.ShapeKey{Name: "name", Type: types.Str}).
		AddKey(types.ShapeKey{Name: "children", Type: types.List(looseTreeDictT)})

	weirdT.AddKey(types.ShapeKey{Name: "a-b", Type: types.Int}).
		AddKey(types.ShapeKey{Name: "c.d", Type: types.Str})

	openObjT.SetSupertypes(types.Mapping(types.Str, types.Any)).
		AddField(types.RecordField{Name: "name", Type: types.Str, Required: true}).
		AddField(types.RecordField{Name: "uid", Type: types.Str, ReadOnly: true}).
		SetExtraFields(types.Any, types.Any).
		SetDictShape(openObjDictT)
	openObjDictT.AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true}).
		SetExtraItems(types.Any)
	readExtraT.AddField(types.RecordField{Name: "name", Type: types.Str}).
		SetExtraFields(types.Int, nil)

	for _, s := range []*types.DictShape{intsDictT, closedDictT, nameDictT, intsSubDictT, intsReqDictT} {
		s.AddKey(types.ShapeKey{Name: "name", Type: types.Str, Required: true})
	}
	intsDictT.SetExtraItems(types.Int)
	closedDictT.SetExtraItems(types.Never)
	intsSubDictT.AddKey(types.ShapeKey{Name: "count", Type: types.Int}).SetExtraItems(types.Int)
	intsReqDictT.AddKey(types.ShapeKey{Name: "count", Type: types.Int, Required: true})

	num := types.Union(types.Int, types.Float)
	quantityT.AddField(types.RecordField{Name: "amount", Type: types.Float}).
		AddOperator(syntax.PLUS, quantityT, quantityT, false).
		AddOperator(syntax.MINUS, quantityT, quantityT, false).
		AddOperator(syntax.STAR, num, quantityT, false).
		AddOperator(syntax.STAR, num, quantityT, true).
		AddOperator(syntax.SLASH, num, quantityT, false).
		AddOperator(syntax.SLASH, quantityT, types.Float, false).
		AddOperator(syntax.LT, quantityT, types.Bool, false).
		AddOperator(syntax.GE, quantityT, types.Bool, false).
		AddUnaryOperator(syntax.MINUS, quantityT)
}

// useRecordsModule predeclares the records, dict shapes, and literal
// types above, by name, together with the typed function
//
//	make_probe(*, kind: ProbeKind, probe: Probe | ProbeDict | None = None) -> Probe
//
// and a value ctx of type Widget.
func useRecordsModule(h *harness) {
	h.module.predeclared = map[string]types.Constructor{
		"ProbeKind": types.WrapType("ProbeKind", probeKindT),
		"Color":     types.WrapType("Color", colorT),
	}
	h.module.predeclaredTypes = map[string]types.Type{
		"make_probe": types.NewCallable([]string{"kind", "probe"},
			[]types.Type{probeKindT, types.Union(probeT, probeDictT, types.None)},
			0, 0, []bool{true, false}, nil, nil, probeT),
		"ctx": widgetT,
	}
	for _, r := range []*types.Record{httpGetT, probeT, widgetT, widgetSpecT, itemT, nodeT, baseRecT, childRecT, openObjT, readExtraT, quantityT} {
		h.module.predeclared[r.Name()] = r
		h.module.predeclaredTypes[r.Name()] = r.Class()
	}
	for _, s := range []*types.DictShape{httpGetDictT, probeDictT, treeDictT, otherTreeDictT, looseTreeDictT, weirdT,
		openObjDictT, intsDictT, closedDictT, nameDictT, intsSubDictT, intsReqDictT} {
		h.module.predeclared[s.Name()] = s
		h.module.predeclaredTypes[s.Name()] = s.Class()
	}
}
