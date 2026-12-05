// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

// This file connects the interpreter to the experimental static type
// system (package types): the static types of values and built-ins,
// type alias values, and dynamic type checking.

import (
	"fmt"
	"iter"
	"log"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A TypedValue is a value that reports its own static type.
// Application-defined values may implement it to participate in
// type checking; other application values have type Any.
type TypedValue interface {
	Value
	StarlarkType() types.Type
}

// A TypedStruct is a value whose static type is the total struct type
// of its fields, struct[{"f": T, ...}], where T is the type of the value
// of field f; for example, a starlarkstruct.Struct.
//
// [StarlarkType] computes the type of a TypedStruct from its fields,
// only when it is needed, regardless of any StarlarkType method.
// A dynamic type check of a TypedStruct against a struct type
// examines only the fields named by that type, so it is cheap even for
// a struct with many fields.
type TypedStruct interface {
	Value
	// StructFields returns an iterator over the names and values of
	// the fields.
	StructFields() iter.Seq2[string, Value]
	// StructField returns the value of the named field, and reports
	// whether there is such a field.
	StructField(name string) (Value, bool)
}

// A TypeConstructorValue is a value that may be used within a type
// expression, such as the value of a type alias statement.
// Applications may predeclare such values to define types.
type TypeConstructorValue interface {
	Value
	TypeConstructor() types.Constructor
}

// A TypeValue is a reified type: the run-time value of a type alias
// statement, or of a universal type name such as Any.
type TypeValue struct {
	ctor    types.Constructor
	nullary types.Type
}

var (
	_ TypeConstructorValue = (*TypeValue)(nil)
	_ TypedValue           = (*TypeValue)(nil)
)

// NewTypeValue returns a new value wrapping the type constructor.
func NewTypeValue(ctor types.Constructor) *TypeValue {
	return &TypeValue{ctor: ctor, nullary: types.Nullary(ctor)}
}

func (v *TypeValue) String() string                     { return "<Type " + v.ctor.String() + ">" }
func (v *TypeValue) Type() string                       { return "Type" }
func (v *TypeValue) Freeze()                            {} // immutable
func (v *TypeValue) Truth() Bool                        { return True }
func (v *TypeValue) Hash() (uint32, error)              { return hashString(v.ctor.String()), nil }
func (v *TypeValue) TypeConstructor() types.Constructor { return v.ctor }
func (v *TypeValue) StarlarkType() types.Type           { return types.TypeT }

// HasInstance reports whether x is an instance of the type denoted by
// this value (applied to no arguments).
func (v *TypeValue) HasInstance(x Value) bool {
	return types.AssignableFrom(v.nullary, StarlarkType(x), TypeContext())
}

// typeUniverse returns the values of the universal type constructors
// whose names are not already in Universe, such as Any and Sequence.
// They are visible only to files whose options resolve types.
// (It is computed lazily since Universe is populated by an init function.)
var typeUniverse = sync.OnceValue(func() StringDict {
	env := make(StringDict)
	for name, ctor := range types.Universe {
		if _, ok := Universe[name]; !ok {
			env[name] = NewTypeValue(ctor)
		}
	}
	return env
})

// isUniversalFunc returns the predicate for universal names,
// which includes the extra type constructors if types are resolved.
func isUniversalFunc(opts *syntax.FileOptions) func(string) bool {
	if opts.ResolveTypes() {
		return func(name string) bool { return Universe.Has(name) || typeUniverse().Has(name) }
	}
	return Universe.Has
}

// universeLookup returns the value of a universal name.
func universeLookup(name string) Value {
	if v := Universe[name]; v != nil {
		return v
	}
	return typeUniverse()[name]
}

// -- static types of values --

// maxTypeDepth limits the depth of the computed type of a nested value.
const maxTypeDepth = 50

// StarlarkType returns the static type of the value x, as used by
// dynamic type checking: for example, list[int | str] for [1, "a"].
// Values of application-defined types that do not implement
// [TypedValue] have type Any.
//
// The type of a frozen list, dict, or set is an rvalue type (see
// [types.Lvalue]), which is covariant: a frozen value cannot be
// mutated, so it cannot violate the type of another reference to
// it. For example, a frozen {} (whose type is dict[Never, Never]) is
// an instance of dict[str, int], and a frozen ["a"] of
// list[str | None]. The type of an unfrozen list, dict, or set is an
// ordinary (invariant) type; if it is empty, its element types are Any.
func StarlarkType(x Value) types.Type {
	return starlarkType(x, 0)
}

func starlarkType(x Value, depth int) types.Type {
	if depth > maxTypeDepth {
		return types.Any // self-referential or deeply nested value
	}
	switch x := x.(type) {
	case NoneType:
		return types.None
	case Bool:
		return types.Bool
	case Int:
		return types.Int
	case Float:
		return types.Float
	case String:
		return types.Str
	case Bytes:
		return types.Bytes
	case *List:
		if len(x.elems) == 0 {
			if x.frozen {
				return emptyFrozenList
			}
			return listOfAny
		}
		var buf [4]types.Type
		elems := buf[:0]
		for _, e := range x.elems {
			elems = addType(elems, starlarkType(e, depth+1))
		}
		if x.frozen {
			return types.ListRvalue(types.Union(elems...))
		}
		return types.List(types.Union(elems...))
	case Tuple:
		elems := make([]types.Type, len(x))
		for i, e := range x {
			elems[i] = starlarkType(e, depth+1)
		}
		return types.Tuple(elems...)
	case *Dict:
		if x.Len() == 0 {
			if x.ht.frozen {
				return emptyFrozenDict
			}
			return dictOfAny
		}
		var kbuf, vbuf [4]types.Type
		keys, values := kbuf[:0], vbuf[:0]
		for e := x.ht.head; e != nil; e = e.next {
			keys = addType(keys, starlarkType(e.key, depth+1))
			values = addType(values, starlarkType(e.value, depth+1))
		}
		if x.ht.frozen {
			return types.DictRvalue(types.Union(keys...), types.Union(values...))
		}
		return types.Dict(types.Union(keys...), types.Union(values...))
	case *Set:
		if x.Len() == 0 {
			if x.ht.frozen {
				return emptyFrozenSet
			}
			return setOfAny
		}
		var buf [4]types.Type
		elems := buf[:0]
		for e := x.ht.head; e != nil; e = e.next {
			elems = addType(elems, starlarkType(e.key, depth+1))
		}
		if x.ht.frozen {
			return types.SetRvalue(types.Union(elems...))
		}
		return types.Set(types.Union(elems...))
	case rangeValue:
		return types.Sequence(types.Int)
	case *Function:
		return x.StarlarkType()
	case *Builtin:
		return x.StarlarkType()
	case TypedStruct: // (before TypedValue)
		var fields map[string]types.Type
		for name, v := range x.StructFields() {
			if fields == nil {
				fields = make(map[string]types.Type)
			}
			fields[name] = starlarkType(v, depth+1)
		}
		return types.Struct(fields)
	case TypedValue:
		return x.StarlarkType()
	}
	return types.Any
}

// addType adds t to the set of distinct types ts.
//
// It is used to accumulate the types of the elements of a collection,
// which usually has only a few distinct types, so the set is a slice
// (typically on the stack), not a map.
func addType(ts []types.Type, t types.Type) []types.Type {
	// Elements of the same type are usually adjacent.
	if n := len(ts); n > 0 && ts[n-1] == t || slices.Contains(ts, t) {
		return ts
	}
	return append(ts, t)
}

// StarlarkType returns the static type of the function: its declared
// type if its signature has type annotations (and it was compiled
// with type information), or else a callable type whose parameters
// and result are all Any.
func (fn *Function) StarlarkType() types.Type {
	if fn.funcode.Type != nil {
		return fn.funcode.Type
	}
	// Compute the all-Any type from the parameters.
	n := fn.numNonResidualParams()
	names := make([]string, n)
	mandatory := make([]bool, n)
	for i := 0; i < n; i++ {
		names[i] = fn.funcode.Locals[i].Name
		mandatory[i] = fn.ParamDefault(i) == nil
	}
	var varargs, kwargs types.Type
	if fn.HasVarargs() {
		varargs = types.Any
	}
	if fn.HasKwargs() {
		kwargs = types.Any
	}
	numPositional := n - fn.funcode.NumKwonlyParams
	return types.NewCallable(names, nil, 0, numPositional, mandatory, varargs, kwargs, types.Any)
}

func (fn *Function) numNonResidualParams() int {
	n := fn.NumParams()
	if fn.HasVarargs() {
		n--
	}
	if fn.HasKwargs() {
		n--
	}
	return n
}

// -- static types of built-ins --

var builtinTypes struct {
	once     sync.Once
	universe map[string]types.Type // types of universal symbols
	ctx      *typeContext
}

// typeContext implements types.Context using the signatures of the
// methods of the built-in types.
type typeContext struct {
	str, bytes, list, dict, set map[string]types.Type
}

func (c *typeContext) Field(t types.Type, name string) types.Type {
	switch t := t.(type) {
	case *types.ListType:
		if m := listMutator(t, name); m != nil {
			return m
		}
		return c.list[name]
	case *types.DictType:
		return c.dict[name]
	case *types.SetType:
		return c.set[name]
	}
	switch t {
	case types.Str:
		return c.str[name]
	case types.Bytes:
		return c.bytes[name]
	}
	return nil
}

// listMutator returns the type of the named method of list type t, if
// it is a method that adds elements (append, extend, or insert): the
// type of its elements is that of t, so that x.append("a") is an error
// if x is a list[int], or a list[Never] (such as the type of an
// empty list literal within a dict literal). The methods of a list
// rvalue type, such as the type of a frozen list, accept any elements.
func listMutator(t *types.ListType, name string) types.Type {
	elem := t.ElemType()
	if t.IsRvalue() || elem == types.Any {
		return nil // use the generic type
	}
	switch name {
	case "append":
		return types.NewCallable([]string{"item"}, []types.Type{elem}, 1, 1, []bool{true}, nil, nil, types.None)
	case "extend":
		return types.NewCallable([]string{"items"}, []types.Type{types.Collection(elem)}, 1, 1, []bool{true}, nil, nil, types.None)
	case "insert":
		return types.NewCallable([]string{"index", "item"}, []types.Type{types.Int, elem}, 2, 2, []bool{true, true}, nil, nil, types.None)
	}
	return nil
}

// FieldNames returns the names of the methods of the built-in type t
// (see [types.FieldNamesContext]).
func (c *typeContext) FieldNames(t types.Type) []string {
	var m map[string]types.Type
	switch t.(type) {
	case *types.ListType:
		m = c.list
	case *types.DictType:
		m = c.dict
	case *types.SetType:
		m = c.set
	}
	switch t {
	case types.Str:
		m = c.str
	case types.Bytes:
		m = c.bytes
	}
	if m == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(m))
}

