# Tests of the static type checker. See TestCheckFiles in checker_test.go.
#
# Each chunk is a separate file, type-checked with type syntax enabled.
# A line with a comment of three '#' characters followed by a quoted
# regexp must cause an error matching the regexp; errors on the same
# line are matched together.
# The error message includes the position, so a pattern beginning
# ":COL: " also checks the column. A chunk containing "option:foo"
# predeclares the types Foo and MutableFoo (see checkerUseFooModule),
# one containing "option:collections" predeclares the
# application-defined collection types of useCollectionsModule, and
# one containing "option:untypedcalls" enables CheckUntypedCalls and
# predeclares the typed values of useUntypedCallsModule, and one
# containing "option:records" predeclares the records, dict shapes, and
# literal types of useRecordsModule (records_helpers_test.go).

# assignment_simple
n: int = 123
---
n: int = "abc" ### `:1: cannot assign type 'str' to 'n' of type 'int'`
---
n: int
n = "abc" ### `:1: cannot assign type 'str' to 'n' of type 'int'`
---
# infer_assignment
n = 123
n + 456
x: bool  # ensure toplevel code is type-checked
---
n = 123
n + "456"  # not a static type error in untyped code
---
n = 123
n + "456" ### `operator '\+' cannot be applied to types 'int' and 'str'`
x: bool  # ensure toplevel code is type-checked
---
n = 123
n = "456"  # subsequent assignments do not change the type ### `cannot assign type 'str' to 'n' of type 'int'`
x: bool    # ensure toplevel code is type-checked
---
# Never cannot have a value assigned to it.
never: Never
never = 123 ### `cannot assign type 'int' to 'never' of type 'Never'`
---
# ... unless the RHS is also Never, which cannot have a value either. (Silly but legal.)
never: Never
also_never: Never
never = also_never
---
# TODO: #28037 - in mypy, this is an error (attempt to use a variable of unknown type, since
# the assignment is lexically below first use). We should treat it the same.
def f() -> None:  # ensure function is type-checked
    for i in [0, 1]:
        if i == 1:
            n + "456"
        else:
            n = 123
---
# assignment_to_immutable_supertype
list_lvalue: list[int]
dict_lvalue: dict[str, int]

a: object = list_lvalue
b: Sequence[int] = list_lvalue
c: Collection[int|float|str] = list_lvalue  # immutable collections covariant
d: Mapping[str, int|float] = dict_lvalue  # Mapping (not dict!) covariant in value
e: Collection[str|int] = dict_lvalue  # as keys
f: tuple[int, ...] = ()
---
# assignment_rvalue_inference
# Empty list literals can be assigned to a target of any collection type, and empty dict
# literals can be assigned to any mapping type (recursively).
a: list[int] = []
b: Sequence[str] = []
c: Collection[bool] = []
d: dict[str, int] = {}
e: Mapping[str, int] = {}
f: Collection[str] = {}  # as collection of keys
---
# Non-empty list/dict rvalues can be assigned to covariant mutable list/dict types
# (recursively)
g: list[int|float] = [1, 2, 3] + [4, 5, 6]
h: list[list[int]|dict[str, str]] = [[]] if 1 == 0 else [{}]
---
# ... but not to incompatible ones.
x: list[float] = [1, 2, 3] ### `:1: cannot assign type 'list\[int\]' to 'x' of type 'list\[float\]'`
y: dict[str, int] = {'a': 1.0} ### `cannot assign type 'dict\[str, float\]' to 'y' of type 'dict\[str, int\]'`
---
# sequence_assignment
x: int|str
x, y = 1, "2"
x, y = ["3", "4"]
x, y = {"a": 3.14, "b": 2.71}  # a dict is treated as its sequence of keys
s: set[str]
x, y = s
---
# Multi-level lhs sequences
(x, (y, z)) = [1, [2, 3]]
---
y: list[int]
x, (y[0],) = 1, [2]
---
a: list[Any]
(x, (y, [z])) = a
---
x: str
x, y = "ab"  # type error: strings are not iterable in Starlark ### `:1: cannot assign non-iterable type 'str' to '\(x, y\)'`
---
x: str
x, y = ("ab",) ### `:1: cannot assign type 'tuple\[str\]' to '\(x, y\)'; want 2-element sequence`
---
x: int
x, y = 1, 2, 3 ### `:1: cannot assign type 'tuple\[int, int, int\]' to '\(x, y\)'; want 2-element sequence`
---
x: list[int] = [0]
x[0], y, z = 1, 2, "3"
y + z ### `:3: operator '\+' cannot be applied to types 'int' and 'str'`
---
z: list[int|bool]
x, y = z
x + y ### `:3: operator '\+' cannot be applied to types 'bool \| int' and 'bool \| int'`
---
# lhs is type-checked even if rhs is Any.
x: int
z: Any
x[0], y = z ### `:2: cannot index 'x' of type 'int'`
---
# sequence_assignment_order_of_operations
_: Any  # ensure toplevel code is type-checked
x, x[0] = ((1,), 2) ### `:4: x of type 'tuple\[int\]' does not support item assignment`
---
# sequence_assignment_rvalue_inference
x: list[int|str]
y: tuple[list[int|str], dict[int|str, int|str]]
x, y = [], ([], {})
x, y = ["a", "b"], ([1, 2], {"a": "b"})
---
# canTolerateIrrelevantStatementTypes
type A = int
int # expression statement
def f() -> None:
    for i in [0, 1]:
        if i == 1:
            break
        else:
            continue
---
# infer_dot
# option:foo
n: int
n.f ### `:2: 'n' of type 'int' does not have field 'f'`
---
# option:foo
s: struct[{'f': int}]
s.g ### `:2: 's' of type 'struct\[\{"f": int\}\]' does not have field 'g'`
---
# option:foo
o: Foo[int]
o.g ### `:2: 'o' of type 'Foo\[int\]' does not have field 'g'`
---
# assignment_dot
# option:foo
o1: MutableFoo[int]
o1.f = 123

o2: Any
o2.f = 123
---
# option:foo
s: str
s.f = 123 ### `:2: 's' of type 'str' does not have field 'f'`
---
# option:foo
o: Foo[int]  # immutable
o.f = 123 ### `:1: o of type 'Foo\[int\]' does not support field assignment`
---
# option:foo
o: MutableFoo[int]
o.f = 'abc' ### `:1: cannot assign type 'str' to 'o\.f' of type 'int'`
---
# option:foo
o: MutableFoo[int]
o.g = 123 ### `:2: 'o' of type 'MutableFoo\[int\]' does not have field 'g'`
---
# option:foo
o: MutableFoo[int] | MutableFoo[bool]
o.f = 123 ### `:1: cannot assign type 'int' to 'o\.f' which expects a value satisfying all of the 2 types \['bool', 'int'\]`
---
# Never cannot have a value
# option:foo
never: Never
never.f = 123 ### `:1: cannot assign type 'int' to 'never\.f' of type 'Never'`
---
# ... unless the RHS is also Never, which cannot have a value either. (Silly but legal.)
# option:foo
never: Never
never.f = never
---
# assignment_to_struct
# option:foo
rhs: Foo[int]
any_struct: struct = rhs
compatible_total_struct: struct[{"f": int | str}] = rhs
compatible_partial_struct: struct[{"f": int | str}, ...] = rhs
struct_of_no_fields: struct[{}] = rhs
---
# option:foo
rhs: Foo[int]
incompatible_total_struct: struct[{"f": int, "g": str}] = rhs ### `:1: cannot assign type 'Foo\[int\]' to 'incompatible_total_struct' of type 'struct\[\{"f": int, "g": str\}\]'`
---
# infer_index_nonIndexable
n: int
n["abc"] ### `:2: cannot index 'n' of type 'int'`
---
# Any doesn't save us from doing a bad operation on a non-Any type.
n: int
a: Any
n[a] ### `:2: cannot index 'n' of type 'int'`
---
# assignment_index_nonIndexable
n: int
n["abc"] = 123 ### `:2: cannot index 'n' of type 'int'`
---
# assign_index_any
a: Any
a["abc"] = 123
---
# assign_index_never
never: Never
never[123] = 123 ### `:1: cannot assign type 'int' to 'never\[123\]' of type 'Never'`
---
# infer_index_dict
d: dict[str, int]
d[123] ### `:2: 'd' of type 'dict\[str, int\]' requires key type 'str', but got 'int'`
---
# assignment_index_dict
# Exact match.
d1: dict[str, int]
d1["abc"] = 123

# Subtyping match.
d2: dict[object, int]
d2["abc"] = 123

# Any match.
a: Any
d1["abc"] = a
---
d: dict[str, int]
d["abc"] = "abc" ### `:1: cannot assign type 'str' to 'd\["abc"\]' of type 'int'`
---
# This failure is through the infer() code path, also exercised in the test case above.
d: dict[str, int]
d[123] = 123 ### `:2: 'd' of type 'dict\[str, int\]' requires key type 'str', but got 'int'`
---
# infer_index_list
arr: list[str]
arr["abc"] ### `:4: 'arr' of type 'list\[str\]' must be indexed by an integer, but got 'str'`
---
# assignment_index_list
# Normal case.
arr: list[str]
arr[123] = "abc"

# Any as index.
a: Any
arr[a] = "abc"

