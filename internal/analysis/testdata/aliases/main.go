// Package aliases registers procedures whose handlers name aliases that tags
// refer to and that nothing else mentions.
package aliases

import (
	"context"

	"github.com/befabri/trpcgo"
)

type (
	ID   = string
	Slug = string
	Row  = Item
)

type Item struct {
	Key  any `json:"key" tstype:"ID"`
	Slug any `json:"slug" tstype:"Slug"`
	Rows any `json:"rows" tstype:"Row[]"`
}

func byID(context.Context, ID) (Item, error)       { return Item{}, nil }
func byText(context.Context, string) (Item, error) { return Item{}, nil }
func bySlug(context.Context, Slug) (Row, error)    { return Row{}, nil }

func Register(r *trpcgo.Router, dev bool) {
	trpcgo.MustQuery[string](r, "explicit", byID)
	if dev {
		trpcgo.MustQuery(r, "twice", byText)
	} else {
		trpcgo.MustQuery(r, "twice", bySlug)
	}
}
