package codegen

import (
	"fmt"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
)

// zodRefinementPredicate returns the JavaScript predicate of a cross-field
// refinement. Zod may run an object refinement after a field check has failed,
// so a predicate whose operands can throw on a malformed wire string is
// wrapped to report an issue instead of escaping safeParse.
func zodRefinementPredicate(ref typemap.Refinement, fields map[string]typemap.Field, checks *zodSchemaChecks) string {
	predicate, throws := zodRefinementPredicateUnchecked(ref, fields, checks)
	if throws {
		return "(() => { try { return " + predicate + "; } catch { return false; } })()"
	}
	return predicate
}

// zodRefinementPredicateUnchecked builds the predicate and reports whether an
// operand it embeds can throw.
func zodRefinementPredicateUnchecked(ref typemap.Refinement, fields map[string]typemap.Field, checks *zodSchemaChecks) (string, bool) {
	if len(ref.Alternatives) > 0 {
		branches := make([]string, 0, len(ref.Alternatives))
		throws := false
		for _, branch := range ref.Alternatives {
			predicate, branchThrows := zodRefinementPredicateUnchecked(branch, fields, checks)
			branches = append(branches, "("+predicate+")")
			throws = throws || branchThrows
		}
		result := "(" + strings.Join(branches, " || ") + ")"
		if guard := zodPresence(ref.WhenAnyPresent, fields); guard != "" {
			result = "!(" + guard + ") || " + result
		}
		return result, throws
	}
	field, leftExists := fields[ref.Field]
	other, rightExists := fields[ref.OtherField]
	if !leftExists {
		return "false", false
	}
	left := zodRefinementOperand(ref.Field, field)
	right := zodRefinementOperand(ref.OtherField, other)
	throws := false
	use := func(operand zodRefinementValue) string {
		throws = throws || operand.throws
		return operand.value
	}
	result := "false"
	if ref.Op == "!==" {
		// validator's nefield succeeds when lookup fails or kinds differ.
		result = "true"
	}
	if ref.ScalarRule != nil {
		if field.Go().ArrayLen != nil {
			// Required tests the decoded array's zero value, including padded
			// elements, even when it is one alternative of a cross-field rule.
			result = zodArrayRuleProgram(field, []typemap.ValidateRule{*ref.ScalarRule}, use(left), zodArrayIsZero(field, use(left)))
		} else if field.JSONString {
			// Keep the precise wire decoder (including int64/uint64 BigInt
			// rules) when a scalar rule participates in a cross-field OR.
			branch := field
			branch.Validate, branch.ElementValidate = []typemap.ValidateRule{*ref.ScalarRule}, nil
			branch.Optional, branch.ValidateOmitempty = false, false
			result = checks.call(typemap.ZodType(branch, typemap.ZodMini), zodRefinementRawOperand(ref.Field, field))
		} else if predicate, ok := typemap.ZodRulePredicate(field, *ref.ScalarRule, use(left)); ok {
			result = predicate
		} else {
			// An alternative the generator cannot express may still satisfy the
			// group in Go, so the client must not reject the value.
			result = "true"
		}
	} else if ref.OtherHidden != nil {
		// JSON never sets the target, so Go compares against its zero value. A
		// nil pointer target fails validator's lookup like a missing field.
		hidden := *ref.OtherHidden
		if !hidden.Go().IsPointer && zodComparisonKind(field) == zodComparisonKind(hidden) {
			var compareThrows bool
			result, compareThrows = zodCompareGoValues(use(left), zodHiddenTargetValue(hidden), ref.Op, field, hidden)
			throws = throws || compareThrows
		}
	} else if rightExists && !ref.MissingTarget && zodComparisonKind(field) == zodComparisonKind(other) {
		var compareThrows bool
		result, compareThrows = zodCompareGoValues(use(left), use(right), ref.Op, field, other)
		throws = throws || compareThrows
		var targetGuards []string
		if guard := zodPresence(ref.OtherWhenAnyPresent, fields); guard != "" {
			targetGuards = append(targetGuards, guard)
		}
		if right.guard != "" {
			targetGuards = append(targetGuards, right.guard)
		}
		if guard := strings.Join(targetGuards, " && "); guard != "" {
			if ref.Op == "!==" {
				result = "!(" + guard + ") || (" + result + ")"
			} else {
				result = guard + " && " + result
			}
		}
	}
	if left.guard != "" {
		result = left.guard + " && (" + result + ")"
	}
	if skip := zodRefinementSkip(ref, field, left.value); skip != "" {
		result = "(" + skip + " || (" + result + "))"
		throws = throws || left.throws
	}
	if guard := zodPresence(ref.WhenAnyPresent, fields); guard != "" {
		result = "!(" + guard + ") || (" + result + ")"
	}
	return result, throws
}

