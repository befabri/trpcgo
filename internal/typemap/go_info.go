package typemap

import "go/types"

// GoInfo records the Go semantics erased by the JSON representation of a
// type. For example, int8 and float32 both generate number.
type GoInfo struct {
	GoKind        string
	ValidatorKind string
	IsPointer     bool
	// Type is the Go type behind all pointers, or with them for a field that JSON
	// never sets.
	Type       types.Type
	ArrayLen   *int64
	Equality   *GoEqualityType
	EnumValues []string
	// HasRules reports that validator finds rules in a struct, on a field of
	// its own or of a struct it holds.
	HasRules bool
	// UnknownZero reports that the elements of a fixed array have a Go zero
	// that holds a string only the methods of its type can write.
	UnknownZero bool

	// Element, Key and Inline are the children dive validates. Arrays,
	// records and objects hold them as nodes, and an alias in the type it
	// expands to; only other references keep them here. A second copy
	// doubles the tree at every level of nesting.
	Element, Key Type
	Inline       *TypeDef
}

// DiveElement returns the type validator visits on a dive. A []byte travels
// as one base64 string, but validator visits its decoded bytes.
func (info GoInfo) DiveElement() Type {
	if info.GoKind == "[]byte" {
		return Prim{Name: "number", Go: &GoInfo{GoKind: "uint8"}}
	}
	return info.Element
}

func (info GoInfo) hasChildren() bool {
	return info.Element != nil || info.Key != nil || info.Inline != nil
}

// expansion returns the Go metadata of r.Zod and reports whether it holds r's
// children. It does for an alias, which expands to the same Go type, and not
// for a generic instance, whose Zod is a bare reference to a declaration.
func expansion(r Ref) (GoInfo, bool) {
	if r.Zod == nil {
		return GoInfo{}, false
	}
	info := Info(r.Zod)
	return info, info.hasChildren()
}

func (f Field) Go() GoInfo { return Info(f.Tree) }

// Info returns the Go metadata for a type, looking through any tstype tag.
func Info(t Type) GoInfo {
	var info GoInfo
	switch n := Validated(t).(type) {
	case Prim:
		if n.Go != nil {
			info = *n.Go
		}
	case Param:
		if n.Go != nil {
			info = *n.Go
		}
	case Ref:
		if n.Go != nil {
			info = *n.Go
		}
		if children, ok := expansion(n); ok {
			info.Element, info.Key, info.Inline = children.Element, children.Key, children.Inline
		}
	case Array:
		if n.Go != nil {
			info = *n.Go
		}
		info.Element = n.Elem
	case Record:
		if n.Go != nil {
			info = *n.Go
		}
		info.Key, info.Element = n.Key, n.Value
	case Object:
		if n.Go != nil {
			info = *n.Go
		}
		info.Inline = &TypeDef{Fields: n.Fields, Refinements: n.Refinements}
	}
	return info
}

// WithChildren returns a copy of t whose element, key and inline struct are
// those of children, written where [Info] reads them.
func WithChildren(t Type, children GoInfo) Type {
	switch n := t.(type) {
	case Opaque:
		n.Actual = WithChildren(n.Actual, children)
		return n
	case Ref:
		if _, ok := expansion(n); ok {
			n.Zod = WithChildren(n.Zod, children)
			return n
		}
		info := Info(n)
		info.Element, info.Key, info.Inline = children.Element, children.Key, children.Inline
		n.Go = &info
		return n
	case Array:
		n.Elem = children.Element
		return n
	case Record:
		n.Key, n.Value = children.Key, children.Element
		return n
	case Object:
		if children.Inline != nil {
			n.Fields, n.Refinements = children.Inline.Fields, children.Inline.Refinements
		}
		return n
	}
	return t
}

// WithGo returns a copy of t annotated with its Go semantics.
func WithGo(t Type, info GoInfo) Type {
	switch n := t.(type) {
	case Prim:
		n.Go = &info
		return n
	case Param:
		n.Go = &info
		return n
	case Ref:
		if _, ok := expansion(n); ok {
			info.Element, info.Key, info.Inline = nil, nil, nil
		}
		n.Go = &info
		return n
	case Opaque:
		n.Actual = WithGo(n.Actual, info)
		return n
	case Array:
		info.Element = nil
		n.Go = &info
		return n
	case Record:
		info.Element, info.Key = nil, nil
		n.Go = &info
		return n
	case Object:
		info.Inline = nil
		n.Go = &info
		return n
	}
	return t
}
