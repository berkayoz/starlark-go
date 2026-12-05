// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package iface_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

func TestCandidates(t *testing.T) {
	for _, test := range []struct{ name, want string }{
		{"a/x.stari", "[a/x.stari]"},
		{"a/x.star", "[a/x.stari a/x.star]"},
		{"a/x", "[a/x.stari a/x.star a/x]"},
		{"a/x.bzl", "[a/x.bzl]"},
	} {
		if got := fmt.Sprint(iface.Candidates(test.name)); got != test.want {
			t.Errorf("Candidates(%s) = %s, want %s", test.name, got, test.want)
		}
	}
}

// TestPreferInterface checks that when a load label resolves to both
// x.star and x.stari, the interface file defines the module's types.
func TestPreferInterface(t *testing.T) {
	files := map[string]string{
		"x.star":  "def f(x):\n    return x\n",
		"x.stari": "def f(x: int) -> str: ...\n",
		"y.star":  "def g(x: int) -> int:\n    return x\n",
		"a.star":  `load("//x.star", "f")` + "\n" + `load("//y", "g")` + "\nz: str = f(g(1))\n",
		"b.star":  `load("//x", "f")` + "\nz: int = f(1)\n",
	}
	l := memLoader(files)
	if m := mustLoad(t, l, "a.star"); m.Loads[0].Path != "x.stari" || m.Loads[1].Path != "y.star" {
		t.Errorf("a.star loads %s and %s", m.Loads[0].Path, m.Loads[1].Path)
	}
	m, _ := l.Load("b.star")
	if err := m.Err(); err == nil || !strings.Contains(err.Error(), "got str for variable 'z' of type int") &&
		!strings.Contains(err.Error(), "'str'") {
		t.Errorf("b.star: got %v, want a type error", err)
	}
}

// TestCache checks that modules are cached by content, and
// invalidated through load statements.
func TestCache(t *testing.T) {
	files := map[string]string{
		"a.stari": "x: int\n",
		"b.stari": `load("//a.stari", _x = "x")` + "\nx = _x\n",
		"c.stari": "y: str\n",
		"d.star":  `load("//b.stari", "x")` + "\n" + `load("//c.stari", "y")` + "\nz = x\n",
	}
	cache := iface.NewCache()
	l := memLoader(files)
	l.Cache = cache
	d1 := mustLoad(t, l, "d.star")
	if got := d1.Loads[0].Module.ExportType("x"); got != types.Int {
		t.Errorf("x has type %v", got)
	}
	n := cache.Len()
	if n != 4 {
		t.Errorf("cache has %d modules, want 4", n)
	}

	// Loading again yields the same modules.
	l2 := memLoader(files)
	l2.Cache = cache
	if d2 := mustLoad(t, l2, "d.star"); d2 != d1 {
		t.Errorf("reloading d.star yields a new module")
	}

	// A change to a.stari invalidates a, b, and d, but not c.
	files["a.stari"] = "x: bool\n"
	d3 := mustLoad(t, l2, "d.star")
	if got := d3.Loads[0].Module.ExportType("x"); d3 == d1 || got != types.Bool {
		t.Errorf("after change, x has type %v", got)
	}
	if d3.Loads[1].Module != d1.Loads[1].Module {
		t.Errorf("c.stari was reloaded")
	}
	if got := cache.Len(); got != n+3 {
		t.Errorf("cache has %d modules, want %d", got, n+3)
	}
	cache.Retain(d3)
	if got := cache.Len(); got != 4 {
		t.Errorf("after Retain, cache has %d modules, want 4", got)
	}
}

// TestCacheContexts checks that two loaders sharing a cache, which
// interpret the same file differently (as a language server does when
// a file is loaded on behalf of files of two projects), get distinct
// modules, and the same module where they agree.
func TestCacheContexts(t *testing.T) {
	files := map[string]string{
		"ta/t.stari": "class Foo:\n    x: int\n",
		"tb/t.stari": "class Foo:\n    x: int\n",
		"lib.star":   `load("@t//t.stari", "Foo")` + "\ndef make(foo: Foo) -> Foo:\n    return foo\n",
		"env.stari":  "y: int\n",
		"plain.star": "z = 1\n",
	}
	cache := iface.NewCache()
	loader := func(t string, envErr error) *iface.Loader {
		l := memLoader(files)
		l.Cache = cache
		l.Resolve = func(from, module string) (string, error) {
			return t + "/" + strings.TrimPrefix(module, "@t//"), nil
		}
		l.Env = func(name string) (*iface.Env, error) { return nil, envErr }
		return l
	}
	a, b := loader("ta", nil), loader("tb", nil)
	ma, mb := mustLoad(t, a, "lib.star"), mustLoad(t, b, "lib.star")
	if ma == mb || ma.Key == mb.Key {
		t.Errorf("lib.star in two contexts: same module")
	}
	if ma.Loads[0].Path != "ta/t.stari" || mb.Loads[0].Path != "tb/t.stari" {
		t.Errorf("lib.star loads %s and %s", ma.Loads[0].Path, mb.Loads[0].Path)
	}
	if mustLoad(t, a, "plain.star") != mustLoad(t, b, "plain.star") {
		t.Errorf("plain.star in two agreeing contexts: distinct modules")
	}
	// An error loading the environment is part of the module.
	c := loader("ta", fmt.Errorf("no environment"))
	mc, err := c.Load("plain.star")
	if err != nil {
		t.Fatal(err)
	}
	if mc == mustLoad(t, a, "plain.star") || len(mc.Errors()) != 1 {
		t.Errorf("environment error: module shared, or errors %v", mc.Errors())
	}
	if m := mustLoad(t, a, "plain.star"); len(m.Errors()) != 0 {
		t.Errorf("error of another loader's environment reported: %v", m.Errors())
	}
}

