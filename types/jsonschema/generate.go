// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema

// The mapping from schemas to types.
//
// The generator maps each schema reached from the exports to a pair
// of type expressions, its read type and its assignment type, and
// declares a record and a dict shape for each object schema with
// properties. Type expressions refer to declared types by
// placeholders, which the writer replaces by their final names once
// every name (including those loaded by x-starlark-type) is known.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
	"go.yaml.in/yaml/v3"
)

// A node is a schema within a source.
type node struct {
	n   *yaml.Node // the schema, a mapping or a boolean
	src *Source
	doc int        // the document of the source
	key *yaml.Node // the key that names the schema (a property or definition), if any
}

// loc returns the location of the schema.
func (nd node) loc() Location {
	if nd.src.at != nil {
		return *nd.src.at
	}
	p := nd.key
	if p == nil {
		p = nd.n
	}
	if p == nil {
		return Location{File: nd.src.name}
	}
	return Location{File: nd.src.name, Line: p.Line, Column: p.Column}
}

// A union is a union of type expressions (atoms), without duplicates.
type union []string

func (u union) String() string {
	if len(u) == 0 {
		return "Never"
	}
	for _, a := range u {
		if a == "Any" {
			return "Any"
		}
	}
	return strings.Join(u, " | ")
}

func (u union) add(atoms ...string) union {
	out := append(union(nil), u...)
	for _, a := range atoms {
		if a == "" {
			continue
		}
		dup := false
		for _, b := range out {
			if a == b {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, a)
		}
	}
	// None last.
	for i, a := range out {
		if a == "None" && i != len(out)-1 {
			out = append(append(out[:i:i], out[i+1:]...), "None")
			break
		}
	}
	return out
}

func (u union) has(atom string) bool {
	for _, a := range u {
		if a == atom {
			return true
		}
	}
	return false
}

func (u union) withoutNone() union {
	var out union
	for _, a := range u {
		if a != "None" {
			out = append(out, a)
		}
	}
	return out
}

// A mapped type is the result of mapping a schema.
type mapped struct {
	read      union
	assign    union // the accepted type; ignored if readOnly
	readOnly  bool  // values of the type accept nothing
	container bool  // a record, list or map: a field reads it without None, and accepts None
	record    *record
	doc       string // the schema's documentation
}

func anyType() *mapped { return &mapped{read: union{"Any"}, assign: union{"Any"}} }

// shape returns the type of a dict-shape key of the type.
func (m *mapped) shape() union {
	if m.readOnly {
		return m.read
	}
	return m.assign
}

// A record is a declared record and its dict shape.
type record struct {
	id       int
	want     string // the wanted name
	forced   bool   // the name is an export's
	name     string // the final name
	nd       node
	doc      string
	fields   []*field
	readOnly bool
	base     string
	extra    *mapped  // extra fields (additionalProperties), or nil
	alias    []string // other exports naming this record
}

func (r *record) ref() string     { return fmt.Sprintf("\x00%d\x00", r.id) }
func (r *record) dictRef() string { return fmt.Sprintf("\x00%dD\x00", r.id) }

// A field is a field of a record, and a key of its dict shape.
type field struct {
	name     string
	read     union
	assign   union // nil: read-only
	shape    union
	required bool
	doc      string
	loc      Location
}

// An alias is a declared type alias.
type alias struct {
	id     int
	want   string
	forced bool
	name   string
	expr   union
	doc    string
	loc    Location
}

func (a *alias) ref() string { return fmt.Sprintf("\x00%dA\x00", a.id) }

type generator struct {
	opts        *Options
	rewriteKeys []string
	rewrites    map[string]*yaml.Node

	rewritten map[*yaml.Node]*yaml.Node
	merged    map[*yaml.Node]*yaml.Node
	records   map[*yaml.Node]*record
	named     map[*yaml.Node]*mapped
	active    map[*yaml.Node]bool

	nextID   int
	decls    []any // *record or *alias, in order
	loads    map[string][2]string
	warnings []string
	sources  map[*Source]bool
	exports  map[string]string // export name => expression of its declaration
	err      error
}

