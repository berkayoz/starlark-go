// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"strings"
)

// A CallableType is the type of a callable value, such as a function.
//
// There are three flavors of non-residual parameters: positional-only
// (which cannot be passed by keyword), ordinary (which may be passed
// either by position or by keyword), and keyword-only. They appear
// in that order, so parameter indices are in "run-time order".
// NumPositionalOnlyParams counts the positional-only parameters,
// NumPositionalParams counts both positional-only and ordinary
// parameters, and NumNonResidualParams counts all three.
// Even positional-only parameters have names.
//
// The residual parameters *args and **kwargs are represented
// separately; their types (as seen by the caller: the type of each
// residual argument, not of the tuple or dict) are nil if absent.
type CallableType interface {
	Type
	ParamNames() []string
	NumNonResidualParams() int
	NumPositionalOnlyParams() int
	NumPositionalParams() int
	NumMandatoryParams() int
	ParamType(i int) Type
	IsMandatory(i int) bool
	VarargsType() Type // nil => no *args
	KwargsType() Type  // nil => no **kwargs
	ResultType() Type
	// WithResultType returns a copy of this type with a different result type.
	WithResultType(result Type) CallableType
}

// AsCallable returns the first callable type in the type hierarchy of
// t (in depth-first order), or nil if there is none. It returns
// [AnyCallable] if t is Any.
func AsCallable(t Type, ctx Context) CallableType {
	if t == Any {
		return AnyCallable
	}
	if c, ok := t.(CallableType); ok {
		return c
	}
	for _, super := range Supertypes(t, ctx) {
		if c := AsCallable(super, ctx); c != nil {
			return c
		}
	}
	return nil
}

// callableAssignable implements the assignability relation for callables.
func callableAssignable(this CallableType, t Type, ctx Context) bool {
	that, ok := t.(CallableType)
	if !ok {
		return false
	}
	if this == AnyCallable || that == AnyCallable || this == that {
		return true
	}

	// Covariant in the result type.
	if !AssignableFrom(this.ResultType(), that.ResultType(), ctx) {
		return false
	}

	// Contravariant in the positional parameter types.
	for i := 0; i < this.NumPositionalParams(); i++ {
		var thatType Type
		if i < that.NumPositionalParams() {
			thatType = that.ParamType(i)
		} else {
			thatType = that.VarargsType()
		}
		if thatType == nil || !AssignableFrom(thatType, this.ParamType(i), ctx) {
			return false
		}
	}

	// Contravariant in the keyword parameter types.
	for i := this.NumPositionalOnlyParams(); i < this.NumNonResidualParams(); i++ {
		name := this.ParamNames()[i]
		var thatType Type
		if j := keywordParamIndex(that, name); j >= 0 {
			thatType = that.ParamType(j)
		} else {
			thatType = that.KwargsType()
		}
		if thatType == nil || !AssignableFrom(thatType, this.ParamType(i), ctx) {
			return false
		}
	}

	// Contravariant in varargs and kwargs.
	if this.VarargsType() != nil &&
		(that.VarargsType() == nil || !AssignableFrom(that.VarargsType(), this.VarargsType(), ctx)) {
		return false
	}
	if this.KwargsType() != nil &&
		(that.KwargsType() == nil || !AssignableFrom(that.KwargsType(), this.KwargsType(), ctx)) {
		return false
	}

	// that may not have mandatory parameters that this is not guaranteed to supply.
	for i := 0; i < that.NumNonResidualParams(); i++ {
		if !that.IsMandatory(i) {
			continue
		}
		if i < that.NumPositionalParams() {
			// The mandatory parameter can be satisfied positionally...
			if i < this.NumPositionalOnlyParams() && this.IsMandatory(i) {
				continue // ...and this is guaranteed to supply a positional.
			}
		}
		if i >= that.NumPositionalOnlyParams() {
			// The mandatory parameter can be satisfied by keyword...
			if j := keywordParamIndex(this, that.ParamNames()[i]); j >= 0 && this.IsMandatory(j) {
				continue // ...and this is guaranteed to supply a keyword.
			}
		}
		return false // cannot be satisfied
	}
	return true
}

