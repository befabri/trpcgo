package typemap

import (
	"go/types"
	"maps"
	"reflect"
	"slices"
)

// A Type is a TypeScript type the generator writes, kept as a tree until a
// [Printer] writes it.
type Type interface{ isType() }

// Prim is a type TypeScript names itself, such as string, unknown or null.
type Prim struct {
	Name string
	Go   *GoInfo
}

// Lit is a literal type. Value is the literal as TypeScript writes it,
// quotes included.
type Lit struct{ Value string }

// Param is a type parameter of the declaration the type stands in.
type Param struct {
	Name string
	Go   *GoInfo
}

// Ref refers to a generated declaration. The printer chooses the name ID is
// written with.
type Ref struct {
	Go   *GoInfo
	ID   string
	Name string // Display name assigned after collecting all declarations.
	Args []Type // Type arguments as [Public] returns them.
	// Zod is the type a schema validates in place of the declaration: the
	// specialization of a generic instance, the bare origin of an instance
	// over a basic type, or what an alias stands for. Nil means the
	// declaration itself.
	Zod   Type
	Alias bool // A generic alias instance can expand to its right-hand side.
	// Instance identifies the Go instantiation of a generic alias. Two of
	// them can share their TypeScript arguments, as over int and byte, and
	// expand to different types.
	Instance string
}

// Array is a slice or an array of Elem.
type Array struct {
	Elem Type
	Go   *GoInfo
}

// Record is a map from Key to Value. A Partial record may leave keys out:
// its key type lists the keys.
type Record struct {
	Go         *GoInfo
	Key, Value Type
	Partial    bool
}

// Object is the type of an anonymous struct. The Tree of each field is its
// type.
type Object struct {
	Fields      []Field
	Refinements []Refinement
	Go          *GoInfo
}

// Union is one of Members.
type Union struct{ Members []Type }

// Opaque is the type a tstype tag supplies. Source can be any TypeScript and
// is never read as a structure. Actual is the type the tag replaces, which
// the field's schema validates.
type Opaque struct {
	Source    string
	Actual    Type
	Arguments map[string]Type // Free type parameters bound where the tag was declared.
	site      *tagSite
}

// A tagSite is the Go field that declares a tag. Its source position alone
// cannot distinguish the fields of two instantiations of one anonymous
// struct, and Go gives each instantiation fields of its own. Every mapping
// of a field finds the same site, so a binding made through one tree of a
// type reaches the others.
type tagSite = types.Var

// A tag in an anonymous argument can name a parameter of the enclosing
// declaration. Remember its binding for the concrete schema that receives
// the argument. If the parameter appears only in the tag, two different
// bindings can share the same Go type and neither is safe to assume.
type tagBindings map[*tagSite]map[string]Type

func (bindings tagBindings) remember(site *tagSite, name string, arg Type) {
	if bindings[site] == nil {
		bindings[site] = make(map[string]Type)
	}
	if prior := bindings[site][name]; prior != nil && !reflect.DeepEqual(prior, arg) {
		arg = Prim{Name: "unknown"}
	}
	bindings[site][name] = arg
}

// References returns the type names a tag still needs from the enclosing
// declaration or module. A bound parameter contributes its argument instead.
func (o Opaque) References() map[string]bool {
	refs := make(map[string]bool)
	scope := readTypeScope(o.Source, typeTokens(o.Source))
	for i, token := range scope.tokens {
		if scope.refersOutside(i) {
			name := o.Source[token.start:token.end]
			if o.Arguments[name] == nil {
				refs[name] = true
			}
		}
	}
	return refs
}

// A tagBinder binds free parameters in tstype tags. Go
// substitutes the typed parts of an instantiation, but leaves struct tags
// as written. Stop where the origin used a parameter. Its argument can have
// tags of its own, in a different scope.
type tagBinder struct {
	argument   func(*tagSite, string) Type
	scope      *types.Scope
	bound      int
	inArgument bool
}

