// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package jsonschema computes Starlark types from JSON Schemas and
// OpenAPI schema objects.
//
// A program that embeds Starlark often describes the data its users
// write with schemas: JSON Schemas for configuration values, or the
// schema objects of an OpenAPI document for API objects. This package
// maps such schemas to the static types of package
// [go.starlark.net/types]: records and their dict-shape companions,
// literal types, unions and collections. The mapping is documented in
// doc/types.md ("Types from JSON Schema").
//
// [Load] parses a document (JSON or YAML, possibly several YAML
// documents) into a [Source]. [Generate] computes the types named by a
// set of exports, each a [Ref] to a schema within a source, as a
// [Module]: the text of an interface file (see package
// [go.starlark.net/types/iface]) that declares them, together with
// the schema location of each declaration. [Module.Load] loads that
// interface file, so a host can check its users' values at run time
// with the same types that the language server shows in the editor.
//
// Only the schemas reachable from the exports are mapped, so a large
// source, such as an OpenAPI document with thousands of definitions,
// costs only what is used. A [Cache] parses each source once, by
// content, and memoizes generated modules.
//
// This follows F# type providers, which compute types from external
// schemas inside the compiler with no generated code, and the
// x-go-type-style vendor keywords of OpenAPI generators, for what a
// schema can't express.
package jsonschema // import "go.starlark.net/types/jsonschema"

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

// A Dialect is the schema dialect of a source.
type Dialect string

const (
	// Draft2020 is JSON Schema 2020-12. It is the default.
	Draft2020 Dialect = "2020-12"
	// OpenAPI30 is the schema object of OpenAPI 3.0: a subset of
	// JSON Schema with nullable, in which a $ref ignores its
	// sibling keywords.
	OpenAPI30 Dialect = "openapi-3.0"
	// OpenAPI31 is the schema object of OpenAPI 3.1, which is JSON
	// Schema 2020-12.
	OpenAPI31 Dialect = "openapi-3.1"
)

// ParseDialect returns the dialect named by s: "2020-12" (or "", or
// the $schema URI of 2020-12), "openapi-3.0" or "openapi-3.1".
func ParseDialect(s string) (Dialect, error) {
	switch s {
	case "", "2020-12", "https://json-schema.org/draft/2020-12/schema":
		return Draft2020, nil
	case "openapi-3.0", "3.0":
		return OpenAPI30, nil
	case "openapi-3.1", "3.1":
		return OpenAPI31, nil
	}
	return "", fmt.Errorf("unknown schema dialect %q (want \"2020-12\", \"openapi-3.0\" or \"openapi-3.1\")", s)
}

// A Source is a parsed document of schemas: a JSON document or one or
// more YAML documents, with its dialect. A $ref resolves within the
// YAML document that contains it.
type Source struct {
	name    string
	dialect Dialect
	docs    []*yaml.Node // the root of each document
	key     string       // a hash of the name, contents and dialect

	// at, if non-nil, is the location of every schema of the source
	// (for a schema given inline, without a file).
	at *Location
}

// Load parses the contents of the named file, a JSON or YAML
// document (or a stream of YAML documents), as a source of schemas of
// the dialect.
func Load(name string, data []byte, dialect Dialect) (*Source, error) {
	if dialect == "" {
		dialect = Draft2020
	}
	if _, err := ParseDialect(string(dialect)); err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []*yaml.Node
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		root := &n
		if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
			root = root.Content[0]
		}
		docs = append(docs, root)
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("%s: no document", name)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%q\n%s\n", name, dialect)
	h.Write(data)
	return &Source{name: name, dialect: dialect, docs: docs, key: hex.EncodeToString(h.Sum(nil))}, nil
}

