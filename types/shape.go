// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"go.starlark.net/syntax"
)

// A ShapeKey describes a key of a [DictShape].
type ShapeKey struct {
	Name     string          // the key; need not be an identifier
	Type     Type            // the type of the key's value; must not be nil
	Required bool            // the key must be present
	Doc      string          // the key's doc string
	Pos      syntax.Position // the position of its declaration, if known
}

// A DictShape is the structural type of a dict with known string keys,
// following Python's TypedDict (PEP 589).
//
// A dict literal (or dict comprehension) whose expected type is a
// dict shape, or a union containing exactly one dict shape, is checked
// against it: unknown keys, values of the wrong type, and missing
// required keys are errors. A constant key, d["k"], has the type of
// that key, and d["k"] = v checks v against it.
//
// A dict shape is assignable to Mapping[str, object] (and so to
// Mapping[str, Any]), but not to dict[str, T], since the dict could
// then be mutated freely. It is assignable to another dict shape whose
// keys it has, with the same required-ness and consistent value types
// (which are invariant, as the dict is mutable), as in PEP 589.
//
// A dict shape is created by [NewDictShape] and completed by its Set
// and Add methods; like a [Record], it is frozen by its first use.
type DictShape struct {
	Base
	name string
	doc  string
	pos  syntax.Position
	keys []*ShapeKey
	// extra is the type of the values of keys not declared (see
	// SetExtraItems): nil if the shape is open (the default), and
	// Never if it is closed.
	extra Type

	class  *ClassType
	frozen atomic.Bool
	once   sync.Once
	d      shapeDerived
}

type shapeDerived struct {
	byName   map[string]*ShapeKey
	names    []string // sorted key names
	values   Type     // union of the value types
	required []string // names of required keys, in declaration order
	ctor     CallableType
	super    Type       // the Mapping supertype
	partial  *DictShape // the shape with no required keys
}

var (
	_ HasAssignableFrom = (*DictShape)(nil)
	_ HasSupertypes     = (*DictShape)(nil)
	_ HasFields         = (*DictShape)(nil)
	_ HasConstIndex     = (*DictShape)(nil)
	_ HasSetIndex       = (*DictShape)(nil)
	_ HasSetIndexType   = (*DictShape)(nil)
	_ HasSetElemType    = (*DictShape)(nil)
	_ HasDoc            = (*DictShape)(nil)
	_ HasFieldDocs      = (*DictShape)(nil)
	_ HasRequiredFields = (*DictShape)(nil)
	_ HasPosition       = (*DictShape)(nil)
	_ HasFieldPositions = (*DictShape)(nil)
	_ Constructor       = (*DictShape)(nil)
	_ HasBinary         = (*DictShape)(nil)
)

// NewDictShape returns a new dict shape of the specified name, with no
// keys. Complete it with the Set and Add methods before use.
func NewDictShape(name string) *DictShape {
	s := &DictShape{name: name}
	s.class = &ClassType{of: s}
	return s
}

func (s *DictShape) checkMutable() {
	if s.frozen.Load() {
		panic(fmt.Sprintf("dict shape %s modified after use", s.name))
	}
}

// SetDoc sets the doc string of the shape.
func (s *DictShape) SetDoc(doc string) *DictShape { s.checkMutable(); s.doc = doc; return s }

// SetPosition sets the position of the shape's declaration.
func (s *DictShape) SetPosition(pos syntax.Position) *DictShape {
	s.checkMutable()
	s.pos = pos
	return s
}

// AddKey adds a key to the shape. It panics if the shape already has
// the key, or if k.Type is nil.
func (s *DictShape) AddKey(k ShapeKey) *DictShape {
	s.checkMutable()
	if k.Type == nil {
		panic(fmt.Sprintf("dict shape %s: key %q has no type", s.name, k.Name))
	}
	for _, k2 := range s.keys {
		if k2.Name == k.Name {
			panic(fmt.Sprintf("dict shape %s: duplicate key %q", s.name, k.Name))
		}
	}
	s.keys = append(s.keys, &k)
	return s
}

// SetExtraItems declares the type of the values of the keys that the
// shape does not declare, as PEP 728's TypedDict(..., extra_items=T)
// does: a dict of the shape may have any other string key whose value
// has type t. A dict literal checked against the shape may then have
// other keys, whose values are checked against t, and d["other"] has
// type t. The shape's constructor accepts **kwargs of type t.
//
// If t is [Never], the shape is closed (PEP 728's closed=True): a dict
// of the shape has no keys but those declared. A nil t makes the shape
// open again, the default: a dict of the shape may have other keys, of
// unknown types (a structural subtype), but a dict literal may not.
//
// Assignability between dict shapes follows PEP 728: a shape B is
// assignable to a shape A with extra items of type E only if each key
// of B that A does not declare is not required and has type E, and B's
// extra items (object, if B is open) have type E. A key of A that B
// lacks may be supplied by B's extra items, if it is not required and
// has their type. A closed shape, or one with extra items, has the
// supertype Mapping[str, V] for V the union of its value types and the
// extra type.
func (s *DictShape) SetExtraItems(t Type) *DictShape {
	s.checkMutable()
	s.extra = t
	return s
}

