package codegen

import (
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/zodconfig"
)

// ZodOptions configures explicit validation counterparts and JSON object policy.
// Its zero value matches the router's default strict input decoding.
type ZodOptions struct {
	AllowUnknownFields bool
	// Validation is the compiled configuration; nil declares nothing.
	Validation *typemap.ValidationProgram
	// Roots names the definitions that get a schema without being a procedure
	// input, as [GenerateResult.Roots] reports them. Their schemas validate
	// what the server would accept for them as an input.
	Roots []string
}

// ZodMinimumVersion is the oldest Zod release generated modules support. From
// 4.5 on Zod counts code points in string length checks, as validator counts
// runes, and before 4.6.6 a large array of invalid elements can exhaust
// memory (GHSA-mrhx-c7xc-m3w5). The validation contracts run against it.
var ZodMinimumVersion = [3]int{4, 6, 6}

// zodVersionCheck declares a type-level assertion that fails compilation on
// a Zod release below ZodMinimumVersion within the same major. It is erased
// at runtime, so it adds no code and no side effect to the module. Zod types
// its version with literal major and minor numbers and a numeric patch, so
// the check resolves at the minor.
func zodVersionCheck() string {
	major, minor, patch := ZodMinimumVersion[0], ZodMinimumVersion[1], ZodMinimumVersion[2]
	// No minor is older than a floor at minor 0.
	minors := []string{"never"}
	if minor > 0 {
		minors = make([]string, minor)
		for i := range minors {
			minors[i] = strconv.Itoa(i)
		}
	}
	return fmt.Sprintf(`// Generated schemas need Zod %d.%d.%d or newer. Before 4.5 Zod counts string
// lengths differently from validator, and before 4.6.6 a large array of
// invalid elements can exhaust memory. A Zod older than %d.%d fails to
// type-check here.
type $ZodOutdated = typeof z.core.version extends { major: %d; minor: %s } ? "trpcgo: generated schemas need zod %d.%d.%d or newer" : never;
type $ZodSupported<Outdated extends never> = Outdated;
export type $ZodVersionCheck = $ZodSupported<$ZodOutdated>;
`, major, minor, patch, major, minor, major, strings.Join(minors, " | "), major, minor, patch)
}

// WriteZodSchemas writes Zod 4 validation schemas for all procedure input types,
// the definitions [ZodOptions.Roots] names, and their transitive dependencies.
func WriteZodSchemas(w io.Writer, procs []ProcEntry, declarations []typemap.TypeDef, style typemap.ZodStyle, opts ZodOptions) error {
	var config zodconfig.Config
	if opts.Validation != nil {
		config = opts.Validation.Config
	}
	defs := schemaDefinitions(declarations)
	if err := uniqueDefinitionNames(defs); err != nil {
		return err
	}
	roots := make(map[string]bool)
	for _, p := range procs {
		for _, input := range append([]typemap.Type{p.Input}, p.OtherInputs...) {
			ref, ok := typemap.Schema(input).(typemap.Ref)
			if !ok {
				continue
			}
			if len(ref.Args) > 0 {
				return fmt.Errorf("zod validation procedure %q input: generic type %s requires concrete Go type metadata", p.Path, typemap.Print(ref))
			}
			roots[ref.DisplayName()] = true
		}
	}
	for _, name := range opts.Roots {
		roots[name] = true
	}

	if len(roots) == 0 {
		return nil
	}

	defsByName := make(map[string]typemap.TypeDef)
	for _, d := range defs {
		defsByName[d.Name] = d
	}

	reachable := transitiveReachable(roots, defsByName)
	// Unnamed scalar inputs have no schema, so a router with only those gets
	// no module, as one with only void inputs.
	if !slices.ContainsFunc(slices.Collect(maps.Keys(reachable)), func(name string) bool { _, ok := defsByName[name]; return ok }) {
		return nil
	}
	structRules, err := resolveZodStructRules(config, defsByName, reachable)
	if err != nil {
		return err
	}
	defsByName, err = expandZodInheritance(defsByName, reachable)
	if err != nil {
		return err
	}
	defsByName = resolveZodDives(defsByName, reachable, style, opts.AllowUnknownFields)
	// A dive can name the schema of a recursive collection's element. The
	// bases flattened above stay reachable.
	maps.Copy(reachable, transitiveReachable(roots, defsByName))

	plan := topologicalSort(reachable, defsByName)
	if err := validateZodScopes(plan.Order, defsByName, config.Strict); err != nil {
		return err
	}
	var customDeclarations []string
	defsByName, structRules, customDeclarations = hoistZodCustomPredicates(plan.Order, defsByName, structRules)

	var module, body zodModule
	if style == typemap.ZodMini {
		module.add(`import * as z from "zod/mini";`)
	} else {
		module.add(`import { z } from "zod";`)
	}
	for _, alias := range slices.Sorted(maps.Keys(config.Imports)) {
		module.add(fmt.Sprintf("import * as %s from %s;", alias, typemap.ZodStringLiteral(config.Imports[alias])))
	}
	module.addSource(zodVersionCheck())
	for _, declaration := range customDeclarations {
		module.add(declaration)
	}
	arrayContexts, passthrough := zodArrayTypes(declarations, defsByName, reachable)
	collections := zodRootCollections(defsByName, reachable)
	unvalidated := zodUnvalidatedTypes(defsByName, reachable, collections)
	emitter := zodSchemaEmitter{arrayContexts: arrayContexts, unvalidatedTypes: unvalidated, rootCollections: collections, passthroughTypes: passthrough, style: style, allowUnknownFields: opts.AllowUnknownFields, structRules: structRules, checks: newZodSchemaChecks(), zeros: newZodZeroChecks(defsByName)}
	// Every helper is declared here and written only if the module uses it:
	// integer maps and fixed arrays decode values as Go does before their
	// schemas validate them.
	writeZodWireChecks(&body, plan.Order, defsByName, style, emitter.checks, emitter.allowUnknownFields)
	writeZodMergeHelpers(&body, plan.Order, defsByName, style)
	writeZodArrayHelpers(&body, plan.Order, defsByName)
	writeZodArrayRuleHelpers(&body, plan.Order, defsByName, style)
	writeZodRefinementHelpers(&body)
	writeZodTypedHelper(&body, style)
	writeZodShapeTypes(&body, plan, defsByName, zodVariants{contexts: arrayContexts, unvalidated: unvalidated, collections: collections, passthrough: passthrough})

	schema := func(e zodSchemaEmitter, def typemap.TypeDef) {
		e.typeParams = def.TypeParams
		var text strings.Builder
		e.writeSchema(newErrWriter(&text), def, plan.Cycles)
		body.add(text.String())
	}
	for _, name := range plan.Order {
		def, ok := defsByName[name]
		if !ok {
			continue
		}
		schema(emitter, def)
		if arrayContexts[name] {
			contextual := emitter
			contextual.arrayContext = true
			schema(contextual, def)
			contextual.skipValidation = true
			schema(contextual, def)
		}
		if unvalidated[name] {
			plain := emitter
			plain.unvalidated, plain.skipValidation = true, true
			schema(plain, def)
		}
	}

	emitter.zeros.write(&body)

	// The schemas have now registered every check they call, and the checks
	// are declared before them.
	statements := emitter.checks.declarations()
	for _, statement := range body.statements {
		statements = append(statements, statement.text)
	}
	for _, helper := range typemap.HoistZodRuntimeHelperStatements(statements) {
		module.add(helper)
	}
	for _, text := range statements {
		module.add(text)
	}
	return module.write(w)
}

