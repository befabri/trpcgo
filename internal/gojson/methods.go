package gojson

import "reflect"

// A Receiver tells which values have a method.
type Receiver int

const (
	NoMethod Receiver = iota
	// PointerMethod is a method of the pointer type alone. The encoder calls
	// it only on a value it can take the address of.
	PointerMethod
	// ValueMethod is a method of the type itself.
	ValueMethod
)

// Methods are the methods of a type that encoding/json calls instead of
// going by the kind of a value. MarshalText stands for AppendText as well where
// [AppendsText] holds.
type Methods struct {
	MarshalJSON, MarshalText     Receiver
	UnmarshalJSON, UnmarshalText Receiver
}

// ReflectMethods returns the methods of t, which is no pointer.
func ReflectMethods(t reflect.Type) Methods {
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

// Marshals reports whether encoding/json calls a method to write a value in
// some place at least. A list of bytes that have one is no Base64.
func (m Methods) Marshals() bool { return m.MarshalJSON != NoMethod || m.MarshalText != NoMethod }

// IsBytes reports whether encoding/json writes the slice type t as Base64.
func IsBytes(t reflect.Type) bool {
	return t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 && !ReflectMethods(t.Elem()).Marshals()
}

// A Form is what a value looks like in JSON.
type Form int

const (
	ByKind Form = iota // as its kind does
	AsText             // a string that a method of its type writes or reads
	AsJSON             // any JSON, which a method of its type writes or reads
)

// Sent returns the form of a value that encoding/json writes. addressable
// reports that a pointer or a slice holds the value, so that methods of the
// pointer type apply. Where they apply in some places alone, the form is any
// JSON.
func (m Methods) Sent(addressable bool) Form {
	form := func(r Receiver, form Form) Form {
		if r == PointerMethod && !addressable {
			return AsJSON
		}
		return form
	}
	switch {
	case m.MarshalJSON != NoMethod:
		return AsJSON
	case m.MarshalText != NoMethod:
		return form(m.MarshalText, AsText)
	}
	return ByKind
}

// Read returns the form of a value that encoding/json reads where it calls
// the methods of its type; see [DecodesByMethod].
func (m Methods) Read() Form {
	switch {
	case m.UnmarshalJSON != NoMethod:
		return AsJSON
	case m.UnmarshalText != NoMethod:
		return AsText
	}
	return ByKind
}

// SentKey and ReadKey return the form of a map key that is no string.
// encoding/json calls the text methods of a key alone, and those of a pointer
// type only to read it.
func (m Methods) SentKey() Form {
	if m.MarshalText == ValueMethod {
		return AsText
	}
	return ByKind
}

func (m Methods) ReadKey() Form {
	if m.UnmarshalText != NoMethod {
		return AsText
	}
	return ByKind
}
