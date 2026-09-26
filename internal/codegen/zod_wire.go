package codegen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
)

// Names derived from a definition join a family prefix and the definition's
// name with $. Definition names never contain $, so a derived name cannot
// meet a fixed helper of the same family, such as $goWireKind, or a name of
// another family.
const (
	zodWirePrefix        = "$goWire$"
	zodMergePrefix       = "$goMerge$"
	zodZeroPrefix        = "$goZero$"
	zodIsZeroPrefix      = "$goIsZero$"
	zodArrayPrefix       = "$goArray$"
	zodArrayWirePrefix   = "$goArrayWire$"
	zodUnvalidatedPrefix = "$goUnvalidated$"
)

// writeZodWireChecks declares, for each type, a check of what encoding/json
// rejects, kept apart from validation: an omitted zero array skips its rules,
// yet a type or range error in it still fails decoding. The checks are
// functions, so recursive types need neither initialization order nor
// recursive schema inference, and they never change a value.
//
// A check returns the first value encoding/json would reject, with the issues
// Zod reports for it and its path in the raw input, or undefined.
func writeZodWireChecks(m *zodModule, order []string, defs map[string]typemap.TypeDef, style typemap.ZodStyle, checks *zodSchemaChecks, allowUnknown bool) {
	unknownField := `return { path, issues: [{ code: "unrecognized_keys", keys: [name], input: value }] };`
	if allowUnknown {
		unknownField = "continue;"
	}
	m.addSource(strings.ReplaceAll(`type $GoCheck = ((value: unknown) => boolean) & { issues(value: unknown): readonly object[] };
type $GoWireFailure = { path: readonly PropertyKey[]; issues: readonly object[] };
type $GoWire = (value: unknown, path: readonly PropertyKey[]) => $GoWireFailure | undefined;

// Issues keep the codes and fields Zod gives them, so a failure reads like
// Zod's own validation error at the failing value's path.
function $goWireIssues(failure: $GoWireFailure): z.core.$ZodRawIssue[] {
  return failure.issues.map((issue) => ({ ...issue, path: [...failure.path, ...((issue as { path?: PropertyKey[] }).path ?? [])] }) as z.core.$ZodRawIssue);
}

function $goWireValue(check: $GoCheck, value: unknown, path: readonly PropertyKey[]): $GoWireFailure | undefined {
  return check(value) ? undefined : { path, issues: check.issues(value) };
}
function $goWireKind(expected: string, value: unknown, path: readonly PropertyKey[]): $GoWireFailure {
  return { path, issues: [{ code: "invalid_type", expected, input: value }] };
}
function $goWireObject(value: unknown, path: readonly PropertyKey[], fields: Record<string, $GoWire>): $GoWireFailure | undefined {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return $goWireKind("object", value, path);
  const names = Object.keys(fields);
  for (const [name, item] of Object.entries(value)) {
    if (!names.includes(name)) UNKNOWN_FIELD
    const failure = fields[name]!(item, [...path, name]);
    if (failure) return failure;
  }
  return undefined;
}
function $goWireMap(value: unknown, path: readonly PropertyKey[], key: $GoCheck | undefined, element: $GoWire): $GoWireFailure | undefined {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return $goWireKind("record", value, path);
  for (const [name, item] of Object.entries(value)) {
    if (key !== undefined && !key(name)) return { path: [...path, name], issues: [{ code: "invalid_key", origin: "record", issues: key.issues(name), input: name }] };
    const failure = element(item, [...path, name]);
    if (failure) return failure;
  }
  return undefined;
}
// encoding/json skips the elements beyond a fixed array's length.
function $goWireArray(value: unknown, path: readonly PropertyKey[], length: number | undefined, element: $GoWire): $GoWireFailure | undefined {
  if (!Array.isArray(value)) return $goWireKind("array", value, path);
  const count = length === undefined ? value.length : Math.min(length, value.length);
  for (let index = 0; index < count; index++) {
    const failure = element(value[index], [...path, index]);
    if (failure) return failure;
  }
  return undefined;
}`, "UNKNOWN_FIELD", unknownField))
	for _, name := range order {
		def, ok := defs[name]
		if !ok {
			continue
		}
		// zodWireCheck guards null itself; an object check needs the guard here.
		var check string
		switch def.Kind {
		case typemap.TypeDefInterface:
			check = "value == null ? undefined : " + zodWireObjectCheck(def.Fields, "value", "path", style, checks)
		case typemap.TypeDefAlias:
			field := typemap.Field{Type: def.AliasOf}
			if def.Underlying != nil {
				field = *def.Underlying
			}
			check = zodWireCheck(field, "value", "path", style, checks)
		case typemap.TypeDefUnion:
			check = zodWireCheck(enumUnderlyingField(def), "value", "path", style, checks)
		default:
			check = "undefined"
		}
		m.add(fmt.Sprintf("function %s%s: $GoWireFailure | undefined { return %s; }", zodWirePrefix+name, typemap.ZodParameters([]string{"value: unknown", "path: readonly PropertyKey[]"}, check), check))
	}
}