func newGenerator(opts *Options) (*generator, error) {
	g := &generator{
		opts:      opts,
		rewrites:  make(map[string]*yaml.Node),
		rewritten: make(map[*yaml.Node]*yaml.Node),
		merged:    make(map[*yaml.Node]*yaml.Node),
		records:   make(map[*yaml.Node]*record),
		named:     make(map[*yaml.Node]*mapped),
		active:    make(map[*yaml.Node]bool),
		loads:     make(map[string][2]string),
		sources:   make(map[*Source]bool),
		exports:   make(map[string]string),
	}
	for k, v := range opts.Rewrites {
		n, err := parseJSON(v)
		if err != nil {
			return nil, fmt.Errorf("rewrite %s: %v", k, err)
		}
		if n.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("rewrite %s: want an object", k)
		}
		g.rewrites[k] = n
		g.rewriteKeys = append(g.rewriteKeys, k)
	}
	sort.Strings(g.rewriteKeys)
	return g, nil
}

func (g *generator) warnf(nd node, format string, args ...any) {
	g.warnings = append(g.warnings, nd.loc().String()+": "+fmt.Sprintf(format, args...))
}

func (g *generator) errorf(nd node, format string, args ...any) {
	if g.err == nil {
		g.err = fmt.Errorf("%s: %s", nd.loc(), fmt.Sprintf(format, args...))
	}
}

func (g *generator) generate(exports map[string]Ref) (*Module, error) {
	names := make([]string, 0, len(exports))
	for name := range exports {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !types.IsIdentifier(name) || iface.IsUniversal(iface.FileOptions(), name) {
			return nil, fmt.Errorf("invalid export name %q", name)
		}
		ref := exports[name]
		if ref.Source == nil {
			return nil, fmt.Errorf("export %s: no source", name)
		}
		g.sources[ref.Source] = true
		if ref.Document < 0 || ref.Document >= len(ref.Source.docs) {
			return nil, fmt.Errorf("export %s: %s has no document %d", name, ref.Source.name, ref.Document)
		}
		n, err := resolvePointer(ref.Source.docs[ref.Document], ref.Pointer)
		if err != nil {
			return nil, fmt.Errorf("export %s: %s: %v", name, ref.Source.name, err)
		}
		nd := node{n: n, src: ref.Source, doc: ref.Document}
		if len(ref.Patch) > 0 {
			p, err := parseJSON(ref.Patch)
			if err != nil {
				return nil, fmt.Errorf("export %s: invalid merge patch: %v", name, err)
			}
			nd.n = mergePatch(n, p)
		}
		g.export(name, nd)
		if g.err != nil {
			return nil, g.err
		}
	}
	return g.write(names)
}

// export declares an export.
func (g *generator) export(name string, nd node) {
	// Follow plain references, so that the export names the
	// schema itself.
	for i := 0; i < 100; i++ {
		n := g.rewrite(nd)
		ref := get(n, "$ref")
		if ref == nil || ref.Kind != yaml.ScalarNode || len(n.Content) != 2 {
			break
		}
		target, ok := g.resolveRef(nd, ref.Value)
		if !ok {
			break
		}
		nd = target
	}
	n := g.rewrite(nd)
	if r := g.records[n]; r != nil {
		if !r.forced {
			// A record reached from an earlier export.
			r.want, r.forced = name, true
		} else {
			// Another export names the same record.
			r.alias = append(r.alias, name)
		}
		g.exports[name] = r.ref()
		return
	}
	if g.isRecord(nd) {
		m := g.recordType(nd, name, true)
		g.exports[name] = m.record.ref()
		return
	}
	m := g.typeOf(nd, name)
	a := &alias{id: g.newID(), want: name, forced: true, expr: m.read, doc: m.doc, loc: nd.loc()}
	g.decls = append(g.decls, a)
	g.exports[name] = a.ref()
}

func (g *generator) newID() int { g.nextID++; return g.nextID }

