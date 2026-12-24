// Package methods has types that get the methods encoding/json looks for in the
// ways a Go type can, and types that miss them. A method for JSON writes true and
// reads anything, and one for text writes "t" and reads any string.
package methods

import "encoding/json"

// Values holds a value of each type.
var Values = []any{
	Plain{}, Number(0),
	TextValue{}, TextPointer{}, AppendValue{}, AppendPointer{}, JSONValue{}, JSONPointer{}, Both{}, TextNumber(0),
	WritesText{}, ReadsText{}, WritesJSON{}, ReadsJSON{},
	EmbedsValue{}, EmbedsPointerMethods{}, EmbedsPointer{&TextPointer{}}, EmbedsInterface{JSONValue{}}, EmbedsInstance{}, Deep{},
	Ambiguous{}, Hidden{},
	ReturnsString{}, ReturnsRaw{}, ReturnsBytes{}, ReturnsNothing{}, TakesString{}, TakesVariadic{},
}

type Plain struct{ N int }

type Number int

type TextValue struct{ N int }

func (TextValue) MarshalText() ([]byte, error) { return []byte("t"), nil }
func (*TextValue) UnmarshalText([]byte) error  { return nil }

type TextPointer struct{ N int }

func (*TextPointer) MarshalText() ([]byte, error) { return []byte("t"), nil }
func (*TextPointer) UnmarshalText([]byte) error   { return nil }

type AppendValue struct{ N int }

func (AppendValue) AppendText(b []byte) ([]byte, error) { return append(b, 't'), nil }

type AppendPointer struct{ N int }

func (*AppendPointer) AppendText(b []byte) ([]byte, error) { return append(b, 't'), nil }

type JSONValue struct{ N int }

func (JSONValue) MarshalJSON() ([]byte, error) { return []byte("true"), nil }
func (*JSONValue) UnmarshalJSON([]byte) error  { return nil }

type JSONPointer struct{ N int }

func (*JSONPointer) MarshalJSON() ([]byte, error) { return []byte("true"), nil }
func (*JSONPointer) UnmarshalJSON([]byte) error   { return nil }

type Both struct {
	TextValue
	JSONValue
}

type TextNumber int

func (TextNumber) MarshalText() ([]byte, error) { return []byte("t"), nil }
func (*TextNumber) UnmarshalText([]byte) error  { return nil }

type WritesText struct{ N int }

func (WritesText) MarshalText() ([]byte, error) { return []byte("t"), nil }

type ReadsText struct{ N int }

func (*ReadsText) UnmarshalText([]byte) error { return nil }

type WritesJSON struct{ N int }

func (WritesJSON) MarshalJSON() ([]byte, error) { return []byte("true"), nil }

type ReadsJSON struct{ N int }

func (*ReadsJSON) UnmarshalJSON([]byte) error { return nil }

type EmbedsValue struct{ JSONValue }

type EmbedsPointerMethods struct{ TextPointer }

type EmbedsPointer struct{ *TextPointer }

type EmbedsInterface struct{ json.Marshaler }

type box[T any] struct{ V T }

func (box[T]) MarshalText() ([]byte, error) { return []byte("t"), nil }

type EmbedsInstance struct{ box[int] }

// Deep embeds a struct whose method is nearer than that of another one.
type Deep struct {
	EmbedsValue
	TextPointer
}

type Ambiguous struct {
	TextValue
	WritesText
}

// Hidden has a field with the name of the method that it embeds.
type Hidden struct {
	TextValue
	MarshalText int
}

type ReturnsString struct{ N int }

func (ReturnsString) MarshalText() string { return "t" }

type ReturnsRaw struct{ N int }

func (ReturnsRaw) MarshalJSON() (json.RawMessage, error) { return json.RawMessage("true"), nil }

type bytes = []uint8

type ReturnsBytes struct{ N int }

func (ReturnsBytes) MarshalJSON() (data bytes, err error) { return bytes("true"), nil }

type ReturnsNothing struct{ N int }

func (*ReturnsNothing) UnmarshalJSON([]byte) {}

type TakesString struct{ N int }

func (*TakesString) UnmarshalText(string) error { return nil }

type TakesVariadic struct{ N int }

func (*TakesVariadic) UnmarshalText(...byte) error         { return nil }
func (TakesVariadic) AppendText(b ...byte) ([]byte, error) { return append(b, 't'), nil }
