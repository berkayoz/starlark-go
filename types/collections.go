// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.starlark.net/syntax"
)

// collectionLike is implemented by all collection types: lists,
// dicts, sets, tuples, and Collection, Sequence, and Mapping.
type collectionLike interface {
	Type
	ElemType() Type
	// isRvalueAssignableTo reports whether this is an rvalue type
	// assignable to that.
	isRvalueAssignableTo(that collectionLike, ctx Context) bool
}

// sequenceLike is implemented by lists, tuples, and Sequence.
type sequenceLike interface {
	collectionLike
	sequence()
}

// mappingLike is implemented by dicts and Mapping.
type mappingLike interface {
	collectionLike
	KeyType() Type
	ValueType() Type
	isMappingRvalueAssignableTo(that mappingLike, ctx Context) bool
}

// collectionBinary implements the binary operators common to all collections.
func collectionBinary(op syntax.Token, thisLeft bool) Type {
	switch op {
	case syntax.IN, syntax.NOT_IN:
		// 'in' and 'not in' are always valid for collections on the RHS.
		if !thisLeft {
			return Bool
		}
	}
	return nil
}

// asCollection returns the first collection type (list, dict, set,
// tuple, Collection, Sequence, or Mapping) in the type hierarchy of t,
// in depth-first order, or nil if there is none. It is t itself if t
// is a collection type; for an application-defined type, it is the
// first collection supertype, through which the type is used as a
// collection (compare [AsCallable]).
func asCollection(t Type, ctx Context) collectionLike {
	if c, ok := t.(collectionLike); ok {
		return c
	}
	for _, super := range Supertypes(t, ctx) {
		if c := asCollection(super, ctx); c != nil {
			return c
		}
	}
	return nil
}

// collectionView returns the type through which a (non-union) value of
// type t is used as a collection: its first collection supertype (see
// asCollection), or else t itself.
func collectionView(t Type, ctx Context) Type {
	if c := asCollection(t, ctx); c != nil {
		return c
	}
	return t
}

// IsCollection reports whether t may be used as a collection.
func IsCollection(t Type, ctx Context) bool {
	return AssignableFrom(Collection(Any), t, ctx)
}

// ElemType returns the element type of a collection type,
// and reports whether t is a collection type.
// (Any is not a collection type.)
func ElemType(t Type) (Type, bool) {
	if c, ok := t.(collectionLike); ok {
		return c.ElemType(), true
	}
	return nil, false
}

// SequenceElemType returns the element type of a sequence type (a
// list, tuple, or Sequence), and reports whether t is a sequence type.
func SequenceElemType(t Type) (Type, bool) {
	if c, ok := t.(sequenceLike); ok {
		return c.ElemType(), true
	}
	return nil, false
}

// MappingTypes returns the key and value types of a mapping type
// (a dict or Mapping), and reports whether t is a mapping type.
func MappingTypes(t Type) (k, v Type, ok bool) {
	if m, ok := t.(mappingLike); ok {
		return m.KeyType(), m.ValueType(), true
	}
	return nil, nil, false
}

// -- list --

// A ListType is the type of a list, list[T].
//
// A list rvalue type (see [Lvalue]) is the type of a new, unaliased
// list value, such as a list literal; it is covariant in its element
// type. An ordinary (lvalue) list type is invariant.
type ListType struct {
	Base
	internedType
	elem   Type
	rvalue bool
}

// List returns the type list[elem]. The elements of an ordinary list
// may be aliased, so elem is converted to an lvalue type: an rvalue
// element type would make list[dict[str, str]] (say) both print alike
// and differ from the type of the same name.
func List(elem Type) *ListType { return mkList(Lvalue(elem), false) }

// ListRvalue returns the rvalue type list[elem]. It should be used
// only for literals and anonymous temporary values, never as (or in)
// the type of a variable or parameter.
func ListRvalue(elem Type) *ListType { return mkList(elem, true) }

func mkList(elem Type, rvalue bool) *ListType {
	return intern(
		func() internKey { k := keyFor("list", elem); k.rvalue = rvalue; return k },
		func() *ListType { return &ListType{elem: elem, rvalue: rvalue} })
}

