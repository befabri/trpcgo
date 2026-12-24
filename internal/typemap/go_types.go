package typemap

import (
	"cmp"
	"go/types"
	"slices"
)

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
