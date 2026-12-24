package typemap

import (
	"fmt"
	"go/types"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// declaredIn returns the type that the function of pkg declares as name.
func declaredIn(pkg *types.Package, function, name string) types.Type {
	return pkg.Scope().Lookup(function).(*types.Func).Scope().Lookup(name).Type()
}

// A tag holds an argument that is an instance of a generic alias by its
// identity. Two that stand for different types must not share one.
func TestAliasInstancesAreToldApart(t *testing.T) {
	pkg := graphTypes(t, `
		type Event[P, E any] = struct{ Payload any `+"`tstype:\"P\"`"+`; Of E }
		type List[Q any] = struct{ Items any `+"`tstype:\"Q[]\"`"+` }
		type Row struct{ Number int }
		type Rows struct{ Of List[Event[bool, *Row]] }
		type Texts[P ~string] = struct{ Of List[Event[P, *Row]] }
		type Counts[P ~int] = struct{ Of List[Event[P, *Row]]; Count int }
		type Box[T any] struct{ Value T }
		type Boxes struct{ Texts Box[Texts[string]]; Counts Box[Counts[int]] }
		func first() {
			type Row struct{ Text string }
			type Rows struct{ Of List[Event[bool, *Row]] }
		}
		func second() {
			type Row struct{ Flag bool }
			type Rows struct{ Of List[Event[bool, *Row]] }
		}
	`)
	m := NewMapper(aliasMetas(pkg))
	for _, input := range []types.Type{
		pkg.Scope().Lookup("Rows").Type(), declaredIn(pkg, "first", "Rows"), declaredIn(pkg, "second", "Rows"), pkg.Scope().Lookup("Boxes").Type(),
	} {
		m.Tree(input)
	}
	var got []string
	for _, def := range m.Defs() {
		for _, instance := range def.Expansions {
			got = append(got, Print(instance.Zod))
		}
	}
	slices.Sort(got)
	want := []string{
		"{ Payload: P; Of?: Row }", // in the declarations of Texts and Counts
		"{ Payload: boolean; Of?: Row }",
		"{ Payload: boolean; Of?: Row2 }",
		"{ Payload: boolean; Of?: Row3 }",
		"{ Payload: number; Of?: Row }", // in Box, for whatever Counts allows
		"{ Payload: string; Of?: Row }",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the tags have the arguments\n%q, want\n%q", got, want)
	}
}

// Other files import the names of types and schemas. Those of types that
// functions declare follow the source, so that they do not change with the
// procedure that comes first, or when somebody adds a function at the end.
func TestTypesOfFunctionsAreNumberedInSourceOrder(t *testing.T) {
	const generic = "type Page[T any] struct{ Items []T }\n"
	source := func(first, last int) string {
		var functions strings.Builder
		for i := first; i <= last; i++ {
			fmt.Fprintf(&functions, "func f%d() { type Row struct{ F%d int }; type Rows struct{ Page Page[Row] } }\n", i, i)
		}
		return functions.String()
	}
	// names returns those of the type Row of each function and of the schema of a
	// page of them.
	names := func(pkg *types.Package, functions int) []string {
		m := NewMapper(nil)
		pages := make([]Type, functions)
		for _, i := range rand.Perm(functions) {
			rows := declaredIn(pkg, fmt.Sprintf("f%d", i+1), "Rows").Underlying().(*types.Struct)
			pages[i] = m.Tree(rows.Field(0).Type())
		}
		if row := pkg.Scope().Lookup("Row"); row != nil {
			m.Tree(row.Type())
		}
		names := make([]string, functions)
		for i, page := range pages {
			page := m.Resolve(page).(Ref)
			names[i] = Print(page.Args[0]) + " " + page.Zod.(Ref).Name
		}
		return names
	}
	want := names(graphTypes(t, generic+source(1, 5), source(6, 12)), 12)
	for i, name := range want {
		row, id := "Row", "example.com/graph.Page[example.com/graph.Row]"
		if i > 0 {
			row, id = fmt.Sprintf("Row%d", i+1), fmt.Sprintf("%s\u00b7%d", id, i+1)
		}
		if schema := specializationName("Page", id); name != row+" "+schema {
			t.Errorf("the names of type %d are %s, want %s %s", i+1, name, row, schema)
		}
	}
	// Go has one name for all of them.
	m := NewMapper(nil)
	m.Tree(declaredIn(graphTypes(t, generic+source(1, 1)), "f1", "Rows"))
	for _, def := range m.Defs() {
		if def.Name == "Row" && def.GoName != "example.com/graph.Row" || def.Name == "Page" && def.Specializations[0].GoName != "example.com/graph.Page[example.com/graph.Row]" {
			t.Errorf("the Go name of %s is %s", def.Name, def.GoName)
		}
	}
	// What no procedure needs does not count, and only moves the others.
	more := graphTypes(t, generic+"func unused() { type Row int }\n"+source(1, 5), source(6, 13))
	for range 5 {
		if got := names(more, 13); !slices.Equal(got[:12], want) {
			t.Fatalf("a function at the end changes the names\n%q to\n%q", want, got)
		}
	}
	if got := names(graphTypes(t, "type Row struct{}\n"+generic+source(1, 2)), 2); !strings.HasPrefix(got[0], "Row2 ") || !strings.HasPrefix(got[1], "Row3 ") {
		t.Errorf("the types of functions take the name of that of the package: %q", got)
	}
}

// Files that import a schema break when its name changes. Only a literal pins the
// digest in the name of an instance.
func TestSchemaNamesOfInstancesStay(t *testing.T) {
	pkg := graphTypes(t, `
type Row struct{ N int }
type Page[T any] struct{ Items []T }
type Pair[K, V any] struct{ Key K; Value V }
var rows struct{ Page Page[Row] }
var pairs struct{ Page Pair[int8, map[string]*Row] }
func first() { type Draft struct{ A int }; type Drafts struct{ Page Page[Draft] } }
func second() { type Draft struct{ B int }; type Drafts struct{ Page Page[Draft] } }
func third() { type Level int; type Levels struct{ Level Level } }
func fourth() { type Level int; type Levels struct{ Page Page[Level] } }`)
	m := NewMapper(nil)
	m.Tree(declaredIn(pkg, "third", "Levels")) // No page holds this Level, so it does not count.
	var pages []Type
	for _, holder := range []types.Type{
		pkg.Scope().Lookup("rows").Type(), pkg.Scope().Lookup("pairs").Type(), declaredIn(pkg, "first", "Drafts"), declaredIn(pkg, "second", "Drafts"), declaredIn(pkg, "fourth", "Levels"),
	} {
		pages = append(pages, m.Tree(holder.Underlying().(*types.Struct).Field(0).Type()))
	}
	for i, want := range []string{"Page_12a9681af31f95c6", "Pair_a9b7cd8ea99a2aee", "Page_5b217261c219b229", "Page_30d616670f91b196", "Page_53e777747306cb25"} {
		if got := m.Resolve(pages[i]).(Ref).Zod.(Ref).Name; got != want {
			t.Errorf("the schema of %s is %s, want %s", Print(m.Resolve(pages[i])), got, want)
		}
	}
}

// validator compares two slices, two maps or two bools with gtfield by the length
// of what reflection calls their types.
func TestTypeStringMatchesReflection(t *testing.T) {
	pkg := graphTypes(t, `
type graphBox[T any] struct{ Value T }
type graphBase struct{ ID int }
type graphName = graphBase
type List struct {
	A []any
	B []byte
	C map[string]graphName
	D [2]graphBox[graphBase]
	E []graphBox[struct{ id graphBox[int] }]
	F []struct{ X int "json:\"x\""; y []rune }
	G []struct{ graphBase; *graphName }
	H bool
	I []func(a int, b ...string) error
	J []graphBase
}`)
	list := reflect.TypeFor[struct {
		A []any
		B []byte
		C map[string]graphName
		D [2]graphBox[graphBase]
		E []graphBox[struct{ id graphBox[int] }]
		F []struct {
			X int `json:"x"`
			y []rune
		}
		G []struct {
			graphBase
			*graphName
		}
		H bool
		I []func(a int, b ...string) error
		J []graphBase
	}]()
	own := strings.NewReplacer(list.Field(9).Type.Elem().PkgPath()+".", "example.com/graph.", "typemap.", "graph.")
	fields := pkg.Scope().Lookup("List").Type().Underlying().(*types.Struct)
	for i := range list.NumField() {
		if got, want := TypeString(fields.Field(i).Type()), own.Replace(list.Field(i).Type.String()); got != want {
			t.Errorf("the type is %q, and reflection has %q", got, want)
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
