package typemap

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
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

// Functions of a package may declare types of one name. Only the first keeps it,
// unless a package elsewhere has one as well.
func TestUniqueTypeNamesInOnePackage(t *testing.T) {
	pkg := func(id string) string { return id[:strings.LastIndexByte(id, '.')] }
	short := func(id string) string {
		name, _, _ := strings.Cut(id[strings.LastIndexByte(id, '.')+1:], "\u00b7")
		return name
	}
	for _, want := range []map[string]string{
		{"x/api.User": "User", "x/api.User\u00b72": "User2", "x/api.User\u00b73": "User3"},
		{"x/api.User": "User", "x/api.User\u00b72": "User3", "z/api.User2": "User2"},
		{"x/api.User": "ApiUser", "x/api.User\u00b72": "ApiUser2", "x/db.User": "DbUser"},
	} {
		if got := UniqueTypeNames(slices.Collect(maps.Keys(want)), short, pkg); !maps.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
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
	if got := Print(m.Resolve(m.Tree(envelope))); got != "Envelope" {
		t.Fatalf("Envelope converted to %q", got)
	}
	var names []string
	for _, def := range m.Defs() {
		names = append(names, def.Name)
		if def.Name == "Envelope" && Print(def.Fields[0].Tree) != "WireError" {
			t.Errorf("Envelope.err references %q, want WireError", Print(def.Fields[0].Tree))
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
		// A rest element is labelled or typed like any other.
		`[first: T, ...rest: U[]]`: {"T", "U"},
		`(...args: T[]) => U`:      {"T", "U"},
		`[T, ...U[]]`:              {"T", "U"},
	} {
		if got := slices.Sorted(maps.Keys(TypeScriptTypeReferences(source))); !slices.Equal(got, want) {
			t.Errorf("%s: references %v, want %v", source, got, want)
		}
	}
}

// Only the references change. The type is otherwise returned as written,
// whatever TypeScript it is, since a tstype tag may hold any.
func TestTagReferencesAreRenamed(t *testing.T) {
	rename := func(name string) string {
		switch name {
		case "Item", "T", "K", "V":
			return "$" + name
		}
		return name
	}
	for source, want := range map[string]string{
		`Item`:                              `$Item`,
		`Array<Item>`:                       `Array<$Item>`,
		`Readonly<Item[]>`:                  `Readonly<$Item[]>`,
		`Date`:                              `Date`,
		`{ cb: () => void; name: string }`:  `{ cb: () => void; name: string }`,
		`{ Item: Item; T?: T }`:             `{ Item: $Item; T?: $T }`,
		`(Item: Item, ...T: T[]) => Item`:   `(Item: $Item, ...T: $T[]) => $Item`,
		`[Item, ...T[]]`:                    `[$Item, ...$T[]]`,
		`T extends Item ? T[] : never`:      `$T extends $Item ? $T[] : never`,
		`'Item' | "T" | Item`:               `'Item' | "T" | $Item`,
		"`Item-${T}`":                       "`Item-${$T}`",
		"Item /* Item */ | T // T":          "$Item /* Item */ | $T // T",
		`Map<string, (value: T) => Item[]>`: `Map<string, (value: $T) => $Item[]>`,
		`{ [key: string]: K }`:              `{ [key: string]: $K }`,
		// A namespace, its member and the value typeof reads are no types
		// of the module.
		`models.Item | Item`:           `models.Item | $Item`,
		`Item.Kind | Item`:             `Item.Kind | $Item`,
		`typeof Item | Item`:           `typeof Item | $Item`,
		`(Item: unknown) => Item is T`: `(Item: unknown) => Item is $T`,
		// A method is named like a member, with or without type parameters.
		`{ Item(): string; other: Item }`:           `{ Item(): string; other: $Item }`,
		`{ Item?(): Item; T<K>(k: K): K; next: K }`: `{ Item?(): $Item; T<K>(k: K): K; next: $K }`,
		// A mapped type declares its key for its braces.
		`{ [K in 'a' | 'b']?: V }`:                       `{ [K in 'a' | 'b']?: $V }`,
		`{ [K in keyof T]: T[K] } | K`:                   `{ [K in keyof $T]: $T[K] } | $K`,
		"{ readonly [K in Item as `get${K}`]-?: K }":     "{ readonly [K in $Item as `get${K}`]-?: K }",
		`{ outer: K; inner: { [K in Item]: Array<K> } }`: `{ outer: $K; inner: { [K in $Item]: Array<K> } }`,
		// A signature declares its type parameters up to the end of the
		// element or member it is.
		`<K>(k: K) => V`:                                   `<K>(k: K) => $V`,
		`[<K>(k: K) => K, K]`:                              `[<K>(k: K) => K, $K]`,
		`new <T>(item: T) => Item`:                         `new <T>(item: T) => $Item`,
		`<const K extends readonly T[], V = K>(k: K) => V`: `<const K extends readonly $T[], V = K>(k: K) => V`,
		`Array<K> | (<in>(k: in) => K)`:                    `Array<$K> | (<in>(k: in) => $K)`,
		// What infer declares is in use in the true branch of its
		// conditional type, whatever brackets stand between the two.
		`V extends Array<infer K> ? K : never`:                    `$V extends Array<infer K> ? K : never`,
		`K | (V extends (infer K)[] ? K : never)`:                 `$K | ($V extends (infer K)[] ? K : never)`,
		"T extends `${infer K}-${string}` ? K : never":            "$T extends `${infer K}-${string}` ? K : never",
		`{ infer: K; infer?: V }`:                                 `{ infer: $K; infer?: $V }`,
		`T extends Array<infer T> ? T : T`:                        `$T extends Array<infer T> ? T : $T`,
		`[T extends (infer T)[] ? T extends Item ? T : 0 : T, T]`: `[$T extends (infer T)[] ? T extends $Item ? T : 0 : $T, $T]`,
		`T extends [infer K, V extends Item ? 1 : 2] ? K : K`:     `$T extends [infer K, $V extends $Item ? 1 : 2] ? K : $K`,
		`T extends (V extends Item ? infer K : never) ? K : K`:    `$T extends ($V extends $Item ? infer K : never) ? K : $K`,
		`{ a?: T extends infer K extends string ? K : K; b: K }`:  `{ a?: $T extends infer K extends string ? K : $K; b: $K }`,
		`T extends <V extends infer K>() => V ? K : K`:            `$T extends <V extends infer K>() => V ? K : $K`,
	} {
		if got := (Printer{Override: rename}).Print(Opaque{Source: source}); got != want {
			t.Errorf("%s: renamed to %s, want %s", source, got, want)
		}
	}
}

// TypeScript decides what each name of a type refers to: the type as written
// stands in an alias whose type parameters are the outer names, and must be
// the type the renaming gives.
func TestTagReferencesAgreeWithTypeScript(t *testing.T) {
	t.Parallel()
	outer := map[string]string{"K": "'k'", "V": "{ v: 1 }", "T": "string[]", "Item": "$Item"}
	rename := func(name string) string {
		if to, ok := outer[name]; ok {
			return to
		}
		return name
	}
	var script strings.Builder
	script.WriteString(`type Equal<A, B> = (<G>() => G extends A ? 1 : 2) extends (<G>() => G extends B ? 1 : 2) ? true : false;
type $Item = { name: string; tags: string[] };
`)
	for i, source := range []string{
		`Item`,
		`Array<Item> | Readonly<T>`,
		`{ Item: Item; T?: T }`,
		`(Item: Item, ...T: T[]) => Item`,
		`[Item, ...T[]]`,
		`[first: T, second?: K, ...rest: V[]]`,
		`T extends Item[] ? T[] : never`,
		`'Item' | "T" | Item`,
		"`Item-${keyof Item & string}-${K & string}`",
		`Map<string, (value: T) => Item[]>`,
		`{ [key: string]: K }`,
		`(Item: unknown) => Item is T`,
		`(K: unknown) => asserts K`,
		`{ Item(): string; other: Item }`,
		`{ Item?(): Item; T<K>(k: K): K; next: K }`,
		`{ get Item(): Item; set T(value: T) }`,
		`{ new <K>(k: K): Item; <V>(v: V): K; readonly V: V }`,
		`{ [K in 'a' | 'b']?: V }`,
		`{ [K in keyof Item]: Item[K] } | K`,
		"{ readonly [K in keyof Item as `get${K & string}`]-?: K }",
		`{ outer: K; inner: { [K in 'a']: Array<K> } }`,
		`{ -readonly [T in keyof Item]+?: [T, K] }[]`,
		`<K>(k: K) => V`,
		`[<K>(k: K) => K, K]`,
		`new <T>(item: T) => Item`,
		`abstract new <T>(item: T) => [T, K]`,
		`<const K extends readonly unknown[], V = K>(k: K) => V`,
		`Array<K> | (<V>(k: V) => K)`,
		`{ [K in 'a']: <V>(v: V, k: K) => [K, V] }[] | V`,
		// The argument of Item is $Item. A local name in the tag cannot
		// capture that argument when it takes the place of Item.
		`<$Item>(value: Item) => $Item`,
		`{ [$Item in 'a' | 'b']: [Item, $Item] }`,
		`T extends Array<infer $Item> ? [Item, $Item] : never`,
		`{ $Item: Item; use<$Item, $$Item>($Item: $Item): [$$Item, Item, $Item] }`,
		`[<$Item>(a: Item) => $Item, <$Item>(b: $Item) => Item, $Item]`,
		`Promise<<T>(item: T) => T> | T`,
		`T extends Array<infer K> ? K : never`,
		`K | (T extends (infer K)[] ? K : never)`,
		"'a-b' extends `${infer K}-${string}` ? K : never",
		`{ infer: K }`,
		`T extends Array<infer T> ? T : T`,
		`[T extends (infer T)[] ? T extends Item ? T : 0 : T, T]`,
		`T extends [infer K, V extends Item ? 1 : 2] ? K : K`,
		`T extends (V extends Item ? infer K : never) ? K : K`,
		`{ a?: T extends (infer K extends string)[] ? K : K; b: K }`,
		`T extends (infer K extends string)[] ? [K] : K`,
		`T extends <V extends infer K>() => V ? K : K`,
		`T extends <K>(k: K) => K ? K : [K]`,
		`<K>(k: K) => K extends string ? K : [K, V]`,
		`[T extends <K, V>(k: K) => V ? [K, V] : never, <K>(k: K) => K extends string ? V : K]`,
		`T extends [infer K] ? K : T extends (infer V)[] ? [K, V] : V`,
		`T extends { [K in 'a']: infer V } ? [K, V] : [K, V]`,
		`(T extends (infer K)[] ? (k: K) => K : K)[]`,
		`keyof (Item | { [T in 'x']: T }) | T`,
		`Item extends { tags: infer T extends string[] } ? T[number] : T`,
		`[T] extends [infer U extends T] ? { [K in keyof U]: boolean } : never`,
		`[T, Item] extends [infer U extends T, infer W extends Item] ? [{ [K in keyof U]: W }, { [K in keyof W]: U }] : never`,
		// The name a conditional type tests comes before its question
		// mark, as the name of an optional method does.
		`T extends Item ? (Item | null)[] : never`,
		`K extends Item ? (K | V)[] : T`,
		`T extends K ? <A>(a: A) => A : never`,
		`'name' extends keyof Item ? (Item | null)[] : never`,
		`{ a: T extends Item ? (Item)[] : V }`,
		`T extends V ? K : V extends T ? (K) : Item`,
		`(T extends Item ? 1 : 2) | (Item extends T ? (1) : 2)`,
		`{ a?: (Item); b: K extends string ? (V) : never }`,
		`{ K?(): V }`,
		`{ K?<A>(a: A): V }`,
		`T extends { m?(): Item } ? (Item) : never`,
		"T extends Item\n  ? (Item | null)[]\n  : never",
		// A line break ends a member as a separator does.
		"{\n  a: string\n  Item: number\n}",
		"{\n  a: string\n  Item: Item\n  K?: V\n}",
		"{\n  m(): void\n  Item: Item\n}",
		"{\n  m<K>(k: K): K\n  other: K\n}",
		"{\n  a: T extends Item ? K : V\n  K: K\n  V?(): V\n}",
		// A signature in a true branch ends at the false one, and the
		// extends of a constraint tests nothing.
		`T extends unknown[] ? <K>(k: K) => K : K`,
		`T extends unknown[] ? <K>(k: K) => K extends string ? K : V : K`,
		`<A extends <K>(k: K) => K extends string ? K : never>(a: A) => [A, K]`,
		`T extends [K, infer K] ? K : never`,
		`T extends [infer K, K] ? K : never`,
		`T extends { a: infer K extends string; b: K } ? K : K`,
		// The name infer declares is in scope in its own constraint, where
		// an argument that holds the same name must not be captured.
		`[Item] extends [infer $Item extends Item] ? [$Item] : never`,
		`T extends Array<infer $Item extends Item | string> ? [$Item, Item] : never`,
		// A parameter may be written as a pattern.
		`({ Item, K }: { Item: Item; K: K }, [T]: [T]) => V`,
		`(...[Item, K]: [Item, K]) => T`,
		// TypeScript's white space and line breaks are wider than ASCII.
		"Item\u00a0| K",
		"Item // tail\r| K",
		"Item // tail\u2028| K",
	} {
		names := slices.Sorted(maps.Keys(outer))
		var types []string
		for _, name := range names {
			types = append(types, outer[name])
		}
		parameters, arguments := strings.Join(names, ", "), strings.Join(types, ", ")
		n := strconv.Itoa(i)
		fmt.Fprintf(&script, "type Written%s<%s> = %s;\n", n, parameters, source)
		fmt.Fprintf(&script, "type Renamed%s = %s;\n", n, Printer{Override: rename}.Print(Opaque{Source: source}))
		fmt.Fprintf(&script, "export const agrees%s: Equal<Written%s<%s>, Renamed%s> = true;\n", n, n, arguments, n)
	}
	tstest.Compile(t, map[string]string{"renamed.ts": script.String()}, nil)
}

// A line comment would take in the code written after the type on its line.
func TestParseTSTypeTagBlocksLineComments(t *testing.T) {
	for tag, want := range map[string]string{
		"Item // set by the importer":        "Item /* set by the importer */",
		"Item //":                            "Item /* */",
		"{\n  a: string // first\n  b: T\n}": "{\n  a: string /* first */\n  b: T\n}",
		"Item // ends */ early":              "Item /* ends * / early */",
		"`https://${Host}` | 'a//b'":         "`https://${Host}` | 'a//b'",
		"Item // tail\r| T":                  "Item /* tail */\r| T",
		"Item /* kept // as written */":      "Item /* kept // as written */",
	} {
		got, ok := ParseTSTypeTag("tstype:" + strconv.Quote(tag))
		if !ok || got.Type != want {
			t.Errorf("%q: type %q, %v, want %q", tag, got.Type, ok, want)
		}
	}
}
