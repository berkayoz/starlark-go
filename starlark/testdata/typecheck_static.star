# Tests of static type checking. See TestStaticTypeCheckFiles in typecheck_static_test.go.
#
# A line with a comment of three '#' characters followed by a quoted
# regexp must cause an error matching the regexp.
#
# Each chunk is type-checked but not executed, with the predeclared
# values of staticPredeclared.

# TypecheckSuccess
n = 123 + 123
---
# TypecheckFailure
n = 123 + 'abc' ### `operator '\+' cannot be applied to types 'int' and 'str'`
_unused: bool  # ensure file uses type syntax
---
# UnknownSymbolAsType
x: unknown ### `undefined: unknown`
---
# NonTypeSymbolAsType
x: len ### `universal symbol 'len' cannot be used as a type`
---
# NoneAsType
x: None = None
---
x: None = 123 ### `cannot assign type 'int' to 'x' of type 'None'`
---
# UniversalTypeConstructors
# Universal type constructors that are not functions can be used as types ...
def f(x: Mapping[str, Any] | Sequence[object]) -> Collection:
    return x

f([1, 2, 3])
f({"a": 1, "b": "foobar"})

# ... and also as values (e.g. for isinstance checks)
print([Any, object, Collection, Mapping, Sequence])
---
# StarlarkBuiltinAsType
x: list[int] = [123]
---
x: list[int] = ["abc"] ### `cannot assign type 'list\[str\]' to 'x' of type 'list\[int\]'`
---
# ListMethods
x: list[int]
y: int = x.pop(0)
---
x: list[int]
x.pop("abc") ### `in call to 'x\.pop\(\)', parameter 'i' got value of type 'str', want 'int'`
---
x: list[int]
x.does_not_exist ### `'x' of type 'list\[int\]' does not have field 'does_not_exist'`
---
# DictMethods
d: dict[str, int]
v: int = d.get("a", 0)
d.setdefault("b", 2)
---
# SetMethods
s: set[int]
s.add(3)
---
# StrMethods
s: str
s.startswith("abc")
---
s: str
s.startswith() ### `'s\.startswith\(\)' missing 1 required argument: sub`
---
# UniversalSymbolTypes
b: bool = True
b = False
n: None = None
s: str = str(123)
i: int = int(123)
f: float = float(123)
l: list = list()
d: dict = dict()
se: set = set()
---
x: str = True ### `cannot assign type 'bool' to 'x' of type 'str'`
---
x: str = False ### `cannot assign type 'bool' to 'x' of type 'str'`
---
x: str = None ### `cannot assign type 'None' to 'x' of type 'str'`
---
x: int = str(123) ### `cannot assign type 'str' to 'x' of type 'int'`
---
x: str = int(123) ### `cannot assign type 'int' to 'x' of type 'str'`
---
x: str = float(123) ### `cannot assign type 'float' to 'x' of type 'str'`
---
x: str = list() ### `cannot assign type 'list\[Any\]' to 'x' of type 'str'`
---
x: str = dict() ### `cannot assign type 'dict\[Any, Any\]' to 'x' of type 'str'`
---
x: str = set() ### `cannot assign type 'set\[Any\]' to 'x' of type 'str'`
---
# PredeclaredSymbolTypes
x: int = PREDECLARED_INT
y: str = PREDECLARED_STR
---
x: str = PREDECLARED_INT ### `cannot assign type 'int' to 'x' of type 'str'`
---
x: int = PREDECLARED_STR ### `cannot assign type 'str' to 'x' of type 'int'`
---
# CallbackTypes
def negate(x: int) -> int:
    return -x

