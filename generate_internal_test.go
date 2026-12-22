package trpcgo

import (
	"encoding/json"
	"go/types"
	"reflect"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/internal/typemap/testdata/embedding"
)

func TestReflectGoKindAndTypeScriptMapping(t *testing.T) {
	tests := []struct {
		name string
		typ  reflect.Type
		kind string
		ts   string
	}{
		{"string", reflect.TypeFor[string](), "string", "string"},
		{"bool pointer", reflect.TypeFor[*bool](), "bool", "boolean"},
		{"int8", reflect.TypeFor[int8](), "int8", "number"},
		{"uint32", reflect.TypeFor[uint32](), "uint32", "number"},
		{"float64", reflect.TypeFor[float64](), "float64", "number"},
		{"bytes", reflect.TypeFor[[]byte](), "[]byte", "string"},
		{"slice", reflect.TypeFor[[]string](), "slice", "string[]"},
		{"array", reflect.TypeFor[[2]int](), "array", "number[]"},
		{"map", reflect.TypeFor[map[string]int](), "map", "Record<string, number>"},
		{"interface", reflect.TypeFor[any](), "interface", "unknown"},
		{"raw message", reflect.TypeFor[json.RawMessage](), "json.RawMessage", "unknown"},
		{"json number", reflect.TypeFor[json.Number](), "json.Number", "number"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reflectGoKind(tt.typ); got != tt.kind {
				t.Errorf("reflectGoKind(%v) = %q, want %q", tt.typ, got, tt.kind)
			}
			if got := typemap.Print(newReflectDefs(nil).tree(tt.typ)); got != tt.ts {
				t.Errorf("reflected type of %v = %q, want %q", tt.typ, got, tt.ts)
			}
		})
	}
}

// All three integer types print as number. A dive must still reach the
// exact Go key and element kinds, array length, and pointer metadata.
func TestNestedGoMetadataMatchesReflection(t *testing.T) {
	for _, tc := range []struct {
		typ   reflect.Type
		basic types.BasicKind
	}{
		{reflect.TypeFor[map[int32][2][]*int8](), types.Int8},
		{reflect.TypeFor[map[int32][2][]*int16](), types.Int16},
	} {
		st := types.NewMap(types.Typ[types.Int32], types.NewArray(types.NewSlice(types.NewPointer(types.Typ[tc.basic])), 2))
		static := typemap.NewMapper(nil).Tree(st)
		reflected := newReflectDefs(nil).tree(tc.typ)
		if !reflect.DeepEqual(static, reflected) {
			t.Errorf("metadata differs for %s: static %#v, reflection %#v", tc.typ, static, reflected)
		}
		m := typemap.Info(static)
		a := typemap.Info(m.Element)
		leaf := typemap.Info(typemap.Info(a.Element).Element)
		if typemap.Info(m.Key).GoKind != "int32" || a.ArrayLen == nil || *a.ArrayLen != 2 || !leaf.IsPointer || leaf.GoKind != types.Typ[tc.basic].Name() {
			t.Errorf("lost metadata for %s: key %+v array %+v element %+v", tc.typ, typemap.Info(m.Key), a, leaf)
		}
	}
}

func TestReflectedJSONFieldDominance(t *testing.T) {
	for _, value := range embedding.Cases {
		typ := reflect.TypeOf(value)
		t.Run(typ.Name(), func(t *testing.T) {
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			var encoded map[string]any
			if err := json.Unmarshal(data, &encoded); err != nil {
				t.Fatal(err)
			}
			fields, extends, _, _ := typemap.CollectJSONFields(typ, reflectFieldAdapter(newReflectDefs(nil)), true)
			if len(extends) != 0 || len(fields) != len(encoded) {
				t.Fatalf("fields=%+v extends=%v; JSON=%s", fields, extends, data)
			}
			for _, field := range fields {
				v, ok := encoded[field.Name]
				if !ok || typemap.Print(newReflectDefs(nil).tree(reflect.TypeOf(v))) != typemap.Print(field.Tree) {
					t.Errorf("field=%+v disagrees with JSON=%s", field, data)
				}
			}
		})
	}
}

type recursiveMenu []struct {
	Label    string        `json:"label"`
	Children recursiveMenu `json:"children"`
}

type recursiveTree map[string]struct {
	Kids recursiveTree `json:"kids"`
}

type recursiveChain []*struct {
	Next recursiveChain `json:"next"`
}

type recursiveList[T any] []struct {
	Value T                `json:"value"`
	Next  recursiveList[T] `json:"next"`
}

type recursiveLink *struct {
	Next recursiveLink `json:"next"`
}

