load("//api", "ProbeDict", "make_probe", "Weird")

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
