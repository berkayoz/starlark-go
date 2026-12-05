// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// Naming, collisions, and recursive schemas.

import (
	"strings"
	"testing"

	"go.starlark.net/types/jsonschema"
)

func TestNaming(t *testing.T) {
	const doc = `
type: object
properties:
  spec:
    type: object
    properties:
      max-size:
        type: object
        properties: {a: {type: string}}
  titled:
    type: object
    title: The Bed
    properties: {a: {type: string}}
  container: {$ref: "#/$defs/io.k8s.api.core.v1.Container"}
  container2: {$ref: "#/$defs/io.k8s.api.batch.v1.Container"}
  list: {$ref: "#/$defs/list"}
  specDef: {$ref: "#/$defs/GardenSpec"}
  dictName: {$ref: "#/$defs/GardenDict"}
  choice:
    oneOf:
      - {type: object, properties: {a: {type: string}}}
      - {type: object, properties: {b: {type: string}}}
$defs:
  io.k8s.api.core.v1.Container:
    type: object
    properties: {image: {type: string}}
  io.k8s.api.batch.v1.Container:
    type: object
    properties: {command: {type: string}}
  list:
    type: object
    properties: {a: {type: string}}
  GardenSpec:
    type: object
    properties: {b: {type: string}}
  GardenDict:
    type: object
    properties: {c: {type: string}}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Garden": ""}, nil, nil)
	for _, test := range []struct{ field, want string }{
		// Inline objects: the parent's name and the camel-cased path.
		{"spec", "GardenSpec"},
		// title.
		{"titled", "TheBed"},
		// The last dot-separated segment of a definition's key.
		{"container", "Container"},
		// Duplicates are numbered.
		{"container2", "Container2"},
		// Universal names are not used.
		{"list", "list2"},
		// GardenSpec is taken by the inline object; GardenDict by
		// the dict shape of Garden.
		{"specDef", "GardenSpec2"},
		{"dictName", "GardenDict2"},
		{"choice", "GardenChoice | GardenChoice2"},
	} {
		got := f.field("Garden", test.field)
		if read, _, _ := strings.Cut(got, ";"); read != test.want {
			t.Errorf("%s = %s, want %s\n%s", test.field, read, test.want, f.source())
		}
	}
	f.want("spec.max-size", f.field("GardenSpec", "max-size"), "GardenSpecMaxSize; GardenSpecMaxSize | GardenSpecMaxSizeDict | None")
	// A record with a field that is not an identifier is a Mapping,
	// and its dict shape has the key.
	f.want("GardenSpecDict max-size", f.key("GardenSpecDict", "max-size"), "GardenSpecMaxSize | GardenSpecMaxSizeDict")
}

func TestNamingExports(t *testing.T) {
	const doc = `
$defs:
  A:
    type: object
    properties:
      b: {$ref: "#/$defs/B"}
  B:
    type: object
    title: Bee
    properties: {x: {type: string}}
`
	// An export names its schema, even one reached from an earlier
	// export, and two exports of a schema name the same record.
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"A": "/$defs/A", "B": "/$defs/B", "C": "/$defs/B"}, nil, nil)
	f.want("b", f.field("A", "b"), "B; B | BDict | None")
	if f.record("C") != f.record("B") || f.shape("CDict") != f.shape("BDict") {
		t.Errorf("C is not B:\n%s", f.source())
	}

	for _, exports := range []map[string]string{
		{"list": ""},
		{"not-an-identifier": ""},
	} {
		src, _ := jsonschema.Load("s.yaml", []byte("type: object\nproperties: {a: {type: string}}\n"), "")
		refs := make(map[string]jsonschema.Ref)
		for name := range exports {
			refs[name] = jsonschema.Ref{Source: src}
		}
		if _, err := jsonschema.Generate(refs, nil); err == nil {
			t.Errorf("Generate(%v): no error", exports)
		}
	}
	// An export named like a loaded name, or like another export's
	// dict shape.
	src, _ := jsonschema.Load("s.yaml", []byte(`
type: object
properties:
  a: {x-starlark-type: {expr: M, load: {M: ["@m", M]}}}
`), "")
	if _, err := jsonschema.Generate(map[string]jsonschema.Ref{"M": {Source: src}}, nil); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("export named like a load: err = %v", err)
	}
	if _, err := jsonschema.Generate(map[string]jsonschema.Ref{"T": {Source: src}, "TDict": {Source: src}}, nil); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("export named like a dict shape: err = %v", err)
	}
}

func TestRecursive(t *testing.T) {
	const doc = `
$defs:
  Node:
    type: object
    properties:
      children: {type: array, items: {$ref: "#/$defs/Node"}}
      parent: {$ref: "#/$defs/Node"}
      value: {$ref: "#/$defs/Value"}
      a: {$ref: "#/$defs/A"}
  # A recursive schema that is not an object with properties.
  Value:
    anyOf:
      - {type: string}
      - {type: array, items: {$ref: "#/$defs/Value"}}
  # Mutually recursive records.
  A: {type: object, properties: {b: {$ref: "#/$defs/B"}}}
  B: {type: object, properties: {a: {$ref: "#/$defs/A"}}}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Node": "/$defs/Node"}, nil, nil)
	f.want("children", f.field("Node", "children"), "list[Node]; Sequence[Node | NodeDict] | None")
	f.want("parent", f.field("Node", "parent"), "Node; Node | NodeDict | None")
	f.want("value", f.field("Node", "value"), "list[Any] | str; Sequence[Any] | str | None")
	f.want("a.b", f.field("A", "b"), "B; B | BDict | None")
	f.want("b.a", f.field("B", "a"), "A; A | ADict | None")
}
