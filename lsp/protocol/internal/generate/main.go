// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command generate generates the Go types of the Language Server
// Protocol from the LSP meta model (metaModel.json).
//
// Usage (from the lsp/protocol directory, normally via go generate):
//
//	go run ./internal/generate [-model metaModel.json] [-out .]
//
// It writes tsprotocol.go (structures, enumerations and type aliases),
// tsjson.go (union types and their JSON marshalling) and tsmethods.go
// (method name constants and the method table).
//
// Conventions:
//   - Items marked "proposed" are omitted, as are union alternatives
//     and properties that refer to them.
//   - Structures become structs; extends and mixins become embedded
//     structs. Optional structure-typed properties are pointers;
//     other optional properties use omitempty (omitzero for unions).
//     Required "T | null" properties are pointers (or nil slices,
//     maps, unions) without omitempty, so that null is emitted.
//     Optional "T | null" properties with a scalar T are pointers too.
//   - Inline literal structures become named structs <Parent><Field>.
//   - Unions ("or" types) other than "T | null" become structs
//     Or_<A>_<B>... with a single Value field holding the concrete Go
//     value. Type aliases to unions become such structs with the
//     alias name. Unions nested in unions (directly or through an
//     alias) are flattened.
//   - TextDocumentContentChangeEvent is a single struct with an
//     optional Range, as in gopls.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("generate: ")
	modelFile := flag.String("model", "metaModel.json", "LSP meta model file")
	outDir := flag.String("out", ".", "output directory")
	flag.Parse()

	data, err := os.ReadFile(*modelFile)
	if err != nil {
		log.Fatal(err)
	}
	files, err := Generate(data)
	if err != nil {
		log.Fatal(err)
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(*outDir, name), files[name], 0o666); err != nil {
			log.Fatal(err)
		}
	}
}

// ---- meta model ----

type model struct {
	MetaData      struct{ Version string } `json:"metaData"`
	Requests      []*request               `json:"requests"`
	Notifications []*request               `json:"notifications"`
	Structures    []*structure             `json:"structures"`
	Enumerations  []*enumeration           `json:"enumerations"`
	TypeAliases   []*typeAlias             `json:"typeAliases"`
}

type request struct {
	Method              string `json:"method"`
	TypeName            string `json:"typeName"`
	MessageDirection    string `json:"messageDirection"`
	Params              *typ   `json:"params"`
	Result              *typ   `json:"result"`
	PartialResult       *typ   `json:"partialResult"`
	RegistrationOptions *typ   `json:"registrationOptions"`
	Documentation       string `json:"documentation"`
	Proposed            bool   `json:"proposed"`
	Deprecated          string `json:"deprecated"`

	notification bool
	goTypes      [4]string // params, result, partial result, registration options
}

type structure struct {
	Name          string      `json:"name"`
	Properties    []*property `json:"properties"`
	Extends       []*typ      `json:"extends"`
	Mixins        []*typ      `json:"mixins"`
	Documentation string      `json:"documentation"`
	Proposed      bool        `json:"proposed"`
	Deprecated    string      `json:"deprecated"`
}

type property struct {
	Name          string `json:"name"`
	Type          *typ   `json:"type"`
	Optional      bool   `json:"optional"`
	Documentation string `json:"documentation"`
	Proposed      bool   `json:"proposed"`
	Deprecated    string `json:"deprecated"`
}

type enumeration struct {
	Name                 string       `json:"name"`
	Type                 *typ         `json:"type"`
	Values               []*enumValue `json:"values"`
	SupportsCustomValues bool         `json:"supportsCustomValues"`
	Documentation        string       `json:"documentation"`
	Proposed             bool         `json:"proposed"`
	Deprecated           string       `json:"deprecated"`
}

type enumValue struct {
	Name          string          `json:"name"`
	Value         json.RawMessage `json:"value"`
	Documentation string          `json:"documentation"`
	Proposed      bool            `json:"proposed"`
	Deprecated    string          `json:"deprecated"`
}

type typeAlias struct {
	Name          string `json:"name"`
	Type          *typ   `json:"type"`
	Documentation string `json:"documentation"`
	Proposed      bool   `json:"proposed"`
	Deprecated    string `json:"deprecated"`
}

// typ is an LSP type expression.
type typ struct {
	Kind    string // base, reference, array, map, and, or, tuple, literal, stringLiteral, integerLiteral, booleanLiteral
	Name    string // base, reference
	Element *typ   // array
	Key     *typ   // map
	Value   *typ   // map
	Items   []*typ // and, or, tuple
	Props   []*property
	Literal any // stringLiteral, integerLiteral, booleanLiteral
}

