// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"log"
	"math"
	"math/big"
	"slices"
	"strings"

	"go.starlark.net/internal/spell"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// A checker validates that the expressions and statements of a file
// respect the types of the symbols within them, as determined by the
// tagger.
//
// In addition, it refines the types of lambda functions in the table
// with a more precise result type, if possible, and records the
// inferred types of untyped variables based on their first
// assignment in typed code.
//
// Type annotations are not traversed by the checker.
//
// Untyped code is not checked, unless the file option
// CheckUntypedCalls is set; then the checker infers the types of its
// expressions using only declared types, and reports only errors in
// calls and dot expressions (see untypedMode).
type checker struct {
	table  *Table
	module Module
	ctx    Context

	checkUntypedCalls bool // check the calls of untyped code

	// stack of enclosing def statements (nil => toplevel);
	// empty when inferring the type of a lone expression.
	funcs []*funcState

	// narrowings in effect at the current point (see narrow.go)
	narrowings narrowings

	// epoch counts the events that end the narrowings of field paths,
	// such as calls (see narrow.go)
	epoch int

	// quiet suppresses the reporting of errors, while positive
	quiet int
	// suppressed counts the errors suppressed by quiet
	suppressed int

	// variables whose types are partial (see partial.go)
	partials map[*resolve.Binding]*partialVar

	// info, if non-nil, records the types of expressions, and the
	// checker treats all code as typed, quietly (see Infer).
	info *Info
}

type funcState struct {
	fn      *resolve.Function // nil => toplevel
	returns map[syntax.Stmt]bool
	fails   map[syntax.Stmt]bool // statements calling never-returning functions such as fail()
}

func newFuncState(fn *resolve.Function) *funcState {
	return &funcState{fn: fn, returns: make(map[syntax.Stmt]bool), fails: make(map[syntax.Stmt]bool)}
}

// errorf reports a type error, unless in untyped code (see untypedMode).
func (c *checker) errorf(pos syntax.Position, format string, args ...any) {
	if c.quiet > 0 {
		c.suppressed++
	} else if !c.untypedMode() {
		c.table.addError(pos, fmt.Sprintf(format, args...), false)
	}
}

// errorfUntyped reports a type error, even in untyped code. It is used
// for the errors of calls and dot expressions.
func (c *checker) errorfUntyped(pos syntax.Position, format string, args ...any) {
	if c.quiet > 0 {
		c.suppressed++
	} else {
		c.table.addError(pos, fmt.Sprintf(format, args...), false)
	}
}

// checkShapeOr infers the type of the right operand e of d | e or
// d |= e, for d of the dict shape s. A dict literal is checked against
// the partial shape of s, whose keys are not required (see
// [DictShape.Binary]), if it has no errors as such; otherwise, as in
// pyright's choice of the overloads of TypedDict.__or__, it is a dict.
func (c *checker) checkShapeOr(e syntax.Expr, s *DictShape) Type {
	if _, ok := unparen(e).(*syntax.DictExpr); !ok {
		return c.infer(e)
	}
	p := s.Partial()
	n := c.suppressed
	c.quietly(func() { c.check(e, p) })
	if c.suppressed == n {
		return c.check(e, p)
	}
	return c.infer(e)
}

// quietly calls f with the reporting of errors suppressed, for
// example to reinfer the type of an expression whose errors have
// already been reported.
func (c *checker) quietly(f func()) {
	c.quiet++
	defer func() { c.quiet-- }()
	f()
}

// Check statically checks the types of the specified file, which
// must have been resolved and tagged (see [Tag]) without error.
// Errors are recorded in the table; see [Table.Errors].
func Check(file *syntax.File, table *Table, module Module) {
	c := &checker{table: table, module: module, ctx: module.Context()}
	c.checkUntypedCalls = file.Options.CheckUntypedCalls
	c.funcs = []*funcState{newFuncState(nil)}
	c.stmts(file.Stmts)
	c.reportPartials(c.funcs[0])
}

// InferType returns the inferred type of the expression, which must
// have been resolved and tagged without error, or an error if it is
// not well typed.
func InferType(expr syntax.Expr, table *Table, module Module) (Type, error) {
	c := &checker{table: table, module: module, ctx: module.Context()}
	t := c.infer(expr)
	return t, table.Err()
}

// usesTypeSyntax reports whether the current function uses type
// syntax (or we are inferring the type of a lone expression).
// If false, the current node must not be type-checked.
func (c *checker) usesTypeSyntax() bool {
	return c.info != nil || len(c.funcs) == 0 || c.table.UsesTypeSyntax(c.funcs[len(c.funcs)-1].fn)
}

// checks reports whether the current node must be checked: it is in
// typed code, or in untyped code with CheckUntypedCalls.
func (c *checker) checks() bool {
	return c.checkUntypedCalls || c.usesTypeSyntax()
}

// untypedMode reports whether the checker is checking untyped code
// (with CheckUntypedCalls). In this mode, it uses only the declared
// types of symbols, so that unannotated variables and parameters have
// type Any; it reports only the errors of calls and dot expressions
// (errorfUntyped), not those that may arise from the inference of
// types; and it records nothing in the table (neither the inferred
// types of variables nor the refined types of lambdas).
func (c *checker) untypedMode() bool {
	return c.checkUntypedCalls && !c.usesTypeSyntax()
}

// typeOf returns the type of an identifier's symbol (Any if unknown).
func (c *checker) typeOf(id *syntax.Ident) Type {
	b := binding(id)
	var t Type
	switch b.Scope {
	case resolve.Universal:
		t = c.module.UniversalType(id.Name)
	case resolve.Predeclared:
		t = c.module.PredeclaredType(id.Name)
	default:
		if nt, ok := c.narrowedVar(canonical(b)); ok {
			return nt
		}
		if c.untypedMode() {
			t = c.table.declaredType(b)
		} else {
			t = c.table.BindingType(b)
		}
	}
	if t == nil {
		t = Any
	}
	return t
}

