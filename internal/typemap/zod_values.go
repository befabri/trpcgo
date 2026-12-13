package typemap

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/gojson"
)

// HoistZodRuntimeHelpers is HoistZodRuntimeHelperStatements for one source
// text: it returns the helper declarations and the rewritten source.
func HoistZodRuntimeHelpers(source string) (declarations, body string) {
	statements := []string{source}
	return strings.Join(HoistZodRuntimeHelperStatements(statements), ""), statements[0]
}

// HoistZodRuntimeHelperStatements replaces each runtime helper expression in
// statements with the helper's name and returns one declaration for each
// helper the statements use. Generated expressions inline their helpers so
// they stand alone; hoisting matches each helper's exact text, so it needs no
// JavaScript parser.
func HoistZodRuntimeHelperStatements(statements []string) (declarations []string) {
	for _, helper := range zodRuntimeHelpers {
		expression := "(" + helper.expression + ")"
		used := false
		for _, texts := range [][]string{statements, declarations} {
			for i, text := range texts {
				if strings.Contains(text, expression) {
					texts[i] = strings.ReplaceAll(text, expression, helper.name)
					used = true
				}
			}
		}
		if used {
			declarations = append(declarations, "const "+helper.name+" = "+helper.expression+";\n")
		}
	}
	return declarations
}

type zodRuntimeHelper struct{ name, expression string }

// zodRuntimeHelpers lists every runtime helper. A helper comes before the
// helpers its expression contains, so hoisting them rewrites its declaration.
var zodRuntimeHelpers = func() []zodRuntimeHelper {
	var helpers []zodRuntimeHelper
	for _, tag := range slices.Sorted(maps.Keys(zodFormats)) {
		format := zodFormats[tag]
		helpers = append(helpers, zodRuntimeHelper{format.helper, zodFormatHelper(format)})
	}
	return append(helpers, []zodRuntimeHelper{
		{"$trpcgoIssue", goIssueCheck},
		{"$trpcgoValid", goSchemaCheck},
		{"$trpcgoIsURL", goURLValidator},
		{"$trpcgoIsEmail", goEmailValidator},
		{"$trpcgoTimeParts", goTimeParts},
		{"$trpcgoIPBytes", goIPBytes},
		{"$trpcgoQuotedFloat", goQuotedFloatDecoder},
		{"$trpcgoUnicodeLetter", goUnicodeLetter},
		{"$trpcgoUnicodeNumber", goUnicodeNumber},
		{"$trpcgoUnicodeLowerChanges", goUnicodeLowerChanges},
		{"$trpcgoUnicodeUpperChanges", goUnicodeUpperChanges},
	}...)
}()

// ZodParameters renders a parameter list for a generated function whose body
// is body. Each parameter is a name with an optional type annotation; one the
// body never uses takes a leading underscore, which exempts it from
// TypeScript's noUnusedParameters while keeping every position.
func ZodParameters(params []string, body string) string {
	used := TypeScriptIdentifiers(body)
	rendered := make([]string, len(params))
	for i, param := range params {
		name, _, _ := strings.Cut(param, ":")
		name = strings.TrimSpace(name)
		if !used[name] || parameterHidden(body, name) {
			param = "_" + param
		}
		rendered[i] = param
	}
	return "(" + strings.Join(rendered, ", ") + ")"
}

// parameterHidden reports whether every use of name in body stands in a
// nested function that declares a parameter of that name. Generated
// callbacks nest with the same parameter names, and the inner one is not a
// use of the outer.
func parameterHidden(body, name string) bool {
	var tokens []typeToken
	scanner := identifierScanner{source: body, identifiers: make(map[string]bool)}
	scanner.token = func(token typeToken) { tokens = append(tokens, token) }
	scanner.code(false)
	is := func(i int, kind byte) bool { return i >= 0 && i < len(tokens) && tokens[i].kind == kind }
	named := func(i int) bool { return is(i, wordToken) && body[tokens[i].start:tokens[i].end] == name }
	closes := make([]int, len(tokens))
	var open []int
	for i, token := range tokens {
		closes[i] = len(tokens)
		switch token.kind {
		case '(', '[', '{':
			open = append(open, i)
		case ')', ']', '}':
			if last := len(open) - 1; last >= 0 {
				closes[open[last]] = i
				open = open[:last]
			}
		}
	}
	hidden := make([]bool, len(tokens))
	for i := range tokens {
		// The parameter list of an arrow function.
		end := closes[i]
		if !is(i, '(') || !is(end+1, '=') || !is(end+2, '>') {
			continue
		}
		declares := false
		for j := i + 1; j < end; j++ {
			declares = declares || named(j) && (j == i+1 || is(j-1, ','))
		}
		if !declares {
			continue
		}
		// The function ends with the expression it begins.
		stop, depth := end+3, 0
	body:
		for ; stop < len(tokens); stop++ {
			switch tokens[stop].kind {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				if depth == 0 {
					break body
				}
				depth--
			case ',', ';':
				if depth == 0 {
					break body
				}
			}
		}
		for j := i; j < stop; j++ {
			hidden[j] = true
		}
	}
	for i := range tokens {
		if named(i) && !hidden[i] {
			return false
		}
	}
	return true
}