func (t *typ) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind    string          `json:"kind"`
		Name    string          `json:"name"`
		Element *typ            `json:"element"`
		Key     *typ            `json:"key"`
		Value   json.RawMessage `json:"value"`
		Items   []*typ          `json:"items"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*t = typ{Kind: raw.Kind, Name: raw.Name, Element: raw.Element, Key: raw.Key, Items: raw.Items}
	switch raw.Kind {
	case "map":
		return json.Unmarshal(raw.Value, &t.Value)
	case "literal":
		var lit struct {
			Properties []*property `json:"properties"`
		}
		if err := json.Unmarshal(raw.Value, &lit); err != nil {
			return err
		}
		t.Props = lit.Properties
	case "stringLiteral", "integerLiteral", "booleanLiteral":
		return json.Unmarshal(raw.Value, &t.Literal)
	}
	return nil
}

// ---- generator ----

type generator struct {
	m       *model
	structs map[string]*structure
	enums   map[string]*enumeration
	aliases map[string]*typeAlias

	idents   map[string]string // Go identifier -> what defined it
	ors      map[string]*union // generated union types, by Go name
	literals map[*typ]string   // names of literal structs

	decls   bytes.Buffer // tsprotocol.go declarations
	pending []func()     // literal structs to emit after the current declaration
}

// union is a generated union type.
type union struct {
	name     string
	doc      string
	alts     []*alt
	isAlias  bool // declared from a type alias (doc goes in tsprotocol.go)
	original string
}

type alt struct {
	name     string   // name used in the union name
	goType   string   // Go type of Value
	kinds    string   // JSON kinds: subset of `{["0t`, or "*" for any
	required []string // for objects: required JSON properties
	literals []string // for objects: pairs of property name, required string literal value
}

const specialChangeEvent = "TextDocumentContentChangeEvent"

// Generate generates the Go files from the JSON meta model, returning
// a map from file name to gofmt'ed contents.
func Generate(metaModel []byte) (map[string][]byte, error) {
	var m model
	if err := json.Unmarshal(metaModel, &m); err != nil {
		return nil, fmt.Errorf("parsing meta model: %v", err)
	}
	for _, n := range m.Notifications {
		n.notification = true
	}
	g := &generator{
		m:        &m,
		structs:  make(map[string]*structure),
		enums:    make(map[string]*enumeration),
		aliases:  make(map[string]*typeAlias),
		idents:   make(map[string]string),
		ors:      make(map[string]*union),
		literals: make(map[*typ]string),
	}
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				if e, ok := r.(genError); ok {
					err = e
					return
				}
				panic(r)
			}
		}()
		g.filter()
		g.genProtocol()
	}()
	if err != nil {
		return nil, err
	}

	files := map[string][]byte{}
	var src [3]string
	func() {
		defer func() {
			if r := recover(); r != nil {
				if e, ok := r.(genError); ok {
					err = e
					return
				}
				panic(r)
			}
		}()
		src[0] = g.decls.String()
		src[1] = g.genJSON()
		src[2] = g.genMethods()
	}()
	if err != nil {
		return nil, err
	}
	for i, name := range []string{"tsprotocol.go", "tsjson.go", "tsmethods.go"} {
		body := src[i]
		var buf bytes.Buffer
		buf.WriteString(header(m.MetaData.Version))
		buf.WriteString(body)
		out, err := format.Source(buf.Bytes())
		if err != nil {
			return nil, fmt.Errorf("formatting %s: %v\n%s", name, err, numbered(buf.String()))
		}
		files[name] = out
	}
	return files, nil
}

type genError string

func (e genError) Error() string { return string(e) }

func fail(format string, args ...any) { panic(genError(fmt.Sprintf(format, args...))) }

func numbered(s string) string {
	var b strings.Builder
	for i, line := range strings.Split(s, "\n") {
		fmt.Fprintf(&b, "%5d  %s\n", i+1, line)
	}
	return b.String()
}

func header(version string) string {
	return `// Code generated by go run ./internal/generate from metaModel.json; DO NOT EDIT.

// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// LSP meta model version ` + version + `.

package protocol

`
}

