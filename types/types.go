// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package types implements the experimental static type system of
// Starlark: the representation of types, the evaluation of type
// expressions (type tagging), and static type checking.
//
// It follows the experimental type system of the Bazel (Java)
// implementation of Starlark; see
// https://github.com/bazelbuild/bazel/issues/27370.
// THE LANGUAGE AND THIS API ARE UNSTABLE AND MAY CHANGE INCOMPATIBLY.
//
// The type system is gradual: the type [Any] is compatible with every
// other type, and unannotated code is not checked. The principal
// relation is [AssignableFrom].
//
// Types are interned: two types are equal if and only if they are
// identical (==). Application-defined types (which embed [Base]) must
// therefore be canonical, for example by being pointers to singletons.
package types

import (
	"cmp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"weak"

	"go.starlark.net/syntax"
)

// A Term is an argument to a type [Constructor]: either a [Type], or
// one of the non-type terms that may appear among type arguments,
// such as an ellipsis (tuple[int, ...]), a list of types
// (Callable[[int], str]), or a dict of types (struct[{"x": int}]).
type Term interface {
	// String returns a printable representation of the term,
	// which should be valid type syntax if possible; otherwise
	// it should be enclosed in angle brackets.
	String() string
	term()
}

// A Type is a Starlark type.
//
// Application-defined types must embed [Base], and may implement
// any of the optional interfaces [HasSupertypes], [HasAssignableFrom],
// [HasFields], [HasBinary], [HasComparable], [HasSetIndex],
// [HasConstIndex], [HasSetField], [HasSetFieldType], [HasSetIndexType],
// [HasSetElemType], [HasLvalue], and [HasRvalue] to customize their
// behavior.
//
// An application-defined type is callable through its first callable
// supertype (see [AsCallable]), and is a collection through its first
// collection supertype, such as Mapping[K, V], Sequence[T], or
// Collection[T]: it may be indexed, iterated over (by for loops and
// comprehensions), sliced, unpacked by assignment, used as the right
// operand of in and not in, and passed as *args or **kwargs as that
// supertype permits. (Its assignability to collection types, as
// required by built-in functions such as len and sorted, follows from
// its supertypes too.) Whether x[k] = v is permitted is determined by
// the type itself, by [HasSetIndex], and the type of x["k"] for a
// constant string key may be customized by [HasConstIndex]. The types
// of the values accepted by x.f = v and x[k] = v may differ from
// those of x.f and x[k] (see [HasSetFieldType], [HasSetIndexType], and
// [HasSetElemType]).
type Type interface {
	Term
	aType()
}

// Base must be embedded in every application-defined [Type].
type Base struct{}

func (Base) term()  {}
func (Base) aType() {}

// A Context provides information about types that is not available
// to this package, such as the types of the methods of built-in
// types, which are defined by package starlark.
//
// A nil Context reports that no types have fields.
type Context interface {
	// Field returns the type of the named field (or method) of a
	// value of the built-in type t, or nil if there is no such field.
	// The type t is str, bytes, or a list, dict, or set type.
	Field(t Type, name string) Type
}

// A FieldNamesContext is a [Context] that can also list the names of
// the fields (and methods) of a value of the built-in type t, which is
// str, bytes, or a list, dict, or set type.
type FieldNamesContext interface {
	Context
	FieldNames(t Type) []string
}

// builtinField returns the type of the named field of a value of the
// built-in type t, as reported by ctx (which may be nil).
func builtinField(t Type, name string, ctx Context) Type {
	if ctx == nil {
		return nil
	}
	return ctx.Field(t, name)
}

