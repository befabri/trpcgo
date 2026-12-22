package inputs

import (
	"encoding/json"

	"github.com/befabri/trpcgo/internal/conformance/judge"
	"github.com/google/uuid"
)

// Go validates a struct that JSON leaves out as its zero value. The types of
// this file ask when its rules run then, and when they do not.

func init() {
	none, empty, other := `{}`, `{"f":{}}`, `{"n":1}`
	id := `{"f":{"id":"f47ac10b-58cc-4372-a567-0e02b2c3d479"}}`
	add(
		judge.Of[AbsentInput](none, empty, other), judge.Of[AbsentAliasInput](none, empty, other), judge.Of[AbsentNestedAliasInput](none, empty),
		judge.Of[SkippedInput](none, empty, other), judge.Of[SkippedPointerInput](none, empty), judge.Of[SkippedListInput](none, `{"f":[{}]}`),
		judge.Of[OmittedEmbedInput](none, other), judge.Of[UncheckedEmbedInput](none, empty, other, `{"f":{"a":"x"}}`),
		judge.Of[NumberPairInput](none, empty, other), judge.Of[PeriodInput](none, empty, other),
		judge.Of[RequiredPlainInput](none, empty), judge.Of[RequiredFirstInput](none, empty),
		judge.Of[AbsentReferenceInput](none, id), judge.Of[AbsentUUIDInput](none, `{"id":"f47ac10b-58cc-4372-a567-0e02b2c3d479"}`), judge.Of[AbsentAppendableInput](none),
		judge.Of[OmittedNumbersInput](none, empty, `{"f":{"n":0}}`, `{"f":{"r":null}}`, `{"f":{"a":"x"}}`),
		judge.Of[ConstantRulesInput](none, empty), judge.Of[AbsentInPointerInput](none, empty, `{"f":{"g":{}}}`),
		judge.Of[FormInput](none, `{"address":{}}`, `{"address":{"street":"","email":""}}`, `{"address":{"street":"a"}}`),
		judge.Of[HiddenZerosInput](none, empty, other), judge.Of[AbsentArraysInput](none, empty), judge.Of[PaddedNumbersInput](none, `{"numbers":[]}`),
		judge.Of[ElementsInput](none, `{"p":[{"s":"a"}]}`, `{"p":[{"s":"a","id":"f47ac10b-58cc-4372-a567-0e02b2c3d479"}]}`),
		judge.Of[RulesFirstInput](none, `{"sized":null}`, `{"sized":[0,0],"distinct":null}`, `{"sized":[0,0],"least":[0,0]}`, `{"sized":[0,1]}`), judge.Of[NilUnderDiveInput](none, `{"f":{}}`),
		judge.Of[OmittedUUIDInput](none, `{"f":{"id":"00000000-0000-0000-0000-000000000000","ok":false}}`),
		judge.Of[RingInput](`{"e":[{}]}`, `{"e":[{"e":[]}]}`, `{"e":[]}`, `{"e":[{"e":[{}]}]}`),
	)
}

// Needs has a rule that its zero value breaks.
type Needs struct {
	A string `json:"a,omitempty" validate:"required"`
}

type NeedsAlias = Needs

type NeedsAliasAlias = NeedsAlias

type Free struct {
	A string `json:"a,omitempty"`
}

type AbsentInput struct {
	F Needs `json:"f,omitzero"`
	N int   `json:"n,omitempty"`
}

type AbsentAliasInput struct {
	F NeedsAlias `json:"f,omitzero"`
	N int        `json:"n,omitempty"`
}

type HoldsAlias struct {
	Inner NeedsAliasAlias `json:"inner,omitzero"`
}

