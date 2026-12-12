package gojson

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Each variable is probed with one payload; these share its decoder path, so
// a release that changes the path only in part fails here first.
func TestVariablesDescribeDecoder(t *testing.T) {
	type (
		quotedInt struct {
			V int64 `json:"v,string"`
		}
		quotedUint struct {
			V uint64 `json:"v,string"`
		}
		quotedFloat struct {
			V float32 `json:"v,string"`
		}
		quotedNumber struct {
			V *json.Number `json:"v,string"`
		}
		quotedString struct {
			V string `json:"v,string"`
		}
	)
	for _, tc := range []struct {
		name  string
		json  string
		value any
		want  bool
	}{
		{"int plus sign", `{"v":"+1"}`, new(quotedInt), !QuotedNumberPrefix},
		{"int minus sign", `{"v":"-1"}`, new(quotedInt), true},
		{"int leading zero", `{"v":"01"}`, new(quotedInt), true},
		{"uint plus sign", `{"v":"+1"}`, new(quotedUint), false},
		{"float leading point", `{"v":".5"}`, new(quotedFloat), !QuotedNumberPrefix},
		{"float infinity", `{"v":"Inf"}`, new(quotedFloat), !QuotedNumberPrefix},
		{"float negative infinity", `{"v":"-infinity"}`, new(quotedFloat), true},
		{"float NaN", `{"v":"nan"}`, new(quotedFloat), !QuotedNumberPrefix},
		{"float signed NaN", `{"v":"-NaN"}`, new(quotedFloat), false},
		{"float overflow", `{"v":"1e39"}`, new(quotedFloat), false},
		{"number trailing text", `{"v":"1x"}`, new(quotedNumber), LenientQuotedNumber},
		{"number leading zero", `{"v":"01"}`, new(quotedNumber), LenientQuotedNumber},
		{"number trailing space", `{"v":"1 "}`, new(quotedNumber), LenientQuotedNumber},
		{"number nested literal", `{"v":"\"1\""}`, new(quotedNumber), LenientQuotedNumber},
		{"number quoted null", `{"v":"null"}`, new(quotedNumber), LenientQuotedNumber},
		{"number leading space", `{"v":" 1"}`, new(quotedNumber), false},
		{"number literal", `{"v":"-1.5e3"}`, new(quotedNumber), true},
		{"string high surrogate", `{"v":"\"\\ud800\""}`, new(quotedString), ReplacesQuotedSurrogates},
		{"string low surrogate", `{"v":"\"a\\udc00\""}`, new(quotedString), ReplacesQuotedSurrogates},
		{"string surrogate pair", `{"v":"\"\\ud83d\\ude00\""}`, new(quotedString), true},
		{"string quoted null", `{"v":"null"}`, new(quotedString), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.json), tc.value)
			if got := err == nil; got != tc.want {
				t.Fatalf("decoding %s: accepted = %v, want %v (error: %v)", tc.json, got, tc.want, err)
			}
		})
	}
}

func TestQuotesPointerMatchesDecoder(t *testing.T) {
	type defined *bool
	type alias = *bool
	type nested *defined
	for _, typ := range []reflect.Type{
		reflect.TypeFor[defined](), reflect.TypeFor[alias](),
		reflect.TypeFor[nested](), reflect.TypeFor[*defined](), reflect.TypeFor[**bool](),
	} {
		probe := reflect.StructOf([]reflect.StructField{{Name: "V", Type: typ, Tag: `json:"v,string"`}})
		quoted := QuotesPointer(typ.Name() != "", typ.Elem().Kind() == reflect.Pointer)
		for raw, want := range map[string]bool{`true`: !quoted, `"true"`: quoted} {
			data := []byte(`{"v":` + raw + `}`)
			err := json.Unmarshal(data, reflect.New(probe).Interface())
			if accepted := err == nil; accepted != want {
				t.Errorf("decoding %s as %s with quoted=%t: accepted=%t, err=%v", data, typ, quoted, accepted, err)
			}
		}
	}
}

func TestCaseStrictOptionDescribesDecoder(t *testing.T) {
	type strict struct {
		Role int `json:"role,case:strict"`
	}
	for _, key := range []string{"ROLE", "Role", "rOLE"} {
		var v strict
		if err := json.Unmarshal([]byte(`{"`+key+`":1}`), &v); err != nil {
			t.Fatal(err)
		}
		if got := v.Role == 0; got != CaseStrictOption {
			t.Errorf("key %q left the case:strict field unset = %v, want %v", key, got, CaseStrictOption)
		}
	}
	var exact strict
	if err := json.Unmarshal([]byte(`{"role":1}`), &exact); err != nil || exact.Role != 1 {
		t.Errorf("the exact key did not set the case:strict field: %+v, %v", exact, err)
	}
}

