package typemap

import (
	"encoding/json"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// zodIntegerCheck reports a fractional number as z.int would.
var zodIntegerCheck = zodIssueCheck("Number.isInteger(value)", `{ code: "invalid_type", expected: "int" }`).functional()

// zodFloat32Checks reject values that overflow float32 in Go's decoder. The
// wire number is retained: values slightly above MaxFloat32 can still round to
// a finite value.
var zodFloat32Checks = zodIssueCheck("Math.fround(value) !== Infinity", `{ code: "too_big", origin: "number", maximum: 3.4028234663852886e+38, inclusive: true }`).functional() + ", " +
	zodIssueCheck("Math.fround(value) !== -Infinity", `{ code: "too_small", origin: "number", minimum: -3.4028234663852886e+38, inclusive: true }`).functional()

var zodGoKindBases = map[string]string{
	"time.Time": "z.string().check(" + zodIssueCheck(ZodGoTimeParts("value")+" !== null", `{ code: "invalid_format", format: "datetime" }`).functional() + ")",
	// encoding/json uses base64.StdEncoding, which ignores CR and LF and
	// accepts empty data. Keep the wire spelling instead of transforming it.
	"[]byte":      "z.string().check(" + zodIssueCheck(`/^(?:[A-Za-z0-9+\/]{4})*(?:[A-Za-z0-9+\/]{2}==|[A-Za-z0-9+\/]{3}=)?$(?![\s\S])/.test(value.replace(/[\r\n]/g, ""))`, `{ code: "invalid_format", format: "base64" }`).functional() + ")",
	"json.Number": "z.number()",
	"int":         "z.int()",
	"int8":        "z.int().check(z.gte(-128), z.lte(127))",
	"int16":       "z.int().check(z.gte(-32768), z.lte(32767))",
	"int32":       "z.int32()",
	// Plain JavaScript numbers above 2^53 are integers but inexact. Go decodes
	// them, so the 64-bit kinds check their full range rather than z.int's.
	"int64":   "z.number().check(" + zodIntegerCheck + ", z.gte(-9223372036854775808), z.lt(9223372036854775808))",
	"uint":    "z.number().check(" + zodIntegerCheck + ", z.gte(0), z.lt(18446744073709551616))",
	"uint8":   "z.int().check(z.gte(0), z.lte(255))",
	"uint16":  "z.int().check(z.gte(0), z.lte(65535))",
	"uint32":  "z.uint32()",
	"uint64":  "z.number().check(" + zodIntegerCheck + ", z.gte(0), z.lt(18446744073709551616))",
	"float32": "z.number().check(" + zodFloat32Checks + ")",
	"float64": "z.float64()",
	"string":  "z.string()",
	"bool":    "z.boolean()",
	// The methods of the type decide which strings or which JSON they read.
	KindText: "z.string()",
	KindJSON: "z.unknown()",
}

var zodTSBases = map[string]string{
	"string":  "z.string()",
	"number":  "z.number()",
	"boolean": "z.boolean()",
	"unknown": "z.unknown()",
}

// ZodStyle controls the output format for Zod schema generation.
type ZodStyle int

const (
	ZodStandard ZodStyle = iota // z.string().min(5).max(100).optional()
	ZodMini                     // z.optional(z.string().check(z.minLength(5), z.maxLength(100)))
)

// ZodType converts a field to a schema while preserving its JSON wire value.
func ZodType(f Field, style ZodStyle) string {
	return ZodTypeFrom(ZodBaseForTSType(f.Primitive(), f.Go().GoKind), f, style)
}

// ZodTypeFrom is ZodType with a base of the caller's choice.
func ZodTypeFrom(base string, f Field, style ZodStyle) string {
	if base == "" {
		return ""
	}
	result := ApplyZodRules(base, f, style)
	if f.JSONString {
		result = zodJSONString(f, result, style)
	}
	if ZodFieldOptional(f) {
		result = ZodOptionalField(result, f, style)
	}
	return result
}

// ApplyZodOptional applies field optionality without letting an absent property
// bypass validator rules on the Go zero value produced by JSON decoding.
func ApplyZodOptional(base string, f Field, style ZodStyle) string {
	if !ZodFieldOptional(f) {
		return base
	}
	return ZodOptionalField(base, f, style)
}

func ZodOptionalField(base string, f Field, style ZodStyle) string {
	result := ZodOptional(base, style)
	if len(f.WhenAnyPresent) > 0 {
		return result
	}
	predicate := ZodMissingValuePredicate(f)
	if predicate != "true" {
		if HasCustomZodRule(f.Validate) {
			// Application predicates run at parse time, including for a missing
			// field. Evaluating them while constructing the module caches a
			// potentially stateful result and invokes user code before parsing.
			return result + ".check(z.refine((value) => value !== undefined || (" + predicate + ")))"
		}
		return "((" + predicate + ") ? " + result + " : " + base + ")"
	}
	return result
}

// ZodMissingValuePredicate evaluates the ordered field rules against the Go
// zero value of an absent JSON property. It intentionally ignores contextual
// embedded-pointer presence; object emitters apply that context around it.
func ZodMissingValuePredicate(f Field) string {
	info := f.Go()
	if f.Required {
		return "false"
	}
	if ByMethod(info.GoKind) && !info.IsPointer {
		// The value is not known, but it is zero. validator ignores a first
		// required on a struct.
		for i, rule := range f.Validate {
			switch {
			case rule.Tag == "omitempty" || rule.Tag == "omitzero":
				return "true"
			case rule.Tag == "required" && (i > 0 || info.ValidatorKind != "struct"):
				return "false"
			}
		}
		return "true"
	}
	zero := ""
	switch {
	case info.IsPointer:
		zero = "null"
	case info.GoKind == "string" || info.GoKind == "[]byte" || info.GoKind == "json.Number":
		zero = `""`
	case isNumericField(f):
		zero = "0"
	case info.GoKind == "bool":
		zero = "false"
	case info.GoKind == "map":
		zero = "{}"
	case info.GoKind == "slice":
		zero = "[]"
	case info.GoKind == "time.Time":
		zero = `"0001-01-01T00:00:00Z"`
	}
	if !info.IsPointer && AcceptsAnyJSON(info.GoKind) {
		zero = "undefined"
	}
	if zero == "" {
		return "true"
	}
	var clauses []string
	for _, rule := range f.Validate {
		if rule.Tag == "omitempty" || rule.Tag == "omitzero" {
			break
		}
		if rule.Tag == "dive" {
			// A nil pointer fails on dive itself; a nil slice or map has no
			// elements to validate.
			if info.IsPointer {
				clauses = append(clauses, "false")
			}
			break
		}
		if rule.Tag == "omitnil" {
			if info.IsPointer || info.GoKind == "map" || info.GoKind == "slice" || info.GoKind == "[]byte" || zero == "undefined" {
				break
			}
			// A missing scalar decodes to zero, which is not nil. Its following
			// validators still run, even when json omitempty made the field optional.
			continue
		}
		if _, cross := CrossFieldOp(rule.Tag); cross {
			continue
		}
		if len(UnsupportedZodRules([]ValidateRule{rule})) > 0 || invalidZodRule(rule, info.GoKind) {
			continue
		}
		if info.IsPointer {
			clauses = append(clauses, "false")
			break
		}
		if rule.Tag == "required" && (zero == "undefined" || info.GoKind == "map" || info.GoKind == "slice" || info.GoKind == "[]byte") {
			clauses = append(clauses, "false")
			break
		}
		predicate, ok := zodMissingRulePredicate(f, rule, "("+zero+")")
		if ok && predicate != "true" {
			clauses = append(clauses, "("+predicate+")")
		}
	}
	if info.IsPointer && f.ElementValidate != nil && !zodRulesOmitBeforeDive(f.Validate) {
		// Legacy metadata keeps dive implicit at the ElementValidate boundary.
		clauses = append(clauses, "false")
	}
	if len(clauses) == 0 {
		return "true"
	}
	return strings.Join(clauses, " && ")
}

func zodRulesOmitBeforeDive(rules []ValidateRule) bool {
	for _, rule := range rules {
		if rule.Tag == "dive" {
			return false
		}
		if OmissionZodTag(rule.Tag) {
			return true
		}
	}
	return false
}

// ZodOptional wraps a schema using the selected Zod API.
func ZodOptional(base string, style ZodStyle) string {
	if style == ZodMini {
		return "z.optional(" + base + ")"
	}
	return base + ".optional()"
}

// ZodBaseForTSType converts a TypeScript type string to its Zod 4 base type.
// Used for fields without validate tags or when the field type is a reference.
func ZodBaseForTSType(tsType, goKind string) string {
	return zodBaseFromKindAndType(tsType, goKind, nil)
}

func zodBaseFromKindAndType(tsType, goKind string, rules []ValidateRule) string {

	// A json.Number keeps its numeric base: validator compares its decimal
	// text, which the predicate derives from the wire number.
	for _, rule := range rules {
		if rule.Tag == "oneof" && goKind != "json.Number" {
			if base := zodOneofBase(tsType, goKind, rule, ""); base != "" {
				return base
			}
		}
	}

	if goKind == "string" || (goKind == "" && tsType == "string") {
		for _, rule := range rules {
			if base := zodFormatBase(rule.Tag); base != "" {
				return base
			}
		}
	}

	if base := zodGoKindBases[goKind]; base != "" {
		return base
	}

	if base := zodTSBases[tsType]; base != "" {
		return base
	}

	// Arrays, records, and named types are composed by the caller.
	return ""
}

func zodConstraintNumberLiteral(param, goKind string, isStr bool) (string, bool) {
	if isStr || isLengthKind(goKind) {
		return zodLengthLiteral(param)
	}
	switch {
	case isSignedIntegerKind(goKind):
		return zodSignedIntegerLiteral(param)
	case isUnsignedIntegerKind(goKind):
		return zodUnsignedIntegerLiteral(param)
	case goKind == "float32":
		return zodFloatLiteral(param, 32)
	case goKind == "float64":
		return zodFloatLiteral(param, 64)
	default:
		return ZodNumberLiteral(param)
	}
}

func zodLengthLiteralAtLeast(param string, min int64) bool {
	n, ok := zodLengthValue(param)
	return ok && n >= min
}

func zodLengthLiteral(param string) (string, bool) {
	n, ok := zodLengthValue(param)
	if !ok {
		return "", false
	}
	return strconv.FormatInt(n, 10), true
}

func zodLengthValue(param string) (int64, bool) {
	if param == "" || strings.TrimSpace(param) != param {
		return 0, false
	}
	n, err := strconv.ParseInt(param, 0, 64)
	return n, err == nil
}

func zodSignedIntegerLiteral(param string) (string, bool) {
	if param == "" || strings.TrimSpace(param) != param {
		return "", false
	}
	n, err := strconv.ParseInt(param, 0, 64)
	if err != nil {
		return "", false
	}
	return strconv.FormatInt(n, 10), true
}

func zodUnsignedIntegerLiteral(param string) (string, bool) {
	if param == "" || strings.TrimSpace(param) != param {
		return "", false
	}
	n, err := strconv.ParseUint(param, 0, 64)
	if err != nil {
		return "", false
	}
	return strconv.FormatUint(n, 10), true
}

func zodFloatLiteral(param string, bitSize int) (string, bool) {
	if param == "" || strings.TrimSpace(param) != param {
		return "", false
	}
	n, err := strconv.ParseFloat(param, bitSize)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return "", false
	}
	// JavaScript parses literals as float64. Preserve the exact rounded float32
	// value rather than printing a shorter spelling that requires float32 parsing.
	return strconv.FormatFloat(n, 'g', -1, 64), true
}

