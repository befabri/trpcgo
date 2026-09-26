package typemap

import (
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/tstest"
)

func shortTypeName(id string) string { return id[strings.LastIndexByte(id, '.')+1:] }

func typePackagePath(id string) string {
	if i := strings.LastIndexByte(id, '.'); i >= 0 {
		return id[:i]
	}
	return ""
}

func TestUniqueTypeNamesFallsBackToSuffix(t *testing.T) {
	ids := []string{"x/models.User", "y/models.User", "z/other.ModelsUser"}
	short := func(id string) string { return id[strings.LastIndexByte(id, '.')+1:] }
	pkg := func(id string) string { return id[:strings.LastIndexByte(id, '.')] }
	got := UniqueTypeNames(ids, short, pkg)
	want := map[string]string{"x/models.User": "XModelsUser", "y/models.User": "YModelsUser", "z/other.ModelsUser": "ModelsUser"}
	for id, name := range want {
		if got[id] != name {
			t.Errorf("%s = %q, want %q", id, got[id], name)
		}
	}
	clash := UniqueTypeNames([]string{"models.User", "other.ModelsUser", "more/models.User"}, short, pkg)
	seen := map[string]bool{}
	for _, name := range clash {
		if seen[name] {
			t.Fatalf("duplicate name %q in %v", name, clash)
		}
		seen[name] = true
	}
	if clash["other.ModelsUser"] != "ModelsUser" {
		t.Fatalf("the type declared as ModelsUser must keep its name: %v", clash)
	}
}

// A Go type named after a TypeScript keyword, built-in or generated name takes
// its package prefix, as a colliding type does, and the rest keep their names.
func TestUniqueTypeNamesPrefixesReservedNames(t *testing.T) {
	ids := []string{
		"example.com/wire.Error",
		"example.com/wire.Envelope",
		"example.com/kinds.Record",
		"example.com/kinds.class",
		"example.com/api.AppRouter",
		"example.com/api.GoWire",
		"Partial",
	}
	got := UniqueTypeNames(ids, shortTypeName, typePackagePath)
	want := map[string]string{
		"example.com/wire.Error":    "WireError",
		"example.com/wire.Envelope": "Envelope",
		"example.com/kinds.Record":  "KindsRecord",
		"example.com/kinds.class":   "Kindsclass",
		"example.com/api.AppRouter": "ApiAppRouter",
		"example.com/api.GoWire":    "ApiGoWire",
		// No package to prefix: a suffix still keeps the built-in free.
		"Partial": "Partial2",
	}
	for id, name := range want {
		if got[id] != name {
			t.Errorf("%s = %q, want %q", id, got[id], name)
		}
	}
}

// The type declared as WireError keeps that name, and the renamed wire.Error
// takes a suffix.
func TestUniqueTypeNamesReservedPrefixYieldsToDeclaredName(t *testing.T) {
	got := UniqueTypeNames([]string{"example.com/wire.Error", "example.com/wire.WireError"}, shortTypeName, typePackagePath)
	if got["example.com/wire.WireError"] != "WireError" || got["example.com/wire.Error"] != "WireError2" {
		t.Errorf("names = %v, want WireError kept and Error as WireError2", got)
	}
}

func TestMapperRenamesReservedTypeNames(t *testing.T) {
	pkg := types.NewPackage("example.com/wire", "wire")
	named := func(name string, underlying types.Type) *types.Named {
		return types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), underlying, nil)
	}
	errType := named("Error", types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, pkg, "Message", types.Typ[types.String], false),
	}, []string{`json:"message"`}))
	envelope := named("Envelope", types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, pkg, "Err", errType, false),
	}, []string{`json:"err"`}))
	m := NewMapper(nil)
	if got := m.Resolve(m.Convert(envelope)); got != "Envelope" {
		t.Fatalf("Envelope converted to %q", got)
	}
	var names []string
	for _, def := range m.Defs() {
		names = append(names, def.Name)
		if def.Name == "Envelope" && def.Fields[0].Type != "WireError" {
			t.Errorf("Envelope.err references %q, want WireError", def.Fields[0].Type)
		}
	}
	if want := []string{"Envelope", "WireError"}; !slices.Equal(names, want) {
		t.Errorf("definitions = %v, want %v", names, want)
	}
}

// The reserved TypeScript names are generated from the locked TypeScript
// release, so updating TypeScript cannot silently leave them behind.
func TestTypeScriptNamesAreCurrent(t *testing.T) {
	tstest.ModulesDir(t)
	keywords, globals, err := tstest.Names(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keywords, typeScriptKeywords) || !slices.Equal(globals, typeScriptGlobalTypes) {
		t.Fatal("names_gen.go no longer matches the TypeScript release in testdata/zodruntime; run go generate ./internal/typemap")
	}
	for _, name := range []string{"Record", "Partial", "Error", "class", "object"} {
		if !reservedTypeNames[name] {
			t.Errorf("%s is not reserved", name)
		}
	}
}

// Identifiers inside strings, comments and regular expressions are text, and
// a slash after a value divides rather than starting a regular expression.
func TestTypeScriptIdentifiers(t *testing.T) {
	for source, want := range map[string][]string{
		`a / b / c`:                          {"a", "b", "c"},
		`n[0] / 2 + (m) / k`:                 {"k", "m", "n"},
		`x = /["'\/]/.test(y); z`:            {"test", "x", "y", "z"},
		`f(/[/"]/g, g)`:                      {"f", "g"},
		`return /a"b/.exec(q) // c`:          {"exec", "q", "return"},
		`"s \" t" + u['v'] + w`:              {"u", "w"},
		`/* c */ d /** e */`:                 {"d"},
		"`${v}` + w":                         {"$", "v", "w"},
		`1e5 + h.i`:                          {"h", "i"},
		`type A<_T> = { [key in K]: $B<T> }`: {"$B", "A", "K", "T", "_T", "in", "key", "type"},
	} {
		if got := slices.Sorted(maps.Keys(TypeScriptIdentifiers(source))); !slices.Equal(got, want) {
			t.Errorf("%s: identifiers %v, want %v", source, got, want)
		}
	}
}