min([1, 2, 3], key = negate)
max([1, 2, 3], key = lambda x: -x)
min([-1, -2, -3], key = abs)
---
x: int = min([1, 2, 3], key = 'abc') ### `parameter 'key' got value of type 'str', want 'Callable'`
---
# PredeclaredBuiltinTypes
a: int = my_unannotated_subclass_value.foo()
b: int = my_type_value.foo()
c: int = my_type_subclass_value.foo()
d: int = my_self_call_value()
e: int = my_self_call_value.bar()
f: int = my_explicitly_typed_value.some_field  # typed as struct-of-Any
g: int = my_explicitly_typed_self_call_value()
---
x: str = my_unannotated_subclass_value ### `cannot assign type 'MyType' to 'x' of type 'str'`
---
x: str = my_type_value ### `cannot assign type 'MyType' to 'x' of type 'str'`
---
x: str = my_self_call_value ### `cannot assign type 'MySelfCallType' to 'x' of type 'str'`
---
x: str = my_self_call_value() ### `cannot assign type 'int' to 'x' of type 'str'`
---
x: str = my_explicitly_typed_self_call_value ### `cannot assign type 'ExplicitlyTypedSelfCall' to 'x' of type 'str'`
---
x: float = my_explicitly_typed_self_call_value() ### `cannot assign type 'int' to 'x' of type 'float'`
---
x: str = my_explicitly_typed_value ### `cannot assign type 'struct' to 'x' of type 'str'`
---
_: str = my_type_value.bar() ### `'my_type_value' of type 'MyType' does not have field 'bar'`
---
_: str = my_type_value() ### `'my_type_value' is not callable; got type 'MyType'`
---
# SubclassesShareSameAutoType
_: None  # ensure file uses type syntax
list_a = [my_type_value]  # inferred as list[MyType]
list_a[0] = my_type_subclass_value
list_b = [my_type_subclass_value]  # also inferred as list[MyType]
list_b[0] = my_type_value
---
x: str = my_type_subclass_value ### `cannot assign type 'MyType' to 'x' of type 'str'`
---
# SelfReferentialTypes
x = self_ref.self(self_ref)
y = mutually_ref_a.b(mutually_ref_b).a(mutually_ref_a)
_unused: bool = True  # ensure file uses type syntax
---
self_ref.self(123) ### `in call to 'self_ref\.self\(\)', parameter 'x' got value of type 'int', want 'SelfReferentialType'`
_unused: bool = True
---
x: int = self_ref.self(self_ref) ### `cannot assign type 'SelfReferentialType' to 'x' of type 'int'`
---
mutually_ref_a.b(123) ### `in call to 'mutually_ref_a\.b\(\)', parameter 'x' got value of type 'int', want 'MutuallyReferentialTypeB'`
_unused: bool = True
---
x: int = mutually_ref_a.b(mutually_ref_b) ### `cannot assign type 'MutuallyReferentialTypeB' to 'x' of type 'int'`
---
mutually_ref_b.a(123) ### `in call to 'mutually_ref_b\.a\(\)', parameter 'x' got value of type 'int', want 'MutuallyReferentialTypeA'`
_unused: bool = True
---
x: int = mutually_ref_b.a(mutually_ref_a) ### `cannot assign type 'MutuallyReferentialTypeA' to 'x' of type 'int'`
---
# NonTypeConstructorLoadedValues_CannotBeUsedAsTypeConstructors
# The type checker has no loader, so loaded symbols are untyped, and
# none of them (not even a loaded type alias) can be used as a type.
load("dep.bzl", "not_a_type")
x: not_a_type = 123 ### `local symbol 'not_a_type' cannot be used as a type`
---
# TypeType
def type_acceptor(x: Type) -> bool:
    return True

type my_type = list[int]

type_acceptor(list)
type_acceptor(dict)
type_acceptor(my_type)
type_acceptor(None)  # None is its own type
type_acceptor(Type)  # the type of Type is Type!
---
def type_acceptor(x: Type) -> bool:
    return True

type_acceptor(123) ### `in call to 'type_acceptor\(\)', parameter 'x' got value of type 'int', want 'Type'`
---
# Fail_Wrapper
# Never is assignable to any other type, so the fail wrapper can declare any return type.
def fail_wrapper_with_arbitrary_return_type(msg: str) -> int:
    fail("Error: " + msg)