type AbsentNestedAliasInput struct {
	F HoldsAlias `json:"f,omitzero"`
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

type OmitsEmbed struct {
	Needs `validate:"omitempty"`
	X     int `json:"x,omitempty"`
}

type OmittedEmbedInput struct {
	F OmitsEmbed `json:"f,omitzero"`
	N int        `json:"n,omitempty"`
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

type NumberPair struct {
	A json.Number `json:"a,omitempty"`
	B json.Number `json:"b,omitempty" validate:"omitempty,nefield=A"`
}

type NumberPairInput struct {
	F NumberPair `json:"f,omitzero"`
	N int        `json:"n,omitempty"`
}

type Period struct {
	From Free `json:"from,omitzero"`
	To   Free `json:"to,omitzero" validate:"omitempty,nefield=From"`
}

type PeriodInput struct {
	F Period `json:"f,omitzero"`
	N int    `json:"n,omitempty"`
}

// RequiredPlainInput: required on a struct counts after another rule.
type RequiredPlainInput struct {
	F Free `json:"f,omitzero" validate:"omitnil,required"`
}

type RequiredFirstInput struct {
	F Needs `json:"f,omitzero" validate:"required"`
}

type Reference struct {
	ID uuid.UUID `json:"id" validate:"required"`
}

type AbsentReferenceInput struct {
	F Reference `json:"f,omitzero"`
}

type AbsentUUIDInput struct {
	ID uuid.UUID `json:"id,omitzero" validate:"required"`
}

// AbsentAppendableInput: Color is a struct, so its first required is ignored.
type AbsentAppendableInput struct {
	Color Color `json:"color,omitzero" validate:"required"`
}

type Numbers struct {
	A string          `json:"a,omitempty" validate:"required"`
	N json.Number     `json:"n,omitempty"`
	R json.RawMessage `json:"r,omitempty"`
}

type OmittedNumbersInput struct {
	F Numbers `json:"f,omitzero" validate:"omitempty"`
}

// ConstantRules compares what every value of its type decides alike.
type ConstantRules struct {
	A    [2]int   `json:"a,omitempty"`
	B    [2]int   `json:"b,omitempty" validate:"eqfield=A"`
	C    bool     `json:"c,omitempty"`
	D    bool     `json:"d,omitempty" validate:"gtefield=C"`
	E, G []string `json:"-"`
}

type ConstantRulesInput struct {
	F ConstantRules `json:"f,omitzero"`
}

type HoldsNeeds struct {
	G Needs `json:"g,omitzero"`
	H int   `json:"h,omitempty"`
}

type AbsentInPointerInput struct {
	F *HoldsNeeds `json:"f,omitempty"`
}

type FormAddress struct {
	Street string `json:"street" validate:"required"`
	Email  string `json:"email" validate:"required,email"`
}

type FormInput struct {
	Address FormAddress `json:"address" validate:"omitempty"`
}

// RingInput: no dive leads into the elements.
type RingInput struct {
	E []RingInput `json:"e,omitempty" validate:"min=1"`
}

type Flagged struct {
	ID uuid.UUID `json:"id"`
	Ok bool      `json:"ok" validate:"required"`
}

// OmittedUUIDInput: Go skips the rules of a struct that is all zero, and only
// the method of the UUID knows how its zero is written.
type OmittedUUIDInput struct {
	F Flagged `json:"f,omitzero" validate:"omitempty"`
}

// Parts holds values whose zero JSON does not show.
type Parts struct {
	N  json.Number     `json:"n,omitempty"`
	R  json.RawMessage `json:"r,omitempty"`
	ID uuid.UUID       `json:"id,omitzero"`
}

type HiddenZeros struct {
	A Parts `json:"a,omitzero"`
	B Parts `json:"b,omitzero" validate:"omitempty,nefield=A"`
}

type HiddenZerosInput struct {
	F HiddenZeros `json:"f,omitzero"`
	N int         `json:"n,omitempty"`
}

type Counted struct {
	N json.Number `json:"n,omitempty" validate:"omitempty,min=3"`
}

// PaddedNumbersInput: no number is written as the zero json.Number that Go adds
// to a short array.
type PaddedNumbersInput struct {
	Numbers [1]json.Number `json:"numbers,omitzero" validate:"dive,omitempty,len=3"`
	Counted [1]Counted     `json:"counted,omitzero" validate:"dive"`
}

type Arrays struct {
	Sized  [2]int   `json:"sized,omitzero" validate:"len=2,dive,min=0"`
	Needed [1]Needs `json:"needed,omitzero" validate:"omitempty,dive"`
	Free   [1]Needs `json:"free,omitzero"`
}

type AbsentArraysInput struct {
	F Arrays `json:"f,omitzero"`
}

type Element struct {
	S  string    `json:"s"`
	ID uuid.UUID `json:"id,omitzero"`
}

// ElementsInput: an element that has no ID stays without one.
type ElementsInput struct {
	P [2]Element `json:"p,omitzero"`
}

// RulesFirstInput has rules that run before the omission, on a zero value too.
type RulesFirstInput struct {
	Sized    [2]int `json:"sized" validate:"len=2,omitempty,dive,min=1"`
	Least    [2]int `json:"least,omitzero" validate:"min=2,omitzero,dive,gt=0"`
	Distinct [2]int `json:"distinct,omitzero" validate:"omitempty,unique"`
}

type NilsUnderDive struct {
	A [2]*[]int `json:"a,omitzero" validate:"dive,dive,min=1"`
}

// NilUnderDiveInput: dive fails on a nil pointer.
type NilUnderDiveInput struct {
	F NilsUnderDive `json:"f,omitzero"`
}
