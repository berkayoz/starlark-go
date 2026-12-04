// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

// Tests of type checking across load statements (FileProgramLoader
// and LoadableModule).

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A loadEnv executes a set of Starlark modules, given by their
// sources, in the manner of an application that types the symbols
// loaded by each file: it executes the loaded modules first, and then
// compiles the file with a loader that describes them.
type loadEnv struct {
	t           *testing.T
	opts        *syntax.FileOptions
	predeclared StringDict
	sources     map[string]string     // module name => source
	cache       map[string]StringDict // module name => globals
	loads       []string              // module names passed to the loader, in order
}

func newLoadEnv(t *testing.T, opts *syntax.FileOptions, sources map[string]string) *loadEnv {
	return &loadEnv{t: t, opts: opts, sources: sources, cache: make(map[string]StringDict)}
}

// load executes the named module (once), as Thread.Load does.
func (env *loadEnv) load(thread *Thread, module string) (StringDict, error) {
	if g, ok := env.cache[module]; ok {
		return g, nil
	}
	src, ok := env.sources[module]
	if !ok {
		return nil, fmt.Errorf("no such module: %s", module)
	}
	f, err := env.opts.Parse(module, src, 0)
	if err != nil {
		return nil, err
	}
	// Execute the file's loads before compiling it, so that the
	// loader can describe the loaded modules.
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			if _, err := env.load(thread, load.ModuleName()); err != nil {
				return nil, err
			}
		}
	}
	prog, err := FileProgramLoader(f, env.predeclared, env.loader)
	if err != nil {
		return nil, err
	}
	g, err := prog.Init(thread, env.predeclared)
	if err != nil {
		return nil, err
	}
	g.Freeze()
	env.cache[module] = g
	return g, nil
}

func (env *loadEnv) loader(module string) (types.LoadableModule, error) {
	env.loads = append(env.loads, module)
	g, ok := env.cache[module]
	if !ok {
		return nil, fmt.Errorf("module %s was not loaded", module)
	}
	return LoadableModule(g), nil
}

// exec executes the named module in a new thread.
func (env *loadEnv) exec(module string) (StringDict, error) {
	thread := &Thread{Name: env.t.Name(), Load: env.load}
	return env.load(thread, module)
}

// staticTypeErrors returns the messages of the static type errors of err.
func staticTypeErrors(t *testing.T, err error) []string {
	t.Helper()
	var errs types.ErrorList
	if !errors.As(err, &errs) {
		t.Fatalf("got error %v (%T), want types.ErrorList", err, err)
	}
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	return msgs
}

// portModule defines a type alias and a function using it.
const portModule = `
type Port = int

def f(p: Port) -> str:
    return "port %d" % p

def untyped(x, y = 1):
    return x
`

