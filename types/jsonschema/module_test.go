// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema_test

// Locations, the cache, and data schemas.

import (
	"encoding/json"
	"strings"
	"testing"

	"go.starlark.net/types"
	"go.starlark.net/types/jsonschema"
)

func TestLocations(t *testing.T) {
	const doc = `type: object
description: A garden.
properties:
  name:
    type: string
  bed:
    $ref: "#/$defs/Bed"
$defs:
  Bed:
    type: object
    properties:
      rows: {type: integer}
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"Garden": ""}, &jsonschema.Options{Name: "/virtual/values.stari"}, nil)
	at := func(line int) string {
		l, ok := f.gen.Location(line)
		if !ok {
			return "none"
		}
		return l.String()
	}
	for _, test := range []struct {
		pos  func() (string, int)
		want string
	}{
		{func() (string, int) { p := f.record("Garden").Position(); return p.Filename(), int(p.Line) }, "schema.yaml:1:1"},
		{func() (string, int) {
			p := f.record("Garden").FieldByName("name").Pos
			return p.Filename(), int(p.Line)
		}, "schema.yaml:4:3"},
		{func() (string, int) { p := f.record("Bed").Position(); return p.Filename(), int(p.Line) }, "schema.yaml:9:3"},
		{func() (string, int) { p := f.record("Bed").FieldByName("rows").Pos; return p.Filename(), int(p.Line) }, "schema.yaml:12:7"},
		{func() (string, int) { p := f.shape("BedDict").Key("rows").Pos; return p.Filename(), int(p.Line) }, "schema.yaml:12:7"},
	} {
		file, line := test.pos()
		if file != "/virtual/values.stari" {
			t.Errorf("declaration in %s", file)
		}
		if got := at(line); got != test.want {
			t.Errorf("location of line %d = %s, want %s\n%s", line, got, test.want, f.source())
		}
	}

	// An inline schema is located where the host says.
	src, err := jsonschema.Inline([]byte(`{"type": "object", "properties": {"a": {"type": "string"}}}`), "", &jsonschema.Location{File: "/host/main.go", Line: 42})
	if err != nil {
		t.Fatal(err)
	}
	gen, err := jsonschema.Generate(map[string]jsonschema.Ref{"Inline": {Source: src}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f = load(t, gen, nil)
	p := f.record("Inline").FieldByName("a").Pos
	if l, _ := gen.Location(int(p.Line)); l.String() != "/host/main.go:42" {
		t.Errorf("inline location = %s", l)
	}
}

func TestDocs(t *testing.T) {
	const doc = `
type: object
properties:
  a:
    description: |
      The first line.

      More.
    type: integer
    default: 3
    deprecated: true
  b:
    type: object
    default: {x: [1, "two"]}
    additionalProperties: true
`
	f := generate(t, jsonschema.Draft2020, doc, map[string]string{"T": ""}, nil, nil)
	f.want("a doc", f.record("T").FieldByName("a").Doc, "The first line.\n\nMore.\n\nDefault: `3`.\n\nDeprecated.")
	f.want("b doc", f.record("T").FieldByName("b").Doc, "Default: `{\"x\":[1,\"two\"]}`.")
	f.want("TDict a doc", f.shape("TDict").Key("a").Doc, "The first line.\n\nMore.\n\nDefault: `3`.\n\nDeprecated.")
	if types.DocOf(f.shape("TDict")) != "The dict form of T." {
		t.Errorf("TDict doc = %q", types.DocOf(f.shape("TDict")))
	}
}

func TestCache(t *testing.T) {
	c := jsonschema.NewCache()
	data := []byte("type: object\nproperties: {a: {type: string}}\n")
	s1, err := c.Load("a.yaml", data, "")
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := c.Load("a.yaml", append([]byte(nil), data...), "")
	if s1 != s2 {
		t.Error("Load parsed the same contents twice")
	}
	s3, _ := c.Load("a.yaml", []byte("type: object\nproperties: {b: {type: string}}\n"), "")
	if s3 == s1 {
		t.Error("Load returned the same source for other contents")
	}
	m1, err := c.Generate(map[string]jsonschema.Ref{"A": {Source: s1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m2, _ := c.Generate(map[string]jsonschema.Ref{"A": {Source: s2}}, nil)
	if m1 != m2 {
		t.Error("Generate mapped the same exports twice")
	}
	m3, _ := c.Generate(map[string]jsonschema.Ref{"A": {Source: s3}}, nil)
	if m3 == m1 {
		t.Error("Generate returned the same module for another source")
	}
	// Prune keeps what was used since the last Prune.
	c.Prune()
	c.Generate(map[string]jsonschema.Ref{"A": {Source: s1}}, nil)
	c.Prune()
	if m, _ := c.Generate(map[string]jsonschema.Ref{"A": {Source: s1}}, nil); m != m1 {
		t.Error("Prune dropped a module in use")
	}
	if m, _ := c.Generate(map[string]jsonschema.Ref{"A": {Source: s3}}, nil); m == m3 {
		t.Error("Prune kept an unused module")
	}
	i1, _ := c.Inline([]byte(`{"type": "string"}`), "", &jsonschema.Location{File: "x", Line: 1})
	i2, _ := c.Inline([]byte(`{"type": "string"}`), "", &jsonschema.Location{File: "x", Line: 1})
	if i1 != i2 {
		t.Error("Inline parsed the same schema twice")
	}
}

func TestDataSchema(t *testing.T) {
	src, err := jsonschema.Load("api.json", []byte(openAPI30), jsonschema.OpenAPI30)
	if err != nil {
		t.Fatal(err)
	}
	data, err := jsonschema.DataSchema(jsonschema.Ref{
		Source:  src,
		Pointer: "/components/schemas/io.garden.v1.Plant",
		Patch:   []byte(`{"properties": {"extra": {"x-acme-int-or-string": true}}}`),
	}, &jsonschema.Options{Rewrites: map[string]json.RawMessage{
		"x-acme-int-or-string": json.RawMessage(`{"anyOf": [{"type": "integer"}, {"type": "string"}]}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	props := got["properties"].(map[string]any)
	check := func(what string, v any, want string) {
		t.Helper()
		b, _ := json.Marshal(v)
		if string(b) != want {
			t.Errorf("%s = %s, want %s", what, b, want)
		}
	}
	// The patch and the rewrite.
	check("extra", props["extra"], `{"anyOf":[{"type":"integer"},{"type":"string"}]}`)
	// nullable.
	check("note", props["note"], `{"type":["string","null"]}`)
	check("season", props["season"], `{"enum":["spring","summer",null],"type":["string","null"]}`)
	check("bed", props["bed"], `{"anyOf":[{"$ref":"#/x-starlark-document/components/schemas/io.garden.v1.Bed","description":"The bed."},{"type":"null"}]}`)
	// The document, for references.
	doc := got["x-starlark-document"].(map[string]any)
	if _, ok := doc["components"].(map[string]any)["schemas"].(map[string]any)["io.garden.v1.Bed"]; !ok {
		t.Errorf("no embedded document: %s", data)
	}

	// The root of a document is served as it is.
	data, err = jsonschema.DataSchema(jsonschema.Ref{Source: src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "x-starlark-document") {
		t.Errorf("root schema embeds its document")
	}
}
