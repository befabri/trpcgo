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

func First(r *trpcgo.Router) {
	type Input struct{ ID int }
	type Row struct{ Number int }
	type Status string
	trpcgo.MustQuery(r, "first", func(context.Context, Input) (Page[Row, Status], error) { return Page[Row, Status]{}, nil })
}

func Second(r *trpcgo.Router) {
	type Input struct{ Name string }
	type Row struct{ Text string }
	type Status string
	trpcgo.MustQuery(r, "second", func(context.Context, Input) (Page[Row, Status], error) { return Page[Row, Status]{}, nil })
}

func Outside(r *trpcgo.Router) {
	trpcgo.MustQuery(r, "outside", func(context.Context, Input) (Page[Input, Status], error) { return Page[Input, Status]{}, nil })
}
