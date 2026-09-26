// Package reservednames declares Go types named after TypeScript keywords,
// built-in types and the names generated files declare themselves.
package reservednames

import (
	"context"

	"github.com/befabri/trpcgo"
)

// Record is named after TypeScript's Record, which maps generate to.
type Record struct {
	ID     string            `json:"id" validate:"required"`
	Labels map[string]string `json:"labels"`
	Seen   map[Level]bool    `json:"seen"`
	Kind   class             `json:"kind"`
	Meta   object            `json:"meta"`
	Errors []Error           `json:"errors" validate:"dive"`
	Ranks  map[int]string    `json:"ranks"`
	Slots  [2]int            `json:"slots" validate:"omitempty,dive,min=1"`
}

// Error is named after the built-in Error.
type Error struct {
	Message string `json:"message" validate:"min=1"`
}

// Partial is named after TypeScript's Partial, which const-keyed maps use.
type Partial struct {
	Records map[string]Record `json:"records"`
}

// Level keys a map, which generates Partial<Record<Level, boolean>>.
type Level string

const (
	LevelLow  Level = "low"
	LevelHigh Level = "high"
)

type class string

const (
	classPlain  class = "plain"
	classSecret class = "secret"
)

type object struct {
	Depth int `json:"depth"`
}

// GoWire is recursive, so the Zod module declares its shape type $GoWire,
// which is also the name of a helper type the Record's fixed array uses.
type GoWire struct {
	Next *GoWire `json:"next,omitempty"`
}

// AppRouter is named after the router type the generated file declares.
type AppRouter struct {
	Name string `json:"name"`
}

func Register(r *trpcgo.Router) {
	trpcgo.Mutation(r, "record.save", func(_ context.Context, in Record) (Partial, error) {
		return Partial{Records: map[string]Record{in.ID: in}}, nil
	})
	trpcgo.Query(r, "wire.inspect", func(_ context.Context, in GoWire) (AppRouter, error) {
		return AppRouter{Name: "wire"}, nil
	})
}
