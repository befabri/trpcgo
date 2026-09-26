// Package gojson describes how this binary's encoding/json reads JSON: the
// inputs on which Go releases disagree, the struct fields it decodes, and the
// members of an object in the order it reads them.
//
// Go 1.27 implements encoding/json on encoding/json/v2 unless built with
// GOEXPERIMENT=nojsonv2. Each variable probes the decoder rather than the Go
// version, so generated schemas follow the toolchain that builds the generator.
package gojson

import (
	"bytes"
	"encoding"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	// QuotedNumberPrefix reports that a quoted integer or float must begin
	// with a minus sign or a digit. Otherwise anything strconv parses decodes,
	// including a leading plus sign or point, infinities and NaN.
	QuotedNumberPrefix = !decodes[struct {
		V float64 `json:"v,string"`
	}](`{"v":"+1"}`)

	// LenientQuotedNumber reports that a quoted json.Number stores any text
	// beginning with a minus sign or a digit, unquotes a nested string
	// literal, and ignores the quoted null. Otherwise the payload must be a
	// JSON number.
	LenientQuotedNumber = decodes[struct {
		V json.Number `json:"v,string"`
	}](`{"v":"1x"}`)

	// ReplacesQuotedSurrogates reports that an unpaired surrogate escape in
	// a quoted string decodes to U+FFFD, as it does in any JSON string.
	// Otherwise the payload is rejected.
	ReplacesQuotedSurrogates = decodes[struct {
		V string `json:"v,string"`
	}](`{"v":"\"\\ud800\""}`)

	// EmbedOption reports that the json tag option embed, on a field the tag
	// gives no name, decodes a struct field's members from the enclosing
	// object and gathers the members no field matches into a map or
	// jsontext.Value field. Otherwise the option is ignored and the field
	// keeps its Go name as its key.
	EmbedOption = func() bool {
		var v embedProbe
		return json.Unmarshal([]byte(`{"v":1}`), &v) == nil && v.E.V == 1
	}()

	// MethodsByType reports that the decoder calls a decoding method wherever
	// a value's type or its pointer type has one. Otherwise it looks for
	// methods only on the pointers it follows, a named type's address among
	// them, so it decodes an unnamed struct type with a promoted method, or
	// the target of a named pointer type, by its kind.
	MethodsByType = decodes[struct {
		F struct{ acceptsAnything }
	}](`{"F":1}`)

	// CaseStrictOption reports that the json tag option case:strict makes a
	// field match only a key equal to its name. Otherwise the option is
	// ignored and a key that folds to the name matches too.
	CaseStrictOption = func() bool {
		var v caseStrictProbe
		return json.Unmarshal([]byte(`{"V":1}`), &v) == nil && v.V == 0
	}()

	// SkipsMethodEmbeds reports that the decoder ignores an unexported
	// embedded struct field that a json tag names when the struct's type has
	// a method encoding/json calls. Otherwise, and for a type without such a
	// method, the decoder binds the field by the tag's name and decodes it by
	// kind, since reflect cannot call methods through an unexported field.
	SkipsMethodEmbeds = func() bool {
		var v hiddenEmbedProbe
		return json.Unmarshal([]byte(`{"v":{"v":1}}`), &v) != nil || v.hiddenValue.V != 1
	}()
)

type embedProbe struct {
	E embeddedValue `json:",embed"`
}

type embeddedValue struct {
	V int `json:"v"`
}

// acceptsAnything decodes any JSON value.
type acceptsAnything struct{}

func (*acceptsAnything) UnmarshalJSON([]byte) error { return nil }

type caseStrictProbe struct {
	V int `json:"v,case:strict"`
}

// hiddenEmbedProbe embeds two unexported structs that tags name. Both have a
// decoding method, so neither method is promoted to the probe itself.
type hiddenEmbedProbe struct {
	hiddenValue `json:"v"`
	//lint:ignore U1000 its method keeps hiddenValue's from being promoted
	hiddenOther `json:"o"`
}

type hiddenValue struct {
	V int `json:"v"`
}

func (*hiddenValue) UnmarshalJSON([]byte) error { return nil }

type hiddenOther struct{}

func (*hiddenOther) UnmarshalJSON([]byte) error { return nil }

var (
	jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()
	jsonMarshaler   = reflect.TypeFor[json.Marshaler]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
	textMarshaler   = reflect.TypeFor[encoding.TextMarshaler]()
	textAppender    = reflect.TypeFor[encoding.TextAppender]()
)

// DecodesByMethod reports whether encoding/json hands a value of type t to
// its UnmarshalJSON, UnmarshalText or UnmarshalJSONFrom method instead of
// decoding it by its kind. pointed reports that the decoder reached the
// value by following a pointer, which matters only when MethodsByType is
// false. A pointer type for which it reports false is decoded through its
// target.
func DecodesByMethod(t reflect.Type, pointed bool) bool {
	switch {
	case MethodsByType:
		return t.Kind() != reflect.Pointer && hasUnmarshaler(reflect.PointerTo(t))
	case t.Kind() == reflect.Pointer:
		return hasUnmarshaler(t)
	}
	return !pointed && t.Name() != "" && hasUnmarshaler(reflect.PointerTo(t))
}