---
# Fail_IgnoredByReturnTypeCheck
def f(x: int) -> int:
    if x < 0:
        fail("negative input")
    return x
---
fail_wrapper = lambda msg: fail("Error: " + msg)

def f(x: int) -> int:
    if x >= 0:
        return x
    fail_wrapper("negative input")
---
# UntypedApplicationValues
# An application value that does not implement TypedValue has type Any.
x: str = unannotated_value
---
# TypedBuiltin
# A built-in created by NewTypedBuiltin has its declared type:
# deploy(name: str, *, replicas: int = 1) -> str.
x: str = deploy("web")
y: str = deploy(name = "web", replicas = 3)
z: int = deploy("web") ### `cannot assign type 'str' to 'z' of type 'int'`
---
deploy(1) ### `in call to 'deploy\(\)', parameter 'name' got value of type 'int', want 'str'`
_: bool
---
deploy("web", replica = 3) ### `'deploy\(\)' got unexpected keyword argument: replica \(did you mean 'replicas'\?\)`
_: bool
---
deploy("web", 3) ### `'deploy\(\)' accepts exactly 1 positional argument but got 2`
_: bool
---
deploy() ### `'deploy\(\)' missing 1 required argument: name`
_: bool
---
# A method bound by BindReceiver has the type of its built-in.
x: str = typed_method_value.deploy("web")
typed_method_value.deploy(replicas = "3") ### `parameter 'replicas' got value of type 'str', want 'int'`
---
# UntypedBuiltin
# A built-in created by NewBuiltin has type Callable.
x: int = untyped_builtin(1, 2, z = 3)
---
# ApplicationCollectionTypes
# Values of application-defined types with collection supertypes may
# be used as collections, including as arguments to built-in functions.
# (k8s_obj is a Deployment, a Mapping[str, Any] with known keys;
# int_seq is an IntSeq, a Sequence[int].)
n: int = len(k8s_obj) + len(int_seq)
keys: list[Any] = sorted(k8s_obj) + sorted(int_seq, reverse = True)
l = list(int_seq)
t = tuple(k8s_obj)
s = set(int_seq)
b: bool = any(int_seq) or all(k8s_obj)
r = reversed(int_seq)
d: dict[str, Any] = dict(k8s_obj)
d.update(k8s_obj)
d.update(**k8s_obj)
m = max(*int_seq)
kind: str = k8s_obj["kind"]
replicas: int = k8s_obj["spec"].replicas + k8s_obj.spec.replicas
k8s_obj["kind"] = "Deployment"
for k in k8s_obj:
    s1: str = k
has_spec: bool = "spec" in k8s_obj
first, second = int_seq
---
len(my_type_value) ### `in call to 'len\(\)', parameter 'x' got value of type 'MyType', want 'Collection\[object\] \| str'`
_: bool
---
k8s_obj["spce"] ### `'k8s_obj' of type 'Deployment' has no key "spce"`
_: bool
---
int_seq[0] = 1 ### `int_seq of type 'IntSeq' does not support item assignment`
_: bool
---
x: str = int_seq[0] ### `cannot assign type 'int' to 'x' of type 'str'`
---
# NarrowingByTruthiness
def label(tag: str | None, default: str) -> str:
    return tag or default

def first_len(xs: list[str | None]) -> int:
    for x in xs:
        if x:
            return len(x)
    return 0

def lens(xs: list[str | None]) -> list[int]:
    return [len(x) for x in xs if x != None]

def maybe_len(x: str | None) -> int:
    if not x:
        return len(x) ### `in call to 'len\(\)', parameter 'x' got value of type 'str \| None'`
    return len(x)
