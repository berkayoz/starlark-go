// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"strings"

	"go.starlark.net/syntax"
)

// A Constructor produces types from zero or more type arguments (terms).
//
// Conceptually, a type constructor is what the user thinks of as "a
// type": a symbol such as list that may appear within a type
// expression. Its use in a type expression, as in list[int], yields an
// actual type. Basic types such as None that are not parameterized
// have a trivial nullary constructor that wraps the type.
type Constructor interface {
	// Apply returns the result of applying this constructor to the
	// given type arguments, none of which may be open terms.
	//
	// If args is empty, Apply returns the most permissive type
	// compatible with this constructor (for example, list[Any] for
	// list), and must not fail.
	Apply(args []Term) (Type, error)

	// String returns the name of the constructor.
	String() string
}

// Nullary returns the result of applying c to no arguments.
func Nullary(c Constructor) Type {
	t, err := c.Apply(nil)
	if err != nil {
		panic(fmt.Sprintf("constructor %s is not nullary: %v", c, err))
	}
	return t
}

// -- non-type terms --

// openTerm is implemented by terms that may contain type variables.
type openTerm interface {
	Term
	isOpen() bool
	evaluatesToType() bool
	evaluate(values []Type) (Term, error)
}

func isOpen(t Term) bool {
	o, ok := t.(openTerm)
	return ok && o.isOpen()
}

func evaluatesToType(t Term) bool {
	if _, ok := t.(Type); ok {
		return true
	}
	o, ok := t.(openTerm)
	return ok && o.evaluatesToType()
}

// evaluate returns the term obtained by substituting values for the
// free type variables of t.
func evaluate(t Term, values []Type) (Term, error) {
	if o, ok := t.(openTerm); ok && o.isOpen() {
		return o.evaluate(values)
	}
	return t, nil
}

type ellipsisTerm struct{}

func (ellipsisTerm) term()          {}
func (ellipsisTerm) String() string { return "..." }

// Ellipsis is the type argument '...', as in tuple[int, ...].
var Ellipsis Term = ellipsisTerm{}

type emptyTupleTerm struct{}

func (emptyTupleTerm) term()          {}
func (emptyTupleTerm) String() string { return "()" }

// EmptyTupleTerm is the type argument '()', as in tuple[()].
var EmptyTupleTerm Term = emptyTupleTerm{}

// A StringTerm is a string literal used as a type argument. The
// built-in constructors reject it, but application-defined
// constructors may accept it, for example to denote a path within a
// value, as in Values["image.tag"] or ServiceMonitor["spec.endpoints[]"].
type StringTerm struct {
	Value string
}

func (StringTerm) term()            {}
func (t StringTerm) String() string { return syntax.Quote(t.Value, false) }

// describeTerm describes a term in an error message about an
// unexpected type argument.
func describeTerm(t Term) string {
	if t, ok := t.(StringTerm); ok {
		return "string literal " + t.String()
	}
	return "'" + t.String() + "'"
}

// A TypeList is a list of type terms, as in Callable[[int, str], bool].
type TypeList struct {
	Terms []Term
}

func (*TypeList) term() {}
func (l *TypeList) String() string {
	var buf strings.Builder
	buf.WriteByte('[')
	for i, t := range l.Terms {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(t.String())
	}
	buf.WriteByte(']')
	return buf.String()
}
func (l *TypeList) isOpen() bool {
	for _, t := range l.Terms {
		if isOpen(t) {
			return true
		}
	}
	return false
}
func (l *TypeList) evaluatesToType() bool { return false }
func (l *TypeList) evaluate(values []Type) (Term, error) {
	terms := make([]Term, len(l.Terms))
	for i, t := range l.Terms {
		var err error
		if terms[i], err = evaluate(t, values); err != nil {
			return nil, err
		}
	}
	return &TypeList{terms}, nil
}

// A TypeDict is a dict whose keys are strings and whose values are
// type terms, as in struct[{"x": int}]. Keys are in insertion order.
type TypeDict struct {
	Keys   []string
	Values []Term
}