// keywordParamIndex returns the index of the non-positional-only
// parameter of the specified name, or -1.
func keywordParamIndex(c CallableType, name string) int {
	names := c.ParamNames()
	for i := c.NumPositionalOnlyParams(); i < c.NumNonResidualParams(); i++ {
		if names[i] == name {
			return i
		}
	}
	return -1
}

// Signature returns a complete string representation of a callable
// type, such as "(x: int, *, y: [str]) -> bool". (The types of
// optional parameters appear in square brackets.)
func Signature(c CallableType) string {
	var params []string
	names := c.ParamNames()
	opt := func(i int, s string) string {
		if c.IsMandatory(i) {
			return s
		}
		return "[" + s + "]"
	}

	// positional-only parameters
	i := 0
	for ; i < c.NumPositionalOnlyParams(); i++ {
		params = append(params, opt(i, c.ParamType(i).String()))
	}
	if i > 0 {
		params = append(params, "/")
	}

	// ordinary parameters
	for ; i < c.NumPositionalParams(); i++ {
		params = append(params, names[i]+": "+opt(i, c.ParamType(i).String()))
	}

	if c.VarargsType() != nil {
		params = append(params, "*args: "+c.VarargsType().String())
	} else if i < c.NumNonResidualParams() {
		params = append(params, "*") // keyword-only parameters follow
	}

	// keyword-only parameters
	for ; i < c.NumNonResidualParams(); i++ {
		params = append(params, names[i]+": "+opt(i, c.ParamType(i).String()))
	}

	if c.KwargsType() != nil {
		params = append(params, "**kwargs: "+c.KwargsType().String())
	}

	return "(" + strings.Join(params, ", ") + ") -> " + c.ResultType().String()
}

// -- GeneralCallable --

// A GeneralCallable is the type of a function with an arbitrary
// signature, such as a Starlark function defined by a def statement.
// It cannot be expressed in type syntax, and is printed as
// "<def (signature)>".
type GeneralCallable struct {
	Base
	internedType
	names         []string
	paramTypes    []Type // nil => all Any
	numPosOnly    int
	numPositional int
	mandatory     []bool // parallel to names
	numMandatory  int
	varargs       Type // may be nil
	kwargs        Type // may be nil
	result        Type
}

// NewCallable returns a callable type with the specified signature.
//
// The parameter names, types, and mandatory flags are parallel slices
// describing the non-residual parameters. paramTypes may be nil,
// meaning all Any. The varargs and kwargs types are nil if the
// function does not accept *args or **kwargs.
func NewCallable(names []string, paramTypes []Type, numPositionalOnly, numPositional int, mandatory []bool, varargs, kwargs, result Type) *GeneralCallable {
	if paramTypes != nil {
		if len(paramTypes) != len(names) {
			panic(fmt.Sprintf("NewCallable: %d names, %d types", len(names), len(paramTypes)))
		}
		allAny := true
		for _, t := range paramTypes {
			if t != Any {
				allAny = false
				break
			}
		}
		if allAny {
			paramTypes = nil
		}
	}
	if len(mandatory) != len(names) {
		panic(fmt.Sprintf("NewCallable: %d names, %d mandatory flags", len(names), len(mandatory)))
	}
	if !(0 <= numPositionalOnly && numPositionalOnly <= numPositional && numPositional <= len(names)) {
		panic(fmt.Sprintf("NewCallable: invalid numPositionalOnly=%d, numPositional=%d, len(names)=%d",
			numPositionalOnly, numPositional, len(names)))
	}
	names = append([]string(nil), names...)
	paramTypes = append([]Type(nil), paramTypes...)
	if len(paramTypes) == 0 {
		paramTypes = nil
	}
	mandatory = append([]bool(nil), mandatory...)
	return intern(
		func() internKey {
			var buf strings.Builder
			fmt.Fprintf(&buf, "%q;%s;%d;%d;%v;", names, keyOf(paramTypes), numPositionalOnly, numPositional, mandatory)
			for _, t := range []Type{varargs, kwargs, result} {
				if t == nil {
					buf.WriteString("nil;")
				} else {
					fmt.Fprintf(&buf, "%d;", idOf(t))
				}
			}
			return internKey{kind: "def", n: -1, rest: buf.String()}
		},
		func() *GeneralCallable {
			n := 0
			for _, m := range mandatory {
				if m {
					n++
				}
			}
			return &GeneralCallable{
				names:         names,
				paramTypes:    paramTypes,
				numPosOnly:    numPositionalOnly,
				numPositional: numPositional,
				mandatory:     mandatory,
				numMandatory:  n,
				varargs:       varargs,
				kwargs:        kwargs,
				result:        result,
			}
		})
}

