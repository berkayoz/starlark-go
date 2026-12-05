// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

// Serialization of types and type constructors, for use by the
// compiled program encoder. Only the built-in kinds of types and
// constructors can be serialized; application-defined ones cannot.

import (
	"encoding/binary"
	"fmt"
)

// EncodeType returns a serialized representation of t.
func EncodeType(t Type) ([]byte, error) {
	var e typeEncoder
	if err := e.typ(t); err != nil {
		return nil, err
	}
	return e.buf, nil
}

// DecodeType decodes a type serialized by [EncodeType].
// It returns an error if data is not a valid encoding.
func DecodeType(data []byte) (Type, error) {
	return decode(data, (*typeDecoder).typ)
}

// EncodeConstructor returns a serialized representation of c.
func EncodeConstructor(c Constructor) ([]byte, error) {
	var e typeEncoder
	if err := e.ctor(c); err != nil {
		return nil, err
	}
	return e.buf, nil
}

// DecodeConstructor decodes a constructor serialized by [EncodeConstructor].
// It returns an error if data is not a valid encoding.
func DecodeConstructor(data []byte) (Constructor, error) {
	return decode(data, (*typeDecoder).ctor)
}

type typeEncoder struct{ buf []byte }

func (e *typeEncoder) tag(b byte) { e.buf = append(e.buf, b) }
func (e *typeEncoder) int(x int)  { e.buf = binary.AppendVarint(e.buf, int64(x)) }
func (e *typeEncoder) str(s string) {
	e.int(len(s))
	e.buf = append(e.buf, s...)
}
func (e *typeEncoder) bool(b bool) {
	if b {
		e.tag(1)
	} else {
		e.tag(0)
	}
}

func (e *typeEncoder) types(ts []Type) error {
	e.int(len(ts))
	for _, t := range ts {
		if err := e.typ(t); err != nil {
			return err
		}
	}
	return nil
}

// optType encodes a possibly nil type.
func (e *typeEncoder) optType(t Type) error {
	if t == nil {
		e.tag('0')
		return nil
	}
	return e.typ(t)
}

var primitiveTags = map[Type]byte{
	Any: 'A', Object: 'O', Never: 'N', None: 'n', Bool: 'b',
	Int: 'i', Float: 'f', Str: 's', Bytes: 'y', TypeT: 'T',
}

func (e *typeEncoder) typ(t Type) error {
	if tag, ok := primitiveTags[t]; ok {
		e.tag(tag)
		return nil
	}
	switch t := t.(type) {
	case *UnionType:
		e.tag('U')
		return e.types(t.types)
	case *ListType:
		e.tag('L')
		e.bool(t.rvalue)
		return e.typ(t.elem)
	case *DictType:
		e.tag('D')
		e.bool(t.rvalue)
		return e.types([]Type{t.key, t.value})
	case *SetType:
		e.tag('S')
		e.bool(t.rvalue)
		return e.typ(t.elem)
	case *FixedTupleType:
		e.tag('P')
		return e.types(t.elems)
	case *HomogeneousTupleType:
		e.tag('H')
		return e.typ(t.elem)
	case *CollectionType:
		e.tag('C')
		return e.typ(t.elem)
	case *SequenceType:
		e.tag('Q')
		return e.typ(t.elem)
	case *MappingType:
		e.tag('M')
		return e.types([]Type{t.key, t.value})
	case *StructType:
		e.tag('R')
		e.bool(t.partial)
		e.int(len(t.names))
		for _, name := range t.names {
			e.str(name)
			if err := e.typ(t.fields[name]); err != nil {
				return err
			}
		}
		return nil
	case *GeneralCallable:
		e.tag('G')
		e.int(len(t.names))
		for i, name := range t.names {
			e.str(name)
			e.bool(t.mandatory[i])
		}
		e.bool(t.paramTypes != nil)
		for _, p := range t.paramTypes {
			if err := e.typ(p); err != nil {
				return err
			}
		}
		e.int(t.numPosOnly)
		e.int(t.numPositional)
		for _, x := range []Type{t.varargs, t.kwargs, t.result} {
			if err := e.optType(x); err != nil {
				return err
			}
		}
		return nil
	case *anyCallable:
		e.tag('c')
		return nil
	case *SimpleCallableType:
		e.tag('K')
		e.bool(t.varargsAndKwargs)
		if err := e.types(t.params); err != nil {
			return err
		}
		return e.typ(t.result)
	case *TypeFunctionType:
		e.tag('F')
		return e.typ(t.callable)
	case *LiteralType:
		e.tag('l')
		e.str(t.value)
		return nil
	}
	return fmt.Errorf("cannot encode application-defined type %s (%T)", t, t)
}

