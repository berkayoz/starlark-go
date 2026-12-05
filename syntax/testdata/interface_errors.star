# Tests of parse errors in interface files.

if x: ### `interface files may contain only declarations, not an if statement`
  pass
---
f() ### `interface files may contain only declarations, not an expression statement other than a docstring`
---
x = 1 ### `interface files may contain only declarations, not an assignment other than`
---
x: int = 1 ### `not an assignment other than`
---
def f():
  return 1 ### `the body of a def statement must be a docstring or '...'`
---
def f():
  pass ### `the body of a def statement must be a docstring or '...'`
---
def f():
  "doc"
  ...
  ... ### `the body of a def statement must be a docstring or '...'`
---
def f(x = [1]): ### `a default value must be '...' or a constant`
  ...
---
def f(x = -1, y = None, z = "a", w = ...): ...
---
@property ### `decorators are permitted only on the methods of a class`
def f(): ...
---
class C:
  @functools.cache ### `the only permitted decorators are @property, @name.setter, @overload, @staticmethod, and @classmethod`
  def f(): ...
---
class C:
  @staticmethod
  def f(): ...
  @classmethod
  def g(cls): ...
---
class C:
  @property
  x: int ### `got identifier after decorator, want def`
---
class C:
  x: int = 1 ### `a field of a class must be declared without a value`
---
class C:
  class D: ... ### `not a nested class statement`
---
class C(A, x.y): ### `got '.', want`
  ...
---
class C(f(), total=False): ### `want`
  ...
---
load("x", "y")
"""doc"""
type T = int
x: T
"""doc"""
class C(T, total=False):
  """doc"""
  x: int
  """doc"""
  def m(self, *args: int, **kwargs: str) -> None: ...
---
class C:
  @overload
  def __getitem__(self, key: Literal["a-b"]) -> int: ...
def f(a, /, b): ...