// QuoteKey returns key quoted for an error message. A key longer than 64
// runes is cut there and followed by an ellipsis, so an error never echoes an
// arbitrarily long key back to the client or into logs.
func QuoteKey(key string) string {
	const limit = 64
	end := 0
	for runes := 0; end < len(key); runes++ {
		if runes == limit {
			return strconv.Quote(key[:end]) + "..."
		}
		_, size := utf8.DecodeRuneInString(key[end:])
		end += size
	}
	return strconv.Quote(key)
}

// Member is one member of a JSON object.
type Member struct {
	Name  string          // the key as encoding/json unquotes it
	Value json.RawMessage // the value as the object spells it
}

// ObjectMembers reads the JSON value at the start of data. When it is a valid
// object, ObjectMembers returns its members in order, repeated keys included,
// and the bytes after it. ok is false for anything else.
func ObjectMembers(data []byte) (members []Member, rest []byte, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, nil, false
	}
	for dec.More() {
		tok, err := dec.Token()
		name, isName := tok.(string)
		if err != nil || !isName {
			return nil, nil, false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, nil, false
		}
		members = append(members, Member{Name: name, Value: value})
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, nil, false
	}
	return members, data[dec.InputOffset():], true
}

func hasUnmarshaler(t reflect.Type) bool {
	return t.Implements(jsonUnmarshaler) || t.Implements(textUnmarshaler) ||
		hasJSONTextMethod(t, "UnmarshalJSONFrom", "Decoder")
}

// hasJSONMethods reports whether t or its pointer type has any method
// encoding/json/v2 calls to encode or decode a value.
func hasJSONMethods(t reflect.Type) bool {
	for _, t := range []reflect.Type{t, reflect.PointerTo(t)} {
		for _, iface := range []reflect.Type{jsonUnmarshaler, jsonMarshaler, textUnmarshaler, textMarshaler, textAppender} {
			if t.Implements(iface) {
				return true
			}
		}
		if hasJSONTextMethod(t, "UnmarshalJSONFrom", "Decoder") || hasJSONTextMethod(t, "MarshalJSONTo", "Encoder") {
			return true
		}
	}
	return false
}

// hasJSONTextMethod reports whether t has the method name taking a pointer
// to the encoding/json/jsontext type param and returning an error. The
// package exists only in a build whose encoding/json calls these methods.
func hasJSONTextMethod(t reflect.Type, name, param string) bool {
	m, ok := t.MethodByName(name)
	if !ok {
		return false
	}
	in := 0
	if t.Kind() != reflect.Interface {
		in = 1 // the receiver
	}
	f := m.Type
	if f.NumIn() != in+1 || f.NumOut() != 1 || f.Out(0) != reflect.TypeFor[error]() {
		return false
	}
	p := f.In(in)
	return p.Kind() == reflect.Pointer && p.Elem().PkgPath() == "encoding/json/jsontext" && p.Elem().Name() == param
}

func decodes[T any](data string) bool {
	var v T
	return json.Unmarshal([]byte(data), &v) == nil
}

type fieldName struct {
	name    string
	dropped bool
}

var fieldNames sync.Map // tag name → fieldName

// FieldName returns the key encoding/json decodes into a field with the json
// tag value tag. name is "" when the tag names no valid key and the field
// keeps its Go name. dropped reports a field the decoder never sets, which
// Go 1.27's default decoder does for a name holding a backslash or quote.
func FieldName(tag string) (name string, dropped bool) {
	if tag == "-" {
		return "", true
	}
	name, _, _ = strings.Cut(tag, ",")
	if name == "" {
		return "", false
	}
	if cached, ok := fieldNames.Load(name); ok {
		result := cached.(fieldName)
		return result.name, result.dropped
	}
	// The probe's Go name must differ from the tag name to tell the two apart;
	// the field's type and options do not affect the key.
	goName := "F"
	if name == goName {
		goName = "G"
	}
	// A lone dash skips the field; the name "-" needs the comma after it.
	probeTag := name
	if name == "-" {
		probeTag += ","
	}
	probe := reflect.StructOf([]reflect.StructField{{
		Name: goName,
		Type: reflect.TypeFor[int](),
		Tag:  reflect.StructTag(`json:` + strconv.Quote(probeTag)),
	}})
	sets := func(key string) bool {
		data, err := json.Marshal(map[string]int{key: 1})
		value := reflect.New(probe)
		return err == nil && json.Unmarshal(data, value.Interface()) == nil && value.Elem().Field(0).Int() == 1
	}
	result := fieldName{dropped: true}
	switch {
	case sets(name):
		result = fieldName{name: name}
	case sets(goName):
		result = fieldName{}
	}
	fieldNames.Store(name, result)
	return result.name, result.dropped
}