// rewrite returns the schema after keyword rewrites.
func (g *generator) rewrite(nd node) *yaml.Node {
	n := deref(nd.n)
	if n == nil || n.Kind != yaml.MappingNode || len(g.rewrites) == 0 {
		return n
	}
	if r, ok := g.rewritten[n]; ok {
		return r
	}
	out := n
	for _, k := range g.rewriteKeys {
		v := get(out, k)
		if v == nil || v.Kind != yaml.ScalarNode || v.Value != "true" {
			continue
		}
		out = mergePatch(without(out, k), g.rewrites[k])
		out.Line, out.Column = n.Line, n.Column
	}
	g.rewritten[n] = out
	g.rewritten[out] = out
	return out
}

var defRE = regexp.MustCompile(`^#/(?:\$defs|definitions|components/schemas)/([^/]+)$`)

// resolveRef resolves a $ref within the source of nd.
func (g *generator) resolveRef(nd node, ref string) (node, bool) {
	if !strings.HasPrefix(ref, "#") {
		g.warnf(nd, "$ref %q is not within the document; mapped to Any", ref)
		return node{}, false
	}
	if ref != "#" && !strings.HasPrefix(ref, "#/") {
		g.warnf(nd, "$ref %q: anchors are not supported; mapped to Any", ref)
		return node{}, false
	}
	n, err := resolvePointer(nd.src.docs[nd.doc], ref)
	if err != nil {
		g.warnf(nd, "$ref %q: %v; mapped to Any", ref, err)
		return node{}, false
	}
	out := node{n: n, src: nd.src, doc: nd.doc}
	// The key of the definition, for its location.
	if i := strings.LastIndex(ref, "/"); i > 0 {
		if parent, err := resolvePointer(nd.src.docs[nd.doc], ref[:i]); err == nil {
			tok := strings.ReplaceAll(strings.ReplaceAll(ref[i+1:], "~1", "/"), "~0", "~")
			out.key, _ = lookup(parent, tok)
		}
	}
	return out, true
}

// refName returns the name hint of the target of a $ref.
func refName(ref string) string {
	if m := defRE.FindStringSubmatch(ref); m != nil {
		key := strings.ReplaceAll(strings.ReplaceAll(m[1], "~1", "/"), "~0", "~")
		if i := strings.LastIndex(key, "."); i >= 0 && i < len(key)-1 {
			key = key[i+1:]
		}
		return identName(key)
	}
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		return identName(ref[i+1:])
	}
	return ""
}

// annotation keywords: a $ref with only these siblings is the
// referenced type.
var annotations = map[string]bool{
	"$ref": true, "description": true, "title": true, "default": true, "deprecated": true,
	"examples": true, "example": true, "$comment": true, "readOnly": true, "writeOnly": true,
	"x-starlark-name": true,
}

// typeOf maps a schema to its read and assignment types. Inline
// records are named after hint.
func (g *generator) typeOf(nd node, hint string) *mapped {
	n := g.rewrite(nd)
	nd.n = n
	if n == nil {
		return anyType()
	}
	if n.Kind == yaml.ScalarNode && n.Tag == "!!bool" {
		if n.Value == "false" {
			return &mapped{read: union{"Never"}, assign: union{"Never"}}
		}
		return anyType()
	}
	if n.Kind != yaml.MappingNode {
		g.warnf(nd, "a schema must be an object or a boolean; mapped to Any")
		return anyType()
	}
	doc := docOf(n)
	if t := get(n, "x-starlark-type"); t != nil {
		m := g.vendorType(nd, t, get(n, "x-starlark-assign"))
		m.doc = doc
		return m
	}
	if g.active[n] {
		// A cycle through schemas that are not records.
		return anyType()
	}
	g.active[n] = true
	defer delete(g.active, n)

	if ref := get(n, "$ref"); ref != nil && ref.Kind == yaml.ScalarNode {
		target, ok := g.resolveRef(nd, ref.Value)
		if !ok {
			return anyType()
		}
		siblings := false
		for i := 0; i+1 < len(n.Content); i += 2 {
			if !annotations[n.Content[i].Value] {
				siblings = true
			}
		}
		if !siblings || nd.src.dialect == OpenAPI30 {
			m := g.namedType(target, refName(ref.Value))
			if doc != "" {
				c := *m
				c.doc = doc
				m = &c
			}
			return m
		}
		// $ref with constraints: the conjunction.
		return g.typeOf(node{n: g.mergeAllOf(nd, true), src: nd.src, doc: nd.doc, key: nd.key}, hint)
	}
	if get(n, "allOf") != nil {
		return g.typeOf(node{n: g.mergeAllOf(nd, false), src: nd.src, doc: nd.doc, key: nd.key}, hint)
	}
	for _, kw := range []string{"oneOf", "anyOf"} {
		alts := get(n, kw)
		if alts == nil || alts.Kind != yaml.SequenceNode || trivialAlternatives(alts) {
			continue
		}
		m := &mapped{doc: doc}
		hasProps := get(n, "properties") != nil
		for _, alt := range alts.Content {
			alt = deref(alt)
			var am *mapped
			if hasProps {
				// Properties shared by the alternatives.
				merged := g.merged[alt]
				if merged == nil {
					base := without(without(n, "oneOf"), "anyOf")
					merged = g.mergeNodes(node{n: base, src: nd.src, doc: nd.doc}, []*yaml.Node{base, alt})
					g.merged[alt] = merged
				}
				am = g.typeOf(node{n: merged, src: nd.src, doc: nd.doc, key: nd.key}, hint)
			} else {
				am = g.typeOf(node{n: alt, src: nd.src, doc: nd.doc}, hint)
			}
			m.join(am)
		}
		if nullable(nd) {
			m.read = m.read.add("None")
			m.assign = m.assign.add("None")
		}
		return m
	}
	m := g.plainType(nd, hint)
	m.doc = doc
	if nullable(nd) {
		m.read = m.read.add("None")
		m.assign = m.assign.add("None")
	}
	return m
}