// typeFunctions are the universal functions that are also type constructors.
var typeFunctions = map[string]bool{
	"bool": true, "bytes": true, "dict": true, "float": true, "int": true,
	"list": true, "set": true, "str": true, "tuple": true,
}

func initBuiltinTypes() {
	parse := func(sigs map[string]string) map[string]types.Type {
		m := make(map[string]types.Type, len(sigs))
		for name, sig := range sigs {
			t, err := types.ParseSignature(sig, nil)
			if err != nil {
				log.Panicf("invalid signature for built-in %s: %v", name, err)
			}
			m[name] = t
		}
		return m
	}
	builtinTypes.ctx = &typeContext{
		str:   parse(stringMethodSignatures),
		bytes: parse(bytesMethodSignatures),
		list:  parse(listMethodSignatures),
		dict:  parse(dictMethodSignatures),
		set:   parse(setMethodSignatures),
	}
	universe := parse(universeSignatures)
	for name := range typeFunctions {
		if t, ok := universe[name]; ok {
			universe[name] = types.TypeFunction(t)
		}
	}
	universe["None"] = types.None
	universe["True"] = types.Bool
	universe["False"] = types.Bool
	for name := range typeUniverse() {
		universe[name] = types.TypeT
	}
	builtinTypes.universe = universe
}