// zodModule holds the top-level statements of a Zod module in order. Its
// exported declarations are the module's interface: write keeps them, every
// statement that declares nothing, and each declaration a kept statement
// refers to. A module therefore never declares a helper, check or type it
// does not use, and compiles under noUnusedLocals.
type zodModule struct {
	statements []zodStatement
}

// zodStatement is one top-level statement with the comments above it.
type zodStatement struct {
	text     string
	name     string // the identifier the statement declares or imports, or ""
	kind     string // the declaring keyword, such as const or import
	exported bool
}

// zodDeclarationHeader matches the line that starts a top-level declaration or
// import, capturing its export, its keyword and the identifier it binds. An
// identifier takes every character outside ASCII, as
// typemap.TypeScriptIdentifiers reads them: a Go type may be named Categoría.
var zodDeclarationHeader = regexp.MustCompile(`^(export\s+)?(?:declare\s+)?(?:async\s+)?(?:(function)(?:\s*\*\s*|\s+)|(const|let|var|type|interface|class|enum)\s+|(import)\s+(?:\*\s*as\s+|\{\s*))([A-Za-z_$\x{80}-\x{10FFFF}][\w$\x{80}-\x{10FFFF}]*)`)

// add appends one top-level statement. A statement whose declaration add
// cannot read declares nothing, so it is always written.
func (m *zodModule) add(text string) {
	text = strings.Trim(text, "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	statement := zodStatement{text: text}
	if match := zodDeclarationHeader.FindStringSubmatch(zodStatementHeader(text)); match != nil {
		statement.exported, statement.kind, statement.name = match[1] != "", match[2]+match[3]+match[4], match[5]
	}
	m.statements = append(m.statements, statement)
}

// addSource appends the statements of trpcgo's own source text, in which a
// top-level declaration starts a line, as the comments directly above it do.
func (m *zodModule) addSource(text string) {
	var current []string
	for line := range strings.SplitSeq(text, "\n") {
		if zodDeclarationHeader.MatchString(line) {
			start := len(current)
			for start > 0 && zodCommentLine(current[start-1]) {
				start--
			}
			m.add(strings.Join(current[:start], "\n"))
			current = slices.Clone(current[start:])
		}
		current = append(current, line)
	}
	m.add(strings.Join(current, "\n"))
}

// zodStatementHeader returns the first line of text that is not a comment.
func zodStatementHeader(text string) string {
	block := false
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case block:
			block = !strings.Contains(trimmed, "*/")
		case trimmed == "" || strings.HasPrefix(trimmed, "//"):
		case strings.HasPrefix(trimmed, "/*"):
			block = !strings.Contains(trimmed, "*/")
		default:
			return line
		}
	}
	return ""
}

