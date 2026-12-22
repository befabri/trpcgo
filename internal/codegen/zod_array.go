package codegen

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
)

func writeZodArrayHelpers(m *zodModule, order []string, defs map[string]typemap.TypeDef) {
	m.addSource(`function $goEmbeddedPresent(value: unknown, names: readonly string[]): boolean {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return false;
  return Object.entries(value).some(([name, item]) => item !== undefined && names.includes(name));
}

function $goFixedArray<S extends z.core.$ZodType>(schema: S, length: number, zero: () => unknown, decode: (value: unknown, previous: unknown) => unknown) {
  return z.pipe(z.transform<z.core.input<S>, unknown>((input) => $goMergeFixedArray(input, undefined, length, zero, decode)), schema);
}

function $goMergeFixedArray(raw: unknown, previous: unknown, length: number, zero: () => unknown, decode: (value: unknown, previous: unknown) => unknown): unknown {
  if (!Array.isArray(raw)) return raw;
  const result: unknown[] = [];
  for (let index = 0; index < length; index++) {
    if (index >= raw.length) result.push(zero());
    else result.push(decode(raw[index], Array.isArray(previous) && index < previous.length ? previous[index] : zero()));
  }
  return result;
}

// Go fills an array up with zero values. Only the methods of a type that
// marshals itself know how to write its zero, so the elements that are not
// there stay out, and Go adds them.
function $goShortArray<S extends z.core.$ZodType>(schema: S, length: number, decode: (value: unknown) => unknown) {
  return z.pipe(z.transform<z.core.input<S>, unknown>((input) => $goMergeArray($goFirst(input, length), decode)), schema);
}

function $goFirst(raw: unknown, length: number): unknown {
  return Array.isArray(raw) ? raw.slice(0, length) : raw;
}
`)
	for _, name := range order {
		def, ok := defs[name]
		if !ok {
			continue
		}
		expression := "null"
		switch def.Kind {
		case typemap.TypeDefInterface:
			expression = zodZeroObject(def)
		case typemap.TypeDefAlias, typemap.TypeDefUnion:
			expression = zodZeroValue(declaredField(def))
		}
		m.add(fmt.Sprintf("function %s(): unknown { return %s; }", zodZeroPrefix+name, expression))
	}
}

func zodZeroObject(def typemap.TypeDef) string {
	return zodZeroObjectForValue(def, "")
}

// zodZeroObjectForValue returns the Go zero of def as an object expression.
// A field promoted through an embedded pointer exists only once the pointer is
// allocated, so its zero is included only when value supplies a field of the
// same embedding, and left out when there is no value.
func zodZeroObjectForValue(def typemap.TypeDef, value string) string {
	var fields []string
	var groups [][]string
	var groupFields [][]string
	groupIndex := make(map[string]int)
	for _, field := range def.Fields {
		if field.ZodOmit {
			continue
		}
		if !field.Go().IsPointer && typemap.ByMethod(field.Go().GoKind) && typemap.ZodFieldOptional(field) {
			continue // Only its method knows how the zero is written.
		}
		member := "[" + typemap.ZodStringLiteral(field.Name) + "]: " + zodZeroValue(field)
		if len(field.WhenAnyPresent) == 0 {
			fields = append(fields, member)
			continue
		}
		if value == "" {
			continue
		}
		names := make([]string, len(field.WhenAnyPresent))
		for i, name := range field.WhenAnyPresent {
			names[i] = typemap.ZodStringLiteral(name)
		}
		key := strings.Join(names, ",")
		index, exists := groupIndex[key]
		if !exists {
			index = len(groups)
			groupIndex[key] = index
			groups = append(groups, names)
			groupFields = append(groupFields, nil)
		}
		groupFields[index] = append(groupFields[index], member)
	}
	for index, names := range groups {
		fields = append(fields, "...($goEmbeddedPresent("+value+", ["+strings.Join(names, ", ")+"]) ? {"+strings.Join(groupFields[index], ", ")+"} : {})")
	}
	return "({" + strings.Join(fields, ", ") + "})"
}