// TypeContext returns the type context that describes the fields and
// methods of the built-in types.
func TypeContext() types.Context {
	builtinTypes.once.Do(initBuiltinTypes)
	return builtinTypes.ctx
}

// UniversalType returns the static type of the named universal symbol,
// or nil if there is no such symbol.
func UniversalType(name string) types.Type {
	builtinTypes.once.Do(initBuiltinTypes)
	return builtinTypes.universe[name]
}

// NewTypedBuiltin is like [NewBuiltin], but the new built-in function
// has the declared static type t, which is reported by its
// StarlarkType method (and by [StarlarkType]). Static type checking
// uses it to check calls to the function, for example when it is
// predeclared, or loaded (see [LoadableModule]). Bound methods
// derived from it by [Builtin.BindReceiver] have the same type.
//
// The type is not checked dynamically: the implementation of the
// function must check its arguments as usual, for example using
// [UnpackArgs], and should be consistent with t.
func NewTypedBuiltin(name string, fn func(thread *Thread, fn *Builtin, args Tuple, kwargs []Tuple) (Value, error), t types.CallableType) *Builtin {
	b := NewBuiltin(name, fn)
	if t != nil {
		b.typ = &t
	}
	return b
}

// StarlarkType returns the static type of the built-in function or
// method: its declared type, if it was created by [NewTypedBuiltin];
// or the type of a universal function or of a method of a built-in
// type; or else Callable.
func (b *Builtin) StarlarkType() types.Type {
	if b.typ != nil {
		return *b.typ
	}
	if t := builtinType(b); t != nil {
		return t
	}
	return types.AnyCallable
}

