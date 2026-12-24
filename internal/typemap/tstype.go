package typemap

import (
	"maps"
	"slices"
)

// A Type is a TypeScript type the generator writes, kept as a tree until a
// [Printer] writes it.
type Type interface{ isType() }

// Prim is a type TypeScript names itself, such as string, unknown or null.
type Prim struct {
	Name string
	Go   *GoInfo
	// Broken marks unknown for a type that go/types does not know, as its source
	// does not compile.
	Broken bool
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

	// expanded marks a struct that the declaration of an alias or of a
	// defined pointer wrote, and that was written out where the alias or
	// the pointer is used. Its tags belong to that declaration.
	expanded bool
}

// Union is one of Members.
type Union struct{ Members []Type }

// Opaque is the type a tstype tag supplies. Source can be any TypeScript and
// is never read as a structure. Actual is the type the tag replaces, which
// the field's schema validates.
type Opaque struct {
	Source string
	Actual Type
	// Arguments holds what the free type parameters of the tag are bound
	// to where the tag was declared, each as tagArgument writes it.
	Arguments map[string]Type
	// Sent marks the type that methods of the Go type write, where no tag
	// says anything. Source names a primitive then.
	Sent bool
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

// A tagBinder binds free parameters in tstype tags. Go substitutes the typed
// parts of an instantiation, but leaves struct tags as written. Stop where
// the origin used a parameter. Its argument can have tags of its own, in a
// different scope.
//
// The fields of a declaration hold tags that other declarations wrote: a
// promoted field, and a struct written out from an alias or a defined
// pointer. Those are told apart by how the tree was built and not by the
// position of a tag: Go keeps one instance for two identical struct literals
// written as type arguments, so a tag written in one declaration can stand
// at the position of the other's literal.
type tagBinder struct {
	// argument returns what the type parameter name is bound to, as
	// tagArgument writes it, or nil for a name that is not a parameter.
	argument func(name string) Type
	// supplied does the same for the tags of a type that came in for a
	// parameter of the origin. Without it those tags stay as they are.
	supplied func(name string) Type
	// passed is told each name bound in the arguments of a reference, with
	// the ID of the schema the reference names, or for a reference that
	// holds no schema, the instance of the alias it names.
	passed func(shared, name string)
	names  []string // The names bound so far.
	// foreign is set for the tag of a field another declaration wrote.
	foreign bool
}

func (b *tagBinder) bind(t, origin Type) Type {
	if origin == nil {
		return t
	}
	if _, param := origin.(Param); param {
		return b.supply(t)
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
			if declared, ok := source.Arguments[name]; ok {
				n.Arguments[name] = b.bind(arg, declared)
			} else {
				n.Arguments[name] = b.supply(arg)
			}
		}
		if b.foreign || b.argument == nil {
			return n
		}
		for name := range n.References() {
			if arg := b.argument(name); arg != nil {
				if n.Arguments == nil {
					n.Arguments = make(map[string]Type)
				}
				n.Arguments[name] = arg
				b.names = append(b.names, name)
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
			foreign := b.foreign
			b.foreign = n.expanded || field.promoted
			n.Fields[i].Tree = b.bind(field.Tree, source.Fields[i].Tree)
			b.foreign = foreign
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
		// A tag in a struct written as a type argument is in the scope of
		// the declaration that wrote it.
		n.Args = slices.Clone(n.Args)
		before := len(b.names)
		for i, arg := range n.Args {
			n.Args[i] = b.bind(arg, source.Args[i])
		}
		if b.passed != nil {
			shared := ""
			if schema, ok := n.Zod.(Ref); ok && !n.Alias {
				shared = schema.ID
			} else if n.Alias && n.Zod == nil {
				shared = n.Instance
			}
			for _, name := range b.names[before:] {
				b.passed(shared, name)
			}
		}
		// Visit the expanded copy of an argument only when it has a
		// binding. Repeatedly copying an untouched alias can double
		// the work with each level of nesting.
		if n.Alias && len(b.names) != before {
			n.Zod = b.bind(n.Zod, source.Zod)
		}
		// The elements a dive writes out where the reference stands.
		if n.Go != nil && n.Go.Element != nil && source.Go != nil {
			info := *n.Go
			info.Element = b.bind(info.Element, source.Go.Element)
			n.Go = &info
		}
		return n
	}
	return t
}

// supply binds the tags of t, a type that came in for a type parameter.
func (b *tagBinder) supply(t Type) Type {
	if b.supplied == nil {
		return t
	}
	inner := tagBinder{argument: b.supplied, passed: b.passed}
	t = inner.bind(t, t)
	b.names = append(b.names, inner.names...)
	return t
}

// expandedFrom returns t, the type an alias or a defined pointer stands for,
// marked as written by that declaration. origin is the same type in the
// generic declaration, or nil for a declaration without type parameters.
// Where origin has a parameter, t holds a type argument, which whoever
// instantiated the declaration wrote.
func expandedFrom(t, origin Type) Type {
	if _, param := origin.(Param); param {
		return t
	}
	switch n := t.(type) {
	case Opaque:
		source, _ := origin.(Opaque)
		n.Actual = expandedFrom(n.Actual, source.Actual)
		return n
	case Object:
		source, _ := origin.(Object)
		n.expanded = true
		n.Fields = slices.Clone(n.Fields)
		for i, field := range n.Fields {
			var declared Type
			if len(source.Fields) == len(n.Fields) {
				declared = source.Fields[i].Tree
			}
			n.Fields[i].Tree = expandedFrom(field.Tree, declared)
		}
		return n
	case Array:
		source, _ := origin.(Array)
		n.Elem = expandedFrom(n.Elem, source.Elem)
		return n
	case Record:
		source, _ := origin.(Record)
		n.Key, n.Value = expandedFrom(n.Key, source.Key), expandedFrom(n.Value, source.Value)
		return n
	case Ref:
		source, _ := origin.(Ref)
		n.Args = slices.Clone(n.Args)
		for i, arg := range n.Args {
			var declared Type
			if len(source.Args) == len(n.Args) {
				declared = source.Args[i]
			}
			n.Args[i] = expandedFrom(arg, declared)
		}
		// What a nested alias stands for holds the arguments this
		// declaration wrote for it.
		if n.Alias && n.Zod != nil {
			n.Zod = expandedFrom(n.Zod, source.Zod)
		}
		return n
	}
	return t
}

// tagArgument returns t as a tag holds the argument of a parameter: as
// TypeScript writes it, with the Go facts that decide how a position writes
// the type, and without the children and the substitutions a schema needs.
// Every binding holds this one form. The type a nested tag replaces is
// dropped: keeping it beside the tag's own arguments would double the tree
// at every level where a tag spells out what it replaces. expansion receives
// each generic alias instance in t, whose argument no longer holds what the
// instance stands for.
func tagArgument(t Type, expansion func(Ref)) Type {
	switch n := t.(type) {
	case Ref:
		if n.Alias && n.Zod != nil {
			expansion(n)
		}
		// The schema of a generic instance says which instance this is.
		if zod, ok := n.Zod.(Ref); ok && !n.Alias && len(zod.Args) == 0 && zod.Zod == nil {
			n.Zod = Ref{ID: zod.ID, Name: zod.Name}
		} else {
			n.Zod = nil
		}
		return mapFacts(n, writtenFacts)
	case Opaque:
		n.Actual = nil
		return n
	}
	return mapFacts(MapChildren(t, func(t Type) Type { return tagArgument(t, expansion) }), writtenFacts)
}

// writtenFacts keeps the Go facts that decide how a position writes a type:
// a fixed array fills with zero values, and a nil zero is written as null.
func writtenFacts(info *GoInfo) *GoInfo {
	if info == nil {
		return nil
	}
	return &GoInfo{GoKind: info.GoKind, IsPointer: info.IsPointer, ArrayLen: info.ArrayLen}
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
	t = mapFacts(MapChildren(t, Public), func(*GoInfo) *GoInfo { return nil })
	switch n := t.(type) {
	case Ref:
		n.Zod = nil
		return n
	case Opaque:
		// The arguments stay as tagArgument wrote them.
		n.Actual = Public(n.Actual)
		return n
	}
	return t
}

// MapChildren returns a copy of t in which f replaces each type that t is
// written with. What a reference stands for in a schema and the types of a
// tstype tag are left to the caller: each use treats them in its own way.
func MapChildren(t Type, f func(Type) Type) Type {
	list := func(types []Type) []Type {
		types = slices.Clone(types)
		for i, t := range types {
			types[i] = f(t)
		}
		return types
	}
	switch n := t.(type) {
	case Ref:
		n.Args = list(n.Args)
		return n
	case Array:
		n.Elem = f(n.Elem)
		return n
	case Record:
		n.Key, n.Value = f(n.Key), f(n.Value)
		return n
	case Object:
		n.Fields = slices.Clone(n.Fields)
		for i, field := range n.Fields {
			n.Fields[i].Tree = f(field.Tree)
		}
		return n
	case Union:
		n.Members = list(n.Members)
		return n
	case Extend:
		n.Base = f(n.Base)
		return n
	}
	return t
}

// mapFacts returns a copy of t in which f replaces its Go metadata.
func mapFacts(t Type, f func(*GoInfo) *GoInfo) Type {
	switch n := t.(type) {
	case Prim:
		n.Go = f(n.Go)
		return n
	case Param:
		n.Go = f(n.Go)
		return n
	case Ref:
		n.Go = f(n.Go)
		return n
	case Array:
		n.Go = f(n.Go)
		return n
	case Record:
		n.Go = f(n.Go)
		return n
	case Object:
		n.Go = f(n.Go)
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
