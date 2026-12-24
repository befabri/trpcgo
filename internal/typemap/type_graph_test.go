package typemap

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// graphTypes returns the package with a file for each of sources.
func graphTypes(t testing.TB, sources ...string) *types.Package {
	t.Helper()
	fset := token.NewFileSet()
	files := make([]*ast.File, len(sources))
	// go/packages reads the files of a package in any order as well.
	for i, source := range slices.Backward(sources) {
		var err error
		if files[i], err = parser.ParseFile(fset, "graph"+strconv.Itoa(i)+".go", "package graph\n"+source, 0); err != nil {
			t.Fatal(err)
		}
	}
	p, err := new(types.Config).Check("example.com/graph", fset, files, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRecursiveNamedContainersRetainIdentity(t *testing.T) {
	pkg := graphTypes(t, "type Tree map[string]Tree\ntype List []List\ntype Nodes map[string]Edges\ntype Edges []Nodes")
	mapper := NewMapper(nil)
	for _, name := range []string{"Tree", "List", "Nodes", "Edges"} {
		if got := Print(mapper.Resolve(mapper.Tree(pkg.Scope().Lookup(name).Type()))); got != name {
			t.Fatalf("%s mapped to %s", name, got)
		}
	}
	defs := mapper.Defs()
	expected := map[string]string{"Tree": "Record<string, Tree>", "List": "List[]", "Nodes": "Record<string, Edges>", "Edges": "Nodes[]"}
	for _, def := range defs {
		if def.Kind != TypeDefAlias || Print(def.Alias) != expected[def.Name] || Info(def.Alias).Element == nil {
			t.Errorf("recursive definition lost metadata: %#v", def)
		}
	}
	if len(defs) != len(expected) {
		t.Fatalf("got %d definitions, want %d", len(defs), len(expected))
	}
}

func TestConcreteGenericMetadataPreservesKindsAndDeclarations(t *testing.T) {
	pkg := graphTypes(t, "type Box[T any] struct { Value T; Next *Box[T] }; type Values[T any] []T; type Input struct { Text Box[string]; Number Box[int8]; Values Values[int8] }")
	mapper := NewMapper(nil)
	mapper.Tree(pkg.Scope().Lookup("Input").Type())
	defs := mapper.Defs()
	var boxes, values int
	for _, def := range defs {
		if def.Name == "Input" {
			if Print(def.Fields[0].Tree) != "Box<string>" || Print(def.Fields[1].Tree) != "Box<number>" || Print(def.Fields[2].Tree) != "Values<number>" {
				t.Fatalf("generic TS contract changed: %#v", def.Fields)
			}
		}
		if def.Name == "Box" {
			if len(def.TypeParams) != 1 || def.TypeParams[0] != "T" || Print(def.Fields[0].Tree) != "T" {
				t.Fatalf("generic declaration was specialized: %#v", def)
			}
			for _, instance := range def.Specializations {
				boxes++
				if len(instance.TypeParams) != 0 || instance.Fields[0].Go().GoKind != "string" && instance.Fields[0].Go().GoKind != "int8" {
					t.Fatalf("invalid concrete schema metadata: %#v", instance)
				}
			}
		}
		if def.Name == "Values" {
			for _, instance := range def.Specializations {
				values++
				if Info(Info(instance.Alias).Element).GoKind != "int8" {
					t.Fatalf("generic container lost element kind: %#v", instance)
				}
			}
		}
	}
	if boxes != 2 || values != 1 {
		t.Fatalf("specializations: boxes=%d, values=%d", boxes, values)
	}
}

// All three integer types print as number. A dive must still reach the exact
// Go key and element kinds, array length, and pointer metadata.
func TestNestedGoMetadataKeepsKinds(t *testing.T) {
	for _, basic := range []*types.Basic{types.Typ[types.Int8], types.Typ[types.Int16]} {
		typ := types.NewMap(types.Typ[types.Int32], types.NewArray(types.NewSlice(types.NewPointer(basic)), 2))
		m := Info(NewMapper(nil).Tree(typ))
		a := Info(m.Element)
		leaf := Info(Info(a.Element).Element)
		if Info(m.Key).GoKind != "int32" || a.ArrayLen == nil || *a.ArrayLen != 2 || !leaf.IsPointer || leaf.GoKind != basic.Name() {
			t.Errorf("lost metadata for %s: key %+v array %+v element %+v", typ, Info(m.Key), a, leaf)
		}
	}
}

// Only a tag declared inside the generic uses its parameter. A struct
// supplied as that parameter may use the same name for a generated type.
func TestSpecializationBindsOnlyItsOwnTags(t *testing.T) {
	pkg := graphTypes(t, `
type V struct{ ID int }
type Box[V any] struct { Data V }
type Promo[V any] struct { Label V }
type Embedded[T any] = struct { Name string `+"`tstype:\"T\"`"+` }
type Input struct {
    Box Box[struct { Item string `+"`tstype:\"V\"`"+` }]
    Promo[struct { Item string `+"`tstype:\"V\"`"+` }]
    Embedded[bool]
    Used V
}`)
	m := NewMapper(aliasMetas(pkg))
	m.Tree(pkg.Scope().Lookup("Input").Type())
	for _, d := range m.Defs() {
		switch d.Name {
		case "Box":
			if got := Print(d.Specializations[0].Fields[0].Tree); got != "{ Item: V }" {
				t.Errorf("supplied argument became %s", got)
			}
		case "Input":
			if got := Print(d.Fields[1].Tree); got != "{ Item: V }" {
				t.Errorf("promoted argument became %s", got)
			}
			if got := Print(d.Fields[2].Tree); got != "boolean" {
				t.Errorf("promoted alias tag became %s", got)
			}
		}
	}
}

// An alias or named pointer expanded inside a generic declaration can
// contain a tag naming a generated type shadowed by a parameter.
func TestSpecializationUsesTheDeclaringTagScope(t *testing.T) {
	pkg := graphTypes(t, `
type T struct{ Name string }
type Hidden *struct { Value any `+"`tstype:\"T\"`"+` }
type Child = struct { Value any `+"`tstype:\"T\"`"+` }
type Outer[_ any, T any] struct {
    Child Child
    Hide Hidden
    List [2]T
    Echo []T `+"`tstype:\"Array<T>\"`"+`
}
type Input struct { A Outer[bool, int]; B T }`)
	m := NewMapper(nil)
	m.Tree(pkg.Scope().Lookup("Input").Type())
	for _, d := range m.Defs() {
		if d.Name != "Outer" {
			continue
		}
		fields := d.Specializations[0].Fields
		for i, want := range []string{"{ Value: T }", "{ Value: T }", "number[]", "Array<number>"} {
			if got := Print(fields[i].Tree); got != want {
				t.Errorf("%s = %s, want %s", fields[i].Name, got, want)
			}
		}
		return
	}
	t.Fatal("missing Outer")
}

// Compiled exports need not have lexical scopes or source positions.
func TestSpecializationBindsTagsWithoutPositions(t *testing.T) {
	pkg := types.NewPackage("example.com/fixture", "fixture")
	param := types.NewTypeParam(types.NewTypeName(token.NoPos, pkg, "T", nil), types.NewInterfaceType(nil, nil).Complete())
	field := types.NewField(token.NoPos, pkg, "Items", types.NewSlice(param), false)
	box := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Box", nil), types.NewStruct([]*types.Var{field}, []string{`tstype:"Array<T>"`}), nil)
	box.SetTypeParams([]*types.TypeParam{param})
	concrete, err := types.Instantiate(nil, box, []types.Type{types.Typ[types.Int]}, true)
	if err != nil {
		t.Fatal(err)
	}
	m := NewMapper(nil)
	m.Tree(concrete)
	if got := Print(m.Defs()[0].Specializations[0].Fields[0].Tree); got != "Array<number>" {
		t.Fatalf("specialized tag = %s", got)
	}
}

// A tag in a struct passed as a type argument uses the parameters of the
// enclosing declaration. All references to one Go instance share its schema,
// also through a second generic type, so the schema leaves the name unknown.
func TestNestedArgumentTagBindings(t *testing.T) {
	pkg := graphTypes(t, `
type Box[V any] struct { Value V `+"`tstype:\"V\" zod_omit:\"true\"`"+` }
type Chain[U any] struct { Next Box[U] }
type Outer[T any] struct {
    Direct Box[struct { Data T `+"`tstype:\"T\" zod_omit:\"true\"`"+` }]
    Indirect Chain[struct { Rows []T `+"`tstype:\"ReadonlyArray<T>\" zod_omit:\"true\"`"+` }]
    Shared Box[struct { Phantom any `+"`tstype:\"T\" zod_omit:\"true\"`"+` }]
}
type Alias[T any] = struct { A Box[struct { Via T `+"`tstype:\"T\" zod_omit:\"true\"`"+` }] }
type Input struct { A Outer[string]; B Outer[int]; C Alias[bool] }`)
	input := pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct)
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}} {
		m := NewMapper(aliasMetas(pkg))
		var fields []Type
		for _, i := range order {
			fields = append(fields, m.Tree(input.Field(i).Type()))
		}
		for i, field := range fields {
			fields[i] = m.Resolve(field)
		}
		want := map[string]int{
			"{ Data: unknown }": 2, "{ Rows: ReadonlyArray<unknown> }": 2,
			"{ Phantom: unknown }": 2, "{ Via: unknown }": 1,
		}
		schemas := make(map[string]TypeDef)
		for _, d := range m.Defs() {
			for _, instance := range d.Specializations {
				schemas[instance.ID] = instance
			}
		}
		// Every schema of Box that the fields of Input reach.
		var visit func(Type)
		visit = func(tree Type) {
			members := Info(tree).Inline
			if ref, ok := Schema(tree).(Ref); ok {
				schema := schemas[ref.ID]
				members = &schema
				if strings.Contains(ref.ID, ".Box[") {
					got := Print(schema.Fields[0].Tree)
					if actual := Print(Validated(schema.Fields[0].Tree)); actual != got {
						t.Errorf("order %v: Box has %s, actual %s", order, got, actual)
					}
					if want[got]--; want[got] == 0 {
						delete(want, got)
					}
					return
				}
			}
			if members != nil {
				for _, field := range members.Fields {
					visit(field.Tree)
				}
			}
		}
		for _, field := range fields {
			visit(field)
		}
		if len(want) != 0 {
			t.Errorf("order %v: missing types %v", order, want)
		}
	}
}

