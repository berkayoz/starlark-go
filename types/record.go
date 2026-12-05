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
	"unicode"
	"unicode/utf8"

	"go.starlark.net/syntax"
)

// A RecordField describes a field of a [Record].
type RecordField struct {
	// Name is the name of the field. A name that is not an
	// identifier (such as "a-b") is accessible only as a constant
	// key, x["a-b"], of an indexable record, and as a key of its
	// dict shape.
	Name string

	// Type is the read type of the field: the type of x.f, and of
	// x["f"] if the record is indexable. It must not be nil.
	Type Type

	// AssignType, if not nil, is the type of the values accepted by
	// x.f = v and x["f"] = v, if it differs from Type. For example, a
	// field that reads as Probe | None may accept
	// Probe | ProbeDict | None, if the application converts a dict.
	AssignType Type

	// Doc is the field's doc string.
	Doc string

	// Required reports whether the field must be supplied when the
	// record is constructed.
	Required bool

	// ReadOnly reports whether the field cannot be assigned
	// (x.f = v and x["f"] = v are errors). The field may still be
	// supplied when the record is constructed.
	ReadOnly bool

	// Method reports whether the field is a method: a read-only
	// field (whose type is usually callable) that is not a
	// parameter of the constructor and not a key of an indexable
	// record.
	Method bool

	// Pos is the position of the field's declaration, if known.
	Pos syntax.Position
}

// assignType returns the type of the values accepted by the field on
// assignment (and construction).
func (f *RecordField) assignType() Type {
	if f.AssignType != nil {
		return f.AssignType
	}
	return f.Type
}

// A Record is a nominal object type with named fields, such as an API
// object or a configuration context of an application. Unlike a
// struct type, which is structural, a record is assignable only to
// itself and to its supertypes.
//
// A record whose supertypes include Mapping[str, V] is indexable: its
// fields are also its constant keys, x["f"], which is the only way to
// access a field whose name is not an identifier.
//
// A record is created by [NewRecord] and then completed by its Set and
// Add methods, so that records may refer to each other, even in
// cycles. It must be complete before it is used: its first use (as by
// type checking, or a call to [Record.Fields]) freezes it, and any
// later attempt to modify it panics.
//
// The value of the record's name, such as the predeclared or loaded
// symbol Probe, has the type [Record.Class]: it is callable, taking
// keyword-only arguments of the fields' assignment types, and
// returns the record. A record is also a type [Constructor]: Probe is
// the record type, and Probe["a.b"] is the type of the path a.b
// within it (see [PathType]).
type Record struct {
	Base
	name   string
	doc    string
	pos    syntax.Position
	supers []Type
	own    []*RecordField
	static []*RecordField // members of the class value
	init   CallableType

	// extraRead and extraAssign are the read and assignment types
	// of the fields not declared (see SetExtraFields), or nil.
	extraRead, extraAssign Type
	ops                    []RecordOperator // own operators
	shape                  *DictShape

	class  *ClassType
	frozen atomic.Bool
	once   sync.Once
	d      recordDerived
}

// recordDerived holds the information computed when a record is frozen.
type recordDerived struct {
	fields    []*RecordField // own fields, then inherited ones
	byName    map[string]*RecordField
	idNames   []string // names of the fields that are identifiers
	indexable bool
	settable  bool // some non-method field is not read-only
	ctor      CallableType

	classFields []*RecordField // own class fields, then inherited ones
	classByName map[string]*RecordField
	classNames  []string // names of the class fields that are identifiers

	extraRead, extraAssign Type // (inherited, if not declared)

	ops []RecordOperator // own operators, then inherited ones
}

var (
	_ HasFields         = (*Record)(nil)
	_ HasFieldNames     = (*Record)(nil)
	_ HasSupertypes     = (*Record)(nil)
	_ HasSetField       = (*Record)(nil)
	_ HasSetFieldType   = (*Record)(nil)
	_ HasConstIndex     = (*Record)(nil)
	_ HasSetIndex       = (*Record)(nil)
	_ HasSetIndexType   = (*Record)(nil)
	_ HasReadOnlyFields = (*Record)(nil)
	_ HasDoc            = (*Record)(nil)
	_ HasFieldDocs      = (*Record)(nil)
	_ HasRequiredFields = (*Record)(nil)
	_ HasPosition       = (*Record)(nil)
	_ HasFieldPositions = (*Record)(nil)
	_ HasDictShape      = (*Record)(nil)
	_ Constructor       = (*Record)(nil)
	_ HasBinary         = (*Record)(nil)
	_ HasComparable     = (*Record)(nil)
	_ HasUnary          = (*Record)(nil)
)

