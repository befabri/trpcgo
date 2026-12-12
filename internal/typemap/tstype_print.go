package typemap

import (
	"fmt"
	"strings"
)

// A Printer writes types as TypeScript.
type Printer struct {
	// Name returns the name a reference is written with. A nil Name writes
	// the reference's ID.
	Name     func(Ref) string
	Override func(name string) string // Name a free type reference in a tstype tag.
	// Zod writes a reference as the type its schema validates. A tstype tag
	// is still written as it stands.
	Zod bool
}

// Print returns t as TypeScript.
func (p Printer) Print(t Type) string {
	switch t := t.(type) {
	case Prim:
		return t.Name
	case Lit:
		return t.Value
	case Param:
		return t.Name
	case Ref:
		if p.Zod {
			if t.Zod != nil {
				return p.Print(t.Zod)
			}
			// The declaration itself, with the arguments it is written with.
			p.Zod = false
		}
		name := t.DisplayName()
		if p.Name != nil {
			name = p.Name(t)
		}
		if len(t.Args) == 0 {
			return name
		}
		return name + "<" + p.list(t.Args, ", ") + ">"
	case Array:
		elem := p.Print(t.Elem)
		// The brackets bind tighter than the bar of a union.
		if _, union := t.Elem.(Union); union {
			elem = "(" + elem + ")"
		}
		return elem + "[]"
	case Record:
		record := "Record<" + p.Print(t.Key) + ", " + p.Print(t.Value) + ">"
		if t.Partial {
			return "Partial<" + record + ">"
		}
		return record
	case Object:
		// An object type without members accepts any value that is not
		// null. A record without keys accepts only the empty object.
		if len(t.Fields) == 0 {
			return "Record<string, never>"
		}
		members := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			members[i] = propertyDeclaration(f, p.Print(f.Tree))
		}
		return "{ " + strings.Join(members, "; ") + " }"
	case Union:
		return p.list(t.Members, " | ")
	case Opaque:
		if p.Override == nil && len(t.Arguments) == 0 {
			return t.Source
		}
		return RenameTypeScriptTypeReferences(t.Source, func(name string) string {
			if arg, ok := t.Arguments[name]; ok {
				return p.Print(arg)
			}
			if p.Override != nil {
				return p.Override(name)
			}
			return name
		})
	case Extend:
		base := p.Print(t.Base)
		if t.Partial {
			return "Partial<" + base + ">"
		}
		return base
	}
	panic(fmt.Sprintf("typemap: no TypeScript for %T", t))
}

func (p Printer) list(types []Type, separator string) string {
	parts := make([]string, len(types))
	for i, t := range types {
		parts[i] = p.Print(t)
	}
	return strings.Join(parts, separator)
}

// Print writes a type with the display names assigned by ResolveType.
func Print(t Type) string { return Printer{}.Print(t) }

func PrintZod(t Type) string { return Printer{Zod: true}.Print(Validated(t)) }

// Alias writes a record as a direct object type at a declaration boundary.
// TypeScript rejects a recursive alias that instantiates Record with itself.
func (p Printer) Alias(t Type) string {
	r, ok := t.(Record)
	if !ok {
		return p.Print(t)
	}
	key, value := p.Print(r.Key), p.Print(r.Value)
	if k, ok := r.Key.(Prim); ok && !r.Partial && (k.Name == "string" || k.Name == "number") {
		return "{ [key: " + key + "]: " + value + " }"
	}
	optional := ""
	if r.Partial {
		optional = "?"
	}
	return "{ [key in " + key + "]" + optional + ": " + value + " }"
}

// Property prints one member of a declaration.
func (p Printer) Property(f Field) string { return propertyDeclaration(f, p.Print(f.Tree)) }