// zodWireCheck returns an expression that checks value at path the way
// encoding/json decodes it into f, evaluating to a $GoWireFailure or undefined.
func zodWireCheck(f typemap.Field, value, path string, style typemap.ZodStyle, checks *zodSchemaChecks) string {
	f.Type = zodFieldType(f)
	f.Validate, f.ElementValidate, f.EnumValues = nil, nil, nil
	f.Required, f.Optional, f.ValidateOmitempty = false, false, false
	var check string
	switch {
	case f.Inline != nil:
		check = zodWireObjectCheck(f.Inline.Fields, value, path, style, checks)
	case f.JSONString:
		check = zodWireValue(typemap.ZodType(f, style), value, path, checks)
		if typemap.ZodQuotedNull(f.GoKind) {
			check = value + " === \"null\" ? undefined : " + check
		}
	case f.GoKind == "[]byte":
		// A JSON array of bytes also decodes into a []byte.
		check = "Array.isArray(" + value + ") ? $goWireArray(" + value + ", " + path + ", undefined, " + zodWireElement(typemap.Field{Type: "number", GoKind: "uint8"}, style, checks) + ") : " + zodWireValue(typemap.ZodType(f, style), value, path, checks)
	default:
		if element, ok := strings.CutSuffix(f.Type, "[]"); ok {
			length := "undefined"
			if f.ArrayLen != nil {
				length = strconv.FormatInt(*f.ArrayLen, 10)
			}
			check = "$goWireArray(" + value + ", " + path + ", " + length + ", " + zodWireElement(zodElementField(unwrapZodParentheses(element), f.Element), style, checks) + ")"
		} else if key, element, ok := zodRecordTypes(f.Type); ok {
			keyField := zodElementField(key, f.Key)
			if keyField.Type == "number" && keyField.GoKind == "" {
				keyField.GoKind = "int"
			}
			keyCheck := "undefined"
			if zodIntegerKind(keyField.GoKind) {
				keyField.Type, keyField.JSONString, keyField.MapKey = "string", true, true
				keyField.EnumValues = nil
				keyCheck = checks.check(typemap.ZodType(keyField, style))
			}
			check = "$goWireMap(" + value + ", " + path + ", " + keyCheck + ", " + zodWireElement(zodElementField(element, f.Element), style, checks) + ")"
		} else if base := typemap.ZodBaseForTSType(f.Type, f.GoKind); base != "" {
			check = zodWireValue(base, value, path, checks)
		} else if fields, ok := inlineTypeFields(f.Type); ok {
			check = zodWireObjectCheck(fields, value, path, style, checks)
		} else {
			check = zodWirePrefix + f.Type + "(" + value + ", " + path + ")"
		}
	}
	return "(" + value + " == null ? undefined : " + check + ")"
}

