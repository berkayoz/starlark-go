// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// OpenAPI 3.1 schema objects, which are JSON Schema 2020-12.

import (
	"testing"

	"go.starlark.net/types/jsonschema"
)

const openAPI31 = `
openapi: 3.1.0
info: {title: Garden API, version: "1"}
components:
  schemas:
    Plant:
      type: object
      properties:
        note: {type: [string, "null"]}
        bed:
          $ref: "#/components/schemas/Bed"
          description: The bed.
        tall:
          $ref: "#/components/schemas/Bed"
          properties:
            height: {type: number}
        nullable: {type: string, nullable: true}
    Bed:
      type: object
      title: Garden bed
      properties:
        rows: {type: integer}
`

func TestOpenAPI31(t *testing.T) {
	f := generate(t, jsonschema.OpenAPI31, openAPI31, map[string]string{"Plant": "/components/schemas/Plant"}, nil, nil)
	f.want("note", f.field("Plant", "note"), "str | None; str | None")
	// The title names the type.
	f.want("bed", f.field("Plant", "bed"), "GardenBed; GardenBed | GardenBedDict | None")
	f.want("bed doc", f.record("Plant").FieldByName("bed").Doc, "The bed.")
	// A $ref with properties of its own is their conjunction.
	f.want("tall", f.field("Plant", "tall"), "GardenBed2; GardenBed2 | GardenBed2Dict | None")
	f.want("tall.rows", f.field("GardenBed2", "rows"), "int | None; int | None")
	f.want("tall.height", f.field("GardenBed2", "height"), "float | int | None; float | int | None")
	// nullable is not a keyword of OpenAPI 3.1.
	f.want("nullable", f.field("Plant", "nullable"), "str | None; str | None")
}