// ZodGoStringValue evaluates a JavaScript string as encoding/json decodes it in
// Go. The Unicode flag keeps valid surrogate pairs intact and replaces only
// unpaired surrogates. This expression never transforms the schema's output.
func ZodGoStringValue(value string) string {
	return "String(" + value + `).replace(/\p{Surrogate}/gu, "\uFFFD")`
}

// ZodQuotedScalar evaluates a validated json:",string" payload for a
// comparison. encoding/json treats the quoted null spelling as a no-op on a
// scalar, whose initial value is zero. Pointer presence is checked separately.
//
// throws reports that evaluating the expression can raise. Zod may run an
// object refinement after a field check has failed, so the payload may still
// be malformed, and every decoder throws on it. A caller that embeds a throwing
// expression in a predicate must catch, so safeParse reports an issue.
func ZodQuotedScalar(value, goKind string) (expr string, throws bool) {
	if goKind == "float32" || goKind == "float64" {
		return ZodQuotedFloatValue(value, goKind), true
	}
	if goKind == "json.Number" {
		return ZodQuotedNumberValue(value), true
	}
	text := "(" + value + " === \"null\" ? " + ZodStringLiteral(zodQuotedZero(goKind)) + " : " + value + ")"
	if isSignedIntegerKind(goKind) || isUnsignedIntegerKind(goKind) {
		return "BigInt(" + text + ")", true
	}
	return "JSON.parse(" + text + ")", true
}

// ZodQuotedNull reports whether encoding/json treats the quoted null spelling
// of a json:",string" field of goKind as JSON null. Only a lenient decoder
// does so for json.Number.
func ZodQuotedNull(goKind string) bool {
	return goKind != "json.Number" || gojson.LenientQuotedNumber
}

// ZodQuotedScalarValue is ZodQuotedScalar for callers that catch exceptions
// around the whole expression themselves.
func ZodQuotedScalarValue(value, goKind string) string {
	expr, _ := ZodQuotedScalar(value, goKind)
	return expr
}

func zodQuotedZero(goKind string) string {
	switch goKind {
	case "string", "json.Number":
		return `""`
	case "bool":
		return "false"
	default:
		return "0"
	}
}

// ZodQuotedNumberValue evaluates the payload of a json:",string" json.Number
// as encoding/json stores it: the text itself, or with a lenient decoder the
// zero Number for the quoted null spelling and the unquoted nested literal.
// The schema has already rejected the payloads Go rejects.
func ZodQuotedNumberValue(value string) string {
	if !gojson.LenientQuotedNumber {
		return "String(" + value + ")"
	}
	return `((text: string) => text === "null" ? "" : text.startsWith('"') ? JSON.parse(text) as string : text)(` + value + ")"
}

// ZodQuotedFloatValue evaluates the payload of a json:",string" floating-point
// field and throws on a payload encoding/json rejects, including one that
// overflows. The scalar null spelling decodes to zero; callers handle pointer
// null presence separately.
func ZodQuotedFloatValue(value, goKind string) string {
	bits := "64"
	if goKind == "float32" {
		bits = "32"
	}
	return "(" + goQuotedFloatDecoder + ")(" + value + ", " + bits + ")"
}

// goQuotedFloatPrefix is the decoder's first check. With QuotedNumberPrefix it
// rejects everything not starting with a minus sign or digit, NaN included;
// otherwise NaN decodes here and the patterns below admit the rest of
// strconv's syntax.
func goQuotedFloatPrefix() string {
	if gojson.QuotedNumberPrefix {
		return `if (!/^[-0-9]/.test(input)) throw new SyntaxError("quoted float must begin with a minus sign or digit");`
	}
	return `if (/^nan$(?![\s\S])/i.test(input)) return NaN;`
}

