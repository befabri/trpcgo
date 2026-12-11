package codegen

import (
	"reflect"
	"testing"

	"github.com/befabri/trpcgo/internal/typemap"
)

// The parser tells a type parameter, a literal and a record from a
// reference.
func TestTypeParserReadsRenderedTypes(t *testing.T) {
	text, number, null := typemap.Prim{Name: "string"}, typemap.Prim{Name: "number"}, typemap.Prim{Name: "null"}
	user, param := typemap.Ref{ID: "User"}, typemap.Param{Name: "T"}
	parser := typeParser{params: []string{"T"}}
	for source, want := range map[string]typemap.Type{
		`string`:                        text,
		`"a|b"`:                         typemap.Lit{Value: `"a|b"`},
		`-1.5`:                          typemap.Lit{Value: `-1.5`},
		`true`:                          typemap.Lit{Value: `true`},
		`T`:                             param,
		`Categoría`:                     typemap.Ref{ID: "Categoría"},
		`Page<User, T[]>`:               typemap.Ref{ID: "Page", Args: []typemap.Type{user, typemap.Array{Elem: param}}},
		`Record<string, User>`:          typemap.Record{Key: text, Value: user},
		`Partial<Record<User, number>>`: typemap.Record{Key: user, Value: number, Partial: true},
		`Record<string, never>`:         typemap.Object{},
		`(User | null)[]`:               typemap.Array{Elem: typemap.Union{Members: []typemap.Type{user, null}}},
		`"a" | "b"`:                     typemap.Union{Members: []typemap.Type{typemap.Lit{Value: `"a"`}, typemap.Lit{Value: `"b"`}}},
		`{ id: string; readonly "content-type"?: User[] }`: typemap.Object{Fields: []typemap.Field{
			{Name: "id", Type: "string", Tree: text},
			{Name: "content-type", Type: "User[]", Tree: typemap.Array{Elem: user}, Readonly: true, Optional: true},
		}},
	} {
		if got := parser.parse(source); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: read as %#v, want %#v", source, got, want)
		}
	}
	if got, want := parser.extend("Partial<Page<User>>"), (typemap.Extend{Base: typemap.Ref{ID: "Page", Args: []typemap.Type{user}}, Partial: true}); !reflect.DeepEqual(got, want) {
		t.Errorf("extends read as %#v, want %#v", got, want)
	}
}

// Text the generator does not render is kept whole, since the printer could
// not restore the spacing or the parentheses of a part.
func TestTypeParserKeepsOtherTextAsWritten(t *testing.T) {
	for _, source := range []string{
		`(at: Date) => Array<string>`,
		`T extends User ? T[] : never`,
		`Date /* local time */`,
		`Record<string,unknown>`,
		`(User)[]`,
		`Array<() => void>`,
		`{ [K in 'a' | 'b']?: User }`,
		`{ load(): User }`,
		`User|null`,
		`"open`,
		``,
	} {
		if got := (typeParser{}).parse(source); got != (typemap.Opaque{Source: source}) {
			t.Errorf("%s: read as %#v, want it kept as written", source, got)
		}
	}
	// An anonymous struct keeps the tstype of a field and reads the rest.
	object, _ := (typeParser{}).parse(`{ at: Date /* local time */; by: User }`).(typemap.Object)
	if len(object.Fields) != 2 || object.Fields[0].Tree != (typemap.Opaque{Source: "Date /* local time */"}) || !reflect.DeepEqual(object.Fields[1].Tree, typemap.Ref{ID: "User"}) {
		t.Errorf("anonymous struct read as %#v", object)
	}
	// A tagged field is kept as written even when its text would parse.
	tagged := typemap.Field{Name: "tags", Type: "Record<string, User>", TypeOverride: true}
	if got := (typeParser{}).field(tagged); got != (typemap.Opaque{Source: tagged.Type}) {
		t.Errorf("tagged field read as %#v", got)
	}
}
