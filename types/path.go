// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"strings"

	"go.starlark.net/internal/spell"
)

// PathType returns the type at the specified path within type t, as
// denoted by the type expression T["path"] for a record or dict shape
// T. It is the analogue of TypeScript's indexed access types.
//
// A path is a sequence of segments separated by '.'. Each segment is a
// field name (or dict-shape key), followed by zero or more "[]"
// suffixes, each of which selects the element type of a list (or
// other sequence) or the value type of a mapping. The type of each
// field is its read type, with None removed, so that Probe["httpGet"]
// is HTTPGetAction for a field of type HTTPGetAction | None. Field
// names containing '.' or '[' cannot be expressed.
//
// The fields of a union type are those of each of its elements. An
// unknown field is an error that suggests the nearest field name.
func PathType(t Type, path string, ctx Context) (Type, error) {
	if path == "" {
		return nil, fmt.Errorf("empty path")
	}
	for seg := range strings.SplitSeq(path, ".") {
		name, brackets, ok := splitPathSegment(seg)
		if !ok {
			return nil, fmt.Errorf("invalid path %q: segment %q is not a name followed by zero or more []", path, seg)
		}
		var err error
		if t, err = pathField(t, name, path, ctx); err != nil {
			return nil, err
		}
		for range brackets {
			if t, err = pathElem(t, name, path, ctx); err != nil {
				return nil, err
			}
		}
	}
	return t, nil
}

// splitPathSegment splits a segment "name[][]" into its name and
// the number of [] suffixes.
func splitPathSegment(seg string) (name string, brackets int, ok bool) {
	i := strings.IndexByte(seg, '[')
	if i < 0 {
		return seg, 0, seg != ""
	}
	name, rest := seg[:i], seg[i:]
	for rest != "" {
		if !strings.HasPrefix(rest, "[]") {
			return "", 0, false
		}
		rest = rest[2:]
		brackets++
	}
	return name, brackets, name != ""
}

// pathField returns the read type, without None, of the named field
// of each element of t.
func pathField(t Type, name, path string, ctx Context) (Type, error) {
	t = withoutNone(t)
	if t == Any {
		return Any, nil
	}
	var results []Type
	for _, e := range Unfold(t) {
		ft, candidates := pathFieldOf(e, name, ctx)
		if ft == nil {
			hint := ""
			if n := spell.Nearest(name, candidates); n != "" {
				hint = fmt.Sprintf(" (did you mean %q?)", n)
			}
			return nil, fmt.Errorf("type '%s' has no field %q in path %q%s", e, name, path, hint)
		}
		results = append(results, ft)
	}
	return withoutNone(Union(results...)), nil
}

// pathFieldOf returns the read type of the named field (or key) of a
// non-union type, or nil and the names of the known fields.
func pathFieldOf(t Type, name string, ctx Context) (Type, []string) {
	switch t := t.(type) {
	case *Record:
		if f := t.FieldByName(name); f != nil && !f.Method {
			return f.Type, nil
		}
		var names []string
		for _, f := range t.Fields() {
			if !f.Method {
				names = append(names, f.Name)
			}
		}
		return nil, names
	case *DictShape:
		if k := t.Key(name); k != nil {
			return k.Type, nil
		}
		return nil, t.KeyNames()
	}
	if t == Any {
		return Any, nil
	}
	if ft := Field(t, name, ctx); ft != nil {
		return ft, nil
	}
	if h, ok := t.(HasConstIndex); ok {
		if ft, _ := h.IndexType(name, ctx); ft != nil {
			return ft, nil
		}
	}
	return nil, FieldNames(t, ctx)
}

// pathElem returns the element (or mapping value) type, without None,
// of each element of t.
func pathElem(t Type, name, path string, ctx Context) (Type, error) {
	t = withoutNone(t)
	if t == Any {
		return Any, nil
	}
	var results []Type
	for _, e := range Unfold(t) {
		var et Type
		if s, ok := e.(*DictShape); ok {
			et = s.ValueType()
		} else if e == Any {
			et = Any
		} else {
			switch c := collectionView(e, ctx).(type) {
			case mappingLike:
				et = c.ValueType()
			case sequenceLike:
				et = c.ElemType()
			}
		}
		if et == nil {
			return nil, fmt.Errorf("in path %q, %q has type '%s', which is not a list or mapping", path, name, t)
		}
		results = append(results, et)
	}
	return withoutNone(Union(results...)), nil
}
