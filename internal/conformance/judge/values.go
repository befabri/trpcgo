package judge

import (
	"encoding/json"
	"math"
	"math/big"
	"math/rand/v2"
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
)

// samples holds the values of the types that reflect cannot fill in a useful
// way: those with unexported fields or a format of their own.
var samples = make(map[reflect.Type][]reflect.Value)

// Samples sets the values of T.
func Samples[T any](values ...T) {
	list := make([]reflect.Value, len(values))
	for i := range values {
		list[i] = reflect.ValueOf(&values[i]).Elem()
	}
	samples[reflect.TypeFor[T]()] = list
}

func init() {
	Samples(time.Time{}, time.Date(2026, 1, 2, 3, 4, 5, 600, time.UTC), time.Date(1999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -3600)))
	Samples(json.RawMessage(`{"a":[1,null]}`), json.RawMessage(`"text"`), json.RawMessage(`null`), json.RawMessage(`0`))
	Samples(json.Number("0"), json.Number("12"), json.Number("-1.5"))
	Samples(*big.NewInt(0), *big.NewInt(-7), *new(big.Int).Lsh(big.NewInt(1), 100))
	Samples(netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1%eth0"), netip.Addr{})
	Samples(netip.MustParsePrefix("192.0.2.0/24"), netip.Prefix{})
	Samples(net.ParseIP("192.0.2.1"), net.ParseIP("2001:db8::1"), net.IP{})
	Samples(url.URL{User: url.User("")}, url.URL{Scheme: "https", Host: "example.com", Path: "/a b", RawQuery: "q=1", User: url.User("me")})
}

// integers are the values an integer of any kind is filled with, where they
// fit. Go's int is written as a JavaScript number, so int and uint stay within
// the integers JavaScript holds exactly. The least int64 is left out: a schema
// accepts it, and JavaScript writes it as a number just out of range.
var integers = []int64{0, 0, 1, 1, 2, 3, 5, 10, -1, -2, 100, 127, -128, 255, 32767, 65535, math.MaxInt32, math.MaxUint32, 1<<53 - 1, -(1<<53 - 1), math.MaxInt64}

var floats = []float64{0, 1, 2, 3, 1.5, -2.25, 0.1, 1e21, 1e-7, 100}

var strs = []string{"", "a", "abc", "abcdef", "me@example.com", "http://example.com/x", "admin", "editor", "low", "high", "null", "1", "héllo 😀", "a\"b\\c\nd", "192.0.2.1", "f47ac10b-58cc-4372-a567-0e02b2c3d479"}

const maxDepth = 5