// zodCommentLine reports whether line is a comment at the top level of
// trpcgo's source text, including a continuation line of a documentation
// comment.
func zodCommentLine(line string) bool {
	return strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, " *")
}

// write writes the module's exported declarations and what they use, in
// declaration order. One-line declarations of the same kind in a row form a
// group; a blank line separates everything else.
func (m *zodModule) write(w io.Writer) error {
	declared := make(map[string][]int)
	for i, statement := range m.statements {
		if statement.name != "" {
			declared[statement.name] = append(declared[statement.name], i)
		}
	}
	kept := make([]bool, len(m.statements))
	var pending []int
	keep := func(i int) {
		if !kept[i] {
			kept[i] = true
			pending = append(pending, i)
		}
	}
	for i, statement := range m.statements {
		if statement.name == "" || statement.exported {
			keep(i)
		}
	}
	for len(pending) > 0 {
		i := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for name := range typemap.TypeScriptIdentifiers(m.statements[i].text) {
			for _, j := range declared[name] {
				keep(j)
			}
		}
	}
	ew := newErrWriter(w)
	ew.println("// Code generated by trpcgo. DO NOT EDIT.")
	var previous *zodStatement
	for i := range m.statements {
		statement := &m.statements[i]
		if !kept[i] {
			continue
		}
		if previous == nil || strings.Contains(previous.text, "\n") || strings.Contains(statement.text, "\n") ||
			previous.kind != statement.kind || previous.exported != statement.exported {
			ew.println("")
		}
		ew.println(statement.text)
		previous = statement
	}
	return ew.err
}

// zodSchemaEmitter carries module capabilities through named, anonymous and
// container schemas. Every nested object uses the same decoding policy.
type zodSchemaEmitter struct {
	skipValidation bool
	arrayContext   bool
	// declares is set for the schema a declaration names. In a fixed array
	// the Go zero of a named slice, map or pointer is nil, and each reference
	// admits that null with the rules of its own field, so the declaration
	// must not admit it first.
	declares bool
	// element is set for an element of a slice or a value of a map, where a
	// nil pointer is null.
	element            bool
	arrayContexts      map[string]bool
	unvalidated        bool            // Emitting the rule-free variant of a type validator never enters.
	unvalidatedTypes   map[string]bool // Types that get a rule-free variant; see zodUnvalidatedTypes.
	rootCollections    map[string]bool // Collections whose exported schema validates their structs; see zodRootCollections.
	passthroughTypes   zodPassthrough  // Public types of zod_omit fields in each array context.
	typeParams         []string        // Type parameters of the generic declaration the schema is written from.
	style              typemap.ZodStyle
	allowUnknownFields bool
	structRules        map[string][]zodconfig.StructRule
	checks             *zodSchemaChecks // Shared by every copy of the emitter.
	zeros              *zodZeroChecks   // Shared as well.
}

func (e zodSchemaEmitter) writeSchema(ew *errWriter, def typemap.TypeDef, cycles map[string]map[string]bool) {
	switch def.Kind {
	case typemap.TypeDefInterface:
		e.writeObject(ew, def, cycles)
	case typemap.TypeDefUnion:
		writeZodEnum(ew, def, e.style)
	case typemap.TypeDefAlias:
		e.writeAlias(ew, def, cycles)
	}
}

func (e zodSchemaEmitter) writeObject(ew *errWriter, def typemap.TypeDef, cycles map[string]map[string]bool) {
	ew.printf("export const %sSchema = ", e.schemaName(def.Name))
	e.writeObjectExpression(ew, def, cycles)
	def.Name = e.schemaName(def.Name)
	writeZodMeta(ew, def, e.style)
	ew.println(";")
}