// zodWireObjectCheck checks a struct's fields, matched as encoding/json
// matches JSON keys, and reports a failure at the Go field's JSON name.
func zodWireObjectCheck(fields []typemap.Field, value, path string, style typemap.ZodStyle, checks *zodSchemaChecks) string {
	var members []string
	for _, field := range fields {
		check := "() => undefined"
		if !field.ZodOmit {
			check = zodWireElement(field, style, checks)
		}
		// Computed keys preserve a Go JSON field literally named __proto__.
		members = append(members, "["+typemap.ZodStringLiteral(field.Name)+"]: "+check)
	}
	return "$goWireObject(" + value + ", " + path + ", {" + strings.Join(members, ", ") + "})"
}

// zodWireElement returns a $GoWire function checking one field or element.
func zodWireElement(f typemap.Field, style typemap.ZodStyle, checks *zodSchemaChecks) string {
	return "(item: unknown, path: readonly PropertyKey[]) => " + zodWireCheck(f, "item", "path", style, checks)
}

func zodWireValue(schema, value, path string, checks *zodSchemaChecks) string {
	return "$goWireValue(" + checks.check(schema) + ", " + value + ", " + path + ")"
}

// writeZodMergeHelpers declares the decoders that merge a value onto the one
// Go already holds, as Go decodes a fixed-array element onto its zero value:
// an object merges into a struct field by field, and null keeps a scalar or
// struct but resets a pointer, map, slice or interface.
func writeZodMergeHelpers(m *zodModule, order []string, defs map[string]typemap.TypeDef, style typemap.ZodStyle) {
	m.addSource(`type $GoJSONDecoder = (value: unknown, previous: unknown) => unknown;

// A fixed-array element decodes into its Go zero value, so an element object
// is merged onto that value before its schema validates it.
function $goDecodeStruct<S extends z.core.$ZodType>(schema: S, decode: (value: unknown) => unknown) {
  return z.pipe(z.transform<z.core.input<S>, unknown>((input) => input === null || typeof input !== "object" ? input : decode(input)), schema);
}

function $goMergeObject(raw: unknown, previous: unknown, fields: readonly (readonly [string, $GoJSONDecoder])[]): unknown {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw) || previous === undefined) return raw;
  const values = new Map<string, unknown>(previous !== null && typeof previous === "object" && !Array.isArray(previous) ? Object.entries(previous) : []);
  for (const [name, value] of Object.entries(raw)) {
    const field = fields.find(([field]) => field === name);
    values.set(name, field === undefined ? value : field[1](value, values.get(name)));
  }
  return Object.fromEntries(values);
}

// A JSON array decodes into a new slice, so no element has a previous value.
function $goMergeArray(raw: unknown, decode: (value: unknown) => unknown): unknown {
  return Array.isArray(raw) ? raw.map((item) => decode(item)) : raw;
}
`)
	for _, name := range order {
		def, ok := defs[name]
		if !ok {
			continue
		}
		var expression string
		switch def.Kind {
		case typemap.TypeDefInterface:
			expression = zodMergeObjectExpression(def, "value", "previous")
		case typemap.TypeDefAlias:
			field := typemap.Field{Type: def.AliasOf}
			if def.Underlying != nil {
				field = *def.Underlying
			}
			expression = zodMergePredicate(field, "value", "previous")
		default:
			expression = "value === null && previous !== undefined ? previous : value"
		}
		m.add(fmt.Sprintf("function %s%s: unknown { return %s; }", zodMergePrefix+name, typemap.ZodParameters([]string{"value: unknown", "previous: unknown"}, expression), expression))
	}
}

func zodMergeObjectExpression(def typemap.TypeDef, value, previous string) string {
	var fields []string
	for _, field := range def.Fields {
		decode := "item"
		if !field.ZodOmit {
			decode = zodMergePredicate(field, "item", "prior")
		}
		fields = append(fields, "["+typemap.ZodStringLiteral(field.Name)+", "+typemap.ZodParameters([]string{"item: unknown", "prior: unknown"}, decode)+" => "+decode+"]")
	}
	return "$goMergeObject(" + value + ", " + previous + ", [" + strings.Join(fields, ", ") + "])"
}