func (t *ListType) ElemType() Type     { return t.elem }
func (t *ListType) IsRvalue() bool     { return t.rvalue }
func (t *ListType) String() string     { return "list[" + t.elem.String() + "]" }
func (t *ListType) sequence()          {}
func (t *ListType) Lvalue() Type       { return List(Lvalue(t.elem)) }
func (t *ListType) Rvalue() Type       { return ListRvalue(t.elem) }
func (t *ListType) SetIndexable() bool { return true }
func (t *ListType) Supertypes(ctx Context) []Type {
	if t.rvalue {
		return []Type{List(t.elem), Sequence(t.elem), Collection(t.elem)}
	}
	return []Type{Sequence(t.elem), Collection(t.elem)}
}

// AssignableFrom reports whether t2, a type of the same family, may be
// assigned to this list type: an rvalue whose element type is
// assignable (covariance), or a list whose element type is consistent
// (invariance, since the list may be mutated through either alias).
func (t *ListType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(collectionLike)
	if !ok {
		return false
	}
	if that.isRvalueAssignableTo(t, ctx) {
		return true
	}
	l, ok := that.(*ListType)
	return ok && l.rvalue == t.rvalue && ConsistentEquals(t.elem, l.elem, ctx)
}

func (t *ListType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	if !t.rvalue {
		return false
	}
	// Covariant in element type. Assignable only to types having a
	// constructor of one of this type's supertypes (in particular,
	// not to dicts, sets, or application-defined types).
	switch that.(type) {
	case *ListType, *SequenceType, *CollectionType:
		return AssignableFrom(that.ElemType(), t.elem, ctx)
	}
	return false
}

func (t *ListType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.PLUS:
		if that, ok := that.(*ListType); ok {
			return ListRvalue(Union(t.elem, that.elem))
		}
		return nil
	case syntax.STAR:
		if that == Int {
			return Rvalue(t)
		}
		return nil
	}
	return collectionBinary(op, thisLeft)
}

func (t *ListType) Field(name string, ctx Context) Type { return builtinField(t, name, ctx) }

func (t *ListType) ComparableWith(that Type, ctx Context) bool {
	if that == Any {
		return true
	} else if that, ok := that.(*ListType); ok {
		return Comparable(t.elem, that.elem, ctx)
	}
	return false
}

// -- dict --

// A DictType is the type of a dict, dict[K, V].
// See [ListType] for a discussion of rvalue types.
type DictType struct {
	Base
	internedType
	key, value Type
	rvalue     bool
}

// Dict returns the type dict[k, v].
func Dict(k, v Type) *DictType { return mkDict(Lvalue(k), Lvalue(v), false) }

// DictRvalue returns the rvalue type dict[k, v]; see [ListRvalue].
func DictRvalue(k, v Type) *DictType { return mkDict(k, v, true) }

func mkDict(k, v Type, rvalue bool) *DictType {
	return intern(
		func() internKey { key := keyFor("dict", k, v); key.rvalue = rvalue; return key },
		func() *DictType { return &DictType{key: k, value: v, rvalue: rvalue} })
}

func (t *DictType) KeyType() Type      { return t.key }
func (t *DictType) ValueType() Type    { return t.value }
func (t *DictType) ElemType() Type     { return t.key }
func (t *DictType) IsRvalue() bool     { return t.rvalue }
func (t *DictType) Lvalue() Type       { return Dict(Lvalue(t.key), Lvalue(t.value)) }
func (t *DictType) Rvalue() Type       { return DictRvalue(t.key, t.value) }
func (t *DictType) SetIndexable() bool { return true }
func (t *DictType) String() string {
	return "dict[" + t.key.String() + ", " + t.value.String() + "]"
}
func (t *DictType) Supertypes(ctx Context) []Type {
	if t.rvalue {
		return []Type{Dict(t.key, t.value), Mapping(t.key, t.value), Collection(t.key)}
	}
	return []Type{Mapping(t.key, t.value), Collection(t.key)}
}