func zodRefinementMessage(ref typemap.Refinement) string {
	if len(ref.Alternatives) > 0 {
		var branches []string
		for _, branch := range ref.Alternatives {
			branches = append(branches, zodRefinementMessage(branch))
		}
		return strings.Join(branches, " or ")
	}
	if ref.ScalarRule != nil {
		rule := ref.ScalarRule.Tag
		if ref.ScalarRule.Param != "" {
			rule += "=" + ref.ScalarRule.Param
		}
		return ref.Field + " must satisfy " + rule
	}
	return fmt.Sprintf("%s must be %s %s", ref.Field, ref.Op, ref.OtherField)
}

// zodComparisonKind returns the Go reflection kind a cross-field validator
// compares for field: an int and an int64 differ, and a byte slice is a slice
// although JSON carries it as base64.
func zodComparisonKind(field typemap.Field) string {
	kind := field.Go().GoKind
	if kind == "" {
		kind = field.Primitive()
	}
	switch kind {
	case "[]byte", "json.RawMessage":
		return "slice"
	case "time.Time":
		return "struct"
	case "boolean":
		return "bool"
	case "json.Number":
		// json.Number is a string kind: validator compares its decimal text.
		return "string"
	}
	return kind
}

// zodCompareGoValues compares two decoded Go values as validator's field
// functions do. It reports whether the comparison itself can throw: a plain
// integer converted with BigInt to meet a quoted one raises on a value the
// schema has not rejected yet, such as a fraction.
func zodCompareGoValues(left, right, op string, field, other typemap.Field) (string, bool) {
	info := field.Go()
	otherInfo := other.Go()
	if info.GoKind == "time.Time" && otherInfo.GoKind == "time.Time" {
		return "$goTimeCompare(" + left + ", " + right + ") " + op + " 0", false
	}
	kind := zodComparisonKind(field)
	throws := false
	if zodIntegerKind(kind) && (field.JSONString || other.JSONString) {
		if !field.JSONString {
			left, throws = "BigInt("+left+")", true
		}
		if !other.JSONString {
			right, throws = "BigInt("+right+")", true
		}
	}
	equality := op == "===" || op == "!=="
	switch kind {
	case "string":
		if equality {
			left = "$goString(" + left + ")"
			right = "$goString(" + right + ")"
		} else {
			left = "new TextEncoder().encode(" + left + ").length"
			right = "new TextEncoder().encode(" + right + ").length"
		}
	case "slice", "array", "map":
		if equality {
			if info.ArrayLen != nil && otherInfo.ArrayLen != nil {
				// Go compares array lengths even when an optional wire property
				// is absent. Fold constants to avoid impossible TS literal checks.
				equal := *info.ArrayLen == *otherInfo.ArrayLen
				return strconv.FormatBool(equal == (op == "===")), false
			}
			left = zodCollectionLength(left, field)
			right = zodCollectionLength(right, other)
		} else {
			// Ordered field validators use reflect.Value.String() for
			// collections (unlike scalar gt/lt validators, which use Len).
			left, right = zodDisplayLength(info), zodDisplayLength(otherInfo)
		}
	case "struct":
		// Non-time structs fall through to reflect.Value.String(), after
		// checking exact Go type identity. Their field values are not compared.
		if !types.Identical(info.Type, otherInfo.Type) {
			return strconv.FormatBool(op == "!=="), false
		}
		return strconv.FormatBool(op == "===" || op == "<=" || op == ">="), false
	case "bool":
		if !equality {
			left, right = zodDisplayLength(info), zodDisplayLength(otherInfo)
		}
	}
	return left + " " + op + " " + right, throws
}

