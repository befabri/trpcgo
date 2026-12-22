// Package gojson describes how this binary's encoding/json reads JSON: the
// inputs on which Go releases disagree, the struct fields and map keys it
// decodes, and the members of an object in the order it reads them.
//
// Go 1.27 implements encoding/json on encoding/json/v2 unless built with
// GOEXPERIMENT=nojsonv2. Each variable probes the decoder rather than the Go
// version, so generated schemas follow the toolchain that builds the generator.
package gojson

import (
	"bytes"
	"encoding"
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	// A defined pointer such as type P *int can differ from *int even
	// though both reach the same scalar when validating the field.
	quotesDefinedPointer = decodes[struct {
		V numberPointer `json:"v,string"`
	}](`{"v":"1"}`)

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

	// AppendsText reports that the encoder calls AppendText, on a value or on
	// a map key, as it calls MarshalText. Otherwise it ignores the method.
	AppendsText = func() bool {
		data, err := json.Marshal(appendsText{})
		return err == nil && string(data) == `"text"`
	}()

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

	// FloatMapKeys reports that the decoder parses an object key into a map
	// key of a floating-point kind, with strconv.ParseFloat's syntax.
	// Otherwise it cannot decode such a map.
	FloatMapKeys = decodes[map[float64]int](`{"1.0":1}`)
)

type numberPointer *int

// QuotesPointer reports whether a field's string option reaches the target
// of a pointer. No decoder follows a second pointer for this option.
func QuotesPointer(defined, nested bool) bool {
	return !nested && (!defined || quotesDefinedPointer)
}

type embedProbe struct {
	E embeddedValue `json:",embed"`
}

type embeddedValue struct {
	V int `json:"v"`
}

// acceptsAnything decodes any JSON value.
type acceptsAnything struct{}

func (*acceptsAnything) UnmarshalJSON([]byte) error { return nil }

type appendsText struct{}

func (appendsText) AppendText(b []byte) ([]byte, error) { return append(b, "text"...), nil }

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

// ParsesMapKey reports whether encoding/json parses an object key into a map
// key of type t as a number, by t's integer or floating-point kind, rather
// than keeping the key's text or calling UnmarshalText. Distinct keys such as
// "1" and "01" then name one entry.
func ParsesMapKey(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
	case reflect.Float32, reflect.Float64:
		if !FloatMapKeys {
			return false
		}
	default:
		return false
	}
	return !reflect.PointerTo(t).Implements(textUnmarshaler)
}

// IsNumberKey reports whether key, which the decoder has parsed into a map
// key of type t (see ParsesMapKey), is spelled as JavaScript and encoding/json
// write that number, so that no other key names the same entry.
func IsNumberKey(t reflect.Type, key string) bool {
	switch t.Kind() {
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(key, t.Bits())
		if err != nil {
			return false
		}
		var buf [32]byte
		spelled, ok := appendFloatKey(buf[:0], f, t.Bits())
		return ok && string(spelled) == key
	}
	// The decoder accepted the key, so its value is in range and only its
	// spelling needs checking.
	digits := strings.TrimPrefix(key, "-")
	if digits == "" || digits[0] == '0' && (len(digits) > 1 || len(digits) < len(key)) {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// NumberKeySpelling returns how JavaScript and encoding/json write the number
// that the decoder parses key into as a map key of type t, a type
// ParsesMapKey reports. ok is false when the decoder rejects key, or when the
// number has no spelling: NaN and the infinities.
func NumberKeySpelling(t reflect.Type, key string) (spelling string, ok bool) {
	// The decoder parses the key itself, with its own syntax, such as Go
	// 1.27's default decoder reading "null" as zero.
	data, err := json.Marshal(map[string]struct{}{key: {}})
	if err != nil {
		return "", false
	}
	m := reflect.New(reflect.MapOf(t, reflect.TypeFor[struct{}]()))
	if json.Unmarshal(data, m.Interface()) != nil || m.Elem().Len() != 1 {
		return "", false
	}
	v := m.Elem().MapKeys()[0]
	switch {
	case v.CanInt():
		return strconv.FormatInt(v.Int(), 10), true
	case v.CanUint():
		return strconv.FormatUint(v.Uint(), 10), true
	case v.CanFloat():
		b, ok := appendFloatKey(nil, v.Float(), t.Bits())
		return string(b), ok
	}
	return "", false
}

// appendFloatKey appends f as JavaScript and encoding/json write a number:
// the shortest digits that read back as f at the given bit size, in fixed
// notation from 1e-6 up to 1e21 and exponent notation outside that range.
// Zero is written 0 whatever its sign, as JavaScript writes it; NaN and the
// infinities have no spelling.
func appendFloatKey(b []byte, f float64, bits int) ([]byte, bool) {
	switch {
	case math.IsNaN(f) || math.IsInf(f, 0):
		return b, false
	case f == 0:
		return append(b, '0'), true
	}
	abs, format := math.Abs(f), byte('f')
	if bits == 64 && (abs < 1e-6 || abs >= 1e21) || bits == 32 && (float32(abs) < 1e-6 || float32(abs) >= 1e21) {
		format = 'e'
	}
	b = strconv.AppendFloat(b, f, format, -1, bits)
	if format == 'e' {
		// JavaScript writes an exponent without a leading zero: e-7, not e-07.
		if n := len(b); n >= 4 && b[n-4] == 'e' && b[n-3] == '-' && b[n-2] == '0' {
			b[n-2] = b[n-1]
			b = b[:n-1]
		}
	}
	return b, true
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
	Name   string          // the key as encoding/json unquotes it
	Value  json.RawMessage // the value as the object spells it
	Offset int             // where Value begins in the data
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
		members = append(members, Member{Name: name, Value: value, Offset: int(dec.InputOffset()) - len(value)})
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
