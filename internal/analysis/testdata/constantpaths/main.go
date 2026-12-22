// Package constantpaths registers procedures whose paths are constants and
// whose handlers have types spelled in every way the compiler takes.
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

type (
	Handler      func(context.Context, Input) (Item, error)
	HandlerAlias = func(context.Context, Input) (Item, error)
	Stream       = <-chan Item
	InputAlias   = Input
	ItemAlias    = Item
)

const prefix = "item."

func get(ctx context.Context, in Input) (Item, error) { return Item{}, nil }
func watch(ctx context.Context) (Stream, error)       { return nil, nil }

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

func getAlias(context.Context, InputAlias) (ItemAlias, error)        { return Item{}, nil }
func watchAlias(context.Context) (<-chan ItemAlias, error)           { return nil, nil }
func generic[I, O any](ctx context.Context, in I) (out O, err error) { return out, nil }

func Handlers(r *trpcgo.Router, named Handler, alias HandlerAlias) {
	trpcgo.MustQuery(r, "handler.named", named)
	trpcgo.MustQuery(r, "handler.alias", alias)
	trpcgo.MustQuery[Input, Item](r, "handler.nil", nil)
	trpcgo.MustVoidSubscribe(r, "handler.stream", watch)
	(trpcgo.MustQuery[Input, Item])(r, "handler.parenthesized", get)
	trpcgo.MustQuery[Input](r, "handler.explicit", getAlias)
	trpcgo.MustVoidSubscribe[Item](r, "handler.explicitStream", watchAlias)
	trpcgo.MustQuery(r, "handler.generic", generic[InputAlias, Item])
	trpcgo.MustQuery[InputAlias, Item](r, "handler.inferred", generic)
}
