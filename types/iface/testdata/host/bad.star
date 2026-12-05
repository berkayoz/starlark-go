load("//api", "ProbeDict", "make_probe", "Prob")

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
