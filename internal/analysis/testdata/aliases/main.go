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

// Name is the type that only a registration names, and Label only a parser.
type (
	Name  = string
	Label = string
)

type Named struct {
	Name  any `json:"name" tstype:"Name"`
	Label any `json:"label" tstype:"Label"`
}

// Event has a parameter that only its tag names, and none of the Go type.
type Event[T any] = struct {
	Data any `json:"data" tstype:"T"`
}

// Page has another parameter than the event in it.
type Page[T any] = struct {
	Items   any             `json:"items" tstype:"T[]"`
	Changes []Event[string] `json:"changes"`
}

// Raw is Event without an argument, so no client type can be written for it.
type Raw = struct {
	Data any `json:"data" tstype:"T"`
}

type Phantom[T any] = string

// Key is the type that only a parser among other options names.
type Key = string

type Keyed struct {
	Key any `json:"key" tstype:"Key"`
}

type Code = string

type Coded struct {
	Code any `json:"code" tstype:"Code"`
}

// Slot is a name that only the second call of normalize has.
type Slot = string

type Slotted struct {
	Slot any `json:"slot" tstype:"Slot"`
}

func normalize[T ~string](r *trpcgo.Router) {
	slot(r, trpcgo.OutputParser(func(v string) (T, error) { return T(v), nil }))
}

func slot(r *trpcgo.Router, option trpcgo.ProcedureOption) {
	trpcgo.MustQuery(r, "slot", func(context.Context, Slotted) (string, error) { return "", nil }, option)
}

func setup[T any](r *trpcgo.Router) {
	trpcgo.MustQuery[Code, Phantom[T]](r, "phantom", func(context.Context, string) (string, error) { return "", nil })
}

func name(context.Context, string) (Named, error) { return Named{}, nil }
func label(Named) (Label, error)                  { return "", nil }
func text(Named) (string, error)                  { return "", nil }

func byID(context.Context, ID) (Item, error)       { return Item{}, nil }
func byText(context.Context, string) (Item, error) { return Item{}, nil }
func bySlug(context.Context, Slug) (Row, error)    { return Row{}, nil }

func Register(r *trpcgo.Router, dev bool) {
	trpcgo.MustQuery[string](r, "explicit", byID)
	trpcgo.MustQuery[Name](r, "named", name)
	trpcgo.MustVoidQuery[Event[string]](r, "event", func(context.Context) (struct {
		Data any `json:"data" tstype:"T"`
	}, error) {
		return Event[string]{}, nil
	})
	trpcgo.MustVoidQuery[struct {
		Data any `json:"data" tstype:"T"`
	}](r, "handled", func(context.Context) (Event[string], error) { return Event[string]{}, nil })
	trpcgo.MustVoidQuery[[]Event[string]](r, "events", func(context.Context) ([]struct {
		Data any `json:"data" tstype:"T"`
	}, error) {
		return nil, nil
	})
	trpcgo.MustVoidQuery[Page[int]](r, "page", func(context.Context) (struct {
		Items   any             `json:"items" tstype:"T[]"`
		Changes []Event[string] `json:"changes"`
	}, error) {
		return Page[int]{}, nil
	})
	trpcgo.MustVoidQuery[Event[int]](r, "raw", func(context.Context) (Raw, error) { return Raw{}, nil })
	options := []trpcgo.ProcedureOption{trpcgo.OutputParser(func(key string) (Key, error) { return key, nil })}
	trpcgo.MustQuery(r, "keyed", func(context.Context, Keyed) (string, error) { return "", nil }, options...)
	setup[int](r)
	normalize[string](trpcgo.NewRouter())
	normalize[Slot](r)
	trpcgo.MustVoidQuery(r, "coded", func(context.Context) (Coded, error) { return Coded{}, nil })
	parser := trpcgo.OutputParser(text)
	if dev {
		parser = trpcgo.OutputParser(label)
	}
	trpcgo.MustQuery(r, "label", name, parser)
	if dev {
		trpcgo.MustQuery(r, "twice", byText)
	} else {
		trpcgo.MustQuery(r, "twice", bySlug)
	}
}
