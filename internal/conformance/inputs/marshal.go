package inputs

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/befabri/trpcgo/internal/conformance/judge"
	"github.com/google/uuid"
)

// The types of this file have one JSON form as a plain value and another one
// as a map key, in a list or behind a pointer.

func init() {
	judge.Samples(Pill(0), Pill(1))
	judge.Samples(Port(0), Port(80))
	judge.Samples(Severity(0), Severity(3))
	judge.Samples(Stamp3("a"), Stamp3("abc"))
	judge.Samples(Token{"a"}, Token{""})
	judge.Samples(Mixed{"a"}, Mixed{""})
	add(
		judge.Of[PillInput](), judge.Of[PillKeysFirstInput](), judge.Of[PillAliasKeysInput](), judge.Of[PillSetInput](),
		judge.Of[ShadeInput](), judge.Of[ShadeSetInput](),
		judge.OneWay[PortInput](), judge.OneWay[PortKeysInput](),
		judge.Of[Stamp3Input](), judge.Of[SeverityInput](), judge.Of[SeveritiesInput](), judge.Of[GradesInput](), judge.OneWay[SentBytesInput](),
		judge.Of[TokenInput](), judge.Of[TokenPointersInput](),
		judge.Of[MixedInput](`{"list":["a"],"one":"a"}`), judge.Of[MixedFirstInput](`{"list":["a"],"one":"a"}`),
		judge.OneWay[UUIDPointerInput](), judge.OneWay[AppendedInput](), judge.OneWay[EmbedsTwoTextsInput](),
		judge.Of[SameUUIDInput](`{"a":"f47ac10b-58cc-4372-a567-0e02b2c3d479","b":"00000000-0000-0000-0000-000000000000"}`),
		judge.Of[LaterSeverityInput](`{"from":"s3","to":"s0"}`, `{"from":"s0","to":"s3"}`),
		judge.Of[TaggedListsInput](), judge.Of[TaggedRingInput](), judge.OneWay[TaggedPairInput](`{"pair":[]}`),
		judge.OneWay[SettingsKeysInput](), judge.OneWay[QueryInput](`"a=1"`), judge.OneWay[ReadOnlyBoxesInput](), judge.OneWay[PairsOfPointersInput](),
		judge.OneWay[TwoReadBasesInput](`{"both":{"a":"","b":"abc","x":1}}`, `{"both":{"a":"abc","b":"abc","x":1}}`), judge.Of[UniqueFieldInput](), judge.Of[UniqueChaptersInput](`{"list":[{"name":"a","page":1},{"name":"a","page":2}]}`, `{"list":[{"name":"a","page":1},{"name":"b","page":1}]}`), judge.Of[ShortPairInput](`[]`, `[{"id":"s1","name":"a"}]`), judge.Of[ShortFieldInput](`{"pair":[]}`, `{"pair":[{"id":"s1","name":"a"}],"free":[]}`),
		judge.OneWay[Token](`"a"`), judge.OneWay[Logged](`{"name":"a"}`),
		judge.Of[UniquePillsInput](), judge.Of[UniqueShadesInput](), judge.Of[UniqueBoxesInput](), judge.Of[UniqueNothingInput](`{"hidden":[{},{}]}`, `{"empty":[{},{}]}`),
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
	Set   SetOf[Pill]     `json:"set"`
	Other SetOf[Severity] `json:"other"`
	Plain SetOf[string]   `json:"plain"`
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

// Severity is a byte that writes itself, so that a list of it is no Base64.
type Severity uint8

func (s Severity) MarshalText() ([]byte, error) { return []byte("s" + strconv.Itoa(int(s))), nil }

func (s *Severity) UnmarshalText(text []byte) error {
	n, err := strconv.Atoi(strings.TrimPrefix(string(text), "s"))
	*s = Severity(n)
	return err
}

type SeverityInput struct {
	One  Severity         `json:"one"`
	List []Severity       `json:"list" validate:"min=1"`
	Pair [2]Severity      `json:"pair"`
	By   map[Severity]int `json:"by"`
	To   map[string][]Severity
}

type SeveritiesInput []Severity

// Grade is Severity with MarshalJSON.
type Grade uint8

func (g Grade) MarshalJSON() ([]byte, error)     { return json.Marshal(int(g)) }
func (g *Grade) UnmarshalJSON(data []byte) error { return decode(data, (*uint8)(g)) }

type GradesInput struct {
	List []Grade `json:"list"`
}

// SentByte is written as text in a list alone, where its address can be taken.
type SentByte uint8

func (s *SentByte) MarshalText() ([]byte, error) { return []byte("sent"), nil }

type SentBytesInput struct {
	List []SentByte `json:"list"`
	// ReadByte only reads itself, so the list is Base64.
	Read []ReadByte `json:"read"`
}

type ReadByte uint8

func (r *ReadByte) UnmarshalText(text []byte) error { *r = ReadByte(len(text)); return nil }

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

// Appended has the method that Go 1.27 calls before MarshalText.
type Appended struct{ Text string }

func (a Appended) AppendText(b []byte) ([]byte, error) { return append(b, a.Text...), nil }

type AppendedInput struct {
	One  Appended   `json:"one"`
	List []Appended `json:"list"`
}

// EmbedsTwoTexts promotes neither MarshalText.
type EmbedsTwoTexts struct {
	uuid.UUID
	netip.Addr
	Name string `json:"name"`
}

type EmbedsTwoTextsInput struct {
	Both EmbedsTwoTexts `json:"both"`
	At   EmbedsTimeAddr `json:"at"`
}

type EmbedsTimeAddr struct {
	time.Time
	netip.Addr
}

// SameUUIDInput: validator compares the lengths of arrays.
type SameUUIDInput struct {
	A uuid.UUID `json:"a"`
	B uuid.UUID `json:"b" validate:"eqfield=A"`
}

// LaterSeverityInput: validator compares numbers, and the JSON has text.
type LaterSeverityInput struct {
	From Severity `json:"from"`
	To   Severity `json:"to" validate:"gtefield=From"`
}

type UniquePillsInput struct {
	List []Pill          `json:"list" validate:"unique"`
	To   map[string]Pill `json:"to" validate:"unique"`
}

type UniqueShadesInput struct {
	Shades []Shade `json:"shades" validate:"unique,dive,oneof=dark light"`
}

type PillBox struct {
	Name string `json:"name"`
	Pill Pill   `json:"pill"`
}

type UniqueBoxesInput struct {
	Whole  []PillBox `json:"whole" validate:"unique"`
	ByName []PillBox `json:"byName" validate:"unique=Name"`
	ByPill []PillBox `json:"byPill" validate:"unique=Pill"`
}

// Price is an amount that a tag describes.
type Price struct {
	Text string `json:"text"`
}

// TaggedListsInput: a parsed list has the type of the tag, as a single value
// has.
type TaggedListsInput struct {
	One    Pill            `json:"one" tstype:"string"`
	List   []Pill          `json:"list" tstype:"string[]"`
	By     map[string]Pill `json:"by" tstype:"Record<string, string>" validate:"min=0"`
	Grid   [][]Pill        `json:"grid,omitempty" tstype:"string[][]" validate:"omitempty,dive,min=1"`
	Pair   [2]Pill         `json:"pair" tstype:"string[]"`
	Prices []Price         `json:"prices" tstype:"Price[]"`
}

// TaggedRingInput needs its type written out in the schema.
type TaggedRingInput struct {
	One  Pill             `json:"one" tstype:"string"`
	List []Pill           `json:"list" tstype:"string[]"`
	Next *TaggedRingInput `json:"next,omitempty"`
}

// TaggedPairInput is filled up with elements whose lists are nil, which a tag
// does not say.
type TaggedPairInput struct {
	Pair  [2]*TaggedPairInput `json:"pair"`
	Tags  []Pill              `json:"tags,omitempty" tstype:"string[]"`
	Nodes []*TaggedPairInput  `json:"nodes,omitempty" tstype:"TaggedPairInput[]" validate:"dive,required"`
	One   Pill                `json:"one,omitempty" tstype:"string"`
}

// Place is read as a key, and Go cannot write it as one.
type Place struct{ X, Y int }

func (p *Place) UnmarshalText(text []byte) error { return decode(text, &p.X) }

type SettingsKeysInput struct {
	By map[Place]string `json:"by,omitempty"`
	At Place            `json:"at"`
}

// QueryInput is written by its fields and read as text.
type QueryInput struct {
	Raw string `json:"raw"`
}

func (q *QueryInput) UnmarshalText(text []byte) error { q.Raw = string(text); return nil }

// ReadOnlyBox is generic and read as text.
type ReadOnlyBox[T any] struct {
	V T   `json:"v"`
	L []T `json:"l"`
}

func (*ReadOnlyBox[T]) UnmarshalText([]byte) error { return nil }

type ReadOnlyBoxesInput struct {
	Pointers ReadOnlyBox[*int]   `json:"pointers"`
	Bytes    ReadOnlyBox[byte]   `json:"bytes"`
	Strings  ReadOnlyBox[string] `json:"strings"`
}

type PairsOfPointersInput struct {
	Sent [2]*Status `json:"sent"`
	Read [2]*Port   `json:"read"`
}

type ReadBaseA struct {
	A string `json:"a" validate:"min=1"`
}

func (*ReadBaseA) UnmarshalText([]byte) error { return nil }

type ReadBaseB struct {
	B string `json:"b" validate:"min=2"`
}

func (*ReadBaseB) UnmarshalText([]byte) error { return nil }

// TwoReadBases gets neither method, so Go reads its fields.
type TwoReadBases struct {
	ReadBaseA `tstype:",extends"`
	ReadBaseB `tstype:",extends"`
	X         int `json:"x"`
}

type TwoReadBasesInput struct {
	Both TwoReadBases `json:"both"`
}

type UniqueFieldInput struct {
	List []Amount `json:"list" validate:"unique=Value"`
}

type Titled struct {
	Name string `json:"name"`
	Page int    `json:"page"`
}

// Chapter has a name that hides the one of what it embeds.
type Chapter struct {
	Titled
	Name string `json:"name"`
}

type UniqueChaptersInput struct {
	List []Chapter `json:"list" validate:"unique=Name"`
}

// Logged is written by a method and read by its fields.
type Logged struct {
	Name string `json:"name" validate:"min=1"`
}

func (Logged) MarshalJSON() ([]byte, error) { return []byte("1"), nil }

type Named struct {
	ID   Severity `json:"id"`
	Name string   `json:"name" validate:"required"`
}

// ShortPairInput: how the Severity of an added element is written is unknown,
// and its name breaks a rule.
type ShortPairInput [2]Named

type ShortFieldInput struct {
	Pair [2]Named `json:"pair" validate:"dive"`
	Free [2]Named `json:"free"`
}

// UniqueNothingInput has elements without a field to compare: Go finds two of
// them equal.
type UniqueNothingInput struct {
	Hidden []struct{ a int } `json:"hidden" validate:"unique"`
	Empty  []struct{}        `json:"empty" validate:"unique"`
}