// Go keeps one instance for two identical struct literals written as type
// arguments, so the three declarations below hold the same field type and
// share its schema. The client of each still has the tag of the literal it
// wrote, whichever is mapped first: a parameter of its own, or the package
// type of that name.
func TestIdenticalLiteralArgumentsKeepTheirTagScope(t *testing.T) {
	pkg := graphTypes(t, `
type Scope struct{ ID int }
type Item struct{ Name string }
type Box[V any] struct { Value V }
type A[Scope any] struct { F Box[struct { P any `+"`tstype:\"Scope\" zod_omit:\"true\"`"+` }] }
type B[Scope any] struct { F Box[struct { P any `+"`tstype:\"Scope\" zod_omit:\"true\"`"+` }] }
type Plain struct { F Box[struct { P any `+"`tstype:\"Scope\" zod_omit:\"true\"`"+` }] }
type Input struct { A A[Item]; B B[int]; P Plain }`)
	input := pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct)
	want := []string{"Item", "number", "Scope"}
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 2, 0}} {
		m := NewMapper(nil)
		fields := make([]Type, input.NumFields())
		for _, i := range order {
			fields[i] = m.Tree(input.Field(i).Type())
		}
		for i := range fields {
			fields[i] = m.Resolve(fields[i])
		}
		declared := make(map[string]TypeDef)
		for _, d := range m.Defs() {
			declared[d.ID] = d
			for _, instance := range d.Specializations {
				declared[instance.ID] = instance
			}
		}
		for i, field := range fields {
			holder := declared[Schema(field).(Ref).ID]
			box := declared[Schema(holder.Fields[0].Tree).(Ref).ID]
			client := Print(holder.Fields[0].Tree)
			schema := Print(Validated(box.Fields[0].Tree).(Object).Fields[0].Tree)
			if schema != "unknown" || client != "Box<{ P: "+want[i]+" }>" {
				t.Errorf("mapped in the order %v, %s has the tag %s in its schema and the field %s, want unknown and %s", order, input.Field(i).Name(), schema, client, want[i])
			}
		}
	}
}

// The tags behind a generic defined pointer name its parameters, as those
// behind a generic alias do.
func TestGenericDefinedPointerBindsItsTags(t *testing.T) {
	pkg := graphTypes(t, `
type T struct{ ID int }
type Pointer[T any] *struct {
	Items []T
	Data any `+"`tstype:\"Array<T>\"`"+`
}
type Input struct { A Pointer[int8]; B T }`)
	m := NewMapper(nil)
	tree := m.Resolve(m.Tree(pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct).Field(0).Type()))
	if got, want := Print(tree), "{ Items: number[]; Data: Array<number> }"; got != want {
		t.Errorf("the pointer expands to %s, want %s", got, want)
	}
}

func TestAnonymousFieldMetadataAndNameResolution(t *testing.T) {
	pkg := graphTypes(t, "type Node struct { Inline struct { Count int8 `json:\"count\" validate:\"min=1\"`; Secret string `json:\"secret\" zod_omit:\"true\"`; Next *Node }; Items []struct { Count int8 `validate:\"min=1\"` } }")
	mapper := NewMapper(nil)
	mapper.Tree(pkg.Scope().Lookup("Node").Type())
	first := mapper.Defs()[0]
	inline := first.Fields[0].Go().Inline
	if inline == nil || inline.Fields[0].Go().GoKind != "int8" || len(inline.Fields[0].Validate) != 1 || !inline.Fields[1].ZodOmit || Print(inline.Fields[2].Tree) != "Node" {
		t.Fatalf("anonymous metadata lost: %#v", inline)
	}
	if Info(first.Fields[1].Go().Element).Inline == nil || len(Info(first.Fields[1].Go().Element).Inline.Fields[0].Validate) != 1 {
		t.Fatalf("element metadata lost: %#v", first.Fields[1])
	}
	first.Fields[0].Go().Inline.Fields[0].Tree = Prim{Name: "corrupted"}
	if got := Print(mapper.Defs()[0].Fields[0].Go().Inline.Fields[0].Tree); got != "number" {
		t.Fatalf("Defs mutated mapper metadata: %s", got)
	}
}

func TestEnumMapKeysAreSparse(t *testing.T) {
	pkg := graphTypes(t, "type State string; type Input struct { State State; States map[State]int8 }")
	mapper := NewMapper(map[string]TypeMeta{"example.com/graph.State": {ConstValues: []string{`"ready"`, `"done"`}}})
	mapper.Tree(pkg.Scope().Lookup("Input").Type())
	for _, def := range mapper.Defs() {
		if def.Name != "Input" {
			continue
		}
		if Print(def.Fields[0].Tree) != "State" || Print(def.Fields[1].Tree) != "Partial<Record<State, number>>" || Print(def.Fields[1].Go().Key) != "State" {
			t.Fatalf("enum references or sparse map type lost: %#v", def.Fields)
		}
	}
}

