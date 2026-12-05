// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// open returns the analysis of the file of a URI, and its mapper.
func (s *server) open(snap *snapshot, uri protocol.DocumentURI) (*analysis, *mapper, error) {
	name := uriToPath(uri)
	if name == "" {
		return nil, nil, fmt.Errorf("not a file URI: %s", uri)
	}
	a, err := snap.analyze(name)
	if err != nil {
		return nil, nil, err
	}
	return a, newMapper(a.content, s.utf8()), nil
}

func (s *server) hover(ctx context.Context, snap *snapshot, p *protocol.HoverParams) (any, error) {
	a, m, err := s.open(snap, p.TextDocument.URI)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	t := a.targetAt(pos)
	md := a.hoverText(t)
	if md == "" {
		return nil, nil
	}
	r := m.rangeOfLoc(t.loc)
	return &protocol.Hover{
		Contents: protocol.Or_MarkupContent_string_MarkedStringWithLanguage_MarkedStringArr{Value: markup(s.capabilities().markdown, md)},
		Range:    &r,
	}, nil
}

// hoverText returns the Markdown hover text of a target.
func (a *analysis) hoverText(t *target) string {
	var md markdown
	switch t.kind {
	case tName:
		a.describeName(&md, t.id, t.path)

	case tField:
		f, ok := fieldOf(t.obj, t.name)
		if !ok {
			if typ := a.typeOf(innermostExprOf(t.path)); typ != nil {
				md.code(fmt.Sprintf("(attribute) %s: %s", t.name, typeString(a.pr(), typ)))
			}
			break
		}
		describeField(a.pr(), &md, t.obj, f, t.write, "field")

	case tKey:
		f, ok := keyOf(t.obj, t.name)
		if !ok {
			break
		}
		// A key of a dict literal is always written.
		write := t.write
		if _, ok := parentOf(t.path, len(t.path)-1).(*syntax.DictEntry); ok {
			write = true
		}
		describeField(a.pr(), &md, t.obj, f, write, "key")

	case tKwarg:
		callee := a.typeOf(t.call.Fn)
		c := callableOf(callee)
		if c == nil {
			break
		}
		i := paramIndex(c, t.name)
		if i < 0 {
			break
		}
		typ := c.ParamType(i)
		s := fmt.Sprintf("(parameter) %s: %s", t.name, typeString(a.pr(), typ))
		if c.IsMandatory(i) {
			s += " (required)"
		}
		md.code(s)
		doc := a.callParamDoc(t.call, callee, c, t.name)
		md.text(docText(doc))
		md.text(typeLinks(typ))

	case tLabel:
		res := a.loadResult(t.load)
		if res == nil {
			break
		}
		if res.Err != nil && res.Module == nil {
			md.text(res.Err.Error())
			break
		}
		md.code(fmt.Sprintf("module %q", t.name))
		md.text(link(filepath.Base(res.Path), syntax.MakePosition(&res.Path, 1, 1)))
		if res.Module != nil {
			md.text(docText(res.Module.Doc))
		}

	case tLoadName:
		res := a.loadResult(t.load)
		if res == nil || res.Module == nil {
			break
		}
		from := t.name
		if t.id != nil && t.id.Name != from {
			// load("m", "y"): t.name is the loaded name
		}
		a.describeExport(&md, res.Module, from)

	case tTypePath:
		a.describeTypeArg(&md, t)

	case tClassMember:
		a.describeClassMember(&md, t)
	}
	return md.String()
}

// innermostExprOf returns the innermost expression of a path, or nil.
func innermostExprOf(path []syntax.Node) syntax.Expr {
	for i := len(path) - 1; i >= 0; i-- {
		if e, ok := path[i].(syntax.Expr); ok {
			if _, ok := e.(*syntax.Ident); ok && i > 0 {
				if d, ok := path[i-1].(*syntax.DotExpr); ok && d.Name == e {
					return d
				}
			}
			return e
		}
	}
	return nil
}

