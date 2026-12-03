# Tests of dynamic type checking. See TestExecFile in eval_test.go.
#
# A line with a comment of three '#' characters followed by a quoted
# regexp must cause an error matching the regexp.
#
# Each chunk is executed; type checking of calls to functions with
# annotated signatures occurs at run time.

# Typechecking_DisabledByFlag
# option:types option:set
def f(a : int): pass
f('abc')
---
# RuntimeTypecheck_PrimitiveTypes
# option:types option:dynamictypes option:set
def f(a: None): pass
f(None)
---
# option:types option:dynamictypes option:set
def f(a: bool): pass
f(True)
---
# option:types option:dynamictypes option:set
def f(a: int): pass
f(1)
---
# option:types option:dynamictypes option:set
def f(a: float): pass
f(1.1)
---
# option:types option:dynamictypes option:set
def f(a: str): pass
f('abc')
---
# option:types option:dynamictypes option:set
def f(a): pass
f('abc')
---
# option:types option:dynamictypes option:set
def f(a): pass
f(['abc'])
---
# option:types option:dynamictypes option:set
def f(x): pass
def g(x): pass
f(g)
---
# option:types option:dynamictypes option:set
# int is not below float
def f(a: float): pass ### `^in call to f\(\), parameter 'a' got value of type 'int', want 'float'$`
f(1)
---
# option:types option:dynamictypes option:set
def f(a: int): pass ### `^in call to f\(\), parameter 'a' got value of type 'str', want 'int'$`
f('abc')
---
# option:types option:dynamictypes option:set
def f(a: int = 'abc'): pass ### `^f\(\): parameter 'a' has default value of type 'str', declares 'int'$`
---
# option:types option:dynamictypes option:set
def f() -> int: return 'abc' ### `^f\(\): returns value of type 'str', declares 'int'$`
f()
---
# RuntimeTypecheck_List
# option:types option:dynamictypes option:set
def f(a: list): pass
f([1, 2])
---
# option:types option:dynamictypes option:set
def f(a: list[int]): pass
f([1, 2])
---
# option:types option:dynamictypes option:set
def f(a: list[int]): pass
f([])
---
# option:types option:dynamictypes option:set
def f(a: list[list[int]]): pass
f([[], [1]])
---
# option:types option:dynamictypes option:set
def f(a: list[int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'list\[bool\]', want 'list\[int\]'$`
f([True])
---
# option:types option:dynamictypes option:set
def f(a: list[list[int]]): pass ### `^in call to f\(\), parameter 'a' got value of type 'list\[list\[bool\] \| list\[int\]\]', want 'list\[list\[int\]\]'$`
f([[1], [True]])
---
# option:types option:dynamictypes option:set
def f(a: list[list[int]]): pass ### `^in call to f\(\), parameter 'a' got value of type 'list\[list\[bool \| int\]\]', want 'list\[list\[int\]\]'$`
f([[1, True]])
---
# option:types option:dynamictypes option:set
# invariance
def f(a: list[None|int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'list\[int\]', want 'list\[int \| None\]'$`
f([1])
---
# RuntimeTypecheck_Unions
# option:types option:dynamictypes option:set
def f(a: None|bool): pass
f(None)
---
# option:types option:dynamictypes option:set
def f(a: None|bool): pass
f(True)
---
# option:types option:dynamictypes option:set
def f(a: None|bool): pass ### `^in call to f\(\), parameter 'a' got value of type 'int', want 'bool \| None'$`
f(1)
---
# RuntimeTypecheck_Dict
# option:types option:dynamictypes option:set
def f(a: dict[int, str]): pass
f({1: 'a', 2: 'b'})
---
# option:types option:dynamictypes option:set
def f(a: dict[int, str]): pass
f({})
---
# option:types option:dynamictypes option:set
def f(a: dict[int, str]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[str, int\]', want 'dict\[int, str\]'$`
f({'a': 1})
---
# option:types option:dynamictypes option:set
def f(a: dict[int, str]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[int, int\]', want 'dict\[int, str\]'$`
f({1: 1})
---
# option:types option:dynamictypes option:set
def f(a: dict[int, list[str]]): pass
f({1: ['a'], 2: ['b']})
---
# option:types option:dynamictypes option:set
def f(a: dict[int, list[str]]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[int, list\[int\]\]', want 'dict\[int, list\[str\]\]'$`
f({1: [1], 2: [2]})
---
# option:types option:dynamictypes option:set
def f(a: dict[int, list[str]]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[int, list\[int \| str\]\]', want 'dict\[int, list\[str\]\]'$`
f({1: ['a', 1]})
---
# RuntimeTypecheck_Set
# option:types option:dynamictypes option:set
def f(a: set): pass
f(set([1, 2]))
---
# option:types option:dynamictypes option:set
def f(a: set[int]): pass
f(set([1, 2]))
---
# option:types option:dynamictypes option:set
def f(a: set[int]): pass
f(set())
---
# option:types option:dynamictypes option:set
# invariance
def f(a: set[int|str]): pass ### `^in call to f\(\), parameter 'a' got value of type 'set\[int\]', want 'set\[int \| str\]'$`
f(set([1, 2]))
---
# option:types option:dynamictypes option:set
def f(a: set[int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'set\[bool\]', want 'set\[int\]'$`
f(set([True]))
---
# RuntimeTypecheck_Tuple
# option:types option:dynamictypes option:set
def f(a: tuple[()]): pass
f(())
---
# option:types option:dynamictypes option:set
def f(a: tuple[int, str]): pass
f((1, 'a'))
---
# option:types option:dynamictypes option:set
def f(a: tuple[int, str, bool]): pass
f((1, 'a', True))
---
# option:types option:dynamictypes option:set
def f(a: tuple[int, str]): pass ### `^in call to f\(\), parameter 'a' got value of type 'tuple\[int, int\]', want 'tuple\[int, str\]'$`
f((1, 2))
---
# option:types option:dynamictypes option:set
def f(a: tuple[int, str]): pass ### `^in call to f\(\), parameter 'a' got value of type 'tuple\[int\]', want 'tuple\[int, str\]'$`
f((1,))
---
# option:types option:dynamictypes option:set
def f(a: tuple[int, tuple[str, bool]]): pass
f((1, ('a', True)))
---
# option:types option:dynamictypes option:set
# Covariance
def f(a: tuple[None|int]): pass
f((1,))
---
# option:types option:dynamictypes option:set
# Homogeneous tuples
def f(a: tuple[int | str, ...]): pass
f((1, 2, '3'))
---
# option:types option:dynamictypes option:set
def f(a: tuple[int, ...]): pass ### `^in call to f\(\), parameter 'a' got value of type 'tuple\[int, int, str\]', want 'tuple\[int, \.\.\.\]'$`
f((1, 2, '3'))
---
# RuntimeTypecheck_Collection
# option:types option:dynamictypes option:set
def f(a: Collection[int]): pass
f([1, 2])
---
# option:types option:dynamictypes option:set
def f(a: Collection[str]): pass
f({'a': 1, 'b': 2})
---
# option:types option:dynamictypes option:set
def f(a: Collection[str]): pass
f(set(['a', 'b']))
---
# option:types option:dynamictypes option:set
def f(a: Collection[str]): pass
f(('a', 'b'))
---
# option:types option:dynamictypes option:set
def f(a: Collection[list[str]]): pass
f([['a', 'b'], ['c']])
---
# option:types option:dynamictypes option:set
def f(a: Collection[int|str]): pass
f(['a', 'b'])
---
# option:types option:dynamictypes option:set
def f(a: Collection[int|str]): pass
f(['a', 1])
---
# option:types option:dynamictypes option:set
def f(a: Collection[int|str]): pass
f(('a', 1))
---
# option:types option:dynamictypes option:set
def f(a: Collection[Collection[str]]): pass
f([['a', 'b'], ['c']])
---
# option:types option:dynamictypes option:set
def f(a: Collection[int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[str, int\]', want 'Collection\[int\]'$`
f({'a': 1})
---
# RuntimeTypecheck_Sequence
# option:types option:dynamictypes option:set
def f(a: Sequence[int]): pass
f([1, 2])
---
# option:types option:dynamictypes option:set
def f(a: Sequence[str]): pass
f(('a', 'b'))
---
# option:types option:dynamictypes option:set
def f(a: Sequence[list[str]]): pass
f([['a', 'b'], ['c']])
---
# option:types option:dynamictypes option:set
def f(a: Sequence[int|str]): pass
f(['a', 'b'])
---
# option:types option:dynamictypes option:set
def f(a: Sequence[int|str]): pass
f(['a', 1])
---
# option:types option:dynamictypes option:set
def f(a: Sequence[int|str]): pass
f(('a', 1))
---
# option:types option:dynamictypes option:set
def f(a: Sequence[Sequence[str]]): pass
f([['a', 'b'], ['c']])
---
# option:types option:dynamictypes option:set
def f(a: Sequence[int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[str, int\]', want 'Sequence\[int\]'$`
f({'a': 1})
---
# option:types option:dynamictypes option:set
def f(a: Sequence[int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'set\[int\]', want 'Sequence\[int\]'$`
f(set([1, 2]))
---
# RuntimeTypecheck_Mapping
# option:types option:dynamictypes option:set
def f(a: Mapping[str, int]): pass
f({'a': 1, 'b': 2})
---
# option:types option:dynamictypes option:set
def f(a: Mapping[str, int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'list\[int\]', want 'Mapping\[str, int\]'$`
f([1, 2])
---
# option:types option:dynamictypes option:set
def f(a: Mapping[str, int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'set\[int\]', want 'Mapping\[str, int\]'$`
f(set([1, 2]))
---
# option:types option:dynamictypes option:set
# Covariance in value
def f(a: Mapping[str, None|int]): pass
f({'a': 1})
---
# option:types option:dynamictypes option:set
# Invariance in key
def f(a: Mapping[None|str, int]): pass ### `^in call to f\(\), parameter 'a' got value of type 'dict\[str, int\]', want 'Mapping\[str \| None, int\]'$`
f({'a': 1})
---
# Union_EdgeCaseSyntax
# option:types option:dynamictypes option:set
def f(a: None|None): pass
f(None)
---
# option:types option:dynamictypes option:set
def f(a: None|bool|bool): pass
f(None)
---
# option:types option:dynamictypes option:set
def f(a: None|bool|str): pass
f(None)
---
# LambdaDoesntFail
# option:types option:dynamictypes option:set
# Lambda has functionType set to null
def f(a: None):
  x = lambda y: 1
  x(1)
  y = lambda y = 1: 1
  y(1)
f(None)
