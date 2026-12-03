# Tests of resolver handling of the experimental type syntax.
# This is a "chunked" file; each "---" line demarcates a new input.

# Without type resolution, names in type expressions are ignored.
# option:typesyntax
x: undefined_type = 1
y: also_undefined
def f(a: nope, *args: nada, **kwargs: zilch) -> zip:
    return cast(none_of_these, a)
type T = no_such_type
_ = T ### "undefined: T"

---
# With type resolution, names in type expressions are resolved.
# option:typesyntax option:statictypecheck
x: undefined_type = 1 ### "undefined: undefined_type"

---
# option:typesyntax option:statictypecheck
y: int
z: list[str | Any] = []
w: dict[str, M] = {}
def f(a: int, b: list[U] = [], *args: str, **kwargs: dict[str, Any]) -> float:
    return cast(float, a)

---
# option:typesyntax option:statictypecheck
def f(a: nope): ### "undefined: nope"
    pass

---
# option:typesyntax option:statictypecheck
def f(*args: nope): ### "undefined: nope"
    pass

---
# option:typesyntax option:statictypecheck
def f() -> nope: ### "undefined: nope"
    pass

---
# option:typesyntax option:statictypecheck
_ = cast(nope, 1) ### "undefined: nope"

---
# option:typesyntax option:statictypecheck
def f():
    x: nope ### "undefined: nope"
    y: str = 1
    return y

---
# Annotations are resolved in the enclosing environment, not the function.
# option:typesyntax option:statictypecheck
def f(a: a): ### "undefined: a"
    pass

---
# var statements bind their names.
# option:typesyntax option:statictypecheck
x: int
_ = x
def f():
    y: str
    return y

---
# option:typesyntax option:statictypecheck
x: int
x = 1 ### "cannot reassign global x"

---
# option:typesyntax option:statictypecheck option:globalreassign
x: int
x = 1

---
# Type aliases bind a global name.
# option:typesyntax option:statictypecheck
type IntList = list[int]
x: IntList = []
_ = IntList

---
# Type parameters of an alias are local to it.
# option:typesyntax option:statictypecheck
type Pair[K, V] = dict[K, V]
_ = K ### "undefined: K"

---
# option:typesyntax option:statictypecheck
type Pair[K, V] = dict[K, W] ### "undefined: W"

---
# option:typesyntax option:statictypecheck
def f():
    type T = int ### "type alias statement not at top level"

---
# option:typesyntax option:statictypecheck
_ = isinstance(1, int) ### `isinstance\(\) is not yet supported`

---
# option:typesyntax
_ = isinstance(1, int) ### `isinstance\(\) is not yet supported`