// writeObjectExpression writes the object schema of a named or inline struct,
// so nested tags and refinements never need to be reconstructed from a
// TypeScript object type.
func (e zodSchemaEmitter) writeObjectExpression(ew *errWriter, def typemap.TypeDef, cycles map[string]map[string]bool) {
	style := e.style
	// Go decodes each fixed-array element into its zero value, so those
	// private variants merge supplied objects onto it before validation.
	// Every other object schema stays a plain object.
	decodeStruct := e.arrayContext
	if decodeStruct {
		ew.print("$goDecodeStruct(")
	}
	fields := make(map[string]typemap.Field, len(def.Fields))
	for _, f := range def.Fields {
		fields[f.Name] = f
	}

	var activeRefs []typemap.Refinement
	serverOnly := make(map[string][]typemap.ValidateRule)
	for _, ref := range def.Refinements {
		if rule, ok := zodComparedByMethod(ref, fields); ok {
			serverOnly[ref.Field] = append(serverOnly[ref.Field], rule)
		}
		if !e.skipValidation && !zodRefinementOmitted(ref, fields) {
			activeRefs = append(activeRefs, ref)
		}
	}

	constructor := "z.strictObject"
	if e.allowUnknownFields {
		constructor = "z.looseObject"
	}
	ew.print(constructor + "({\n")

	for _, f := range def.Fields {
		if f.ZodOmit {
			// The field keeps its TypeScript type, with named types resolved to
			// shape declarations, so parsed values stay assignable to the
			// procedure input. It is optional because Zod objects reject an
			// absent key otherwise.
			passthrough := typemap.ZodOptional("z.custom<"+e.publicType(f)+">()", style)
			ew.printf("  %s: %s,\n", typemap.QuotePropName(f.Name), passthrough)
			continue
		}
		zodType := e.fieldToZod(f)
		// The schemas this field names are those its dependencies are read
		// from, so one that is not yet initialized is always found here.
		for _, ref := range fieldSchemaRefs(f) {
			if cycles[def.Name][ref] {
				// z.lazy needs an explicit type annotation or TypeScript cannot
				// infer a schema that refers to itself.
				annotation := "z.ZodType"
				if style == typemap.ZodMini {
					annotation = "z.ZodMiniType"
				}
				fieldType := "$" + schemaShapeName(e.schemaName(def.Name), e.passthroughTypes) + "[" + typemap.ZodStringLiteral(f.Name) + "]"
				inner := f
				inner.Optional = false
				inner.ValidateOmitempty = false
				if typemap.ZodFieldOptional(f) {
					fieldType = "Exclude<" + fieldType + ", undefined>"
				}
				zodType = fmt.Sprintf("z.lazy((): %s<%s, %s> => %s)", annotation, fieldType, fieldType, e.fieldToZod(inner))
				scope, _ := typemap.FieldValidationScope(f)
				zodType = e.optional(zodType, f, scope)
				break
			}
		}
		if f.Comment != "" && style != typemap.ZodMini {
			zodType += ".describe(" + typemap.ZodStringLiteral(f.Comment) + ")"
		}
		comment := validationComment(f.UnsupportedZod, slices.Concat(f.InvalidZod, serverOnly[f.Name]))
		ew.printf("  %s: %s,%s\n", typemap.QuotePropName(f.Name), zodType, comment)
	}

	ew.print("})")

	if !e.skipValidation {
		writeZodEmbeddedPresence(ew, def.Fields, style)
		writeZodMissingCustomChecks(ew, def.Fields)
		e.writeMissingValueChecks(ew, def.Fields)
	}

	// zod/mini has no .refine method; it takes z.refine through .check().
	for _, ref := range activeRefs {
		if style == typemap.ZodMini {
			ew.print(".check(z.refine(\n")
		} else {
			ew.print(".refine(\n")
		}
		data := "data"
		if style == typemap.ZodMini {
			data = "data: any"
		}
		predicate := zodRefinementPredicate(ref, fields, e.checks)
		ew.printf("  %s => %s,\n", typemap.ZodParameters([]string{data}, predicate), predicate)
		message := zodRefinementMessage(ref)
		ew.printf("  { message: %s, path: [%s] }\n", typemap.ZodStringLiteral(message), typemap.ZodStringLiteral(ref.Field))
		if style == typemap.ZodMini {
			ew.print("))")
		} else {
			ew.print(")")
		}
	}
	if !e.skipValidation {
		ew.print(e.structRuleChecks(def.Name))
	}
	if decodeStruct {
		ew.print(", (value) => " + zodMergeObjectExpression(def, "value", zodZeroObjectForValue(def, "value"), 0) + ")")
	}
}

// publicType returns the TypeScript type of f as the client has it, with the
// generated types it names resolved to the module's own declarations.
func (e zodSchemaEmitter) publicType(f typemap.Field) string {
	names := zodTypeNames{typeParams: e.typeParams, declared: func(name string) (string, bool) {
		return "$" + name, e.passthroughTypes.has(name)
	}}
	return names.printer().Print(e.passthroughTypes.fieldType(f, e.arrayContext))
}

// zodTaggedUnknown reports whether a tstype tag gives f a type that its Go
// type does not have: the schema accepts any JSON there.
func zodTaggedUnknown(f typemap.Field) bool {
	tag, tagged := f.Tree.(typemap.Opaque)
	return tagged && !tag.Sent && tag.Source != "unknown" && !f.ZodOmit && !f.JSONString && (f.Primitive() == "unknown" || f.Go().GoKind == typemap.KindJSON)
}

// zodTaggedCollection reports whether a tstype tag gives f, a list or a map, a
// type its schema cannot return: elements that accept any JSON, or a null.
func zodTaggedCollection(f typemap.Field) bool {
	tag, tagged := f.Tree.(typemap.Opaque)
	if !tagged || tag.Sent || tag.Source == "unknown" || f.ZodOmit || f.JSONString || typemap.ByMethod(f.Go().GoKind) {
		return false
	}
	for element := f.Go().Element; element != nil; {
		info := typemap.Info(element)
		if info.IsPointer || typemap.AcceptsAnyJSON(info.GoKind) {
			return true
		}
		element = info.Element
	}
	return false
}