// zodDisplayLength returns the length of the text that reflect.Value.String has
// for a value that is no string.
func zodDisplayLength(info typemap.GoInfo) string {
	return strconv.Itoa(len("<" + typemap.TypeString(info.Type) + " Value>"))
}

func zodCollectionLength(value string, field typemap.Field) string {
	info := field.Go()
	if info.ArrayLen != nil {
		return strconv.FormatInt(*info.ArrayLen, 10)
	}
	if info.GoKind == "[]byte" {
		// The wire value is base64, but Go compares decoded byte lengths.
		return "(" + value + " == null ? 0 : Math.floor((" + value + ").replace(/[\\r\\n]/g, \"\").replace(/=+$/, \"\").length * 3 / 4))"
	}
	if zodComparisonKind(field) == "map" {
		return "Object.keys(" + value + " ?? {}).length"
	}
	return "(" + value + "?.length ?? 0)"
}

// zodRefinementValue is a field's decoded Go value as a JavaScript expression.
// guard is the presence test a pointer needs before the value is read. throws
// reports that evaluating the value can raise, as BigInt and JSON.parse do on
// a malformed wire string, so a predicate embedding it must catch.
type zodRefinementValue struct {
	value, guard string
	throws       bool
}

func zodRefinementOperand(name string, field typemap.Field) zodRefinementValue {
	info := field.Go()
	operand := zodRefinementValue{value: zodRefinementRawOperand(name, field)}
	if info.IsPointer {
		operand.guard = zodDataAccess(name) + " != null"
		if field.JSONString && typemap.ZodQuotedNull(info.GoKind) {
			operand.guard += " && " + zodDataAccess(name) + " !== \"null\""
		}
	}
	if field.JSONString {
		operand.value, operand.throws = typemap.ZodQuotedScalar(operand.value, info.GoKind)
	}
	if info.GoKind == "float32" && !field.JSONString {
		operand.value = "Math.fround(" + operand.value + ")"
	}
	if info.GoKind == "json.Number" {
		operand.value = "String(" + operand.value + ")"
	}
	return operand
}

func zodRefinementRawOperand(name string, field typemap.Field) string {
	value := zodDataAccess(name)
	if !field.Go().IsPointer && typemap.ZodFieldOptional(field) {
		if zero := zodGoZero(field); zero != "" {
			if field.JSONString {
				zero = typemap.ZodStringLiteral(zero)
			}
			// A missing property decodes to Go's zero value.
			value = "(" + value + " ?? " + zero + ")"
		}
	}
	return value
}

func zodIntegerKind(kind string) bool {
	switch kind {
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr":
		return true
	}
	return false
}

// zodRefinementSkip returns the test under which an omission tag before the
// refinement's rule skips it, or "" when no tag does. RuleIndex is one-based;
// without one, ValidateOmitempty also counts, as manually built TypeDefs set it.
func zodRefinementSkip(ref typemap.Refinement, field typemap.Field, value string) string {
	omitempty, omitzero, omitnil := field.ValidateOmitempty && ref.RuleIndex == 0, false, false
	for i, rule := range field.Validate {
		if ref.RuleIndex > 0 && i >= ref.RuleIndex-1 {
			break
		}
		switch rule.Tag {
		case "omitempty":
			omitempty = true
		case "omitzero":
			omitzero = true
		case "omitnil":
			omitnil = true
		}
	}
	if !omitempty && !omitzero && !omitnil {
		return ""
	}
	kind := zodComparisonKind(field)
	if field.Go().IsPointer || kind == "slice" || kind == "map" {
		skip := zodDataAccess(ref.Field) + " == null"
		if field.Go().IsPointer && field.JSONString && typemap.ZodQuotedNull(field.Go().GoKind) {
			skip += " || " + zodDataAccess(ref.Field) + " === \"null\""
		}
		if omitzero {
			// omitzero tests the value validator dereferences: an empty
			// collection, or the zero value a pointer points to, skips the
			// rules after it. omitempty and omitnil only skip nil.
			plain := field
			info := plain.Go()
			info.IsPointer = false
			plain.Tree = typemap.WithGo(plain.Tree, info)
			if zero := zodGoValueIsZero(plain, value); zero != "" {
				skip += " || " + zero
			}
		}
		return skip
	}
	if omitnil && !omitempty && !omitzero {
		return ""
	}
	return zodGoValueIsZero(field, value)
}