# Any as value.
arr[123] = a
---
arr: list[str]
arr[123] = 456 ### `:1: cannot assign type 'int' to 'arr\[123\]' of type 'str'`
---
# This failure is through the infer() code path, also exercised in the test case above.
arr: list[str]
arr["abc"] = "xyz" ### `:4: 'arr' of type 'list\[str\]' must be indexed by an integer, but got 'str'`
---
# infer_index_str
s: str
s["abc"] ### `:2: 's' of type 'str' must be indexed by an integer, but got 'str'`
---
# assignment_index_str
# Normal case.
s: str
s[123] = "abc" ### `:1: s of type 'str' does not support item assignment`
---
# Any as index.
s: str
a: Any
s[a] = "abc" ### `:1: s of type 'str' does not support item assignment`
---
# Any as value.
s: str
a: Any
s[123] = a ### `:1: s of type 'str' does not support item assignment`
---
s: str
s[123] = 456 ### `:1: cannot assign type 'int' to 's\[123\]' of type 'str'`
---
# This failure is through the infer() code path, also exercised in the test case above.
s: str
s["abc"] = "xyz" ### `:2: 's' of type 'str' must be indexed by an integer, but got 'str'`
---
# infer_index_tuple
# Bad index type.
t: tuple[int, str, bool]
t["abc"] ### `:2: 't' of type 'tuple\[int, str, bool\]' must be indexed by an integer, but got 'str'`
---
t: tuple[str, ...]
t["abc"] ### `:2: 't' of type 'tuple\[str, \.\.\.\]' must be indexed by an integer, but got 'str'`
---
# Statically knowable index out-of-range.
t: tuple[int, str, bool]
t[3] ### `:2: 't' of type 'tuple\[int, str, bool\]' is indexed by integer 3, which is out-of-range`
---
t: tuple[int, str, bool]
t[-4] ### `:2: 't' of type 'tuple\[int, str, bool\]' is indexed by integer -4, which is out-of-range`
---
# assignment_index_tuple
# Cannot assign a value to a tuple index
t: tuple[int, str, bool]
t[1] = "abc" ### `:1: t of type 'tuple\[int, str, bool\]' does not support item assignment`
---
t: tuple[str, ...]
t[1] = "abc" ### `:1: t of type 'tuple\[str, \.\.\.\]' does not support item assignment`
---
# ... even when the value is Any
val: Any
t: tuple[int, str, bool]
t[1] = val ### `:1: t of type 'tuple\[int, str, bool\]' does not support item assignment`
---
val: Any
t: tuple[str, ...]
t[1] = val ### `:1: t of type 'tuple\[str, \.\.\.\]' does not support item assignment`
---
# ... or the index is unknown
i: Any
t: tuple[int, str, bool]
t[i] = "abc" ### `:1: t of type 'tuple\[int, str, bool\]' does not support item assignment`
---
i: Any
t: tuple[str, ...]
t[i] = "abc" ### `:1: t of type 'tuple\[str, \.\.\.\]' does not support item assignment`
---
# If the value is of the wrong type, we still report an error about tuple index assignment.
t: tuple[int, str, bool]
t[1] = {"foo": "bar"} ### `:1: t of type 'tuple\[int, str, bool\]' does not support item assignment`
---
t: tuple[str, ...]
t[1] = {"foo": "bar"} ### `:1: t of type 'tuple\[str, \.\.\.\]' does not support item assignment`
---
# assignment_index_nested
x: list[list[int]]
x[0][0] = 1
---
x: list[tuple[int]]
x[0][0] = 1 ### `:1: x\[0\] of type 'tuple\[int\]' does not support item assignment`
---
# assignment_index_union
u: list[int] | dict[Any, int]
u[1] = 123
---
u: list[str] | list[int]
u[1] = "abc" ### `:1: cannot assign type 'str' to 'u\[1\]' which expects a value satisfying all of the 2 types \['int', 'str'\]`
---
u: list[str|int]
u[1] = "abc"
---
# augmented_assignment
# option:foo
x: list[int]
x += [1, 2]
x[0] += 3

y: dict[str, int]
y |= {"answer": 42}
y["key"] //= 2

z: set[int|str]
z_rhs: set[str]
z ^= z_rhs

w: MutableFoo[int]
w.f *= 2
---
# Augmented assignment to an immutable value is legal as long as the types match.
# option:foo
x: int | float
x += 1.5

y: str
y *= 2

z: tuple[int, ...]
z += (1, 2)
---
# Binary operator cannot be applied to LHS and RHS types.
# option:foo
x: int
x += "abc" ### `:3: operator '\+=' cannot be applied to types 'int' and 'str'`
---
# TODO(b/141263526): we may want to support list += sequence.
# option:foo
x: list[int]
x += (1, 2) ### `:3: operator '\+=' cannot be applied to types 'list\[int\]' and 'tuple\[int, int\]'`
---
# Binary operator can be applied to LHS and RHS types, but the result is not assignable to LHS
# option:foo
x: int
x += 1.5 ### `:3: operator '\+=' cannot be applied to types 'int' and 'float': cannot update 'x' of type 'int' with a result value of type 'float'`
---
# option:foo
x: dict[str, int]
x |= {1: 2.3} ### `:3: operator '\|=' cannot be applied to types 'dict\[str, int\]' and 'dict\[int, float\]': cannot update 'x' of type 'dict\[str, int\]' with a result value of type 'dict\[int \| str, float \| int\]'`
---
# option:foo
x: tuple[int, str]
x += ("hello", ) ### `:3: operator '\+=' cannot be applied to types 'tuple\[int, str\]' and 'tuple\[str\]': cannot update 'x' of type 'tuple\[int, str\]' with a result value of type 'tuple\[int, str, str\]'`
---
# Invalid index/field assignments.
# option:foo
x: str
x[1] += "a" ### `:1: x of type 'str' does not support item assignment`
---
# option:foo
x: tuple[int, ...] | list
x[0] += 42 ### `:1: x of type 'tuple\[int, \.\.\.\] \| list\[Any\]' does not support item assignment`
---
# option:foo
x: Foo[int] # immutable
x.f *= 2 ### `:1: x of type 'Foo\[int\]' does not support field assignment`
---
# option:foo
x: MutableFoo[int] | Foo[int]  # potentially immutable
x.f *= 2 ### `:1: x of type 'Foo\[int\] \| MutableFoo\[int\]' does not support field assignment`
---
# infer_slice
# Invalid operand type
x: int; x[:2:-1] ### `invalid slice operand 'x' of type 'int', expected Sequence or str`
---
# Invalid index types
x: str; [][x:] ### `got 'str' for start index, want int`
---
y: Any | bool; [][:y:] ### `got 'Any \| bool' for stop index, want int`
---
z: float; [][::z] ### `got 'float' for slice step, want int`
---
# Invalid step
x: list; x[::0] ### `slice step cannot be zero`
---
# infer_unary_operator
# Unsupported operations.
x: str
-x ### `:1: operator '-' cannot be applied to type 'str'`
---
x: str
+x ### `:1: operator '\+' cannot be applied to type 'str'`
---
x: str
~x ### `:1: operator '~' cannot be applied to type 'str'`
---
x: str | int
-x ### `:1: operator '-' cannot be applied to type 'int \| str'`
---
# infer_comparison
# unsupported operations
x: str; y: int; x < y ### `operator '<' cannot be applied to types 'str' and 'int'`
---
x: bool; 0.0 > x ### `operator '>' cannot be applied to types 'float' and 'bool'`
---
x: str; y: str; {x: 1} >= {y: 2} ### `operator '>=' cannot be applied to types 'dict\[str, int\]' and 'dict\[str, int\]'`
---
x: dict[str, int]; y: Any; x < y ### `operator '<' cannot be applied to types 'dict\[str, int\]' and 'Any'`
---
x: Any; y: dict[str, int]; x >= y ### `operator '>=' cannot be applied to types 'Any' and 'dict\[str, int\]'`
---
# because lhs str is incomparable to rhs int (and vice versa)
x: int | str; y: int | str; x < y ### `operator '<' cannot be applied to types 'int \| str' and 'int \| str'`
---
# Incomparable compound types
x: list[int|str]; y: list[str]; x < y ### `operator '<' cannot be applied to types 'list\[int \| str\]' and 'list\[str\]'`
---
x: tuple[int, str]; y: tuple[str, int]; x >= y ### `operator '>=' cannot be applied to types 'tuple\[int, str\]' and 'tuple\[str, int\]'`
---
x: tuple[int, str]; y: tuple[int|str, ...]; x >= y ### `operator '>=' cannot be applied to types 'tuple\[int, str\]' and 'tuple\[int \| str, \.\.\.\]'`
---
x: list[tuple[str, int]]; y: list[tuple[bool, Any]]; x >= y ### `operator '>=' cannot be applied to types 'list\[tuple\[str, int\]\]' and 'list\[tuple\[bool, Any\]\]'`
---
# infer_plus_binary_operator
# unsupported operations
x: str; x + 1 ### `operator '\+' cannot be applied to types 'str' and 'int'`
---
x: int|str; y: str; x + y ### `operator '\+' cannot be applied to types 'int \| str' and 'str'`
---
# infer_pipe_binary_operator
# unsupported operations
x: int; x | 2.0 ### `operator '\|' cannot be applied to types 'int' and 'float'`
---
x: int|set[int]; y: int|set[int]; x | y ### `operator '\|' cannot be applied to types 'set\[int\] \| int' and 'set\[int\] \| int'`
---
# infer_ampersand_binary_operator
# unsupported operations
x: int; x & 2.0 ### `operator '&' cannot be applied to types 'int' and 'float'`
---
x: int; y: set[int]; x & y ### `operator '&' cannot be applied to types 'int' and 'set\[int\]'`
---
# infer_caret_binary_operator
# unsupported operations
x: int; y: float; x ^ y ### `operator '\^' cannot be applied to types 'int' and 'float'`
---
x: int; y: set[int]; x ^ y ### `operator '\^' cannot be applied to types 'int' and 'set\[int\]'`
---
# infer_bitshift_binary_operators
# unsupported operations
x: int; x << 2.0 ### `operator '<<' cannot be applied to types 'int' and 'float'`
---
x: bool; y: int; x >> y ### `operator '>>' cannot be applied to types 'bool' and 'int'`
---
# infer_minus_binary_operator
# unsupported operations
x: str; x - 1 ### `operator '-' cannot be applied to types 'str' and 'int'`
---
x: int; y: set[int]; x - y ### `operator '-' cannot be applied to types 'int' and 'set\[int\]'`
---
# infer_star_binary_operator
# unsupported operations
x: str; x * 1.0 ### `operator '\*' cannot be applied to types 'str' and 'float'`
---
x: bool; y: int; x * y ### `operator '\*' cannot be applied to types 'bool' and 'int'`
---
# infer_slash_binary_operator
# unsupported operations
x: int; y: str; x / y ### `operator '/' cannot be applied to types 'int' and 'str'`
---
x: str; y: float; x // y ### `operator '//' cannot be applied to types 'str' and 'float'`
---
# infer_percent_binary_operator
# unsupported operations
x: float; x % 'hello' ### `operator '%' cannot be applied to types 'float' and 'str'`
---
# infer_in_binary_operator
# unsupported operations
x: Any; x in 42 ### `operator 'in' cannot be applied to types 'Any' and 'int'`
---
x: str; ['e'] not in x ### `operator 'not in' cannot be applied to types 'list\[str\]' and 'str'`
---
# infer_call
# Infer types of list/dict literals in argument values (same mechanism as rvalue inference
# for assignments)
def f(x: list[int|str], y: dict[str|int, int|float]) -> None:
    pass
