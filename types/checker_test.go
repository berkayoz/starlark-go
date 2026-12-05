// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"sort"
	"strings"
	"testing"

	"go.starlark.net/internal/chunkedfile"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// TestCheckFiles type-checks each chunk of testdata/checker.star and
// compares the errors with the expectations; see the file for details.
func TestCheckFiles(t *testing.T) {
	const filename = "testdata/checker.star"
	for _, chunk := range chunkedfile.Read(filename, t) {
		h := newHarness(t)
		if strings.Contains(chunk.Source, "option:foo") {
			useFooModule(h)
		}
		if strings.Contains(chunk.Source, "option:collections") {
			useCollectionsModule(h)
		}
		if strings.Contains(chunk.Source, "option:untypedcalls") {
			useUntypedCallsModule(h)
		}
		if strings.Contains(chunk.Source, "option:records") {
			useRecordsModule(h)
		}
		for line, msgs := range checkErrors(h, filename, chunk.Source) {
			// chunkedfile permits one expectation per line,
			// so match the errors on a line together.
			chunk.GotError(line, strings.Join(msgs, "\n"))
		}
		chunk.Done()
	}
}

// checkErrors parses, resolves, tags, and checks a file, and returns
// its errors (with positions) grouped by line.
func checkErrors(h *harness, filename, src string) map[int][]string {
	errs := make(map[int][]string)
	add := func(pos syntax.Position, msg string) {
		errs[int(pos.Line)] = append(errs[int(pos.Line)], pos.String()+": "+msg)
	}
	f, err := h.opts.Parse(filename, src, 0)
	if err != nil {
		e := err.(syntax.Error)
		add(e.Pos, e.Msg)
		return errs
	}
	if err := resolve.File(f, h.module.isPredeclared, isUniversal); err != nil {
		for _, e := range err.(resolve.ErrorList) {
			add(e.Pos, e.Msg)
		}
		return errs
	}
	table := types.Tag(f, h.module, h.loader)
	if len(table.Errors()) == 0 {
		types.Check(f, table, h.module)
	}
	for _, e := range table.Errors() {
		add(e.Pos, e.Msg)
	}
	for _, msgs := range errs {
		sort.Strings(msgs) // deterministic order
	}
	return errs
}

func TestCheckerInferIdentifier(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x", "x: int", types.Int},
	})
}

func TestCheckerUnannotatedVarIsAnyType(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x", "x = 'ignored'", types.Any},
	})
}

func TestCheckerInferLiterals(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"'abc'", "", types.Str},
		{"123", "", types.Int},
		{"1.0", "", types.Float},
	})
}

func TestCheckerAssignmentRvalueInference(t *testing.T) {
	h := newHarness(t)

	runInferAfterCheckTests(t, h, []inferTest{
		// If the LHS is untyped, it's inferred to be the recursively lvalue version of the RHS type.
		// (The results are not ListRvalue or DictRvalue.)
		{"x", joinLines("x = [1, 2, 3]", "_: Any  # ensure toplevel code is type-checked"), types.List(types.Int)},
		{"x", joinLines("x = {'a': 1}", "_: Any  # ensure toplevel code is type-checked"), types.Dict(types.Str, types.Int)},
		{"x", joinLines("x = [{'a': 1}] if 1 == 0 else {'b': [2, 3]}", "_: Any  # ensure toplevel code is type-checked"),
			types.Union(
				types.List(types.Dict(types.Str, types.Int)),
				types.Dict(types.Str, types.List(types.Int)))},
	})
}

func TestCheckerSequenceAssignment(t *testing.T) {
	h := newHarness(t)

	runInferAfterCheckTests(t, h, []inferTest{
		// Any and unions
		{"x, y", "z: Any; x, y = z", types.Tuple(types.Any, types.Any)},
		{"x, y", "z: list[int] | tuple[int, str]; x, y = z", types.Tuple(types.Int, types.Union(types.Int, types.Str))},
		{"x, y", "z: list[int] | Any; x, y = z", types.Tuple(types.Union(types.Int, types.Any), types.Union(types.Int, types.Any))},
	})
}

func TestCheckerSequenceAssignmentOrderOfOperations(t *testing.T) {
	h := newHarness(t)

	runInferAfterCheckTests(t, h, []inferTest{
		{"x", joinLines("_: Any  # ensure toplevel code is type-checked", "x, x[0] = ([1], 2)"), types.List(types.Int)},
	})
}

func TestCheckerInferDot(t *testing.T) {
	h := newHarness(t)
	useFooModule(h)

	runInferTests(t, h, []inferTest{
		{"o.f", "o: Foo[int]", types.Int},
		{"o.f", "o: Foo[str] | MutableFoo[int|bool]", types.Union(types.Str, types.Int, types.Bool)},
		{"o.f", "o: Any", types.Any},
		{"o.f", "o: struct[{'f': int}]", types.Int},
		{"o.g", "o: struct[{'f': int}, ...]", types.Any},
		{"o.f + o.g", "o: struct[{'f': int, 'g': float}]", types.Float},

		{"never.f", "never: Never", types.Never},
	})
}

func TestCheckerInferIndexAny(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"a[123]", "a: Any", types.Any},
	})
}

func TestCheckerInferIndexNever(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"never[123]", "never: Never", types.Never},
		{"never['abc']", "never: Never", types.Never},
	})
}

func TestCheckerInferIndexDict(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// Exact key type match.
		{"d['abc']", "d: dict[str, int]", types.Int},
		// Match based on subtyping.
		{"d[s]", "d: dict[object, int]; s: str", types.Int},
		// Bypass key type constraint using Any.
		{"d[a]", "d: dict[str, int]; a: Any", types.Int},
		// Never is a subtype of any possible key type.
		{"d[never]", "d: dict[str, int]; never: Never", types.Int},
	})
}

