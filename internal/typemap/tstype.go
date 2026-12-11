package typemap

// A Type is a TypeScript type the generator writes, kept as a tree until a
// [Printer] writes it.
type Type interface{ isType() }

// Prim is a type TypeScript names itself, such as string, unknown or null.
type Prim struct{ Name string }

// Lit is a literal type. Value is the literal as TypeScript writes it,
// quotes included.
type Lit struct{ Value string }

// Param is a type parameter of the declaration the type stands in.
type Param struct{ Name string }

// Ref refers to a generated declaration. The printer chooses the name ID is
// written with.
type Ref struct {
	ID   string
	Args []Type
}

// Array is a slice or an array of Elem.
type Array struct{ Elem Type }

// Record is a map from Key to Value. A Partial record may leave keys out:
// its key type lists the keys.
type Record struct {
	Key, Value Type
	Partial    bool
}

// Object is the type of an anonymous struct. The Tree of each field is its
// type.
type Object struct{ Fields []Field }

// Union is one of Members.
type Union struct{ Members []Type }

// Opaque is the type a tstype tag supplies. Source can be any TypeScript and
// is never read as a structure.
type Opaque struct{ Source string }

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
