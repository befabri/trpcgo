---
title: Struct Tags
description: Control generated TypeScript fields, names, optionality, docs, and embedded struct behavior from Go tags.
---

Use struct tags to set generated field names, mark fields optional, and customize TypeScript types. `json` tags also control Go's JSON encoding; trpcgo-specific tags only affect generated code.

## JSON Tags

`json` tags control field names and optionality.

```go
type User struct {
    ID   string  `json:"id"`
    Name string  `json:"name"`
    Bio  *string `json:"bio,omitempty"`
}
```

Generated TypeScript:

```ts
export interface User {
  id: string;
  name: string;
  bio?: string;
}
```

Rules:

- `json:"name"` sets the TypeScript property name.
- `json:"-"` excludes the field.
- `omitempty` and `omitzero` make the field optional.
- Fields without a JSON name use the Go field name.
- Unexported fields are ignored.

Pointer fields are optional even without `omitempty`. For named structs, `validate:"required"` or `tstype:",required"` overrides that optionality, including optionality from `omitempty` and `omitzero`.

Optional fields allow omission; they do not automatically include `null`. A nil pointer without `omitempty` can still encode as JSON `null`. Use `omitempty` when nil means “leave this field out,” or explicitly model a nullable TypeScript field when `null` is part of your API.

A list or a map cannot leave a nil pointer out, so its elements include `null`: `[]*User` generates `(User | null)[]`, and `map[string]*User` generates `Record<string, User | null>`. Rules that reject nil, such as `validate:"dive,required"`, keep the element type without it, unless the list is a type of its own. Use `[]User` when no element is ever nil.

## TypeScript Overrides

Use `tstype` when Go's default type mapping needs help, such as for a type with its own `MarshalJSON`, which is `unknown` otherwise.

```go
type User struct {
    ID          string         `json:"id" tstype:",readonly"`
    Preferences map[string]any `json:"prefs" tstype:"Record<string, unknown>"`
    Internal    string         `json:"internal" tstype:"-"`
    Email       *string        `json:"email,omitempty" tstype:",required"`
}
```

| Tag | Effect |
| --- | --- |
| `tstype:"SomeType"` | Replaces the generated TypeScript type. |
| `tstype:",readonly"` | Emits a readonly property. |
| `tstype:",required"` | Makes a pointer, `omitempty`, or `omitzero` field required. |
| `tstype:"-"` | Excludes the field from generated TypeScript and Zod metadata. |
| `tstype:",extends"` | For embedded structs, emits TypeScript `extends` instead of flattening. |

Type overrides may include commas, such as `Record<string, unknown>`.

Type overrides only change TypeScript; JSON encoding and Zod validation still follow the Go type. Where the schema accepts any JSON, the parsed value has the type of the tag.

`tstype:"-"` also removes the field from the Zod schema, so a strict schema rejects the key even though Go still decodes it. Use `zod_omit:"true"` to keep the key and skip only its client validation, or `json:"-"` to exclude the field from JSON.

## Field Documentation

Static generation converts Go doc comments to JSDoc.

```go
// User represents a registered user in the system.
type User struct {
    // The unique identifier for this user.
    ID string `json:"id" tstype:",readonly"`
}
```

Use `ts_doc` when you need documentation from a tag, including in runtime reflection generation:

```go
type CreateUserInput struct {
    Name string `json:"name" ts_doc:"Human-readable display name."`
}
```

Standard Zod output adds field documentation with `.describe(...)`. In static generation, a Go field doc comment takes precedence over `ts_doc`; reflection generation uses the tag.

## Embedded Structs

Embedded structs without a JSON name are flattened by default. Adding a name, such as ``Base `json:"base"` ``, generates a nested `base` field instead.

```go
type Base struct {
    ID string `json:"id"`
}

type User struct {
    Base
    Name string `json:"name"`
}
```

Embedded fields follow Go's JSON field selection rules. A field declared on the outer struct takes precedence over an embedded field with the same JSON name. Fields from an optional embedded pointer are optional too.

Use `tstype:",extends"` to preserve inheritance in TypeScript:

```go
type User struct {
    Base `tstype:",extends"`
    Name string `json:"name"`
}
```

An embedded `*Base` with `tstype:",extends"` generates `extends Partial<Base>`. Add `required` to the tag to generate `extends Base`.

If embedded fields conflict, inheritance is recursive, or the base is an alias of an anonymous struct, the generator flattens the fields. Zod schemas include embedded fields and their validation rules in the object schema.

Use `tstype:",extends"` only for bases that generate an interface. If the base maps to a scalar, such as `time.Time` mapping to `string`, the embedding type becomes `unknown` and its Zod schema accepts any value.

## Related Tags

`validate` supplies constraints for generated Zod schemas; `required` also makes fields required in TypeScript interfaces. `zod_omit:"true"` excludes a field from Zod while keeping it in TypeScript. See [Zod Schemas](/zod-schemas/) for examples and supported rules.