// AssignableFrom reports whether t2, a type of the same family, may be
// assigned to this dict type. Like a list, a dict is covariant only
// when assigned from an rvalue, and otherwise invariant in both key
// and value types.
func (t *DictType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(mappingLike)
	if !ok {
		return false
	}
	if that.isMappingRvalueAssignableTo(t, ctx) {
		return true
	}
	d, ok := that.(*DictType)
	return ok && d.rvalue == t.rvalue &&
		ConsistentEquals(t.key, d.key, ctx) &&
		ConsistentEquals(t.value, d.value, ctx)
}

func (t *DictType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	m, ok := that.(mappingLike)
	return ok && t.isMappingRvalueAssignableTo(m, ctx)
}

func (t *DictType) isMappingRvalueAssignableTo(that mappingLike, ctx Context) bool {
	if !t.rvalue {
		return false
	}
	// Covariant in both key and value types. (This differs from
	// Mapping, which is covariant only in the value type, because we
	// need to be able to assign an empty dict, whose key type is
	// Never.) Assignable only to dict and Mapping types.
	switch that.(type) {
	case *DictType, *MappingType:
		return AssignableFrom(that.KeyType(), t.key, ctx) &&
			AssignableFrom(that.ValueType(), t.value, ctx)
	}
	return false
}

func (t *DictType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return mappingBinary(t, op, that, thisLeft)
}

func mappingBinary(t mappingLike, op syntax.Token, that Type, thisLeft bool) Type {
	if op == syntax.PIPE {
		// TODO(bazel#27370): mypy supports dict | dict, but not
		// Mapping | Mapping. Should we have the same restriction?
		if that, ok := that.(mappingLike); ok {
			return DictRvalue(Union(t.KeyType(), that.KeyType()), Union(t.ValueType(), that.ValueType()))
		}
		return nil
	}
	return collectionBinary(op, thisLeft)
}

func (t *DictType) Field(name string, ctx Context) Type { return builtinField(t, name, ctx) }

// -- set --

// A SetType is the type of a set, set[T].
// See [ListType] for a discussion of rvalue types.
type SetType struct {
	Base
	internedType
	elem   Type
	rvalue bool
}

// Set returns the type set[elem].
func Set(elem Type) *SetType { return mkSet(Lvalue(elem), false) }

// SetRvalue returns the rvalue type set[elem]; see [ListRvalue].
func SetRvalue(elem Type) *SetType { return mkSet(elem, true) }

func mkSet(elem Type, rvalue bool) *SetType {
	return intern(
		func() internKey { k := keyFor("set", elem); k.rvalue = rvalue; return k },
		func() *SetType { return &SetType{elem: elem, rvalue: rvalue} })
}

func (t *SetType) ElemType() Type { return t.elem }
func (t *SetType) IsRvalue() bool { return t.rvalue }
func (t *SetType) String() string { return "set[" + t.elem.String() + "]" }
func (t *SetType) Lvalue() Type   { return Set(Lvalue(t.elem)) }
func (t *SetType) Rvalue() Type   { return SetRvalue(t.elem) }
func (t *SetType) Supertypes(ctx Context) []Type {
	if t.rvalue {
		return []Type{Set(t.elem), Collection(t.elem)}
	}
	return []Type{Collection(t.elem)}
}

// AssignableFrom reports whether t2 may be assigned to this set type:
// an rvalue whose element type is assignable (covariance), or a set
// whose element type is consistent (invariance).
func (t *SetType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(collectionLike)
	if !ok {
		return false
	}
	if that.isRvalueAssignableTo(t, ctx) {
		return true
	}
	s, ok := that.(*SetType)
	return ok && s.rvalue == t.rvalue && ConsistentEquals(t.elem, s.elem, ctx)
}

func (t *SetType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	if !t.rvalue {
		return false
	}
	// Covariant in element type; assignable only to sets and Collection.
	switch that.(type) {
	case *SetType, *CollectionType:
		return AssignableFrom(that.ElemType(), t.elem, ctx)
	}
	return false
}

func (t *SetType) Field(name string, ctx Context) Type { return builtinField(t, name, ctx) }

func (t *SetType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.AMP, syntax.MINUS:
		// TODO(bazel#27370): tighten the type of a set intersection.
		if _, ok := that.(*SetType); ok {
			return t
		}
		return nil
	case syntax.CIRCUMFLEX, syntax.PIPE:
		if that, ok := that.(*SetType); ok {
			return Set(Union(t.elem, that.elem))
		}
		return nil
	}
	return collectionBinary(op, thisLeft)
}

