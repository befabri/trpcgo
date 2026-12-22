package inputs

import "github.com/befabri/trpcgo/internal/conformance/judge"

// Go validates a struct that JSON leaves out as its zero value. The types of
// this file ask when its rules run then, and when they do not.

func init() {
	none, empty, other := `{}`, `{"f":{}}`, `{"n":1}`
	add(
		judge.Of[SkippedInput](none, empty, other), judge.Of[SkippedPointerInput](none, empty), judge.Of[SkippedListInput](none, `{"f":[{}]}`),
		judge.Of[UncheckedEmbedInput](none, empty, other, `{"f":{"a":"x"}}`),
	)
}

// Needs has a rule that its zero value breaks.
type Needs struct {
	A string `json:"a,omitempty" validate:"required"`
}

// SkippedInput: the validator does not look at a field tagged "-".
type SkippedInput struct {
	F Needs `json:"f,omitzero" validate:"-"`
	N int   `json:"n,omitempty"`
}

type SkippedPointerInput struct {
	F *Needs `json:"f,omitempty" validate:"-"`
}

type SkippedListInput struct {
	F []Needs `json:"f,omitempty" validate:"-"`
}

type SkipsEmbed struct {
	Needs `validate:"-"`
	X     int `json:"x,omitempty"`
}

type StructOnlyEmbed struct {
	Needs `validate:"structonly"`
	Y     int `json:"y,omitempty"`
}

type UncheckedEmbedInput struct {
	F SkipsEmbed      `json:"f,omitzero"`
	G StructOnlyEmbed `json:"g,omitzero"`
	N int             `json:"n,omitempty"`
}
