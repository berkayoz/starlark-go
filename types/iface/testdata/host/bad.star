load("//api", "ProbeDict", "make_probe", "Prob", "Amount")

def check(p: Probe) -> str:
    p.httpGet = {"pth": "/healthz"}
    p.uid = "x"
    return p.nme

probe = make_probe(kind = "udp")
d: ProbeDict = {"name": "b", "knd": "http"}
emit(ctx.widget, kind = "widgets")
Widget.typ("spec")
Widget.type("status")
Widget.named(cls = "w")
s = struct(name = 1)
describe(s)
t: struct[{"text": int}] = describe(struct(name = "a"))
x = Amount() + 1