// filter removes proposed items and indexes the rest.
func (g *generator) filter() {
	m := g.m
	var structs []*structure
	for _, s := range m.Structures {
		if !s.Proposed {
			structs = append(structs, s)
			g.structs[s.Name] = s
		}
	}
	m.Structures = structs
	var enums []*enumeration
	for _, e := range m.Enumerations {
		if e.Proposed {
			continue
		}
		var vals []*enumValue
		for _, v := range e.Values {
			if !v.Proposed {
				vals = append(vals, v)
			}
		}
		e.Values = vals
		enums = append(enums, e)
		g.enums[e.Name] = e
	}
	m.Enumerations = enums
	var aliases []*typeAlias
	for _, a := range m.TypeAliases {
		if !a.Proposed {
			aliases = append(aliases, a)
			g.aliases[a.Name] = a
		}
	}
	m.TypeAliases = aliases
	filterReqs := func(rs []*request) []*request {
		var out []*request
		for _, r := range rs {
			if !r.Proposed {
				out = append(out, r)
			}
		}
		return out
	}
	m.Requests = filterReqs(m.Requests)
	m.Notifications = filterReqs(m.Notifications)

	// Remove proposed properties and properties/alternatives referring
	// to excluded types.
	var filterProps func(props []*property) []*property
	var filterType func(t *typ) *typ
	filterType = func(t *typ) *typ {
		if t == nil {
			return nil
		}
		switch t.Kind {
		case "reference":
			if g.structs[t.Name] == nil && g.enums[t.Name] == nil && g.aliases[t.Name] == nil {
				return nil
			}
		case "array":
			if t.Element = filterType(t.Element); t.Element == nil {
				return nil
			}
		case "map":
			t.Key = filterType(t.Key)
			t.Value = filterType(t.Value)
			if t.Key == nil || t.Value == nil {
				return nil
			}
		case "or":
			var items []*typ
			for _, it := range t.Items {
				if it = filterType(it); it != nil {
					items = append(items, it)
				}
			}
			if len(items) == 0 {
				return nil
			}
			t.Items = items
		case "and", "tuple":
			for _, it := range t.Items {
				if filterType(it) == nil {
					return nil
				}
			}
		case "literal":
			t.Props = filterProps(t.Props)
		}
		return t
	}
	filterProps = func(props []*property) []*property {
		var out []*property
		for _, p := range props {
			if p.Proposed {
				continue
			}
			if p.Type = filterType(p.Type); p.Type != nil {
				out = append(out, p)
			}
		}
		return out
	}
	for _, s := range m.Structures {
		s.Properties = filterProps(s.Properties)
		for _, e := range append(append([]*typ(nil), s.Extends...), s.Mixins...) {
			if filterType(e) == nil {
				fail("structure %s embeds excluded type %s", s.Name, e.Name)
			}
		}
	}
	for _, a := range m.TypeAliases {
		if a.Type = filterType(a.Type); a.Type == nil {
			fail("alias %s refers to excluded types", a.Name)
		}
	}
	for _, r := range append(append([]*request(nil), m.Requests...), m.Notifications...) {
		r.Params = filterType(r.Params)
		r.Result = filterType(r.Result)
		r.PartialResult = filterType(r.PartialResult)
		r.RegistrationOptions = filterType(r.RegistrationOptions)
	}
}

// define records a Go identifier, failing on duplicates.
func (g *generator) define(name, what string) {
	if prev, ok := g.idents[name]; ok {
		fail("duplicate Go identifier %s (%s and %s)", name, prev, what)
	}
	g.idents[name] = what
}

// ---- names ----

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// goFieldName converts an LSP property name to a Go field name.
func goFieldName(s string) string {
	var words []string
	start := 0
	for i := 1; i <= len(s); i++ {
		if i == len(s) || unicode.IsUpper(rune(s[i])) {
			words = append(words, s[start:i])
			start = i
		}
	}
	var b strings.Builder
	for _, w := range words {
		switch strings.ToLower(w) {
		case "uri":
			w = "URI"
		case "uris":
			w = "URIs"
		case "id":
			w = "ID"
		case "ids":
			w = "IDs"
		}
		b.WriteString(upperFirst(w))
	}
	return b.String()
}

// goTypeName converts an LSP type name to a Go type name.
func goTypeName(s string) string {
	if strings.HasPrefix(s, "_") {
		return "X" + s[1:]
	}
	return s
}

// methodConstName converts an LSP method to a Go constant name.
func methodConstName(method string) string {
	method = strings.TrimPrefix(method, "$/")
	var b strings.Builder
	b.WriteString("Method")
	for _, part := range strings.Split(method, "/") {
		b.WriteString(upperFirst(part))
	}
	return b.String()
}

var baseTypes = map[string]string{
	"integer":     "int32",
	"uinteger":    "uint32",
	"decimal":     "float64",
	"string":      "string",
	"boolean":     "bool",
	"DocumentUri": "DocumentURI",
	"URI":         "URI",
	"RegExp":      "string",
}

// ---- type mapping ----

func isNull(t *typ) bool { return t.Kind == "base" && t.Name == "null" }

// unalias follows type aliases whose target is a single reference.
func (g *generator) unalias(t *typ) *typ {
	for t.Kind == "reference" {
		a := g.aliases[t.Name]
		if a == nil || a.Type.Kind != "reference" {
			break
		}
		t = a.Type
	}
	return t
}

// isStruct reports whether t maps to a Go struct (not a union).
func (g *generator) isStruct(t *typ) bool {
	t = g.unalias(t)
	switch t.Kind {
	case "literal":
		return true
	case "reference":
		return g.structs[t.Name] != nil || t.Name == specialChangeEvent
	}
	return false
}

// isUnionAlias reports whether t is a reference to an alias of a union
// that is generated as a union type.
func (g *generator) isUnionAlias(t *typ) bool {
	t = g.unalias(t)
	if t.Kind != "reference" {
		return false
	}
	a := g.aliases[t.Name]
	return a != nil && a.Type.Kind == "or" && !isSpecialAlias(a.Name)
}

func isSpecialAlias(name string) bool {
	switch name {
	case "LSPAny", "LSPObject", "LSPArray", specialChangeEvent:
		return true
	}
	return false
}