func zodZeroValue(field typemap.Field) string {
	info := field.Go()
	if info.IsPointer {
		return "null"
	}
	if field.JSONString {
		zero := "0"
		switch info.GoKind {
		case "string":
			zero = `""`
		case "bool":
			zero = "false"
		case "json.Number":
			// Rules on a padded zero Number fail generation, so the spelling
			// only has to decode: the quoted null on a lenient decoder, any
			// number on a strict one, which has no spelling for empty text.
			zero = "null"
			if !typemap.ZodQuotedNull(info.GoKind) {
				zero = "0"
			}
		}
		return typemap.ZodStringLiteral(zero)
	}
	// A recursive array reference has a length but no children. Its named
	// zero helper below knows the element type.
	if info.ArrayLen != nil && info.Element != nil {
		return "Array.from({length: " + strconv.FormatInt(*info.ArrayLen, 10) + "}, () => " + zodZeroValue(typemap.Field{Tree: info.Element}) + ")"
	}
	if info.Inline != nil {
		return zodZeroObject(*info.Inline)
	}
	switch info.GoKind {
	case "map", "slice", "[]byte", "unknown", "json.RawMessage", typemap.KindJSON:
		return "null"
	case "string":
		return `""`
	case "bool":
		return "false"
	case "time.Time":
		return `"0001-01-01T00:00:00Z"`
	case "json.Number":
		return "0"
	}
	if zodNumericKind(info.GoKind) {
		return "0"
	}
	ts := scalarName(field.Tree)
	switch ts {
	case "string":
		return `""`
	case "number":
		return "0"
	case "boolean":
		return "false"
	case "unknown":
		return "null"
	}
	return zodZeroPrefix + ts + "()"
}

func zodWrapFixedArray(schema string, field, element typemap.Field) string {
	if field.Go().ArrayLen == nil {
		return schema
	}
	if field.Go().UnknownZero {
		merge := zodMergePredicate(element, "value", "undefined", 0)
		return "$goShortArray(" + schema + ", " + strconv.FormatInt(*field.Go().ArrayLen, 10) + ", " + typemap.ZodParameters([]string{"value"}, merge) + " => " + merge + ")"
	}
	merge := zodMergePredicate(element, "value", "previous", 0)
	return "$goFixedArray(" + schema + ", " + strconv.FormatInt(*field.Go().ArrayLen, 10) + ", () => " + zodZeroValue(element) + ", " + typemap.ZodParameters([]string{"value", "previous"}, merge) + " => " + merge + ")"
}

// zodArrayTypes returns the types reached through a fixed array. Go fills
// an array with zero values, including nil pointers, maps and slices inside
// zero structs, so these types get private schema variants that admit null
// where the ordinary schema does not.
// Omitted fields need the corresponding public types in each context.
func zodArrayTypes(declarations []typemap.TypeDef, defs map[string]typemap.TypeDef, reachable map[string]bool) (map[string]bool, zodPassthrough) {
	var public zodPassthrough
	contexts := make(map[string]bool)
	var visitField func(typemap.Field, bool, []string)
	visitDefinition := func(def typemap.TypeDef, context bool, params []string) {
		for _, field := range def.Fields {
			collection := zodTaggedCollection(field)
			if field.ZodOmit || zodTaggedUnknown(field) || collection {
				if public.arrays == nil {
					public.arrays = newGoArrayPlan(declarations)
					public.types = make(map[string]typemap.TypeDef)
				}
				visitType(public.fieldType(field, context), publicView, public.references(params))
				if !collection {
					continue
				}
			}
			visitField(field, context, params)
		}
		if def.Kind != typemap.TypeDefInterface {
			visitField(declaredField(def), context, params)
		}
	}
	visitField = func(field typemap.Field, context bool, params []string) {
		if field.Go().Inline != nil {
			visitDefinition(*field.Go().Inline, context, params)
			return
		}
		ts := schemaName(field.Tree)
		// A dive writes a named collection out from the elements its
		// reference holds, which its definition may not name.
		if element := field.Go().Element; element != nil {
			visitField(typemap.Field{Tree: element}, context || field.Go().ArrayLen != nil, params)
		}
		if context {
			if def, exists := defs[ts]; exists && def.Kind != typemap.TypeDefUnion && !contexts[ts] {
				contexts[ts] = true
				visitDefinition(def, true, def.TypeParams)
			}
		}
	}
	for name := range reachable {
		visitDefinition(defs[name], false, defs[name].TypeParams)
	}
	return contexts, public
}

