package codegen

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/typemap"
)

// ProcEntry is a procedure with pre-converted TypeScript type strings.
type ProcEntry struct {
	Path          string
	ProcType      string
	Input, Output typemap.Type
	InputTS       string
	// InputZod names the input's concrete schema, which differs from InputTS
	// when distinct Go types map to the same TypeScript type.
	InputZod string
	OutputTS string
	// OutputZod names the output's concrete Go type where generic arguments
	// erase information from OutputTS.
	OutputZod string
}

// GenerateResult holds the converted procedures and type definitions of a
// generation pass.
type GenerateResult struct {
	Procs []ProcEntry
	Defs  []typemap.TypeDef
	// Roots names the definitions of the exported types analysis collected.
	// Pass it as [ZodOptions.Roots] to give them schemas.
	Roots []string
	// Skipped lists the exported types missing from Roots, and why.
	Skipped []SkippedType
}

// SkippedType is an exported type that gets no schema.
type SkippedType struct {
	Name   string
	Reason string
	// Declared reports whether the TypeScript output still declares the type.
	Declared bool
}

// Prepare converts static analysis results into codegen entries: procedures
// with TypeScript type strings and the type definitions they and the exported
// types reference. It performs no I/O; pass the result to [WriteAppRouter],
// [WriteTypes], [WriteZodSchemas], or [WriteEnums]. validation is the compiled
// Zod configuration, or nil.
func Prepare(result *analysis.Result, metas map[string]typemap.TypeMeta, validation *typemap.ValidationProgram) *GenerateResult {
	mapper := typemap.NewMapper(metas)
	mapper.SetValidation(validation)

	var procs []ProcEntry
	for _, p := range result.Procedures {
		var input, output typemap.Type
		input = typemap.Prim{Name: "void"}
		inputTS, inputZod := "void", "void"
		if p.InputType != nil {
			input = mapper.Tree(p.InputType)
			inputTS = mapper.Convert(p.InputType)
			inputZod = mapper.ConvertZod(p.InputType)
		}
		var outputTS, outputZod string
		if p.Type == "subscription" {
			output = mapper.SubscriptionOutputTree(p.OutputType)
			outputTS = mapper.ConvertSubscriptionOutput(p.OutputType)
			outputZod = mapper.ConvertSubscriptionOutputZod(p.OutputType)
		} else {
			output = mapper.Tree(p.OutputType)
			outputTS = mapper.Convert(p.OutputType)
			outputZod = mapper.ConvertZod(p.OutputType)
		}
		if outputZod == outputTS {
			outputZod = ""
		}

		procs = append(procs, ProcEntry{
			Path:     p.Path,
			ProcType: p.Type,
			Input:    input, Output: output, InputTS: inputTS,
			InputZod:  inputZod,
			OutputTS:  outputTS,
			OutputZod: outputZod,
		})
	}

	// Exported types convert after the procedures, so the definitions a
	// procedure reaches keep their order and names.
	exported := make([]string, len(result.ExportedTypes))
	for i, root := range result.ExportedTypes {
		exported[i] = mapper.Convert(root.Type)
	}

	// Display names depend on every converted name, so Resolve runs after the
	// last Convert.
	for i := range procs {
		procs[i].InputTS = mapper.Resolve(procs[i].InputTS)
		procs[i].InputZod = mapper.Resolve(procs[i].InputZod)
		procs[i].OutputTS = mapper.Resolve(procs[i].OutputTS)
		procs[i].OutputZod = mapper.Resolve(procs[i].OutputZod)
	}

	gen := &GenerateResult{Procs: procs, Defs: mapper.Defs()}
	declared := make(map[string]typemap.TypeDef, len(gen.Defs))
	for _, def := range gen.Defs {
		declared[def.Name] = def
	}
	// Roots are kept by declaration: two packages may export the same name,
	// and each gets the name the TypeScript output disambiguated it to.
	for i, root := range result.ExportedTypes {
		def, ok := declared[mapper.Resolve(exported[i])]
		switch {
		case !ok:
			gen.Skipped = append(gen.Skipped, SkippedType{Name: root.Name, Reason: "no TypeScript declaration"})
		case slices.Contains(usedTypeParameters(def), true), schemaUsesTypeParameter(def):
			gen.Skipped = append(gen.Skipped, SkippedType{Name: root.Name, Reason: "generic declaration; its instantiations get schemas", Declared: true})
		default:
			gen.Roots = append(gen.Roots, def.Name)
		}
	}
	return gen
}