func (e *typeEncoder) term(t Term) error {
	switch t := t.(type) {
	case Type:
		e.tag('t')
		return e.typ(t)
	case ellipsisTerm:
		e.tag('e')
	case emptyTupleTerm:
		e.tag('(')
	case StringTerm:
		e.tag('q')
		e.str(t.Value)
	case *TypeList:
		e.tag('l')
		e.int(len(t.Terms))
		for _, x := range t.Terms {
			if err := e.term(x); err != nil {
				return err
			}
		}
	case *TypeDict:
		e.tag('d')
		e.int(len(t.Keys))
		for i, k := range t.Keys {
			e.str(k)
			if err := e.term(t.Values[i]); err != nil {
				return err
			}
		}
	case *typeVar:
		e.tag('v')
		e.str(t.name)
		e.int(t.index)
	case *decomposedApply:
		e.tag('a')
		if err := e.ctor(t.ctor); err != nil {
			return err
		}
		e.int(len(t.args))
		for _, x := range t.args {
			if err := e.term(x); err != nil {
				return err
			}
		}
	case *decomposedUnion:
		e.tag('u')
		if err := e.term(t.x); err != nil {
			return err
		}
		return e.term(t.y)
	default:
		return fmt.Errorf("cannot encode type term %s (%T)", t, t)
	}
	return nil
}

func (e *typeEncoder) ctor(c Constructor) error {
	switch c := c.(type) {
	case *wrappedType:
		e.tag('w')
		e.str(c.name)
		return e.typ(c.t)
	case *compositeConstructor:
		e.tag('x')
		e.str(c.name)
		e.int(c.arity)
		return e.term(c.root)
	}
	// A built-in constructor?
	if c == StructConstructor {
		e.tag('z')
		e.str("struct")
		return nil
	}
	if u, ok := Universe[c.String()]; ok && u == c {
		e.tag('z')
		e.str(c.String())
		return nil
	}
	return fmt.Errorf("cannot encode application-defined type constructor %s (%T)", c, c)
}

// Limits on decoded data, which may be malformed.
const (
	maxDecodeDepth = 10000   // nesting of types, terms, and constructors
	maxTypeParams  = 1 << 16 // arity of a generic type alias
)

// primitivesByTag is the inverse of primitiveTags.
var primitivesByTag = func() map[byte]Type {
	m := make(map[byte]Type, len(primitiveTags))
	for t, tag := range primitiveTags {
		m[tag] = t
	}
	return m
}()

// A typeDecoder decodes types, terms, and constructors.
// It reports malformed data by panicking with a decodeError,
// which [decode] converts to an error.
//
// The decoder must validate the data completely: the types and
// constructors it returns must not cause a panic when used later.
type typeDecoder struct {
	data  []byte
	depth int
	arity int // arity of the enclosing generic type alias, or -1
}

type decodeError struct{ msg string }

func (d *typeDecoder) fail(format string, args ...any) {
	panic(decodeError{fmt.Sprintf(format, args...)})
}

// decode applies the decoding function f to data,
// which must be consumed exactly.
func decode[T any](data []byte, f func(*typeDecoder) T) (_ T, err error) {
	d := &typeDecoder{data: data, arity: -1}
	defer func() {
		if x := recover(); x != nil {
			de, ok := x.(decodeError)
			if !ok {
				panic(x) // a bug in the decoder
			}
			err = fmt.Errorf("decoding type: %s", de.msg)
		}
	}()
	res := f(d)
	if len(d.data) > 0 {
		d.fail("%d bytes of trailing data", len(d.data))
	}
	return res, nil
}

func (d *typeDecoder) enter() {
	d.depth++
	if d.depth > maxDecodeDepth {
		d.fail("excessive nesting")
	}
}

func (d *typeDecoder) leave() { d.depth-- }

func (d *typeDecoder) tag() byte {
	if len(d.data) == 0 {
		d.fail("unexpected end of data")
	}
	b := d.data[0]
	d.data = d.data[1:]
	return b
}

func (d *typeDecoder) int() int {
	x, n := binary.Varint(d.data)
	if n <= 0 {
		d.fail("invalid varint")
	}
	if int64(int(x)) != x {
		d.fail("integer %d out of range", x)
	}
	d.data = d.data[n:]
	return int(x)
}

// count decodes the number of elements of a sequence, each of which
// occupies at least one byte of the remaining data.
func (d *typeDecoder) count() int {
	n := d.int()
	if n < 0 || n > len(d.data) {
		d.fail("invalid element count %d", n)
	}
	return n
}

func (d *typeDecoder) str() string {
	n := d.int()
	if n < 0 || n > len(d.data) {
		d.fail("invalid string length %d", n)
	}
	s := string(d.data[:n])
	d.data = d.data[n:]
	return s
}

func (d *typeDecoder) bool() bool { return d.tag() != 0 }

func (d *typeDecoder) types() []Type {
	ts := make([]Type, d.count())
	for i := range ts {
		ts[i] = d.typ()
	}
	return ts
}

// pair decodes a sequence of exactly two types.
func (d *typeDecoder) pair() (Type, Type) {
	ts := d.types()
	if len(ts) != 2 {
		d.fail("got %d types, want 2", len(ts))
	}
	return ts[0], ts[1]
}

func (d *typeDecoder) optType() Type {
	if len(d.data) > 0 && d.data[0] == '0' {
		d.data = d.data[1:]
		return nil
	}
	return d.typ()
}

