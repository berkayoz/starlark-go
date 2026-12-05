// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package syntax

// This file defines the restrictions on the statements of interface
// files (FileOptions.InterfaceFile).

// checkInterfaceFile reports an error for the first statement of f
// that is not permitted in an interface file.
func (p *parser) checkInterfaceFile(f *File) {
	for _, stmt := range f.Stmts {
		switch stmt := stmt.(type) {
		case *LoadStmt, *VarStmt, *TypeAliasStmt:
			// ok
		case *ExprStmt:
			if !IsDocstring(stmt) {
				p.notInInterface(stmt, "an expression statement other than a docstring")
			}
		case *DefStmt:
			if len(stmt.Decorators) > 0 {
				p.in.error(stmt.Decorators[0].At, "decorators are permitted only on the methods of a class")
			}
			p.checkInterfaceDef(stmt)
		case *ClassStmt:
			p.checkInterfaceClass(stmt)
		case *AssignStmt:
			p.checkInterfaceAssign(stmt)
		default:
			p.notInInterface(stmt, describeStmt(stmt))
		}
	}
}

func (p *parser) notInInterface(n Node, what string) {
	p.in.errorf(Start(n), "interface files may contain only declarations, not %s", what)
}

func describeStmt(stmt Stmt) string {
	switch stmt := stmt.(type) {
	case *IfStmt:
		return "an if statement"
	case *ForStmt:
		return "a for loop"
	case *WhileStmt:
		return "a while loop"
	case *ReturnStmt:
		return "a return statement"
	case *BranchStmt:
		return "a " + stmt.Token.String() + " statement"
	case *AssignStmt:
		return "an assignment"
	case *ExprStmt:
		return "an expression statement"
	case *DefStmt:
		return "a nested def statement"
	case *ClassStmt:
		return "a nested class statement"
	case *LoadStmt:
		return "a load statement"
	}
	return "this statement"
}

// IsDocstring reports whether stmt is an expression statement
// consisting of a string literal.
func IsDocstring(stmt Stmt) bool {
	_, ok := Docstring(stmt)
	return ok
}

// Docstring returns the value of stmt if it is an expression
// statement consisting of a string literal.
func Docstring(stmt Stmt) (string, bool) {
	if e, ok := stmt.(*ExprStmt); ok {
		if lit, ok := e.X.(*Literal); ok && lit.Token == STRING {
			return lit.Value.(string), true
		}
	}
	return "", false
}

func isEllipsisStmt(stmt Stmt) bool {
	if e, ok := stmt.(*ExprStmt); ok {
		_, ok := e.X.(*Ellipsis)
		return ok
	}
	return false
}

// checkInterfaceDef checks that the body of a def statement is a
// docstring, '...', or a docstring followed by '...', and that its
// default values are '...' or constants.
func (p *parser) checkInterfaceDef(def *DefStmt) {
	body := def.Body
	if len(body) > 0 && IsDocstring(body[0]) {
		body = body[1:]
	}
	if len(body) > 0 && isEllipsisStmt(body[0]) {
		body = body[1:]
	}
	if len(body) > 0 {
		p.in.errorf(Start(body[0]), "in an interface file, the body of a def statement must be a docstring or '...'")
	}
	for _, param := range def.Params {
		if bin, ok := param.(*BinaryExpr); ok && !isStubDefault(bin.Y) {
			p.in.errorf(Start(bin.Y), "in an interface file, a default value must be '...' or a constant")
		}
	}
}

// isStubDefault reports whether e is a permitted default value of a
// parameter in an interface file: '...', a literal, None, True, or False.
func isStubDefault(e Expr) bool {
	switch e := e.(type) {
	case *Ellipsis, *Literal:
		return true
	case *Ident:
		return e.Name == "None" || e.Name == "True" || e.Name == "False"
	case *UnaryExpr:
		_, ok := e.X.(*Literal)
		return ok && (e.Op == MINUS || e.Op == PLUS)
	}
	return false
}

func (p *parser) checkInterfaceClass(class *ClassStmt) {
	for _, stmt := range class.Body {
		switch stmt := stmt.(type) {
		case *VarStmt:
			// a field
		case *ExprStmt:
			if !IsDocstring(stmt) && !isEllipsisStmt(stmt) {
				p.notInInterface(stmt, "an expression statement other than a docstring")
			}
		case *DefStmt:
			for _, d := range stmt.Decorators {
				if !isPropertyDecorator(d) {
					p.in.errorf(d.At, "the only permitted decorators are @property, @name.setter, @overload, @staticmethod, and @classmethod")
				}
			}
			p.checkInterfaceDef(stmt)
		case *AssignStmt:
			p.in.errorf(Start(stmt), "a field of a class must be declared without a value, as 'name: type'")
		default:
			p.notInInterface(stmt, describeStmt(stmt))
		}
	}
}

func isPropertyDecorator(d *Decorator) bool {
	switch x := d.X.(type) {
	case *Ident:
		switch x.Name {
		case "property", "overload", "staticmethod", "classmethod":
			return true
		}
		return false
	case *DotExpr:
		_, ok := x.X.(*Ident)
		return ok && x.Name.Name == "setter"
	}
	return false
}

// checkInterfaceAssign checks that an assignment is an alias, x = y,
// or the functional form of a dict shape, x = TypedDict(...).
func (p *parser) checkInterfaceAssign(assign *AssignStmt) {
	if _, ok := assign.LHS.(*Ident); !ok || assign.Op != EQ || assign.Type != nil {
		p.notInInterface(assign, "an assignment other than 'name = other_name' or 'name = TypedDict(...)'")
	}
	switch rhs := assign.RHS.(type) {
	case *Ident:
		return
	case *CallExpr:
		if id, ok := rhs.Fn.(*Ident); ok && id.Name == "TypedDict" {
			return
		}
	}
	p.notInInterface(assign, "an assignment other than 'name = other_name' or 'name = TypedDict(...)'")
}
