package codegen_test

import (
	"bytes"
	"io"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/tstest"
	"github.com/befabri/trpcgo/internal/typemap"
)

func testdataDir(name string) string {
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(thisFile), "..", "analysis", "testdata", name)
}

func generateFromFixture(t *testing.T, name string) string {
	t.Helper()
	dir := testdataDir(name)
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := codegen.Generate(&buf, result, result.TypeMetas, nil); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// containsLine checks that at least one line in output contains substr after trimming.
func containsLine(output, substr string) bool {
	for line := range strings.SplitSeq(output, "\n") {
		if strings.Contains(strings.TrimSpace(line), substr) {
			return true
		}
	}
	return false
}

func TestGenerateFromBasicFixture(t *testing.T) {
	output := generateFromFixture(t, "basic")

	checks := []string{
		"export interface User {",
		"export interface GetUserByIdInput {",
		"export interface CreateUserInput {",
		"export type AppRouter =",
		"$Query<GetUserByIdInput, User>",
		"$Query<void, User[]>",
		"$Mutation<CreateUserInput, User>",
		"$Subscription<void, User>",
		"user: {",
	}
	for _, c := range checks {
		if !strings.Contains(output, c) {
			t.Errorf("output missing %q", c)
		}
	}
}

// TestGenerateCrossPackageEnum is the end-to-end guard for cross-package const
// discovery. The crosspkg fixture's response references an enum declared in an
// imported, non-scanned package (domain.Status). Before the fix that field
// generated as `status: string` with no Status union; this asserts the fixed
// behavior at the generated-output layer, where the bug actually surfaced.
func TestGenerateCrossPackageEnum(t *testing.T) {
	output := generateFromFixture(t, "crosspkg")

	t.Run("imported enum emits a union referenced by the field", func(t *testing.T) {
		if !strings.Contains(output, `export type Status = "PENDING" | "RUNNING" | "DONE" | "FAILED" | (string & {});`) {
			t.Errorf("missing cross-package Status union\n%s", output)
		}
		if !containsLine(output, "status: Status;") {
			t.Errorf("status field should reference the Status union\n%s", output)
		}
		if containsLine(output, "status: string;") {
			t.Errorf("status field collapsed to string — cross-package enum not discovered\n%s", output)
		}
	})

	t.Run("same-package enum still emits a union", func(t *testing.T) {
		if !strings.Contains(output, `export type Role = "viewer" | "admin" | "owner" | (string & {});`) {
			t.Errorf("missing same-package Role union\n%s", output)
		}
		if !containsLine(output, "role: Role;") {
			t.Errorf("role field should reference the Role union\n%s", output)
		}
	})

	t.Run("transitive imported enum emits a union", func(t *testing.T) {
		if !strings.Contains(output, `export type Phase = "queued" | "processing" | "completed" | (string & {});`) {
			t.Errorf("missing transitive Phase union\n%s", output)
		}
		if !containsLine(output, "phase: Phase;") {
			t.Errorf("phase field should reference the Phase union\n%s", output)
		}
		if containsLine(output, "phase: string;") {
			t.Errorf("phase field collapsed to string — transitive enum not discovered\n%s", output)
		}
	})

	t.Run("stdlib enum stays a primitive", func(t *testing.T) {
		// time.Duration must not become a numeric union; the same-module gate
		// keeps dependency enums out.
		if !containsLine(output, "timeout: number;") {
			t.Errorf("time.Duration field should stay number\n%s", output)
		}
		if strings.Contains(output, "export type Duration =") {
			t.Errorf("time.Duration leaked a union into output\n%s", output)
		}
	})
}

func TestGenerateEnhanced(t *testing.T) {
	output := generateFromFixture(t, "enhanced")

	t.Run("union type Status with all values", func(t *testing.T) {
		if !strings.Contains(output, "export type Status = ") {
			t.Fatalf("missing Status union type.\nOutput:\n%s", output)
		}
		// Verify it's a proper union with pipe separators.
		for line := range strings.SplitSeq(output, "\n") {
			if strings.Contains(line, "export type Status = ") {
				for _, val := range []string{`"active"`, `"pending"`, `"banned"`} {
					if !strings.Contains(line, val) {
						t.Errorf("Status union missing value %s in line: %s", val, line)
					}
				}
				if strings.Count(line, "|") != 3 {
					t.Errorf("Status union should have 3 pipe separators including the open scalar, got line: %s", line)
				}
				break
			}
		}
	})

	t.Run("integer union type Priority", func(t *testing.T) {
		if !strings.Contains(output, "export type Priority = ") {
			t.Fatalf("missing Priority union type.\nOutput:\n%s", output)
		}
		for line := range strings.SplitSeq(output, "\n") {
			if strings.Contains(line, "export type Priority = ") {
				for _, val := range []string{"1", "2", "3"} {
					if !strings.Contains(line, val) {
						t.Errorf("Priority union missing value %s in line: %s", val, line)
					}
				}
				break
			}
		}
	})

	t.Run("type alias UserRole", func(t *testing.T) {
		if !containsLine(output, "export type UserRole = string;") {
			t.Errorf("missing UserRole alias.\nOutput:\n%s", output)
		}
	})

	t.Run("JSDoc on type", func(t *testing.T) {
		// The comment should appear as JSDoc before the User interface.
		idx := strings.Index(output, "User represents a registered user.")
		if idx == -1 {
			t.Fatalf("missing JSDoc for User.\nOutput:\n%s", output)
		}
		// JSDoc should appear before the interface declaration.
		ifaceIdx := strings.Index(output, "export interface User {")
		if ifaceIdx == -1 || idx > ifaceIdx {
			t.Errorf("JSDoc should appear before interface declaration")
		}
	})

	t.Run("JSDoc on field", func(t *testing.T) {
		commentIdx := strings.Index(output, "The unique identifier.")
		if commentIdx == -1 {
			t.Fatalf("missing JSDoc for ID field.\nOutput:\n%s", output)
		}
		// The id field should appear shortly after the comment (within User interface).
		rest := output[commentIdx:]
		found := strings.Contains(rest, "id: string;")
		if !found {
			t.Errorf("id field not found after JSDoc comment.\nOutput:\n%s", output)
		}
	})

	t.Run("readonly from tstype tag", func(t *testing.T) {
		if !containsLine(output, "readonly createdAt: string;") {
			t.Errorf("missing readonly createdAt.\nOutput:\n%s", output)
		}
	})

	t.Run("tstype override with commas", func(t *testing.T) {
		// Record<string, unknown> has a comma — must not be split by parser.
		if !containsLine(output, "metadata: Record<string, unknown>;") {
			t.Errorf("missing tstype override for metadata.\nOutput:\n%s", output)
		}
	})

	t.Run("json skip field excluded", func(t *testing.T) {
		if strings.Contains(output, "secret") || strings.Contains(output, "Secret") {
			t.Errorf("json:\"-\" field should be excluded.\nOutput:\n%s", output)
		}
	})

	t.Run("tstype skip field excluded", func(t *testing.T) {
		if strings.Contains(output, "debug") || strings.Contains(output, "Debug") {
			t.Errorf("tstype:\"-\" field should be excluded.\nOutput:\n%s", output)
		}
	})

	t.Run("optional pointer field", func(t *testing.T) {
		if !containsLine(output, "bio?: string;") {
			t.Errorf("pointer field bio should be optional.\nOutput:\n%s", output)
		}
	})

	t.Run("required overrides optional on pointer", func(t *testing.T) {
		// avatar is *string but has tstype:",required" — should NOT be optional.
		if containsLine(output, "avatar?:") {
			t.Errorf("avatar should not be optional (tstype required overrides pointer).\nOutput:\n%s", output)
		}
		if !containsLine(output, "avatar: string;") {
			t.Errorf("avatar should be required string.\nOutput:\n%s", output)
		}
	})

	t.Run("generic interface with type param", func(t *testing.T) {
		if !strings.Contains(output, "export interface Paginated<T>") {
			t.Errorf("missing Paginated<T> generic interface.\nOutput:\n%s", output)
		}
		if !containsLine(output, "items: T[];") {
			t.Errorf("Paginated should have items: T[].\nOutput:\n%s", output)
		}
		if !containsLine(output, "total: number;") {
			t.Errorf("Paginated should have total: number.\nOutput:\n%s", output)
		}
	})

	t.Run("generic instantiation in procedure", func(t *testing.T) {
		if !strings.Contains(output, "Paginated<User>") {
			t.Errorf("missing Paginated<User> instantiation.\nOutput:\n%s", output)
		}
	})

	t.Run("named type used as field type", func(t *testing.T) {
		if !containsLine(output, "status: Status;") {
			t.Errorf("status should reference Status type.\nOutput:\n%s", output)
		}
		if !containsLine(output, "priority: Priority;") {
			t.Errorf("priority should reference Priority type.\nOutput:\n%s", output)
		}
	})

	t.Run("User interface emitted exactly once", func(t *testing.T) {
		// User is returned by both user.get and user.create — should only have one interface.
		count := strings.Count(output, "export interface User {")
		if count != 1 {
			t.Errorf("User interface emitted %d times, want 1.\nOutput:\n%s", count, output)
		}
	})

	t.Run("procedure types", func(t *testing.T) {
		if !strings.Contains(output, "$Query<GetUserInput, User>") {
			t.Errorf("missing query procedure.\nOutput:\n%s", output)
		}
		if !strings.Contains(output, "$Query<void, Paginated<User>>") {
			t.Errorf("missing void query with generic output.\nOutput:\n%s", output)
		}
		if !strings.Contains(output, "$Mutation<CreateUserInput, User>") {
			t.Errorf("missing mutation procedure.\nOutput:\n%s", output)
		}
	})

	t.Run("idempotent generation", func(t *testing.T) {
		second := generateFromFixture(t, "enhanced")
		if output != second {
			t.Error("generating twice should produce identical output")
		}
	})
}

func TestGenerateEnhancedDiveArray(t *testing.T) {
	output := generateFromFixture(t, "enhanced")

	// CreateUserInput should have tags field as string[].
	if !containsLine(output, "tags: string[];") {
		t.Errorf("missing tags field in CreateUserInput.\nOutput:\n%s", output)
	}

	// json.RawMessage is opaque JSON, never a base64 string.
	if !containsLine(output, "payload: unknown;") {
		t.Errorf("json.RawMessage field should be unknown.\nOutput:\n%s", output)
	}

	// The TS interface output is type-level only — dive doesn't affect it.
	// Verify that validate tags don't leak into the interface output.
	if strings.Contains(output, "dive") {
		t.Errorf("validate tag 'dive' should not appear in TS output.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "validate") {
		t.Errorf("validate tags should not appear in TS output.\nOutput:\n%s", output)
	}
}

func TestZodSchemaFromEnhanced(t *testing.T) {
	dir := testdataDir("enhanced")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	genResult, err := codegen.Generate(&buf, result, result.TypeMetas, nil)
	if err != nil {
		t.Fatal(err)
	}

	var zodBuf bytes.Buffer
	if err := codegen.WriteZodSchemas(&zodBuf, genResult.Procs, genResult.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	zodOutput := zodBuf.String()

	t.Run("import line", func(t *testing.T) {
		if !strings.Contains(zodOutput, `import { z } from "zod";`) {
			t.Errorf("missing Zod import line.\nOutput:\n%s", zodOutput)
		}
	})

	t.Run("CreateUserInputSchema present", func(t *testing.T) {
		if !strings.Contains(zodOutput, "export const CreateUserInputSchema = z.strictObject(") {
			t.Errorf("missing CreateUserInputSchema.\nOutput:\n%s", zodOutput)
		}
	})

}

func TestZodMiniOutput(t *testing.T) {
	dir := testdataDir("enhanced")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	genResult, err := codegen.Generate(&buf, result, result.TypeMetas, nil)
	if err != nil {
		t.Fatal(err)
	}

	var zodBuf bytes.Buffer
	if err := codegen.WriteZodSchemas(&zodBuf, genResult.Procs, genResult.Defs, typemap.ZodMini, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	zodOutput := zodBuf.String()

	t.Run("mini import line", func(t *testing.T) {
		if !strings.Contains(zodOutput, `import * as z from "zod/mini";`) {
			t.Errorf("missing Zod Mini import line.\nOutput:\n%s", zodOutput)
		}
	})

	t.Run("standard import absent", func(t *testing.T) {
		if strings.Contains(zodOutput, `import { z } from "zod";`) {
			t.Errorf("standard Zod import should not appear in Mini output.\nOutput:\n%s", zodOutput)
		}
	})

	t.Run("schemas still present", func(t *testing.T) {
		if !strings.Contains(zodOutput, "CreateUserInputSchema") {
			t.Errorf("missing CreateUserInputSchema in Mini output.\nOutput:\n%s", zodOutput)
		}
	})

	// Compare with standard output to verify they differ.
	var stdBuf bytes.Buffer
	if err := codegen.WriteZodSchemas(&stdBuf, genResult.Procs, genResult.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	stdOutput := stdBuf.String()

	t.Run("mini differs from standard", func(t *testing.T) {
		if zodOutput == stdOutput {
			t.Error("Mini output should differ from Standard output")
		}
	})
}

func TestZodDiveArrayStructElement(t *testing.T) {
	// When dive target is a struct, element constraints don't apply — just use schema ref.
	procs := []codegen.ProcEntry{
		{Path: "orders.create", ProcType: "mutation", InputTS: "CreateOrderInput", OutputTS: "Order"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "CreateOrderInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{
					Name:   "items",
					Type:   "ItemInput[]",
					GoKind: "slice",
					Validate: []typemap.ValidateRule{
						{Tag: "required"},
						{Tag: "min", Param: "1"},
					},
					ElementValidate: []typemap.ValidateRule{},
					Element:         &typemap.ElementType{GoKind: "struct"},
				},
			},
		},
		{
			Name: "ItemInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "sku", Type: "string", GoKind: "string"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// Struct elements use schema reference, not inline constraints.
	if !strings.Contains(output, "z.array(ItemInputSchema).check(z.minLength(1))") {
		t.Errorf("missing struct element array.\nOutput:\n%s", output)
	}

	// ItemInputSchema should be emitted before CreateOrderInputSchema (topo sort).
	itemIdx := strings.Index(output, "ItemInputSchema = z.strictObject")
	createIdx := strings.Index(output, "CreateOrderInputSchema = z.strictObject")
	if itemIdx < 0 || createIdx < 0 {
		t.Fatalf("missing schemas.\nOutput:\n%s", output)
	}
	if itemIdx > createIdx {
		t.Errorf("ItemInputSchema should be emitted before CreateOrderInputSchema (dependency order)")
	}
}

func TestZodDiveArrayNoElementRules(t *testing.T) {
	// Array with dive but no element rules — should use plain element ref.
	procs := []codegen.ProcEntry{
		{Path: "items.create", ProcType: "mutation", InputTS: "Input", OutputTS: "Output"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "Input",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{
					Name:            "ids",
					Type:            "string[]",
					GoKind:          "slice",
					Validate:        []typemap.ValidateRule{{Tag: "required"}},
					ElementValidate: nil,
					Element:         &typemap.ElementType{GoKind: "string"},
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// No element rules → z.array(z.string()), no element-level constraints.
	if !strings.Contains(output, "z.array(z.string())") {
		t.Errorf("missing plain array without element constraints.\nOutput:\n%s", output)
	}
}

func TestZodIntegerUnion(t *testing.T) {
	// Inferred Go constants retain the numeric base without closing its values.
	procs := []codegen.ProcEntry{
		{Path: "task.create", ProcType: "mutation", InputTS: "TaskInput", OutputTS: "void"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "TaskInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "priority", Type: "Priority", GoKind: ""},
			},
		},
		{
			Name:         "Priority",
			Kind:         typemap.TypeDefUnion,
			UnionMembers: []string{"1", "2", "3"},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// Inferred constants keep the underlying numeric input open.
	want := "PrioritySchema = z.number()"
	if !strings.Contains(output, want) {
		t.Errorf("inferred integer constants must not restrict Go-valid inputs.\nwant: %s\nOutput:\n%s", want, output)
	}

	// Must NOT use z.enum for integers.
	if strings.Contains(output, "z.enum(") {
		t.Errorf("integer union should not use z.enum().\nOutput:\n%s", output)
	}
}

func TestZodStringConstantsKeepInputsOpen(t *testing.T) {
	// Go constants suggest common values without closing the type.
	procs := []codegen.ProcEntry{
		{Path: "user.create", ProcType: "mutation", InputTS: "UserInput", OutputTS: "void"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "UserInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "status", Type: "Status", GoKind: ""},
			},
		},
		{
			Name:         "Status",
			Kind:         typemap.TypeDefUnion,
			UnionMembers: []string{`"active"`, `"pending"`, `"banned"`},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	want := `StatusSchema = z.string()`
	if !strings.Contains(output, want) {
		t.Errorf("inferred string constants must keep the scalar schema open.\nwant: %s\nOutput:\n%s", want, output)
	}
}

func TestZodCyclicLazy(t *testing.T) {
	// Cyclic types must use z.lazy() to avoid referencing the schema before it's defined.
	procs := []codegen.ProcEntry{
		{Path: "tree.create", ProcType: "mutation", InputTS: "TreeNode", OutputTS: "void"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "TreeNode",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "label", Type: "string", GoKind: "string"},
				{Name: "children", Type: "TreeNode[]", GoKind: "slice"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// Only the recursive field is lazy, so the schema stays a plain z.strictObject.
	if !strings.Contains(output, `children: z.lazy((): z.ZodType<$TreeNode["children"], $TreeNode["children"]> => z.array(TreeNodeSchema))`) {
		t.Errorf("cyclic field should be lazy and explicitly typed.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "export const TreeNodeSchema = z.strictObject(") {
		t.Errorf("cyclic schema should retain object operations.\nOutput:\n%s", output)
	}

	// Self-reference should just use TreeNodeSchema.
	if !strings.Contains(output, "z.array(TreeNodeSchema)") {
		t.Errorf("cyclic field should reference TreeNodeSchema.\nOutput:\n%s", output)
	}
}

func TestZodNonCyclicUnchanged(t *testing.T) {
	// Non-cyclic types should NOT use z.lazy().
	procs := []codegen.ProcEntry{
		{Path: "user.create", ProcType: "mutation", InputTS: "UserInput", OutputTS: "void"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "UserInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "name", Type: "string", GoKind: "string"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if strings.Contains(output, "z.lazy") {
		t.Errorf("non-cyclic type should not use z.lazy().\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "export const UserInputSchema = z.strictObject(") {
		t.Errorf("non-cyclic type should use plain z.strictObject().\nOutput:\n%s", output)
	}
}

func TestZodMutualCycle(t *testing.T) {
	// Mutual recursion: A references B, B references A.
	procs := []codegen.ProcEntry{
		{Path: "item.create", ProcType: "mutation", InputTS: "NodeA", OutputTS: "void"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "NodeA",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "b", Type: "NodeB", GoKind: ""},
			},
		},
		{
			Name: "NodeB",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "a", Type: "NodeA", GoKind: ""},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// DFS visits NodeA first (sorted), discovers back-edge NodeB→NodeA,
	// so NodeB's a field is lazy.
	if !strings.Contains(output, `a: z.lazy((): z.ZodType<$NodeB["a"], $NodeB["a"]> => NodeASchema)`) {
		t.Errorf("back-edge field should use z.lazy with type annotation.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "NodeASchema = z.strictObject(") {
		t.Errorf("NodeA should be plain z.strictObject.\nOutput:\n%s", output)
	}

	lazyCount := strings.Count(output, "z.lazy(")
	objectCount := strings.Count(output, "= z.strictObject(")
	if lazyCount != 1 || objectCount != 2 {
		t.Errorf("expected 1 z.lazy + 2 z.strictObject, got %d + %d.\nOutput:\n%s", lazyCount, objectCount, output)
	}
}

func TestRouterInputsOutputs(t *testing.T) {
	output := generateFromFixture(t, "basic")

	t.Run("RouterInputs uses inferRouterInputs", func(t *testing.T) {
		if !strings.Contains(output, "export type RouterInputs = inferRouterInputs<AppRouter>;") {
			t.Fatalf("output missing RouterInputs declaration.\nOutput:\n%s", output)
		}
	})

	t.Run("RouterOutputs uses inferRouterOutputs", func(t *testing.T) {
		if !strings.Contains(output, "export type RouterOutputs = inferRouterOutputs<AppRouter>;") {
			t.Fatalf("output missing RouterOutputs declaration.\nOutput:\n%s", output)
		}
	})

	t.Run("AppRouterRecord nests procedures under namespace", func(t *testing.T) {
		// All basic fixture procs are under "user." — verify the tree structure
		// places them inside a `user: { ... }` namespace block, not at the top level.
		idx := strings.Index(output, "type AppRouterRecord = {")
		if idx == -1 {
			t.Fatalf("missing AppRouterRecord.\nOutput:\n%s", output)
		}
		record := output[idx:]

		// "user:" should appear as a namespace key.
		if !strings.Contains(record, "user: {") {
			t.Errorf("procedures should be nested under user namespace.\nRecord:\n%s", record)
		}

		// Procedure names should appear as keys inside the namespace, not at top level.
		for _, proc := range []string{"getById:", "listUsers:", "createUser:", "onCreated:"} {
			if !strings.Contains(record, proc) {
				t.Errorf("missing procedure key %s in AppRouterRecord.\nRecord:\n%s", proc, record)
			}
		}
	})
}

func TestAppRouterImportStatement(t *testing.T) {
	output := generateFromFixture(t, "basic")

	t.Run("import from @trpc/server", func(t *testing.T) {
		if !strings.Contains(output, "from '@trpc/server';") {
			t.Fatalf("output missing @trpc/server import.\nOutput:\n%s", output)
		}
	})

	t.Run("imports all used procedure types", func(t *testing.T) {
		// The basic fixture uses query, mutation, and subscription.
		for _, typ := range []string{"TRPCQueryProcedure", "TRPCMutationProcedure", "TRPCSubscriptionProcedure"} {
			if !strings.Contains(output, typ) {
				t.Errorf("import missing %s.\nOutput:\n%s", typ, output)
			}
		}
	})

	t.Run("imports router plumbing types", func(t *testing.T) {
		for _, typ := range []string{"TRPCRouterDef", "TRPCRouterCaller", "inferRouterInputs", "inferRouterOutputs"} {
			if !strings.Contains(output, typ) {
				t.Errorf("import missing %s.\nOutput:\n%s", typ, output)
			}
		}
	})

	t.Run("import is type-only", func(t *testing.T) {
		if !strings.Contains(output, "import type {") {
			t.Errorf("import should be type-only.\nOutput:\n%s", output)
		}
	})
}

func TestAppRouterHelperTypes(t *testing.T) {
	output := generateFromFixture(t, "basic")

	t.Run("$ErrorShape emitted", func(t *testing.T) {
		want := "type $ErrorShape = { code: number; message: string; data: { code: string; httpStatus: number; path?: string } };"
		if !strings.Contains(output, want) {
			t.Errorf("output missing $ErrorShape.\nOutput:\n%s", output)
		}
	})

	t.Run("$RootTypes emitted", func(t *testing.T) {
		want := "type $RootTypes = { ctx: object; meta: object; errorShape: $ErrorShape; transformer: false };"
		if !strings.Contains(output, want) {
			t.Errorf("output missing $RootTypes.\nOutput:\n%s", output)
		}
	})

	t.Run("AppRouter uses TRPCRouterDef", func(t *testing.T) {
		if !strings.Contains(output, "TRPCRouterDef<$RootTypes, AppRouterRecord>") {
			t.Errorf("AppRouter should use TRPCRouterDef.\nOutput:\n%s", output)
		}
	})

	t.Run("AppRouter uses TRPCRouterCaller", func(t *testing.T) {
		if !strings.Contains(output, "TRPCRouterCaller<$RootTypes, AppRouterRecord>") {
			t.Errorf("AppRouter should use TRPCRouterCaller.\nOutput:\n%s", output)
		}
	})

	t.Run("no inline any or unknown in plumbing", func(t *testing.T) {
		// The whole point of this refactor: no any/unknown in the structural types.
		// Scan everything from AppRouterRecord onwards (procedure tree, $ErrorShape,
		// $RootTypes, AppRouter block, RouterInputs/Outputs).
		marker := "type AppRouterRecord = "
		idx := strings.Index(output, marker)
		if idx == -1 {
			t.Fatal("missing AppRouterRecord")
		}
		plumbing := output[idx:]
		for line := range strings.SplitSeq(plumbing, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || trimmed == "};" || trimmed == "}" {
				continue
			}
			if strings.Contains(trimmed, " any") || strings.HasSuffix(trimmed, ":any;") {
				t.Errorf("plumbing contains 'any': %s", trimmed)
			}
			if strings.Contains(trimmed, "unknown") {
				t.Errorf("plumbing contains 'unknown': %s", trimmed)
			}
		}
	})
}

func TestWriteAppRouterSubscriptionOnly(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "events.onMessage", ProcType: "subscription", InputTS: "void", OutputTS: "Message"},
	}
	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// Should import TRPCSubscriptionProcedure but NOT query/mutation.
	if !strings.Contains(output, "TRPCSubscriptionProcedure") {
		t.Errorf("should import TRPCSubscriptionProcedure.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "TRPCQueryProcedure") {
		t.Errorf("should not import TRPCQueryProcedure for subscription-only router.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "TRPCMutationProcedure") {
		t.Errorf("should not import TRPCMutationProcedure for subscription-only router.\nOutput:\n%s", output)
	}

	// Should emit $Subscription but not $Query/$Mutation.
	if !strings.Contains(output, "$Subscription<void, Message>") {
		t.Errorf("should emit $Subscription.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "$Query") {
		t.Errorf("should not emit $Query for subscription-only router.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "$Mutation") {
		t.Errorf("should not emit $Mutation for subscription-only router.\nOutput:\n%s", output)
	}
}

func TestWriteAppRouterNoProcs(t *testing.T) {
	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, nil, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if strings.Contains(output, "TRPCQueryProcedure") {
		t.Errorf("TRPCQueryProcedure should not be imported with no procedures.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "$Query") {
		t.Errorf("$Query should not be emitted with no procedures.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "RouterInputs") {
		t.Errorf("RouterInputs should not be emitted with no procedures.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "RouterOutputs") {
		t.Errorf("RouterOutputs should not be emitted with no procedures.\nOutput:\n%s", output)
	}
	// AppRouter should still be emitted.
	if !strings.Contains(output, "export type AppRouter =") {
		t.Errorf("AppRouter should always be emitted.\nOutput:\n%s", output)
	}
}

func TestWriteAppRouterOnlyEmitsUsedProcTypes(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "user.get", ProcType: "query", InputTS: "string", OutputTS: "User"},
	}
	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !strings.Contains(output, "TRPCQueryProcedure") {
		t.Errorf("TRPCQueryProcedure should be imported when query procs exist.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "$Query") {
		t.Errorf("$Query should be emitted for query proc.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "TRPCMutationProcedure") {
		t.Errorf("TRPCMutationProcedure should not be imported when no mutation procs exist.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "$Mutation") {
		t.Errorf("$Mutation should not be emitted when no mutation procs exist.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "$Subscription") {
		t.Errorf("$Subscription should not be emitted when no subscription procs exist.\nOutput:\n%s", output)
	}
}

func TestPropertyQuotingInInterface(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "item.get", ProcType: "query", InputTS: "void", OutputTS: "Item"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "Item",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "normal_name", Type: "string", GoKind: "string"},
				{Name: "hyphen-name", Type: "string", GoKind: "string"},
				{Name: "123start", Type: "number", GoKind: "int"},
				{Name: "has space", Type: "string", GoKind: "string"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, defs); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// Normal identifier — no quotes.
	if !containsLine(output, "normal_name: string;") {
		t.Errorf("normal identifier should not be quoted.\nOutput:\n%s", output)
	}

	// Hyphenated name — must be quoted.
	if !containsLine(output, `"hyphen-name": string;`) {
		t.Errorf("hyphenated name should be quoted.\nOutput:\n%s", output)
	}

	// Starts with digit — must be quoted.
	if !containsLine(output, `"123start": number;`) {
		t.Errorf("digit-starting name should be quoted.\nOutput:\n%s", output)
	}

	// Contains space — must be quoted.
	if !containsLine(output, `"has space": string;`) {
		t.Errorf("name with space should be quoted.\nOutput:\n%s", output)
	}
}

func TestPropertyQuotingInTreeNodes(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "my-ns.get", ProcType: "query", InputTS: "void", OutputTS: "string"},
	}

	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// Namespace key with hyphen must be quoted in AppRouterRecord.
	if !strings.Contains(output, `"my-ns"`) {
		t.Errorf("hyphenated namespace should be quoted in tree.\nOutput:\n%s", output)
	}
}

func TestLeafAndNamespaceCollision(t *testing.T) {
	// "user" is both a leaf procedure and a namespace containing "user.get".
	procs := []codegen.ProcEntry{
		{Path: "user", ProcType: "mutation", InputTS: "string", OutputTS: "string"},
		{Path: "user.get", ProcType: "query", InputTS: "void", OutputTS: "User"},
	}

	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// The "user" node should be an intersection of the leaf type and the namespace.
	if !strings.Contains(output, "$Mutation<string, string> & {") {
		t.Errorf("leaf+namespace should emit intersection type.\nOutput:\n%s", output)
	}

	// The child procedure should still appear.
	if !strings.Contains(output, "$Query<void, User>") {
		t.Errorf("child procedure should be emitted within namespace.\nOutput:\n%s", output)
	}
}

func TestZodUnsupportedComment(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "create", ProcType: "mutation", InputTS: "RangeInput", OutputTS: "string"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "RangeInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "minVal", Type: "number", GoKind: "float64",
					Validate: []typemap.ValidateRule{{Tag: "required"}, {Tag: "gte", Param: "0"}}},
				{Name: "maxVal", Type: "number", GoKind: "float64",
					Validate: []typemap.ValidateRule{{Tag: "required"}, {Tag: "gte", Param: "0"}}},
				{Name: "label", Type: "string", GoKind: "string",
					Validate:       []typemap.ValidateRule{{Tag: "required"}, {Tag: "custom_check"}},
					UnsupportedZod: []typemap.ValidateRule{{Tag: "custom_check"}}},
			},
			Refinements: []typemap.Refinement{
				{Field: "maxVal", Op: ">=", OtherField: "minVal", Tag: "gtefield"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	t.Log(output)

	// minVal has no unsupported tags — no comment.
	if strings.Contains(output, "minVal: z.float64().gte(0), /*") {
		t.Error("minVal should not have unsupported comment")
	}

	// maxVal should NOT have unsupported comment — gtefield now generates .refine().
	if strings.Contains(output, "/* unsupported: gtefield") {
		t.Error("gtefield should not appear as unsupported")
	}

	// Should have .refine() for gtefield.
	if !strings.Contains(output, ".refine(") {
		t.Errorf("expected .refine() for cross-field validation.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "data.maxVal >= data.minVal") {
		t.Errorf("expected refine callback with correct field names.\nOutput:\n%s", output)
	}

	// label should have the custom_check comment.
	if !strings.Contains(output, "/* unsupported: custom_check */") {
		t.Errorf("label should have unsupported comment.\nOutput:\n%s", output)
	}
}

func TestZodInvalidParamComment(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "create", ProcType: "mutation", InputTS: "Input", OutputTS: "string"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "Input",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{
					Name:       "count",
					Type:       "number",
					GoKind:     "int",
					Validate:   []typemap.ValidateRule{{Tag: "min", Param: "1); evil() */ alert(1)"}},
					InvalidZod: []typemap.ValidateRule{{Tag: "min", Param: "1); evil() */ alert(1)"}},
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	_, field, _ := strings.Cut(output, "\n  count: ")
	field, _, _ = strings.Cut(field, "\n")
	if field == "" || strings.Contains(field, ".min(") || strings.Contains(field, "evil()") && !strings.Contains(field, "/*") {
		t.Fatalf("invalid numeric param should not be emitted as code:\n%s", output)
	}
	if !strings.Contains(output, "/* invalid zod params: min=1); evil() * / alert(1) */") {
		t.Fatalf("missing sanitized invalid-param comment:\n%s", output)
	}
	if strings.Contains(output, "*/ alert") {
		t.Fatalf("invalid-param comment contains embedded block terminator:\n%s", output)
	}
}

func TestZodOmitField(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "update", ProcType: "mutation", InputTS: "UpdateInput", OutputTS: "string"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "UpdateInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "id", Type: "string", GoKind: "string", ZodOmit: true},
				{Name: "name", Type: "string", GoKind: "string"},
				{Name: "active", Type: "boolean", GoKind: "bool"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	t.Log(output)

	// id is a known field without client validation.
	if !strings.Contains(output, "id: z.custom<string>().optional(),") {
		t.Errorf("omitted field 'id' should be optional and unvalidated.\nOutput:\n%s", output)
	}

	// name and active should appear.
	if !strings.Contains(output, "name: z.string(),") {
		t.Errorf("non-omitted field 'name' should appear.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "active: z.boolean(),") {
		t.Errorf("non-omitted field 'active' should appear.\nOutput:\n%s", output)
	}
}

func TestZodOmitSkipsRefinement(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "update", ProcType: "mutation", InputTS: "RangeInput", OutputTS: "string"},
	}
	defs := []typemap.TypeDef{
		{
			Name: "RangeInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Name: "id", Type: "string", GoKind: "string", ZodOmit: true},
				{Name: "min_val", Type: "number", GoKind: "int32"},
				{Name: "max_val", Type: "number", GoKind: "int32"},
			},
			Refinements: []typemap.Refinement{
				// This one references a non-omitted field pair → should be emitted.
				{Field: "max_val", Op: ">=", OtherField: "min_val", Tag: "gtefield"},
				// This one references the omitted "id" field → should be skipped.
				{Field: "min_val", Op: ">=", OtherField: "id", Tag: "gtefield"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	t.Log(output)

	// Refinement for max_val >= min_val should exist.
	if !strings.Contains(output, "data.max_val >= data.min_val") {
		t.Errorf("expected refinement for non-omitted fields.\nOutput:\n%s", output)
	}

	// Refinement referencing omitted "id" should be skipped.
	if strings.Count(output, ".refine(") != 1 {
		t.Errorf("expected exactly 1 .refine() (skipping one that references omitted field), got %d.\nOutput:\n%s",
			strings.Count(output, ".refine("), output)
	}
}

func TestZodOmitE2E(t *testing.T) {
	// End-to-end: Go source → analysis → codegen → Zod output.
	// Verifies zod_omit tag is picked up through the AST path.
	dir := testdataDir("zodomit")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	genResult, err := codegen.Generate(&buf, result, result.TypeMetas, nil)
	if err != nil {
		t.Fatal(err)
	}

	var zodBuf bytes.Buffer
	if err := codegen.WriteZodSchemas(&zodBuf, genResult.Procs, genResult.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	zodOutput := zodBuf.String()
	t.Log(zodOutput)

	t.Run("omitted field unvalidated", func(t *testing.T) {
		if !strings.Contains(zodOutput, "id: z.custom<string>().optional(),") {
			t.Errorf("zod_omit field 'id' should be optional and unvalidated.\nOutput:\n%s", zodOutput)
		}
	})

	t.Run("non-omitted fields present", func(t *testing.T) {
		if !strings.Contains(zodOutput, "name: z.string().min(1),") {
			t.Errorf("field 'name' should appear with constraints.\nOutput:\n%s", zodOutput)
		}
		if !strings.Contains(zodOutput, "active: z.boolean(),") {
			t.Errorf("field 'active' should appear.\nOutput:\n%s", zodOutput)
		}
	})

	t.Run("refinement referencing omitted field skipped", func(t *testing.T) {
		// UpdateWithRefine has gtefield=ID (omitted) and gtefield=MinVal (kept).
		if strings.Count(zodOutput, ".refine(\n") != 1 {
			t.Errorf("expected 1 .refine() (skipping one referencing omitted 'id'), got %d.\nOutput:\n%s",
				strings.Count(zodOutput, ".refine(\n"), zodOutput)
		}
		if !strings.Contains(zodOutput, "data.max_val >= data.min_val") {
			t.Errorf("expected refinement for non-omitted fields.\nOutput:\n%s", zodOutput)
		}
	})

	t.Run("TS interface still has omitted field", func(t *testing.T) {
		tsOutput := buf.String()
		if !strings.Contains(tsOutput, "id: string") {
			t.Errorf("TS interface should still include omitted field.\nOutput:\n%s", tsOutput)
		}
	})
}

func TestWritersRejectDuplicateTypeNames(t *testing.T) {
	defs := []typemap.TypeDef{
		{ID: "a/models.User", Name: "User", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "name", Type: "string", GoKind: "string"}}},
		{ID: "b/models.User", Name: "User", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "email", Type: "string", GoKind: "string"}}},
	}
	procs := []codegen.ProcEntry{{Path: "get", ProcType: "query", InputTS: "User", OutputTS: "string"}}
	if err := codegen.WriteAppRouter(io.Discard, procs, defs); err == nil {
		t.Fatal("WriteAppRouter accepted two definitions named User")
	}
	if err := codegen.WriteZodSchemas(io.Discard, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err == nil {
		t.Fatal("WriteZodSchemas accepted two definitions named User")
	}
}

// A generic declaration renders the constraint each parameter needs, so a
// mapped-type key stays assignable to string | number.
func TestWriteAppRouterGenericTypeParameterBounds(t *testing.T) {
	defs := []typemap.TypeDef{
		{Name: "Dict", Kind: typemap.TypeDefAlias, TypeParams: []string{"K", "V"}, TypeParamBounds: []string{"string", ""}, AliasOf: "Record<K, V>"},
		{Name: "Box", Kind: typemap.TypeDefInterface, TypeParams: []string{"K", "T"}, TypeParamBounds: []string{"string | number", ""}, Fields: []typemap.Field{{Name: "byKey", Type: "Record<K, T>"}}},
		{Name: "Bag", Kind: typemap.TypeDefAlias, TypeParams: []string{"T"}, AliasOf: "T[]"},
	}
	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, nil, defs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"export type Dict<K extends string, V> = { [key in K]: V };",
		"export interface Box<K extends string | number, T> {",
		"export type Bag<T> = T[];",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in:\n%s", want, buf.String())
		}
	}
}

func prepareWithExportedTypes(t *testing.T, dir string, patterns ...string) *codegen.GenerateResult {
	t.Helper()
	result, err := analysis.Analyze(patterns, dir, analysis.Options{ExportedTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	return codegen.Prepare(result, result.TypeMetas, nil)
}

func TestPrepareExportedTypeRoots(t *testing.T) {
	gen := prepareWithExportedTypes(t, testdataDir("protocol"), ".")
	if want := []string{"Envelope", "Heartbeat", "Heartbeats", "JobID", "JobState", "Runner"}; !slices.Equal(gen.Roots, want) {
		t.Errorf("roots = %v, want %v", gen.Roots, want)
	}
	want := []codegen.SkippedType{
		{Name: "Batch", Reason: "generic declaration; its instantiations get schemas", Declared: true},
		{Name: "Dispatch", Reason: "no TypeScript declaration"},
	}
	if !slices.Equal(gen.Skipped, want) {
		t.Errorf("skipped = %v, want %v", gen.Skipped, want)
	}
}

// Two packages exporting User each get a root, under the names the type
// output disambiguates them to.
func TestPrepareExportedTypeRootsAcrossPackages(t *testing.T) {
	_, thisFile, _, _ := runtime.Caller(0)
	gen := prepareWithExportedTypes(t, filepath.Join(filepath.Dir(thisFile), "..", ".."), "./testdata/namecollision/...")
	if want := []string{"AModelsUser", "BModelsUser"}; !slices.Equal(gen.Roots, want) {
		t.Errorf("roots = %v, want %v", gen.Roots, want)
	}
	var schemas bytes.Buffer
	if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{Roots: gen.Roots}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"export const AModelsUserSchema", "export const BModelsUserSchema"} {
		if !strings.Contains(schemas.String(), want) {
			t.Errorf("schemas missing %q:\n%s", want, schemas.String())
		}
	}
}

func TestWriteTypesDeclaresNoRouter(t *testing.T) {
	gen := prepareWithExportedTypes(t, testdataDir("protocol"), ".")
	var buf bytes.Buffer
	if err := codegen.WriteTypes(&buf, gen.Defs); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	for _, want := range []string{
		"export interface Envelope {",
		"/** Heartbeat is pushed by a runner; nothing requests it. */",
		"export interface Batch<T> {",
		"export type Heartbeats = Batch<Heartbeat>;",
		// Unexported, reached through Envelope.
		"export interface routing {",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in:\n%s", want, output)
		}
	}
	for _, unwanted := range []string{"@trpc/server", "AppRouter", "$Query"} {
		if strings.Contains(output, unwanted) {
			t.Errorf("unexpected %q in:\n%s", unwanted, output)
		}
	}
	if !strings.HasSuffix(output, "}\n") {
		t.Errorf("output should end with the last declaration:\n%q", output)
	}
	tstest.Run(t, map[string]string{
		"protocol.ts": output,
		"main.ts": `import type { Envelope, Heartbeats } from "./protocol";
const envelope: Envelope = { id: "job-1", state: "running", payload: "", attempts: 0, route: { hop: 1 } };
const beats: Heartbeats = { items: [{ runner: "r1", pending: 0 }], count: 1 };
if (envelope.route.hop !== beats.count) throw new Error("unreachable");
`,
	}, "main.ts")
}

// Roots a procedure already reaches leave the router untouched, and an output
// type gains a schema only as a root.
func TestExportedTypesComposeWithProcedures(t *testing.T) {
	plain := func() *codegen.GenerateResult {
		result, err := analysis.Analyze([]string{"."}, testdataDir("basic"), analysis.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return codegen.Prepare(result, result.TypeMetas, nil)
	}()
	rooted := prepareWithExportedTypes(t, testdataDir("basic"), ".")
	if len(plain.Procs) == 0 || len(rooted.Roots) == 0 {
		t.Fatalf("fixture needs procedures and exported types, got %d and %d", len(plain.Procs), len(rooted.Roots))
	}

	var withoutRoots, withRoots bytes.Buffer
	if err := codegen.WriteAppRouter(&withoutRoots, plain.Procs, plain.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteAppRouter(&withRoots, rooted.Procs, rooted.Defs); err != nil {
		t.Fatal(err)
	}
	if withoutRoots.String() != withRoots.String() {
		t.Errorf("router changed when exported types were added:\n--- without ---\n%s\n--- with ---\n%s", withoutRoots.String(), withRoots.String())
	}

	var zodPlain, zodRooted bytes.Buffer
	if err := codegen.WriteZodSchemas(&zodPlain, plain.Procs, plain.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteZodSchemas(&zodRooted, rooted.Procs, rooted.Defs, typemap.ZodStandard, codegen.ZodOptions{Roots: rooted.Roots}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(zodPlain.String(), "export const UserSchema") || !strings.Contains(zodRooted.String(), "export const UserSchema") {
		t.Errorf("User should have a schema only as a root:\n--- without ---\n%s\n--- with ---\n%s", zodPlain.String(), zodRooted.String())
	}
	for line := range strings.SplitSeq(zodPlain.String(), "\n") {
		if strings.HasPrefix(line, "export const ") && !strings.Contains(zodRooted.String(), line) {
			t.Errorf("procedure schema lost when roots were added: %s", line)
		}
	}
}

// Every name the generated files declare or import for themselves is
// reserved, so no Go type can take it. A helper added without reserving its
// name fails here.
func TestGeneratedDeclarationsAreReserved(t *testing.T) {
	result, err := analysis.Analyze([]string{"."}, testdataDir("reservednames"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, result.TypeMetas, nil)
	procs := append(slices.Clone(gen.Procs), codegen.ProcEntry{Path: "events", ProcType: "subscription", InputTS: "void", OutputTS: "string"})
	var router, schemas bytes.Buffer
	if err := codegen.WriteAppRouter(&router, procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	fromGo := make(map[string]bool)
	for _, def := range gen.Defs {
		fromGo[def.Name] = true
	}
	declaration := regexp.MustCompile(`(?m)^(?:export )?(?:type|interface) ([$\w]+)`)
	var own []string
	for _, match := range declaration.FindAllStringSubmatch(router.String(), -1) {
		if name := match[1]; !strings.HasPrefix(name, "$") && !fromGo[name] {
			own = append(own, name)
		}
	}
	imports := regexp.MustCompile(`(?s)import type \{(.*?)\} from '@trpc/server'`).FindStringSubmatch(router.String())
	if imports == nil {
		t.Fatalf("router imports nothing from @trpc/server:\n%s", router.String())
	}
	for name := range strings.FieldsFuncSeq(imports[1], func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		own = append(own, name)
	}
	// The Zod module declares a Go type's shape type as $ plus its name, next
	// to helpers named the same way.
	for _, match := range declaration.FindAllStringSubmatch(schemas.String(), -1) {
		if name, ok := strings.CutPrefix(match[1], "$"); ok && !strings.HasPrefix(name, "$") && !fromGo[name] {
			own = append(own, name)
		}
	}
	for _, want := range []string{"AppRouter", "TRPCSubscriptionProcedure", "inferRouterInputs", "GoWire", "ZodVersionCheck"} {
		if !slices.Contains(own, want) {
			t.Fatalf("extraction missed %s, found %v", want, own)
		}
	}
	short := func(id string) string { return id[strings.LastIndexByte(id, '.')+1:] }
	pkg := func(id string) string { return id[:strings.LastIndexByte(id, '.')] }
	for _, name := range own {
		id := "example.com/models." + name
		if got := typemap.UniqueTypeNames([]string{id}, short, pkg)[id]; got == name {
			t.Errorf("generated files declare %s, but a Go type may still take that name", name)
		}
	}
}

// Go types named after TypeScript's Record and Partial, the built-in Error,
// keywords and the generated AppRouter and $GoWire declarations produce
// files that compile and validate.
func TestReservedTypeNamesGenerateValidTypeScript(t *testing.T) {
	result, err := analysis.Analyze([]string{"."}, testdataDir("reservednames"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, result.TypeMetas, nil)
	var names []string
	for _, def := range gen.Defs {
		names = append(names, def.Name)
	}
	want := []string{"Level", "ReservednamesAppRouter", "ReservednamesError", "ReservednamesGoWire", "ReservednamesPartial", "ReservednamesRecord", "Reservednamesclass", "Reservednamesobject"}
	if !slices.Equal(names, want) {
		t.Fatalf("definitions = %v, want %v", names, want)
	}
	var router, schemas, enums bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteEnums(&enums, gen.Defs); err != nil {
		t.Fatal(err)
	}
	tstest.Run(t, map[string]string{
		"trpc.ts":  router.String(),
		"zod.ts":   schemas.String(),
		"enums.ts": enums.String(),
		"main.ts": `import type { RouterInputs, RouterOutputs, ReservednamesRecord } from "./trpc";
import { ReservednamesRecordSchema, ReservednamesGoWireSchema } from "./zod";
import { ReservednamesclassEnum } from "./enums";

const record: ReservednamesRecord = {
  id: "r1",
  labels: { env: "test" },
  seen: { low: true },
  kind: ReservednamesclassEnum.secret,
  meta: { depth: 1 },
  errors: [{ message: "late" }],
};
const input: RouterInputs["record"]["save"] = record;
const saved: RouterOutputs["record"]["save"] = { records: {} };
const labels: Record<string, string> = input.labels;
if (!(new Error("built-in") instanceof Error) || labels.env !== "test" || Object.keys(saved.records).length) throw new Error("built-ins shadowed");
ReservednamesRecordSchema.parse(record);
ReservednamesGoWireSchema.parse({ next: { next: {} } });
for (const invalid of [{ ...record, id: "" }, { ...record, errors: [{ message: "" }] }]) {
  if (ReservednamesRecordSchema.safeParse(invalid).success) throw new Error("accepted " + JSON.stringify(invalid));
}
`,
	}, "main.ts")
}
