package typemap

import (
	"cmp"
	"go/types"
	"slices"
	"strconv"
	"strings"
)

// embeddedStruct returns the struct that an embedded field of type t holds,
// and whether it holds a pointer to one.
func embeddedStruct(t types.Type) (base types.Type, isStruct, pointer bool) {
	t = embeddedType(t)
	ptr, pointer := t.(*types.Pointer)
	if pointer {
		t = embeddedType(ptr.Elem())
	}
	_, isStruct = t.Underlying().(*types.Struct)
	return t, isStruct, pointer
}

// embeddedType keeps a generic alias that declares an anonymous struct. Its
// parameters are in scope in that struct's tags even when its fields are
// promoted.
func embeddedType(t types.Type) types.Type {
	for {
		a, ok := t.(*types.Alias)
		if !ok {
			return t
		}
		if _, own := a.Origin().Rhs().(*types.Struct); own && a.TypeArgs().Len() > 0 {
			return a
		}
		t = a.Rhs()
	}
}

// fieldCollector says what to make of the fields that collectJSONFields finds.
// Which fields those are, by visibility, embedding and tags, is not its concern.
type fieldCollector struct {
	// mapField returns the field of owner at index, whose JSON name is name.
	mapField func(owner types.Type, index int, name string, omitted bool, tag tsTypeTag, hasTag bool) Field
	// base returns the type that an interface extends for an embedded struct.
	// Only a caller that allows it needs one.
	base func(types.Type) Type
	// rules returns the validate rules in a struct tag, for those of an
	// embedded struct. Optional.
	rules func(tag string) []ValidateRule
}

// collectJSONFields collects the JSON-visible fields of root using
// encoding/json's breadth-first walk. A type reached twice at one depth
// contributes its direct fields twice, making them ambiguous, but its embedded
// children are enqueued once; duplicating whole subtrees would wrongly drop
// deeper diamonds. It returns the fields, the bases that the interface of root
// extends with the number of fields before each, and the cross-field rules.
func collectJSONFields(root types.Type, c fieldCollector, allowExtends bool) ([]Field, []Extend, []int, []Refinement) {
	type node struct {
		typ                 types.Type
		path, scope         string
		depth               int
		inherited, excluded bool
		skipped, omitted    bool // by the validate tag of the embedded field
	}
	next := []node{{typ: root}}
	nextCount := map[types.Type]int{root: 1}
	visited := make(map[types.Type]bool)
	var candidates []fieldCandidate
	var extends []extendsCandidate
	recursive := false
	for len(next) > 0 {
		current, count := next, nextCount
		next = nil
		nextCount = make(map[types.Type]int)
		for _, parent := range current {
			if visited[parent.typ] {
				recursive = true
				continue
			}
			visited[parent.typ] = true
			fields := parent.typ.Underlying().(*types.Struct)
			for index := range fields.NumFields() {
				f, rawTag := fields.Field(index), fields.Tag(index)
				base, isStruct, pointer := embeddedStruct(f.Type())
				path := fieldIndexPath(parent.path, index)
				hide := func() {
					field := describeHiddenField(f.Type())
					field.GoName = f.Name()
					candidates = append(candidates, fieldCandidate{Field: field, Hidden: true, Path: path})
				}
				if !f.Exported() && (!f.Embedded() || !isStruct) {
					hide()
					continue
				}
				name, omitted, skip := parseJSONTag(rawTag)
				if skip {
					hide()
					continue
				}
				tag, hasTag := parseTSTypeTag(rawTag)
				excluded := parent.excluded || tag.Type == "-"
				if f.Embedded() && name == "" && isStruct {
					if visited[base] {
						recursive = true
						continue
					}
					child := node{typ: base, path: path, scope: parent.scope, depth: parent.depth + 1, inherited: parent.inherited, excluded: excluded}
					if pointer && !tag.Required {
						child.scope = path
					}
					child.skipped, child.omitted = parent.skipped, parent.omitted
					if c.rules != nil {
						for _, rule := range c.rules(rawTag) {
							child.skipped = child.skipped || StructOnlyZodTag(rule.Tag)
							child.omitted = child.omitted || !pointer && (rule.Tag == "omitempty" || rule.Tag == "omitzero")
						}
					}
					if !excluded && !parent.inherited && allowExtends && tag.Extends && extendable(base) {
						ext := Extend{Base: c.base(base), Partial: pointer && !tag.Required}
						if _, inline := Schema(ext.Base).(Object); !inline {
							extends = append(extends, extendsCandidate{Type: ext, Path: path})
							child.inherited = true
						}
					}
					nextCount[base]++
					if nextCount[base] == 1 {
						next = append(next, child)
					}
					continue
				}
				tagged := name != ""
				if !tagged {
					name = f.Name()
				}
				candidate := fieldCandidate{Field: Field{Name: name}, Depth: parent.depth, Tagged: tagged, Inherited: parent.inherited, Excluded: excluded, Path: path, OptionalScope: parent.scope}
				if !excluded {
					candidate.Field = c.mapField(parent.typ, index, name, omitted, tag, hasTag)
					candidate.Field.promoted = parent.depth > 0
					candidate.Field.ZeroSkipped = parent.omitted
					if parent.skipped {
						applyValidateRules(&candidate.Field, skippedRules())
					}
					if parent.scope != "" {
						candidate.Field.Optional = true
					}
					candidate.References = bindFieldReferences(candidate.Field.Validate, parent.path, func(name string) ([]int, bool) { return fieldNamed(parent.typ, name) })
				}
				candidates = append(candidates, candidate)
				if count[parent.typ] > 1 {
					candidates = append(candidates, candidate)
				}
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b fieldCandidate) int { return compareFieldPath(a.Path, b.Path) })
	return resolveFields(candidates, extends, recursive)
}

// extendable reports whether the embedded struct t has a declaration that an
// interface can extend. An alias of an anonymous struct has none, so its fields
// stay with the struct that embeds it. Mapping it as a base first would declare
// the alias for nothing, and an unused declaration still takes part in naming the
// others. What embeds a type with methods and does not get them goes by its
// fields, which the declaration of the type does not show.
func extendable(t types.Type) bool {
	_, anonymous := types.Unalias(t).(*types.Struct)
	return !anonymous && formOf(t, false).ByKind()
}

// fieldNamed finds the field of t that a cross-field rule names.
func fieldNamed(t types.Type, name string) ([]int, bool) {
	obj, indexes, _ := types.LookupFieldOrMethod(t, false, structPackage(t), name)
	f, ok := obj.(*types.Var)
	return indexes, ok && f.IsField()
}

func compareFieldPath(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		xi, _ := strconv.Atoi(x[i])
		yi, _ := strconv.Atoi(y[i])
		if c := cmp.Compare(xi, yi); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(x), len(y))
}