// infer infers the type of an expression from a bottom-up traversal,
// using the types of identifiers' bindings recorded by the tagger.
// It must not be called on type expressions.
func (c *checker) inferExpr(e syntax.Expr) Type {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return c.infer(e.X)

	case *syntax.Ident:
		return c.typeOf(e)

	case *syntax.Literal:
		switch e.Token {
		case syntax.STRING:
			return Str
		case syntax.BYTES:
			return Bytes
		case syntax.INT:
			return Int
		case syntax.FLOAT:
			return Float
		}

	case *syntax.CastExpr:
		c.infer(e.X) // only to check that the operand is well typed
		return c.table.CastType(e)

	case *syntax.DotExpr:
		if t := c.narrowedPath(e); t != nil {
			return t
		}
		return Union(c.inferDotUnfolded(e, c.infer(e.X), false)...)

	case *syntax.IndexExpr:
		return Union(c.inferIndexUnfolded(e, c.infer(e.X), c.infer(e.Y), false)...)

	case *syntax.SliceExpr:
		return c.inferSlice(e)

	case *syntax.LambdaExpr:
		var result Type
		c.unnarrowed(func() { result = c.infer(e.Body) })
		fn := e.Function.(*resolve.Function)
		orig := c.table.FuncType(fn)
		if orig.ResultType() == result || c.untypedMode() {
			return orig
		}
		// Update the lambda's type with a more precise result type.
		updated := orig.withResult(result)
		c.table.funcTypes[fn] = updated
		return updated

	case *syntax.ListExpr:
		elems := make([]Type, len(e.List))
		for i, x := range e.List {
			elems[i] = c.infer(x)
		}
		return ListRvalue(Union(elems...))

	case *syntax.TupleExpr:
		elems := make([]Type, len(e.List))
		for i, x := range e.List {
			elems[i] = c.infer(x)
		}
		return Tuple(elems...)

	case *syntax.DictExpr:
		var keys, values []Type
		for _, entry := range e.List {
			entry := entry.(*syntax.DictEntry)
			keys = append(keys, c.infer(entry.Key))
			values = append(values, c.infer(entry.Value))
		}
		return DictRvalue(Union(keys...), Union(values...))

	case *syntax.CallExpr:
		c.completeByCall(e) // e.g. x.append(v) for x = []
		t := c.inferCall(e)
		// The function may change the fields of any value.
		c.endPathNarrowings()
		return t

	case *syntax.CondExpr:
		cond := c.infer(e.Cond)
		var t, f Type
		c.narrowed(c.facts(e.Cond, true), func() { t = c.infer(e.True) })
		c.narrowed(c.facts(e.Cond, false), func() { f = c.infer(e.False) })
		if cond == Never {
			return Never
		}
		return Union(t, f)

	case *syntax.BinaryExpr:
		x := c.infer(e.X)
		var y Type
		switch e.Op {
		case syntax.AND: // y is evaluated only if x is true
			c.narrowed(c.facts(e.X, true), func() { y = c.infer(e.Y) })
		case syntax.OR: // y is evaluated only if x is false
			c.narrowed(c.facts(e.X, false), func() { y = c.infer(e.Y) })
		case syntax.PIPE:
			if shape, ok := x.(*DictShape); ok {
				y = c.checkShapeOr(e.Y, shape)
			} else {
				y = c.infer(e.Y)
			}
		default:
			y = c.infer(e.Y)
		}
		return c.inferBinary(e.X, x, e.Op, e.OpPos, e.Y, y, false)

	case *syntax.UnaryExpr:
		x := c.infer(e.X)
		if x == Never {
			return Never
		} else if e.Op == syntax.NOT {
			// not x is always a bool (even for Any or unions).
			return Bool
		}
		if x == Any ||
			((e.Op == syntax.MINUS || e.Op == syntax.PLUS) && AssignableFrom(Numeric, x, c.ctx)) ||
			(e.Op == syntax.TILDE && x == Int) {
			// Unary operators other than not preserve the operand type.
			return x
		}
		if res := unaryOp(e.Op, x); res != nil {
			return res
		}
		c.errorf(e.OpPos, "operator '%s' cannot be applied to type '%s'", e.Op, x)
		return Any

	case *syntax.Comprehension:
		return c.inferComprehension(e, nil)
	}

	if _, ok := e.(*syntax.IsInstanceExpr); ok {
		// TODO(bazel#28037): support isinstance expressions.
		// (Currently the resolver rejects them.)
		c.errorf(syntax.Start(e), "isinstance() is not yet supported by the type checker")
		return Any
	}
	// The resolver rejects all other expressions not handled above,
	// such as type expressions used as values.
	log.Panicf("%s: unexpected expression %T", syntax.Start(e), e)
	panic("unreachable")
}

// intValue returns the value of an integer literal (or its negation)
// if it fits in 32 bits.
func intValue(e syntax.Expr) (int, bool) {
	neg := false
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
			continue
		case *syntax.UnaryExpr:
			if x.Op == syntax.MINUS {
				if lit, ok := x.X.(*syntax.Literal); ok && lit.Token == syntax.INT {
					neg = !neg
					e = lit
					continue
				}
			}
			return 0, false
		case *syntax.Literal:
			if x.Token != syntax.INT {
				return 0, false
			}
			var v int64
			switch val := x.Value.(type) {
			case int64:
				v = val
			case *big.Int:
				return 0, false
			}
			if neg {
				v = -v
			}
			if v < math.MinInt32 || v > math.MaxInt32 {
				return 0, false
			}
			return int(v), true
		}
		return 0, false
	}
}

// stringValue returns the value of a string literal.
func stringValue(e syntax.Expr) (string, bool) {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
			continue
		case *syntax.Literal:
			if x.Token == syntax.STRING {
				return x.Value.(string), true
			}
		}
		return "", false
	}
}

// inferDotUnfolded infers the (unfolded) list of possible types of a
// dot expression whose operand has type objType.
//
// For example, if field f has type int in T and str|bool in U, the
// result for x.f where x: T|U is [int, str|bool].
//
// When a dot expression is used as a value, its type is the union of
// the results. When it is the target of an assignment (set), the
// results are the types of the values that may be assigned to the
// field (see [HasSetFieldType]), and the assigned value must be
// assignable to each of them (their "meet").
func (c *checker) inferDotUnfolded(dot *syntax.DotExpr, objType Type, set bool) []Type {
	name := dot.Name.Name
	if objType == Any {
		return []Type{Any}
	}
	elems := Unfold(objType)
	results := make([]Type, 0, len(elems))
	for _, t := range elems {
		var ft Type
		if h, ok := t.(HasSetFieldType); ok && set {
			ft = h.SetFieldType(name, c.ctx)
		}
		if ft == nil {
			ft = Field(t, name, c.ctx)
		}
		if ft == nil {
			hint := ""
			if n := spell.Nearest(name, FieldNames(t, c.ctx)); n != "" {
				hint = fmt.Sprintf(" (did you mean '%s'?)", n)
			}
			c.errorfUntyped(dot.Dot, "'%s' of type '%s' does not have field '%s'%s", exprString(dot.X), objType, name, hint)
			return []Type{Any}
		}
		if h, ok := t.(HasReadOnlyFields); ok && set && h.ReadOnly(name) {
			c.errorfUntyped(dot.Dot, "field '%s' of '%s' of type '%s' is read-only", name, exprString(dot.X), t)
			return []Type{Any}
		}
		results = append(results, ft)
	}
	return results
}

func (c *checker) errorIfKeyNotInt(index *syntax.IndexExpr, objType, keyType Type) {
	if !AssignableFrom(Int, keyType, c.ctx) {
		c.errorf(index.Lbrack, "'%s' of type '%s' must be indexed by an integer, but got '%s'",
			exprString(index.X), objType, keyType)
	}
}

