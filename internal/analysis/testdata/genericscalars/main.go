// Package genericscalars declares generic types over basic types, whose type
// parameters only document intent, and types named after the helpers the
// Zod module declares for each definition.
package genericscalars

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Queued struct {
	Position int `json:"position"`
}

type Exit struct {
	Code int `json:"code"`
}

// Kind names a message; P is its payload.
type Kind[P any] string

const (
	KindQueued Kind[Queued] = "queued"
	KindExit   Kind[Exit]   = "exit"
)

// ID identifies a value of type T.
type ID[T any] string

// Level is a numeric generic type with a constant.
type Level[T any] int

const LevelLow Level[Queued] = 1

// Ref refers to a T through its ID, so its TypeScript declaration uses T.
type Ref[T any] struct {
	ID ID[T] `json:"id"`
}

// Tagged never uses T.
type Tagged[T any] struct {
	Name string `json:"name"`
}

// Value and Issues share their names with fixed Zod helpers, $goWireValue
// and $goWireIssues.
type Value string

const ValueOn Value = "on"

type Issues struct {
	Count int `json:"count" validate:"min=0"`
}

// trpcgoIssue shares its name with the $trpcgoIssue runtime helper. The
// helper is a value and the recursive type's shape is a type, so both exist.
type trpcgoIssue struct {
	Email string       `json:"email" validate:"email"`
	Next  *trpcgoIssue `json:"next,omitempty"`
}

type Input struct {
	Kind   Kind[Queued]        `json:"kind"`
	Exit   Kind[Exit]          `json:"exit" validate:"oneof=exit"`
	ID     ID[Queued]          `json:"id" validate:"required"`
	Level  Level[Queued]       `json:"level"`
	Kinds  []Kind[Queued]      `json:"kinds"`
	ByKind map[Kind[Exit]]bool `json:"by_kind"`
	Ref    Ref[Exit]           `json:"ref"`
	Tagged Tagged[Exit]        `json:"tagged"`
	Value  Value               `json:"value"`
	Issues [2]Issues           `json:"issues" validate:"dive"`
	Issue  trpcgoIssue         `json:"issue"`
}

func Register(r *trpcgo.Router) {
	trpcgo.Mutation(r, "save", func(_ context.Context, in Input) (Kind[Queued], error) { return KindQueued, nil })
}