// Optional interfaces implemented by types to customize their behavior.
type (
	// HasSupertypes is implemented by types having supertypes.
	// The result should be ordered from most to least specific.
	HasSupertypes interface {
		Type
		Supertypes(ctx Context) []Type
	}

	// HasAssignableFrom is implemented by types that may be assigned
	// from other types of the same family, other than themselves,
	// for example due to covariance.
	//
	// The method is called by the function [AssignableFrom] after it
	// has handled the trivial cases: t is neither this type nor Any
	// nor Never. The method should report false for any t it does
	// not recognize, as [AssignableFrom] then considers unions and
	// the supertypes of t.
	HasAssignableFrom interface {
		Type
		AssignableFrom(t Type, ctx Context) bool
	}

	// HasFields is implemented by types whose values have fields or
	// methods. Field returns the type of the named field, or nil.
	HasFields interface {
		Type
		Field(name string, ctx Context) Type
	}

	// HasFieldNames is implemented by types having fields (see
	// [HasFields]) that can list their names. FieldNames returns
	// the names of the fields; it is used to suggest a field when
	// an unknown one is accessed. (The result need not be sorted,
	// and the caller must not modify it.)
	HasFieldNames interface {
		Type
		FieldNames() []string
	}

	// HasBinary is implemented by types that support binary
	// operators. Binary returns the result type of x op y where this
	// type is the type of x (if thisLeft) or y (otherwise), and that
	// is the (non-union, non-Never) type of the other operand; or nil
	// if the operation is not supported by this type.
	//
	// The operator is not a comparison (==, !=, <, <=, >, >=) nor a
	// logical operator (and, or).
	HasBinary interface {
		Type
		Binary(op syntax.Token, that Type, thisLeft bool) Type
	}

	// HasUnary is implemented by application-defined types that
	// support the unary operators - and + (syntax.MINUS and
	// syntax.PLUS). Unary returns the type of op x, for x of this
	// type, or nil if the operator is not supported.
	HasUnary interface {
		Type
		Unary(op syntax.Token) Type
	}

	// HasComparable is implemented by types whose values may be
	// ordered (<, <=, >, >=) relative to values of other types.
	// Two types are incomparable iff neither reports true.
	HasComparable interface {
		Type
		ComparableWith(that Type, ctx Context) bool
	}

	// HasSetIndex is implemented by types supporting x[i] = y.
	HasSetIndex interface {
		Type
		SetIndexable() bool
	}

	// HasConstIndex is implemented by application-defined types whose
	// values may be indexed by constant string keys, x["k"], yielding
	// a type that depends on the key, like the fields of a struct (or
	// the elements of a fixed-length tuple, indexed by constant
	// integers).
	//
	// IndexType returns the type of x[key], for x of this type and a
	// string literal key. If the result is nil, the key is unknown:
	// if strict, this is an error; otherwise x[key] is treated like
	// an index by a non-constant string, whose type is determined by
	// the type's collection supertype (such as Mapping[str, V]).
	HasConstIndex interface {
		Type
		IndexType(key string, ctx Context) (t Type, strict bool)
	}

	// HasSetField is implemented by types supporting x.f = y.
	HasSetField interface {
		Type
		SetFieldable() bool
	}

	// HasSetFieldType is implemented by types whose fields accept,
	// on assignment, values other than those of the field's type.
	// For example, an application's field that reads as a struct
	// type may accept a dict (which it converts) or None (which
	// unsets the field).
	//
	// SetFieldType returns the type of the values that may be
	// assigned to the named field, x.f = v, or nil if it is the
	// type of the field itself (see [HasFields]). A field that has
	// an assignment type but no read type is write-only.
	// Assignment also requires that the type be settable (see
	// [HasSetField]).
	HasSetFieldType interface {
		Type
		SetFieldType(name string, ctx Context) Type
	}

	// HasSetIndexType is implemented by application-defined types
	// whose constant string keys accept, on assignment, values other
	// than those of the type of x[key] (compare [HasSetFieldType]).
	//
	// SetIndexType returns the type of the values that may be
	// assigned by x[key] = v, for a string literal key, and true; or
	// false if it is the type of x[key] (see [HasConstIndex]). (For
	// a non-constant key, see [HasSetElemType].) Assignment also requires
	// that the type be settable (see [HasSetIndex]).
	HasSetIndexType interface {
		Type
		SetIndexType(key string, ctx Context) (Type, bool)
	}

	// HasSetElemType is implemented by application-defined
	// collection types whose elements accept, on assignment, values
	// other than those of the element type (or, for a mapping, the
	// value type) of the type's collection supertype. For example,
	// a list of containers whose elements read as Container may
	// accept a dict, which it converts.
	//
	// SetElemType returns the type of the values that may be
	// assigned by x[k] = v when x[k] has the element type of the
	// collection supertype: that is, unless k is a constant string
	// key given a type by [HasSetIndexType] or [HasConstIndex].
	// It returns nil if the type is the element type itself.
	// Assignment also requires that the type be settable (see
	// [HasSetIndex]).
	HasSetElemType interface {
		Type
		SetElemType(ctx Context) Type
	}

	// HasLvalue is implemented by rvalue types and composite types
	// that may contain them; see [Lvalue].
	HasLvalue interface {
		Type
		Lvalue() Type
	}

	// HasRvalue is implemented by types having an rvalue variant;
	// see [Rvalue].
	HasRvalue interface {
		Type
		Rvalue() Type
	}
)

