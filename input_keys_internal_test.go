package trpcgo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/befabri/trpcgo/internal/gojson"
)

type (
	keysRole struct {
		Role string `json:"role"`
	}
	// KeysKind is exported so the decoder can allocate it behind an
	// embedded pointer.
	KeysKind struct {
		Kind string `json:"kind"`
	}
	keysUntagged struct {
		Name string
	}
	keysNested struct {
		User   keysRole            `json:"user"`
		Users  []keysRole          `json:"users"`
		Fixed  [2]keysRole         `json:"fixed"`
		ByID   map[string]keysRole `json:"byId"`
		Ptr    *keysRole           `json:"ptr"`
		Any    any                 `json:"any"`
		Counts map[string]int      `json:"counts"`
		IDs    map[int]keysRole    `json:"ids"`
	}
	keysEmbedded struct {
		keysRole
		*KeysKind
		Extra int `json:"extra"`
	}
	keysBothCases struct {
		Lower int `json:"id"`
		Upper int `json:"ID"`
	}
	keysCustom struct{}
	keysOpaque struct {
		Raw    json.RawMessage `json:"raw"`
		Custom keysCustom      `json:"custom"`
		At     time.Time       `json:"at"`
	}
	keysTree struct {
		Name     string     `json:"name"`
		Children []keysTree `json:"children"`
	}
	keysProto struct {
		Proto int `json:"__proto__"`
	}
	keysCursor struct {
		Cursor *string `json:"cursor"`
	}
	keysArrays struct {
		Maps    [1]map[int]int `json:"maps"`
		Numbers [2]int         `json:"numbers"`
		Empty   [0]keysRole    `json:"empty"`
	}
	keysCycle     *keysCycle
	keysCycleHost struct {
		Value keysCycle
	}
	keysHiddenA struct {
		Role string `json:"role"`
	}
	keysHiddenB struct {
		Kind string `json:"kind"`
	}
	keysHiddenPlain struct {
		Role string `json:"role"`
	}
	// keysHidden embeds two unexported structs with a method each, so neither
	// method is promoted, and reflect cannot call them through the fields.
	keysHidden struct {
		keysHiddenA     `json:"a"`
		keysHiddenB     `json:"b"`
		keysHiddenPlain `json:"plain"`
	}
)

func (*keysHiddenA) UnmarshalJSON([]byte) error { return nil }
func (*keysHiddenB) UnmarshalJSON([]byte) error { return nil }

func (*keysCustom) UnmarshalJSON([]byte) error { return nil }

// keysTextKey decodes a map key by its text, so "1" and "01" stay apart.
type keysTextKey int

func (k *keysTextKey) UnmarshalText(text []byte) error {
	*k = keysTextKey(len(text))
	return nil
}

type strictKeyCase struct {
	name    string
	typ     reflect.Type
	raw     string
	reserve []string
	want    string // error message, or "" when accepted
	jsonv2  jsonv2Difference
}

// jsonv2Difference is how json/v2 with exact and unique names judges a case
// differently from strict input.
type jsonv2Difference uint8

const (
	sameAsJSONv2 jsonv2Difference = iota
	// jsonv2AcceptsNumberSpelling: json/v2 accepts a number map key that
	// JavaScript writes differently, such as "01", when no other key names
	// its entry. Strict input rejects it.
	jsonv2AcceptsNumberSpelling
	// jsonv2ChecksMethodValues: json/v2 also checks the names inside a value
	// a method decodes, which strict input leaves to the method.
	jsonv2ChecksMethodValues
	// jsonv2AcceptsProtoKey: __proto__ is a key like any other to Go.
	jsonv2AcceptsProtoKey
)