func TestLoadStaticTypes(t *testing.T) {
	env := newLoadEnv(t, staticOpts(), map[string]string{
		"a.star": portModule,
		"b.star": `
load("a.star", "Port", "f", "untyped")

def g(p: Port) -> str:   # Port is usable as a type
    return f(p)

x: str = f(80)
y: Port = 443
z: int = y
f("http")                # static error
w: Port = "80"           # static error
untyped(1, 2, 3)         # static error: calls to unannotated functions are checked in typed code
`,
	})
	_, err := env.exec("b.star")
	got := staticTypeErrors(t, err)
	want := []string{
		"b.star:10:3: in call to 'f()', parameter 'p' got value of type 'str', want 'int'",
		"b.star:11:1: cannot assign type 'str' to 'w' of type 'int'",
		"b.star:12:15: 'untyped()' accepts no more than 2 positional arguments but got 3",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Join(env.loads, " ") != "a.star" {
		t.Errorf("loader called for %q, want [a.star]", env.loads)
	}

	// Without a loader, loaded symbols are untyped,
	// and cannot be used as types.
	f, err := staticOpts().Parse("b.star", `load("a.star", "Port")`+"\nx: Port = 1\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = FileProgramEnv(f, nil)
	if want := "local symbol 'Port' cannot be used as a type"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("FileProgramEnv: got error %v, want %q", err, want)
	}
}

func TestLoadDynamicTypes(t *testing.T) {
	opts := &syntax.FileOptions{TypeSyntax: true, DynamicTypeCheck: true}
	env := newLoadEnv(t, opts, map[string]string{
		"a.star": portModule,
		"b.star": `
load("a.star", "Port", "f")

def g(p: Port) -> str:
    return "g"

def call_f(x):  # untyped
    return f(x)

ok = [f(80), g(443), call_f(8080)]
`,
		"bad_f.star": `
load("b.star", "call_f")
call_f("http")
`,
		"bad_g.star": `
load("b.star", "g")
g("http")
`,
	})
	g, err := env.exec("b.star")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := g["ok"].String(), `["port 80", "g", "port 8080"]`; got != want {
		t.Errorf("ok = %s, want %s", got, want)
	}
	if got, want := StarlarkType(g["g"]).String(), "<def (p: int) -> str>"; got != want {
		t.Errorf("type of g = %s, want %s", got, want)
	}

	for _, test := range []struct{ module, want string }{
		// The function f, defined by a.star, is checked when called from b.star.
		{"bad_f.star", "in call to f(), parameter 'p' got value of type 'str', want 'int'"},
		// The function g, whose annotation uses the loaded type Port, is checked.
		{"bad_g.star", "in call to g(), parameter 'p' got value of type 'str', want 'int'"},
	} {
		_, err := env.exec(test.module)
		var evalErr *EvalError
		if !errors.As(err, &evalErr) || evalErr.Msg != test.want {
			t.Errorf("%s: got error %v, want %q", test.module, err, test.want)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	env := newLoadEnv(t, staticOpts(), map[string]string{
		"a.star": portModule + "_private = 1\n",
		"b.star": `
load("a.star", "Port")
load("missing.star", "x")
load("a.star", "Prt")
`,
	})
	// Load a.star only, so that the loader fails for missing.star.
	if _, err := env.exec("a.star"); err != nil {
		t.Fatal(err)
	}
	f, err := staticOpts().Parse("b.star", env.sources["b.star"], 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = FileProgramLoader(f, nil, env.loader)
	got := staticTypeErrors(t, err)
	want := []string{
		"b.star:3:1: module missing.star was not loaded",
		"b.star:4:17: module 'a.star' does not contain symbol 'Prt' (did you mean 'Port'?)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The loader is called once per load statement, in order.
	if got, want := strings.Join(env.loads, " "), "a.star missing.star a.star"; got != want {
		t.Errorf("loader called for %q, want %q", got, want)
	}
}

func TestLoadableModule(t *testing.T) {
	ctor := types.WrapType("MyInt", types.Int)
	m := LoadableModule(StringDict{
		"n":        MakeInt(1),
		"alias":    NewTypeValue(ctor),
		"len":      Universe["len"],
		"_private": String("x"),
	})
	if got, want := strings.Join(m.Exports(), " "), "alias len n"; got != want {
		t.Errorf("Exports() = %s, want %s", got, want)
	}
	if !m.HasExport("n") || m.HasExport("_private") || m.HasExport("missing") {
		t.Errorf("HasExport: wrong result")
	}
	for name, want := range map[string]string{
		"n":       "int",
		"alias":   "Type",
		"len":     "<def (Collection[object] | str, /) -> int>",
		"missing": "<nil>",
	} {
		if got := fmt.Sprint(m.ExportType(name)); got != want {
			t.Errorf("ExportType(%s) = %s, want %s", name, got, want)
		}
	}
	if m.ExportConstructor("alias") != ctor || m.ExportConstructor("n") != nil {
		t.Errorf("ExportConstructor: wrong result")
	}
}

// A typed built-in exported by a loaded module has its declared type.
func TestLoadTypedBuiltin(t *testing.T) {
	loader := func(module string) (types.LoadableModule, error) {
		return LoadableModule(StringDict{"deploy": NewTypedBuiltin("deploy", deploy, deployType)}), nil
	}
	f, err := staticOpts().Parse("b.star", `
load("k8s.star", "deploy")
x: str = deploy("web")
deploy("web", replica = 3)
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = FileProgramLoader(f, nil, loader)
	got := strings.Join(staticTypeErrors(t, err), "\n")
	want := "b.star:4:15: 'deploy()' got unexpected keyword argument: replica (did you mean 'replicas'?)"
	if got != want {
		t.Errorf("got errors:\n%s\nwant:\n%s", got, want)
	}
}

// The values of a loaded module are frozen, so its collections have
// covariant (rvalue) types, both statically and dynamically: an empty
// dict may be passed where a dict[str, str] is wanted.
func TestLoadFrozenCollections(t *testing.T) {
	opts := staticOpts()
	opts.DynamicTypeCheck = true
	env := newLoadEnv(t, opts, map[string]string{
		"config.star": `
labels: dict[str, str] = {}
args: list[str] = []
ports = {"http": 80}
`,
		"b.star": `
load("config.star", "labels", "args", "ports")

def f(x: Mapping[str, str]) -> int:
    return len(x)

def g(x: list[str], y: dict[str, int | None]) -> int:
    return len(x) + len(y)

n = f(labels) + g(args, ports)
`,
		"bad.star": `
load("config.star", "ports")

def f(x: Mapping[str, str]) -> int:
    return len(x)

f(ports)  # static error
`,
	})
	g, err := env.exec("b.star")
	if err != nil {
		t.Fatal(err)
	}
	if got := g["n"].String(); got != "1" {
		t.Errorf("n = %s, want 1", got)
	}
	_, err = env.exec("bad.star")
	got := strings.Join(staticTypeErrors(t, err), "\n")
	want := "bad.star:7:3: in call to 'f()', parameter 'x' got value of type 'dict[str, int]', want 'Mapping[str, str]'"
	if got != want {
		t.Errorf("got errors:\n%s\nwant:\n%s", got, want)
	}
}
