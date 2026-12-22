// Package constantpaths registers procedures whose paths are constants of every
// kind.
package constantpaths

import (
	"context"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis/testdata/constantpaths/names"
)

type Input struct {
	ID string `json:"id"`
}

type Item struct {
	Name string `json:"name"`
}

const prefix = "item."

func get(ctx context.Context, in Input) (Item, error) { return Item{}, nil }

func Paths(r *trpcgo.Router) {
	const local = prefix + "local"
	trpcgo.MustQuery(r, local, get)
	trpcgo.MustQuery(r, prefix+"joined", get)
	trpcgo.MustQuery(r, names.Imported, get)
	trpcgo.MustQuery(r, string(names.Typed), get)
	trpcgo.MustQuery(r, ("item.parenthesized"), get)
	trpcgo.MustQuery(r, "item.esc\x61ped", get)
	trpcgo.MustQuery(r, `item.raw`, get)
}
