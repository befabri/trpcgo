package typemap

import (
	"go/types"
	"strconv"
	"strings"
)

// InstanceID identifies t and its type arguments. It must distinguish Go
// arguments even when they generate the same TypeScript type (int8 and int16),
// and ignore aliases even inside composite arguments. The spelling is the one
// the Go compiler records in reflect.Type.Name, which the names of schemas are
// made from and by which tests find a type of the running program.
func InstanceID(t *types.Named) string {
	id := TypeID(t.Obj())
	if t.TypeArgs().Len() == 0 {
		return id
	}
	var args []string
	for a := range t.TypeArgs().Types() {
		args = append(args, argumentID(a))
	}
	return id + "[" + strings.Join(args, ",") + "]"
}

// aliasInstanceID identifies an instantiation of a generic alias by its Go
// type arguments as written. Unlike InstanceID it leaves an alias among them
// by its name: an alias of a struct that holds its argument twice would
// double the identity at every level of nesting.
func aliasInstanceID(t *types.Alias) string {
	return types.TypeString(t, func(p *types.Package) string { return p.Path() })
}

func argumentID(t types.Type) string {
	switch t := types.Unalias(t).(type) {
	case *types.Named:
		return InstanceID(t)
	case *types.Basic:
		return types.Typ[t.Kind()].String()
	case *types.Pointer:
		return "*" + argumentID(t.Elem())
	case *types.Slice:
		return "[]" + argumentID(t.Elem())
	case *types.Array:
		return "[" + strconv.FormatInt(t.Len(), 10) + "]" + argumentID(t.Elem())
	case *types.Map:
		return "map[" + argumentID(t.Key()) + "]" + argumentID(t.Elem())
	case *types.Chan:
		elem := argumentID(t.Elem())
		switch t.Dir() {
		case types.SendOnly:
			return "chan<- " + elem
		case types.RecvOnly:
			return "<-chan " + elem
		}
		if strings.HasPrefix(elem, "<-chan ") {
			elem = "(" + elem + ")"
		}
		return "chan " + elem
	case *types.Signature:
		return "func" + signatureID(t)
	case *types.Interface:
		var methods []string
		for m := range t.Methods() {
			methods = append(methods, memberID(m)+signatureID(m.Type().(*types.Signature)))
		}
		return compositeID("interface", methods)
	case *types.Struct:
		var fields []string
		for i := range t.NumFields() {
			f := t.Field(i)
			name, typ := memberID(f), argumentID(f.Type())
			if f.Embedded() {
				// The compiler retains the embedded name when it differs
				// from the type's name (an alias or generic instance).
				base := types.Unalias(f.Type())
				if ptr, ok := base.(*types.Pointer); ok {
					base = types.Unalias(ptr.Elem())
				}
				if n, ok := base.(*types.Named); ok && n.TypeArgs().Len() == 0 && memberID(n.Obj()) == name {
					name = ""
				} else if name == argumentID(base) {
					name = ""
				} else {
					name += " ="
				}
			}
			if name != "" {
				typ = name + " " + typ
			}
			if tag := t.Tag(i); tag != "" {
				typ += " " + strconv.Quote(tag)
			}
			fields = append(fields, typ)
		}
		return compositeID("struct", fields)
	}
	return types.TypeString(t, nil)
}

func memberID(obj types.Object) string {
	// The compiler qualifies every unexported member, even a blank field.
	if obj.Exported() {
		return obj.Name()
	}
	return TypeID(obj)
}

func compositeID(kind string, members []string) string {
	if len(members) == 0 {
		return kind + " {}"
	}
	return kind + " { " + strings.Join(members, "; ") + " }"
}

func signatureID(t *types.Signature) string {
	tuple := func(list *types.Tuple, variadic bool) string {
		var args []string
		for i := range list.Len() {
			v := list.At(i)
			arg := argumentID(v.Type())
			if variadic && i == list.Len()-1 {
				arg = "..." + strings.TrimPrefix(arg, "[]")
			}
			args = append(args, arg)
		}
		return "(" + strings.Join(args, ", ") + ")"
	}
	sig := tuple(t.Params(), t.Variadic())
	switch t.Results().Len() {
	case 0:
		return sig
	case 1:
		return sig + " " + argumentID(t.Results().At(0).Type())
	default:
		return sig + " " + tuple(t.Results(), false)
	}
}
