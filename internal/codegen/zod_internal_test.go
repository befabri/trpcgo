package codegen

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/typemap"
)

func TestFieldToZodComplexTypes(t *testing.T) {
	tests := []struct {
		name  string
		field typemap.Field
		style typemap.ZodStyle
		want  string
	}{
		{
			name:  "optional named reference standard",
			field: typemap.Field{Tree: typemap.Ref{ID: "User"}, Optional: true},
			style: typemap.ZodStandard,
			want:  "UserSchema.optional()",
		},
		{
			name:  "optional named reference mini",
			field: typemap.Field{Tree: typemap.Ref{ID: "User"}, Optional: true},
			style: typemap.ZodMini,
			want:  "z.optional(UserSchema)",
		},
		{
			name:  "record with concrete generic schema metadata",
			field: typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Ref{ID: "User"}}, Zod: typemap.Ref{ID: "BoxUser"}}}},
			style: typemap.ZodStandard,
			want:  "z.record(z.string(), BoxUserSchema)",
		},
		{
			name:  "optional record mini",
			field: typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Ref{ID: "User"}}, Optional: true},
			style: typemap.ZodMini,
			want:  "z.optional(z.record(z.string(), UserSchema))",
		},
		{
			name: "array constraints mini",
			field: typemap.Field{Tree: typemap.Array{Elem: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Go: &typemap.GoInfo{GoKind: "slice"}}, Validate: []typemap.ValidateRule{
				{Tag: "min", Param: "1"},
				{Tag: "max", Param: "3"},
				{Tag: "len", Param: "2"},
			}, Optional: true},
			style: typemap.ZodMini,
			want:  "(((([]).length >= 1) && (([]).length <= 3) && (([]).length === 2)) ? z.optional(z.array(z.int()).check(z.minLength(1), z.maxLength(3), z.length(2))) : z.array(z.int()).check(z.minLength(1), z.maxLength(3), z.length(2)))",
		},
		{
			name: "array constraints normalize validator length params",
			field: typemap.Field{Tree: typemap.Array{Elem: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Go: &typemap.GoInfo{GoKind: "slice"}}, Validate: []typemap.ValidateRule{
				{Tag: "min", Param: "0x10"},
			}},
			style: typemap.ZodStandard,
			want:  "z.array(z.string()).check(z.minLength(16))",
		},
		{
			name: "pointer string element required does not imply non-empty",
			field: typemap.Field{Tree: typemap.Array{Elem: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string", IsPointer: true}}, Go: &typemap.GoInfo{GoKind: "slice"}}, ElementValidate: []typemap.ValidateRule{
				{Tag: "required"},
			}},
			style: typemap.ZodStandard,
			want:  "z.array(z.string())",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fieldToZod(tt.field, tt.style); got != tt.want {
				t.Errorf("fieldToZod() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWriteZodAliasAndExtendedObjectPaths(t *testing.T) {
	procs := []ProcEntry{{Path: "create", ProcType: "mutation", Input: typemap.Ref{ID: "Child"}, Output: typemap.Prim{Name: "void"}}}
	defs := []typemap.TypeDef{
		{Name: "ID", Kind: typemap.TypeDefAlias, Alias: typemap.Prim{Name: "string"}},
		{Name: "Base", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "id", Tree: typemap.Ref{ID: "ID"}}}},
		{Name: "Audit", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "createdAt"}}},
		{Name: "Child", Kind: typemap.TypeDefInterface, Bases: []typemap.Extend{{Base: typemap.Ref{ID: "Base"}}, {Base: typemap.Ref{ID: "Audit"}, Partial: true}}, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "name"}}},
	}

	var buf bytes.Buffer
	if err := WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	for _, want := range []string{
		"export const IDSchema = z.string().meta({ id: \"ID\" });",
		"export const ChildSchema = z.strictObject({\n  id: IDSchema,\n  createdAt: z.string().optional(),\n  name: z.string(),",
		"id: IDSchema",
		"name: z.string()",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
}