func (*TypeDict) term() {}
func (d *TypeDict) String() string {
	var buf strings.Builder
	writeTypeDict(&buf, d.Keys, func(k string) Term { return d.get(k) })
	return buf.String()
}
func (d *TypeDict) get(k string) Term {
	for i, k2 := range d.Keys {
		if k == k2 {
			return d.Values[i]
		}
	}
	return nil
}
func (d *TypeDict) isOpen() bool {
	for _, t := range d.Values {
		if isOpen(t) {
			return true
		}
	}
	return false
}
func (d *TypeDict) evaluatesToType() bool { return false }
func (d *TypeDict) evaluate(values []Type) (Term, error) {
	vals := make([]Term, len(d.Values))
	for i, t := range d.Values {
		var err error
		if vals[i], err = evaluate(t, values); err != nil {
			return nil, err
		}
	}
	return &TypeDict{d.Keys, vals}, nil
}

// Types returns the dict's values as a map of types,
// or an error if any value is not a type.
func (d *TypeDict) Types() (map[string]Type, error) {
	m := make(map[string]Type, len(d.Keys))
	for i, k := range d.Keys {
		t, ok := d.Values[i].(Type)
		if !ok {
			return nil, fmt.Errorf("expected a dict with type values, got '%s'", d)
		}
		m[k] = t
	}
	return m, nil
}

// A typeVar is a type variable (the parameter of a generic type
// alias) used within a type expression, as T in list[T].
type typeVar struct {
	name  string
	index int // index of the type parameter
}

func (*typeVar) term()                   {}
func (v *typeVar) String() string        { return v.name }
func (v *typeVar) isOpen() bool          { return true }
func (v *typeVar) evaluatesToType() bool { return true }
func (v *typeVar) evaluate(values []Type) (Term, error) {
	return values[v.index], nil
}

// A decomposedApply is a resolved but unevaluated (open) type
// application, such as dict[str, T].
type decomposedApply struct {
	ctor Constructor
	args []Term
}

func (*decomposedApply) term() {}
func (a *decomposedApply) String() string {
	if len(a.args) == 0 {
		return a.ctor.String()
	}
	var buf strings.Builder
	buf.WriteString(a.ctor.String())
	buf.WriteByte('[')
	for i, t := range a.args {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(t.String())
	}
	buf.WriteByte(']')
	return buf.String()
}
func (a *decomposedApply) isOpen() bool {
	for _, t := range a.args {
		if isOpen(t) {
			return true
		}
	}
	return false
}
func (a *decomposedApply) evaluatesToType() bool { return true }
func (a *decomposedApply) evaluate(values []Type) (Term, error) {
	args := make([]Term, len(a.args))
	for i, t := range a.args {
		var err error
		if args[i], err = evaluate(t, values); err != nil {
			return nil, err
		}
	}
	return a.ctor.Apply(args)
}

// A decomposedUnion is a resolved but unevaluated (open) union, such
// as T | None.
type decomposedUnion struct {
	x, y Term
}

func (*decomposedUnion) term()                   {}
func (u *decomposedUnion) String() string        { return u.x.String() + " | " + u.y.String() }
func (u *decomposedUnion) isOpen() bool          { return isOpen(u.x) || isOpen(u.y) }
func (u *decomposedUnion) evaluatesToType() bool { return true }
func (u *decomposedUnion) evaluate(values []Type) (Term, error) {
	x, err := evaluate(u.x, values)
	if err != nil {
		return nil, err
	}
	y, err := evaluate(u.y, values)
	if err != nil {
		return nil, err
	}
	return Union(x.(Type), y.(Type)), nil
}

// -- constructors --

// A compositeConstructor is the constructor defined by a generic type
// alias, such as "type Pair[K, V] = tuple[K, V]". It evaluates a type
// expression with free type variables.
type compositeConstructor struct {
	name  string
	arity int
	root  Term
	doc   string
	pos   syntax.Position
}

func (c *compositeConstructor) String() string            { return c.name }
func (c *compositeConstructor) Doc() string               { return c.doc }
func (c *compositeConstructor) Position() syntax.Position { return c.pos }
func (c *compositeConstructor) Apply(args []Term) (Type, error) {
	if len(args) == 0 && c.arity != 0 {
		args = make([]Term, c.arity)
		for i := range args {
			args[i] = Any
		}
	}
	if len(args) != c.arity {
		return nil, fmt.Errorf("%s[] accepts exactly %d argument%s but got %d",
			c.name, c.arity, plural(c.arity), len(args))
	}
	values, err := toTypes(c.name, args)
	if err != nil {
		return nil, err
	}
	t, err := evaluate(c.root, values)
	if err != nil {
		return nil, err
	}
	return t.(Type), nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// WrapType returns a nullary constructor for the specified type.
func WrapType(name string, t Type) Constructor {
	return &wrappedType{name: name, t: t}
}

// A wrappedType is the constructor of a non-generic type alias, or
// one created by [WrapType].
type wrappedType struct {
	name string
	t    Type
	doc  string
	pos  syntax.Position
}

func (w *wrappedType) String() string            { return w.name }
func (w *wrappedType) Doc() string               { return w.doc }
func (w *wrappedType) Position() syntax.Position { return w.pos }
func (w *wrappedType) Apply(args []Term) (Type, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("'%s' does not accept arguments", w.name)
	}
	return w.t, nil
}