// Supertypes returns the supertypes of t.
func Supertypes(t Type, ctx Context) []Type {
	if t, ok := t.(HasSupertypes); ok {
		return t.Supertypes(ctx)
	}
	return nil
}

// Field returns the type of the named field of a value of type t, or nil.
// A type with a Mapping supertype (directly or not) also has the
// methods of a Mapping (see [MappingType.Field]).
func Field(t Type, name string, ctx Context) Type {
	if t, ok := t.(HasFields); ok {
		if ft := t.Field(name, ctx); ft != nil {
			return ft
		}
	}
	if m := mappingSupertype(t, ctx, 0); m != nil {
		return m.Field(name, ctx)
	}
	return nil
}

// mappingSupertype returns a Mapping supertype of t, or nil.
func mappingSupertype(t Type, ctx Context, depth int) *MappingType {
	if depth > 10 {
		return nil // (defensive: supertypes are acyclic)
	}
	for _, s := range Supertypes(t, ctx) {
		if m, ok := s.(*MappingType); ok {
			return m
		}
		if m := mappingSupertype(s, ctx, depth+1); m != nil {
			return m
		}
	}
	return nil
}

// FieldNames returns the names of the fields of a value of type t, if
// they are known, for use in spelling suggestions: those reported by
// t (see [HasFieldNames]) or by ctx for a built-in type (see
// [FieldNamesContext]), or else those of the supertypes of t. The
// result is sorted and has no duplicates.
func FieldNames(t Type, ctx Context) []string {
	seen := make(map[Type]bool)
	var names []string
	var visit func(t Type)
	visit = func(t Type) {
		if seen[t] {
			return
		}
		seen[t] = true
		if _, ok := t.(*DictShape); ok {
			t = Dict(Str, Any) // the methods of a dict
		}
		if h, ok := t.(HasFieldNames); ok {
			names = append(names, h.FieldNames()...)
			return
		}
		if c, ok := ctx.(FieldNamesContext); ok {
			if ns := c.FieldNames(t); ns != nil {
				names = append(names, ns...)
				return
			}
		}
		for _, super := range Supertypes(t, ctx) {
			visit(super)
		}
	}
	visit(t)
	slices.Sort(names)
	return slices.Compact(names)
}

// SetIndexable reports whether an index expression x[i] for x of type
// t may appear on the left side of an assignment.
func SetIndexable(t Type) bool {
	t2, ok := t.(HasSetIndex)
	return ok && t2.SetIndexable()
}

// SetFieldable reports whether a dot expression x.f for x of type
// t may appear on the left side of an assignment.
func SetFieldable(t Type) bool {
	t2, ok := t.(HasSetField)
	return ok && t2.SetFieldable()
}

// Lvalue returns the type to use when a value of type t is aliased
// by assignment to a variable, parameter, or function result.
//
// Expressions that yield a new unaliased value, such as a list
// literal, have an "rvalue" type. Because such a value cannot be
// aliased, it may safely be treated covariantly: for example, a
// list[int] rvalue may be assigned to a variable of type
// list[int|str], whereas list (lvalue) types are invariant.
// When an rvalue type is propagated to a variable, it is replaced by
// the corresponding lvalue type.
//
// Invariant: for any T assignable to U, T is assignable to Lvalue(U).
func Lvalue(t Type) Type {
	if t, ok := t.(HasLvalue); ok {
		return t.Lvalue()
	}
	return t
}

