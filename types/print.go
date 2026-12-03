// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"strconv"
	"strings"

	"go.starlark.net/syntax"
)

// exprString returns a string representation of an expression for
// use in error messages. (Its format matches that of the Java
// implementation, so that the two report identical errors.)
func exprString(e syntax.Expr) string {
	var p printer
	p.str(e)
	return p.String()
}

type printer struct{ strings.Builder }

// str prints e as the subject of a message: binary expressions,
// even nested ones, are printed without parentheses.
func (p *printer) str(e syntax.Expr) {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		p.str(e.X)
	case *syntax.BinaryExpr:
		p.str(e.X)
		p.WriteString(" " + e.Op.String() + " ")
		p.str(e.Y)
	case *syntax.CallExpr:
		p.str(e.Fn)
		p.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				p.WriteString(", ")
			}
			p.arg(arg)
		}
		p.WriteByte(')')
	case *syntax.CastExpr:
		p.WriteString("cast(")
		p.str(e.Type)
		p.WriteString(", ")
		p.str(e.X)
		p.WriteByte(')')
	case *syntax.IsInstanceExpr:
		p.WriteString("isinstance(")
		p.str(e.X)
		p.WriteString(", ")
		p.str(e.Type)
		p.WriteByte(')')
	case *syntax.TypeApplyExpr:
		p.WriteString(e.Fn.Name)
		p.WriteByte('[')
		for i, arg := range e.Args {
			if i > 0 {
				p.WriteString(", ")
			}
			p.str(arg)
		}
		p.WriteByte(']')
	default:
		p.expr(e, false)
	}
}

func (p *printer) arg(arg syntax.Expr) {
	switch arg := arg.(type) {
	case *syntax.BinaryExpr:
		if arg.Op == syntax.EQ {
			p.WriteString(arg.X.(*syntax.Ident).Name)
			p.WriteString(" = ")
			p.expr(arg.Y, true)
			return
		}
	case *syntax.UnaryExpr:
		if arg.Op == syntax.STAR || arg.Op == syntax.STARSTAR {
			p.WriteString(arg.Op.String())
			p.expr(arg.X, true)
			return
		}
	}
	p.expr(arg, true)
}

// expr prints e as an operand within a larger expression: binary
// and unary expressions are parenthesized unless skipParens.
func (p *printer) expr(e syntax.Expr, skipParens bool) {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		p.expr(e.X, skipParens)
	case *syntax.BinaryExpr:
		if !skipParens {
			p.WriteByte('(')
		}
		p.expr(e.X, false)
		p.WriteString(" " + e.Op.String() + " ")
		p.expr(e.Y, false)
		if !skipParens {
			p.WriteByte(')')
		}
	case *syntax.UnaryExpr:
		if e.Op == syntax.NOT {
			p.WriteString("not ")
		} else {
			p.WriteString(e.Op.String())
		}
		if !skipParens {
			p.WriteByte('(')
		}
		p.expr(e.X, false)
		if !skipParens {
			p.WriteByte(')')
		}
	case *syntax.Comprehension:
		if e.Curly {
			p.WriteByte('{')
		} else {
			p.WriteByte('[')
		}
		p.expr(e.Body, false)
		for _, clause := range e.Clauses {
			switch clause := clause.(type) {
			case *syntax.ForClause:
				p.WriteString(" for ")
				p.expr(clause.Vars, false)
				p.WriteString(" in ")
				p.expr(clause.X, false)
			case *syntax.IfClause:
				p.WriteString(" if ")
				p.expr(clause.Cond, false)
			}
		}
		if e.Curly {
			p.WriteByte('}')
		} else {
			p.WriteByte(']')
		}
	case *syntax.CondExpr:
		p.expr(e.True, false)
		p.WriteString(" if ")
		p.expr(e.Cond, false)
		p.WriteString(" else ")
		p.expr(e.False, false)
	case *syntax.DictExpr:
		p.WriteByte('{')
		for i, entry := range e.List {
			if i > 0 {
				p.WriteString(", ")
			}
			p.expr(entry, false)
		}
		p.WriteByte('}')
	case *syntax.DictEntry:
		p.expr(e.Key, false)
		p.WriteString(": ")
		p.expr(e.Value, false)
	case *syntax.DotExpr:
		p.expr(e.X, false)
		p.WriteByte('.')
		p.WriteString(e.Name.Name)
	case *syntax.Ellipsis:
		p.WriteString("...")
	case *syntax.Ident:
		p.WriteString(e.Name)
	case *syntax.IndexExpr:
		p.expr(e.X, false)
		p.WriteByte('[')
		p.expr(e.Y, false)
		p.WriteByte(']')
	case *syntax.Literal:
		switch v := e.Value.(type) {
		case string:
			if e.Token == syntax.BYTES {
				p.WriteString(syntax.Quote(v, true))
			} else {
				p.WriteString(syntax.Quote(v, false))
			}
		case float64:
			s := strconv.FormatFloat(v, 'g', -1, 64)
			if !strings.ContainsAny(s, ".eEn") {
				s += ".0"
			}
			p.WriteString(s)
		default:
			fmt.Fprint(p, v)
		}
	case *syntax.LambdaExpr:
		p.WriteString("lambda")
		for i, param := range e.Params {
			if i == 0 {
				p.WriteByte(' ')
			} else {
				p.WriteString(", ")
			}
			switch param := param.(type) {
			case *syntax.Ident:
				p.WriteString(param.Name)
			case *syntax.BinaryExpr:
				p.WriteString(param.X.(*syntax.Ident).Name)
				p.WriteByte('=')
				p.expr(param.Y, false)
			case *syntax.UnaryExpr:
				p.WriteString(param.Op.String())
				if param.X != nil {
					p.WriteString(param.X.(*syntax.Ident).Name)
				}
			}
		}
		p.WriteString(": ")
		p.expr(e.Body, false)
	case *syntax.ListExpr:
		p.WriteByte('[')
		for i, x := range e.List {
			if i > 0 {
				p.WriteString(", ")
			}
			p.expr(x, true)
		}
		p.WriteByte(']')
	case *syntax.TupleExpr:
		p.WriteByte('(')
		for i, x := range e.List {
			if i > 0 {
				p.WriteString(", ")
			}
			p.expr(x, true)
		}
		if len(e.List) == 1 {
			p.WriteByte(',')
		}
		p.WriteByte(')')
	case *syntax.SliceExpr:
		p.expr(e.X, false)
		p.WriteByte('[')
		if e.Lo != nil {
			p.expr(e.Lo, false)
		}
		p.WriteByte(':')
		if e.Hi != nil {
			p.expr(e.Hi, false)
		}
		if e.Step != nil {
			p.WriteByte(':')
			p.expr(e.Step, false)
		}
		p.WriteByte(']')
	default:
		// CallExpr, CastExpr, IsInstanceExpr, TypeApplyExpr.
		p.str(e)
	}
}