f([], {})
f([1, 2, 3], {"a": 1, "b": 2})
---
# Cannot call a non-callable
f: int
f(42) ### `:1: 'f' is not callable; got type 'int'`
---
def f(x: int) -> int:
    return x
g: int
(f if 1 else g)(42) ### `'f if 1 else g' is not callable; got type '<def \(x: int\) -> int> \| int'`
---
# infer_call_bad_arguments
# Wrong argument types
def f(x: Any, y: int) -> int:
    return 0
f(123, "hello") ### `in call to 'f\(\)', parameter 'y' got value of type 'str', want 'int'`
---
f: Callable[[Any, int], int]
f(123, "hello") ### `in call to 'f\(\)', parameter #2 got value of type 'str', want 'int'`
---
# Too many positionals
def f(x: int, y: int) -> int:
    return 0
f(1, 2, 3) ### `'f\(\)' accepts exactly 2 positional arguments but got 3`
---
f: Callable[[int], int]
f(1, 2, 3) ### `'f\(\)' accepts exactly 1 positional argument but got 3`
---
# Unexpected arguments
def f(x: int, misspelled: int) -> int:
    return 0
f(x = 1, mispelled = 2) ### `'f\(\)' got unexpected keyword argument: mispelled \(did you mean 'misspelled'\?\)`
---
f: Callable[[int], int]
f(1, named = 2) ### `'f\(\)' got unexpected keyword argument: named`
---
# Missing required arguments
def f(x: int, y: int) -> int:
    return 0
f(42) ### `'f\(\)' missing 1 required argument: y`
---
f: Callable[[int, int], int]
f(42) ### `'f\(\)' accepts exactly 2 positional arguments but got 1`
---
def f(x: int, y: int, z) -> int:
    return 0
f(42) ### `'f\(\)' missing 2 required arguments: y, z`
---
def f(x: int, y: int, *, z) -> int:
    return 0
f(42) ### `'f\(\)' missing 2 required arguments: y, z`
---
def f(x: int, y: int, z: str = "has_default") -> int:
    return 0
f(42) ### `'f\(\)' missing 1 required argument: y`
---
def f(x: int, y: int, *, z: str = "has_default") -> int:
    return 0
f(42) ### `'f\(\)' missing 1 required argument: y`
---
# infer_call_varargs
# Wrong shape
def f(*args) -> int:
    return 0
args: str
f(*args) ### `argument after \* must be a sequence, not 'str'`
---
def f(*args) -> int:
    return 0
args: str | list[str]
f(*args) ### `argument after \* must be a sequence, not 'list\[str\] \| str'`
---
# Wrong element type
def f(*args: float) -> int:
    return 0
args: list[str] | list[float]
f(*args) ### `in call to 'f\(\)', elements of argument after \* must be 'float', not 'float \| str'`
---
# Wrong type of residual positional arguments
def f(x: int, *args: str|float) -> int:
    return 0
f(1, 2, 3) ### `in call to 'f\(\)', residual positional arguments must be 'float \| str', not 'int'`
---
# infer_call_kwargs
# Wrong shape
def f(**kwargs) -> int:
    return 0
kwargs: list
f(**kwargs) ### `argument after \*\* must be a dict with string keys, not 'list\[Any\]'`
---
def f(**kwargs) -> int:
    return 0
kwargs: dict | list
f(**kwargs) ### `argument after \*\* must be a dict with string keys, not 'dict\[Any, Any\] \| list\[Any\]'`
---
# Wrong element type
def f(**kwargs: float) -> int:
    return 0
kwargs: dict[str, str] | dict[str, float]
f(**kwargs) ### `in call to 'f\(\)', values of argument after \*\* must be 'float', not 'float \| str'`
---
# Wrong type of residual keyword arguments
def f(x: int, **kwargs: str|float) -> int:
    return 0
f(x=1, y=2, z=3) ### `in call to 'f\(\)', residual keyword arguments must be 'float \| str', not 'int'`
---
# infer_list_comprehension
# For clauses must be iterable
b: list[int]
d: str
[a + c for a in b for c in d] ### `:28: comprehension 'for' clause operand must be an iterable, got 'str'`
---
b: int
d: list[int]
[a + c for a in b for c in d] ### `:17: comprehension 'for' clause operand must be an iterable, got 'int'`
---
# If clauses must type-check
lst: list[str]
def cond(x: int) -> int: return x
[x for x in lst if cond(x)] ### `:25: in call to 'cond\(\)', parameter 'x' got value of type 'str', want 'int'`
---
# Body must type-check
lst: list[str]
[x + 1 for x in lst] ### `:4: operator '\+' cannot be applied to types 'str' and 'int'`
---
lst: list[str]
{x + 3.14 : x for x in lst} ### `:4: operator '\+' cannot be applied to types 'str' and 'float'`
---
lst: list[str]
{x : x + [x] for x in lst} ### `:8: operator '\+' cannot be applied to types 'str' and 'list\[str\]'`
---
# def_argument_defaults
def f(x: int = 42, y: str= '', z = {}): pass
---
# The presence of `*` and `*args` offsets the indices of parameters in the def statement and
# of types in the CallableType. Ensure we support this case.
def f(x: int = 42, *, y: str = '', z: list[int] = [1, 2]): pass
---
def f(x: int = 42, *args: float, y: str = '', z: list[int] = [1, 2]): pass
---
def f(x: int = 42, *args: float, y: str = '', z: list[int] = [1, 2], **kwargs: bool): pass
---
# Allow list/dict literal defaults (same mechanism as rvalue inference for assignments)
def f(x: list[int] = [], y: dict[str, float] = {}): pass

def g(x: list[int|float] = [1, 2, 3], y: dict[str|int, int|float] = {"pi": 3.14}): pass
---
def f(x: int = 42.0, y: str = 43, *, z: dict = []): pass ### `f\(\): parameter 'x' has default value of type 'float', declares 'int'`
---
def f(x: int = 42.0, y: str = 43, *, z: dict = []): pass ### `f\(\): parameter 'y' has default value of type 'int', declares 'str'`
---
def f(x: int = 42.0, y: str = 43, *, z: dict = []): pass ### `f\(\): parameter 'z' has default value of type 'list\[Never\]', declares 'dict\[Any, Any\]'`
---
# def_return_type
def f(): pass
---
def f(): return 42
---
def f() -> int: return 42
---
def f() -> None: pass
---
def f() -> None: return
---
def f() -> int|None:
    if 2 + 2 == 4:
        return 42
---
def f() -> Never:
    return [][0]
---
def f() -> int|float|str:
    if 2 + 2 == 4:
        return 42
    elif 2.0 + 2.0 == 4.0:
        return 42.0
    else:
        return 'abc'
---
# Infer list/dict literal returns (same mechanism as rvalue inference for assignments)
def f() -> list[int]:
    return []

def g() -> list[int|float]:
    return [1, 2, 3]

def h() -> dict[str, int|float]:
    return {}

def i() -> dict[str|int, int|float]:
    return {"pi": 3.14}
---
# Comprehensions, like literals, are new values with covariant types.
def j(xs: list[str]) -> list[dict[str, str]]:
    return [{"n": x} for x in xs]

def k(xs: list[str]) -> dict[str, list[int|str]]:
    return {x: [x] for x in xs}

def l(xs: list[int]) -> list[int|float]:
    return [x for x in xs]

ys: list[list[int|None]] = [[x] for x in [1, 2]]
---
def f(xs: list[str]) -> list[dict[str, int]]:
    return [{"n": x} for x in xs] ### `:12: f\(\) declares return type 'list\[dict\[str, int\]\]' but may return 'list\[dict\[str, str\]\]'`
---
# Distinct types that print alike are told apart.
# option:foo
def f(x: OtherFoo[int]) -> Foo[int]:
    return x ### `:12: f\(\) declares return type 'Foo\[int\]' but may return 'Foo\[int\]' \(distinct types with the same name\)$`
y: Foo[int] = f(1) ### `:17: in call to 'f\(\)', parameter 'x' got value of type 'int', want 'Foo\[int\]'$`
---
def f() -> int:
    if 2 + 2 == 4: ### `:5: f\(\) declares return type 'int' but may return 'None' implicitly`
        return 42
---
def f() -> None:
    if 2 + 2 == 4:
        return 42 ### `:16: f\(\) declares return type 'None' but may return 'int'`
---
# def_body_checked_iff_function_uses_type_syntax
X: int = 42
def typed() -> int:
    return X + "abc" ### `operator '\+' cannot be applied to types 'int' and 'str'`
---
X: int = 42
def untyped():
    # error ignored by static type checker because function is untyped
    return X + "abc"
---
def typed(x):
    # type syntax in nested lambdas causes outer function to be type-checked.
    return (lambda x: cast(int, x))(x) + "abc" ### `operator '\+' cannot be applied to types 'int' and 'str'`
---
X: int = 42
def untyped():
    # type syntax in nested defs does not affect outer function
    def get_int() -> int:
        return X
    # error ignored by static type checker because outer function is untyped
    return get_int() + "abc"
---
X: int = 42
def untyped():
    def get_int() -> int:
        # type syntax in nested typed defs is checked even if the outer def is untyped
        return X % "abc" ### `:18: operator '%' cannot be applied to types 'int' and 'str'`
    return get_int() + "def"