// toTypes checks that each term is a type.
func toTypes(name string, args []Term) ([]Type, error) {
	types := make([]Type, len(args))
	for i, arg := range args {
		t, ok := arg.(Type)
		if !ok {
			return nil, fmt.Errorf("in application to %s, got %s, expected a type", name, describeTerm(arg))
		}
		types[i] = t
	}
	return types, nil
}

// funcConstructor wraps a one- or two-argument type factory.
// When applied to no arguments, the factory is called with Any
// for each argument: list is shorthand for list[Any].
type funcConstructor struct {
	name  string
	arity int
	f     func(args []Type) Type
}

// WrapFunc1 returns a constructor for a one-argument type factory.
func WrapFunc1(name string, f func(Type) Type) Constructor {
	return &funcConstructor{name, 1, func(args []Type) Type { return f(args[0]) }}
}

// WrapFunc2 returns a constructor for a two-argument type factory.
func WrapFunc2(name string, f func(Type, Type) Type) Constructor {
	return &funcConstructor{name, 2, func(args []Type) Type { return f(args[0], args[1]) }}
}

func (c *funcConstructor) String() string { return c.name }
func (c *funcConstructor) Apply(args []Term) (Type, error) {
	types, err := toTypes(c.name, args)
	if err != nil {
		return nil, err
	}
	switch len(types) {
	case 0:
		types = make([]Type, c.arity)
		for i := range types {
			types[i] = Any
		}
	case c.arity:
		// ok
	default:
		return nil, fmt.Errorf("%s[] accepts exactly %d argument%s but got %d",
			c.name, c.arity, plural(c.arity), len(types))
	}
	return c.f(types), nil
}

type tupleConstructor struct{}

func (tupleConstructor) String() string { return "tuple" }
func (tupleConstructor) Apply(args []Term) (Type, error) {
	if len(args) == 0 {
		return HomogeneousTuple(Any), nil // tuple = tuple[Any, ...]
	}
	types := make([]Type, len(args))
	for i, arg := range args {
		switch arg {
		case Ellipsis:
			if i == 1 && len(args) == 2 {
				if t, ok := args[0].(Type); ok {
					return HomogeneousTuple(t), nil
				}
			}
			return nil, fmt.Errorf("in application to tuple, '...' can only appear as the second of exactly 2 arguments, where the first argument is a type")
		case EmptyTupleTerm:
			if len(args) == 1 {
				return EmptyTuple, nil
			}
			return nil, fmt.Errorf("in application to tuple, '()' can only appear if it is the only argument")
		}
		t, ok := arg.(Type)
		if !ok {
			return nil, fmt.Errorf("in application to tuple, got %s, expected a type", describeTerm(arg))
		}
		types[i] = t
	}
	return Tuple(types...), nil
}

type structConstructor struct{}

func (structConstructor) String() string { return "struct" }
func (structConstructor) Apply(args []Term) (Type, error) {
	switch len(args) {
	case 0:
		return AnyStruct, nil // struct = struct[{}, ...]
	case 1, 2:
		dict, ok := args[0].(*TypeDict)
		if !ok {
			return nil, fmt.Errorf("in application to struct, got %s, expected a dict", describeTerm(args[0]))
		}
		fields, err := dict.Types()
		if err != nil {
			return nil, fmt.Errorf("in application to struct, %v", err)
		}
		if len(args) == 1 {
			return Struct(fields), nil
		}
		if args[1] != Ellipsis {
			return nil, fmt.Errorf("in application to struct, got %s for optional argument #2, expected '...'", describeTerm(args[1]))
		}
		return PartialStruct(fields), nil
	}
	return nil, fmt.Errorf("struct[] accepts at most 2 arguments but got %d", len(args))
}