// describeField describes a field or key.
func describeField(p *types.Printer, md *markdown, obj types.Type, f fieldInfo, write bool, what string) {
	owner := ""
	for _, m := range members(obj) {
		if n := typeName(m); n != "" {
			if _, ok := fieldOf1(m, f.name); ok {
				owner = n
				break
			}
		}
	}
	name := f.name
	if !types.IsIdentifier(name) || what == "key" {
		name = syntax.Quote(name, false)
	}
	if owner != "" {
		if what == "key" {
			name = owner + "[" + name + "]"
		} else {
			name = owner + "." + name
		}
	}
	shown := f.read
	if write && f.assign != nil {
		shown = f.assign
	}
	if f.method {
		if c, ok := f.read.(types.CallableType); ok {
			md.code("(method) " + signature(p, name, c))
		} else {
			md.code(fmt.Sprintf("(method) %s: %s", name, typeString(p, f.read)))
		}
	} else {
		s := fmt.Sprintf("(%s) %s: %s", what, name, typeString(p, shown))
		if f.required {
			s += " (required)"
		}
		md.code(s)
	}
	if !write && f.assign != nil && !types.ConsistentEquals(f.assign, f.read, typeCtx) {
		md.text(fmt.Sprintf("Accepts `%s` on assignment.", typeString(p, f.assign)))
	}
	md.text(docText(f.doc))
	md.text(typeLinks(shown))
}

// paramIndex returns the index of the named non-residual parameter.
func paramIndex(c types.CallableType, name string) int {
	for i, n := range c.ParamNames() {
		if n == name && i < c.NumNonResidualParams() {
			return i
		}
	}
	return -1
}

// paramDoc returns the doc of a parameter of a callable (or the
// field doc of a record's constructor).
func paramDoc(callee types.Type, c types.CallableType, name string) string {
	if pd, ok := c.(types.HasParamDocs); ok {
		if d := pd.ParamDoc(name); d != "" {
			return d
		}
	}
	if pd, ok := callee.(types.HasParamDocs); ok {
		if d := pd.ParamDoc(name); d != "" {
			return d
		}
	}
	if cl, ok := callee.(*types.ClassType); ok {
		if f, ok := fieldOf(cl.InstanceType(), name); ok {
			return f.doc
		}
	}
	return ""
}

// loadResult returns the result of a load statement of the file.
func (a *analysis) loadResult(load *syntax.LoadStmt) *iface.LoadResult {
	if a.mod == nil {
		return nil
	}
	for _, res := range a.mod.Loads {
		if res.Stmt == load {
			return res
		}
	}
	return nil
}

// describeName describes an identifier.
func (a *analysis) describeName(md *markdown, id *syntax.Ident, path []syntax.Node) {
	b := canonical(bindingOf(id))
	if b == nil || b.Scope == resolve.Undefined {
		return
	}
	// A type name? (A name that is also a function, such as the
	// struct function, which is the type constructor struct too, is
	// described as a type only within a type expression.)
	if ctor := a.constructorOf(id); ctor != nil && (typeExprOf(path) != nil || isTypeDecl(a, id) && !isFunctionValue(a.typeOf(id))) {
		describeConstructor(a.pr(), md, id.Name, ctor)
		return
	}
	dm, did := a.bindingDecl(id, true)
	typ := a.typeOf(id)
	if t := a.identType(id); typ == nil || t != nil && b.Scope != resolve.Local && b.Scope != resolve.Cell {
		if t != nil {
			typ = t
		}
	}
	// Function declared by a def?
	if dm != nil && did != nil {
		if def := defOf(dm, did); def != nil && def.Name == did {
			c := callableOf(typ)
			if c == nil && dm.Table != nil {
				c = dm.Table.FuncType(def.Function.(*resolve.Function))
			}
			if c != nil {
				md.code(signature(a.pr(), id.Name, c))
				doc := ""
				if len(def.Body) > 0 {
					doc, _ = syntax.Docstring(def.Body[0])
				}
				md.text(docText(types.CleanDocstring(doc)))
				return
			}
		}
	}
	switch t := typ.(type) {
	case *types.ClassType:
		describeConstructor(a.pr(), md, id.Name, typeConstructorOf(t))
		return
	}
	if c, ok := typ.(types.CallableType); ok && typ != types.Any {
		if _, ok := typ.(*types.GeneralCallable); ok || docOf(typ) != "" || b.Scope == resolve.Universal || b.Scope == resolve.Predeclared {
			md.code(signature(a.pr(), id.Name, c))
			md.text(docText(docOf(typ)))
			if b.Scope != resolve.Universal {
				md.text(a.declDoc(dm, did, b))
			}
			return
		}
	}
	kind := ""
	switch b.Scope {
	case resolve.Local, resolve.Cell, resolve.Free:
		if isParam(path, id) {
			kind = "(parameter) "
		} else if b.Scope == resolve.Local && a.isFileLevel(b) {
			kind = ""
		} else {
			kind = "(variable) "
		}
	case resolve.Predeclared:
		kind = "(predeclared) "
	}
	md.code(fmt.Sprintf("%s%s: %s", kind, id.Name, typeString(a.pr(), typ)))
	md.text(a.declDoc(dm, did, b))
	md.text(typeLinks(typ))
}