func TestPointerAliasesAndNamedBytesPreserveWireKinds(t *testing.T) {
	pkg := graphTypes(t, "type P = *int8; type Byte uint8; type Phantom[T any] int8; type Input struct { Pointer P; Bytes []Byte; Number Phantom[string] }")
	mapper := NewMapper(nil)
	mapper.Tree(pkg.Scope().Lookup("Input").Type())
	var input TypeDef
	for _, def := range mapper.Defs() {
		if def.Name == "Input" {
			input = def
		}
	}
	if len(input.Fields) != 3 {
		t.Fatalf("unexpected fields: %#v", input.Fields)
	}
	if f := input.Fields[0]; f.Go().GoKind != "int8" || !f.Go().IsPointer || !f.Optional {
		t.Fatalf("pointer alias metadata lost: %#v", f)
	}
	if f := input.Fields[1]; f.Go().GoKind != "[]byte" || Print(f.Tree) != "string" {
		t.Fatalf("named byte slice should use base64 wire representation: %#v", f)
	}
	if f := input.Fields[2]; Print(f.Tree) != "number" || PrintZod(f.Tree) != "number" || f.Go().GoKind != "int8" {
		t.Fatalf("phantom generic scalar should retain its underlying kind: %#v", f)
	}
}

func TestGenericAliasUsesConcreteSchemaType(t *testing.T) {
	pkg := graphTypes(t, "type Numeric[T any] = int8; type Input struct { Number Numeric[string] }")
	mapper := NewMapper(map[string]TypeMeta{"example.com/graph.Numeric": {IsAlias: true}})
	mapper.Tree(pkg.Scope().Lookup("Input").Type())
	for _, def := range mapper.Defs() {
		switch def.Name {
		case "Input":
			f := def.Fields[0]
			if Print(f.Tree) != "Numeric<string>" || PrintZod(f.Tree) != "number" || f.Go().GoKind != "int8" {
				t.Fatalf("generic alias lost scalar schema: %#v", f)
			}
		case "Numeric":
			if len(def.TypeParams) != 1 || def.TypeParams[0] != "T" || Print(def.Alias) != "number" {
				t.Fatalf("generic alias declaration lost parameters: %#v", def)
			}
		}
	}
}

func TestGenericAliasBindsOnlyItsOwnTags(t *testing.T) {
	pkg := graphTypes(t, `
		type T struct{ Name string }
		type Tagged[T any] = struct{
			Data any `+"`tstype:\"Array<T>\"`"+`
			Value T
			More []struct{ Detail string `+"`tstype:\"T\"`"+` } `+"`tstype:\"unknown\"`"+`
		}
		type Input struct {
			First Tagged[struct{ Name any `+"`tstype:\"T\"`"+` }]
			Second Tagged[int]
		}
	`)
	fields := pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct)
	for _, metas := range []map[string]TypeMeta{nil, aliasMetas(pkg)} {
		mapper := NewMapper(metas)
		for i, want := range []string{"{ Name: T }", "number"} {
			tree := mapper.Resolve(mapper.Tree(fields.Field(i).Type()))
			body := Schema(tree).(Object)
			if got := Print(body.Fields[0].Tree); got != "Array<"+want+">" {
				t.Errorf("alias tag = %s, want Array<%s>", got, want)
			}
			if got := Print(body.Fields[1].Tree); got != want {
				t.Errorf("argument = %s, want %s", got, want)
			}
			more := Validated(body.Fields[2].Tree).(Array)
			if got := Print(more.Elem.(Object).Fields[0].Tree); got != want {
				t.Errorf("nested tag = %s, want %s", got, want)
			}
		}
	}
}

// An anonymous argument can have a tag of its own. Its U belongs to
// Outer, even when Inner expands it in one of its own tags. Inside Inner
// itself, the same name still refers to the package type.
func TestGenericAliasBindsTagsInAnonymousArguments(t *testing.T) {
	pkg := graphTypes(t, `
		type U struct{ ID int }
		type Inner[T any] = struct{
			Items []T
			Data any `+"`tstype:\"Array<T>\"`"+`
			Other any `+"`tstype:\"U\"`"+`
		}
		type Outer[U any] = Inner[struct{ X any `+"`tstype:\"U\"`"+` }]
		type Input struct{ Value Outer[int] }
	`)
	field := pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct).Field(0)
	for _, metas := range []map[string]TypeMeta{nil, aliasMetas(pkg)} {
		mapper := NewMapper(metas)
		tree := mapper.Resolve(mapper.Tree(field.Type()))
		want := "{ Items: { X: number }[]; Data: Array<{ X: number }>; Other: U }"
		if got := Print(Schema(tree)); got != want {
			t.Errorf("alias expansion = %s, want %s", got, want)
		}
	}
}

// External aliases expand without metadata. Their tags still refer to
// their own package, even when the enclosing type has a parameter of the
// same name. A blank parameter declares no name or scope of its own.
func TestExpandedAliasKeepsPackageNamesInNestedTags(t *testing.T) {
	pkg := graphTypes(t, `
		type T struct{ Name string }
		type Child = struct{ Value any `+"`tstype:\"T\"`"+` }
		type Other[U any] = struct{ Value any `+"`tstype:\"T\"`"+`; X U }
		type Outer[_ any, T any] = struct{
			Child Child
			Other Other[int]
			Value any `+"`tstype:\"T\"`"+`
		}
		type Input struct{ Value Outer[bool, string] }
	`)
	field := pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct).Field(0)
	mapper := NewMapper(nil)
	want := "{ Child: { Value: T }; Other: { Value: T; X: number }; Value: string }"
	if got := Print(mapper.Resolve(mapper.Tree(field.Type()))); got != want {
		t.Errorf("alias expansion = %s, want %s", got, want)
	}
}

// A type below aliases or type arguments can be reached in several ways: as a
// type argument, as what the schema validates, and as the element of a named
// container. Mapping or keeping it once for each way doubles the work with
// every level. A recursive type at the bottom must not bring that back: its
// trees stop at a type in progress and are still mapped once. Nor must a
// recursive type around the nest: it is in progress for all of its body.
//
// The depth grows two levels at a time and a shape fails at its first excess,
// so a mapper that doubles its work fails after a few levels instead of
// exhausting memory at the next ones.
func TestNestedTypesAreMappedOnce(t *testing.T) {
	for _, shape := range nestedTypes() {
		t.Run(shape.name, func(t *testing.T) {
			// A tree with one more node at each level takes work in proportion
			// to its depth, or to the square of it where each node also lists
			// its arguments: two levels on from depth 4 that is at most 9/4 of
			// the work. Work that doubles with each level is four times as
			// much.
			const first, last, step, limit = 4, 12, 2, 3
			before := testing.AllocsPerRun(1, shape.mapping(t, first))
			for depth := first + step; depth <= last; depth += step {
				after := testing.AllocsPerRun(1, shape.mapping(t, depth))
				if after > limit*before {
					t.Fatalf("%.0f allocations at depth %d and %.0f at depth %d: more than %d times as many", before, depth-step, after, depth, limit)
				}
				before = after
			}
		})
	}
}

// The look for a type parameter visits a type once as well, however many
// aliases lead to it.
func TestTypesAreSearchedOnce(t *testing.T) {
	forwarded := nestedType{name: "forwarded alias", source: func(depth int) string {
		return "type ID[T any] = int\ntype Via[T any] = ID[T]\ntype L[T any] = Via[T]\n" +
			"type Input struct{ Rows " + strings.Repeat("L[", depth) + "int" + strings.Repeat("]", depth) + " }"
	}}
	for _, shape := range append(nestedTypes(), forwarded) {
		t.Run(shape.name, func(t *testing.T) {
			const depth, limit = 12, 10
			pkg := graphTypes(t, shape.source(depth))
			visits := 0
			refersTo(pkg.Scope().Lookup("Input").Type().Underlying(), func(types.Type) bool { visits++; return visits > limit*depth }, true, make(map[types.Type]bool))
			if visits > limit*depth {
				t.Errorf("more than %d types visited at depth %d", limit*depth, depth)
			}
		})
	}
}

