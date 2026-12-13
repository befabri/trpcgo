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

// Inline never uses T either: the property named T is a string.
type Inline[T any] struct {
	Inner struct {
		T string `json:"T"`
	} `json:"inner"`
}

// Hidden declares a string where its schema takes a T.
type Hidden[T any] struct {
	Value T `json:"value" tstype:"string"`
}

// HiddenInline, HiddenItems, HiddenByKey and HiddenPointer do the same a
// level down, in an anonymous struct.
type HiddenInline[T any] struct {
	Inner struct {
		Value T `json:"value" tstype:"string"`
	} `json:"inner"`
}

type HiddenItems[T any] struct {
	Items []struct {
		Value T `json:"value" tstype:"string"`
	} `json:"items"`
}

type HiddenByKey[T any] struct {
	ByKey map[string]struct {
		Value T `json:"value" tstype:"string"`
	} `json:"by_key"`
}

type HiddenPointer[T any] struct {
	Inner *struct {
		Value T `json:"value" tstype:"string"`
	} `json:"inner"`
}

// HiddenArgument does it in the argument of another generic type.
type HiddenArgument[T any] struct {
	Boxed Tagged[struct {
		Value T `json:"value" tstype:"string"`
	}] `json:"boxed"`
}

// HiddenOmitted holds its T in a field the argument's schema would omit. The
// argument still decides which schema of Tagged the field takes.
type HiddenOmitted[T any] struct {
	Boxed Tagged[struct {
		Value T `json:"value" zod_omit:"true"`
	}] `json:"boxed" tstype:"string"`
}

// Dropped leaves its T field out of the declaration and of the schema.
type Dropped[T any] struct {
	Name  string `json:"name"`
	Value T      `json:"value" tstype:"-"`
}

// ReadOnly never uses T: its read-only property named T is a string.
type ReadOnly[T any] struct {
	Inner struct {
		T string `json:"T" tstype:",readonly"`
	} `json:"inner"`
}

// Value shares its name with a fixed Zod helper, $goWireValue.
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