func (c *GeneralCallable) ParamNames() []string         { return c.names }
func (c *GeneralCallable) NumNonResidualParams() int    { return len(c.names) }
func (c *GeneralCallable) NumPositionalOnlyParams() int { return c.numPosOnly }
func (c *GeneralCallable) NumPositionalParams() int     { return c.numPositional }
func (c *GeneralCallable) NumMandatoryParams() int      { return c.numMandatory }
func (c *GeneralCallable) IsMandatory(i int) bool       { return c.mandatory[i] }
func (c *GeneralCallable) VarargsType() Type            { return c.varargs }
func (c *GeneralCallable) KwargsType() Type             { return c.kwargs }
func (c *GeneralCallable) ResultType() Type             { return c.result }
func (c *GeneralCallable) ParamType(i int) Type {
	_ = c.names[i] // bounds check
	if c.paramTypes == nil {
		return Any
	}
	return c.paramTypes[i]
}

// HasParamTypes reports whether any non-residual parameter has a type other than Any.
func (c *GeneralCallable) HasParamTypes() bool { return c.paramTypes != nil }

// String follows mypy's example of formatting the signature in
// angle brackets, since it cannot be expressed in type syntax.
func (c *GeneralCallable) String() string { return "<def " + Signature(c) + ">" }

func (c *GeneralCallable) AssignableFrom(t Type, ctx Context) bool {
	return callableAssignable(c, t, ctx)
}

func (c *GeneralCallable) WithResultType(result Type) CallableType {
	return c.withResult(result)
}

func (c *GeneralCallable) withResult(result Type) *GeneralCallable {
	if result == c.result {
		return c
	}
	return NewCallable(c.names, c.paramTypes, c.numPosOnly, c.numPositional, c.mandatory, c.varargs, c.kwargs, result)
}

// -- AnyCallable --

// AnyCallable is the type Callable, which is assignable to and from
// any other callable type. It represents a function with an
// unspecified signature.
var AnyCallable CallableType = new(anyCallable)

type anyCallable struct{ Base }

func (*anyCallable) String() string               { return "Callable" }
func (*anyCallable) ParamNames() []string         { return nil }
func (*anyCallable) NumNonResidualParams() int    { return 0 }
func (*anyCallable) NumPositionalOnlyParams() int { return 0 }
func (*anyCallable) NumPositionalParams() int     { return 0 }
func (*anyCallable) NumMandatoryParams() int      { return 0 }
func (*anyCallable) IsMandatory(i int) bool       { return false }
func (*anyCallable) VarargsType() Type            { return Any }
func (*anyCallable) KwargsType() Type             { return Any }
func (*anyCallable) ResultType() Type             { return Any }
func (*anyCallable) ParamType(i int) Type {
	panic(fmt.Sprintf("index %d out of range", i))
}
func (c *anyCallable) AssignableFrom(t Type, ctx Context) bool {
	return callableAssignable(c, t, ctx)
}
func (*anyCallable) WithResultType(result Type) CallableType {
	return SimpleCallable(nil, true, result)
}