// Generate writes the TypeScript AppRouter definition to w using static analysis results.
func Generate(w io.Writer, result *analysis.Result, metas map[string]typemap.TypeMeta, validation *typemap.ValidationProgram) (*GenerateResult, error) {
	gen := Prepare(result, metas, validation)
	if err := WriteAppRouter(w, gen.Procs, gen.Defs); err != nil {
		return nil, err
	}
	return gen, nil
}

// WriteAppRouter writes the complete TypeScript AppRouter file given
// pre-converted procedure entries and interface definitions.
func WriteAppRouter(w io.Writer, procs []ProcEntry, defs []typemap.TypeDef) error {
	procs, defs = publicGoArrayTypes(procs, defs)
	if err := uniqueDefinitionNames(defs); err != nil {
		return err
	}
	ew := newErrWriter(w)

	ew.println("// Code generated by trpcgo. DO NOT EDIT.")
	ew.println("")

	usedTypes := map[string]bool{}
	for _, p := range procs {
		usedTypes[p.ProcType] = true
	}

	imports := []string{"TRPCRouterDef", "TRPCRouterCaller"}
	if usedTypes["query"] {
		imports = append(imports, "TRPCQueryProcedure")
	}
	if usedTypes["mutation"] {
		imports = append(imports, "TRPCMutationProcedure")
	}
	if usedTypes["subscription"] {
		imports = append(imports, "TRPCSubscriptionProcedure")
	}
	if len(procs) > 0 {
		imports = append(imports, "inferRouterInputs", "inferRouterOutputs")
	}
	slices.Sort(imports)

	ew.println("import type {")
	for _, name := range imports {
		ew.printf("  %s,\n", name)
	}
	ew.println("} from '@trpc/server';")
	ew.println("")

	for _, def := range defs {
		writeTypeDef(ew, def)
	}

	if usedTypes["query"] {
		ew.println(`type $Query<TInput, TOutput> = TRPCQueryProcedure<{ input: TInput; output: TOutput; meta: object }>;`)
	}
	if usedTypes["mutation"] {
		ew.println(`type $Mutation<TInput, TOutput> = TRPCMutationProcedure<{ input: TInput; output: TOutput; meta: object }>;`)
	}
	if usedTypes["subscription"] {
		ew.println(`type $Subscription<TInput, TOutput> = TRPCSubscriptionProcedure<{ input: TInput; output: TOutput; meta: object }>;`)
	}
	if len(procs) > 0 {
		ew.println("")
	}

	tree := buildProcTree(procs, func(p ProcEntry) procLeaf {
		return procLeaf{procType: p.ProcType, inputTS: p.InputTS, outputTS: p.OutputTS}
	})

	ew.print("type AppRouterRecord = ")
	writeTreeNodes(ew, tree, 0, func(l procLeaf) string {
		helper := "$Query"
		switch l.procType {
		case "mutation":
			helper = "$Mutation"
		case "subscription":
			helper = "$Subscription"
		}
		return fmt.Sprintf("%s<%s, %s>", helper, l.inputTS, l.outputTS)
	})
	ew.println(";")
	ew.println("")

	ew.print(`type $ErrorShape = { code: number; message: string; data: { code: string; httpStatus: number; path?: string } };
type $RootTypes = { ctx: object; meta: object; errorShape: $ErrorShape; transformer: false };

export type AppRouter = {
  _def: TRPCRouterDef<$RootTypes, AppRouterRecord>;
  createCaller: TRPCRouterCaller<$RootTypes, AppRouterRecord>;
};
`)
	ew.println("")

	if len(procs) > 0 {
		ew.println("export type RouterInputs = inferRouterInputs<AppRouter>;")
		ew.println("")
		ew.println("export type RouterOutputs = inferRouterOutputs<AppRouter>;")
	}

	return ew.err
}

