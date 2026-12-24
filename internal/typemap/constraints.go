package typemap

import (
	"go/token"
	"go/types"
	"slices"
)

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
		} else if usesAsMapKey(body, param, false, make(map[keyUse]bool)) {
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

// keyUse is a question about param in t that was asked already.
type keyUse struct {
	t      types.Type
	param  *types.TypeParam
	hidden bool
}

// usesAsMapKey reports whether t uses param as a map key, directly or as the
// argument of an instance whose own parameter is one. A field that the client
// does not see counts only if hidden is set.
func usesAsMapKey(t types.Type, param *types.TypeParam, hidden bool, seen map[keyUse]bool) bool {
	use := keyUse{t, param, hidden}
	if seen[use] {
		return false
	}
	seen[use] = true
	parts := partsOf(t)
	switch t := t.(type) {
	case *types.Chan, *types.Signature: // JSON has neither.
		return false
	case *types.Alias:
		parts = append(parts, types.Unalias(t))
	case *types.Map:
		if types.Identical(t.Key(), param) {
			return true
		}
	case *types.Struct:
		// The text of a tag may use the parameter as a key, as Record<K, V> does. Then
		// the maps say whether it can be one, also those that only Go sees.
		if hidden = hidden || isNamedByTag(t, param, make(map[keyUse]bool)); !hidden {
			parts = shownTypes(t)
		}
	}
	return anyParameter(t, param, func(body types.Type, own *types.TypeParam) bool { return usesAsMapKey(body, own, hidden, seen) }) ||
		slices.ContainsFunc(parts, func(part types.Type) bool { return usesAsMapKey(part, param, hidden, seen) })
}

// isNamedByTag reports whether a tstype tag names param, one of a struct in t or
// of one that such a struct embeds.
func isNamedByTag(t types.Type, param *types.TypeParam, seen map[keyUse]bool) bool {
	use := keyUse{t: t, param: param}
	if seen[use] {
		return false
	}
	seen[use] = true
	if st, ok := t.(*types.Struct); ok {
		if tagsName(st, map[string]bool{typeScriptIdentifier(param.Obj().Name()): true}) {
			return true
		}
		for field := range st.Fields() {
			base, _, _ := embeddedStruct(field.Type())
			if field.Embedded() && anyParameter(base, param, func(body types.Type, own *types.TypeParam) bool { return isNamedByTag(body, own, seen) }) {
				return true
			}
		}
	}
	return slices.ContainsFunc(partsOf(t), func(part types.Type) bool { return isNamedByTag(part, param, seen) })
}

// anyParameter reports whether match holds for the body of the declaration that t
// is an instance of, and a parameter of that declaration for which t has param.
func anyParameter(t types.Type, param *types.TypeParam, match func(body types.Type, own *types.TypeParam) bool) bool {
	owner, ok := t.(genericOwner)
	if !ok {
		return false
	}
	for i := range owner.TypeArgs().Len() {
		if types.Identical(owner.TypeArgs().At(i), param) && match(genericBody(t), owner.TypeParams().At(i)) {
			return true
		}
	}
	return false
}
