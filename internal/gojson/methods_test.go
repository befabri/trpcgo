package gojson

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"
)

type textValue struct{ N int }

func (textValue) MarshalText() ([]byte, error)  { return []byte("t"), nil }
func (*textValue) UnmarshalText(b []byte) error { return nil }

type textPointer struct{ N int }

func (*textPointer) MarshalText() ([]byte, error) { return []byte("t"), nil }
func (*textPointer) UnmarshalText(b []byte) error { return nil }

type jsonValue struct{ N int }

func (jsonValue) MarshalJSON() ([]byte, error) { return []byte("true"), nil }
func (*jsonValue) UnmarshalJSON([]byte) error  { return nil }

type jsonPointer struct{ N int }

func (*jsonPointer) MarshalJSON() ([]byte, error) { return []byte("true"), nil }
func (*jsonPointer) UnmarshalJSON([]byte) error   { return nil }

type both struct {
	textValue
	jsonValue
}

type marshalsOnly struct{ N int }

func (marshalsOnly) MarshalText() ([]byte, error) { return []byte("t"), nil }

type wrongSignature struct{ N int }

func (wrongSignature) MarshalText() string { return "" }

type embedsTime struct{ time.Time }

type embedsPointer struct{ *textPointer }

// methodsOf returns the methods of t, which is no pointer.
func methodsOf(t reflect.Type) Methods {
	if t.Kind() == reflect.Interface {
		return Methods{} // the value it holds decides
	}
	receiver := func(has func(reflect.Type) bool) Receiver {
		switch {
		case has(t):
			return ValueMethod
		case has(reflect.PointerTo(t)):
			return PointerMethod
		}
		return NoMethod
	}
	implements := func(iface reflect.Type) func(reflect.Type) bool {
		return func(t reflect.Type) bool { return t.Implements(iface) }
	}
	return Methods{
		MarshalJSON: receiver(func(t reflect.Type) bool {
			return t.Implements(jsonMarshaler) || hasJSONTextMethod(t, "MarshalJSONTo", "Encoder")
		}),
		MarshalText: receiver(func(t reflect.Type) bool {
			return t.Implements(textMarshaler) || AppendsText && t.Implements(textAppender)
		}),
		UnmarshalJSON: receiver(func(t reflect.Type) bool {
			return t.Implements(jsonUnmarshaler) || hasJSONTextMethod(t, "UnmarshalJSONFrom", "Decoder")
		}),
		UnmarshalText: receiver(implements(textUnmarshaler)),
	}
}

// Go itself says what the forms are: what it writes for a value in a struct
// and in a slice, and which JSON it reads.
func TestMethodsMatchEncodingJSON(t *testing.T) {
	for _, value := range []any{
		textValue{}, textPointer{}, jsonValue{}, jsonPointer{}, both{}, marshalsOnly{}, wrongSignature{},
		embedsTime{}, embedsPointer{new(textPointer)}, struct{ N int }{},
	} {
		typ := reflect.TypeOf(value)
		t.Run(typ.String(), func(t *testing.T) {
			methods := methodsOf(typ)
			form := func(data []byte) Form {
				switch {
				case string(data) == "true":
					return AsJSON
				case data[0] == '"' && typ != reflect.TypeFor[embedsTime]():
					return AsText
				case data[0] == '"':
					return AsJSON
				}
				return ByKind
			}
			field := reflect.New(reflect.StructOf([]reflect.StructField{{Name: "F", Type: typ}})).Elem()
			field.Field(0).Set(reflect.ValueOf(value))
			slice := reflect.Append(reflect.MakeSlice(reflect.SliceOf(typ), 0, 1), reflect.ValueOf(value))
			for addressable, holder := range map[bool]any{false: field.Interface(), true: slice.Interface()} {
				data, err := json.Marshal(holder)
				if err != nil {
					t.Fatal(err)
				}
				// {"F":x} and [x]
				inner := data[1 : len(data)-1]
				if !addressable {
					inner = data[len(`{"F":`) : len(data)-1]
				}
				got, want := methods.Sent(addressable), form(inner)
				// A pointer method makes no difference to a value in a struct,
				// and does to the same struct behind a pointer.
				if want == ByKind && got == AsJSON && !addressable && (methods.MarshalJSON == PointerMethod || methods.MarshalText == PointerMethod) {
					continue
				}
				if got != want {
					t.Errorf("addressable=%v: form %v, and Go writes %s", addressable, got, data)
				}
			}
			reads := func(text string) bool { return json.Unmarshal([]byte(text), reflect.New(typ).Interface()) == nil }
			want := ByKind
			switch {
			case typ == reflect.TypeFor[embedsTime](), reads("1") && reads(`"t"`):
				want = AsJSON
			case reads(`"t"`):
				want = AsText
			}
			if got := methods.Read(); got != want {
				t.Errorf("read form %v, want %v", got, want)
			}
		})
	}
}

func TestKeyFormsMatchEncodingJSON(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[textValue](), reflect.TypeFor[marshalsOnly](), reflect.TypeFor[embedsTime]()} {
		m := reflect.MakeMap(reflect.MapOf(typ, reflect.TypeFor[int]()))
		m.SetMapIndex(reflect.Zero(typ), reflect.ValueOf(1))
		_, err := json.Marshal(m.Interface())
		if text := methodsOf(typ).SentKey() == AsText; text != (err == nil) {
			t.Errorf("%v: text key %v, marshal error %v", typ, text, err)
		}
		data := `{` + strconv.Quote("2026-01-02T03:04:05Z") + `:1}`
		err = json.Unmarshal([]byte(data), reflect.New(m.Type()).Interface())
		if text := methodsOf(typ).ReadKey() == AsText; text != (err == nil) {
			t.Errorf("%v: reads a text key %v, unmarshal error %v", typ, text, err)
		}
	}
}