// ZodNumberLiteral returns param when it is safe to emit as a TypeScript
// numeric literal inside generated Zod code.
func ZodNumberLiteral(param string) (string, bool) {
	return zodFloatLiteral(param, 64)
}

// ZodLengthLiteral returns param normalized as the integer literal semantics
// used by go-playground/validator for string, array, slice, and map lengths.
func ZodLengthLiteral(param string) (string, bool) {
	return zodLengthLiteral(param)
}

// zodOneofBase narrows a scalar to its oneof values, plus zero when an
// omission lets the Go zero value skip the rule. Zod reports a failure as
// invalid_value with the accepted values, and the parsed type keeps them as
// literals. It returns "" when a schema cannot enumerate the values.
func zodOneofBase(tsType, goKind string, rule ValidateRule, zero string) string {
	if rule.Param == "" || invalidZodRule(rule, goKind) {
		return ""
	}
	values := parseOneofValues(rule.Param)
	if len(values) == 0 {
		return ""
	}
	var literals []string
	switch {
	case isNumericKind(goKind):
		for _, value := range values {
			literal, ok := zodNumericOneofLiteral(value, goKind)
			if !ok {
				return ""
			}
			literals = append(literals, literal)
		}
	case goKind == "string" || goKind == "" && tsType == "string":
		// A replacement rune can also arrive as a lone JSON surrogate. Its
		// preserved wire value is a string, not the literal type of the rune.
		if slicesContainReplacementRune(values) {
			return ""
		}
		for _, value := range values {
			literals = append(literals, ZodStringLiteral(value))
		}
	default:
		return ""
	}
	if zero != "" && !slices.Contains(literals, zero) {
		literals = append([]string{zero}, literals...)
	}
	if isNumericKind(goKind) {
		if len(literals) == 1 {
			return "z.literal(" + literals[0] + ")"
		}
		return "z.literal([" + strings.Join(literals, ", ") + "])"
	}
	return "z.enum([" + strings.Join(literals, ", ") + "])"
}

