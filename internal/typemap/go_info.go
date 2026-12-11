package typemap

// GoInfo records the Go semantics erased by the JSON representation of a
// type. For example, int8 and float32 both generate number.
type GoInfo struct {
	GoKind        string
	ValidatorKind string
	IsPointer     bool
	GoType        string
	ArrayLen      *int64
	Equality      *GoEqualityType
	EnumValues    []string

	// Only named containers need separate children for dive. Info takes
	// these directly from the node for arrays, records and objects.
	Element, Key Type
	Inline       *TypeDef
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
