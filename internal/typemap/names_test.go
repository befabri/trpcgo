package typemap

import (
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"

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
	start, continues, err := tstest.IdentifierRanges(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keywords, typeScriptKeywords) || !slices.Equal(globals, typeScriptGlobalTypes) ||
		!slices.Equal(start, rangeBounds(typeScriptIdentifierStart)) || !slices.Equal(continues, rangeBounds(typeScriptIdentifierContinue)) {
		t.Fatal("names_gen.go no longer matches the TypeScript release in testdata/zodruntime; run go generate ./internal/typemap")
	}
	for _, name := range []string{"Record", "Partial", "Error", "class", "object"} {
		if !reservedTypeNames[name] {
			t.Errorf("%s is not reserved", name)
		}
	}
}

// rangeBounds returns the inclusive ranges of table as tstest.IdentifierRanges
// lists them, joining a range the table splits between its 16 and 32 bit
// halves.
func rangeBounds(table *unicode.RangeTable) []rune {
	var bounds []rune
	add := func(low, high rune) {
		if n := len(bounds); n > 0 && bounds[n-1]+1 == low {
			bounds[n-1] = high
			return
		}
		bounds = append(bounds, low, high)
	}
	for _, r := range table.R16 {
		add(rune(r.Lo), rune(r.Hi))
	}
	for _, r := range table.R32 {
		add(rune(r.Lo), rune(r.Hi))
	}
	return bounds
}

// Go 1.27 takes identifier letters from Unicode 17, and TypeScript rejects
// the ones newer than its own tables. A name keeps every rune TypeScript
// accepts.
func TestTypeScriptIdentifier(t *testing.T) {
	for name, want := range map[string]string{
		"":                 "",
		"User":             "User",
		"$ok_1":            "$ok_1",
		"Пользователь":     "Пользователь",
		"T\u1C89x":         "T_u1C89x",      // Unicode 16
		"N\U00016EA0":      "N_u16EA0",      // Unicode 17
		"\u1C89":           "_u1C89",        // nothing else to start with
		"3d":               "_3d",           // a digit cannot come first
		"\u0301x":          "_\u0301x",      // nor can a combining mark
		"a b":              "a_u0020b",      // never a Go identifier
		"T_u1C89x":         "T_u1C89x",      // already escaped
		"\u2E2F":           "_u2E2F",        // a Go letter with Pattern_Syntax
		"a\u200Db":         "a\u200Db",      // a joiner continues an identifier
		"x\uFFFD":          "x_uFFFD",       // what invalid UTF-8 decodes to
		"Ǆ\U0001E030":      "Ǆ\U0001E030",   // Unicode 15, known to both
		"\U0001E030":       "\U0001E030",    // a modifier letter may come first
		"T\u1C89\u1C8A":    "T_u1C89_u1C8A", // each rune on its own
		"Über\u00B7Straße": "Über\u00B7Straße",
	} {
		if got := typeScriptIdentifier(name); got != want {
			t.Errorf("typeScriptIdentifier(%q) = %q, want %q", name, got, want)
		}
		if got := typeScriptIdentifier(want); got != want {
			t.Errorf("typeScriptIdentifier(%q) = %q, want it unchanged", want, got)
		}
	}
}

func TestUniqueTypeNamesEscapeWhatTypeScriptRejects(t *testing.T) {
	ids := []string{
		"example.com/a.T\u1C89",
		"example.com/a.T_u1C89",
		"example.com/3d.Error",
		"example.com/\u1C8Awire.Error",
		"example.com/\u019Bwire.Record",
	}
	got := UniqueTypeNames(ids, shortTypeName, typePackagePath)
	want := map[string]string{
		// Two types of one package that escape to the same name stay apart.
		"example.com/a.T\u1C89": "ExampleComAT_u1C892",
		"example.com/a.T_u1C89": "ExampleComAT_u1C89",
		"example.com/3d.Error":  "_3dError",
		// A package path keeps only what TypeScript accepts, so nothing is
		// left of the first letter, and Go's newer capital of the second is
		// one TypeScript does not know.
		"example.com/\u1C8Awire.Error":  "WireError",
		"example.com/\u019Bwire.Record": "\u019BwireRecord",
	}
	for id, name := range want {
		if got[id] != name {
			t.Errorf("%q = %q, want %q", id, got[id], name)
		}
	}
}