func zodNumericOneofLiteral(value, goKind string) (string, bool) {
	if value == "" || strings.TrimSpace(value) != value {
		return "", false
	}
	if isSignedIntegerKind(goKind) {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return "", false
		}
		if value != strconv.FormatInt(n, 10) {
			return "", false
		}
		return value, true
	}
	if isUnsignedIntegerKind(goKind) {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return "", false
		}
		if value != strconv.FormatUint(n, 10) {
			return "", false
		}
		return value, true
	}
	return "", false
}

var oneofValuePattern = regexp.MustCompile(`'[^']*'|\S+`)

func parseOneofValues(param string) []string {
	values := oneofValuePattern.FindAllString(param, -1)
	for i, value := range values {
		values[i] = strings.ReplaceAll(value, "'", "")
	}
	return values
}

// validatorKinds is the set of field kinds a built-in rule runs on without
// panicking, independent of what Zod can express. time.Time has its own bit
// because the ordered rules accept it and panic on other structs.
type validatorKinds uint64

const (
	validatorString         validatorKinds = 1 << reflect.String
	validatorSigned         validatorKinds = 1<<reflect.Int | 1<<reflect.Int8 | 1<<reflect.Int16 | 1<<reflect.Int32 | 1<<reflect.Int64
	validatorUnsigned       validatorKinds = 1<<reflect.Uint | 1<<reflect.Uint8 | 1<<reflect.Uint16 | 1<<reflect.Uint32 | 1<<reflect.Uint64
	validatorFloat          validatorKinds = 1<<reflect.Float32 | 1<<reflect.Float64
	validatorCollection     validatorKinds = 1<<reflect.Array | 1<<reflect.Slice | 1<<reflect.Map
	validatorTime           validatorKinds = 1 << 32
	validatorAny            validatorKinds = ^validatorKinds(0)
	validatorNumberOrLength                = validatorString | validatorSigned | validatorUnsigned | 1<<reflect.Uintptr | validatorFloat | validatorCollection
)