// join adds the alternative am to the union m.
func (m *mapped) join(am *mapped) {
	m.read = m.read.add(am.read...)
	if am.readOnly {
		m.assign = m.assign.add(am.read...)
	} else {
		m.assign = m.assign.add(am.assign...)
	}
	if am.container {
		m.container = true
	}
}

// trivialAlternatives reports whether the alternatives of a oneOf or
// anyOf only constrain the schema they are in (such as alternative
// sets of required properties), without types of their own.
func trivialAlternatives(alts *yaml.Node) bool {
	for _, alt := range alts.Content {
		alt = deref(alt)
		if alt.Kind != yaml.MappingNode {
			return false
		}
		for i := 0; i+1 < len(alt.Content); i += 2 {
			switch alt.Content[i].Value {
			case "required", "description", "title", "not", "minProperties", "maxProperties", "$comment":
			default:
				return false
			}
		}
	}
	return true
}

// nullable reports whether the schema admits null by the OpenAPI 3.0
// keyword nullable.
func nullable(nd node) bool {
	if nd.src.dialect != OpenAPI30 {
		return false
	}
	v := get(nd.n, "nullable")
	return v != nil && v.Value == "true"
}

// namedType maps the target of a $ref, memoized, naming it hint
// unless it has a title or x-starlark-name.
func (g *generator) namedType(nd node, hint string) *mapped {
	n := g.rewrite(nd)
	if m := g.named[n]; m != nil {
		return m
	}
	if g.isRecord(nd) {
		m := g.recordType(nd, hint, false)
		g.named[n] = m
		return m
	}
	m := g.typeOf(nd, hint)
	if g.active[n] {
		return m
	}
	// A named schema that is not a record is a type alias, if its
	// read and assignment types are the same.
	if name := nameOf(n, hint); name != "" && !m.readOnly && m.read.String() == m.assign.String() && simpleAlias(m) {
		a := &alias{id: g.newID(), want: name, expr: m.read, doc: m.doc, loc: nd.loc()}
		g.decls = append(g.decls, a)
		c := *m
		c.read, c.assign = union{a.ref()}, union{a.ref()}
		if m.read.has("None") {
			c.read = c.read.add("None")
			c.assign = c.assign.add("None")
			a.expr = m.read.withoutNone()
		}
		m = &c
	}
	g.named[n] = m
	return m
}

// simpleAlias reports whether a type is worth an alias: not Any, and
// not a single primitive.
func simpleAlias(m *mapped) bool {
	r := m.read.withoutNone()
	if len(r) == 0 {
		return false
	}
	if len(r) == 1 {
		switch r[0] {
		case "Any", "Never":
			return false
		}
	}
	return true
}