func TestWriteZodCrossFieldUsesSafePropertyAccess(t *testing.T) {
	procs := []ProcEntry{{Path: "create", ProcType: "mutation", Input: typemap.Ref{ID: "Window"}, Output: typemap.Prim{Name: "void"}}}
	defs := []typemap.TypeDef{
		{
			Name: "Window",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Name: "start-date"},
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Name: "end-date"},
			},
			Refinements: []typemap.Refinement{
				{Field: "end-date", Op: ">=", OtherField: "start-date", Tag: "gtefield"},
			},
		},
	}

	var buf bytes.Buffer
	if err := WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	if !strings.Contains(output, `data["end-date"] >= data["start-date"]`) {
		t.Fatalf("cross-field refinement should use bracket property access:\n%s", output)
	}
	if strings.Contains(output, `data."end-date"`) {
		t.Fatalf("cross-field refinement emitted invalid dot access:\n%s", output)
	}
	if !strings.Contains(output, `path: ["end-date"]`) {
		t.Fatalf("cross-field refinement path should be quoted safely:\n%s", output)
	}
}

func TestUnsupportedCommentEscapesCommentTerminators(t *testing.T) {
	comment := unsupportedComment([]typemap.ValidateRule{{Tag: "custom", Param: "x */ alert(1)"}})
	if strings.Contains(comment[:len(comment)-2], "*/") {
		t.Fatalf("unsupported comment contains embedded terminator: %q", comment)
	}
	if !strings.Contains(comment, "x * / alert(1)") {
		t.Fatalf("unsupported comment did not preserve sanitized text: %q", comment)
	}
}

func TestWriteZodSingleNumericConstantKeepsInputOpen(t *testing.T) {
	procs := []ProcEntry{{Path: "create", ProcType: "mutation", Input: typemap.Ref{ID: "Input"}, Output: typemap.Prim{Name: "void"}}}
	defs := []typemap.TypeDef{
		{
			Name:   "Input",
			Kind:   typemap.TypeDefInterface,
			Fields: []typemap.Field{{Name: "priority", Tree: typemap.Ref{ID: "Priority"}}},
		},
		{
			Name:         "Priority",
			Kind:         typemap.TypeDefUnion,
			UnionMembers: []string{"1"},
		},
	}

	var buf bytes.Buffer
	if err := WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	if !strings.Contains(output, "export const PrioritySchema = z.number()") {
		t.Fatalf("single Go constant must not restrict the numeric input, got:\n%s", output)
	}
	if strings.Contains(output, "z.union([z.literal(1)])") {
		t.Fatalf("single numeric union emitted invalid one-option union:\n%s", output)
	}
}

func TestWriteZodRejectsUnresolvedGenericWithoutPartialOutput(t *testing.T) {
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		defs := []typemap.TypeDef{{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "values", Tree: typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Ref{ID: "User"}}}}}}}}
		var output bytes.Buffer
		err := WriteZodSchemas(&output, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, defs, style, ZodOptions{})
		if err == nil || !strings.Contains(err.Error(), "Input.values[]") || !strings.Contains(err.Error(), "requires concrete Go type metadata") {
			t.Fatalf("expected contextual unresolved generic error, got %v", err)
		}
		if output.Len() != 0 {
			t.Fatalf("generation wrote a partial module before returning %v: %s", err, output.String())
		}
	}
}

func TestObjectUnknownFieldPolicyPreservesObjectAPI(t *testing.T) {
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		for _, allow := range []bool{false, true} {
			t.Run(fmt.Sprintf("style%d/allow%v", style, allow), func(t *testing.T) {
				def := typemap.TypeDef{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{
					{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "value"},
					{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "supplied", ZodOmit: true},
					{Tree: typemap.Object{Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "value"}}, Go: &typemap.GoInfo{GoKind: "struct"}}, Name: "nested"},
				}}
				var output bytes.Buffer
				emitter := zodSchemaEmitter{style: style, allowUnknownFields: allow}
				emitter.writeObject(newErrWriter(&output), def, nil)
				imported := "zod"
				if style == typemap.ZodMini {
					imported = "zod/mini"
				}
				program := fmt.Sprintf(`import * as z from %q;
%s
const valid = {value:'ok',nested:{value:'ok'}};
const supplied = InputSchema.parse({...valid,supplied:{by:'transport'}});
if (!supplied.supplied || !InputSchema.shape.supplied) throw new Error('known omitted field was discarded');
for (const input of [{...valid,extra:1},{...valid,nested:{value:'ok',extra:1}}]) {
 const result = z.safeParse(InputSchema,input);
 if(result.success !== Boolean(%t)) throw new Error('unknown field policy mismatch: '+JSON.stringify(input));
 if(result.success && JSON.stringify(result.data)!==JSON.stringify(input)) throw new Error('unknown fields were discarded');
}
if (!InputSchema.shape.value) throw new Error('object shape API lost');
`, imported, output.String(), allow)
				if style == typemap.ZodStandard {
					program += `if(!InputSchema.safeExtend({additional:z.string()}).safeParse({...valid,additional:'ok'}).success) throw new Error('safeExtend unavailable');`
				}
				runHelperProgram(t, map[string]string{"main.ts": program})
			})
		}
	}
}