// Inline returns a source of a single schema given inline (as JSON),
// rather than in a file. Every declaration mapped from it is located
// at loc, if non-nil, such as where the host defines the schema.
func Inline(schema []byte, dialect Dialect, loc *Location) (*Source, error) {
	name := "<inline>"
	if loc != nil && loc.File != "" {
		name = loc.File
	}
	src, err := Load(name, schema, dialect)
	if err != nil {
		return nil, err
	}
	if loc != nil {
		l := *loc
		src.at = &l
		src.key += fmt.Sprintf("@%s:%d:%d", l.File, l.Line, l.Column)
	} else {
		src.at = &Location{}
	}
	return src, nil
}

// Name returns the file name of the source.
func (s *Source) Name() string { return s.name }

// Dialect returns the dialect of the source.
func (s *Source) Dialect() Dialect { return s.dialect }

// Documents returns the number of documents of the source.
func (s *Source) Documents() int { return len(s.docs) }

// A Ref refers to a schema: a JSON pointer within a document of a
// source, and an optional JSON Merge Patch (RFC 7386) applied to the
// schema before it is mapped.
type Ref struct {
	Source   *Source
	Document int    // the index of the YAML document (0 for JSON)
	Pointer  string // a JSON pointer (RFC 6901), such as "/$defs/Bed"; "" is the document
	Patch    []byte // a JSON Merge Patch, as JSON, or nil
}

// A Location is a position in a schema file. Line and Column are
// 1-based; 0 means unknown.
type Location struct {
	File   string
	Line   int
	Column int
}

func (l Location) String() string {
	switch {
	case l.Line == 0:
		return l.File
	case l.Column == 0:
		return fmt.Sprintf("%s:%d", l.File, l.Line)
	}
	return fmt.Sprintf("%s:%d:%d", l.File, l.Line, l.Column)
}

// Options configures [Generate].
type Options struct {
	// Name is the file name of the generated interface file, which
	// appears in the positions of its declarations. The default is
	// "schema.stari".
	Name string

	// Doc is the module docstring of the generated interface file.
	Doc string

	// Rewrites maps a vendor keyword to a schema fragment. A schema
	// in which the keyword has the value true is replaced by the
	// result of applying the fragment to it as a JSON Merge Patch
	// (RFC 7386), without the keyword: the fragment's keywords
	// replace the schema's, and a null removes one. This adapts
	// schemas that use a host's own vendor keywords, such as files
	// that a host's users write. For example,
	//
	//	"x-acme-int-or-string": {"anyOf": [{"type": "integer"}, {"type": "string"}], "type": null}
	//
	// Rewrites apply after an export's merge patch, and before the
	// x-starlark- keywords are read, so a fragment may contain them.
	// When a schema has several rewritten keywords, they apply in
	// the order of their names. A fragment's own rewritten keywords
	// are not rewritten again.
	Rewrites map[string]json.RawMessage
}

// A Module is the result of [Generate]: an interface file declaring
// the types of a set of exports, and the schema locations of its
// declarations.
type Module struct {
	// Name is the file name of the interface file (see [Options]).
	Name string
	// Source is the text of the interface file.
	Source []byte
	// Exports are the names of the exports, sorted.
	Exports []string
	// Types are the names of all the types the module declares:
	// the exports, the records and dict shapes reached from them,
	// and the aliases of named non-object schemas.
	Types []string
	// Loads are the labels that the interface file loads (from
	// x-starlark-type and x-starlark-base), sorted.
	Loads []string
	// Warnings describe schemas that could not be mapped exactly,
	// such as a $ref to another document, which is mapped to Any.
	Warnings []string

	lines   map[int]Location // by line of Source
	sources []*Source        // the sources used
}

// Location returns the schema location of the declaration on a line
// of the interface file (1-based).
func (m *Module) Location(line int) (Location, bool) {
	l, ok := m.lines[line]
	return l, ok
}

// Generate computes the types named by exports, a map from exported
// name to a schema reference, as an interface file. Each export that
// is an object with properties is a record of that name, with its
// dict shape NameDict; any other export is a type alias. The records
// and named schemas reached from the exports are declared too.
func Generate(exports map[string]Ref, opts *Options) (*Module, error) {
	if opts == nil {
		opts = new(Options)
	}
	g, err := newGenerator(opts)
	if err != nil {
		return nil, err
	}
	return g.generate(exports)
}