// Rvalue returns the type that should be inferred for a new,
// unaliased value of type t, such as a literal or the result of a
// binary operation. See [Lvalue].
func Rvalue(t Type) Type {
	if t, ok := t.(HasRvalue); ok {
		return t.Rvalue()
	}
	return t
}

// AssignableFrom reports whether a value of type t2 may be assigned
// to a variable of type t1.
//
// In gradual typing terms, t2 must be a "consistent subtype" of t1:
// there must be a way to substitute zero or more occurrences of Any
// in both types such that t2 becomes a subtype of t1.
func AssignableFrom(t1, t2 Type, ctx Context) bool {
	if t1 == Any || t2 == Any {
		return true
	}
	if t1 == Object {
		return true
	}
	if t2 == Never {
		return true
	}
	if t1 == t2 {
		return true
	}
	if h, ok := t1.(HasAssignableFrom); ok && h.AssignableFrom(t2, ctx) {
		return true
	}
	if u2, ok := t2.(*UnionType); ok {
		for _, sub2 := range u2.types {
			if !AssignableFrom(t1, sub2, ctx) {
				return false
			}
		}
		return true
	}
	if u1, ok := t1.(*UnionType); ok {
		if u1.contains(t2) {
			return true // fast path, notably for large unions of literals
		}
		for _, sub1 := range u1.types {
			if AssignableFrom(sub1, t2, ctx) {
				return true
			}
		}
		return false
	}
	for _, super2 := range Supertypes(t2, ctx) {
		if AssignableFrom(t1, super2, ctx) {
			return true
		}
	}
	return false
}

// ConsistentEquals reports whether values of the two types may be
// assigned to each other. This relation is symmetric but not
// transitive: int and float are each consistent-equal to Any, but not
// to each other. It is used for the invariance of type parameters:
// list[int] is consistent-equal to list[Any].
func ConsistentEquals(t1, t2 Type, ctx Context) bool {
	return AssignableFrom(t1, t2, ctx) && AssignableFrom(t2, t1, ctx)
}

// BinaryOp returns the type of x op y, for x of type lhs and y of type
// rhs, or nil if it cannot be inferred. See [HasBinary] for the
// restrictions on the arguments.
func BinaryOp(lhs Type, op syntax.Token, rhs Type) Type {
	if h, ok := lhs.(HasBinary); ok {
		if res := h.Binary(op, rhs, true); res != nil {
			return res
		}
	}
	if h, ok := rhs.(HasBinary); ok {
		return h.Binary(op, lhs, false)
	}
	return nil
}

// Comparable reports whether values of the two (possibly union) types
// may be ordered by <, <=, >, >=.
func Comparable(x, y Type, ctx Context) bool {
	return comparableWith(x, y, ctx) || comparableWith(y, x, ctx)
}

func comparableWith(x, y Type, ctx Context) bool {
	h, ok := x.(HasComparable)
	return ok && h.ComparableWith(y, ctx)
}

// -- interning --

// Interned types are held weakly, so that a type is freed once
// nothing else refers to it. This matters for long-running
// applications: dynamic type checking computes the type of each
// argument value, so the set of types ever created is unbounded.
//
// An interning key is composed of the IDs of the type's components.
// IDs are never reused, so a key cannot be confused with that of a
// type that was freed and whose memory was reallocated.
//
// Interning is lock-free, so that concurrent dynamic type checks
// (which intern the types of argument values) do not contend.
// Looking up an existing type requires no lock; concurrent attempts
// to create the same type are resolved by compare-and-swap, so all
// callers observe the same canonical type.
var (
	internTab  sync.Map // maps internKey to weak.Pointer[P] for some type *P
	lastTypeID atomic.Uint64
	otherIDs   sync.Map // maps Type to uint64: IDs of types not created by intern
)