// inferIndexUnfolded infers the (unfolded) list of possible types of
// an index expression, or if set, of the values that may be assigned
// to it (see [HasSetIndexType]). See inferDotUnfolded.
func (c *checker) inferIndexUnfolded(index *syntax.IndexExpr, objType, keyType Type, set bool) []Type {
	if objType == Never {
		return []Type{Never}
	} else if objType == Any {
		return []Type{Any}
	}
	elems := Unfold(objType)
	results := make([]Type, 0, len(elems))
	for _, t := range elems {
		if t == Any {
			results = append(results, Any)
			continue
		}
		// elem returns the type of x[k] whose type is the element
		// type, e, of the collection supertype of t.
		elem := func(e Type) Type {
			if h, ok := t.(HasSetElemType); ok && set {
				if st := h.SetElemType(c.ctx); st != nil {
					return st
				}
			}
			return e
		}
		if h, ok := t.(HasReadOnlyFields); ok && set {
			if key, ok := stringValue(index.Y); ok && h.ReadOnly(key) {
				c.errorf(index.Lbrack, "key %s of '%s' of type '%s' is read-only",
					syntax.Quote(key, false), exprString(index.X), t)
				return []Type{Any}
			}
		}
		if h, ok := t.(HasSetIndexType); ok && set {
			if key, ok := stringValue(index.Y); ok {
				if st, ok := h.SetIndexType(key, c.ctx); ok {
					results = append(results, st)
					continue
				}
			}
		}
		if h, ok := t.(HasConstIndex); ok {
			// An application-defined type indexed by a constant string.
			if key, ok := stringValue(index.Y); ok {
				res, strict := h.IndexType(key, c.ctx)
				if res != nil {
					results = append(results, res)
					continue
				} else if strict {
					c.errorf(index.Lbrack, "'%s' of type '%s' has no key %s%s",
						exprString(index.X), objType, syntax.Quote(key, false), keyHint(key, constKeyNames(t, c.ctx)))
					return []Type{Any}
				}
			}
		}
		if s, ok := t.(*DictShape); ok {
			// A dict shape indexed by a non-constant key.
			if !AssignableFrom(Str, keyType, c.ctx) {
				c.errorf(index.Lbrack, "'%s' of type '%s' requires key type 'str', but got '%s'",
					exprString(index.X), objType, keyType)
			}
			results = append(results, elem(s.ValueType()))
			continue
		}
		switch t := collectionView(t, c.ctx).(type) {
		case *FixedTupleType:
			c.errorIfKeyNotInt(index, t, keyType)
			var res Type
			// Project out the specific element if the index is a constant.
			if i, ok := intValue(index.Y); ok {
				i0 := i
				if i < 0 {
					i += len(t.elems)
				}
				if 0 <= i && i < len(t.elems) {
					res = t.elems[i]
				} else {
					c.errorf(index.Lbrack, "'%s' of type '%s' is indexed by integer %d, which is out-of-range",
						exprString(index.X), objType, i0)
					// Don't complain about uses of the result type.
					return []Type{Any}
				}
			}
			if res == nil {
				res = t.Homogeneous().elem
			}
			results = append(results, elem(res))
			continue
		case sequenceLike:
			c.errorIfKeyNotInt(index, objType, keyType)
			results = append(results, elem(t.ElemType()))
			continue
		case mappingLike:
			if !AssignableFrom(t.KeyType(), keyType, c.ctx) {
				c.errorf(index.Lbrack, "'%s' of type '%s' requires key type '%s', but got '%s'",
					exprString(index.X), objType, t.KeyType(), keyType)
			}
			results = append(results, elem(t.ValueType()))
			continue
		}
		if t == Str || t == Bytes {
			c.errorIfKeyNotInt(index, objType, keyType)
			if t == Bytes {
				results = append(results, Int)
			} else {
				results = append(results, Str)
			}
			continue
		}
		c.errorf(index.Lbrack, "cannot index '%s' of type '%s'", exprString(index.X), objType)
		return []Type{Any}
	}
	return results
}

func (c *checker) inferSlice(slice *syntax.SliceExpr) Type {
	step, stepKnown := 1, true
	if slice.Step != nil {
		step, stepKnown = intValue(slice.Step)
		if !stepKnown {
			stepType := c.infer(slice.Step)
			if !AssignableFrom(Int, stepType, c.ctx) {
				c.errorf(syntax.Start(slice.Step), "got '%s' for slice step, want int", stepType)
				return Any
			}
		} else if step == 0 {
			c.errorf(syntax.Start(slice.Step), "slice step cannot be zero")
			return Any
		}
	}
	if slice.Lo != nil {
		if t := c.infer(slice.Lo); !AssignableFrom(Int, t, c.ctx) {
			c.errorf(syntax.Start(slice.Lo), "got '%s' for start index, want int", t)
			return Any
		}
	}
	if slice.Hi != nil {
		if t := c.infer(slice.Hi); !AssignableFrom(Int, t, c.ctx) {
			c.errorf(syntax.Start(slice.Hi), "got '%s' for stop index, want int", t)
			return Any
		}
	}

	objType := c.infer(slice.X)
	if objType == Never {
		return Never
	} else if objType == Any {
		return Any
	}
	var results []Type
	for _, t := range Unfold(objType) {
		if t == Any || t == Str || t == Bytes {
			results = append(results, t)
			continue
		}
		switch t := collectionView(t, c.ctx).(type) {
		case *FixedTupleType:
			n := len(t.elems)
			start, startOK := intValue(slice.Lo)
			stop, stopOK := intValue(slice.Hi)
			if stepKnown && (slice.Lo == nil || startOK) && (slice.Hi == nil || stopOK) {
				var elems []Type
				if step > 0 {
					lo, hi := 0, n
					if slice.Lo != nil {
						lo = sliceBound(start, n)
					}
					if slice.Hi != nil {
						hi = sliceBound(stop, n)
					}
					for i := lo; i < hi; i += step {
						elems = append(elems, t.elems[i])
					}
				} else {
					lo, hi := n-1, -1
					if slice.Lo != nil {
						lo = reverseSliceBound(start, n)
					}
					if slice.Hi != nil {
						hi = reverseSliceBound(stop, n)
					}
					for i := lo; i > hi; i += step {
						elems = append(elems, t.elems[i])
					}
				}
				results = append(results, Tuple(elems...))
			} else {
				results = append(results, t.Homogeneous())
			}
			continue
		case sequenceLike:
			results = append(results, t)
			continue
		}
		c.errorf(slice.Lbrack, "invalid slice operand '%s' of type '%s', expected Sequence or str",
			exprString(slice.X), t)
		results = append(results, Any)
	}
	return Union(results...)
}

// sliceBound clamps a slice index to [0, n].
func sliceBound(i, n int) int {
	if i < 0 {
		i += n
		if i < 0 {
			i = 0
		}
	} else if i > n {
		i = n
	}
	return i
}