// zodGoValueIsZero tests the decoded value of a non-pointer field against
// reflect.Value.IsZero, as validator's omission tags do: an empty collection,
// a fixed array whose elements are all zero, a time in Go's zero UTC spelling,
// or a scalar equal to its zero. A quoted value has already been decoded, so
// an integer compares as a bigint. It returns "" when the field's zero cannot
// be expressed.
func zodGoValueIsZero(field typemap.Field, value string) string {
	info := field.Go()
	switch {
	case zodComparisonKind(field) == "slice" || zodComparisonKind(field) == "map":
		return zodCollectionLength(value, field) + " === 0"
	case info.ArrayLen != nil, info.GoKind == "struct":
		return zodArrayIsZero(field, value)
	case info.GoKind == "time.Time":
		return typemap.ZodGoTimeIsZero(value)
	case zodComparisonKind(field) == "array":
		if zero := zodArrayElementZero("element", info.Element); zero != "" {
			return "(" + value + " == null || " + value + ".every((element: any) => " + zero + "))"
		}
	}
	zero := zodGoZero(field)
	if zero == "" {
		return ""
	}
	if field.JSONString && zodIntegerKind(zodComparisonKind(field)) {
		zero += "n"
	}
	return value + " === " + zero
}

func zodArrayElementZero(value string, element typemap.Type) string {
	if element == nil {
		return ""
	}
	info := typemap.Info(element)
	if info.IsPointer || info.GoKind == "slice" || info.GoKind == "map" || info.GoKind == "[]byte" {
		return value + " == null"
	}
	if info.GoKind == "array" {
		if zero := zodArrayElementZero("item", info.Element); zero != "" {
			return value + ".every((item: any) => " + zero + ")"
		}
	}
	if info.GoKind == "time.Time" {
		return "$goTimeCompare(" + value + ", \"0001-01-01T00:00:00Z\") === 0"
	}
	if zero := zodGoZero(typemap.Field{Tree: element}); zero != "" {
		return value + " === " + zero
	}
	return ""
}

func zodPresence(names []string, fields map[string]typemap.Field) string {
	var checks []string
	for _, name := range names {
		if field, ok := fields[name]; ok && !field.ZodOmit {
			checks = append(checks, zodDataAccess(name)+" !== undefined")
		}
	}
	if len(checks) == 0 {
		return ""
	}
	return "(" + strings.Join(checks, " || ") + ")"
}

func zodGoZero(field typemap.Field) string {
	if field.Go().IsPointer {
		return ""
	}
	kind := field.Go().GoKind
	if kind == "" {
		kind = field.Primitive()
	}
	switch kind {
	case "number", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "float32", "float64":
		return "0"
	case "string", "json.Number":
		return `""`
	case "bool", "boolean":
		return "false"
	case "time.Time":
		return `"0001-01-01T00:00:00Z"`
	default:
		return ""
	}
}

// zodHiddenTargetValue is the JavaScript spelling of the Go zero value a
// never-decoded target holds. Fixed arrays and structs compare by constant
// length or type identity, so their operand is never read.
func zodHiddenTargetValue(hidden typemap.Field) string {
	switch zodComparisonKind(hidden) {
	case "slice", "map":
		return "null"
	}
	if zero := zodGoZero(hidden); zero != "" {
		return zero
	}
	return "undefined"
}