// HasReadOnlyFields is implemented by types some of whose fields (or
// constant keys) cannot be assigned, although the type supports
// assignment to others (see [HasSetField] and [HasSetIndex]).
// ReadOnly reports whether the named field is read-only.
type HasReadOnlyFields interface {
	Type
	ReadOnly(name string) bool
}

// HasDictShape is implemented by record types that have a dict-shape
// companion: the [DictShape] of the dicts that the application accepts
// in place of the record, for example as the assignment type of a
// field. Stub writers use it to name the companion.
type HasDictShape interface {
	Type
	DictShape() *DictShape
}

// NewRecord returns a new record type of the specified name, with no
// fields. Complete it with the Set and Add methods before use.
func NewRecord(name string) *Record {
	r := &Record{name: name}
	r.class = &ClassType{of: r}
	return r
}

func (r *Record) checkMutable() {
	if r.frozen.Load() {
		panic(fmt.Sprintf("record %s modified after use", r.name))
	}
}

// SetDoc sets the doc string of the record.
func (r *Record) SetDoc(doc string) *Record { r.checkMutable(); r.doc = doc; return r }

// SetPosition sets the position of the record's declaration.
func (r *Record) SetPosition(pos syntax.Position) *Record { r.checkMutable(); r.pos = pos; return r }

// SetSupertypes sets the supertypes of the record, most specific
// first. The fields of supertypes that are records are inherited.
func (r *Record) SetSupertypes(supers ...Type) *Record {
	r.checkMutable()
	r.supers = slices.Clone(supers)
	return r
}

// AddField adds a field to the record. It panics if the record
// already has a field of that name, or if f.Type is nil.
func (r *Record) AddField(f RecordField) *Record {
	r.checkMutable()
	if f.Type == nil {
		panic(fmt.Sprintf("record %s: field %s has no type", r.name, f.Name))
	}
	if r.hasOwn(f.Name) {
		panic(fmt.Sprintf("record %s: duplicate field %s", r.name, f.Name))
	}
	r.own = append(r.own, &f)
	return r
}

// AddClassField adds a member to the value of the record's name, the
// class (see [Record.Class]), rather than to its instances: a static
// method, such as Garden.type in Garden.type("spec.beds[]"), as
// declared in an interface file by a def statement decorated with
// @staticmethod or @classmethod. Its Type is usually callable. Class
// fields are read-only; they are neither fields of instances, nor
// parameters of the constructor, nor keys. Like instance fields, they
// are inherited from record supertypes.
//
// AddClassField panics if the record already has a field or class
// field of that name, or if f.Type is nil. The Method, ReadOnly,
// Required and AssignType fields of f are ignored.
func (r *Record) AddClassField(f RecordField) *Record {
	r.checkMutable()
	if f.Type == nil {
		panic(fmt.Sprintf("record %s: class field %s has no type", r.name, f.Name))
	}
	if r.hasOwn(f.Name) {
		panic(fmt.Sprintf("record %s: duplicate field %s", r.name, f.Name))
	}
	f.Method, f.ReadOnly, f.Required, f.AssignType = false, false, false, nil
	r.static = append(r.static, &f)
	return r
}

// SetExtraFields makes the record open: besides its declared fields,
// it has any other field, whose read type is read and whose
// assignment type is assign. If assign is nil, the extra fields are
// read-only. This describes host objects that accept unknown fields,
// as in Python stubs a class declares
//
//	def __getattr__(self, name: str) -> read: ...
//	def __setattr__(self, name: str, value: assign) -> None: ...
//
// Then x.other (and x["other"], if the record is indexable) has type
// read instead of being an error, x.other = v accepts assign, and the
// derived constructor accepts **kwargs of type assign. The extra
// fields are not listed by [Record.FieldNames]. A record's dict-shape
// companion should accept extra keys too (see [DictShape.SetExtraItems]).
//
// A nil read type makes the record closed again (the default).
func (r *Record) SetExtraFields(read, assign Type) *Record {
	r.checkMutable()
	if read == nil {
		assign = nil
	}
	r.extraRead, r.extraAssign = read, assign
	return r
}

