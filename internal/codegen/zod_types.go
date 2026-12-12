package codegen

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
)

// scalarName returns a primitive or a declaration name for the zero-value helpers.
func scalarName(t typemap.Type) string {
	if p, ok := typemap.Schema(t).(typemap.Prim); ok {
		return p.Name
	}
	return schemaName(t)
}

func schemaName(t typemap.Type) string {
	if ref, ok := typemap.Schema(t).(typemap.Ref); ok {
		return ref.DisplayName()
	}
	return ""
}

// schemaFieldType follows the value the field's schema emits. An alias for
// an anonymous struct can have a schema of its own as a procedure input,
// but a field writes out the struct in the surrounding validation and array
// context. Its dependencies and lazy type must follow those same fields.
func schemaFieldType(t typemap.Type) typemap.Type {
	t = typemap.Schema(t)
	if ref, ok := t.(typemap.Ref); ok {
		if inline := typemap.Info(ref).Inline; inline != nil {
			return typemap.Object{Fields: inline.Fields, Refinements: inline.Refinements}
		}
	}
	return t
}

func schemaRefs(t typemap.Type) []string {
	var refs []string
	visitType(t, schemaView, func(node typemap.Type) {
		if r, ok := node.(typemap.Ref); ok {
			refs = append(refs, r.DisplayName())
		}
	})
	return refs
}

func definitionRefs(def typemap.TypeDef) []string {
	var refs []string
	visitDeclaration(def, schemaView, func(node typemap.Type) {
		if r, ok := node.(typemap.Ref); ok {
			refs = append(refs, r.DisplayName())
		}
	})
	return refs
}

// zodPassthrough holds the public declarations needed by zod_omit. Like
// the client, the schema can need a concrete specialization (for example
// []T at T = byte) or a variant that admits nil values inside a fixed
// array. Neither the omitted fields nor their dependencies need validation.
type zodPassthrough struct {
	arrays *goArrayPlan
	types  map[string]typemap.TypeDef
}

func (p zodPassthrough) has(name string) bool {
	_, ok := p.types[name]
	return ok
}

func (p zodPassthrough) fieldType(f typemap.Field, context bool) typemap.Type {
	if p.arrays == nil {
		return f.Tree
	}
	t, _ := p.arrays.fieldType(f.Tree, context)
	return t
}

// references collects the public types a declaration needs, including
// names in tstype tags that are free in its scope.
func (p zodPassthrough) references(params []string) func(typemap.Type) {
	return func(node typemap.Type) {
		switch n := node.(type) {
		case typemap.Ref:
			p.include(n.DisplayName())
		case typemap.Opaque:
			for name := range typemap.TypeScriptTypeReferences(n.Source) {
				if !slices.Contains(params, name) {
					p.include(name)
				}
			}
		}
	}
}

func (p zodPassthrough) include(name string) {
	if p.has(name) {
		return
	}
	d, planned := p.arrays.variants[name]
	if !planned {
		def, ok := p.arrays.byName[name]
		if !ok {
			return
		}
		d = p.arrays.definition(def, false)
	}
	p.types[name] = d // Register before following recursive references.
	visitDeclaration(d, publicView, p.references(d.TypeParams))
}

// A type can be both a schema dependency and the public type of a
// zod_omit field. Only the schema shape replaces tstype overrides and
// adjusts optionality for validation.
const zodShapePrefix = "$goShape$"

func schemaShapeName(name string, passthrough zodPassthrough) string {
	if passthrough.has(name) {
		return zodShapePrefix + name
	}
	return name
}

