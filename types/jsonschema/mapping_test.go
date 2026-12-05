// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// The mapping table of doc/types.md, row by row.

import (
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/types"
	"go.starlark.net/types/jsonschema"
)

// prop generates a record T with one optional property p of the
// schema, and one required property r of the schema.
func prop(t *testing.T, schema string) *fixture {
	t.Helper()
	doc := "type: object\nrequired: [r]\nproperties:\n  p: " + schema + "\n  r: " + schema + "\n"
	return generate(t, jsonschema.Draft2020, doc, map[string]string{"T": ""}, nil, nil)
}

func TestMappingTable(t *testing.T) {
	for _, test := range []struct {
		row, schema string
		p, r        string // the fields p (optional) and r (required)
	}{
		{"string", "{type: string}", "str | None; str | None", "str; str (required)"},
		{"integer", "{type: integer}", "int | None; int | None", "int; int (required)"},
		{"number", "{type: number}", "float | int | None; float | int | None", "float | int; float | int (required)"},
		{"boolean", "{type: boolean}", "bool | None; bool | None", "bool; bool (required)"},
		{"null", "{type: [string, 'null']}", "str | None; str | None", "str | None; str | None (required)"},
		{"array", "{type: array, items: {type: string}}", "list[str]; Sequence[str] | None", "list[str]; Sequence[str] | None (required)"},
		{"array without items", "{type: array}", "list[Any]; Sequence[Any] | None", "list[Any]; Sequence[Any] | None (required)"},
		{"map", "{type: object, additionalProperties: {type: integer}}", "dict[str, int]; Mapping[str, int] | None", "dict[str, int]; Mapping[str, int] | None (required)"},
		{"object", "{type: object}", "dict[str, Any]; Mapping[str, Any] | None", "dict[str, Any]; Mapping[str, Any] | None (required)"},
		{"enum", "{enum: [a, b]}", `Literal["a", "b"] | None; Literal["a", "b"] | None`, `Literal["a", "b"]; Literal["a", "b"] (required)`},
		{"mixed enum", "{enum: [a, 1, 2.5, true, null]}", `bool | float | int | Literal["a"] | None; bool | float | int | Literal["a"] | None`, `bool | float | int | Literal["a"] | None; bool | float | int | Literal["a"] | None (required)`},
		{"const", "{const: a}", `Literal["a"] | None; Literal["a"] | None`, `Literal["a"]; Literal["a"] (required)`},
		{"oneOf", "{oneOf: [{type: string}, {type: integer}]}", "int | str | None; int | str | None", "int | str; int | str (required)"},
		{"anyOf", "{anyOf: [{type: string}, {type: array, items: {type: integer}}]}", "list[int] | str; Sequence[int] | str | None", "list[int] | str; Sequence[int] | str | None (required)"},
		{"empty schema", "{}", "Any; Any", "Any; Any (required)"},
	} {
		t.Run(test.row, func(t *testing.T) {
			f := prop(t, test.schema)
			f.want("p", f.field("T", "p"), test.p)
			f.want("r", f.field("T", "r"), test.r)
		})
	}
}