// Each alias here stands for a struct that holds the one before it twice.
func TestSameClientComparesTypesOnce(t *testing.T) {
	const depth = 60
	source := "type P[T any] = struct{ V any \"tstype:\\\"T\\\"\" }\n"
	source += "type A0 = P[string]\n"
	for i := range depth {
		source += fmt.Sprintf("type A%d = struct{ X, Y A%d }\n", i+1, i)
	}
	last := graphTypes(t, source).Scope().Lookup(fmt.Sprint("A", depth)).Type()
	done := make(chan bool, 1)
	go func() { done <- SameClient(last, last) }()
	select {
	case same := <-done:
		if !same {
			t.Error("a type needs another client than itself")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the comparison does not end")
	}
}

// Two registrations of one path are one procedure if the client is the same for
// both, and an error otherwise.
func TestSameClient(t *testing.T) {
	const source = `
type User struct{ Name string }
type Twin struct{ Name string }
type Page[T any] struct{ Items []T }
type Event[P any] = struct{ Payload any "tstype:\"P\"" }
type Mixed[P any] = struct{ ID P; Payload any "tstype:\"P\"" }
type Forward[P any] = Event[P]
type Events[P any] = []Event[P]
type ByKey[K comparable, P any] = map[K]Event[P]
type Given[P any] = List[struct{ Payload any "tstype:\"P\"" }]
type Text = Event[string]
type ID = string
type Pointer[P any] = *struct{ Payload any "tstype:\"P\"" }
type List[T any] = []T
type Stamp struct{ At int }
func (*Stamp) MarshalText() ([]byte, error) { return nil, nil }
type Document struct{ At int }
func (*Document) MarshalJSON() ([]byte, error) { return nil, nil }
type Loop *Loop
`
	for _, tt := range []struct {
		a, b string
		same bool
	}{
		{"User", "User", true},
		{"User", "**User", true},
		{"User", "Twin", false},
		{"[]User", "*[]User", true},
		{"[]User", "[]*User", false},
		{"int", "int64", false},
		{"ID", "string", true},
		{"Text", "Event[string]", true},
		{"Text", "Event[ID]", true},
		{"Text", "Event[int]", false},
		{"Forward[string]", "*Text", true},
		{"Events[User]", "[]Event[User]", true},
		{"Events[User]", "[]Event[Twin]", false},
		{"ByKey[ID, User]", "map[string]Event[User]", true},
		{"Given[int]", "Given[int]", true},
		{"Given[int]", "Given[string]", false},
		{"map[string]Page[Text]", "map[ID]Page[Event[string]]", true},
		{"map[string]Page[Text]", "map[ID]Page[Event[int]]", false},
		{"struct{ A Text }", "struct{ A Event[string] }", true},
		{"struct{ A Text }", "struct{ A Event[int] }", false},
		{"Mixed[ID]", "Mixed[string]", true},
		{"Mixed[Text]", "Mixed[Event[int]]", false},
		{"Pointer[int]", "Pointer[int]", true},
		{"Pointer[int]", "Pointer[string]", false},
		{"List[Text]", "[]Event[string]", true},
		{"Stamp", "*Stamp", false},
		{"*Stamp", "**Stamp", true},
		{"Document", "*Document", true},
		{"Loop", "Loop", true},
	} {
		pkg := graphTypes(t, source+"var a "+tt.a+"\nvar b "+tt.b)
		a, b := pkg.Scope().Lookup("a").Type(), pkg.Scope().Lookup("b").Type()
		if SameClient(a, b) != tt.same || SameClient(b, a) != tt.same {
			t.Errorf("SameClient(%s, %s) = %t, want %t", tt.a, tt.b, !tt.same, tt.same)
		}
	}
	if user := graphTypes(t, source).Scope().Lookup("User").Type(); !SameClient(nil, nil) || SameClient(nil, user) || SameClient(user, nil) {
		t.Error("a procedure without an input is the same as one with an input")
	}
}

// BenchmarkNestedTypes measures the same work at several depths, with
// parsing and type checking outside the timed loop.
func BenchmarkNestedTypes(b *testing.B) {
	for _, shape := range nestedTypes() {
		for _, depth := range []int{4, 8, 12} {
			b.Run(fmt.Sprintf("%s/depth=%d", shape.name, depth), func(b *testing.B) {
				run := shape.mapping(b, depth)
				b.ReportAllocs()
				for b.Loop() {
					run()
				}
			})
		}
	}
}

type nestedType struct {
	name   string
	source func(depth int) string
	// An inline schema can grow with the number of occurrences in its
	// output. Measure just the mapping for these shapes.
	inline bool
	expand bool // Without declaration metadata, the public type also expands aliases.
}

func (shape nestedType) mapping(t testing.TB, depth int) func() {
	pkg := graphTypes(t, shape.source(depth))
	input := pkg.Scope().Lookup("Input").Type()
	metas := aliasMetas(pkg)
	if shape.expand {
		metas = nil
	}
	return func() {
		mapper := NewMapper(metas)
		tree := mapper.Tree(input)
		if !shape.inline {
			mapper.Resolve(tree)
			mapper.Defs()
		}
	}
}

func nestedTypes() []nestedType {
	// nested writes Input with a field of type L[L[...L[leaf]]].
	nested := func(declarations, leaf string) func(int) string {
		return func(depth int) string {
			argument := leaf
			for range depth {
				argument = "L[" + argument + "]"
			}
			return declarations + "\ntype Input struct{ Rows " + argument + " }"
		}
	}
	// chain writes Input with a field of type A<depth>, where A0 is
	// rhs("int") and each later alias is rhs of the one before.
	chain := func(declarations string, rhs func(string) string) func(int) string {
		return func(depth int) string {
			var b strings.Builder
			fmt.Fprintf(&b, "%s\ntype A0 = %s\n", declarations, rhs("int"))
			for i := 1; i <= depth; i++ {
				fmt.Fprintf(&b, "type A%d = %s\n", i, rhs(fmt.Sprintf("A%d", i-1)))
			}
			fmt.Fprintf(&b, "type Input struct{ Rows A%d }", depth)
			return b.String()
		}
	}
	// enclosed writes Input with a field of the recursive type F, a slice of
	// L[L[...L[F]]].
	enclosed := func(declarations string) func(int) string {
		return func(depth int) string {
			return nested(declarations, "F")(depth) + "\ntype F []" + strings.Repeat("L[", depth) + "F" + strings.Repeat("]", depth)
		}
	}
	const (
		recursiveSlice = "type Forest []Forest\n"
		recursiveMaps  = "type Nodes map[string]Edges\ntype Edges []Nodes\n"
		recursiveNode  = "type Node *struct{ Next Node }\n"
		taggedAlias    = "type L[T any] = struct{ Value []T `tstype:\"ReadonlyArray<T>\" zod_omit:\"true\"` }"
		taggedArgument = "type Inner[T any] = struct{ Value []T `tstype:\"ReadonlyArray<T>\"` }\n" +
			"type L[U any] = Inner[struct{ X U `tstype:\"U\"` }]"
	)
	return []nestedType{
		{name: "alias chain", source: chain("", func(argument string) string { return "[]" + argument })},
		{name: "alias chain of instances", source: chain("type L[T any] []T", func(argument string) string { return "L[" + argument + "]" })},
		{name: "generic alias", source: nested("type L[T any] = []T", "int")},
		{name: "generic map alias", source: nested("type L[T any] = map[string]T", "int")},
		{name: "generic alias of slice", source: nested("type S[T any] []T\ntype L[T any] = S[T]", "int")},
		{name: "generic slice", source: nested("type L[T any] []T", "int")},
		{name: "generic struct", source: nested("type L[T any] struct{ One T; Many []T }", "int")},
		{name: "generic alias of struct", source: nested("type L[T any] = struct{ One T; Many []T }", "int"), inline: true},
		{name: "expanded generic alias of struct", source: nested("type L[T any] = struct{ One T; Many []T }", "int"), inline: true, expand: true},
		{name: "tagged generic alias", source: nested(taggedAlias, "int")},
		{name: "expanded tagged generic alias", source: nested(taggedAlias, "int"), expand: true},
		{name: "tagged alias argument", source: nested(taggedArgument, "int")},
		{name: "expanded tagged alias argument", source: nested(taggedArgument, "int"), expand: true},
		{name: "generic alias over recursive slice", source: nested(recursiveSlice+"type L[T any] = []T", "Forest")},
		{name: "generic alias of slice over recursive slice", source: nested(recursiveSlice+"type S[T any] []T\ntype L[T any] = S[T]", "Forest")},
		{name: "generic slice over recursive slice", source: nested(recursiveSlice+"type L[T any] []T", "Forest")},
		{name: "generic struct over recursive slice", source: nested(recursiveSlice+"type L[T any] struct{ One T; Many []T }", "Forest")},
		{name: "generic alias over recursive maps", source: nested(recursiveMaps+"type L[T any] = []T", "Nodes")},
		{name: "generic alias over recursive pointer", source: nested(recursiveNode+"type L[T any] = []T", "Node")},
		{name: "generic alias in a recursive slice", source: enclosed("type L[T any] = []T")},
		{name: "generic slice in a recursive slice", source: enclosed("type L[T any] []T")},
		{name: "generic map in a recursive slice", source: enclosed("type L[T any] map[string]T")},
		{name: "generic struct in a recursive slice", source: enclosed("type L[T any] struct{ One T; Many []T }")},
		{name: "generic alias of struct in a recursive slice", source: enclosed("type L[T any] = struct{ One T; Many []T }"), inline: true},
		{name: "tagged generic alias in a recursive slice", source: enclosed(taggedAlias)},
	}
}

// aliasMetas marks the aliases of pkg as declared ones, which the analyzer
// does for an alias the generator keeps as a reference.
func aliasMetas(pkg *types.Package) map[string]TypeMeta {
	metas := make(map[string]TypeMeta)
	for _, name := range pkg.Scope().Names() {
		if object, ok := pkg.Scope().Lookup(name).(*types.TypeName); ok && object.IsAlias() {
			metas[TypeID(object)] = TypeMeta{IsAlias: true}
		}
	}
	return metas
}

// The tree of a recursive type stops where the type recurs, which depends on
// the types in progress around it. A tree kept from an earlier reference must
// not stand in where a later one stops elsewhere.
func TestRecursiveTreesStopWhereTheirTypeRecurs(t *testing.T) {
	pkg := graphTypes(t, `
type Row = struct{ Items Nodes }
type Nodes map[string]Edges
type Edges []Row
type Link *struct{ Next Link; Rows []Row }
type L[T any] = []T
type S[T any] []T
type Table = L[S[Row]]
type Chain = S[L[Link]]`)
	expansions := map[string]string{
		"Nodes": "Nodes(string Edges(Row(Nodes)))",
		"Edges": "Edges(Row(Nodes(string Edges)))",
		"Row":   "Row(Nodes(string Edges(Row(Nodes))))",
		"Link":  "Link",
		"Table": "Table(S(Row(Nodes(string Edges(Row(Nodes))))))",
		"Chain": "Chain(L(Link))",
	}
	names := slices.Sorted(maps.Keys(expansions))
	metas := aliasMetas(pkg)
	for shift := range names {
		order := append(slices.Clone(names[shift:]), names[:shift]...)
		for range 2 {
			mapper := NewMapper(metas)
			trees := make(map[string]Type)
			for _, name := range order {
				trees[name] = mapper.Tree(pkg.Scope().Lookup(name).Type())
			}
			for _, name := range order {
				if got := diveTree(mapper.Resolve(trees[name])); got != expansions[name] {
					t.Errorf("mapped in the order %v, %s expands to %s, want %s", order, name, got, expansions[name])
				}
			}
			slices.Reverse(order)
		}
	}
}

// A tree kept from an earlier mapping stands in wherever the types it tested
// are in progress as they were then. The trees of every type must therefore
// be those a fresh mapper returns, in whatever order the types are mapped,
// and so must the declarations.
func TestMemoizedTreesMatchAFreshMapper(t *testing.T) {
	for _, source := range []string{`
type Row = struct{ Items Nodes }
type Nodes map[string]Edges
type Edges []Row
type Link *struct{ Next Link; Rows []Row }
type L[T any] = []T
type S[T any] []T
type Table = L[S[Row]]
type Chain = S[L[Link]]
type P *A1
type A0 = struct{ Next P; V int; R []Row }
type A1 = struct{ X A0; Y A0 }
type Box[T any] struct{ V T; W []T }
type BoxF = Box[Forest]
type Forest []Box[Forest]
type M = map[string]*Forest
type PP *PP2
type PP2 = struct{ A PP; B *PP; C []PP }`, `
type L[T any] = []T
type G[T any] []T
type F []L[L[F]]
type H []G[G[H]]
type Mix = struct{ A F; B H; C L[H]; D G[F] }
type Q *struct{ A Mix; B Q; C []Q }
type QS = L[Q]`, `
type Forest []Rows
type Rows = []Forest
type M = map[string]Forest
type PF *struct{ A Rows; B PF; C M; D *PF }
type G[T any] []T
type GR = G[Rows]
type Tree2 []G[Rows]
type Arr = [2]Tree2
type PArr *[2]PArr2
type PArr2 = struct{ X PArr; Y Arr; Z []Rows }
type MM map[string]*MM
type MMA = map[string]MM
type Tagged[T any] struct{ V any ` + "`tstype:\"ReadonlyArray<T>\"`" + ` }
type Holder []Tagged[struct{ Next Holder; Note any ` + "`tstype:\"string\"`" + ` }]`} {
		pkg := graphTypes(t, source)
		metas := aliasMetas(pkg)
		var names []string
		alone := make(map[string]Type)
		for _, name := range pkg.Scope().Names() {
			declared := pkg.Scope().Lookup(name).Type()
			if generic, ok := declared.(genericOwner); ok && generic.TypeParams().Len() > 0 && generic.TypeArgs().Len() == 0 {
				continue
			}
			mapper := NewMapper(metas)
			alone[name] = mapper.Resolve(mapper.Tree(declared))
			names = append(names, name)
		}
		random := rand.New(rand.NewPCG(1, uint64(len(names))))
		var declarations []TypeDef
		for range 40 {
			order := slices.Clone(names)
			random.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
			mapper := NewMapper(metas)
			trees := make(map[string]Type)
			for _, name := range order {
				trees[name] = mapper.Tree(pkg.Scope().Lookup(name).Type())
			}
			defs := mapper.Defs()
			for _, name := range order {
				mapper.Tree(pkg.Scope().Lookup(name).Type())
				if got := mapper.Resolve(trees[name]); !reflect.DeepEqual(got, alone[name]) {
					t.Errorf("mapped in the order %v, %s is %s, and alone %s", order, name, diveTree(got), diveTree(alone[name]))
				}
			}
			if again := mapper.Defs(); !reflect.DeepEqual(again, defs) {
				t.Errorf("mapped in the order %v, the declarations change when their types are mapped again", order)
			}
			if declarations == nil {
				declarations = defs
			} else if !reflect.DeepEqual(defs, declarations) {
				t.Errorf("the declarations depend on the order %v", order)
			}
		}
	}
}

// diveTree writes a resolved tree with the children dive validates, so a
// reference shows how far it is expanded.
func diveTree(t Type) string {
	var name string
	switch n := Validated(t).(type) {
	case Ref:
		name = n.Name
	case Array:
		name = "[]"
	case Record:
		name = "map"
	case Object:
		name = "struct"
	case Prim:
		name = n.Name
	}
	info := Info(t)
	var children []string
	for _, child := range []Type{info.Key, info.Element} {
		if child != nil {
			children = append(children, diveTree(child))
		}
	}
	if info.Inline != nil {
		for _, f := range info.Inline.Fields {
			children = append(children, diveTree(f.Tree))
		}
	}
	if len(children) == 0 {
		return name
	}
	return name + "(" + strings.Join(children, " ") + ")"
}

// Every Go type cycle passes through a named type. A cycle through an
// anonymous struct passes no struct definition that could stop it, so the
// named type itself must be recognised instead of being expanded again.
func TestRecursionThroughAnonymousStructsTerminates(t *testing.T) {
	for _, tc := range []struct {
		name, source, root, def, alias, field string
	}{
		{"slice", "type Menu []struct { Label string `json:\"label\"`; Children Menu `json:\"children\"` }", "Menu", "Menu", "{ label: string; children: Menu }[]", "children"},
		{"map", "type Tree map[string]struct { Kids Tree `json:\"kids\"` }", "Tree", "Tree", "Record<string, { kids: Tree }>", "kids"},
		{"pointer elements", "type Chain []*struct { Next Chain `json:\"next\"` }", "Chain", "Chain", "{ next: Chain }[]", "next"},
		// Schemas use the concrete instance, whose own name stops its body.
		{"generic", "type List[T any] []struct { Value T `json:\"value\"`; Next List[T] `json:\"next\"` }; type Input struct { List List[int8] `json:\"list\"` }", "Input", "List", "{ value: number; next: List<number> }[]", "next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapper := NewMapper(nil)
			mapper.Tree(graphTypes(t, tc.source).Scope().Lookup(tc.root).Type())
			var def TypeDef
			for _, candidate := range mapper.Defs() {
				if candidate.Name != tc.def {
					continue
				}
				def = candidate
				if len(candidate.Specializations) == 1 {
					def = candidate.Specializations[0]
				}
			}
			if Print(def.Alias) != tc.alias {
				t.Fatalf("recursive definition = %#v, want alias %s", def, tc.alias)
			}
			field := inlineField(t, Info(def.Alias).Element, tc.field)
			if !strings.HasPrefix(Print(field.Tree), tc.def) || field.Go().Element != nil || field.Go().Inline != nil {
				t.Fatalf("recursive field was expanded past its named reference: %#v", field)
			}
		})
	}
}