// Reflection mirrors the static mapper: a cycle through an anonymous struct
// stops at the named type, which the recursive field then references.
func TestReflectRecursionThroughAnonymousStructsTerminates(t *testing.T) {
	for _, tc := range []struct {
		name  string
		typ   reflect.Type
		alias string
		field string
	}{
		{"slice", reflect.TypeFor[recursiveMenu](), "{ label: string; children: recursiveMenu }[]", "children"},
		{"map", reflect.TypeFor[recursiveTree](), "Record<string, { kids: recursiveTree }>", "kids"},
		{"pointer elements", reflect.TypeFor[recursiveChain](), "{ next: recursiveChain }[]", "next"},
		{"generic", reflect.TypeFor[recursiveList[int8]](), "{ value: number; next: %s }[]", "next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defs := newReflectDefs(nil)
			defs.tree(tc.typ)
			key := tc.typ.PkgPath() + "." + tc.typ.Name()
			def := defs.byKey[key]
			if def == nil || def.Alias == nil {
				t.Fatalf("no definition for %s in %v", key, defs.byKey)
			}
			display := resolveDisplayNames(defs)
			alias := strings.Replace(tc.alias, "%s", display[key], 1)
			if got := typemap.Print(typemap.ResolveType(def.Alias, display)); got != alias {
				t.Fatalf("alias = %q, want %q", got, alias)
			}
			if field := reflectInlineField(t, typemap.Info(def.Alias).Element, tc.field); field.Go().Element != nil || field.Go().Inline != nil {
				t.Fatalf("recursive field was expanded past its named reference: %#v", field)
			}
		})
	}
	t.Run("named pointer", func(t *testing.T) {
		defs := newReflectDefs(nil)
		defs.tree(reflect.TypeFor[recursiveLink]())
		display := resolveDisplayNames(defs)
		if len(defs.byKey) != 1 {
			t.Fatalf("definitions = %v, want recursiveLink alone", defs.byKey)
		}
		for _, def := range defs.byKey {
			if got := typemap.Print(typemap.ResolveType(def.Alias, display)); got != "{ next?: recursiveLink }" {
				t.Fatalf("recursive named pointer = %q, want its field to name it", got)
			}
		}
	})
}

func reflectInlineField(t *testing.T, element typemap.Type, name string) typemap.Field {
	t.Helper()
	if element == nil || typemap.Info(element).Inline == nil {
		t.Fatalf("element %#v has no anonymous metadata", element)
	}
	for _, f := range typemap.Info(element).Inline.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("anonymous object %#v has no field %s", typemap.Info(element).Inline, name)
	return typemap.Field{}
}

// reflect names a main package "main", and the static generator names it by
// its import path, which the build records. Each qualifier of the main
// package is rewritten, including private members. Quoted tags keep their text.
func TestReflectTypeIDNamesTheMainPackageByItsImportPath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ pkgPath, name, mainPath, want string }{
		{"main", "Box[main.Item]", "example.com/app", "example.com/app.Box[example.com/app.Item]"},
		{"main", "Pair[map[string]*main.Item,[]main.Other]", "example.com/app", "example.com/app.Pair[map[string]*example.com/app.Item,[]example.com/app.Other]"},
		{"example.com/lib", "Box[main.Item]", "example.com/app", "example.com/lib.Box[example.com/app.Item]"},
		{"main", "Box[struct { A main.Item }]", "example.com/app", "example.com/app.Box[struct { A example.com/app.Item }]"},
		{"main", "Box[func(main.Item, ...main.Item) main.Out]", "example.com/app", "example.com/app.Box[func(example.com/app.Item, ...example.com/app.Item) example.com/app.Out]"},
		{"main", "Box[main.Pair[main.Item,int]]", "example.com/app", "example.com/app.Box[example.com/app.Pair[example.com/app.Item,int]]"},
		{"main", "Box[interface { main.read(main.Item) int }]", "app", "app.Box[interface { app.read(app.Item) int }]"},
		{"main", `Box[struct { main._ int; A main.Item "json:\"a main.Foo y\""; B main.Item }]`, "app", `app.Box[struct { app._ int; A app.Item "json:\"a main.Foo y\""; B app.Item }]`},
		{"lib", `Box[struct { X string "doc:\"a \\\" [main.Foo] \\\\ main.Bar z\""; Y main.Other }]`, "app", `lib.Box[struct { X string "doc:\"a \\\" [main.Foo] \\\\ main.Bar z\""; Y app.Other }]`},
		// Other packages whose path ends in main, or starts with it, keep it.
		{"example.com/main", "Box[example.com/main.Item]", "example.com/app", "example.com/main.Box[example.com/main.Item]"},
		{"example.com/lib", "Box[domain.Item]", "example.com/app", "example.com/lib.Box[domain.Item]"},
		{"example.com/lib", "Box[main.example.com/lib.Thing]", "example.com/app", "example.com/lib.Box[main.example.com/lib.Thing]"},
		{"example.com/lib", "Box[[]main.go/x.Thing,main.Item]", "example.com/app", "example.com/lib.Box[[]main.go/x.Thing,example.com/app.Item]"},
		{"example.com/lib", "Box[main.my-org.com/lib.Thing]", "example.com/app", "example.com/lib.Box[main.my-org.com/lib.Thing]"},
		{"example.com/lib", "Box[main.x~y/lib.Thing,main.a+b.Thing]", "example.com/app", "example.com/lib.Box[main.x~y/lib.Thing,main.a+b.Thing]"},
		{"main", "Box[struct { A main.Item; B main.Other }]", "example.com/app", "example.com/app.Box[struct { A example.com/app.Item; B example.com/app.Other }]"},
		// A build that records no path, such as go run with file arguments.
		{"main", "Box[main.Item]", "main", "main.Box[main.Item]"},
	} {
		if got := reflectTypeID(tc.pkgPath, tc.name, tc.mainPath); got != tc.want {
			t.Errorf("reflectTypeID(%q, %q, %q) = %q, want %q", tc.pkgPath, tc.name, tc.mainPath, got, tc.want)
		}
	}
}