---
# infer_cast
# cast expression always checks that its second argument is well-typed
cast(int, 1 + 'two') ### `operator '\+' cannot be applied to types 'int' and 'str'`
---
# if_statement
# condition
def _wrapper() -> None:
    if 12.3 + '45.6' > 0: ### `operator '\+' cannot be applied to types 'float' and 'str'`
        pass
---
# then body
def _wrapper() -> None:
    if 1 == 2:
        123 + '456' ### `operator '\+' cannot be applied to types 'int' and 'str'`
---
# else body
def _wrapper() -> None:
    if 1 == 2:
        pass
    else:
        '123' + 456 ### `operator '\+' cannot be applied to types 'str' and 'int'`
---
# if_statement_in_untyped_code
# In untyped code, don't type-check the condition or non-def statements in then/else blocks ...
def _untyped_wrapper():
    if 1 + "two":   # type error ignored in untyped code
        3 + "four"  # type error ignored in untyped code
    else:
        5 + "six"   # type error ignored in untyped code
---
# ... but do recurse into inner typed defs in then/else blocks
def _untyped_wrapper():
    if 1 + "two":         # type error ignored in untyped code
        def typed() -> int:
            return "abc"  # type error checked in typed innner def ### `:20: typed\(\) declares return type 'int' but may return 'str'`
---
def _untyped_wrapper():
    if 1 + "two":        # type error ignored in untyped code
        pass
    else:
        def typed() -> int:
            return 3.14  # type error checked in typed innner def ### `:20: typed\(\) declares return type 'int' but may return 'float'`
---
# for_statement_operand
def _wrapper() -> None:
    for x in [1, 2, 3]:
        pass
---
def _wrapper() -> None:
    for x in (1, 2, 3):
        pass
---
def _wrapper() -> None:
    for x in {'a': 'b', 'c': 'd'}:
        pass
---
y: Any
def _wrapper() -> None:
    for x in y:
        pass
---
y: Any | list[int]
def f(x: int) -> None: pass  # to verify type of x
def _wrapper() -> None:
    for x in y:
        f(x)
---
# Sequence assignment
def _wrapper() -> None:
    for x, y in [(1, 2)]:
        pass
---
def _wrapper() -> None:
    for x in 42: ### `'for' loop operand must be an iterable, got 'int'`
        pass
---
def _wrapper() -> None:
    for x, y in [(42,)]: ### `cannot assign type 'tuple\[int\]' to '\(x, y\)'; want 2-element sequence`
        pass
---
# for_statement_operand_with_previously_typed_vars
def _wrapper() -> None:
    x: int
    for x in [1, 2, 3]:
        pass

    for x in (1, 2, 3):
        pass

    y: str
    for y in {'a': 'b', 'c': 'd'}:
        pass

    z: Any
    for z in [1, "two", 3.14, None]:
        pass
---
def _wrapper() -> None:
    x: int
    for x in [1, "two"]: ### `:9: cannot assign type 'int \| str' to 'x' of type 'int'`
        pass
---
# Sequence assignment
def _wrapper() -> None:
    x: int
    y: str
    for x, y in [(1, "two")]:
        pass
---
def _wrapper() -> None:
    x: int
    for x, y in [("three", 4)]: ### `:9: cannot assign type 'str' to 'x' of type 'int'`
        pass
---
def _wrapper() -> None:
    x: Any
    y: str
    for x, y in [("three", 4)]: ### `:12: cannot assign type 'int' to 'y' of type 'str'`
        pass
---
# for_statement_body
def _wrapper() -> None:
    for x in [1, 2, 3]:
        x + 1
---
def _wrapper() -> None:
    for x in ['a', 'b', 'c']:
        x + 1 ### `operator '\+' cannot be applied to types 'str' and 'int'`
---
# for_statement_in_untyped_code
# In untyped code, don't type-check the operand or non-def statements in body ...
def _untyped_wrapper():
    for x in (1, "two", 3.14):  # type error ignored in untyped code
        x / "bad"               # type error ignored in untyped code
---
# ... but do recurse into inner typed defs in body
def _untyped_wrapper():
    for x in (1, "two", 3.14):  # type error ignored in untyped code
        def typed() -> int:
            return "abc"        # type error checked in typed innner def ### `:20: typed\(\) declares return type 'int' but may return 'str'`
---
# typeAlias_bidirectionallyAssignableToFullyWrittenType
type int_or_str = int | str
type int_or[T] = int | T

def foo(a: int | str): pass
def bar(a: int_or_str): pass
def baz(a: int_or[str]): pass

x: int_or_str
y: int | str
z: int_or[str]

foo(x)
foo(y)
foo(z)

bar(x)
bar(y)
bar(z)

baz(x)
baz(y)
baz(z)
---
# end_to_end
def f(x: int, y: str = "a") -> list[int]:
    return [x]
z: list[int] = f(1)
---
def f(x: int) -> int:
    return x
f("a") ### `in call to 'f\(\)', parameter 'x' got value of type 'str', want 'int'`
---
def f(x: int) -> int:
    pass ### `f\(\) declares return type 'int' but may return 'None' implicitly`
---
type Pair[K, V] = tuple[K, V]
p: Pair[int, str] = (1, "a")
q: dict[str, int | None] = {}
---
# narrowing: a comparison with None narrows the type of a variable (see narrow.go).
# stop stands for fail, which is not predeclared here.
stop: Callable[[str], Never]

def f(x: int | None) -> int:
    if x == None:
        stop("no x")
    return x
---
def f(x: int | None) -> int:
    if None != x:
        return x
    return 0
---
def f(x: int | None) -> int:
    if not (x == None):
        return x
    return 0
---
def f(x: int | None) -> int:
    if x != None:
        pass
    else:
        return 0
    return x
---
def f(x: int | None, y: int | None) -> int:
    if x == None or y == None:
        return 0
    return x + y
---
def f(x: int | None) -> int:
    return x if x != None else 0
---
def f(x: int | None) -> bool:
    return x != None and x > 0
---
def f(x: int | None) -> bool:
    return x == None or x > 0
---
def f(x: int | str | None) -> int | str:
    if x == None:
        return 0
    elif x == "":
        return 1
    return x
---
def f(xs: list[int | None]) -> int:
    t = 0
    for x in xs:
        if x == None:
            continue
        t += x
    return t
---
def f(x: int | None) -> int:
    while x != None:
        return x
    return 0
---
# narrowing: at top level
stop: Callable[[str], Never]
x: int | None = None
if x == None:
    stop("no x")
y: int = x
---
# narrowing ends at an assignment, even in a later loop iteration
def g() -> int | None:
    return None

def f(x: int | None) -> int:
    for i in [1, 2, 3]:
        if x == None:
            continue
        a: int = x
        x = g()
        b: int = x ### `:9: cannot assign type 'int \| None' to 'b' of type 'int'`
    return 0
---
def f(x: int | None) -> int:
    for i in [1, 2, 3]:
        y: int = x ### `:9: cannot assign type 'int \| None' to 'y' of type 'int'`
        if x == None:
            return 0
        x = None
    return 0
---
# narrowing: not if the other branch may assign the variable
def f(x: int | None, y: int | None) -> int:
    if x == None:
        return 0
    else:
        x = y
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# narrowing: not if the branch can complete normally
def f(x: int | None) -> int:
    if x == None:
        pass
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# narrowing: not beyond the enclosing block
def f(x: int | None, c: bool) -> int:
    if c:
        if x == None:
            return 0
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# narrowing: not within nested functions, which may run later
def f(x: int | None) -> int:
    if x == None:
        return 0
    def g() -> int:
        return x ### `:16: g\(\) declares return type 'int' but may return 'int \| None'`
    h = lambda: x + 1 ### `:19: operator '\+' cannot be applied to types 'int \| None' and 'int'`
    return g()
---
# narrowing: only to exclude None
def f(x: int | None) -> int:
    if x != None:
        return 0
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
def f(x: int | None, xs: list[int]) -> int:
    for _ in xs:
        if x == None:
            return 0
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# narrowing by truthiness: a true value is not None
def f(x: int | None) -> int:
    if x:
        return x
    return 0
---
slen: Callable[[str], int]
def f(x: str | None) -> int:
    while x:
        return slen(x)
    return 0
---
slen: Callable[[str], int]
def f(x: str | None) -> bool | str | None:
    return x and slen(x) > 0  # (the result may also be x, which is falsy)
---
slen: Callable[[str], int]
def f(x: str | None) -> bool:
    return not x or slen(x) > 0
---
stop: Callable[[str], Never]

def f(x: str | None) -> str:
    if not x:
        stop("no x")
    return x
---
slen: Callable[[str], int]
def f(x: str | None, y: str | None) -> int:
    if x and y:
        return slen(x) + slen(y)
    return 0
---
# narrowing by truthiness: not where the value is false (it may be "" or None)
slen: Callable[[str], int]
def f(x: str | None) -> int:
    if not x:
        return slen(x) ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
    return 0
---
slen: Callable[[str], int]
def f(x: str | None, y: str | None) -> int:
    if x or y:
        return slen(x) ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
    return 0
---
# x or y: the result is x only if x is true, so not None
def f(tag: str | None, default: str) -> str:
    return tag or default
---
def f(tag: str | None, n: int | None) -> int | str:
    return tag or n ### `:12: f\(\) declares return type 'int \| str' but may return 'int \| str \| None'`
---
def f(tag: str | None) -> str:
    return tag and "x" ### `:12: f\(\) declares return type 'str' but may return 'str \| None'`
---
x: str = cast(str | None, None) or "default"
---
# narrowing in comprehensions: an if clause narrows the following
# clauses and the body
def f(xs: list[int | None]) -> list[int]:
    return [x + 1 for x in xs if x != None]
---
slen: Callable[[str], int]
def f(xs: list[str | None]) -> list[int]:
    return [slen(x) for x in xs if x]
---
slen: Callable[[str], int]
def f(xs: list[str | None]) -> dict[str, int]:
    return {x: slen(x) for x in xs if x != None}
---
slen: Callable[[str], int]
def f(xs: list[str | None]) -> list[int]:
    return [n for x in xs if x != None for n in [slen(x)] if n > 0]
