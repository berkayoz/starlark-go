# Untyped code calling typed code. Static checking can't see a problem,
# because the untyped value has type Any; dynamic checking catches it
# at the call. Run with:
#   starlark -statictypes 03_dynamic.star                 # prints, then returns a str
#   starlark -statictypes -dynamictypes 03_dynamic.star   # fails at the call

def parse_port(s):                   # untyped helper: returns Any
    return s.strip()                 # bug: forgot int(...)

def connect(host: str, port: int) -> str:
    return "%s:%s" % (host, port)

port = parse_port(" 8080 ")
print("about to connect")
print(connect("localhost", port))