// -- tuples --

// A TupleType is the type of a tuple: either a fixed-length tuple
// type such as tuple[int, str] (or tuple[()], the empty tuple), or a
// homogeneous tuple type of indeterminate length such as tuple[int, ...].
type TupleType interface {
	sequenceLike
	// Homogeneous returns the homogeneous version of this tuple type.
	Homogeneous() *HomogeneousTupleType
	concat(rhs TupleType) TupleType
	// Repeat returns the type of this tuple repeated n times.
	// If the result would be a fixed-length tuple type of more than
	// a small number of elements, it returns the homogeneous type.
	Repeat(n int) TupleType
}

// A FixedTupleType is the type of a tuple of fixed length,
// such as tuple[int, str].
type FixedTupleType struct {
	Base
	internedType
	elems []Type
}

// Tuple returns the fixed-length tuple type tuple[elems...].
func Tuple(elems ...Type) *FixedTupleType {
	elems = append([]Type(nil), elems...)
	return intern(
		func() internKey { return keyFor("tuple", elems...) },
		func() *FixedTupleType { return &FixedTupleType{elems: elems} })
}

// EmptyTuple is the type of the empty tuple, tuple[()].
var EmptyTuple = Tuple()

// ElemTypes returns the types of the tuple's elements.
// The caller must not modify the result.
func (t *FixedTupleType) ElemTypes() []Type { return t.elems }
func (t *FixedTupleType) ElemType() Type    { return Union(t.elems...) }
func (t *FixedTupleType) sequence()         {}
func (t *FixedTupleType) String() string {
	if len(t.elems) == 0 {
		return "tuple[()]"
	}
	var buf strings.Builder
	buf.WriteString("tuple[")
	for i, e := range t.elems {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(e.String())
	}
	buf.WriteString("]")
	return buf.String()
}

func (t *FixedTupleType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(*FixedTupleType)
	if !ok || len(t.elems) != len(that.elems) {
		return false
	}
	// Covariant in each element type.
	for i := range t.elems {
		if !AssignableFrom(t.elems[i], that.elems[i], ctx) {
			return false
		}
	}
	return true
}

func (t *FixedTupleType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	return false
}

func (t *FixedTupleType) Supertypes(ctx Context) []Type {
	h := t.Homogeneous()
	return []Type{h, Sequence(h.elem), Collection(h.elem)}
}

func (t *FixedTupleType) Homogeneous() *HomogeneousTupleType {
	return HomogeneousTuple(Union(t.elems...))
}

func (t *FixedTupleType) concat(rhs TupleType) TupleType {
	if rhs, ok := rhs.(*FixedTupleType); ok {
		return Tuple(append(append([]Type(nil), t.elems...), rhs.elems...)...)
	}
	return t.Homogeneous().concat(rhs)
}

// maxRepeatedTupleLen bounds the length of the fixed-length tuple type
// produced by [FixedTupleType.Repeat]. A longer result is represented by
// the homogeneous tuple type, which is less precise but costs constant
// space. Without this limit, a type check of (1,) * 2000000000 would
// allocate a type with two billion elements.
const maxRepeatedTupleLen = 256

func (t *FixedTupleType) Repeat(n int) TupleType {
	switch {
	case n <= 0 || len(t.elems) == 0:
		return EmptyTuple
	case n == 1:
		return t
	case n > maxRepeatedTupleLen/len(t.elems):
		return t.Homogeneous()
	}
	elems := make([]Type, 0, n*len(t.elems))
	for range n {
		elems = append(elems, t.elems...)
	}
	return Tuple(elems...)
}

func (t *FixedTupleType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return tupleBinary(t, op, that, thisLeft)
}

func tupleBinary(t TupleType, op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.PLUS:
		if that, ok := that.(TupleType); ok {
			if thisLeft {
				return t.concat(that)
			}
			return that.concat(t)
		}
		return nil
	case syntax.STAR:
		// Tuple repetition is handled specially by the checker.
		return nil
	}
	return collectionBinary(op, thisLeft)
}

