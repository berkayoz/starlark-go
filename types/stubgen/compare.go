// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stubgen

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A Difference is a difference between a Go type and the type loaded
// from an interface file.
type Difference struct {
	Path string // what differs, such as "Probe.httpGet" or "make_probe(kind)"
	Msg  string
}

func (d Difference) String() string { return d.Path + ": " + d.Msg }

// Compare compares a type defined in Go with the corresponding type
// loaded from an interface file, and returns their differences, if
// any. The types are equivalent if:
//
//   - records have the same name, doc, supertypes, and fields (in
//     order), and each field has the same read and assign types,
//     required, read-only and method flags, and doc; their
//     constructors have the same signature; and they have the same
//     class fields (static methods; see [types.Record.AddClassField]),
//     with the same signatures and docs, and the same operators, in
//     order;
//   - dict shapes have the same name, doc, and keys, and each key
//     has the same type, required flag, and doc;
//   - callables have the same signature (parameter names and kinds,
//     types, and which are mandatory), and the same doc and parameter
//     docs (ignoring the description of the parameters in the doc of
//     the loaded callable, from which its parameter docs come);
//   - other types are structurally equal, where records and dict
//     shapes nested within them are identified by name (they are
//     compared by their own entries).
//
// Docs are compared after [types.CleanDocstring], and parameter docs
// after collapsing white space. The names of the *args and **kwargs
// parameters of a callable are not compared, since a
// [types.CallableType] does not record them.
func Compare(goType, loaded types.Type) []Difference {
	var c comparer
	c.compare(describe(goType), goType, loaded)
	return c.diffs
}

// CompareModule compares the entries of a module with the module
// loaded from its interface file (typically a [iface.Module]),
// reporting each entry that is missing or different, and each export
// of the loaded module that is not an entry.
func CompareModule(m *Module, loaded types.LoadableModule) []Difference {
	var c comparer
	names := make(map[string]bool)
	docs, _ := loaded.(interface{ ExportDoc(string) string })
	for _, e := range m.Entries {
		names[e.Name] = true
		if !loaded.HasExport(e.Name) {
			c.diff(e.Name, "missing from the interface file")
			continue
		}
		doc := e.Doc
		if doc == "" {
			doc = types.DocOf(e.Type)
		}
		switch e.Kind {
		case TypeKind:
			ctor := loaded.ExportConstructor(e.Name)
			if ctor == nil {
				c.diff(e.Name, "is not a type in the interface file")
				continue
			}
			t, err := ctor.Apply(nil)
			if err != nil {
				c.diff(e.Name, "%v", err)
				continue
			}
			switch e.Type.(type) {
			case *types.Record, *types.DictShape:
				c.compare(e.Name, e.Type, t)
			default:
				c.compare(e.Name, e.Type, t)
				c.compareDoc(e.Name, doc, types.DocOf(ctor))
			}
		case ValueKind:
			t := loaded.ExportType(e.Name)
			if t == nil {
				c.diff(e.Name, "has no type in the interface file")
				continue
			}
			c.compare(e.Name, e.Type, t)
			if _, ok := e.Type.(types.CallableType); !ok && docs != nil {
				if _, ok := e.Type.(*types.ClassType); !ok {
					c.compareDoc(e.Name, doc, docs.ExportDoc(e.Name))
				}
			}
		}
	}
	for _, name := range loaded.Exports() {
		if !names[name] {
			c.diff(name, "is declared by the interface file, but is not an entry")
		}
	}
	return c.diffs
}

type comparer struct {
	diffs []Difference
}

func (c *comparer) diff(path, format string, args ...any) {
	c.diffs = append(c.diffs, Difference{path, fmt.Sprintf(format, args...)})
}

func describe(t types.Type) string {
	switch t := t.(type) {
	case *types.Record:
		return t.Name()
	case *types.DictShape:
		return t.Name()
	case *types.DocumentedCallable:
		if t.Name() != "" {
			return t.Name()
		}
	}
	return t.String()
}

