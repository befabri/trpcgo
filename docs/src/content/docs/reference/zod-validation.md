---
title: Zod Validation
description: How generated Zod schemas match go-playground/validator and encoding/json in edge cases.
---

Generated schemas accept and reject what the Go server does: validator's rules applied to the value `encoding/json` decodes. This page lists the cases where that behavior is not obvious. For everyday use, see [Zod Schemas](/zod-schemas/).

Checks follow validator v10.30.6 or newer and are tested on Go 1.26 and Go 1.27. Email, URL, IP, and timestamp checks use parsers derived from Go's, and Unicode character classes use the generator's Go Unicode tables.

## Tags

- String `min`, `max`, `len`, `gt`, `gte`, `lt`, and `lte` count Unicode code points, as validator counts runes.
- `0x2C` and `0x7C` in a parameter stand for a literal comma and pipe.
- A format combined with another rule must satisfy both: `email,oneof=admin@example.com` accepts only that address.
- `numeric` on a numeric Go field keeps the numeric schema instead of applying a string pattern.
- Unsupported tags and invalid parameters become comments in the generated schema. Set `Strict` in [custom validation rules](/zod-schemas/#custom-validation-rules) to fail generation instead.
- A rule that panics in validator on the field's Go kind, such as `oneof` on a float or `lowercase` on a number, fails generation.
- Malformed `dive` or `keys` scopes fail generation.

## Required And Omission

- `validate:"omitempty"` does not make a key optional; only an optional TypeScript property does. See [Struct Tags](/struct-tags/#json-tags).
- Rules before an omission tag always run: `required,omitempty,min=3` rejects `""` through `required` and skips only `min`.
- `omitempty` and `omitzero` on a struct skip its own rules while no field is set. Without them, a struct that is left out is validated as the zero value Go creates, so the schema requires the key when that value breaks a rule.
- On a struct that holds a [type that marshals itself](#types-that-marshal-themselves), `omitempty` and `omitzero` become comments: while that value is present, only Go can tell whether the struct is zero, and the schema applies its rules.
- On an embedded struct, the schema applies the rules whatever `omitempty` or `omitzero` say.
- `validate:"-"` skips the field and the rules of a struct it holds.
- `omitnil` skips nil pointers, maps, and slices, and still validates scalar zero values.
- `omitempty` on a map or slice skips only nil. A present empty collection still runs the later rules.
- `omitzero` looks through pointers: a pointer to `0` or `""` skips the later rules, and so does an empty map or slice.
- `encoding/json` decodes every JSON string, even `""`, into a non-nil `[]byte`. On a `[]byte` field, `omitempty` and `omitnil` never skip a supplied value and `required` accepts any value. `omitzero` skips a value whose decoded length is zero, such as `""` or a string of line breaks.
- `structonly` and `nostructlevel` end a field's rule list; rules after them never run in Go and are not generated.
- On a struct field, `structonly` and `nostructlevel` skip the nested struct's field rules, so only its JSON shape is checked. `structonly` still applies the struct's `StructRules`; `nostructlevel` skips them too.

## Containers

- A slice or map of structs validates its elements only after `dive`. Without it, elements are checked for JSON shape only. Struct fields and pointers to structs are always validated.
- The exported schema of a named slice, array, or map type validates every struct its elements reach, as `StructValidator` does for a procedure input. A struct field of that type still validates its elements only after `dive`.
- Each `dive` follows one level of a recursive collection. For a field of type `Forest` with `type Forest []Forest`, `validate:"dive,dive,min=1"` requires every slice two levels down to have at least one element.
- A rule after `dive` on a field of a collection's own element applies at every depth. In `type Menu []*struct{ Children Menu }` with `validate:"max=3,dive,required"` on `Children`, every menu holds at most three entries and none of them is `null`.
- Integer map keys must be written as JavaScript writes the integer and fit the Go key type. `"01"` and `"+1"` are rejected, as strict input rejects them, so no two keys name one entry.
- Map keys of a named scalar type accept any value of that type. Declared constants neither require entries nor restrict keys.
- `oneof` on map keys, as in `dive,keys,oneof=low high,endkeys`, restricts the keys and requires none of them.
- `[]byte` fields are Base64 in JSON. Size rules count decoded bytes, and element rules validate those bytes.
- `unique` works on comparable values, and `unique=Field` on struct elements.
- `unique` fails generation on noncomparable values, which panic in validator, and on nested pointer identity. `unique=Field` fails when the field is missing, unexported, or not in the JSON.
- `unique` over `json.Number` fails generation unless the field has `json:",string"`, which keeps the text Go compares.

## Fixed Arrays

- Go fixed arrays keep their declared length. Schemas pad a short array with Go zero values and ignore extra entries before validating.
- Padding can produce `null` for pointers, maps, and slices, including inside nested structs. Generated types allow `null` in those positions, so parsed data stays assignable to `RouterInputs` and `RouterOutputs`. Named struct declarations and `tstype` overrides are unchanged.
- `required` rejects an all-zero array. `omitempty` skips the later rules, including `dive`, for an all-zero array.
- A non-nil pointer or an empty map or slice inside an array counts as nonzero.
- A missing optional array is validated as the zero array Go creates.
- Element rules run only after `dive`. JSON type and range checks always apply.
- Element keys match field names exactly, as strict input requires.
- A `time.Time` element is zero only when it is Go's zero time in UTC, as `reflect.Value.IsZero` sees it. Fractional digits after the ninth are dropped, and any explicit offset, even `+00:00`, makes the value nonzero.
- Zero-value rules that depend on fields JSON cannot set, on the zero values of `json.Number` and `json.RawMessage`, or on a type that marshals itself fail generation. A short array of types that marshal themselves as text stays short, and Go fills it up.

## Cross-Field Rules

- Numbers compare decoded values. Integers with `json:",string"` compare without losing precision.
- String `eqfield` and `nefield` compare contents. `gtfield`, `gtefield`, `ltfield`, and `ltefield` on strings compare UTF-8 byte lengths.
- Array, slice, and map `eqfield` and `nefield` compare lengths, not elements. Ordered rules on collections follow validator's reflection behavior; use size tags such as `min=2` or `gt=1` for size limits.
- `time.Time` compares instants across timezone offsets, to the nanosecond.
- Fields of different Go kinds compare as validator compares them, even when their TypeScript types match: `eqfield` between an `int` and an `int64` fails.
- A target that JSON never sets, such as an unexported field or one tagged `json:"-"`, compares as its Go zero value.
- A target field that does not exist fails the comparison, except for `nefield`, which passes.
- Refinements respect pointer presence, omission tags, and whether a field promoted from an embedded pointer exists.
- An OR group produces one check with one error path.
- Nested paths such as `eqfield=Address.Code` fail generation. `*csfield` rules are not supported.

## Numbers

- Integer schemas require whole numbers within the Go type's bounds where JavaScript can represent them. Go `int` uses Zod's safe-integer range, and larger `int64` and `uint64` values lose precision as JavaScript numbers.
- Generic schemas keep the Go kinds of their type arguments, so `Box[int8]` and `Box[int16]` have different bounds even though both are TypeScript numbers.
- `float32` values and numeric rule parameters are rounded to 32 bits before comparison: `1.00000001` compares as `1`. Parsed output keeps the original number.
- Declared constants do not restrict a named type: its schema accepts any value of the underlying type. Add `oneof` to restrict it.
- A `json.Number` field is a `number` in TypeScript and in its schema, so a quoted numeric string that Go accepts is rejected. Its rules compare the decimal text JavaScript prints, where validator compares the text Go stored.

## JSON String Fields

Use `json:",string"` when an integer must stay exact across its full range:

```go
type LedgerInput struct {
    Amount int64 `json:"amount,string" validate:"gte=0"`
}
```

The TypeScript property is a string, and the schema validates the integer with `BigInt`. Parsing returns the string unchanged.

- The option also works on float, bool, string, and `json.Number` fields, and keeps their string encoding.
- Quoted floats follow Go's grammar for the option, including hexadecimal floats and digit separators, and round to the field's float size. Cross-field comparisons use the same rounding.
- A quoted `json.Number` accepts what Go's decoder stores, and its rules see that text. See [Go Versions](#go-versions).
- The string `"null"` validates as a JSON `null` does in Go: pointers are nil and other fields keep their zero value. Parsing keeps `"null"`.

## Strings And Time

- String rules check the text Go decodes. Unpaired surrogate escapes become U+FFFD, as in Go; valid pairs are kept.
- `time.Time` accepts Go's JSON timestamp grammar, including offsets, comma fractions, and the other spellings Go accepts. Parsing keeps the original string, and comparisons use its offset and full nanosecond precision.
- Go's `time.Time.UnmarshalJSON` can tell escaped timestamp characters from literal ones. `JSON.parse` has already decoded them, so schemas cannot.
- `min`, `max`, `gt`, `gte`, `lt`, and `lte` on `time.Time` compare with the server's current time in Go and become comments in the schema.

## Types That Marshal Themselves

- The schema follows the method Go reads the type with: any string for `UnmarshalText`, any JSON for `UnmarshalJSON`. Which strings are valid, only the server knows.
- With `UnmarshalJSON` and no method that writes, the schema follows the Go fields and their rules, as the client's type does.
- Where the schema accepts any JSON, a `tstype` is the type of the parsed value: on a type with `UnmarshalJSON`, on `any`, and on a list or a map of them. The schema checks nothing more for it.
- A string type with text methods stays a string with its constants and rules.
- A type that Go does not read as it writes it, for example with `MarshalText` alone, has the TypeScript type of what Go sends and a schema of what Go reads.
- The rules of the field and of the type's own fields see the value the method made, so they run on the server alone and become comments. So does a cross-field rule that compares such a value. `required` and the omission tags still apply to a pointer.
- `unique` on a list or a map of such types compares their JSON, so two spellings of one value count as two. It becomes a comment when the value holds a pointer, as `netip.Addr` does, and so does `unique=Field`, whose field the JSON need not show.
- `required`, `omitempty` and `omitzero` on a fixed array of such types fail generation: how the zero value is written is unknown.

## Go Versions

Schemas follow the Go toolchain that generates them: its Unicode tables and its `encoding/json` decoder. Go 1.27 moved to Unicode 17 and to `encoding/json/v2`. Building with `GOEXPERIMENT=nojsonv2` keeps the original decoder.

- `alphaunicode`, `alphanumunicode`, `lowercase`, and `uppercase` use the generating Go's Unicode tables.
- `url` follows the generating Go's `net/url`, including its `urlstrictcolons` GODEBUG setting. Go 1.27 rejects a bracket after the first character of a host and accepts extra host colons for every scheme but `http` and `https`.
- A tag naming a key Go rejects keeps the Go field name. Go 1.27's default decoder accepts symbols such as emoji, and ignores a field whose tag name holds a backslash or quote.
- Go 1.27's default decoder accepts a leading `+` in quoted integers, and any `strconv.ParseFloat` syntax in quoted floats, including `Inf` and `NaN`.
- For a field of a defined pointer type such as `type Num *int`, Go 1.27's default decoder honors `json:",string"`. The original decoder ignores the option and expects a number. Both honor it on `*int` and an alias such as `type Num = *int`. Both ignore it on `**int`. The TypeScript type of the field follows the same decoder.
- A quoted `NaN` is nonzero for `required` and unequal to every value, itself included.
- Go 1.27's default decoder stores only a JSON number in a quoted `json.Number`. The original decoder also stores text that starts like a number, or a nested string literal holding one.
- Go 1.27's default decoder rejects an unpaired surrogate escape inside a quoted string's nested literal.

## Custom Rule Predicates

- Scalar predicates receive the value Go decodes: `float32` values are rounded, unpaired surrogates are replaced, and integer `json:",string"` fields and integer map keys arrive as `bigint`.
- Collection predicates and `StructRules` receive the parsed JSON value.
- The parameter is a string, with `0x2C` and `0x7C` decoded.
- Aliases expand before field names resolve and before `dive` and `keys` scopes compile.
- Alias cycles, malformed scopes, aliases used in OR groups or given parameters, and rules used outside their `GoKinds` fail generation.
- Built-in tags cannot be redefined. Set a different `TagName` to change their behavior.
- A `StructRules` key that matches no type, several types, or a non-struct fails generation. Where functions declare several types of one name, write the generated name of a later one, such as `Range2`, or give the types different names.
- `StructRules` do not translate Go struct-level validation functions. Attach checks for fields promoted from embedded structs to the containing type.
- `Strict` accepts rules marked `ServerOnly`.

## Zod-Only Omit

- A `zod_omit` field becomes an optional property with no runtime check, typed as the field's TypeScript type, such as `z.custom<string>().optional()`. Strict schemas accept the key, and its value passes through unchanged.
- A `tstype` on a `zod_omit` field is its type in the schema as written, such as `z.custom<Array<string>>().optional()`. A generated type it names keeps its structure. Generation fills in the type arguments of generic types, including inherited fields. For example, `tstype:"ReadonlyArray<T>"` in `Page[T]` becomes `ReadonlyArray<string>` in the schema for `Page[string]`. An argument is written as a field of its type is, so `T` is `string` for `Page[[]byte]`. A tag inside an anonymous struct passed as a type argument can name a parameter of the declaration around it; the client type resolves it where that declaration is generic, and the schema uses `unknown`. The same holds for a parameter of a generic alias that only a tag names, as in ``type Event[P any] = struct { Payload any `tstype:"P"` }``: Go has one type for `Box[Event[Login]]` and `Box[Event[Logout]]`, so they share a schema.
- Named types used only by omitted fields get type-only declarations and no schema, so their rules never run.

## Limits

- JSON `null` on a non-pointer field and a missing required key are rejected, although Go leaves the zero value for both. Clients of the generated types cannot send either.
- Go validator functions and options are not read from `WithValidator`. Declare client counterparts with [custom validation rules](/zod-schemas/#custom-validation-rules).
- Conditional tags such as `required_if` and `excluded_with`, and nested field namespaces, are not supported.
- Values of a recursive type nested a few thousand levels deep can exceed the JavaScript stack, although Go decodes up to 10,000 levels.
- Objects reject unknown keys by default, matching strict input. `WithStrictInput(false)` or `--zod-allow-unknown-fields` generates objects that keep them unvalidated, including a key that differs from a field only in case, which Go's decoder assigns to the field.
- Nullability, coercion, defaults, and transformations are not inferred.
- A field whose JSON key is `__proto__` fails generation, `zod_omit` included. Zod skips that key, so no schema can check it or keep its value. In a map, the schema leaves the key out of the parsed value, and strict input rejects it. Inside an `any` value the schema keeps the key, and strict input rejects it there as well.
