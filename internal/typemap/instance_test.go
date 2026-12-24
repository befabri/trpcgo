package typemap

import (
	"go/types"
	"slices"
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