func (c *comparer) compare(path string, goType, loaded types.Type) {
	switch g := goType.(type) {
	case *types.Record:
		l, ok := loaded.(*types.Record)
		if !ok {
			c.diff(path, "is a record in Go, but %s in the interface file", loaded)
			return
		}
		c.compareRecord(path, g, l)
	case *types.DictShape:
		l, ok := loaded.(*types.DictShape)
		if !ok {
			c.diff(path, "is a dict shape in Go, but %s in the interface file", loaded)
			return
		}
		c.compareShape(path, g, l)
	case *types.ClassType:
		l, ok := loaded.(*types.ClassType)
		if !ok || canon(g) != canon(l) {
			c.diff(path, "has type %s in Go, but %s in the interface file", g, loaded)
		}
	case types.CallableType:
		l, ok := loaded.(types.CallableType)
		if !ok {
			c.diff(path, "is callable in Go, but has type %s in the interface file", loaded)
			return
		}
		c.compareCallable(path, g, l, true)
	default:
		c.compareTypes(path, "", goType, loaded)
	}
}

// compareTypes reports a difference if the types are not equivalent.
func (c *comparer) compareTypes(path, what string, goType, loaded types.Type) {
	if canon(goType) != canon(loaded) {
		if what != "" {
			what += " "
		}
		c.diff(path, "%sis %s in Go, but %s in the interface file", what, goType, loaded)
	}
}

func (c *comparer) compareDoc(path, goDoc, loadedDoc string) {
	goDoc = types.CleanDocstring(goDoc)
	loadedDoc = types.CleanDocstring(loadedDoc)
	if goDoc != loadedDoc {
		c.diff(path, "has doc %q in Go, but %q in the interface file", goDoc, loadedDoc)
	}
}

func (c *comparer) compareRecord(path string, g, l *types.Record) {
	if g.Name() != l.Name() {
		c.diff(path, "is named %s in Go, but %s in the interface file", g.Name(), l.Name())
	}
	c.compareDoc(path, g.Doc(), l.Doc())
	gs, ls := g.Supertypes(nil), l.Supertypes(nil)
	if !slices.Equal(canons(gs), canons(ls)) {
		c.diff(path, "has supertypes %v in Go, but %v in the interface file", gs, ls)
	}
	gnames, lnames := fieldNames(g.Fields()), fieldNames(l.Fields())
	if !slices.Equal(gnames, lnames) {
		c.diff(path, "has fields %v in Go, but %v in the interface file", gnames, lnames)
	}
	for _, gf := range g.Fields() {
		fpath := path + "." + gf.Name
		lf := l.FieldByName(gf.Name)
		if lf == nil {
			continue // reported above
		}
		c.compareTypes(fpath, "read type", gf.Type, lf.Type)
		if !gf.Method && !gf.ReadOnly && !lf.ReadOnly {
			c.compareTypes(fpath, "assign type", assignType(gf), assignType(lf))
		}
		for _, flag := range []struct {
			name   string
			go_, l bool
		}{
			{"required", gf.Required, lf.Required},
			{"read-only", gf.ReadOnly, lf.ReadOnly},
			{"a method", gf.Method, lf.Method},
		} {
			if flag.go_ != flag.l {
				c.diff(fpath, "is%s %s in Go, but%s in the interface file", not(flag.go_), flag.name, not(flag.l))
			}
		}
		if gf.Method {
			gc, ok1 := gf.Type.(types.CallableType)
			lc, ok2 := lf.Type.(types.CallableType)
			if ok1 && ok2 {
				// The method's doc may be the field's doc.
				gdoc := gf.Doc
				if d := types.DocOf(gc); d != "" {
					gdoc = d
				}
				c.compareDoc(fpath, gdoc, stripArgs(types.DocOf(lc), gc))
				c.compareParamDocs(fpath, gc, lc)
			}
		} else {
			c.compareDoc(fpath, gf.Doc, lf.Doc)
		}
	}
	c.compareCallable(path+".__init__", g.ConstructorType(), l.ConstructorType(), g.ExplicitConstructor() != nil)

	// Extra fields.
	gr, ga := g.ExtraFields()
	lr, la := l.ExtraFields()
	c.compareOptional(path+".__getattr__", "extra fields of type", gr, lr)
	c.compareOptional(path+".__setattr__", "extra fields accepting type", ga, la)

	// Operators.
	gops, lops := operators(g), operators(l)
	if !slices.Equal(gops, lops) {
		c.diff(path, "has operators %v in Go, but %v in the interface file", gops, lops)
	}

	// Class fields (static methods).
	gnames, lnames = fieldNames(g.ClassFields()), fieldNames(l.ClassFields())
	if !slices.Equal(gnames, lnames) {
		c.diff(path, "has static methods %v in Go, but %v in the interface file", gnames, lnames)
	}
	for _, gf := range g.ClassFields() {
		fpath := path + "." + gf.Name
		lf := l.ClassFieldByName(gf.Name)
		if lf == nil {
			continue // reported above
		}
		gc, ok1 := gf.Type.(types.CallableType)
		lc, ok2 := lf.Type.(types.CallableType)
		if !ok1 || !ok2 {
			c.compareTypes(fpath, "", gf.Type, lf.Type)
			continue
		}
		gdoc := gf.Doc
		if d := types.DocOf(gc); d != "" {
			gdoc = d
		}
		c.compareCallable(fpath, gc, lc, false)
		c.compareDoc(fpath, gdoc, stripArgs(types.DocOf(lc), gc))
		c.compareParamDocs(fpath, gc, lc)
	}
}

