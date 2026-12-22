package typemap

import (
	"go/importer"
	"go/token"
	"go/types"
	"testing"
)

func TestBasicTypes(t *testing.T) {
	m := NewMapper(nil)

	tests := []struct {
		goType types.Type
		want   string
	}{
		{types.Typ[types.String], "string"},
		{types.Typ[types.Bool], "boolean"},
		{types.Typ[types.Int], "number"},
		{types.Typ[types.Int64], "number"},
		{types.Typ[types.Float64], "number"},
		{types.Typ[types.Uint8], "number"},
	}

	for _, tt := range tests {
		got := Print(m.Tree(tt.goType))
		if got != tt.want {
			t.Errorf("Convert(%v) = %q, want %q", tt.goType, got, tt.want)
		}
	}
}

func TestSliceType(t *testing.T) {
	m := NewMapper(nil)

	// []string → string[]
	sliceStr := types.NewSlice(types.Typ[types.String])
	if got := Print(m.Tree(sliceStr)); got != "string[]" {
		t.Errorf("Convert([]string) = %q, want %q", got, "string[]")
	}

	// []byte → string (base64)
	sliceByte := types.NewSlice(types.Typ[types.Byte])
	if got := Print(m.Tree(sliceByte)); got != "string" {
		t.Errorf("Convert([]byte) = %q, want %q", got, "string")
	}
}

func TestMapType(t *testing.T) {
	m := NewMapper(nil)

	// map[string]int → Record<string, number>
	mapType := types.NewMap(types.Typ[types.String], types.Typ[types.Int])
	got := Print(m.Tree(mapType))
	want := "Record<string, number>"
	if got != want {
		t.Errorf("Convert(map[string]int) = %q, want %q", got, want)
	}
}

func TestPointerType(t *testing.T) {
	m := NewMapper(nil)

	// *string → string (pointer unwrapped)
	ptr := types.NewPointer(types.Typ[types.String])
	if got := Print(m.Tree(ptr)); got != "string" {
		t.Errorf("Convert(*string) = %q, want %q", got, "string")
	}
}

func TestQuotePropName(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"", `""`},
		{"name", "name"},
		{"_name", "_name"},
		{"$name", "$name"},
		{"na9me", "na9me"},
		{"9name", `"9name"`},
		{"with-hyphen", `"with-hyphen"`},
		{"with space", `"with space"`},
	}

	for _, tt := range tests {
		if got := QuotePropName(tt.name); got != tt.want {
			t.Errorf("QuotePropName(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestGoKindCoversKnownAndCompositeKinds(t *testing.T) {
	pkg := types.NewPackage("example.com/app", "app")
	timePkg := types.NewPackage("time", "time")
	jsonPkg := types.NewPackage("encoding/json", "json")
	namedInt := types.NewNamed(types.NewTypeName(0, pkg, "Age", nil), types.Typ[types.Int], nil)
	timeType := types.NewNamed(types.NewTypeName(0, timePkg, "Time", nil), types.NewStruct(nil, nil), nil)
	rawMessage := types.NewNamed(types.NewTypeName(0, jsonPkg, "RawMessage", nil), types.NewSlice(types.Typ[types.Byte]), nil)
	number := types.NewNamed(types.NewTypeName(0, jsonPkg, "Number", nil), types.Typ[types.String], nil)
	iface := types.NewInterfaceType(nil, nil)
	iface.Complete()

	tests := []struct {
		name string
		typ  types.Type
		want string
		ts   string
	}{
		{"string", types.Typ[types.String], "string", "string"},
		{"bool pointer", types.NewPointer(types.Typ[types.Bool]), "bool", "boolean"},
		{"int8", types.Typ[types.Int8], "int8", "number"},
		{"uint32", types.Typ[types.Uint32], "uint32", "number"},
		{"float64", types.Typ[types.Float64], "float64", "number"},
		{"pointer named int", types.NewPointer(namedInt), "int", "number"},
		{"time", timeType, "time.Time", "string"},
		{"raw message", rawMessage, "json.RawMessage", "unknown"},
		{"json number", number, "json.Number", "number"},
		{"byte slice", types.NewSlice(types.Typ[types.Byte]), "[]byte", "string"},
		{"string slice", types.NewSlice(types.Typ[types.String]), "slice", "string[]"},
		{"array", types.NewArray(types.Typ[types.Int32], 2), "array", "number[]"},
		{"map", types.NewMap(types.Typ[types.String], types.Typ[types.Bool]), "map", "Record<string, boolean>"},
		{"struct", types.NewStruct(nil, nil), "struct", "Record<string, never>"},
		{"interface", iface, "interface", "unknown"},
		{"complex", types.Typ[types.Complex64], "unknown", "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := goKind(tt.typ); got != tt.want {
				t.Errorf("goKind(%v) = %q, want %q", tt.typ, got, tt.want)
			}
			if got := Print(NewMapper(nil).Tree(tt.typ)); got != tt.ts {
				t.Errorf("the type of %v is %q, want %q", tt.typ, got, tt.ts)
			}
		})
	}
}

func TestEmptyInterface(t *testing.T) {
	m := NewMapper(nil)

	// interface{} / any → unknown
	iface := types.NewInterfaceType(nil, nil)
	iface.Complete()
	if got := Print(m.Tree(iface)); got != "unknown" {
		t.Errorf("Convert(interface{}) = %q, want %q", got, "unknown")
	}
}

