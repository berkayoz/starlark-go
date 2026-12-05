// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"sort"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

var typeCtx = starlark.TypeContext()

// members returns the members of a union type (or the type itself),
// without None.
func members(t types.Type) []types.Type {
	if t == nil {
		return nil
	}
	var out []types.Type
	for _, m := range types.Unfold(t) {
		if m != types.None {
			out = append(out, m)
		}
	}
	return out
}

// shapeOf returns the dict shape of an expected type: the type
// itself, or the only dict shape of a union; or nil.
func shapeOf(t types.Type) *types.DictShape {
	var shape *types.DictShape
	for _, m := range members(t) {
		if s, ok := m.(*types.DictShape); ok {
			if shape != nil && shape != s {
				return nil
			}
			shape = s
		}
	}
	return shape
}

// elemType returns the element type of a list, sequence, or other
// collection type, or of the members of a union, or nil.
func elemType(t types.Type) types.Type {
	var elems []types.Type
	for _, m := range members(t) {
		if _, ok := m.(*types.DictShape); ok {
			continue
		}
		if e, ok := types.SequenceElemType(m); ok && e != nil {
			elems = append(elems, e)
			continue
		}
		if e, ok := types.ElemType(m); ok && e != nil {
			elems = append(elems, e)
		}
	}
	if len(elems) == 0 {
		return nil
	}
	return types.Union(elems...)
}

// mappingValue returns the value type of a mapping type, or nil.
func mappingValue(t types.Type) types.Type {
	var vals []types.Type
	for _, m := range members(t) {
		if _, v, ok := types.MappingTypes(m); ok && v != nil {
			vals = append(vals, v)
		}
	}
	if len(vals) == 0 {
		return nil
	}
	return types.Union(vals...)
}

// A fieldInfo describes a field (or key) of a type.
type fieldInfo struct {
	name     string
	read     types.Type // the read type, or nil if write-only
	assign   types.Type // the assign type, if it differs from read
	doc      string
	required bool
	pos      syntax.Position
	method   bool
}

// fieldOf returns the named field of type t (or of the members of a
// union), or false.
func fieldOf(t types.Type, name string) (fieldInfo, bool) {
	for _, m := range members(t) {
		if f, ok := fieldOf1(m, name); ok {
			return f, true
		}
	}
	return fieldInfo{}, false
}

func fieldOf1(t types.Type, name string) (fieldInfo, bool) {
	f := fieldInfo{name: name}
	switch t := t.(type) {
	case *types.Record:
		rf := t.FieldByName(name)
		if rf == nil {
			// A method of a supertype, such as Mapping.get.
			for _, sup := range t.Supertypes(typeCtx) {
				if ft := types.Field(sup, name, typeCtx); ft != nil {
					f.read = ft
					_, f.method = ft.(types.CallableType)
					return f, true
				}
			}
			// An extra field (__getattr__).
			if read, assign := t.ExtraFields(); read != nil {
				f.read, f.assign = read, assign
				return f, true
			}
			return f, false
		}
		f.read, f.assign, f.doc, f.required, f.pos, f.method = rf.Type, rf.AssignType, rf.Doc, rf.Required, rf.Pos, rf.Method
		return f, true
	case *types.DictShape:
		k := t.Key(name)
		if k == nil {
			// An extra item (PEP 728).
			if e := t.ExtraItems(); e != nil && e != types.Never {
				f.read = e
				return f, true
			}
			return f, false
		}
		f.read, f.doc, f.required, f.pos = k.Type, k.Doc, k.Required, k.Pos
		return f, true
	}
	ft := types.Field(t, name, typeCtx)
	if ft == nil {
		return f, false
	}
	f.read = ft
	if _, ok := t.(*types.StructType); !ok {
		// The callable fields of built-in types are methods.
		_, f.method = ft.(types.CallableType)
	}
	if s, ok := t.(types.HasSetFieldType); ok {
		f.assign = s.SetFieldType(name, typeCtx)
	}
	f.doc = types.FieldDocOf(t, name, typeCtx)
	f.required = types.IsRequired(t, name)
	if p, ok := t.(types.HasFieldPositions); ok {
		f.pos = p.FieldPosition(name)
	}
	return f, true
}

