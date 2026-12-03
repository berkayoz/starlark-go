// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

// The signatures in this file were derived by hand from the
// @StarlarkMethod annotations of Bazel's Java Starlark implementation
// (net.starlark.java.eval); keep them consistent when changing either.
//
// Derivation notes (see MethodDescriptor.buildStarlarkType and
// Starlark.getStarlarkTypeFromJavaType in the Java implementation):
//
//   - Parameter types come from @Param.allowedTypes when present (a ParamType
//     whose class has one type parameter is applied to generic1, which defaults
//     to Object, hence e.g. Collection[object]); otherwise from the Java
//     parameter type with Object => object. Return types map Object => Any.
//   - Wildcard (?) and type-variable (E, K, V) generic arguments map to Any.
//   - Java's Tuple maps to tuple[Any, ...].
//   - Non-Java entries describe Go's actual behavior; their element/argument
//     types follow the same conventions (a Go Iterable parameter is written
//     Collection[T], as Java writes StarlarkIterable<T>).
//
// None of the Java methods covered here are structField methods, and none is
// disabled via enableOnlyWithFlag/disableWithFlag. (Java's set() universal
// function is gated at run time by --experimental_enable_starlark_set inside
// its body, not via enableOnlyWithFlag, so it is included.)

// universeSignatures gives the static type signatures of the universal built-in functions.
var universeSignatures = map[string]string{
	"abs":   "(x: int | float, /) -> Any",
	"all":   "(elements: Collection[object], /) -> bool",
	"any":   "(elements: Collection[object], /) -> bool",
	"bool":  "(x: object = ..., /) -> bool",
	"bytes": "(x: str | bytes | Collection[int], /) -> bytes", // Go-only
	"chr":   "(i: int, /) -> str",                             // Go-only
	"dict":  "(pairs: object = ..., /, **kwargs: Any) -> dict[Any, Any]",
	"dir":   "(x: object, /) -> list[str]",
	// Go differs: list and start are positional-only (Java: named = true).
	"enumerate": "(list: object, start: int = ..., /) -> list[Any]",
	// Go differs: Go accepts only the keyword parameter sep; Java's msg, attr
	// and stack_trace parameters are absent.
	"fail":    "(*args: Any, sep: str = ...) -> Never",
	"float":   "(x: str | bool | int | float = ..., /) -> float",
	"getattr": "(x: object, name: str, default: object = ..., /) -> Any",
	"hasattr": "(x: object, name: str, /) -> bool",
	// Go differs: value may also be bytes (Java: str only).
	"hash": "(value: str | bytes, /) -> int",
	// Go differs: x is a positional-or-keyword parameter (Java: positional-only).
	"int":  "(x: str | bool | int | float, base: int = ...) -> int",
	"len":  "(x: Collection[object] | str, /) -> int",
	"list": "(x: Collection[Any] = ..., /) -> list[Any]",
	// Go differs: key must be callable; None is rejected (Java: Callable | None).
	"max": "(*args: Any, key: Callable = ...) -> Any",
	// Go differs: key must be callable; None is rejected (Java: Callable | None).
	"min":      "(*args: Any, key: Callable = ...) -> Any",
	"ord":      "(s: str | bytes, /) -> int", // Go-only
	"print":    "(*args: Any, sep: str = ...) -> None",
	"range":    "(start_or_stop: int, stop: int = ..., step: int = ..., /) -> Sequence[int]",
	"repr":     "(x: object, /) -> str",
	"reversed": "(sequence: Collection[Any], /) -> list[Any]",
	"set":      "(elements: Collection[Any] = ..., /) -> set[Any]",
	// Go differs: all parameters are positional-or-keyword (Java: iterable is
	// positional-only, reverse is keyword-only); key must be callable, None is
	// rejected (Java: Callable | None).
	"sorted": "(iterable: Collection[Any], key: Callable = ..., reverse: bool = ...) -> list[Any]",
	"str":    "(x: object, /) -> str",
	"tuple":  "(x: Collection[Any] = ..., /) -> tuple[Any, ...]",
	"type":   "(x: object, /) -> str",
	"zip":    "(*args: Any) -> list[Any]",
}

