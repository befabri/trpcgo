package gojson

import (
	"bytes"
	"encoding/json"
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
		{"members in order", `{"b":1.50,"a":{"x":1}}`, []Member{{"b", json.RawMessage(`1.50`)}, {"a", json.RawMessage(`{"x":1}`)}}, ""},
		{"repeated key", `{"a":1,"a":2}`, []Member{{"a", json.RawMessage(`1`)}, {"a", json.RawMessage(`2`)}}, ""},
		{"escaped key", `{"r\u006fle":"x"}`, []Member{{"role", json.RawMessage(`"x"`)}}, ""},
		{"surrogate key", `{"\ud800":1}`, []Member{{"\ufffd", json.RawMessage(`1`)}}, ""},
		{"whitespace", " { \"a\" : [ 1 ] } ", []Member{{"a", json.RawMessage(`[ 1 ]`)}}, " "},
		{"empty", `{}`, nil, ""},
		{"trailing value", `{"a":1} 2`, []Member{{"a", json.RawMessage(`1`)}}, " 2"},
		{"trailing garbage", `{}x`, nil, "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members, rest, ok := ObjectMembers([]byte(tc.data))
			if !ok || !slices.EqualFunc(members, tc.members, func(a, b Member) bool {
				return a.Name == b.Name && bytes.Equal(a.Value, b.Value)
			}) || string(rest) != tc.rest {
				t.Errorf("ObjectMembers(%s) = %q, %q, %v, want %q, %q", tc.data, members, rest, ok, tc.members, tc.rest)
			}
		})
	}
	for _, data := range []string{``, `  `, `null`, `[]`, `"a"`, `{`, `{"a":1`, `{"a":}`, `{"a" 1}`, `{"a":1 "b":2}`, `{1:2}`, `{"a":1,}`} {
		if members, rest, ok := ObjectMembers([]byte(data)); ok {
			t.Errorf("ObjectMembers(%q) = %q, %q, true, want false", data, members, rest)
		}
	}
}