// internedType is embedded in each type created by intern,
// and in the primitive types, to record their IDs.
type internedType struct{ id uint64 }

func (x *internedType) internID() uint64      { return x.id }
func (x *internedType) setInternID(id uint64) { x.id = id }

// idOf returns the unique ID of type t.
//
// Application-defined types, which are not created by intern, are
// recorded in otherIDs and never freed. This is harmless, as they
// are expected to be canonical, and thus few.
func idOf(t Type) uint64 {
	if x, ok := t.(interface{ internID() uint64 }); ok {
		return x.internID()
	}
	if id, ok := otherIDs.Load(t); ok {
		return id.(uint64)
	}
	id, _ := otherIDs.LoadOrStore(t, lastTypeID.Add(1))
	return id.(uint64)
}

// An internKey identifies an interned type. Common types (those with
// at most four components) are identified without allocating a string.
type internKey struct {
	kind   string
	ids    [maxInlineIDs]uint64 // IDs of the components, if n >= 0
	n      int                  // number of components in ids, or -1 if in rest
	rvalue bool
	rest   string // encoding of the components (if n < 0) and other attributes
}

const maxInlineIDs = 4

// keyFor returns the key for a type of the specified kind whose
// components are types.
func keyFor(kind string, types ...Type) internKey {
	k := internKey{kind: kind, n: len(types)}
	if len(types) > maxInlineIDs {
		k.n, k.rest = -1, keyOf(types)
		return k
	}
	for i, t := range types {
		k.ids[i] = idOf(t)
	}
	return k
}

// keyOf returns a string that identifies the given list of types.
func keyOf(types []Type) string {
	var buf []byte
	for i, t := range types {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendUint(buf, idOf(t), 10)
	}
	return string(buf)
}

// intern returns the canonical type for the specified key,
// creating it with mk if necessary. mk may be called even if the
// result is not used, so it must have no side effects.
func intern[P any, T interface {
	*P
	Type
	setInternID(uint64)
}](key func() internKey, mk func() T) T {
	k := key()
	for {
		old, ok := internTab.Load(k)
		if ok {
			if p := old.(weak.Pointer[P]).Value(); p != nil {
				return T(p)
			}
			// The previous type for this key was freed.
		}
		t := mk()
		t.setInternID(lastTypeID.Add(1))
		w := weak.Make((*P)(t))
		var stored bool
		if ok {
			stored = internTab.CompareAndSwap(k, old, w)
		} else {
			_, loaded := internTab.LoadOrStore(k, w)
			stored = !loaded
		}
		if stored {
			runtime.AddCleanup((*P)(t), unintern[P], internEntry[P]{k, w})
			return t
		}
		// Another goroutine changed the entry first; use its type.
	}
}

// An internEntry records the weak pointer stored in internTab for a key.
type internEntry[P any] struct {
	key internKey
	ptr weak.Pointer[P]
}

// unintern removes the entry for a type once it has been freed,
// unless the entry has since been replaced by a new type.
func unintern[P any](e internEntry[P]) {
	internTab.CompareAndDelete(e.key, e.ptr)
}

// -- primitive types --

// A primitive is a singleton type with no parameters. Primitive types
// with behavior of their own, such as int, embed it.
type primitive struct {
	Base
	internedType // a fixed ID, so idOf needs no table lookup
	name         string
	order        unionOrder
}

func newPrimitive(name string, order unionOrder) primitive {
	return primitive{internedType: internedType{lastTypeID.Add(1)}, name: name, order: order}
}

var (
	primitiveObject = newPrimitive("object", orderObject)
	primitiveTypeT  = newPrimitive("Type", orderTypeT)
)

func (t *primitive) String() string { return t.name }