var stringMethodSignatures = map[string]string{
	"capitalize":     "() -> str",
	"codepoint_ords": "() -> Collection[int]", // Go-only (result is an iterable without len)
	"codepoints":     "() -> Collection[str]", // Go-only (result is an iterable without len)
	"count":          "(sub: str, start: int | None = ..., end: int | None = ..., /) -> int",
	"elem_ords":      "() -> Sequence[int]", // Go-only
	"elems":          "() -> Sequence[str]",
	"endswith":       "(sub: str | tuple[Any, ...], start: int | None = ..., end: int | None = ..., /) -> bool",
	"find":           "(sub: str, start: int | None = ..., end: int | None = ..., /) -> int",
	"format":         "(*args: Any, **kwargs: Any) -> str",
	"index":          "(sub: str, start: int | None = ..., end: int | None = ..., /) -> int",
	"isalnum":        "() -> bool",
	"isalpha":        "() -> bool",
	"isdigit":        "() -> bool",
	"islower":        "() -> bool",
	"isspace":        "() -> bool",
	"istitle":        "() -> bool",
	"isupper":        "() -> bool",
	"join":           "(elements: Collection[str], /) -> str",
	"lower":          "() -> str",
	// Go differs: chars must be a string; None is rejected (Java: str | None).
	"lstrip":       "(chars: str = ..., /) -> str",
	"partition":    "(sep: str, /) -> tuple[Any, ...]",
	"removeprefix": "(prefix: str, /) -> str",
	"removesuffix": "(suffix: str, /) -> str",
	"replace":      "(old: str, new: str, count: int = ..., /) -> str",
	"rfind":        "(sub: str, start: int | None = ..., end: int | None = ..., /) -> int",
	"rindex":       "(sub: str, start: int | None = ..., end: int | None = ..., /) -> int",
	"rpartition":   "(sep: str, /) -> tuple[Any, ...]",
	// Go differs: sep is optional and may be None (split on whitespace), and
	// both parameters are positional-only (Java: sep mandatory str, both named).
	"rsplit": "(sep: str | None = ..., maxsplit: int = ..., /) -> list[str]",
	// Go differs: chars must be a string; None is rejected (Java: str | None).
	"rstrip": "(chars: str = ..., /) -> str",
	// Go differs: sep is optional and may be None (split on whitespace), and
	// both parameters are positional-only (Java: sep mandatory str, both named).
	"split":      "(sep: str | None = ..., maxsplit: int = ..., /) -> list[str]",
	"splitlines": "(keepends: bool = ..., /) -> Sequence[str]",
	"startswith": "(sub: str | tuple[Any, ...], start: int | None = ..., end: int | None = ..., /) -> bool",
	// Go differs: chars must be a string; None is rejected (Java: str | None).
	"strip": "(chars: str = ..., /) -> str",
	"title": "() -> str",
	"upper": "() -> str",
}

var listMethodSignatures = map[string]string{
	"append": "(item: Any, /) -> None",
	"clear":  "() -> None",
	"extend": "(items: Collection[Any], /) -> None",
	// Go differs: start and end may also be None (Java: int only).
	"index":  "(x: Any, start: int | None = ..., end: int | None = ..., /) -> int",
	"insert": "(index: int, item: Any, /) -> None",
	"pop":    "(i: int = ..., /) -> Any",
	"remove": "(x: Any, /) -> None",
}

var dictMethodSignatures = map[string]string{
	"clear": "() -> None",
	// Go differs: default is positional-only (Java: named = true).
	"get":   "(key: object, default: object = ..., /) -> Any",
	"items": "() -> list[Any]",
	"keys":  "() -> list[Any]",
	// Go differs: default is positional-only (Java: named = true).
	"pop":     "(key: object, default: object = ..., /) -> Any",
	"popitem": "() -> tuple[Any, ...]",
	// Go differs: default is positional-only (Java: named = true).
	"setdefault": "(key: Any, default: Any = ..., /) -> Any",
	"update":     "(pairs: object = ..., /, **kwargs: Any) -> None",
	"values":     "() -> list[Any]",
}

var setMethodSignatures = map[string]string{
	"add":   "(element: Any, /) -> None",
	"clear": "() -> None",
	// Go differs: exactly one iterable argument (Java: *args).
	"difference": "(other: Collection[Any], /) -> set[Any]",
	"discard":    "(element: Any, /) -> None",
	// Go differs: exactly one iterable argument (Java: *args).
	"intersection":         "(other: Collection[Any], /) -> set[Any]",
	"issubset":             "(other: object, /) -> bool",
	"issuperset":           "(other: object, /) -> bool",
	"pop":                  "() -> Any",
	"remove":               "(element: Any, /) -> None",
	"symmetric_difference": "(other: object, /) -> set[Any]",
	"union":                "(*args: Any) -> set[Any]",
	"update":               "(*args: Any) -> None",
}

var bytesMethodSignatures = map[string]string{
	"elems": "() -> Collection[int]", // Go-only (result is an iterable without len)
}

// Java built-ins that Go lacks (not listed above):
//
//	set.isdisjoint                  (other: object, /) -> bool
//	set.intersection_update         (*args: Any) -> None
//	set.difference_update           (*args: Any) -> None
//	set.symmetric_difference_update (other: object, /) -> None
//
// Every Java universal function, str method, list method and dict method has a
// Go counterpart. Java has no bytes type.
