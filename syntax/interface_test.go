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

// Tests of the syntax of interface files.

func TestInterfaceParseTrees(t *testing.T) {
	opts := &syntax.FileOptions{InterfaceFile: true}
	for _, test := range []struct {
		input, want string
	}{
		{`x: T`,
			`(VarStmt Name=x Type=T)`},
		{`def f(x: int = ...) -> str: ...`,
			`(DefStmt Name=f Params=((BinaryExpr X=x Op== Y=(Ellipsis))) Body=((ExprStmt X=(Ellipsis))) ParamTypes=(int) ResultType=str)`},
		{"def f():\n  \"doc\"\n  ...",
			`(DefStmt Name=f Body=((ExprStmt X="doc") (ExprStmt X=(Ellipsis))))`},
		{`class C: ...`,
			`(ClassStmt Name=C Body=((ExprStmt X=(Ellipsis))))`},
		{"class C(Mapping[str, Any], total=False):\n  x: int\n  \"doc\"",
			`(ClassStmt Name=C Bases=((TypeApplyExpr Fn=Mapping Args=(str Any)) (BinaryExpr X=total Op== Y=False)) Body=((VarStmt Name=x Type=int) (ExprStmt X="doc")))`},
		{"class C:\n  @property\n  def x(self) -> int: ...\n  @x.setter\n  def x(self, v: int) -> None: ...",
			`(ClassStmt Name=C Body=((DefStmt Name=x Params=(self) Body=((ExprStmt X=(Ellipsis))) ResultType=int Decorators=((Decorator X=property))) (DefStmt Name=x Params=(self v) Body=((ExprStmt X=(Ellipsis))) ParamTypes=(nil int) ResultType=None Decorators=((Decorator X=(DotExpr X=x Name=setter))))))`},
		{`W = TypedDict("W", {"a-b": int | None, "c": list[str]}, total=False)`,
			`(AssignStmt Op== LHS=W RHS=(CallExpr Fn=TypedDict Args=("W" (DictExpr List=((DictEntry Key="a-b" Value=(BinaryExpr X=int Op=| Y=None)) (DictEntry Key="c" Value=(TypeApplyExpr Fn=list Args=(str))))) (BinaryExpr X=total Op== Y=False))))`},
		{`X = Y`,
			`(AssignStmt Op== LHS=X RHS=Y)`},
	} {
		f, err := opts.Parse("foo.stari", test.input, 0)
		if err != nil {
			t.Errorf("parse `%s` failed: %v", test.input, err)
			continue
		}
		if got := treeString(f.Stmts[0]); test.want != got {
			t.Errorf("parse `%s` = %s, want %s", test.input, got, test.want)
		}
	}
}

func TestInterfaceParseErrors(t *testing.T) {
	filename := starlarktest.DataFile("syntax", "testdata/interface_errors.star")
	opts := &syntax.FileOptions{InterfaceFile: true}
	for _, chunk := range chunkedfile.Read(filename, t) {
		_, err := opts.Parse(filename, chunk.Source, 0)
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

// TestInterfaceSyntaxOnlyInInterfaceFiles checks that the interface
// file syntax is rejected in ordinary files.
func TestInterfaceSyntaxOnlyInInterfaceFiles(t *testing.T) {
	opts := &syntax.FileOptions{TypeSyntax: true}
	for _, src := range []string{
		"class C: pass",
		"@property\ndef f(): pass",
		"def f(): ...",
		"X = TypedDict('X', {'a': int})",
	} {
		_, err := opts.Parse("foo.star", src, 0)
		if src == "X = TypedDict('X', {'a': int})" {
			// An ordinary call (whose dict values are expressions).
			if err != nil {
				t.Errorf("parse %q: %v", src, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("parse %q succeeded, want error", src)
		}
	}
}