// builtinType returns the type of a universal function or a built-in
// method, or nil if unknown.
func builtinType(b *Builtin) types.Type {
	ctx := TypeContext().(*typeContext)
	switch b.recv.(type) {
	case nil:
		if Universe[b.name] == b {
			return UniversalType(b.name)
		}
		return nil
	case String:
		return ctx.str[b.name]
	case Bytes:
		return ctx.bytes[b.name]
	case *List:
		return ctx.list[b.name]
	case *Dict:
		return ctx.dict[b.name]
	case *Set:
		return ctx.set[b.name]
	}
	return nil
}

// -- the static environment of a module --

// typesModule implements types.Module for a file executed in the
// specified predeclared environment (and, for a REPL, globals).
type typesModule struct {
	predeclared StringDict
	globals     StringDict   // may be nil
	loader      types.Loader // may be nil
}

var _ types.Module = (*typesModule)(nil)

func (m *typesModule) PredeclaredType(name string) types.Type {
	if v, ok := m.predeclared[name]; ok {
		return StarlarkType(v)
	}
	return nil
}

func (m *typesModule) UniversalType(name string) types.Type { return UniversalType(name) }

func (m *typesModule) GlobalType(name string) types.Type {
	if v, ok := m.globals[name]; ok {
		return StarlarkType(v)
	}
	return nil
}

func (m *typesModule) Context() types.Context { return TypeContext() }

func (m *typesModule) TypeConstructor(scope resolve.Scope, name string) types.Constructor {
	var v Value
	switch scope {
	case resolve.Universal:
		return types.Universe[name]
	case resolve.Predeclared:
		v = m.predeclared[name]
	case resolve.Global:
		v = m.globals[name]
	}
	if tc, ok := v.(TypeConstructorValue); ok {
		return tc.TypeConstructor()
	}
	return nil
}

// TypeModule returns a [types.Module] describing the static
// environment of a file executed with the specified predeclared names.
func TypeModule(predeclared StringDict) types.Module {
	return &typesModule{predeclared: predeclared}
}

// LoadableModule returns a [types.LoadableModule] describing a module
// that has already been executed, given its globals, for use by a
// [types.Loader] (see [FileProgramLoader]).
//
// Its exports are the module's globals, except those whose names
// begin with an underscore, which cannot be loaded. The type of each is
// [StarlarkType] of its value; for example, a function with an
// annotated signature has its declared type, and an unannotated
// function a callable type whose parameters and result are Any. An
// export is a type constructor (and so may be used within type
// expressions) if its value implements [TypeConstructorValue], as
// does the value of a type alias statement.
func LoadableModule(globals StringDict) types.LoadableModule {
	return loadableModule(globals)
}

type loadableModule StringDict

func (m loadableModule) HasExport(name string) bool {
	return !strings.HasPrefix(name, "_") && StringDict(m).Has(name)
}