// goType returns the Go type for t in a value position (array element,
// map value, union alternative). parent and field name literal structs.
func (g *generator) goType(t *typ, parent, field string) string {
	switch t.Kind {
	case "base":
		if gt, ok := baseTypes[t.Name]; ok {
			return gt
		}
		fail("unknown base type %s", t.Name)
	case "reference":
		switch t.Name {
		case "LSPAny":
			return "any"
		case "LSPObject":
			return "map[string]any"
		case "LSPArray":
			return "[]any"
		}
		if a := g.aliases[t.Name]; a != nil && a.Type.Kind == "reference" {
			return g.goType(a.Type, parent, field)
		}
		return goTypeName(t.Name)
	case "array":
		return "[]" + g.goType(t.Element, parent, field)
	case "map":
		return "map[" + g.goType(t.Key, parent, field) + "]" + g.goType(t.Value, parent, field)
	case "tuple":
		elem := g.goType(t.Items[0], parent, field)
		for _, it := range t.Items[1:] {
			if g.goType(it, parent, field) != elem {
				return "[]any"
			}
		}
		return fmt.Sprintf("[%d]%s", len(t.Items), elem)
	case "stringLiteral":
		return "string"
	case "integerLiteral":
		return "int32"
	case "booleanLiteral":
		return "bool"
	case "literal":
		return g.literalStruct(t, parent, field)
	case "or":
		var items []*typ
		nullable := false
		for _, it := range t.Items {
			if isNull(it) {
				nullable = true
			} else {
				items = append(items, it)
			}
		}
		if len(items) == 1 {
			gt := g.goType(items[0], parent, field)
			if nullable && (g.isStruct(items[0]) || isScalar(gt)) {
				return "*" + gt
			}
			return gt
		}
		return g.unionType(items, parent, field)
	case "and":
		fail("unexpected 'and' type in %s.%s", parent, field)
	}
	fail("unknown type kind %q", t.Kind)
	return ""
}

func isScalar(gt string) bool {
	switch gt {
	case "int32", "uint32", "float64", "string", "bool", "DocumentURI", "URI":
		return true
	}
	return false
}

// literalStruct emits a named struct for an inline literal type.
func (g *generator) literalStruct(t *typ, parent, field string) string {
	if name, ok := g.literals[t]; ok {
		return name
	}
	name := parent + field
	base := name
	for i := 2; g.idents[name] != ""; i++ {
		name = fmt.Sprintf("%s%d", base, i)
	}
	g.define(name, "literal")
	g.literals[t] = name
	st := &structure{Name: name, Properties: t.Props,
		Documentation: fmt.Sprintf("%s is an inline literal type of %s.%s.", name, parent, field)}
	g.pending = append(g.pending, func() { g.emitStruct(st, name) })
	return name
}

// ---- unions ----

// flatten expands nested unions and aliases of unions.
func (g *generator) flatten(items []*typ) []*typ {
	var out []*typ
	for _, it := range items {
		switch {
		case isNull(it):
			// null is represented by a nil Value.
		case it.Kind == "or":
			out = append(out, g.flatten(it.Items)...)
		case g.isUnionAlias(it):
			out = append(out, g.flatten(g.aliases[g.unalias(it).Name].Type.Items)...)
		default:
			out = append(out, it)
		}
	}
	return out
}

// altName returns the name of a union alternative, used in union names.
func (g *generator) altName(t *typ, parent, field string) string {
	switch t.Kind {
	case "base":
		return baseTypes[t.Name]
	case "reference":
		return goTypeName(g.unalias(t).Name)
	case "array":
		return g.altName(t.Element, parent, field) + "Arr"
	case "tuple":
		gt := g.goType(t, parent, field)
		if strings.HasPrefix(gt, "[]") {
			return "Tuple"
		}
		return g.altName(t.Items[0], parent, field) + "Arr" + strconv.Itoa(len(t.Items))
	case "map":
		return "Map" + g.altName(t.Key, parent, field) + "_" + g.altName(t.Value, parent, field)
	case "literal":
		return g.goType(t, parent, field)
	case "stringLiteral", "integerLiteral", "booleanLiteral":
		return g.goType(t, parent, field)
	}
	fail("unexpected union alternative kind %s", t.Kind)
	return ""
}

// unionType returns the name of the union type for items, generating it
// if needed.
func (g *generator) unionType(items []*typ, parent, field string) string {
	return g.makeUnion("", items, parent, field)
}

func (g *generator) makeUnion(name string, items []*typ, parent, field string) string {
	items = g.flatten(items)
	var alts []*alt
	seen := map[string]bool{}
	var names []string
	for _, it := range items {
		gt := g.goType(it, parent, field)
		if seen[gt] {
			continue
		}
		seen[gt] = true
		a := &alt{name: g.altName(it, parent, field), goType: gt, kinds: g.jsonKinds(it)}
		if a.kinds == "{" {
			a.required, a.literals = g.objectChecks(it)
		}
		alts = append(alts, a)
		names = append(names, a.name)
	}
	if len(alts) == 1 && name == "" {
		return alts[0].goType
	}
	isAlias := name != ""
	if name == "" {
		name = "Or_" + strings.Join(names, "_")
	}
	if u, ok := g.ors[name]; ok {
		if len(u.alts) != len(alts) {
			fail("conflicting union definitions for %s", name)
		}
		return name
	}
	if !isAlias {
		g.define(name, "union")
	}
	g.ors[name] = &union{name: name, alts: alts, isAlias: isAlias}
	return name
}

