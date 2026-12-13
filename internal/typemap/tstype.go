package typemap

import (
	"maps"
	"slices"
	"strconv"
	"strings"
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
	bound    int
	// foreign is set for the tag of a field another declaration wrote.
	foreign bool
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
		if b.foreign {
			return n
		}
		for name := range n.References() {
			if arg := b.argument(name); arg != nil {
				if n.Arguments == nil {
					n.Arguments = make(map[string]Type)
				}
				n.Arguments[name] = arg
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
		// the declaration that wrote it. The reference then names its own
		// copy of the instance's schema; see definitions.bound.
		n.Args = slices.Clone(n.Args)
		before := b.bound
		for i, arg := range n.Args {
			n.Args[i] = b.bind(arg, source.Args[i])
		}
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
	argument := func(t Type) Type { return tagArgument(t, expansion) }
	switch n := t.(type) {
	case Prim:
		n.Go = writtenFacts(n.Go)
		return n
	case Param:
		n.Go = writtenFacts(n.Go)
		return n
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
		n.Go = writtenFacts(n.Go)
		return n
	case Array:
		n.Go, n.Elem = writtenFacts(n.Go), argument(n.Elem)
		return n
	case Record:
		n.Go, n.Key, n.Value = writtenFacts(n.Go), argument(n.Key), argument(n.Value)
		return n
	case Object:
		n.Go = writtenFacts(n.Go)
		n.Fields = slices.Clone(n.Fields)
		for i := range n.Fields {
			n.Fields[i].Tree = argument(n.Fields[i].Tree)
		}
		return n
	case Union:
		n.Members = slices.Clone(n.Members)
		for i, member := range n.Members {
			n.Members[i] = argument(member)
		}
		return n
	case Opaque:
		n.Actual = nil
		return n
	}
	return t
}

// writtenFacts keeps the Go facts that decide how a position writes a type:
// a fixed array fills with zero values, and a nil zero is written as null.
func writtenFacts(info *GoInfo) *GoInfo {
	if info == nil {
		return nil
	}
	return &GoInfo{GoKind: info.GoKind, IsPointer: info.IsPointer, ArrayLen: info.ArrayLen}
}

// bindsTags reports whether a tag in one of the types holds an argument.
func bindsTags(list ...Type) bool {
	for _, t := range list {
		switch n := t.(type) {
		case Opaque:
			if len(n.Arguments) > 0 || bindsTags(n.Actual) {
				return true
			}
		case Ref:
			if bindsTags(n.Args...) {
				return true
			}
		case Array:
			if bindsTags(n.Elem) {
				return true
			}
		case Record:
			if bindsTags(n.Key, n.Value) {
				return true
			}
		case Object:
			for _, f := range n.Fields {
				if bindsTags(f.Tree) {
					return true
				}
			}
		case Union:
			if bindsTags(n.Members...) {
				return true
			}
		}
	}
	return false
}

// writeTypeKey writes a type argument so that two arguments a schema or a
// position could write differently never share a key: by the identities of
// its declarations, with its Go facts and with what its tags are bound to.
func writeTypeKey(b *strings.Builder, t Type) {
	facts := func(info *GoInfo) {
		if info == nil {
			return
		}
		b.WriteByte('@')
		b.WriteString(info.GoKind)
		if info.IsPointer {
			b.WriteByte('*')
		}
		if info.ArrayLen != nil {
			b.WriteString(strconv.FormatInt(*info.ArrayLen, 10))
		}
	}
	list := func(types []Type) {
		for _, t := range types {
			writeTypeKey(b, t)
			b.WriteByte(',')
		}
	}
	switch n := t.(type) {
	case nil:
		b.WriteByte('~')
	case Prim:
		b.WriteString("p:" + n.Name)
		facts(n.Go)
	case Lit:
		b.WriteString("l:" + n.Value)
	case Param:
		b.WriteString("t:" + n.Name)
	case Ref:
		b.WriteString("r:" + n.ID + "<")
		list(n.Args)
		b.WriteByte('>')
		if zod, ok := n.Zod.(Ref); ok {
			b.WriteString("=" + zod.ID)
		}
		b.WriteString("#" + n.Instance)
		facts(n.Go)
	case Array:
		b.WriteByte('[')
		writeTypeKey(b, n.Elem)
		b.WriteByte(']')
		facts(n.Go)
	case Record:
		b.WriteByte('{')
		list([]Type{n.Key, n.Value})
		b.WriteByte('}')
		if n.Partial {
			b.WriteByte('?')
		}
		facts(n.Go)
	case Object:
		b.WriteString("o{")
		for _, f := range n.Fields {
			b.WriteString(strconv.Quote(f.Name))
			if f.Optional {
				b.WriteByte('?')
			}
			b.WriteByte(':')
			writeTypeKey(b, f.Tree)
			b.WriteByte(';')
		}
		b.WriteByte('}')
		facts(n.Go)
	case Union:
		b.WriteString("u(")
		list(n.Members)
		b.WriteByte(')')
	case Opaque:
		b.WriteString("x:" + strconv.Quote(n.Source) + "{")
		for _, name := range slices.Sorted(maps.Keys(n.Arguments)) {
			b.WriteString(name + "=")
			writeTypeKey(b, n.Arguments[name])
			b.WriteByte(';')
		}
		b.WriteByte('}')
	}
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