func (e zodSchemaEmitter) schemaName(name string) string {
	if e.arrayContext && e.arrayContexts[name] {
		if e.skipValidation {
			return zodArrayWirePrefix + name
		}
		return zodArrayPrefix + name
	}
	if e.unvalidated && e.unvalidatedTypes[name] {
		return zodUnvalidatedPrefix + name
	}
	return name
}

func zodArrayNilPredicate(field typemap.Field) string {
	if !goArrayNilEligible(field.Go()) {
		return "false"
	}
	return typemap.ZodMissingValuePredicate(field)
}

// goArrayNilEligible reports whether the Go zero of the type info describes is
// nil. The public types and the schema variants of array elements admit null
// for it, and a JSON null resets a value that has one.
func goArrayNilEligible(info typemap.GoInfo) bool {
	return info.IsPointer || info.GoKind == "map" || info.GoKind == "slice" || info.GoKind == "[]byte" || info.GoKind == "unknown" || info.GoKind == "json.RawMessage"
}

// zodElementNil reports whether an element of a slice or a value of a map can
// be null: its Go type is a pointer, and no rule of its own rejects nil.
func zodElementNil(field typemap.Field) bool {
	return field.Go().IsPointer && typemap.ZodMissingValuePredicate(field) != "false"
}

func (e zodSchemaEmitter) arrayContextNullable(schema string, field typemap.Field) string {
	if !e.arrayContext {
		return schema
	}
	predicate := zodArrayNilPredicate(field)
	if predicate == "false" {
		return schema
	}
	nilSchema := "z.null()"
	if predicate != "true" {
		nilSchema += ".check(z.refine(() => " + predicate + "))"
	}
	return "z.union([" + schema + ", " + nilSchema + "])"
}

// shapeFields keeps the type of an omitted field. Every other member
// follows the same validation scope and array context as its schema.
func shapeFields(fields []typemap.Field, context, wireOnly bool, variants zodVariants) typemap.Object {
	out := slices.Clone(fields)
	for i, f := range out {
		if f.ZodOmit {
			out[i].Optional = true
			out[i].Tree = variants.passthrough.fieldType(f, context)
			continue
		}
		scope, _ := typemap.FieldValidationScope(f)
		if zodTaggedUnknown(f) || zodTaggedCollection(f) {
			out[i].Tree = variants.passthrough.fieldType(f, context)
			if _, nullable := zodArrayDeclaredShape(f, scope, context, wireOnly, variants); nullable {
				out[i].Tree = orNull(out[i].Tree)
			}
		} else {
			out[i].Tree = zodArrayScopedShape(f, scope, context, wireOnly, variants)
		}
		if wireOnly {
			f.ValidateOmitempty = false
		}
		out[i].Optional = typemap.ZodFieldOptional(f)
	}
	return typemap.Object{Fields: out}
}

func zodArrayScopedShape(field typemap.Field, scope typemap.ValidationScope, context, wireOnly bool, variants zodVariants) typemap.Type {
	shape, nullable := zodArrayDeclaredShape(field, scope, context, wireOnly, variants)
	if nullable {
		return orNull(shape)
	}
	return shape
}

// zodElementShape is zodArrayScopedShape for an element of a slice or a value
// of a map.
func zodElementShape(field typemap.Field, scope typemap.ValidationScope, context, wireOnly bool, variants zodVariants) typemap.Type {
	shape, nullable := zodArrayDeclaredShape(field, scope, context, wireOnly, variants)
	field.Validate = scope.Rules
	if nullable || zodElementNil(field) {
		return orNull(shape)
	}
	return shape
}