// fieldTypes returns the types of the fields that [collectJSONFields] maps for
// t when it is written out, those of embedded structs included. A client does not
// see one that another field hides.
func fieldTypes(t types.Type) []types.Type {
	var list []types.Type
	collectJSONFields(t, fieldCollector{mapField: func(owner types.Type, index int, _ string, _ bool, _ tsTypeTag, _ bool) Field {
		list = append(list, owner.Underlying().(*types.Struct).Field(index).Type())
		return Field{}
	}}, false)
	return list
}

// shownTypes returns the types that the declaration of the struct t is written
// with: those of the fields that a client sees, and those that it extends.
func shownTypes(t *types.Struct) []types.Type {
	of := func(t types.Type) Prim { return Prim{Go: &GoInfo{Type: t}} }
	fields, extends, _, _ := collectJSONFields(t, fieldCollector{
		mapField: func(owner types.Type, index int, name string, _ bool, _ tsTypeTag, _ bool) Field {
			return Field{Name: name, Tree: of(owner.Underlying().(*types.Struct).Field(index).Type())}
		},
		base: func(t types.Type) Type { return of(t) },
	}, true)
	var list []types.Type
	for _, field := range fields {
		list = append(list, field.Go().Type)
	}
	for _, ext := range extends {
		list = append(list, Info(ext.Base).Type)
	}
	return list
}

// structPackage returns the package whose unexported fields a lookup on t may
// see. validator resolves cross-field targets by Go name, so an unexported
// field of the declaring package is a valid target.
func structPackage(t types.Type) *types.Package {
	if named, ok := types.Unalias(t).(*types.Named); ok {
		return named.Obj().Pkg()
	}
	if st, ok := t.Underlying().(*types.Struct); ok && st.NumFields() > 0 {
		return st.Field(0).Pkg()
	}
	return nil
}

// describeHiddenField records the kind metadata cross-field comparisons need
// for a field JSON never sets, without mapping its type to TypeScript.
func describeHiddenField(t types.Type) Field {
	f := Field{Tree: Prim{Go: &GoInfo{GoKind: goKind(t), IsPointer: isPointer(t), Type: t}}}
	// Named arrays keep their length, as reflect.Kind reports Array for them.
	if array, ok := t.Underlying().(*types.Array); ok {
		n := array.Len()
		info := f.Go()
		info.ArrayLen = &n
		f.Tree = WithGo(f.Tree, info)
	}
	return f
}
