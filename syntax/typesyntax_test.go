// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package syntax_test

import (
	"testing"

	"go.starlark.net/internal/chunkedfile"
	"go.starlark.net/starlarktest"
	"go.starlark.net/syntax"
)

// Tests of the experimental type syntax.

func TestTypeSyntaxParseTrees(t *testing.T) {
	opts := &syntax.FileOptions{TypeSyntax: true}
	for _, test := range []struct {
		input, want string
	}{
		{`x: T`,
			`(VarStmt Name=x Type=T)`},
		{`x: T = 123`,
			`(AssignStmt Op== LHS=x RHS=123 Type=T)`},
		{`x: list[int] = []`,
			`(AssignStmt Op== LHS=x RHS=(ListExpr) Type=(TypeApplyExpr Fn=list Args=(int)))`},
		{`x: dict[str, int | None]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=dict Args=(str (BinaryExpr X=int Op=| Y=None))))`},
		{`x: tuple[int, ...]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=tuple Args=(int (Ellipsis))))`},
		{`x: tuple[()]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=tuple Args=((TupleExpr))))`},
		{`x: Callable[[int, str,], bool]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=Callable Args=((ListExpr List=(int str)) bool)))`},
		{`x: Callable[[], struct[{}]]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=Callable Args=((ListExpr) (TypeApplyExpr Fn=struct Args=((DictExpr))))))`},
		{`x: struct[{"a": int, 'b': list[str],}, ...]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=struct Args=((DictExpr List=((DictEntry Key="a" Value=int) (DictEntry Key="b" Value=(TypeApplyExpr Fn=list Args=(str))))) (Ellipsis))))`},
		{`x: Literal['abc']`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=Literal Args=("abc")))`},
		{`x: str | int | bool`,
			`(VarStmt Name=x Type=(BinaryExpr X=(BinaryExpr X=str Op=| Y=int) Op=| Y=bool))`},
		{`x: (str | int) | bool`,
			`(VarStmt Name=x Type=(BinaryExpr X=(ParenExpr X=(BinaryExpr X=str Op=| Y=int)) Op=| Y=bool))`},
		{"type X = (\n    str\n    | list[(int)]\n)",
			`(TypeAliasStmt Name=X Value=(ParenExpr X=(BinaryExpr X=str Op=| Y=(TypeApplyExpr Fn=list Args=((ParenExpr X=int))))))`},
		// A long union in parentheses may put '|' at the end of each
		// line, as the formatter (package syntax/format) prints it.
		{"type X = (\n    str |\n    list[int] |\n    None\n)",
			`(TypeAliasStmt Name=X Value=(ParenExpr X=(BinaryExpr X=(BinaryExpr X=str Op=| Y=(TypeApplyExpr Fn=list Args=(int))) Op=| Y=None)))`},
		{"x: (\n    str |  # comment\n    int\n) = 1",
			`(AssignStmt Op== LHS=x RHS=1 Type=(ParenExpr X=(BinaryExpr X=str Op=| Y=int)))`},
		{"def f(x: (str |\n          int)) -> (\n    str |\n    None\n): pass",
			`(DefStmt Name=f Params=(x) Body=((BranchStmt Token=pass)) ParamTypes=((ParenExpr X=(BinaryExpr X=str Op=| Y=int))) ResultType=(ParenExpr X=(BinaryExpr X=str Op=| Y=None)))`},
		{`x: tuple[(), (int | None) | str, ((bool))]`,
			`(VarStmt Name=x Type=(TypeApplyExpr Fn=tuple Args=((TupleExpr) (BinaryExpr X=(ParenExpr X=(BinaryExpr X=int Op=| Y=None)) Op=| Y=str) (ParenExpr X=(ParenExpr X=bool)))))`},
		{`def f(a: int, *, b: bool = True, c): pass`,
			`(DefStmt Name=f Params=(a (UnaryExpr Op=*) (BinaryExpr X=b Op== Y=True) c) Body=((BranchStmt Token=pass)) ParamTypes=(int nil bool nil))`},
		{`def f(a, b: int): pass`,
			`(DefStmt Name=f Params=(a b) Body=((BranchStmt Token=pass)) ParamTypes=(nil int))`},
		{`def f(a: int, b, c: str): pass`,
			`(DefStmt Name=f Params=(a b c) Body=((BranchStmt Token=pass)) ParamTypes=(int nil str))`},
		{`def f(*args: int, **kwargs: str): pass`,
			`(DefStmt Name=f Params=((UnaryExpr Op=* X=args) (UnaryExpr Op=** X=kwargs)) Body=((BranchStmt Token=pass)) ParamTypes=(int str))`},
		{`def f() -> int: pass`,
			`(DefStmt Name=f Body=((BranchStmt Token=pass)) ResultType=int)`},
		{`def f[T, U,](x: dict[T, U]) -> dict[U, T]: pass`,
			`(DefStmt Name=f Params=(x) Body=((BranchStmt Token=pass)) TypeParams=(T U) ParamTypes=((TypeApplyExpr Fn=dict Args=(T U))) ResultType=(TypeApplyExpr Fn=dict Args=(U T)))`},
		{`def f(x, y): pass`, // no annotations => nil ParamTypes
			`(DefStmt Name=f Params=(x y) Body=((BranchStmt Token=pass)))`},
		{`lambda x: x`,
			`(ExprStmt X=(LambdaExpr Params=(x) Body=x))`},
		{`type X = list`,
			`(TypeAliasStmt Name=X Value=list)`},
		{`type my_nullable_dict[T, U] = dict[T, U] | None`,
			`(TypeAliasStmt Name=my_nullable_dict Params=(T U) Value=(BinaryExpr X=(TypeApplyExpr Fn=dict Args=(T U)) Op=| Y=None))`},
		{`type = type.type(type)`, // 'type' is a soft keyword
			`(AssignStmt Op== LHS=type RHS=(CallExpr Fn=(DotExpr X=type Name=type) Args=(type)))`},
		{`type type = type`,
			`(TypeAliasStmt Name=type Value=type)`},
		{`cast(list[int], foo())`,
			`(ExprStmt X=(CastExpr Type=(TypeApplyExpr Fn=list Args=(int)) X=(CallExpr Fn=foo)))`},
		{`cast(int, x,)`,
			`(ExprStmt X=(CastExpr Type=int X=x))`},
		{`cast(list, x) += cast(list[list], (cast(struct, y)).foo())[cast(int, z)]`,
			`(AssignStmt Op=+= LHS=(CastExpr Type=list X=x) RHS=(IndexExpr X=(CastExpr Type=(TypeApplyExpr Fn=list Args=(list)) X=(CallExpr Fn=(DotExpr X=(ParenExpr X=(CastExpr Type=struct X=y)) Name=foo))) Y=(CastExpr Type=int X=z)))`},
		{`isinstance(foo(), list | tuple)`,
			`(ExprStmt X=(IsInstanceExpr X=(CallExpr Fn=foo) Type=(BinaryExpr X=list Op=| Y=tuple)))`},
		{`isinstance(x, tuple,)`,
			`(ExprStmt X=(IsInstanceExpr X=x Type=tuple))`},
	} {
		f, err := opts.Parse("foo.star", test.input, 0)
		if err != nil {
			t.Errorf("parse `%s` failed: %v", test.input, stripPos(err))
			continue
		}
		if got := treeString(f.Stmts[0]); test.want != got {
			t.Errorf("parse `%s` = %s, want %s", test.input, got, test.want)
		}
	}
}

// TestTypeSyntaxTolerant tests FileOptions.TolerateInvalidTypes.
func TestTypeSyntaxTolerant(t *testing.T) {
	opts := &syntax.FileOptions{TypeSyntax: true, TolerateInvalidTypes: true}
	for _, test := range []struct {
		input, want string
	}{
		{`x: (lambda x: x)`,
			`(VarStmt Name=x Type=(ParenExpr X=(LambdaExpr Params=(x) Body=x)))`},
		{`x: (lambda x: x) = 123`,
			`(AssignStmt Op== LHS=x RHS=123 Type=(ParenExpr X=(LambdaExpr Params=(x) Body=x)))`},
		{`type X = lambda x: x`,
			`(TypeAliasStmt Name=X Value=(LambdaExpr Params=(x) Body=x))`},
		// Annotations do not consume adjacent params.
		{`def f(p1: x, p2): pass`,
			`(DefStmt Name=f Params=(p1 p2) Body=((BranchStmt Token=pass)) ParamTypes=(x nil))`},
		{`def f(p1: g(1)[2]): pass`,
			`(DefStmt Name=f Params=(p1) Body=((BranchStmt Token=pass)) ParamTypes=((IndexExpr X=(CallExpr Fn=g Args=(1)) Y=2)))`},
	} {
		f, err := opts.Parse("foo.star", test.input, 0)
		if err != nil {
			t.Errorf("parse `%s` failed: %v", test.input, stripPos(err))
			continue
		}
		if got := treeString(f.Stmts[0]); test.want != got {
			t.Errorf("parse `%s` = %s, want %s", test.input, got, test.want)
		}
	}

	// Type checking disables tolerance.
	opts = &syntax.FileOptions{TypeSyntax: true, TolerateInvalidTypes: true, StaticTypeCheck: true}
	if _, err := opts.Parse("foo.star", "x: (lambda x: x)", 0); err == nil {
		t.Errorf("tolerant parse succeeded despite StaticTypeCheck")
	}
}

// TestTypeSyntaxDisabled checks that without FileOptions.TypeSyntax,
// cast and isinstance are ordinary identifiers.
func TestTypeSyntaxDisabled(t *testing.T) {
	for _, test := range []struct {
		input, want string
	}{
		{`cast(list[str], foo())`,
			`(ExprStmt X=(CallExpr Fn=cast Args=((IndexExpr X=list Y=str) (CallExpr Fn=foo))))`},
		{`isinstance(x, T)`,
			`(ExprStmt X=(CallExpr Fn=isinstance Args=(x T)))`},
	} {
		f, err := syntax.Parse("foo.star", test.input, 0)
		if err != nil {
			t.Errorf("parse `%s` failed: %v", test.input, stripPos(err))
			continue
		}
		if got := treeString(f.Stmts[0]); test.want != got {
			t.Errorf("parse `%s` = %s, want %s", test.input, got, test.want)
		}
	}
}

func TestTypeSyntaxParseErrors(t *testing.T) {
	for _, test := range []struct {
		file string
		opts *syntax.FileOptions
	}{
		{"testdata/typesyntax_errors.star", &syntax.FileOptions{TypeSyntax: true}},
		{"testdata/typesyntax_disabled.star", &syntax.FileOptions{}},
	} {
		filename := starlarktest.DataFile("syntax", test.file)
		for _, chunk := range chunkedfile.Read(filename, t) {
			_, err := test.opts.Parse(filename, chunk.Source, 0)
			switch err := err.(type) {
			case nil:
				// ok
			case syntax.Error:
				chunk.GotError(int(err.Pos.Line), err.Msg)
			default:
				t.Error(err)
			}
			chunk.Done()
		}
	}
}