// jsonKinds returns the possible JSON kinds of values of type t.
func (g *generator) jsonKinds(t *typ) string {
	t = g.unalias(t)
	switch t.Kind {
	case "base":
		switch t.Name {
		case "integer", "uinteger", "decimal":
			return "0"
		case "boolean":
			return "t"
		}
		return `"`
	case "reference":
		switch t.Name {
		case "LSPAny":
			return "*"
		case "LSPObject":
			return "{"
		case "LSPArray":
			return "["
		}
		if e := g.enums[t.Name]; e != nil {
			return g.jsonKinds(e.Type)
		}
		if a := g.aliases[t.Name]; a != nil && !isSpecialAlias(t.Name) {
			if a.Type.Kind == "or" {
				var ks string
				for _, it := range g.flatten(a.Type.Items) {
					for _, k := range g.jsonKinds(it) {
						if !strings.ContainsRune(ks, k) {
							ks += string(k)
						}
					}
				}
				return ks
			}
			return g.jsonKinds(a.Type)
		}
		return "{"
	case "array", "tuple":
		return "["
	case "map", "literal":
		return "{"
	case "stringLiteral":
		return `"`
	case "integerLiteral":
		return "0"
	case "booleanLiteral":
		return "t"
	}
	fail("jsonKinds: unexpected kind %s", t.Kind)
	return ""
}