// typed gives the parsed value of schema, that of f, the type of the tag on f.
func (e zodSchemaEmitter) typed(schema string, f typemap.Field) string {
	if !zodTaggedCollection(f) {
		return schema
	}
	return "$trpcgoTyped<" + e.publicType(f) + ">(" + schema + ")"
}

func writeZodTypedHelper(m *zodModule, style typemap.ZodStyle) {
	schema := "z.ZodType"
	if style == typemap.ZodMini {
		schema = "z.ZodMiniType"
	}
	m.addSource(`// A tstype tag says more about a value than its schema checks.
function $trpcgoTyped<T>(schema: z.core.$ZodType) {
  return schema as unknown as ` + schema + `<T, T>;
}
`)
}

// structRuleChecks renders the configured struct-level rules of the named
// object type, which validator runs after the fields it enters.
func (e zodSchemaEmitter) structRuleChecks(name string) string {
	var checks strings.Builder
	for _, rule := range e.structRules[name] {
		var path []string
		for _, part := range rule.Path {
			path = append(path, typemap.ZodStringLiteral(part))
		}
		message := rule.Message
		if message == "" {
			message = "Custom struct validation failed"
		}
		predicate := typemap.ZodCustomPredicate(rule.Predicate, "data")
		fmt.Fprintf(&checks, ".check(z.refine(%s => %s, { message: %s, path: [%s] }))", typemap.ZodParameters([]string{"data"}, predicate), predicate, typemap.ZodStringLiteral(message), strings.Join(path, ", "))
	}
	return checks.String()
}

// zodRefinementOmitted reports whether the schema leaves ref to the server.
func zodRefinementOmitted(ref typemap.Refinement, fields map[string]typemap.Field) bool {
	// A server-only alternative may satisfy the whole OR rule, so checking the
	// other branches would reject valid input.
	if ref.ScalarRule != nil && ref.ScalarRule.Custom != nil && ref.ScalarRule.Custom.ServerOnly {
		return true
	}
	if slices.ContainsFunc(zodOperands(ref, fields), func(f typemap.Field) bool { return f.ZodOmit || typemap.ByMethod(f.Go().GoKind) }) {
		return true
	}
	return slices.ContainsFunc(ref.Alternatives, func(branch typemap.Refinement) bool { return zodRefinementOmitted(branch, fields) })
}

// zodOperands returns the fields whose values ref reads.
func zodOperands(ref typemap.Refinement, fields map[string]typemap.Field) []typemap.Field {
	operands := []typemap.Field{fields[ref.Field]}
	switch {
	case ref.OtherHidden != nil:
		operands = append(operands, *ref.OtherHidden)
	case !ref.MissingTarget && ref.ScalarRule == nil:
		operands = append(operands, fields[ref.OtherField])
	}
	return operands
}

// zodComparedByMethod returns the rule of ref if it compares a field with one
// whose value only a method reads. The rules of a field that is read by a method
// itself are in its InvalidZod.
func zodComparedByMethod(ref typemap.Refinement, fields map[string]typemap.Field) (typemap.ValidateRule, bool) {
	field := fields[ref.Field]
	if field.ZodOmit || typemap.ByMethod(field.Go().GoKind) || ref.RuleIndex == 0 || ref.RuleIndex > len(field.Validate) {
		return typemap.ValidateRule{}, false
	}
	branches := ref.Alternatives
	if len(branches) == 0 {
		branches = []typemap.Refinement{ref}
	}
	for _, branch := range branches {
		if slices.ContainsFunc(zodOperands(branch, fields), func(f typemap.Field) bool { return typemap.ByMethod(f.Go().GoKind) }) {
			return field.Validate[ref.RuleIndex-1], true
		}
	}
	return typemap.ValidateRule{}, false
}

func zodDataAccess(prop string) string {
	quoted := typemap.QuotePropName(prop)
	if quoted == prop {
		return "data." + prop
	}
	return "data[" + quoted + "]"
}

// unsupportedComment returns a trailing block comment listing the validate
// tags that have no Zod equivalent, or "" when there are none.
func unsupportedComment(unsupported []typemap.ValidateRule) string {
	return validationComment(unsupported, nil)
}

func validationComment(unsupported, invalid []typemap.ValidateRule) string {
	var parts []string
	var serverOnly, unmapped []typemap.ValidateRule
	for _, rule := range unsupported {
		if rule.Custom != nil && rule.Custom.ServerOnly {
			serverOnly = append(serverOnly, rule)
		} else {
			unmapped = append(unmapped, rule)
		}
	}
	if len(serverOnly) > 0 {
		parts = append(parts, "server-only: "+ruleListComment(serverOnly))
	}
	if len(unmapped) > 0 {
		parts = append(parts, "unsupported: "+ruleListComment(unmapped))
	}
	if len(invalid) > 0 {
		parts = append(parts, "invalid zod params: "+ruleListComment(invalid))
	}
	if len(parts) == 0 {
		return ""
	}
	return " /* " + strings.Join(parts, "; ") + " */"
}

