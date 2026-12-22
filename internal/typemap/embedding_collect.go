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
	mapField func(owner types.Type, index int, name string, omitted bool, tag TSTypeTag, hasTag bool) Field
	// lookup finds the field that a cross-field rule of a type names. Optional.
	lookup func(types.Type, string) ([]int, bool)
	// declared reports whether an embedded struct has a declaration that an
	// interface can extend. An alias of an anonymous struct has none, so its
	// fields stay with the struct that embeds it. Mapping it as a base first
	// would declare the alias for nothing, and an unused declaration still
	// takes part in naming the others.
	declared func(types.Type) bool
	base     func(types.Type) Type
	// describe returns the Go kind metadata of a field JSON never sets, such
	// as an unexported field or one tagged json:"-", so a cross-field rule can
	// compare against the zero value it always holds. Optional.
	describe func(*types.Var) Field
	// rules returns the validate rules in a struct tag, for those of an
	// embedded struct. Optional.
	rules func(tag string) []ValidateRule
}

// collectJSONFields collects the JSON-visible fields of root using
// encoding/json's breadth-first walk. A type reached twice at one depth
// contributes its direct fields twice, making them ambiguous, but its embedded
// children are enqueued once; duplicating whole subtrees would wrongly drop
// deeper diamonds.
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
	var candidates []FieldCandidate
	var extends []ExtendsCandidate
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
				path := FieldIndexPath(parent.path, index)
				hide := func() {
					if c.describe != nil {
						field := c.describe(f)
						field.GoName = f.Name()
						candidates = append(candidates, FieldCandidate{Field: field, Hidden: true, Path: path})
					}
				}
				if !f.Exported() && (!f.Embedded() || !isStruct) {
					hide()
					continue
				}
				name, omitted, skip := ParseJSONTag(rawTag)
				if skip {
					hide()
					continue
				}
				tag, hasTag := ParseTSTypeTag(rawTag)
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
					if !excluded && !parent.inherited && allowExtends && tag.Extends && c.declared(base) {
						ext := Extend{Base: c.base(base), Partial: pointer && !tag.Required}
						if _, inline := Schema(ext.Base).(Object); !inline {
							extends = append(extends, ExtendsCandidate{Type: ext, Path: path})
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
				candidate := FieldCandidate{Field: Field{Name: name}, Depth: parent.depth, Tagged: tagged, Inherited: parent.inherited, Excluded: excluded, Path: path, OptionalScope: parent.scope}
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
					if c.lookup != nil {
						candidate.References = BindFieldReferences(candidate.Field.Validate, parent.path, func(name string) ([]int, bool) { return c.lookup(parent.typ, name) })
					}
				}
				candidates = append(candidates, candidate)
				if count[parent.typ] > 1 {
					candidates = append(candidates, candidate)
				}
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b FieldCandidate) int { return compareFieldPath(a.Path, b.Path) })
	return ResolveFields(candidates, extends, recursive)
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
// t when it is written out, those of embedded structs included.
func fieldTypes(t types.Type) []types.Type {
	var list []types.Type
	collectJSONFields(t, fieldCollector{mapField: func(owner types.Type, index int, _ string, _ bool, _ TSTypeTag, _ bool) Field {
		list = append(list, owner.Underlying().(*types.Struct).Field(index).Type())
		return Field{}
	}}, false)
	return list
}