// reverseSliceBound clamps a slice index for a negative step to [-1, n-1].
func reverseSliceBound(i, n int) int {
	if i < 0 {
		i += n
		if i < -1 {
			i = -1
		}
	} else if i >= n {
		i = n - 1
	}
	return i
}

func (c *checker) binaryOpError(x Type, op syntax.Token, pos syntax.Position, y Type, augmented bool, extra string) {
	// TODO(bazel#28037): better error message if LHS and/or RHS are unions?
	eq := ""
	if augmented {
		eq = "="
	}
	if extra != "" {
		extra = ": " + extra
	}
	c.errorf(pos, "operator '%s%s' cannot be applied to types '%s' and '%s'%s", op, eq, x, y, extra)
}

func (c *checker) inferBinary(xExpr syntax.Expr, x Type, op syntax.Token, pos syntax.Position, yExpr syntax.Expr, y Type, augmented bool) Type {
	// Unions never contain Never, so no need to unfold them.
	isNever := x == Never || y == Never
	switch op {
	case syntax.EQL, syntax.NEQ:
		if isNever {
			return Never
		}
		return Bool

	case syntax.AND, syntax.OR:
		// The LHS is always evaluated, so if it is Never, so is the
		// result. Otherwise the result is LHS | RHS; a Never RHS might
		// not be evaluated due to short-circuiting, so we assume it isn't.
		// The result of x or y is x only if x is true, and so not
		// None: tag or default is a str if both operands are.
		if x == Never {
			return Never
		}
		if op == syntax.OR {
			x = truthy(x)
		}
		return Union(x, y)

	case syntax.LT, syntax.LE, syntax.GT, syntax.GE:
		if Comparable(x, y, c.ctx) {
			if isNever {
				return Never
			}
			return Bool
		}
		c.binaryOpError(x, op, pos, y, augmented, "")
		return Any
	}

	if isNever {
		return Never
	}
	// The result is the union of the types for each combination of
	// LHS and RHS union elements, each of which must be valid.
	var results []Type
	for _, xe := range Unfold(x) {
		for _, ye := range Unfold(y) {
			res := BinaryOp(xe, op, ye)
			if res == nil && op == syntax.STAR {
				// Tuple repetition is the only case that requires
				// examination of the operand expressions.
				// TODO(bazel#28037): use a constant int type instead.
				if tuple, ok := ye.(TupleType); ok && AssignableFrom(Int, xe, c.ctx) {
					res = tupleRepetition(tuple, xExpr)
				} else if tuple, ok := xe.(TupleType); ok && AssignableFrom(Int, ye, c.ctx) {
					res = tupleRepetition(tuple, yExpr)
				}
			}
			if res == nil && (op == syntax.IN || op == syntax.NOT_IN) {
				// Membership in an application-defined collection.
				if view := collectionView(ye, c.ctx); view != ye {
					res = BinaryOp(xe, op, view)
				}
			}
			if res == nil {
				c.binaryOpError(x, op, pos, y, augmented, "")
				return Any
			}
			results = append(results, res)
		}
	}
	return Union(results...)
}

func tupleRepetition(tuple TupleType, times syntax.Expr) Type {
	if n, ok := intValue(times); ok {
		return tuple.Repeat(n)
	}
	return tuple.Homogeneous()
}

// callArgs classifies the arguments of a call.
type callArgs struct {
	args          []syntax.Expr // positional and named (excluding *args, **kwargs)
	numPositional int
	varargs       syntax.Expr // operand of *args, or nil
	kwargs        syntax.Expr // operand of **kwargs, or nil

	// misplaced holds the positional arguments that follow a named
	// argument, an error reported by the resolver.
	misplaced []syntax.Expr
}

func classifyArgs(call *syntax.CallExpr) callArgs {
	var res callArgs
	for _, arg := range call.Args {
		if unary, ok := arg.(*syntax.UnaryExpr); ok {
			switch unary.Op {
			case syntax.STAR:
				res.varargs = unary.X
				continue
			case syntax.STARSTAR:
				res.kwargs = unary.X
				continue
			}
		}
		if binary, ok := arg.(*syntax.BinaryExpr); !ok || binary.Op != syntax.EQ {
			if len(res.args) > res.numPositional {
				res.misplaced = append(res.misplaced, arg)
				continue
			}
			res.numPositional++
		}
		res.args = append(res.args, arg)
	}
	return res
}

// argValue returns the value of a (possibly named) argument.
func argValue(arg syntax.Expr) syntax.Expr {
	if binary, ok := arg.(*syntax.BinaryExpr); ok && binary.Op == syntax.EQ {
		return binary.Y
	}
	return arg
}

// argName returns the name of a named argument.
func argName(arg syntax.Expr) string {
	return arg.(*syntax.BinaryExpr).X.(*syntax.Ident).Name
}