// WriteTypes writes the type definitions alone, for types that describe no
// router: the file declares no AppRouter and does not import @trpc/server.
func WriteTypes(w io.Writer, defs []typemap.TypeDef) error {
	_, defs = publicGoArrayTypes(nil, defs)
	if err := uniqueDefinitionNames(defs); err != nil {
		return err
	}
	ew := newErrWriter(w)
	ew.println("// Code generated by trpcgo. DO NOT EDIT.")
	for _, def := range defs {
		ew.println("")
		writeTypeDeclaration(ew, def)
	}
	return ew.err
}

func writeTypeDef(ew *errWriter, def typemap.TypeDef) {
	writeTypeDeclaration(ew, def)
	ew.println("")
}

func writeTypeDeclaration(ew *errWriter, def typemap.TypeDef) {
	writeJSDoc(ew, def.Comment, "")
	keyword := "type"
	if def.Kind == typemap.TypeDefInterface {
		keyword = "interface"
	}
	body := declarationBody(def)
	ew.printf("export %s %s%s%s", keyword, def.Name, typeParameters(def), body)
}

// blockCommentText returns s for the inside of a block comment, where "*/"
// would close the comment and run the rest of s as code.
func blockCommentText(s string) string {
	return strings.ReplaceAll(s, "*/", "* /")
}

func writeJSDoc(ew *errWriter, comment, indent string) {
	if comment == "" {
		return
	}
	comment = blockCommentText(comment)
	if !strings.Contains(comment, "\n") {
		ew.printf("%s/** %s */\n", indent, comment)
		return
	}
	ew.printf("%s/**\n", indent)
	for line := range strings.SplitSeq(comment, "\n") {
		if line == "" {
			ew.printf("%s *\n", indent)
		} else {
			ew.printf("%s * %s\n", indent, line)
		}
	}
	ew.printf("%s */\n", indent)
}

// declarationBody renders what follows a declaration's name and type
// parameters.
func declarationBody(def typemap.TypeDef) string {
	switch def.Kind {
	case typemap.TypeDefInterface:
		var b strings.Builder
		if len(def.Extends) > 0 {
			b.WriteString(" extends " + strings.Join(def.Extends, ", "))
		}
		b.WriteString(" {\n")
		fields := newErrWriter(&b)
		for _, f := range def.Fields {
			writeJSDoc(fields, f.Comment, "  ")
			fields.printf("  %s;\n", typemap.PropertyDeclaration(f))
		}
		b.WriteString("}\n")
		return b.String()
	case typemap.TypeDefUnion:
		// The open member keeps the constants as autocomplete suggestions while
		// admitting every value Go allows; validate:"oneof=..." closes the set.
		underlying := enumUnderlyingField(def).Type
		open := underlying
		// A number intersection cannot serve as a numeric Record index
		// signature, so only string is intersected with {}.
		if underlying == "string" {
			open = "(string & {})"
		}
		members := append(append([]string(nil), def.UnionMembers...), open)
		return " = " + strings.Join(members, " | ") + ";\n"
	default:
		return " = " + directRecordType(def.AliasOf) + ";\n"
	}
}

// typeParameters renders a generic declaration's parameter list, bounding each
// parameter as its Go constraint requires. A parameter the declaration never
// uses, as in a generic type over a basic type, takes a leading underscore,
// which exempts it from TypeScript's noUnusedLocals and noUnusedParameters.
func typeParameters(def typemap.TypeDef) string {
	if len(def.TypeParams) == 0 {
		return ""
	}
	used := usedTypeParameters(def)
	taken := make(map[string]bool, len(def.TypeParams))
	for _, name := range def.TypeParams {
		taken[name] = true
	}
	params := make([]string, len(def.TypeParams))
	for i, name := range def.TypeParams {
		if !used[i] {
			for taken[name] {
				name = "_" + name
			}
			taken[name] = true
		}
		params[i] = name
		if i < len(def.TypeParamBounds) && def.TypeParamBounds[i] != "" {
			params[i] += " extends " + def.TypeParamBounds[i]
		}
	}
	return "<" + strings.Join(params, ", ") + ">"
}

