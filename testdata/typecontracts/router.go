// Package typecontracts defines the Go API exercised by the compiler tests.
// Both static analysis and runtime reflection must preserve its client contract.
package typecontracts

import (
	"context"
	"encoding/json"

	"github.com/befabri/trpcgo"
)

type CreateUserInput struct {
	Name       string   `json:"name" validate:"required,min=1"`
	Email      string   `json:"email" validate:"required,email"`
	Nickname   string   `json:"nickname,omitempty"`
	Labels     []string `json:"labels" validate:"omitempty,dive,min=1"`
	InternalID string   `json:"internalId,omitempty" zod_omit:"true"`
	Audit      *Audit   `json:"audit,omitempty" zod_omit:"true"`
}

// Audit is reachable only through a zod_omit field, so schemas declare its
// type without validating it.
type Audit struct {
	Author string `json:"author" validate:"required"`
}

type GetUserInput struct {
	ID string `json:"id"`
}

type User struct {
	ID          string  `json:"id" tstype:",readonly"`
	Name        string  `json:"name"`
	Email       string  `json:"email"`
	Nickname    *string `json:"nickname,omitempty"`
	Payload     any     `json:"payload"`
	Children    []User  `json:"children"`
	SecretToken string  `json:"-"`
}

// MemberID has no constants, so a map keyed by it holds any key, while one
// keyed by Shade, which has constants, is typed by them and sparse. So is one
// whose keys a rule chooses.
type MemberID string

type Shade string

const (
	ShadeLight Shade = "light"
	ShadeDark  Shade = "dark"
)

type Team struct {
	Name    string             `json:"name"`
	Members map[MemberID]*Team `json:"members"`
	Shades  map[Shade]*Team    `json:"shades"`
	Roles   map[string]*Team   `json:"roles" validate:"dive,keys,oneof=lead deputy,endkeys"`
}

// Palette holds Shade in fields its schema leaves unchecked. They keep the
// type the client has, with the constants of Shade.
type Palette struct {
	Name    string        `json:"name" validate:"required"`
	Primary Shade         `json:"primary,omitempty" zod_omit:"true"`
	Weights map[Shade]int `json:"weights,omitempty" zod_omit:"true"`
}

// Label is generic over a basic type, so every instantiation is a string.
type Label[T any] string

// Overrides replaces the TypeScript type of fields the schemas leave
// unchecked. Each keeps the type its tag gives it, and Reviewer names a type
// the generated files declare. In Lookup and Signer, Audit is a name of the
// tag's own, and in Chain it is the type a conditional type tests.
type Overrides struct {
	Tags     []string        `json:"tags,omitempty" tstype:"Array<string>" zod_omit:"true"`
	Frozen   []string        `json:"frozen,omitempty" tstype:"Readonly<string[]>" zod_omit:"true"`
	At       string          `json:"at,omitempty" tstype:"Date" zod_omit:"true"`
	Callback string          `json:"callback,omitempty" tstype:"{ cb: () => void; name: string }" zod_omit:"true"`
	Reviewer json.RawMessage `json:"reviewer,omitempty" tstype:"Audit | null" zod_omit:"true"`
	Note     string          `json:"note,omitempty" tstype:"Audit // set by the importer" zod_omit:"true"`
	Lookup   string          `json:"lookup,omitempty" tstype:"{ [Audit in 'a' | 'b']?: Audit }" zod_omit:"true"`
	Signer   string          `json:"signer,omitempty" tstype:"{ Audit(): Audit; sign<Audit>(by: Audit): Audit }" zod_omit:"true"`
	Chain    string          `json:"chain,omitempty" tstype:"'author' extends keyof Audit ? (Audit | null)[] : never" zod_omit:"true"`
	Kind     Label[Audit]    `json:"kind"`
	Details  struct {
		When    string `json:"when,omitempty" tstype:"Date // local time" zod_omit:"true"`
		Notify  string `json:"notify,omitempty" tstype:"(at: Date) => Array<string>" zod_omit:"true"`
		Version string `json:"content-version" tstype:",readonly"`
		Checked string `json:"checked" tstype:"'a;b' | 'c:d'"`
	} `json:"details"`
	Modes []struct {
		Mode string `json:"mode" tstype:"'a' | 'b'"`
	} `json:"modes"`
	Spans Spans `json:"spans"`
}

// Spans is a slice of anonymous structs whose key holds a bar.
type Spans []struct {
	Span string `json:"a|b"`
}

type Item struct {
	Tags []string `json:"tags"`
}

type Pair[T any] struct {
	Values [2]T `json:"values"`
}

// Lookup is a generic alias, so Lookup[Pair[Item]] and map[string]Pair[Item]
// are one Go type and must be one TypeScript type.
type Lookup[T any] = map[string]T

type LookupInput struct {
	Aliased Lookup[Pair[Item]]    `json:"aliased"`
	Direct  map[string]Pair[Item] `json:"direct"`
}

// A fixed array of labels holds strings. Only a pointer to a label has
// a nil zero value, even through a chain of aliases.
type ItemLabel = Label[Item]
type ShelfLabel = ItemLabel

// Both aliases stand for anonymous structs. An array of either includes
// the nulls of its zero elements, while a field outside the array does not.
type Row = struct {
	Tags []string `json:"tags"`
}

type Frame[T any] = struct {
	Items []T `json:"items"`
}

// A generic type is written as TypeScript instantiates its declaration only
// where that is the type Go's JSON has. A slice of T travels as base64 text
// at T = byte, the string option quotes a number, and a pointer argument
// makes its field optional. Both byte and int are number in TypeScript.
type Payload[T any] struct {
	Data []T `json:"data"`
}