// compareOptional is like compareTypes, for types that may be nil
// (not declared).
func (c *comparer) compareOptional(path, what string, goType, loaded types.Type) {
	switch {
	case goType == nil && loaded == nil:
	case goType == nil:
		c.diff(path, "has no %s in Go, but %s in the interface file", what, loaded)
	case loaded == nil:
		c.diff(path, "has %s %s in Go, but none in the interface file", what, goType)
	default:
		c.compareTypes(path, what, goType, loaded)
	}
}

// operators returns canonical descriptions of the operators of a
// record, in order.
func operators(r *types.Record) []string {
	var ops []string
	for _, o := range r.Operators() {
		if o.Unary() {
			ops = append(ops, fmt.Sprintf("%s() -> %s", o.Method(), canon(o.Result)))
		} else {
			ops = append(ops, fmt.Sprintf("%s(%s) -> %s", o.Method(), canon(o.Other), canon(o.Result)))
		}
	}
	return ops
}

func not(b bool) string {
	if b {
		return ""
	}
	return " not"
}

func assignType(f *types.RecordField) types.Type {
	if f.AssignType != nil {
		return f.AssignType
	}
	return f.Type
}

func fieldNames(fields []*types.RecordField) []string {
	var names []string
	for _, f := range fields {
		names = append(names, f.Name)
	}
	return names
}

func (c *comparer) compareShape(path string, g, l *types.DictShape) {
	if g.Name() != l.Name() {
		c.diff(path, "is named %s in Go, but %s in the interface file", g.Name(), l.Name())
	}
	c.compareDoc(path, g.Doc(), l.Doc())
	if gk, lk := g.KeyNames(), l.KeyNames(); !slices.Equal(gk, lk) {
		c.diff(path, "has keys %v in Go, but %v in the interface file", gk, lk)
	}
	c.compareOptional(path, "extra items of type", g.ExtraItems(), l.ExtraItems())
	for _, gk := range g.Keys() {
		kpath := path + "[" + syntax.Quote(gk.Name, false) + "]"
		lk := l.Key(gk.Name)
		if lk == nil {
			continue
		}
		c.compareTypes(kpath, "", gk.Type, lk.Type)
		if gk.Required != lk.Required {
			c.diff(kpath, "is%s required in Go, but%s in the interface file", not(gk.Required), not(lk.Required))
		}
		c.compareDoc(kpath, gk.Doc, lk.Doc)
	}
}

func (c *comparer) compareCallable(path string, g, l types.CallableType, docs bool) {
	if canon(g) != canon(l) {
		c.diff(path, "has signature %s in Go, but %s in the interface file", types.Signature(g), types.Signature(l))
	}
	if docs {
		c.compareDoc(path, types.DocOf(g), stripArgs(types.DocOf(l), g))
		c.compareParamDocs(path, g, l)
	}
}

func (c *comparer) compareParamDocs(path string, g, l types.CallableType) {
	gd, _ := g.(types.HasParamDocs)
	ld, _ := l.(types.HasParamDocs)
	for _, name := range g.ParamNames() {
		var gdoc, ldoc string
		if gd != nil {
			gdoc = strings.Join(strings.Fields(gd.ParamDoc(name)), " ")
		}
		if ld != nil {
			ldoc = strings.Join(strings.Fields(ld.ParamDoc(name)), " ")
		}
		if gdoc != ldoc {
			c.diff(path+"("+name+")", "has doc %q in Go, but %q in the interface file", gdoc, ldoc)
		}
	}
}

