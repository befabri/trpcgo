package judge

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/befabri/trpcgo/internal/gojson"
)

// bounds returns the declarations of two TypeScript types named Value, between
// which the generated type of t has to be: least fits into it, and it fits into
// most.
//
// JSON that Go sends shows a type that is too narrow. One that is too wide, with
// an unknown or an optional field, allows all of it. The bounds are written from
// what reflection tells of t, and share only the names of fields in JSON with the
// generator. They differ where reflection does not tell, or where more than one
// type is right.
func bounds(t reflect.Type) (least, most string) {
	declare := func(most bool) string {
		b := bounder{most: most, names: make(map[place]string)}
		value := b.typ(t, place{})
		return b.declarations.String() + "export type Value = " + value + ";"
	}
	return declare(false), declare(true)
}

type bounder struct {
	most         bool
	names        map[place]string // of the declarations
	declarations strings.Builder
}

// A place is where a type stands. typ is set for a named type, which has a
// declaration there: it can refer to itself.
type place struct {
	typ   reflect.Type
	nils  nils
	ruled bool // Rules of a field decide about nil.
}

// nils says whether lists and maps are nil in a place, which JSON writes as null.
// Go fills up a fixed array with nil ones.
type nils int

const (
	noNils    nils = iota
	maybeNils      // in a list or a map that a fixed array holds
	allNils        // in a fixed array
)

func (b *bounder) typ(t reflect.Type, at place) string {
	switch {
	case t == reflect.TypeFor[time.Time](), writesText(t):
		return "string"
	case marshals(t):
		return b.unclear()
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 && !marshals(t.Elem()):
		return "string"
	case scalar(t) != "":
		return scalar(t)
	case t.Name() == "":
		return b.composite(t, at)
	}
	// The rules of a field do not change a list that is a type of its own.
	at = place{typ: t, nils: at.nils, ruled: at.ruled && t.Kind() == reflect.Pointer}
	name, declared := b.names[at]
	if !declared {
		name = "T" + strconv.Itoa(len(b.names))
		b.names[at] = name
		fmt.Fprintf(&b.declarations, "type %s = %s; ", name, b.composite(t, at))
	}
	return name
}

// unclear is the type of a value whose form only its methods or a tag know.
func (b *bounder) unclear() string {
	if b.most {
		return "unknown"
	}
	return "never"
}

func scalar(t reflect.Type) string {
	switch kind := t.Kind(); {
	case t == reflect.TypeFor[json.Number](), reflect.Int <= kind && kind <= reflect.Float64:
		return "number"
	case kind == reflect.String:
		return "string"
	case kind == reflect.Bool:
		return "boolean"
	case kind == reflect.Interface:
		return "unknown"
	}
	return ""
}

func (b *bounder) composite(t reflect.Type, at place) string {
	switch t.Kind() {
	case reflect.Pointer:
		return b.typ(t.Elem(), at)
	case reflect.Slice:
		return b.element(t.Elem(), place{nils: min(at.nils, maybeNils), ruled: at.ruled}) + "[]"
	case reflect.Array:
		return b.element(t.Elem(), place{nils: allNils, ruled: at.ruled}) + "[]"
	case reflect.Map:
		key, value := "string", b.element(t.Elem(), place{nils: min(at.nils, maybeNils), ruled: at.ruled})
		if scalar(t.Key()) == "number" && !writesText(t.Key()) {
			key = "number"
		}
		if b.most && t.Key().PkgPath() != "" {
			// A map may lack a constant of its key, and reflection does not
			// tell whether there are any.
			key, value = key+" & {}", value+" | undefined"
		}
		return "{ [key: " + key + "]: " + value + " }"
	case reflect.Struct:
		return b.object(t, at)
	}
	return b.unclear()
}

// element returns the type of an element of a list or a map, which cannot leave
// out a nil pointer.
func (b *bounder) element(t reflect.Type, at place) string {
	null := at.nils
	if t.Kind() == reflect.Pointer {
		null = allNils
	}
	return b.orNull(t, null, at.ruled, b.typ(t, at))
}

