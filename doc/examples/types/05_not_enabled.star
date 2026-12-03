# Without -types (or -statictypes/-dynamictypes), annotations are
# simply a syntax error. Run with:
#   starlark 05_not_enabled.star
#   starlark -types 05_not_enabled.star     # parsed and ignored: prints 3

def inc(x: int) -> int:
    return x + 1

print(inc(2))