// TestFileProgramLoader checks that a loader provides the static
// types of loaded modules to starlark.FileProgramLoader.
func TestFileProgramLoader(t *testing.T) {
	l := hostLoader(t, "testdata/host")
	env, err := l.Env("testdata/host/main.star")
	if err != nil {
		t.Fatal(err)
	}
	// The host's real predeclared values would come from Go; here,
	// only their static types matter, so use stand-ins.
	predeclared := starlark.StringDict{}
	for _, name := range env.Names() {
		predeclared[name] = starlark.None
	}
	for _, test := range []struct{ src, want string }{
		{`load("//api", "make_probe")` + "\nx = make_probe(kind = 'tcp')\n", ""},
		{`load("//api", "make_probe")` + "\nx = make_probe(kind = 'udp')\n", `parameter 'kind' got value of type 'Literal["udp"]'`},
	} {
		opts := &syntax.FileOptions{TypeSyntax: true, StaticTypeCheck: true, CheckUntypedCalls: true}
		f, err := opts.Parse("testdata/host/prog.star", test.src, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = starlark.FileProgramLoader(f, predeclared, l.For("testdata/host/prog.star"))
		got := ""
		if err != nil {
			got = err.Error()
		}
		if test.want == "" && got != "" || !strings.Contains(got, test.want) {
			t.Errorf("%s: got error %q, want %q", test.src, got, test.want)
		}
	}
}

func TestInterfaceNotExecutable(t *testing.T) {
	_, err := starlark.ExecFileOptions(iface.FileOptions(), new(starlark.Thread), "x.stari", "x: int\n", nil)
	if err == nil || !strings.Contains(err.Error(), "an interface file cannot be executed") {
		t.Errorf("executing an interface file: got %v", err)
	}
}

// genRecords returns an interface file of n records, each with a few
// fields, some of a large union of literals, and nested dict shapes.
func genRecords(n int) string {
	var buf strings.Builder
	buf.WriteString("\"\"\"A generated API.\"\"\"\n\ntype Color = Literal[")
	for i := range 300 {
		if i > 0 {
			buf.WriteString(", ")
		}
		fmt.Fprintf(&buf, "\"color%03d\"", i)
	}
	buf.WriteString("]\n\n")
	for i := range n {
		next := (i + 1) % n
		fmt.Fprintf(&buf, `class R%[1]d(Mapping[str, Any]):
    """R%[1]d is record number %[1]d."""

    name: Required[str]
    """The name."""

    color: Color | None
    count: int | None
    items: list[R%[2]dDict] | None

    @property
    def next(self) -> R%[2]d | None:
        """The next record."""
    @next.setter
    def next(self, value: R%[2]d | R%[2]dDict | None) -> None: ...

class R%[1]dDict(TypedDict, total=False):
    name: Required[str]
    color: Color | None
    count: int | None
    items: list[R%[2]dDict] | None
    next: R%[2]d | R%[2]dDict | None

`, i, next)
	}
	return buf.String()
}

// TestScale loads an interface file of 1,000 records.
func TestScale(t *testing.T) {
	files := map[string]string{
		"api.stari": genRecords(1000),
		"use.star": `load("//api.stari", "R0", "R0Dict")
def f(r: R0) -> None:
    r.next = {"name": "x", "color": "color123", "items": [{"name": "y"}]}
d: R0Dict = {"name": "z", "next": {"name": "w", "count": 1}}
`,
	}
	l := memLoader(files)
	start := time.Now()
	m := mustLoad(t, l, "use.star")
	cold := time.Since(start)
	start = time.Now()
	if m2 := mustLoad(t, l, "use.star"); m2 != m {
		t.Errorf("not cached")
	}
	warm := time.Since(start)
	api := m.Loads[0].Module
	if got := len(api.Exports()); got != 2001 {
		t.Errorf("api.stari has %d exports", got)
	}
	t.Logf("cold load %v, warm load %v", cold, warm)
	if warm > 50*time.Millisecond {
		t.Errorf("warm load took %v", warm)
	}
}

func BenchmarkLoad1000Records(b *testing.B) {
	files := map[string]string{"api.stari": genRecords(1000)}
	for b.Loop() {
		l := memLoader(files) // a new cache each time
		m, err := l.Load("api.stari")
		if err != nil || m.Err() != nil {
			b.Fatal(err, m.Err())
		}
	}
}

func BenchmarkLoad1000RecordsCached(b *testing.B) {
	files := map[string]string{"api.stari": genRecords(1000)}
	l := memLoader(files)
	for b.Loop() {
		m, err := l.Load("api.stari")
		if err != nil || m.Err() != nil {
			b.Fatal(err, m.Err())
		}
	}
}
