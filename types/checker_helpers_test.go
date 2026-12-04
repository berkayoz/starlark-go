package types_test

// Helpers for checker_test.go.

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"go.starlark.net/types"
)

// joinLines joins lines with newlines.
func joinLines(lines ...string) string { return strings.Join(lines, "\n") }

// fooType is an application-defined type, Foo[T] or MutableFoo[T],
// having a single field 'f' of type T, which is settable if mutable.
// Instances are interned so that they can be compared with ==.
// OtherFoo[T] is a distinct type that also prints as Foo[T], as a
// type of the same name from another module would.
type fooType struct {
	types.Base
	field   types.Type
	mutable bool
	other   bool
	supers  []types.Type
}

var (
	fooMu    sync.Mutex
	fooTypes = map[fooKey]*fooType{}
)

type fooKey struct {
	field   types.Type
	mutable bool
	other   bool
}

func newFooType(field types.Type, mutable bool) types.Type {
	return newFooTypeOf(field, mutable, false)
}

func newFooTypeOf(field types.Type, mutable, other bool) types.Type {
	fooMu.Lock()
	defer fooMu.Unlock()
	k := fooKey{field, mutable, other}
	if f, ok := fooTypes[k]; ok {
		return f
	}
	f := &fooType{
		field:   field,
		mutable: mutable,
		other:   other,
		supers:  []types.Type{types.Struct(map[string]types.Type{"f": field})},
	}
	fooTypes[k] = f
	return f
}

func (f *fooType) String() string {
	if f.mutable {
		return fmt.Sprintf("MutableFoo[%s]", f.field)
	}
	return fmt.Sprintf("Foo[%s]", f.field)
}

func (f *fooType) Field(name string, ctx types.Context) types.Type {
	if name == "f" {
		return f.field
	}
	return nil
}

func (f *fooType) Supertypes(ctx types.Context) []types.Type { return f.supers }
func (f *fooType) SetFieldable() bool                        { return f.mutable }

// useFooModule predeclares the type constructors Foo, MutableFoo, and struct.
func useFooModule(h *harness) {
	h.module.predeclared = map[string]types.Constructor{
		"struct":     types.StructConstructor,
		"Foo":        types.WrapFunc1("Foo", func(t types.Type) types.Type { return newFooType(t, false) }),
		"MutableFoo": types.WrapFunc1("MutableFoo", func(t types.Type) types.Type { return newFooType(t, true) }),
		"OtherFoo":   types.WrapFunc1("OtherFoo", func(t types.Type) types.Type { return newFooTypeOf(t, false, true) }),
	}
}

// typedExports is a LoadableModule whose exports have the specified types.
type typedExports map[string]types.Type

func (m typedExports) HasExport(name string) bool { _, ok := m[name]; return ok }
func (m typedExports) Exports() []string {
	var names []string
	for k := range m {
		names = append(names, k)
	}
	return names
}
func (m typedExports) ExportType(name string) types.Type               { return m[name] }
func (m typedExports) ExportConstructor(name string) types.Constructor { return nil }

// loadedModule is a LoadableModule whose exports have the specified
// types, some of which are type constructors.
type loadedModule struct {
	typedExports
	ctors map[string]types.Constructor
}

func (m loadedModule) ExportConstructor(name string) types.Constructor { return m.ctors[name] }

// collType is an application-defined type whose collection behavior
// comes from its supertypes. Its constant string keys and its fields
// have the types given by fields (see types.HasConstIndex).
type collType struct {
	types.Base
	name     string
	fields   map[string]types.Type // types of fields and constant keys
	strict   bool                  // unknown constant keys are errors
	settable bool                  // supports x[k] = v
	supers   []types.Type
}

func (t *collType) String() string                                  { return t.name }
func (t *collType) Field(name string, ctx types.Context) types.Type { return t.fields[name] }
func (t *collType) Supertypes(ctx types.Context) []types.Type       { return t.supers }
func (t *collType) FieldNames() []string                            { return slices.Collect(maps.Keys(t.fields)) }
func (t *collType) SetIndexable() bool                              { return t.settable }
func (t *collType) IndexType(key string, ctx types.Context) (types.Type, bool) {
	return t.fields[key], t.strict
}

// Application-defined collection types (see useCollectionsModule).
var (
	// Obj is like a Kubernetes object: a mapping from strings with
	// fields, whose known keys (and fields) have specific types.
	objSpecT = types.Struct(map[string]types.Type{"replicas": types.Int})
	objT     = &collType{
		name:     "Obj",
		fields:   map[string]types.Type{"kind": types.Str, "spec": objSpecT},
		strict:   true,
		settable: true,
		// The first collection supertype, Mapping, follows a struct supertype.
		supers: []types.Type{
			types.Struct(map[string]types.Type{"kind": types.Str, "spec": objSpecT}),
			types.Mapping(types.Str, types.Any),
		},
	}
	// Values is a mapping from strings to strings, except that its
	// key "replicas" is an int. Other constant keys are permitted.
	valuesT = &collType{
		name:   "Values",
		fields: map[string]types.Type{"replicas": types.Int},
		supers: []types.Type{types.Mapping(types.Str, types.Str)},
	}
	// Derived has Obj as its supertype, and so is a Mapping[str, Any].
	derivedT = &collType{name: "Derived", supers: []types.Type{objT}}
	// IntSeq is an immutable sequence of ints.
	intSeqT = &collType{name: "IntSeq", supers: []types.Type{types.Sequence(types.Int)}}
	// IntBag is an unordered collection of ints, which cannot be indexed.
	intBagT = &collType{name: "IntBag", supers: []types.Type{types.Collection(types.Int)}}
	// Pair is a pair of an int and a str.
	pairT = &collType{name: "Pair", supers: []types.Type{types.Tuple(types.Int, types.Str)}}
	// Point has fields but is not a collection.
	pointT = &collType{name: "Point", fields: map[string]types.Type{"x": types.Int}}
)

