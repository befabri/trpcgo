package codegen

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
)

func zodFieldType(f typemap.Field) string { return cmp.Or(f.ZodType, f.Type) }

func schemaName(t typemap.Type) string {
	if ref, ok := typemap.Schema(t).(typemap.Ref); ok {
		return ref.DisplayName()
	}
	return ""
}

func schemaRefs(t typemap.Type) []string {
	var refs []string
	visitType(t, true, func(node typemap.Type) {
		if r, ok := node.(typemap.Ref); ok {
			refs = append(refs, r.DisplayName())
		}
	})
	return refs
}

func definitionRefs(def typemap.TypeDef) []string {
	var refs []string
	for _, f := range def.Fields {
		if !f.ZodOmit {
			refs = append(refs, schemaRefs(f.Tree)...)
		}
	}
	refs = append(refs, schemaRefs(def.Alias)...)
	for _, b := range def.Bases {
		refs = append(refs, schemaRefs(b.Base)...)
	}
	return refs
}

// zodPassthroughTypes finds the named types that zod_omit fields reference,
// with every type their declarations reference in turn. The module declares
// their shapes without emitting schemas, which could fail on rules the omission
// exists to avoid.
func zodPassthroughTypes(defs map[string]typemap.TypeDef, reachable map[string]bool) map[string]bool {
	passthrough := make(map[string]bool)
	var include func(string)
	public := func(t typemap.Type, params []string) {
		visitType(t, false, func(node typemap.Type) {
			switch n := node.(type) {
			case typemap.Ref:
				include(n.DisplayName())
			case typemap.Opaque:
				for name := range typemap.TypeScriptTypeReferences(n.Source) {
					if !slices.Contains(params, name) {
						include(name)
					}
				}
			}
		})
	}
	include = func(name string) {
		def, ok := defs[name]
		if !ok || passthrough[name] {
			return
		}
		passthrough[name] = true
		for _, f := range def.Fields {
			public(f.Tree, def.TypeParams)
		}
		public(def.Alias, def.TypeParams)
		for _, base := range def.Bases {
			public(base.Base, def.TypeParams)
		}
	}
	for name := range reachable {
		d := defs[name]
		omitted := func(fields []typemap.Field) {
			for _, f := range fields {
				if f.ZodOmit {
					public(f.Tree, d.TypeParams)
				}
			}
		}
		nested := func(node typemap.Type) {
			if obj, ok := node.(typemap.Object); ok {
				omitted(obj.Fields)
			}
		}
		omitted(d.Fields)
		for _, f := range d.Fields {
			if !f.ZodOmit {
				visitType(f.Tree, true, nested)
			}
		}
		visitType(d.Alias, true, nested)
	}
	return passthrough
}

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
		if _, ok := defs[name]; ok {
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
	for _, name := range slices.Sorted(maps.Keys(variants.passthrough)) {
		if !scheduled[name] {
			names = append(names, name)
		}
	}
	for _, name := range names {
		def, ok := defs[name]
		if !ok || !reachable[name] && !variants.passthrough[name] {
			continue
		}
		typeNames := zodTypeNames{declared: shapeName, typeParams: def.TypeParams}
		if !scheduled[name] {
			writePublicShape(m, def, shapeName)
			continue
		}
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
			switch def.Kind {
			case typemap.TypeDefInterface:
				var fields []typemap.Field
				for _, field := range def.Fields {
					if field.ZodOmit {
						field.Type, field.Optional = zodPassthroughType(field, typeNames), true
					} else {
						field.Type = zodArrayShapeFieldType(field, context, wireOnly, variants, typeNames)
						if wireOnly {
							field.ValidateOmitempty = false
						}
						field.Optional = typemap.ZodFieldOptional(field)
					}
					fields = append(fields, field)
				}
				shape = typemap.InlineObjectType(fields)
			case typemap.TypeDefAlias:
				ts := typeNames.generated(def.AliasOf)
				if def.Underlying != nil {
					ts = zodArrayShapeFieldType(*def.Underlying, context, wireOnly, variants, typeNames)
					if variants.collections[name] && !context && !wireOnly {
						ts = zodArrayScopedShape(*def.Underlying, zodRootScope(def.Underlying.Element), false, false, variants, typeNames)
					}
				}
				shape = directRecordType(ts)
			case typemap.TypeDefUnion:
				shape = strings.Join(def.UnionMembers, " | ")
				if def.Underlying != nil {
					shape = zodArrayShapeFieldType(*def.Underlying, context, wireOnly, variants, typeNames)
				}
			}
			m.add(fmt.Sprintf("type $%s = %s;", mode.prefix+name, shape))
		}
	}
}

