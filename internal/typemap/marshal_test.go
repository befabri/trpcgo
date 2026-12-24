package typemap

import (
	"bytes"
	"encoding/json"
	"go/importer"
	"go/token"
	"go/types"
	"reflect"
	"testing"

	"github.com/befabri/trpcgo/internal/gojson"
	"github.com/befabri/trpcgo/internal/typemap/testdata/methods"
)

// encoding/json itself says which methods a type has: by what it writes for a
// value in a struct, in a slice and as a key, and by which JSON it reads there.
func TestMethodsMatchEncodingJSON(t *testing.T) {
	pkg, err := importer.ForCompiler(token.NewFileSet(), "source", nil).(types.ImporterFrom).ImportFrom("./testdata/methods", ".", 0)
	if err != nil {
		t.Fatal(err)
	}
	sent := func(value any) gojson.Form {
		data, err := json.Marshal(value)
		switch {
		case err == nil && bytes.Contains(data, []byte("true")):
			return gojson.AsJSON
		case err == nil && bytes.Contains(data, []byte(`"t"`)):
			return gojson.AsText
		}
		return gojson.ByKind
	}
	for _, value := range methods.Values {
		typ := reflect.TypeOf(value)
		reads := func(typ reflect.Type, data string) bool {
			return json.Unmarshal([]byte(data), reflect.New(typ).Interface()) == nil
		}
		holder := reflect.New(reflect.StructOf([]reflect.StructField{{Name: "F", Type: typ}}))
		holder.Elem().Field(0).Set(reflect.ValueOf(value))
		list := reflect.MakeSlice(reflect.SliceOf(typ), 1, 1)
		list.Index(0).Set(reflect.ValueOf(value))
		byKey := reflect.MakeMap(reflect.MapOf(typ, reflect.TypeFor[int]()))
		byKey.SetMapIndex(reflect.ValueOf(value), reflect.ValueOf(1))

		inStruct := sent(holder.Elem().Interface())
		if sent(holder.Interface()) != inStruct {
			inStruct = gojson.AsJSON // It depends on how the program holds the struct.
		}
		read := gojson.ByKind
		if reads(typ, `"t"`) {
			read = gojson.AsText
			if reads(typ, "1") {
				read = gojson.AsJSON
			}
		}
		readKey := gojson.ByKind
		if reads(byKey.Type(), `{"t":1}`) {
			readKey = gojson.AsText
		}
		has := methodsOf(pkg.Scope().Lookup(typ.Name()).Type())
		for _, form := range []struct {
			place     string
			got, want gojson.Form
		}{
			{"written in a struct", has.Sent(false), inStruct},
			{"written in a slice", has.Sent(true), sent(list.Interface())},
			{"read", has.Read(), read},
			{"written as a key", has.SentKey(), sent(byKey.Interface())},
			{"read as a key", has.ReadKey(), readKey},
		} {
			if form.got != form.want {
				t.Errorf("%s %s: got form %d, and Go has %d", typ.Name(), form.place, form.got, form.want)
			}
		}
	}
}

// The value that an interface holds decides.
func TestInterfacesHaveNoMethods(t *testing.T) {
	pkg := graphTypes(t, "type Marshaler interface{ MarshalJSON() ([]byte, error) }")
	if has := methodsOf(pkg.Scope().Lookup("Marshaler").Type()); has != (gojson.Methods{}) {
		t.Errorf("an interface has the methods %+v", has)
	}
}
