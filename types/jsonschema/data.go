// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema

// Standalone schemas, for validating data files in other tools.

import (
	"encoding/json"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// documentKey is the key under which [DataSchema] embeds the document
// of a schema that is not the document's root.
const documentKey = "x-starlark-document"

// DataSchema returns the schema at a reference as a standalone JSON
// Schema document, for tools that validate data files, such as YAML
// editors: with the reference's merge patch and the keyword rewrites
// of opts applied, and the OpenAPI 3.0 keyword nullable expressed as
// a "null" type.
//
// If the reference is not the root of its document, the result is
// the referenced schema with the whole document embedded under the
// key "x-starlark-document", to which its $refs are redirected, so
// that they still resolve.
func DataSchema(ref Ref, opts *Options) ([]byte, error) {
	if opts == nil {
		opts = new(Options)
	}
	g, err := newGenerator(opts)
	if err != nil {
		return nil, err
	}
	if ref.Source == nil {
		return nil, fmt.Errorf("no source")
	}
	if ref.Document < 0 || ref.Document >= len(ref.Source.docs) {
		return nil, fmt.Errorf("%s has no document %d", ref.Source.name, ref.Document)
	}
	doc := ref.Source.docs[ref.Document]
	n, err := resolvePointer(doc, ref.Pointer)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", ref.Source.name, err)
	}
	if len(ref.Patch) > 0 {
		p, err := parseJSON(ref.Patch)
		if err != nil {
			return nil, fmt.Errorf("invalid merge patch: %v", err)
		}
		n = mergePatch(n, p)
	}
	embedded := strings.TrimPrefix(ref.Pointer, "#") != ""
	t := &transformer{g: g, src: ref.Source, embedded: embedded}
	root := t.transform(n, 0)
	if embedded && root.Kind == yaml.MappingNode {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: documentKey},
			t.transform(doc, 0))
	}
	return json.MarshalIndent(toValue(root), "", "  ")
}

type transformer struct {
	g        *generator
	src      *Source
	embedded bool
}

func (t *transformer) transform(n *yaml.Node, depth int) *yaml.Node {
	n = deref(n)
	if n == nil || depth > 1000 {
		return n
	}
	switch n.Kind {
	case yaml.SequenceNode:
		out := *n
		out.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			out.Content[i] = t.transform(c, depth+1)
		}
		return &out
	case yaml.MappingNode:
	default:
		return n
	}
	n = t.g.rewrite(node{n: n, src: t.src})
	out := *n
	out.Content = nil
	isNullable := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], deref(n.Content[i+1])
		switch {
		case k.Value == "$ref" && v.Kind == yaml.ScalarNode && t.embedded && strings.HasPrefix(v.Value, "#"):
			ref := *v
			ref.Value = "#/" + documentKey + strings.TrimPrefix(v.Value, "#")
			out.Content = append(out.Content, k, &ref)
		case k.Value == "nullable" && t.src.dialect == OpenAPI30:
			isNullable = v.Value == "true"
		default:
			out.Content = append(out.Content, k, t.transform(v, depth+1))
		}
	}
	if isNullable {
		return nullableSchema(&out)
	}
	return &out
}

// nullableSchema returns a schema that also admits null.
func nullableSchema(n *yaml.Node) *yaml.Node {
	str := func(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }
	if typ := get(n, "type"); typ != nil && typ.Kind == yaml.ScalarNode && get(n, "$ref") == nil {
		out := *n
		out.Content = append([]*yaml.Node(nil), n.Content...)
		for i := 0; i+1 < len(out.Content); i += 2 {
			if out.Content[i].Value == "type" {
				out.Content[i+1] = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{str(typ.Value), str("null")}}
			}
		}
		if e := get(n, "enum"); e != nil && e.Kind == yaml.SequenceNode {
			for i := 0; i+1 < len(out.Content); i += 2 {
				if out.Content[i].Value == "enum" {
					ne := *e
					ne.Content = append(append([]*yaml.Node(nil), e.Content...), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
					out.Content[i+1] = &ne
				}
			}
		}
		return &out
	}
	null := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{str("type"), str("null")}}
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		str("anyOf"), {Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{n, null}},
	}}
}