// An alias of an anonymous struct is written out where a field holds it, and
// its cycles pass through a defined pointer. The reference behind the
// pointer names the alias's schema. Writing the struct out there too would
// write the whole cycle again at every field that leads back to it, so an
// alias that holds the one below twice would square the text of each level.
func TestDefinedPointerNamesTheAliasItPointsTo(t *testing.T) {
	source := func(depth int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "type P *A%d\ntype A0 = struct{ Next P; V int }\n", depth)
		for i := 1; i <= depth; i++ {
			fmt.Fprintf(&b, "type A%d = struct{ X, Y A%d }\n", i, i-1)
		}
		return b.String()
	}
	written := func(depth int) (top string, size int) {
		pkg := graphTypes(t, source(depth))
		mapper := NewMapper(aliasMetas(pkg))
		mapper.Tree(pkg.Scope().Lookup(fmt.Sprintf("A%d", depth)).Type())
		for _, def := range mapper.Defs() {
			expanded := diveTree(def.Alias)
			size += len(expanded)
			if def.Name == fmt.Sprintf("A%d", depth) {
				top = expanded
			}
		}
		return top, size
	}
	if got, _ := written(1); got != "struct(A0(P number) A0(P number))" {
		t.Fatalf("A1 expands to %s, want its fields to name P", got)
	}
	// Each level holds the one below twice.
	const shallow, deep, limit = 3, 7, 3
	_, before := written(shallow)
	for depth := shallow + 1; depth <= deep; depth++ {
		_, after := written(depth)
		if after > limit*before {
			t.Fatalf("the declarations expand to %d characters at depth %d and %d at depth %d: more than %d times as many", before, depth-1, after, depth, limit)
		}
		before = after
	}
}