type (
	marshalsJSON  struct{ V int }
	marshalsJSON2 struct{ W int }
	marshalsText  struct{ V int }
	marshalsText2 struct{ W int }
)

func (marshalsJSON) MarshalJSON() ([]byte, error)  { return []byte(`{}`), nil }
func (marshalsJSON2) MarshalJSON() ([]byte, error) { return []byte(`{}`), nil }
func (marshalsText) MarshalText() ([]byte, error)  { return nil, nil }
func (marshalsText2) MarshalText() ([]byte, error) { return nil, nil }

// A tagged unexported embedded struct is decoded by its kind: its methods
// are never called. Each probe embeds two with the same method, so neither
// method is promoted to the probe itself.
func TestSkipsMethodEmbedsDescribesDecoder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   any
		methods bool
	}{
		{"no method", &struct {
			fieldsHidden `json:"v"`
			fieldsInner  `json:"o"`
		}{}, false},
		{"UnmarshalJSON", &hiddenEmbedProbe{}, true},
		{"MarshalJSON", &struct {
			marshalsJSON  `json:"v"`
			marshalsJSON2 `json:"o"`
		}{}, true},
		{"MarshalText", &struct {
			marshalsText  `json:"v"`
			marshalsText2 `json:"o"`
		}{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := decodeStrict(`{"v":{"V":"not a number"}}`, tc.value)
			skipped := err != nil && strings.Contains(err.Error(), "unknown field")
			if want := tc.methods && SkipsMethodEmbeds; skipped != want {
				t.Fatalf("decoder skipped the field = %v, want %v (error: %v)", skipped, want, err)
			}
			if !skipped && err == nil {
				t.Error("the decoder accepted a value its kind rejects, so it called a method")
			}
		})
	}
}

func TestEmbedOptionDescribesDecoder(t *testing.T) {
	var inlined embedProbe
	err := decodeStrict(`{"v":1}`, &inlined)
	if got := err == nil && inlined.E.V == 1; got != EmbedOption {
		t.Errorf("embedded struct decoded = %v, want %v (error: %v)", got, EmbedOption, err)
	}
	var collected struct {
		Rest map[string]int `json:",embed"`
	}
	err = decodeStrict(`{"zz":1}`, &collected)
	if got := err == nil && collected.Rest["zz"] == 1; got != EmbedOption {
		t.Errorf("unknown member collected = %v, want %v (error: %v)", got, EmbedOption, err)
	}
}

type (
	valueMethod   struct{}
	pointerMethod struct{}
	textMethod    struct{}
	promotes      struct{ pointerMethod }
	namedPointer  *pointerMethod
	plainStruct   struct{}
)

func (valueMethod) UnmarshalJSON([]byte) error    { return nil }
func (*pointerMethod) UnmarshalJSON([]byte) error { return nil }
func (*textMethod) UnmarshalText([]byte) error    { return nil }

// decodedByMethod follows pointers as the decoder does.
func decodedByMethod(t reflect.Type) bool {
	for pointed := false; ; t, pointed = t.Elem(), true {
		if DecodesByMethod(t, pointed) {
			return true
		}
		if t.Kind() != reflect.Pointer {
			return false
		}
	}
}

