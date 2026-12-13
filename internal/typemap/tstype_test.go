package typemap

import (
	"reflect"
	"testing"
)

func TestPrinterWritesTypeScript(t *testing.T) {
	text, number, null := Prim{Name: "string"}, Prim{Name: "number"}, Prim{Name: "null"}
	user := Ref{ID: "example.com/app.User"}
	names := Printer{Name: func(ref Ref) string { return ref.ID[len("example.com/app."):] }}
	for want, tree := range map[string]Type{
		`string`:                          text,
		`"active"`:                        Lit{Value: `"active"`},
		`T`:                               Param{Name: "T"},
		`User`:                            user,
		`Page<User, T[]>`:                 Ref{ID: "example.com/app.Page", Args: []Type{user, Array{Elem: Param{Name: "T"}}}},
		`User[][]`:                        Array{Elem: Array{Elem: user}},
		`Record<string, User>`:            Record{Key: text, Value: user},
		`Partial<Record<User, number>>`:   Record{Key: user, Value: number, Partial: true},
		`User | null`:                     Union{Members: []Type{user, null}},
		`(User | null)[]`:                 Array{Elem: Union{Members: []Type{user, null}}},
		`Record<string, (User | null)[]>`: Record{Key: text, Value: Array{Elem: Union{Members: []Type{user, null}}}},
		// The names in a tstype are not resolved.
		`Array<User> /* mine */`: Opaque{Source: `Array<User> /* mine */`},
		`{ [K in keyof number[]]: boolean }`: Opaque{
			Source: `{ [K in keyof T[]]: boolean }`, Arguments: map[string]Type{"T": number},
		},
		`{ [K in keyof U]: boolean }`: Opaque{
			Source: `{ [K in keyof T]: boolean }`, Arguments: map[string]Type{"T": Param{Name: "U"}},
		},
		// A conditional type distributes over the argument of the
		// parameter it tests, and tests any longer type as a whole.
		`([boolean] extends [infer $T extends boolean] ? ($T extends true ? 1 : 2) : never)`: Opaque{
			Source: `T extends true ? 1 : 2`, Arguments: map[string]Type{"T": Prim{Name: "boolean"}},
		},
		`([boolean] extends [infer $T extends boolean] ? ({ a: ($T) extends true ? $T : never }) : never)`: Opaque{
			Source: `{ a: (T) extends true ? T : never }`, Arguments: map[string]Type{"T": Prim{Name: "boolean"}},
		},
		`U extends true ? 1 : 2`: Opaque{
			Source: `T extends true ? 1 : 2`, Arguments: map[string]Type{"T": Param{Name: "U"}},
		},
		`boolean[] extends true ? 1 : 2`: Opaque{
			Source: `T[] extends true ? 1 : 2`, Arguments: map[string]Type{"T": Prim{Name: "boolean"}},
		},
		`string extends boolean ? 1 : 2`: Opaque{
			Source: `string extends T ? 1 : 2`, Arguments: map[string]Type{"T": Prim{Name: "boolean"}},
		},
		`string | boolean extends true ? 1 : 2`: Opaque{
			Source: `string | T extends true ? 1 : 2`, Arguments: map[string]Type{"T": Prim{Name: "boolean"}},
		},
		`<A extends boolean>(a: A) => A`: Opaque{
			Source: `<A extends T>(a: A) => A`, Arguments: map[string]Type{"T": Prim{Name: "boolean"}},
		},
		`Record<string, never>`: Object{},
		`{ id: string; readonly "content-type"?: User[]; meta: { n: number } }`: Object{Fields: []Field{
			{Name: "id", Tree: text},
			{Name: "content-type", Tree: Array{Elem: user}, Readonly: true, Optional: true},
			{Name: "meta", Tree: Object{Fields: []Field{{Name: "n", Tree: number}}}},
		}},
		`Page<User>`:          Extend{Base: Ref{ID: "example.com/app.Page", Args: []Type{user}}},
		`Partial<Page<User>>`: Extend{Base: Ref{ID: "example.com/app.Page", Args: []Type{user}}, Partial: true},
	} {
		if got := names.Print(tree); got != want {
			t.Errorf("%#v prints %s, want %s", tree, got, want)
		}
	}
	if got := (Printer{}).Print(Array{Elem: Ref{ID: "User"}}); got != "User[]" {
		t.Errorf("printed %s, want User[]", got)
	}
}

// A type argument is public: it prints as TypeScript and carries no second
// copy of what the schema of its reference already holds. A schema still
// looks through a tstype tag in it to the type the tag replaces.
func TestPublicKeepsWhatATagReplaces(t *testing.T) {
	item := Ref{
		ID: "Item", Go: &GoInfo{GoKind: "slice", Element: Prim{Name: "number"}}, Zod: Ref{ID: "Item[int]"},
		Args: []Type{Prim{Name: "number", Go: &GoInfo{GoKind: "int"}}},
	}
	tree := Object{Go: &GoInfo{GoKind: "struct"}, Fields: []Field{
		{Name: "value", Tree: Opaque{Source: "string", Actual: Param{Name: "T", Go: &GoInfo{GoKind: "unknown"}}}},
		{Name: "items", Tree: Record{Key: Prim{Name: "string", Go: &GoInfo{GoKind: "string"}}, Value: Array{Elem: item, Go: &GoInfo{GoKind: "slice"}}, Go: &GoInfo{GoKind: "map"}}},
	}}
	want := Object{Fields: []Field{
		{Name: "value", Tree: Opaque{Source: "string", Actual: Param{Name: "T"}}},
		{Name: "items", Tree: Record{Key: Prim{Name: "string"}, Value: Array{Elem: Ref{ID: "Item", Args: []Type{Prim{Name: "number"}}}}}},
	}}
	if got := Public(tree); !reflect.DeepEqual(got, want) {
		t.Errorf("public type is %#v, want %#v", got, want)
	}
	// The mapper shares the tree it took the public form of.
	if Info(tree.Fields[0].Tree).GoKind != "unknown" || Info(item.Args[0]).GoKind != "int" {
		t.Errorf("Public changed the tree it was given: %#v", tree)
	}
}
