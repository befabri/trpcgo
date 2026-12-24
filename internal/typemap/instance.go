package typemap

import (
	"cmp"
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// InstanceID identifies t and its type arguments. It must distinguish Go
// arguments even when they generate the same TypeScript type (int8 and int16),
// and ignore aliases even inside composite arguments. The spelling is the one
// the Go compiler records in reflect.Type.Name, which the names of schemas are
// made from and by which tests find a type of the running program.
func InstanceID(t *types.Named) string { return typeIDs{declared: TypeID}.of(t) }

// TypeString returns the text that reflect.Type.String has for t. Types of one
// name in packages of one name share it, so it identifies none of them.
func TypeString(t types.Type) string {
	return typeIDs{short: true, declared: func(obj types.Object) string {
		if pkg := obj.Pkg(); pkg != nil {
			return pkg.Name() + "." + obj.Name()
		}
		return obj.Name()
	}}.of(t)
}

// typeIDs identifies types by the declarations in them.
type typeIDs struct {
	// declared identifies a declaration.
	declared func(types.Object) string
	// written leaves an alias by its name, as the source has it.
	written bool
	// short leaves out what TypeString does not have.
	short bool
}

func (ids typeIDs) instance(obj *types.TypeName, args *types.TypeList) string {
	id := ids.declared(obj)
	if args.Len() == 0 {
		return id
	}
	if ids.short { // The name of an instance has its arguments in full.
		ids = typeIDs{declared: TypeID}
	}
	var list []string
	for a := range args.Types() {
		list = append(list, ids.of(a))
	}
	return id + "[" + strings.Join(list, ",") + "]"
}

// typeID is TypeID with the place of the declaration for a type that a function
// declares: functions of a package may each declare one of the same name, and the
// package another. IDs sort in the order of the source.
func (m *Mapper) typeID(obj types.Object) string {
	id, known := m.ids[obj]
	if !known {
		id = TypeID(obj) + placeInFunction(obj)
		m.ids[obj] = id
	}
	return id
}

// placeInFunction returns the file of obj in its package and the offset there if
// a function declares it, and "" otherwise.
func placeInFunction(obj types.Object) string {
	pkg, file := obj.Pkg(), obj.Parent()
	if pkg == nil || file == nil || file == pkg.Scope() {
		return ""
	}
	for file.Parent() != pkg.Scope() {
		file = file.Parent()
	}
	return fmt.Sprintf("\u00b7%05d.%09d", slices.Index(slices.Collect(pkg.Scope().Children()), file), obj.Pos()-file.Pos())
}

// numberedIDs returns the IDs that the names of schemas are made from. The place
// of a type changes with every edit above it, so types of one name have a number
// here, as in displayNames.
func (m *Mapper) numberedIDs() typeIDs {
	numbered, count := make(map[types.Object]string, len(m.ids)), make(map[string]int)
	for _, obj := range slices.SortedFunc(maps.Keys(m.ids), func(a, b types.Object) int { return cmp.Compare(m.ids[a], m.ids[b]) }) {
		if obj.(*types.TypeName).IsAlias() {
			continue // An instance has what the alias stands for.
		}
		id := TypeID(obj)
		numbered[obj] = id
		if count[id]++; count[id] > 1 {
			numbered[obj] += "\u00b7" + strconv.Itoa(count[id]) // as Go writes such a name
		}
	}
	return typeIDs{declared: func(obj types.Object) string { return numbered[obj] }}
}

func (m *Mapper) instanceID(t *types.Named) string { return typeIDs{declared: m.typeID}.of(t) }

// aliasInstanceID identifies an instantiation of a generic alias by its Go
// type arguments as written. Unlike InstanceID it leaves an alias among them
// by its name: an alias of a struct that holds its argument twice would
// double the identity at every level of nesting.
func (m *Mapper) aliasInstanceID(t *types.Alias) string {
	return typeIDs{declared: m.typeID, written: true}.of(t)
}

func (ids typeIDs) of(t types.Type) string {
	if alias, ok := t.(*types.Alias); ok && ids.written {
		return ids.instance(alias.Obj(), alias.TypeArgs())
	}
	switch t := types.Unalias(t).(type) {
	case *types.Named:
		return ids.instance(t.Obj(), t.TypeArgs())
	case *types.Basic:
		return types.Typ[t.Kind()].String()
	case *types.Pointer:
		return "*" + ids.of(t.Elem())
	case *types.Slice:
		return "[]" + ids.of(t.Elem())
	case *types.Array:
		return "[" + strconv.FormatInt(t.Len(), 10) + "]" + ids.of(t.Elem())
	case *types.Map:
		return "map[" + ids.of(t.Key()) + "]" + ids.of(t.Elem())
	case *types.Chan:
		elem := ids.of(t.Elem())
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
		return "func" + ids.signature(t)
	case *types.Interface:
		var methods []string
		for m := range t.Methods() {
			methods = append(methods, memberID(m)+ids.signature(m.Type().(*types.Signature)))
		}
		return compositeID("interface", methods)
	case *types.Struct:
		var fields []string
		for i := range t.NumFields() {
			f := t.Field(i)
			name, typ := memberID(f), ids.of(f.Type())
			switch {
			case ids.short && f.Embedded():
				name = ""
			case ids.short:
				name = f.Name()
			case f.Embedded():
				// The compiler retains the embedded name when it differs
				// from the type's name (an alias or generic instance).
				base := types.Unalias(f.Type())
				if ptr, ok := base.(*types.Pointer); ok {
					base = types.Unalias(ptr.Elem())
				}
				if n, ok := base.(*types.Named); ok && n.TypeArgs().Len() == 0 && memberID(n.Obj()) == name {
					name = ""
				} else if name == ids.of(base) {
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

func (ids typeIDs) signature(t *types.Signature) string {
	tuple := func(list *types.Tuple, variadic bool) string {
		var args []string
		for i := range list.Len() {
			v := list.At(i)
			arg := ids.of(v.Type())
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
		return sig + " " + ids.of(t.Results().At(0).Type())
	default:
		return sig + " " + tuple(t.Results(), false)
	}
}
