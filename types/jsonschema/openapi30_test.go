// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// OpenAPI 3.0 schema objects.

import (
	"testing"

	"go.starlark.net/types/jsonschema"
)

const openAPI30 = `{
  "openapi": "3.0.3",
  "info": {"title": "Garden API", "version": "1"},
  "paths": {},
  "components": {
    "schemas": {
      "io.garden.v1.Plant": {
        "type": "object",
        "description": "A plant.",
        "required": ["name"],
        "properties": {
          "name": {"type": "string"},
          "note": {"type": "string", "nullable": true},
          "bed": {"$ref": "#/components/schemas/io.garden.v1.Bed", "nullable": true, "description": "The bed."},
          "parent": {"$ref": "#/components/schemas/io.garden.v1.Plant"},
          "season": {"type": "string", "enum": ["spring", "summer"], "nullable": true},
          "stakes": {"type": "array", "items": {"$ref": "#/components/schemas/io.garden.v1.Bed"}}
        }
      },
      "io.garden.v1.Bed": {
        "type": "object",
        "properties": {"rows": {"type": "integer", "format": "int32"}}
      }
    }
  }
}`

func TestOpenAPI30(t *testing.T) {
	f := generate(t, jsonschema.OpenAPI30, openAPI30, map[string]string{"Plant": "/components/schemas/io.garden.v1.Plant"}, nil, nil)
	f.want("doc", f.record("Plant").Doc(), "A plant.")
	f.want("name", f.field("Plant", "name"), "str; str (required)")
	f.want("note", f.field("Plant", "note"), "str | None; str | None")
	// A $ref ignores its siblings, except for documentation.
	f.want("bed", f.field("Plant", "bed"), "Bed; Bed | BedDict | None")
	f.want("bed doc", f.record("Plant").FieldByName("bed").Doc, "The bed.")
	// A recursive schema.
	f.want("parent", f.field("Plant", "parent"), "Plant; Plant | PlantDict | None")
	f.want("season", f.field("Plant", "season"), `Literal["spring", "summer"] | None; Literal["spring", "summer"] | None`)
	f.want("stakes", f.field("Plant", "stakes"), "list[Bed]; Sequence[Bed | BedDict] | None")
	f.want("rows", f.field("Bed", "rows"), "int | None; int | None")
	f.want("PlantDict note", f.key("PlantDict", "note"), "str | None")
}

func TestOpenAPI30Lazy(t *testing.T) {
	// Only the schemas reached from the exports are mapped.
	f := generate(t, jsonschema.OpenAPI30, openAPI30, map[string]string{"Bed": "/components/schemas/io.garden.v1.Bed"}, nil, nil)
	if got := len(f.gen.Types); got != 2 {
		t.Errorf("Types = %v, want Bed and BedDict", f.gen.Types)
	}
}
