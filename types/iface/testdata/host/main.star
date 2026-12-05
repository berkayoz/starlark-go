load("//api", "ProbeDict", "make_probe", "Weird", "Amount")

def check(p: Probe) -> str:
    p.httpGet = {"path": "/healthz", "port": 8080}
    p["initialDelaySeconds"] = 3
    return p.name + p.describe(verbose = True)

probe = make_probe(kind = "http", probe = {"name": "a", "kind": "tcp"})
d: ProbeDict = {"name": "b"}
w: Weird = {"a-b": 1}
emit(ctx.widget, kind = "widget")
emit(probe)
ItemType = Widget.type("spec.items[]")
named: Widget = Widget.named("w")
s = struct(name = "web", port = 80)
port: int = s.port
desc: struct[{"text": str}] = describe(s)
def g(x: struct[{"port": int}]) -> int:
    return x.port
g(s)
def total(a: Amount, b: Amount) -> Amount:
    if a < b:
        return -(a + b) * 2
    return 0.5 * a / 3
ratio: float = Amount() * Amount()
