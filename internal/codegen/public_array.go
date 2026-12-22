package codegen

import (
	"maps"
	"slices"

	"github.com/befabri/trpcgo/internal/typemap"
)

// publicGoArrayTypes admits null wherever Go fixed-array decoding materializes
// a nil zero element, including inside nested structs, so parsed Zod data can
// be passed to a typed tRPC client. Named structs keep their declaration; only
// array positions refer to the $GoArray variants.
func publicGoArrayTypes(procs []ProcEntry, defs []typemap.TypeDef) ([]ProcEntry, []typemap.TypeDef) {
	plan := newGoArrayPlan(defs)
	out := make([]typemap.TypeDef, 0, len(defs))
	for _, def := range defs {
		out = append(out, plan.definition(def.Client(), false))
	}
	procs = slices.Clone(procs)
	for i, p := range procs {
		procs[i].Input, _ = plan.fieldType(p.Input, false)
		procs[i].Output, _ = plan.fieldType(p.Output, false)
	}
	for _, name := range slices.Sorted(maps.Keys(plan.variants)) {
		out = append(out, plan.variants[name])
	}
	return procs, out
}

// goArrayPlan chooses the public type of every position and collects the
// variant declarations those types refer to. A context is true for a position
// inside a fixed array, which Go fills with zero values.
//
// A generic instance is written as TypeScript instantiates its declaration,
// such as Box<number>, wherever that is the type Go's JSON has. Elsewhere it
// is written from the concrete Go type: []T travels as a string at T = byte,
// a pointer argument makes a field optional, and a nil zero in a fixed array
// is null. One comparison decides this for a generic type, a generic alias
// and both contexts; see keeps.
type goArrayPlan struct {
	// byName holds the declarations and their specializations by name.
	byName map[string]typemap.TypeDef
	// variants holds the $GoType and $GoArray declarations by name.
	variants map[string]typemap.TypeDef

	// kept tells whether a generic instance is written as the instantiation
	// of its declaration. differs, round and changed hold the answers that
	// keeps is still deciding.
	kept    map[goInstance]bool
	differs map[goInstance]bool
	round   map[goInstance]bool
	changed bool
	// expanded holds what an alias instance that is not kept is written as.
	expanded map[goInstance]typemap.Type
	// aliases holds the alias instances that a tstype tag names as an
	// argument, with what they stand for, by [typemap.Ref.Instance].
	aliases map[string]typemap.Ref
}

// goInstance is a generic instance in a context: the name of a
// specialization, or the identity and written form of an alias instance.
type goInstance struct {
	id      string
	context bool
}

func newGoArrayPlan(defs []typemap.TypeDef) *goArrayPlan {
	p := &goArrayPlan{
		byName:   make(map[string]typemap.TypeDef),
		variants: make(map[string]typemap.TypeDef),
		kept:     make(map[goInstance]bool),
		differs:  make(map[goInstance]bool),
		expanded: make(map[goInstance]typemap.Type),
		aliases:  make(map[string]typemap.Ref),
	}
	for _, def := range defs {
		p.byName[def.Name] = def.Client()
		for _, instance := range def.Specializations {
			p.byName[instance.Name] = instance.Client()
		}
		maps.Copy(p.aliases, def.Expansions)
	}
	return p
}

// keeps reports whether instance is written as TypeScript instantiates its
// generic declaration. same compares that instantiation with the concrete
// type.
//
// An instance can hold itself, or another instance that holds it, and how
// one is written is part of what the other is compared on. Every instance
// counts as kept until its comparison fails, and the comparisons are repeated
// until none of them changes. They settle: an instance that differs can only
// make the instances that hold it differ.
func (p *goArrayPlan) keeps(instance goInstance, same func() bool) bool {
	if kept, decided := p.kept[instance]; decided {
		return kept
	}
	if p.round != nil {
		if !p.round[instance] {
			p.round[instance] = true
			if !p.differs[instance] && !same() {
				p.differs[instance], p.changed = true, true
			}
		}
		return !p.differs[instance]
	}
	for {
		p.round, p.changed = map[goInstance]bool{instance: true}, false
		if !p.differs[instance] && !same() {
			p.differs[instance], p.changed = true, true
		}
		if !p.changed {
			break
		}
	}
	for reached := range p.round {
		p.kept[reached] = !p.differs[reached]
	}
	p.round = nil
	return p.kept[instance]
}