// orNull returns ts, the type of t, with null if a nil t is written there. Either
// is right if rules decide.
func (b *bounder) orNull(t reflect.Type, nils nils, ruled bool, ts string) string {
	isNil := t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map
	if isNil && (nils == allNils && !ruled || nils != noNils && b.most) {
		return "(" + ts + " | null)"
	}
	return ts
}

// object returns the type of the struct t. A field is optional if JSON can leave
// it out. As the documentation says, one that holds a pointer is as well and has
// no null, and a rule that asks for the field makes it required.
func (b *bounder) object(t reflect.Type, at place) string {
	var members strings.Builder
	shown := make(map[string]bool)
	for _, field := range gojson.StructFields(t).List {
		f, behind := t.Field(field.Index[0]), false
		for _, i := range field.Index[1:] {
			held := f.Type
			if held.Kind() == reflect.Pointer {
				held, behind = held.Elem(), true
			}
			f = held.Field(i)
		}
		optional := ""
		if behind || (f.Type.Kind() == reflect.Pointer || leavesOut(f)) && !asksFor(f) {
			optional = "?"
		}
		fmt.Fprintf(&members, "%s%s: %s; ", quote(field.Name), optional, b.field(f, at))
		shown[field.Name] = true
	}
	if b.most { // TypeScript would allow another field, and one can only come from those.
		for _, name := range fieldNames(t, make(map[reflect.Type]bool)) {
			if !shown[name] {
				fmt.Fprintf(&members, "%s?: never; ", quote(name))
				shown[name] = true
			}
		}
	}
	return "{ " + members.String() + "}"
}

// fieldNames returns the names that the fields of the struct t and of those that it
// embeds have in Go and in their tags, whether JSON has them or not.
func fieldNames(t reflect.Type, seen map[reflect.Type]bool) (names []string) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return nil
	}
	seen[t] = true
	for f := range t.Fields() {
		if name, dropped := gojson.FieldName(f.Tag.Get("json")); name != "" && !dropped {
			names = append(names, name)
		}
		if names = append(names, f.Name); f.Anonymous {
			names = append(names, fieldNames(f.Type, seen)...)
		}
	}
	return names
}

func (b *bounder) field(f reflect.StructField, at place) string {
	_, options, _ := strings.Cut(f.Tag.Get("json"), ",")
	quoted := slices.Contains(strings.Split(options, ","), "string")
	override, _, _ := strings.Cut(f.Tag.Get("tstype"), ",")
	switch {
	case override != "", quoted && f.Type.Kind() == reflect.Pointer:
		return b.unclear()
	case quoted && scalar(f.Type) != "" && f.Type.Kind() != reflect.Interface:
		return "string"
	}
	rules := f.Tag.Get("validate")
	ts := b.typ(f.Type, place{nils: at.nils, ruled: strings.Contains(rules, "dive")})
	return b.orNull(f.Type, at.nils, rules != "" || leavesOut(f), ts)
}

// asksFor reports whether the rules of f reject a value that is not there.
func asksFor(f reflect.StructField) bool {
	for rule := range strings.SplitSeq(f.Tag.Get("validate"), ",") {
		switch rule {
		case "required":
			return true
		case "omitempty", "omitzero", "omitnil", "dive", "structonly", "nostructlevel":
			return false
		}
	}
	return false
}

// marshals reports whether encoding/json may call a method to write a value of t.
func marshals(t reflect.Type) bool {
	return hasMethod[json.Marshaler](t) || hasMethod[encoding.TextMarshaler](t) || hasMethod[encoding.TextAppender](t)
}

// writesText reports whether encoding/json writes every value of t as text.
func writesText(t reflect.Type) bool {
	return hasMethod[encoding.TextMarshaler](t) && t.Implements(reflect.TypeFor[encoding.TextMarshaler]()) && !hasMethod[json.Marshaler](t)
}

// hasMethod reports whether t or a pointer to it has the methods of I. It looks
// at a pointer or an interface no further, as JSON has what those hold.
func hasMethod[I any](t reflect.Type) bool {
	return t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && reflect.PointerTo(t).Implements(reflect.TypeFor[I]())
}
