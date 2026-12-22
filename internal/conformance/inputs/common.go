// Package inputs declares the types that the generated files are checked on.
// This file holds the types Go programs put in their JSON most often that
// decide its form themselves, or look as if they did. issues.go holds the
// types that generated files once got wrong, or still do.
package inputs

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"time"

	"github.com/befabri/trpcgo/internal/conformance/judge"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func init() {
	judge.Samples(uuid.UUID{}, uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479"))
	judge.Samples(uuid.NullUUID{}, uuid.NullUUID{UUID: uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479"), Valid: true})
	judge.Samples(decimal.Zero, decimal.RequireFromString("12.50"), decimal.RequireFromString("-0.001"))
	judge.Samples(Level(0), Level(1))
	judge.Samples(Color{}, Color{"red"})
	judge.Samples(Money{}, Money{cents: 1250})
	judge.Samples(Either{}, Either{text: "a"}, Either{number: 3})
}

func init() {
	add(
		judge.Of[UUIDInput](), judge.Of[UUIDKeysInput](), judge.Of[UUIDsInput](), judge.Of[UUIDRulesInput](), judge.Of[NullUUIDInput](),
		judge.Of[DecimalInput](),
		judge.Of[NullStringInput](), judge.Of[NullInput](),
		judge.Of[BigIntInput](),
		judge.Of[DurationInput](),
		judge.Of[AddrInput](), judge.Of[AddrKeysInput](), judge.Of[IPInput](),
		judge.Of[URLInput](),
		judge.Of[RawInput](), judge.Of[NumberInput](),
		judge.Of[TimeInput](),
		judge.Of[LevelInput](), judge.Of[LevelKeysInput](),
		judge.Of[ColorInput](), judge.Of[MoneyInput](), judge.Of[EitherInput](),
		judge.Of[EmbedsInput](), judge.OneWay[StatusOutput](), judge.Of[RoleInput](), judge.Of[SettingsInput](),
	)
}

type UUIDInput struct {
	Value    uuid.UUID    `json:"value"`
	Optional uuid.UUID    `json:"optional,omitzero"`
	Pointer  *uuid.UUID   `json:"pointer,omitempty"`
	List     []uuid.UUID  `json:"list"`
	Pair     [2]uuid.UUID `json:"pair"`
}

type UUIDKeysInput struct {
	ByID map[uuid.UUID]int       `json:"byId"`
	To   map[string]uuid.UUID    `json:"to"`
	Both map[uuid.UUID]uuid.UUID `json:"both"`
}

type UUIDsInput []uuid.UUID

type UUIDRulesInput struct {
	Required uuid.UUID   `json:"required" validate:"required"`
	Pointer  *uuid.UUID  `json:"pointer" validate:"required"`
	List     []uuid.UUID `json:"list" validate:"min=1,dive,required"`
}

type NullUUIDInput struct {
	Value uuid.NullUUID `json:"value"`
}

type DecimalInput struct {
	Value   decimal.Decimal            `json:"value"`
	Pointer *decimal.Decimal           `json:"pointer,omitempty"`
	List    []decimal.Decimal          `json:"list"`
	ByName  map[string]decimal.Decimal `json:"byName"`
}

type NullStringInput struct {
	Value  sql.NullString  `json:"value"`
	Number sql.NullInt64   `json:"number"`
	Time   sql.NullTime    `json:"time"`
	List   []sql.NullBool  `json:"list"`
	Omit   *sql.NullString `json:"omit,omitempty"`
}

type NullInput struct {
	Name sql.Null[string]    `json:"name"`
	ID   sql.Null[uuid.UUID] `json:"id"`
	At   sql.Null[time.Time] `json:"at"`
}

type BigIntInput struct {
	Pointer *big.Int   `json:"pointer"`
	Value   big.Int    `json:"value"`
	List    []*big.Int `json:"list"`
}

type DurationInput struct {
	Value  time.Duration            `json:"value"`
	Rule   time.Duration            `json:"rule" validate:"min=1"`
	ByName map[string]time.Duration `json:"byName"`
	By     map[time.Duration]string `json:"by"`
}

type AddrInput struct {
	Value  netip.Addr   `json:"value"`
	Prefix netip.Prefix `json:"prefix"`
	List   []netip.Addr `json:"list"`
}

type AddrKeysInput struct {
	Names map[netip.Addr]string `json:"names"`
}

type IPInput struct {
	Value net.IP            `json:"value"`
	List  []net.IP          `json:"list"`
	To    map[string]net.IP `json:"to"`
}

type URLInput struct {
	Value   url.URL  `json:"value"`
	Pointer *url.URL `json:"pointer,omitempty"`
}

type RawInput struct {
	Value json.RawMessage            `json:"value"`
	List  []json.RawMessage          `json:"list"`
	To    map[string]json.RawMessage `json:"to"`
}

type NumberInput struct {
	Value json.Number   `json:"value"`
	List  []json.Number `json:"list"`
}

type TimeInput struct {
	Value  time.Time            `json:"value"`
	Set    time.Time            `json:"set" validate:"required"`
	List   []time.Time          `json:"list"`
	ByTime map[time.Time]string `json:"byTime"`
}

// Level is an integer that writes itself as text, as slog.Level does.
type Level int

func (l Level) MarshalText() ([]byte, error) {
	if l == 0 {
		return []byte("INFO"), nil
	}
	return []byte("WARN"), nil
}

func (l *Level) UnmarshalText(text []byte) error {
	switch string(text) {
	case "INFO":
		*l = 0
	case "WARN":
		*l = 1
	default:
		return fmt.Errorf("unknown level %q", text)
	}
	return nil
}

type LevelInput struct {
	Value   Level   `json:"value"`
	Pointer *Level  `json:"pointer,omitempty"`
	List    []Level `json:"list"`
}

type LevelKeysInput struct {
	ByLevel map[Level]string `json:"byLevel"`
	Rules   map[Level]string `json:"rules" validate:"dive,min=1"`
}

// Color is a struct that writes itself as text.
type Color struct{ name string }

func (c Color) MarshalText() ([]byte, error)     { return []byte(c.name), nil }
func (c *Color) UnmarshalText(text []byte) error { c.name = string(text); return nil }

type ColorInput struct {
	Value Color           `json:"value"`
	List  []*Color        `json:"list"`
	By    map[Color]Color `json:"by"`
}

// decode is json.Unmarshal with an error that tells it from the decoder's own.
func decode(data []byte, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("inputs: %s", err)
	}
	return nil
}

// Money writes itself as JSON through pointer receivers alone.
type Money struct{ cents int64 }

func (m *Money) MarshalJSON() ([]byte, error)    { return json.Marshal(m.cents) }
func (m *Money) UnmarshalJSON(data []byte) error { return decode(data, &m.cents) }

type MoneyInput struct {
	Value   Money   `json:"value"`
	Pointer *Money  `json:"pointer,omitempty"`
	List    []Money `json:"list"`
}

// Either is a string or a number in JSON.
type Either struct {
	text   string
	number int
}

func (e Either) MarshalJSON() ([]byte, error) {
	if e.text != "" {
		return json.Marshal(e.text)
	}
	return json.Marshal(e.number)
}

func (e *Either) UnmarshalJSON(data []byte) error {
	if json.Unmarshal(data, &e.text) == nil {
		return nil
	}
	return decode(data, &e.number)
}

type EitherInput struct {
	Value  Either `json:"value"`
	Tagged Either `json:"tagged" tstype:"string | number"`
}

// EmbedsTime marshals as a timestamp: the method of time.Time is promoted.
type EmbedsTime struct {
	time.Time
	Name string `json:"name"`
}

// Amount has a value receiver, so what embeds it marshals as it does.
type Amount struct {
	Value int `json:"value"`
}

func (a Amount) MarshalJSON() ([]byte, error)     { return json.Marshal(a.Value) }
func (a *Amount) UnmarshalJSON(data []byte) error { return decode(data, &a.Value) }

type EmbedsAmount struct {
	Amount
	Currency string `json:"currency"`
}

// Code is a struct whose text method is promoted by what embeds it.
type Code struct {
	Text string `json:"text"`
}

func (c Code) MarshalText() ([]byte, error)     { return []byte(c.Text), nil }
func (c *Code) UnmarshalText(text []byte) error { c.Text = string(text); return nil }

type EmbedsCode struct {
	Code
	Other int `json:"other"`
}

// EmbedsInput holds structs with the methods of what they embed.
type EmbedsInput struct {
	Time   EmbedsTime   `json:"time"`
	Amount EmbedsAmount `json:"amount"`
	Code   EmbedsCode   `json:"code"`
	Plain  Amount       `json:"plain"`
}

// Status is written as text and read as a number: it has one of the two
// methods.
type Status int

func (s Status) MarshalText() ([]byte, error) { return []byte("on"), nil }

type StatusOutput struct {
	Value Status   `json:"value"`
	List  []Status `json:"list"`
}

// Role is a string that checks what it reads. Its JSON is that of a string.
type Role string

const (
	Admin  Role = "admin"
	Editor Role = "editor"
)

func (r *Role) UnmarshalText(text []byte) error {
	if string(text) == "nobody" {
		return fmt.Errorf("inputs: unknown role")
	}
	*r = Role(text)
	return nil
}

type RoleInput struct {
	Role  Role         `json:"role" validate:"oneof=admin editor"`
	By    map[Role]int `json:"by"`
	Maybe *Role        `json:"maybe,omitempty" validate:"omitempty,min=2"`
}

// Settings reads defaults for what is not there, and is written by its
// fields.
type Settings struct {
	Size  int    `json:"size"`
	Color string `json:"color"`
}

func (s *Settings) UnmarshalJSON(data []byte) error {
	type plain Settings
	p := plain{Size: 10, Color: "red"}
	if err := decode(data, &p); err != nil {
		return err
	}
	*s = Settings(p)
	return nil
}

type SettingsInput struct {
	Settings Settings `json:"settings"`
}