// usedTypeParameters reports which of def's type parameters its declaration
// refers to: in the type of a field, in what it extends or stands for, or in
// a parameter's constraint. A property may have a parameter's name without
// using it, at any depth of a field's type.
func usedTypeParameters(def typemap.TypeDef) []bool {
	identifiers := make(map[string]bool)
	scan := func(ts string) { maps.Copy(identifiers, typemap.TypeScriptTypeReferences(ts)) }
	switch def.Kind {
	case typemap.TypeDefInterface:
		for _, base := range def.Extends {
			scan(base)
		}
		for _, f := range def.Fields {
			scan(f.Type)
		}
	case typemap.TypeDefUnion:
		// Its members are literals.
	default:
		scan(def.AliasOf)
	}
	for _, bound := range def.TypeParamBounds {
		scan(bound)
	}
	used := make([]bool, len(def.TypeParams))
	for i, name := range def.TypeParams {
		used[i] = identifiers[name]
	}
	return used
}

// schemaUsesTypeParameter reports whether the schema of def refers to one of
// its type parameters. A tstype tag replaces a field's type in the
// declaration and not in the schema, which still needs the parameter, at any
// depth: the schema of an anonymous struct is built from its own fields.
// Naming a parameter the schema does not use only withholds a schema, while
// missing one writes a schema that does not compile, so everything the schema
// could be built from is read.
func schemaUsesTypeParameter(def typemap.TypeDef) bool {
	identifiers := make(map[string]bool)
	scan := func(ts string) { maps.Copy(identifiers, typemap.TypeScriptTypeReferences(ts)) }
	var definition func(typemap.TypeDef)
	element := func(e *typemap.ElementType) {
		for ; e != nil; e = e.Element {
			scan(e.Type)
			if e.Inline != nil {
				definition(*e.Inline)
			}
			for key := e.Key; key != nil; key = key.Element {
				scan(key.Type)
			}
		}
	}
	definition = func(def typemap.TypeDef) {
		for _, f := range def.Fields {
			if f.ZodOmit {
				continue
			}
			scan(zodFieldType(f))
			if f.Inline != nil {
				definition(*f.Inline)
			}
			element(f.Element)
			element(f.Key)
		}
		for _, base := range def.ZodExtends {
			scan(base)
		}
		if def.Underlying != nil {
			scan(zodFieldType(*def.Underlying))
			if def.Underlying.Inline != nil {
				definition(*def.Underlying.Inline)
			}
			element(def.Underlying.Element)
			element(def.Underlying.Key)
		}
	}
	definition(def)
	return slices.ContainsFunc(def.TypeParams, func(name string) bool { return identifiers[name] })
}

type procLeaf struct {
	procType string
	inputTS  string
	outputTS string
}

type treeNode[L any] struct {
	children map[string]*treeNode[L]
	isLeaf   bool
	leaf     L
}

// buildProcTree nests procs by the dot-separated segments of their paths.
func buildProcTree[L any](procs []ProcEntry, leafFn func(ProcEntry) L) *treeNode[L] {
	root := &treeNode[L]{children: make(map[string]*treeNode[L])}
	for _, p := range procs {
		node := root
		for part := range strings.SplitSeq(p.Path, ".") {
			child, ok := node.children[part]
			if !ok {
				child = &treeNode[L]{children: make(map[string]*treeNode[L])}
				node.children[part] = child
			}
			node = child
		}
		node.isLeaf = true
		node.leaf = leafFn(p)
	}
	return root
}