// nameOf returns the wanted name of a schema: its x-starlark-name or
// title, or else hint.
func nameOf(n *yaml.Node, hint string) string {
	if v := get(n, "x-starlark-name"); v != nil && v.Kind == yaml.ScalarNode && v.Value != "" {
		return v.Value
	}
	if v := get(n, "title"); v != nil && v.Kind == yaml.ScalarNode && v.Value != "" {
		if name := identName(v.Value); name != "" {
			return name
		}
	}
	return hint
}

// isRecord reports whether a schema maps to a record: an object with
// properties, perhaps through allOf.
func (g *generator) isRecord(nd node) bool {
	n := g.rewrite(nd)
	if n == nil || n.Kind != yaml.MappingNode || get(n, "x-starlark-type") != nil {
		return false
	}
	if get(n, "allOf") != nil {
		return g.isRecord(node{n: g.mergeAllOf(nd, false), src: nd.src, doc: nd.doc})
	}
	for _, kw := range []string{"oneOf", "anyOf"} {
		if alts := get(n, kw); alts != nil && alts.Kind == yaml.SequenceNode && !trivialAlternatives(alts) {
			return false
		}
	}
	if get(n, "$ref") != nil || get(n, "enum") != nil || get(n, "const") != nil {
		return false
	}
	props := get(n, "properties")
	if props == nil || props.Kind != yaml.MappingNode || len(props.Content) == 0 {
		return false
	}
	ts := typeNames(n)
	return len(ts) == 0 || len(ts) == 1 && ts[0] == "object" || len(ts) == 2 && (ts[0] == "object" && ts[1] == "null" || ts[0] == "null" && ts[1] == "object")
}

// typeNames returns the values of the type keyword.
func typeNames(n *yaml.Node) []string {
	t := get(n, "type")
	if t == nil {
		return nil
	}
	if t.Kind == yaml.ScalarNode {
		return []string{t.Value}
	}
	var out []string
	for _, c := range t.Content {
		out = append(out, deref(c).Value)
	}
	return out
}

// mergeAllOf returns the schema that combines the members of the
// allOf of a schema (or, if ref, its $ref) with the schema's own
// keywords, memoized.
func (g *generator) mergeAllOf(nd node, ref bool) *yaml.Node {
	n := g.rewrite(nd)
	if m := g.merged[n]; m != nil {
		return m
	}
	var members []*yaml.Node
	own := n
	if ref {
		own = without(n, "$ref")
		members = append(members, own, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "$ref"}, get(n, "$ref"),
		}})
	} else {
		own = without(n, "allOf")
		members = append(members, own)
		for _, c := range get(n, "allOf").Content {
			members = append(members, deref(c))
		}
	}
	out := g.mergeNodes(nd, members)
	g.merged[n] = out
	return out
}

// mergeNodes merges schemas: their properties (a property of several
// is the allOf of its schemas), required properties, and other
// keywords (the first wins). References are followed.
func (g *generator) mergeNodes(nd node, members []*yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: nd.n.Line, Column: nd.n.Column}
	props := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	var required []*yaml.Node
	seenReq := make(map[string]bool)
	has := func(key string) bool { _, v := lookup(out, key); return v != nil }
	var visit func(m *yaml.Node, depth int)
	visit = func(m *yaml.Node, depth int) {
		m = g.rewrite(node{n: m, src: nd.src, doc: nd.doc})
		if m == nil || m.Kind != yaml.MappingNode || depth > 50 {
			return
		}
		if ref := get(m, "$ref"); ref != nil {
			if target, ok := g.resolveRef(nd, ref.Value); ok {
				visit(target.n, depth+1)
			}
		}
		if all := get(m, "allOf"); all != nil && all.Kind == yaml.SequenceNode {
			for _, c := range all.Content {
				visit(deref(c), depth+1)
			}
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			k, v := m.Content[i], deref(m.Content[i+1])
			switch k.Value {
			case "$ref", "allOf":
			case "properties":
				if v.Kind != yaml.MappingNode {
					continue
				}
				for j := 0; j+1 < len(v.Content); j += 2 {
					pk, pv := v.Content[j], v.Content[j+1]
					idx := -1
					for x := 0; x < len(props.Content); x += 2 {
						if props.Content[x].Value == pk.Value {
							idx = x
						}
					}
					if idx < 0 {
						props.Content = append(props.Content, pk, pv)
						continue
					}
					prev := props.Content[idx+1]
					props.Content[idx+1] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: prev.Line, Column: prev.Column, Content: []*yaml.Node{
						{Kind: yaml.ScalarNode, Value: "allOf"},
						{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{prev, pv}},
					}}
				}
			case "required":
				for _, r := range v.Content {
					if !seenReq[r.Value] {
						seenReq[r.Value] = true
						required = append(required, r)
					}
				}
			default:
				if !has(k.Value) {
					out.Content = append(out.Content, k, v)
				}
			}
		}
	}
	for _, m := range members {
		visit(m, 0)
	}
	if len(props.Content) > 0 {
		out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "properties"}, props)
	}
	if len(required) > 0 {
		out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "required"}, &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: required})
	}
	g.rewritten[out] = out
	return out
}

