// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A targetKind classifies the thing at a position.
type targetKind int

const (
	tNone        targetKind = iota
	tName                   // an identifier with a binding
	tField                  // the name of a dot expression x.f
	tKey                    // a constant string key: of a dict literal with a shape, or of x["k"]
	tKwarg                  // the keyword of a call argument f(k=v)
	tLabel                  // the module string of a load statement
	tLoadName               // the string of a loaded name in a load statement
	tTypePath               // the string argument of a path type T["a.b"] or a literal type
	tClassMember            // a field or method declared in a class of an interface file
)

// A target is the thing at a position of a file.
type target struct {
	kind  targetKind
	path  []syntax.Node
	loc   location // the range of the token
	id    *syntax.Ident
	lit   *syntax.Literal
	name  string           // the field, key, keyword, label, or loaded name
	obj   types.Type       // the type of the object of a field or key
	call  *syntax.CallExpr // the call of a keyword
	load  *syntax.LoadStmt
	write bool        // the field or key is being assigned
	ctor  syntax.Expr // the type constructor expression of a path type
	class *syntax.ClassStmt
}

// position returns the syntax position of an LSP position in the file.
func (a *analysis) position(m *Mapper, pos protocol.Position) (syntax.Position, int) {
	off := m.Offset(pos.Line, pos.Character)
	line, col := m.syntaxPos(off)
	name := a.name
	return syntax.MakePosition(&name, line, col), off
}

// isAssignTarget reports whether e is (within) the target of an
// assignment statement, in the path.
func isAssignTarget(path []syntax.Node, e syntax.Node) bool {
	for i := len(path) - 1; i >= 0; i-- {
		if a, ok := path[i].(*syntax.AssignStmt); ok {
			return contains(a.LHS, startPos(e)) && !before(endPos(a.LHS), endPos(e))
		}
	}
	return false
}

// targetAt returns the target at a position.
func (a *analysis) targetAt(p syntax.Position) *target {
	f := a.file()
	if f == nil {
		return &target{}
	}
	path := pathAt(f, p)
	t := &target{path: path}
	n := innermost(path)
	var parent syntax.Node
	if len(path) >= 2 {
		parent = path[len(path)-2]
	}
	switch n := n.(type) {
	case *syntax.Ident:
		t.id, t.loc, t.name = n, identLoc(n), n.Name
		switch par := parent.(type) {
		case *syntax.DotExpr:
			if par.Name == n {
				t.kind = tField
				t.obj = a.exprType(par.X)
				t.write = isAssignTarget(path, par)
				return t
			}
		case *syntax.BinaryExpr:
			if par.Op == syntax.EQ && par.X == n && len(path) >= 3 {
				if call, ok := path[len(path)-3].(*syntax.CallExpr); ok {
					t.kind, t.call = tKwarg, call
					return t
				}
			}
		case *syntax.LoadStmt:
			for i, from := range par.From {
				if from == n && !samePos(par.To[i].NamePos, n.NamePos) {
					// load("m", x="y"): the string "y".
					t.kind, t.load = tLoadName, par
					return t
				}
				if from == n || par.To[i] == n {
					if samePos(par.To[i].NamePos, par.From[i].NamePos) {
						// load("m", "y"): the string is both.
						t.kind, t.load, t.id, t.name = tLoadName, par, par.To[i], par.From[i].Name
						t.loc = location{par.From[i].NamePos, addText(par.From[i].NamePos, par.From[i].Name)}
						return t
					}
				}
			}
		case *syntax.VarStmt, *syntax.DefStmt:
			if len(path) >= 3 {
				if cls, ok := path[len(path)-3].(*syntax.ClassStmt); ok {
					if v, ok := par.(*syntax.VarStmt); ok && v.Name == n || isDefName(par, n) {
						t.kind, t.class = tClassMember, cls
						return t
					}
				}
			}
		}
		if bindingOf(n) != nil {
			t.kind = tName
		}
		return t

	case *syntax.Literal:
		s, ok := stringValue(n)
		if !ok {
			return t
		}
		t.lit, t.loc, t.name = n, nodeLoc(n), s
		switch par := parent.(type) {
		case *syntax.LoadStmt:
			if par.Module == n {
				t.kind, t.load = tLabel, par
			}
			return t
		case *syntax.DictEntry:
			if par.Key == n && len(path) >= 3 {
				if dict, ok := path[len(path)-3].(*syntax.DictExpr); ok {
					if typeExprOf(path) != nil {
						return t // struct[{"k": T}]
					}
					t.kind, t.obj = tKey, a.expectedOf(dict)
					if shape := shapeOf(t.obj); shape != nil {
						t.obj = shape
					}
					if t.obj == nil {
						t.obj = a.typeOf(dict)
					}
					return t
				}
			}
		case *syntax.IndexExpr:
			if par.Y == n {
				t.kind, t.obj = tKey, a.exprType(par.X)
				t.write = isAssignTarget(path, par)
				return t
			}
		case *syntax.TypeApplyExpr:
			t.kind, t.ctor = tTypePath, par.Fn
			return t
		}
	}
	return t
}

func isDefName(n syntax.Node, id *syntax.Ident) bool {
	d, ok := n.(*syntax.DefStmt)
	return ok && d.Name == id
}