func TestMappingObjects(t *testing.T) {
	const doc = `
type: object
title: Garden
description: A garden.
required: [name]
properties:
  name: {type: string, description: The name.}
  size: {type: integer, default: 1}
  old: {type: boolean, deprecated: true}
  spec:
    type: object
    properties:
      beds:
        type: array
        items:
          type: object
          required: [soil]
          properties:
            soil: {type: string}
      zones:
        type: object
        additionalProperties:
          type: object
          properties:
            area: {type: number}
  notes:
    type: object
    properties:
      text: {type: string}
    additionalProperties: {type: integer}
  extra:
    type: object
    properties:
      a: {type: string}
    additionalProperties: true
  status:
    type: object
    readOnly: true
    properties:
      phase: {type: string}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Garden": ""}, nil, nil)

	// object with properties: a record and its dict shape.
	g := f.record("Garden")
	f.want("doc", g.Doc(), "A garden.")
	f.want("name", f.field("Garden", "name"), "str; str (required)")
	f.want("GardenDict name", f.key("GardenDict", "name"), "str (required)")
	f.want("GardenDict size", f.key("GardenDict", "size"), "int")

	// description, default, deprecated: docs.
	f.want("name doc", g.FieldByName("name").Doc, "The name.")
	f.want("size doc", g.FieldByName("size").Doc, "Default: `1`.")
	f.want("old doc", g.FieldByName("old").Doc, "Deprecated.")

	// Nested records: named by path; items and map values add nothing.
	f.want("spec", f.field("Garden", "spec"), "GardenSpec; GardenSpec | GardenSpecDict | None")
	f.want("beds", f.field("GardenSpec", "beds"), "list[GardenSpecBeds]; Sequence[GardenSpecBeds | GardenSpecBedsDict] | None")
	f.want("zones", f.field("GardenSpec", "zones"), "dict[str, GardenSpecZones]; Mapping[str, GardenSpecZones | GardenSpecZonesDict] | None")
	f.want("soil", f.field("GardenSpecBeds", "soil"), "str; str (required)")
	f.want("GardenSpecDict beds", f.key("GardenSpecDict", "beds"), "Sequence[GardenSpecBeds | GardenSpecBedsDict]")

	// properties and additionalProperties: an open record and shape.
	notes := f.record("GardenNotes")
	read, assign := notes.ExtraFields()
	f.want("notes extra", read.String()+"; "+assign.String(), "int; int")
	f.want("notes shape extra", f.shape("GardenNotesDict").ExtraItems().String(), "int")
	read, assign = f.record("GardenExtra").ExtraFields()
	f.want("extra extra", read.String()+"; "+assign.String(), "Any; Any")

	// readOnly on an object: read-only fields, and a field of its
	// type accepts nothing.
	f.want("phase", f.field("GardenStatus", "phase"), "str | None; ro")
	f.want("status", f.field("Garden", "status"), "GardenStatus; ro")

	// Paths.
	path, err := types.PathType(g, "spec.beds[].soil", starlark.TypeContext())
	if err != nil {
		t.Fatal(err)
	}
	f.want("path", path.String(), "str")
	path, err = types.PathType(g, "spec.zones[]", starlark.TypeContext())
	if err != nil {
		t.Fatal(err)
	}
	f.want("path", path.String(), "GardenSpecZones")
}

func TestMappingAllOf(t *testing.T) {
	const doc = `
$defs:
  Base:
    type: object
    required: [id]
    properties:
      id: {type: string}
      tags: {type: array, items: {type: string}}
  Plant:
    allOf:
      - $ref: "#/$defs/Base"
      - type: object
        required: [kind]
        properties:
          kind: {enum: [tomato, bean]}
          tags: {description: Merged.}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Plant": "/$defs/Plant"}, nil, nil)
	f.want("id", f.field("Plant", "id"), "str; str (required)")
	f.want("kind", f.field("Plant", "kind"), `Literal["bean", "tomato"]; Literal["bean", "tomato"] (required)`)
	f.want("tags", f.field("Plant", "tags"), "list[str]; Sequence[str] | None")
	f.want("PlantDict kind", f.key("PlantDict", "kind"), `Literal["bean", "tomato"] (required)`)
}

func TestMappingUnionsOfRecords(t *testing.T) {
	const doc = `
type: object
properties:
  water:
    oneOf:
      - $ref: "#/$defs/Drip"
      - $ref: "#/$defs/Sprinkler"
$defs:
  Drip: {type: object, properties: {rate: {type: number}}}
  Sprinkler: {type: object, properties: {radius: {type: number}}}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Garden": ""}, nil, nil)
	f.want("water", f.field("Garden", "water"), "Drip | Sprinkler; Drip | DripDict | Sprinkler | SprinklerDict | None")
	f.want("GardenDict water", f.key("GardenDict", "water"), "Drip | DripDict | Sprinkler | SprinklerDict")
}

func TestMappingAliases(t *testing.T) {
	const doc = `
type: object
properties:
  soil: {$ref: "#/$defs/Soil"}
  name: {$ref: "#/$defs/Name"}
$defs:
  Soil:
    description: A kind of soil.
    enum: [clay, loam]
  Name: {type: string}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Garden": "", "Kind": "/$defs/Soil"}, nil, nil)
	// A named enum is an alias; a named primitive is not.
	f.want("Soil", f.alias("Soil"), `Literal["clay", "loam"]`)
	f.want("soil", f.field("Garden", "soil"), `Literal["clay", "loam"] | None; Literal["clay", "loam"] | None`)
	f.want("soil doc", f.record("Garden").FieldByName("soil").Doc, "A kind of soil.")
	f.want("name", f.field("Garden", "name"), "str | None; str | None")
	// An export of a non-object schema is an alias of that name.
	f.want("Kind", f.alias("Kind"), `Literal["clay", "loam"]`)
	if !strings.Contains(string(f.gen.Source), `type Kind = Literal["clay", "loam"]`) {
		t.Errorf("no alias Kind:\n%s", f.source())
	}
}