// A Cache parses each source once, by content, and memoizes the
// modules generated from them. It may be used concurrently.
type Cache struct {
	mu      sync.Mutex
	sources map[string]*sourceResult
	modules map[string]*moduleResult
}

type sourceResult struct {
	once sync.Once
	src  *Source
	err  error
}

type moduleResult struct {
	once sync.Once
	mod  *Module
	err  error
	used bool
}

// NewCache returns an empty cache.
func NewCache() *Cache {
	return &Cache{sources: make(map[string]*sourceResult), modules: make(map[string]*moduleResult)}
}

// Load is like the function [Load], but returns the same source for
// the same name, contents and dialect.
func (c *Cache) Load(name string, data []byte, dialect Dialect) (*Source, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%q\n%s\n", name, dialect)
	h.Write(data)
	key := hex.EncodeToString(h.Sum(nil))
	c.mu.Lock()
	r := c.sources[key]
	if r == nil {
		r = new(sourceResult)
		c.sources[key] = r
	}
	c.mu.Unlock()
	r.once.Do(func() { r.src, r.err = Load(name, data, dialect) })
	return r.src, r.err
}

// Inline is like the function [Inline], but returns the same source
// for the same arguments.
func (c *Cache) Inline(schema []byte, dialect Dialect, loc *Location) (*Source, error) {
	key := fmt.Sprintf("inline\x00%s\x00%v\x00%s", dialect, loc, schema)
	c.mu.Lock()
	r := c.sources[key]
	if r == nil {
		r = new(sourceResult)
		c.sources[key] = r
	}
	c.mu.Unlock()
	r.once.Do(func() { r.src, r.err = Inline(schema, dialect, loc) })
	return r.src, r.err
}

// Generate is like the function [Generate], but returns the same
// module for the same exports (by the contents of their sources) and
// options.
func (c *Cache) Generate(exports map[string]Ref, opts *Options) (*Module, error) {
	key := moduleKey(exports, opts)
	c.mu.Lock()
	r := c.modules[key]
	if r == nil {
		r = new(moduleResult)
		c.modules[key] = r
	}
	r.used = true
	c.mu.Unlock()
	r.once.Do(func() { r.mod, r.err = Generate(exports, opts) })
	return r.mod, r.err
}

// Prune drops the sources and modules not used since the previous
// call of Prune.
func (c *Cache) Prune() {
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := make(map[*Source]bool)
	for k, r := range c.modules {
		if !r.used {
			delete(c.modules, k)
			continue
		}
		r.used = false
		if r.mod != nil {
			for _, s := range r.mod.sources {
				keep[s] = true
			}
		}
	}
	for k, r := range c.sources {
		if r.src != nil && !keep[r.src] {
			delete(c.sources, k)
		}
	}
}