---
slen: Callable[[str], int]
def f(xs: list[str | None]) -> list[int]:
    return [slen(x) for x in xs] ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
---
slen: Callable[[str], int]
def f(xs: list[str | None]) -> list[int]:
    return [slen(x) for x in xs if x != None for x in xs] ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
---
def f(xs: list[str | None]) -> str | None:
    ys = [x for x in xs if x != None]
    return xs[0]  # the narrowing ends with the comprehension
---
# narrowing of field paths rooted at variables
# option:foo
type Inner = struct[{"b": int}]

def f(v: struct[{"a": Inner | None}]) -> int:
    if v.a != None:
        return v.a.b
    return 0
---
# option:foo
def f(v: struct[{"a": struct[{"b": int | None}] | None}]) -> int:
    if v.a != None and v.a.b != None:
        return v.a.b
    if v.a and v.a.b:
        return v.a.b + 1
    return 0
---
# option:foo
slen: Callable[[str], int]
stop: Callable[[str], Never]

def f(v: struct[{"a": str | None}]) -> int:
    if v.a == None:
        stop("no a")
    n: int = slen(v.a)
    return n
---
# option:foo
def f(vs: list[struct[{"a": str | None}]]) -> list[str]:
    return [v.a for v in vs if v.a != None]
---
# option:foo
def f(v: struct[{"a": str | None}]) -> str:
    return v.a if v.a != None else ""
---
# field paths: the narrowing ends at a call, which may change the field
# option:foo
slen: Callable[[str], int]
def g() -> None:
    pass

def f(v: struct[{"a": str | None}]) -> int:
    if v.a != None:
        n = slen(v.a)  # the narrowing applies to the arguments of the call
        g()
        return n + slen(v.a) ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
    return 0
---
# option:foo
slen: Callable[[str], int]
def g() -> bool:
    return 1 > 0

def f(v: struct[{"a": str | None}]) -> int:
    if v.a != None and g():
        return slen(v.a) ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
    if g() and v.a != None:
        return slen(v.a)  # the test follows the call
    return 0
---
# option:foo
slen: Callable[[str], int]
def g() -> bool:
    return 1 > 0

def f(v: struct[{"a": str | None}]) -> int:
    if v.a != None:
        if g():
            pass
        return slen(v.a) ### `in call to 'slen\(\)', parameter #1 got value of type 'str \| None'`
    return 0
---
# option:foo
def g(x: int) -> int:
    return x

def f(v: struct[{"a": int | None}]) -> int:
    if v.a != None:
        x = (v.a > 0 and g(1)) or 2
        return v.a ### `:16: f\(\) declares return type 'int' but may return 'int \| None'`
    return 0
---
# field paths: the narrowing ends at an assignment to any field or index
# option:foo
def f(v: MutableFoo[int | None], w: MutableFoo[int | None], d: dict[str, int]) -> int:
    if v.f != None:
        w.f = None  # w may be v
        return v.f ### `:16: f\(\) declares return type 'int' but may return 'int \| None'`
    if v.f != None:
        d["x"] = 1
        return v.f ### `:16: f\(\) declares return type 'int' but may return 'int \| None'`
    if v.f != None:
        x = 1
        return v.f  # assigning a variable is harmless
    return 0
---
# field paths: the narrowing ends on entry to a loop that may call a function
# option:foo
def g() -> None:
    pass

def f(v: struct[{"a": int | None}], xs: list[int]) -> int:
    t = 0
    if v.a != None:
        for x in xs:
            t += v.a  # no call
    if v.a != None:
        for x in xs:
            t += v.a ### `operator '\+=' cannot be applied to types 'int' and 'int \| None'`
            g()
    while v.a != None:
        t += v.a  # the condition is tested after each call
        g()
    return t
---
# field paths: the narrowing ends when the root variable may be assigned
# option:foo
def f(v: struct[{"a": int | None}], w: struct[{"a": int | None}]) -> int:
    if v.a != None:
        v = w
        return v.a ### `:16: f\(\) declares return type 'int' but may return 'int \| None'`
    return 0
---
# field paths: not after an if statement whose other branch may call a function
# option:foo
def g() -> None:
    pass

def f(v: struct[{"a": int | None}], c: bool) -> int:
    if v.a == None:
        return 0
    else:
        g()
    return v.a ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# field paths: a nested function's calls do not end the narrowing,
# but the narrowing does not apply within it
# option:foo
def g() -> None:
    pass

def f(v: struct[{"a": int | None}]) -> int:
    if v.a != None:
        h = lambda: g()
        def k() -> int:
            g()
            return v.a ### `:20: k\(\) declares return type 'int' but may return 'int \| None'`
        return v.a
    return 0
---
# empty_literal_inference: the type of x = [] or x = {} is determined by
# later uses (see partial.go); method calls are tested in package starlark.
def f(keys: list[str]) -> dict[str, int]:
    d = {}
    for k in keys:
        d[k] = 1
    return d
---
def f() -> list[int]:
    out = []
    out += [1, 2]
    return out
---
def f() -> list[int]:
    out = []
    out = [1]
    return out
---
def f() -> dict[str, int]:
    d = {}
    d |= {"a": 1}
    return d
---
def f() -> dict[str, int]:
    d = {}
    d["a"] = "b"
    return d ### `f\(\) declares return type 'dict\[str, int\]' but may return 'dict\[str, str\]'`
---
def f() -> dict[str, int]:
    d = {}
    x = d  # an earlier use sees dict[Any, Any]
    d["a"] = 1
    return d
---
def f() -> None:
    a, b = [], {} ### `cannot infer the element type of the empty list assigned to 'a'`
    b["x"] = 1
---
x = [] ### `cannot infer the element type of the empty list assigned to 'x'`
y: int = 1
---
x = []  # at top level too
x += ["a"]
y: list[str] = x
---
# app_collection_index option:collections
# An application-defined type is indexed through its first collection
# supertype, and by constant string keys as it specifies (HasConstIndex).
obj: Obj
vals: Values
seq: IntSeq
bag: IntBag
key: str

kind: str = obj["kind"]
replicas: int = obj["spec"].replicas
replicas = obj.spec.replicas
any_value: int = obj[key]  # a non-constant key has the Mapping value type
obj["kidn"] ### `:4: 'obj' of type 'Obj' has no key "kidn"`
obj[1] ### `'obj' of type 'Obj' requires key type 'str', but got 'int'`
r: int = vals["replicas"]
s: str = vals["name"]  # a non-strict type permits other constant keys
s = vals[key]
s = vals["replicas"] ### `cannot assign type 'int' to 's' of type 'str'`
r = vals[key] ### `cannot assign type 'str' to 'r' of type 'int'`
r = seq[0]
s = seq[0] ### `cannot assign type 'int' to 's' of type 'str'`
seq["a"] ### `'seq' of type 'IntSeq' must be indexed by an integer, but got 'str'`
bag[0] ### `cannot index 'bag' of type 'IntBag'`
---
# app_collection_index_supertypes option:collections
derived: Derived
point: Point
x: int = derived["anything"]  # through Obj, a Mapping[str, Any]
x = point["x"]  # a constant key of a non-collection
point["y"] ### `cannot index 'point' of type 'Point'`
x = point.x
---
# app_collection_union option:collections
seq_or_list: IntSeq | list[str]
x: int | str = seq_or_list[0]
y: int = seq_or_list[0] ### `cannot assign type 'int \| str' to 'y' of type 'int'`
---
# app_collection_set_index option:collections
# x[k] = v requires that the type support item assignment (HasSetIndex).
obj: Obj
seq: IntSeq
obj["kind"] = "Deployment"
obj["kind"] = 1 ### `cannot assign type 'int' to 'obj\["kind"\]' of type 'str'`
obj["kidn"] = "Deployment" ### `has no key "kidn"`
obj["other"] = 1 ### `has no key "other"`
seq[0] = 1 ### `seq of type 'IntSeq' does not support item assignment`
---
# app_set_field_type option:collections
# The values assigned to a field may have other types than those read
# from it (HasSetFieldType). Pod.container reads as Container but
# accepts a dict or None.
pod: Pod
c: struct[{"image": str}] = pod.container
pod.container = c
pod.container = {"image": "nginx"}
pod.container = None
pod.container = 1 ### `cannot assign type 'int' to 'pod.container' of type 'dict\[str, Any\] \| struct\[{"image": str}\] \| None'`
c = pod.container.image ### `cannot assign type 'str' to 'c'`
pod.name = "web"
pod.name = 1 ### `cannot assign type 'int' to 'pod.name' of type 'str'`
pod.token = "secret"  # write-only
t = pod.token ### `'pod' of type 'Pod' does not have field 'token'`
pod.nmae = "web" ### `'pod' of type 'Pod' does not have field 'nmae' \(did you mean 'name'\?\)`
---
# app_set_index_type option:collections
# Likewise for constant string keys (HasSetIndexType).
pod: Pod
key: str
pod["container"] = {"image": "nginx"}
pod["container"] = None
pod["container"] = 1 ### `cannot assign type 'int' to 'pod\["container"\]' of type 'dict\[str, Any\] \| struct\[{"image": str}\] \| None'`
pod["token"] = "secret"
pod["name"] = 1 ### `cannot assign type 'int' to 'pod\["name"\]' of type 'str'`
pod["nmae"] = "x" ### `'pod' of type 'Pod' has no key "nmae"`
pod[key] = None  # a non-constant key has the Mapping value type, Any
---
# app_set_elem_type option:collections
# Likewise for the elements of a collection (HasSetElemType), whatever
# the key, unless it is a constant key with its own type.
cs: Containers
cm: ContainerMap
i: int
key: str
c: struct[{"image": str}] = cs[0]
cs[0] = {"image": "nginx"}
cs[i] = c
cs[i] = 1 ### `cannot assign type 'int' to 'cs\[i\]' of type 'dict\[str, Any\] \| struct\[{"image": str}\]'`
cs["a"] = c ### `'cs' of type 'Containers' must be indexed by an integer, but got 'str'`
d: dict[str, str] = cs[0] ### `cannot assign type 'struct\[{"image": str}\]' to 'd'`
cm[key] = {"image": "nginx"}
cm["sidecar"] = {"image": "envoy"}
cm["main"] = "web"
cm["main"] = {"image": "nginx"} ### `cannot assign type 'dict\[str, str\]' to 'cm\["main"\]' of type 'str'`
cm[i] = c ### `'cm' of type 'ContainerMap' requires key type 'str', but got 'int'`
---
# app_set_type_augmented option:collections
# An augmented assignment reads the target with its type, and assigns
# the result with the type of the values the target accepts.
pod: Pod
pod.replicas += 1
pod["replicas"] += 1
pod.replicas = "3"
pod.replicas += "3" ### `operator '\+=' cannot be applied to types 'int' and 'str'`
pod.name += "-suffix"
pod.name += 1 ### `operator '\+=' cannot be applied to types 'str' and 'int'`
pod.token += "x" ### `'pod' of type 'Pod' does not have field 'token'`
pod.ratio += 0.5  # int + float is a float, which ratio accepts
pod["ratio"] += 0.5
x: int = pod.ratio
---
# app_set_type_union option:collections
# For an operand of union type, the assigned value must satisfy the
# assignment type of each element.
pod_or_obj: Pod | Obj
pod_or_obj["kind"] = "x" ### `'pod_or_obj' of type 'Obj \| Pod' has no key "kind"`
---
# option:collections
pod_or_map: Pod | dict[str, str]
pod_or_map["name"] = "web"
pod_or_map["container"] = {} ### `cannot assign type 'dict\[Never, Never\]' to 'pod_or_map\["container"\]' which expects a value satisfying all of the 2 types \['str', 'dict\[str, Any\] \| struct\[{"image": str}\] \| None'\]`
pod_or_map["replicas"] += 1 ### `operator '\+=' cannot be applied to types 'str' and 'int'`
---
# string_type_args option:collections
# String literal type arguments are passed to application-defined
# constructors, which may accept them, for example as paths.
tag: Values["image.tag"] = "1.0"
replicas: Values["replicas"] = 3
port: Values["ports[]"] = "http" ### `cannot assign type 'str' to 'port' of type 'int'`
app: Values["labels.app"] = None