// The primitive types.
var (
	// Any is the dynamic type of gradual typing. It is compatible
	// with every type, but not related to any other type by subtyping.
	Any Type = &anyType{newPrimitive("Any", orderAny)}

	// Object is the top type of the type hierarchy. It admits all
	// values, but supports only the operations valid on every type.
	Object Type = &primitiveObject

	// Never is the bottom type. It admits no values but supports every
	// operation. An expression of type Never (such as a call to fail)
	// is unreachable, assuming the typing is sound.
	Never Type = &neverType{newPrimitive("Never", orderNever)}

	None  Type = &noneType{newPrimitive("None", orderNone)}
	Bool  Type = &boolType{newPrimitive("bool", orderBool)}
	Int   Type = &intType{newPrimitive("int", orderInt)}
	Float Type = &floatType{newPrimitive("float", orderFloat)}
	Str   Type = &strType{newPrimitive("str", orderStr)}
	Bytes Type = &bytesType{newPrimitive("bytes", orderBytes)} // (Go only)

	// TypeT is the type of a reified type value, such as the symbol
	// introduced by a type alias statement, or a built-in type
	// constructor such as list. Its name is "Type".
	TypeT Type = &primitiveTypeT

	// Numeric is the frequently used union int | float.
	Numeric = Union(Int, Float).(*UnionType)
)

func isNumeric(t Type) bool { return t == Int || t == Float }

type anyType struct{ primitive }

func (t *anyType) Field(name string, ctx Context) Type {
	return Any
}

// TODO(bazel#27370): infer a more precise type when one operand is not Any.
func (t *anyType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.IN, syntax.NOT_IN:
		// If we are the LHS, defer to the RHS, which determines
		// whether it is membership-testable. If we are the RHS,
		// act as a membership-testable type that allows any LHS.
		if thisLeft {
			return nil
		}
		return Bool
	}
	return Any
}
func (t *anyType) ComparableWith(that Type, ctx Context) bool {
	// Rather than enumerate all comparable types here, defer to
	// that.ComparableWith(Any).
	return that == Any
}
func (t *anyType) SetIndexable() bool { return true }
func (t *anyType) SetFieldable() bool { return true }

type neverType struct{ primitive }

// Never, the bottom type, is comparable to anything; in particular,
// this allows an empty list (list[Never]) to be compared to any list.
func (t *neverType) ComparableWith(that Type, ctx Context) bool { return true }
func (t *neverType) SetIndexable() bool                         { return true }
func (t *neverType) SetFieldable() bool                         { return true }
func (t *neverType) Field(name string, ctx Context) Type        { return Never }

type noneType struct{ primitive }

func (t *noneType) Supertypes(ctx Context) []Type { return []Type{TypeT} }

type boolType struct{ primitive }

func (t *boolType) ComparableWith(that Type, ctx Context) bool {
	return AssignableFrom(Bool, that, ctx)
}

type intType struct{ primitive }

func (t *intType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.PLUS, syntax.MINUS, syntax.PERCENT, syntax.SLASHSLASH:
		if isNumeric(that) {
			return that
		}
	case syntax.SLASH:
		if isNumeric(that) {
			return Float
		}
	case syntax.STAR:
		// The repetition operator (int * str, int * list, etc) is
		// assumed to be symmetric and implemented by the other
		// operand, so defer to it in the non-numeric case.
		if isNumeric(that) {
			return that
		}
	case syntax.AMP, syntax.CIRCUMFLEX, syntax.GTGT, syntax.LTLT, syntax.PIPE:
		if that == Int {
			return Int
		}
	}
	return nil
}
func (t *intType) ComparableWith(that Type, ctx Context) bool {
	return AssignableFrom(Numeric, that, ctx)
}

type floatType struct{ primitive }

func (t *floatType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.PLUS, syntax.MINUS, syntax.PERCENT, syntax.SLASH, syntax.SLASHSLASH, syntax.STAR:
		if isNumeric(that) {
			return Float
		}
	}
	return nil
}
func (t *floatType) ComparableWith(that Type, ctx Context) bool {
	return AssignableFrom(Numeric, that, ctx)
}

type strType struct{ primitive }

