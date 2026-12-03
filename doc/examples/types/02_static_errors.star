# Mistakes caught before anything runs. Run with:
#   starlark -statictypes 02_static_errors.star

def area(w: int, h: int) -> int:
    return w * h

def greet(name: str) -> str:
    if name:
        return "hello " + name
    # oops: falls off the end, implicitly returning None

count: int = "three"                 # wrong type in assignment
area(3, "4")                         # wrong argument type
area(3)                              # missing argument
n = 1 + "x"                          # bad operator
names: list[str] = ["a", "b"]
names.push("c")                      # no such method
pair = (1, "a")
pair[2]                              # tuple index out of range
print("this line never runs")