// writeZodShapeTypes declares the types the schemas are annotated with. defs
// holds the flattened schema definitions. Omitted fields keep their public
// declarations, including their bases.
func writeZodShapeTypes(m *zodModule, plan EmitPlan, defs map[string]typemap.TypeDef, variants zodVariants) {
	roots := make(map[string]bool)
	for name := range plan.Cycles {
		roots[name] = true
	}
	for name := range variants.contexts {
		roots[name] = true
	}
	for name := range variants.unvalidated {
		roots[name] = true
	}
	reachable := transitiveReachable(roots, defs)
	shapeName := func(name string) (string, bool) {
		if _, ok := defs[name]; ok || variants.passthrough.has(name) {
			return "$" + name, true
		}
		if original, ok := strings.CutPrefix(name, zodShapePrefix); ok && variants.passthrough.has(original) {
			return "$" + name, true
		}
		for _, prefix := range []string{zodArrayWirePrefix, zodArrayPrefix} {
			if original, ok := strings.CutPrefix(name, prefix); ok && variants.contexts[original] {
				return "$" + name, true
			}
		}
		if original, ok := strings.CutPrefix(name, zodUnvalidatedPrefix); ok && variants.unvalidated[original] {
			return "$" + name, true
		}
		return "", false
	}
	// Types referenced only by zod_omit fields have no schema, so they follow
	// the schemas in name order.
	names := slices.Clone(plan.Order)
	scheduled := make(map[string]bool, len(names))
	for _, name := range names {
		scheduled[name] = true
	}
	public := variants.passthrough.types
	for _, name := range slices.Sorted(maps.Keys(public)) {
		if !scheduled[name] {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if d, ok := public[name]; ok {
			writePublicShape(m, d, public, shapeName)
		}
		def, ok := defs[name]
		if !ok || !reachable[name] {
			continue
		}
		typeNames := zodTypeNames{declared: shapeName, typeParams: def.TypeParams}
		modes := []shapeVariant{{}}
		if variants.contexts[name] {
			modes = append(modes, shapeVariant{context: true, prefix: zodArrayPrefix}, shapeVariant{context: true, wireOnly: true, prefix: zodArrayWirePrefix})
		}
		if variants.unvalidated[name] {
			modes = append(modes, shapeVariant{wireOnly: true, prefix: zodUnvalidatedPrefix})
		}
		for _, mode := range modes {
			context, wireOnly := mode.context, mode.wireOnly
			var shape string
			printer := typeNames.printer()
			switch def.Kind {
			case typemap.TypeDefInterface:
				shape = printer.Print(shapeFields(def.Fields, context, wireOnly, variants))
			case typemap.TypeDefAlias, typemap.TypeDefUnion:
				t := def.Alias
				if def.Underlying != nil {
					scope, _ := typemap.FieldValidationScope(*def.Underlying)
					if variants.collections[name] && !context && !wireOnly {
						scope = zodRootScope(def.Underlying.Go().Element)
					}
					t = zodArrayScopedShape(*def.Underlying, scope, context, wireOnly, variants)
				}
				if t == nil {
					shape = strings.Join(def.UnionMembers, " | ")
				} else {
					shape = printer.Alias(t)
				}
			}
			m.add(fmt.Sprintf("type $%s = %s;", schemaShapeName(mode.prefix+name, variants.passthrough), shape))
		}
	}
}

// zodTypeNames names the types a Zod module prints. declared returns the
// module's own declaration of a generated type. A tstype tag can also name a
// type parameter of the generic declaration it was written in: bound lists
// the parameters the declaration being printed declares, and typeParams
// those of a generic declaration the module only has an instance of.
type zodTypeNames struct {
	declared   func(name string) (string, bool)
	bound      []string
	typeParams []string
}

// override names the types in ts, the type a tstype tag supplies. It can be
// any TypeScript, so it is kept as written apart from the names of generated
// types. A type parameter shadows a generated type of the same name, as it
// does in TypeScript: a bound one stays, and one no declaration binds becomes
// unknown.
func (n zodTypeNames) override(ts string) string {
	return typemap.RenameTypeScriptTypeReferences(ts, func(name string) string {
		if slices.Contains(n.bound, name) {
			return name
		}
		if slices.Contains(n.typeParams, name) {
			return "unknown"
		}
		if declared, ok := n.declared(name); ok {
			return declared
		}
		return name
	})
}

func (n zodTypeNames) printer() typemap.Printer {
	return typemap.Printer{
		Name: func(r typemap.Ref) string {
			name := r.DisplayName()
			if generated, ok := n.declared(name); ok {
				return generated
			}
			return name
		},
		Override: n.override,
	}
}

// writePublicShape keeps the inheritance of an omitted field's public
// declaration. TypeScript binds each base's parameters to its arguments,
// including in tstype tags, in the scope that declares them.
func writePublicShape(m *zodModule, d typemap.TypeDef, public map[string]typemap.TypeDef, declared func(string) (string, bool)) {
	if len(d.Bases) > 0 {
		d = extendableShape(d, public)
	}
	p := zodTypeNames{declared: declared, bound: d.TypeParams}.printer()
	name := "$" + d.Name + typeParameters(d)
	var body string
	switch d.Kind {
	case typemap.TypeDefAlias:
		body = p.Alias(d.Alias)
	case typemap.TypeDefUnion:
		body = typemap.Print(enumUnderlyingField(d).Tree)
	default:
		// An empty interface puts no restrictions on a type that extends
		// it. An empty object type's Record<string, never> would forbid
		// the derived type's own fields.
		body = "{}"
		if len(d.Fields) > 0 {
			body = p.Print(typemap.Object{Fields: d.Fields})
		}
		if len(d.Bases) > 0 {
			// A Go struct may embed Base[*Self]. TypeScript allows that
			// self-reference in an interface's bases.
			bases := make([]string, len(d.Bases))
			for i, base := range d.Bases {
				bases[i] = p.Print(base)
			}
			m.add(fmt.Sprintf("interface %s extends %s %s", name, strings.Join(bases, ", "), body))
			return
		}
	}
	m.add(fmt.Sprintf("type %s = %s;", name, body))
}

// extendableShape follows expandZodInheritance for a base that maps to a
// scalar such as time.Time. The type embedding it degrades to unknown, and
// a type embedding that one inherits no fields from it.
func extendableShape(d typemap.TypeDef, public map[string]typemap.TypeDef) typemap.TypeDef {
	structBase := func(ext typemap.Extend) (typemap.TypeDef, bool) {
		ref, named := ext.Base.(typemap.Ref)
		base, ok := public[ref.DisplayName()]
		return base, named && ok && base.Kind == typemap.TypeDefInterface
	}
	nonStruct := func(ext typemap.Extend) bool {
		_, ok := structBase(ext)
		return !ok
	}
	var bases []typemap.Extend
	for _, ext := range d.Bases {
		base, ok := structBase(ext)
		if !ok {
			d.Kind, d.Alias = typemap.TypeDefAlias, typemap.Prim{Name: "unknown"}
			d.Fields, d.Bases = nil, nil
			return d
		}
		if !slices.ContainsFunc(base.Bases, nonStruct) {
			bases = append(bases, ext)
		}
	}
	d.Bases = bases
	return d
}

// shapeVariant selects which private schema variant a shape type describes.
type shapeVariant struct {
	context  bool
	wireOnly bool
	prefix   string
}

// zodVariants names the private schema variants a module emits beside each
// public schema. Types in contexts get fixed-array variants; types in
// unvalidated get a variant that checks the JSON wire shape but applies no
// validation rule, because validator never reaches those values. Collections
// are the named collections whose public schema validates their structs, and
// passthrough types are declared for zod_omit fields without any schema.
type zodVariants struct {
	contexts    map[string]bool
	unvalidated map[string]bool
	collections map[string]bool
	passthrough zodPassthrough
}

// zodRootCollections finds the named slices, arrays and maps whose elements
// reach a struct. Their exported schemas validate those structs, as
// StructValidator does for a collection input, while a field without dive
// never enters them.
func zodRootCollections(defs map[string]typemap.TypeDef, reachable map[string]bool) map[string]bool {
	collections := make(map[string]bool)
	var reachesStruct func(typemap.Field, map[string]bool) bool
	reachesStruct = func(field typemap.Field, visiting map[string]bool) bool {
		if field.Go().Inline != nil {
			return true
		}
		ts := schemaName(field.Tree)
		if def, ok := defs[ts]; ok {
			if def.Kind == typemap.TypeDefInterface {
				return true
			}
			if def.Kind != typemap.TypeDefAlias || def.Underlying == nil || visiting[ts] {
				return false
			}
			visiting[ts] = true
			field = *def.Underlying
		}
		return field.Go().Element != nil && reachesStruct(typemap.Field{Tree: field.Go().Element}, visiting)
	}
	for name := range reachable {
		def := defs[name]
		if def.Kind == typemap.TypeDefAlias && def.Underlying != nil && def.Underlying.Go().Element != nil &&
			reachesStruct(typemap.Field{Tree: def.Underlying.Go().Element}, map[string]bool{name: true}) {
			collections[name] = true
		}
	}
	return collections
}

// zodRootScope dives into every element level below a collection input, the
// values StructValidator walks. Map keys are never validated.
func zodRootScope(element typemap.Type) typemap.ValidationScope {
	if element == nil {
		return typemap.ValidationScope{}
	}
	inner := zodRootScope(typemap.Info(element).Element)
	return typemap.ValidationScope{Element: &inner}
}

// zodUnvalidatedTypes finds the named types validator never validates: the
// struct elements of a slice or map that no dive reaches, the struct behind a
// structonly or nostructlevel field, and every type reachable from those.
// Fixed-array elements without dive already use the array-context wire variant.
// A root collection referenced without dive also needs a rule-free variant,
// because its exported schema validates its structs.
func zodUnvalidatedTypes(defs map[string]typemap.TypeDef, reachable, collections map[string]bool) map[string]bool {
	unvalidated := make(map[string]bool)
	var visitDefinition func(typemap.TypeDef, bool)
	var visitField func(typemap.Field, typemap.ValidationScope, bool)
	visitDefinition = func(def typemap.TypeDef, skip bool) {
		for _, field := range def.Fields {
			if field.ZodOmit {
				continue
			}
			scope, _ := typemap.FieldValidationScope(field)
			visitField(field, scope, skip)
		}
		if def.Underlying != nil {
			scope, _ := typemap.FieldValidationScope(*def.Underlying)
			visitField(*def.Underlying, scope, skip)
		}
	}
	visitField = func(field typemap.Field, scope typemap.ValidationScope, skip bool) {
		skip = skip || zodStructOnlyScope(scope.Rules)
		if field.Go().Inline != nil {
			visitDefinition(*field.Go().Inline, skip)
			return
		}
		ts := schemaName(field.Tree)
		if field.Go().Element != nil {
			_, record := typemap.Schema(field.Tree).(typemap.Record)
			_, array := typemap.Schema(field.Tree).(typemap.Array)
			if field.Go().ArrayLen != nil || array || record {
				child := typemap.ValidationScope{}
				if scope.Element != nil {
					child = *scope.Element
				}
				visitField(typemap.Field{Tree: field.Go().Element}, child, skip || scope.Element == nil && field.Go().ArrayLen == nil)
			}
		}
		if !skip && (!collections[ts] || scope.Element != nil) {
			return
		}
		if def, exists := defs[ts]; exists && def.Kind != typemap.TypeDefUnion && !unvalidated[ts] {
			unvalidated[ts] = true
			visitDefinition(def, true)
		}
	}
	for name := range reachable {
		visitDefinition(defs[name], false)
	}
	return unvalidated
}

// zodStructOnlyScope reports whether a field's rules end in structonly or
// nostructlevel, which stop validator from entering the field's struct value.
func zodStructOnlyScope(rules []typemap.ValidateRule) bool {
	return zodStructOnlyTag(rules) != ""
}

// zodStructOnlyTag returns the structonly or nostructlevel tag among a field's
// rules, or "" when validator enters the field's struct value.
func zodStructOnlyTag(rules []typemap.ValidateRule) string {
	for _, rule := range rules {
		if typemap.StructOnlyZodTag(rule.Tag) {
			return rule.Tag
		}
	}
	return ""
}