def image_tag(tag: Values["image.tag"] | None) -> Values["image.tag"]:
    return tag or "latest"

type Tag = Values["image.tag"]
t: Tag = 1 ### `cannot assign type 'int' to 't' of type 'str'`
v: Values  # without arguments, the Values type itself
---
# option:collections
x: Values["image.tga"] ### `Values has no path "image.tga"`
---
# option:collections
x: Values[int] ### `in application to Values, got 'int', expected a path string`
---
# option:collections
type Paths[T] = list[T]
x: Paths[Values["replicas"]] = [1]
y: Paths["replicas"] ### `in application to Paths, got string literal "replicas", expected a type`
---
# field_spelling_suggestions option:collections
# An unknown field is reported with the nearest known field, if any.
s: struct[{"name": str, "image": str}]
pod: Pod
x = s.nmae ### `'s' of type 'struct\[{"image": str, "name": str}\]' does not have field 'nmae' \(did you mean 'name'\?\)`
x = s.imgae ### `does not have field 'imgae' \(did you mean 'image'\?\)`
x = s.version ### `does not have field 'version'$`
x = pod.replcias ### `'pod' of type 'Pod' does not have field 'replcias' \(did you mean 'replicas'\?\)`
---
# app_collection_slice option:collections
seq: IntSeq
bag: IntBag
s: Sequence[int] = seq[1:]
l: list[int] = seq[1:] ### `cannot assign type 'Sequence\[int\]' to 'l' of type 'list\[int\]'`
bag[1:] ### `invalid slice operand 'bag' of type 'IntBag', expected Sequence or str`
---
# app_collection_iteration option:collections
obj: Obj
seq: IntSeq
bag: IntBag
point: Point
for k in obj:
    s: str = k
for n in seq:
    i: int = n
for n in bag:
    s2: str = n ### `cannot assign type 'int' to 's2' of type 'str'`
keys: list[str] = [k for k in obj]
ints: list[int] = [n for n in bag]
d: dict[str, int] = {k: n for k in obj for n in seq}
strs: list[str] = [n for n in seq] ### `cannot assign type 'list\[int\]' to 'strs' of type 'list\[str\]'`
for p in point: ### `'for' loop operand must be an iterable, got 'Point'`
    pass
---
# app_collection_in option:collections
obj: Obj
bag: IntBag
point: Point
b: bool = "kind" in obj
b = 1 not in bag
b = 1 in point ### `operator 'in' cannot be applied to types 'int' and 'Point'`
---
# app_collection_unpack option:collections
seq: IntSeq
pair: Pair
point: Point
a, b = seq
s: str = a ### `cannot assign type 'int' to 's' of type 'str'`
n, s2 = pair
i: int = n
s3: str = s2
x, y, z = pair ### `cannot assign type 'Pair' to '\(x, y, z\)'; want 3-element sequence`
c, d = point ### `cannot assign non-iterable type 'Point' to '\(c, d\)'`
---
# app_collection_star_args option:collections
obj: Obj
vals: Values
seq: IntSeq
bag: IntBag
def f(*args: int, **kwargs: str) -> None:
    pass
f(*seq)
f(**vals)
f(**obj)  # Mapping[str, Any]
def g(**kwargs: int) -> None:
    pass
g(**vals) ### `values of argument after \*\* must be 'int', not 'str'`
f(*bag) ### `argument after \* must be a sequence, not 'IntBag'`
f(**seq) ### `argument after \*\* must be a dict with string keys, not 'IntSeq'`
---
# app_collection_assignable option:collections
# Assignability to collection types follows from the supertypes.
obj: Obj
seq: IntSeq
bag: IntBag
m: Mapping[str, Any] = obj
c: Collection[str] = obj
s: Sequence[int] = seq
c2: Collection[int] = seq
c3: Collection[int] = bag
st: struct[{"kind": str}] = obj
s2: Sequence[int] = bag ### `cannot assign type 'IntBag' to 's2' of type 'Sequence\[int\]'`
d: dict[str, Any] = obj ### `cannot assign type 'Obj' to 'd' of type 'dict\[str, Any\]'`
---
# struct_plus option:foo
# struct + struct has the fields of both, the right operand's taking precedence.
a: struct[{"x": int, "y": str}]
b: struct[{"y": int}]
c: struct[{"x": int, "y": int}] = a + b
c = b + a ### `cannot assign type 'struct\[{"x": int, "y": str}\]' to 'c' of type 'struct\[{"x": int, "y": int}\]'`
p: struct[{"z": str}, ...]
d: struct[{"x": Any, "y": Any, "z": str}, ...] = a + p
e: struct[{"x": int}] = a + p
f: struct[{"x": int}] = p + a
a + 1 ### `operator '\+' cannot be applied to types 'struct\[{"x": int, "y": str}\]' and 'int'`
---
# untyped_calls option:untypedcalls
# With CheckUntypedCalls, the calls and dot expressions of untyped code
# (here, a file without type syntax) are checked against declared types.
def main(ctx, x, n = deploy(1)): ### `:29: in call to 'deploy\(\)', parameter 'name' got value of type 'int', want 'str'`
    deploy("web", replica = 3) ### `:19: 'deploy\(\)' got unexpected keyword argument: replica \(did you mean 'replicas'\?\)`
    deploy() ### `'deploy\(\)' missing 1 required argument: name`
    deploy("web", 3) ### `'deploy\(\)' accepts exactly 1 positional argument but got 2`
    deploy(x, replicas = ctx.replicas)  # unannotated parameters are Any
    deploy("web").spce ### `'deploy\("web"\)' of type 'Obj' does not have field 'spce'`
    r = obj.spec.replicas + deploy("web").spec.replicas
    obj.knid ### `'obj' of type 'Obj' does not have field 'knid'`
    obj.knid = "x" ### `'obj' of type 'Obj' does not have field 'knid'`
    want_int(obj.kind) ### `in call to 'want_int\(\)', parameter 'x' got value of type 'str', want 'int'`
    want_int(obj.spec.replicas)
    for i in [deploy(1)]: ### `parameter 'name' got value of type 'int'`
        want_int(i)
    return [deploy(name = i) for i in ["a", "b"]]

d = deploy("web")
d.spce  # unannotated variables are Any, even if a type could be inferred
y = 1
deploy(y)
"a" + 1  # only the errors of calls and dot expressions are reported
obj["kidn"]
z = [1, 2]
z.append("x")
want_int("a" if y else 1) ### `got value of type 'int \| str', want 'int'`
want_int(maybe_int) ### `got value of type 'int \| None', want 'int'`
---
# untyped_calls_mixed option:untypedcalls
# In a file with type syntax, typed code is checked as usual, and
# untyped code only for its calls and dot expressions.
top: int = 1
m: int | None = None
inferred = deploy("web")
inferred.spce ### `does not have field 'spce'`

def untyped(a):
    inferred.spce  # an inferred global has type Any in untyped code
    want_int(top)
    want_int(m) ### `got value of type 'int \| None', want 'int'`
    if m != None:
        want_int(m)  # narrowing applies
    want_int("top") ### `parameter 'x' got value of type 'str', want 'int'`
    top + "a"
    f = lambda: deploy(1) ### `parameter 'name' got value of type 'int', want 'str'`

    def typed(b: int) -> str:
        top + "a" ### `operator '\+' cannot be applied to types 'int' and 'str'`
        want_int(a)
        return b ### `typed\(\) declares return type 'str' but may return 'int'`

    return typed
---
# Parentheses in types permit a long union to span several lines.
type Value = (
    int
    | str
    | list[(int | str)]
)
x: Value = 1
y: (Value | None) = None
z: Value = 1.5 ### `cannot assign type 'float' to 'z' of type 'list\[int \| str\] \| int \| str'`
---
# narrowing by assignment: x = v narrows x to the elements of its
# union type that may hold v.
def f() -> int:
    x: int | None = None
    x = 1
    x = x + 1  # the right operand is evaluated before the narrowing ends
    x += 1
    return x
