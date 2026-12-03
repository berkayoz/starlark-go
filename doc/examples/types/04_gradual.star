# Gradual typing: cast, Never, and untyped functions. Run with:
#   starlark -statictypes -dynamictypes 04_gradual.star

def load_config():                   # untyped: no annotations at all
    return {"retries": 3, "name": "svc"}

def must(x: int | None, what: str) -> int:
    if x == None:
        fail("missing " + what)      # fail() never returns (type Never),
    return x                         # so here x: int, not int | None

cfg = load_config()                  # Any: anything goes
retries = cast(int, cfg["retries"])  # tell the checker what we know
print(must(retries, "retries") + 1)

def apply(f: Callable[[int], int], x: int) -> int:
    return f(x)

print(apply(lambda n: n * 2, 21))
print(must(None, "timeout"))         # passes the checker; fails at run time