func TestPublicGoConstantsRemainOpen(t *testing.T) {
	for _, tc := range []struct{ kind, ts, literal string }{{"string", "string", `"known"`}, {"int8", "number", "1"}} {
		def := typemap.TypeDef{Name: "Value", Kind: typemap.TypeDefUnion, UnionMembers: []string{tc.literal}, Underlying: &typemap.Field{Tree: typemap.Prim{Name: tc.ts, Go: &typemap.GoInfo{GoKind: tc.kind}}}}
		var output bytes.Buffer
		writeTypeDef(newErrWriter(&output), def)
		open := tc.ts
		if open == "string" {
			open = "(string & {})"
		}
		expected := "export type Value = " + tc.literal + " | " + open + ";"
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("public type must admit unnamed Go values: %s", output.String())
		}
	}
}

// An anonymous struct is emitted inline even through an alias. Its fields
// determine the dependencies of the surrounding schema, including cycles.
func TestZodInlineAliasDependencies(t *testing.T) {
	row := typemap.Object{Fields: []typemap.Field{
		{Name: "item", Tree: typemap.Ref{ID: "Item"}},
		{Name: "parent", Tree: typemap.Ref{ID: "Parent"}, Optional: true},
		{Name: "extra", Tree: typemap.Ref{ID: "Extra"}, ZodOmit: true},
	}}
	alias := typemap.Ref{ID: "Row", Go: &typemap.GoInfo{Inline: typemap.Info(row).Inline}}
	defs := map[string]typemap.TypeDef{
		"Parent": {Name: "Parent", Fields: []typemap.Field{{Name: "rows", Tree: typemap.Array{Elem: alias}}}},
		"Row":    {Name: "Row", Kind: typemap.TypeDefAlias, Alias: row},
		"Item":   {Name: "Item"},
		"Extra":  {Name: "Extra"},
	}
	roots := map[string]bool{"Parent": true}
	plan := topologicalSort(transitiveReachable(roots, defs), defs)
	if !slices.Equal(plan.Order, []string{"Item", "Parent"}) || !plan.Cycles["Parent"]["Parent"] {
		t.Errorf("unexpected dependencies through inline alias: %+v", plan)
	}
	roots["Row"] = true
	plan = topologicalSort(transitiveReachable(roots, defs), defs)
	if !slices.Equal(plan.Order, []string{"Item", "Parent", "Row"}) {
		t.Errorf("unexpected order for explicit alias root: %v", plan.Order)
	}
}

