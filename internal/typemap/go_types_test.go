package typemap

import (
	"fmt"
	"go/types"
	"strings"
	"testing"
	"time"
)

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