// zodArrayDeclaredShape returns the shape of field without the null of a nil
// Go zero, and whether a fixed array admits that null. A declaration names
// the shape alone: each reference to it adds the null.
func zodArrayDeclaredShape(field typemap.Field, scope typemap.ValidationScope, context, wireOnly bool, variants zodVariants) (shape typemap.Type, nullable bool) {
	childScope := typemap.ValidationScope{}
	if scope.Element != nil {
		childScope = *scope.Element
	}
	if wireOnly {
		scope = typemap.ValidationScope{}
		field.ValidateOmitempty = false
	}
	field.Validate = scope.Rules
	field.ElementValidate = nil
	nullable = context && zodArrayNilPredicate(field) != "false"
	// The schema of a struct behind structonly or nostructlevel has no rules.
	structOnly := wireOnly || zodStructOnlyScope(scope.Rules)
	switch n := schemaContainer(field, scope).(type) {
	case typemap.Object:
		shape = shapeFields(n.Fields, context, structOnly, variants)
	case typemap.Array:
		elem := typemap.Field{Tree: n.Elem}
		n.Elem = zodElementShape(elem, childScope, context || field.Go().ArrayLen != nil, wireOnly || scope.Element == nil, variants)
		shape = n
	case typemap.Record:
		n.Key = zodArrayScopedShape(typemap.Field{Tree: n.Key}, typemap.ValidationScope{}, false, wireOnly, variants)
		n.Value = zodElementShape(typemap.Field{Tree: n.Value}, childScope, context, wireOnly || scope.Element == nil, variants)
		shape = n
	case typemap.Ref:
		name := n.DisplayName()
		plain := structOnly || variants.collections[name] && scope.Element == nil && !scope.Root
		switch {
		case context && variants.contexts[name] && plain:
			name = zodArrayWirePrefix + name
		case context && variants.contexts[name]:
			name = zodArrayPrefix + name
		case plain && variants.unvalidated[name]:
			name = zodUnvalidatedPrefix + name
		}
		shape = typemap.Ref{ID: schemaShapeName(name, variants.passthrough)}
	case typemap.Prim:
		nullable = nullable && n.Name != "unknown"
		shape = n
	default:
		return typemap.Prim{Name: "unknown"}, false
	}
	if !wireOnly && zodZeroOmission(field) != "" {
		plain, _ := zodArrayDeclaredShape(field, typemap.ValidationScope{}, context, true, variants)
		if typemap.Print(plain) != typemap.Print(shape) {
			shape = typemap.Union{Members: []typemap.Type{shape, plain}}
		}
	}
	return shape, nullable
}

// zodZeroOmission returns the tag that lets the zero value of a fixed array
// or a struct skip the rules after it, dive and those of the struct's fields
// included, or "". The schema of such a field has a branch no rule applies to.
func zodZeroOmission(field typemap.Field) string {
	info := field.Go()
	if info.ArrayLen == nil && !info.HasRules {
		return ""
	}
	for i, rule := range field.Validate {
		if rule.Tag == "omitempty" && !info.IsPointer || rule.Tag == "omitzero" {
			return rule.Tag
		}
		if info.ArrayLen == nil && rule.Tag == "required" && i > 0 {
			return "" // It rejects the zero struct before a later omission.
		}
	}
	return ""
}

