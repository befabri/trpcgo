package typemap

import (
	"go/types"
	"slices"
	"testing"
)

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
type Set[K comparable] struct {
	index map[K]int
	Seen  map[K]bool `+"`json:\"-\"`"+`
	Calls map[K]int `+"`tstype:\"-\"`"+`
	Items []K
}
type counts[K comparable] struct { ByKey map[K]int }
type Embeds[K comparable] struct { counts[K] }
type Table[K comparable, V any] struct {
	rows map[K]V
	Rows any `+"`tstype:\"Record<K, V>\"`"+`
}
type Tables[K comparable] struct {
	Table[K, int]
	Name string
}
type Holds[K comparable] struct{ Rows Table[K, int] }
type Hides[K comparable] struct {
	counts[K]
	ByKey int
}
type Extends[K comparable] struct {
	counts[K] `+"`tstype:\",extends\"`"+`
	Name string
}
type Func[K comparable] struct{ Calls func(map[K]int) `+"`json:\"-\"`"+` }
type Rows[K comparable, V any] = struct {
	rows map[K]V
	Rows any `+"`tstype:\"Record<K, V>\"`"+`
}
type HoldsAlias[A comparable, B comparable] struct{ Rows []Rows[B, A] }
type EmbedsAlias[K comparable] struct {
	Rows[K, int]
	Name string
}
type HidesBase[K comparable] struct {
	counts[K] `+"`tstype:\",extends\"`"+`
	ByKey int
}
type Loop[T comparable] struct {
	*Loop[T]
	Value T
}
type Author[T comparable] struct {
	Name T
	*Book[T]
}
type Book[T comparable] struct {
	Sold map[T]int
	*Author[T]
}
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
		{"Set", []string{""}},
		{"Embeds", []string{"string | number"}},
		{"Table", []string{"string | number", ""}},
		{"Tables", []string{"string | number"}},
		{"Holds", []string{"string | number"}},
		{"Hides", []string{""}},
		{"Extends", []string{"string | number"}},
		{"Func", []string{""}},
		{"HoldsAlias", []string{"", "string | number"}},
		{"EmbedsAlias", []string{"string | number"}},
		{"HidesBase", []string{""}},
		{"Loop", []string{""}},
		{"Author", []string{"string | number"}},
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
