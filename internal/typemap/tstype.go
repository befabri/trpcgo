package typemap

import "slices"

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
	Source string
	Actual Type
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
			n.Args[i] = Public(arg)
		}
		return n
	case Array:
		n.Go, n.Elem = nil, Public(n.Elem)
		return n
	case Record:
		n.Go, n.Key, n.Value = nil, Public(n.Key), Public(n.Value)
		return n
	case Object:
		n.Go = nil
		n.Fields = slices.Clone(n.Fields)
		for i := range n.Fields {
			n.Fields[i].Tree = Public(n.Fields[i].Tree)
		}
		return n
	case Union:
		n.Members = slices.Clone(n.Members)
		for i, member := range n.Members {
			n.Members[i] = Public(member)
		}
		return n
	case Opaque:
		n.Actual = Public(n.Actual)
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