// goQuotedFloatDecoder parses decimal and hexadecimal significands exactly and
// rounds the rational once to the destination format, which avoids float32
// double rounding and the hexadecimal overflow and underflow of intermediate
// JS numbers.
var goQuotedFloatDecoder = `(input: string, bits: 32 | 64): number => {
  if (input === "null") return 0;
  ` + goQuotedFloatPrefix() + `
  const infinity = /^([+-]?)inf(?:inity)?$(?![\s\S])/i.exec(input);
  if (infinity) return infinity[1] === "-" ? -Infinity : Infinity;
  const decimal = /^[+-]?(?:[0-9](?:_?[0-9])*(?:\.(?:[0-9](?:_?[0-9])*)?)?|\.[0-9](?:_?[0-9])*)(?:[eE][+-]?[0-9](?:_?[0-9])*)?$(?![\s\S])/;
  const hexadecimal = /^[+-]?0[xX](?:_?[0-9a-fA-F](?:_?[0-9a-fA-F])*(?:\.(?:[0-9a-fA-F](?:_?[0-9a-fA-F])*)?)?|\.[0-9a-fA-F](?:_?[0-9a-fA-F])*)[pP][+-]?[0-9](?:_?[0-9])*$(?![\s\S])/;
  const hex = hexadecimal.test(input);
  if (!hex && !decimal.test(input)) throw new SyntaxError("invalid quoted float");
  const negative = input.startsWith("-");
  const text = input.replace(/_/g, "").replace(/^[+-]/, "");
  const parts = text.split(hex ? /[pP]/ : /[eE]/);
  const mantissa = parts[0]!.replace(/^0[xX]/, "");
  const point = mantissa.indexOf(".");
  const fraction = point < 0 ? 0 : mantissa.length - point - 1;
  const digits = mantissa.replace(".", "").replace(/^0+/, "");
  if (digits === "") return negative ? -0 : 0;
  const exponent = parts[1] === undefined ? 0 : Number(parts[1]);
  const scale = exponent - fraction * (hex ? 4 : 1);
  const order = (digits.length - 1) * (hex ? 4 : 1) + scale;
  // Bounds are intentionally outside both IEEE formats; they also prevent
  // huge exponents from allocating enormous powers of ten or bit shifts.
  if (order > (hex ? 1030 : 310)) throw new RangeError("quoted float overflows");
  if (order < (hex ? -1080 : -330)) return negative ? -0 : 0;
  let numerator = BigInt((hex ? "0x" : "") + digits);
  let denominator = 1n;
  const binaryScale = hex ? scale : 0;
  if (!hex) {
    if (scale >= 0) numerator *= 10n ** BigInt(scale);
    else denominator = 10n ** BigInt(-scale);
  }
  let exponent2 = numerator.toString(2).length - denominator.toString(2).length;
  if (exponent2 >= 0 ? numerator < (denominator << BigInt(exponent2)) : (numerator << BigInt(-exponent2)) < denominator) exponent2--;
  exponent2 += binaryScale;
  const precision = bits === 32 ? 24 : 53;
  const minimum = bits === 32 ? -126 : -1022;
  const maximum = bits === 32 ? 127 : 1023;
  if (exponent2 > maximum) throw new RangeError("quoted float overflows");
  if (exponent2 < minimum - precision) return negative ? -0 : 0;
  const quantum = Math.max(exponent2, minimum) - precision + 1;
  const shift = binaryScale - quantum;
  if (shift >= 0) numerator <<= BigInt(shift);
  else denominator <<= BigInt(-shift);
  let rounded = numerator / denominator;
  const remainder = numerator % denominator;
  if (remainder * 2n > denominator || (remainder * 2n === denominator && (rounded & 1n) !== 0n)) rounded++;
  const result = Number(rounded) * 2 ** quantum;
  if (!Number.isFinite(result) || (bits === 32 && !Number.isFinite(Math.fround(result)))) throw new RangeError("quoted float overflows");
  return negative ? -result : result;
}`

// ValidateZodFieldRules checks the rules of f that depend on its element
// metadata as well as its Go kind. The error does not name the field; callers
// add its field, key or element path.
func ValidateZodFieldRules(f Field) error { return validateZodTypedRules(f, f.Validate) }

func validateZodTypedRules(f Field, rules []ValidateRule) error {
	for _, rule := range rules {
		if len(rule.Alternatives) > 0 {
			if err := validateZodTypedRules(f, rule.Alternatives); err != nil {
				return err
			}
			continue
		}
		if rule.Tag == "unique" {
			if _, _, err := zodUniqueType(f, rule.Param); err != nil {
				return fmt.Errorf("unique%s: %w", uniqueParam(rule.Param), err)
			}
		}
	}
	return nil
}

func uniqueParam(param string) string {
	if param == "" {
		return ""
	}
	return "=" + param
}