// applyZodArrayRules applies the rules of field, a fixed array or a struct, to
// base. On a fixed array, required and omitempty test reflect.Value.IsZero: the
// array is zero only when every element is, and a non-nil empty collection or
// pointer inside it is nonzero.
func applyZodArrayRules(base string, field typemap.Field, style typemap.ZodStyle, checks *zodSchemaChecks, zeroSchema string) string {
	omitted := zodZeroOmission(field)
	if field.Go().ArrayLen == nil && omitted == "" {
		if zodRequiresStruct(field) {
			return base + ".check(z.refine((value) => !(" + zodArrayIsZero(field, "value") + ")))"
		}
		return typemap.ApplyZodRules(base, field, style)
	}
	wire := cmp.Or(zeroSchema, base)
	zero := zodArrayIsZero(field, "value")
	if field.Go().ArrayLen != nil {
		if predicate := zodArrayRuleProgram(field, field.Validate, "value", zero); predicate != "true" {
			options := ""
			if len(field.Validate) == 1 && field.Validate[0].Custom != nil && field.Validate[0].Custom.Message != "" {
				options = ", { message: " + typemap.ZodStringLiteral(field.Validate[0].Custom.Message) + " }"
			}
			base += ".check(z.refine((value) => " + predicate + options + "))"
		}
	}
	if omitted == "" {
		return base
	}
	// A zero value skips the rules after the tag, dive included, and still has
	// to be of the Go wire type, with its bounds and known keys. The rules
	// before the tag apply to it.
	// Most values are not zero, which shows at once. The wire check walks all of
	// a value, at every level of a nested one.
	tests := []string{"value != null", zodOmissionZero(field, omitted, "value"), zodWireCheck(field, "value", "[]", style, checks) + " === undefined"}
	if field.Go().ArrayLen != nil {
		before := slices.IndexFunc(field.Validate, func(rule typemap.ValidateRule) bool { return rule.Tag == omitted })
		if predicate := zodArrayRuleProgram(field, field.Validate[:before], "value", zero); predicate != "true" {
			tests = append(tests, predicate)
		}
	}
	helper := "$goOmitZero("
	if field.Go().ArrayLen != nil {
		helper = "$goOmitZeroArray("
	}
	return helper + base + ", " + wire + ", (value: any) => " + strings.Join(tests, " && ") + ")"
}

func zodArrayRuleProgram(field typemap.Field, rules []typemap.ValidateRule, value, zero string) string {
	var parts []string
	for i, rule := range rules {
		if rule.Tag == "omitempty" || rule.Tag == "omitzero" {
			test := zodOmissionZero(field, rule.Tag, value)
			if rule.Tag == "omitempty" && !field.Go().IsPointer {
				test = zero
			}
			parts = append(parts, "("+test+" || ("+zodArrayRuleProgram(field, rules[i+1:], value, zero)+"))")
			break
		}
		if rule.Tag == "omitnil" {
			continue
		}
		if len(rule.Alternatives) > 0 {
			var alternatives []string
			for _, branch := range rule.Alternatives {
				alternatives = append(alternatives, "("+zodArrayRuleProgram(field, []typemap.ValidateRule{branch}, value, zero)+")")
			}
			parts = append(parts, "("+strings.Join(alternatives, " || ")+")")
		} else if rule.Tag == "required" {
			if field.Go().IsPointer {
				parts = append(parts, value+" != null")
			} else {
				parts = append(parts, "!("+zero+")")
			}
		} else if predicate, ok := typemap.ZodRulePredicate(field, rule, value); ok {
			parts = append(parts, "("+predicate+")")
		}
	}
	if len(parts) == 0 {
		return "true"
	}
	return strings.Join(parts, " && ")
}