// ExtraFields returns the read and assignment types of the record's
// undeclared fields (see [Record.SetExtraFields]), or nil if it has
// none: those set for the record itself, or else for its first record
// supertype (depth-first) that has them, since they are inherited.
func (r *Record) ExtraFields() (read, assign Type) { return r.extra() }

// OwnExtraFields is like [Record.ExtraFields], but reports only the
// types set for the record itself, not inherited ones.
func (r *Record) OwnExtraFields() (read, assign Type) { r.derived(); return r.extraRead, r.extraAssign }

// extra returns the extra field types of the record, or of its first
// record supertype (depth-first) that has them.
func (r *Record) extra() (read, assign Type) { d := r.derived(); return d.extraRead, d.extraAssign }

// A RecordOperator describes an operator of a [Record] (see
// [Record.AddOperator] and [Record.AddUnaryOperator]).
type RecordOperator struct {
	// Op is the operator: syntax.PLUS, MINUS, STAR, SLASH,
	// SLASHSLASH, or PERCENT for arithmetic; LT, LE, GT, or GE for
	// ordering; or, for a unary operator, MINUS or PLUS.
	Op syntax.Token
	// Other is the type of the other operand of a binary operator,
	// or nil for a unary operator.
	Other Type
	// Result is the type of the result.
	Result Type
	// Reflected reports whether the record is the right operand of a
	// binary arithmetic operator, as for Python's __radd__.
	Reflected bool
}

// Unary reports whether the operator is unary.
func (o RecordOperator) Unary() bool { return o.Other == nil }

// Method returns the name of the Python operator method that declares
// the operator in an interface file, such as "__add__" or "__radd__".
func (o RecordOperator) Method() string {
	if o.Unary() {
		return unaryMethods[o.Op]
	}
	name := binaryMethods[o.Op]
	if o.Reflected {
		return "__r" + strings.TrimPrefix(name, "__")
	}
	return name
}

var (
	binaryMethods = map[syntax.Token]string{
		syntax.PLUS:       "__add__",
		syntax.MINUS:      "__sub__",
		syntax.STAR:       "__mul__",
		syntax.SLASH:      "__truediv__",
		syntax.SLASHSLASH: "__floordiv__",
		syntax.PERCENT:    "__mod__",
		syntax.LT:         "__lt__",
		syntax.LE:         "__le__",
		syntax.GT:         "__gt__",
		syntax.GE:         "__ge__",
	}
	unaryMethods = map[syntax.Token]string{
		syntax.MINUS: "__neg__",
		syntax.PLUS:  "__pos__",
	}
	// The ordering operators have no reflected forms: as in Python,
	// the reflection of a < b is b > a.
	comparisons = map[syntax.Token]bool{syntax.LT: true, syntax.LE: true, syntax.GT: true, syntax.GE: true}
)

// OperatorMethod returns the operator declared by the Python operator
// method of the specified name, such as "__add__", "__radd__", "__lt__"
// or "__neg__", and whether the name is that of such a method. For a
// unary operator, the Other field of the result is nil, and for a
// binary operator, it is Any. (__eq__ and __ne__ are not operator
// methods: equality is always permitted.)
func OperatorMethod(name string) (RecordOperator, bool) {
	for op, m := range unaryMethods {
		if m == name {
			return RecordOperator{Op: op}, true
		}
	}
	for op, m := range binaryMethods {
		if m == name {
			return RecordOperator{Op: op, Other: Any}, true
		}
		if !comparisons[op] && "__r"+strings.TrimPrefix(m, "__") == name {
			return RecordOperator{Op: op, Other: Any, Reflected: true}, true
		}
	}
	return RecordOperator{}, false
}

