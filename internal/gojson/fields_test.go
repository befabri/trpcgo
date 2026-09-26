package gojson

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

type (
	FieldsExported struct {
		Up   int `json:"up"`
		Down int
	}
	FieldsInt   int
	FieldsMap   map[string]int
	fieldsInner struct {
		Shared int `json:"shared"`
		Inner  int
	}
	fieldsOther struct {
		Inner int
		Other int `json:"other"`
	}
	fieldsTagged struct {
		Name int `json:"Name"`
	}
	fieldsUntagged struct {
		Name int
	}
	fieldsDeep struct {
		fieldsInner
	}
	fieldsTwiceA   struct{ fieldsTagged }
	fieldsTwiceB   struct{ fieldsTagged }
	fieldsInt      int
	fieldsFallback struct {
		Known int            `json:"known"`
		Rest  map[string]int `json:",embed"`
	}
	fieldsSelf struct {
		//lint:ignore U1000 the embedded pointer makes the type recursive
		*fieldsSelf
		Depth int `json:"depth"`
	}
	fieldsHidden struct {
		V int `json:"v"`
	}
)

func TestStructFieldsMatchDecoder(t *testing.T) {
	emoji, _ := FieldName("😀")
	embedded := []string{"E"}
	fallback := []string{"known", "Rest"}
	embeddedFallback := []string{"FieldsMap"}
	hiddenMethods := []string{"v", "o"}
	if SkipsMethodEmbeds {
		hiddenMethods = nil
	}
	if EmbedOption {
		embedded = []string{"up", "Down"}
		fallback = []string{"known"}
		embeddedFallback = nil
	}
	for _, tc := range []struct {
		name string
		typ  reflect.Type
		want []string
	}{
		{"tags", reflect.TypeFor[struct {
			A int `json:"a"`
			B int
			C int `json:"-"`
			//lint:ignore SA5008 "-," names the key "-", which the test expects
			D int `json:"-,"`
			//lint:ignore U1000 json never binds unexported fields, so e must not become a key
			e int
			F int `json:",omitempty"`
			G int `json:"😀"`
		}](), []string{"a", "B", "-", "F", cmp.Or(emoji, "G")}},
		{"conflicting embedded fields hide each other", reflect.TypeFor[struct {
			fieldsInner
			fieldsOther
		}](), []string{"shared", "other"}},
		{"unexported embedded pointer", reflect.TypeFor[struct {
			*fieldsOther
		}](), []string{"Inner", "other"}},
		{"tagged field wins at one depth", reflect.TypeFor[struct {
			fieldsUntagged
			fieldsTagged
		}](), []string{"Name"}},
		{"shallower field wins", reflect.TypeFor[struct {
			fieldsDeep
			Inner int
		}](), []string{"shared", "Inner"}},
		{"struct embedded twice at one depth", reflect.TypeFor[struct {
			fieldsTwiceA
			fieldsTwiceB
			Own int `json:"own"`
		}](), []string{"own"}},
		{"exported embedded pointer", reflect.TypeFor[struct {
			*FieldsExported
			Own int `json:"own"`
		}](), []string{"up", "Down", "own"}},
		{"embedded non-struct", reflect.TypeFor[struct {
			FieldsInt
			//lint:ignore U1000 json skips an embedded unexported non-struct type
			fieldsInt
		}](), []string{"FieldsInt"}},
		{"named embedded struct", reflect.TypeFor[struct {
			FieldsExported `json:"named"`
		}](), []string{"named"}},
		{"named unexported embedded struct", reflect.TypeFor[struct {
			fieldsHidden `json:"hidden"`
		}](), []string{"hidden"}},
		{"named unexported embedded structs with methods", reflect.TypeFor[hiddenEmbedProbe](), hiddenMethods},
		{"recursive embedding", reflect.TypeFor[fieldsSelf](), []string{"depth"}},
		{"embed option", reflect.TypeFor[struct {
			E FieldsExported `json:",embed"`
		}](), embedded},
		{"embed option with a name", reflect.TypeFor[struct {
			E FieldsExported `json:"e,embed"`
		}](), []string{"e"}},
		{"embedded map", reflect.TypeFor[struct {
			FieldsMap
		}](), []string{"FieldsMap"}},
		{"embedded map with the embed option", reflect.TypeFor[struct {
			FieldsMap `json:",embed"`
		}](), embeddedFallback},
		{"embed option fallback", reflect.TypeFor[fieldsFallback](), fallback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := StructFields(tc.typ)
			var names []string
			for _, f := range fields.List {
				names = append(names, f.Name)
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("StructFields names = %q, want %q", names, tc.want)
			}
			for _, f := range fields.List {
				value := reflect.New(tc.typ)
				data := `{` + strconv.Quote(f.Name) + `:` + sample(f.Type) + `}`
				// The decoder knows a field behind a nil embedded pointer to an
				// unexported struct but cannot allocate the pointer.
				err := decodeStrict(data, value.Interface())
				if err != nil && !strings.Contains(err.Error(), "embedded pointer to unexported struct") {
					t.Fatalf("decoding %s: %v", data, err)
				}
				if err == nil && f.Type.Kind() == reflect.Int {
					got, err := value.Elem().FieldByIndexErr(f.Index)
					if err != nil || got.Int() != 1 {
						t.Errorf("decoding %s did not set the field at %v", data, f.Index)
					}
				}
			}
			for _, name := range goNames(tc.typ) {
				if slices.ContainsFunc(fields.List, func(f Field) bool { return FoldName(f.Name) == FoldName(name) }) {
					continue
				}
				data := `{` + strconv.Quote(name) + `:1}`
				err := decodeStrict(data, reflect.New(tc.typ).Interface())
				if (fields.Fallback == nil) != (err != nil && strings.Contains(err.Error(), "unknown field")) {
					t.Errorf("decoding %s = %v, want an unknown field error unless a fallback collects it", data, err)
				}
			}
		})
	}
}

