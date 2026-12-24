package typemap

import (
	"fmt"
	"maps"
	"slices"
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
		return t.instantiate(func(name string) string {
			if arg, ok := t.Arguments[name]; ok {
				// Whatever stands beside the name in the tag binds tighter
				// than the bar of a union.
				if _, union := arg.(Union); union && t.Source != name {
					return "(" + p.Print(arg) + ")"
				}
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

// TypeScript instantiates a type parameter in two places where the text of
// its argument means something else. A mapped type over keyof T preserves
// arrays: substituting number[] directly would also map the array's length
// and methods. A conditional type that tests T alone distributes over a
// union: substituting boolean directly tests the union as a whole. Let
// TypeScript bind T with infer there instead. The tuple keeps the argument
// intact even if it is a union. The argument also constrains the inferred
// type, so a key of type T stays valid in Record<T, ...>.
func (t Opaque) instantiate(rename func(string) string) string {
	scope := readTypeScope(t.Source, typeTokens(t.Source))
	if len(t.Arguments) == 0 {
		return scope.rename(rename)
	}
	var params []string
	for i, tok := range scope.tokens {
		if !scope.mappedOperand(i) && !scope.conditionalOperand(i) || !scope.refersOutside(i) {
			continue
		}
		name := t.Source[tok.start:tok.end]
		arg := t.Arguments[name]
		if _, param := arg.(Param); param || arg == nil || slices.Contains(params, name) {
			continue
		}
		params = append(params, name)
	}
	if len(params) == 0 {
		return scope.rename(rename)
	}

	// A constraint may itself refer to T. Give the inferred parameters
	// fresh names, including with respect to the substituted arguments.
	taken := TypeScriptIdentifiers(t.Source)
	names := make(map[string]string)
	for i, tok := range scope.tokens {
		name := t.Source[tok.start:tok.end]
		if scope.refersOutside(i) && names[name] == "" {
			names[name] = rename(name)
			maps.Copy(taken, TypeScriptIdentifiers(names[name]))
		}
	}
	var args, inferred []string
	for _, name := range params {
		local := "$" + name
		for taken[local] {
			local = "$" + local
		}
		arg := names[name]
		taken[local], names[name] = true, local
		args = append(args, arg)
		inferred = append(inferred, "infer "+local+" extends "+arg)
	}
	body := scope.rename(func(name string) string { return names[name] })
	return "([" + strings.Join(args, ", ") + "] extends [" + strings.Join(inferred, ", ") + "] ? (" + body + ") : never)"
}

func (p Printer) list(types []Type, separator string) string {
	parts := make([]string, len(types))
	for i, t := range types {
		parts[i] = p.Print(t)
	}
	return strings.Join(parts, separator)
}

// Print writes a type with the display names assigned by resolveType.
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