// AddOperator adds a binary operator to the record, as an operator
// method such as __add__ declares it in a Python stub: x op y, where
// x is the record (or y, if reflected) and the other operand has type
// other, has type result. Starlark has no operator overloading;
// operators declare what the application's values (for example, an
// amount with a unit) already do, as .pyi files declare C extension
// types.
//
// The operator is syntax.PLUS, MINUS, STAR, SLASH, SLASHSLASH, or
// PERCENT (the methods __add__, __sub__, __mul__, __truediv__,
// __floordiv__, and __mod__, and when reflected, __radd__ and so on),
// or an ordering operator, syntax.LT, LE, GT, or GE (__lt__, __le__,
// __gt__, and __ge__; result should be bool), which may not be
// reflected (as in Python, the reflection of a < b is b > a, and
// [HasComparable] does not distinguish the sides). Several operators of
// the same kind with different operand types are tried in order, like
// overloads. Equality is always permitted and is not declared.
//
// A record with operators implements [HasBinary] and [HasComparable].
// Operators are not fields, and are inherited from record supertypes.
// AddOperator panics if op is not one of the above, or other or
// result is nil.
func (r *Record) AddOperator(op syntax.Token, other, result Type, reflected bool) *Record {
	r.checkMutable()
	if _, ok := binaryMethods[op]; !ok || other == nil || result == nil || reflected && comparisons[op] {
		panic(fmt.Sprintf("record %s: invalid operator %s", r.name, op))
	}
	r.ops = append(r.ops, RecordOperator{Op: op, Other: other, Result: result, Reflected: reflected})
	return r
}

// AddUnaryOperator adds a unary operator, syntax.MINUS (__neg__) or
// syntax.PLUS (__pos__), to the record: op x has type result. It
// panics if op is not one of those, or result is nil.
func (r *Record) AddUnaryOperator(op syntax.Token, result Type) *Record {
	r.checkMutable()
	if _, ok := unaryMethods[op]; !ok || result == nil {
		panic(fmt.Sprintf("record %s: invalid unary operator %s", r.name, op))
	}
	r.ops = append(r.ops, RecordOperator{Op: op, Result: result})
	return r
}

// Operators returns the operators of the record, its own then those
// inherited, in order. The caller must not modify the result.
func (r *Record) Operators() []RecordOperator { return r.derived().ops }

// OwnOperators returns the operators declared by the record itself.
// The caller must not modify the result.
func (r *Record) OwnOperators() []RecordOperator { r.derived(); return r.ops }

// Binary implements [HasBinary] for the record's operators: the
// result of the first operator of the record's side whose other
// operand type accepts that.
func (r *Record) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	for _, o := range r.derived().ops {
		if o.Op == op && !o.Unary() && o.Reflected == !thisLeft && AssignableFrom(o.Other, that, nil) {
			return o.Result
		}
	}
	return nil
}

// ComparableWith implements [HasComparable]: the record may be ordered
// relative to values of the other operand type of one of its ordering
// operators. (HasComparable does not distinguish the operators, nor
// the sides.)
func (r *Record) ComparableWith(that Type, ctx Context) bool {
	for _, o := range r.derived().ops {
		if comparisons[o.Op] && AssignableFrom(o.Other, that, ctx) {
			return true
		}
	}
	return false
}

// Unary implements [HasUnary] for the record's unary operators.
func (r *Record) Unary(op syntax.Token) Type {
	for _, o := range r.derived().ops {
		if o.Op == op && o.Unary() {
			return o.Result
		}
	}
	return nil
}

// hasOwn reports whether the record declares a field or class field
// of the specified name.
func (r *Record) hasOwn(name string) bool {
	for _, g := range r.own {
		if g.Name == name {
			return true
		}
	}
	for _, g := range r.static {
		if g.Name == name {
			return true
		}
	}
	return false
}

// SetConstructor sets the signature of the record's constructor,
// overriding the one derived from its fields (see
// [Record.ConstructorType]). Its result type should be the record.
func (r *Record) SetConstructor(c CallableType) *Record {
	r.checkMutable()
	r.init = c
	return r
}

// SetDictShape records the dict-shape companion of the record
// (see [HasDictShape]).
func (r *Record) SetDictShape(s *DictShape) *Record {
	r.checkMutable()
	r.shape = s
	return r
}