// A defined pointer that leads back to itself is declared, as a recursive
// slice is. Any other is written out where it stands.
func TestRecursivePointersAreDeclared(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want         []string
	}{
		{"struct", "type Link *struct { Next Link `json:\"next\"` }; type Input struct { Link Link `json:\"link\"` }",
			[]string{"Input { link?: Link }", "Link { next?: Link }"}},
		{"beside its user", "type P *struct { Next P; Meta Meta }; type Meta struct { Owner P }; type Input struct { P P }",
			[]string{"Input { P?: P }", "Meta { Owner?: P }", "P { Next?: P; Meta: Meta }"}},
		{"map", "type Node *map[string]struct { Kids Node }; type Input struct { Node Node }",
			[]string{"Input { Node?: Node }", "Node Record<string, { Kids?: Node }>"}},
		{"through an alias", "type Item = struct { Next Ref }; type Ref *struct { Item Item }; type Input struct { Ref Ref }",
			[]string{"Input { Ref?: Ref }", "Ref { Item: { Next?: Ref } }"}},
		{"through a type argument", "type Box[T any] struct { V T }; type U *struct { Box Box[U] }; type Input struct { U U }",
			[]string{"Box { V: T }", "Input { U?: U }", "U { Box: Box<U> }"}},
		{"mutual", "type Q *struct { R R }; type R *struct { Q Q }; type Input struct { Q Q }",
			[]string{"Input { Q?: Q }", "Q { R?: R }", "R { Q?: Q }"}},
		{"through a declared type", "type List []struct { Next Ptr }; type Ptr *struct { List List }; type Input struct { P Ptr }",
			[]string{"Input { P?: { List: List } }", "List { Next?: { List: List } }[]"}},
		{"nowhere", "type P *P; type Input struct { P P }", []string{"Input { P?: unknown }"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapper := NewMapper(nil)
			mapper.Tree(graphTypes(t, tc.source).Scope().Lookup("Input").Type())
			var got []string
			for _, d := range mapper.Defs() {
				body := Type(Object{Fields: d.Fields})
				if d.Kind == TypeDefAlias {
					body = d.Alias
				}
				got = append(got, d.Name+" "+Print(body))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("declarations = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRecursiveGenericPointerIsDeclared(t *testing.T) {
	pkg := graphTypes(t, "type Link[T any] *struct { Value T; Next Link[T] }; type Input struct { Link Link[int8] }")
	mapper := NewMapper(nil)
	mapper.Tree(pkg.Scope().Lookup("Input").Type())
	defs := mapper.Defs()
	if len(defs) != 2 || Print(defs[0].Fields[0].Tree) != "Link<number>" || Print(defs[1].Alias) != "{ Value: T; Next?: Link<T> }" || len(defs[1].Specializations) != 1 {
		t.Fatalf("recursive generic pointer = %#v", defs)
	}
	fields := Info(defs[1].Specializations[0].Alias).Inline.Fields
	if !defs[0].Fields[0].Go().IsPointer || fields[0].Go().GoKind != "int8" || fields[1].Go().Inline != nil {
		t.Fatalf("pointer lost concrete metadata or expanded its recursive reference: %+v", fields)
	}
}

func inlineField(t *testing.T, element Type, name string) Field {
	t.Helper()
	if element == nil || Info(element).Inline == nil {
		t.Fatalf("element %#v has no anonymous metadata", element)
	}
	for _, f := range Info(element).Inline.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("anonymous object %#v has no field %s", Info(element).Inline, name)
	return Field{}
}

// Each parameter carries the TypeScript constraint its Go constraint needs.
// An unrestricted parameter is constrained only where the declaration uses
// it as a map key, directly or through an instantiation.
func TestTypeParamBounds(t *testing.T) {
	pkg := graphTypes(t, `
type Ints interface{ ~int8 | ~int64 }
type Named string
type Text[K ~string, V any] map[K]V
type Numbers[K Ints, V any] map[K]V
type Mixed[K ~string | Ints] []K
type Exact[K string] map[K]bool
type Flags[K ~bool] map[K]bool
type Keyed[K comparable, V any] map[K]V
type Nested[K comparable] struct {
	Inner Keyed[K, int]
	Next  *Nested[K]
}
type Listed[T comparable] []T
type Wide[T ~string | ~[]byte] map[string]T
type Both[K interface{ comparable; ~string | ~int }] map[K]int
type Second[A comparable, B comparable] struct{ Pairs []Keyed[B, A] }
`)
	tests := []struct {
		name string
		want []string
	}{
		{"Text", []string{"string", ""}},
		{"Numbers", []string{"number", ""}},
		{"Mixed", []string{"string | number"}},
		{"Exact", []string{"string"}},
		{"Flags", []string{"boolean"}},
		{"Keyed", []string{"string | number", ""}},
		{"Nested", []string{"string | number"}},
		{"Listed", []string{""}},
		{"Wide", []string{""}},
		{"Both", []string{"string | number"}},
		{"Second", []string{"", "string | number"}},
	}
	for _, tt := range tests {
		named := pkg.Scope().Lookup(tt.name).Type().(*types.Named)
		if got := printBounds(typeParamBounds(named.TypeParams(), named.Underlying())); !slices.Equal(got, tt.want) {
			t.Errorf("%s bounds = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// The mapper records the bounds on generic declarations, for both struct and
// alias kinds, while instantiations carry none.
func TestMapperRecordsTypeParamBounds(t *testing.T) {
	pkg := graphTypes(t, `
type Dict[K ~string, V any] map[K]V
type Box[K comparable] struct {
	Items Dict[string, K]
	Index map[K]int
}
type Input struct {
	D Dict[string, int]
	B Box[int]
}
`)
	mapper := NewMapper(nil)
	mapper.Tree(pkg.Scope().Lookup("Input").Type())
	want := map[string][]string{"Dict": {"string", ""}, "Box": {"string | number"}}
	for _, def := range mapper.Defs() {
		if len(def.TypeParams) == 0 {
			if printBounds(def.Bounds) != nil {
				t.Errorf("%s: instantiation carries bounds %q", def.Name, printBounds(def.Bounds))
			}
			continue
		}
		if bounds, ok := want[def.Name]; !ok {
			t.Errorf("unexpected generic declaration %s", def.Name)
		} else if !slices.Equal(printBounds(def.Bounds), bounds) {
			t.Errorf("%s bounds = %q, want %q", def.Name, printBounds(def.Bounds), bounds)
		}
		delete(want, def.Name)
	}
	if len(want) > 0 {
		t.Fatalf("generic declarations missing from defs: %v", want)
	}
}

// A generic type over a basic type cannot use its type parameters: its
// declaration keeps them, so references with arguments resolve, and every
// instantiation validates with the one schema of the declaration.
func TestGenericBasicTypesShareTheirDeclaration(t *testing.T) {
	pkg := graphTypes(t, `
type Queued struct{}
type Exit struct{}
type Kind[P any] string
const (
	KindQueued Kind[Queued] = "queued"
	KindExit   Kind[Exit]   = "exit"
)
type ID[T any] string
type Input struct {
	Kind Kind[Queued]
	Exit Kind[Exit]
	ID   ID[Queued]
}`)
	kind := TypeID(pkg.Scope().Lookup("Kind"))
	id := TypeID(pkg.Scope().Lookup("ID"))
	mapper := NewMapper(map[string]TypeMeta{
		kind: {ConstValues: []string{`"queued"`, `"exit"`}},
		id:   {IsAlias: true},
	})
	input := pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct)
	for i, want := range []struct{ ts, zod string }{
		{"Kind<Queued>", "Kind"},
		{"Kind<Exit>", "Kind"},
		{"ID<Queued>", "ID"},
	} {
		field := input.Field(i).Type()
		if ts, zod := Print(mapper.Resolve(mapper.Tree(field))), PrintZod(mapper.Resolve(mapper.Tree(field))); ts != want.ts || zod != want.zod {
			t.Errorf("%s converts to %q and %q for Zod, want %q and %q", input.Field(i).Name(), ts, zod, want.ts, want.zod)
		}
	}
	for _, def := range mapper.Defs() {
		switch def.Name {
		case "Kind", "ID":
			if !slices.Equal(def.TypeParams, []string{map[string]string{"Kind": "P", "ID": "T"}[def.Name]}) {
				t.Errorf("%s declares type parameters %v", def.Name, def.TypeParams)
			}
			if len(def.Specializations) != 0 {
				t.Errorf("%s has specializations %v; its instantiations share its schema", def.Name, def.Specializations)
			}
		}
	}
}

type graphBox[T any] struct{ Value T }

type (
	graphBase struct{ ID int }
	GraphBase struct{ ID int }
	graphName = graphBase
)

func TestInstanceIDsMatchReflection(t *testing.T) {
	pkg := graphTypes(t, `
        type graphBox[T any] struct{Value T}
        type Alias = []byte
        type Input struct{
            A graphBox[any]
            B graphBox[interface{}]
            C graphBox[Alias]
            D graphBox[[]uint8]
            E graphBox[int8]
            F graphBox[int16]
            G graphBox[map[string]*[2]rune]
            H graphBox[struct{X bool; Y []byte}]
            I graphBox[func(a int, b ...string) (bool, error)]
            J graphBox[interface{ F(a ...int) bool }]
            K graphBox[chan int]
            L graphBox[chan<- string]
            M graphBox[<-chan []byte]
            N graphBox[chan (<-chan int)]
            O graphBox[struct{ graphBase }]
            P graphBox[struct{ *GraphBase; N int }]
            Q graphBox[struct{ graphName }]
            R graphBox[struct{ graphBox[int8] }]
            S graphBox[func()]
            T graphBox[struct{}]
        }
        type graphBase struct{ ID int }
        type GraphBase struct{ ID int }
        type graphName = graphBase
    `)
	want := []reflect.Type{
		reflect.TypeFor[graphBox[any]](), reflect.TypeFor[graphBox[[]byte]](),
		reflect.TypeFor[graphBox[int8]](), reflect.TypeFor[graphBox[int16]](),
		reflect.TypeFor[graphBox[map[string]*[2]rune]](), reflect.TypeFor[graphBox[struct {
			X bool
			Y []byte
		}]](),
		reflect.TypeFor[graphBox[func(int, ...string) (bool, error)]](),
		reflect.TypeFor[graphBox[interface{ F(...int) bool }]](),
		reflect.TypeFor[graphBox[chan int]](), reflect.TypeFor[graphBox[chan<- string]](),
		reflect.TypeFor[graphBox[<-chan []byte]](), reflect.TypeFor[graphBox[chan (<-chan int)]](),
		reflect.TypeFor[graphBox[struct{ graphBase }]](),
		reflect.TypeFor[graphBox[struct {
			*GraphBase
			N int
		}]](),
		reflect.TypeFor[graphBox[struct{ graphName }]](),
		reflect.TypeFor[graphBox[struct{ graphBox[int8] }]](),
		reflect.TypeFor[graphBox[func()]](), reflect.TypeFor[graphBox[struct{}]](),
	}
	m := NewMapper(nil)
	m.Tree(pkg.Scope().Lookup("Input").Type())
	names := make(map[string]string)
	for _, d := range m.Defs() {
		for _, instance := range d.Specializations {
			names[instance.ID] = instance.Name
		}
	}
	if len(names) != len(want) {
		t.Errorf("got %d distinct specializations, want %d", len(names), len(want))
	}
	own := reflect.TypeFor[graphBase]().PkgPath() + "."
	for _, typ := range want {
		id := pkg.Path() + "." + strings.ReplaceAll(typ.Name(), own, pkg.Path()+".")
		if names[id] != specializationName("graphBox", id) {
			t.Errorf("missing specialization for %s", id)
		}
	}
}

func TestNamedPointerField(t *testing.T) {
	pkg := graphTypes(t, "type Leaf struct { Name string }; type PT *Leaf; type Input struct { Value PT }")
	m := NewMapper(nil)
	m.Tree(pkg.Scope().Lookup("Input").Type())
	f := m.Defs()[0].Fields[0]
	if !f.Go().IsPointer || !f.Optional || f.Go().GoKind != "struct" || Print(f.Tree) != "Leaf" {
		t.Errorf("named pointer lost its target: %+v", f)
	}
}
func printBounds(bounds []Type) []string {
	if len(bounds) == 0 {
		return nil
	}
	prints := make([]string, len(bounds))
	for i, b := range bounds {
		if b != nil {
			prints[i] = Print(b)
		}
	}
	return prints
}

func TestSubstitute(t *testing.T) {
	pkg := graphTypes(t, `
type User struct{ Name string }
type Page[T any] struct{ Items []T }
type Event[P any] = struct{ Payload any "tstype:\"P\"" }
type T0 = User
func generic[T, V any](
	plain User, param T, list []*T, array [2]T, pairs map[string]T, events chan T, call func(T) (V, error),
	page Page[Page[T]], event []Event[T], record struct{ A T; B V }, alias T0,
	tagged struct{ A T; Old any "tstype:\"T | null\"" }, nested []struct{ A T; B struct{ Old any "tstype:\"T\"" } },
	other struct{ A T; Old any "tstype:\"P\"" }, getter interface{ Get() T },
) {
	type Local struct{ Value T }
	type Named = struct{ Value T }
	var _ Local
	var _ Named
}
`)
	fn := pkg.Scope().Lookup("generic").(*types.Func)
	params := fn.Signature().TypeParams()
	args := map[*types.TypeParam]types.Type{
		params.At(0): pkg.Scope().Lookup("User").Type(),
		params.At(1): types.Typ[types.Int],
	}
	written := make(map[string]types.Type)
	for param := range fn.Signature().Params().Variables() {
		written[param.Name()] = param.Type()
	}
	for scope := range fn.Scope().Children() {
		for _, name := range scope.Names() {
			written[name] = scope.Lookup(name).Type()
		}
	}
	for _, name := range fn.Scope().Names() {
		if obj, ok := fn.Scope().Lookup(name).(*types.TypeName); ok && obj.Name() != "T" && obj.Name() != "V" {
			written[name] = obj.Type()
		}
	}
	for name, want := range map[string]string{
		"plain": "", "param": "User", "list": "[]*User", "array": "[2]User", "pairs": "map[string]User", "events": "chan User",
		"call": "func(User) (int, error)", "page": "Page[Page[User]]", "event": "[]Event[User]", "record": "struct{A User; B int}",
		"alias": "", "tagged": "", "nested": "", "other": `struct{A User; Old any "tstype:\"P\""}`, "Local": "", "Named": "", "getter": "",
	} {
		if written[name] == nil {
			t.Errorf("no type %s", name)
			continue
		}
		got, changed := Substitute(written[name], args)
		if spelled := types.TypeString(got, func(*types.Package) string { return "" }); changed != (want != "") || changed && spelled != want {
			t.Errorf("Substitute(%s) = %s, %t, want %q", name, spelled, changed, want)
		}
		if !changed && got != written[name] {
			t.Errorf("Substitute(%s) is another type", name)
		}
	}
}

func TestBindTags(t *testing.T) {
	const source = `
type Event[P any] = struct{ Payload any "tstype:\"P\"" }
type Page[T any] = struct{ Items any "tstype:\"T[]\""; Changes []Event[string] }
type Box[T any] struct{ Value T }
type Held[T any] = struct{ Now T; Old any "tstype:\"T\"" }
type Phantom[T, V any] = struct{ Now T; Old any "tstype:\"V\"" }
type ID = string
type Plain = struct{ Payload any "tstype:\"P\"" }
type PlainPage = struct{ Items any "tstype:\"T[]\""; Changes []Event[string] }
`
	for _, tt := range []struct{ a, b, want string }{
		{"ID", "string", "ID"},
		{"Plain", "Event[int]", "Event[int]"},
		{"Event[int]", "Plain", "Event[int]"},
		{"Event[int]", "Event[string]", "Event[int]"},
		{"[]Plain", "[]Event[int]", "[]Event[int]"},
		{"*Box[Plain]", "*Box[Event[int]]", "*Box[Event[int]]"},
		{"map[ID]Plain", "map[string]Event[int]", "map[ID]Event[int]"},
		{"PlainPage", "Page[int]", "Page[int]"},
		{"Held[Plain]", "Held[Event[int]]", "Held[Event[int]]"},
		{"Phantom[Plain, int]", "Phantom[Event[int], string]", "Phantom[Event[int], int]"},
		{"struct{ A Event[int]; B Plain; C ID }", "struct{ A Plain; B Event[string]; C string }", "struct{A Event[int]; B Event[string]; C ID}"},
	} {
		pkg := graphTypes(t, source+"var a "+tt.a+"\nvar b "+tt.b)
		a, b := pkg.Scope().Lookup("a").Type(), pkg.Scope().Lookup("b").Type()
		got := BindTags(a, b)
		if spelled := types.TypeString(got, func(*types.Package) string { return "" }); spelled != tt.want || !types.Identical(got, a) {
			t.Errorf("BindTags(%s, %s) = %s, want %s", tt.a, tt.b, spelled, tt.want)
		}
	}
}

func TestBindTagsReadsAliasesOnce(t *testing.T) {
	const depth = 60
	source := "type Event[P any] = struct{ V any \"tstype:\\\"P\\\"\" }\n"
	source += "type A0 = struct{ W Event[string] }\ntype B0 = struct{ W struct{ V any \"tstype:\\\"P\\\"\" } }\n"
	for i := range depth {
		source += fmt.Sprintf("type A%[1]d = struct{ X, Y A%[2]d }\ntype B%[1]d = struct{ X, Y B%[2]d }\n", i+1, i)
	}
	scope := graphTypes(t, source).Scope()
	a, b := scope.Lookup(fmt.Sprint("A", depth)).Type(), scope.Lookup(fmt.Sprint("B", depth)).Type()
	done := make(chan bool, 1)
	go func() { done <- BindTags(b, a) != b }()
	select {
	case bound := <-done:
		if !bound {
			t.Error("the tag has no argument")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the types are read without end")
	}
}