func zodUniqueType(f Field, param string) (*GoEqualityType, *GoEqualityField, error) {
	info := f.Go()
	if info.GoKind != "slice" && info.GoKind != "array" && info.GoKind != "map" {
		return nil, nil, fmt.Errorf("requires an array, slice or map")
	}
	if info.Element == nil {
		return nil, nil, fmt.Errorf("requires concrete Go comparable-value metadata")
	}
	element := Info(info.Element)
	d := element.Equality
	if d == nil {
		return nil, nil, fmt.Errorf("requires concrete Go comparable-value metadata for %s", element.GoKind)
	}
	// The backend ignores the parameter on map values.
	if param != "" && info.GoKind != "map" {
		if d.Kind != "struct" {
			return nil, nil, fmt.Errorf("field selection requires Go struct elements")
		}
		var selected *GoEqualityField
		for index := range d.Fields {
			if d.Fields[index].GoName == param && d.Fields[index].Selectable {
				if selected != nil {
					return nil, nil, fmt.Errorf("field %s is ambiguous in the JSON schema", param)
				}
				selected = &d.Fields[index]
			}
		}
		if selected == nil {
			return nil, nil, fmt.Errorf("field %s is missing, unexported, or unavailable in the JSON schema", param)
		}
		if selected.Type.Error != "" {
			return nil, nil, fmt.Errorf("%s", selected.Type.Error)
		}
		return d, selected, nil
	}
	if d.Error != "" {
		return nil, nil, fmt.Errorf("%s", d.Error)
	}
	return d, nil, nil
}

func zodUniquePredicate(f Field, param, value string) (string, bool) {
	d, selected, err := zodUniqueType(f, param)
	if err != nil {
		return "", false
	}
	values := value
	if f.Go().GoKind == "map" {
		values = "Object.values(" + value + ")"
	}
	var key string
	if selected != nil {
		key = zodEqualityKey(selected.Type, "(element as { [key: string]: unknown } | null | undefined)?.["+ZodStringLiteral(selected.JSONName)+"]", "index", selected.JSONString)
		if d.Pointer {
			key = `(element == null ? ["nil"] : ` + key + ")"
		}
	} else {
		key = zodEqualityKey(d, "element", "index", false)
	}
	return "new Set(" + values + ".map(" + ZodParameters([]string{"element: unknown", "index: number"}, key) + " => JSON.stringify(" + key + "))).size === " + values + ".length", true
}

// zodEqualityKey returns an expression for the key under which Go compares
// value, built from its comparable fields. Values are normalized only in the
// key, so the schema still returns the wire values. A NaN anywhere makes the
// key unique to index, as a Go value holding NaN equals nothing, itself
// included.
func zodEqualityKey(d *GoEqualityType, value, index string, quoted bool) string {
	input := "value"
	if quoted {
		input = ZodQuotedScalarValue("String(value ?? "+ZodStringLiteral(zodQuotedZero(d.Kind))+")", d.Kind)
	}
	key := ""
	switch d.Kind {
	case "string":
		key = `["string", ` + ZodGoStringValue("("+input+` ?? "")`) + "]"
	case "bool":
		key = `["bool", Boolean(` + input + ")]"
	case "json.Number":
		// validator keys its map by the Number's text, so a quoted Number's
		// stored text decides; a wire number prints one text per value.
		key = `["string", String(` + input + ` ?? "")]`
	case "struct":
		if d.EmptySentinel {
			key = `["nil"]`
			break
		}
		parts := []string{`"struct"`}
		for _, field := range d.Fields {
			parts = append(parts, zodEqualityKey(field.Type, `(value as { [key: string]: unknown } | null | undefined)?.[`+ZodStringLiteral(field.JSONName)+"]", index, field.JSONString))
		}
		key = "[" + strings.Join(parts, ", ") + "]"
	case "array":
		key = `["array", ...Array.from({ length: ` + strconv.FormatInt(d.Length, 10) + ` }, (_, position) => ` + zodEqualityKey(d.Element, `(value as readonly unknown[] | null | undefined)?.[position]`, index, false) + ")]"
	default:
		if quoted && (isSignedIntegerKind(d.Kind) || isUnsignedIntegerKind(d.Kind)) {
			key = `["number", String(` + input + ")]"
		} else {
			number := "Number(" + input + " ?? 0)"
			if d.Kind == "float32" {
				number = "Math.fround(" + number + ")"
			}
			key = `((number: number) => Number.isNaN(number) ? ["nan", ` + index + `] : ["number", String(number)])(` + number + ")"
		}
	}
	if quoted {
		key = "(() => { try { return " + key + "; } catch { return [\"invalid\", " + index + "]; } })()"
	}
	if d.Pointer {
		nilCheck := "value == null"
		if quoted && ZodQuotedNull(d.Kind) {
			nilCheck += ` || value === "null"`
		}
		key = "(" + nilCheck + ` ? ["nil"] : ` + key + ")"
	}
	return "((value: unknown) => " + key + ")(" + value + ")"
}
