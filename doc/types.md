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
  Within parentheses, a long union may span several lines, with `|`
  at the end of each line but the last (as the formatter, package
  `syntax/format`, prints it) or at the start of each line but the
  first:

  ```python
  type Value = (
      int |
      str |
      list[str]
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
| `Collection[T]`, `Sequence[T]`, `Mapping[K, V]` | Read-only views: covariant (`Mapping` is invariant in `K`). A `Mapping` has the read-only methods of a dict (see below). |
| `Callable`, `Callable[[A, B], R]`, `Callable[..., R]` | Callables. |
| `struct[{"f": T}]`, `struct[{"f": T}, ...]`, `struct` | Total and partial struct types (structural). `struct` is not predeclared; applications provide it (see `types.StructConstructor` and `types.StructFunction`). Interface files may always use it. |
| `Type` | The type of a reified type, such as a type alias. |
| `Literal["a", "b"]` | Literal string types: `Literal["a"]` admits only the string `"a"`, and is a subtype of `str`. |
| records, such as `Probe` | Nominal object types with named fields, defined by applications (`types.Record`) or interface files. |
| dict shapes, such as `ProbeDict` | Structural types of dicts with known keys, like Python's `TypedDict` (`types.DictShape`). |
| `T["a.b[]"]` | The type at a path within a record or dict shape `T`. |

A `Mapping[K, V]` has the read-only methods of a dict, as in Python:

- `keys()`, which returns a new `list[K]`;
- `values()`, which returns a new `list[V]`;
- `items()`, which returns a new `list[tuple[K, V]]`;
- `get(key, default = ..., /)`.

Like `dict.get`, `get` accepts any key and returns `Any`. Its result
type depends on whether a default is given, and Starlark types have
no overloads to say so. A type whose supertype is a `Mapping`,
directly or through other supertypes, has these methods too, unless
it has fields of the same names. A record declared as
`class Probe(Mapping[str, Any])` is one example. An application
type, or a record in an interface file, declared to be a `Mapping`
must provide these methods at run time.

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

## Literal types

`Literal["a", "b"]` is the union `Literal["a"] | Literal["b"]` of
literal types, as in Python's `typing` module. A literal type is a
subtype of `str`, and has the operations and methods of `str`; `str` is
not assignable to it. Unions of literals print in the compact form
`Literal["a", "b"] | None`, and remain fast with hundreds of members.
Only string literals are supported. Applied to no arguments, `Literal`
means `str`.

A literal type applies only where it is the *expected type* (see
below), as in pyright: a string literal has type `Literal["v"]` where
the expected type contains literal types, and `str` elsewhere. So
`x = "a"` gives `x` the type `str`, while `k: Literal["a", "b"] = "a"`
and `f(kind = "http")` (for a parameter `kind: Literal["http", "tcp"]`)
are accepted, and `f(kind = "udp")` is reported as
"parameter 'kind' got value of type 'Literal["udp"]', want 'Literal["http", "tcp"]'".

## Records

A record is a nominal object type with named fields, such as an API
object or a configuration context of an application. Applications
build records in Go with `types.NewRecord`; interface files declare
them as classes. Each record has a name, a doc string, optional
supertypes (such as `Mapping[str, Any]`), and fields, each of which
has:

- a *read type*: the type of `x.f`, and of `x["f"]` if the record is
  indexable;
- an optional *assignment type*: the type accepted by `x.f = v` and
  `x["f"] = v`, which may differ from the read type (a field that
  reads as `Probe | None` may accept `Probe | ProbeDict | None` if
  the application converts a dict);
- a doc string, a *required* flag, and a *read-only* flag
  (`x.f = v` is then an error: "field 'uid' of 'p' of type 'Probe' is
  read-only").

A field may also be a *method*: a read-only field that is neither a
constructor parameter nor a key.

Records are nominal: a record is assignable only to itself and to its
supertypes, and inherits the fields of supertypes that are records.
Records may refer to each other, even in cycles. A record with a
`Mapping[str, V]` supertype is *indexable*: its fields are also its
constant keys, `x["f"]`, the only way to reach a field whose name is
not an identifier, such as `x["a-b"]`; an unknown constant key is an
error.

The value of a record's name, such as `Probe`, has the type
`type[Probe]`: it is a callable whose keyword-only parameters are the
fields (other than methods, read-only fields, and non-identifiers) of
their assignment types, mandatory if required, and whose result is the record. So
`Probe(name = "x", httpGet = {"path": "/"})` is checked, and a missing
required field is an error ("'Probe()' missing 1 required argument:
name"). An explicit constructor signature may replace the derived one.

A record may also be *open*: besides its declared fields, it has any
other field, of an *extra read type* and an optional *extra assignment
type* (`Record.SetExtraFields(read, assign)`). This describes host
objects that keep the fields they don't know, such as objects whose
schema preserves unknown fields. Then:

- `x.known` has the known field's type, and the methods of supertypes
  (such as `Mapping.get`) are found as usual;
- `x.other`, and `x["other"]` if the record is indexable, has the
  extra read type instead of being an error;
- `x.other = v` accepts the extra assignment type, and is an error
  ("is read-only") if there is none;
- the derived constructor accepts `**kwargs` of the extra assignment
  type.

Completion and spelling suggestions still use only the declared
fields. Extra fields are inherited from record supertypes. In Python
stubs, `def __getattr__(self, name: str) -> T` and
`def __setattr__(self, name: str, value: U) -> None` declare the same,
and pyright and mypy honour both; interface files use that form (see
below). The record's dict-shape companion should then have extra items
too (see Dict shapes).

A record may declare *operators*, for host values with arithmetic and
ordering, such as an amount with a unit
(`Record.AddOperator(op, other, result, reflected)` and
`Record.AddUnaryOperator(op, result)`; `Record.Operators` lists them as
`types.RecordOperator` values). A binary operator says that `x op y`,
for `x` the record and `y` of type `other` (or the reverse, if
reflected), has type `result`:

- arithmetic: `+`, `-`, `*`, `/`, `//` and `%`;
- ordering: `<`, `<=`, `>` and `>=`, which make the record comparable
  (`HasComparable`, which does not distinguish the four operators or
  the sides) with values of the other type;