func (t *FixedTupleType) ComparableWith(that Type, ctx Context) bool {
	if that == Any {
		return true
	} else if that, ok := that.(*FixedTupleType); ok {
		n := min(len(t.elems), len(that.elems))
		for i := 0; i < n; i++ {
			if !Comparable(t.elems[i], that.elems[i], ctx) {
				return false
			}
		}
		return true
	}
	// Comparison with a homogeneous tuple defers to it.
	return false
}

func (t *FixedTupleType) Lvalue() Type {
	elems := make([]Type, len(t.elems))
	for i, e := range t.elems {
		elems[i] = Lvalue(e)
	}
	return Tuple(elems...)
}

// A HomogeneousTupleType is the type of a tuple of indeterminate
// length whose elements all have the same type, tuple[T, ...].
type HomogeneousTupleType struct {
	Base
	internedType
	elem Type
}

// HomogeneousTuple returns the type tuple[elem, ...].
func HomogeneousTuple(elem Type) *HomogeneousTupleType {
	return intern(
		func() internKey { return keyFor("htuple", elem) },
		func() *HomogeneousTupleType { return &HomogeneousTupleType{elem: elem} })
}

func (t *HomogeneousTupleType) ElemType() Type { return t.elem }
func (t *HomogeneousTupleType) sequence()      {}
func (t *HomogeneousTupleType) String() string { return "tuple[" + t.elem.String() + ", ...]" }
func (t *HomogeneousTupleType) Supertypes(ctx Context) []Type {
	return []Type{Sequence(t.elem), Collection(t.elem)}
}
func (t *HomogeneousTupleType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(*HomogeneousTupleType)
	return ok && AssignableFrom(t.elem, that.elem, ctx) // covariant
}
func (t *HomogeneousTupleType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	return false
}
func (t *HomogeneousTupleType) Homogeneous() *HomogeneousTupleType { return t }
func (t *HomogeneousTupleType) concat(rhs TupleType) TupleType {
	return HomogeneousTuple(Union(t.elem, rhs.Homogeneous().elem))
}
func (t *HomogeneousTupleType) Repeat(n int) TupleType {
	if n > 0 {
		return t
	}
	return EmptyTuple
}
func (t *HomogeneousTupleType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return tupleBinary(t, op, that, thisLeft)
}
func (t *HomogeneousTupleType) ComparableWith(that Type, ctx Context) bool {
	if that == Any {
		return true
	} else if that, ok := that.(TupleType); ok {
		return Comparable(t.elem, that.Homogeneous().elem, ctx)
	}
	return false
}
func (t *HomogeneousTupleType) Lvalue() Type { return HomogeneousTuple(Lvalue(t.elem)) }

// -- Collection, Sequence, Mapping --

// A CollectionType is the type Collection[T], an immutable view of a
// collection of elements of type T. It is covariant in T.
type CollectionType struct {
	Base
	internedType
	elem Type
}

// Collection returns the type Collection[elem].
func Collection(elem Type) *CollectionType {
	return intern(
		func() internKey { return keyFor("Collection", elem) },
		func() *CollectionType { return &CollectionType{elem: elem} })
}

func (t *CollectionType) ElemType() Type { return t.elem }
func (t *CollectionType) String() string { return "Collection[" + t.elem.String() + "]" }
func (t *CollectionType) Lvalue() Type   { return Collection(Lvalue(t.elem)) }
func (t *CollectionType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(collectionLike)
	if !ok {
		return false
	}
	if that.isRvalueAssignableTo(t, ctx) {
		return true
	}
	// Covariant in element type when assigning from a Collection (which is immutable).
	that2, ok := that.(*CollectionType)
	return ok && AssignableFrom(t.elem, that2.elem, ctx)
}
func (t *CollectionType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	return false
}
func (t *CollectionType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return collectionBinary(op, thisLeft)
}

// A SequenceType is the type Sequence[T], an immutable view of a
// sequence of elements of type T. It is covariant in T.
type SequenceType struct {
	Base
	internedType
	elem Type
}

