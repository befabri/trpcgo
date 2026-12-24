// Package localtypes has types of one name in a package and in its functions.
package localtypes

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Input struct{ Flag bool }

type Status string

const Open Status = "open"

type Page[T, S any] struct {
	Items  []T
	Status S
}

type Keyed[T any] = struct {
	Key   string
	Value T
}

// List has a tag that names its argument. The client has an instance of Keyed
// written out there if a pointer makes its field optional.
type List[T any] struct {
	Items []T `tstype:"ReadonlyArray<T>"`
}

// Pair has a tag that names both of its arguments.
type Pair[A, B any] = struct {
	Both any `tstype:"[A, B]"`
}

func First(r *trpcgo.Router) {
	type Input struct{ ID int }
	type Row struct{ Number int }
	type Status string
	trpcgo.MustQuery(r, "first", func(context.Context, Input) (Page[Row, Status], error) { return Page[Row, Status]{}, nil })
	trpcgo.MustVoidQuery(r, "firstRows", func(context.Context) (List[Keyed[*Row]], error) { return List[Keyed[*Row]]{}, nil })
}

func Second(r *trpcgo.Router) {
	type Input struct{ Name string }
	type Row struct{ Text string }
	type Status string
	trpcgo.MustQuery(r, "second", func(context.Context, Input) (Page[Row, Status], error) { return Page[Row, Status]{}, nil })
	trpcgo.MustVoidQuery(r, "secondRows", func(context.Context) (List[Keyed[*Row]], error) { return List[Keyed[*Row]]{}, nil })
}

func Nested(r *trpcgo.Router) {
	type Row struct{ Outer bool }
	type Outer struct{ Row Row }
	{
		type Row struct{ Inner bool }
		type Inner struct{ Row Row }
		trpcgo.MustVoidQuery(r, "nested", func(context.Context) (Pair[Outer, Inner], error) { return Pair[Outer, Inner]{}, nil })
	}
}

func Outside(r *trpcgo.Router) {
	trpcgo.MustQuery(r, "outside", func(context.Context, Input) (Page[Input, Status], error) { return Page[Input, Status]{}, nil })
}