func TestZodUnvalidatedTypesFollowValidatorTraversal(t *testing.T) {
	profile := typemap.TypeDef{Name: "Profile", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{
		{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "name", Validate: []typemap.ValidateRule{{Tag: "required"}}},
		{Tree: typemap.Ref{ID: "Address", Go: &typemap.GoInfo{GoKind: "struct"}}, Name: "address"},
	}}
	address := typemap.TypeDef{Name: "Address", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "city"}}}
	element := typemap.Ref{ID: "Profile", Go: &typemap.GoInfo{GoKind: "struct"}}
	for _, tc := range []struct {
		name  string
		field typemap.Field
		want  map[string]bool
	}{
		{name: "slice without dive", field: typemap.Field{Tree: typemap.Array{Elem: element, Go: &typemap.GoInfo{GoKind: "slice"}}, Name: "items", Validate: []typemap.ValidateRule{{Tag: "min", Param: "1"}}}, want: map[string]bool{"Profile": true, "Address": true}},
		{name: "slice with dive", field: typemap.Field{Tree: typemap.Array{Elem: element, Go: &typemap.GoInfo{GoKind: "slice"}}, Name: "items", ElementValidate: []typemap.ValidateRule{}}, want: map[string]bool{}},
		{name: "map without dive", field: typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Value: element, Go: &typemap.GoInfo{GoKind: "map"}}, Name: "items"}, want: map[string]bool{"Profile": true, "Address": true}},
		{name: "structonly field", field: typemap.Field{Tree: typemap.Ref{ID: "Profile", Go: &typemap.GoInfo{GoKind: "struct"}}, Name: "profile", Validate: []typemap.ValidateRule{{Tag: "structonly"}}}, want: map[string]bool{"Profile": true, "Address": true}},
		{name: "plain struct field", field: typemap.Field{Tree: typemap.Ref{ID: "Profile", Go: &typemap.GoInfo{GoKind: "struct"}}, Name: "profile"}, want: map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defs := map[string]typemap.TypeDef{
				"Input":   {Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{tc.field}},
				"Profile": profile,
				"Address": address,
			}
			reachable := map[string]bool{"Input": true, "Profile": true, "Address": true}
			got := zodUnvalidatedTypes(defs, reachable, zodRootCollections(defs, reachable))
			if len(got) != len(tc.want) {
				t.Fatalf("unvalidated = %v, want %v", got, tc.want)
			}
			for name := range tc.want {
				if !got[name] {
					t.Fatalf("unvalidated = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// allStatements renders every statement of m, for a test program that calls
// the helpers directly.
func allStatements(m *zodModule) string {
	var b strings.Builder
	for _, statement := range m.statements {
		b.WriteString(statement.text + "\n\n")
	}
	return b.String()
}

// A module writes its exports, the statements that declare nothing, and what
// those use, transitively and in declaration order. References inside strings,
// comments and regular expressions do not count.
func TestZodModuleWritesWhatItsExportsUse(t *testing.T) {
	var m zodModule
	m.add(`import { z } from "zod";`)
	m.add(`import * as unused from "./unused";`)
	m.addSource(`type $Shape = { a: number };
type $Unused = { b: number };

// helper checks a value.
function $helper(value: unknown): boolean {
  return $inner(value) && /["$unusedByRegex]/.test("$unusedByString");
}
function $inner(value: unknown): boolean {
  // $unusedByComment
  return value !== undefined;
}
function $recursive(value: number): number {
  return value === 0 ? 0 : $recursive(value - 1);
}
const $unusedByString = 1;
const $unusedByRegex = 2;
const $unusedByComment = 3;`)
	m.add(`export const ASchema = z.custom<$Shape>($helper);`)
	m.add(`z.config({});`)
	var out strings.Builder
	if err := m.write(&out); err != nil {
		t.Fatal(err)
	}
	want := `// Code generated by trpcgo. DO NOT EDIT.

import { z } from "zod";

type $Shape = { a: number };

// helper checks a value.
function $helper(value: unknown): boolean {
  return $inner(value) && /["$unusedByRegex]/.test("$unusedByString");
}

function $inner(value: unknown): boolean {
  // $unusedByComment
  return value !== undefined;
}

export const ASchema = z.custom<$Shape>($helper);

z.config({});
`
	if out.String() != want {
		t.Errorf("module:\n%s\nwant:\n%s", out.String(), want)
	}
}

// Source text splits before each top-level declaration, and the comments
// directly above one move with it.
func TestZodModuleSplitsSourceAtDeclarations(t *testing.T) {
	var m zodModule
	m.addSource(`// first
const $a = 1;
/**
 * second
 */
export function b(): void {
  const inner = 1;
  type Local = string;
  void inner;
}
type $C = string;
let $d: string | undefined;`)
	var got []string
	for _, statement := range m.statements {
		got = append(got, fmt.Sprintf("%s %t %q", statement.name, statement.exported, statement.text))
	}
	want := []string{
		`$a false "// first\nconst $a = 1;"`,
		`b true "/**\n * second\n */\nexport function b(): void {\n  const inner = 1;\n  type Local = string;\n  void inner;\n}"`,
		`$C false "type $C = string;"`,
		`$d false "let $d: string | undefined;"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("statements:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A floor at the first minor of a major has no older minor to name.
func TestZodVersionCheckAtMinorZero(t *testing.T) {
	floor := ZodMinimumVersion
	t.Cleanup(func() { ZodMinimumVersion = floor })
	ZodMinimumVersion = [3]int{5, 0, 2}
	if check := zodVersionCheck(); !strings.Contains(check, "extends { major: 5; minor: never } ?") || !strings.Contains(check, "need zod 5.0.2 or newer") {
		t.Fatalf("version check for a floor at minor 0:\n%s", check)
	}
}