// derived freezes the record and returns its derived information.
func (r *Record) derived() *recordDerived {
	r.once.Do(func() {
		r.frozen.Store(true)
		d := &r.d
		d.byName = make(map[string]*RecordField)
		d.classByName = make(map[string]*RecordField)
		// Own fields, then those inherited from record supertypes
		// (depth-first), unless overridden.
		seen := map[*Record]bool{}
		var visit func(rec *Record)
		visit = func(rec *Record) {
			if seen[rec] {
				return
			}
			seen[rec] = true
			for _, f := range rec.own {
				if _, ok := d.byName[f.Name]; !ok {
					d.byName[f.Name] = f
					d.fields = append(d.fields, f)
				}
			}
			for _, f := range rec.static {
				if _, ok := d.classByName[f.Name]; !ok {
					d.classByName[f.Name] = f
					d.classFields = append(d.classFields, f)
				}
			}
			d.ops = append(d.ops, rec.ops...)
			if d.extraRead == nil && rec.extraRead != nil {
				d.extraRead, d.extraAssign = rec.extraRead, rec.extraAssign
			}
			for _, s := range rec.supers {
				if s, ok := s.(*Record); ok {
					visit(s)
				}
			}
		}
		visit(r)
		for _, f := range d.classFields {
			if IsIdentifier(f.Name) {
				d.classNames = append(d.classNames, f.Name)
			}
		}
		for _, f := range d.fields {
			if IsIdentifier(f.Name) {
				d.idNames = append(d.idNames, f.Name)
			}
			if !f.Method && !f.ReadOnly {
				d.settable = true
			}
		}
		if d.extraAssign != nil {
			d.settable = true
		}
		if m, ok := asCollection(r, nil).(mappingLike); ok && AssignableFrom(m.KeyType(), Str, nil) {
			d.indexable = true
		}
		d.ctor = r.init
		if d.ctor == nil {
			d.ctor = r.derivedConstructor(d.fields, d.extraAssign)
		}
	})
	return &r.d
}

// derivedConstructor returns the constructor signature derived from
// the fields: keyword-only parameters of the fields' assignment types,
// mandatory if the field is required, and **kwargs of the assignment
// type of the extra fields, if any.
func (r *Record) derivedConstructor(fields []*RecordField, kwargs Type) CallableType {
	var (
		names     []string
		types     []Type
		mandatory []bool
		docs      = make(map[string]string)
	)
	for _, f := range fields {
		if f.Method || f.ReadOnly || !IsIdentifier(f.Name) {
			continue
		}
		names = append(names, f.Name)
		types = append(types, f.assignType())
		mandatory = append(mandatory, f.Required)
		if f.Doc != "" {
			docs[f.Name] = f.Doc
		}
	}
	c := NewCallable(names, types, 0, 0, mandatory, nil, kwargs, r)
	return Document(c, CallableDoc{Name: r.name, Doc: r.doc, ParamDocs: docs, Pos: r.pos})
}

// Name returns the name of the record.
func (r *Record) Name() string { return r.name }

func (r *Record) String() string { return r.name }

// Doc returns the doc string of the record.
func (r *Record) Doc() string { return r.doc }

// Position returns the position of the record's declaration, if known.
func (r *Record) Position() syntax.Position { return r.pos }

// Fields returns the fields of the record, including inherited ones,
// in order. The caller must not modify the result.
func (r *Record) Fields() []*RecordField { return r.derived().fields }

// FieldByName returns the named field (which may be inherited), or nil.
func (r *Record) FieldByName(name string) *RecordField { return r.derived().byName[name] }

// Indexable reports whether the record's fields are also its constant
// keys, because it has a Mapping[str, V] supertype.
func (r *Record) Indexable() bool { return r.derived().indexable }

// ConstructorType returns the type of the record's constructor: by
// default, a callable whose keyword-only parameters are the fields
// (other than methods, read-only fields, and those whose names are not
// identifiers), of their assignment types, mandatory if required, and
// whose result is the record. [Record.SetConstructor] overrides it.
func (r *Record) ConstructorType() CallableType { return r.derived().ctor }

// Class returns the type of the value of the record's name, such as a
// predeclared or loaded symbol: a callable (see
// [Record.ConstructorType]) that may also be used as a type.
//
// Unlike most methods, Class does not complete the record, so it
// may be called before the record's fields are added.
func (r *Record) Class() *ClassType { return r.class }

// ExplicitConstructor returns the constructor signature set by
// [Record.SetConstructor], or nil if the constructor is derived from
// the fields.
func (r *Record) ExplicitConstructor() CallableType { return r.init }

// OwnFields returns the fields declared by the record itself, not
// inherited from its supertypes, in order. The caller must not modify
// the result.
func (r *Record) OwnFields() []*RecordField { r.derived(); return r.own }