func zodMergePredicate(field typemap.Field, value, previous string) string {
	ts := zodFieldType(field)
	var expression string
	switch {
	case field.Inline != nil:
		expression = zodMergeObjectExpression(*field.Inline, value, previous)
	case field.JSONString || field.GoKind == "[]byte":
		expression = value
	default:
		if element, ok := strings.CutSuffix(ts, "[]"); ok {
			child := zodElementField(unwrapZodParentheses(element), field.Element)
			if field.ArrayLen != nil {
				merge := zodMergePredicate(child, "item", "prior")
				decode := typemap.ZodParameters([]string{"item", "prior"}, merge) + " => " + merge
				expression = "$goMergeFixedArray(" + value + ", " + previous + ", " + strconv.FormatInt(*field.ArrayLen, 10) + ", () => " + zodZeroValue(child) + ", " + decode + ")"
			} else {
				// A slice's elements have no previous value to merge onto.
				merge := zodMergePredicate(child, "item", "undefined")
				expression = "$goMergeArray(" + value + ", " + typemap.ZodParameters([]string{"item"}, merge) + " => " + merge + ")"
			}
		} else if _, _, record := zodRecordTypes(ts); record {
			// Go decodes each map entry into a fresh value, so an object's
			// entries are already what Go holds, and null resets the map.
			return value
		} else if typemap.ZodBaseForTSType(ts, "") != "" || ts == "never" {
			expression = value
		} else if fields, ok := inlineTypeFields(ts); ok {
			expression = zodMergeObjectExpression(typemap.TypeDef{Fields: fields}, value, previous)
		} else {
			expression = zodMergePrefix + ts + "(" + value + ", " + previous + ")"
		}
	}
	// Without a previous value, null has nothing to retain or reset.
	if previous == "undefined" {
		return expression
	}
	// JSON null, quoted null included, resets pointers, maps, slices and
	// interfaces but leaves an existing scalar or struct unchanged.
	reset := field.IsPointer || field.GoKind == "map" || field.GoKind == "slice" || field.GoKind == "[]byte" || field.GoKind == "unknown" || field.GoKind == "json.RawMessage" || ts == "unknown"
	null := value + " === null"
	if field.JSONString && typemap.ZodQuotedNull(field.GoKind) {
		null = "(" + null + " || " + value + " === \"null\")"
	}
	if reset {
		return "(" + null + " ? " + value + " : " + expression + ")"
	}
	return "(" + null + " && " + previous + " !== undefined ? " + previous + " : " + expression + ")"
}

func writeZodIntegerMapHelpers(m *zodModule) {
	m.addSource(`// Go decodes map keys before validator sees the map. Keys such as "01" and
// "1" name one entry, and Go keeps whichever comes last in the JSON text; an
// object has lost that order, so it may hold only one of them.
function $goIntegerMap<S extends z.core.$ZodType>(schema: S, key: z.core.$ZodType, wireValue: $GoWire) {
  // Keep the public input type; the normalized object still needs schema
  // validation before it can claim any particular output type.
  return z.pipe(z.transform<z.core.input<S>, unknown>((input, ctx) => {
    if (input === null || typeof input !== "object" || Array.isArray(input)) return input;
    const result: Record<string, unknown> = {};
    const seen = new Map<string, string>();
    for (const [name, value] of Object.entries(input)) {
      const keyResult = z.safeParse(key, name);
      if (!keyResult.success) {
        ctx.issues.push({ code: "invalid_key", origin: "record", issues: keyResult.error.issues, input: name, path: [name] } as z.core.$ZodRawIssue);
        return input;
      }
      const failure = wireValue(value, [name]);
      if (failure) {
        ctx.issues.push(...$goWireIssues(failure));
        return input;
      }
      const canonical = BigInt(name).toString();
      const alias = seen.get(canonical);
      if (alias !== undefined) {
        ctx.issues.push({ code: "custom", input, path: [name], message: "Keys " + JSON.stringify(alias) + " and " + JSON.stringify(name) + " both decode to map key " + canonical });
        return input;
      }
      seen.set(canonical, name);
      result[canonical] = value;
    }
    return result;
  }), schema);
}`)
}