- unary: `-` and `+` (through the new optional interface
  `types.HasUnary`, which other application types may implement too).

Several operators of the same kind are tried in order, like
overloads. An undeclared operator is the usual error ("operator '+'
cannot be applied to types 'Quantity' and 'int'"); equality is always
permitted. Starlark has no operator overloading at run time: operators
only declare what the host's Go type already does (through
`starlark.HasBinary` and the like), as `.pyi` files declare C
extension types. They are not fields, and are inherited from record
supertypes. This follows Python's operator methods (see Interface
files).

The class value may also have members of its own, *class fields*,
such as a static method that returns the constructor of a nested
type: `Endpoint = Garden.type("spec.beds[]")`. A call of a class field
is checked against its signature, and an unknown member of the class
is an error with a suggestion, as for fields ("'Garden' of type
'type[Garden]' does not have field 'typ' (did you mean 'type'?)").
Class fields are not fields of instances, parameters of the
constructor, or keys, and they are inherited from record supertypes.
This follows Python's `@staticmethod` and `@classmethod`, which
pyright and mypy show as members of `type[X]`.

## Dict shapes

A dict shape is the structural type of a dict with known string keys,
following Python's `TypedDict` (PEP 589). Each key has a type, a
required flag, and a doc string. Keys need not be identifiers.

- A dict literal or dict comprehension whose expected type is a dict
  shape, or a union containing exactly one dict shape, is checked
  against it (as by pyright): unknown keys ("dict literal of type
  'ProbeDict' has unknown key "nmae" (did you mean "name"?)"), values
  of the wrong type, and missing required keys are errors. Its keys
  must be string literals, or have literal types naming keys of the
  shape (necessarily so for a comprehension, whose required keys are
  not checked). Expected types propagate into nested literals, so a
  dict inside a list inside a key of a shape is checked against the
  shape of that key's elements.
- `d["k"]` for a constant key has the type of that key, and
  `d["k"] = v` checks `v` against it; an unknown constant key is an
  error. A non-constant key has the union of the value types. The
  methods of a dict shape are those of `dict[str, V]`, for `V` that
  union.
- A dict shape is assignable to `Mapping[str, object]` (and so to
  `Mapping[str, Any]`), but not to `dict[str, T]`, since the dict could
  then be mutated freely, nor to `Mapping[str, T]` for other `T`, since
  a structural subtype may have other keys. A dict shape is assignable
  to another whose keys it has, with the same required flags and
  consistent value types (invariant, since dicts are mutable), as in
  PEP 589. Recursive shapes are compared coinductively.
- Dynamic checks (`DynamicTypeCheck`) of a dict against a dict shape
  check its keys and values, as for struct types. Where the wanted
  type has a dict shape, a struct type or a literal type within the
  type arguments of a collection type, at any depth (`list[BedDict]`,
  `Mapping[str, Sequence[BedDict]]`, `tuple[BedDict, int]`, or a union
  of such types), a list, tuple, set or dict is checked element by
  element: each element (each key and value of a dict) must be an
  instance of the corresponding type argument. So a function declared
  `-> PlantDict` may return `{"kind": "tomato", "beds": [{"name": "a"}]}`
  for a key `beds: list[BedDict]`, although the type of the inner
  list, `list[dict[str, str]]`, is not assignable to `list[BedDict]`.
  The static checker accepts the literal, since its type is an rvalue
  type (as pyright does for literals); checking the elements is the
  sound approximation at run time, even for an invariant `list[T]`.
  Other collections are checked by their types, as before.

A dict shape's name is callable, taking its identifier keys as
keyword-only arguments, and returning the shape.

`d | e` and `d |= e`, for `d` of a dict shape, follow typeshed's
`TypedDict.__or__`, as pyright applies it:

- if `e` is a dict literal, it is checked against the shape with none
  of its keys required (`DictShape.Partial`); if that succeeds, the
  result has the shape: `p | {"kind": "tcp"}` is a `ProbeDict`;
- if `e` has the same shape, so does the result;
- otherwise, if `e` is another mapping (a dict literal with other
  keys, another shape, a `dict`), the result is a new `dict[str, V]`
  for `V` the union of the value types; so `p |= {"knd": "http"}` is
  an error ("cannot update 'p' of type 'ProbeDict' with a result value
  of type 'dict[str, ...]'").

A dict shape may declare the type of the values of keys it doesn't
declare, as PEP 728 (accepted for Python 3.15) does with
`TypedDict(..., extra_items=T)`, or that it has no other keys, with
`closed=True` (`DictShape.SetExtraItems(T)`, with `Never` for closed;
`ExtraItems` and `Closed` report them). By default, a shape is open:
a dict of the shape may have other keys of unknown types, but a dict
literal may not. With extra items of type `E`:

- a dict literal (or comprehension) may have other keys, whose values
  are checked against `E`; `d["other"]` has type `E`, and
  `d["other"] = v` accepts `E`; the shape's constructor accepts
  `**kwargs` of type `E`; and the values of non-constant keys, and
  the dict methods, include `E`;
- a shape `B` is assignable to `A` (with extra items `E`) only if each
  key of `B` that `A` doesn't declare is not required and has type
  `E`, and the extra items of `B` have type `E` (an open `B` has extra
  items of type `object`); a key of `A` that `B` lacks may be one of
  `B`'s extra items, if it is not required and has their type;
- a closed shape, or one with extra items, is assignable to
  `Mapping[str, V]` for `V` the union of its value types and `E`;
- dynamic checks accept a dict whose other keys have values of type `E`.

A closed shape has no other keys: a dict literal with another key, or
`d["other"]`, is an error, and only a closed shape is assignable to a
closed shape.

## Path types

`T["path"]`, for a record or dict shape `T`, is the type at that path
within `T`, like TypeScript's indexed access types. A path is a
sequence of segments separated by `.`; each segment is a field (or
key) name followed by zero or more `[]`, each of which selects the
element type of a list (or other sequence) or the value type of a
mapping. The type of each field is its read type with `None` removed.
For example, `Probe["httpGet"]` is `HTTPGetAction` for a field of type
`HTTPGetAction | None`, and `Widget["spec.items[]"]` is the element
type of the list field `items` of the field `spec`. An unknown field
is an error that suggests the nearest name: "type 'Probe' has no field
"httpGt" in path "httpGt" (did you mean "httpGet"?)". Field names
containing `.` or `[` cannot be used in paths. (`types.PathType`
computes path types for any type.)

## Interface files

An *interface file* (by convention, with the extension `.stari`) is
a declaration-only Starlark file, like Python's `.pyi` stub files
and TypeScript's `.d.ts` files. It describes the static types of a
module, or of a predeclared environment: the names it declares, their
types, and the types (records, dict shapes, and aliases) they denote.
Interface files are never executed; they are parsed with the option
`syntax.FileOptions.InterfaceFile`, which implies the type syntax,
and loaded by package `go.starlark.net/types/iface`. Package
`go.starlark.net/types/stubgen` writes them from Go types.

An interface file may contain only:

- a module docstring, and a docstring after any declaration;
- `load` statements, which load types and names from other modules
  and interface files;
- `type` alias statements;
- declarations without a value, `NAME: T`;
- `def` statements whose body is a docstring, `...`, or both, with full
  annotations, `*`, `*args`, `**kwargs`, and (unlike other Starlark
  files) `/`, after the positional-only parameters, as in Python. A
  default value is `...` or a constant;
- `class` statements, which declare records and dict shapes (below);
- aliases `NAME = OTHER`, which give `NAME` the type of `OTHER`, and the
  type it denotes, if any. Since loaded names are local to a file, as
  in any Starlark file, this is how an interface file re-exports a
  loaded name: `load("api.stari", _Probe = "Probe")` then
  `Probe = _Probe`;
- the functional form of a dict shape, `NAME = TypedDict("NAME", {...})`.

`Literal`, `TypedDict`, `Required`, `NotRequired`, and `struct` are
available without loading them (`types.InterfaceUniverse`), as are
`set` and the other universal names. So an interface file may write
struct types: `struct[{"a": int}]`, `struct[{"a": int}, ...]`, and
`struct`.

An environment declares the predeclared name `struct`, the struct
function that is also the type constructor `struct`, by the alias
`struct = struct`. (As in Python, where the right operand of `x = x`
at top level is the built-in, an alias of a universal name to itself
re-exports it.) A `.star` file whose environment declares it may call
`struct(name = "x", port = 80)`, whose type is
`struct[{"name": str, "port": int}]`, and use `struct[{...}]` in
annotations, exactly as when a Go application predeclares the struct
function with the type `types.StructFunction` (see below).

```python
struct = struct
"""The struct function."""

def endpoint(e: struct[{"host": str}, ...]) -> struct[{"url": str}]: ...
``` The parser reports any other statement as an
error ("interface files may contain only declarations, not an if
statement").

Unlike other files, the declarations of an interface file may refer
to each other in any order: type aliases, classes, and aliases are
evaluated on demand. Only a true cycle (`type A = B; type B = A`, or a
path type of a class within its own declaration) is an error.

### Records

A class whose bases are not dict shapes declares a record. Its bases
are its supertypes (such as `Mapping[str, Any]`, or other records,
whose fields it inherits). Following `.pyi` conventions:

```python
class Probe(Mapping[str, Any]):
    """Probe describes a health check."""

    name: Required[str]
    """The name of the probe."""

    initialDelaySeconds: int | None
    """Seconds after the container starts before the probe runs."""

    @property
    def httpGet(self) -> HTTPGetAction | None:
        """The HTTP request to perform."""
    @httpGet.setter
    def httpGet(self, value: HTTPGetAction | HTTPGetActionDict | None) -> None: ...

    @property
    def uid(self) -> str:
        """The unique ID, assigned by the host."""

    @overload
    def __getitem__(self, key: Literal["failure-threshold"]) -> int | None:
        """A key that is not an identifier."""
    @overload
    def __setitem__(self, key: Literal["failure-threshold"], value: int | None) -> None: ...

    def describe(self, verbose: bool = ...) -> str:
        """Describe returns a description of the probe."""
```

- A plain annotated field, `name: T`, has the same read and assignment
  type. The docstring after it documents it, as pyright supports.
- `Required[T]` marks a required field (a mandatory parameter of the
  constructor), as PEP 655 does for `TypedDict`. A property's result
  may also be `Required[T]`.
- A `@property` without a setter is a read-only field. With a setter,
  `@name.setter`, whose second parameter has the assignment type, it
  is a field whose assignment type may differ from its read type, as
  pyright treats asymmetric properties.
- A field whose name is not an identifier is declared by an
  `@overload` of `__getitem__` whose key parameter has a single
  literal type, with optionally a matching `@overload` of
  `__setitem__`, as Python type checkers model key-specific index
  types. Without `__setitem__`, the field is read-only.
- `def __getattr__(self, name: str) -> T: ...` declares that the record
  has extra fields of read type `T`, and an optional following
  `def __setattr__(self, name: str, value: U) -> None: ...`, that they
  accept `U` (see Records above). Without `__setattr__`, extra fields
  are read-only.

  ```python
  class Note(Mapping[str, Any]):
      text: Required[str]

      def __getattr__(self, name: str) -> Any: ...
      def __setattr__(self, name: str, value: Any) -> None: ...
  ```
- An operator method declares an operator (see Records above), as in
  Python stubs: `__add__`, `__sub__`, `__mul__`, `__truediv__`,
  `__floordiv__` and `__mod__`, the reflected `__radd__`, `__rsub__`,
  `__rmul__`, `__rtruediv__`, `__rfloordiv__` and `__rmod__`, and the
  ordering methods `__lt__`, `__le__`, `__gt__` and `__ge__`, each
  `(self, other: T) -> R`, whose parameter type selects the other
  operand; and the unary `__neg__` and `__pos__`, `(self) -> R`.
  Several declarations of one method, with `@overload`, declare it for
  several operand types. `__eq__` and `__ne__` are errors, since
  equality is always permitted. Operator methods are not fields.

  ```python
  class Quantity:
      def __add__(self, other: Quantity) -> Quantity: ...
      @overload
      def __mul__(self, other: int | float) -> Quantity: ...
      @overload
      def __mul__(self, other: Quantity) -> float: ...
      def __rmul__(self, other: int | float) -> Quantity: ...
      def __lt__(self, other: Quantity) -> bool: ...
      def __neg__(self) -> Quantity: ...
  ```
- Any other `def` is a method, documented by its docstring. Its first
  parameter, `self`, has no annotation.
- The constructor is derived from the fields (see Records above);
  `def __init__(self, ...)` declares an explicit one.
- A `def` decorated with `@staticmethod` declares a class field: a
  member of the class value, such as `Garden.type`, not of its
  instances. It has no `self` parameter, and may have a docstring with
  an `Args:` section. A `@classmethod` is the same, except that its
  first parameter, `cls`, has no annotation and is dropped, as `self`
  is. A parameter with a literal type, such as
  `path: Literal["spec", "spec.beds[]"]`, completes its values in
  tools, as for any function.

  ```python
  class Garden(Labeled):
      @staticmethod
      def type(path: Literal["spec", "spec.beds[]"]) -> Callable[..., Any]:
          """Type returns the constructor of the type at a path.

          Args:
            path: A path within a garden.
          """

      @classmethod
      def named(cls, name: str) -> Garden: ...
  ```

### Dict shapes

A class whose bases are `TypedDict` or other dict shapes declares a
dict shape, as in Python:

```python
class ProbeDict(TypedDict, total=False):
    name: Required[str]
    initialDelaySeconds: int | None

Weird = TypedDict("Weird", {"a-b": int, "c.d": str}, total=False)
"""Keys that are not identifiers need the functional form."""
```

Keys are required unless `total=False`; `Required[T]` and
`NotRequired[T]` override this for a key. A dict shape inherits the
keys of its bases, and may not redeclare them.

The keywords `extra_items=T` and `closed=True` (PEP 728) declare the
extra items of a shape, in both the class and the functional form. A
shape inherits the extra items of its bases; it may not change their
type, nor reopen a closed base with `closed=False`.

```python
class NoteDict(TypedDict, total=False, extra_items=str | int):
    text: Required[str]

class StrictDict(TypedDict, closed=True):
    name: str

Labels = TypedDict("Labels", {"app.name": str}, total=False, extra_items=str)
```

### Docstrings

Docstrings are cleaned as by Python's `inspect.cleandoc`
(`types.CleanDocstring`). A function's parameters are documented by a
Google-style `Args:` section of its docstring (`types.DocstringParams`),
which tools show per parameter.

### Loading

`iface.Loader` loads interface files and Starlark files statically,
with their dependencies, and caches the results by a hash of their
contents, options, environment, and dependencies (`iface.Cache`), so
that a file is parsed and checked again only when it or one of its
dependencies changes. When a load label resolves to both `x.star` and
`x.stari` (or has no extension), the interface file defines the
module's static types, as `.pyi` files do over `.py` files.
`Loader.For(file)` is a `types.Loader` for `starlark.FileProgramLoader`.
An `iface.Env` is a static predeclared environment, typically the
exports of an interface file: its names, their types, and the type
constructors they denote, which may be used in annotations.
`iface.Check` resolves and checks a file in such an environment
without executing anything. Resolve errors (such as an undefined name)
do not prevent it from determining the types of the rest of the file,
so that tools can work on files being edited; a module with resolve
errors still fails to load. Every declaration keeps its position, for
go-to-definition: `Module.ExportPosition`, the `Position` of records,
dict shapes, aliases and documented callables, and the `Pos` of fields
and keys.

## Types from JSON Schema

Hosts often describe the data their users write with schemas: JSON
Schemas for configuration values, or the schema objects of an OpenAPI
document for API objects. Package `go.starlark.net/types/jsonschema`
maps such schemas to the types above, with one documented mapping, so
that every host gets the same types from the same schemas and none
has to write the conversion. The language server uses it for
schema-backed load labels (see [lsp.md](lsp.md#the-host-query)), and
hosts use the same Go API at run time, so the host's run-time checks
and the editor agree by construction.

This follows two precedents:

- **F# type providers**, which compute types from external schemas
  inside the compiler, with no generated code checked in;
- **the `x-go-type`-style vendor keywords of OpenAPI generators**,
  such as oapi-codegen's, for what a schema can't express.

### Sources and dialects

`jsonschema.Load(name, data, dialect)` parses a JSON document, or a
stream of YAML documents, into a `Source`. A `$ref` resolves within
the document that contains it, by JSON pointer (`#/$defs/Bed`); a
`$ref` to another document, or to an anchor, is mapped to `Any`, with
a warning (`Module.Warnings`). The dialects are:

| Dialect | Meaning |
|---|---|
| `2020-12` (the default) | JSON Schema 2020-12. A `$ref` with other constraints is their conjunction, as `allOf`. |
| `openapi-3.0` | OpenAPI 3.0 schema objects: `nullable: true` adds `None`, and a `$ref` ignores its siblings (except documentation). |
| `openapi-3.1` | OpenAPI 3.1 schema objects, which are JSON Schema 2020-12. |

`$ref`s to `#/components/schemas/...`, `#/$defs/...` and
`#/definitions/...` name their types after the definition (below).

`jsonschema.Generate(exports, opts)` maps the schemas named by
`exports`, a map from an exported name to a `Ref` (a source, a YAML
document index, a JSON pointer and an optional JSON Merge Patch,
RFC 7386, applied before mapping), to a `Module`: the text of an
interface file that declares the exports and every type reached from
them, with the schema location of each declaration
(`Module.Location(line)`). Only what is reached from the exports is
mapped, so a large source, such as an OpenAPI document with
thousands of definitions, costs only what is used.
`Module.Load(loader)` loads it with an `iface.Loader`; the loader
resolves the labels of its loads (`Module.Loads`). A `jsonschema.Cache`
parses each source once, by content, and memoizes the modules
generated from it.

An export whose schema is an object with properties is a record of
the export's name and its dict shape (`Values` and `ValuesDict`); any
other export is a type alias of that name.

### The mapping

| JSON Schema | Starlark type |
|---|---|
| `string` | `str` |
| `integer` | `int` |
| `number` | `int \| float` |
| `boolean` | `bool` |
| `null`, OpenAPI 3.0 `nullable: true` | `None` in a union |
| `array` with `items: T` | `list[T]` (`list[Any]` without `items`) |
| `object` with `properties` | a record `R` and its dict-shape companion `RDict` |
| `object` with only `additionalProperties: S` (or `patternProperties`) | `dict[str, S]` |
| `object` with neither | `dict[str, Any]` |
| `object` with `properties` and `additionalProperties` (`true` or a schema `S`) | an open record (`__getattr__` of `S`, or `Any`) and an open shape (`extra_items=S`) |
| `enum`, `const` | `Literal[...]` for strings; other values give their types, so a mixed enum `["a", 1, null]` is `Literal["a"] \| int \| None` |
| `oneOf`, `anyOf` | the union of the alternatives (alternatives that only constrain the schema, such as sets of `required` properties, are ignored; alternatives beside `properties` each include them) |
| `allOf` | the schemas merged: their properties (a property in several is the `allOf` of its schemas), their required properties, and the first of each other keyword |
| `required` | required fields, and required keys of the dict shape (`Required[T]`) |
| a list of types, `type: [string, "null"]` | the union |
| `true`, `{}`, no type | `Any` |
| `false` | `Never` |
| `description` | the documentation of the type or field |
| `default`, `deprecated` | documentation text: "Default: `1`." and "Deprecated." |
| `readOnly: true` on an object | its record's fields are read-only |
| `readOnly: true` on a property | the field is read-only |
| `title` | the type name |
| a named schema that is not an object (an enum, say) | a type alias of that name, when it is more than a single primitive |

**Fields.** The fields of a record follow the convention that hosts
already use for objects that convert dicts:

- a field of record type `R` reads as `R` and accepts `R | RDict | None`;
- a list field reads as `list[T]` and accepts `Sequence[T | TDict] | None`;
- a map field reads as `dict[str, V]` and accepts `Mapping[str, ...] | None`;
- any other field reads and accepts its type, with `None` unless it
  is required;
- a field of a read-only record, or of a type that contains one,
  accepts nothing: it is read-only.

The keys of a dict shape have the types that the fields accept, without
the `None` that clears a field. A property whose name is not an
identifier is a key of the record (an `@overload` of `__getitem__`),
whose record is then a `Mapping[str, Any]`; its dict shape uses the
functional form.

**Names.** A type is named:

1. `x-starlark-name`, if present;
2. else its `title`, made an identifier (`"Garden bed"` is
   `GardenBed`);
3. else, for a named definition (a key under `$defs`, `definitions`
   or `components/schemas`), the last dot-separated segment of its
   key: `io.k8s.api.core.v1.Container` is `Container`;
4. else, for an inline object, the name of its parent and the
   camel-cased property path: the items of `beds` within `spec` of
   `Garden` are `GardenSpecBeds`; array items and map values add
   nothing.

An export is named by its export name. Every record `R` also declares
its dict shape `RDict`. A name already used (by another type, its
dict shape, a universal name such as `list`, or a name loaded by a
vendor keyword) is numbered: `Container2`. The types are reachable by
path as well: `Garden["spec.beds[]"]`.

### Vendor keywords

Keywords with the prefix `x-starlark-` say what a schema can't:

- **`x-starlark-type`**: the Starlark type of this schema instead of
  the mapped one: a type expression and the names it uses, each bound
  to a label and a symbol, or a plain string if it uses no names:

  ```json
  "x-starlark-type": {"expr": "Measure | str", "load": {"Measure": ["@garden", "Measure"]}}
  ```

  The read type is the expression, and the assignment type too, unless
  `x-starlark-assign` gives another.
- **`x-starlark-assign`**: the assignment type, in the same form.
- **`x-starlark-base`**: a base of the object's record, in the same
  form. Methods, class fields, operators and supertypes come from it,
  so a host declares the base of its objects once, in a host interface
  file: a `copy()` method, a static `type(path)`, a `Mapping[str, Any]`
  supertype.
- **`x-starlark-name`**: the type name, overriding the naming rule.

The names loaded by these keywords are local to the generated
interface file, as loads are in any file.

### Keyword rewrites

A host also takes schemas it doesn't own, such as files its users
write, that use the host's own vendor keywords. `Options.Rewrites`
maps such a keyword to a schema fragment. A schema in which the
keyword is `true` is replaced by the fragment applied to it as a JSON
Merge Patch, without the keyword: the fragment's keywords replace the
schema's, and a `null` removes one. So

```json
"x-acme-int-or-string": {"type": null, "anyOf": [{"type": "integer"}, {"type": "string"}]}
```

makes `{"type": "string", "x-acme-int-or-string": true}` the union
`int | str`. Precedence:

1. an export's merge patch applies first, to the referenced schema;
2. then the rewrites, to each schema as it is reached, in the order
   of their keywords' names (a later fragment overrides an earlier
   one); a fragment's own rewritten keywords are not rewritten again;
3. then the `x-starlark-` keywords, which may come from a fragment.

### Data schemas

`jsonschema.DataSchema(ref, opts)` returns the schema at a reference as
a standalone JSON Schema document, with its merge patch and the
rewrites applied and OpenAPI 3.0 `nullable` expressed as a `"null"`
type, for tools that validate data files, such as YAML editors. A
schema that is not the root of its document carries the document under
the key `x-starlark-document`, to which its `$ref`s are redirected.

## Static checking

Static checking applies only to *typed code*: functions whose
signature or body uses type syntax, and the top level of a file that
uses type syntax anywhere. The types of unannotated variables in typed
code are inferred from their first assignment, as by mypy: after
`x = [1]`, the assignment `x = ["a"]` is an error. (Pyright instead
gives an unannotated variable the union of the types of all its
assignments. We follow mypy and the Java implementation: the type of
a variable does not then depend on code far from its use, and narrowing
by assignment (see below) already gives precise types where a variable
holds values of several types of a declared union.) The checker reports,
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

Where the context of an expression determines the type it should
have, the checker infers the type of the expression with that
*expected type* in mind (bidirectional inference, as in pyright and
mypy). The expected type is the declared type of the variable, field,
or key to which a value is assigned; the type of the parameter to
which an argument is passed (if the callee has a single signature);
the declared result type of the function, for a return value; the
type of a parameter, for its default value; and, within a literal or
comprehension whose expected type is known, the expected element, key,
or value type. Conditional expressions and the operands of `or` pass
their expected type to their operands. This is what gives string
literals literal types, and dict literals dict shapes; the resulting
type must still be assignable to the expected one. `Table.ExpectedType`
reports the expected type of each expression, for tools such as
language servers.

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
- Package `go.starlark.net/types/jsonschema`: types from JSON Schemas
  and OpenAPI schema objects (see [Types from JSON Schema](#types-from-json-schema)).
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
  `types.StructConstructor`. If it also declares the function's type
  as `types.StructFunction`, with
  `starlark.NewTypedBuiltin("struct", starlarkstruct.Make, types.StructFunction)`,
  a call `struct(a = 1)` has the static type `struct[{"a": int}]`, the
  total struct type of its keyword arguments (with `**kwargs`, a
  partial one); otherwise its type is `Any`.) `struct + struct` has the fields of both
  operands, those of the right operand taking precedence.
- `types.Record` and `types.DictShape` are built by applications
  with `types.NewRecord(name)` and `types.NewDictShape(name)`,
  completed by `SetDoc`, `SetPosition`, `SetSupertypes`, `AddField`
  (`types.RecordField`), `AddClassField` (a member of the class value,
  such as a static method; see `Record.ClassFields` and
  `Record.ClassFieldByName`), `SetConstructor`, `SetDictShape`, and
  `AddKey` (`types.ShapeKey`), `Record.SetExtraFields` and
  `DictShape.SetExtraItems` (see above), so that records may refer to
  each other in cycles. Their first use freezes them. Each is also a type
  constructor (its `Apply` gives the type itself, or a path type), and
  its `Class()` is the type of the value of its name (a
  `types.ClassType`, which implements `HasFields`, `HasFieldNames`,
  `HasFieldDocs` and `HasFieldPositions` for the record's class
  fields). An application
  binds a name to a record by predeclaring a value that implements
  `TypeConstructorValue` (returning the record) and `TypedValue`
  (returning `Class()`).
- Optional interfaces document types for tools: `types.HasDoc`
  (`Doc() string`), `types.HasFieldDocs` (`FieldDoc(name) string`),
  `types.HasRequiredFields` (`Required(name) bool`),
  `types.HasParamDocs` (`ParamDoc(name) string`), `types.HasPosition`
  and `types.HasFieldPositions` (declaration positions). Records and
  dict shapes implement them all. `types.Document(c, types.CallableDoc{...})`
  returns a `types.DocumentedCallable`: a callable type with the
  signature of `c` that also carries a function name, doc string,
  per-parameter doc strings, and position. `types.HasReadOnlyFields`
  marks fields that may not be assigned, and `types.HasDictShape`
  names a record's dict-shape companion.
- Package `go.starlark.net/types/iface` loads interface files and
  checks Starlark files statically (see Interface files above):
  `iface.Loader` (fields `Resolve`, `ReadFile`, `Env`, `Options`,
  `Strict`, `Cache`; methods `Load(name)` and `For(from)`),
  `iface.Module` (a `types.LoadableModule`, with `ExportDoc`,
  `ExportPosition`, `ExportBinding`, `Errors`), `iface.Env`,
  `iface.NewEnv`, `iface.Check`, `iface.Cache`, `iface.FileOptions`.
- `types.Infer(file, table, module)` returns a `types.Info`, the type
  information that tools such as language servers need: the inferred
  type of each expression (`TypeOf`), the type expected of it
  (`ExpectedType`), and the types of variables (`BindingType`). Unlike
  `Check`, it infers the types of all code, annotated or not (so the
  variables of unannotated code take the types of their first
  assignments), reports no errors, and works on a copy of the table,
  so it may run concurrently with other uses of the table.
- `types.Printer` formats types for display. Since types are
  interned, a type alias isn't part of the type it denotes, and
  `String` prints `Literal["spring", "summer", …]` in full. A `Printer`
  is given the aliases in scope (`Aliases`, a map from types to names;
  only unions are named) and prints any union equal to an alias by its
  name. A union that contains all the elements of one, such as
  `Season | None`, also uses its name. `MaxUnion` limits the number of
  elements of a union that are printed, as in `Literal["a", "b", … 98
  more]`. The zero `Printer` prints as `String` does. `Printer.Signature`
  is the counterpart of `types.Signature`. `types.AliasType(c)` returns
  the type a non-generic type alias constructor denotes.
- Package `go.starlark.net/types/stubgen` writes interface files from
  Go types (`stubgen.Write` of a `stubgen.Module` of `stubgen.Entry`
  values, with a `stubgen.Resolver` for the types of other modules),
  and compares Go types with those loaded from interface files
  (`stubgen.Compare`, `stubgen.CompareModule`), like mypy's stubtest.
  A type that an interface file cannot express is an error. Struct
  types are written as `struct[{...}]`, and a value entry of type
  `types.StructFunction` (whatever Go value the application
  predeclares for it) as the alias `name = struct`.
- Package `go.starlark.net/syntax/format` formats Starlark files as
  buildifier formats .bzl files (`format.Source(filename, src, opts)`),
  keeping the string literals of type expressions, which buildtools
  does not yet parse. It cannot format the class statements and
  decorators of interface files.
- `starlark.NewTypedBuiltin(name, fn, t)` creates a built-in function
  with the declared callable type `t` (which may be a
  `types.DocumentedCallable`), which static checking uses for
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
  serialized by `Program.Write`. (Literal types can be; records and
  dict shapes cannot.)
- Literal types, records, dict shapes, path types, expected-type
  (bidirectional) inference, and interface files are Go extensions;
  Bazel has none of them.