// -- SimpleCallable --

// A SimpleCallableType is the type produced by a non-nullary
// application of the Callable type constructor: either
// Callable[[T1, ..., Tn], R], all of whose parameters are mandatory
// and positional-only, or Callable[..., R], which has no ordinary
// parameters but accepts arbitrary arguments via *args and **kwargs.
type SimpleCallableType struct {
	Base
	internedType
	params           []Type
	varargsAndKwargs bool
	result           Type
}

// SimpleCallable returns the type Callable[[params...], result], or,
// if varargsAndKwargs (in which case params must be empty),
// Callable[..., result].
func SimpleCallable(params []Type, varargsAndKwargs bool, result Type) *SimpleCallableType {
	if varargsAndKwargs && len(params) > 0 {
		// Until we support forms like Callable[Concatenate[int, ...], int].
		panic("SimpleCallable: varargsAndKwargs requires no params")
	}
	params = append([]Type(nil), params...)
	return intern(
		func() internKey {
			return internKey{kind: "Callable", n: -1, rest: fmt.Sprint(keyOf(params), ";", varargsAndKwargs, ";", idOf(result))}
		},
		func() *SimpleCallableType {
			return &SimpleCallableType{params: params, varargsAndKwargs: varargsAndKwargs, result: result}
		})
}

func (c *SimpleCallableType) NumNonResidualParams() int    { return len(c.params) }
func (c *SimpleCallableType) NumPositionalOnlyParams() int { return len(c.params) }
func (c *SimpleCallableType) NumPositionalParams() int     { return len(c.params) }
func (c *SimpleCallableType) NumMandatoryParams() int      { return len(c.params) }
func (c *SimpleCallableType) ParamType(i int) Type         { return c.params[i] }
func (c *SimpleCallableType) IsMandatory(i int) bool       { return true }
func (c *SimpleCallableType) ResultType() Type             { return c.result }
func (c *SimpleCallableType) ParamNames() []string {
	names := make([]string, len(c.params))
	for i := range names {
		names[i] = fmt.Sprintf("_%d", i+1)
	}
	return names
}
func (c *SimpleCallableType) VarargsType() Type {
	if c.varargsAndKwargs {
		return Any
	}
	return nil
}
func (c *SimpleCallableType) KwargsType() Type { return c.VarargsType() }
func (c *SimpleCallableType) String() string {
	var buf strings.Builder
	buf.WriteString("Callable[")
	if len(c.params) == 0 && c.varargsAndKwargs {
		buf.WriteString("..., ")
	} else {
		buf.WriteString("[")
		for i, p := range c.params {
			if i > 0 {
				buf.WriteString(", ")
			}
			buf.WriteString(p.String())
		}
		buf.WriteString("], ")
	}
	buf.WriteString(c.result.String())
	buf.WriteString("]")
	return buf.String()
}
func (c *SimpleCallableType) AssignableFrom(t Type, ctx Context) bool {
	return callableAssignable(c, t, ctx)
}
func (c *SimpleCallableType) WithResultType(result Type) CallableType {
	return SimpleCallable(c.params, c.varargsAndKwargs, result)
}

// -- built-in type functions --

// A TypeFunctionType is the type of a built-in function that is
// also a type constructor, such as list: it may be called to produce
// list values, used in type expressions (list[int]), and used as a
// reified type value. It is both a callable and a Type.
type TypeFunctionType struct {
	Base
	internedType
	callable Type
}

// TypeFunction returns the type of a built-in type-constructor
// function whose call signature has the specified type.
func TypeFunction(callable Type) *TypeFunctionType {
	return intern(
		func() internKey { return keyFor("typefunc", callable) },
		func() *TypeFunctionType { return &TypeFunctionType{callable: callable} })
}

func (t *TypeFunctionType) String() string {
	return "<builtin constructor " + t.callable.String() + ">"
}
func (t *TypeFunctionType) Supertypes(ctx Context) []Type {
	return []Type{t.callable, TypeT}
}
