package judge

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/gojson"
	"github.com/go-playground/validator/v10"
)

// own reports whether text, which the server rejects for the type t, fails on
// nothing but the types that decode themselves: in their methods, or on a
// rule that reads the value those made.
func own(t reflect.Type, text string) (result bool) {
	defer func() {
		if recover() != nil {
			result = true // A method ran on a nil embedded pointer.
		}
	}()
	value := reflect.New(t)
	if err := json.Unmarshal([]byte(text), value.Interface()); err != nil {
		// A type that decodes itself can call encoding/json for a type that
		// the input holds nowhere else.
		visible := make(map[reflect.Type]bool)
		look(t, visible)
		var kind *json.UnmarshalTypeError
		if errors.As(err, &kind) {
			return !visible[kind.Type]
		}
		var parse *time.ParseError
		if errors.As(err, &parse) || strings.Contains(err.Error(), "Time.UnmarshalJSON") {
			// The schemas know how a time is written.
			return !visible[reflect.TypeFor[time.Time]()]
		}
		var syntax *json.SyntaxError
		return !errors.As(err, &syntax) && !strings.HasPrefix(err.Error(), "json: ")
	}
	failed := fieldErrors(trpcgo.StructValidator(validator.New().Struct)(value.Interface()))
	for _, f := range failed {
		t := f.Type()
		if t == nil || !decodesItself(t) && !(f.Tag() == "unique" && holdsOwn(t)) {
			return false
		}
	}
	return len(failed) > 0
}

// holdsOwn reports whether t holds a type that decodes itself. A schema
// compares the JSON of the elements for unique, and a method can read one value
// from two spellings.
func holdsOwn(t reflect.Type) bool {
	visible := make(map[reflect.Type]bool)
	look(t, visible)
	for t := range visible {
		if decodesItself(t) {
			return true
		}
	}
	return false
}

func fieldErrors(err error) []validator.FieldError {
	if fields, ok := err.(validator.ValidationErrors); ok {
		return fields
	}
	switch err := err.(type) {
	case interface{ Unwrap() []error }:
		var all []validator.FieldError
		for _, inner := range err.Unwrap() {
			all = append(all, fieldErrors(inner)...)
		}
		return all
	case interface{ Unwrap() error }:
		return fieldErrors(err.Unwrap())
	}
	return nil
}

func decodesItself(t reflect.Type) bool {
	return t != reflect.TypeFor[time.Time]() && t != reflect.TypeFor[json.RawMessage]() && gojson.DecodesByMethod(t, false)
}

// look adds t to visible, and every type that encoding/json meets in a value
// of t, except inside a type that decodes itself.
func look(t reflect.Type, visible map[reflect.Type]bool) {
	if visible[t] {
		return
	}
	visible[t] = true
	if decodesItself(t) {
		return
	}
	switch t.Kind() {
	case reflect.Map:
		look(t.Key(), visible)
		look(t.Elem(), visible)
	case reflect.Pointer, reflect.Slice, reflect.Array:
		look(t.Elem(), visible)
	case reflect.Struct:
		for i := range t.NumField() {
			look(t.Field(i).Type, visible)
		}
	}
}