func writeZodArrayRuleHelpers(m *zodModule, order []string, defs map[string]typemap.TypeDef, style typemap.ZodStyle) {
	schemaType, optionalType := "z.ZodType", "z.ZodOptional"
	if style == typemap.ZodMini {
		schemaType, optionalType = "z.ZodMiniType", "z.ZodMiniOptional"
	}
	m.addSource(`// Go validates a struct that is not there as its zero value, so one whose zero
// breaks a rule has to be there. A client may leave it out all the same, and the
// type says so.
function $goOptionalIf<S extends ` + schemaType + `>(schema: S, valid: boolean) {
  return (valid ? z.optional(schema) : Object.assign(z.clone(schema), { unwrap: () => schema })) as unknown as ` + optionalType + `<S>;
}

// The rules of schema do not apply to a zero value, which only has to be what Go
// decodes: the schema wire checks that. The parser is that of schema itself, as
// Zod's compiled mode replaces the one of a copy when it first runs. A copy that
// is made without a change, as describe makes one, does the same.
function $goOmitZero<S extends z.core.$ZodType>(schema: S, wire: z.core.$ZodType, zero: (value: unknown) => boolean): S {
  const omitting = z.clone(schema), { constr, def } = omitting._zod;
  const run: z.core.$ZodType["_zod"]["run"] = (payload, context) => (zero(payload.value) ? wire : schema as z.core.$ZodType)._zod.run(payload, context);
  omitting._zod.run = run as typeof omitting._zod.run;
  omitting._zod.constr = function (next: typeof def) { return next === def ? $goOmitZero(schema, wire, zero) : new constr(next); } as unknown as typeof constr;
  return omitting;
}

// The elements of a zero array can be null where the rules exclude that.
function $goOmitZeroArray<S extends z.core.$ZodType, W extends z.core.$ZodType>(schema: S, wire: W, zero: (value: unknown) => boolean) {
  return $goOmitZero(schema, wire, zero) as unknown as ` + schemaType + `<z.core.output<S> | z.core.output<W>, z.core.input<S> | z.core.input<W>>;
}
`)
	for _, name := range order {
		def, ok := defs[name]
		if !ok {
			continue
		}
		expression := "false"
		switch def.Kind {
		case typemap.TypeDefInterface:
			expression = zodArrayStructIsZero(def, "value")
		case typemap.TypeDefAlias, typemap.TypeDefUnion:
			expression = zodArrayIsZero(declaredField(def), "value")
		}
		m.add(fmt.Sprintf("function %s%s: boolean { return %s; }", zodIsZeroPrefix+name, typemap.ZodParameters([]string{"value: unknown"}, expression), expression))
	}
}

func zodArrayStructIsZero(def typemap.TypeDef, value string) string {
	var parts []string
	groups := make(map[string]bool)
	for _, field := range def.Fields {
		if len(field.WhenAnyPresent) > 0 {
			for _, name := range field.WhenAnyPresent {
				if !groups[name] {
					groups[name] = true
					parts = append(parts, "(value as { [key: string]: unknown })["+typemap.ZodStringLiteral(name)+"] === undefined")
				}
			}
			continue
		}
		access := "(value as { [key: string]: unknown })[" + typemap.ZodStringLiteral(field.Name) + "]"
		if field.ZodOmit {
			parts = append(parts, access+" === undefined")
			continue
		}
		parts = append(parts, zodArrayIsZero(field, access))
	}
	predicate := "true"
	if len(parts) > 0 {
		predicate = strings.Join(parts, " && ")
	}
	return "((value: unknown) => value == null || (typeof value === \"object\" && !Array.isArray(value) && (" + predicate + ")))(" + value + ")"
}

func zodArrayIsZero(field typemap.Field, value string) string {
	return "((value: unknown) => { try { return " + zodArrayZeroExpr(field, "value") + "; } catch { return false; } })(" + value + ")"
}