func (t *strType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.PLUS:
		if that == Str {
			return Str
		}
	case syntax.PERCENT:
		// String formatting allows anything on the RHS.
		if thisLeft {
			return Str
		}
	case syntax.STAR:
		if that == Int {
			return Str
		}
	case syntax.IN, syntax.NOT_IN:
		// If we are the LHS, defer to the RHS.
		// If we are the RHS, handle Any explicitly, since Any defers to us.
		if !thisLeft && (that == Str || that == Any) {
			return Bool
		}
	}
	return nil
}
func (t *strType) Field(name string, ctx Context) Type { return builtinField(t, name, ctx) }
func (t *strType) ComparableWith(that Type, ctx Context) bool {
	return that == Str || that == Any
}

// bytesType is the type of Go Starlark's bytes values.
type bytesType struct{ primitive }

func (t *bytesType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	switch op {
	case syntax.PLUS:
		if that == Bytes {
			return Bytes
		}
	case syntax.STAR:
		if that == Int {
			return Bytes
		}
	case syntax.IN, syntax.NOT_IN:
		// bytes in bytes, int in bytes
		if !thisLeft && (that == Bytes || that == Int || that == Any) {
			return Bool
		}
	}
	return nil
}
func (t *bytesType) Field(name string, ctx Context) Type { return builtinField(t, name, ctx) }
func (t *bytesType) ComparableWith(that Type, ctx Context) bool {
	return that == Bytes || that == Any
}

// -- unions --

// A UnionType is the union of two or more types, none of which is
// Never, Object, or a union. See [Union].
type UnionType struct {
	Base
	internedType
	types []Type // sorted; see compareUnionElems

	// set holds the elements of a large union, for the fast
	// membership tests that keep unions of hundreds of literal
	// types efficient. It is built on first use.
	setOnce sync.Once
	set     map[Type]struct{}
}

// maxLinearUnion is the size above which membership in a union is
// tested using a map.
const maxLinearUnion = 16

// contains reports whether t is an element of the union.
func (u *UnionType) contains(t Type) bool {
	if len(u.types) <= maxLinearUnion {
		return slices.Contains(u.types, t)
	}
	u.setOnce.Do(func() {
		u.set = make(map[Type]struct{}, len(u.types))
		for _, e := range u.types {
			u.set[e] = struct{}{}
		}
	})
	_, ok := u.set[t]
	return ok
}

// Types returns the elements of the union. The caller must not modify it.
func (u *UnionType) Types() []Type { return u.types }

func (u *UnionType) String() string {
	// Literal types (which are adjacent) are printed together, in
	// the compact form Literal["a", "b"].
	var buf strings.Builder
	for i := 0; i < len(u.types); i++ {
		if i > 0 {
			buf.WriteString(" | ")
		}
		if _, ok := u.types[i].(*LiteralType); ok {
			var lits []*LiteralType
			for ; i < len(u.types); i++ {
				lit, ok := u.types[i].(*LiteralType)
				if !ok {
					break
				}
				lits = append(lits, lit)
			}
			i--
			writeLiterals(&buf, lits)
			continue
		}
		buf.WriteString(u.types[i].String())
	}
	return buf.String()
}

func (u *UnionType) Lvalue() Type {
	elems := make([]Type, len(u.types))
	for i, t := range u.types {
		elems[i] = Lvalue(t)
	}
	return Union(elems...)
}

func (u *UnionType) ComparableWith(that Type, ctx Context) bool {
	for _, t := range u.types {
		if !Comparable(t, that, ctx) {
			return false
		}
	}
	return true
}

func (u *UnionType) Field(name string, ctx Context) Type {
	results := make([]Type, 0, len(u.types))
	for _, t := range u.types {
		res := Field(t, name, ctx)
		if res == nil {
			return nil
		}
		results = append(results, res)
	}
	return Union(results...)
}

func (u *UnionType) SetIndexable() bool {
	for _, t := range u.types {
		if !SetIndexable(t) {
			return false
		}
	}
	return true
}

func (u *UnionType) SetFieldable() bool {
	for _, t := range u.types {
		if !SetFieldable(t) {
			return false
		}
	}
	return true
}