---
def f(y: int | str) -> int:
    x: int | str | None = None
    x = y
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| str'`
---
# A narrowed variable may be assigned any value of its declared type.
def none() -> None:
    pass
def f() -> int:
    x: int | None = None
    x = 1
    x = none()
    return x ### `:12: f\(\) declares return type 'int' but may return 'None'`
---
# Sequence assignments narrow each variable.
def f() -> str:
    x: int | None = None
    y: str | None = None
    x, (y,) = 1, ["a"]
    return y * x
---
# The narrowing holds until the end of the block.
def f(c: bool) -> int:
    x: int | None = None
    if c:
        x = 1
        return x
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# A for loop does not narrow (its body may not be executed),
for_x: int | None = None
def f(xs: list[int]) -> int:
    x: int | None = None
    for x in xs:
        pass
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| None'`
---
# ... nor does an annotated assignment, which declares the type,
def f() -> int:
    x: int | str = 1
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| str'`
---
# ... nor an assignment of a value of type Any,
def f(y: Any) -> int:
    x: int | str = 1
    x = y
    return x ### `:12: f\(\) declares return type 'int' but may return 'int \| str'`
---
# ... and the narrowing does not extend into nested functions.
def f() -> None:
    x: int | None = None
    x = 1
    def g() -> int:
        return x ### `:16: g\(\) declares return type 'int' but may return 'int \| None'`
---
# Narrowing applies at toplevel too.
x: int | None = None
x = 1
y: int = x
---
# records: fields, constructor, read-only fields and methods. option:records
def f(p: Probe) -> str:
    n: int | None = p.initialDelaySeconds
    p.initialDelaySeconds = 3
    p.name = "x"
    return p.describe()
---
# option:records
def f(p: Probe) -> None:
    p.nmae ### `'p' of type 'Probe' does not have field 'nmae' \(did you mean 'name'\?\)`
---
# option:records
def f(p: Probe) -> None:
    p.uid = "x" ### `field 'uid' of 'p' of type 'Probe' is read-only`
---
# option:records
def f(p: Probe) -> None:
    p.describe = None ### `field 'describe' of 'p' of type 'Probe' is read-only`
---
# option:records
def f(p: Probe) -> None:
    p.initialDelaySeconds = "3" ### `cannot assign type 'str' to 'p.initialDelaySeconds' of type 'int \| None'`
---
# option:records
# The constructor takes keyword-only arguments of the fields' assignment types.
p: Probe = Probe(name = "liveness", initialDelaySeconds = 3, httpGet = {"path": "/healthz"})
q: Probe = Probe(name = "x", httpGet = HTTPGetAction(path = "/"))
---
# option:records
_typed: bool  # ensure toplevel code is type-checked
p = Probe(initialDelaySeconds = 3) ### `'Probe\(\)' missing 1 required argument: name`
---
# option:records
_typed: bool  # ensure toplevel code is type-checked
p = Probe("x") ### `'Probe\(\)' does not accept positional arguments but got 1`
---
# option:records
_typed: bool  # ensure toplevel code is type-checked
p = Probe(name = "x", nmae = "y") ### `got unexpected keyword argument: nmae \(did you mean 'name'\?\)`
---
# option:records
# asymmetric fields: the assignment type differs from the read type.
def f(p: Probe) -> HTTPGetAction | None:
    p.httpGet = {"path": "/", "port": 8080}
    p.httpGet = HTTPGetAction(path = "/")
    p.httpGet = None
    p["httpGet"] = {"path": "/"}
    return p.httpGet
---
# option:records
def f(p: Probe) -> None:
    p.httpGet = {"path": "/", "prot": 8080} ### `dict literal of type 'HTTPGetActionDict' has unknown key "prot" \(did you mean "port"\?\)`
---
# option:records
def f(p: Probe) -> None:
    p.httpGet = {"port": 8080} ### `dict literal of type 'HTTPGetActionDict' is missing required key: "path"`
---
# option:records
def f(p: Probe) -> None:
    p.httpGet = {"path": 1} ### `in dict literal of type 'HTTPGetActionDict', key "path" got value of type 'int', want 'str'`
---
# option:records
def f(p: Probe) -> HTTPGetActionDict:
    return p.httpGet ### `declares return type 'HTTPGetActionDict' but may return 'HTTPGetAction \| None'`
---
# option:records
# An indexable record: fields are constant keys, including non-identifiers.
def f(p: Probe) -> int | None:
    p["failure-threshold"] = 3
    x: str = p["name"]
    return p["failure-threshold"]
---
# option:records
def f(p: Probe) -> None:
    p["failure-treshold"] ### `'p' of type 'Probe' has no key "failure-treshold" \(did you mean "failure-threshold"\?\)`
---
# option:records
def f(p: Probe) -> None:
    p["uid"] = "x" ### `key "uid" of 'p' of type 'Probe' is read-only`
---
# option:records
# A record is a Mapping[str, Any] if it says so; a non-indexable record cannot be indexed.
def f(p: Probe, h: HTTPGetAction) -> None:
    m: Mapping[str, Any] = p
    h["path"] ### `cannot index 'h' of type 'HTTPGetAction'`
---
# option:records
def f(h: HTTPGetAction) -> None:
    m: Mapping[str, Any] = h ### `cannot assign type 'HTTPGetAction' to 'm' of type 'Mapping\[str, Any\]'`
---
# option:records
# Records are nominal; a record is assignable to its supertypes, and inherits their fields.
def f(c: ChildRec, b: BaseRec) -> int:
    x: BaseRec = c
    c.label = "x"
    y: ChildRec = b ### `cannot assign type 'BaseRec' to 'y' of type 'ChildRec'`
    return c.id
---
# option:records
_typed: bool  # ensure toplevel code is type-checked
c = ChildRec(label = "x") ### `'ChildRec\(\)' missing 1 required argument: id`
---
# option:records
# Records may refer to each other in cycles.
def depth(n: Node) -> int:
    d = 0
    for c in n.children:
        d = d + depth(c)
    if n.parent != None:
        x: Node = n.parent
    return d
---
# option:records
# dict shapes: literals checked against the expected shape.
x: ProbeDict = {"name": "a", "initialDelaySeconds": 3, "httpGet": {"path": "/"}}
y: ProbeDict | Probe | None = {"name": "b"}
z: list[ProbeDict] = [{"name": "c"}, {"name": "d", "kind": "tcp"}]
w: dict[str, ProbeDict] = {"a": {"name": "e"}}
v: ProbeDict = {"name": "f", "kind": None}
---
# option:records
x: ProbeDict = {"name": "a", "nmae": "b"} ### `dict literal of type 'ProbeDict' has unknown key "nmae" \(did you mean "name"\?\)`
---
# option:records
x: ProbeDict = {"initialDelaySeconds": 3} ### `is missing required key: "name"`
---
# option:records
x: ProbeDict = {"name": 3} ### `key "name" got value of type 'int', want 'str'`
---
# option:records
x: ProbeDict = {"name": "a", "kind": "udp"} ### `key "kind" got value of type 'Literal\["udp"\]', want 'Literal\["exec", "http", "tcp"\] \| None'`
---
# option:records
# Nested: a dict inside a list inside a key of a shape.
x: list[ProbeDict] = [{"name": "a", "httpGet": {"pth": "/"}}] ### `dict literal of type 'HTTPGetActionDict' has unknown key "pth"`
---
# option:records
def f(xs: list[ProbeDict]) -> None:
    xs[0] = {"name": "a"}
    xs[1] = {"nme": "b"} ### `unknown key "nme"`
---
# option:records
# A union with two dict shapes is ambiguous: the literal is a dict.
x: ProbeDict | HTTPGetActionDict = {"name": "a"} ### `cannot assign type 'dict\[str, str\]' to 'x'`
---
# option:records
# Keys must be constant (or of literal type).
def f(k: str, kind: Literal["name"]) -> None:
    x: ProbeDict = {kind: "a"}
    y: ProbeDict = {k: "a"} ### `dict literal of type 'ProbeDict' must have string literal keys, but got key of type 'str'`
---
# option:records
# Dict comprehensions against a shape need literal keys.
def f(names: list[Literal["name"]], strs: list[str]) -> None:
    x: ProbeDict = {n: "a" for n in names}
    y: ProbeDict = {s: "a" for s in strs} ### `dict comprehension of type 'ProbeDict' must have keys of literal type`
---
# option:records
# Calls: arguments are checked against shapes too.
p = make_probe(kind = "http", probe = {"name": "a"})
q = make_probe(kind = "http", probe = {"nme": "a"}) ### `unknown key "nme"`
r: int = 1
---
# option:records
# ...even in untyped code, with CheckUntypedCalls. option:untypedcalls option:records
p = make_probe(kind = "http", probe = {"nme": "a"}) ### `unknown key "nme"`
q = make_probe(kind = "udp") ### `parameter 'kind' got value of type 'Literal\["udp"\]', want 'Literal\["exec", "http", "tcp"\]'`
---
# option:records
# Indexing a shape: constant keys have their types.
def f(d: ProbeDict, k: str) -> str:
    d["initialDelaySeconds"] = 3
    d["httpGet"] = {"path": "/"}
    v = d[k]
    return d["name"]
---
# option:records
def f(d: ProbeDict) -> None:
    d["nme"] ### `'d' of type 'ProbeDict' has no key "nme" \(did you mean "name"\?\)`
---
# option:records
def f(d: ProbeDict) -> None:
    d["name"] = 1 ### `cannot assign type 'int' to 'd\["name"\]' of type 'str'`
---
# option:records
# option:records
# Assignability: a shape is a Mapping[str, object], but not a dict.
def f(d: ProbeDict) -> None:
    a: Mapping[str, object] = d
    b: Mapping[str, Any] = d
    c: dict[str, Any] = d ### `cannot assign type 'ProbeDict' to 'c' of type 'dict\[str, Any\]'`
---
# option:records
def f(d: ProbeDict) -> None:
    a: Mapping[str, str] = d ### `cannot assign type 'ProbeDict' to 'a' of type 'Mapping\[str, str\]'`