// writeZodEmbeddedPresence checks the fields of an embedded pointer that JSON
// allocates: once a sibling is present, each absent field's Go zero must
// satisfy its rules. A supplied field is left to its own schema.
func writeZodEmbeddedPresence(ew *errWriter, fields []typemap.Field, style typemap.ZodStyle) {
	for _, field := range fields {
		if field.ZodOmit || len(field.WhenAnyPresent) == 0 {
			continue
		}
		missing := typemap.ZodMissingValuePredicate(field)
		if missing == "true" {
			continue
		}
		var absent []string
		for _, sibling := range field.WhenAnyPresent {
			absent = append(absent, zodDataAccess(sibling)+" === undefined")
		}
		predicate := "(" + strings.Join(absent, " && ") + ") || " + zodDataAccess(field.Name) + " !== undefined || (" + missing + ")"
		message := fmt.Sprintf("%s must satisfy validation when its embedded parent is present", field.Name)
		if style == typemap.ZodMini {
			ew.printf(".check(z.refine(%s => %s, { message: %s, path: [%s] }))", typemap.ZodParameters([]string{"data: any"}, predicate), predicate, typemap.ZodStringLiteral(message), typemap.ZodStringLiteral(field.Name))
		} else {
			ew.printf(".refine(%s => %s, { message: %s, path: [%s] })", typemap.ZodParameters([]string{"data"}, predicate), predicate, typemap.ZodStringLiteral(message), typemap.ZodStringLiteral(field.Name))
		}
	}
}

// zodZero says whether a Go zero satisfies the rules it is validated with.
type zodZero struct {
	// valid is a JavaScript expression, "true" where no rule can fail and
	// "false" where one always does.
	valid string
	// live, if set, writes the expression instead. It runs predicates of the
	// application or schemas of the module, so it has to wait until a value is
	// parsed. Building it can repeat a schema, so it is built where it is used.
	live func() string
}

var zodZeroValid, zodZeroInvalid = zodZero{valid: "true"}, zodZero{valid: "false"}

func (z zodZero) expression() string {
	if z.live != nil {
		return z.live()
	}
	return z.valid
}

func (z zodZero) constant() bool { return z.live == nil && (z.valid == "true" || z.valid == "false") }

// wrap returns z with f applied to its expression, unless it is constant.
func (z zodZero) wrap(f func(string) string) zodZero {
	switch {
	case z.constant():
		return z
	case z.live != nil:
		return zodZero{live: func() string { return f(z.live()) }}
	}
	return zodZero{valid: f(z.valid)}
}

func (z zodZero) and(other zodZero) zodZero {
	switch {
	case z.constant() && z.valid == "false", other.constant() && other.valid == "true":
		return z
	case other.constant() && other.valid == "false", z.constant() && z.valid == "true":
		return other
	}
	join := func() string { return z.expression() + " && " + other.expression() }
	if z.live != nil || other.live != nil {
		return zodZero{live: join}
	}
	return zodZero{valid: join()}
}

// optional makes schema, that of field, optional where a client may leave the
// field out. Go validates a struct or a fixed array that is not there as its
// zero value, so one whose zero breaks a rule has to be there. The object needs
// no refinement for that and stays open to pick, omit and extend.
func (e zodSchemaEmitter) optional(schema string, field typemap.Field, scope typemap.ValidationScope) string {
	if e.skipValidation {
		field.Validate, field.ElementValidate, field.ValidateOmitempty = nil, nil, false
	}
	if !zodInPlace(field) || !typemap.ZodFieldOptional(field) {
		return typemap.ApplyZodOptional(schema, field, e.style)
	}
	optional := typemap.ZodOptional(schema, e.style)
	if e.skipValidation || len(field.WhenAnyPresent) > 0 {
		return optional
	}
	switch zero := e.zeroScopeValid(field, scope); {
	case zero.live != nil || zero.valid == "true":
		return optional // writeMissingValueChecks tests a live one
	case zero.valid == "false":
		return schema
	default:
		return "$goOptionalIf(" + schema + ", " + zero.valid + ")"
	}
}

// zodInPlace reports whether field holds a struct or a fixed array, which are
// there even if JSON leaves them out.
func zodInPlace(field typemap.Field) bool {
	info := field.Go()
	return !info.IsPointer && (info.ArrayLen != nil || info.GoKind == "struct")
}

