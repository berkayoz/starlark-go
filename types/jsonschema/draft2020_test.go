// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// JSON Schema 2020-12.

import (
	"strings"
	"testing"

	"go.starlark.net/types/jsonschema"
)

func TestDraft2020(t *testing.T) {
	const doc = `
$schema: https://json-schema.org/draft/2020-12/schema
title: garden values
type: object
properties:
  bed: {$ref: "#/$defs/Bed"}
  old: {$ref: "#/definitions/legacy-bed"}
  # A $ref with constraints of its own is their conjunction.
  big:
    $ref: "#/$defs/Bed"
    required: [width]
  # A $ref with only annotations is the referenced type.
  documented:
    $ref: "#/$defs/Bed"
    description: The documented bed.
  any: true
  none: false
  external: {$ref: "other.json#/Bed"}
  anchored: {$ref: "#bed"}
  nullable: {type: string, nullable: true}
$defs:
  Bed:
    type: object
    properties:
      width: {type: integer}
definitions:
  legacy-bed:
    type: object
    properties:
      rows: {type: integer}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Values": ""}, nil, nil)
	f.want("bed", f.field("Values", "bed"), "Bed; Bed | BedDict | None")
	f.want("old", f.field("Values", "old"), "LegacyBed; LegacyBed | LegacyBedDict | None")
	f.want("big", f.field("Values", "big"), "ValuesBig; ValuesBig | ValuesBigDict | None")
	f.want("big.width", f.field("ValuesBig", "width"), "int; int (required)")
	f.want("documented", f.field("Values", "documented"), "Bed; Bed | BedDict | None")
	f.want("documented doc", f.record("Values").FieldByName("documented").Doc, "The documented bed.")
	f.want("any", f.field("Values", "any"), "Any; Any")
	f.want("none", f.field("Values", "none"), "None; None")
	f.want("external", f.field("Values", "external"), "Any; Any")
	f.want("anchored", f.field("Values", "anchored"), "Any; Any")
	// nullable is OpenAPI 3.0 only.
	f.want("nullable", f.field("Values", "nullable"), "str | None; str | None")
	if len(f.gen.Warnings) != 2 || !strings.Contains(f.gen.Warnings[0], "other.json") || !strings.Contains(f.gen.Warnings[1], "anchors") {
		t.Errorf("warnings = %q", f.gen.Warnings)
	}
}

func TestDraft2020Documents(t *testing.T) {
	src, err := jsonschema.Load("multi.yaml", []byte(`
type: object
properties:
  a: {type: string}
---
type: object
properties:
  b: {$ref: "#/$defs/B"}
$defs:
  B: {enum: [x, y]}
`), jsonschema.Draft2020)
	if err != nil {
		t.Fatal(err)
	}
	if src.Documents() != 2 {
		t.Fatalf("Documents = %d", src.Documents())
	}
	gen, err := jsonschema.Generate(map[string]jsonschema.Ref{
		"First":  {Source: src},
		"Second": {Source: src, Document: 1},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := load(t, gen, nil)
	f.want("a", f.field("First", "a"), "str | None; str | None")
	f.want("b", f.field("Second", "b"), `Literal["x", "y"] | None; Literal["x", "y"] | None`)

	if _, err := jsonschema.Generate(map[string]jsonschema.Ref{"X": {Source: src, Document: 2}}, nil); err == nil {
		t.Error("no error for a missing document")
	}
	if _, err := jsonschema.Generate(map[string]jsonschema.Ref{"X": {Source: src, Pointer: "/properties/zz"}}, nil); err == nil || !strings.Contains(err.Error(), `no key "zz"`) {
		t.Errorf("missing pointer: err = %v", err)
	}
}

func TestDialects(t *testing.T) {
	for _, s := range []string{"", "2020-12", "openapi-3.0", "openapi-3.1"} {
		if _, err := jsonschema.ParseDialect(s); err != nil {
			t.Errorf("ParseDialect(%q): %v", s, err)
		}
	}
	if _, err := jsonschema.ParseDialect("draft-04"); err == nil {
		t.Error("ParseDialect(draft-04): no error")
	}
	if _, err := jsonschema.Load("x.json", []byte("{}"), "draft-04"); err == nil {
		t.Error("Load with draft-04: no error")
	}
}