func TestNamedBasicWithoutMetaResolvesUnderlying(t *testing.T) {
	m := NewMapper(nil)

	pkg := types.NewPackage("main", "main")
	obj := types.NewTypeName(0, pkg, "MyString", nil)
	named := types.NewNamed(obj, types.Typ[types.String], nil)

	got := Print(m.Tree(named))
	if got != "string" {
		t.Errorf("Convert(MyString) = %q, want %q (should resolve to underlying)", got, "string")
	}
}

func TestContainerElementType(t *testing.T) {
	tests := []struct {
		name string
		typ  types.Type
		want string
	}{
		{
			name: "[]string element is string",
			typ:  types.NewSlice(types.Typ[types.String]),
			want: "string",
		},
		{
			name: "[]int element is int",
			typ:  types.NewSlice(types.Typ[types.Int]),
			want: "int",
		},
		{
			name: "[]bool element is bool",
			typ:  types.NewSlice(types.Typ[types.Bool]),
			want: "bool",
		},
		{
			name: "*[]float64 unwraps pointer",
			typ:  types.NewPointer(types.NewSlice(types.Typ[types.Float64])),
			want: "float64",
		},
		{
			name: "non-slice returns empty",
			typ:  types.Typ[types.String],
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Info(NewMapper(nil).Tree(tt.typ)).Element
			if tt.want == "" {
				if got != nil {
					t.Errorf("non-container has element metadata: %#v", got)
				}
			} else if got == nil || Info(got).GoKind != tt.want {
				t.Errorf("containerElementType(%v) = %#v, want kind %q", tt.typ, got, tt.want)
			}
		})
	}
}

func TestContainerElementTypeStruct(t *testing.T) {
	pkg := types.NewPackage("main", "main")
	nameField := types.NewField(0, pkg, "Name", types.Typ[types.String], false)
	st := types.NewStruct([]*types.Var{nameField}, []string{`json:"name"`})
	item := types.NewNamed(types.NewTypeName(0, pkg, "Item", nil), st, nil)

	got := Info(NewMapper(nil).Tree(types.NewSlice(item))).Element
	if got == nil || Info(got).GoKind != "struct" {
		t.Errorf("containerElementType([]Item) = %#v, want struct element", got)
	}
}

// TestJSONRawMessageShapes covers every shape json.RawMessage takes across
// toolchains: a defined type in encoding/json (Go <= 1.26), an alias of
// encoding/json/jsontext.Value (Go >= 1.27), and jsontext.Value used directly.
func TestJSONRawMessageShapes(t *testing.T) {
	jsonPkg := types.NewPackage("encoding/json", "json")
	jsontextPkg := types.NewPackage("encoding/json/jsontext", "jsontext")
	bytesType := types.NewSlice(types.Typ[types.Byte])

	defined := types.NewNamed(types.NewTypeName(0, jsonPkg, "RawMessage", nil), bytesType, nil)
	jsontextValue := types.NewNamed(types.NewTypeName(0, jsontextPkg, "Value", nil), bytesType, nil)
	alias := types.NewAlias(types.NewTypeName(0, jsonPkg, "RawMessage", nil), jsontextValue)

	tests := []struct {
		name string
		typ  types.Type
	}{
		{"defined type", defined},
		{"alias of jsontext.Value", alias},
		{"jsontext.Value", jsontextValue},
		{"pointer to alias", types.NewPointer(alias)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := goKind(tt.typ); got != "json.RawMessage" {
				t.Errorf("goKind = %q, want %q", got, "json.RawMessage")
			}
			if got := Print(NewMapper(nil).Tree(tt.typ)); got != "unknown" {
				t.Errorf("Convert = %q, want %q", got, "unknown")
			}
		})
	}
}

func TestValidatorKindPreservesTimeConversion(t *testing.T) {
	pkg, err := importer.Default().Import("time")
	if err != nil {
		t.Fatal(err)
	}
	timeType := pkg.Scope().Lookup("Time").Type()
	named := types.NewNamed(types.NewTypeName(token.NoPos, types.NewPackage("fixture", "fixture"), "Clock", nil), timeType.Underlying(), nil)
	for _, typ := range []types.Type{timeType, named, types.NewPointer(named), types.NewPointer(types.NewPointer(named))} {
		m := NewMapper(nil)
		if kind := Info(m.Tree(typ)).ValidatorKind; kind != "time.Time" {
			t.Errorf("validator kind of %s = %q, want time.Time", typ, kind)
		}
	}
}

func TestValidatorKindPreservesNonJSONKinds(t *testing.T) {
	for _, tc := range []struct {
		typ  types.Type
		want string
	}{
		{types.Universe.Lookup("byte").Type(), "uint8"},
		{types.Universe.Lookup("rune").Type(), "int32"},
		{types.Typ[types.Uintptr], "uintptr"},
		{types.Typ[types.Complex64], "complex64"},
		{types.Typ[types.UnsafePointer], "unsafe.Pointer"},
		{types.NewChan(types.SendRecv, types.Typ[types.Int]), "chan"},
		{types.NewSignatureType(nil, nil, nil, nil, nil, false), "func"},
	} {
		if kind := Info(NewMapper(nil).Tree(tc.typ)).ValidatorKind; kind != tc.want {
			t.Errorf("validator kind of %s = %q, want %s", tc.typ, kind, tc.want)
		}
	}
}
