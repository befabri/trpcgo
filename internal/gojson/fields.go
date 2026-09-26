package gojson

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Field is a struct field encoding/json decodes an object member into.
type Field struct {
	Name  string       // the member name that selects the field exactly
	Index []int        // the path for reflect.Value.FieldByIndex
	Type  reflect.Type // the declared type, pointers included

	// ExactName reports that only the key Name selects the field, as the
	// case:strict option makes it when CaseStrictOption holds. Otherwise a
	// key with Name's FoldName selects it too when no field has that exact
	// name.
	ExactName bool

	// ByKind reports that the decoder decodes the field by its kind even
	// when its type has a decoding method: the field is an unexported
	// embedded struct that a tag names, whose methods reflect cannot call.
	ByKind bool
}

// Fields is the set of members encoding/json decodes into a struct type.
type Fields struct {
	List []Field // in index order, which decides between fields a key folds to

	// Fallback is the map or jsontext.Value field type that collects the
	// members no field matches, when EmbedOption holds and the struct
	// embeds one with the embed option. It is nil otherwise.
	Fallback reflect.Type
}

// StructFields returns the fields encoding/json decodes for struct type t.
// Embedded structs contribute their fields as the decoder promotes them: the
// shallowest field with a name wins, then the one whose name a tag gives, and
// equally deep fields with the same tag status hide each other.
func StructFields(t reflect.Type) Fields {
	type candidate struct {
		Field
		tagged bool
	}
	type embedded struct {
		typ   reflect.Type
		index []int
	}
	var found, fallbacks []candidate
	var count, nextCount map[reflect.Type]int
	visited := map[reflect.Type]bool{}
	for next := []embedded{{typ: t}}; len(next) > 0; {
		current := next
		next = nil
		count, nextCount = nextCount, map[reflect.Type]int{}
		for _, e := range current {
			if visited[e.typ] {
				continue
			}
			visited[e.typ] = true
			for i := range e.typ.NumField() {
				sf := e.typ.Field(i)
				if sf.Anonymous {
					at := sf.Type
					if at.Kind() == reflect.Pointer {
						at = at.Elem()
					}
					if !sf.IsExported() && at.Kind() != reflect.Struct {
						continue
					}
				} else if !sf.IsExported() {
					continue
				}
				tag := sf.Tag.Get("json")
				name, dropped := FieldName(tag)
				if dropped {
					continue
				}
				hidden := sf.Anonymous && !sf.IsExported() && name != ""
				if hidden && SkipsMethodEmbeds && hasJSONMethods(indirect(sf.Type)) {
					continue
				}
				index := append(slices.Clip(e.index), i)
				ft := sf.Type
				if ft.Name() == "" && ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				embedOption := EmbedOption && hasTagOption(tag, "embed")
				if name == "" && (sf.Anonymous || embedOption) {
					switch {
					case ft.Kind() == reflect.Struct:
						nextCount[ft]++
						if nextCount[ft] == 1 {
							next = append(next, embedded{ft, index})
						}
						continue
					case embedOption && isFallback(ft):
						fallbacks = append(fallbacks, candidate{Field: Field{Index: index, Type: ft}})
						continue
					}
				}
				f := candidate{Field: Field{
					Name:      cmp.Or(name, sf.Name),
					Index:     index,
					Type:      sf.Type,
					ExactName: CaseStrictOption && hasTagOption(tag, "case:strict"),
					ByKind:    hidden,
				}, tagged: name != ""}
				found = append(found, f)
				if count[e.typ] > 1 {
					// A struct embedded twice at one depth hides its own
					// fields; one copy is enough to lose the tie below.
					found = append(found, f)
				}
			}
		}
	}

	slices.SortFunc(found, func(a, b candidate) int {
		return cmp.Or(
			strings.Compare(a.Name, b.Name),
			cmp.Compare(len(a.Index), len(b.Index)),
			compareTagged(a.tagged, b.tagged),
			slices.Compare(a.Index, b.Index))
	})
	var fields Fields
	for i := 0; i < len(found); {
		n := 1
		for i+n < len(found) && found[i+n].Name == found[i].Name {
			n++
		}
		if n == 1 || len(found[i].Index) != len(found[i+1].Index) || found[i].tagged != found[i+1].tagged {
			fields.List = append(fields.List, found[i].Field)
		}
		i += n
	}
	slices.SortFunc(fields.List, func(a, b Field) int { return slices.Compare(a.Index, b.Index) })
	if len(fallbacks) == 1 || len(fallbacks) > 1 && len(fallbacks[0].Index) != len(fallbacks[1].Index) {
		fields.Fallback = fallbacks[0].Type
	}
	return fields
}

// indirect returns the type a pointer type t points to, or t.
func indirect(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

func compareTagged(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// hasTagOption reports whether the options after the name in a json tag
// include option.
func hasTagOption(tag, option string) bool {
	_, options, _ := strings.Cut(tag, ",")
	return slices.Contains(strings.Split(options, ","), option)
}

// isFallback reports whether json/v2 can collect unknown members into a field
// of type t: a jsontext.Value, or a map whose string key has no methods of
// its own.
func isFallback(t reflect.Type) bool {
	if t.PkgPath() == "encoding/json/jsontext" && t.Name() == "Value" {
		return true
	}
	return t.Kind() == reflect.Map && t.Key().Kind() == reflect.String && !hasJSONMethods(t.Key())
}

// FoldName returns name in the form encoding/json compares when no field has
// the exact name: two names match when their fold names are equal, which is
// when strings.EqualFold reports them equal under this binary's Unicode
// tables. Each rune becomes the smallest rune of its case orbit.
func FoldName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := 0; i < len(name); {
		if c := name[i]; c < utf8.RuneSelf {
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(name[i:])
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				r = next
				break
			}
			r = next
		}
		b.WriteRune(r)
		i += n
	}
	return b.String()
}