// plainType maps a schema without references or combinators.
func (g *generator) plainType(nd node, hint string) *mapped {
	n := nd.n
	if e := get(n, "enum"); e != nil && e.Kind == yaml.SequenceNode {
		return literalType(e.Content)
	}
	if c := get(n, "const"); c != nil {
		return literalType([]*yaml.Node{c})
	}
	ts := typeNames(n)
	if len(ts) == 0 {
		switch {
		case get(n, "properties") != nil || get(n, "additionalProperties") != nil || get(n, "patternProperties") != nil:
			ts = []string{"object"}
		case get(n, "items") != nil || get(n, "prefixItems") != nil:
			ts = []string{"array"}
		default:
			return anyType()
		}
	}
	m := new(mapped)
	for _, t := range ts {
		var tm *mapped
		switch t {
		case "string":
			tm = &mapped{read: union{"str"}, assign: union{"str"}}
		case "integer":
			tm = &mapped{read: union{"int"}, assign: union{"int"}}
		case "number":
			tm = &mapped{read: union{"int", "float"}, assign: union{"int", "float"}}
		case "boolean":
			tm = &mapped{read: union{"bool"}, assign: union{"bool"}}
		case "null":
			tm = &mapped{read: union{"None"}, assign: union{"None"}}
		case "array":
			tm = g.arrayType(nd, hint)
		case "object":
			if g.isRecord(nd) {
				tm = g.recordType(nd, hint, false)
			} else {
				tm = g.mapType(nd, hint)
			}
		default:
			g.warnf(nd, "unknown type %q; mapped to Any", t)
			tm = anyType()
		}
		m.join(tm)
		if len(ts) == 1 {
			m.readOnly = tm.readOnly
			m.record = tm.record
		}
	}
	return m
}

// literalType maps the values of an enum or const.
func literalType(values []*yaml.Node) *mapped {
	var strs []string
	var u union
	for _, v := range values {
		v = deref(v)
		if v.Kind != yaml.ScalarNode {
			u = u.add("Any")
			continue
		}
		switch v.Tag {
		case "!!str":
			strs = append(strs, syntax.Quote(v.Value, false))
		case "!!int":
			u = u.add("int")
		case "!!float":
			u = u.add("float")
		case "!!bool":
			u = u.add("bool")
		case "!!null":
			u = u.add("None")
		default:
			strs = append(strs, syntax.Quote(v.Value, false))
		}
	}
	var lit union
	if len(strs) > 0 {
		lit = union{"Literal[" + strings.Join(strs, ", ") + "]"}
	}
	t := lit.add(u...)
	return &mapped{read: t, assign: t}
}

func (g *generator) arrayType(nd node, hint string) *mapped {
	items := get(nd.n, "items")
	var e *mapped
	if items == nil || items.Kind == yaml.SequenceNode {
		// No items, or the tuple form of older drafts.
		e = anyType()
	} else {
		e = g.typeOf(node{n: items, src: nd.src, doc: nd.doc}, hint)
	}
	m := &mapped{
		read:      union{"list[" + e.read.String() + "]"},
		container: true,
	}
	if e.readOnly {
		m.readOnly = true
		m.assign = m.read
	} else {
		m.assign = union{"Sequence[" + e.assign.String() + "]"}
	}
	return m
}

