# A well-typed program. Run with:
#   starlark -statictypes 01_valid.star

type Inventory = dict[str, int]
type Price = int | float

def total(items: Inventory, prices: dict[str, Price]) -> float:
    sum = 0.0
    for name, count in items.items():
        sum += count * prices.get(name, 0)
    return sum

def describe(name: str, qty: int = 1, *tags: str, **extra: Any) -> str:
    s = "%d x %s" % (qty, name)
    if tags:
        s += " [" + ", ".join(tags) + "]"
    return s

def first_or_none(xs: list[str]) -> str | None:
    if xs:
        return xs[0]
    return None

stock: Inventory = {"apple": 3, "pear": 2}
prices = {"apple": 1.25, "pear": 2}     # inferred: dict[str, float | int]

print(total(stock, prices))
print(describe("apple", 3, "fruit", "red"))
print(first_or_none([]))

# Literals are "rvalues": a fresh [1, 2] may be stored as list[int | str].
mixed: list[int | str] = [1, 2]
mixed.append("three")
print(mixed)
