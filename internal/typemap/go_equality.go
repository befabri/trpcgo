package typemap

import (
	"go/types"
	"reflect"
	"slices"
	"strings"
)

// GoEqualityType describes Go == after validator's single pointer dereference.
// It is independent of TS naming: distinct Go types can share a TS expression.
// Error applies to whole-value equality; Fields remain available for unique=Field
// even when another, unselected field makes the struct noncomparable.
type GoEqualityType struct {
	Kind          string
	Length        int64 // Fixed arrays need their Go zero shape for omitted fields.
	Pointer       bool
	EmptySentinel bool // unnamed struct{} equals validator's sentinel for nil.
	Error         string
	// ByMethod reports that a method makes the value, or a part of it, with a
	// pointer inside, so that only the server knows which values are equal.
	ByMethod bool
	Element  *GoEqualityType
	Fields   []GoEqualityField
}

// holdsMethod reports whether the value holds, in place, one that a method of
// its type writes. Its zero is a string or JSON that only the method knows.
func (d *GoEqualityType) holdsMethod() bool {
	if d == nil || d.Pointer {
		return false
	}
	return ByMethod(d.Kind) || d.Element.holdsMethod() || slices.ContainsFunc(d.Fields, func(f GoEqualityField) bool { return f.Type.holdsMethod() })
}

type GoEqualityField struct {
	GoName     string
	JSONName   string
	JSONString bool
	Selectable bool
	Type       *GoEqualityType
}

// DescribeEquality describes how Go compares values of type t.
func DescribeEquality(root types.Type) *GoEqualityType {
	const nested = "nested Go pointer identity cannot be represented from JSON"
	active := make(map[types.Type]bool)
	var describe func(types.Type, int) *GoEqualityType
	// pointers counts the pointers followed to reach t.
	describe = func(t types.Type, pointers int) *GoEqualityType {
		d := &GoEqualityType{}
		if element, pointer := dereferenced(t); pointer {
			d.Pointer, t = true, element
			if _, pointer := dereferenced(t); pointer {
				d.Error = "Go pointer identity after validator's single dereference cannot be represented from JSON"
				return d
			}
			// The root and a field selected from it can be pointers. What
			// a pointer behind both holds cannot be compared, and
			// following it would visit every path between structs that
			// refer to each other.
			if pointers == 2 {
				d.Kind, d.Error = goKind(t), nested
				return d
			}
			pointers++
		}
		d.Kind = goKind(t)
		if active[t] {
			d.Error = "recursive Go pointer identity cannot be represented from JSON"
			return d
		}
		active[t] = true
		defer delete(active, t)
		if !types.Comparable(t) {
			d.Error = "noncomparable Go values panic in validator unique"
		}
		switch d.Kind {
		case KindText, KindJSON:
			// A method reads equal values from equal JSON, unless Go compares a
			// pointer in them. Two spellings of one value count as two.
			d.ByMethod = holdsPointer(t)
		case "string", "bool", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
		case "array":
			array := t.Underlying().(*types.Array)
			d.Length = array.Len()
			d.Element = describe(array.Elem(), pointers)
			d.ByMethod = d.Element.ByMethod
			if d.Element.Pointer {
				d.Error = nested
			} else if d.Element.Error != "" {
				d.Error = d.Element.Error
			}
		case "struct":
			_, unnamed := types.Unalias(t).(*types.Struct)
			own := t.Underlying().(*types.Struct)
			d.EmptySentinel = unnamed && own.NumFields() == 0
			selection := make(map[string]bool)
			fields, _, _, _ := collectJSONFields(t, fieldCollector{mapField: func(owner types.Type, index int, name string, _ bool, _ tsTypeTag, _ bool) Field {
				st := owner.Underlying().(*types.Struct)
				field, tag := st.Field(index), st.Tag(index)
				object, path, _ := types.LookupFieldOrMethod(t, false, nil, field.Name())
				selected, selectable := object.(*types.Var)
				selectedOwner := t
				for _, parent := range path[:max(0, len(path)-1)] {
					selectedOwner, _, _ = embeddedStruct(selectedOwner.Underlying().(*types.Struct).Field(parent).Type())
				}
				if selectable && selected.Exported() && selectedOwner == owner && path[len(path)-1] == index {
					// A field that it hides can have the same names.
					selection[field.Name()+"\x00"+name] = true
				}
				child := describe(field.Type(), pointers)
				quoted := jsonStringOption(tag, child.Kind)
				if quoted && child.Kind == "json.Number" {
					// A quoted Number keeps the text Go compares; a wire number
					// cannot tell 1 from 1.0 once JavaScript has parsed it.
					child.Error = ""
				}
				if parseZodOmitTag(tag) {
					child.Error = "zod_omit hides a Go equality field"
				}
				return Field{Tree: Prim{Go: &GoInfo{Equality: child}}, Name: name, GoName: field.Name(), JSONString: quoted}
			}}, false)
			for _, field := range fields {
				if len(field.WhenAnyPresent) > 0 {
					field.Go().Equality.Error = "field selection through a nil embedded Go pointer can panic"
				}
				selectable := selection[field.GoName+"\x00"+field.Name]
				d.Fields = append(d.Fields, GoEqualityField{GoName: field.GoName, JSONName: field.Name, JSONString: field.JSONString, Selectable: selectable, Type: field.Go().Equality})
				d.ByMethod = d.ByMethod || field.Go().Equality.ByMethod
				if field.Go().Equality.Pointer {
					d.Error = nested
				} else if field.Go().Equality.Error != "" {
					d.Error = field.Go().Equality.Error
				}
			}
			// Removed TS properties can still be populated by the Go JSON decoder.
			for i := range own.NumFields() {
				tag := reflect.StructTag(own.Tag(i))
				jsonName, _, _ := strings.Cut(tag.Get("json"), ",")
				if !own.Field(i).Exported() || jsonName == "-" {
					continue
				}
				if isPointer(own.Field(i).Type()) {
					d.Error = nested
				}
				if parseZodOmitTag(string(tag)) || tag.Get("tstype") == "-" {
					d.Error = "schema omission hides a Go equality field"
				}
			}
		default:
			if d.Error == "" {
				d.Error = "Go equality for " + d.Kind + " cannot be represented from JSON"
			}
		}
		return d
	}
	return describe(root, 0)
}

func cloneGoEquality(t *GoEqualityType) *GoEqualityType {
	if t == nil {
		return nil
	}
	clone := *t
	clone.Element = cloneGoEquality(t.Element)
	clone.Fields = make([]GoEqualityField, len(t.Fields))
	for index, field := range t.Fields {
		clone.Fields[index] = field
		clone.Fields[index].Type = cloneGoEquality(field.Type)
	}
	return &clone
}

// dereferenced returns the type t points to, or t.
func dereferenced(t types.Type) (types.Type, bool) {
	p, ok := t.Underlying().(*types.Pointer)
	if ok {
		return p.Elem(), true
	}
	return t, false
}