var strictKeyCases = []strictKeyCase{
	{"exact key", reflect.TypeFor[keysRole](), `{"role":"user"}`, nil, "", sameAsJSONv2},
	{"repeated key", reflect.TypeFor[keysRole](), `{"role":"user","role":"admin"}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"repeated key spelled with an escape", reflect.TypeFor[keysRole](), `{"role":"user","r\u006fle":"admin"}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"repeated long key", reflect.TypeFor[map[string]int](), `{"` + strings.Repeat("k", 70) + `":1,"` + strings.Repeat("k", 70) + `":2}`, nil, `duplicate key "` + strings.Repeat("k", 64) + `"... in input`, sameAsJSONv2},
	{"case variant", reflect.TypeFor[keysRole](), `{"ROLE":"admin"}`, nil, `key "ROLE" must be spelled "role"`, sameAsJSONv2},
	{"case variant after the field", reflect.TypeFor[keysRole](), `{"role":"user","ROLE":"admin"}`, nil, `key "ROLE" must be spelled "role"`, sameAsJSONv2},
	{"Kelvin sign", reflect.TypeFor[KeysKind](), `{"\u212aind":"x"}`, nil, "key \"\u212aind\" must be spelled \"kind\"", sameAsJSONv2},
	{"untagged field keeps its Go name", reflect.TypeFor[keysUntagged](), `{"name":"x"}`, nil, `key "name" must be spelled "Name"`, sameAsJSONv2},
	{"untagged field", reflect.TypeFor[keysUntagged](), `{"Name":"x"}`, nil, "", sameAsJSONv2},
	{"fields differing in case", reflect.TypeFor[keysBothCases](), `{"id":1,"ID":2}`, nil, "", sameAsJSONv2},
	{"key matching two fields by case", reflect.TypeFor[keysBothCases](), `{"Id":1}`, nil, `key "Id" must be spelled "id"`, sameAsJSONv2},
	{"nested struct", reflect.TypeFor[keysNested](), `{"user":{"ROLE":"admin"}}`, nil, `key "ROLE" must be spelled "role"`, sameAsJSONv2},
	{"slice of structs", reflect.TypeFor[keysNested](), `{"users":[{"role":"a"},{"role":"a","role":"b"}]}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"array of structs", reflect.TypeFor[keysNested](), `{"fixed":[{"role":"a"},{"Role":"b"}]}`, nil, `key "Role" must be spelled "role"`, sameAsJSONv2},
	{"map value", reflect.TypeFor[keysNested](), `{"byId":{"x":{"Role":"a"}}}`, nil, `key "Role" must be spelled "role"`, sameAsJSONv2},
	{"integer map key value", reflect.TypeFor[keysNested](), `{"ids":{"1":{"role":"a","role":"b"}}}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"pointer field", reflect.TypeFor[keysNested](), `{"ptr":{"role":"a","role":"b"}}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"repeated field", reflect.TypeFor[keysNested](), `{"user":{"role":"a"},"user":{"role":"b"}}`, nil, `duplicate key "user" in input`, sameAsJSONv2},
	{"interface object", reflect.TypeFor[keysNested](), `{"any":{"a":1,"a":2}}`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"interface array", reflect.TypeFor[keysNested](), `{"any":[{"a":{"b":1,"b":2}}]}`, nil, `duplicate key "b" in input`, sameAsJSONv2},
	{"interface keys differing in case", reflect.TypeFor[keysNested](), `{"any":{"A":1,"a":2}}`, nil, "", sameAsJSONv2},
	{"map keys differing in case", reflect.TypeFor[keysNested](), `{"counts":{"a":1,"A":2}}`, nil, "", sameAsJSONv2},
	{"repeated map key", reflect.TypeFor[keysNested](), `{"counts":{"a":1,"a":2}}`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"map keys decoding to one string", reflect.TypeFor[keysNested](), `{"counts":{"\ud800":1,"\udc00":2}}`, nil, "duplicate key \"\ufffd\" in input", sameAsJSONv2},
	{"embedded field", reflect.TypeFor[keysEmbedded](), `{"ROLE":"a","extra":1}`, nil, `key "ROLE" must be spelled "role"`, sameAsJSONv2},
	{"embedded pointer field", reflect.TypeFor[keysEmbedded](), `{"KIND":"a"}`, nil, `key "KIND" must be spelled "kind"`, sameAsJSONv2},
	{"repeated key beside embedded fields", reflect.TypeFor[keysEmbedded](), `{"role":"a","extra":1,"extra":2}`, nil, `duplicate key "extra" in input`, sameAsJSONv2},
	{"recursive type", reflect.TypeFor[keysTree](), `{"children":[{"children":[{"name":"x","NAME":"y"}]}]}`, nil, `key "NAME" must be spelled "name"`, sameAsJSONv2},
	{"values decoded by a method", reflect.TypeFor[keysOpaque](), `{"raw":{"a":1,"a":2},"custom":{"b":1,"B":2},"at":"2006-01-02T15:04:05Z"}`, nil, "", jsonv2ChecksMethodValues},
	{"whitespace and escapes", reflect.TypeFor[keysNested](), " { \"any\" : { \"a\\\"b\" : \"x\\\\\" , \"c\" : [ 1 , -2.5e+3 , true , null , { } , [ ] ] } ,\n\t\"counts\" : { } } ", nil, "", sameAsJSONv2},
	{"repeated key between whitespace", reflect.TypeFor[keysNested](), `{ "any" : { "a" : 1 ,  "a" : 2 } }`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"large object", reflect.TypeFor[map[string]int](), largeObject(40, ""), nil, "", sameAsJSONv2},
	{"repeated key in a large object", reflect.TypeFor[map[string]int](), largeObject(40, "k3"), nil, `duplicate key "k3" in input`, sameAsJSONv2},
	{"repeated non-ASCII key", reflect.TypeFor[map[string]int](), `{"é":1,"é":2}`, nil, `duplicate key "é" in input`, sameAsJSONv2},
	{"escaped key repeating a non-ASCII key", reflect.TypeFor[map[string]int](), `{"é":1,"\u00e9":2}`, nil, `duplicate key "é" in input`, sameAsJSONv2},
	{"keys differing in normalization", reflect.TypeFor[map[string]int](), `{"é":1,"e\u0301":2}`, nil, "", sameAsJSONv2},
	{"integer map keys naming one entry", reflect.TypeFor[keysNested](), `{"ids":{"1":{"role":"a"},"01":{"role":"b"}}}`, nil, `key "01" must be spelled "1"`, sameAsJSONv2},
	{"signed zero keys", reflect.TypeFor[map[int]int](), `{"-0":1,"+0":2}`, nil, `key "-0" must be spelled "0"`, sameAsJSONv2},
	{"escaped integer key", reflect.TypeFor[map[int8]int](), `{"1":1,"\u0030\u0031":2}`, nil, `key "01" must be spelled "1"`, sameAsJSONv2},
	{"unsigned integer keys", reflect.TypeFor[map[uint16]int](), `{"2":0,"7":1,"007":2}`, nil, `key "007" must be spelled "7"`, sameAsJSONv2},
	{"integer keys as JavaScript writes them", reflect.TypeFor[map[int]int](), `{"0":1,"-1":2,"10":3,"-9223372036854775808":4}`, nil, "", sameAsJSONv2},
	{"integer key with a leading zero", reflect.TypeFor[map[int]int](), `{"01":1,"2":2}`, nil, `key "01" must be spelled "1"`, jsonv2AcceptsNumberSpelling},
	{"integer key with a plus sign", reflect.TypeFor[map[int]int](), `{"+1":1}`, nil, `key "+1" must be spelled "1"`, jsonv2AcceptsNumberSpelling},
	{"long integer key", reflect.TypeFor[map[int]int](), `{"` + strings.Repeat("0", 100) + `1":1}`, nil, `key "` + strings.Repeat("0", 64) + `"... must be spelled "1"`, jsonv2AcceptsNumberSpelling},
	{"keys decoded by a method", reflect.TypeFor[map[keysTextKey]int](), `{"1":1,"01":2}`, nil, "", sameAsJSONv2},
	{"map input", reflect.TypeFor[map[string]int](), `{"a":1,"A":2}`, nil, "", sameAsJSONv2},
	{"repeated key in a map input", reflect.TypeFor[map[string]int](), `{"a":1,"a":2}`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"slice input", reflect.TypeFor[[]keysRole](), `[{"role":"a"},{"Role":"b"}]`, nil, `key "Role" must be spelled "role"`, sameAsJSONv2},
	{"pointer input", reflect.TypeFor[*keysRole](), `{"role":"a","role":"b"}`, nil, `duplicate key "role" in input`, sameAsJSONv2},
	{"interface input", reflect.TypeFor[any](), `{"a":1,"a":2}`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"scalar input", reflect.TypeFor[string](), `"x"`, nil, "", sameAsJSONv2},
	{"decoding errors come first", reflect.TypeFor[keysRole](), `{"role":1,"ROLE":"x"}`, nil, "invalid input type", sameAsJSONv2},
	{"reserved key", reflect.TypeFor[keysCursor](), `{"cursor":"a","direction":"forward"}`, []string{"direction"}, "", sameAsJSONv2},
	{"repeated reserved key", reflect.TypeFor[keysCursor](), `{"cursor":"a","direction":"forward","direction":"backward"}`, []string{"direction"}, `duplicate key "direction" in input`, sameAsJSONv2},
	{"repeated key in a reserved key's value", reflect.TypeFor[keysCursor](), `{"cursor":"a","direction":{"x":1,"x":2}}`, []string{"direction"}, `duplicate key "x" in input`, sameAsJSONv2},
	{"elements past a fixed array's length", reflect.TypeFor[keysNested](), `{"fixed":[{"role":"a"},{"role":"b"},{"ROLE":"c","x":1}]}`, nil, "", sameAsJSONv2},
	{"repeated key past a fixed array's length", reflect.TypeFor[keysNested](), `{"fixed":[{"role":"a"},{"role":"b"},{"x":1,"x":2}]}`, nil, `duplicate key "x" in input`, sameAsJSONv2},
	{"integer map keys past a fixed array's length", reflect.TypeFor[keysArrays](), `{"maps":[{"1":1},{"not-integer":1,"01":2}]}`, nil, "", sameAsJSONv2},
	{"scalars past a fixed array's length", reflect.TypeFor[keysArrays](), `{"numbers":[1,2,{"a":1,"A":2},[{}]]}`, nil, "", sameAsJSONv2},
	{"repeated key past a fixed array of scalars", reflect.TypeFor[keysArrays](), `{"numbers":[1,2,[{"a":1,"a":2}]]}`, nil, `duplicate key "a" in input`, sameAsJSONv2},
	{"zero-length array", reflect.TypeFor[keysArrays](), `{"empty":[{"ROLE":"a"}]}`, nil, "", sameAsJSONv2},
	{"pointer type that reaches itself", reflect.TypeFor[keysCycleHost](), `{"Value":null}`, nil, "", sameAsJSONv2},
	{"prototype map key", reflect.TypeFor[map[string]int](), `{"a":1,"__proto__":2}`, nil, `key "__proto__" is not allowed in input`, jsonv2AcceptsProtoKey},
	{"escaped prototype map key", reflect.TypeFor[keysNested](), `{"counts":{"\u005f_proto__":2}}`, nil, `key "__proto__" is not allowed in input`, jsonv2AcceptsProtoKey},
	{"prototype key in an interface", reflect.TypeFor[keysNested](), `{"any":[{"__proto__":{"admin":true}}]}`, nil, `key "__proto__" is not allowed in input`, jsonv2AcceptsProtoKey},
	{"prototype key of a key decoded by a method", reflect.TypeFor[map[keysTextKey]int](), `{"__proto__":1}`, nil, `key "__proto__" is not allowed in input`, jsonv2AcceptsProtoKey},
	{"field named as the prototype", reflect.TypeFor[keysProto](), `{"__proto__":1}`, nil, "", sameAsJSONv2},
	{"unexported embedded struct without methods", reflect.TypeFor[keysHidden](), `{"plain":{"role":"a","ROLE":"b"}}`, nil, `key "ROLE" must be spelled "role"`, sameAsJSONv2},
}

// largeObject returns an object with n distinct keys, then repeat if set.
func largeObject(n int, repeat string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i := range n {
		fmt.Fprintf(&b, `"k%d":%d,`, i, i)
	}
	if repeat != "" {
		fmt.Fprintf(&b, `%q:0,`, repeat)
	}
	return strings.TrimSuffix(b.String(), ",") + "}"
}

func TestStrictInputKeys(t *testing.T) {
	r := NewRouter()
	for _, tt := range strictKeyCases {
		t.Run(tt.name, func(t *testing.T) { assertStrictKeys(t, r, tt) })
	}
}

func assertStrictKeys(t *testing.T, r *Router, tt strictKeyCase) {
	t.Helper()
	err := r.decodeRawInput(reflect.New(tt.typ), json.RawMessage(tt.raw), tt.reserve, inputKeyPlan(tt.typ))
	if tt.want == "" {
		if err != nil {
			t.Fatalf("decodeRawInput(%s) = %v, want success", tt.raw, err)
		}
		return
	}
	trpcErr, ok := errors.AsType[*Error](err)
	if !ok || trpcErr.Code != CodeBadRequest || trpcErr.Message != tt.want {
		t.Fatalf("decodeRawInput(%s) = %v, want BAD_REQUEST %q", tt.raw, err, tt.want)
	}
}

func TestLenientInputKeepsGoDecoding(t *testing.T) {
	r := NewRouter(WithStrictInput(false))
	var got keysRole
	if err := r.decodeRawInput(reflect.ValueOf(&got), json.RawMessage(`{"role":"user","ROLE":"admin","role":"guest"}`), nil, inputKeyPlan(reflect.TypeFor[keysRole]())); err != nil {
		t.Fatal(err)
	}
	if got.Role != "guest" {
		t.Errorf("role = %q, want the last matching key's value", got.Role)
	}
}

func TestInputKeyPlan(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[string](),
		reflect.TypeFor[[]int](),
		reflect.TypeFor[[][]string](),
		reflect.TypeFor[time.Time](),
		reflect.TypeFor[*time.Time](),
		reflect.TypeFor[json.RawMessage](),
		reflect.TypeFor[keysCustom](),
		reflect.TypeFor[[]keysCustom](),
		reflect.TypeFor[error](),
	} {
		if plan := inputKeyPlan(typ); plan != nil {
			t.Errorf("inputKeyPlan(%v) = %+v, want nil: the input holds no object the check reads", typ, plan)
		}
	}
	tree := inputKeyPlan(reflect.TypeFor[keysTree]())
	if tree == nil || tree.fields["children"].elem != tree {
		t.Fatalf("inputKeyPlan(keysTree) does not refer back to itself: %+v", tree)
	}
	// The elements past an array's length are walked even when the ones the
	// decoder keeps hold no object.
	if plan := inputKeyPlan(reflect.TypeFor[[2]int]()); plan == nil || plan.length != 2 || plan.elem != nil {
		t.Errorf("inputKeyPlan([2]int) = %+v, want a list plan of length 2 without an element plan", plan)
	}
}

// Building a plan for a pointer type that reaches itself ends, as does the
// registration that builds it.
func TestInputKeyPlanPointerCycle(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, typ := range []reflect.Type{reflect.TypeFor[keysCycle](), reflect.TypeFor[keysCycleHost](), reflect.TypeFor[[]keysCycle]()} {
			inputKeyPlan(typ)
			reservedInputKeys(ProcedureSubscription, typ)
		}
		// encoding/json never finishes decoding a value into such a type, so
		// no procedure may take one as input.
		for _, register := range []func(*Router) error{
			func(r *Router) error {
				return Subscribe(r, "cycle", func(context.Context, keysCycle) (<-chan int, error) { return nil, nil })
			},
			func(r *Router) error {
				return Mutation(r, "host", func(context.Context, []keysCycleHost) (int, error) { return 0, nil })
			},
		} {
			if err := register(NewRouter()); err == nil || !strings.Contains(err.Error(), "points only to itself") {
				t.Errorf("registering an input that decodes through a pointer to itself: %v", err)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("planning a pointer type that reaches itself did not end")
	}
}

// A client controls how deep its input nests, up to encoding/json's limit of
// 10000 levels, so the walk keeps off the goroutine's stack: strict input
// checks every request with a typed input.
func TestCheckInputKeysKeepsOffTheStack(t *testing.T) {
	raw := []byte(strings.Repeat(`{"k":[`, 4900) + `{"k":1,"k":2}` + strings.Repeat(`]}`, 4900))
	plan := inputKeyPlan(reflect.TypeFor[map[string]any]())
	done := make(chan int64)
	var err error
	go func() {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		err = checkInputKeys(plan, raw)
		runtime.ReadMemStats(&after)
		done <- int64(after.StackInuse) - int64(before.StackInuse)
	}()
	if stack := <-done; stack > 1<<20 {
		t.Fatalf("checking a 4900-level input grew the stack by %d KiB", stack>>10)
	}
	if trpcErr, ok := errors.AsType[*Error](err); !ok || trpcErr.Message != `duplicate key "k" in input` {
		t.Fatalf("err = %v, want the repeated key at the deepest level", err)
	}
}

// A client decides how many keys an object holds. Comparing each key with
// every key before it would cost seconds of CPU for one megabyte.
func TestCheckInputKeysWideObject(t *testing.T) {
	var raw strings.Builder
	raw.WriteByte('{')
	for i := range 120_000 {
		if i > 0 {
			raw.WriteByte(',')
		}
		fmt.Fprintf(&raw, `"k%d":1`, i)
	}
	raw.WriteByte('}')
	plan := inputKeyPlan(reflect.TypeFor[map[string]any]())
	start := time.Now()
	if err := checkInputKeys(plan, []byte(raw.String())); err != nil {
		t.Fatal(err)
	}
	// About 50 ms; a search through the earlier keys for each key takes far
	// longer than the bound on any machine.
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("checking %d distinct keys took %v", 120_000, elapsed)
	}
	repeated := raw.String()[:raw.Len()-1] + `,"k7":2}`
	if trpcErr, ok := errors.AsType[*Error](checkInputKeys(plan, []byte(repeated))); !ok || trpcErr.Message != `duplicate key "k7" in input` {
		t.Fatal("a key repeated after many others was not found")
	}
}

// The walk reads JSON the decoder accepted; anything else ends it.
func TestCheckInputKeysRejectsUnexpectedJSON(t *testing.T) {
	for _, raw := range []string{``, `{`, `{"a":1`, `{"a" 1}`, `{"a":1 "b":2}`, `[{"role":"a"} {}]`, `{"a":"x}`, `{"a":}`, `[`} {
		err := checkInputKeys(inputKeyPlan(reflect.TypeFor[map[string]any]()), []byte(raw))
		if trpcErr, ok := errors.AsType[*Error](err); !ok || trpcErr.Code != CodeParseError {
			t.Errorf("checkInputKeys(%q) = %v, want PARSE_ERROR", raw, err)
		}
	}
}

// Go 1.27's default decoder parses the map key "null" as 0, as it parses a
// quoted null integer; the original decoder rejects it.
func TestStrictInputKeysNullIntegerKey(t *testing.T) {
	want := strictKeyCase{typ: reflect.TypeFor[map[int]int](), raw: `{"null":1}`, want: "invalid input type"}
	if json.Unmarshal([]byte(`{"null":1}`), new(map[int]int)) == nil {
		want.want = `key "null" must be spelled "0"`
	}
	assertStrictKeys(t, NewRouter(), want)
}

// Go 1.27's default decoder parses float map keys with strconv's syntax, so
// many spellings name one entry; the original decoder rejects such maps.
func TestStrictInputKeysFloatKeys(t *testing.T) {
	r := NewRouter()
	for raw, want := range map[string]string{
		`{"1":1,"0.5":2,"-2.5":3,"1e+21":4,"1e-7":5,"0.000001":6}`: "",
		`{"1.0":1}`:        `key "1.0" must be spelled "1"`,
		`{"1":1,"1e0":2}`:  `key "1e0" must be spelled "1"`,
		`{"1e21":1}`:       `key "1e21" must be spelled "1e+21"`,
		`{"0.0000001":1}`:  `key "0.0000001" must be spelled "1e-7"`,
		`{"-0":1}`:         `key "-0" must be spelled "0"`,
		`{"0x1p-2":1}`:     `key "0x1p-2" must be spelled "0.25"`,
		`{"NaN":1}`:        `key "NaN" must be a finite number`,
		`{"-Infinity":1}`:  `key "-Infinity" must be a finite number`,
		`{"1.00000001":1}`: `key "1.00000001" must be spelled "1.00000001"`,
	} {
		for _, typ := range []reflect.Type{reflect.TypeFor[map[float64]int](), reflect.TypeFor[map[float32]int]()} {
			tt := strictKeyCase{typ: typ, raw: raw, want: want}
			switch {
			case !gojson.FloatMapKeys:
				tt.want = "invalid input type"
			case typ.Key().Kind() == reflect.Float32 && raw == `{"1.00000001":1}`:
				tt.want = `key "1.00000001" must be spelled "1"`
			case typ.Key().Kind() == reflect.Float64 && raw == `{"1.00000001":1}`:
				tt.want = ""
			}
			t.Run(typ.String()+raw, func(t *testing.T) { assertStrictKeys(t, r, tt) })
		}
	}
}

// Go 1.27's default decoder honors case:strict, so a key that only folds to
// such a field is an unknown member its fallback collects. The original
// decoder ignores the option and binds the key to the field.
func TestStrictInputKeysCaseStrictField(t *testing.T) {
	type caseStrict struct {
		Role  string            `json:"role,case:strict"`
		Extra map[string]string `json:",embed"`
	}
	r := NewRouter()
	for raw, foldedWant := range map[string]string{
		`{"ROLE":"x"}`:            `key "ROLE" must be spelled "role"`,
		`{"role":"a","Role":"b"}`: `key "Role" must be spelled "role"`,
	} {
		tt := strictKeyCase{typ: reflect.TypeFor[caseStrict](), raw: raw}
		if !gojson.CaseStrictOption {
			tt.want = foldedWant
		}
		assertStrictKeys(t, r, tt)
	}
}

// The original decoder binds a tagged unexported embedded struct and decodes
// it by its kind, since reflect cannot call its method, so its keys are
// checked like any struct's. Go 1.27's default decoder ignores such a field
// when its type has a method, and strict decoding rejects the key.
func TestStrictInputKeysUnexportedEmbeds(t *testing.T) {
	r := NewRouter()
	for raw, want := range map[string]string{
		`{"a":{"role":"x","ROLE":"y"}}`: `key "ROLE" must be spelled "role"`,
		`{"b":{"kind":"x","kind":"y"}}`: `duplicate key "kind" in input`,
		`{"a":{"role":"x"}}`:            "",
	} {
		if gojson.SkipsMethodEmbeds {
			want = "unknown field in input"
		}
		assertStrictKeys(t, r, strictKeyCase{typ: reflect.TypeFor[keysHidden](), raw: raw, want: want})
	}
}