// declDoc returns the docs of a declaration: the docstring that
// follows a global or the export's doc.
func (a *analysis) declDoc(dm *iface.Module, did *syntax.Ident, b *resolve.Binding) string {
	if dm == nil || did == nil {
		return ""
	}
	if doc := dm.ExportDoc(did.Name); doc != "" {
		if eb := dm.ExportBinding(did.Name); eb != nil && eb.First == did {
			return docText(doc)
		}
	}
	// A non-exported global, or a file-local: the docstring after it.
	if dm.File != nil {
		for i, stmt := range dm.File.Stmts {
			if contains(stmt, startPos(did)) && i+1 < len(dm.File.Stmts) {
				switch stmt.(type) {
				case *syntax.AssignStmt, *syntax.VarStmt, *syntax.TypeAliasStmt:
					if doc, ok := syntax.Docstring(dm.File.Stmts[i+1]); ok {
						return docText(types.CleanDocstring(doc))
					}
				}
				break
			}
		}
	}
	return ""
}

func (a *analysis) isFileLevel(b *resolve.Binding) bool {
	if a.file() == nil {
		return false
	}
	if rm, ok := a.file().Module.(*resolve.Module); ok {
		for _, l := range rm.Locals {
			if l == b {
				return true
			}
		}
	}
	return false
}

// isTypeDecl reports whether id is the name of a type alias or class
// declaration, or a loaded type.
// isFunctionValue reports whether t is the type of a function, other
// than the class of a record or dict shape.
func isFunctionValue(t types.Type) bool {
	if _, ok := t.(*types.ClassType); ok {
		return false
	}
	_, ok := t.(types.CallableType)
	return ok && t != types.Any
}

func isTypeDecl(a *analysis, id *syntax.Ident) bool {
	b := canonical(bindingOf(id))
	if b == nil || b.First == nil || a.file() == nil {
		return b != nil && b.Scope == resolve.Predeclared
	}
	for _, stmt := range a.file().Stmts {
		switch stmt := stmt.(type) {
		case *syntax.TypeAliasStmt:
			if stmt.Name == b.First {
				return true
			}
		case *syntax.ClassStmt:
			if stmt.Name == b.First {
				return true
			}
		case *syntax.LoadStmt:
			for _, to := range stmt.To {
				if to == b.First {
					return true
				}
			}
		case *syntax.AssignStmt:
			if stmt.LHS == b.First && a.file().Options.InterfaceFile {
				return true
			}
		}
	}
	return false
}

func isParam(path []syntax.Node, id *syntax.Ident) bool {
	b := bindingOf(id)
	if b == nil || b.First == nil {
		return false
	}
	for _, n := range path {
		var params []syntax.Expr
		switch n := n.(type) {
		case *syntax.DefStmt:
			params = n.Params
		case *syntax.LambdaExpr:
			params = n.Params
		}
		for _, p := range params {
			var pid *syntax.Ident
			switch p := p.(type) {
			case *syntax.Ident:
				pid = p
			case *syntax.BinaryExpr:
				pid, _ = p.X.(*syntax.Ident)
			case *syntax.UnaryExpr:
				pid, _ = p.X.(*syntax.Ident)
			}
			if pid != nil && pid == b.First {
				return true
			}
		}
	}
	return false
}

// typeConstructorOf returns a constructor for the instance type of a class.
func typeConstructorOf(c *types.ClassType) types.Constructor {
	switch t := c.InstanceType().(type) {
	case *types.Record:
		return t
	case *types.DictShape:
		return t
	}
	return types.WrapType(c.InstanceType().String(), c.InstanceType())
}

// maxExpansion is the number of elements of a union shown in the
// hover of a type alias.
const maxExpansion = 50

// expansion returns the string form of the type denoted by an alias:
// printed by p, but without naming t itself, and showing more
// elements of a union.
func expansion(p *types.Printer, t types.Type) string {
	aliases := make(map[types.Type]string)
	if p != nil {
		for k, v := range p.Aliases {
			if k != t {
				aliases[k] = v
			}
		}
	}
	return (&types.Printer{Aliases: aliases, MaxUnion: maxExpansion}).String(t)
}