func TestCheckerInferIndexList(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"arr[123]", "arr: list[str]", types.Str},
		{"arr[a]", "arr: list[str]; a: Any", types.Str},
		{"arr[never]", "arr: list[str]; never: Never", types.Str},
	})
}

func TestCheckerInferIndexStr(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"s[123]", "s: str", types.Str},
		{"s[a]", "s: str; a: Any", types.Str},
		{"s[never]", "s: str; never: Never", types.Str},
	})
}

func TestCheckerInferIndexTuple(t *testing.T) {
	h := newHarness(t)

	// Index can't be statically determined.
	unionType := types.Union(types.Int, types.Str, types.Bool)

	runInferTests(t, h, []inferTest{
		// Statically knowable index in-range.
		{"t[1]", "t: tuple[int, str, bool]", types.Str},
		{"t[-1]", "t: tuple[int, str, bool]", types.Bool},
		// Index into unknown-length homogeneous tuples.
		{"t[1]", "t: tuple[int, ...]", types.Int},
		{"t[n]", "t: tuple[int, ...]; n: Any", types.Int},
		{"t[n]", "t: tuple[int, str, bool]; n: int", unionType},
		{"t[a]", "t: tuple[int, str, bool]; a: Any", unionType},
		{"t[never]", "t: tuple[int, str, bool]; never: Never", unionType},
	})
}

func TestCheckerInferIndexUnion(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"u[1]", "u: str | list[int] | tuple[float, ...] | tuple[Any, bool]", types.Union(types.Str, types.Int, types.Float, types.Bool)},
		{"u['abc']", "u: dict[str, int] | dict[Any, float]", types.Numeric},
	})
}

func TestCheckerInferSlice(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x[1:2]", "x: str", types.Str},
		{"x[1:]", "x: list[int]", types.List(types.Int)},
		{"x[y:z:w]", "x: Sequence[str] | Any; y: Any; z: Any; w: Any", types.Union(types.Sequence(types.Str), types.Any)},

		// Never can be sliced and used as a slice index.
		{"never[1:2]", "never: Never", types.Never},
		{"x[never:never:never]", "x: list[int]; never: Never", types.List(types.Int)},
	})
}

func TestCheckerInferSliceTupleIndices(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x[0:4:1]", "x: tuple[int, str, bool]", types.Tuple(types.Int, types.Str, types.Bool)},
		{"x[:]", "x: tuple[int, str, bool]", types.Tuple(types.Int, types.Str, types.Bool)},
		{"x[1:3]", "x: tuple[int, str, bool]", types.Tuple(types.Str, types.Bool)},
		{"x[-9999:2]", "x: tuple[int, str, bool]", types.Tuple(types.Int, types.Str)},
		{"x[1:9999]", "x: tuple[int, str, bool]", types.Tuple(types.Str, types.Bool)},
		{"x[-3::2]", "x: tuple[int, str, bool]", types.Tuple(types.Int, types.Bool)},
		{"x[::-1]", "x: tuple[int, str, bool]", types.Tuple(types.Bool, types.Str, types.Int)},
		{"x[-1:-4:-2]", "x: tuple[int, str, bool]", types.Tuple(types.Bool, types.Int)},

		{"x[0:99:9]", "x: tuple[int | str, ...]", types.HomogeneousTuple(types.Union(types.Int, types.Str))},
		{"x[y:]", "x: tuple[int, str, bool]; y: int", types.HomogeneousTuple(types.Union(types.Int, types.Str, types.Bool))},
	})
}

func TestCheckerInferDict(t *testing.T) {
	h := newHarness(t)
	// Heterogeneous case.
	unionType := types.Union(types.Str, types.Int)

	runInferTests(t, h, []inferTest{
		// Empty case.
		{"{}", "", types.DictRvalue(types.Never, types.Never)},
		// Homogeneous case.
		{"{'a': 1, 'b': 2}", "", types.DictRvalue(types.Str, types.Int)},
		{"{'a': 'abc', 1: 123}", "", types.DictRvalue(unionType, unionType)},
	})
}

func TestCheckerInferList(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// Empty case.
		{"[]", "", types.ListRvalue(types.Never)},
		// Homogeneous case.
		{"[1, 2, 3]", "", types.ListRvalue(types.Int)},
		// Heterogeneous case.
		{"[1, 'a']", "", types.ListRvalue(types.Union(types.Int, types.Str))},
	})
}

func TestCheckerInferTuple(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// Empty case.
		{"()", "", types.EmptyTuple},
		// Fixed-length with homogeneous elements.
		{"(1, 2, 3)", "", types.Tuple(types.Int, types.Int, types.Int)},
		// Fixed-length with heterogeneous elements.
		{"(1, 'a')", "", types.Tuple(types.Int, types.Str)},
	})
}

func TestCheckerInferUnaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// NOT is always boolean.
		{"not x", "x: bool", types.Bool},
		{"not x", "x: Any", types.Bool},
		{"not x", "x: list[int] | str", types.Bool},
		// ... except for Never
		{"not never", "never: Never", types.Never},

		// The remaining unary operators preserve the type of their operand.
		{"-i", "i: int", types.Int},
		{"-42", "", types.Int},
		{"-x", "x: float", types.Float},
		{"-99.9", "", types.Float},
		{"-x", "x: int", types.Int},
		{"-x", "x: Any", types.Any},
		{"-x", "x: int | float", types.Numeric},
		{"-never", "never: Never", types.Never},

		{"+i", "i: int", types.Int},
		{"+42", "", types.Int},
		{"+x", "x: float", types.Float},
		{"+99.9", "", types.Float},
		{"+x", "x: Any", types.Any},
		{"+x", "x: int | float", types.Numeric},
		{"+never", "never: Never", types.Never},

		{"~i", "i: int", types.Int},
		{"~1", "", types.Int},
		{"~x", "x: Any", types.Any},
		{"~never", "never: Never", types.Never},
	})
}