type callableConstructor struct{}

func (callableConstructor) String() string { return "Callable" }
func (callableConstructor) Apply(args []Term) (Type, error) {
	if len(args) == 0 {
		return AnyCallable, nil
	} else if len(args) != 2 {
		return nil, fmt.Errorf("Callable[] accepts exactly 2 arguments but got %d", len(args))
	}
	result, ok := args[1].(Type)
	if !ok {
		return nil, fmt.Errorf("in application to Callable, got %s for argument #2, expected a type", describeTerm(args[1]))
	}
	switch arg := args[0].(type) {
	case ellipsisTerm:
		return SimpleCallable(nil, true, result), nil
	case *TypeList:
		params, err := toTypes("Callable", arg.Terms)
		if err != nil {
			return nil, err
		}
		return SimpleCallable(params, false, result), nil
	}
	return nil, fmt.Errorf("in application to Callable, got %s for argument #1, expected a list or '...'", describeTerm(args[0]))
}

// The built-in type constructors.
var (
	AnyConstructor        = WrapType("Any", Any)
	ObjectConstructor     = WrapType("object", Object)
	NeverConstructor      = WrapType("Never", Never)
	NoneConstructor       = WrapType("None", None)
	BoolConstructor       = WrapType("bool", Bool)
	IntConstructor        = WrapType("int", Int)
	FloatConstructor      = WrapType("float", Float)
	StrConstructor        = WrapType("str", Str)
	BytesConstructor      = WrapType("bytes", Bytes)
	ListConstructor       = WrapFunc1("list", func(t Type) Type { return List(t) })
	DictConstructor       = WrapFunc2("dict", func(k, v Type) Type { return Dict(k, v) })
	SetConstructor        = WrapFunc1("set", func(t Type) Type { return Set(t) })
	TupleConstructor      = Constructor(tupleConstructor{})
	CollectionConstructor = WrapFunc1("Collection", func(t Type) Type { return Collection(t) })
	SequenceConstructor   = WrapFunc1("Sequence", func(t Type) Type { return Sequence(t) })
	MappingConstructor    = WrapFunc2("Mapping", func(k, v Type) Type { return Mapping(k, v) })
	CallableConstructor   = Constructor(callableConstructor{})
	TypeConstructor       = WrapType("Type", TypeT)

	// StructConstructor is the constructor for struct types. It is
	// not in the Universe; applications that provide struct values
	// (such as package starlarkstruct) should predeclare it.
	StructConstructor = Constructor(structConstructor{})

	// StructFunction is the type of the struct built-in function,
	// such as starlarkstruct.Make, which takes only keyword arguments
	// and returns a struct with those fields:
	//
	//	def struct(**kwargs: Any) -> struct
	//
	// A call of a value of this type has the total struct type of
	// its keyword arguments: struct(name = "x", port = 80) has type
	// struct[{"name": str, "port": int}]. (With **kwargs, the result
	// is the partial struct type of the other arguments.)
	//
	// An application that predeclares the struct function, and makes
	// it the type constructor struct too, declares it by
	// starlark.NewTypedBuiltin("struct", starlarkstruct.Make,
	// types.StructFunction), with a TypeConstructor method that returns
	// [StructConstructor]. An interface file declares the same value
	// by the alias struct = struct (see [InterfaceUniverse]).
	StructFunction CallableType = Document(
		NewCallable(nil, nil, 0, 0, nil, nil, Any, AnyStruct),
		CallableDoc{Name: "struct", Doc: "struct returns a new struct whose fields are the keyword arguments."})
)

// Universe maps the name of each universal type constructor to its value.
// Clients must not modify it.
var Universe = map[string]Constructor{
	"Any":        AnyConstructor,
	"object":     ObjectConstructor,
	"Never":      NeverConstructor,
	"None":       NoneConstructor,
	"bool":       BoolConstructor,
	"int":        IntConstructor,
	"float":      FloatConstructor,
	"str":        StrConstructor,
	"bytes":      BytesConstructor,
	"list":       ListConstructor,
	"dict":       DictConstructor,
	"set":        SetConstructor,
	"tuple":      TupleConstructor,
	"Collection": CollectionConstructor,
	"Sequence":   SequenceConstructor,
	"Mapping":    MappingConstructor,
	"Callable":   CallableConstructor,
	"Type":       TypeConstructor,
	"Literal":    LiteralConstructor,
}
