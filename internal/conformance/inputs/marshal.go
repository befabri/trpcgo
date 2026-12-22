package inputs

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/conformance/judge"
	"github.com/google/uuid"
)

// The types of this file have one JSON form as a plain value and another one
// as a map key, in a list or behind a pointer.

func init() {
	judge.Samples(Pill(0), Pill(1))
	judge.Samples(Port(0), Port(80))
	judge.Samples(Stamp3("a"), Stamp3("abc"))
	judge.Samples(Token{"a"}, Token{""})
	judge.Samples(Mixed{"a"}, Mixed{""})
	add(
		judge.Of[PillInput](), judge.Of[PillKeysFirstInput](), judge.Of[PillAliasKeysInput](), judge.Of[PillSetInput](),
		judge.Of[ShadeInput](), judge.Of[ShadeSetInput](),
		judge.OneWay[PortInput](), judge.OneWay[PortKeysInput](),
		judge.Of[Stamp3Input](),
		judge.Of[TokenInput](), judge.Of[TokenPointersInput](),
		judge.Of[MixedInput](`{"list":["a"],"one":"a"}`), judge.Of[MixedFirstInput](`{"list":["a"],"one":"a"}`),
		judge.OneWay[UUIDPointerInput](),
	)
}

// Pill writes itself as JSON, and as a number where it is a map key.
type Pill int

const (
	Placebo Pill = iota
	Aspirin
)

func (p Pill) MarshalJSON() ([]byte, error) { return json.Marshal("pill" + strconv.Itoa(int(p))) }

func (p *Pill) UnmarshalJSON(data []byte) error {
	var text string
	if err := decode(data, &text); err != nil {
		return err
	}
	n, err := strconv.Atoi(strings.TrimPrefix(text, "pill"))
	*p = Pill(n)
	return err
}

type PillInput struct {
	Pill  Pill         `json:"pill"`
	Stock map[Pill]int `json:"stock"`
}

type PillKeysFirstInput struct {
	Stock map[Pill]int `json:"stock"`
	Pill  Pill         `json:"pill"`
	List  []Pill       `json:"list"`
}

type PillAlias = Pill

type PillAliasKeysInput struct {
	Stock map[PillAlias]int `json:"stock"`
}

type SetOf[K comparable] struct {
	Has  map[K]bool `json:"has"`
	List []K        `json:"list"`
}

type PillSetInput struct {
	Set   SetOf[Pill]   `json:"set"`
	Plain SetOf[string] `json:"plain"`
}

// Shade is Pill for a string.
type Shade string

const (
	Dark  Shade = "dark"
	Light Shade = "light"
)

func (s Shade) MarshalJSON() ([]byte, error)     { return json.Marshal(string(s)) }
func (s *Shade) UnmarshalJSON(data []byte) error { return decode(data, (*string)(s)) }

type ShadeInput struct {
	By    map[Shade]int `json:"by"`
	Shade Shade         `json:"shade"`
}

type SameKeys[K comparable] = map[K]K

type ShadeSetInput struct {
	Set  SetOf[Shade]    `json:"set"`
	Same SameKeys[Shade] `json:"same"`
}

// Port is written as a number and read as text.
type Port int

func (p *Port) UnmarshalText(text []byte) error {
	n, err := strconv.Atoi(string(text))
	*p = Port(n)
	return err
}

type PortInput struct {
	Port Port   `json:"port"`
	List []Port `json:"list"`
}

type PortKeysInput struct {
	Names map[Port]string `json:"names"`
}

// Stamp3 is a string whatever its methods are.
type Stamp3 string

const (
	StampA Stamp3 = "a"
	StampB Stamp3 = "abc"
)

func (s *Stamp3) MarshalText() ([]byte, error)    { return []byte(*s), nil }
func (s *Stamp3) UnmarshalText(text []byte) error { *s = Stamp3(text); return nil }

type Stamp3Input struct {
	One   Stamp3            `json:"one" validate:"min=1"`
	Maybe *Stamp3           `json:"maybe,omitempty"`
	List  []Stamp3          `json:"list" validate:"dive,min=1"`
	Refs  []*Stamp3         `json:"refs"`
	To    map[string]Stamp3 `json:"to"`
	By    map[Stamp3]int    `json:"by"`
}

// Token has its methods on the pointer type, so Go writes a plain Token by its
// fields.
type Token struct{ Text string }

func (t *Token) MarshalText() ([]byte, error)    { return []byte(t.Text), nil }
func (t *Token) UnmarshalText(text []byte) error { t.Text = string(text); return nil }

type TokenInput struct {
	Pointer *Token   `json:"pointer,omitempty"`
	List    []Token  `json:"list"`
	Refs    []*Token `json:"refs"`
}

type TokenPointersInput struct {
	Refs []*Token          `json:"refs"`
	To   map[string]*Token `json:"to"`
}

// Mixed is written as text behind a pointer, as an object elsewhere, and reads
// both.
type Mixed struct{ Text string }

func (m *Mixed) MarshalText() ([]byte, error) { return []byte(m.Text), nil }

func (m *Mixed) UnmarshalJSON(data []byte) error {
	type plain Mixed
	if json.Unmarshal(data, &m.Text) == nil {
		return nil
	}
	return decode(data, (*plain)(m))
}

type MixedInput struct {
	List []Mixed `json:"list"`
	One  Mixed   `json:"one"`
}

type MixedFirstInput struct {
	One  Mixed   `json:"one"`
	List []Mixed `json:"list"`
}

type UUIDPointer *uuid.UUID

// UUIDPointerInput: the original decoder calls no method through a defined
// pointer.
type UUIDPointerInput struct {
	Pointer UUIDPointer `json:"pointer,omitempty"`
	Plain   uuid.UUID   `json:"plain"`
}
