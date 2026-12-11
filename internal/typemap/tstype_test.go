package typemap

import "testing"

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
		`Record<string, never>`:  Object{},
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