// Union returns the union of the specified types.
//
// Nested unions are flattened, and duplicates and occurrences of
// Never are removed. If any element is Object, the result is Object.
// If only a single type remains, it is returned; if none remain, the
// result is Never.
func Union(types ...Type) Type {
	if len(types) == 1 {
		return types[0] // fast path
	}
	// Flatten nested unions, removing Never and duplicates.
	// Small unions (the common case) are deduplicated by linear
	// search, larger ones with a map.
	const maxLinear = maxLinearUnion
	var buf [8]Type // avoids allocation when the union already exists
	elems := buf[:0]
	var seen map[Type]bool
	add := func(t Type) {
		if t == Never {
			return
		}
		if seen != nil {
			if seen[t] {
				return
			}
			seen[t] = true
		} else if slices.Contains(elems, t) {
			return
		} else if len(elems) == maxLinear {
			seen = make(map[Type]bool)
			for _, e := range elems {
				seen[e] = true
			}
			seen[t] = true
		}
		elems = append(elems, t)
	}
	for _, t := range types {
		if t == Object {
			return Object
		}
		if u, ok := t.(*UnionType); ok {
			for _, e := range u.types {
				add(e) // (a union never contains Object)
			}
		} else {
			add(t)
		}
	}
	switch len(elems) {
	case 0:
		return Never
	case 1:
		return elems[0]
	}
	slices.SortStableFunc(elems, compareUnionElems)
	return intern(
		func() internKey { return keyFor("union", elems...) },
		func() *UnionType { return &UnionType{types: slices.Clone(elems)} })
}

// Unfold returns the elements of t if it is a union, or else just t.
func Unfold(t Type) []Type {
	if u, ok := t.(*UnionType); ok {
		return u.types
	}
	return []Type{t}
}

// unionOrder defines the canonical order of the kinds of union elements.
//
// The order is that of the names of the corresponding classes of the
// Java implementation (for example, AutoValue_Types_ListType precedes
// Types$IntType), except that application-defined types follow the
// built-in ones and None is last, so that the two implementations
// print unions identically.
type unionOrder int

const (
	orderCollection unionOrder = iota
	orderDictRvalue
	orderDict
	orderFixedTuple
	orderGeneralCallable
	orderHomogeneousTuple
	orderListRvalue
	orderList
	orderMapping
	orderSequence
	orderSetRvalue
	orderSet
	orderSimpleCallable
	orderStruct
	orderTypeFunction
	orderAnyCallable
	orderAny
	orderBool
	orderBytes
	orderFloat
	orderInt
	orderLiteral
	orderNever
	orderObject
	orderStr
	orderTypeT
	orderAppDefined
	orderNone
)

func (t *primitive) unionOrder() unionOrder { return t.order }

// orderOf returns the union order of a type.
func orderOf(t Type) unionOrder {
	switch t := t.(type) {
	case interface{ unionOrder() unionOrder }: // primitives
		return t.unionOrder()
	case *CollectionType:
		return orderCollection
	case *DictType:
		if t.rvalue {
			return orderDictRvalue
		}
		return orderDict
	case *FixedTupleType:
		return orderFixedTuple
	case *GeneralCallable:
		return orderGeneralCallable
	case *HomogeneousTupleType:
		return orderHomogeneousTuple
	case *ListType:
		if t.rvalue {
			return orderListRvalue
		}
		return orderList
	case *MappingType:
		return orderMapping
	case *SequenceType:
		return orderSequence
	case *SetType:
		if t.rvalue {
			return orderSetRvalue
		}
		return orderSet
	case *SimpleCallableType:
		return orderSimpleCallable
	case *StructType:
		return orderStruct
	case *TypeFunctionType:
		return orderTypeFunction
	case *anyCallable:
		return orderAnyCallable
	case *LiteralType:
		return orderLiteral
	}
	return orderAppDefined
}

// compareUnionElems defines the canonical order of union elements:
// by kind (see [unionOrder]), then by string representation.
func compareUnionElems(x, y Type) int {
	if c := cmp.Compare(orderOf(x), orderOf(y)); c != 0 {
		return c
	}
	return strings.Compare(x.String(), y.String())
}