type PayloadAlias[T any] = struct {
	Data  []T  `json:"data"`
	Check [2]T `json:"check"`
}

type Quoted[T any] struct {
	Value T `json:"value,string"`
}

type Holder[T any] struct {
	Value T `json:"value"`
}

type Wire struct {
	Bytes   Payload[byte]         `json:"bytes"`
	Numbers Payload[int]          `json:"numbers"`
	Alias   PayloadAlias[byte]    `json:"alias"`
	Plain   PayloadAlias[int]     `json:"plain"`
	Quoted  Quoted[int]           `json:"quoted"`
	Text    Quoted[string]        `json:"text"`
	Pointer Holder[*Item]         `json:"pointer"`
	Value   Holder[Item]          `json:"value"`
	Nested  Holder[Payload[byte]] `json:"nested"`
}

// WireValue is a value whose JSON has every one of those types.
func WireValue() Wire {
	return Wire{
		Bytes:   Payload[byte]{Data: []byte{1}},
		Numbers: Payload[int]{Data: []int{1}},
		Alias:   PayloadAlias[byte]{Data: []byte{1}, Check: [2]byte{2, 3}},
		Plain:   PayloadAlias[int]{Data: []int{1}, Check: [2]int{2, 3}},
		Quoted:  Quoted[int]{Value: 7},
		Text:    Quoted[string]{Value: "seven"},
		Pointer: Holder[*Item]{Value: &Item{Tags: []string{"a"}}},
		Value:   Holder[Item]{Value: Item{Tags: []string{"b"}}},
		Nested:  Holder[Payload[byte]]{Value: Payload[byte]{Data: []byte{4}}},
	}
}

type Shelf struct {
	Labels   [2]ItemLabel   `json:"labels"`
	Discount [2]*ShelfLabel `json:"discount"`
	Rows     [2]Row         `json:"rows"`
	Frames   [2]Frame[Item] `json:"frames"`
	Row      Row            `json:"row"`
}

func NewRouter(opts ...trpcgo.Option) *trpcgo.Router {
	r := trpcgo.NewRouter(opts...)
	trpcgo.MustMutation(r, "user.create", func(context.Context, CreateUserInput) (User, error) {
		return User{}, nil
	})
	trpcgo.MustQuery(r, "user.get", func(context.Context, GetUserInput) (User, error) {
		return User{}, nil
	})
	trpcgo.MustVoidQuery(r, "user.list", func(context.Context) ([]User, error) {
		return nil, nil
	})
	trpcgo.MustVoidSubscribe(r, "user.events", func(context.Context) (<-chan trpcgo.TrackedEvent[User], error) {
		return nil, nil
	})
	trpcgo.MustMutation(r, "team.save", func(context.Context, Team) (string, error) {
		return "", nil
	})
	trpcgo.MustMutation(r, "team.paint", func(context.Context, Palette) (string, error) {
		return "", nil
	})
	trpcgo.MustMutation(r, "overrides.save", func(context.Context, Overrides) (string, error) {
		return "", nil
	})
	trpcgo.MustVoidQuery(r, "overrides.modes", func(context.Context) ([]struct {
		Mode string `json:"mode" tstype:"'a' | 'b'"`
	}, error) {
		return nil, nil
	})
	trpcgo.MustVoidQuery(r, "overrides.spans", func(context.Context) (Spans, error) {
		return nil, nil
	})
	trpcgo.MustMutation(r, "lookup.save", func(context.Context, LookupInput) (string, error) {
		return "", nil
	})
	trpcgo.MustVoidQuery(r, "lookup.aliased", func(context.Context) (Lookup[Pair[Item]], error) {
		return nil, nil
	})
	trpcgo.MustMutation(r, "lookup.array", func(_ context.Context, items [2]Item) ([2]Item, error) {
		return items, nil
	})
	trpcgo.MustVoidQuery(r, "lookup.direct", func(context.Context) (map[string]Pair[Item], error) {
		return nil, nil
	})
	trpcgo.MustVoidQuery(r, "lookup.labels", func(context.Context) ([2]ItemLabel, error) {
		return [2]ItemLabel{}, nil
	})
	trpcgo.MustVoidQuery(r, "lookup.rows", func(context.Context) ([2]Row, error) {
		return [2]Row{}, nil
	})
	trpcgo.MustVoidQuery(r, "lookup.frames", func(context.Context) ([2]Frame[Item], error) {
		return [2]Frame[Item]{}, nil
	})
	trpcgo.MustMutation(r, "lookup.shelf", func(_ context.Context, shelf Shelf) (Shelf, error) {
		return shelf, nil
	})
	trpcgo.MustMutation(r, "wire.echo", func(_ context.Context, wire Wire) (Wire, error) {
		return wire, nil
	})
	// An anonymous struct holds the generic types of LookupInput, and two
	// instantiations TypeScript writes alike.
	trpcgo.MustVoidQuery(r, "lookup.wrapped", func(context.Context) (struct {
		Direct map[string]Pair[Item] `json:"direct"`
	}, error) {
		return struct {
			Direct map[string]Pair[Item] `json:"direct"`
		}{}, nil
	})
	trpcgo.MustMutation(r, "lookup.measure", func(context.Context, struct {
		Narrow Pair[int8]  `json:"narrow"`
		Wide   Pair[int16] `json:"wide"`
	}) (string, error) {
		return "", nil
	})
	return r
}
