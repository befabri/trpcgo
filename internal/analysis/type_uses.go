package analysis

import (
	"go/ast"
	"go/types"
	"slices"

	"github.com/befabri/trpcgo/internal/typemap"
)

// typeArguments is what one use of a generic function, method or type gives its
// type parameters.
type typeArguments map[*types.TypeParam]types.Type

// give adds args for params, and returns given, which may be nil before.
func (given typeArguments) give(params *types.TypeParamList, args *types.TypeList) typeArguments {
	for i := range min(params.Len(), args.Len()) {
		if given == nil {
			given = make(typeArguments)
		}
		given[params.At(i)] = args.At(i)
	}
	return given
}

// argumentsOfTypes returns what name gives to the type parameters of the
// function, the receiver of the method, or the type that it stands for.
func argumentsOfTypes(name *ast.Ident, info *types.Info) (given typeArguments) {
	instance := info.Instances[name]
	switch obj := info.Uses[name].(type) {
	case *types.Func:
		given = given.give(obj.Signature().TypeParams(), instance.TypeArgs)
		if recv := obj.Signature().Recv(); recv != nil {
			t := types.Unalias(recv.Type())
			if ptr, ok := t.(*types.Pointer); ok {
				t = types.Unalias(ptr.Elem())
			}
			if named, ok := t.(*types.Named); ok {
				given = given.give(obj.Origin().Signature().RecvTypeParams(), named.TypeArgs())
			}
		}
	case *types.TypeName:
		switch t := obj.Type().(type) {
		case *types.Alias:
			given = given.give(t.TypeParams(), instance.TypeArgs)
		case *types.Named:
			given = given.give(t.TypeParams(), instance.TypeArgs)
		}
	}
	return given
}

// methodUse is a method of a type that is written with type arguments.
type methodUse struct {
	method *types.Func
	args   typeArguments // of the parameters that the receiver has
}

// methodsOf returns the methods of the type that name stands for, if it is
// written with type arguments.
func methodsOf(name *ast.Ident, info *types.Info) []methodUse {
	instance, ok := info.Instances[name]
	if !ok {
		return nil
	}
	named, ok := types.Unalias(instance.Type).(*types.Named)
	if !ok {
		return nil
	}
	var uses []methodUse
	for method := range named.Origin().Methods() {
		uses = append(uses, methodUse{method, typeArguments(nil).give(method.Signature().RecvTypeParams(), named.TypeArgs())})
	}
	return uses
}

// use adds what one use gives to type parameters.
func (f *optionFlow) use(args typeArguments) {
	for param := range args {
		f.typeUses[param] = append(f.typeUses[param], &args)
	}
}

// instances returns t as each use of the generic functions, methods and types
// around it has it. It returns t itself, too, where nothing says what a type
// parameter is, and where there is no last instance. There may be more than it
// returns if all is false.
func (f *optionFlow) instances(t types.Type) (closed []types.Type, all bool) {
	type instance struct {
		types.Type
		through []*typeArguments // the uses that led to it
	}
	most := 1000 // and as many as the program writes
	known := []instance{{Type: t}}
	named := map[string][]types.Type{types.TypeString(t, nil): {t}}
	for i := 0; i < len(known); i++ {
		from, used := known[i], false
		for _, param := range typemap.TypeParameters(from.Type) {
			if i == 0 {
				most += len(f.typeUses[param])
			}
			for _, use := range f.typeUses[param] {
				t, changed := typemap.Substitute(from.Type, *use)
				if !changed {
					continue
				}
				used = true
				// A function that calls itself with an alias of its type parameter
				// gives one Go type names without end, one for each use again.
				if slices.Contains(from.through, use) {
					if !slices.ContainsFunc(known, func(other instance) bool {
						return types.Identical(other.Type, t) && typemap.SameClient(other.Type, t)
					}) {
						closed = append(closed, known[0].Type)
					}
					continue
				}
				name := types.TypeString(t, nil)
				if slices.ContainsFunc(named[name], func(other types.Type) bool { return types.Identical(other, t) }) {
					continue
				}
				if len(known) == most {
					return closed, false
				}
				known = append(known, instance{t, append(slices.Clone(from.through), use)})
				named[name] = append(named[name], t)
			}
			if used { // A use gives all the parameters of its function an argument.
				break
			}
		}
		if !used {
			closed = append(closed, from.Type)
		}
	}
	if len(closed) == 0 { // Only the function itself calls it.
		closed = append(closed, t)
	}
	return closed, true
}

// maySatisfy reports whether a and b are the same types, whatever their type
// parameters are.
func maySatisfy(a, b *types.Tuple) bool {
	if a.Len() != b.Len() {
		return false
	}
	for i := range a.Len() {
		x, y := a.At(i).Type(), b.At(i).Type()
		if !types.Identical(x, y) && !typemap.ContainsTypeParameter(x) && !typemap.ContainsTypeParameter(y) {
			return false
		}
	}
	return true
}