func TestCheckerInferAndOr(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x and y", "x: int; y: int", types.Int},
		{"x or y", "x: str; y: str", types.Str},
		{"x and y", "x: int; y: str", types.Union(types.Int, types.Str)},
		{"x or y", "x: int; y: str", types.Union(types.Int, types.Str)},
		{"x and y", "x: int | float; y: int | bool", types.Union(types.Int, types.Float, types.Bool)},
		{"x or y", "x: list[int]; y: list[str]", types.Union(types.List(types.Int), types.List(types.Str))},
	})
}

func TestCheckerInferAndOrNever(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// Never and/or non-Never -> Never
		{"never and x", "never: Never; x: int", types.Never},
		{"never and x", "never: Never; x: Any", types.Never},
		{"never or x", "never: Never; x: str", types.Never},
		{"never or x", "never: Never; x: Any", types.Never},

		// non-Never and/or Never -> non-Never
		{"x and never", "x: int; never: Never", types.Int},
		{"x and never", "x: Any; never: Never", types.Any},
		{"x or never", "x: str; never: Never", types.Str},
		{"x or never", "x: Any; never: Never", types.Any},
	})
}

func TestCheckerInferEquality(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x == y", "x: int; y: str", types.Bool},
		{"x != y", "x: int; y: str", types.Bool},
		{"x == y", "x: int | float; y: str | bool", types.Bool},
		{"x != y", "x: int | float; y: str | bool", types.Bool},
		{"x == y", "x: int; y: Any", types.Bool},
		{"x != y", "x: Any; y: str", types.Bool},
		{"x == y", "x: Any; y: Any", types.Bool},
		{"x != y", "x: Any; y: Any", types.Bool},

		// Never on either side -> Never (takes precedence over Any)
		{"never == y", "never: Never; y: Any", types.Never},
		{"never != y", "never: Never; y: str", types.Never},
		{"x == never", "x: int; never: Never", types.Never},
		{"x != never", "x: Any; never: Never", types.Never},
	})
}

func TestCheckerInferComparison(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x < y", "x: int; y: float", types.Bool},
		{"x >= y", "x: bool; y: bool", types.Bool},
		{"x <= y", "x: str; y: str", types.Bool},

		// Any inference
		{"x < y", "x: Any; y: Any", types.Bool},
		{"x >= y", "x: Any; y: int", types.Bool},
		{"x <= y", "x: str; y: Any", types.Bool},

		// Never on either side -> Never (takes precedence over Any)
		{"never < y", "never: Never; y: Any", types.Never},
		{"never >= y", "never: Never; y: int", types.Never},
		{"x < never", "x: str; never: Never", types.Never},
		{"x >= never", "x: Any; never: Never", types.Never},

		// Unions
		{"x < y", "x: int | float; y: float", types.Bool},
		{"x >= y", "x: int; y: int | float", types.Bool},
		{"x >= y", "x: Any; y: int | list[str]", types.Bool},
		{"x < y", "x: int | str; y: Any", types.Bool},

		// Compound types
		{"(1, 2) >= (3, 4)", "", types.Bool},
		{"t1 <= t2", "t1: tuple[int, float]; t2: tuple[int, ...]", types.Bool},
		{"x < y", "x: list[int]; y: list[int|float]", types.Bool},
		{"x <= y", "x: list[int|float]; y: list[float|int]", types.Bool},
		{"x > y", "x: tuple[str, int]; y: tuple[str]", types.Bool},
		{"x <= y", "x: list[tuple[str, int]]; y: list[tuple[Any, float]]", types.Bool},
		// Lists of Never are always comparable to other lists
		{"[] < [1]", "", types.Bool},
		{"['a'] >= []", "", types.Bool},
		{"[] > []", "", types.Bool},
	})
}

func TestCheckerInferPlusBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// numeric addition
		{"x + y", "x: int; y: int", types.Int},
		{"x + y", "x: int; y: float", types.Float},
		{"x + y", "x: float; y: int | float", types.Float},

		// concatenation
		{"'hello' + 'world'", "", types.Str},
		{"[] + []", "", types.ListRvalue(types.Never)},
		{"[] + [1]", "", types.ListRvalue(types.Int)},
		{"['hello'] + []", "", types.ListRvalue(types.Str)},
		{"[1, 2.0] + [3, 'four']", "", types.ListRvalue(types.Union(types.Int, types.Float, types.Str))},
		{"x + y", "x: list[int]; y: list[int]", types.ListRvalue(types.Int)},
		{"x + y", "x: tuple[int, float]; y: tuple[int, str]", types.Tuple(types.Int, types.Float, types.Int, types.Str)},
		{"x + y", "x: tuple[int, float]; y: tuple[bool, ...]", types.HomogeneousTuple(types.Union(types.Int, types.Float, types.Bool))},
		{"x + y", "x: tuple[()]; y: tuple[bool, ...]", types.HomogeneousTuple(types.Bool)},
		{"x + y", "x: tuple[int, ...]; y: tuple[bool, ...]", types.HomogeneousTuple(types.Union(types.Int, types.Bool))},
		{"x + y", "x: tuple[int, ...]; y: tuple[()]", types.HomogeneousTuple(types.Int)},

		// Any inference
		{"x + y", "x: Any; y: Any", types.Any},

		// TODO: #28037 - the following cases can be tightened to int | float
		{"x + y", "x: Any; y: int", types.Any},
		{"x + y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to float
		{"x + y", "x: Any; y: float", types.Any},
		{"x + y", "x: float; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to str
		{"x + y", "x: Any; y: str", types.Any},
		{"x + y", "x: str; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to list[str]
		{"x + y", "x: Any; y: list[str]", types.Any},
		{"x + y", "x: list[int]; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to "tuple of indeterminable shape".
		{"x + y", "x: Any; y: tuple[str]", types.Any},
		{"x + y", "x: tuple[int, int]; y: Any", types.Any},
		// TODO: #28037 - the following can be tightened to int | float | str.
		{"x + y", "x: Any; y: int | str", types.Any},
		// TODO: #28037 - the following can be tightened to list[Any] | float
		{"x + y", "x: list[int] | float; y: Any", types.Any},
		// TODO: #28037 - the following cases should fail
		{"x + y", "x: Any; y: bool", types.Any},
		{"x + y", "x: bool; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never + y", "never: Never; y: Any", types.Never},
		{"never + y", "never: Never; y: dict", types.Never},
		{"x + never", "x: Any; never: Never", types.Never},
		{"x + never", "x: set; never: Never", types.Never},
	})
}

func TestCheckerInferPipeBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x | y", "x: int; y: int", types.Int},
		{"x | y", "x: dict[str, bool]; y: dict[int, float]", types.DictRvalue(types.Union(types.Str, types.Int), types.Union(types.Bool, types.Float))},
		{"x | y", "x: set[int]; y: set[str]", types.Set(types.Union(types.Int, types.Str))},
		// TODO: #28037 - add a test for a union with a set[Never] once we can construct empty sets in
		// test machinery.

		// Any inference
		{"x | y", "x: Any; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to int
		{"x | y", "x: Any; y: int", types.Any},
		{"x | y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to dict[Any, Any]
		{"x | y", "x: Any; y: dict[str, int]", types.Any},
		{"x | y", "x: dict[str, int]; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to set[Any]
		{"x | y", "x: Any; y: set[int]", types.Any},
		{"x | y", "x: set[str]; y: Any", types.Any},
		// TODO: #28037 - the following can be tightened to int | set[Any]
		{"x | y", "x: Any; y: int | set[str]", types.Any},
		// TODO: #28037 - the following can be tightened to dict[Any, Any] | set[Any]
		{"x | y", "x: Any; y: dict[str, str] | set[str]", types.Any},
		// TODO: #28037 - the following cases should fail
		{"x | y", "x: Any; y: int | bool", types.Any},
		{"x | y", "x: int | bool; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never | y", "never: Never; y: Any", types.Never},
		{"never | y", "never: Never; y: float", types.Never},
		{"x | never", "x: Any; never: Never", types.Never},
		{"x | never", "x: bool; never: Never", types.Never},
	})
}

func TestCheckerInferAmpersandBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x & y", "x: int; y: int", types.Int},
		// TODO: #28037 - tighter inference for set intersections.
		{"x & y", "x: set[str|int]; y: set[str|bool]", types.Set(types.Union(types.Str, types.Int))},

		// Any inference
		{"x & y", "x: Any; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to int
		{"x & y", "x: Any; y: int", types.Any},
		{"x & y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to set[Any]
		{"x & y", "x: Any; y: set[int]", types.Any},
		{"x & y", "x: set[str]; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never & y", "never: Never; y: Any", types.Never},
		{"never & y", "never: Never; y: float", types.Never},
		{"x & never", "x: Any; never: Never", types.Never},
		{"x & never", "x: str; never: Never", types.Never},
	})
}

func TestCheckerInferCaretBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x ^ y", "x: int; y: int", types.Int},
		{"x ^ y", "x: set[str|int]; y: set[str|bool]", types.Set(types.Union(types.Str, types.Int, types.Bool))},

		// Any inference
		{"x ^ y", "x: Any; y: Any", types.Any},
		// TODO: #28037 - the following can be tightened to int
		{"x ^ y", "x: Any; y: int", types.Any},
		{"x ^ y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following can be tightened to set[Any]
		{"x ^ y", "x: Any; y: set[int]", types.Any},
		{"x ^ y", "x: set[str]; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never ^ y", "never: Never; y: Any", types.Never},
		{"never ^ y", "never: Never; y: float", types.Never},
		{"x ^ never", "x: Any; never: Never", types.Never},
		{"x ^ never", "x: str; never: Never", types.Never},
	})
}

func TestCheckerInferBitshiftBinaryOperators(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x << y", "x: int; y: int", types.Int},
		{"x >> y", "x: int; y: int", types.Int},

		// Any inference
		{"x << y", "x: Any; y: Any", types.Any},
		// TODO: #28037 - can be tightened to int
		{"x >> y", "x: Any; y: int", types.Any},
		{"x << y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following should fail
		{"x << y", "x: Any; y: bool", types.Any},
		{"x >> y", "x: bool; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never >> y", "never: Never; y: Any", types.Never},
		{"never << y", "never: Never; y: float", types.Never},
		{"x >> never", "x: Any; never: Never", types.Never},
		{"x << never", "x: bool; never: Never", types.Never},
	})
}

func TestCheckerInferMinusBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x - y", "x: int; y: int", types.Int},
		{"x - y", "x: int; y: float", types.Float},
		{"x - y", "x: float; y: int | float", types.Float},
		{"x - y", "x: set[str|int]; y: set[str|bool]", types.Set(types.Union(types.Str, types.Int))},

		// Any inference
		{"x - y", "x: Any; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to int | float
		{"x - y", "x: Any; y: int", types.Any},
		{"x - y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to float
		{"x - y", "x: Any; y: float", types.Any},
		{"x - y", "x: float; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to set[Any]
		{"x - y", "x: Any; y: set[int]", types.Any},
		{"x - y", "x: set[str]; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never - y", "never: Never; y: Any", types.Never},
		{"never - y", "never: Never; y: str", types.Never},
		{"x - never", "x: Any; never: Never", types.Never},
		{"x - never", "x: bool; never: Never", types.Never},
	})
}

func TestCheckerInferStarBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// numeric multiplication
		{"x * y", "x: int; y: int", types.Int},
		{"x * y", "x: int; y: float", types.Float},
		{"x * y", "x: float; y: int | float", types.Float},

		// string repetition
		{"'hello' * 2", "", types.Str},
		{"2 * 'bye'", "", types.Str},

		// list repetition
		{"[1, 2.0] * 2", "", types.ListRvalue(types.Union(types.Int, types.Float))},
		{"2 * [1, 2.0]", "", types.ListRvalue(types.Union(types.Int, types.Float))},
		// preserve list type even when the returned list is size 0
		{"[1, 2.0] * 0", "", types.ListRvalue(types.Union(types.Int, types.Float))},
		{"0 * [1, 2.0]", "", types.ListRvalue(types.Union(types.Int, types.Float))},
		{"x * y", "x: int; y: list[int]", types.ListRvalue(types.Int)},

		// tuple repetition
		{"x * 2", "x: tuple[int, float]", types.Tuple(types.Int, types.Float, types.Int, types.Float)},
		{"2 * x", "x: tuple[int, float]", types.Tuple(types.Int, types.Float, types.Int, types.Float)},
		{"x * 2", "x: tuple[int, ...]", types.HomogeneousTuple(types.Int)},
		{"2 * x", "x: tuple[int, ...]", types.HomogeneousTuple(types.Int)},
		{"x * 0", "x: tuple[int, float]", types.EmptyTuple},
		{"0 * x", "x: tuple[int, float]", types.EmptyTuple},
		{"x * 0", "x: tuple[int, ...]", types.EmptyTuple},
		{"0 * x", "x: tuple[int, ...]", types.EmptyTuple},
		{"x * -1", "x: tuple[str]", types.EmptyTuple},
		{"-1 * x", "x: tuple[str]", types.EmptyTuple},
		{"x * -1", "x: tuple[str, ...]", types.EmptyTuple},
		{"-1 * x", "x: tuple[str, ...]", types.EmptyTuple},
		{"x * y", "x: int; y: tuple[int]", types.HomogeneousTuple(types.Int)},
		{"x * y", "x: int; y: tuple[int, ...]", types.HomogeneousTuple(types.Int)},
		// A long repetition yields the homogeneous type rather than a huge fixed-length one.
		{"x * 2000000000", "x: tuple[int, str]", types.HomogeneousTuple(types.Union(types.Int, types.Str))},
		{"x * 2000000000", "x: tuple[()]", types.EmptyTuple},

		// Any inference
		{"x * y", "x: Any; y: Any", types.Any},
		// The next 2 cases are tricky - that `Any` could be numeric, str, list, or tuple!
		// TODO: #28037 - can be tightened to "int | float | str | list | tuple of any shape"
		{"x * y", "x: Any; y: int", types.Any},
		{"x * y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to float
		{"x * y", "x: Any; y: float", types.Any},
		{"x * y", "x: float; y: Any", types.Any},
		// TODO: #28037 - the following cases can be tightened to str
		{"x * y", "x: Any; y: str", types.Any},
		{"x * y", "x: str; y: Any", types.Any},
		// TODO: #28037 - can be tightened to list[str]
		{"x * y", "x: Any; y: list[str]", types.Any},
		// TODO: #28037 - can be tightened to list[int]
		{"x * y", "x: list[int]; y: Any", types.Any},
		// TODO: #28037 - can be tightened to tuple[str, ...]
		{"x * y", "x: Any; y: tuple[str]", types.Any},
		// TODO: #28037 - can be tightened to tuple[int, ...]
		{"x * y", "x: tuple[int, int]; y: Any", types.Any},
		// TODO: #28037 - can be tightened to float | str
		{"x * y", "x: Any; y: float|str", types.Any},
		// TODO: #28037 - can be tightened to list[str] | str
		{"x * y", "x: list[str]|str; y: Any", types.Any},
		// TODO: #28037 - the following cases should fail
		{"x * y", "x: Any; y: bool", types.Any},
		{"x * y", "x: bool; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never * y", "never: Never; y: Any", types.Never},
		{"never * y", "never: Never; y: bool", types.Never},
		{"x * never", "x: Any; never: Never", types.Never},
		{"x * never", "x: dict; never: Never", types.Never},
	})
}

func TestCheckerInferSlashBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x / y", "x: int; y: int", types.Float},
		{"x // y", "x: int; y: int", types.Int},
		{"x / y", "x: int; y: float", types.Float},
		{"x // y", "x: int; y: float", types.Float},
		{"x / y", "x: float; y: int | float", types.Float},
		{"x // y", "x: float; y: int | float", types.Float},

		// Any inference
		{"x / y", "x: Any; y: Any", types.Any},
		{"x // y", "x: Any; y: Any", types.Any},
		// TODO: #28037 - can be tightened to float
		{"x / y", "x: Any; y: int", types.Any},
		// TODO: #28037 - can be tightened to int | float
		{"x // y", "x: Any; y: int", types.Any},
		// TODO: #28037 - can be tightened to float
		{"x / y", "x: int; y: Any", types.Any},
		// TODO: #28037 - can be tightened to int | float
		{"x // y", "x: int; y: Any", types.Any},
		// TODO: #28037 - the following can be tightened to float
		{"x / y", "x: Any; y: float", types.Any},
		{"x // y", "x: Any; y: float", types.Any},
		{"x / y", "x: float; y: Any", types.Any},
		{"x // y", "x: float; y: Any", types.Any},

		// Never on either side -> Never (supports all types on the other side)
		{"never / y", "never: Never; y: Any", types.Never},
		{"never // y", "never: Never; y: bool", types.Never},
		{"x / never", "x: Any; never: Never", types.Never},
		{"x // never", "x: dict; never: Never", types.Never},
	})
}

func TestCheckerInferPercentBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// numeric modulo
		{"x % y", "x: int; y: int", types.Int},
		{"x % y", "x: int; y: float", types.Float},
		{"x % y", "x: float; y: int | float", types.Float},
		// string substitution
		{"'hello %s' % 'world'", "", types.Str},
		{"'hello %s %s' % (' ', 'world')", "", types.Str},
		{"'the answer is %s' % x", "x: int", types.Str},

		// Any inference
		// TODO: #28037 - can be tightened to int | float | str
		{"x % y", "x: Any; y: Any", types.Any},
		{"x % y", "x: Any; y: int", types.Any},
		// TODO: #28037 - can be tightened to int | float
		{"x % y", "x: int; y: Any", types.Any},
		// TODO: #28037 - can be tightened to float | str
		{"x % y", "x: Any; y: float", types.Any},
		// TODO: #28037 - can be tightened to float
		{"x % y", "x: float; y: Any", types.Any},
		// TODO: #28037 - can be tightened to str
		{"x % y", "x: Any; y: str", types.Any},
		{"x % y", "x: str; y: Any", types.Str},

		// Never on either side -> Never (supports all types on the other side)
		{"never % y", "never: Never; y: Any", types.Never},
		{"never % y", "never: Never; y: bool", types.Never},
		{"x % never", "x: Any; never: Never", types.Never},
		{"x % never", "x: str; never: Never", types.Never},
	})
}

func TestCheckerInferInBinaryOperator(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// in Any
		{"x in y", "x: Any; y: Any", types.Bool},
		{"x not in y", "x: Any; y: Any", types.Bool},
		{"x in y", "x: bool; y: Any", types.Bool},
		{"x not in y", "x: list[int]; y: Any", types.Bool},

		// in str
		{"x in y", "x: str; y: str", types.Bool},
		{"x not in y", "x: str; y: str", types.Bool},
		{"x in y", "x: Any; y: str", types.Bool},
		{"x not in y", "x: Any; y: str", types.Bool},

		// in collections (type of lhs doesn't need to match collection's type)
		{"x in y", "x: str; y: list[bool]", types.Bool},
		{"x not in y", "x: str; y: tuple[str]", types.Bool},
		{"x in y", "x: str; y: dict[str, int]", types.Bool},
		{"x not in y", "x: str; y: set[int]", types.Bool},
		{"x in y", "x: bool; y: Any", types.Bool},
		{"x not in y", "x: list[int]; y: Any", types.Bool},
		{"x in y", "x: Any; y: list[int|float]", types.Bool},
		{"x not in y", "x: Any; y: set[str]", types.Bool},

		// Never on either side -> Never (supports all types on the other side)
		{"never in y", "never: Never; y: Any", types.Never},
		{"never not in y", "never: Never; y: bool", types.Never},
		{"x in never", "x: Any; never: Never", types.Never},
		{"x not in never", "x: float; never: Never", types.Never},
	})
}

func TestCheckerInferConditional(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"x if cond else y", "cond: bool; x: int; y: int", types.Int},
		{"x if cond else y", "cond: bool; x: int; y: float", types.Numeric},

		// Any handling; the following test cases assume no Any-simplification in unions.
		{"x if cond else y", "cond: bool; x: int; y: Any", types.Union(types.Int, types.Any)},
		{"x if cond else y", "cond: bool; x: Any; y: float", types.Union(types.Any, types.Float)},
		{"x if cond else y", "cond: bool; x: Any; y: Any", types.Any},

		// Condition's type does not matter.
		{"x if cond else y", "cond: float; x: int; y: int", types.Int},
		{"x if cond else y", "cond: Any; x: int; y: int", types.Int},
		{"x if cond else y", "def cond() -> int: return 42" + "\n" + "x: int; y: int", types.Int},
		// ... as long as it's not Never
		{"x if never else y", "never: Never; x: int; y: Any", types.Never},

		// No support for using statically truthy/falsy conditions in inference
		{"x if 1 else y", "x: int; y: float", types.Numeric},
		{"x if 0 else y", "x: int; y: float", types.Numeric},
	})
}