// Sequence returns the type Sequence[elem].
func Sequence(elem Type) *SequenceType {
	return intern(
		func() internKey { return keyFor("Sequence", elem) },
		func() *SequenceType { return &SequenceType{elem: elem} })
}

func (t *SequenceType) ElemType() Type                { return t.elem }
func (t *SequenceType) sequence()                     {}
func (t *SequenceType) String() string                { return "Sequence[" + t.elem.String() + "]" }
func (t *SequenceType) Lvalue() Type                  { return Sequence(Lvalue(t.elem)) }
func (t *SequenceType) Supertypes(ctx Context) []Type { return []Type{Collection(t.elem)} }
func (t *SequenceType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(sequenceLike)
	if !ok {
		return false
	}
	if that.isRvalueAssignableTo(t, ctx) {
		return true
	}
	// Covariant in element type when assigning from a Sequence (which is immutable).
	that2, ok := that.(*SequenceType)
	return ok && AssignableFrom(t.elem, that2.elem, ctx)
}
func (t *SequenceType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	return false
}
func (t *SequenceType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return collectionBinary(op, thisLeft)
}

// A MappingType is the type Mapping[K, V], an immutable view of a
// mapping from keys of type K to values of type V. It is invariant in
// K and covariant in V.
type MappingType struct {
	Base
	internedType
	key, value Type
}

// Mapping returns the type Mapping[k, v].
func Mapping(k, v Type) *MappingType {
	return intern(
		func() internKey { return keyFor("Mapping", k, v) },
		func() *MappingType { return &MappingType{key: k, value: v} })
}

func (t *MappingType) KeyType() Type   { return t.key }
func (t *MappingType) ValueType() Type { return t.value }
func (t *MappingType) ElemType() Type  { return t.key }
func (t *MappingType) String() string {
	return "Mapping[" + t.key.String() + ", " + t.value.String() + "]"
}
func (t *MappingType) Lvalue() Type { return Mapping(Lvalue(t.key), Lvalue(t.value)) }

// Field returns the type of a method of a Mapping: one of the
// read-only methods of a dict, get, keys, values, and items. Like
// dict.get, get accepts any key and returns Any, because its result
// type depends on whether a default is given. The other methods
// return new lists of the keys, values, and (key, value) pairs.
//
// A host type declared as a Mapping must provide these methods.
func (t *MappingType) Field(name string, ctx Context) Type {
	switch name {
	case "get":
		return mappingGet
	case "keys":
		return NewCallable(nil, nil, 0, 0, nil, nil, nil, ListRvalue(t.key))
	case "values":
		return NewCallable(nil, nil, 0, 0, nil, nil, nil, ListRvalue(t.value))
	case "items":
		return NewCallable(nil, nil, 0, 0, nil, nil, nil, ListRvalue(Tuple(t.key, t.value)))
	}
	return nil
}

// FieldNames returns the names of the methods of a Mapping.
func (t *MappingType) FieldNames() []string { return []string{"get", "items", "keys", "values"} }

// mappingGet is the type of Mapping.get.
var mappingGet = NewCallable([]string{"key", "default"}, []Type{Object, Object}, 2, 2, []bool{true, false}, nil, nil, Any)

func (t *MappingType) Supertypes(ctx Context) []Type { return []Type{Collection(t.key)} }
func (t *MappingType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(mappingLike)
	if !ok {
		return false
	}
	if that.isMappingRvalueAssignableTo(t, ctx) {
		return true
	}
	// Invariant in key type, covariant in value type when
	// assigning from a Mapping (which is immutable).
	// TODO(bazel#27370): should Mapping be covariant in key type too?
	that2, ok := that.(*MappingType)
	return ok &&
		ConsistentEquals(t.key, that2.key, ctx) &&
		AssignableFrom(t.value, that2.value, ctx)
}
func (t *MappingType) isRvalueAssignableTo(that collectionLike, ctx Context) bool {
	return false
}
func (t *MappingType) isMappingRvalueAssignableTo(that mappingLike, ctx Context) bool {
	return false
}
func (t *MappingType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return mappingBinary(t, op, that, thisLeft)
}

// -- struct --