// writeTreeNodes writes node as a TypeScript object type.
func writeTreeNodes[L any](ew *errWriter, node *treeNode[L], indent int, renderLeaf func(L) string) {
	keys := slices.Sorted(maps.Keys(node.children))

	prefix := strings.Repeat("  ", indent)
	ew.println("{")
	for _, key := range keys {
		child := node.children[key]
		qk := typemap.QuotePropName(key)
		switch {
		case child.isLeaf && len(child.children) > 0:
			ew.printf("%s  %s: %s & ", prefix, qk, renderLeaf(child.leaf))
			writeTreeNodes(ew, child, indent+1, renderLeaf)
			ew.println(";")
		case child.isLeaf:
			ew.printf("%s  %s: %s;\n", prefix, qk, renderLeaf(child.leaf))
		default:
			ew.printf("%s  %s: ", prefix, qk)
			writeTreeNodes(ew, child, indent+1, renderLeaf)
			ew.println(";")
		}
	}
	ew.printf("%s}", prefix)
}

// uniqueDefinitionNames rejects two definitions that would share a generated
// TypeScript name. TypeScript would merge the interfaces and the schema writer
// would keep only one of them.
func uniqueDefinitionNames(defs []typemap.TypeDef) error {
	seen := make(map[string]string, len(defs))
	for _, def := range defs {
		if other, ok := seen[def.Name]; ok {
			return fmt.Errorf("type name %s is generated for both %s and %s", def.Name, cmp.Or(other, "an earlier definition"), cmp.Or(def.ID, "a later definition"))
		}
		seen[def.Name] = def.ID
	}
	return nil
}

