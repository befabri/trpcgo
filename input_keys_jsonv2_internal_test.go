// The json/v2 API needs the go1.27 language version in a go1.26 module.

//go:build goexperiment.jsonv2 && go1.27

package trpcgo

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"
)

// decodeJSONv2 decodes with v1 semantics except that names must be unique
// and match exactly, the rules strict input adds to the v1 decoder.
func decodeJSONv2(raw string, typ reflect.Type) error {
	return jsonv2.Unmarshal([]byte(raw), reflect.New(typ).Interface(),
		jsonv1.DefaultOptionsV1(),
		jsonv2.RejectUnknownMembers(true),
		jsonv2.MatchCaseInsensitiveNames(false),
		jsontext.AllowDuplicateNames(false))
}

type (
	keysEmbedOption struct {
		Role keysRole `json:",embed"`
		Kind KeysKind `json:"kind"`
	}
	keysFallback struct {
		Kind KeysKind       `json:"kind"`
		Rest map[string]any `json:",embed"`
	}
	keysCaseStrictFallback struct {
		Role string            `json:"role,case:strict"`
		Rest map[string]string `json:",embed"`
	}
)

var jsonv2KeyCases = []strictKeyCase{
	{"embedded struct field", reflect.TypeFor[keysEmbedOption](), `{"role":"a","kind":{"kind":"b"}}`, nil, "", sameAsJSONv2},
	{"embedded struct case variant", reflect.TypeFor[keysEmbedOption](), `{"ROLE":"a"}`, nil, `key "ROLE" must be spelled "role"`, sameAsJSONv2},
	{"embedded struct repeated key", reflect.TypeFor[keysEmbedOption](), `{"role":"a","role":"b"}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"fallback member", reflect.TypeFor[keysFallback](), `{"zz":{"a":1,"A":2}}`, nil, "", sameAsJSONv2},
	{"repeated fallback member", reflect.TypeFor[keysFallback](), `{"zz":1,"zz":2}`, nil, `duplicate key "zz" in input`, sameAsJSONv2},
	{"repeated key inside a fallback member", reflect.TypeFor[keysFallback](), `{"zz":{"a":1,"a":2}}`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"field beside a fallback", reflect.TypeFor[keysFallback](), `{"kind":{"KIND":"a"}}`, nil, `key "KIND" must be spelled "kind"`, sameAsJSONv2},
	{"float keys naming one entry", reflect.TypeFor[map[float64]int](), `{"1":1,"1.0":2}`, nil, `key "1.0" must be spelled "1"`, sameAsJSONv2},
	{"float keys as JavaScript writes them", reflect.TypeFor[map[float64]int](), `{"1":1,"0.5":2,"1e+21":3}`, nil, "", sameAsJSONv2},
	{"float key with a fraction of zero", reflect.TypeFor[map[float64]int](), `{"1.0":1}`, nil, `key "1.0" must be spelled "1"`, jsonv2AcceptsNumberSpelling},
	{"case:strict key collected by a fallback", reflect.TypeFor[keysCaseStrictFallback](), `{"ROLE":"x"}`, nil, "", sameAsJSONv2},
}

// Strict input accepts exactly what json/v2 accepts with exact, unique names,
// which also rejects two keys naming one map entry and a repeated key in the
// elements past a fixed array's length. Reserved keys are a tRPC rule json/v2
// does not know.
func TestStrictInputKeysMatchJSONv2(t *testing.T) {
	r := NewRouter()
	for _, tt := range append(strictKeyCases, jsonv2KeyCases...) {
		if tt.reserve != nil {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			assertStrictKeys(t, r, tt)
			strictErr := r.decodeRawInput(reflect.New(tt.typ), jsonv1.RawMessage(tt.raw), nil, inputKeyPlan(tt.typ))
			v2Err := decodeJSONv2(tt.raw, tt.typ)
			switch tt.jsonv2 {
			case jsonv2ChecksMethodValues:
				if strictErr != nil || v2Err == nil {
					t.Fatalf("strict input error = %v, json/v2 error = %v; want only json/v2 to reject %s", strictErr, v2Err, tt.raw)
				}
				return
			case jsonv2AcceptsNumberSpelling, jsonv2AcceptsProtoKey:
				if strictErr == nil || v2Err != nil {
					t.Fatalf("strict input error = %v, json/v2 error = %v; want only strict input to reject %s", strictErr, v2Err, tt.raw)
				}
				return
			}
			if (strictErr == nil) != (v2Err == nil) {
				t.Fatalf("strict input error = %v, json/v2 error = %v for %s", strictErr, v2Err, tt.raw)
			}
		})
	}
}

// A key that selects a field only by case goes to the fallback under json/v2
// with exact names, but the v1 decoder strict input runs binds it to the
// field, so strict input rejects it.
func TestStrictInputKeysFallbackCaseVariant(t *testing.T) {
	raw := `{"KIND":{"kind":"a"}}`
	if err := decodeJSONv2(raw, reflect.TypeFor[keysFallback]()); err != nil {
		t.Fatalf("json/v2 rejected %s: %v", raw, err)
	}
	var got keysFallback
	if err := NewRouter(WithStrictInput(false)).decodeRawInput(reflect.ValueOf(&got), jsonv1.RawMessage(raw), nil, nil); err != nil || got.Kind.Kind != "a" {
		t.Fatalf("the v1 decoder did not bind KIND to kind: %+v, %v", got, err)
	}
	assertStrictKeys(t, NewRouter(), strictKeyCase{typ: reflect.TypeFor[keysFallback](), raw: raw, want: `key "KIND" must be spelled "kind"`})
}

// json/v2 parses the map key "null" as 0 and rejects it beside "0".
func TestStrictInputKeysNullIntegerKeyMatchesJSONv2(t *testing.T) {
	raw := `{"null":1,"0":2}`
	if err := decodeJSONv2(raw, reflect.TypeFor[map[int]int]()); err == nil {
		t.Fatalf("json/v2 accepted %s", raw)
	}
	typ := reflect.TypeFor[map[int]int]()
	if err := NewRouter().decodeRawInput(reflect.New(typ), jsonv1.RawMessage(raw), nil, inputKeyPlan(typ)); err == nil {
		t.Fatalf("strict input accepted %s", raw)
	}
}