func ruleListComment(rules []typemap.ValidateRule) string {
	parts := make([]string, len(rules))
	for i, r := range rules {
		if r.Param != "" {
			parts[i] = safeBlockCommentText(r.Tag) + "=" + safeBlockCommentText(r.Param)
		} else {
			parts[i] = safeBlockCommentText(r.Tag)
		}
	}
	return strings.Join(parts, ", ")
}

// safeBlockCommentText returns s for a block comment on one line.
func safeBlockCommentText(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(blockCommentText(s))
}

// writeZodMeta emits .meta({ id: "TypeName" }) for a named type; zod/mini has
// no .meta().
func writeZodMeta(ew *errWriter, def typemap.TypeDef, style typemap.ZodStyle) {
	if def.Name != "" && style != typemap.ZodMini {
		ew.printf(".meta({ id: %s })", typemap.ZodStringLiteral(def.Name))
	}
}

// writeZodEnum writes the schema of a named scalar type. The schema admits
// every value of the underlying kind, since only a validator such as oneof
// closes the set of constants.
func writeZodEnum(ew *errWriter, def typemap.TypeDef, style typemap.ZodStyle) {
	field := declaredField(def)
	ew.printf("export const %sSchema = %s", def.Name, typemap.ZodType(field, style))
	writeZodMeta(ew, def, style)
	ew.println(";")
}

// declaredField returns the value an alias or a union declares as a field
// without rules.
func declaredField(def typemap.TypeDef) typemap.Field {
	if def.Kind == typemap.TypeDefAlias {
		return typemap.Field{Tree: def.Alias}
	}
	if def.Underlying != nil {
		return typemap.Field{Tree: def.Underlying}
	}
	if def.IsStringUnion() {
		return typemap.Field{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}}
	}
	if len(def.UnionMembers) > 0 && (def.UnionMembers[0] == "true" || def.UnionMembers[0] == "false") {
		return typemap.Field{Tree: typemap.Prim{Name: "boolean", Go: &typemap.GoInfo{GoKind: "bool"}}}
	}
	return typemap.Field{Tree: typemap.Prim{Name: "number"}}
}

func (e zodSchemaEmitter) writeAlias(ew *errWriter, def typemap.TypeDef, cycles map[string]map[string]bool) {
	style := e.style
	underlying := declaredField(def)
	e.declares = true
	zodStr := e.fieldToZod(underlying)
	if e.rootCollections[def.Name] && !e.skipValidation {
		// The exported schema validates the collection as a procedure input,
		// the way StructValidator validates every struct its elements reach.
		zodStr = e.scopedFieldToZod(underlying, zodRootScope(underlying.Go().Element))
	}
	if len(cycles[def.Name]) > 0 {
		annotation := "z.ZodType"
		if style == typemap.ZodMini {
			annotation = "z.ZodMiniType"
		}
		shape := schemaShapeName(e.schemaName(def.Name), e.passthroughTypes)
		zodStr = fmt.Sprintf("z.lazy((): %s<$%s, $%s> => %s)", annotation, shape, shape, zodStr)
	}
	def.Name = e.schemaName(def.Name)
	ew.printf("export const %sSchema = %s", def.Name, zodStr)
	writeZodMeta(ew, def, style)
	ew.println(";")
}

// fieldToZod returns the Zod schema expression for f.
func fieldToZod(f typemap.Field, style typemap.ZodStyle) string {
	return (zodSchemaEmitter{style: style}).fieldToZod(f)
}

func (e zodSchemaEmitter) fieldToZod(f typemap.Field) string {
	scope, err := typemap.FieldValidationScope(f)
	if err != nil {
		// WriteZodSchemas reports this error before emitting a module.
		return "z.never() /* " + safeBlockCommentText(err.Error()) + " */"
	}
	return e.scopedFieldToZod(f, scope)
}

