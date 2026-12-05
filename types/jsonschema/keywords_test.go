// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// Vendor keywords, keyword rewrites and merge patches.

import (
	"encoding/json"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/types"
	"go.starlark.net/types/jsonschema"
)

// gardenStub is the interface file of a host's module @garden.
const gardenStub = `
class Measure:
    """An amount with a unit."""
    amount: float

class GardenObject(Mapping[str, Any]):
    """The base of the host's objects."""

    def copy(self) -> GardenObject:
        """Copy returns a copy."""

    @staticmethod
    def type(path: str) -> Callable:
        """Type returns the constructor of the type at a path."""
`

func TestVendorKeywords(t *testing.T) {
	const doc = `
type: object
x-starlark-base: {expr: GardenObject, load: {GardenObject: ["@garden", GardenObject]}}
properties:
  size:
    type: string
    x-starlark-type: {expr: "Measure | str", load: {Measure: ["@garden", Measure]}}
  depth:
    type: string
    x-starlark-type: {expr: Measure, load: {Measure: ["@garden", Measure]}}
    x-starlark-assign: {expr: "Measure | str | int", load: {Measure: ["@garden", Measure]}}
  plain:
    x-starlark-type: "int"
  bed:
    type: object
    x-starlark-name: Plot
    properties:
      rows: {type: integer}
  Measure:
    description: A property named like a loaded type.
    type: object
    properties:
      x: {type: integer}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Garden": ""}, nil, map[string]string{"@garden": gardenStub})

	// x-starlark-type: the read type, and the assignment type
	// unless x-starlark-assign gives another.
	f.want("size", f.field("Garden", "size"), "str | Measure | None; str | Measure | None")
	f.want("depth", f.field("Garden", "depth"), "Measure | None; int | str | Measure | None")
	f.want("plain", f.field("Garden", "plain"), "int | None; int | None")
	f.want("GardenDict depth", f.key("GardenDict", "depth"), "int | str | Measure")

	// x-starlark-base: methods, class fields and supertypes.
	g := f.record("Garden")
	if g.FieldByName("copy") == nil || !g.FieldByName("copy").Method {
		t.Errorf("Garden has no method copy:\n%s", f.source())
	}
	if g.ClassFieldByName("type") == nil {
		t.Errorf("Garden has no class field type:\n%s", f.source())
	}
	if !types.AssignableFrom(types.Mapping(types.Str, types.Any), g, starlark.TypeContext()) {
		t.Errorf("Garden is not a Mapping:\n%s", f.source())
	}

	// x-starlark-name.
	f.want("bed", f.field("Garden", "bed"), "Plot; Plot | PlotDict | None")

	// A type named like a loaded name is renamed.
	f.want("Measure", f.field("Garden", "Measure"), "GardenMeasure; GardenMeasure | GardenMeasureDict | None")
	if got := strings.Join(f.gen.Loads, ","); got != "@garden" {
		t.Errorf("Loads = %s", got)
	}
}

func TestVendorKeywordErrors(t *testing.T) {
	for _, test := range []struct{ schema, err string }{
		{`{x-starlark-type: {load: {}}}`, "missing expr"},
		{`{x-starlark-type: "list["}`, "invalid type expression"},
		{`{x-starlark-type: {expr: A, load: {A: ["@a"]}}}`, "want [label, symbol]"},
		{`{x-starlark-type: {expr: A, load: [A]}}`, "load must be an object"},
		{`{allOf: [{x-starlark-type: {expr: A, load: {A: ["@a", A]}}}, {x-starlark-assign: {expr: A, load: {A: ["@b", A]}}}]}`, "loaded as both"},
	} {
		src, err := jsonschema.Load("s.yaml", []byte("type: object\nproperties:\n  p: "+test.schema+"\n"), "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = jsonschema.Generate(map[string]jsonschema.Ref{"T": {Source: src}}, nil)
		if err == nil || !strings.Contains(err.Error(), test.err) {
			t.Errorf("%s: err = %v, want %q", test.schema, err, test.err)
		}
	}
}

func TestRewrites(t *testing.T) {
	const doc = `
type: object
properties:
  port:
    type: string
    x-acme-int-or-string: true
  size:
    type: string
    x-acme-quantity: true
  both:
    x-acme-int-or-string: true
    x-acme-quantity: true
  other:
    type: string
    x-acme-int-or-string: false
  meta:
    x-acme-embedded: true
`
	opts := &jsonschema.Options{Rewrites: map[string]json.RawMessage{
		// Replace: null removes the schema's own type.
		"x-acme-int-or-string": json.RawMessage(`{"type": null, "anyOf": [{"type": "integer"}, {"type": "string"}]}`),
		// A fragment may use x-starlark- keywords.
		"x-acme-quantity": json.RawMessage(`{"x-starlark-type": {"expr": "Measure", "load": {"Measure": ["@garden", "Measure"]}}}`),
		// Merge: the fragment adds properties.
		"x-acme-embedded": json.RawMessage(`{"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"]}`),
	}}
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Obj": ""}, opts, map[string]string{"@garden": gardenStub})
	f.want("port", f.field("Obj", "port"), "int | str | None; int | str | None")
	f.want("size", f.field("Obj", "size"), "Measure | None; Measure | None")
	// Rewrites apply in the order of their keywords: the
	// x-starlark-type of the later one wins.
	f.want("both", f.field("Obj", "both"), "Measure | None; Measure | None")
	f.want("other", f.field("Obj", "other"), "str | None; str | None")
	f.want("meta", f.field("Obj", "meta"), "ObjMeta; ObjMeta | ObjMetaDict | None")
	f.want("meta.name", f.field("ObjMeta", "name"), "str; str (required)")

	if _, err := jsonschema.Generate(nil, &jsonschema.Options{Rewrites: map[string]json.RawMessage{"x": json.RawMessage(`[1]`)}}); err == nil {
		t.Error("no error for a rewrite that is not an object")
	}
}

func TestMergePatch(t *testing.T) {
	const doc = `
$defs:
  Bed:
    type: object
    required: [name]
    properties:
      name: {type: string}
      rows: {type: integer}
      soil: {enum: [clay, loam]}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{
		"Bed": "/$defs/Bed",
		// Add a property, remove one, change one, and change the
		// required properties.
		"Plot": `/$defs/Bed#patch{"properties": {"area": {"type": "number"}, "rows": null, "soil": {"enum": ["sand"]}}, "required": []}`,
	}, nil, nil)
	f.want("Bed.rows", f.field("Bed", "rows"), "int | None; int | None")
	f.want("Bed.name", f.field("Bed", "name"), "str; str (required)")
	f.want("Plot.name", f.field("Plot", "name"), "str | None; str | None")
	f.want("Plot.soil", f.field("Plot", "soil"), `Literal["sand"] | None; Literal["sand"] | None`)
	f.want("Plot.area", f.field("Plot", "area"), "float | int | None; float | int | None")
	if f.record("Plot").FieldByName("rows") != nil {
		t.Errorf("Plot has rows:\n%s", f.source())
	}
}