// ClassFields returns the class fields of the record (see
// [Record.AddClassField]), including inherited ones, in order. The
// caller must not modify the result.
func (r *Record) ClassFields() []*RecordField { return r.derived().classFields }

// OwnClassFields returns the class fields declared by the record
// itself, in order. The caller must not modify the result.
func (r *Record) OwnClassFields() []*RecordField { r.derived(); return r.static }

// ClassFieldByName returns the named class field (which may be
// inherited), or nil.
func (r *Record) ClassFieldByName(name string) *RecordField {
	return r.derived().classByName[name]
}

// DictShape returns the record's dict-shape companion, or nil.
func (r *Record) DictShape() *DictShape { return r.shape }

func (r *Record) Supertypes(ctx Context) []Type { return r.supers }

// Field returns the read type of the named field (or method), or of
// the field of a supertype; or else the read type of the extra fields
// (see [Record.SetExtraFields]), if any; or nil.
func (r *Record) Field(name string, ctx Context) Type {
	if t := r.declaredField(name, ctx); t != nil {
		return t
	}
	read, _ := r.extra()
	return read
}

// declaredField returns the read type of the named field (or method),
// or of the field of a supertype, or nil.
func (r *Record) declaredField(name string, ctx Context) Type {
	if f := r.derived().byName[name]; f != nil {
		return f.Type
	}
	for _, s := range r.supers {
		if _, ok := s.(*Record); ok {
			continue // (inherited already)
		}
		if t := Field(s, name, ctx); t != nil {
			return t
		}
	}
	return nil
}

// isExtra reports whether the named field is an extra field: not
// declared by the record or its supertypes, although the record has
// extra fields.
func (r *Record) isExtra(name string) bool {
	read, _ := r.extra()
	return read != nil && r.declaredField(name, nil) == nil
}

// FieldNames returns the names of the fields that are identifiers.
func (r *Record) FieldNames() []string { return r.derived().idNames }

// SetFieldable reports whether some field may be assigned.
func (r *Record) SetFieldable() bool { return r.derived().settable }

// SetFieldType returns the assignment type of the named field, or nil
// if it is the read type.
func (r *Record) SetFieldType(name string, ctx Context) Type {
	if f := r.derived().byName[name]; f != nil {
		return f.AssignType
	}
	if r.isExtra(name) {
		_, assign := r.extra()
		return assign
	}
	return nil
}

// ReadOnly reports whether the named field cannot be assigned: a
// read-only field or method, or an extra field if the extra fields
// have no assignment type.
func (r *Record) ReadOnly(name string) bool {
	if f := r.derived().byName[name]; f != nil {
		return f.ReadOnly || f.Method
	}
	_, assign := r.extra()
	return assign == nil && r.isExtra(name)
}

// IndexType returns the read type of the field named by a constant
// key, if the record is indexable. An unknown key is an error.
func (r *Record) IndexType(key string, ctx Context) (Type, bool) {
	d := r.derived()
	if !d.indexable {
		return nil, false
	}
	if f := d.byName[key]; f != nil {
		if !f.Method {
			return f.Type, true
		}
		return nil, true
	}
	return d.extraRead, true
}

// SetIndexable reports whether x["f"] = v is permitted for some field.
func (r *Record) SetIndexable() bool {
	d := r.derived()
	return d.indexable && d.settable
}

// SetIndexType returns the assignment type of the field named by a
// constant key, if it differs from its read type.
func (r *Record) SetIndexType(key string, ctx Context) (Type, bool) {
	d := r.derived()
	if f := d.byName[key]; f != nil {
		if f.AssignType != nil && !f.Method {
			return f.AssignType, true
		}
		return nil, false
	}
	if d.extraAssign != nil {
		return d.extraAssign, true
	}
	return nil, false
}

// FieldDoc returns the doc string of the named field, or "".
func (r *Record) FieldDoc(name string) string {
	if f := r.derived().byName[name]; f != nil {
		return f.Doc
	}
	return ""
}

// Required reports whether the named field is required.
func (r *Record) Required(name string) bool {
	f := r.derived().byName[name]
	return f != nil && f.Required
}

// FieldPosition returns the position of the named field's declaration.
func (r *Record) FieldPosition(name string) syntax.Position {
	if f := r.derived().byName[name]; f != nil {
		return f.Pos
	}
	return syntax.Position{}
}