// writeMissingValueChecks validates as their Go zero the absent structs and
// fixed arrays for which optional could not: Zod never runs an absent property's
// schema.
func (e zodSchemaEmitter) writeMissingValueChecks(ew *errWriter, fields []typemap.Field) {
	for _, field := range fields {
		if field.ZodOmit || !zodInPlace(field) || !typemap.ZodFieldOptional(field) {
			continue
		}
		zero := e.zeroValid(field)
		if zero.live == nil && (zero.valid == "true" || len(field.WhenAnyPresent) == 0) {
			continue
		}
		predicate := zodDataAccess(field.Name) + " !== undefined"
		if len(field.WhenAnyPresent) > 0 {
			absent := make([]string, len(field.WhenAnyPresent))
			for i, sibling := range field.WhenAnyPresent {
				absent[i] = zodDataAccess(sibling) + " === undefined"
			}
			predicate += " || (" + strings.Join(absent, " && ") + ")"
		}
		predicate += " || (" + zero.expression() + ")"
		ew.printf(".check(z.refine(%s => %s, { message: %s, path: [%s] }))", typemap.ZodParameters([]string{"data"}, predicate), predicate, typemap.ZodStringLiteral(field.Name+" must satisfy validation when absent"), typemap.ZodStringLiteral(field.Name))
	}
}

// zeroValid returns whether the Go zero of field satisfies the field's rules. A
// struct is zero where JSON leaves it out, and validator enters it all the
// same.
func (e zodSchemaEmitter) zeroValid(field typemap.Field) zodZero {
	scope, err := typemap.FieldValidationScope(field)
	if err != nil || field.ZodOmit {
		return zodZeroValid
	}
	return e.zeroScopeValid(field, scope)
}

// zeroScopeValid is zeroValid under the rules of scope.
func (e zodSchemaEmitter) zeroScopeValid(field typemap.Field, scope typemap.ValidationScope) zodZero {
	info := field.Go()
	field.Validate = scope.Rules
	field.Optional, field.Required, field.ValidateOmitempty = false, false, false
	field.WhenAnyPresent = nil
	switch {
	case !info.IsPointer && info.ArrayLen != nil:
		return e.zeroArrayValid(field, scope)
	case !info.IsPointer && info.GoKind == "struct":
		return e.zeroStructValid(field, scope.Rules)
	}
	field.ElementValidate = nil
	if scope.Element != nil {
		field.Validate = append(slices.Clone(field.Validate), typemap.ValidateRule{Tag: "dive"}) // It fails on a nil pointer.
	}
	missing := typemap.ZodMissingValuePredicate(field)
	if typemap.HasCustomZodRule(field.Validate) {
		return zodZero{live: func() string { return missing }}
	}
	return zodZero{valid: missing}
}

// zeroArrayValid decides rule by rule, as an element's zero can be one that JSON
// does not show.
func (e zodSchemaEmitter) zeroArrayValid(field typemap.Field, scope typemap.ValidationScope) zodZero {
	result := zodZeroValid
	for _, rule := range scope.Rules {
		switch {
		case rule.Tag == "omitempty" || rule.Tag == "omitzero":
			return result
		case rule.Tag == "required":
			return zodZeroInvalid
		case rule.Tag == "omitnil":
			continue
		}
		field.Validate, field.ElementValidate = []typemap.ValidateRule{rule}, nil
		predicate := zodArrayRuleProgram(field, field.Validate, zodZeroValue(field), "true")
		if typemap.HasCustomZodRule(field.Validate) {
			result = result.and(zodZero{live: func() string { return predicate }})
		} else {
			result = result.and(zodZero{valid: predicate})
		}
	}
	// Go visits array elements only after dive.
	if scope.Element != nil && field.Go().Element != nil && *field.Go().ArrayLen > 0 {
		result = result.and(e.zeroScopeValid(typemap.Field{Tree: field.Go().Element}, *scope.Element))
	}
	return result
}

func (e zodSchemaEmitter) zeroStructValid(field typemap.Field, rules []typemap.ValidateRule) zodZero {
	fields := true
	for i, rule := range rules {
		switch rule.Tag {
		case "omitempty", "omitzero", "nostructlevel":
			return zodZeroValid
		case "required":
			if i > 0 { // validator ignores one that comes first.
				return zodZeroInvalid
			}
		case "structonly":
			fields = false
		}
	}
	def, name := e.zeros.definition(field.Tree)
	if !fields {
		return e.zeroStructRules(def)
	}
	if name == "" {
		return e.zeroFieldsValid(def).and(e.zeroStructRules(def))
	}
	return e.zeros.named(name, func() zodZero { return e.zeroFieldsValid(def).and(e.zeroStructRules(def)) })
}

