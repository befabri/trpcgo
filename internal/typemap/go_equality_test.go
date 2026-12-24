package typemap

import (
	"fmt"
	"strings"
	"testing"
)

func TestGoUniqueMetadataRejectsBackendPanicsAndIdentity(t *testing.T) {
	for _, tc := range []struct{ name, source, selector, reason string }{
		{"map values", "map[string]int", "", "noncomparable"},
		{"slice values", "[]int", "", "noncomparable"},
		{"array of slices", "[1][]int", "", "noncomparable"},
		{"nested pointer", "struct { Value *int }", "", "pointer identity"},
		{"multiple pointers", "**int", "", "single dereference"},
		{"missing selector", "struct { ID int }", "Missing", "missing"},
		{"nonstruct selector", "int", "ID", "struct elements"},
		{"uncomparable selector", "struct { ID []int }", "ID", "noncomparable"},
		{"unexported selector", "struct { id int }", "id", "unexported"},
		{"omitted selector", "struct { ID int `json:\"-\"` }", "ID", "unavailable"},
		{"schema omission", "struct { ID int `zod_omit:\"true\"` }", "", "omission"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := Field{Tree: Array{Elem: Prim{Go: &GoInfo{Equality: elementEquality(t, tc.source)}}, Go: &GoInfo{GoKind: "slice"}}, Validate: []ValidateRule{{Tag: "unique", Param: tc.selector}}}
			err := ValidateZodFieldRules(field)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("error=%v, want %q", err, tc.reason)
			}
			if _, ok := ZodRulePredicate(field, field.Validate[0], "value"); ok {
				t.Fatal("unsupported Go equality emitted")
			}
		})
	}
}

// elementEquality describes how Go compares values of the type expression given.
func elementEquality(t *testing.T, source string) *GoEqualityType {
	t.Helper()
	return DescribeEquality(graphTypes(t, "type Element "+source).Scope().Lookup("Element").Type())
}

func TestGoUniqueSelectionDoesNotRequireComparableParent(t *testing.T) {
	d := elementEquality(t, "struct { ID *int `json:\"wireID\"`; Payload map[string]int }")
	field := Field{Tree: Array{Elem: Prim{Go: &GoInfo{Equality: d}}, Go: &GoInfo{GoKind: "slice"}}, Validate: []ValidateRule{{Tag: "unique", Param: "ID"}}}
	if err := ValidateZodFieldRules(field); err != nil {
		t.Fatal(err)
	}
	expression, ok := ZodRulePredicate(field, field.Validate[0], "value")
	if !ok || !strings.Contains(expression, `["wireID"]`) {
		t.Fatalf("selected field not retained: %s", expression)
	}
	field.Validate[0].Param = ""
	if err := ValidateZodFieldRules(field); err == nil {
		t.Fatal("whole struct must reject noncomparable payload")
	}
}

// Go selects the outer of two fields with one name, as JSON does.
func TestGoUniqueSelectsTheFieldThatHidesAnother(t *testing.T) {
	pkg := graphTypes(t, "type Titled struct { Name string; Page int }; type Chapter struct { Titled; Name string }")
	field := Field{
		Tree:     Array{Elem: Prim{Go: &GoInfo{Equality: DescribeEquality(pkg.Scope().Lookup("Chapter").Type())}}, Go: &GoInfo{GoKind: "slice"}},
		Validate: []ValidateRule{{Tag: "unique", Param: "Name"}},
	}
	if err := ValidateZodFieldRules(field); err != nil {
		t.Error(err)
	}
}

func TestResolveFieldClonesEqualityMetadata(t *testing.T) {
	original := Field{Tree: Prim{Go: &GoInfo{Equality: elementEquality(t, "struct { Value [1]int }")}}}
	cloned := resolveField(original, nil)
	cloned.Go().Equality.Fields[0].Type.Element.Kind = "string"
	if original.Go().Equality.Fields[0].Type.Element.Kind != "int" {
		t.Fatal("resolved metadata mutated mapper metadata")
	}
}

// Structs that all point at each other have a path for every order of them.
// The description must not hold them all.
func TestGoEqualityStopsBehindPointers(t *testing.T) {
	const structs = 6
	var source strings.Builder
	for i := range structs {
		fmt.Fprintf(&source, "type N%d struct {\n", i)
		for j := range structs {
			fmt.Fprintf(&source, "F%d *N%d\n", j, j)
		}
		source.WriteString("}\n")
	}
	var count func(*GoEqualityType) int
	count = func(d *GoEqualityType) int {
		if d == nil {
			return 0
		}
		n := 1 + count(d.Element)
		for _, field := range d.Fields {
			n += count(field.Type)
		}
		return n
	}
	root := graphTypes(t, source.String()).Scope().Lookup("N0").Type()
	if got, limit := count(DescribeEquality(root)), 1+structs+structs*structs+structs*structs*structs; got > limit {
		t.Errorf("%d structs take %d descriptions, want at most %d", structs, got, limit)
	}
}