// variant returns the name of the copy of the declaration name written for
// context, planning the copy on first use.
func (p *goArrayPlan) variant(name string, context bool) string {
	prefix := "$GoType"
	if context {
		prefix = "$GoArray"
	}
	key := prefix + name
	// A comparison only needs the name: what the copy holds can still change.
	if _, ok := p.variants[key]; ok || p.round != nil {
		return key
	}
	d := p.byName[name]
	d.Name = key
	p.variants[key] = d // registered first so recursive types terminate
	p.variants[key] = p.definition(d, context)
	return key
}

// extendableShape follows expandZodInheritance for a base that maps to a
// scalar such as time.Time. The type embedding it degrades to unknown, and
// a type embedding that one inherits no fields from it.
func (p *goArrayPlan) extendableShape(d typemap.TypeDef) typemap.TypeDef {
	structBase := func(ext typemap.Extend) (typemap.TypeDef, bool) {
		ref, named := ext.Base.(typemap.Ref)
		base, ok := p.byName[ref.DisplayName()]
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

// definition returns def with the types of its members chosen for context.
// What an alias stands for is written without the null of a nil Go zero,
// which each reference to the alias adds.
func (p *goArrayPlan) definition(def typemap.TypeDef, context bool) typemap.TypeDef {
	if len(def.Bases) > 0 {
		def = p.extendableShape(def)
	}
	def.Fields = slices.Clone(def.Fields)
	for i, f := range def.Fields {
		def.Fields[i].Tree, _ = p.member(f, context)
	}
	if def.Alias != nil {
		def.Alias, _ = p.shape(def.Alias, typemap.ValidationScope{}, context)
	}
	def.Bases = slices.Clone(def.Bases)
	for i, base := range def.Bases {
		def.Bases[i].Base, _ = p.fieldType(base.Base, context)
	}
	return def
}

// reference returns what stands for the declaration n names in context, and
// whether that differs from n. Inside a fixed array every declaration has a
// variant. A generic instance is written from its concrete Go type where
// TypeScript would instantiate its declaration to another type.
func (p *goArrayPlan) reference(n typemap.Ref, context bool) (typemap.Ref, bool) {
	name := n.DisplayName()
	if ref, ok := typemap.Schema(n).(typemap.Ref); ok {
		name = ref.DisplayName()
	}
	def, ok := p.byName[name]
	if !ok || def.Kind == typemap.TypeDefUnion {
		return n, false
	}
	if instance, ok := def.Instance.(typemap.Ref); ok {
		origin, declared := p.byName[instance.DisplayName()]
		if !declared || !p.keeps(goInstance{name, context}, func() bool { return p.instantiates(origin, instance, def, context) }) {
			return typemap.Ref{ID: p.variant(name, context)}, true
		}
		if !context {
			return n, false
		}
		// The reference tells more than the shared instance, also behind
		// an alias of it.
		for ref, ok := n, true; ok; ref, ok = ref.Zod.(typemap.Ref) {
			if ref.ID == instance.ID {
				instance.Args = ref.Args
				break
			}
		}
		return typemap.Ref{ID: p.variant(origin.Name, true), Args: instance.Args}, true
	}
	if !context {
		return n, false
	}
	// A scalar alias such as UserName = Name[string] uses the schema of
	// Name, with no arguments. It has no members whose shape could change
	// in an array. Keep the alias, which already supplies the arguments.
	if _, scalar := def.Alias.(typemap.Prim); scalar && name != n.DisplayName() {
		return n, false
	}
	ref := typemap.Ref{ID: p.variant(name, context)}
	if len(def.TypeParams) > 0 {
		ref.Args = n.Args
	}
	return ref, true
}

// instantiates reports whether TypeScript's instantiation of the generic
// declaration origin at the arguments of instance is the declaration
// concrete, the instance as Go's JSON has it, both written for context.
func (p *goArrayPlan) instantiates(origin typemap.TypeDef, instance typemap.Ref, concrete typemap.TypeDef, context bool) bool {
	if len(origin.TypeParams) != len(instance.Args) {
		return false
	}
	arguments := make(map[string]typemap.Type, len(instance.Args))
	for i, name := range origin.TypeParams {
		arguments[name] = instance.Args[i]
		if i < len(origin.Bounds) && origin.Bounds[i] != nil && p.unknown(instance.Args[i]) {
			return false // It breaks the constraint of the parameter.
		}
	}
	generic := p.definition(origin, context)
	for i, f := range generic.Fields {
		generic.Fields[i].Tree = instantiate(f.Tree, arguments)
	}
	generic.Alias = instantiate(generic.Alias, arguments)
	for i, base := range generic.Bases {
		generic.Bases[i].Base = instantiate(base.Base, arguments)
	}
	return writtenDeclaration(generic) == writtenDeclaration(p.definition(concrete, context))
}

// unknown reports whether t is unknown, by itself or as what it names.
func (p *goArrayPlan) unknown(t typemap.Type) bool {
	for {
		ref, ok := t.(typemap.Ref)
		if !ok {
			return typemap.Print(t) == "unknown"
		}
		def, declared := p.byName[ref.DisplayName()]
		if !declared || def.Kind != typemap.TypeDefAlias {
			return false
		}
		t = def.Alias
	}
}

// writtenDeclaration returns what a declaration says after its name: what it
// extends and the types of its members, without their comments.
func writtenDeclaration(def typemap.TypeDef) string {
	def.Fields = slices.Clone(def.Fields)
	for i := range def.Fields {
		def.Fields[i].Comment = ""
	}
	return declarationBody(def)
}

// instantiate returns t with each type parameter replaced by its argument,
// as TypeScript instantiates a generic declaration. A tstype tag is text to
// TypeScript: every name in it that a parameter declares takes the argument.
func instantiate(t typemap.Type, arguments map[string]typemap.Type) typemap.Type {
	switch n := t.(type) {
	case typemap.Param:
		if argument, ok := arguments[n.Name]; ok {
			return argument
		}
	case typemap.Opaque:
		bound := make(map[string]typemap.Type, len(n.Arguments))
		for name, argument := range n.Arguments {
			bound[name] = instantiate(argument, arguments)
		}
		for name := range n.References() {
			if argument, ok := arguments[name]; ok {
				bound[name] = argument
			}
		}
		n.Arguments = bound
		return n
	}
	return typemap.MapChildren(t, func(t typemap.Type) typemap.Type { return instantiate(t, arguments) })
}

// expansion returns what an instance of a generic alias is written as in
// context when the alias, as TypeScript instantiates it, is another type:
// the type it stands for.
func (p *goArrayPlan) expansion(reference typemap.Ref, context bool) (typemap.Type, bool) {
	n := reference
	if n.Zod == nil {
		// The argument of a tag holds the reference alone.
		n = p.aliases[n.Instance]
	}
	if n.Zod == nil {
		return reference, false
	}
	same := func() bool {
		origin, declared := p.byName[n.DisplayName()]
		if !declared || origin.Alias == nil || len(origin.TypeParams) != len(n.Args) {
			return false
		}
		arguments := make(map[string]typemap.Type, len(n.Args))
		for i, name := range origin.TypeParams {
			arguments[name] = n.Args[i]
		}
		// The alias is declared once, outside any array.
		generic, _ := p.shape(origin.Alias, typemap.ValidationScope{}, false)
		concrete, _ := p.shape(n.Zod, typemap.ValidationScope{}, context)
		return typemap.Print(instantiate(generic, arguments)) == typemap.Print(concrete)
	}
	// A recursive defined pointer below the alias is written out once and
	// left untyped where it recurs, under one Go identity.
	instance := goInstance{"=" + n.Instance + "\x00" + typemap.Print(n), context}
	if p.keeps(instance, same) {
		return reference, false
	}
	if p.round != nil {
		concrete, _ := p.shape(n.Zod, typemap.ValidationScope{}, context)
		return concrete, true
	}
	concrete, planned := p.expanded[instance]
	if !planned {
		concrete, _ = p.shape(n.Zod, typemap.ValidationScope{}, context)
		p.expanded[instance] = concrete
	}
	return concrete, true
}

// shape returns t as context writes it, and whether that differs from t. scope
// holds the rules of the field that t stands in, some of which reject the nil
// elements of a list. shape leaves the null of t itself to fieldType.
func (p *goArrayPlan) shape(t typemap.Type, scope typemap.ValidationScope, context bool) (typemap.Type, bool) {
	switch n := t.(type) {
	case typemap.Object:
		changed := false
		for i, f := range n.Fields {
			if child, ok := p.member(f, context); ok {
				if !changed {
					n.Fields = slices.Clone(n.Fields)
					changed = true
				}
				n.Fields[i].Tree = child
			}
		}
		return n, changed
	case typemap.Array:
		elem, changed := p.element(n.Elem, scope, context || typemap.Info(n).ArrayLen != nil)
		n.Elem = elem
		return n, changed
	case typemap.Record:
		value, changed := p.element(n.Value, scope, context)
		n.Value = value
		return n, changed
	case typemap.Ref:
		if n.Alias {
			return p.expansion(n, context)
		}
		// Inline an anonymous struct only if an array changes its fields.
		if context {
			if inline := typemap.Info(n).Inline; inline != nil {
				if body, changed := p.shape(typemap.Object{Fields: inline.Fields}, scope, true); changed {
					return body, true
				}
				break
			}
		}
		if ref, ok := p.reference(n, context); ok {
			return ref, true
		}
	}
	return t, false
}

// fieldType returns the type of a member, an element or a procedure in
// context, and whether it differs from t. A tstype tag stands as written,
// with the arguments of its parameters as a field of each argument's type
// writes them. The null of a nil Go zero is added here, once, even through a
// chain of aliases.
func (p *goArrayPlan) fieldType(t typemap.Type, context bool) (typemap.Type, bool) {
	return p.scopedType(t, typemap.ValidationScope{}, context)
}

// member is fieldType for the type of a struct field.
func (p *goArrayPlan) member(f typemap.Field, context bool) (typemap.Type, bool) {
	scope, _ := typemap.FieldValidationScope(f)
	return p.scopedType(f.Tree, scope, context)
}

// element returns the type of an element of a slice or a value of a map,
// under the scope of the collection. A nil pointer is null there, as Go
// cannot leave it out.
func (p *goArrayPlan) element(t typemap.Type, scope typemap.ValidationScope, context bool) (typemap.Type, bool) {
	var rules typemap.ValidationScope
	if scope.Element != nil {
		rules = *scope.Element
	}
	result, changed := p.scopedType(t, rules, context)
	if !context && zodElementNil(typemap.Field{Tree: t, Validate: rules.Rules}) && typemap.Print(result) != "unknown" {
		return orNull(result), true
	}
	return result, changed
}

func orNull(t typemap.Type) typemap.Type {
	return typemap.Union{Members: []typemap.Type{t, typemap.Prim{Name: "null"}}}
}

func (p *goArrayPlan) scopedType(t typemap.Type, scope typemap.ValidationScope, context bool) (typemap.Type, bool) {
	if tag, override := t.(typemap.Opaque); override && !tag.Sent {
		changed := false
		for name, argument := range tag.Arguments {
			// A tag is not a position Go decodes into: its argument is
			// the type outside any array.
			if written, ok := p.fieldType(argument, false); ok {
				if !changed {
					tag.Arguments, changed = maps.Clone(tag.Arguments), true
				}
				tag.Arguments[name] = written
			}
		}
		return tag, changed
	}
	result, changed := p.shape(t, scope, context)
	if context && goArrayNilEligible(typemap.Info(t)) {
		if typemap.Print(result) != "unknown" {
			return orNull(result), true
		}
	}
	return result, changed
}