func TestCheckerInferCall(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"f(1, y = 'y')", dedent(`
		def f(x: int, y: str, z: int = 42) -> int:
		    return 0
	`), types.Int},

		// Function type unions, Any, and Never handling
		{"f(42)", "f: Any", types.Any},
		{"never(42)", "never: Never", types.Never},
		{"(f if 1 else g)(42)", dedent(`
		def f(x: int) -> int:
		    return x
		def g(y: int) -> str:
		    return "hello"
	`), types.Union(types.Int, types.Str)},
		{"(f if 1 else g)(42)", dedent(`
		def f(x: int) -> int:
		    return x
		g: Any
	`), types.Union(types.Int, types.Any)},

		// Simple callable types (produced by `Callable` application)
		{"f(42)", "f: Callable", types.Any},
		{"f(42, 2.5)", "f: Callable[[int, float], bool]", types.Bool},
		{"f(1, 2.5, 3, x=[])", "f: Callable[..., str]", types.Str},

		// Omitted return type is Any
		{"f(42)", dedent(`
		def f(x: int):
		    return x
	`), types.Any},

		// Parameter type unions and Any handling
		{"f(1, y = 'y')", dedent(`
		def f(x: int | str, y) -> int:
		    return 0
	`), types.Int},

		// Argument type unions and Any handling
		{"f(X, y = Y)", dedent(`
		def f(x: int | float | str, y: str, z: int = 42) -> int:
		    return 0
		X: int | str
		Y: Any
	`), types.Int},

		// We don't special-case Never for call args; in other words, Never-ness of args doesn't
		// propagate to the inferred return type.
		{"f(never)", dedent(`
		def f(x: int) -> int:
		    return x
		never: Never
	`), types.Int},
		// This is silly but legal.
		{"f(never)", dedent(`
		def f(x: Never) -> int:
		    return 0
		never: Never
	`), types.Int},
	})
}

func TestCheckerInferCallVarargs(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"f(1, *args)", "args: list[str]" + "\n" + dedent(`
		def f(x: int, y: str, *args) -> int:
		    return 0
	`), types.Int},
		// Complex types
		{"f(1, *args)", dedent(`
		def f(x: int, *args: str|float) -> int:
		    return 0
		args: list[str] | tuple[float]
	`), types.Int},
		// Caller varargs satisfy missing positional arguments
		{"f(1, *args)", dedent(`
		def f(x: int, y: str, z: str) -> int:
		    return 0
		args: list[str]
	`), types.Int},
		// Callable varargs absorb residual positional arguments
		{"f(1, 'two', 3.0)", dedent(`
		def f(x: int, *args: str|float) -> int:
		    return 0
	`), types.Int},
	})
}

func TestCheckerInferCallKwargs(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"f(1, **kwargs)", dedent(`
		def f(x: int, y: float, **kwargs) -> int:
		    return 0
		kwargs: dict[str, float]
	`), types.Int},
		// Complex types
		{"f(1, **kwargs)", dedent(`
		def f(x: int, **kwargs: str|float) -> int:
		    return 0
		kwargs: dict[str, str] | dict[str, float]
	`), types.Int},
		// Caller kwargs satisfy missing keyword arguments
		{"f(1, **kwargs)", dedent(`
		def f(x: int, y: str, *, z: str) -> int:
		    return 0
		kwargs: dict[str, str]
	`), types.Int},
		// Callable kwargs absorb residual keyword arguments
		{"f(1, y='two', z=3.0)", dedent(`
		def f(x: int, **kwargs: str|float) -> int:
		    return 0
	`), types.Int},
	})
}

func TestCheckerInferListComprehension(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"[x for x in lst]", "lst: list[int]", types.ListRvalue(types.Int)},
		{"[x * 3.14 for x in lst]", "lst: list[int]", types.ListRvalue(types.Float)},
		// a is tuple[str], d is int, so a * d is an indeterminate-length str tuple
		{"[a * d for a in b if c for d in e]", "b: list[tuple[str]]\nc: bool\ne: Sequence[int]", types.ListRvalue(types.HomogeneousTuple(types.Str))},

		// Any, Never, and union handling
		{"[x * 2 for x in lst]", "lst: Any", types.ListRvalue(types.Any)},
		{"[x * 2 for x in never]", "never: Never", types.ListRvalue(types.Never)},
		{"[x * 2 for x in lst]", "lst: list[int] | Collection[float]", types.ListRvalue(types.Numeric)},
	})
}

func TestCheckerInferDictComprehension(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"{'%s' % x : x for x in lst}", "lst: list[int]", types.DictRvalue(types.Str, types.Int)},
		{"{x : x for x in lst}", "lst: Any", types.DictRvalue(types.Any, types.Any)},
		{"{'foo' : x for x in never}", "never: Never", types.DictRvalue(types.Str, types.Never)},
		{"{'%s' % x : x * 2 for x in lst}", "lst: list[int] | Collection[float]", types.DictRvalue(types.Str, types.Numeric)},
	})
}

func TestCheckerDefArgumentDefaults(t *testing.T) {
	h := newHarness(t)

	runInferAfterCheckTests(t, h, []inferTest{
		// ... but the default's type does not cause the argument's type to be inferred
		{"f", "def f(x = [1, 2, 3], y = {'pi': 3.14}) -> None: pass", types.NewCallable(
			[]string{"x", "y"},
			[]types.Type{types.Any, types.Any}, // not list[int] or dict[str, float]
			0,
			2,
			[]bool{false, false},
			nil,
			nil,
			types.None)},
	})
}

func TestCheckerInferCast(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		{"cast(int, x)", "x: Any", types.Int},
		// cast expression allows casting to the wrong type
		{"cast(list[int] | bool, 42)", "", types.Union(types.List(types.Int), types.Bool)},
	})
}

func TestCheckerInferLambda(t *testing.T) {
	h := newHarness(t)

	runInferTests(t, h, []inferTest{
		// no inference on the type of a lamda's argument
		{"(lambda x: x + y)(42)", "y: int", types.Any},
		// ... but a cast in the body allows inferring the return type
		{"(lambda x: cast(int, x) + 1)(42)", "", types.Int},
	})
}