// ValidatorVersion is the oldest go-playground/validator release whose rules
// the generated checks reproduce. The validation contracts run against it,
// and every week against the newest release.
const ValidatorVersion = "v10.30.6"

// supportedZodTags lists every translated tag with the kinds validator's
// baked_in.go accepts for it; the example server checks the table against the
// real validator. validatorAny means the rule reads Value.String() and panics
// on nothing, not that Zod can express it. unique also needs comparable
// elements, which ValidateZodFieldRules checks.
var supportedZodTags = map[string]validatorKinds{
	"required":         validatorAny,
	"omitempty":        validatorAny,
	"omitzero":         validatorAny,
	"omitnil":          validatorAny,
	"dive":             validatorCollection,
	"keys":             validatorAny,
	"endkeys":          validatorAny,
	"structonly":       validatorAny,
	"nostructlevel":    validatorAny,
	"eq":               validatorNumberOrLength | 1<<reflect.Bool,
	"ne":               validatorNumberOrLength | 1<<reflect.Bool,
	"unique":           validatorCollection,
	"excludes":         validatorAny,
	"containsany":      validatorAny,
	"excludesall":      validatorAny,
	"startsnotwith":    validatorAny,
	"endsnotwith":      validatorAny,
	"ascii":            validatorAny,
	"printascii":       validatorAny,
	"number":           validatorAny,
	"alphaunicode":     validatorAny,
	"alphanumunicode":  validatorAny,
	"base64rawurl":     validatorAny,
	"email":            validatorAny,
	"url":              validatorString,
	"uuid":             validatorAny,
	"e164":             validatorAny,
	"jwt":              validatorAny,
	"base64":           validatorAny,
	"base64url":        validatorAny,
	"lowercase":        validatorString,
	"uppercase":        validatorString,
	"ip":               validatorAny,
	"ipv4":             validatorAny,
	"ipv6":             validatorAny,
	"hostname":         validatorAny,
	"hostname_rfc1123": validatorAny,
	"hexadecimal":      validatorAny,
	"ulid":             validatorAny,
	"mac":              validatorAny,
	"cidrv4":           validatorAny,
	"cidrv6":           validatorAny,
	"oneof":            validatorString | validatorSigned | validatorUnsigned,
	"min":              validatorNumberOrLength | validatorTime,
	"max":              validatorNumberOrLength | validatorTime,
	"len":              validatorNumberOrLength,
	"gt":               validatorNumberOrLength | validatorTime,
	"gte":              validatorNumberOrLength | validatorTime,
	"lt":               validatorNumberOrLength | validatorTime,
	"lte":              validatorNumberOrLength | validatorTime,
	"alphanum":         validatorAny,
	"alpha":            validatorAny,
	"numeric":          validatorAny,
	"startswith":       validatorAny,
	"endswith":         validatorAny,
	"contains":         validatorAny,
	"gtefield":         validatorAny,
	"ltefield":         validatorAny,
	"gtfield":          validatorAny,
	"ltfield":          validatorAny,
	"eqfield":          validatorAny,
	"nefield":          validatorAny,
}

