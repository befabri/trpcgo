package typemap

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"go/token"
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
	info.GoType = types.TypeString(t, func(p *types.Package) string { return p.Name() })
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

// ContainsTypeParameter reports whether t is written with a type parameter, as
// an instantiation inside a generic declaration's body may be.
func ContainsTypeParameter(t types.Type) bool { return holdsTypeParameter(t, nil) }

// TypeParameters returns the type parameters that anything t refers to is,
// whether or not the generated files show it.
func TypeParameters(t types.Type) []*types.TypeParam {
	var params []*types.TypeParam
	refersTo(t, func(t types.Type) bool {
		if param, ok := t.(*types.TypeParam); ok {
			params = append(params, param)
		}
		return false
	}, true, make(map[types.Type]bool))
	return params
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

// SameClient reports whether a procedure of type a and one of type b need the
// same client: one Go type behind any pointers, whatever aliases name it, with
// the same arguments for the parameters that its tstype tags name.
func SameClient(a, b types.Type) bool {
	return sameArguments(pointedTo(a), pointedTo(b), make(map[[2]types.Type]bool))
}

// SameSubscription is SameClient for the values that a subscription sends, whose
// event is unwrapped behind one pointer at most.
func SameSubscription(a, b types.Type) bool {
	x, event := trackedEventPayload(a)
	y, both := trackedEventPayload(b)
	if event && both {
		return SameClient(x, y)
	}
	return event == both && SameClient(a, b)
}

// pointedTo returns what the pointers of t lead to, up to one whose methods give
// the value another form in JSON than the value has by itself.
func pointedTo(t types.Type) types.Type {
	for {
		ptr, ok := withoutAlias(t).(*types.Pointer)
		if !ok || formOf(ptr, false) != formOf(ptr.Elem(), false) {
			return t
		}
		t = ptr.Elem()
	}
}

// sameArguments reports whether a and b are one Go type whose tstype tags have
// the same arguments. types.Identical does not compare those that only a tag
// names, as the Go type does not hold them. seen holds the pairs compared.
func sameArguments(a, b types.Type, seen map[[2]types.Type]bool) bool {
	if seen[[2]types.Type{a, b}] {
		return true
	}
	seen[[2]types.Type{a, b}] = true
	if !types.Identical(a, b) {
		return false
	}
	list := func(a, b *types.TypeList) bool {
		for i := range a.Len() {
			if !sameArguments(a.At(i), b.At(i), seen) {
				return false
			}
		}
		return true
	}
	a, b = withoutAlias(a), withoutAlias(b)
	x, tagged := a.(*types.Alias)
	if y, both := b.(*types.Alias); tagged || both {
		return tagged && both && x.Origin() == y.Origin() && list(x.TypeArgs(), y.TypeArgs())
	}
	switch a := a.(type) {
	case *types.Named:
		return list(a.TypeArgs(), b.(*types.Named).TypeArgs())
	case *types.Pointer:
		return sameArguments(a.Elem(), b.(*types.Pointer).Elem(), seen)
	case *types.Slice:
		return sameArguments(a.Elem(), b.(*types.Slice).Elem(), seen)
	case *types.Array:
		return sameArguments(a.Elem(), b.(*types.Array).Elem(), seen)
	case *types.Map:
		return sameArguments(a.Key(), b.(*types.Map).Key(), seen) && sameArguments(a.Elem(), b.(*types.Map).Elem(), seen)
	case *types.Struct:
		for i := range a.NumFields() {
			if !sameArguments(a.Field(i).Type(), b.(*types.Struct).Field(i).Type(), seen) {
				return false
			}
		}
	}
	return true
}

// withoutAlias returns what t stands for, up to an alias whose own declaration
// has a tstype tag that names one of its type parameters.
func withoutAlias(t types.Type) types.Type {
	for {
		alias, ok := t.(*types.Alias)
		if !ok || tagNamesParameter(alias.Origin()) {
			return t
		}
		t = alias.Rhs()
	}
}

// bindsTags reports whether t says somewhere what the parameters are that the
// tags of a struct name, as []Event[User] does. The Go type of an event does not.
func bindsTags(t types.Type) bool {
	return refersTo(t, func(t types.Type) bool {
		alias, ok := t.(*types.Alias)
		return ok && tagNamesParameter(alias.Origin())
	}, true, make(map[types.Type]bool))
}

// tagNamesParameter reports whether a tag that the declaration of alias writes
// names one of its type parameters. A tag of another alias that it mentions names
// those of that one.
func tagNamesParameter(alias *types.Alias) bool {
	names := make(map[string]bool)
	for param := range alias.TypeParams().TypeParams() {
		names[typeScriptIdentifier(param.Obj().Name())] = true
	}
	var tagged func(t types.Type) bool
	tagged = func(t types.Type) bool {
		st, ok := t.(*types.Struct)
		return ok && tagsName(st, names) || slices.ContainsFunc(partsOf(t), tagged)
	}
	return len(names) > 0 && tagged(alias.Rhs())
}

// tagsName reports whether a tstype tag of a field of st has one of names.
func tagsName(st *types.Struct, names map[string]bool) bool {
	for i := range st.NumFields() {
		tag, _ := ParseTSTypeTag(st.Tag(i))
		for name := range (Opaque{Source: tag.Type}).References() {
			if names[name] {
				return true
			}
		}
	}
	return false
}

// holdsTypeParameter reports whether the Go type t stands for refers to
// param, or to any type parameter if param is nil. An alias inside t can name
// a parameter that its own type does not hold.
func holdsTypeParameter(t types.Type, param *types.TypeParam) bool {
	return refersTo(t, func(t types.Type) bool { p, ok := t.(*types.TypeParam); return ok && (param == nil || p == param) }, false, make(map[types.Type]bool))
}

// refersTo reports whether match holds for t or a type it is written with. deep
// also follows what the Go type does not hold, the arguments of an alias, and
// what a type declared inside a function holds, which may use the parameters of
// that function.
func refersTo(t types.Type, match func(types.Type) bool, deep bool, seen map[types.Type]bool) bool {
	if !deep {
		t = types.Unalias(t)
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	if match(t) {
		return true
	}
	switch t := t.(type) {
	case *types.Alias:
		for arg := range t.TypeArgs().Types() {
			if refersTo(arg, match, deep, seen) {
				return true
			}
		}
		return refersTo(t.Rhs(), match, deep, seen)
	case *types.Named:
		for arg := range t.TypeArgs().Types() {
			if refersTo(arg, match, deep, seen) {
				return true
			}
		}
		if obj := t.Obj(); deep && obj.Pkg() != nil && obj.Parent() != obj.Pkg().Scope() {
			return refersTo(t.Underlying(), match, deep, seen)
		}
	case *types.Pointer:
		return refersTo(t.Elem(), match, deep, seen)
	case *types.Slice:
		return refersTo(t.Elem(), match, deep, seen)
	case *types.Array:
		return refersTo(t.Elem(), match, deep, seen)
	case *types.Map:
		return refersTo(t.Key(), match, deep, seen) || refersTo(t.Elem(), match, deep, seen)
	case *types.Struct:
		for field := range t.Fields() {
			if refersTo(field.Type(), match, deep, seen) {
				return true
			}
		}
	case *types.Chan:
		return refersTo(t.Elem(), match, deep, seen)
	case *types.Signature:
		for _, tuple := range []*types.Tuple{t.Params(), t.Results()} {
			for v := range tuple.Variables() {
				if refersTo(v.Type(), match, deep, seen) {
					return true
				}
			}
		}
	case *types.Interface:
		for method := range t.ExplicitMethods() {
			if refersTo(method.Type(), match, deep, seen) {
				return true
			}
		}
		for embedded := range t.EmbeddedTypes() {
			if refersTo(embedded, match, deep, seen) {
				return true
			}
		}
	case *types.Union:
		for term := range t.Terms() {
			if refersTo(term.Type(), match, deep, seen) {
				return true
			}
		}
	}
	return false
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

// partsOf returns the types that t is written with, in the order of [mapParts].
func partsOf(t types.Type) []types.Type {
	var parts []types.Type
	mapParts(t, func(part types.Type) (types.Type, bool) {
		parts = append(parts, part)
		return part, false
	})
	return parts
}

// mapParts returns t with the types that it consists of changed, and whether
// that differs from t.
func mapParts(t types.Type, change func(types.Type) (types.Type, bool)) (types.Type, bool) {
	switch t := t.(type) {
	case interface { // an alias or a defined type
		types.Type
		TypeArgs() *types.TypeList
		Obj() *types.TypeName
	}:
		args, changed := make([]types.Type, t.TypeArgs().Len()), false
		for i := range args {
			arg, ok := change(t.TypeArgs().At(i))
			args[i], changed = arg, changed || ok
		}
		if changed {
			if instance, err := types.Instantiate(nil, t.Obj().Type(), args, false); err == nil {
				return instance, true
			}
		}
	case *types.Pointer:
		elem, changed := change(t.Elem())
		if changed {
			return types.NewPointer(elem), true
		}
	case *types.Slice:
		elem, changed := change(t.Elem())
		if changed {
			return types.NewSlice(elem), true
		}
	case *types.Array:
		elem, changed := change(t.Elem())
		if changed {
			return types.NewArray(elem, t.Len()), true
		}
	case *types.Map:
		key, keyChanged := change(t.Key())
		elem, changed := change(t.Elem())
		if changed || keyChanged {
			return types.NewMap(key, elem), true
		}
	case *types.Chan:
		elem, changed := change(t.Elem())
		if changed {
			return types.NewChan(t.Dir(), elem), true
		}
	case *types.Tuple:
		vars, changed := make([]*types.Var, t.Len()), false
		for i := range vars {
			v := t.At(i)
			vars[i] = v
			if typ, ok := change(v.Type()); ok {
				vars[i], changed = types.NewParam(v.Pos(), v.Pkg(), v.Name(), typ), true
			}
		}
		if changed {
			return types.NewTuple(vars...), true
		}
	case *types.Signature:
		params, paramsChanged := mapParts(t.Params(), change)
		results, changed := mapParts(t.Results(), change)
		if changed || paramsChanged {
			return types.NewSignatureType(nil, nil, nil, params.(*types.Tuple), results.(*types.Tuple), t.Variadic()), true
		}
	case *types.Struct:
		fields, tags, changed := make([]*types.Var, t.NumFields()), make([]string, t.NumFields()), false
		for i := range fields {
			f := t.Field(i)
			fields[i], tags[i] = f, t.Tag(i)
			if typ, ok := change(f.Type()); ok {
				fields[i], changed = types.NewField(f.Pos(), f.Pkg(), f.Name(), typ, f.Embedded()), true
			}
		}
		if changed {
			return types.NewStruct(fields, tags), true
		}
	}
	return t, false
}

// Substitute returns t with args in the place of the type parameters that it is
// written with, and whether that differs from t. It leaves t alone if the tag of
// a struct in it names one of them, as no client type says what that is then. A
// type or an alias that a function declares keeps the parameters of the function.
func Substitute(t types.Type, args map[*types.TypeParam]types.Type) (types.Type, bool) {
	names := make(map[string]bool, len(args))
	for param := range args {
		names[typeScriptIdentifier(param.Obj().Name())] = true
	}
	tagged := false
	var change func(t types.Type) (types.Type, bool)
	change = func(t types.Type) (types.Type, bool) {
		switch t := t.(type) {
		case *types.TypeParam:
			arg, ok := args[t]
			return cmp.Or(arg, types.Type(t)), ok
		case *types.Struct:
			tagged = tagged || tagsName(t, names)
		}
		return mapParts(t, change)
	}
	substituted, changed := change(t)
	if tagged || !changed {
		return t, false
	}
	return substituted, true
}

// BindTags returns a with the parts of b that say what the parameters are that
// the tags of a struct name, as Event[User] does, where a does not say it. Both
// are one Go type, which does not hold that.
func BindTags(a, b types.Type) types.Type { return bindTags(a, b, make(map[[2]types.Type]types.Type)) }

// bindTags is BindTags, with the results so far in done.
func bindTags(a, b types.Type, done map[[2]types.Type]types.Type) (bound types.Type) {
	pair := [2]types.Type{a, b}
	if known := done[pair]; known != nil {
		return known
	}
	defer func() { done[pair] = bound }()
	if !bindsTags(b) {
		return a
	}
	from, to := withoutAlias(b), withoutAlias(a)
	x, tagged := to.(*types.Alias)
	y, both := from.(*types.Alias)
	switch {
	case tagged && !(both && x.Origin() == y.Origin()):
		return a
	case both && !tagged:
		return b
	}
	var parts []types.Type
	mapParts(from, func(part types.Type) (types.Type, bool) {
		parts = append(parts, part)
		return part, false
	})
	bound, changed := mapParts(to, func(part types.Type) (types.Type, bool) {
		other := parts[0]
		parts = parts[1:]
		if tagged && !types.Identical(part, other) { // an argument that only the tags name
			return part, false
		}
		bound := bindTags(part, other, done)
		return bound, bound != part
	})
	if !changed {
		return a
	}
	return bound
}

// openParameter returns a type that stands for every argument the parameter at
// index i can have. It is mapped to what each of them is in TypeScript.
func (m *Mapper) openParameter(params *types.TypeParamList, i int, body types.Type) types.Type {
	bound := parameterBound(params, i, body)
	// The name tells instances of an alias apart, as typeIDs writes it.
	open := types.NewTypeParam(types.NewTypeName(token.NoPos, nil, "any "+Print(bound), nil), types.NewInterfaceType(nil, nil))
	m.open[open] = bound
	return open
}

// parameterBound returns the TypeScript constraint of the parameter at index
// i, or unknown for one without.
func parameterBound(params *types.TypeParamList, i int, body types.Type) Type {
	return openBound(typeParamBounds(params, body)[i])
}

func openBound(bound Type) Type {
	union, ok := bound.(Union)
	switch {
	case bound == nil:
		return Prim{Name: "unknown"}
	case ok && len(union.Members) == 1:
		return union.Members[0]
	}
	return bound
}

// joinBounds returns a type that holds every value of a and of b.
func joinBounds(a, b Type) Type {
	set := typeSet{kinds: make(map[string]bool)}
	for _, bound := range []Type{a, b} {
		members := []Type{bound}
		if union, ok := bound.(Union); ok {
			members = union.Members
		}
		for _, member := range members {
			kind, ok := member.(Prim)
			if !ok || kind.Name == "unknown" {
				return Prim{Name: "unknown"}
			}
			set.kinds[kind.Name] = true
		}
	}
	return openBound(set.typeScript())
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

// typeParamBounds returns the TypeScript constraint each type parameter of a
// generic declaration needs, in declaration order, with nil for a parameter
// TypeScript may leave unconstrained. body is the declaration's underlying
// type; its uses of a parameter decide what an unrestricted one needs.
//
// Go constrains a parameter by a type set. The union of the set's basic kinds
// keeps every TypeScript use of the parameter well-formed, in particular a
// mapped-type key, which TypeScript restricts to string and number. A set
// that names no types, such as any or comparable, or one with a term no basic
// TypeScript type covers, constrains the parameter only where the declaration
// uses it as a map key: JSON keys are strings or integers, so the parameter
// admits what a non-generic map key does.
func typeParamBounds(params *types.TypeParamList, body types.Type) []Type {
	if params.Len() == 0 {
		return nil
	}
	bounds := make([]Type, params.Len())
	for i := range params.Len() {
		param := params.At(i)
		if set := constraintTypeSet(param.Constraint()); set.exact() {
			bounds[i] = set.typeScript()
		} else if usesAsMapKey(body, param, make(map[keyUse]bool)) {
			bounds[i] = Union{Members: []Type{Prim{Name: "string"}, Prim{Name: "number"}}}
		}
	}
	return bounds
}

// typeSet is the part of a constraint's type set a TypeScript constraint can
// express.
type typeSet struct {
	kinds      map[string]bool // TypeScript types of the terms seen so far
	restricted bool            // the constraint names types; false for any and comparable
	covered    bool            // every term maps to a basic TypeScript type
}

func (s typeSet) exact() bool { return s.restricted && s.covered && len(s.kinds) > 0 }

func (s typeSet) typeScript() Type {
	var parts []Type
	for _, kind := range []string{"string", "number", "boolean"} {
		if s.kinds[kind] {
			parts = append(parts, Prim{Name: kind})
		}
	}
	return Union{Members: parts}
}

// intersect narrows s by another embedded element of the same constraint.
func (s typeSet) intersect(o typeSet) typeSet {
	covered := s.covered && o.covered
	switch {
	case !o.restricted:
		s.covered = covered
		return s
	case !s.restricted:
		o.covered = covered
		return o
	}
	kinds := make(map[string]bool)
	for kind := range s.kinds {
		if o.kinds[kind] {
			kinds[kind] = true
		}
	}
	return typeSet{kinds: kinds, restricted: true, covered: covered}
}

// constraintTypeSet describes the type set of a constraint, an interface whose
// embedded elements intersect.
func constraintTypeSet(t types.Type) typeSet {
	iface, ok := t.Underlying().(*types.Interface)
	if !ok {
		return typeSet{}
	}
	set := typeSet{covered: true}
	for i := range iface.NumEmbeddeds() {
		set = set.intersect(embeddedTypeSet(iface.EmbeddedType(i)))
	}
	return set
}

// embeddedTypeSet describes one embedded element: an interface whose own
// type set applies, a union of terms, or a single term, which go/types
// embeds without a union.
func embeddedTypeSet(t types.Type) typeSet {
	if _, ok := t.Underlying().(*types.Interface); ok {
		return constraintTypeSet(t)
	}
	set := typeSet{kinds: make(map[string]bool), restricted: true, covered: true}
	union, ok := t.(*types.Union)
	if !ok {
		return set.addTerm(t)
	}
	for i := range union.Len() {
		if set = set.addTerm(union.Term(i).Type()); !set.restricted {
			break
		}
	}
	return set
}

// addTerm widens s by one term. An interface term contributes its own type
// set; an unrestricted one makes the whole union unrestricted.
func (s typeSet) addTerm(term types.Type) typeSet {
	if _, ok := term.Underlying().(*types.Interface); ok {
		inner := constraintTypeSet(term)
		if !inner.restricted {
			return typeSet{}
		}
		for kind := range inner.kinds {
			s.kinds[kind] = true
		}
		s.covered = s.covered && inner.covered
		return s
	}
	if kind := basicTypeScript(term); kind != "" {
		s.kinds[kind] = true
	} else {
		s.covered = false
	}
	return s
}

// basicTypeScript names the TypeScript type of a basic Go kind, or "" for a
// kind with no basic TypeScript counterpart.
func basicTypeScript(t types.Type) string {
	basic, ok := t.Underlying().(*types.Basic)
	if !ok {
		return ""
	}
	switch info := basic.Info(); {
	case info&types.IsString != 0:
		return "string"
	case info&(types.IsInteger|types.IsFloat) != 0:
		return "number"
	case info&types.IsBoolean != 0:
		return "boolean"
	}
	return ""
}

// keyUse records a visited type together with the parameter searched for, so
// a recursive declaration terminates without hiding a second parameter.
type keyUse struct {
	t     types.Type
	param *types.TypeParam
}

// usesAsMapKey reports whether t uses param as a map key, directly or as the
// argument of an instantiation whose own parameter is one.
func usesAsMapKey(t types.Type, param *types.TypeParam, seen map[keyUse]bool) bool {
	t = types.Unalias(t)
	use := keyUse{t, param}
	if seen[use] {
		return false
	}
	seen[use] = true
	switch t := t.(type) {
	case *types.Map:
		return types.Identical(t.Key(), param) || usesAsMapKey(t.Key(), param, seen) || usesAsMapKey(t.Elem(), param, seen)
	case *types.Pointer:
		return usesAsMapKey(t.Elem(), param, seen)
	case *types.Slice:
		return usesAsMapKey(t.Elem(), param, seen)
	case *types.Array:
		return usesAsMapKey(t.Elem(), param, seen)
	case *types.Struct:
		for i := range t.NumFields() {
			if usesAsMapKey(t.Field(i).Type(), param, seen) {
				return true
			}
		}
	case *types.Named:
		args, origin := t.TypeArgs(), t.Origin()
		for i := range args.Len() {
			if !types.Identical(args.At(i), param) {
				if usesAsMapKey(args.At(i), param, seen) {
					return true
				}
				continue
			}
			if usesAsMapKey(origin.Underlying(), origin.TypeParams().At(i), seen) {
				return true
			}
		}
	}
	return false
}