// keyOf returns the field accessed by a constant index x["k"] of a
// value of type t.
func keyOf(t types.Type, key string) (fieldInfo, bool) {
	for _, m := range members(t) {
		switch m := m.(type) {
		case *types.Record, *types.DictShape:
			if f, ok := fieldOf1(m, key); ok && !f.method {
				return f, true
			}
			continue
		}
		if ci, ok := m.(types.HasConstIndex); ok {
			if rt, _ := ci.IndexType(key, typeCtx); rt != nil {
				f := fieldInfo{name: key, read: rt}
				if si, ok := m.(types.HasSetIndexType); ok {
					if at, ok := si.SetIndexType(key, typeCtx); ok {
						f.assign = at
					}
				}
				f.doc = types.FieldDocOf(m, key, typeCtx)
				if p, ok := m.(types.HasFieldPositions); ok {
					f.pos = p.FieldPosition(key)
				}
				return f, true
			}
		}
	}
	return fieldInfo{}, false
}

// fieldNames returns the names of the fields of t (or of the members
// of a union), sorted.
func fieldNames(t types.Type) []string {
	seen := make(map[string]bool)
	var names []string
	for _, m := range members(t) {
		var ns []string
		switch m := m.(type) {
		case *types.DictShape:
			continue // keys are not attributes
		case *types.Record:
			for _, f := range m.Fields() {
				ns = append(ns, f.Name)
			}
		default:
			ns = types.FieldNames(m, typeCtx)
		}
		// The methods of supertypes, such as those of Mapping.
		for _, sup := range types.Supertypes(m, typeCtx) {
			ns = append(ns, types.FieldNames(sup, typeCtx)...)
		}
		for _, n := range ns {
			if !seen[n] && types.IsIdentifier(n) {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	return names
}

// keyNames returns the names of the constant keys of t: the keys of a
// shape, or the fields of an indexable record.
func keyNames(t types.Type) []string {
	var names []string
	for _, m := range members(t) {
		switch m := m.(type) {
		case *types.DictShape:
			names = append(names, m.KeyNames()...)
		case *types.Record:
			if m.Indexable() {
				for _, f := range m.Fields() {
					if !f.Method {
						names = append(names, f.Name)
					}
				}
			}
		}
	}
	return names
}

// callableOf returns the callable type of a callee type, or nil.
func callableOf(t types.Type) types.CallableType {
	if t == nil || t == types.Any {
		return nil
	}
	if c, ok := t.(*types.ClassType); ok {
		return c.ConstructorType()
	}
	c := types.AsCallable(t, typeCtx)
	if c == types.AnyCallable {
		return nil
	}
	return c
}

// docOf returns the documentation of a type, constructor, or callable.
func docOf(x any) string {
	if x == nil {
		return ""
	}
	return types.DocOf(x)
}

// posOf returns the declaration position of a type, constructor, or
// callable, or the zero position.
func posOf(x any) syntax.Position {
	if x == nil {
		return syntax.Position{}
	}
	return types.PositionOf(x)
}

// namedTypes returns the named types (records, shapes, and other
// types with a declaration position) within t: its members, and their
// element types, recursively, for "go to type definition".
func namedTypes(t types.Type) []types.Type {
	var out []types.Type
	seen := make(map[types.Type]bool)
	var visit func(t types.Type, depth int)
	visit = func(t types.Type, depth int) {
		if t == nil || depth > 4 {
			return
		}
		for _, m := range members(t) {
			if seen[m] {
				continue
			}
			seen[m] = true
			if c, ok := m.(*types.ClassType); ok {
				m = c.InstanceType()
			}
			if posOf(m).IsValid() {
				out = append(out, m)
				continue
			}
			if e := elemType(m); e != nil {
				visit(e, depth+1)
			} else if v := mappingValue(m); v != nil {
				visit(v, depth+1)
			}
		}
	}
	visit(t, 0)
	return out
}

// typeName returns the name of a named type, or "". The class of a
// record (the type of the value of its name) has the record's name,
// so that its static methods are named like Garden.type.
func typeName(t types.Type) string {
	switch t := t.(type) {
	case *types.ClassType:
		return typeName(t.InstanceType())
	case *types.Record:
		return t.Name()
	case *types.DictShape:
		return t.Name()
	}
	if n, ok := t.(interface{ Name() string }); ok {
		return n.Name()
	}
	return ""
}

// typeCtxUniversal returns the type of a universal name, or nil.
func typeCtxUniversal(name string) types.Type { return starlark.UniversalType(name) }