// ValidatorAcceptsKind reports whether validator runs tag on a field of goKind
// without a kind panic. Unknown tags, unresolved kinds and interfaces report
// true, as only the runtime value decides.
func ValidatorAcceptsKind(tag, goKind string) bool {
	allowed, supported := supportedZodTags[tag]
	if !supported || goKind == "" || goKind == "unknown" || goKind == "interface" {
		return true
	}
	switch goKind {
	case "time.Time":
		return allowed&validatorTime != 0
	case "json.Number":
		goKind = "string"
	case "[]byte", "json.RawMessage":
		goKind = "slice"
	}
	for kind := reflect.Bool; kind <= reflect.UnsafePointer; kind++ {
		if kind.String() == goKind {
			return allowed&(1<<kind) != 0
		}
	}
	return true
}

// SupportedZodTags lists every validate tag the generator translates, sorted.
// The validation contract corpus uses it to prove that each supported tag has
// Go-versus-Zod coverage, so adding a tag here without fixtures fails a test.
func SupportedZodTags() []string {
	return slices.Sorted(maps.Keys(supportedZodTags))
}

// zodStructuralTags never reject a value by themselves. They decide which
// later rules run or which container scope those rules apply to, so the Go
// validator never reports them as a failing tag.
var zodStructuralTags = map[string]bool{
	"omitempty":     true,
	"omitzero":      true,
	"omitnil":       true,
	"dive":          true,
	"keys":          true,
	"endkeys":       true,
	"structonly":    true,
	"nostructlevel": true,
}

