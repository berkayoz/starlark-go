# Tests of parse errors in the experimental type syntax.
# This is a "chunked" file; each "---" line demarcates a new parser input.
# Parsed with FileOptions.TypeSyntax.

x, y : T ### "type annotations must have a single identifier on the left-hand side"

---
x, y : T = 123 ### "type annotations must have a single identifier on the left-hand side"

---
x[0] : T ### "type annotations must have a single identifier on the left-hand side"

---
x : T, y ### "got ',', want newline"

---
(x : T, y) = 123 ### `got ':', want '\)'`

---
x : T += 123 ### "type annotations not allowed on augmented assignment statements"

---
x : (lambda x: x) ### `got lambda, expected a type`

---
x : () ### `got '\)', expected a type`

---
x : (int | str] ### `got '\]', want '\)'`

---
x : tuple[] ### `got '\]', expected a type argument`

---
x : list[int,] ### `got '\]', expected a type argument`

---
x : [int] ### `got '\[', expected a type`

---
x : int[f(1)] ### `got '\(', want ','`

---
x : int + str ### `got '\+', want newline`

---
x : int & str ### `got '&', want newline`

---
x : TypedDict[{x: y}] ### "got identifier, want string literal"

---
x : TypedDict[{'x': foo()}] ### `got '\(', want '}'`

---
x : tuple[(int, str)] ### `got ',', want '\)'`

---
x : tuple[int, ...]

---
x : ... ### `got '...', expected a type`

---
x : int | ... ### `got '...', expected a type`

---
x : tuple[int | ...] ### `got '...', expected a type`

---
print(...) ### `ellipsis \('...'\) is not allowed outside type expressions`

---
def f(a, *: int, b: bool): pass ### `got ':', want '\)'`

---
type X, Y = list, int ### `got ',', want '='`

---
type X; y = 1 ### `got ';', want '='`

---
type x = no_such_type # ok; resolved later

---
type X = lambda x: x ### `got lambda, expected a type`

---
type X[T, U, T] = int ### "duplicate type parameter"

---
def f[T, U, T](): pass ### "duplicate type parameter"

---
type X[T, U,] = int

---
type X[] = int ### "not an identifier"

---
def f[1](): pass ### "not an identifier"

---
type X['two'] = int ### "not an identifier"

---
x = something.cast(list, x) ### "not an identifier"

---
x = (cast)(list, x) ### `got '\)', want '\('`

---
x = cast int, x ### `got identifier, want '\('`

---
x = cast(int, x, y) ### `got identifier, want '\)'`

---
x = cast(*args) ### `got '\*', expected a type`

---
x = cast(type=int, value=x) ### `got '=', want ','`

---
x = something.isinstance(x, list) ### "not an identifier"

---
x = isinstance(x, y, int) ### `got identifier, want '\)'`

---
x = isinstance(*args) ### `got '\*', want primary expression`

---
x = cast(
    int,
    n
)
y = isinstance(
    x,
    T | U[V]
)