// Apply implements [Constructor]: with no arguments, it returns the
// record; with a string literal argument, the type of that path
// within the record (see [PathType]).
func (r *Record) Apply(args []Term) (Type, error) { return applyPath(r, r.name, args) }

// applyPath implements the Apply method of the constructors of
// records and dict shapes.
func applyPath(t Type, name string, args []Term) (Type, error) {
	switch len(args) {
	case 0:
		return t, nil
	case 1:
		if s, ok := args[0].(StringTerm); ok {
			return PathType(t, s.Value, nil)
		}
		return nil, fmt.Errorf("in application to %s, got %s, expected a string literal path", name, describeTerm(args[0]))
	}
	return nil, fmt.Errorf("%s[] accepts at most 1 argument but got %d", name, len(args))
}

// -- classes --

// A ClassType is the type of the value that names a record or dict
// shape, such as the symbol Probe of the record Probe. Such a value
// is callable (it constructs an instance) and may be used as a type.
// It is printed as type[Probe].
type ClassType struct {
	Base
	of interface {
		Type
		ConstructorType() CallableType
	}
}

var (
	_ HasDoc            = (*ClassType)(nil)
	_ HasPosition       = (*ClassType)(nil)
	_ HasFields         = (*ClassType)(nil)
	_ HasFieldNames     = (*ClassType)(nil)
	_ HasFieldDocs      = (*ClassType)(nil)
	_ HasFieldPositions = (*ClassType)(nil)
)

// InstanceType returns the type of the instances: the record or shape.
func (c *ClassType) InstanceType() Type { return c.of }

// ConstructorType returns the type of the call.
func (c *ClassType) ConstructorType() CallableType { return c.of.ConstructorType() }

func (c *ClassType) String() string { return "type[" + c.of.String() + "]" }
func (c *ClassType) Supertypes(ctx Context) []Type {
	return []Type{c.ConstructorType(), TypeT}
}
func (c *ClassType) Doc() string               { return DocOf(c.of) }
func (c *ClassType) Position() syntax.Position { return PositionOf(c.of) }

// classField returns the named class field of a record's class, or nil.
func (c *ClassType) classField(name string) *RecordField {
	if r, ok := c.of.(*Record); ok {
		return r.ClassFieldByName(name)
	}
	return nil
}

// Field returns the type of the named class field of a record (see
// [Record.AddClassField]), such as a static method, or nil.
func (c *ClassType) Field(name string, ctx Context) Type {
	if f := c.classField(name); f != nil {
		return f.Type
	}
	return nil
}

// FieldNames returns the names of the class fields that are
// identifiers.
func (c *ClassType) FieldNames() []string {
	if r, ok := c.of.(*Record); ok {
		return r.derived().classNames
	}
	return nil
}

// FieldDoc returns the doc string of the named class field, or "".
func (c *ClassType) FieldDoc(name string) string {
	if f := c.classField(name); f != nil {
		if f.Doc != "" {
			return f.Doc
		}
		return DocOf(f.Type)
	}
	return ""
}

// FieldPosition returns the position of the named class field's
// declaration.
func (c *ClassType) FieldPosition(name string) syntax.Position {
	if f := c.classField(name); f != nil {
		return f.Pos
	}
	return syntax.Position{}
}

// IsIdentifier reports whether s is a valid Starlark identifier
// (and not a keyword), and so may be used as a field name in a dot
// expression or a keyword argument.
func IsIdentifier(s string) bool {
	if s == "" || starlarkKeywords[s] {
		return false
	}
	for i, r := range s {
		if !(r == '_' || unicode.IsLetter(r) || i > 0 && unicode.IsDigit(r)) {
			return false
		}
	}
	return utf8.ValidString(s)
}

var starlarkKeywords = map[string]bool{
	"and": true, "break": true, "continue": true, "def": true, "elif": true,
	"else": true, "for": true, "if": true, "in": true, "lambda": true,
	"load": true, "not": true, "or": true, "pass": true, "return": true,
	"while": true,
	// reserved
	"as": true, "assert": true, "async": true, "await": true, "class": true,
	"del": true, "except": true, "finally": true, "from": true, "global": true,
	"import": true, "is": true, "nonlocal": true, "raise": true, "try": true,
	"with": true, "yield": true,
}
