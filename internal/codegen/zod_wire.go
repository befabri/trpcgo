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
	zodZeroValidPrefix   = "$goZeroValid$"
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
		case typemap.TypeDefAlias, typemap.TypeDefUnion:
			check = zodWireCheck(declaredField(def), "value", "path", style, checks)
		default:
			check = "undefined"
		}
		m.add(fmt.Sprintf("function %s%s: $GoWireFailure | undefined { return %s; }", zodWirePrefix+name, typemap.ZodParameters([]string{"value: unknown", "path: readonly PropertyKey[]"}, check), check))
	}
}

// zodWireCheck returns an expression that checks value at path the way
// encoding/json decodes it into f, evaluating to a $GoWireFailure or undefined.
func zodWireCheck(f typemap.Field, value, path string, style typemap.ZodStyle, checks *zodSchemaChecks) string {
	f.Validate, f.ElementValidate = nil, nil
	info := f.Go()
	info.EnumValues = nil
	f.Tree = typemap.WithGo(f.Tree, info)
	f.Required, f.Optional, f.ValidateOmitempty = false, false, false
	var check string
	switch {
	case info.Inline != nil:
		check = zodWireObjectCheck(info.Inline.Fields, value, path, style, checks)
	case f.JSONString:
		check = zodWireValue(typemap.ZodType(f, style), value, path, checks)
		if typemap.ZodQuotedNull(info.GoKind) {
			check = value + " === \"null\" ? undefined : " + check
		}
	case info.GoKind == "[]byte":
		// A JSON array of bytes also decodes into a []byte.
		check = "Array.isArray(" + value + ") ? $goWireArray(" + value + ", " + path + ", undefined, " + zodWireElement(typemap.Field{Tree: info.DiveElement()}, style, checks) + ") : " + zodWireValue(typemap.ZodType(f, style), value, path, checks)
	default:
		switch n := typemap.Schema(f.Tree).(type) {
		case typemap.Array:
			length := "undefined"
			if info.ArrayLen != nil {
				length = strconv.FormatInt(*info.ArrayLen, 10)
			}
			check = "$goWireArray(" + value + ", " + path + ", " + length + ", " + zodWireElement(typemap.Field{Tree: n.Elem}, style, checks) + ")"
		case typemap.Record:
			keyField := typemap.Field{Tree: n.Key}
			keyCheck := "undefined"
			if zodIntegerKind(keyField.Go().GoKind) {
				info := keyField.Go()
				info.EnumValues = nil
				keyField.Tree = typemap.WithGo(typemap.Prim{Name: "string"}, info)
				keyField.JSONString, keyField.MapKey = true, true

				keyCheck = checks.check(typemap.ZodType(keyField, style))
			}
			check = "$goWireMap(" + value + ", " + path + ", " + keyCheck + ", " + zodWireElement(typemap.Field{Tree: n.Value}, style, checks) + ")"
		case typemap.Prim:
			check = zodWireValue(typemap.ZodBaseForTSType(n.Name, info.GoKind), value, path, checks)
		case typemap.Ref:
			check = zodWirePrefix + n.DisplayName() + "(" + value + ", " + path + ")"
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
			expression = zodMergeObjectExpression(def, "value", "previous", 0)
		case typemap.TypeDefAlias:
			expression = zodMergePredicate(declaredField(def), "value", "previous", 0)
		default:
			expression = "value === null && previous !== undefined ? previous : value"
		}
		m.add(fmt.Sprintf("function %s%s: unknown { return %s; }", zodMergePrefix+name, typemap.ZodParameters([]string{"value: unknown", "previous: unknown"}, expression), expression))
	}
}

// zodMergeNames returns the parameters of a merge callback that stands inside
// depth others. Each depth has names of its own, so a name in a callback's
// body always means that callback's parameter.
func zodMergeNames(depth int) (item, prior string) {
	if depth == 0 {
		return "item", "prior"
	}
	suffix := strconv.Itoa(depth + 1)
	return "item" + suffix, "prior" + suffix
}

func zodMergeObjectExpression(def typemap.TypeDef, value, previous string, depth int) string {
	item, prior := zodMergeNames(depth)
	var fields []string
	for _, field := range def.Fields {
		decode := item
		if !field.ZodOmit {
			decode = zodMergePredicate(field, item, prior, depth+1)
		}
		fields = append(fields, "["+typemap.ZodStringLiteral(field.Name)+", "+typemap.ZodParameters([]string{item + ": unknown", prior + ": unknown"}, decode)+" => "+decode+"]")
	}
	return "$goMergeObject(" + value + ", " + previous + ", [" + strings.Join(fields, ", ") + "])"
}

// zodMergePredicate returns the expression that merges value onto previous as
// Go decodes field, inside depth merge callbacks.
func zodMergePredicate(field typemap.Field, value, previous string, depth int) string {
	info := field.Go()
	item, prior := zodMergeNames(depth)
	t := typemap.Schema(field.Tree)
	var expression string
	switch {
	case info.Inline != nil:
		expression = zodMergeObjectExpression(*info.Inline, value, previous, depth)
	case field.JSONString || info.GoKind == "[]byte":
		expression = value
	default:
		switch n := t.(type) {
		case typemap.Array:
			child := typemap.Field{Tree: n.Elem}
			if info.UnknownZero {
				merge := zodMergePredicate(child, item, "undefined", depth+1)
				expression = "$goMergeArray($goFirst(" + value + ", " + strconv.FormatInt(*info.ArrayLen, 10) + "), " + typemap.ZodParameters([]string{item}, merge) + " => " + merge + ")"
			} else if info.ArrayLen != nil {
				merge := zodMergePredicate(child, item, prior, depth+1)
				decode := typemap.ZodParameters([]string{item, prior}, merge) + " => " + merge
				expression = "$goMergeFixedArray(" + value + ", " + previous + ", " + strconv.FormatInt(*info.ArrayLen, 10) + ", () => " + zodZeroValue(child) + ", " + decode + ")"
			} else {
				// A slice's elements have no previous value to merge onto.
				merge := zodMergePredicate(child, item, "undefined", depth+1)
				expression = "$goMergeArray(" + value + ", " + typemap.ZodParameters([]string{item}, merge) + " => " + merge + ")"
			}
		case typemap.Record:
			// Go decodes each map entry into a fresh value, so an object's
			// entries are already what Go holds, and null resets the map.
			return value
		case typemap.Ref:
			expression = zodMergePrefix + n.DisplayName() + "(" + value + ", " + previous + ")"
		default:
			expression = value
		}
	}
	// Without a previous value, null has nothing to retain or reset.
	if previous == "undefined" {
		return expression
	}
	// JSON null, quoted null included, resets pointers, maps, slices and
	// interfaces but leaves an existing scalar or struct unchanged.
	reset := goArrayNilEligible(info) || scalarName(t) == "unknown"
	null := value + " === null"
	if field.JSONString && typemap.ZodQuotedNull(info.GoKind) {
		null = "(" + null + " || " + value + " === \"null\")"
	}
	if reset {
		return "(" + null + " ? " + value + " : " + expression + ")"
	}
	return "(" + null + " && " + previous + " !== undefined ? " + previous + " : " + expression + ")"
}