// ExtraItems returns the type of the values of the keys that the shape
// does not declare (see [DictShape.SetExtraItems]): nil if the shape
// is open, and [Never] if it is closed.
func (s *DictShape) ExtraItems() Type { return s.extra }

// Closed reports whether the shape is closed: whether a dict of the
// shape has only the declared keys.
func (s *DictShape) Closed() bool { return s.extra == Never }

// extraType returns the type of the values of undeclared keys, if a
// dict of the shape may have such keys of a known type, or nil.
func (s *DictShape) extraType() Type {
	if s.extra == Never {
		return nil
	}
	return s.extra
}

func (s *DictShape) derived() *shapeDerived {
	s.once.Do(func() {
		s.frozen.Store(true)
		d := &s.d
		d.byName = make(map[string]*ShapeKey, len(s.keys))
		values := make([]Type, 0, len(s.keys))
		for _, k := range s.keys {
			d.byName[k.Name] = k
			d.names = append(d.names, k.Name)
			values = append(values, k.Type)
			if k.Required {
				d.required = append(d.required, k.Name)
			}
		}
		slices.Sort(d.names)
		if s.extra != nil {
			values = append(values, s.extra)
		}
		d.values = Union(values...)
		d.super = mappingOfObject
		if s.extra != nil {
			// A dict of a closed shape, or of one with extra items,
			// has no values of other types.
			d.super = Mapping(Str, d.values)
		}
		d.partial = s
		if len(d.required) > 0 {
			p := &DictShape{name: s.name, doc: s.doc, pos: s.pos, extra: s.extra}
			p.class = &ClassType{of: p}
			for _, k := range s.keys {
				k2 := *k
				k2.Required = false
				p.keys = append(p.keys, &k2)
			}
			p.d.partial = p
			d.partial = p
		}
		var (
			names     []string
			types     []Type
			mandatory []bool
			docs      = make(map[string]string)
		)
		for _, k := range s.keys {
			if IsIdentifier(k.Name) {
				names = append(names, k.Name)
				types = append(types, k.Type)
				mandatory = append(mandatory, k.Required)
				if k.Doc != "" {
					docs[k.Name] = k.Doc
				}
			}
		}
		c := NewCallable(names, types, 0, 0, mandatory, nil, s.extraType(), s)
		ctor := Document(c, CallableDoc{Name: s.name, Doc: s.doc, ParamDocs: docs, Pos: s.pos})
		d.ctor = ctor
	})
	return &s.d
}

// Name returns the name of the shape.
func (s *DictShape) Name() string { return s.name }

func (s *DictShape) String() string {
	if s.name != "" {
		return s.name
	}
	var buf strings.Builder
	buf.WriteString("TypedDict(")
	writeTypeDict(&buf, s.derived().names, func(k string) Term { return s.d.byName[k].Type })
	switch {
	case s.extra == Never:
		buf.WriteString(", closed=True")
	case s.extra != nil:
		buf.WriteString(", extra_items=" + s.extra.String())
	}
	buf.WriteString(")")
	return buf.String()
}

// Doc returns the doc string of the shape.
func (s *DictShape) Doc() string { return s.doc }

// Position returns the position of the shape's declaration, if known.
func (s *DictShape) Position() syntax.Position { return s.pos }

// Keys returns the keys of the shape, in declaration order. The caller
// must not modify the result.
func (s *DictShape) Keys() []*ShapeKey { s.derived(); return s.keys }

// Key returns the named key, or nil.
func (s *DictShape) Key(name string) *ShapeKey { return s.derived().byName[name] }

// KeyNames returns the names of the keys, in sorted order. The caller
// must not modify the result.
func (s *DictShape) KeyNames() []string { return s.derived().names }

// RequiredKeys returns the names of the required keys, in declaration
// order. The caller must not modify the result.
func (s *DictShape) RequiredKeys() []string { return s.derived().required }

// ValueType returns the union of the types of the values of the keys,
// and of the extra items, if any.
func (s *DictShape) ValueType() Type { return s.derived().values }

// Class returns the type of the value of the shape's name: a callable
// that takes the keys (those that are identifiers) as keyword-only
// arguments and returns a dict of this shape, and that may also be
// used as a type.
//
// Like [Record.Class], it may be called before the shape is complete.
func (s *DictShape) Class() *ClassType { return s.class }

// ConstructorType returns the type of a call of the shape's name.
func (s *DictShape) ConstructorType() CallableType { return s.derived().ctor }

// Partial returns the shape with the keys of this one, none of them
// required (like a TypedDict with total=False), which has the same
// name. It is the expected type of the right operand of d | {...}
// (see [DictShape.Binary]). It returns the shape itself if it has no
// required keys.
func (s *DictShape) Partial() *DictShape { return s.derived().partial }