// mapType maps an object without properties: a dict.
func (g *generator) mapType(nd node, hint string) *mapped {
	var vals []*mapped
	if ap := get(nd.n, "additionalProperties"); ap != nil && ap.Kind == yaml.MappingNode {
		vals = append(vals, g.typeOf(node{n: ap, src: nd.src, doc: nd.doc}, hint))
	}
	if pp := get(nd.n, "patternProperties"); pp != nil && pp.Kind == yaml.MappingNode {
		for i := 1; i < len(pp.Content); i += 2 {
			vals = append(vals, g.typeOf(node{n: pp.Content[i], src: nd.src, doc: nd.doc}, hint))
		}
	}
	v := new(mapped)
	if len(vals) == 0 {
		v = anyType()
	}
	for _, vm := range vals {
		v.join(vm)
		if vm.readOnly {
			v.readOnly = true
		}
	}
	m := &mapped{read: union{"dict[str, " + v.read.String() + "]"}, container: true}
	if v.readOnly {
		m.readOnly = true
		m.assign = m.read
	} else {
		m.assign = union{"Mapping[str, " + v.assign.String() + "]"}
	}
	return m
}

// recordType returns the record of an object schema with properties,
// declaring it the first time.
func (g *generator) recordType(nd node, hint string, forced bool) *mapped {
	n := g.rewrite(nd)
	if get(n, "allOf") != nil {
		merged := g.mergeAllOf(nd, false)
		r := g.recordType(node{n: merged, src: nd.src, doc: nd.doc, key: nd.key}, hint, forced)
		g.records[n] = r.record
		return r
	}
	if r := g.records[n]; r != nil {
		return r.mapped()
	}
	want := hint
	if !forced {
		want = nameOf(n, hint)
	}
	if want == "" {
		want = "Object"
	}
	r := &record{id: g.newID(), want: want, forced: forced, nd: node{n: n, src: nd.src, doc: nd.doc, key: nd.key}, doc: docOf(n)}
	g.records[n] = r
	g.decls = append(g.decls, r)
	if v := get(n, "readOnly"); v != nil && v.Value == "true" {
		r.readOnly = true
	}
	if b := get(n, "x-starlark-base"); b != nil {
		expr, ok := g.vendorExpr(nd, b, "x-starlark-base")
		if ok {
			r.base = expr
		}
	}
	required := make(map[string]bool)
	if req := get(n, "required"); req != nil {
		for _, c := range req.Content {
			required[deref(c).Value] = true
		}
	}
	props := get(n, "properties")
	for i := 0; i+1 < len(props.Content); i += 2 {
		k, v := props.Content[i], deref(props.Content[i+1])
		pnd := node{n: v, src: nd.src, doc: nd.doc, key: k}
		m := g.typeOf(pnd, hintName(r, k.Value))
		f := &field{name: k.Value, required: required[k.Value], doc: m.doc, loc: pnd.loc()}
		f.read = m.read
		if !m.container && !f.required {
			f.read = f.read.add("None")
		}
		pv := g.rewrite(pnd)
		readOnly := r.readOnly || m.readOnly
		if ro := get(pv, "readOnly"); ro != nil && ro.Value == "true" {
			readOnly = true
		}
		if !readOnly {
			f.assign = m.assign
			if m.container || !f.required {
				f.assign = f.assign.add("None")
			}
		}
		f.shape = m.shape()
		r.fields = append(r.fields, f)
	}
	if ap := get(n, "additionalProperties"); ap != nil && !(ap.Kind == yaml.ScalarNode && ap.Value == "false") {
		if ap.Kind == yaml.MappingNode {
			r.extra = g.typeOf(node{n: ap, src: nd.src, doc: nd.doc}, r.want+"Value")
		} else {
			r.extra = anyType()
		}
	}
	return r.mapped()
}