// allProps returns the properties of a structure, including inherited
// ones, with outer definitions taking precedence.
func (g *generator) allProps(s *structure) []*property {
	var out []*property
	seen := map[string]bool{}
	for _, p := range s.Properties {
		seen[p.Name] = true
		out = append(out, p)
	}
	for _, e := range append(append([]*typ(nil), s.Extends...), s.Mixins...) {
		for _, p := range g.allProps(g.structs[e.Name]) {
			if !seen[p.Name] {
				seen[p.Name] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// objectChecks returns the required property names and string literal
// constraints used to discriminate object alternatives.
func (g *generator) objectChecks(t *typ) (required, literals []string) {
	t = g.unalias(t)
	var props []*property
	switch {
	case t.Kind == "literal":
		props = t.Props
	case t.Kind == "reference" && g.structs[t.Name] != nil:
		props = g.allProps(g.structs[t.Name])
	case t.Kind == "reference" && t.Name == specialChangeEvent:
		return []string{"text"}, nil
	default:
		return nil, nil
	}
	for _, p := range props {
		if !p.Optional {
			required = append(required, p.Name)
		}
		if p.Type.Kind == "stringLiteral" {
			literals = append(literals, p.Name, p.Type.Literal.(string))
		}
	}
	return required, literals
}

// ---- declarations ----

func (g *generator) printf(format string, args ...any) {
	fmt.Fprintf(&g.decls, format, args...)
}

// doc writes a doc comment.
func (g *generator) doc(text, deprecated string) {
	writeDoc(&g.decls, text, deprecated)
}

func writeDoc(w *bytes.Buffer, text, deprecated string) {
	text = strings.TrimSpace(text)
	lines := []string{}
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	if deprecated != "" {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "Deprecated: "+strings.TrimSpace(deprecated))
	}
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			w.WriteString("//\n")
		} else {
			w.WriteString("// " + line + "\n")
		}
	}
}

func (g *generator) flushPending() {
	for len(g.pending) > 0 {
		f := g.pending[0]
		g.pending = g.pending[1:]
		f()
	}
}

func (g *generator) genProtocol() {
	g.printf("// DocumentURI is the URI of a document (LSP DocumentUri).\ntype DocumentURI string\n\n")
	g.printf("// URI is a URI that is not necessarily a document URI (LSP URI).\ntype URI string\n\n")
	g.define("DocumentURI", "base")
	g.define("URI", "base")

	// Define all top-level names first so that conflicts are detected
	// regardless of order.
	for _, s := range g.m.Structures {
		g.define(goTypeName(s.Name), "structure")
	}
	for _, e := range g.m.Enumerations {
		g.define(e.Name, "enumeration")
	}
	for _, a := range g.m.TypeAliases {
		g.define(goTypeName(a.Name), "alias")
	}

	g.printf("// ---- Structures ----\n\n")
	for _, s := range g.m.Structures {
		g.emitStruct(s, goTypeName(s.Name))
		g.flushPending()
	}
	g.printf("// ---- Enumerations ----\n\n")
	for _, e := range g.m.Enumerations {
		g.emitEnum(e)
	}
	g.printf("// ---- Type aliases ----\n\n")
	for _, a := range g.m.TypeAliases {
		g.emitAlias(a)
		g.flushPending()
	}
	// Types used by requests.
	for _, r := range g.allRequests() {
		prefix := strings.TrimSuffix(strings.TrimSuffix(r.TypeName, "Request"), "Notification")
		for i, t := range []*typ{r.Params, r.Result, r.PartialResult, r.RegistrationOptions} {
			switch {
			case t == nil || isNull(t):
			case t.Kind == "and":
				r.goTypes[i] = g.andType(r)
			default:
				r.goTypes[i], _ = g.goFieldType(t, false, prefix, [...]string{"Params", "Result", "PartialResult", "RegistrationOptions"}[i])
			}
		}
	}
	g.flushPending()
}

func (g *generator) allRequests() []*request {
	return append(append([]*request(nil), g.m.Requests...), g.m.Notifications...)
}

// andType emits a struct for an "and" registration options type.
func (g *generator) andType(r *request) string {
	name := strings.TrimSuffix(r.TypeName, "Request") + "RegistrationOptions"
	if _, ok := g.idents[name]; ok {
		if g.idents[name] == "and" {
			return name
		}
		fail("and type name %s for %s conflicts", name, r.Method)
	}
	g.define(name, "and")
	s := &structure{Mixins: r.RegistrationOptions.Items,
		Documentation: fmt.Sprintf("%s is the registration options of the %s request.", name, r.Method)}
	g.emitStruct(s, name)
	return name
}

// goFieldType returns the Go type of a property and its json tag options.
func (g *generator) goFieldType(t *typ, optional bool, parent, field string) (gt, tagOpt string) {
	nullable := false
	if t.Kind == "or" {
		var items []*typ
		for _, it := range t.Items {
			if isNull(it) {
				nullable = true
			} else {
				items = append(items, it)
			}
		}
		if len(items) == 1 {
			t = items[0]
		} else {
			t = &typ{Kind: "or", Items: items}
		}
	}
	union := t.Kind == "or" || g.isUnionAlias(t)
	gt = g.goType(t, parent, field)
	switch {
	case union && optional:
		return gt, ",omitzero"
	case union:
		return gt, ""
	case g.isStruct(t) && (optional || nullable):
		return "*" + gt, omit(optional)
	case nullable && (isScalar(gt) || g.isEnum(t) || g.isScalarAlias(t)):
		// A pointer distinguishes null (and absence) from zero.
		return "*" + gt, omit(optional)
	case optional:
		return gt, ",omitempty"
	}
	return gt, ""
}

func omit(optional bool) string {
	if optional {
		return ",omitempty"
	}
	return ""
}

func (g *generator) isEnum(t *typ) bool {
	t = g.unalias(t)
	return t.Kind == "reference" && g.enums[t.Name] != nil
}

func (g *generator) isScalarAlias(t *typ) bool {
	t = g.unalias(t)
	if t.Kind != "reference" {
		return false
	}
	a := g.aliases[t.Name]
	return a != nil && a.Type.Kind == "base"
}

func (g *generator) emitStruct(s *structure, name string) {
	g.doc(s.Documentation, s.Deprecated)
	if name == specialChangeEvent {
		fail("unexpected structure %s", name)
	}
	g.printf("type %s struct {\n", name)

	// Embedded types.
	embeds := append(append([]*typ(nil), s.Extends...), s.Mixins...)
	own := map[string]bool{}
	ownGo := map[string]bool{}
	for _, p := range s.Properties {
		own[p.Name] = true
		ownGo[goFieldName(p.Name)] = true
	}
	var extra []*property // properties ambiguous between embedded types
	promoted := map[string]bool{}
	for _, e := range embeds {
		es := g.structs[e.Name]
		if es == nil {
			fail("%s embeds unknown structure %s", name, e.Name)
		}
		if ownGo[goTypeName(e.Name)] {
			fail("%s: embedded %s conflicts with a field", name, e.Name)
		}
		g.printf("\t%s\n", goTypeName(e.Name))
		for _, p := range g.allProps(es) {
			if own[p.Name] {
				continue
			}
			if promoted[p.Name] {
				// Ambiguous at the same depth: Go and encoding/json would
				// drop it, so declare it explicitly.
				own[p.Name] = true
				extra = append(extra, p)
				continue
			}
			promoted[p.Name] = true
		}
	}
	for _, p := range append(append([]*property(nil), s.Properties...), extra...) {
		fname := goFieldName(p.Name)
		gt, opt := g.goFieldType(p.Type, p.Optional, name, fname)
		g.doc(p.Documentation, p.Deprecated)
		g.printf("\t%s %s `json:\"%s%s\"`\n", fname, gt, p.Name, opt)
	}
	g.printf("}\n\n")
}

func (g *generator) emitEnum(e *enumeration) {
	base := baseTypes[e.Type.Name]
	g.doc(e.Documentation, e.Deprecated)
	g.printf("type %s %s\n\n", e.Name, base)
	if len(e.Values) == 0 {
		return
	}
	g.printf("const (\n")
	for _, v := range e.Values {
		cname := e.Name + upperFirst(v.Name)
		g.define(cname, "enum value")
		g.doc(v.Documentation, v.Deprecated)
		var val string
		if base == "string" {
			var s string
			if err := json.Unmarshal(v.Value, &s); err != nil {
				fail("enum %s.%s: %v", e.Name, v.Name, err)
			}
			val = strconv.Quote(s)
		} else {
			var n json.Number
			if err := json.Unmarshal(v.Value, &n); err != nil {
				fail("enum %s.%s: %v", e.Name, v.Name, err)
			}
			val = n.String()
		}
		g.printf("\t%s %s = %s\n", cname, e.Name, val)
	}
	g.printf(")\n\n")
}

func (g *generator) emitAlias(a *typeAlias) {
	name := goTypeName(a.Name)
	switch {
	case a.Name == "LSPAny":
		g.doc(a.Documentation, a.Deprecated)
		g.printf("type LSPAny = any\n\n")
	case a.Name == "LSPObject":
		g.doc(a.Documentation, a.Deprecated)
		g.printf("type LSPObject = map[string]any\n\n")
	case a.Name == "LSPArray":
		g.doc(a.Documentation, a.Deprecated)
		g.printf("type LSPArray = []any\n\n")
	case a.Name == specialChangeEvent:
		doc := a.Documentation + "\n\nIf Range is nil, Text is the full content of the document;\n" +
			"otherwise Text replaces the given range (an incremental change)."
		g.doc(doc, a.Deprecated)
		g.printf("type %s struct {\n", name)
		g.printf("\t// The range of the document that changed, or nil for a full content change.\n")
		g.printf("\tRange *Range `json:\"range,omitempty\"`\n")
		g.printf("\t// The optional length of the range that got replaced.\n\t//\n\t// Deprecated: use range instead.\n")
		g.printf("\tRangeLength uint32 `json:\"rangeLength,omitempty\"`\n")
		g.printf("\t// The new text for the provided range, or of the whole document.\n")
		g.printf("\tText string `json:\"text\"`\n}\n\n")
	case a.Type.Kind == "or":
		var items []*typ
		for _, it := range a.Type.Items {
			if !isNull(it) {
				items = append(items, it)
			}
		}
		g.makeUnion(name, items, name, "")
		u := g.ors[name]
		g.doc(a.Documentation, a.Deprecated)
		g.printf("//\n// Value holds one of: %s.\n", altTypes(u))
		g.printf("type %s struct {\n\tValue any\n}\n\n", name)
	case a.Type.Kind == "reference":
		g.doc(a.Documentation, a.Deprecated)
		g.printf("type %s = %s\n\n", name, g.goType(a.Type, name, ""))
	default:
		g.doc(a.Documentation, a.Deprecated)
		g.printf("type %s %s\n\n", name, g.goType(a.Type, name, ""))
	}
}

func altTypes(u *union) string {
	var ts []string
	for _, a := range u.alts {
		ts = append(ts, a.goType)
	}
	return strings.Join(ts, ", ")
}

// ---- tsjson.go ----

func (g *generator) genJSON() string {
	var b bytes.Buffer
	b.WriteString(`import (
	"bytes"
	"encoding/json"
	"fmt"
)

`)
	names := make([]string, 0, len(g.ors))
	for name := range g.ors {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		u := g.ors[name]
		if !u.isAlias {
			var lits []string
			for _, a := range u.alts {
				lits = append(lits, a.goType)
			}
			fmt.Fprintf(&b, "// %s is a union of %s.\n// Value holds one of these Go types, or nil for null.\n", name, strings.Join(lits, " | "))
			fmt.Fprintf(&b, "type %s struct {\n\tValue any\n}\n\n", name)
		}
		g.genUnionMethods(&b, u)
	}
	b.WriteString(jsonHelpers)
	return b.String()
}

func (g *generator) genUnionMethods(b *bytes.Buffer, u *union) {
	anyAlt := false
	var cases []string
	for _, a := range u.alts {
		if a.goType == "any" {
			anyAlt = true
		}
		cases = append(cases, a.goType)
	}
	fmt.Fprintf(b, "// MarshalJSON marshals t.Value, or null if it is nil.\n")
	fmt.Fprintf(b, "func (t %s) MarshalJSON() ([]byte, error) {\n", u.name)
	if !anyAlt {
		fmt.Fprintf(b, "\tswitch t.Value.(type) {\n\tcase nil, %s:\n\t\treturn json.Marshal(t.Value)\n\t}\n", strings.Join(cases, ", "))
		fmt.Fprintf(b, "\treturn nil, fmt.Errorf(\"protocol: %s: Value has unexpected type %%T\", t.Value)\n", u.name)
	} else {
		fmt.Fprintf(b, "\treturn json.Marshal(t.Value)\n")
	}
	fmt.Fprintf(b, "}\n\n")

	fmt.Fprintf(b, "// UnmarshalJSON decodes data into the first alternative that fits.\n")
	fmt.Fprintf(b, "func (t *%s) UnmarshalJSON(data []byte) error {\n", u.name)
	fmt.Fprintf(b, "\tk := jsonKind(data)\n")
	fmt.Fprintf(b, "\tif k == 'n' {\n\t\tt.Value = nil\n\t\treturn nil\n\t}\n")
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			retry := false
			for _, a := range u.alts {
				retry = retry || strings.ContainsAny(a.kinds, "{[*")
			}
			if !retry {
				break
			}
			fmt.Fprintf(b, "\t// No exact match: retry, ignoring unknown fields.\n")
		}
		for _, a := range u.alts {
			if pass == 1 && !strings.ContainsAny(a.kinds, "{[*") {
				continue
			}
			cond := kindCond(a.kinds)
			if cond != "" {
				fmt.Fprintf(b, "\tif %s {\n", cond)
			} else {
				fmt.Fprintf(b, "\t{\n")
			}
			fmt.Fprintf(b, "\t\tvar v %s\n", a.goType)
			check := "decodeStrict(data, &v) == nil"
			if pass == 1 {
				check = "json.Unmarshal(data, &v) == nil"
			}
			if len(a.required) > 0 || len(a.literals) > 0 {
				check += fmt.Sprintf(" && checkObject(data, %s, %s) == nil", strSlice(a.required), strSlice(a.literals))
			}
			fmt.Fprintf(b, "\t\tif %s {\n", check)
			fmt.Fprintf(b, "\t\t\tt.Value = v\n\t\t\treturn nil\n\t\t}\n\t}\n")
		}
	}
	fmt.Fprintf(b, "\treturn &UnmarshalError{Type: %q, Data: data}\n}\n\n", u.name)
}