func zodArrayZeroExpr(field typemap.Field, value string) string {
	info := field.Go()
	if info.IsPointer {
		if field.JSONString && typemap.ZodQuotedNull(info.GoKind) {
			return "(" + value + " == null || " + value + " === \"null\")"
		}
		return "(" + value + " == null)"
	}
	if field.JSONString {
		decoded := typemap.ZodQuotedScalarValue("String(value)", info.GoKind)
		plain := field
		plain.JSONString = false
		null := "value == null"
		if typemap.ZodQuotedNull(info.GoKind) {
			null += " || value === \"null\""
		}
		return "((value: unknown) => " + null + " || " + zodArrayIsZero(plain, decoded) + ")(" + value + ")"
	}
	// As in zodZeroValue, use the named helper at a recursive reference.
	if info.ArrayLen != nil && info.Element != nil {
		child := typemap.Field{Tree: info.Element}
		return "((value: unknown) => value == null || (Array.isArray(value) && value.slice(0, " + strconv.FormatInt(*info.ArrayLen, 10) + ").every((item: unknown) => " + zodArrayIsZero(child, "item") + ")))(" + value + ")"
	}
	if info.Inline != nil {
		return zodArrayStructIsZero(*info.Inline, value)
	}
	switch info.GoKind {
	case "map", "slice", "[]byte", "interface", "unknown", "json.Number":
		return "(" + value + " == null)"
	case "json.RawMessage", typemap.KindText, typemap.KindJSON:
		// Any JSON there makes a value. The zero that a method writes looks like
		// one, too, and Go alone can tell.
		return "(" + value + " === undefined)"
	case "time.Time":
		// The element decodes as Go does before reflect.IsZero tests it, so
		// fractional digits beyond the ninth truncate to zero and an explicit
		// offset, which records a Location, is nonzero.
		return "(" + value + " == null || (typeof " + value + " === \"string\" && " + typemap.ZodGoTimeIsZero(value) + "))"
	case "float32":
		return "(" + value + " == null || (typeof " + value + " === \"number\" && Math.fround(" + value + ") === 0))"
	case "string":
		return "(" + value + " == null || " + value + " === \"\")"
	case "bool":
		return "(" + value + " == null || " + value + " === false)"
	}
	ts := scalarName(field.Tree)
	if zodNumericKind(info.GoKind) || ts == "number" {
		return "(" + value + " == null || " + value + " === 0 || " + value + " === 0n)"
	}
	if info.GoKind == "string" || ts == "string" {
		return "(" + value + " == null || " + value + " === \"\")"
	}
	if info.GoKind == "bool" || ts == "boolean" {
		return "(" + value + " == null || " + value + " === false)"
	}
	if ts == "unknown" {
		return "(" + value + " == null)"
	}
	return zodIsZeroPrefix + ts + "(" + value + ")"
}

func validateZodArrayRules(field typemap.Field) error {
	info := field.Go()
	if info.ArrayLen == nil || info.IsPointer {
		return nil
	}
	var needsZero func([]typemap.ValidateRule) bool
	needsZero = func(rules []typemap.ValidateRule) bool {
		for _, rule := range rules {
			if rule.Tag == "required" || rule.Tag == "omitempty" || rule.Tag == "omitzero" || needsZero(rule.Alternatives) {
				return true
			}
		}
		return false
	}
	if !needsZero(field.Validate) {
		return nil
	}
	return zodUnknownZero(info.Equality)
}

// zodUnknownZero returns why JSON does not tell whether a value of the type d
// describes is the Go zero, or nil when it does.
func zodUnknownZero(d *typemap.GoEqualityType) error {
	var check func(*typemap.GoEqualityType) error
	check = func(d *typemap.GoEqualityType) error {
		if d == nil {
			return nil
		}
		if strings.Contains(d.Error, "omission") || strings.Contains(d.Error, "zod_omit") {
			return fmt.Errorf("array zero-value validation requires fields hidden by schema omission")
		}
		if d.Pointer {
			return nil
		}
		switch d.Kind {
		case typemap.KindText, typemap.KindJSON:
			return fmt.Errorf("array zero-value validation cannot tell how a type that marshals itself writes its Go zero")
		case "json.Number", "json.RawMessage":
			return fmt.Errorf("array zero-value validation cannot distinguish the Go zero of %s from its JSON representation", d.Kind)
		case "map", "slice", "interface", "unknown":
			return nil
		}
		if err := check(d.Element); err != nil {
			return err
		}
		for _, field := range d.Fields {
			if err := check(field.Type); err != nil {
				return err
			}
		}
		return nil
	}
	return check(d)
}

// zodOmissionZero is the value test an omission tag applies to a fixed
// array field. omitempty only dereferences a pointer, so a pointer to a zero
// array still runs later rules; omitzero tests the dereferenced array itself.
func zodOmissionZero(field typemap.Field, tag, value string) string {
	if field.Go().IsPointer && tag == "omitempty" {
		return value + " == null"
	}
	plain := field
	info := plain.Go()
	info.IsPointer = false
	plain.Tree = typemap.WithGo(plain.Tree, info)
	return zodArrayIsZero(plain, value)
}