func (e zodSchemaEmitter) zeroFieldsValid(def typemap.TypeDef) zodZero {
	result := zodZeroValid
	fields := make(map[string]typemap.Field, len(def.Fields))
	for _, field := range def.Fields {
		fields[field.Name] = field
		if field.ZeroSkipped || len(field.WhenAnyPresent) > 0 {
			continue // The embedded struct skips its rules, or its pointer is nil.
		}
		result = result.and(e.zeroValid(field).wrap(func(valid string) string { return "(" + valid + ")" }))
	}
	for _, ref := range def.Refinements {
		if zodRefinementOmitted(ref, fields) || fields[ref.Field].ZeroSkipped || len(ref.WhenAnyPresent) > 0 || zodOmitsZero(fields[ref.Field], ref.RuleIndex) {
			continue
		}
		zero := zodZero{valid: zodRefinementPredicate(ref, fields, e.checks)}
		if slices.ContainsFunc(ref.Alternatives, func(branch typemap.Refinement) bool {
			return branch.ScalarRule != nil && typemap.HasCustomZodRule([]typemap.ValidateRule{*branch.ScalarRule})
		}) {
			valid := zero.valid
			zero = zodZero{live: func() string { return valid }}
		}
		result = result.and(zero.wrap(func(valid string) string {
			return "(" + typemap.ZodParameters([]string{"data: any"}, valid) + " => " + valid + ")(" + zodZeroOperands(def) + ")"
		}))
	}
	return result
}

// zodOmitsZero reports whether an omission tag before the rule at the one-based
// index skips it for the Go zero of field.
func zodOmitsZero(field typemap.Field, index int) bool {
	info := field.Go()
	for i, rule := range field.Validate {
		if index > 0 && i >= index-1 {
			break
		}
		switch rule.Tag {
		case "omitempty", "omitzero":
			return true
		case "omitnil":
			if info.IsPointer || info.GoKind == "map" || info.GoKind == "slice" || info.GoKind == "[]byte" || typemap.AcceptsAnyJSON(info.GoKind) {
				return true
			}
		}
	}
	return false
}

// zodZeroOperands is zodZeroObject with the values that cross-field rules
// compare. A json.Number is a string to them, and its zero an empty one.
func zodZeroOperands(def typemap.TypeDef) string {
	def.Fields = slices.Clone(def.Fields)
	for i, field := range def.Fields {
		if info := field.Go(); info.GoKind == "json.Number" && !info.IsPointer {
			def.Fields[i].Tree = typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}
		}
	}
	return zodZeroObject(def)
}

func (e zodSchemaEmitter) zeroStructRules(def typemap.TypeDef) zodZero {
	result := zodZeroValid
	for _, rule := range e.structRules[def.Name] {
		result = result.and(zodZero{live: func() string { return typemap.ZodCustomPredicate(rule.Predicate, zodZeroObject(def)) }})
	}
	return result
}

// zodRequiresStruct reports whether required rejects a zero struct. validator
// ignores it where it is the first rule, and omitempty and omitzero skip it.
func zodRequiresStruct(field typemap.Field) bool {
	info := field.Go()
	if info.GoKind != "struct" || info.IsPointer {
		return false
	}
	for i, rule := range field.Validate {
		switch rule.Tag {
		case "omitempty", "omitzero":
			return false
		case "required":
			if i > 0 {
				return true
			}
		}
	}
	return false
}

// zodZeroChecks declares a function for each struct whose zero value a schema
// validates, unless the answer is always the same.
type zodZeroChecks struct {
	defs   map[string]typemap.TypeDef
	names  []string // those with a function, in the order they were asked for
	bodies map[string]zodZero
}

func newZodZeroChecks(defs map[string]typemap.TypeDef) *zodZeroChecks {
	return &zodZeroChecks{defs: defs, bodies: make(map[string]zodZero)}
}