func (e zodSchemaEmitter) scopedFieldToZod(f typemap.Field, scope typemap.ValidationScope) string {
	nullable := e.arrayContextNullable
	if e.element && !e.arrayContext {
		// The rules of the field decide in every variant of the schema, as
		// they do for the client's type.
		if zodElementNil(typemap.Field{Tree: f.Tree, Validate: scope.Rules}) {
			nullable = func(schema string, _ typemap.Field) string { return "z.nullable(" + schema + ")" }
		}
	}
	e.element = false
	elements := scope.Element
	if e.declares {
		nullable = func(schema string, _ typemap.Field) string { return schema }
		e.declares = false
	}
	if e.skipValidation {
		scope = typemap.ValidationScope{}
		f.ValidateOmitempty = false
	}
	info := f.Go()
	style := e.style

	f.Validate = scope.Rules
	f.ElementValidate = nil
	optional, omitEmpty := f.Optional, f.ValidateOmitempty
	f.Optional = false
	f.ValidateOmitempty = false
	wrap := func(schema string) string {
		field := f
		field.Optional = optional
		field.ValidateOmitempty = omitEmpty
		if scope.Element != nil {
			// Keep the dive boundary visible to the missing-value predicate: a
			// nil pointer fails on dive itself when nothing omits it first.
			field.Validate = append(slices.Clone(field.Validate), typemap.ValidateRule{Tag: "dive"})
		}
		if typemap.ZodFieldOptional(field) && typemap.HasCustomZodRule(field.Validate) {
			// An absent optional key never reaches its schema, so the containing
			// object emits this missing-value check.
			return typemap.ZodOptional(nullable(schema, field), style)
		}
		return e.optional(nullable(schema, field), field, scope)
	}
	// A dive composes a named container from its underlying elements.
	t := schemaContainer(f, scope)
	// validator never enters the fields of the struct behind structonly or
	// nostructlevel, so that struct's schema checks the wire shape without
	// applying its rules. structonly still runs the struct's own struct-level
	// validation, which the reference below adds back.
	nested := e
	structOnly := zodStructOnlyTag(scope.Rules)
	if structOnly != "" {
		nested.skipValidation, nested.unvalidated = true, true
	}
	var base string
	switch {
	case f.JSONString:
		return wrap(typemap.ZodType(f, style))
	case zodTaggedUnknown(f):
		// No value is wrong, and the parsed one has the type of the tag, as
		// the procedure input does.
		return wrap(typemap.ZodTypeFrom("$trpcgoTyped<"+e.publicType(f)+">(z.unknown())", f, style))
	case info.GoKind == "[]byte" && scope.Element != nil:
		child := typemap.Field{Tree: info.DiveElement()}
		bytes := "z.array(" + e.scopedFieldToZod(child, *scope.Element) + ")"
		base = typemap.ZodBaseForTSType("string", "[]byte") + ".check(z.refine((value) => { try { return " + e.checks.call(bytes, "Array.from(atob(value), (byte) => byte.charCodeAt(0))") + "; } catch { return false; } }))"
	default:
		switch n := t.(type) {
		case typemap.Array:
			child := typemap.Field{Tree: n.Elem}
			childScope := typemap.ValidationScope{}
			if elements != nil {
				childScope = *elements
			}
			// Element rules run only after dive; without it validator never
			// enters element structs either.
			childEmitter := e
			childEmitter.element = true
			childEmitter.arrayContext = e.arrayContext || info.ArrayLen != nil
			childEmitter.skipValidation = e.skipValidation || scope.Element == nil
			childEmitter.unvalidated = e.unvalidated || childEmitter.skipValidation && !childEmitter.arrayContext
			base = "z.array(" + childEmitter.scopedFieldToZod(child, childScope) + ")"

		case typemap.Record:
			keyField := typemap.Field{Tree: n.Key}
			keyScope := typemap.ValidationScope{}
			if scope.Keys != nil {
				keyScope = *scope.Keys
			}
			// Object keys are strings, so an integer key is checked as the
			// quoted integer it spells, and key rules see its value.
			if zodIntegerKind(keyField.Go().GoKind) {
				keyField.Tree = typemap.WithGo(typemap.Prim{Name: "string"}, keyField.Go())
				keyField.JSONString, keyField.MapKey = true, true
			}
			keyZod := e.scopedFieldToZod(keyField, keyScope)
			child := typemap.Field{Tree: n.Value}
			childScope := typemap.ValidationScope{}
			if elements != nil {
				childScope = *elements
			}
			childEmitter := e
			childEmitter.element = true
			childEmitter.skipValidation = e.skipValidation || scope.Element == nil
			childEmitter.unvalidated = e.unvalidated || childEmitter.skipValidation && !e.arrayContext
			valueZod := childEmitter.scopedFieldToZod(child, childScope)
			constructor := "z.record"
			// Zod requires a record to hold every key its key schema
			// enumerates, and Go maps are always sparse. A key type with
			// constants is typed sparse as well, as the TypeScript type is.
			if len(keyField.Go().EnumValues) > 0 || typemap.ZodEnumerates(keyZod) {
				constructor = "z.partialRecord"
			}
			base = constructor + "(" + keyZod + ", " + valueZod + ")"

		case typemap.Object:
			var out strings.Builder
			nested.writeObjectExpression(newErrWriter(&out), typemap.TypeDef{Fields: n.Fields, Refinements: n.Refinements}, nil)
			base = out.String()
		case typemap.Prim:
			if n.Name == "never" {
				base = "z.never()"
			} else {
				return wrap(typemap.ZodType(f, style))
			}
		case typemap.Ref:
			name := n.DisplayName()
			reference := nested
			// Without dive, validator never enters the structs that a root
			// collection's exported schema validates.
			if e.rootCollections[name] && scope.Element == nil && !scope.Root {
				reference.unvalidated, reference.skipValidation = true, true
			}
			base = reference.schemaName(name) + "Schema"
			if structOnly == "structonly" {
				base += e.structRuleChecks(name)
			}
			if kind := typemap.ZodEnumKindBase(f); kind != "" {
				base = kind
			}
		default:
			base = "z.never() /* unresolved type parameter */"
		}
	}
	zeroSchema := ""
	if !e.skipValidation && zodZeroOmission(f) != "" {
		wireEmitter := e
		wireEmitter.skipValidation = true
		wireEmitter.unvalidated = e.unvalidated || info.ArrayLen == nil
		wireField := f
		wireField.Optional, wireField.ValidateOmitempty = false, false
		wireField.WhenAnyPresent = nil
		// wrap handles a nil pointer separately. Keep the omission branch an
		// array, so later rules can read its length.
		if info.IsPointer {
			array := info
			array.IsPointer = false
			wireField.Tree = typemap.WithGo(wireField.Tree, array)
		}
		zeroSchema = wireEmitter.scopedFieldToZod(wireField, typemap.ValidationScope{})
	}
	base = applyZodArrayRules(base, f, style, e.checks, zeroSchema)
	if a, ok := t.(typemap.Array); ok && info.ArrayLen != nil {
		child := typemap.Field{Tree: a.Elem}
		base = zodWrapFixedArray(base, f, child)
		if info.UnknownZero && scope.Element != nil {
			// The array stays short, and Go validates the elements it adds.
			if zero := e.zeroScopeValid(child, *scope.Element); !zero.constant() || zero.valid != "true" {
				predicate := "value.length >= " + strconv.FormatInt(*info.ArrayLen, 10) + " || (" + zero.expression() + ")"
				base += ".check(z.refine((value) => " + predicate + ", { message: " + typemap.ZodStringLiteral("The elements Go adds to a short array must satisfy validation") + " }))"
			}
		}
	}
	return wrap(e.typed(base, f))
}