func kindCond(kinds string) string {
	if kinds == "*" {
		return ""
	}
	var conds []string
	for _, k := range kinds {
		conds = append(conds, fmt.Sprintf("k == %s", strconv.QuoteRune(k)))
	}
	return strings.Join(conds, " || ")
}

func strSlice(s []string) string {
	if len(s) == 0 {
		return "nil"
	}
	var q []string
	for _, x := range s {
		q = append(q, strconv.Quote(x))
	}
	return "[]string{" + strings.Join(q, ", ") + "}"
}

const jsonHelpers = `// UnmarshalError is returned when JSON data matches none of the
// alternatives of a union type.
type UnmarshalError struct {
	Type string // Go type name of the union
	Data []byte // the offending JSON
}

func (e *UnmarshalError) Error() string {
	data := e.Data
	if len(data) > 100 {
		data = append(data[:100:100], "..."...)
	}
	return fmt.Sprintf("protocol: cannot unmarshal %s into %s", data, e.Type)
}

// jsonKind returns a byte describing the kind of the JSON value in data:
// '{', '[', '"', '0' (number), 't' (boolean), 'n' (null), or 0.
func jsonKind(data []byte) byte {
	data = bytes.TrimLeft(data, " \t\r\n")
	if len(data) == 0 {
		return 0
	}
	switch c := data[0]; c {
	case '{', '[', '"', 'n', 't':
		return c
	case 'f':
		return 't'
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return '0'
	}
	return 0
}

// decodeStrict decodes data into v, rejecting unknown object fields.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// checkObject reports an error unless the JSON object in data has all
// the required properties and the given string literal values
// (pairs of property name and value; checked only if present).
func checkObject(data []byte, required, literals []string) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	for _, name := range required {
		if _, ok := obj[name]; !ok {
			return fmt.Errorf("missing property %q", name)
		}
	}
	for i := 0; i+1 < len(literals); i += 2 {
		raw, ok := obj[literals[i]]
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || s != literals[i+1] {
			return fmt.Errorf("property %q is not %q", literals[i], literals[i+1])
		}
	}
	return nil
}
`