// hintName returns the name hint of the schema of a property of a
// record: the record's name and the camel-cased property name.
func hintName(r *record, prop string) string {
	return r.want + camel(prop)
}

func (r *record) mapped() *mapped {
	m := &mapped{read: union{r.ref()}, container: true, record: r, doc: r.doc}
	if r.readOnly {
		m.readOnly = true
		m.assign = m.read
	} else {
		m.assign = union{r.ref(), r.dictRef()}
	}
	return m
}

// vendorType maps x-starlark-type (and x-starlark-assign).
func (g *generator) vendorType(nd node, t, assign *yaml.Node) *mapped {
	expr, ok := g.vendorExpr(nd, t, "x-starlark-type")
	if !ok {
		return anyType()
	}
	m := &mapped{read: union{expr}, assign: union{expr}}
	if assign != nil {
		if a, ok := g.vendorExpr(nd, assign, "x-starlark-assign"); ok {
			m.assign = union{a}
		}
	}
	return m
}

// vendorExpr reads a type expression in the form
// {"expr": "...", "load": {"Name": ["label", "symbol"]}}, or a
// plain string, registering its loads.
func (g *generator) vendorExpr(nd node, v *yaml.Node, kw string) (string, bool) {
	var expr string
	switch v.Kind {
	case yaml.ScalarNode:
		expr = v.Value
	case yaml.MappingNode:
		e := get(v, "expr")
		if e == nil || e.Kind != yaml.ScalarNode {
			g.errorf(nd, "%s: missing expr", kw)
			return "", false
		}
		expr = e.Value
		if l := get(v, "load"); l != nil {
			if l.Kind != yaml.MappingNode {
				g.errorf(nd, "%s: load must be an object", kw)
				return "", false
			}
			for i := 0; i+1 < len(l.Content); i += 2 {
				local, target := l.Content[i].Value, deref(l.Content[i+1])
				if target.Kind != yaml.SequenceNode || len(target.Content) != 2 {
					g.errorf(nd, "%s: load of %s: want [label, symbol]", kw, local)
					return "", false
				}
				ls := [2]string{deref(target.Content[0]).Value, deref(target.Content[1]).Value}
				if !types.IsIdentifier(local) {
					g.errorf(nd, "%s: invalid name %q", kw, local)
					return "", false
				}
				if prev, ok := g.loads[local]; ok && prev != ls {
					g.errorf(nd, "%s: %s is loaded as both %s %s and %s %s", kw, local, prev[0], prev[1], ls[0], ls[1])
					return "", false
				}
				g.loads[local] = ls
			}
		}
	default:
		g.errorf(nd, "%s: want a string or an object", kw)
		return "", false
	}
	if _, err := syntax.ParseExpr(nd.src.name, expr, 0); err != nil {
		// Type expressions use the expression syntax.
		g.errorf(nd, "%s: invalid type expression %q: %v", kw, expr, err)
		return "", false
	}
	return expr, true
}

// docOf returns the documentation of a schema: its description, its
// default, and whether it is deprecated.
func docOf(n *yaml.Node) string {
	var parts []string
	if d := get(n, "description"); d != nil && d.Kind == yaml.ScalarNode && strings.TrimSpace(d.Value) != "" {
		parts = append(parts, strings.TrimSpace(d.Value))
	}
	if d := get(n, "default"); d != nil {
		parts = append(parts, "Default: `"+jsonText(d)+"`.")
	}
	if d := get(n, "deprecated"); d != nil && d.Value == "true" {
		parts = append(parts, "Deprecated.")
	}
	return strings.Join(parts, "\n\n")
}

// camel returns s in camel case with an initial capital: the parts of
// s separated by characters other than letters and digits, each with
// an initial capital. "max-size" becomes "MaxSize".
func camel(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			up = true
			continue
		}
		if up {
			b.WriteRune(unicode.ToUpper(r))
			up = false
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// identName returns an identifier for a title or definition key: s
// itself if it is an identifier, or else s in camel case.
func identName(s string) string {
	if types.IsIdentifier(s) {
		return s
	}
	c := camel(s)
	if c == "" {
		return ""
	}
	if unicode.IsDigit([]rune(c)[0]) {
		c = "T" + c
	}
	return c
}