// describeConstructor describes a type constructor named name.
func describeConstructor(p *types.Printer, md *markdown, name string, ctor types.Constructor) {
	var t types.Type
	func() {
		defer func() { recover() }()
		t = types.Nullary(ctor)
	}()
	switch tt := t.(type) {
	case *types.Record:
		var bases []string
		for _, s := range tt.Supertypes(typeCtx) {
			bases = append(bases, p.String(s))
		}
		head := "class " + tt.Name()
		if len(bases) > 0 {
			head += "(" + strings.Join(bases, ", ") + ")"
		}
		md.code(head)
		md.text(docText(tt.Doc()))
		md.text(fmt.Sprintf("%d fields", len(tt.Fields())))
		return
	case *types.DictShape:
		head := "class " + tt.Name() + "(TypedDict"
		switch e := tt.ExtraItems(); {
		case e == types.Never:
			head += ", closed=True"
		case e != nil:
			head += ", extra_items=" + p.String(e)
		}
		md.code(head + ")")
		md.text(docText(tt.Doc()))
		return
	}
	if t != nil {
		if t.String() == name {
			md.code("type " + name)
		} else {
			md.code(fmt.Sprintf("type %s = %s", name, expansion(p, t)))
		}
	} else {
		md.code("type " + name)
	}
	doc := docOf(ctor)
	if doc == "" && t != nil {
		doc = docOf(t)
	}
	md.text(docText(doc))
}

// describeExport describes an exported name of a module.
func (a *analysis) describeExport(md *markdown, m *iface.Module, name string) {
	if c := m.ExportConstructor(name); c != nil {
		describeConstructor(a.pr(), md, name, c)
		return
	}
	typ := m.ExportType(name)
	if c, ok := typ.(types.CallableType); ok {
		if _, ok := typ.(*types.ClassType); !ok {
			md.code(signature(a.pr(), name, c))
			md.text(docText(m.ExportDoc(name)))
			return
		}
	}
	if cl, ok := typ.(*types.ClassType); ok {
		describeConstructor(a.pr(), md, name, typeConstructorOf(cl))
		return
	}
	md.code(fmt.Sprintf("%s: %s", name, typeString(a.pr(), typ)))
	md.text(docText(m.ExportDoc(name)))
	md.text(typeLinks(typ))
}

// describeTypeArg describes a string argument of a type application:
// a path of a path type T["a.b"], or a literal.
func (a *analysis) describeTypeArg(md *markdown, t *target) {
	fn, _ := t.ctor.(*syntax.Ident)
	if fn == nil {
		return
	}
	if fn.Name == "Literal" {
		md.code(fmt.Sprintf("Literal[%s]", syntax.Quote(t.name, false)))
		return
	}
	ctor := a.constructorOf(fn)
	if ctor == nil {
		return
	}
	var base types.Type
	func() {
		defer func() { recover() }()
		base = types.Nullary(ctor)
	}()
	if base == nil {
		return
	}
	pt, err := types.PathType(base, t.name, typeCtx)
	if err != nil {
		md.text(err.Error())
		return
	}
	md.code(fmt.Sprintf("type %s[%s] = %s", fn.Name, syntax.Quote(t.name, false), typeString(a.pr(), pt)))
	if f, ok := a.pathField(base, t.name); ok {
		md.text(docText(f.doc))
	}
	md.text(typeLinks(pt))
}

// pathField returns the last field of a path in a type.
func (a *analysis) pathField(base types.Type, path string) (fieldInfo, bool) {
	segs := strings.Split(path, ".")
	t := base
	var f fieldInfo
	for i, seg := range segs {
		name := strings.TrimRight(seg, "[]")
		var ok bool
		f, ok = fieldOf(t, name)
		if !ok {
			f, ok = keyOf(t, name)
		}
		if !ok {
			return f, false
		}
		if i == len(segs)-1 {
			return f, true
		}
		t = f.read
		for n := strings.Count(seg, "[]"); n > 0; n-- {
			if e := elemType(t); e != nil {
				t = e
			} else if v := mappingValue(t); v != nil {
				t = v
			}
		}
	}
	return f, false
}

// describeClassMember describes a field or method declared in a class
// of an interface file.
func (a *analysis) describeClassMember(md *markdown, t *target) {
	b := bindingOf(t.class.Name)
	if b == nil || a.mod == nil || a.mod.Table == nil {
		return
	}
	ctor := a.mod.Table.Constructor(b)
	if ctor == nil {
		return
	}
	var typ types.Type
	func() {
		defer func() { recover() }()
		typ = types.Nullary(ctor)
	}()
	if typ == nil {
		return
	}
	if f, ok := fieldOf(typ, t.name); ok {
		describeField(a.pr(), md, typ, f, false, "field")
		return
	}
	if t.name == "__init__" {
		if r, ok := typ.(*types.Record); ok {
			md.code(signature(a.pr(), r.Name(), r.ConstructorType()))
		}
	}
}

// sortedKeys returns the keys of a map, sorted.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