func (m loadableModule) Exports() []string {
	var names []string
	for name := range m {
		if !strings.HasPrefix(name, "_") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (m loadableModule) ExportType(name string) types.Type {
	if v, ok := m[name]; ok {
		return StarlarkType(v)
	}
	return nil
}

func (m loadableModule) ExportConstructor(name string) types.Constructor {
	if tc, ok := m[name].(TypeConstructorValue); ok {
		return tc.TypeConstructor()
	}
	return nil
}

// tagAndCheck performs type tagging and (if enabled) static type
// checking of a resolved file. It returns nil if type information
// is not required.
func tagAndCheck(f *syntax.File, module *typesModule) (*types.Table, error) {
	if !f.Options.ResolveTypes() {
		return nil, nil
	}
	table := types.Tag(f, module, module.loader)
	if err := table.Err(); err != nil {
		return nil, err
	}
	if f.Options.StaticTypeCheck {
		types.Check(f, table, module)
		if err := table.Err(); err != nil {
			return nil, err
		}
	}
	return table, nil
}

// -- dynamic type checking --

// isInstance reports whether x is a valid value of type t, that is,
// whether t is assignable from the type of x.
//
// Computing the type of a collection requires visiting all its
// elements, so isInstance first tries to decide from the kind of the
// collection alone: it is rejected if t does not accept a collection
// of that kind with elements of any type, and it is accepted if t
// accepts such a collection without constraining its elements (as
// for list, or Collection[Any]).
func isInstance(x Value, t types.Type) bool {
	if t == types.Any || t == types.Object {
		return true
	}
	// If a struct type is wanted, check only the fields that it names,
	// without computing the type of the whole struct value. (If this
	// fails, the general check below decides, for example if t is a
	// union with another kind of type.) The value is examined only if
	// t mentions a struct type, so that the checks of other types,
	// the common case, do not pay for the interface assertion.
	//
	// Likewise, a dict is checked against a dict shape by examining
	// its keys and values, and a string against a literal type by
	// its value.
	if k := wantedKinds(t); k != 0 {
		switch x := x.(type) {
		case TypedStruct:
			if k&wantStruct != 0 {
				for _, u := range types.Unfold(t) {
					if st, ok := u.(*types.StructType); ok && structIsInstance(x, st) {
						return true
					}
				}
			}
		case *Dict:
			if k&wantShape != 0 {
				for _, u := range types.Unfold(t) {
					if sh, ok := u.(*types.DictShape); ok && shapeIsInstance(x, sh) {
						return true
					}
				}
			}
		case String:
			if k&wantLiteral != 0 && types.AssignableFrom(t, types.Literal(string(x)), TypeContext()) {
				return true
			}
		}
		// A collection whose wanted type has such types within its
		// type arguments is checked element by element, since the
		// type of the collection (list[dict[str, str]], say) would
		// not be assignable to it (list[BedDict]).
		if k&wantDeep != 0 {
			switch x.(type) {
			case *List, Tuple, *Set, *Dict:
				for _, u := range types.Unfold(t) {
					if wantedKinds(u)&wantDeep != 0 && elemsAreInstances(x, u) {
						return true
					}
				}
			}
		}
	}
	if shallow := shallowType(x); shallow != nil {
		if !types.AssignableFrom(t, shallow, TypeContext()) {
			return false // e.g. a list where a str is wanted
		}
		for _, u := range types.Unfold(t) {
			if unconstrained[u] && types.AssignableFrom(u, shallow, TypeContext()) {
				return true // e.g. a list where list or Sequence is wanted
			}
		}
	}
	return types.AssignableFrom(t, StarlarkType(x), TypeContext())
}

// Kinds of types whose instances isInstance checks specially.
const (
	wantStruct = 1 << iota
	wantShape
	wantLiteral
	// wantDeep means that the type arguments of a collection type
	// (an element of t, if t is a union) contain a type of one of
	// the kinds above, at any depth.
	wantDeep
)

// wantedKindsCache memoizes wantedKinds. Types are interned (or, for
// records and dict shapes, compared by identity), so the cache is
// keyed by type.
var wantedKindsCache sync.Map // map[types.Type]int

// wantedKinds reports which kinds of types needing special checks are
// t, or elements of the union t, and whether the type arguments of a
// collection type among them contain such types (wantDeep).
func wantedKinds(t types.Type) int {
	switch t.(type) {
	case *types.StructType:
		return wantStruct
	case *types.DictShape:
		return wantShape
	case *types.LiteralType:
		return wantLiteral
	case *types.UnionType, *types.ListType, *types.DictType, *types.SetType,
		*types.FixedTupleType, *types.HomogeneousTupleType,
		*types.CollectionType, *types.SequenceType, *types.MappingType:
		// (computed below)
	default:
		return 0
	}
	if k, ok := wantedKindsCache.Load(t); ok {
		return k.(int)
	}
	k := 0
	for _, u := range types.Unfold(t) {
		switch u := u.(type) {
		case *types.StructType:
			k |= wantStruct
		case *types.DictShape:
			k |= wantShape
		case *types.LiteralType:
			k |= wantLiteral
		default:
			for _, arg := range elemTypeArgs(u) {
				if wantedKinds(arg) != 0 {
					k |= wantDeep
				}
			}
		}
	}
	wantedKindsCache.Store(t, k)
	return k
}

// elemTypeArgs returns the type arguments of a built-in collection
// type, or nil.
func elemTypeArgs(t types.Type) []types.Type {
	switch t := t.(type) {
	case *types.ListType:
		return []types.Type{t.ElemType()}
	case *types.SetType:
		return []types.Type{t.ElemType()}
	case *types.CollectionType:
		return []types.Type{t.ElemType()}
	case *types.SequenceType:
		return []types.Type{t.ElemType()}
	case *types.HomogeneousTupleType:
		return []types.Type{t.ElemType()}
	case *types.FixedTupleType:
		return t.ElemTypes()
	case *types.DictType:
		return []types.Type{t.KeyType(), t.ValueType()}
	case *types.MappingType:
		return []types.Type{t.KeyType(), t.ValueType()}
	}
	return nil
}

// elemsAreInstances reports whether the collection x is an instance
// of the collection type t, deciding element by element: whether x
// is of a kind that t accepts, and each of its elements (or keys and
// values) is an instance of the corresponding type argument of t. It
// returns false if t is not a built-in collection type.
//
// This is how a list of dicts is checked against list[BedDict]: the
// type of such a list, list[dict[str, str]], is not assignable to it,
// but its elements may each have the dict shape. As the static
// checker accepts a list literal there (its type is an rvalue type),
// the dynamic check accepts a fresh list whose elements are
// instances, although list[T] is invariant: checking the elements is
// the sound approximation at run time.
func elemsAreInstances(x Value, t types.Type) bool {
	all := func(seq iter.Seq[Value], elem types.Type) bool {
		for v := range seq {
			if !isInstance(v, elem) {
				return false
			}
		}
		return true
	}
	switch x := x.(type) {
	case *List:
		switch t := t.(type) {
		case *types.ListType:
			return all(x.Elements(), t.ElemType())
		case *types.SequenceType:
			return all(x.Elements(), t.ElemType())
		case *types.CollectionType:
			return all(x.Elements(), t.ElemType())
		}
	case Tuple:
		switch t := t.(type) {
		case *types.FixedTupleType:
			elems := t.ElemTypes()
			if len(elems) != len(x) {
				return false
			}
			for i, v := range x {
				if !isInstance(v, elems[i]) {
					return false
				}
			}
			return true
		case *types.HomogeneousTupleType:
			return all(x.Elements(), t.ElemType())
		case *types.SequenceType:
			return all(x.Elements(), t.ElemType())
		case *types.CollectionType:
			return all(x.Elements(), t.ElemType())
		}
	case *Set:
		switch t := t.(type) {
		case *types.SetType:
			return all(x.Elements(), t.ElemType())
		case *types.CollectionType:
			return all(x.Elements(), t.ElemType())
		}
	case *Dict:
		var k, v types.Type
		switch t := t.(type) {
		case *types.DictType:
			k, v = t.KeyType(), t.ValueType()
		case *types.MappingType:
			k, v = t.KeyType(), t.ValueType()
		case *types.CollectionType:
			return all(slices.Values(x.Keys()), t.ElemType())
		default:
			return false
		}
		for e := x.ht.head; e != nil; e = e.next {
			if !isInstance(e.key, k) || !isInstance(e.value, v) {
				return false
			}
		}
		return true
	}
	return false
}

// shapeIsInstance reports whether the dict d has the dict shape t:
// its keys are strings that are keys of t (or, if t has extra items,
// any strings), its values are instances of their types (or of the
// type of the extra items), and it has t's required keys.
func shapeIsInstance(d *Dict, t *types.DictShape) bool {
	extra := t.ExtraItems()
	for e := d.ht.head; e != nil; e = e.next {
		k, ok := e.key.(String)
		if !ok {
			return false
		}
		want := extra
		if key := t.Key(string(k)); key != nil {
			want = key.Type
		}
		if want == nil || !isInstance(e.value, want) {
			return false
		}
	}
	for _, name := range t.RequiredKeys() {
		if _, found, _ := d.Get(String(name)); !found {
			return false
		}
	}
	return true
}

// structIsInstance reports whether the struct type t is assignable
// from the type of the struct value s (see [types.StructType]).
func structIsInstance(s TypedStruct, t *types.StructType) bool {
	for _, name := range t.FieldNames() {
		v, ok := s.StructField(name)
		if !ok || !isInstance(v, t.Field(name, nil)) {
			return false
		}
	}
	return true
}

// shallowType returns the type of collection x with its element
// types replaced by Any, or nil if x is not a list, dict, or set.
// The shallow type is a gradual approximation of the type of x: if a
// type is not assignable from it, neither is it assignable from the
// type of x. Like the type of x, it is an rvalue type if x is frozen.
func shallowType(x Value) types.Type {
	switch x := x.(type) {
	case *List:
		if x.frozen {
			return frozenListOfAny
		}
		return listOfAny
	case *Dict:
		if x.ht.frozen {
			return frozenDictOfAny
		}
		return dictOfAny
	case *Set:
		if x.ht.frozen {
			return frozenSetOfAny
		}
		return setOfAny
	}
	return nil
}

var (
	listOfAny = types.List(types.Any)
	dictOfAny = types.Dict(types.Any, types.Any)
	setOfAny  = types.Set(types.Any)

	frozenListOfAny = types.ListRvalue(types.Any)
	frozenDictOfAny = types.DictRvalue(types.Any, types.Any)
	frozenSetOfAny  = types.SetRvalue(types.Any)

	emptyFrozenList = types.ListRvalue(types.Never)
	emptyFrozenDict = types.DictRvalue(types.Never, types.Never)
	emptyFrozenSet  = types.SetRvalue(types.Never)

	// unconstrained holds the collection types whose type arguments
	// are all Any. Such a type accepts a collection of a suitable kind
	// whatever the types of its elements.
	unconstrained = map[types.Type]bool{
		listOfAny:                           true,
		dictOfAny:                           true,
		setOfAny:                            true,
		types.Collection(types.Any):         true,
		types.Sequence(types.Any):           true,
		types.Mapping(types.Any, types.Any): true,
		types.HomogeneousTuple(types.Any):   true,
	}
)

// checkDefaults checks the default parameter values of a function
// whose signature has type annotations.
func checkDefaults(fn *Function) error {
	t := fn.funcode.Type
	for i := 0; i < fn.numNonResidualParams(); i++ {
		if d := fn.ParamDefault(i); d != nil {
			if want := t.ParamType(i); !isInstance(d, want) {
				return fmt.Errorf("%s(): parameter '%s' has default value of type '%s', declares '%s'",
					fn.Name(), fn.funcode.Locals[i].Name, StarlarkType(d), want)
			}
		}
	}
	return nil
}

// checkArgs checks the arguments of a call to a function whose
// signature has type annotations.
// TODO(bazel#27370): check *args and **kwargs too.
func checkArgs(fn *Function, locals []Value) error {
	t := fn.funcode.Type
	for i := 0; i < fn.numNonResidualParams(); i++ {
		if want := t.ParamType(i); !isInstance(locals[i], want) {
			return fmt.Errorf("in call to %s(), parameter '%s' got value of type '%s', want '%s'",
				fn.Name(), fn.funcode.Locals[i].Name, StarlarkType(locals[i]), want)
		}
	}
	return nil
}

// checkResult checks the result of a call to a function whose
// signature has type annotations.
func checkResult(fn *Function, result Value) error {
	if want := fn.funcode.Type.ResultType(); !isInstance(result, want) {
		return fmt.Errorf("%s(): returns value of type '%s', declares '%s'",
			fn.Name(), StarlarkType(result), want)
	}
	return nil
}