func TestCheckerLoadStatement(t *testing.T) {
	h := newHarness(t)
	h.loader = func(module string) (types.LoadableModule, error) {
		return typedExports{"x": types.Union(types.Int, types.Str)}, nil
	}
	h.assertInvalid(":3:1: cannot assign type 'int | str' to 'y[0]' of type 'int'", `
		load("//x:x.bzl", "x")
		y : list[int] = [0]
		y[0] = x
	`)
}

func TestCheckerLoadConstructor(t *testing.T) {
	h := newHarness(t)
	var loads []string
	h.loader = func(module string) (types.LoadableModule, error) {
		loads = append(loads, module)
		return loadedModule{
			typedExports: typedExports{"Port": types.TypeT, "f": types.NewCallable(
				[]string{"p"}, []types.Type{types.Int}, 0, 1, []bool{true}, nil, nil, types.Str)},
			ctors: map[string]types.Constructor{"Port": types.WrapType("Port", types.Int)},
		}, nil
	}
	// A loaded type constructor may be used as a type.
	h.assertInvalid(":4:1: cannot assign type 'str' to 'p' of type 'int'", `
		load("a", "Port")
		load("b", "f")
		p: Port = 80
		p = "http"
	`)
	if got, want := strings.Join(loads, " "), "a b"; got != want {
		t.Errorf("loader called for %q, want %q", got, want)
	}
	h.assertInvalid(":3:14: in call to 'f()', parameter 'p' got value of type 'str', want 'int'", `
		load("a", "Port", "f")
		def g(p: Port) -> str:
		    return f("http")
	`)
}

func TestCheckerInferStructPlus(t *testing.T) {
	h := newHarness(t)
	useFooModule(h)
	decls := `a: struct[{"x": int, "y": str}]; b: struct[{"y": int}]; p: struct[{"z": str}, ...]`
	runInferTests(t, h, []inferTest{
		{"a + b", decls, types.Struct(map[string]types.Type{"x": types.Int, "y": types.Int})},
		{"b + a", decls, types.Struct(map[string]types.Type{"x": types.Int, "y": types.Str})},
		// A partial right operand may override any field of the left.
		{"a + p", decls, types.PartialStruct(map[string]types.Type{"x": types.Any, "y": types.Any, "z": types.Str})},
		{"p + a", decls, types.PartialStruct(map[string]types.Type{"x": types.Int, "y": types.Str, "z": types.Str})},
	})
}

// Checking untyped code (CheckUntypedCalls) records nothing in the
// table: neither the inferred types of variables, nor the refined
// types of lambdas, which would change the compiled types of functions.
// Without the option, untyped code is not checked.
func TestCheckerUntypedCallsTable(t *testing.T) {
	const src = `
def f(x):
    y = deploy("web")
    g = lambda: 1
    deploy(1)
    return [i for i in [1]]
`
	for _, enabled := range []bool{false, true} {
		h := newHarness(t)
		useUntypedCallsModule(h)
		h.opts.CheckUntypedCalls = enabled
		f, table := h.check(src)

		var errs []string
		for _, e := range table.Errors() {
			errs = append(errs, e.Error())
		}
		want := ""
		if enabled {
			want = "test.star:4:12: in call to 'deploy()', parameter 'name' got value of type 'int', want 'str'"
		}
		if got := strings.Join(errs, "\n"); got != want {
			t.Errorf("CheckUntypedCalls=%t: got errors %q, want %q", enabled, got, want)
		}

		syntax.Walk(f, func(n syntax.Node) bool {
			switch n := n.(type) {
			case *syntax.Ident:
				if b, ok := n.Binding.(*resolve.Binding); ok && b.Scope == resolve.Local && n.Name != "x" {
					if typ := table.BindingType(b); typ != nil {
						t.Errorf("CheckUntypedCalls=%t: %s has type %s, want none", enabled, n.Name, typ)
					}
				}
			case *syntax.LambdaExpr:
				if typ := table.AnnotatedFuncType(n.Function.(*resolve.Function)); typ != nil {
					t.Errorf("CheckUntypedCalls=%t: lambda has type %s, want none", enabled, typ)
				}
			}
			return true
		})
	}
}

// TestFieldNames checks the field names used for spelling suggestions.
func TestFieldNames(t *testing.T) {
	ctx := fieldNamesContext{}
	for _, test := range []struct {
		t    types.Type
		want string
	}{
		{types.Struct(map[string]types.Type{"b": types.Int, "a": types.Str}), "a b"},
		{types.AnyStruct, ""},
		// An application-defined type listing its fields (HasFieldNames).
		{podT, "container name ratio replicas"},
		// One that does not has the fields of its supertypes.
		{newFooType(types.Int, false), "f"},
		// The fields of built-in types are listed by the context.
		{types.List(types.Int), "append extend"},
		{types.Str, "upper"},
		{types.Int, ""},
	} {
		if got := strings.Join(types.FieldNames(test.t, ctx), " "); got != test.want {
			t.Errorf("FieldNames(%s) = %q, want %q", test.t, got, test.want)
		}
	}
}

// fieldNamesContext is a types.FieldNamesContext for a few built-in types.
type fieldNamesContext struct{}

func (fieldNamesContext) Field(t types.Type, name string) types.Type { return nil }
func (fieldNamesContext) FieldNames(t types.Type) []string {
	switch t.(type) {
	case *types.ListType:
		return []string{"extend", "append"}
	}
	if t == types.Str {
		return []string{"upper"}
	}
	return nil
}