func schemaContainer(f typemap.Field, scope typemap.ValidationScope) typemap.Type {
	info := f.Go()
	t := schemaFieldType(f.Tree)
	if _, named := t.(typemap.Ref); named && scope.Element != nil && info.Element != nil {
		switch info.GoKind {
		case "array", "slice":
			return typemap.Array{Elem: info.Element}
		case "map":
			if info.Key != nil {
				return typemap.Record{Key: info.Key, Value: info.Element, Partial: len(typemap.Info(info.Key).EnumValues) > 0}
			}
		}
	}
	return t
}

func zodNumericKind(kind string) bool {
	switch kind {
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "float32", "float64":
		return true
	default:
		return false
	}
}

// EmitPlan holds the topological order and cycle information for Zod emission.
type EmitPlan struct {
	// Order lists the type names in dependency order, leaves first.
	Order []string
	// Cycles maps a type to the referenced types whose schemas are not yet
	// initialized when its own is built; those references use z.lazy.
	Cycles map[string]map[string]bool
}

// transitiveReachable finds all types reachable from the given root set.
func transitiveReachable(roots map[string]bool, defs map[string]typemap.TypeDef) map[string]bool {
	reachable := make(map[string]bool)
	var visit func(name string)
	visit = func(name string) {
		if reachable[name] {
			return
		}
		reachable[name] = true
		def, ok := defs[name]
		if !ok {
			return
		}
		for _, ref := range definitionRefs(def, defs) {
			visit(ref)
		}
	}
	for name := range roots {
		visit(name)
	}
	return reachable
}

// topologicalSort orders the reachable types leaves first and reports which
// references close a cycle.
func topologicalSort(reachable map[string]bool, defs map[string]typemap.TypeDef) EmitPlan {
	deps := make(map[string][]string)
	for name := range reachable {
		def, ok := defs[name]
		if !ok {
			continue
		}
		for _, ref := range definitionRefs(def, defs) {
			if reachable[ref] && ref != name {
				deps[name] = append(deps[name], ref)
			}
		}
	}

	type color int
	const (
		white color = iota
		gray
		black
	)
	colors := make(map[string]color)
	var order []string

	var dfs func(name string)
	dfs = func(name string) {
		if colors[name] == black {
			return
		}
		if colors[name] == gray {
			return
		}
		colors[name] = gray
		for _, dep := range deps[name] {
			if colors[dep] != gray {
				dfs(dep)
			}
		}
		colors[name] = black
		order = append(order, name)
	}

	names := slices.Sorted(maps.Keys(reachable))

	for _, name := range names {
		dfs(name)
	}

	// A schema at or after position i is not yet initialized when schema i is
	// built; j == i is a self-reference.
	position := make(map[string]int, len(order))
	for i, name := range order {
		position[name] = i
	}
	cycles := make(map[string]map[string]bool)
	for i, name := range order {
		for _, ref := range definitionRefs(defs[name], defs) {
			if j, ok := position[ref]; ok && j >= i {
				if cycles[name] == nil {
					cycles[name] = make(map[string]bool)
				}
				cycles[name][ref] = true
			}
		}
	}
	return EmitPlan{Order: order, Cycles: cycles}
}
