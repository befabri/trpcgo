package typemap

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// EmbeddedField is one struct field as reported by a FieldAdapter.
type EmbeddedField[T comparable] struct {
	Type               T
	Name, Tag          string
	Exported, Embedded bool
}

// FieldAdapter supplies struct field access for either reflect.Type or
// types.Type, so CollectJSONFields owns all visibility, embedding, and tag
// policy.
type FieldAdapter[T comparable] struct {
	Fields func(T) []EmbeddedField[T]
	Struct func(T) (base T, isStruct, pointer bool)
	// Declared reports whether an embedded struct has a declaration that an
	// interface can extend. An alias of an anonymous struct has none in
	// either generator, so its fields stay with the struct that embeds it.
	// Mapping it as a base first would declare the alias for nothing, and
	// an unused declaration still takes part in naming the others. Optional.
	Declared func(T) bool
	Base     func(T) Type
	Map      func(owner T, index int, name string, omitted bool, tag TSTypeTag, hasTag bool) Field
	Lookup   func(T, string) ([]int, bool)
	// Describe returns the Go kind metadata of a field JSON never sets, such
	// as an unexported field or one tagged json:"-", so a cross-field rule can
	// compare against the zero value it always holds. Optional.
	Describe func(owner T, index int) Field
	// Rules returns the validate rules in a struct tag, for those of an
	// embedded struct. Optional.
	Rules func(tag string) []ValidateRule
}

// CollectJSONFields collects the JSON-visible fields of root using
// encoding/json's breadth-first walk. A type reached twice at one depth
// contributes its direct fields twice, making them ambiguous, but its embedded
// children are enqueued once; duplicating whole subtrees would wrongly drop
// deeper diamonds.
func CollectJSONFields[T comparable](root T, a FieldAdapter[T], allowExtends bool) ([]Field, []Extend, []int, []Refinement) {
	type node struct {
		typ                 T
		path, scope         string
		depth               int
		inherited, excluded bool
		skipped, omitted    bool // by the validate tag of the embedded field
	}
	next := []node{{typ: root}}
	nextCount := map[T]int{root: 1}
	visited := make(map[T]bool)
	var candidates []FieldCandidate
	var extends []ExtendsCandidate
	recursive := false
	for len(next) > 0 {
		current, count := next, nextCount
		next = nil
		nextCount = make(map[T]int)
		for _, parent := range current {
			if visited[parent.typ] {
				recursive = true
				continue
			}
			visited[parent.typ] = true
			for index, f := range a.Fields(parent.typ) {
				base, isStruct, pointer := a.Struct(f.Type)
				path := FieldIndexPath(parent.path, index)
				hide := func() {
					if a.Describe != nil {
						field := a.Describe(parent.typ, index)
						field.GoName = f.Name
						candidates = append(candidates, FieldCandidate{Field: field, Hidden: true, Path: path})
					}
				}
				if !f.Exported && (!f.Embedded || !isStruct) {
					hide()
					continue
				}
				name, omitted, skip := ParseJSONTag(f.Tag)
				if skip {
					hide()
					continue
				}
				tag, hasTag := ParseTSTypeTag(f.Tag)
				excluded := parent.excluded || tag.Type == "-"
				if f.Embedded && name == "" && isStruct {
					if visited[base] {
						recursive = true
						continue
					}
					child := node{typ: base, path: path, scope: parent.scope, depth: parent.depth + 1, inherited: parent.inherited, excluded: excluded}
					if pointer && !tag.Required {
						child.scope = path
					}
					child.skipped, child.omitted = parent.skipped, parent.omitted
					if a.Rules != nil {
						for _, rule := range a.Rules(f.Tag) {
							child.skipped = child.skipped || StructOnlyZodTag(rule.Tag)
							child.omitted = child.omitted || !pointer && (rule.Tag == "omitempty" || rule.Tag == "omitzero")
						}
					}
					if !excluded && !parent.inherited && allowExtends && tag.Extends && (a.Declared == nil || a.Declared(base)) {
						ext := Extend{Base: a.Base(base), Partial: pointer && !tag.Required}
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
					name = f.Name
				}
				candidate := FieldCandidate{Field: Field{Name: name}, Depth: parent.depth, Tagged: tagged, Inherited: parent.inherited, Excluded: excluded, Path: path, OptionalScope: parent.scope}
				if !excluded {
					candidate.Field = a.Map(parent.typ, index, name, omitted, tag, hasTag)
					candidate.Field.promoted = parent.depth > 0
					candidate.Field.ZeroSkipped = parent.omitted
					if parent.skipped {
						applyValidateRules(&candidate.Field, skippedRules())
					}
					if parent.scope != "" {
						candidate.Field.Optional = true
					}
					candidate.References = BindFieldReferences(candidate.Field.Validate, parent.path, func(name string) ([]int, bool) { return a.Lookup(parent.typ, name) })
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

// FieldTypes returns the types of the fields that [CollectJSONFields] maps for
// root when it is written out, those of embedded structs included.
func FieldTypes[T comparable](root T, a FieldAdapter[T]) []T {
	var list []T
	a.Describe = nil
	a.Lookup = func(T, string) ([]int, bool) { return nil, false }
	a.Map = func(owner T, index int, _ string, _ bool, _ TSTypeTag, _ bool) Field {
		list = append(list, a.Fields(owner)[index].Type)
		return Field{}
	}
	CollectJSONFields(root, a, false)
	return list
}