---
# FieldSpellingSuggestions
x: list[int] = []
x.apend(1) ### `'x' of type 'list\[int\]' does not have field 'apend' \(did you mean 'append'\?\)`
d: dict[str, int] = {}
d.iterms() ### `does not have field 'iterms' \(did you mean 'items'\?\)`
"abc".uper() ### `'"abc"' of type 'str' does not have field 'uper' \(did you mean 'upper'\?\)`
---
# EmptyLiteralInference: the type of x = [] or x = {} is determined by later uses
def names(xs: list[int]) -> list[str]:
    out = []
    for x in xs:
        out.append(str(x))
    return out

def by_name(xs: list[str]) -> dict[str, int]:
    d = {}
    for x in xs:
        d[x] = len(x)
    return d

def merged(a: dict[str, str]) -> dict[str, str]:
    d = {}
    d.update(a)
    return d

def opts() -> dict[str, int]:
    d = {}
    d.update(replicas = 1, port = 80)
    return d

def flat(xss: list[list[int]]) -> list[int]:
    out = []
    for xs in xss:
        out.extend(xs)
    return out

def first() -> list[str]:
    out = []
    if len(out) == 0:  # earlier uses see list[Any]
        out.insert(0, "a")
    return out

def defaults() -> dict[str, list[str]]:
    d = {}
    d.setdefault("a", ["b"])
    return d
---
# EmptyLiteralInference: the inferred type is checked
def f() -> list[int]:
    out = []
    out.append("x")
    return out ### `f\(\) declares return type 'list\[int\]' but may return 'list\[str\]'`

def g() -> None:
    out = []
    out.append("x")
    out.append(1) ### `in call to 'out.append\(\)', parameter 'item' got value of type 'int', want 'str'`
---
# EmptyLiteralInference: an error at the assignment if nothing determines the type
def f() -> list[str]:
    out = [] ### `cannot infer the element type of the empty list assigned to 'out'; annotate the variable, for example out: list\[str\] = \[\]`
    return out

def g() -> int:
    d = {} ### `cannot infer the key and value types of the empty dict assigned to 'd'; annotate the variable`
    return len(d)

def h() -> list[str]:
    out: list[str] = []
    return out

def k() -> list[str]:
    out = [] ### `cannot infer the element type of the empty list assigned to 'out'`
    def add(x: str) -> None:
        out.append(x)  # a nested function does not determine the type
    add("a")
    return out
---
# EmptyLiteralInference: untyped functions are not checked
_: int = 1
def f():
    out = []
    return out
---
# ListMutatorTypes: append, extend, and insert are checked against the element type
def f(xs: list[int]) -> None:
    xs.append("a") ### `in call to 'xs.append\(\)', parameter 'item' got value of type 'str', want 'int'`
    xs.extend(["a"]) ### `in call to 'xs.extend\(\)', parameter 'items' got value of type 'list\[str\]', want 'Collection\[int\]'`
    xs.insert(0, 1)
    xs.insert(0, None) ### `parameter 'item' got value of type 'None', want 'int'`
---
# ListMutatorTypes: appending to a list[Never] is an error at the call
def f() -> dict[str, list[Never]]:
    d = {"a": []}
    d["a"].append(1) ### `in call to 'd\["a"\].append\(\)', parameter 'item' got value of type 'int', want 'Never' \(the elements of an empty list or dict literal have type Never; annotate the variable that holds it\)`
    return d
---
# AssignmentNarrowing: an assignment narrows a variable of union type
def f(n: int) -> int:
    x: int | None = None
    x = n
    return x + 1

def g() -> int:
    x: int | None = 1
    x = None
    return x ### `g\(\) declares return type 'int' but may return 'None'`
---
# AssignmentNarrowing: to an element of the declared type, not the value's type
def f() -> list[int | str]:
    x: list[int | str] | None = None
    x = [1]
    x.append("a")
    return x
---
# ComprehensionTypes: comprehensions, like literals, have covariant types
def proxy_env(names: list[str]) -> list[dict[str, str]]:
    return [{"name": n, "value": ""} for n in names]

def by_name(names: list[str]) -> dict[str, list[str | None]]:
    return {n: [n] for n in names}
