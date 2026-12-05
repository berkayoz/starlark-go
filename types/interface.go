// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

// This file defines the tagging of interface files
// (syntax.FileOptions.InterfaceFile): their class statements, which
// declare records and dict shapes, the functional form of TypedDict,
// aliases (x = y), and the order-independence of their declarations.

import (
	"fmt"
	"maps"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// InterfaceUniverse maps the name of each universal type constructor
// of an interface file to its value: those of [Universe], plus
// TypedDict, Required, and NotRequired, which have meaning only in
// class statements and the functional form of TypedDict, and struct
// ([StructConstructor]), so that interface files may write struct
// types. In an interface file, the universal name struct also has the
// type [StructFunction] as a value, so that the alias struct = struct
// declares the struct function of an environment, which is also the
// type constructor struct.
// Clients must not modify it.
var InterfaceUniverse = func() map[string]Constructor {
	m := maps.Clone(Universe)
	m["struct"] = StructConstructor
	m["TypedDict"] = typedDictMarker
	m["Required"] = requiredMarker
	m["NotRequired"] = notRequiredMarker
	return m
}()

var (
	typedDictMarker   = &marker{"TypedDict"}
	requiredMarker    = &marker{"Required"}
	notRequiredMarker = &marker{"NotRequired"}
)

// A marker is a pseudo-constructor that has meaning only in
// particular places of an interface file.
type marker struct{ name string }

func (m *marker) String() string { return m.name }
func (m *marker) Apply(args []Term) (Type, error) {
	if m == typedDictMarker {
		return nil, fmt.Errorf("TypedDict may be used only as the base of a class, or as TypedDict(name, {...})")
	}
	return nil, fmt.Errorf("%s[] may be used only in the declaration of a field of a class or TypedDict", m.name)
}

// A declState is the state of a declaration of an interface file.
type declState int

const (
	declPending declState = iota
	declInProgress
	declDone
)

// A decl is a declaration of an interface file that may define a type
// constructor (a type alias, class, TypedDict assignment, or alias
// x = y). Such declarations may refer to each other in any order;
// each is tagged on demand, when first needed.
type decl struct {
	stmt   syntax.Stmt // *TypeAliasStmt, *ClassStmt, or *AssignStmt
	state  declState
	record *Record    // for a record class
	shape  *DictShape // for a dict shape class or TypedDict assignment
}

// prepareInterface prepares the tagging of the top-level statements
// of an interface file: it tags its load statements, and creates the
// (empty) record or dict shape of each class, so that they may be
// referred to in any order, and in cycles.
func (tg *tagger) prepareInterface(stmts []syntax.Stmt) {
	tg.iface = true
	tg.decls = make(map[*resolve.Binding]*decl)
	tg.classByCtor = make(map[Constructor]*resolve.Binding)
	for _, stmt := range stmts {
		switch stmt := stmt.(type) {
		case *syntax.LoadStmt:
			tg.load(stmt)
		case *syntax.TypeAliasStmt:
			tg.decls[canonical(binding(stmt.Name))] = &decl{stmt: stmt}
		case *syntax.ClassStmt:
			tg.decls[canonical(binding(stmt.Name))] = &decl{stmt: stmt}
		case *syntax.AssignStmt:
			// x = TypedDict(...), or an alias x = y.
			tg.decls[canonical(binding(stmt.LHS.(*syntax.Ident)))] = &decl{stmt: stmt}
		}
	}
	for _, stmt := range stmts {
		var (
			id  *syntax.Ident
			pos syntax.Position
			typ interface {
				Constructor
				Class() *ClassType
			}
		)
		switch stmt := stmt.(type) {
		case *syntax.ClassStmt:
			id, pos = stmt.Name, stmt.Class
			d := tg.decls[canonical(binding(id))]
			if tg.isShapeClass(stmt, map[*resolve.Binding]bool{}) {
				d.shape = NewDictShape(id.Name).SetPosition(id.NamePos)
				typ = d.shape
			} else {
				d.record = NewRecord(id.Name).SetPosition(id.NamePos)
				typ = d.record
			}
		case *syntax.AssignStmt:
			if !isTypedDictCall(stmt.RHS) {
				continue
			}
			id, pos = stmt.LHS.(*syntax.Ident), syntax.Start(stmt)
			d := tg.decls[canonical(binding(id))]
			d.shape = NewDictShape(id.Name).SetPosition(id.NamePos)
			typ = d.shape
		default:
			continue
		}
		tg.setIdentType(pos, id, typ.Class(), false)
		tg.setConstructor(pos, id, typ)
		tg.classByCtor[typ] = canonical(binding(id))
	}
}

func isTypedDictCall(e syntax.Expr) bool {
	if call, ok := e.(*syntax.CallExpr); ok {
		id, ok := call.Fn.(*syntax.Ident)
		return ok && id.Name == "TypedDict"
	}
	return false
}

// isUniversal reports whether id refers to the named universal symbol.
func isUniversal(id *syntax.Ident, name string) bool {
	return id.Name == name && canonical(binding(id)).Scope == resolve.Universal
}

// isShapeClass reports whether a class statement declares a dict
// shape: whether it has the base TypedDict, or another dict shape, or
// the keyword total.
func (tg *tagger) isShapeClass(class *syntax.ClassStmt, visiting map[*resolve.Binding]bool) bool {
	for _, base := range class.Bases {
		if kw, ok := base.(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
			switch kw.X.(*syntax.Ident).Name {
			case "total", "extra_items", "closed":
				return true
			}
			continue
		}
		if id, ok := base.(*syntax.Ident); ok && tg.isShapeName(id, visiting) {
			return true
		}
	}
	return false
}

// isShapeName reports whether the identifier, a base of a class,
// denotes a dict shape (or TypedDict).
func (tg *tagger) isShapeName(id *syntax.Ident, visiting map[*resolve.Binding]bool) bool {
	if isUniversal(id, "TypedDict") {
		return true
	}
	b := canonical(binding(id))
	if d := tg.decls[b]; d != nil {
		if visiting[b] {
			return false
		}
		visiting[b] = true
		switch stmt := d.stmt.(type) {
		case *syntax.ClassStmt:
			return tg.isShapeClass(stmt, visiting)
		case *syntax.AssignStmt:
			if isTypedDictCall(stmt.RHS) {
				return true
			}
			return tg.isShapeName(stmt.RHS.(*syntax.Ident), visiting) // alias x = y
		}
		return false
	}
	// A loaded or predeclared dict shape?
	var c Constructor
	switch b.Scope {
	case resolve.Predeclared, resolve.Universal:
		c = tg.module.TypeConstructor(b.Scope, id.Name)
	default:
		c = tg.table.Constructor(b)
	}
	if c != nil {
		if t, err := c.Apply(nil); err == nil {
			_, ok := t.(*DictShape)
			return ok
		}
	}
	return false
}

// declare tags the declaration, if it has not been tagged already.
func (tg *tagger) declare(d *decl) {
	if d.state != declPending {
		return
	}
	d.state = declInProgress
	// A declaration may be tagged on demand while tagging a def.
	saved := tg.funcs
	tg.funcs = []*resolve.Function{nil}
	switch stmt := d.stmt.(type) {
	case *syntax.TypeAliasStmt:
		tg.typeAlias(stmt)
	case *syntax.ClassStmt:
		if d.record != nil {
			tg.recordClass(stmt, d.record)
		} else {
			tg.shapeClass(stmt, d.shape)
		}
	case *syntax.AssignStmt:
		if d.shape != nil {
			tg.typedDictCall(stmt, d.shape)
		} else {
			tg.aliasAssign(stmt)
		}
	}
	tg.funcs = saved
	d.state = declDone
}

// completeClass ensures that the class whose type constructor is
// ctor, if it is declared by this interface file, has been tagged,
// before it is used in a way that requires its fields, such as a path
// type. It reports an error and returns false if the class is being
// tagged.
func (tg *tagger) completeClass(pos syntax.Position, ctor Constructor) bool {
	b, ok := tg.classByCtor[ctor]
	if !ok {
		return true
	}
	d := tg.decls[b]
	if d.state == declInProgress {
		tg.errorf(pos, "class '%s' cannot be used here, within its own declaration", ctor)
		return false
	}
	tg.declare(d)
	return true
}

// splitDocstring returns the docstring at the start of a body, if
// any, and the rest of the body.
func splitDocstring(body []syntax.Stmt) (string, []syntax.Stmt) {
	if len(body) > 0 {
		if doc, ok := syntax.Docstring(body[0]); ok {
			return CleanDocstring(doc), body[1:]
		}
	}
	return "", body
}

// docAfter returns the docstring that follows the ith statement of a
// body, if any.
func docAfter(body []syntax.Stmt, i int) string {
	if i+1 < len(body) {
		doc, _ := syntax.Docstring(body[i+1])
		return CleanDocstring(doc)
	}
	return ""
}

// CleanDocstring returns a docstring without its indentation, as
// Python's inspect.cleandoc does (see PEP 257): it removes leading
// whitespace from the first line, the common indentation of the
// other lines, trailing whitespace from each line, and leading and
// trailing blank lines.
func CleanDocstring(doc string) string {
	if !strings.Contains(doc, "\n") {
		return strings.TrimSpace(doc)
	}
	lines := strings.Split(strings.ReplaceAll(doc, "\t", "        "), "\n")
	indent := -1
	for _, line := range lines[1:] {
		if trimmed := strings.TrimLeft(line, " "); trimmed != "" {
			if n := len(line) - len(trimmed); indent < 0 || n < indent {
				indent = n
			}
		}
	}
	lines[0] = strings.TrimSpace(lines[0])
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " ")
		if len(line) >= indent && indent > 0 {
			line = line[indent:]
		} else if indent > 0 {
			line = strings.TrimLeft(line, " ")
		}
		lines[i] = line
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// fieldType returns the type of a field annotation of a class or
// TypedDict, unwrapping Required[T] or NotRequired[T]. It returns
// +1 for Required, -1 for NotRequired, 0 otherwise.
func (tg *tagger) fieldType(e syntax.Expr) (Type, int) {
	if app, ok := e.(*syntax.TypeApplyExpr); ok {
		for _, q := range []struct {
			name string
			req  int
		}{{"Required", +1}, {"NotRequired", -1}} {
			if isUniversal(app.Fn, q.name) {
				if len(app.Args) != 1 {
					tg.errorf(app.Lbrack, "%s[] accepts exactly 1 argument but got %d", q.name, len(app.Args))
					return Any, q.req
				}
				return tg.typ(app.Args[0]), q.req
			}
		}
	}
	return tg.typ(e), 0
}

// documentDef returns the documented type of a def statement (or a
// method), whose type is c.
func documentDef(def *syntax.DefStmt, name string, c CallableType) *DocumentedCallable {
	doc, _ := splitDocstring(def.Body)
	return Document(c, CallableDoc{
		Name:      name,
		Doc:       doc,
		ParamDocs: DocstringParams(doc),
		Pos:       def.Name.NamePos,
	})
}

// methodType returns the type of a method: that of its def statement
// without the first parameter, self (or, for a class method, cls).
// For a static method (self == ""), it is the type of the def
// statement.
func (tg *tagger) methodType(def *syntax.DefStmt, self string) CallableType {
	fn := def.Function.(*resolve.Function)
	c, annots := tg.funcType(def, fn)
	tg.funcs = append(tg.funcs, fn)
	tg.params(def.Params, annots)
	tg.funcs = tg.funcs[:len(tg.funcs)-1]
	if self == "" {
		return c
	}
	if len(def.Params) == 0 {
		tg.errorf(def.Lparen, "method '%s' must have a '%s' parameter", def.Name.Name, self)
		return c
	}
	if _, ok := def.Params[0].(*syntax.Ident); !ok || c.NumPositionalParams() == 0 {
		tg.errorf(syntax.Start(def.Params[0]), "the first parameter of method '%s' must be '%s'", def.Name.Name, self)
		return c
	}
	if def.ParamType(0) != nil {
		tg.errorf(syntax.Start(def.ParamTypes[0]), "the '%s' parameter of method '%s' must not have a type annotation", self, def.Name.Name)
	}
	n := c.NumNonResidualParams()
	names := c.ParamNames()[1:]
	types := make([]Type, n-1)
	mandatory := make([]bool, n-1)
	for i := 1; i < n; i++ {
		types[i-1] = c.ParamType(i)
		mandatory[i-1] = c.IsMandatory(i)
	}
	return NewCallable(names, types, max(0, c.NumPositionalOnlyParams()-1), c.NumPositionalParams()-1,
		mandatory, c.VarargsType(), c.KwargsType(), c.ResultType())
}

// recordClass tags a class statement that declares a record.
func (tg *tagger) recordClass(class *syntax.ClassStmt, r *Record) {
	doc, body := splitDocstring(class.Body)
	r.SetDoc(doc)

	var supers []Type
	for _, base := range class.Bases {
		if kw, ok := base.(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
			tg.errorf(kw.X.(*syntax.Ident).NamePos, "unexpected keyword '%s' in record class '%s'", kw.X.(*syntax.Ident).Name, r.Name())
			continue
		}
		t := tg.typ(base)
		if _, ok := t.(*DictShape); ok {
			tg.errorf(syntax.Start(base), "record class '%s' cannot have a dict shape (%s) as a base", r.Name(), t)
			continue
		}
		if t != Any {
			supers = append(supers, t)
		}
	}
	r.SetSupertypes(supers...)

	var (
		fields     []*RecordField
		byName     = make(map[string]*RecordField)
		properties = make(map[string]bool) // properties without setters
		setters    = make(map[string]bool) // properties with setters
		getters    = make(map[string]bool) // keys with __getitem__ but not __setitem__
	)
	var (
		classFields []*RecordField // static and class methods
		classByName = make(map[string]bool)
		extra       extraFields // from __getattr__ and __setattr__
		ops         []RecordOperator
	)
	add := func(pos syntax.Position, f *RecordField) {
		if byName[f.Name] != nil || classByName[f.Name] {
			tg.errorf(pos, "duplicate field '%s' in class '%s'", f.Name, r.Name())
			return
		}
		byName[f.Name] = f
		fields = append(fields, f)
	}
	for i, member := range body {
		switch member := member.(type) {
		case *syntax.VarStmt:
			t, req := tg.fieldType(member.Type)
			add(member.Name.NamePos, &RecordField{
				Name:     member.Name.Name,
				Type:     t,
				Doc:      docAfter(body, i),
				Required: req > 0,
				Pos:      member.Name.NamePos,
			})

		case *syntax.DefStmt:
			name := member.Name.Name
			kind, target := decoratorKind(member)
			self := "self"
			switch kind {
			case "staticmethod":
				self = ""
			case "classmethod":
				self = "cls"
			}
			c := tg.methodType(member, self)
			mdoc, _ := splitDocstring(member.Body)
			switch kind {
			case "staticmethod", "classmethod":
				// A member of the class value, such as Garden.type.
				if byName[name] != nil || classByName[name] {
					tg.errorf(member.Name.NamePos, "duplicate field '%s' in class '%s'", name, r.Name())
					continue
				}
				classByName[name] = true
				classFields = append(classFields, &RecordField{
					Name: name,
					Type: documentDef(member, name, c),
					Doc:  mdoc,
					Pos:  member.Name.NamePos,
				})

			case "property":
				if c.NumNonResidualParams() > 0 || c.VarargsType() != nil || c.KwargsType() != nil {
					tg.errorf(member.Lparen, "property '%s' must have only the parameter 'self'", name)
				}
				t, req := Any, 0
				if member.ResultType != nil {
					t, req = tg.fieldType(member.ResultType)
				}
				add(member.Name.NamePos, &RecordField{
					Name:     name,
					Type:     t,
					Doc:      mdoc,
					Required: req > 0,
					ReadOnly: true,
					Pos:      member.Name.NamePos,
				})
				properties[name] = true

			case "setter":
				if target != name {
					tg.errorf(member.Name.NamePos, "setter of property '%s' must be named '%s'", target, target)
					continue
				}
				if !properties[name] {
					if setters[name] {
						tg.errorf(member.Name.NamePos, "property '%s' already has a setter", name)
					} else {
						tg.errorf(member.Name.NamePos, "setter of '%s' must follow its @property", name)
					}
					continue
				}
				if c.NumNonResidualParams() != 1 || c.VarargsType() != nil || c.KwargsType() != nil {
					tg.errorf(member.Lparen, "setter '%s' must have exactly the parameters 'self' and a value", name)
					continue
				}
				f := byName[name]
				f.ReadOnly = false
				if t := c.ParamType(0); t != f.Type {
					f.AssignType = t
				}
				delete(properties, name)
				setters[name] = true

			case "overload":
				if _, ok := OperatorMethod(name); ok {
					tg.operatorMethod(member, c, r, &ops)
					continue
				}
				// A field whose name is not an identifier:
				//   @overload
				//   def __getitem__(self, key: Literal["a-b"]) -> T: ...
				//   @overload
				//   def __setitem__(self, key: Literal["a-b"], value: U) -> None: ...
				nparams := map[string]int{"__getitem__": 1, "__setitem__": 2}[name]
				if nparams == 0 {
					tg.errorf(member.Name.NamePos, "@overload is permitted only on __getitem__, __setitem__, and operator methods")
					continue
				}
				var key *LiteralType
				if c.NumNonResidualParams() == nparams && c.VarargsType() == nil && c.KwargsType() == nil {
					key, _ = c.ParamType(0).(*LiteralType)
				}
				if key == nil {
					tg.errorf(member.Lparen, "%s must have the parameters (self, key: Literal[\"name\"]%s)",
						name, map[string]string{"__getitem__": "", "__setitem__": ", value: T"}[name])
					continue
				}
				if name == "__getitem__" {
					t, req := Any, 0
					if member.ResultType != nil {
						t, req = tg.fieldType(member.ResultType)
					}
					add(member.Name.NamePos, &RecordField{
						Name:     key.Value(),
						Type:     t,
						Doc:      mdoc,
						Required: req > 0,
						ReadOnly: true,
						Pos:      member.Name.NamePos,
					})
					getters[key.Value()] = true
					continue
				}
				if !getters[key.Value()] {
					tg.errorf(member.Name.NamePos, "__setitem__ of key %s must follow its __getitem__", syntax.Quote(key.Value(), false))
					continue
				}
				f := byName[key.Value()]
				f.ReadOnly = false
				if t := c.ParamType(1); t != f.Type {
					f.AssignType = t
				}
				delete(getters, key.Value())

			default:
				if _, ok := OperatorMethod(name); ok {
					tg.operatorMethod(member, c, r, &ops)
					continue
				}
				if name == "__eq__" || name == "__ne__" {
					tg.errorf(member.Name.NamePos, "%s may not be declared: equality is always permitted", name)
					continue
				}
				if name == "__getattr__" || name == "__setattr__" {
					tg.extraFieldMethod(member, c, r, &extra)
					continue
				}
				if name == "__init__" {
					ctor := c.WithResultType(r)
					r.SetConstructor(Document(ctor, CallableDoc{
						Name:      r.Name(),
						Doc:       mdoc,
						ParamDocs: DocstringParams(mdoc),
						Pos:       member.Name.NamePos,
					}))
					continue
				}
				add(member.Name.NamePos, &RecordField{
					Name:   name,
					Type:   documentDef(member, name, c),
					Doc:    mdoc,
					Method: true,
					Pos:    member.Name.NamePos,
				})
			}
		}
	}
	for _, f := range fields {
		r.AddField(*f)
	}
	for _, f := range classFields {
		r.AddClassField(*f)
	}
	if extra.read != nil {
		r.SetExtraFields(extra.read, extra.assign)
	}
	for _, o := range ops {
		if o.Unary() {
			r.AddUnaryOperator(o.Op, o.Result)
		} else {
			r.AddOperator(o.Op, o.Other, o.Result, o.Reflected)
		}
	}
}

// operatorMethod tags an operator method of a record class, such as
//
//	def __add__(self, other: Quantity) -> Quantity: ...
//	def __neg__(self) -> Quantity: ...
//
// which declares an operator of the record (see [Record.AddOperator]),
// not a field. Several declarations of the same method, typically
// with @overload, declare operators for several operand types.
func (tg *tagger) operatorMethod(def *syntax.DefStmt, c CallableType, r *Record, ops *[]RecordOperator) {
	name := def.Name.Name
	o, _ := OperatorMethod(name)
	nparams := 1
	if o.Unary() {
		nparams = 0
	}
	if c.NumNonResidualParams() != nparams || c.VarargsType() != nil || c.KwargsType() != nil {
		want := "(self, other: T)"
		if nparams == 0 {
			want = "(self)"
		}
		tg.errorf(def.Lparen, "operator method %s must have the parameters %s", name, want)
		return
	}
	if def.ResultType == nil {
		tg.errorf(def.Rparen, "operator method %s must declare its result type", name)
		return
	}
	if nparams == 1 {
		o.Other = c.ParamType(0)
	}
	o.Result = c.ResultType()
	*ops = append(*ops, o)
}

// extraFields holds the types declared by the __getattr__ and
// __setattr__ methods of a record class.
type extraFields struct {
	read, assign Type
	getattr      bool
	setattr      bool
}

// extraFieldMethod tags a __getattr__ or __setattr__ method of a
// record class, which declare the types of the fields the class does
// not declare (see [Record.SetExtraFields]), as in Python stubs:
//
//	def __getattr__(self, name: str) -> T: ...
//	def __setattr__(self, name: str, value: U) -> None: ...
func (tg *tagger) extraFieldMethod(def *syntax.DefStmt, c CallableType, r *Record, extra *extraFields) {
	name := def.Name.Name
	if len(def.Decorators) > 0 {
		tg.errorf(def.Decorators[0].At, "%s may not have decorators", name)
		return
	}
	nparams := 1
	if name == "__setattr__" {
		nparams = 2
	}
	if c.NumNonResidualParams() != nparams || c.VarargsType() != nil || c.KwargsType() != nil ||
		!AssignableFrom(c.ParamType(0), Str, nil) {
		want := "(self, name: str)"
		if nparams == 2 {
			want = "(self, name: str, value: T)"
		}
		tg.errorf(def.Lparen, "%s must have the parameters %s", name, want)
		return
	}
	switch name {
	case "__getattr__":
		if extra.getattr {
			tg.errorf(def.Name.NamePos, "duplicate __getattr__ in class '%s'", r.Name())
			return
		}
		extra.getattr = true
		extra.read = Any
		if def.ResultType != nil {
			extra.read = c.ResultType()
		}
	case "__setattr__":
		if !extra.getattr {
			tg.errorf(def.Name.NamePos, "__setattr__ must follow __getattr__ in class '%s'", r.Name())
			return
		}
		if extra.setattr {
			tg.errorf(def.Name.NamePos, "duplicate __setattr__ in class '%s'", r.Name())
			return
		}
		extra.setattr = true
		extra.assign = c.ParamType(1)
	}
}

// decoratorKind returns the kind of the decorators of a method:
// "property", "overload", "staticmethod", "classmethod", or "setter"
// (and the name of its property), or "".
func decoratorKind(def *syntax.DefStmt) (kind, target string) {
	for _, d := range def.Decorators {
		switch x := d.X.(type) {
		case *syntax.Ident:
			switch x.Name {
			case "property", "overload", "staticmethod", "classmethod":
				return x.Name, ""
			}
		case *syntax.DotExpr:
			if id, ok := x.X.(*syntax.Ident); ok && x.Name.Name == "setter" {
				return "setter", id.Name
			}
		}
	}
	return "", ""
}

// shapeClass tags a class statement that declares a dict shape.
func (tg *tagger) shapeClass(class *syntax.ClassStmt, s *DictShape) {
	doc, body := splitDocstring(class.Body)
	s.SetDoc(doc)

	total := true
	var opts shapeOptions
	inherited := make(map[string]bool)
	for _, base := range class.Bases {
		if kw, ok := base.(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
			total = tg.shapeKeyword(kw, total, &opts)
			continue
		}
		if id, ok := base.(*syntax.Ident); ok && isUniversal(id, "TypedDict") {
			continue
		}
		var t Type
		if id, ok := base.(*syntax.Ident); ok {
			c := tg.resolveConstructor(id)
			if c == nil || !tg.completeClass(id.NamePos, c) {
				continue
			}
			var err error
			if t, err = c.Apply(nil); err != nil {
				tg.errorf(id.NamePos, "%v", err)
				continue
			}
		} else {
			t = tg.typ(base)
		}
		super, ok := t.(*DictShape)
		if !ok {
			if t != Any {
				tg.errorf(syntax.Start(base), "a TypedDict class may have only TypedDict and dict shapes as bases, not %s", t)
			}
			continue
		}
		for _, k := range super.Keys() {
			if !inherited[k.Name] {
				inherited[k.Name] = true
				s.AddKey(*k)
			}
		}
		if e := super.ExtraItems(); e != nil && opts.inherited == nil {
			opts.inherited = e
		}
	}
	tg.setExtraItems(s, &opts)

	seen := make(map[string]bool)
	for i, member := range body {
		switch member := member.(type) {
		case *syntax.VarStmt:
			name := member.Name.Name
			if inherited[name] || seen[name] {
				tg.errorf(member.Name.NamePos, "duplicate key '%s' in TypedDict '%s'", name, s.Name())
				continue
			}
			seen[name] = true
			t, req := tg.fieldType(member.Type)
			s.AddKey(ShapeKey{
				Name:     name,
				Type:     t,
				Required: req > 0 || req == 0 && total,
				Doc:      docAfter(body, i),
				Pos:      member.Name.NamePos,
			})
		case *syntax.DefStmt:
			tg.errorf(member.Def, "a TypedDict class cannot have methods")
		}
	}
}

// shapeOptions holds the keyword arguments extra_items and closed of
// a TypedDict class or call (PEP 728), and the extra items inherited
// from its bases.
type shapeOptions struct {
	extra     Type // from extra_items=T
	closed    bool // closed=True
	closedSet bool
	pos       syntax.Position // of extra_items or closed
	inherited Type
}

// shapeKeyword handles a keyword argument of a TypedDict class or
// call: total=True or total=False, whose value it returns (or dflt),
// and extra_items=T and closed=True or closed=False (PEP 728), which
// it records in opts.
func (tg *tagger) shapeKeyword(kw *syntax.BinaryExpr, dflt bool, opts *shapeOptions) bool {
	name := kw.X.(*syntax.Ident)
	boolValue := func() (bool, bool) {
		if v, ok := kw.Y.(*syntax.Ident); ok && (isUniversal(v, "True") || isUniversal(v, "False")) {
			return v.Name == "True", true
		}
		tg.errorf(syntax.Start(kw.Y), "the value of %s must be True or False", name.Name)
		return false, false
	}
	switch name.Name {
	case "total":
		if v, ok := boolValue(); ok {
			return v
		}
	case "extra_items":
		opts.extra, opts.pos = tg.typ(kw.Y), name.NamePos
	case "closed":
		if v, ok := boolValue(); ok {
			opts.closed, opts.closedSet, opts.pos = v, true, name.NamePos
		}
	default:
		tg.errorf(name.NamePos, "unexpected keyword '%s' (want total, extra_items, or closed)", name.Name)
	}
	return dflt
}

// setExtraItems sets the extra items of a dict shape from its options.
func (tg *tagger) setExtraItems(s *DictShape, opts *shapeOptions) {
	extra := opts.extra
	switch {
	case opts.extra != nil && opts.closedSet:
		tg.errorf(opts.pos, "TypedDict '%s' cannot have both extra_items and closed", s.Name())
		return
	case opts.closed:
		extra = Never
	case opts.closedSet: // closed=False
		extra = nil
		if opts.inherited != nil {
			tg.errorf(opts.pos, "TypedDict '%s' cannot reopen its base, which has extra items", s.Name())
			return
		}
	case extra == nil:
		extra = opts.inherited
	}
	if opts.inherited != nil && extra != nil && extra != opts.inherited {
		tg.errorf(opts.pos, "the extra items of TypedDict '%s' must have the type of those of its base, %s", s.Name(), opts.inherited)
		return
	}
	if extra != nil {
		s.SetExtraItems(extra)
	}
}

// typedDictCall tags the functional form of a dict shape:
//
//	Name = TypedDict("Name", {"key": type, ...}, total=False)
func (tg *tagger) typedDictCall(assign *syntax.AssignStmt, s *DictShape) {
	call := assign.RHS.(*syntax.CallExpr)
	name := assign.LHS.(*syntax.Ident).Name
	s.SetDoc(tg.docAfter[assign])
	var (
		total   = true
		opts    shapeOptions
		fields  *syntax.DictExpr
		nameArg bool
		bad     bool
	)
	for i, arg := range call.Args {
		switch arg := arg.(type) {
		case *syntax.BinaryExpr:
			if arg.Op == syntax.EQ {
				total = tg.shapeKeyword(arg, total, &opts)
				continue
			}
		case *syntax.Literal:
			if i == 0 && arg.Token == syntax.STRING {
				nameArg = true
				if v := arg.Value.(string); v != name {
					tg.errorf(arg.TokenPos, "the name of TypedDict %s must match the name of its variable, '%s'", arg.Raw, name)
				}
				continue
			}
		case *syntax.DictExpr:
			if i == 1 {
				fields = arg
				continue
			}
		}
		tg.errorf(syntax.Start(arg), "unexpected argument to TypedDict")
		bad = true
	}
	if bad {
		return
	}
	if !nameArg || fields == nil {
		tg.errorf(call.Lparen, `TypedDict requires the arguments ("%s", {"key": type, ...})`, name)
		return
	}
	seen := make(map[string]bool)
	for _, entry := range fields.List {
		entry := entry.(*syntax.DictEntry)
		lit := entry.Key.(*syntax.Literal) // the parser ensures this
		key := lit.Value.(string)
		if seen[key] {
			tg.errorf(lit.TokenPos, "duplicate key %s in TypedDict '%s'", lit.Raw, name)
			continue
		}
		seen[key] = true
		t, req := tg.fieldType(entry.Value)
		s.AddKey(ShapeKey{
			Name:     key,
			Type:     t,
			Required: req > 0 || req == 0 && total,
			Pos:      lit.TokenPos,
		})
	}
	tg.setExtraItems(s, &opts)
}

// aliasAssign tags an alias in an interface file, x = y, which gives
// x the type and the type constructor (if any) of y. It is how an
// interface file re-exports a loaded symbol:
//
//	load("other.stari", _Probe = "Probe")
//	Probe = _Probe
func (tg *tagger) aliasAssign(assign *syntax.AssignStmt) {
	lhs := assign.LHS.(*syntax.Ident)
	rhs := assign.RHS.(*syntax.Ident)
	b := canonical(binding(rhs))
	if b == canonical(binding(lhs)) && InterfaceUniverse[rhs.Name] != nil {
		// x = x, for a universal name x, re-exports the universal
		// name, as in Python, where the right operand of x = x at
		// top level is the built-in until x is assigned. This is how
		// an environment declares the struct function:
		// struct = struct.
		b = &resolve.Binding{Scope: resolve.Universal}
	} else if d := tg.decls[b]; d != nil {
		if d.state == declInProgress {
			tg.errorf(rhs.NamePos, "'%s' refers to itself", rhs.Name)
			return
		}
		tg.declare(d)
	}
	var (
		t Type
		c Constructor
	)
	switch b.Scope {
	case resolve.Predeclared:
		t, c = tg.module.PredeclaredType(rhs.Name), tg.module.TypeConstructor(b.Scope, rhs.Name)
	case resolve.Universal:
		t, c = tg.module.UniversalType(rhs.Name), tg.module.TypeConstructor(b.Scope, rhs.Name)
	case resolve.Undefined:
		return
	default:
		t, c = tg.table.BindingType(b), tg.table.Constructor(b)
	}
	if t != nil {
		tg.setIdentType(lhs.NamePos, lhs, t, false)
	}
	if c != nil {
		if _, ok := c.(*marker); ok {
			tg.errorf(rhs.NamePos, "%s cannot be aliased", rhs.Name)
			return
		}
		tg.setConstructor(lhs.NamePos, lhs, c)
	}
}

// DocstringParams returns the descriptions of the parameters in a
// docstring that follows the Google style, as Bazel does:
//
//	Args:
//	    name: description,
//	        continued.
//	    *args: description.
//
// The section header may also be "Arguments:", "Parameters:" or
// "Keyword Args:". The names of *args and **kwargs are given without
// stars. A type in parentheses after the name, "name (int): ...", is
// ignored.
func DocstringParams(doc string) map[string]string {
	if doc == "" {
		return nil
	}
	var (
		params  map[string]string
		in      bool   // within an Args section
		indent  = -1   // indentation of the parameter lines
		current string // the parameter being described
	)
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		lineIndent := len(line) - len(strings.TrimLeft(line, " \t"))
		switch trimmed {
		case "Args:", "Arguments:", "Parameters:", "Keyword Args:", "Keyword Arguments:":
			in, indent, current = true, -1, ""
			continue
		}
		if !in {
			continue
		}
		if trimmed == "" {
			current = ""
			continue
		}
		if indent < 0 {
			indent = lineIndent
		}
		if lineIndent < indent {
			in = false // end of section
			continue
		}
		if lineIndent == indent {
			name, desc, ok := strings.Cut(trimmed, ":")
			if !ok {
				current = ""
				continue
			}
			if i := strings.IndexByte(name, '('); i > 0 {
				name = name[:i]
			}
			name = strings.TrimLeft(strings.TrimSpace(name), "*")
			if !IsIdentifier(name) {
				current = ""
				continue
			}
			if params == nil {
				params = make(map[string]string)
			}
			params[name] = strings.TrimSpace(desc)
			current = name
		} else if current != "" {
			if params[current] != "" {
				params[current] += " "
			}
			params[current] += trimmed
		}
	}
	return params
}