// stripArgs removes from the doc of a loaded callable the Args section
// that describes its parameters, unless the doc of the Go callable g
// has one too.
func stripArgs(doc string, g types.CallableType) string {
	if len(types.DocstringParams(types.DocOf(g))) > 0 {
		return doc
	}
	lines := strings.Split(types.CleanDocstring(doc), "\n")
	for i, line := range lines {
		switch line {
		case "Args:", "Arguments:", "Parameters:":
			end := i + 1
			for end < len(lines) && (lines[end] == "" || strings.HasPrefix(lines[end], " ")) {
				end++
			}
			lines = slices.Delete(lines, i, end)
			return types.CleanDocstring(strings.Join(lines, "\n"))
		}
	}
	return types.CleanDocstring(doc)
}

func canons(ts []types.Type) []string {
	var s []string
	for _, t := range ts {
		s = append(s, canon(t))
	}
	return s
}

// canon returns a canonical string for a type, in which records and
// dict shapes are identified by name, and the elements of unions are
// sorted.
func canon(t types.Type) string {
	switch t := t.(type) {
	case nil:
		return "<nil>"
	case *types.Record:
		return "record " + t.Name()
	case *types.DictShape:
		if t.Name() != "" {
			return "shape " + t.Name()
		}
		var keys []string
		for _, k := range t.Keys() {
			req := ""
			if k.Required {
				req = "!"
			}
			keys = append(keys, syntax.Quote(k.Name, false)+req+": "+canon(k.Type))
		}
		sort.Strings(keys)
		if e := t.ExtraItems(); e != nil {
			keys = append(keys, "...: "+canon(e))
		}
		return "shape {" + strings.Join(keys, ", ") + "}"
	case *types.UnionType:
		elems := canons(types.Unfold(t))
		sort.Strings(elems)
		return strings.Join(elems, " | ")
	case *types.LiteralType:
		return "Literal[" + syntax.Quote(t.Value(), false) + "]"
	case *types.ListType:
		return "list[" + canon(t.ElemType()) + "]"
	case *types.SetType:
		return "set[" + canon(t.ElemType()) + "]"
	case *types.DictType:
		return "dict[" + canon(t.KeyType()) + ", " + canon(t.ValueType()) + "]"
	case *types.MappingType:
		return "Mapping[" + canon(t.KeyType()) + ", " + canon(t.ValueType()) + "]"
	case *types.SequenceType:
		return "Sequence[" + canon(t.ElemType()) + "]"
	case *types.CollectionType:
		return "Collection[" + canon(t.ElemType()) + "]"
	case *types.HomogeneousTupleType:
		return "tuple[" + canon(t.ElemType()) + ", ...]"
	case *types.FixedTupleType:
		return "tuple[" + strings.Join(canons(t.ElemTypes()), ", ") + "]"
	case *types.ClassType:
		return "type[" + canon(t.InstanceType()) + "]"
	case *types.StructType:
		var fields []string
		for _, name := range t.FieldNames() {
			fields = append(fields, syntax.Quote(name, false)+": "+canon(t.Field(name, nil)))
		}
		if t.IsPartial() {
			fields = append(fields, "...")
		}
		return "struct{" + strings.Join(fields, ", ") + "}"
	case *types.DocumentedCallable:
		if t == types.StructFunction {
			return "struct function"
		}
		return canon(t.Callable())
	case types.CallableType:
		if t == types.AnyCallable {
			return "Callable"
		}
		var buf strings.Builder
		fmt.Fprintf(&buf, "def(posonly=%d, pos=%d", t.NumPositionalOnlyParams(), t.NumPositionalParams())
		for i, name := range t.ParamNames() {
			fmt.Fprintf(&buf, ", %s: %s", name, canon(t.ParamType(i)))
			if !t.IsMandatory(i) {
				buf.WriteString(" = ...")
			}
		}
		if v := t.VarargsType(); v != nil {
			fmt.Fprintf(&buf, ", *%s", canon(v))
		}
		if k := t.KwargsType(); k != nil {
			fmt.Fprintf(&buf, ", **%s", canon(k))
		}
		fmt.Fprintf(&buf, ") -> %s", canon(t.ResultType()))
		return buf.String()
	}
	return t.String()
}