func (c *checker) inferCall(call *syntax.CallExpr) Type {
	ca := classifyArgs(call)
	for _, arg := range ca.misplaced {
		c.quietly(func() { c.infer(arg) })
	}

	// Check the shape of the call's *args and **kwargs.
	// (This check is independent of the callee type.)
	var kwargsValue, varargsElem Type
	if ca.kwargs != nil {
		t := c.infer(ca.kwargs)
		kwargsValue = findMappingValueType(t, c.ctx)
		if kwargsValue == nil {
			c.errorfUntyped(syntax.Start(ca.kwargs), "argument after ** must be a dict with string keys, not '%s'", t)
			return Any
		}
	}
	if ca.varargs != nil {
		t := c.infer(ca.varargs)
		varargsElem = findSequenceElemType(t, c.ctx)
		if varargsElem == nil {
			c.errorfUntyped(syntax.Start(ca.varargs), "argument after * must be a sequence, not '%s'", t)
			return Any
		}
	}

	fnType := c.infer(call.Fn)
	if fnType == Never {
		return Never
	}
	if fnType == Any || fnType == AnyCallable {
		return Any
	}

	// If the callee has a single signature, it gives the types
	// expected of the arguments.
	var callee CallableType
	if fe := Unfold(fnType); len(fe) == 1 {
		callee = AsCallable(fe[0], c.ctx)
	}
	argTypes := make([]Type, len(ca.args))
	for i, arg := range ca.args {
		argTypes[i] = c.check(argValue(arg), expectedArg(callee, &ca, i))
	}

	var results []Type
	for _, fe := range Unfold(fnType) {
		if fe == Any {
			results = append(results, Any) // nothing to check
			continue
		}
		callable := AsCallable(fe, c.ctx)
		if callable == nil {
			c.errorfUntyped(syntax.Start(call.Fn), "'%s' is not callable; got type '%s'", exprString(call.Fn), fnType)
			return Any
		}

		// Indices of residual arguments.
		var residualPositional, residualNamed []int
		// Names of mandatory parameters having a corresponding argument.
		var seenMandatory []string
		names := callable.ParamNames()
		for i, arg := range ca.args {
			var paramIndex int
			if i < ca.numPositional {
				if i < callable.NumPositionalParams() {
					paramIndex = i
				} else {
					residualPositional = append(residualPositional, i)
					continue
				}
			} else {
				paramIndex = indexOf(names, argName(arg))
				if paramIndex < callable.NumPositionalOnlyParams() {
					// Either no such param (-1), or it's positional-only.
					residualNamed = append(residualNamed, i)
					continue
				}
			}
			// Check the argument against its parameter.
			paramName := names[paramIndex]
			paramType := callable.ParamType(paramIndex)
			if callable.IsMandatory(paramIndex) {
				seenMandatory = append(seenMandatory, paramName)
			}
			if !AssignableFrom(paramType, argTypes[i], c.ctx) {
				desc := fmt.Sprintf("'%s'", paramName)
				if _, ok := callable.(*SimpleCallableType); ok {
					desc = fmt.Sprintf("#%d", paramIndex+1)
				}
				hint := ""
				if paramType == Never {
					// e.g. x.append(1) for x: list[Never]
					hint = " (the elements of an empty list or dict literal have type Never; annotate the variable that holds it)"
				}
				c.errorfUntyped(syntax.Start(arg), "in call to '%s()', parameter %s got value of type '%s', want '%s'%s%s",
					exprString(call.Fn), desc, argTypes[i], paramType, sameNameNote(paramType, argTypes[i]), hint)
				return Any
			}
		}
		if !c.checkResidualPositional(residualPositional, call, &ca, callable, argTypes) ||
			!c.checkResidualNamed(residualNamed, call, &ca, callable, argTypes) ||
			!c.checkMissingMandatory(seenMandatory, ca.varargs != nil, ca.kwargs != nil, call, &ca, callable) {
			return Any
		}
		// Like mypy, check that the call's *args/**kwargs elements are
		// assignable to the callee's varargs/kwargs type. (This
		// rejects some legitimate calls, such as f(**{"x": 1}) for
		// def f(x: Any, **kwargs: str), but the caller may bypass the
		// check using cast.) The check is skipped if the callee
		// doesn't accept *args/**kwargs, because the call's
		// *args/**kwargs may supply the remaining arguments, or be empty.
		if ca.varargs != nil &&
			!c.checkAssignable(callable.VarargsType(), varargsElem, call, ca.varargs, "elements of argument after *") {
			return Any
		}
		if ca.kwargs != nil &&
			!c.checkAssignable(callable.KwargsType(), kwargsValue, call, ca.kwargs, "values of argument after **") {
			return Any
		}
		if fe == StructFunction {
			results = append(results, structCallType(&ca, argTypes))
			continue
		}
		results = append(results, callable.ResultType())
	}
	return Union(results...)
}

// unaryOp returns the type of op x for an application-defined type,
// or a union of them, that implements [HasUnary], or nil.
func unaryOp(op syntax.Token, x Type) Type {
	var results []Type
	for _, xe := range Unfold(x) {
		h, ok := xe.(HasUnary)
		if !ok {
			return nil
		}
		res := h.Unary(op)
		if res == nil {
			return nil
		}
		results = append(results, res)
	}
	return Union(results...)
}

// structCallType returns the type of a call of the struct function
// (see [StructFunction]): the struct type of its keyword arguments,
// partial if the call has **kwargs.
func structCallType(ca *callArgs, argTypes []Type) Type {
	fields := make(map[string]Type)
	for i, arg := range ca.args[ca.numPositional:] {
		fields[argName(arg)] = Lvalue(argTypes[ca.numPositional+i])
	}
	if ca.kwargs != nil {
		return PartialStruct(fields)
	}
	return Struct(fields)
}

func indexOf(names []string, name string) int {
	for i, n := range names {
		if n == name {
			return i
		}
	}
	return -1
}

// findSequenceElemType returns E for the smallest Sequence[E] that is
// a supertype of t, or nil if there is none.
func findSequenceElemType(t Type, ctx Context) Type {
	if t == Any {
		return Any
	}
	var elems []Type
	for _, u := range Unfold(t) {
		// TODO(bazel#28037): check subtypes rather than relying on Go types.
		e, ok := SequenceElemType(collectionView(u, ctx))
		if !ok {
			return nil
		}
		elems = append(elems, e)
	}
	return Union(elems...)
}

// findMappingValueType returns V for the smallest Mapping[K, V] that
// is a supertype of t and has K assignable to str, or nil if there is none.
func findMappingValueType(t Type, ctx Context) Type {
	if t == Any {
		return Any
	}
	var values []Type
	for _, u := range Unfold(t) {
		k, v, ok := MappingTypes(collectionView(u, ctx))
		if !ok || !AssignableFrom(Str, k, ctx) {
			return nil
		}
		values = append(values, v)
	}
	return Union(values...)
}

func (c *checker) checkResidualPositional(residual []int, call *syntax.CallExpr, ca *callArgs, callable CallableType, argTypes []Type) bool {
	if len(residual) == 0 {
		return true
	}
	if callable.VarargsType() == nil {
		// The callee does not accept residual positional arguments.
		c.errorfUntyped(syntax.Start(ca.args[callable.NumPositionalParams()]), "'%s()' %s but got %d",
			exprString(call.Fn), describePositionals(callable), ca.numPositional)
		return false
	}
	// Residual positional arguments go into the callee's *args.
	for _, i := range residual {
		if !c.checkAssignable(callable.VarargsType(), argTypes[i], call, ca.args[i], "residual positional arguments") {
			return false
		}
	}
	return true
}

func (c *checker) checkResidualNamed(residual []int, call *syntax.CallExpr, ca *callArgs, callable CallableType, argTypes []Type) bool {
	if len(residual) == 0 {
		return true
	}
	if callable.KwargsType() == nil {
		// The callee does not accept residual named arguments.
		var names []string
		for _, i := range residual {
			names = append(names, argName(ca.args[i]))
		}
		// If there are several residual named arguments, it's likely
		// due to calling the wrong function, so a spelling suggestion
		// would not help.
		hint := ""
		if len(names) == 1 {
			candidates := slices.Sorted(slices.Values(callable.ParamNames()[callable.NumPositionalOnlyParams():]))
			if n := spell.Nearest(names[0], candidates); n != "" {
				hint = fmt.Sprintf(" (did you mean '%s'?)", n)
			}
		}
		c.errorfUntyped(syntax.Start(ca.args[residual[0]]), "'%s()' got unexpected keyword argument%s: %s%s",
			exprString(call.Fn), plural(len(names)), strings.Join(names, ", "), hint)
		return false
	}
	// Residual named arguments go into the callee's **kwargs.
	for _, i := range residual {
		if !c.checkAssignable(callable.KwargsType(), argTypes[i], call, ca.args[i], "residual keyword arguments") {
			return false
		}
	}
	return true
}