// zodTypeNames names the types a Zod module prints. declared returns the
// module's own declaration of a generated type, and typeParams are the type
// parameters of the generic declaration being printed, which no module
// declares.
type zodTypeNames struct {
	declared   func(name string) (string, bool)
	typeParams []string
}

// generated names the types in ts, a type trpcgo rendered. Whatever the
// module does not declare is a type parameter and becomes unknown.
func (n zodTypeNames) generated(ts string) string {
	return mapTypeNames(ts, func(name string) string {
		if declared, ok := n.declared(name); ok {
			return declared
		}
		return "unknown"
	})
}

// override names the types in ts, the type a tstype tag supplies. It can be
// any TypeScript, so it is kept as written apart from the names of generated
// types, and the type parameters, which become unknown.
func (n zodTypeNames) override(ts string) string {
	return typemap.RenameTypeScriptTypeReferences(ts, func(name string) string {
		if declared, ok := n.declared(name); ok {
			return declared
		}
		if slices.Contains(n.typeParams, name) {
			return "unknown"
		}
		return name
	})
}

// Omitted fields keep their public type, including type arguments and
// overrides inside anonymous structs.
func zodPassthroughType(f typemap.Field, names zodTypeNames) string {
	return names.printer().Print(f.Tree)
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

// A type reached only from an omitted field has no schema. Declare its
// public fields with their original optionality and generic parameters.
func writePublicShape(m *zodModule, d typemap.TypeDef, declared func(string) (string, bool)) {
	p := zodTypeNames{declared: declared}.printer()
	var body string
	switch d.Kind {
	case typemap.TypeDefAlias:
		body = p.Alias(d.Alias)
	case typemap.TypeDefUnion:
		body = typemap.Print(d.Underlying.Tree)
	default:
		body = p.Print(typemap.Object{Fields: d.Fields})
	}
	m.add(fmt.Sprintf("type $%s%s = %s;", d.Name, typeParameters(d), body))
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
	passthrough map[string]bool
}

// zodRootCollections finds the named slices, arrays and maps whose elements
// reach a struct. Their exported schemas validate those structs, as
// StructValidator does for a collection input, while a field without dive
// never enters them.
func zodRootCollections(defs map[string]typemap.TypeDef, reachable map[string]bool) map[string]bool {
	collections := make(map[string]bool)
	var reachesStruct func(typemap.Field, map[string]bool) bool
	reachesStruct = func(field typemap.Field, visiting map[string]bool) bool {
		if field.Inline != nil {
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
		return field.Element != nil && reachesStruct(zodElementField("", field.Element), visiting)
	}
	for name := range reachable {
		def := defs[name]
		if def.Kind == typemap.TypeDefAlias && def.Underlying != nil && def.Underlying.Element != nil &&
			reachesStruct(zodElementField("", def.Underlying.Element), map[string]bool{name: true}) {
			collections[name] = true
		}
	}
	return collections
}

// zodRootScope dives into every element level below a collection input, the
// values StructValidator walks. Map keys are never validated.
func zodRootScope(element *typemap.ElementType) typemap.ValidationScope {
	if element == nil {
		return typemap.ValidationScope{}
	}
	inner := zodRootScope(element.Element)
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
		if field.Inline != nil {
			visitDefinition(*field.Inline, skip)
			return
		}
		ts := schemaName(field.Tree)
		if field.Element != nil {
			_, record := typemap.Schema(field.Tree).(typemap.Record)
			_, array := typemap.Schema(field.Tree).(typemap.Array)
			if field.ArrayLen != nil || array || record {
				child := typemap.ValidationScope{}
				if scope.Element != nil {
					child = *scope.Element
				}
				visitField(zodElementField("", field.Element), child, skip || scope.Element == nil && field.ArrayLen == nil)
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
