# Tests that the experimental type syntax is rejected
# when FileOptions.TypeSyntax is not set.

x : T ### "type annotations are disallowed"

---
x : T = 123 ### "type annotations are disallowed"

---
def f(a: int): pass ### "type annotations are disallowed"

---
def f[T](): pass ### "type annotations are disallowed"

---
def f() -> int: pass ### "type annotations are disallowed"

---
type X = list ### "type annotations are disallowed"

---
type = 1 # ok: an ordinary identifier
cast = 2
isinstance = 3
x = [cast, isinstance, type]

---
x = 1 ... 2 ### "not an identifier"