// A StructType is the type of an immutable struct-like value, which
// has a set of named fields.
//
// A total struct type permits access only to its specified fields.
// A partial struct type additionally permits access to any other
// field, whose type is presumed to be Any.
//
// Since struct values are immutable, assignability follows
// structural subtyping: every field specified by the LHS type must be
// present in the RHS type (explicitly, or as an unspecified field of a
// partial struct), and its LHS type must be assignable from its RHS
// type. Unspecified fields of a partial LHS are ignored.
//
// Thus struct[{}] (the empty total struct) is assignable from any
// struct type, and struct (the empty partial struct, struct[{}, ...])
// is assignable to and from any struct type.
type StructType struct {
	Base
	internedType
	names   []string // sorted
	fields  map[string]Type
	partial bool
}

// Struct returns the total struct type with the specified fields.
func Struct(fields map[string]Type) *StructType { return mkStruct(fields, false) }

// PartialStruct returns the partial struct type with the specified fields.
func PartialStruct(fields map[string]Type) *StructType { return mkStruct(fields, true) }

// AnyStruct is the type struct, which permits access to any field
// and is assignable to and from any struct type.
var AnyStruct = PartialStruct(nil)

// EmptyStruct is the type struct[{}], the top struct type.
var EmptyStruct = Struct(nil)

func mkStruct(fields map[string]Type, partial bool) *StructType {
	names := slices.Sorted(maps.Keys(fields))
	return intern(
		func() internKey {
			var buf strings.Builder
			fmt.Fprint(&buf, partial)
			for _, name := range names {
				fmt.Fprintf(&buf, ",%q:%d", name, idOf(fields[name]))
			}
			return internKey{kind: "struct", n: -1, rest: buf.String()}
		},
		func() *StructType {
			return &StructType{names: names, fields: maps.Clone(fields), partial: partial}
		})
}

// FieldNames returns the names of the explicitly specified fields, in order.
// The caller must not modify the result.
func (t *StructType) FieldNames() []string { return t.names }

// IsPartial reports whether this is a partial struct type.
func (t *StructType) IsPartial() bool { return t.partial }

// Field returns the type of the named field, or nil if there is no
// such field.
func (t *StructType) Field(name string, ctx Context) Type {
	if ft, ok := t.fields[name]; ok {
		return ft
	}
	if t.partial {
		return Any
	}
	return nil
}

func (t *StructType) AssignableFrom(t2 Type, ctx Context) bool {
	that, ok := t2.(*StructType)
	if !ok {
		return false
	}
	for _, name := range t.names {
		ft2 := that.Field(name, ctx)
		if ft2 == nil || !AssignableFrom(t.fields[name], ft2, ctx) {
			return false
		}
	}
	return true
}

// Binary implements struct + struct, as supported by the struct values
// of package starlarkstruct: the result has the fields of both
// operands, those of the right operand taking precedence.
func (t *StructType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	y, ok := that.(*StructType)
	if op != syntax.PLUS || !ok {
		return nil
	}
	x := t
	if !thisLeft {
		x, y = y, x
	}
	fields := make(map[string]Type, len(x.fields)+len(y.fields))
	for name, ft := range x.fields {
		if y.partial {
			ft = Any // y may have a field of this name, of any type
		}
		fields[name] = ft
	}
	maps.Copy(fields, y.fields)
	return mkStruct(fields, x.partial || y.partial)
}

func (t *StructType) String() string {
	if t == AnyStruct {
		return "struct"
	}
	var buf strings.Builder
	buf.WriteString("struct[")
	writeTypeDict(&buf, t.names, func(name string) Term { return t.fields[name] })
	if t.partial {
		if len(t.names) > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString("...")
	}
	buf.WriteString("]")
	return buf.String()
}

func (t *StructType) Lvalue() Type {
	fields := make(map[string]Type, len(t.fields))
	for k, v := range t.fields {
		fields[k] = Lvalue(v)
	}
	return mkStruct(fields, t.partial)
}

// writeTypeDict prints a dict of type terms, in the form {"k": T, ...}.
func writeTypeDict(buf *strings.Builder, keys []string, value func(string) Term) {
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(syntax.Quote(k, false))
		buf.WriteString(": ")
		buf.WriteString(value(k).String())
	}
	buf.WriteByte('}')
}