func (d *typeDecoder) typ() Type {
	d.enter()
	defer d.leave()

	tag := d.tag()
	if t, ok := primitivesByTag[tag]; ok {
		return t
	}
	switch tag {
	case 'U':
		return Union(d.types()...)
	case 'L':
		rvalue := d.bool()
		return mkList(d.typ(), rvalue)
	case 'D':
		rvalue := d.bool()
		k, v := d.pair()
		return mkDict(k, v, rvalue)
	case 'S':
		rvalue := d.bool()
		return mkSet(d.typ(), rvalue)
	case 'P':
		return Tuple(d.types()...)
	case 'H':
		return HomogeneousTuple(d.typ())
	case 'C':
		return Collection(d.typ())
	case 'Q':
		return Sequence(d.typ())
	case 'M':
		return Mapping(d.pair())
	case 'R':
		partial := d.bool()
		n := d.count()
		fields := make(map[string]Type, n)
		for range n {
			name := d.str()
			fields[name] = d.typ()
		}
		return mkStruct(fields, partial)
	case 'G':
		n := d.count()
		names := make([]string, n)
		mandatory := make([]bool, n)
		for i := range names {
			names[i] = d.str()
			mandatory[i] = d.bool()
		}
		var params []Type
		if d.bool() {
			params = make([]Type, n)
			for i := range params {
				params[i] = d.typ()
			}
		}
		numPosOnly := d.int()
		numPositional := d.int()
		if !(0 <= numPosOnly && numPosOnly <= numPositional && numPositional <= n) {
			d.fail("invalid parameter counts %d, %d for %d parameters", numPosOnly, numPositional, n)
		}
		varargs := d.optType()
		kwargs := d.optType()
		result := d.optType()
		if result == nil {
			d.fail("callable type has no result type")
		}
		return NewCallable(names, params, numPosOnly, numPositional, mandatory, varargs, kwargs, result)
	case 'c':
		return AnyCallable
	case 'K':
		varargsAndKwargs := d.bool()
		params := d.types()
		if varargsAndKwargs && len(params) > 0 {
			d.fail("Callable[..., R] type has parameters")
		}
		return SimpleCallable(params, varargsAndKwargs, d.typ())
	case 'F':
		return TypeFunction(d.typ())
	case 'l':
		return Literal(d.str())
	}
	d.fail("invalid type tag %q", tag)
	panic("unreachable")
}

func (d *typeDecoder) term() Term {
	d.enter()
	defer d.leave()

	tag := d.tag()
	switch tag {
	case 't':
		return d.typ()
	case 'e':
		return Ellipsis
	case '(':
		return EmptyTupleTerm
	case 'q':
		return StringTerm{d.str()}
	case 'l':
		terms := make([]Term, d.count())
		for i := range terms {
			terms[i] = d.term()
		}
		return &TypeList{terms}
	case 'd':
		n := d.count()
		dict := &TypeDict{Keys: make([]string, n), Values: make([]Term, n)}
		for i := range n {
			dict.Keys[i] = d.str()
			dict.Values[i] = d.term()
		}
		return dict
	case 'v':
		name := d.str()
		index := d.int()
		if index < 0 || index >= d.arity {
			d.fail("type variable %s has index %d outside generic type alias of arity %d", name, index, max(d.arity, 0))
		}
		return &typeVar{name, index}
	case 'a':
		ctor := d.ctor()
		args := make([]Term, d.count())
		for i := range args {
			args[i] = d.term()
		}
		a := &decomposedApply{ctor, args}
		if !a.isOpen() {
			d.fail("type application %s has no type variables", a)
		}
		return a
	case 'u':
		x := d.term()
		y := d.term()
		if !evaluatesToType(x) || !evaluatesToType(y) {
			d.fail("operand of union is not a type")
		}
		u := &decomposedUnion{x, y}
		if !u.isOpen() {
			d.fail("union %s has no type variables", u)
		}
		return u
	}
	d.fail("invalid term tag %q", tag)
	panic("unreachable")
}

func (d *typeDecoder) ctor() Constructor {
	d.enter()
	defer d.leave()

	switch tag := d.tag(); tag {
	case 'w':
		name := d.str()
		return WrapType(name, d.typ())
	case 'x':
		name := d.str()
		arity := d.int()
		if arity < 0 || arity > maxTypeParams {
			d.fail("invalid arity %d for generic type alias %s", arity, name)
		}
		saved := d.arity
		d.arity = arity
		root := d.term()
		d.arity = saved
		if !evaluatesToType(root) {
			d.fail("generic type alias %s does not evaluate to a type", name)
		}
		return &compositeConstructor{name: name, arity: arity, root: root}
	case 'z':
		name := d.str()
		if name == "struct" {
			return StructConstructor
		}
		c, ok := Universe[name]
		if !ok {
			d.fail("unknown type constructor %s", name)
		}
		return c
	default:
		d.fail("invalid constructor tag %q", tag)
	}
	panic("unreachable")
}
