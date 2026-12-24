package typemap

import (
	"crypto/sha256"
	"fmt"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// ResolveType copies t with a display name for each declaration. For a tag
// visit the actual type and bound arguments, leaving its source text alone.
func ResolveType(t Type, display map[string]string) Type {
	resolve := func(t Type) Type { return ResolveType(t, display) }
	t = mapFacts(t, func(info *GoInfo) *GoInfo { return resolveInfo(info, display) })
	switch n := t.(type) {
	case Ref:
		if name := display[n.ID]; name != "" {
			n.Name = name
		}
		n.Zod = resolve(n.Zod)
		t = n
	case Object:
		n.Refinements = cloneRefinements(n.Refinements)
		n.Fields = slices.Clone(n.Fields)
		for i, f := range n.Fields {
			n.Fields[i] = ResolveField(f, display)
		}
		return n
	case Opaque:
		n.Actual = resolve(n.Actual)
		n.Arguments = maps.Clone(n.Arguments)
		for name, arg := range n.Arguments {
			n.Arguments[name] = resolve(arg)
		}
		return n
	}
	return MapChildren(t, resolve)
}

// ResolveTypeDef returns a deep copy with all type references resolved. Keeping
// metadata independent matters when one mapper feeds both TS and Zod writers.
func ResolveTypeDef(d TypeDef, display map[string]string) TypeDef {
	if name, ok := display[d.ID]; ok {
		d.Name = name
	}
	d.TypeParams = slices.Clone(d.TypeParams)
	d.ExtendsAt = slices.Clone(d.ExtendsAt)
	d.Bounds = slices.Clone(d.Bounds)
	for i, bound := range d.Bounds {
		d.Bounds[i] = ResolveType(bound, display)
	}
	d.UnionMembers = slices.Clone(d.UnionMembers)
	d.Refinements = cloneRefinements(d.Refinements)
	d.Fields = slices.Clone(d.Fields)
	for i := range d.Fields {
		d.Fields[i] = ResolveField(d.Fields[i], display)
	}
	d.Bases = slices.Clone(d.Bases)
	for i, b := range d.Bases {
		d.Bases[i].Base = ResolveType(b.Base, display)
	}
	d.Alias = ResolveType(d.Alias, display)
	d.Instance = ResolveType(d.Instance, display)
	d.Underlying = ResolveType(d.Underlying, display)
	d.Written, d.Read = ResolveType(d.Written, display), ResolveType(d.Read, display)
	d.Specializations = slices.Clone(d.Specializations)
	for i := range d.Specializations {
		d.Specializations[i] = ResolveTypeDef(d.Specializations[i], display)
	}
	d.Expansions = maps.Clone(d.Expansions)
	for instance, expansion := range d.Expansions {
		d.Expansions[instance] = ResolveType(expansion, display).(Ref)
	}
	return d
}

// ResolveField is ResolveTypeDef for a field.
func ResolveField(f Field, display map[string]string) Field {
	f.WhenAnyPresent = slices.Clone(f.WhenAnyPresent)
	f.Validate = cloneValidationRules(f.Validate)
	f.ElementValidate = cloneValidationRules(f.ElementValidate)
	f.UnsupportedZod = cloneValidationRules(f.UnsupportedZod)
	f.InvalidZod = cloneValidationRules(f.InvalidZod)
	f.Tree = ResolveType(f.Tree, display)
	return f
}

func resolveInfo(source *GoInfo, display map[string]string) *GoInfo {
	if source == nil {
		return nil
	}
	info := *source
	info.Equality = cloneGoEquality(info.Equality)
	info.EnumValues = slices.Clone(info.EnumValues)
	if info.ArrayLen != nil {
		length := *info.ArrayLen
		info.ArrayLen = &length
	}
	info.Element = ResolveType(info.Element, display)
	info.Key = ResolveType(info.Key, display)
	if info.Inline != nil {
		d := ResolveTypeDef(*info.Inline, display)
		info.Inline = &d
	}
	return &info
}

// JSONStringOption reports whether tag requests quoting for a scalar of
// this kind. For a pointer field, gojson.QuotesPointer determines whether
// the option reaches that scalar.
func JSONStringOption(tag, kind string) bool {
	switch kind {
	case "string", "bool", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64", "json.Number":
	default:
		return false
	}
	value := reflect.StructTag(tag).Get("json")
	_, options, _ := strings.Cut(value, ",")
	for option := range strings.SplitSeq(options, ",") {
		if option == "string" {
			return true
		}
	}
	return false
}

// A reference to a named collection keeps its underlying children for
// validation. Stop at a recursive reference within the same declaration.
func (m *Mapper) goInfo(t types.Type, tree Type) GoInfo {
	info := GoInfo{Equality: DescribeEquality(t), GoKind: goKind(t), ValidatorKind: validatorKind(t), IsPointer: isPointer(t)}
	if pointsNowhere(t) {
		return info
	}
	declared, defined, closed := t, false, false
	t = types.Unalias(t)
	for {
		ptr, ok := t.Underlying().(*types.Pointer)
		if !ok {
			break
		}
		if _, named := t.(*types.Named); named {
			if m.stopsAt(t) {
				closed = true
			} else {
				m.describing.Set(t, true)
				defer m.describing.Delete(t)
			}
			defined = true
		}
		declared = ptr.Elem()
		t = types.Unalias(declared)
	}
	info.Type = t
	if ByMethod(info.GoKind) {
		return info // Nothing outside its methods knows what it holds.
	}
	if a, ok := t.Underlying().(*types.Array); ok {
		length := a.Len()
		info.ArrayLen = &length
		info.UnknownZero = unknownZero(a.Elem())
	}
	if info.GoKind == "struct" {
		info.HasRules = hasRules(t, m.validation, m.withRules)
	}
	if n, ok := t.(*types.Named); ok {
		id := m.typeID(n.Obj())
		info.EnumValues = slices.Clone(m.metas[id].ConstValues)
		if m.stopsAt(t) {
			return info
		}
		m.describing.Set(t, true)
		defer m.describing.Delete(t)
	}
	if ref, ok := Validated(tree).(Ref); ok && !closed {
		if _, ok := expansion(ref); ok {
			return info // Info reads the children from ref.Zod.
		}
		switch u := t.Underlying().(type) {
		case *types.Array, *types.Slice:
			if info.GoKind != "[]byte" {
				info.Element = m.element(t)
			}
		case *types.Map:
			info.Key, info.Element = m.keyTree(u.Key(), false), m.element(t)
		case *types.Struct:
			// An alias of an anonymous struct cannot refer to itself: its
			// cycles pass through a defined pointer. The reference behind
			// one names the alias's own schema, as a recursive reference
			// to a named struct does. Writing the struct out there would
			// write it again for every field that leads back to it.
			if _, named := t.(*types.Named); !named && !defined {
				// Follow one alias at a time to keep the arguments in
				// its tags. Map the body here, where a recursive field
				// can stop earlier than it did in the declaration.
				body := t
				if alias, ok := declared.(*types.Alias); ok {
					body = alias.Rhs()
				}
				info.Inline = Info(m.Tree(body)).Inline
			}
		}
	}
	return info
}

// element maps the element of a collection. The tags in the element of a
// generic instance name the parameters of its declaration.
func (m *Mapper) element(t types.Type) Type {
	elem := func(t types.Type) Type {
		elem := t.Underlying().(interface{ Elem() types.Type }).Elem()
		if _, slice := t.Underlying().(*types.Slice); slice {
			return m.elementTree(elem, false)
		}
		return m.Tree(elem)
	}
	named, ok := t.(*types.Named)
	if !ok || named.TypeArgs().Len() == 0 {
		return elem(t)
	}
	origin := elem(named.Origin())
	return expandedFrom(m.bindTypeArguments(elem(t), origin, named.Origin().TypeParams(), named.TypeArgs(), genericBody(named)), origin)
}

// WritesTypeParameter reports whether the client type for t, one that is declared
// beside it, or the schema that an input has besides, names a type parameter of
// the function that uses t. None shows one in a field that JSON never reads or
// that another hides, or in a type that a method writes, and a client type none
// behind a tag.
func WritesTypeParameter(t types.Type, input bool, metas map[string]TypeMeta) bool {
	return t != nil && len(TypeParameters(t)) > 0 && writes(t, input, metas, func(t Type, in TypeDef) bool {
		param, ok := t.(Param)
		return ok && !slices.Contains(in.TypeParams, param.Name)
	})
}

// WritesBrokenType is WritesTypeParameter for a type that go/types does not know,
// as its source does not compile. from is the path of the package whose
// declaration holds that type, if one does.
func WritesBrokenType(t types.Type, input bool, metas map[string]TypeMeta) (from string, broken bool) {
	broken = t != nil && writes(t, input, metas, func(t Type, in TypeDef) bool {
		prim, ok := t.(Prim)
		if ok && prim.Broken {
			from = in.PkgPath
		}
		return ok && prim.Broken
	})
	return from, broken
}

// writes reports whether match holds for a type that the client type for t, one
// declared beside it, or the schema of an input is written with. match is told
// the declaration that the type stands in.
func writes(t types.Type, input bool, metas map[string]TypeMeta, match func(t Type, in TypeDef) bool) bool {
	m := NewMapper(metas)
	tree := m.Tree(t)
	client := func(t Type) bool { return m.writtenWith(t, TypeDef{}, false, match, make(map[string]bool)) }
	if client(tree) || input && m.writtenWith(tree, TypeDef{}, true, match, make(map[string]bool)) {
		return true
	}
	// A type behind a tag is declared too, as the tag may name it.
	return slices.ContainsFunc(m.Defs(), func(d TypeDef) bool { return client(Ref{ID: d.ID}) })
}

// writtenWith reports whether match holds for t, which stands in the declaration
// in, or a type that TypeScript, or with schema its schema, writes for it. seen
// holds the declarations visited.
func (m *Mapper) writtenWith(t Type, in TypeDef, schema bool, match func(t Type, in TypeDef) bool, seen map[string]bool) bool {
	if match(t, in) {
		return true
	}
	found := false
	visit := func(t Type) Type {
		found = found || t != nil && m.writtenWith(t, in, schema, match, seen)
		return t
	}
	switch n := t.(type) {
	case Opaque:
		if schema {
			visit(n.Actual)
		}
		for _, argument := range n.Arguments {
			visit(argument)
		}
	case Object:
		for _, f := range n.Fields {
			if !schema || !f.ZodOmit {
				visit(f.Tree)
			}
		}
		return found
	case Ref:
		if schema {
			visit(n.Zod)
		}
		def := m.defs[n.ID]
		if seen[n.ID] {
			break
		}
		seen[n.ID] = true
		if schema {
			def = def.Schema()
		} else {
			def = def.Client()
		}
		parts := append([]Type{def.Alias, Object{Fields: def.Fields}}, def.Bounds...)
		for _, base := range def.Bases {
			parts = append(parts, base.Base)
		}
		for _, part := range parts {
			found = found || part != nil && m.writtenWith(part, def, schema, match, seen)
		}
	}
	MapChildren(t, visit)
	return found
}

func (m *Mapper) resolveSpecialization(t *types.Named, instance Ref) {
	id := m.instanceID(t)
	if _, exists := m.specializations[id]; exists {
		return
	}
	t = m.sharedInstance(t)
	instance.Args = m.typeArguments(t.TypeArgs())
	m.specializations[id] = specialization{} // Register before walking a recursive body.
	defer m.definitionScope()()
	m.resolved = nil
	d := m.definition(t.Obj(), TypeDefInterface)
	d.ID, d.GoName, d.Instance = id, InstanceID(t), instance
	if st, ok := t.Underlying().(*types.Struct); ok {
		d.Refinements = m.collectSchemaFields(st, &d.Fields, &d.Bases, &d.ExtendsAt, m.metas[instance.ID].FieldComments)
	} else {
		d.Kind = TypeDefAlias
		m.describing.Set(t, true) // As in registerAlias.
		d.Alias = m.body(t.Underlying())
	}
	m.specializations[id] = specialization{d, t}
}

// sharedInstance returns t, an instance whose schema and declaration every
// reference to one Go type shares, without what only the spelling of a
// reference tells. The parameter of
//
//	type Event[P any] = struct { Payload any `tstype:"P"` }
//
// is not part of the Go type Event stands for, so Box[Event[Login]] and
// Box[Event[Logout]] are one instance. Such an argument becomes a parameter of
// the same constraint here, and each reference keeps its own.
func (m *Mapper) sharedInstance(t *types.Named) *types.Named {
	args, changed := m.sharedArguments(t.TypeArgs())
	if !changed {
		return t
	}
	shared, err := types.Instantiate(nil, t.Origin(), args, false)
	if err != nil {
		return t
	}
	return shared.(*types.Named)
}

func (m *Mapper) sharedArguments(list *types.TypeList) ([]types.Type, bool) {
	args, changed := make([]types.Type, list.Len()), false
	for i := range args {
		arg, ok := m.sharedArgument(list.At(i))
		args[i], changed = arg, changed || ok
	}
	return args, changed
}

// sharedArgument returns the type argument t without what the Go type does
// not hold, and whether that differs from t.
func (m *Mapper) sharedArgument(t types.Type) (types.Type, bool) {
	switch t := t.(type) {
	case *types.Alias:
		if t.TypeArgs().Len() == 0 {
			return t, false
		}
		origin := t.Origin()
		args, changed := m.sharedArguments(t.TypeArgs())
		for i := range args {
			if !holdsTypeParameter(origin.Rhs(), origin.TypeParams().At(i)) {
				args[i], changed = m.openParameter(origin.TypeParams(), i, origin.Rhs()), true
			}
		}
		if !changed {
			return t, false
		}
		shared, err := types.Instantiate(nil, origin, args, false)
		if err != nil {
			return t, false
		}
		return shared, true
	case *types.Named:
		shared := m.sharedInstance(t)
		return shared, shared != t
	}
	return mapParts(t, m.sharedArgument)
}

// specializationName returns the name of the schema for an instantiation of the
// generic type name. id is the one that numberedIDs gives it.
func specializationName(name, id string) string {
	digest := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s_%x", name, digest[:8])
}

// instanceTree is the tree of a generic instance. Its schema type is its
// specialization, or the bare origin for an instance over a basic type.
func (m *Mapper) instanceTree(t *types.Named) Type {
	origin := t.Origin()
	originID := m.typeID(origin.Obj())
	m.namedTree(origin, false)
	if !m.seen[originID] {
		return m.Tree(t.Underlying())
	}
	ref := m.ref(origin.Obj(), m.typeArguments(t.TypeArgs())...)
	switch {
	case basicInstance(t):
		ref.Zod = Ref{ID: originID}
	case !ContainsTypeParameter(t):
		m.resolveSpecialization(t, ref)
		id := m.instanceID(t)
		ref.Zod = Ref{ID: id}
	}
	return ref
}

// basicInstance reports an instantiation of a generic type over a basic type.
// Such a type cannot use its type parameters, so every instantiation has the
// generic declaration's schema.
func basicInstance(t *types.Named) bool {
	_, ok := t.Underlying().(*types.Basic)
	return ok && t.TypeArgs().Len() > 0
}

func cloneValidationRules(rules []ValidateRule) []ValidateRule {
	rules = slices.Clone(rules)
	for i := range rules {
		rules[i].Alternatives = cloneValidationRules(rules[i].Alternatives)
		if rules[i].Custom != nil {
			custom := *rules[i].Custom
			custom.GoKinds = slices.Clone(custom.GoKinds)
			rules[i].Custom = &custom
		}
	}
	return rules
}

func cloneRefinements(refs []Refinement) []Refinement {
	refs = slices.Clone(refs)
	for i := range refs {
		refs[i].Alternatives = cloneRefinements(refs[i].Alternatives)
		refs[i].WhenAnyPresent = slices.Clone(refs[i].WhenAnyPresent)
		refs[i].OtherWhenAnyPresent = slices.Clone(refs[i].OtherWhenAnyPresent)
		if refs[i].ScalarRule != nil {
			rule := cloneValidationRules([]ValidateRule{*refs[i].ScalarRule})[0]
			refs[i].ScalarRule = &rule
		}
	}
	return refs
}