---
# option:records
# Shapes are structural, even when recursive.
def f(t: TreeDict, l: LooseTreeDict) -> OtherTreeDict:
    x: TreeDict = l ### `cannot assign type 'LooseTreeDict' to 'x' of type 'TreeDict'`
    return t
---
# option:records
# Keys that are not identifiers.
x: Weird = {"a-b": 1, "c.d": "x"}
y: int = x["a-b"]
---
# option:records
# literal types
k: Literal["a", "b"] = "a"
k = "b"
s: str = k
t: list[Literal["a", "b"]] = ["a", "b", "a"]
u: dict[Literal["x"], int] = {"x": 1}
c: Color = "color042"
---
# option:records
k: Literal["a", "b"] = "c" ### `cannot assign type 'Literal\["c"\]' to 'k' of type 'Literal\["a", "b"\]'`
---
# option:records
def f(s: str) -> None:
    k: Literal["a", "b"] = s ### `cannot assign type 'str' to 'k' of type 'Literal\["a", "b"\]'`
---
# option:records
# Inference widens a literal to str.
x = "a"
x = "b"
y: Literal["a"] = x ### `cannot assign type 'str' to 'y' of type 'Literal\["a"\]'`
---
# option:records
# The operations of a literal are those of str.
def f(k: ProbeKind, c: Color) -> str:
    if k < "z" and k == c:
        pass
    return k + "!" + c
---
# option:records
def f(k: ProbeKind) -> ProbeKind:
    return "tcp" if k == "http" else "http"
---
# option:records
def f(c: Color) -> Color:
    return "color999" ### `declares return type 'Literal\["color000", .*\]' but may return 'Literal\["color999"\]'`
---
# option:records
# path types
a: Probe["httpGet"] = HTTPGetAction(path = "/")
b: Widget["spec.items[]"] = Item(name = "x")
c: Widget["spec.probes[]"] = Probe(name = "y")
d: Widget["spec.probes[].httpGet.port"] = 80
e: Widget["labels[]"] = "x"
f: ProbeDict["httpGet"] = {"path": "/"}
g: Weird["a-b"] = 1
---
# option:records
a: Probe["httpGt"] = None ### `type 'Probe' has no field "httpGt" in path "httpGt" \(did you mean "httpGet"\?\)`
---
# option:records
a: Widget["spec.itms[]"] = None ### `type 'WidgetSpec' has no field "itms" in path "spec.itms\[\]" \(did you mean "items"\?\)`
---
# option:records
a: Widget["spec[]"] = None ### `in path "spec\[\]", "spec" has type 'WidgetSpec', which is not a list or mapping`
---
# option:records
a: Widget["spec..x"] = None ### `invalid path "spec..x"`
---
# option:records
a: Probe[int] = None ### `in application to Probe, got 'int', expected a string literal path`
---
# option:records
# A6: an unannotated variable takes the type of its first assignment.
_typed: bool  # ensure toplevel code is type-checked
x = [1]
x = ["a"] ### `cannot assign type 'list\[str\]' to 'x' of type 'list\[int\]'`
---
# option:records
# Expected types flow through conditional expressions, 'or', returns, and defaults.
def f(c: bool, d: ProbeDict | None, k: ProbeKind = "tcp") -> ProbeDict:
    x: ProbeDict = {"name": "a"} if c else {"name": "b"}
    return d or {"nme": "c"} ### `unknown key "nme"`
---
# option:records
def f(k: ProbeKind = "udp") -> None: ### `parameter 'k' has default value of type 'Literal\["udp"\]', declares 'Literal\["exec", "http", "tcp"\]'`
    pass
---
# mapping_methods
# A Mapping has the read-only methods of a dict.
def f(m: Mapping[str, int]) -> None:
    ks: list[str] = m.keys()
    vs: list[int | float] = m.values()  # a new list, so covariant
    its: list[tuple[str, int]] = m.items()
    g: str = m.get("k")  # Any
    g2: str = m.get("k", 0)
    b: bool = "k" in m
    bad: list[int] = m.keys() ### `cannot assign type 'list\[str\]' to 'bad' of type 'list\[int\]'`
    m.pop("k") ### `'m' of type 'Mapping\[str, int\]' does not have field 'pop'`
---
# mapping_methods_supertype option:collections
# So does a type whose supertype is a Mapping.
obj: Obj
x = obj.get("kind")
ks: list[str] = obj.keys()
obj.update({}) ### `does not have field 'update'`
---
# extra_fields option:records
# A record with extra fields (__getattr__ and __setattr__): unknown
# fields and constant keys have the extra type.
def f(o: OpenObj) -> None:
    n: str = o.name
    x: int = o.other
    o.other = [1]
    o["other-key"] = 2
    y: str = o["other-key"]
    o.name = 1 ### `cannot assign type 'int' to 'o.name' of type 'str'`
    o.uid = "x" ### `field 'uid' of 'o' of type 'OpenObj' is read-only`
    ks: list[str] = o.keys()  # a method of Mapping, not an extra field
    z: int = o.keys ### `cannot assign type`
---
# option:records
# The derived constructor accepts **kwargs of the extra assign type.
o: OpenObj = OpenObj(name = "a", replicas = 3, extra = {"a": 1})
o2: OpenObj = OpenObj(replicas = 3) ### `missing 1 required argument: name`
---
# option:records
# Read-only extra fields.
def f(r: ReadExtra) -> None:
    x: int = r.other
    y: str = r.other ### `cannot assign type 'int' to 'y' of type 'str'`
    r.other = 1 ### `field 'other' of 'r' of type 'ReadExtra' is read-only`
    r.name = "n"
r: ReadExtra = ReadExtra(name = "a", other = 1) ### `unexpected keyword argument: other`
---
# extra_items option:records
# A dict shape with extra items (PEP 728).
d: IntsDict = {"name": "a", "count": 1, "more": 2}
e: IntsDict = {"name": "a", "count": "x"} ### `in dict literal of type 'IntsDict', key "count" got value of type 'str', want 'int'`
c: ClosedDict = {"name": "a", "count": 1} ### `dict literal of type 'ClosedDict' has unknown key "count"`
o: OpenObjDict = {"name": "a", "anything": [1], "else": None}
n: int = d["count"]
s: str = d["name"]
d["other"] = 3
d["other"] = "x" ### `cannot assign type 'str' to 'd\["other"\]'`
x = c["count"] ### `'c' of type 'ClosedDict' has no key "count"`
d2 = IntsDict(name = "a", count = 1)
d3 = IntsDict(name = "a", count = "x") ### `residual keyword arguments must be 'int', not 'str'`
---
# option:records
# Assignability between dict shapes, following PEP 728.
def f(ints: IntsDict, closed: ClosedDict, name: NameDict, sub: IntsSubDict, req: IntsReqDict) -> None:
    a: NameDict = ints         # an open shape accepts any extra keys
    b: NameDict = closed
    c: IntsDict = sub          # count is a non-required int: an extra item
    d: IntsSubDict = ints      # count may be one of ints' extra items
    e: IntsDict = name ### `cannot assign type 'NameDict' to 'e' of type 'IntsDict'`
    g: IntsDict = req ### `cannot assign type 'IntsReqDict' to 'g' of type 'IntsDict'`
    h: ClosedDict = ints ### `cannot assign type 'IntsDict' to 'h' of type 'ClosedDict'`
    i: ClosedDict = name ### `cannot assign type 'NameDict' to 'i' of type 'ClosedDict'`
    j: IntsDict = closed ### `cannot assign type 'ClosedDict' to 'j' of type 'IntsDict'`
    k: Mapping[str, int | str] = ints  # a shape with extra items is a Mapping of its values
    l: Mapping[str, str] = closed
    m: Mapping[str, str] = ints ### `cannot assign type 'IntsDict' to 'm' of type 'Mapping\[str, str\]'`
    n: Mapping[str, str] = name ### `cannot assign type 'NameDict' to 'n' of type 'Mapping\[str, str\]'`
---
# record_operators option:records
# Operators declared by a record (like Python's __add__ and so on).
def f(a: Quantity, b: Quantity, n: int) -> None:
    c: Quantity = a + b
    d: Quantity = a - b
    e: Quantity = a * 2
    g: Quantity = 2.5 * a     # reflected (__rmul__)
    h: Quantity = a / n
    r: float = a / b          # an overload, chosen by the operand type
    lt: bool = a < b
    ge: bool = a >= b
    neg: Quantity = -a
    a += b
    a *= 3
    x = a + 1 ### `operator '\+' cannot be applied to types 'Quantity' and 'int'`
    y = 1 - a ### `operator '-' cannot be applied to types 'int' and 'Quantity'`
    z = a < 1 ### `operator '<' cannot be applied to types 'Quantity' and 'int'`
    w = +a ### `operator '\+' cannot be applied to type 'Quantity'`
    eq: bool = a == 1         # equality is always permitted
    a.amount
    a.__add__ ### `does not have field '__add__'`
---
# shape_or option:records
# d | e for a dict shape d, following typeshed's TypedDict.__or__.
def f(p: ProbeDict, q: ProbeDict, h: HTTPGetActionDict, m: dict[str, int]) -> None:
    a: ProbeDict = p | {"kind": "tcp"}           # a literal of its own keys: the shape
    b: ProbeDict = p | q                         # the same shape
    c: ProbeDict = p | {"initialDelaySeconds": 3, "name": "x"}
    d: dict[str, object] = p | {"other": 1}     # otherwise a dict
    e: ProbeDict = p | {"other": 1} ### `cannot assign type 'dict\[str, int \| .*\]' to 'e' of type 'ProbeDict'`
    g: ProbeDict = p | {"kind": "udp"} ### `cannot assign type`
    i = p | h
    j: dict[str, int | str | None] = h | m
    k = p | 1 ### `operator '\|' cannot be applied to types 'ProbeDict' and 'int'`
    p |= {"kind": "http"}
    p |= q
    p |= {"knd": "http"} ### `cannot update 'p' of type 'ProbeDict' with a result value of type 'dict\[str, `