// ---- tsmethods.go ----

func (g *generator) genMethods() string {
	var b bytes.Buffer
	reqs := g.allRequests()
	sort.SliceStable(reqs, func(i, j int) bool { return reqs[i].Method < reqs[j].Method })

	b.WriteString("// LSP method names.\nconst (\n")
	for _, r := range reqs {
		name := methodConstName(r.Method)
		g.define(name, "method")
		kind := "request"
		if r.notification {
			kind = "notification"
		}
		writeDoc(&b, fmt.Sprintf("%s (%s, %s).\n\n%s", name, kind, r.MessageDirection, r.Documentation), r.Deprecated)
		fmt.Fprintf(&b, "\t%s = %q\n", name, r.Method)
	}
	b.WriteString(")\n\n")

	b.WriteString(`// Message directions, as used in MethodInfo.Direction.
const (
	ClientToServer = "clientToServer"
	ServerToClient = "serverToClient"
	BothDirections = "both"
)

// MethodInfo describes an LSP request or notification.
type MethodInfo struct {
	Method       string // e.g. "textDocument/hover"
	Direction    string // ClientToServer, ServerToClient, or BothDirections
	Notification bool   // true for notifications, false for requests

	// Go type names (expressions) of the params, the result, the
	// partial result, and the registration options; "" if absent.
	// A result of "" for a request means the result is null.
	Params              string
	Result              string
	PartialResult       string
	RegistrationOptions string
}

// Methods maps each LSP method name to its description.
var Methods = map[string]MethodInfo{
`)
	for _, r := range reqs {
		fmt.Fprintf(&b, "\t%s: {Method: %s, Direction: %s, Notification: %v, Params: %q, Result: %q, PartialResult: %q, RegistrationOptions: %q},\n",
			methodConstName(r.Method), methodConstName(r.Method), directionConst(r.MessageDirection), r.notification,
			r.goTypes[0], r.goTypes[1], r.goTypes[2], r.goTypes[3])
	}
	b.WriteString("}\n")
	return b.String()
}

func directionConst(dir string) string {
	switch dir {
	case "clientToServer":
		return "ClientToServer"
	case "serverToClient":
		return "ServerToClient"
	case "both":
		return "BothDirections"
	}
	fail("unknown message direction %q", dir)
	return ""
}
