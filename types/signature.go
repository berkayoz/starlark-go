// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"strings"

	"go.starlark.net/syntax"
)

// ParseType parses a type expression, such as "dict[str, int | None]",
// whose names are resolved using the specified environment of type
// constructors (or [Universe], if env is nil).
func ParseType(expr string, env map[string]Constructor) (Type, error) {
	if env == nil {
		env = Universe
	}
	opts := &syntax.FileOptions{TypeSyntax: true}
	f, err := opts.Parse("<type>", "_: "+expr, 0)
	if err != nil {
		return nil, err
	}
	if len(f.Stmts) != 1 {
		return nil, fmt.Errorf("invalid type expression: %s", expr)
	}
	v, ok := f.Stmts[0].(*syntax.VarStmt)
	if !ok {
		return nil, fmt.Errorf("invalid type expression: %s", expr)
	}
	t, err := evalTerm(v.Type, env)
	if err != nil {
		return nil, err
	}
	typ, ok := t.(Type)
	if !ok {
		return nil, fmt.Errorf("expression '%s' is not a valid type", expr)
	}
	return typ, nil
}

// evalTerm evaluates a type expression without a resolver.
func evalTerm(e syntax.Expr, env map[string]Constructor) (Term, error) {
	switch e := e.(type) {
	case *syntax.Ident:
		c, ok := env[e.Name]
		if !ok {
			return nil, fmt.Errorf("undefined type: %s", e.Name)
		}
		return c.Apply(nil)
	case *syntax.TypeApplyExpr:
		c, ok := env[e.Fn.Name]
		if !ok {
			return nil, fmt.Errorf("undefined type: %s", e.Fn.Name)
		}
		args := make([]Term, len(e.Args))
		for i, arg := range e.Args {
			var err error
			if args[i], err = evalTerm(arg, env); err != nil {
				return nil, err
			}
		}
		return c.Apply(args)
	case *syntax.BinaryExpr: // x | y
		x, err := evalTerm(e.X, env)
		if err != nil {
			return nil, err
		}
		y, err := evalTerm(e.Y, env)
		if err != nil {
			return nil, err
		}
		xt, ok1 := x.(Type)
		yt, ok2 := y.(Type)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("invalid union operand")
		}
		return Union(xt, yt), nil
	case *syntax.Ellipsis:
		return Ellipsis, nil
	case *syntax.Literal:
		if e.Token == syntax.STRING {
			return StringTerm{e.Value.(string)}, nil
		}
	case *syntax.TupleExpr:
		return EmptyTupleTerm, nil
	case *syntax.ListExpr:
		terms := make([]Term, len(e.List))
		for i, x := range e.List {
			var err error
			if terms[i], err = evalTerm(x, env); err != nil {
				return nil, err
			}
		}
		return &TypeList{terms}, nil
	case *syntax.DictExpr:
		d := new(TypeDict)
		for _, entry := range e.List {
			entry := entry.(*syntax.DictEntry)
			v, err := evalTerm(entry.Value, env)
			if err != nil {
				return nil, err
			}
			d.Keys = append(d.Keys, entry.Key.(*syntax.Literal).Value.(string))
			d.Values = append(d.Values, v)
		}
		return d, nil
	}
	return nil, fmt.Errorf("unexpected type expression")
}

// ParseSignature parses a function signature in Python-like notation,
// such as "(x: int, /, y: str = ..., *args: Any, **kwargs: Any) -> bool",
// and returns its callable type. Names in type expressions are resolved
// in env (or [Universe], if nil).
//
// A lone '/' follows the positional-only parameters; a lone '*'
// precedes keyword-only parameters when there is no *args parameter;
// optional parameters are indicated by "= ...".
func ParseSignature(sig string, env map[string]Constructor) (*GeneralCallable, error) {
	sig = strings.TrimSpace(sig)
	if !strings.HasPrefix(sig, "(") {
		return nil, fmt.Errorf("signature %q does not start with '('", sig)
	}
	// Find the matching close paren.
	depth, end := 0, -1
	for i, r := range sig {
		switch r {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth == 0 && r == ')' {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("signature %q: unbalanced parens", sig)
	}
	rest := strings.TrimSpace(sig[end+1:])
	if !strings.HasPrefix(rest, "->") {
		return nil, fmt.Errorf("signature %q: missing '-> result'", sig)
	}
	result, err := ParseType(strings.TrimSpace(rest[len("->"):]), env)
	if err != nil {
		return nil, fmt.Errorf("signature %q: %v", sig, err)
	}

	var (
		names         []string
		types         []Type
		mandatory     []bool
		numPosOnly    = 0
		numPositional = -1
		varargs       Type
		kwargs        Type
	)
	for _, param := range splitTopLevel(sig[1:end]) {
		param = strings.TrimSpace(param)
		switch {
		case param == "":
			continue
		case param == "/":
			numPosOnly = len(names)
			continue
		case param == "*":
			numPositional = len(names)
			continue
		}
		name, typ, ok := strings.Cut(param, ":")
		if !ok {
			return nil, fmt.Errorf("signature %q: parameter %q lacks a type", sig, param)
		}
		name = strings.TrimSpace(name)
		optional := false
		if t, ok := strings.CutSuffix(strings.TrimSpace(typ), "= ..."); ok {
			typ = t
			optional = true
		}
		t, err := ParseType(strings.TrimSpace(typ), env)
		if err != nil {
			return nil, fmt.Errorf("signature %q: parameter %s: %v", sig, name, err)
		}
		switch {
		case strings.HasPrefix(name, "**"):
			kwargs = t
		case strings.HasPrefix(name, "*"):
			varargs = t
			numPositional = len(names)
		default:
			names = append(names, name)
			types = append(types, t)
			mandatory = append(mandatory, !optional)
		}
	}
	if numPositional < 0 {
		numPositional = len(names)
	}
	return NewCallable(names, types, numPosOnly, numPositional, mandatory, varargs, kwargs, result), nil
}

// splitTopLevel splits s at commas not enclosed in brackets.
func splitTopLevel(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, s[start:])
}