// Binary implements d | e, for a dict d of this shape, following
// typeshed's TypedDict.__or__, as pyright applies it: if e is a dict
// of the same shape, or a dict literal checked against the partial
// shape (see [DictShape.Partial]; the checker does so when the right
// operand is a dict literal), the result has the shape; otherwise, if
// e is another mapping, the result is dict[str, V] (an rvalue type),
// for V the union of the value types.
func (s *DictShape) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	if op != syntax.PIPE {
		return nil
	}
	if that == s || that == s.Partial() || s.Partial() == that {
		return s
	}
	if o, ok := that.(*DictShape); ok {
		if o.Partial() == s.Partial() {
			return s
		}
		return DictRvalue(Str, Union(s.ValueType(), o.ValueType()))
	}
	if m, ok := asCollection(that, nil).(mappingLike); ok {
		return DictRvalue(Union(Str, m.KeyType()), Union(s.ValueType(), m.ValueType()))
	}
	return nil
}

// mappingOfObject is the supertype of every dict shape.
var mappingOfObject = Mapping(Str, Object)

func (s *DictShape) Supertypes(ctx Context) []Type { return []Type{s.derived().super} }

// Field returns the type of a method of the dict, such as get or
// items, as if the shape were dict[str, V] for V the union of its
// value types.
func (s *DictShape) Field(name string, ctx Context) Type {
	return builtinField(Dict(Str, s.ValueType()), name, ctx)
}

// IndexType returns the type of d[key]. An unknown key is an error,
// unless the shape has extra items (see [DictShape.SetExtraItems]).
func (s *DictShape) IndexType(key string, ctx Context) (Type, bool) {
	if k := s.derived().byName[key]; k != nil {
		return k.Type, true
	}
	return s.extraType(), true
}

func (s *DictShape) SetIndexable() bool { return true }

// SetIndexType returns the type of the values accepted by d[key] = v.
func (s *DictShape) SetIndexType(key string, ctx Context) (Type, bool) {
	if k := s.derived().byName[key]; k != nil {
		return k.Type, true
	}
	if t := s.extraType(); t != nil {
		return t, true
	}
	return nil, false
}

// SetElemType returns the type of the values accepted by d[k] = v for
// a non-constant key k: the union of the value types.
func (s *DictShape) SetElemType(ctx Context) Type { return s.ValueType() }

// FieldDoc returns the doc string of the named key, or "".
func (s *DictShape) FieldDoc(name string) string {
	if k := s.derived().byName[name]; k != nil {
		return k.Doc
	}
	return ""
}

// Required reports whether the named key is required.
func (s *DictShape) Required(name string) bool {
	k := s.derived().byName[name]
	return k != nil && k.Required
}

// FieldPosition returns the position of the named key's declaration.
func (s *DictShape) FieldPosition(name string) syntax.Position {
	if k := s.derived().byName[name]; k != nil {
		return k.Pos
	}
	return syntax.Position{}
}

// Apply implements [Constructor]: with no arguments, it returns the
// shape; with a string literal argument, the type of that path within
// the shape (see [PathType]).
func (s *DictShape) Apply(args []Term) (Type, error) { return applyPath(s, s.name, args) }

// AssignableFrom reports whether t, another dict shape, is
// structurally assignable to this one (see [DictShape]).
func (s *DictShape) AssignableFrom(t Type, ctx Context) bool {
	that, ok := t.(*DictShape)
	if !ok {
		return false
	}
	// Recursive shapes (a key of A has a type mentioning A) would
	// make the check recurse forever; a pair of shapes being
	// compared is assumed assignable within its own check
	// (coinduction).
	a, ok := ctx.(*assumingContext)
	if !ok {
		a = &assumingContext{ctx: ctx, pairs: make(map[[2]*DictShape]bool)}
	}
	pair := [2]*DictShape{s, that}
	if a.pairs[pair] {
		return true
	}
	a.pairs[pair] = true
	defer delete(a.pairs, pair)

	for _, k := range s.derived().byName {
		k2 := that.Key(k.Name)
		if k2 == nil {
			// (PEP 728) The key may be one of that's extra items.
			if e := that.extraType(); e != nil && !k.Required && ConsistentEquals(k.Type, e, a) {
				continue
			}
			return false
		}
		if k.Required != k2.Required || !ConsistentEquals(k.Type, k2.Type, a) {
			return false
		}
	}
	if s.extra != nil {
		// (PEP 728) The other keys of that must be non-required
		// extra items of this shape, and that's extra items (object,
		// if that is open) must have their type.
		for _, k2 := range that.Keys() {
			if s.Key(k2.Name) == nil && (k2.Required || !ConsistentEquals(s.extra, k2.Type, a)) {
				return false
			}
		}
		e := that.extra
		if e == nil {
			e = Object
		}
		if !ConsistentEquals(s.extra, e, a) {
			return false
		}
	}
	return true
}

// An assumingContext is a Context that records the pairs of dict
// shapes whose assignability is being checked (see
// [DictShape.AssignableFrom]).
type assumingContext struct {
	ctx   Context // may be nil
	pairs map[[2]*DictShape]bool
}

func (a *assumingContext) Field(t Type, name string) Type { return builtinField(t, name, a.ctx) }
func (a *assumingContext) FieldNames(t Type) []string {
	if c, ok := a.ctx.(FieldNamesContext); ok {
		return c.FieldNames(t)
	}
	return nil
}