// checkMissingMandatory reports an error if some mandatory parameter
// is neither explicitly supplied by the call nor potentially supplied
// by its *args or **kwargs.
func (c *checker) checkMissingMandatory(seen []string, hasVarargs, hasKwargs bool, call *syntax.CallExpr, ca *callArgs, callable CallableType) bool {
	if len(seen) >= callable.NumMandatoryParams() {
		return true
	}
	seenSet := make(map[string]bool)
	for _, name := range seen {
		seenSet[name] = true
	}
	// TODO(bazel#28037): report an error if no element of *args or
	// **kwargs is assignable to a missing parameter's type.
	var missing []string
	for i, name := range callable.ParamNames() {
		if !callable.IsMandatory(i) || seenSet[name] {
			continue
		}
		if i < callable.NumPositionalOnlyParams() {
			if !hasVarargs {
				missing = append(missing, name)
			}
		} else if i < callable.NumPositionalParams() {
			if !hasVarargs && !hasKwargs {
				missing = append(missing, name)
			}
		} else if !hasKwargs {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return true
	}
	if _, ok := callable.(*SimpleCallableType); ok {
		c.errorfUntyped(call.Lparen, "'%s()' %s but got %d",
			exprString(call.Fn), describePositionals(callable), ca.numPositional)
	} else {
		c.errorfUntyped(call.Lparen, "'%s()' missing %d required argument%s: %s",
			exprString(call.Fn), len(missing), plural(len(missing)), strings.Join(missing, ", "))
	}
	return false
}

func describePositionals(callable CallableType) string {
	n := callable.NumPositionalParams()
	if callable.VarargsType() != nil {
		return fmt.Sprintf("accepts %d or more positional argument%s", n, plural(n))
	} else if n == 0 {
		return "does not accept positional arguments"
	}
	quantifier := "exactly"
	for i := 0; i < n; i++ {
		if !callable.IsMandatory(i) {
			quantifier = "no more than"
			break
		}
	}
	return fmt.Sprintf("accepts %s %d positional argument%s", quantifier, n, plural(n))
}

func (c *checker) checkAssignable(lhs, rhs Type, call *syntax.CallExpr, node syntax.Node, what string) bool {
	if lhs != nil && rhs != nil && !AssignableFrom(lhs, rhs, c.ctx) {
		c.errorfUntyped(syntax.Start(node), "in call to '%s()', %s must be '%s', not '%s'%s",
			exprString(call.Fn), what, lhs, rhs, sameNameNote(lhs, rhs))
		return false
	}
	return true
}

// inferComprehension infers the type of a comprehension, given the
// type expected of it (or nil).
func (c *checker) inferComprehension(comp *syntax.Comprehension, want Type) Type {
	// The condition of an if clause narrows the types of the
	// following clauses and the body.
	saved := c.narrowings
	defer func() { c.narrowings = saved }()
	c.endPathNarrowingsIfMutates(comp)
	for _, clause := range comp.Clauses {
		switch clause := clause.(type) {
		case *syntax.ForClause:
			bound := make(map[*resolve.Binding]bool)
			addBoundVars(bound, clause.Vars)
			c.forget(func(k narrowKey) bool { return bound[k.b] })
			c.checkForClause(clause.Vars, clause.X, "comprehension 'for' clause")
		case *syntax.IfClause:
			// Infer only to check. Every type has a truth value.
			c.infer(clause.Cond)
			c.addNarrowings(c.facts(clause.Cond, true))
		}
	}
	// Like a literal, a comprehension creates a new, unaliased value.
	if entry, ok := comp.Body.(*syntax.DictEntry); ok {
		if shape := expectedShape(want); shape != nil {
			return c.checkDictComprehensionShape(entry, shape)
		}
		k, v := expectedMapping(want)
		return DictRvalue(c.check(entry.Key, k), c.check(entry.Value, v))
	}
	return ListRvalue(c.check(comp.Body, expectedElem(want)))
}

// checkForClause checks the vars and the iterable of a for loop or
// comprehension clause, and assigns the vars.
func (c *checker) checkForClause(vars, iterable syntax.Expr, what string) {
	iterType := c.infer(iterable)
	var varsType Type // the type of the value assigned to vars
	switch iterType {
	case Never:
		varsType = Never
	case Any:
		varsType = Any
	default:
		var elems []Type
		for _, t := range Unfold(iterType) {
			// TODO(bazel#28037): introduce an Iterable type, per the spec.
			if t == Any {
				elems = append(elems, Any)
			} else if e, ok := ElemType(collectionView(t, c.ctx)); ok {
				elems = append(elems, e)
			} else {
				c.errorf(syntax.Start(iterable), "%s operand must be an iterable, got '%s'", what, iterType)
			}
		}
		varsType = Union(elems...)
	}
	c.assign(vars, varsType, false)
}

// assign checks the assignment of a value of type rhs to the target lhs.
//
// It records the inferred types of untyped variables, based on their
// first assignment in typed code.
//
// It ends the narrowings of the variables it assigns, and if narrow
// is set, narrows them by the assigned value (see narrowByAssignment).
// (A for loop does not narrow its variables, since its body may not
// be executed.)
//
// The LHS is decomposed syntactically, whereas the RHS has already
// been reduced to a type. This allows (x, y) = [1, 2] to succeed even
// though a list is not assignable to a tuple type.
func (c *checker) assign(lhs syntax.Expr, rhs Type, narrow bool) {
	if c.untypedMode() {
		c.untypedTarget(lhs)
		c.forgetTargets(lhs)
		return
	}
	switch l := lhs.(type) {
	case *syntax.ParenExpr:
		c.assign(l.X, rhs, narrow)
		return
	case *syntax.TupleExpr:
		c.assignSequence(lhs, l.List, rhs, narrow)
		return
	case *syntax.ListExpr:
		c.assignSequence(lhs, l.List, rhs, narrow)
		return
	}

	meet, _ := c.inferTarget(lhs, false)
	for _, t := range meet {
		if !AssignableFrom(t, rhs, c.ctx) {
			c.errorf(syntax.Start(lhs), "cannot assign type '%s' to %s%s", rhs, formatMeet(lhs, meet), sameNameNote(t, rhs))
			break
		}
	}

	id, isVar := lhs.(*syntax.Ident) // (parentheses were removed above)
	if isVar && c.table.BindingType(binding(id)) == nil {
		// Infer the type of an untyped variable from its first
		// assignment (or later, if it is an empty literal).
		c.inferPartial(id, rhs)
	} else {
		c.completeByAssign(lhs, rhs) // e.g. x[k] = v for x = {}
	}
	if isVar {
		c.forgetTargets(id)
		if narrow {
			c.narrowByAssignment(id, rhs)
		}
	}
}

// untypedTarget checks the calls and dot expressions within the
// target of an assignment in untyped code. The assignment itself is
// not checked, and the types of variables are not inferred.
func (c *checker) untypedTarget(lhs syntax.Expr) {
	switch l := lhs.(type) {
	case *syntax.Ident:
		// untyped
	case *syntax.ParenExpr:
		c.untypedTarget(l.X)
	case *syntax.TupleExpr:
		for _, x := range l.List {
			c.untypedTarget(x)
		}
	case *syntax.ListExpr:
		for _, x := range l.List {
			c.untypedTarget(x)
		}
	default:
		c.inferTarget(lhs, false)
	}
}

// sameNameNote returns a note for a message reporting that a value of
// type got is not assignable to type want, if the two types print
// alike, as distinct application-defined types of the same name do.
// Without it, the message would appear to contradict itself.
func sameNameNote(want, got Type) string {
	if want != got && want.String() == got.String() {
		return " (distinct types with the same name)"
	}
	return ""
}

func formatMeet(e syntax.Expr, types []Type) string {
	if len(types) == 1 {
		return fmt.Sprintf("'%s' of type '%s'", exprString(e), types[0])
	}
	quoted := make([]string, len(types))
	for i, t := range types {
		quoted[i] = fmt.Sprintf("'%s'", t)
	}
	return fmt.Sprintf("'%s' which expects a value satisfying all of the %d types [%s]",
		exprString(e), len(types), strings.Join(quoted, ", "))
}

// inferTarget checks that e may be the target of a non-sequence
// assignment (or augmented assignment), and returns the unfolded
// list of types that the assigned value must satisfy (their "meet").
//
// If the target is an index or dot expression whose operand has a
// union type, each possible type must be satisfied. This
// distinguishes the valid x[0] = 1 for x: list[int|str] (a single
// type, int|str) from the invalid y[0] = 1 for y: list[int] |
// list[str] (two types, int and str, the latter not satisfied by 1).
//
// The types of the values that may be assigned to a field or
// constant key may differ from those of the values read from it (see
// [HasSetFieldType] and [HasSetIndexType]). If read is set, as for an
// augmented assignment, inferTarget also returns the unfolded list of
// the types of the target's current value.
func (c *checker) inferTarget(e syntax.Expr, read bool) (meet, current []Type) {
	switch e := e.(type) {
	case *syntax.IndexExpr:
		obj := c.infer(e.X)
		key := c.infer(e.Y)
		if !SetIndexable(obj) {
			c.errorf(syntax.Start(e), "%s of type '%s' does not support item assignment", exprString(e.X), obj)
		}
		if !read {
			return c.inferIndexUnfolded(e, obj, key, true), nil
		}
		current = c.inferIndexUnfolded(e, obj, key, false)
		c.quietly(func() { meet = c.inferIndexUnfolded(e, obj, key, true) })
		return meet, current
	case *syntax.DotExpr:
		obj := c.infer(e.X)
		if !SetFieldable(obj) {
			c.errorf(syntax.Start(e), "%s of type '%s' does not support field assignment", exprString(e.X), obj)
		}
		if !read {
			return c.inferDotUnfolded(e, obj, true), nil
		}
		current = c.inferDotUnfolded(e, obj, false)
		c.quietly(func() { meet = c.inferDotUnfolded(e, obj, true) })
		return meet, current
	case *syntax.Ident:
		// A variable may be assigned any value of its declared
		// type, whatever its current (narrowed) type.
		return []Type{c.unnarrowedTypeOf(e)}, []Type{c.infer(e)}
	case *syntax.ParenExpr:
		return c.inferTarget(e.X, read)
	}
	t := c.infer(e)
	c.errorf(syntax.Start(e), "%s of type '%s' is not a valid target for assignment", exprString(e), t)
	return []Type{Any}, []Type{Any}
}

func (c *checker) assignSequence(lhs syntax.Expr, elems []syntax.Expr, rhs Type, narrow bool) {
	if rhs == Any {
		for _, elem := range elems {
			c.assign(elem, Any, narrow)
		}
		return
	}

	// Transform what may be a union of iterables into a fixed-length
	// tuple of unions; e.g. list[int] | tuple[str, bool] =>
	// tuple[int | str, int | bool]. (Any tuples in the union must
	// have the expected length.)
	// (An application-defined type is unpacked as its collection supertype.)
	unfolded := slices.Clone(Unfold(rhs))
	for i, t := range unfolded {
		unfolded[i] = collectionView(t, c.ctx)
	}
	for _, t := range unfolded {
		if tuple, ok := t.(*FixedTupleType); ok {
			if len(elems) != len(tuple.elems) {
				c.errorf(syntax.Start(lhs), "cannot assign type '%s' to '%s'; want %d-element sequence",
					rhs, exprString(lhs), len(elems))
				return
			}
		} else if !IsCollection(rhs, c.ctx) {
			// TODO(bazel#28043): check for an Iterable type instead.
			c.errorf(syntax.Start(lhs), "cannot assign non-iterable type '%s' to '%s'", rhs, exprString(lhs))
			return
		}
	}
	for i, elem := range elems {
		var types []Type
		for _, t := range unfolded {
			if tuple, ok := t.(*FixedTupleType); ok {
				types = append(types, tuple.elems[i])
			} else if e, ok := ElemType(t); ok {
				types = append(types, e)
			} else if t == Any {
				types = append(types, Any)
			}
		}
		c.assign(elem, Union(types...), narrow)
	}
}

func (c *checker) stmts(stmts []syntax.Stmt) {
	saved := c.narrowings // narrowings within the block end with it
	for _, stmt := range stmts {
		if _, ok := stmt.(*syntax.AssignStmt); !ok {
			c.forgetAssigned(stmt)
		}
		c.stmt(stmt)
		switch stmt := stmt.(type) {
		case *syntax.IfStmt:
			c.narrowAfterIf(stmt)
		case *syntax.AssignStmt:
			if assignsFieldOrIndex(stmt.LHS) {
				c.endPathNarrowings()
			}
		}
	}
	c.narrowings = saved
}

func (c *checker) stmt(stmt syntax.Stmt) {
	switch stmt := stmt.(type) {
	case *syntax.AssignStmt:
		// (Unlike other statements, an assignment ends the
		// narrowings of the variables it assigns only after its
		// operands are evaluated; see stmts.)
		if !c.checks() {
			c.forgetAssigned(stmt)
			return
		}
		if stmt.Op != syntax.EQ {
			// augmented assignment
			// The current value is read with the type of the
			// target, and the result is assigned with the type of
			// the values the target accepts, which may differ (see
			// HasSetFieldType). Each is a list, one element per
			// element of the type of the operand of a dot or index
			// expression; if the lists correspond, each result
			// must be assignable to the corresponding element,
			// and otherwise to all of them.
			op := stmt.Op - syntax.PLUS_EQ + syntax.PLUS // e.g. += => +
			c.completeByAugmentedAssign(stmt)            // e.g. x += [v] for x = []
			meet, current := c.inferTarget(stmt.LHS, true)
			var want Type // e.g. x += [{...}] for x: list[Shape]
			if (op == syntax.PLUS || op == syntax.PIPE) && len(meet) == 1 && !c.untypedMode() {
				want = meet[0]
			}
			var rhs Type
			if shape, ok := want.(*DictShape); ok && op == syntax.PIPE {
				rhs = c.checkShapeOr(stmt.RHS, shape) // d |= {...}
			} else {
				rhs = c.check(stmt.RHS, want)
			}
			var results []Type
			for i, lhsType := range current {
				// TODO(bazel b/141263526): if list += sequence is
				// supported, special-case it here (since list + tuple
				// is an error).
				res := c.inferBinary(stmt.LHS, lhsType, op, stmt.OpPos, stmt.RHS, rhs, true)
				results = append(results, res)
				targets := meet
				if len(meet) == len(current) {
					targets = meet[i : i+1]
				}
				for _, target := range targets {
					if !AssignableFrom(target, res, c.ctx) {
						c.binaryOpError(lhsType, op, stmt.OpPos, rhs, true,
							fmt.Sprintf("cannot update %s with a result value of type '%s'%s", formatMeet(stmt.LHS, meet), res, sameNameNote(target, res)))
						break
					}
				}
			}
			c.forgetAssigned(stmt)
			if id, ok := unparenIdent(stmt.LHS); ok {
				c.narrowByAssignment(id, Union(results...))
			}
		} else {
			// An annotated assignment (x: T = v) declares the
			// type of x, so it does not narrow it.
			want := c.expectedTarget(stmt.LHS)
			c.assign(stmt.LHS, c.check(stmt.RHS, want), stmt.Type == nil)
		}

	case *syntax.ForStmt:
		c.endPathNarrowingsIfMutates(stmt)
		if c.checks() {
			c.checkForClause(stmt.Vars, stmt.X, "'for' loop")
		}
		// Visit the body even in untyped code;
		// it may contain nested typed def statements.
		c.stmts(stmt.Body)

	case *syntax.WhileStmt:
		c.endPathNarrowingsIfMutates(stmt)
		if c.checks() {
			c.infer(stmt.Cond)
		}
		c.narrowed(c.facts(stmt.Cond, true), func() { c.stmts(stmt.Body) })

	case *syntax.DefStmt:
		c.def(stmt)

	case *syntax.IfStmt:
		if c.checks() {
			c.infer(stmt.Cond)
		}
		// Visit the branches even in untyped code;
		// they may contain nested typed def statements.
		c.narrowed(c.facts(stmt.Cond, true), func() { c.stmts(stmt.True) })
		c.narrowed(c.facts(stmt.Cond, false), func() { c.stmts(stmt.False) })

	case *syntax.ExprStmt:
		if !c.checks() {
			return
		}
		// Never indicates an expression with an unreachable value,
		// most commonly a call to fail().
		if c.infer(stmt.X) == Never && len(c.funcs) > 0 {
			c.funcs[len(c.funcs)-1].fails[stmt] = true
		}

	case *syntax.ReturnStmt:
		if !c.checks() {
			return
		}
		f := c.funcs[len(c.funcs)-1]
		want := c.table.resultType(f.fn)
		result := None
		if stmt.Result != nil {
			var expected Type
			if !c.untypedMode() {
				expected = want
			}
			result = c.check(stmt.Result, expected)
		}
		if !AssignableFrom(want, result, c.ctx) {
			pos := stmt.Return
			if stmt.Result != nil {
				pos = syntax.Start(stmt.Result)
			}
			c.errorf(pos, "%s() declares return type '%s' but may return '%s'%s",
				f.fn.Name, want, result, sameNameNote(want, result))
		}
		f.returns[stmt] = true

	case *syntax.LoadStmt, *syntax.TypeAliasStmt, *syntax.VarStmt, *syntax.BranchStmt, *syntax.ClassStmt:
		// Don't descend into children.
	}
}

func (c *checker) def(def *syntax.DefStmt) {
	fn := def.Function.(*resolve.Function)
	state := newFuncState(fn)
	c.funcs = append(c.funcs, state)
	var callable *GeneralCallable
	if c.info != nil || c.table.UsesTypeSyntax(fn) {
		callable = c.table.FuncType(fn)
		// Check default values. Parameter indices of the def and the
		// callable differ: def f(a: T, *, b: U) has 3 parameters but
		// only 2 non-residual parameter types.
		j := 0
		for _, param := range def.Params {
			switch param := param.(type) {
			case *syntax.Ident:
				j++
			case *syntax.BinaryExpr:
				want := callable.ParamType(j)
				t := c.check(param.Y, want)
				if !AssignableFrom(want, t, c.ctx) {
					c.errorf(syntax.Start(param.Y), "%s(): parameter '%s' has default value of type '%s', declares '%s'%s",
						def.Name.Name, param.X.(*syntax.Ident).Name, t, want, sameNameNote(want, t))
				}
				j++
			}
		}
	} else if c.untypedMode() {
		// Check the calls and dot expressions of the default values.
		for _, param := range def.Params {
			if binary, ok := param.(*syntax.BinaryExpr); ok {
				c.infer(binary.Y)
			}
		}
	}

	// Visit the body even in untyped code; it may contain nested typed
	// def statements. This populates the returns and fails sets.
	// Narrowings do not apply within the body, which runs later.
	c.unnarrowed(func() { c.stmts(def.Body) })
	c.reportPartials(state)
	c.funcs = c.funcs[:len(c.funcs)-1]

	if callable != nil {
		if implicit := implicitNoneReturn(def.Body, state); implicit != nil &&
			!AssignableFrom(callable.ResultType(), None, c.ctx) {
			c.errorf(syntax.Start(implicit),
				"%s() declares return type '%s' but may return 'None' implicitly by returning to the caller without executing a 'return' statement",
				def.Name.Name, callable.ResultType())
		}
	}
}

// implicitNoneReturn heuristically determines whether a function
// body ends with an implicit None return, that is, a statement other
// than return or a call to fail(); if so, it returns the statement
// after which the implicit return occurs. It recurses into if
// statements, but does not detect unreachable code, so
//
//	def f() -> int:
//	    return 1
//	    pass
//
// is reported as implicitly returning None after the pass.
func implicitNoneReturn(body []syntax.Stmt, state *funcState) syntax.Stmt {
	last := body[len(body)-1]
	if state.returns[last] || state.fails[last] {
		return nil
	}
	if ifStmt, ok := last.(*syntax.IfStmt); ok {
		// An if statement has an explicit return if it has both
		// branches and both end with an explicit return.
		if len(ifStmt.False) == 0 {
			return ifStmt
		}
		if s := implicitNoneReturn(ifStmt.True, state); s != nil {
			return s
		}
		return implicitNoneReturn(ifStmt.False, state)
	}
	return last
}