// podType is like a Kubernetes object whose fields (and constant keys)
// accept on assignment more values than they yield when read (see
// types.HasSetFieldType and types.HasSetIndexType).
type podType struct {
	collType
	setTypes map[string]types.Type // types accepted by x.f = v and x["f"] = v
}

func (t *podType) SetFieldable() bool { return true }
func (t *podType) SetFieldType(name string, ctx types.Context) types.Type {
	return t.setTypes[name]
}
func (t *podType) SetIndexType(key string, ctx types.Context) (types.Type, bool) {
	st, ok := t.setTypes[key]
	return st, ok
}

var (
	// Container is the type of a Pod's container field.
	containerT = types.Struct(map[string]types.Type{"image": types.Str})
	// Pod is a mapping with fields and constant keys:
	//  - container reads as Container, and accepts Container, a dict
	//    (converted on assignment), or None (unsetting the field);
	//  - replicas reads as int, and accepts an int or a str;
	//  - name reads as str, and accepts only a str;
	//  - ratio reads as int, and accepts an int or a float;
	//  - token is write-only, and accepts a str.
	podT = &podType{
		collType: collType{
			name:     "Pod",
			fields:   map[string]types.Type{"container": containerT, "replicas": types.Int, "name": types.Str, "ratio": types.Int},
			strict:   true,
			settable: true,
			supers:   []types.Type{types.Mapping(types.Str, types.Any)},
		},
		setTypes: map[string]types.Type{
			"container": types.Union(containerT, types.Dict(types.Str, types.Any), types.None),
			"replicas":  types.Union(types.Int, types.Str),
			"token":     types.Str,
			"ratio":     types.Numeric,
		},
	}
)

// elemSetType is a collection type whose elements accept on
// assignment more values than they yield when read (see
// types.HasSetElemType).
type elemSetType struct {
	collType
	setElem types.Type
}

func (t *elemSetType) SetElemType(ctx types.Context) types.Type { return t.setElem }

var (
	// Containers is a list of Containers, whose elements also
	// accept a dict (converted on assignment).
	containersT = &elemSetType{
		collType: collType{
			name:     "Containers",
			settable: true,
			supers:   []types.Type{types.Sequence(containerT)},
		},
		setElem: types.Union(containerT, types.Dict(types.Str, types.Any)),
	}
	// ContainerMap maps names to Containers; its values also accept
	// a dict, and its constant key "main" (a field) is a str.
	containerMapT = &elemSetType{
		collType: collType{
			name:     "ContainerMap",
			fields:   map[string]types.Type{"main": types.Str},
			settable: true,
			supers:   []types.Type{types.Mapping(types.Str, containerT)},
		},
		setElem: types.Union(containerT, types.Dict(types.Str, types.Any)),
	}
)

// valuesConstructor is the constructor of Values: applied to a
// string literal, a path within a Values mapping, it yields the type
// of the value at that path, as in Values["image.tag"].
type valuesConstructor struct{}

var valuesPaths = map[string]types.Type{
	"image.tag":  types.Str,
	"replicas":   types.Int,
	"ports[]":    types.Int,
	"labels.app": types.Union(types.Str, types.None),
}

func (valuesConstructor) String() string { return "Values" }
func (valuesConstructor) Apply(args []types.Term) (types.Type, error) {
	switch len(args) {
	case 0:
		return valuesT, nil
	case 1:
		path, ok := args[0].(types.StringTerm)
		if !ok {
			return nil, fmt.Errorf("in application to Values, got '%s', expected a path string", args[0])
		}
		if t, ok := valuesPaths[path.Value]; ok {
			return t, nil
		}
		return nil, fmt.Errorf("Values has no path %q", path.Value)
	}
	return nil, fmt.Errorf("Values[] accepts at most 1 argument but got %d", len(args))
}

// useCollectionsModule predeclares the application-defined
// collection types Obj, Values, Derived, IntSeq, IntBag, Pair, Point,
// Pod, Containers, and ContainerMap. Values also accepts a path argument (see valuesConstructor).
func useCollectionsModule(h *harness) {
	h.module.predeclared = map[string]types.Constructor{"struct": types.StructConstructor}
	for _, t := range []*collType{objT, valuesT, derivedT, intSeqT, intBagT, pairT, pointT} {
		h.module.predeclared[t.name] = types.WrapType(t.name, t)
	}
	h.module.predeclared[podT.name] = types.WrapType(podT.name, podT)
	for _, t := range []*elemSetType{containersT, containerMapT} {
		h.module.predeclared[t.name] = types.WrapType(t.name, t)
	}
	h.module.predeclared["Values"] = valuesConstructor{}
}

// useUntypedCallsModule enables CheckUntypedCalls, and predeclares
// typed values (and the collection types of useCollectionsModule):
//
//	deploy(name: str, *, replicas: int = 1) -> Obj
//	want_int(x: int) -> None
//	obj: Obj
//	maybe_int: int | None
func useUntypedCallsModule(h *harness) {
	useCollectionsModule(h)
	h.opts.CheckUntypedCalls = true
	h.module.predeclaredTypes = map[string]types.Type{
		"deploy": types.NewCallable([]string{"name", "replicas"}, []types.Type{types.Str, types.Int},
			0, 1, []bool{true, false}, nil, nil, objT),
		"want_int":  types.NewCallable([]string{"x"}, []types.Type{types.Int}, 0, 1, []bool{true}, nil, nil, types.None),
		"obj":       objT,
		"maybe_int": types.Union(types.Int, types.None),
	}
}