func moduleKey(exports map[string]Ref, opts *Options) string {
	h := sha256.New()
	names := make([]string, 0, len(exports))
	for name := range exports {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		r := exports[name]
		key := ""
		if r.Source != nil {
			key = r.Source.key
		}
		fmt.Fprintf(h, "%q %s %d %q %q\n", name, key, r.Document, r.Pointer, r.Patch)
	}
	if opts != nil {
		fmt.Fprintf(h, "name %q\ndoc %q\n", opts.Name, opts.Doc)
		keys := make([]string, 0, len(opts.Rewrites))
		for k := range opts.Rewrites {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(h, "rewrite %q %q\n", k, opts.Rewrites[k])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Pointers.

// resolvePointer returns the node at a JSON pointer within root.
func resolvePointer(root *yaml.Node, ptr string) (*yaml.Node, error) {
	if ptr == "" || ptr == "#" {
		return root, nil
	}
	ptr = strings.TrimPrefix(ptr, "#")
	if !strings.HasPrefix(ptr, "/") {
		return nil, fmt.Errorf("invalid JSON pointer %q", ptr)
	}
	n := root
	for _, tok := range strings.Split(ptr[1:], "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		n = deref(n)
		switch n.Kind {
		case yaml.MappingNode:
			_, v := lookup(n, tok)
			if v == nil {
				return nil, fmt.Errorf("JSON pointer %q: no key %q", ptr, tok)
			}
			n = v
		case yaml.SequenceNode:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(n.Content) {
				return nil, fmt.Errorf("JSON pointer %q: invalid index %q", ptr, tok)
			}
			n = n.Content[i]
		default:
			return nil, fmt.Errorf("JSON pointer %q: %q is not in an object or array", ptr, tok)
		}
	}
	return deref(n), nil
}

// deref follows YAML aliases.
func deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// lookup returns the key and value nodes of a key of a mapping.
func lookup(n *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	n = deref(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i], deref(n.Content[i+1])
		}
	}
	return nil, nil
}

func get(n *yaml.Node, key string) *yaml.Node {
	_, v := lookup(n, key)
	return v
}

// Merge patches (RFC 7386).

// parseJSON parses JSON (or YAML) text into a node.
func parseJSON(data []byte) (*yaml.Node, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(data, &n); err != nil {
		return nil, err
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
		return n.Content[0], nil
	}
	if n.Kind == 0 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	}
	return &n, nil
}

func isNull(n *yaml.Node) bool {
	n = deref(n)
	return n != nil && n.Kind == yaml.ScalarNode && n.Tag == "!!null"
}

// mergePatch applies a merge patch to target, returning a new node
// that shares the unchanged parts of target (with their positions).
func mergePatch(target, patch *yaml.Node) *yaml.Node {
	target, patch = deref(target), deref(patch)
	if patch.Kind != yaml.MappingNode {
		return patch
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if target != nil {
		out.Line, out.Column = target.Line, target.Column
	}
	if target != nil && target.Kind == yaml.MappingNode {
		out.Content = append(out.Content, target.Content...)
	}
	for i := 0; i+1 < len(patch.Content); i += 2 {
		k, v := patch.Content[i], patch.Content[i+1]
		idx := -1
		for j := 0; j+1 < len(out.Content); j += 2 {
			if out.Content[j].Value == k.Value {
				idx = j
				break
			}
		}
		if isNull(v) {
			if idx >= 0 {
				out.Content = append(out.Content[:idx:idx], out.Content[idx+2:]...)
			}
			continue
		}
		if idx >= 0 {
			out.Content[idx+1] = mergePatch(out.Content[idx+1], v)
		} else {
			out.Content = append(out.Content, k, mergePatch(nil, v))
		}
	}
	return out
}

// without returns a copy of the mapping n without the key.
func without(n *yaml.Node, key string) *yaml.Node {
	out := *n
	out.Content = nil
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value != key {
			out.Content = append(out.Content, n.Content[i], n.Content[i+1])
		}
	}
	return &out
}

// Values.

// toValue converts a node to a Go value as encoding/json would decode
// it (map[string]any, []any, string, float64 or int64, bool, nil).
func toValue(n *yaml.Node) any {
	n = deref(n)
	if n == nil {
		return nil
	}
	switch n.Kind {
	case yaml.MappingNode:
		m := make(map[string]any)
		for i := 0; i+1 < len(n.Content); i += 2 {
			m[n.Content[i].Value] = toValue(n.Content[i+1])
		}
		return m
	case yaml.SequenceNode:
		l := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			l = append(l, toValue(c))
		}
		return l
	case yaml.ScalarNode:
		var v any
		if err := n.Decode(&v); err == nil {
			switch v := v.(type) {
			case int:
				return int64(v)
			case uint64:
				return float64(v)
			}
			return v
		}
		return n.Value
	}
	return nil
}

// jsonText returns the compact JSON of a node.
func jsonText(n *yaml.Node) string {
	data, err := json.Marshal(toValue(n))
	if err != nil {
		return n.Value
	}
	return string(data)
}

var errNotFound = errors.New("not found")