func (b *tagBinder) bind(t, origin Type) Type {
	if _, param := origin.(Param); param || origin == nil {
		return t
	}
	switch n := t.(type) {
	case Opaque:
		source, ok := origin.(Opaque)
		if !ok {
			return t
		}
		n.Actual = b.bind(n.Actual, source.Actual)
		n.Arguments = maps.Clone(n.Arguments)
		for name, arg := range n.Arguments {
			n.Arguments[name] = b.bind(arg, source.Arguments[name])
		}
		// A tag in an anonymous argument can occur alongside tags
		// from the declaration it is passed to. Only bind the former.
		if b.scope != nil && n.site != nil && n.site.Pos().IsValid() && !b.scope.Contains(n.site.Pos()) {
			return n
		}
		for name := range n.References() {
			if arg := b.argument(n.site, name); arg != nil {
				if n.Arguments == nil {
					n.Arguments = make(map[string]Type)
				}
				n.Arguments[name] = publicType(arg, false)
				b.bound++
			}
		}
		return n
	case Object:
		source, ok := origin.(Object)
		if !ok || len(source.Fields) != len(n.Fields) {
			return t
		}
		n.Fields = slices.Clone(n.Fields)
		for i, field := range n.Fields {
			n.Fields[i].Tree = b.bind(field.Tree, source.Fields[i].Tree)
		}
		return n
	case Array:
		if source, ok := origin.(Array); ok {
			n.Elem = b.bind(n.Elem, source.Elem)
		}
		return n
	case Record:
		if source, ok := origin.(Record); ok {
			n.Key = b.bind(n.Key, source.Key)
			n.Value = b.bind(n.Value, source.Value)
		}
		return n
	case Ref:
		source, ok := origin.(Ref)
		if !ok || len(source.Args) != len(n.Args) {
			return t
		}
		n.Args = slices.Clone(n.Args)
		before, enclosing := b.bound, b.inArgument
		b.inArgument = true
		for i, arg := range n.Args {
			n.Args[i] = b.bind(arg, source.Args[i])
		}
		b.inArgument = enclosing
		// Visit the expanded copy of an argument only when it has a
		// binding. Repeatedly copying an untouched alias can double
		// the work with each level of nesting.
		if n.Alias && b.bound != before {
			n.Zod = b.bind(n.Zod, source.Zod)
		}
		return n
	}
	return t
}

// Validated returns the type the schema of a field of type t validates: the
// type a tstype tag replaces, or t itself.
func Validated(t Type) Type {
	if opaque, ok := t.(Opaque); ok && opaque.Actual != nil {
		return opaque.Actual
	}
	return t
}

// Public returns t as TypeScript writes it, without schema substitutions or
// Go metadata. A tstype tag keeps the type it replaces, in the same form, so
// that [Validated] still finds what a schema of the tagged field validates.
func Public(t Type) Type {
	return publicType(t, true)
}

// An argument inserted into a tag is only printed. Keeping both a nested
// tag's actual type and its arguments there doubles the tree at every level
// when the tag spells out the type it replaces.
func publicType(t Type, keepActual bool) Type {
	public := func(t Type) Type { return publicType(t, keepActual) }
	switch n := t.(type) {
	case Prim:
		n.Go = nil
		return n
	case Param:
		n.Go = nil
		return n
	case Ref:
		n.Go, n.Zod = nil, nil
		n.Args = slices.Clone(n.Args)
		for i, arg := range n.Args {
			n.Args[i] = public(arg)
		}
		return n
	case Array:
		n.Go, n.Elem = nil, public(n.Elem)
		return n
	case Record:
		n.Go, n.Key, n.Value = nil, public(n.Key), public(n.Value)
		return n
	case Object:
		n.Go = nil
		n.Fields = slices.Clone(n.Fields)
		for i := range n.Fields {
			n.Fields[i].Tree = public(n.Fields[i].Tree)
		}
		return n
	case Union:
		n.Members = slices.Clone(n.Members)
		for i, member := range n.Members {
			n.Members[i] = public(member)
		}
		return n
	case Opaque:
		if keepActual {
			n.Actual = public(n.Actual)
		} else {
			n.Actual = nil
		}
		// The arguments are already in public form and immutable.
		return n
	}
	return t
}

// Extend is what an interface extends: the type of an embedded field, or
// its Partial for an embedded pointer. Base is a [Ref] unless the embedded
// type is not a struct.
type Extend struct {
	Base    Type
	Partial bool
}

func (Prim) isType()   {}
func (Lit) isType()    {}
func (Param) isType()  {}
func (Ref) isType()    {}
func (Array) isType()  {}
func (Record) isType() {}
func (Object) isType() {}
func (Union) isType()  {}
func (Opaque) isType() {}
func (Extend) isType() {}

// DisplayName returns the name assigned to r, or its ID before resolution.
func (r Ref) DisplayName() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}

// Schema follows schema substitutions at the root of t. Children retain
// their public types so omitted fields can still refer to them.
func Schema(t Type) Type {
	for {
		r, ok := Validated(t).(Ref)
		if !ok || r.Zod == nil {
			return Validated(t)
		}
		t = r.Zod
	}
}

// Primitive returns the TypeScript primitive a schema validates, or the
// empty string for a composite or named type.
func (f Field) Primitive() string {
	if p, ok := Schema(f.Tree).(Prim); ok {
		return p.Name
	}
	return ""
}