// definition returns the struct that t names, through any aliases, and the
// name of its declaration, which is "" for an anonymous one.
func (z *zodZeroChecks) definition(t typemap.Type) (typemap.TypeDef, string) {
	for {
		if inline := typemap.Info(t).Inline; inline != nil {
			return *inline, ""
		}
		name := schemaName(t)
		def := z.defs[name]
		if def.Kind != typemap.TypeDefAlias {
			return def, name
		}
		t = declaredField(def).Tree
	}
}

func (z *zodZeroChecks) named(name string, zero func() zodZero) zodZero {
	body, known := z.bodies[name]
	if !known {
		// A struct cannot hold itself, so this ends.
		body = zero()
		z.bodies[name] = body
	}
	call := func(string) string {
		if !slices.Contains(z.names, name) {
			z.names = append(z.names, name)
		}
		return zodZeroValidPrefix + name + "()"
	}
	if body.live != nil {
		return zodZero{live: func() string { return call("") }}
	}
	return body.wrap(call)
}

func (z *zodZeroChecks) write(m *zodModule) {
	// One function can ask for another.
	for i := 0; i < len(z.names); i++ {
		m.add(fmt.Sprintf("function %s%s(): boolean { return %s; }", zodZeroValidPrefix, z.names[i], z.bodies[z.names[i]].expression()))
	}
}

func writeZodMissingCustomChecks(ew *errWriter, fields []typemap.Field) {
	for _, field := range fields {
		if field.ZodOmit || len(field.WhenAnyPresent) > 0 || !typemap.ZodFieldOptional(field) || !typemap.HasCustomZodRule(field.Validate) {
			continue
		}
		predicate := typemap.ZodMissingValuePredicate(field)
		if predicate != "true" {
			ew.printf(".check(z.refine((data) => %s !== undefined || (%s), { message: %s, path: [%s] }))", zodDataAccess(field.Name), predicate, typemap.ZodStringLiteral(field.Name+" must satisfy validation when absent"), typemap.ZodStringLiteral(field.Name))
		}
	}
}

// zodSchemaChecks declares, once per module, each schema that a predicate
// tests. A schema written inside the predicate would be built again on every
// call. Each declaration builds its schema on first use, so it may reference
// schemas the module declares later, including recursive ones.
type zodSchemaChecks struct {
	names   map[string]string
	schemas []string
}

func newZodSchemaChecks() *zodSchemaChecks {
	return &zodSchemaChecks{names: map[string]string{}}
}

// check returns the name of the predicate that tests a value against schema.
// Its issues method returns the issues the schema reports for a value.
func (c *zodSchemaChecks) check(schema string) string {
	name, ok := c.names[schema]
	if !ok {
		name = "$goCheck" + strconv.Itoa(len(c.schemas))
		c.names[schema] = name
		c.schemas = append(c.schemas, schema)
	}
	return name
}

// call returns an expression that tests value against schema.
func (c *zodSchemaChecks) call(schema, value string) string {
	return c.check(schema) + "(" + value + ")"
}

// declarations declares the checks. Declaring one builds nothing, so a
// bundler may drop the checks an application never calls.
func (c *zodSchemaChecks) declarations() []string {
	var declarations []string
	for i, schema := range c.schemas {
		declarations = append(declarations, "const $goCheck"+strconv.Itoa(i)+" = /* @__PURE__ */ "+typemap.ZodSchemaCheck(schema)+";")
	}
	return declarations
}

// writeZodRefinementHelpers declares the helpers refinements share.
func writeZodRefinementHelpers(m *zodModule) {
	m.addSource(`// encoding/json replaces lone UTF-16 surrogate escapes with U+FFFD.
function $goString(value: string): string { return ` + typemap.ZodGoStringValue("value") + `; }

// Compare Go time.Time instants without losing fractional nanoseconds to Date.
function $goTimeCompare(left: string, right: string): number {
  const a = ` + typemap.ZodGoTimeParts("left") + `, b = ` + typemap.ZodGoTimeParts("right") + `;
  if (a === null || b === null) return NaN;
  return a[0] === b[0] ? Math.sign(a[1] - b[1]) : Math.sign(a[0] - b[0]);
}`)
}