// StructuralZodTag reports whether tag is a supported directive rather than a
// rule that can reject a value.
func StructuralZodTag(tag string) bool {
	return zodStructuralTags[tag]
}

// crossFieldOps maps cross-field validate tags to their JavaScript comparison operator.
var crossFieldOps = map[string]string{
	"gtefield": ">=",
	"ltefield": "<=",
	"gtfield":  ">",
	"ltfield":  "<",
	"eqfield":  "===",
	"nefield":  "!==",
}

// CrossFieldOp returns the JavaScript comparison operator for a cross-field
// validate tag. Returns ("", false) for non-cross-field tags.
func CrossFieldOp(tag string) (string, bool) {
	op, ok := crossFieldOps[tag]
	return op, ok
}

// UnsupportedZodRules returns validate rules that have no Zod equivalent.
func UnsupportedZodRules(rules []ValidateRule) []ValidateRule {
	var unsupported []ValidateRule
	for _, r := range rules {
		if len(r.Alternatives) > 0 {
			unsupported = append(unsupported, UnsupportedZodRules(r.Alternatives)...)
			continue
		}
		if r.Custom != nil && !r.Custom.ServerOnly {
			continue
		}
		if supportedZodTags[r.Tag] == 0 {
			unsupported = append(unsupported, r)
		}
	}
	return unsupported
}

// InvalidZodRules returns validate rules that are recognized but cannot be
// emitted safely as Zod code, for example numeric constraints with non-numeric
// parameters.
func InvalidZodRules(rules []ValidateRule, info GoInfo) []ValidateRule {
	var invalid []ValidateRule
	for i, r := range rules {
		if len(r.Alternatives) > 0 {
			invalid = append(invalid, InvalidZodRules(r.Alternatives, info)...)
			continue
		}
		if invalidZodRule(r, info.GoKind) || r.Tag == "required" && ByMethod(info.GoKind) && !info.IsPointer ||
			r.Tag == "unique" && r.Custom == nil && zodUniqueByMethod(Field{Tree: Prim{Go: &info}}, r.Param) ||
			testsZeroStruct(rules, i, info) && info.Equality.holdsMethod() {
			invalid = append(invalid, r)
		}
	}
	return invalid
}

// testsZeroStruct reports whether rules[i] asks if a struct is zero and the
// answer matters: an omission skips the struct's rules, and a required that is
// not the first rule rejects the zero.
func testsZeroStruct(rules []ValidateRule, i int, info GoInfo) bool {
	if info.GoKind != "struct" {
		return false
	}
	switch rules[i].Tag {
	case "omitempty":
		return info.HasRules && !info.IsPointer
	case "omitzero":
		return info.HasRules
	case "required":
		return i > 0 && !info.IsPointer
	}
	return false
}