// fill gives v, which is settable, a value.
//
// The generated types say that a list is a list and that an optional field is
// left out, never null. A nil slice, a nil map and a nil pointer in a field
// without omitempty are written as null all the same, and struct-tags.md says
// what to do about it. fill leaves those out.
//
// JavaScript cannot spell an integer key beyond 1<<53 as a number, so a type
// with number keys does not describe one.
func fill(v reflect.Value, r *rand.Rand, depth int) {
	t := v.Type()
	if list, ok := samples[t]; ok {
		v.Set(list[r.IntN(len(list))])
		return
	}
	switch t.Kind() {
	case reflect.Bool:
		v.SetBool(r.IntN(2) == 1)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		for {
			n := integers[r.IntN(len(integers))]
			if exact := n <= 1<<53-1 && n >= -(1<<53-1); !v.OverflowInt(n) && (exact || t.Kind() == reflect.Int64) {
				v.SetInt(n)
				return
			}
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if t.Kind() == reflect.Uint64 && r.IntN(12) == 0 {
			v.SetUint(math.MaxUint64)
			return
		}
		for {
			n := integers[r.IntN(len(integers))]
			if n >= 0 && n <= 1<<53-1 && !v.OverflowUint(uint64(n)) {
				v.SetUint(uint64(n))
				return
			}
		}
	case reflect.Float32, reflect.Float64:
		v.SetFloat(floats[r.IntN(len(floats))])
	case reflect.String:
		v.SetString(strs[r.IntN(len(strs))])
	case reflect.Interface:
		if t.NumMethod() == 0 {
			if value := []any{nil, "text", 1.5, true, map[string]any{"a": nil}, []any{"x"}}[r.IntN(6)]; value != nil {
				v.Set(reflect.ValueOf(value))
			}
		}
	case reflect.Pointer:
		if depth < maxDepth && r.IntN(4) > 0 {
			v.Set(reflect.New(t.Elem()))
			fill(v.Elem(), r, depth+1)
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(t, 0, 0))
		for range length(r, depth) {
			value := reflect.New(t.Elem()).Elem()
			fill(value, r, depth+1)
			v.Set(reflect.Append(v, value))
		}
	case reflect.Array:
		for i := range v.Len() {
			fill(v.Index(i), r, depth+1)
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(t))
		for range length(r, depth) {
			key, value := reflect.New(t.Key()).Elem(), reflect.New(t.Elem()).Elem()
			fill(key, r, depth+1)
			for key.CanInt() && (key.Int() > 1<<53-1 || key.Int() < -(1<<53-1)) || key.CanUint() && key.Uint() > 1<<53-1 {
				fill(key, r, depth+1)
			}
			fill(value, r, depth+1)
			v.SetMapIndex(key, value)
		}
	case reflect.Struct:
		for i := range t.NumField() {
			f, field := t.Field(i), v.Field(i)
			if f.Anonymous && f.Type.Kind() == reflect.Struct && !f.IsExported() {
				fill(field, r, depth+1)
				continue
			}
			if !f.IsExported() {
				continue
			}
			fill(field, r, depth+1)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if field.Kind() == reflect.Pointer && field.IsNil() && (f.Anonymous && name == "" || leavesOut(f)) && !required(f) {
				continue
			}
			for tries := 0; tries < 20 && leavesOut(f) && required(f) && empty(field); tries++ {
				fill(field, r, depth+1)
			}
			point(field, r, depth)
			_, rules, _ := strings.Cut(f.Tag.Get("validate"), "dive")
			pointElements(field, strings.TrimPrefix(rules, ","), r, depth)
		}
	}
}

// pointElements makes no element of v nil that rules, those after dive, reject.
// The generated type leaves null out there, and Go sends one all the same where
// the validator never comes, as inside a map without dive.
func pointElements(v reflect.Value, rules string, r *rand.Rand, depth int) {
	if rules == "" {
		return
	}
	if keys, rest, ok := strings.Cut(rules, "endkeys"); ok && strings.HasPrefix(keys, "keys") {
		rules = strings.TrimPrefix(rest, ",")
	}
	own, below, _ := strings.Cut(rules, "dive")
	if own == "" || strings.HasPrefix(own, "omit") {
		own = "" // These rules accept nil.
	}
	each := func(element reflect.Value) {
		if own != "" {
			point(element, r, depth)
		}
		for element.Kind() == reflect.Pointer && !element.IsNil() {
			element = element.Elem()
		}
		pointElements(element, strings.TrimPrefix(below, ","), r, depth)
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			each(v.Index(i))
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			element := reflect.New(v.Type().Elem()).Elem()
			element.Set(v.MapIndex(key))
			each(element)
			v.SetMapIndex(key, element)
		}
	}
}

// point makes no pointer in v's chain of pointers nil.
func point(v reflect.Value, r *rand.Rand, depth int) {
	for ; v.Kind() == reflect.Pointer && depth < maxDepth*2; v = v.Elem() {
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), r, depth+1)
		}
	}
}

// required reports whether a rule makes f present, whatever its json tag
// leaves out.
func required(f reflect.StructField) bool {
	rules, _, _ := strings.Cut(f.Tag.Get("validate"), "dive")
	return slices.Contains(strings.Split(rules, ","), "required")
}

func empty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	}
	return v.IsZero()
}

func length(r *rand.Rand, depth int) int {
	if depth >= maxDepth {
		return 0
	}
	return r.IntN(4)
}

// leavesOut reports whether encoding/json leaves out a nil pointer in f.
func leavesOut(f reflect.StructField) bool {
	_, options, _ := strings.Cut(f.Tag.Get("json"), ",")
	return strings.Contains(options, "omit")
}
