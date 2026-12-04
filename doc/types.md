# Starlark type annotations (experimental)

This document describes the experimental type system of the Go
implementation of Starlark. It follows the experimental type system
of the Bazel (Java) implementation
([bazelbuild/bazel#27370](https://github.com/bazelbuild/bazel/issues/27370)),
which is itself a work in progress and not yet part of the
[Starlark specification](spec.md).

**The language and the Go API described here are unstable and may
change incompatibly.**

## Enabling

The features are controlled by fields of `syntax.FileOptions`
(command-line flags of `cmd/starlark` in parentheses):

| Option                 | Flag            | Effect |
|------------------------|-----------------|--------|
| `TypeSyntax`           | `-types`        | Accept the type syntax. Without type checking, annotations are parsed but otherwise ignored. |
| `StaticTypeCheck`      | `-statictypes`  | Check types statically, before execution. |
| `DynamicTypeCheck`     | `-dynamictypes` | Check the arguments, default values, and results of calls to annotated functions at run time. |
| `TolerateInvalidTypes` |                 | Accept any expression as a type annotation (for forward compatibility); ignored if types are checked. |
| `CheckUntypedCalls`    |                 | With `StaticTypeCheck`, also check the calls and dot expressions of untyped code (see below). |

Either form of checking requires `TypeSyntax`. Unlike in Bazel, where
type syntax and static checking are now on by default, all of these
options are off by default.

## Syntax

```python
def f(x: int, y: list[str] = [], *args: int, **kwargs: bool) -> str | None:
    ...

def first[T](x: list[T]) -> T:   # type parameters (parsed, not yet resolved)
    ...

n: int = 1           # annotated assignment
m: dict[str, int]    # declaration without a value

type IntList = list[int]                    # type alias
type Pair[K, V] = tuple[K, V]               # generic type alias

y = cast(list[int], x)   # static assertion; dynamically, just x
```

- A type expression is a name, a union `A | B`, an application
  `C[args...]`, or a parenthesized type expression `(A | B)`. The
  arguments of an application may be types, lists of types
  (`Callable[[int], str]`), dicts of types (`struct[{"x": int}]`),
  `()` (`tuple[()]`), string literals, or `...` (`tuple[int, ...]`).
  Within parentheses, a long union may span several lines:

  ```python
  type Value = (
      int
      | str
      | list[str]
  )
  ```
- A string literal argument is passed to the constructor as a
  `types.StringTerm`. The built-in constructors reject it (`list["x"]`
  is an error: "got string literal "x", expected a type"), but an
  application-defined constructor may accept it, for example as a
  path within a value: `Values["image.tag"]`,
  `ServiceMonitor["spec.endpoints[]"]`.
- Lambda parameters cannot be annotated.
- `type` is a soft keyword (it may still be used as an identifier).
  `cast` and `isinstance` are keywords when type syntax is enabled.
- `isinstance(x, T)` is parsed but rejected by the resolver
  ("not yet supported"), as in Bazel.
- Type alias statements are allowed only at top level. When types are
  checked, a type alias binds its name to a `Type` value at run time.

See `syntax/grammar.txt` for the grammar.

## Types

| Type | Meaning |
|------|---------|
| `Any` | The dynamic type: compatible with every type (gradual typing). |
| `object` | The top type: admits all values, supports only universal operations. |
| `Never` | The bottom type: the type of `fail(...)`, which never returns. |
| `None`, `bool`, `int`, `float`, `str`, `bytes` | Primitive types (`bytes` is Go-specific). |
| `list[T]`, `dict[K, V]`, `set[T]` | Mutable collections: invariant in their type arguments. |
| `tuple[A, B]`, `tuple[()]`, `tuple[T, ...]` | Fixed-length and homogeneous tuples: covariant. |
| `Collection[T]`, `Sequence[T]`, `Mapping[K, V]` | Read-only views: covariant (`Mapping` is invariant in `K`). |
| `Callable`, `Callable[[A, B], R]`, `Callable[..., R]` | Callables. |
| `struct[{"f": T}]`, `struct[{"f": T}, ...]`, `struct` | Total and partial struct types (structural). `struct` is not predeclared; applications provide it (see `types.StructConstructor`). |
| `Type` | The type of a reified type, such as a type alias. |

A bare constructor name means its most permissive application: `list`
means `list[Any]`, `tuple` means `tuple[Any, ...]`.

Literals, comprehensions, and other new, unaliased values have
*rvalue* types that are covariant, so `x: list[int | str] = [1, 2]`
and `ys: list[dict[str, str]] = [{"n": x} for x in xs]` are allowed
although `list[int]` is not assignable to `list[int | str]`. (The
elements of an ordinary list, dict, or set may be aliased, so their
types are never rvalue types: `list[dict[str, str]]` means the same
type wherever it appears.)

Frozen lists, dicts, and sets also have rvalue types (see
`starlark.StarlarkType` below): since a frozen value cannot be
mutated, treating it covariantly is sound. So the frozen value `{}`
of a loaded module's global, or of a predeclared configuration value,
is an instance of `dict[str, str]` and of `Mapping[str, str]`, and the
frozen `["a"]` is an instance of `list[str | None]`.

## Static checking

Static checking applies only to *typed code*: functions whose
signature or body uses type syntax, and the top level of a file that
uses type syntax anywhere. The types of unannotated variables in typed
code are inferred from their first assignment. The checker reports,
for example, incompatible assignments, bad call arguments, missing
required arguments, invalid operators, unknown fields, out-of-range
constant tuple indices, and functions that may implicitly return
`None` despite a declared result type. An unknown field or keyword
argument is reported with the nearest known name, if any:
`'c' of type 'Container' does not have field 'nmae' (did you mean 'name'?)`.

A comparison with `None` narrows the type of a variable where its
outcome is known, so that `None` need not be handled twice:

```python
def f(x: int | None) -> int:
    if x == None:
        fail("no x")
    return x            # x: int
```

A truth test also excludes `None` where the value is known to be
true (`None` is false), as in `if x:`, `while x:`, `x and ...`, and
`not x or ...`. (Where the value is false, it may be `None` or another
false value such as `""`, so nothing is excluded.)

This applies within the branches of an `if` statement or conditional
expression, within the body of a `while` loop, in the right operand
of `and` and `or`, after an `if` clause of a comprehension (in its
later clauses and its body, as in `[len(x) for x in xs if x]`), and
after an `if` statement one of whose branches ends with `return`,
`break`, `continue`, or a call to `fail`. A narrowing ends at the
first statement that may assign the variable (once the statement's
right operand has been evaluated, so `x = x + 1` reads the narrowed
`x`), and does not extend into nested functions or lambdas.

An assignment `x = v` or `x += v` narrows a variable of union type to
the elements of the union that may hold the value, until the end of
the block:

```python
def f(items: list[str]) -> int:
    n: int | None = None
    n = len(items)
    return n + 1        # n: int
```

The narrowed type is an element of the declared type, not the type of
the value: after `x = [1]`, a variable `x: list[int | str] | None`
has type `list[int | str]`, to which a `str` may be appended. A
narrowed variable may still be assigned any value of its declared
type. A `for` loop does not narrow its variables (its body may not be
executed), nor does an annotated assignment `x: T = v`, which declares
the type of `x`, nor the assignment of a value of type `Any`.

Field paths rooted at a variable, such as `v.a` or `v.a.b`, are
narrowed in the same way:

```python
def image(c: Container) -> str:
    if c.image == None:
        fail("no image")
    return c.image      # c.image: str
```

Since a field may also change through another reference to the same
value, the narrowing of a field path also ends at the first call (of
any function, once its arguments have been evaluated) and at the
first assignment to any field or index (`x.f = y`, `x[k] = y`), and a
loop or comprehension that contains such a call or assignment ends
it on entry. Narrowing assumes that reading a field or index, or
applying an operator, does not itself change any fields.

The result of `x or y` is `x` only if `x` is true, so its type is that
of `x` without `None`, or that of `y`: `tag or default` is a `str` if
`tag` is a `str | None` and `default` a `str`.

The element type of an empty list or dict literal is `Never`, which
would be of no use as the type of a variable. So the type of an
unannotated variable whose first assignment is `[]` or `{}` is
instead inferred, as by mypy, from the first statement of the same
function that determines its element types: `x.append(v)`,
`x.insert(i, v)`, `x.extend(vs)`, `x += vs`, or a non-empty
`x = [...]` for a list; `x[k] = v`, `x.setdefault(k, v)`,
`x.update(m)`, `x.update(k=v)`, `x |= m`, or a non-empty `x = {...}`
for a dict. (Earlier uses see `list[Any]` or `dict[Any, Any]`.) If no
statement does so, the assignment is reported: "cannot infer the
element type of the empty list assigned to 'out'; annotate the
variable, for example out: list[str] = []".

```python
def names(xs: list[int]) -> list[str]:
    out = []                # out: list[str]
    for x in xs:
        out.append(str(x))
    return out
```

The methods `append`, `extend`, and `insert` of a list are checked
against its element type, so `xs.append("a")` is an error if `xs` is
a `list[int]`, as is appending to a `list[Never]`, such as the empty
list of `{"a": []}`. (The methods of a frozen list, whose type is an
rvalue type, accept any elements; they fail at run time.)

In a REPL session, the globals defined by previous inputs have the
types of their current values.

With the `CheckUntypedCalls` option, static checking extends to the
calls and dot expressions of untyped code: the arguments of calls are
checked against the types of their callees, such as typed predeclared
or loaded functions, and the fields of dot expressions against the
types of their operands. Only declared types are used: in untyped
code, unannotated variables and parameters have type `Any`, even if a
type could be inferred (as do functions with unannotated signatures),
and no errors other than those of calls and dot expressions are
reported. For example, given a predeclared typed function
`Deployment(*, metadata: ..., spec: ...)`:

```python
def main(ctx):                                 # untyped
    d = Deployment(metdata = ctx.metadata)     # error: unexpected keyword argument metdata
    d.spce                                     # no error: d is untyped
    Deployment(metadata = ctx.metadata).spce   # error: no field spce
```

The static types of built-in functions and of the methods of the
built-in types are derived from the annotations of the Java
implementation (see `starlark/builtin_signatures.go`).

## Go API

- Package `go.starlark.net/types`: the type model (`types.Type`,
  `types.AssignableFrom`, `types.Union`, ...), the tagger (`types.Tag`)
  that evaluates annotations into a `types.Table`, and the checker
  (`types.Check`, `types.InferType`).
- `starlark.ExecFileOptions` and `starlark.FileProgramEnv` perform
  tagging and checking when the options require them. (`FileProgram`
  does not know the predeclared values, so predeclared names have type
  `Any` and cannot be used as types.)
- `starlark.FileProgramLoader` is like `FileProgramEnv`, but it also
  takes a `types.Loader` that provides the static view of each loaded
  module. Loaded symbols then have types, both for static checking
  and for the types of the file's functions used by dynamic checking,
  and loaded type constructors (such as type aliases) may be used in
  type expressions. The loader is called once per load statement, in
  order, with its module name; an error it returns is reported at the
  load statement. Since Go Starlark executes loads at run time, the
  application must execute the loaded modules itself (for example,
  by calling its `Thread.Load` for each `load.ModuleName()` of the
  file) before compiling the file. `starlark.LoadableModule(globals)`
  describes a module so executed: its exports are its globals (except
  those beginning with `_`), each having the type `StarlarkType` of
  its value, and those implementing `TypeConstructorValue` are type
  constructors.

  ```go
  for _, stmt := range f.Stmts {
      if load, ok := stmt.(*syntax.LoadStmt); ok {
          thread.Load(thread, load.ModuleName()) // executes and caches the module
      }
  }
  prog, err := starlark.FileProgramLoader(f, predeclared, func(module string) (types.LoadableModule, error) {
      globals, err := thread.Load(thread, module) // from the cache
      if err != nil {
          return nil, err
      }
      return starlark.LoadableModule(globals), nil
  })
  ```
- `starlark.StarlarkType(v)` returns the type of a value, as used by
  dynamic checking. Application values may implement
  `starlark.TypedValue` to declare their type, and
  `starlark.TypeConstructorValue` to be usable within type expressions.
  The type of a list, dict, or set is computed from its elements. An
  unfrozen one has an ordinary (invariant) type; if empty, its element
  types are `Any`. A frozen one has the covariant rvalue type
  (`types.ListRvalue`, `types.DictRvalue`, `types.SetRvalue`), whose
  element types are `Never` if it is empty. The type of a loaded
  symbol, being that of a frozen value, is likewise covariant.
- Application-defined types (which embed `types.Base`) customize their
  behavior by implementing optional interfaces such as
  `types.HasFields` and `types.HasSupertypes`. A type implementing
  `types.HasFieldNames` lists its fields, for the spelling suggestions
  of unknown fields; a type that does not has the fields of its
  supertypes (such as a struct type) for this purpose. Such a type is callable
  through its first callable supertype, and is a collection through
  its first `Mapping[K, V]`, `Sequence[T]`, or `Collection[T]`
  supertype (in depth-first order): it may then be indexed, iterated
  over by `for` loops and comprehensions, sliced (if a `Sequence`),
  unpacked by assignment, used as the right operand of `in` and
  `not in`, and passed as `*args` (if a `Sequence`) or `**kwargs` (if
  a `Mapping` with `str` keys), as that supertype permits. Its
  assignability to collection types, as required by `len`, `sorted`,
  `dict.update` and so on, also follows from its supertypes.
  `x[k] = v` is permitted only if the type itself implements
  `types.HasSetIndex`. A type implementing `types.HasConstIndex` gives
  the type of `x["k"]` for each constant string key, like the fields of
  a struct (for example, `obj["spec"]` may have the type of the field
  `spec`); an unknown constant key is an error only if the type says so.
  The values accepted by an assignment `x.f = v` or `x["k"] = v` may
  differ from those read from `x.f` or `x["k"]`: a type implementing
  `types.HasSetFieldType` or `types.HasSetIndexType` gives the type
  of the values accepted by a field or constant key on assignment
  (for example, a field that reads as `Container` may accept a dict,
  which the application converts, or `None`, which unsets the
  field), and the read type is used otherwise. Likewise, a collection
  type implementing `types.HasSetElemType` gives the type of the
  values accepted by `x[k] = v` for any other key, such as an
  integer index or a non-constant string (for example, the elements
  of a list of containers may accept dicts: `containers[i] = {...}`).
  An augmented assignment `x.f += v` reads `x.f` with its read type,
  and assigns the result with the assignment type.
- Values implementing `starlark.TypedStruct`, such as the structs and
  modules of package `starlarkstruct`, have the total struct type of
  their fields (`struct[{"a": int}]` for `struct(a = 1)`). The type is
  computed only when requested, and a dynamic check of such a value
  against a struct type examines only the fields that the type names,
  so it is cheap even for large structs. (An application that
  predeclares the `struct` function may make it also the type
  constructor `struct` by implementing `TypeConstructorValue` with
  `types.StructConstructor`.) `struct + struct` has the fields of both
  operands, those of the right operand taking precedence.
- `starlark.NewTypedBuiltin(name, fn, t)` creates a built-in function
  with the declared callable type `t`, which static checking uses for
  calls to it (for example, when it is predeclared or loaded); methods
  bound by `BindReceiver` keep the type. Calls to built-ins are not
  checked dynamically. A built-in created by `NewBuiltin` has type
  `Callable`.

## Differences from the Java implementation

- All options are off by default.
- `CheckUntypedCalls` (checking the calls of untyped code) is a Go
  extension.
- Comparisons with `None`, truth tests, and assignments narrow the
  types of variables (and the former two, of field paths rooted at
  variables; see above), and
  the type of `x or y` excludes `None` from the type of `x`. Bazel
  does not narrow types, and gives `x or y` the type of `x | y`.
- Go executes `load` statements at run time, after compilation, so the
  types of loaded symbols are available only if the application
  executes the loaded modules first and provides their static views
  to `FileProgramLoader`; otherwise loaded symbols are untyped. The
  type of a loaded symbol is that of its value (`StarlarkType`), not
  the type declared in its module: for example, a global `x: list[int] = []`
  of a loaded (and therefore frozen) module has the rvalue type
  `list[Never]`, which is assignable to `list[int]`.
- Frozen lists, dicts, and sets have covariant (rvalue) types, both
  in dynamic checks and as loaded symbols. Bazel has no notion of the
  type of a frozen value.
- `set` has an rvalue type (`types.SetRvalue`), like `list` and `dict`;
  it is used only for frozen sets.
- Type checking of expressions evaluated by `EvalExprOptions` is not
  performed.
- The element types of a variable initialized by an empty list or
  dict literal are inferred from later uses, and an error is
  reported at the assignment if they cannot be (see above). The
  methods `append`, `extend`, and `insert` of a list are checked
  against its element type, whereas Bazel declares their parameters
  as `Any`.
- Bazel-specific types (providers, `Label`, `select`, rule attributes)
  are absent; Go's `bytes` type and its methods are added.
- The values of `starlarkstruct` (structs and modules) have struct
  types, and `struct + struct` is permitted.
- Application-defined types may be collections, through their
  `Mapping`, `Sequence`, or `Collection` supertypes, and may give
  specific types to constant string keys (`types.HasConstIndex`).
- String literal type arguments are passed to type constructors
  (`types.StringTerm`), so that application-defined constructors may
  accept them; this is a Go extension.
- Application-defined types may accept, on assignment to a field,
  key, or element, other values than those read from it
  (`types.HasSetFieldType`, `types.HasSetIndexType`,
  `types.HasSetElemType`).
- Compiled programs containing application-defined types cannot be
  serialized by `Program.Write`.
