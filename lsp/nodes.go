// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// before reports whether p is before q.
func before(p, q syntax.Position) bool {
	return p.Line < q.Line || p.Line == q.Line && p.Col < q.Col
}

// contains reports whether the span of n contains p, inclusive of
// its end (so that a cursor just after an identifier is on it).
func contains(n syntax.Node, p syntax.Position) bool {
	start, end := n.Span()
	return !before(p, start) && !before(end, p)
}

// pathAt returns the nodes of the file that enclose the position,
// outermost first. Type expressions (annotations) are included.
func pathAt(f *syntax.File, p syntax.Position) []syntax.Node {
	var path []syntax.Node
	var visit func(n syntax.Node)
	visit = func(n syntax.Node) {
		if n == nil || !contains(n, p) {
			return
		}
		path = append(path, n)
		// Find the innermost child containing p; when two
		// adjacent children both contain it (p is at the end of one
		// and the start of the next), prefer the later one if it
		// is an identifier or literal, else the earlier one.
		var children []syntax.Node
		syntax.Walk(n, func(c syntax.Node) bool {
			if c == n {
				return true
			}
			if c != nil && contains(c, p) {
				children = append(children, c)
			}
			return false
		})
		var best syntax.Node
		for _, c := range children {
			if best == nil {
				best = c
				continue
			}
			switch c.(type) {
			case *syntax.Ident, *syntax.Literal:
				if _, ok := best.(*syntax.Ident); !ok {
					best = c
				}
			}
		}
		if best != nil {
			visit(best)
		}
	}
	visit(f)
	return path
}

// innermost returns the last node of the path, or nil.
func innermost(path []syntax.Node) syntax.Node {
	if len(path) == 0 {
		return nil
	}
	return path[len(path)-1]
}

// parentOf returns the node enclosing path[i], or nil.
func parentOf(path []syntax.Node, i int) syntax.Node {
	if i > 0 {
		return path[i-1]
	}
	return nil
}

// bindingOf returns the binding of an identifier, or nil.
func bindingOf(id *syntax.Ident) *resolve.Binding {
	b, _ := id.Binding.(*resolve.Binding)
	return b
}

// canonical returns the binding that a free variable captures.
func canonical(b *resolve.Binding) *resolve.Binding {
	for b != nil && b.Scope == resolve.Free && b.First != nil {
		next, _ := b.First.Binding.(*resolve.Binding)
		if next == nil || next == b {
			break
		}
		b = next
	}
	return b
}

// enclosingFunc returns the innermost def statement of the path, or nil.
func enclosingDef(path []syntax.Node) *syntax.DefStmt {
	for i := len(path) - 1; i >= 0; i-- {
		if def, ok := path[i].(*syntax.DefStmt); ok {
			return def
		}
	}
	return nil
}

// isTypeExpr reports whether the node at path[i] is within a type
// expression (an annotation, alias, cast, or isinstance type), and
// returns the outermost type expression.
func typeExprOf(path []syntax.Node) syntax.Expr {
	for i := 0; i+1 < len(path); i++ {
		child := path[i+1]
		switch n := path[i].(type) {
		case *syntax.DefStmt:
			for _, t := range n.ParamTypes {
				if t != nil && t == child {
					return t
				}
			}
			if n.ResultType != nil && n.ResultType == child {
				return n.ResultType
			}
		case *syntax.AssignStmt:
			if n.Type != nil && n.Type == child {
				return n.Type
			}
		case *syntax.VarStmt:
			if n.Type != nil && n.Type == child {
				return n.Type
			}
		case *syntax.TypeAliasStmt:
			if n.Value == child {
				return n.Value
			}
		case *syntax.CastExpr:
			if n.Type == child {
				return n.Type
			}
		case *syntax.IsInstanceExpr:
			if n.Type == child {
				return n.Type
			}
		}
	}
	return nil
}

// stringValue returns the value of a string literal.
func stringValue(e syntax.Node) (string, bool) {
	if lit, ok := e.(*syntax.Literal); ok && lit.Token == syntax.STRING {
		s, ok := lit.Value.(string)
		return s, ok
	}
	return "", false
}

// unparen removes parentheses.
func unparen(e syntax.Expr) syntax.Expr {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// argName returns the keyword of a call argument name=value, or "".
func argName(arg syntax.Expr) (*syntax.Ident, syntax.Expr) {
	if b, ok := arg.(*syntax.BinaryExpr); ok && b.Op == syntax.EQ {
		if id, ok := b.X.(*syntax.Ident); ok {
			return id, b.Y
		}
	}
	return nil, nil
}

// endPos returns the end of a node.
func endPos(n syntax.Node) syntax.Position {
	_, end := n.Span()
	return end
}

// startPos returns the start of a node.
func startPos(n syntax.Node) syntax.Position {
	start, _ := n.Span()
	return start
}

// addText returns the position after the text s, starting at p.
func addText(p syntax.Position, s string) syntax.Position {
	line, col := p.Line, p.Col
	for _, r := range s {
		if r == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	name := p.Filename()
	return syntax.MakePosition(&name, line, col)
}

// samePos reports whether two positions denote the same place
// (Position values may differ in their file name pointers).
func samePos(p, q syntax.Position) bool {
	return p.Line == q.Line && p.Col == q.Col && p.Filename() == q.Filename()
}