// Identifiers inside strings, comments and regular expressions are text, and
// a slash after a value divides rather than starting a regular expression.
func TestTypeScriptIdentifiers(t *testing.T) {
	for source, want := range map[string][]string{
		`a / b / c`:                 {"a", "b", "c"},
		`n[0] / 2 + (m) / k`:        {"k", "m", "n"},
		`x = /["'\/]/.test(y); z`:   {"test", "x", "y", "z"},
		`f(/[/"]/g, g)`:             {"f", "g"},
		`return /a"b/.exec(q) // c`: {"exec", "q", "return"},
		`"s \" t" + u['v'] + w`:     {"u", "w"},
		`/* c */ d /** e */`:        {"d"},
		"`${v}` + w":                {"v", "w"},
		// The text of a template literal is not code.
		"`https://${hosts.primary}/` + x": {"hosts", "primary", "x"},
		"`don't` && names.allowed(value)": {"allowed", "names", "value"},
		"`a${`b${c}`}d` + e":              {"c", "e"},
		"`${ {k: v}.k }` + z":             {"k", "v", "z"},
		"`\\`${q}` + r":                   {"q", "r"},
		"`unterminated ${s":               {"s"},
		`1e5 + h.i`:                       {"h", "i"},
		// A postfix operator leaves a value, which a slash divides.
		`Number.parseInt(v)! / limits.max <= 1`: {"Number", "limits", "max", "parseInt", "v"},
		`i++ / n + j-- / m`:                     {"i", "j", "m", "n"},
		`!/a"b/.test(p) && ++q / r`:             {"p", "q", "r", "test"},
		`a !== b / c`:                           {"a", "b", "c"},
		// Apart from a value, an exclamation mark negates what follows.
		`if (c) !/"/.test(s); z = FooSchema`:       {"FooSchema", "c", "if", "s", "test", "z"},
		`export default !/"/.test(s) && FooSchema`: {"FooSchema", "default", "export", "s", "test"},
		"a\n!/\"/.test(s); FooSchema":              {"FooSchema", "a", "s", "test"},
		`type A<_T> = { [key in K]: $B<T> }`:       {"$B", "A", "K", "T", "_T", "in", "key", "type"},
	} {
		if got := slices.Sorted(maps.Keys(TypeScriptIdentifiers(source))); !slices.Equal(got, want) {
			t.Errorf("%s: identifiers %v, want %v", source, got, want)
		}
	}
}

// The name of a member, a parameter or a tuple label refers to nothing. A
// name left out by mistake would rename a type parameter its type still uses,
// so every doubtful one counts.
func TestTypeScriptTypeReferences(t *testing.T) {
	for source, want := range map[string][]string{
		`T[]`:                          {"T"},
		`{ T: string }`:                {"string"},
		`{ T: T; U?: V }[]`:            {"T", "V"},
		`{ a: { T: K }, b ?: T }`:      {"K", "T"},
		`Record<K, { K: V }>`:          {"K", "Record", "V"},
		`{ [key: string]: T }`:         {"T", "string"},
		`[first: T, second?: U]`:       {"T", "U"},
		`(value: T) => U`:              {"T", "U"},
		`{ "T": string; 'U': number }`: {"number", "string"},
		// The branches of a conditional type are references.
		`K extends string ? T : U`:                    {"K", "T", "U", "extends", "string"},
		`{ a: A extends B ? T : U }`:                  {"A", "B", "T", "U", "extends"},
		`A extends B ? C extends D ? T : U : V`:       {"A", "B", "C", "D", "T", "U", "V", "extends"},
		`[A extends B ? T : U, V]`:                    {"A", "B", "T", "U", "V", "extends"},
		`{ readonly T: string; m(): U }`:              {"U", "m", "readonly", "string"},
		`{ a: readonly T[]; b: Array<readonly U[]> }`: {"Array", "T", "U", "readonly"},
		// A comment opens nothing.
		"A extends B ? // see (\n T : U":      {"A", "B", "T", "U", "extends"},
		"A extends B ? /* { */ T : /* , */ U": {"A", "B", "T", "U", "extends"},
	} {
		if got := slices.Sorted(maps.Keys(TypeScriptTypeReferences(source))); !slices.Equal(got, want) {
			t.Errorf("%s: references %v, want %v", source, got, want)
		}
	}
}