func invalidZodRule(rule ValidateRule, goKind string) bool {
	if rule.Custom != nil {
		if len(rule.Custom.GoKinds) == 0 {
			return false
		}
		for _, allowed := range rule.Custom.GoKinds {
			if goKind == allowed {
				return false
			}
		}
		return true
	}
	if goKind == "json.Number" {
		goKind = "string"
	}
	if ByMethod(goKind) {
		// The rules see the Go value, which only its methods can read from
		// the JSON. A pointer to it can be nil all the same, so required and
		// the omissions stay.
		return supportedZodTags[rule.Tag] != 0 && !zodStructuralTags[rule.Tag] && rule.Tag != "required"
	}
	if len(rule.Alternatives) > 0 {
		return len(InvalidZodRules(rule.Alternatives, GoInfo{GoKind: goKind})) > 0 || len(UnsupportedZodRules(rule.Alternatives)) > 0
	}
	if _, format := zodFormats[rule.Tag]; format && goKind != "" && goKind != "string" && goKind != "json.Number" {
		return !((rule.Tag == "numeric" || rule.Tag == "number") && isNumericKind(goKind))
	}
	if supportedZodTags[rule.Tag] == 0 {
		return false
	}
	switch rule.Tag {
	case "unique":
		return goKind != "slice" && goKind != "array" && goKind != "map"
	case "eq", "ne":
		if goKind == "string" || goKind == "" {
			return false
		}
		if goKind == "bool" {
			_, err := strconv.ParseBool(rule.Param)
			return err != nil
		}
		if !isNumericKind(goKind) {
			return true
		}
		_, ok := zodConstraintNumberLiteral(rule.Param, goKind, false)
		return !ok
	case "lowercase", "uppercase", "startswith", "endswith", "contains", "excludes", "startsnotwith", "endsnotwith", "containsany", "excludesall":
		return goKind != "" && goKind != "string" && goKind != "json.Number"
	case "len":
		if rule.Param == "" {
			return true
		}
		if goKind != "string" && !isLengthKind(goKind) && !isNumericKind(goKind) && goKind != "" {
			return true
		}
		_, ok := zodConstraintNumberLiteral(rule.Param, goKind, goKind == "string")
		return !ok
	case "min", "max", "gt", "gte", "lt", "lte":
		if rule.Param == "" {
			return true
		}
		if goKind != "string" && !isLengthKind(goKind) && !isNumericKind(goKind) && goKind != "" {
			return true
		}
		_, ok := zodConstraintNumberLiteral(rule.Param, goKind, goKind == "string")
		return !ok
	case "oneof":
		if rule.Param == "" {
			return true
		}
		if !isNumericKind(goKind) {
			return goKind != "string" && goKind != ""
		}
		values := parseOneofValues(rule.Param)
		for _, value := range values {
			if _, ok := zodNumericOneofLiteral(value, goKind); !ok {
				return true
			}
		}
		return len(values) == 0
	default:
		return false
	}
}

func isLengthKind(goKind string) bool {
	switch goKind {
	case "string", "slice", "array", "map", "[]byte":
		return true
	}
	return false
}

func isSignedIntegerKind(goKind string) bool {
	switch goKind {
	case "int", "int8", "int16", "int32", "int64":
		return true
	}
	return false
}

func isUnsignedIntegerKind(goKind string) bool {
	switch goKind {
	case "uint", "uint8", "uint16", "uint32", "uint64":
		return true
	}
	return false
}

func isNumericField(f Field) bool {
	return isNumericKind(f.Go().GoKind) || (f.Go().GoKind == "" && f.Primitive() == "number")
}

// isNumericKind reports whether a Go kind string represents a numeric type.
func isNumericKind(goKind string) bool {
	return isSignedIntegerKind(goKind) ||
		isUnsignedIntegerKind(goKind) ||
		goKind == "float32" ||
		goKind == "float64"
}

// ZodStringLiteral emits a JavaScript string literal. Go's %q uses escapes
// such as \a that JavaScript interprets differently, so use JSON's shared grammar.
func ZodStringLiteral(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