// publicGoArrayTypes admits null wherever Go fixed-array decoding materializes
// a nil zero element, including inside nested structs, so parsed Zod data can
// be passed to a typed tRPC client. Named structs keep their declaration; only
// array positions refer to the $GoArray variants.
func publicGoArrayTypes(procs []ProcEntry, defs []typemap.TypeDef) ([]ProcEntry, []typemap.TypeDef) {
	byName := make(map[string]typemap.TypeDef)
	for _, def := range defs {
		byName[def.Name] = def
		for _, instance := range def.Specializations {
			byName[instance.Name] = instance
		}
	}
	all := make(map[string]bool, len(byName))
	for name := range byName {
		all[name] = true
	}
	if !zodNeedsFixedArrays(byName, all) {
		return procs, defs
	}
	// Public TS arguments alone cannot distinguish Box[int] from Box[*int], so
	// generic instances are planned from the graph the schemas use.
	concrete := make(map[string]bool)
	for name, def := range byName {
		if def.InstanceOf != "" {
			concrete[name] = zodNeedsFixedArrays(byName, transitiveReachable(map[string]bool{name: true}, byName))
		}
	}
	// An instantiated generic alias hides its right-hand side from the walk
	// below, so it is written out wherever that side needs a variant.
	expansions := make(map[string]string)
	for _, def := range defs {
		maps.Copy(expansions, def.Expansions)
	}
	variants := make(map[string]typemap.TypeDef)
	var fieldType func(typemap.Field, bool) string
	var definition func(typemap.TypeDef, bool) typemap.TypeDef
	variant := func(name string, context bool) string {
		prefix := "$GoType"
		if context {
			prefix = "$GoArray"
		}
		key := prefix + name
		if _, ok := variants[key]; ok {
			return key
		}
		d := byName[name]
		d.Name = key
		variants[key] = d // registered first so recursive types terminate
		variants[key] = definition(d, context)
		return key
	}
	definition = func(def typemap.TypeDef, context bool) typemap.TypeDef {
		def = typemap.ResolveTypeDef(def, nil)
		for i := range def.Fields {
			def.Fields[i].Type = fieldType(def.Fields[i], context)
		}
		if def.Underlying != nil {
			// Underlying names the type by its schema, which for a generic
			// instantiation is not the name the public type has.
			underlying := *def.Underlying
			underlying.ZodType, underlying.Type = underlying.Type, def.AliasOf
			def.AliasOf = fieldType(underlying, context)
		}
		for i, base := range def.Extends {
			metadata := base
			if i < len(def.ZodExtends) {
				metadata = def.ZodExtends[i]
			}
			partial := strings.HasPrefix(base, "Partial<") && strings.HasSuffix(base, ">")
			if partial {
				base = base[len("Partial<") : len(base)-1]
				metadata = strings.TrimSuffix(strings.TrimPrefix(metadata, "Partial<"), ">")
			}
			base = fieldType(typemap.Field{Type: base, ZodType: metadata}, context)
			if partial {
				base = "Partial<" + base + ">"
			}
			def.Extends[i] = base
		}
		return def
	}
	fieldType = func(field typemap.Field, context bool) string {
		ts := field.Type
		if field.TypeOverride {
			return ts
		}
		if field.Inline != nil {
			d := definition(*field.Inline, context)
			ts = typemap.InlineObjectType(d.Fields)
		} else if element, ok := strings.CutSuffix(ts, "[]"); ok {
			child := publicArrayElement(unwrapZodParentheses(element), field.Element)
			element = fieldType(child, context || field.ArrayLen != nil)
			if len(splitTopLevel(element, '|')) > 1 {
				element = "(" + element + ")"
			}
			ts = element + "[]"
		} else if key, value, ok := zodRecordTypes(ts); ok {
			partial := strings.HasPrefix(ts, "Partial<")
			value = fieldType(publicArrayElement(value, field.Element), context)
			ts = "Record<" + key + ", " + value + ">"
			if partial {
				ts = "Partial<" + ts + ">"
			}
		} else {
			if expansion, ok := expansions[ts]; ok {
				expanded := field
				expanded.Type = expansion
				// The alias is kept unless writing it out changes more than
				// the trailing null, which is added below either way.
				if written := fieldType(expanded, context); strings.TrimSuffix(written, " | null") != expansion {
					return written
				}
			}
			metadata := zodFieldType(field)
			name := metadata
			if _, ok := byName[name]; !ok {
				name = stripGenericArgs(ts)
			}
			if def, ok := byName[name]; ok && def.Kind != typemap.TypeDefUnion {
				if context {
					ts = variant(name, true)
					if def.InstanceOf == "" && len(def.TypeParams) > 0 {
						if index := strings.IndexByte(field.Type, '<'); index >= 0 {
							ts += field.Type[index:]
						}
					}
				} else if concrete[name] {
					ts = variant(name, false)
				}
			}
		}
		if context && ts != "unknown" && goArrayNilEligible(field) {
			ts += " | null"
		}
		return ts
	}
	out := make([]typemap.TypeDef, 0, len(defs))
	for _, def := range defs {
		out = append(out, definition(def, false))
	}
	procs = slices.Clone(procs)
	var procedureType func(string, string) string
	procedureType = func(public, metadata string) string {
		if concrete[metadata] {
			return variant(metadata, false)
		}
		if expansion, ok := expansions[public]; ok {
			if written := procedureType(expansion, metadata); written != expansion {
				return written
			}
			return public
		}
		if publicElement, ok := strings.CutSuffix(public, "[]"); ok {
			if metadataElement, ok := strings.CutSuffix(metadata, "[]"); ok {
				return procedureType(unwrapZodParentheses(publicElement), unwrapZodParentheses(metadataElement)) + "[]"
			}
		}
		if key, value, ok := zodRecordTypes(public); ok {
			if _, metadataValue, ok := zodRecordTypes(metadata); ok {
				result := "Record<" + key + ", " + procedureType(value, metadataValue) + ">"
				if strings.HasPrefix(public, "Partial<") {
					result = "Partial<" + result + ">"
				}
				return result
			}
		}
		if fields, ok := inlineTypeFields(public); ok {
			if metadataFields, ok := inlineTypeFields(metadata); ok {
				for i := range fields {
					for _, other := range metadataFields {
						if fields[i].Name == other.Name {
							fields[i].Type = procedureType(fields[i].Type, other.Type)
						}
					}
				}
				return typemap.InlineObjectType(fields)
			}
		}
		return public
	}
	for i := range procs {
		procs[i].InputTS = procedureType(procs[i].InputTS, procs[i].InputZod)
		procs[i].OutputTS = procedureType(procs[i].OutputTS, procs[i].OutputZod)
	}
	for _, name := range slices.Sorted(maps.Keys(variants)) {
		out = append(out, variants[name])
	}
	return procs, out
}

func publicArrayElement(ts string, element *typemap.ElementType) typemap.Field {
	field := zodElementField(ts, element)
	field.ZodType, field.Type = field.Type, ts
	return field
}