// Every type below fails to decode the payload by its kind, so the decoder
// accepts it exactly when it calls a method.
func TestDecodesByMethodDescribesDecoder(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  reflect.Type
		json string
	}{
		{"value receiver", reflect.TypeFor[valueMethod](), `{"zz":1}`},
		{"pointer receiver", reflect.TypeFor[pointerMethod](), `{"zz":1}`},
		{"pointer to pointer receiver", reflect.TypeFor[*pointerMethod](), `{"zz":1}`},
		{"double pointer", reflect.TypeFor[**pointerMethod](), `{"zz":1}`},
		{"pointer to value receiver", reflect.TypeFor[*valueMethod](), `{"zz":1}`},
		{"text method", reflect.TypeFor[textMethod](), `"x"`},
		{"named type with promoted method", reflect.TypeFor[promotes](), `{"zz":1}`},
		{"unnamed type with promoted method", reflect.TypeFor[struct{ pointerMethod }](), `{"zz":1}`},
		{"pointer to unnamed type with promoted method", reflect.TypeFor[*struct{ pointerMethod }](), `{"zz":1}`},
		{"named pointer", reflect.TypeFor[namedPointer](), `{"zz":1}`},
		{"no method", reflect.TypeFor[plainStruct](), `{"zz":1}`},
		{"slice of method type", reflect.TypeFor[[]pointerMethod](), `{"zz":1}`},
		{"time", reflect.TypeFor[time.Time](), `"2006-01-02T15:04:05Z"`},
		{"raw message", reflect.TypeFor[json.RawMessage](), `{"zz":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := reflect.StructOf([]reflect.StructField{{Name: "F", Type: tc.typ, Tag: `json:"f"`}})
			err := decodeStrict(`{"f":`+tc.json+`}`, reflect.New(field).Interface())
			if got := decodedByMethod(tc.typ); got != (err == nil) {
				t.Errorf("as a field: decodedByMethod = %v, decoder called a method = %v (error: %v)", got, err == nil, err)
			}
			err = decodeStrict(tc.json, reflect.New(tc.typ).Interface())
			if got := decodedByMethod(reflect.PointerTo(tc.typ)); got != (err == nil) {
				t.Errorf("as the root: decodedByMethod = %v, decoder called a method = %v (error: %v)", got, err == nil, err)
			}
		})
	}
}

// lengthKey decodes a map key by its text.
type lengthKey int

func (k *lengthKey) UnmarshalText(text []byte) error {
	*k = lengthKey(len(text))
	return nil
}

// jsonKey counts the bytes UnmarshalJSON receives, which no decoder calls
// for a map key.
type jsonKey int

func (k *jsonKey) UnmarshalJSON(data []byte) error {
	*k = jsonKey(len(data))
	return nil
}

// Keys "1" and "01" name one entry exactly when ParsesMapKey reports it, and a
// map whose keys the decoder cannot parse fails to decode.
func TestParsesMapKeyDescribesDecoder(t *testing.T) {
	for _, key := range []reflect.Type{
		reflect.TypeFor[int](),
		reflect.TypeFor[int8](),
		reflect.TypeFor[uint64](),
		reflect.TypeFor[uintptr](),
		reflect.TypeFor[float32](),
		reflect.TypeFor[float64](),
		reflect.TypeFor[FieldsInt](),
		reflect.TypeFor[jsonKey](),
		reflect.TypeFor[lengthKey](),
		reflect.TypeFor[string](),
		reflect.TypeFor[bool](),
	} {
		m := reflect.New(reflect.MapOf(key, reflect.TypeFor[int]()))
		err := json.Unmarshal([]byte(`{"1":1,"01":2}`), m.Interface())
		if got := err == nil && m.Elem().Len() == 1; got != ParsesMapKey(key) {
			t.Errorf("map[%v]int: keys named one entry = %v, ParsesMapKey = %v (error: %v)", key, got, ParsesMapKey(key), err)
		}
	}
	for _, key := range []reflect.Type{reflect.TypeFor[float32](), reflect.TypeFor[float64]()} {
		m := reflect.New(reflect.MapOf(key, reflect.TypeFor[int]()))
		err := json.Unmarshal([]byte(`{"1.5":1,"0x1p-2":2,"-Inf":3,"nan":4}`), m.Interface())
		if got := err == nil && m.Elem().Len() == 4; got != FloatMapKeys {
			t.Errorf("map[%v]int decoded strconv float syntax = %v, FloatMapKeys = %v (error: %v)", key, got, FloatMapKeys, err)
		}
	}
}

// numberKeys holds keys the running decoder may parse into numeric map keys,
// canonical or not.
var numberKeys = []string{
	"0", "-0", "+0", "00", "1", "01", "+1", "-1", "-01", "10", "127", "128", "-128", "-129", "255", "256",
	"9223372036854775807", "9223372036854775808", "-9223372036854775808", "18446744073709551615",
	"null", "true", " 1", "1 ", "1_0", "0x10", "1e0", "1e2", "1.0", "1.5", "0.5", ".5", "5.", "1e21", "1e+21",
	"1e20", "100000000000000000000", "1e-6", "0.000001", "1e-7", "1e-07", "123456789012345678",
	"123456789012345680", "5e-324", "1.7976931348623157e+308", "1e309", "Inf", "-Infinity", "NaN", "nan",
	"0.30000000000000004", "1.00000001", "1.0000001", "3.4028235e+38", "1.4e-45", "-1.5e-10",
}

// IsNumberKey accepts a key the decoder parses exactly when it equals
// NumberKeySpelling, the key encoding/json writes for the entry, so no two
// keys the decoder accepts for one entry both pass.
func TestNumberKeysDescribeDecoder(t *testing.T) {
	for _, key := range []reflect.Type{
		reflect.TypeFor[int](),
		reflect.TypeFor[int8](),
		reflect.TypeFor[uint8](),
		reflect.TypeFor[uint64](),
		reflect.TypeFor[FieldsInt](),
		reflect.TypeFor[float32](),
		reflect.TypeFor[float64](),
	} {
		if !ParsesMapKey(key) {
			continue
		}
		t.Run(key.String(), func(t *testing.T) {
			mapType := reflect.MapOf(key, reflect.TypeFor[string]())
			entries := map[any]string{} // entry → the key spelled as its number
			for _, text := range numberKeys {
				data, err := json.Marshal(map[string]string{text: text})
				if err != nil {
					t.Fatal(err)
				}
				m := reflect.New(mapType)
				if json.Unmarshal(data, m.Interface()) != nil {
					continue
				}
				entry := m.Elem().MapKeys()[0]
				spelling, ok := NumberKeySpelling(key, text)
				single := reflect.MakeMap(reflect.MapOf(key, reflect.TypeFor[int]()))
				single.SetMapIndex(entry, reflect.ValueOf(0))
				written, err := json.Marshal(single.Interface())
				switch {
				case entry.CanFloat() && (math.IsNaN(entry.Float()) || math.IsInf(entry.Float(), 0)):
					if ok || IsNumberKey(key, text) {
						t.Errorf("key %q names %v, which has no spelling, yet NumberKeySpelling = %q, %v", text, entry, spelling, ok)
					}
					continue
				case err != nil || !ok:
					t.Fatalf("key %q: spelling %q, %v; encoding/json wrote %s, %v", text, spelling, ok, written, err)
				case entry.CanFloat() && entry.Float() == 0:
					// JavaScript writes negative zero as 0, where Go writes -0.
					if spelling != "0" {
						t.Errorf("key %q names zero, spelled %q, want 0", text, spelling)
					}
				case string(written) != `{"`+spelling+`":0}`:
					t.Errorf("key %q: spelling %q, but encoding/json writes the entry as %s", text, spelling, written)
				}
				if got := IsNumberKey(key, text); got != (spelling == text) {
					t.Errorf("IsNumberKey(%q) = %v, but it names the entry spelled %q", text, got, spelling)
				}
				mapKey := entry.Interface()
				if entry.CanFloat() && entry.Float() == 0 {
					mapKey = 0.0 // negative zero names the zero entry
				}
				if IsNumberKey(key, text) {
					if other, ok := entries[mapKey]; ok {
						t.Errorf("keys %q and %q both name entry %v and both count as spelled", other, text, entry)
					}
					entries[mapKey] = text
				}
			}
		})
	}
}

// The expected spellings are JavaScript's Number.prototype.toString, which
// JSON.stringify uses for keys.
func TestAppendFloatKeyWritesJavaScriptNumbers(t *testing.T) {
	for _, tc := range []struct {
		f    float64
		bits int
		want string
	}{
		{1, 64, "1"},
		{-1.5, 64, "-1.5"},
		{math.Float64frombits(0x3fd3333333333334), 64, "0.30000000000000004"}, // 0.1 + 0.2
		{1e21, 64, "1e+21"},
		{1e20, 64, "100000000000000000000"},
		{123456789012345678, 64, "123456789012345680"},
		{0.000001, 64, "0.000001"},
		{1e-7, 64, "1e-7"},
		{-1.5e-10, 64, "-1.5e-10"},
		{5e-324, 64, "5e-324"},
		{math.MaxFloat64, 64, "1.7976931348623157e+308"},
		{math.Copysign(0, -1), 64, "0"},
		{float64(float32(1.0000001)), 32, "1.0000001"},
		{float64(float32(1e-7)), 32, "1e-7"},
	} {
		got, ok := appendFloatKey(nil, tc.f, tc.bits)
		if !ok || string(got) != tc.want {
			t.Errorf("appendFloatKey(%v, %d) = %q, %v, want %q", tc.f, tc.bits, got, ok, tc.want)
		}
	}
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got, ok := appendFloatKey(nil, f, 64); ok {
			t.Errorf("appendFloatKey(%v) = %q, want no spelling", f, got)
		}
	}
	// Beyond these, encoding/json writes every nonzero finite float the same way.
	values := []float64{1e-6, 1e21, math.SmallestNonzeroFloat64, math.MaxFloat32, 0.1, 2.5e-8, 9.999999e20}
	for i := range 2000 {
		values = append(values, math.Float64frombits(uint64(i)*0x9e3779b97f4a7c15))
	}
	for _, f := range values {
		if f == 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		for _, bits := range []int{32, 64} {
			var value any = f
			if bits == 32 {
				if f32 := float32(f); f32 != 0 && !math.IsInf(float64(f32), 0) {
					value = f32
				} else {
					continue
				}
			}
			want, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := appendFloatKey(nil, reflect.ValueOf(value).Float(), bits); string(got) != string(want) {
				t.Errorf("appendFloatKey(%v, %d) = %s, encoding/json writes %s", value, bits, got, want)
			}
		}
	}
}

func TestQuoteKey(t *testing.T) {
	long := strings.Repeat("é", 64)
	for _, tc := range []struct{ key, want string }{
		{"role", `"role"`},
		{"a\"b\n", `"a\"b\n"`},
		{long, strconv.Quote(long)},
		{long + "x", strconv.Quote(long) + "..."},
		{strings.Repeat("a", 1<<20), strconv.Quote(strings.Repeat("a", 64)) + "..."},
		{"\xff" + strings.Repeat("a", 70), strconv.Quote("\xff"+strings.Repeat("a", 63)) + "..."},
	} {
		if got := QuoteKey(tc.key); got != tc.want {
			t.Errorf("QuoteKey(%.20q) = %.80s, want %.80s", tc.key, got, tc.want)
		}
	}
}

func TestObjectMembers(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		members    []Member
		rest       string
	}{
		{"members in order", `{"b":1.50,"a":{"x":1}}`, []Member{{Name: "b", Value: json.RawMessage(`1.50`)}, {Name: "a", Value: json.RawMessage(`{"x":1}`)}}, ""},
		{"repeated key", `{"a":1,"a":2}`, []Member{{Name: "a", Value: json.RawMessage(`1`)}, {Name: "a", Value: json.RawMessage(`2`)}}, ""},
		{"escaped key", `{"r\u006fle":"x"}`, []Member{{Name: "role", Value: json.RawMessage(`"x"`)}}, ""},
		{"surrogate key", `{"\ud800":1}`, []Member{{Name: "\ufffd", Value: json.RawMessage(`1`)}}, ""},
		{"whitespace", " { \"a\" : [ 1 ] ,\n\"b\":\t\"x\" } ", []Member{{Name: "a", Value: json.RawMessage(`[ 1 ]`)}, {Name: "b", Value: json.RawMessage(`"x"`)}}, " "},
		{"empty", `{}`, nil, ""},
		{"trailing value", `{"a":1} 2`, []Member{{Name: "a", Value: json.RawMessage(`1`)}}, " 2"},
		{"trailing garbage", `{}x`, nil, "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members, rest, ok := ObjectMembers([]byte(tc.data))
			if !ok || !slices.EqualFunc(members, tc.members, func(a, b Member) bool {
				return a.Name == b.Name && bytes.Equal(a.Value, b.Value)
			}) || string(rest) != tc.rest {
				t.Errorf("ObjectMembers(%s) = %+v, %q, %v, want %+v, %q", tc.data, members, rest, ok, tc.members, tc.rest)
			}
			for _, m := range members {
				if m.Offset < 0 || m.Offset+len(m.Value) > len(tc.data) || tc.data[m.Offset:m.Offset+len(m.Value)] != string(m.Value) {
					t.Errorf("ObjectMembers(%s): value %s is not at offset %d", tc.data, m.Value, m.Offset)
				}
			}
		})
	}
	for _, data := range []string{``, `  `, `null`, `[]`, `"a"`, `{`, `{"a":1`, `{"a":}`, `{"a" 1}`, `{"a":1 "b":2}`, `{1:2}`, `{"a":1,}`} {
		if members, rest, ok := ObjectMembers([]byte(data)); ok {
			t.Errorf("ObjectMembers(%q) = %+v, %q, true, want false", data, members, rest)
		}
	}
}