// A tagged unexported embedded struct that the decoder binds is decoded by
// its kind, even when its type's method would decode anything.
func TestStructFieldsByKind(t *testing.T) {
	hiddenMethods := map[string]bool{"v": true, "o": true}
	if SkipsMethodEmbeds {
		hiddenMethods = map[string]bool{}
	}
	for _, tc := range []struct {
		typ  reflect.Type
		want map[string]bool
	}{
		{reflect.TypeFor[struct {
			fieldsHidden `json:"hidden"`
			Other        int `json:"other"`
		}](), map[string]bool{"hidden": true, "other": false}},
		{reflect.TypeFor[hiddenEmbedProbe](), hiddenMethods},
		{reflect.TypeFor[struct {
			FieldsExported `json:"named"`
		}](), map[string]bool{"named": false}},
	} {
		byKind := map[string]bool{}
		for _, f := range StructFields(tc.typ).List {
			byKind[f.Name] = f.ByKind
		}
		if !maps.Equal(byKind, tc.want) {
			t.Errorf("%v: ByKind by field = %v, want %v", tc.typ, byKind, tc.want)
		}
	}
}

// A case:strict field matches only its exact name when the decoder honors
// the option; any other field also matches a key that folds to its name.
func TestStructFieldsExactName(t *testing.T) {
	type strict struct {
		Role  int `json:"role,case:strict"`
		Other int `json:"other"`
	}
	fields := StructFields(reflect.TypeFor[strict]())
	for _, f := range fields.List {
		if want := f.Name == "role" && CaseStrictOption; f.ExactName != want {
			t.Errorf("field %s: ExactName = %v, want %v", f.Name, f.ExactName, want)
		}
		var v strict
		data := `{"` + strings.ToUpper(f.Name) + `":1}`
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			t.Fatal(err)
		}
		set, _ := reflect.ValueOf(v).FieldByIndexErr(f.Index)
		if folded := set.Int() == 1; folded == f.ExactName {
			t.Errorf("decoding %s set field %s = %v, but ExactName = %v", data, f.Name, folded, f.ExactName)
		}
	}
}

func TestStructFieldsFallback(t *testing.T) {
	fields := StructFields(reflect.TypeFor[fieldsFallback]())
	var want reflect.Type
	if EmbedOption {
		want = reflect.TypeFor[map[string]int]()
	}
	if fields.Fallback != want {
		t.Fatalf("Fallback = %v, want %v", fields.Fallback, want)
	}
}

// sample returns JSON that decodes into a value of type t.
func sample(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Int:
		return "1"
	case reflect.Map, reflect.Struct:
		return "{}"
	}
	return "null"
}

// goNames returns every tag name and Go field name in t and the structs it
// embeds or nests.
func goNames(t reflect.Type) []string {
	var names []string
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || seen[t] {
			return
		}
		seen[t] = true
		for i := range t.NumField() {
			f := t.Field(i)
			names = append(names, f.Name)
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
				names = append(names, name)
			}
			walk(f.Type)
		}
	}
	walk(t)
	return names
}

func decodeStrict(data string, v any) error {
	dec := json.NewDecoder(bytes.NewReader([]byte(data)))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// A key the running decoder matches to a field only by folding case has the
// field name's fold name.
func TestFoldNameMatchesDecoder(t *testing.T) {
	for _, tc := range []struct{ field, key string }{
		{"role", "ROLE"},
		{"role", "Role"},
		{"role", "rolE"},
		{"kilo", "Kilo"},
		{"es", "eſ"},
		{"σ", "ς"},
		{"σ", "Σ"},
		{"ΐ", "ΐ"},
		{"ɤ", "Ɤ"},
		{"ꟓ", "꟒"},
		{"ﬅ", "ﬆ"},
		{"ß", "ẞ"},
		{"ß", "SS"},
		{"ǆ", "ǅ"},
		{"Ꭰ", "ꭰ"},
		{"kilo", "ki_lo"},
		{"a-b", "ab"},
		{"é", "É"},
		{"é", "é"},
	} {
		t.Run(tc.field+"/"+tc.key, func(t *testing.T) {
			tag := strconv.Quote(tc.field)
			probe := reflect.StructOf([]reflect.StructField{{
				Name: "F",
				Type: reflect.TypeFor[int](),
				Tag:  reflect.StructTag(`json:` + strconv.Quote(tc.field)),
			}})
			name, _ := FieldName(tc.field)
			name = cmp.Or(name, "F")
			data, err := json.Marshal(map[string]int{tc.key: 1})
			if err != nil {
				t.Fatal(err)
			}
			value := reflect.New(probe)
			if err := json.Unmarshal(data, value.Interface()); err != nil {
				t.Fatal(err)
			}
			binds := value.Elem().Field(0).Int() == 1
			if folds := FoldName(name) == FoldName(tc.key); folds != binds {
				t.Errorf("field %s (key %q) binds %s = %v, fold names equal = %v", tag, name, data, binds, folds)
			}
		})
	}
}

// FoldName equality is strings.EqualFold, which encoding/json uses under
// either decoder, for every rune and each rune its case mappings reach.
func TestFoldNameIsEqualFold(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		for _, other := range []rune{unicode.ToUpper(r), unicode.ToLower(r), unicode.ToTitle(r), unicode.SimpleFold(r)} {
			if other == r {
				continue
			}
			a, b := string(r), string(other)
			if (FoldName(a) == FoldName(b)) != strings.EqualFold(a, b) {
				t.Errorf("FoldName(%U) == FoldName(%U) disagrees with strings.EqualFold", r, other)
			}
		}
	}
}
