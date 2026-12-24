package codegen_test

import (
	"bytes"
	"go/token"
	"go/types"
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
	"github.com/befabri/trpcgo/zodconfig"
)

func testdataDir(name string) string {
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(thisFile), "..", "analysis", "testdata", name)
}

// generate writes the AppRouter of result to w.
func generate(w io.Writer, result *analysis.Result) (*codegen.GenerateResult, error) {
	gen := codegen.Prepare(result, nil)
	return gen, codegen.WriteAppRouter(w, gen.Procs, gen.Defs)
}

func generateFromFixture(t *testing.T, name string) string {
	t.Helper()
	dir := testdataDir(name)
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := generate(&buf, result); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// containsLine reports whether a line of output, trimmed, contains substr.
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

// Enums declared in imported packages the patterns do not match, such as the
// crosspkg fixture's domain.Status, still generate unions.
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
		idx := strings.Index(output, "User represents a registered user.")
		if idx == -1 {
			t.Fatalf("missing JSDoc for User.\nOutput:\n%s", output)
		}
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
		// user.get and user.create both return User.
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

	if !containsLine(output, "tags: string[];") {
		t.Errorf("missing tags field in CreateUserInput.\nOutput:\n%s", output)
	}

	// json.RawMessage is opaque JSON, never a base64 string.
	if !containsLine(output, "payload: unknown;") {
		t.Errorf("json.RawMessage field should be unknown.\nOutput:\n%s", output)
	}

	if strings.Contains(output, "dive") {
		t.Errorf("validate tag 'dive' should not appear in TS output.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "validate") {
		t.Errorf("validate tags should not appear in TS output.\nOutput:\n%s", output)
	}
}

func TestZodSchemaFromEnhanced(t *testing.T) {
	t.Parallel()
	dir := testdataDir("enhanced")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	genResult, err := generate(&buf, result)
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
	t.Parallel()
	dir := testdataDir("enhanced")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	genResult, err := generate(&buf, result)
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
	procs := []codegen.ProcEntry{
		{Path: "orders.create", ProcType: "mutation", Input: typemap.Ref{ID: "CreateOrderInput"}, Output: typemap.Ref{ID: "Order"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "CreateOrderInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Array{Elem: typemap.Ref{ID: "ItemInput", Go: &typemap.GoInfo{GoKind: "struct"}},

					Go: &typemap.GoInfo{GoKind: "slice"}},

					Name: "items",

					Validate: []typemap.ValidateRule{
						{Tag: "required"},
						{Tag: "min", Param: "1"},
					},
					ElementValidate: []typemap.ValidateRule{},
				},
			},
		},
		{
			Name: "ItemInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "sku"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !strings.Contains(output, "z.array(ItemInputSchema).check(z.minLength(1))") {
		t.Errorf("missing struct element array.\nOutput:\n%s", output)
	}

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
	procs := []codegen.ProcEntry{
		{Path: "items.create", ProcType: "mutation", Input: typemap.Ref{ID: "Input"}, Output: typemap.Ref{ID: "Output"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "Input",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Array{Elem: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}},

					Go: &typemap.GoInfo{GoKind: "slice"}},

					Name: "ids",

					Validate:        []typemap.ValidateRule{{Tag: "required"}},
					ElementValidate: nil,
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !strings.Contains(output, "z.array(z.string())") {
		t.Errorf("missing plain array without element constraints.\nOutput:\n%s", output)
	}
}

func TestZodIntegerUnion(t *testing.T) {
	// Constants of a numeric type leave its schema open to every number.
	procs := []codegen.ProcEntry{
		{Path: "task.create", ProcType: "mutation", Input: typemap.Ref{ID: "TaskInput"}, Output: typemap.Prim{Name: "void"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "TaskInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Ref{ID: "Priority", Go: &typemap.GoInfo{GoKind: ""}}, Name: "priority"},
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

	want := "PrioritySchema = z.number()"
	if !strings.Contains(output, want) {
		t.Errorf("inferred integer constants must not restrict Go-valid inputs.\nwant: %s\nOutput:\n%s", want, output)
	}

	if strings.Contains(output, "z.enum(") {
		t.Errorf("integer union should not use z.enum().\nOutput:\n%s", output)
	}
}

func TestZodStringConstantsKeepInputsOpen(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "user.create", ProcType: "mutation", Input: typemap.Ref{ID: "UserInput"}, Output: typemap.Prim{Name: "void"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "UserInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Ref{ID: "Status", Go: &typemap.GoInfo{GoKind: ""}}, Name: "status"},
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
	procs := []codegen.ProcEntry{
		{Path: "tree.create", ProcType: "mutation", Input: typemap.Ref{ID: "TreeNode"}, Output: typemap.Prim{Name: "void"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "TreeNode",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "label"},
				{Tree: typemap.Array{Elem: typemap.Ref{ID: "TreeNode"}, Go: &typemap.GoInfo{GoKind: "slice"}}, Name: "children", Validate: []typemap.ValidateRule{{Tag: "dive"}}},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !strings.Contains(output, `children: z.lazy((): z.ZodType<$TreeNode["children"], $TreeNode["children"]> => z.array(TreeNodeSchema))`) {
		t.Errorf("cyclic field should be lazy and explicitly typed.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "export const TreeNodeSchema = z.strictObject(") {
		t.Errorf("cyclic schema should retain object operations.\nOutput:\n%s", output)
	}

	if !strings.Contains(output, "z.array(TreeNodeSchema)") {
		t.Errorf("cyclic field should reference TreeNodeSchema.\nOutput:\n%s", output)
	}
}

func TestZodNonCyclicUnchanged(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "user.create", ProcType: "mutation", Input: typemap.Ref{ID: "UserInput"}, Output: typemap.Prim{Name: "void"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "UserInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "name"},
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
	procs := []codegen.ProcEntry{
		{Path: "item.create", ProcType: "mutation", Input: typemap.Ref{ID: "NodeA"}, Output: typemap.Prim{Name: "void"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "NodeA",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Ref{ID: "NodeB", Go: &typemap.GoInfo{GoKind: ""}}, Name: "b"},
			},
		},
		{
			Name: "NodeB",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Ref{ID: "NodeA", Go: &typemap.GoInfo{GoKind: ""}}, Name: "a"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	// NodeA is visited first, so the back edge is NodeB's a field.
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
		idx := strings.Index(output, "type AppRouterRecord = {")
		if idx == -1 {
			t.Fatalf("missing AppRouterRecord.\nOutput:\n%s", output)
		}
		record := output[idx:]

		if !strings.Contains(record, "user: {") {
			t.Errorf("procedures should be nested under user namespace.\nRecord:\n%s", record)
		}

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
		{Path: "events.onMessage", ProcType: "subscription", Input: typemap.Prim{Name: "void"}, Output: typemap.Ref{ID: "Message"}},
	}
	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !strings.Contains(output, "TRPCSubscriptionProcedure") {
		t.Errorf("should import TRPCSubscriptionProcedure.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "TRPCQueryProcedure") {
		t.Errorf("should not import TRPCQueryProcedure for subscription-only router.\nOutput:\n%s", output)
	}
	if strings.Contains(output, "TRPCMutationProcedure") {
		t.Errorf("should not import TRPCMutationProcedure for subscription-only router.\nOutput:\n%s", output)
	}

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
	if !strings.Contains(output, "export type AppRouter =") {
		t.Errorf("AppRouter should always be emitted.\nOutput:\n%s", output)
	}
}

func TestWriteAppRouterOnlyEmitsUsedProcTypes(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "user.get", ProcType: "query", Input: typemap.Prim{Name: "string"}, Output: typemap.Ref{ID: "User"}},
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
		{Path: "item.get", ProcType: "query", Input: typemap.Prim{Name: "void"}, Output: typemap.Ref{ID: "Item"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "Item",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "normal_name"},
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "hyphen-name"},
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Name: "123start"},
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "has space"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, defs); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !containsLine(output, "normal_name: string;") {
		t.Errorf("normal identifier should not be quoted.\nOutput:\n%s", output)
	}

	if !containsLine(output, `"hyphen-name": string;`) {
		t.Errorf("hyphenated name should be quoted.\nOutput:\n%s", output)
	}

	if !containsLine(output, `"123start": number;`) {
		t.Errorf("digit-starting name should be quoted.\nOutput:\n%s", output)
	}

	if !containsLine(output, `"has space": string;`) {
		t.Errorf("name with space should be quoted.\nOutput:\n%s", output)
	}
}

func TestPropertyQuotingInTreeNodes(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "my-ns.get", ProcType: "query", Input: typemap.Prim{Name: "void"}, Output: typemap.Prim{Name: "string"}},
	}

	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if !strings.Contains(output, `"my-ns"`) {
		t.Errorf("hyphenated namespace should be quoted in tree.\nOutput:\n%s", output)
	}
}

// Functions of one package may declare types of one name, which are as different
// as any others.
func TestTypesThatFunctionsDeclare(t *testing.T) {
	t.Parallel()
	result, err := analysis.Analyze([]string{"."}, testdataDir("localtypes"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, nil)
	var router, schemas bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	tstest.Compile(t, map[string]string{"trpc.ts": router.String(), "zod.ts": schemas.String(), "use.ts": `import type { inferRouterInputs, inferRouterOutputs } from '@trpc/server';
import type { AppRouter } from './trpc';
type In = inferRouterInputs<AppRouter>;
type Out = inferRouterOutputs<AppRouter>;
export const first: [In['first'], Out['first']] = [{ ID: 1 }, { Items: [{ Number: 1 }], Status: 'any text' }];
export const second: [In['second'], Out['second']] = [{ Name: '' }, { Items: [{ Text: '' }], Status: 'any text' }];
export const outside: [In['outside'], Out['outside']] = [{ Flag: true }, { Items: [{ Flag: true }], Status: 'open' }];
export const firstRows: Out['firstRows'] = { Items: [{ Key: '', Value: { Number: 1 } }] };
export const secondRows: Out['secondRows'] = { Items: [{ Key: '', Value: { Text: '' } }] };
export const nested: Out['nested'] = { Both: [{ Row: { Outer: true } }, { Row: { Inner: true } }] };
`}, nil)
	for _, schema := range []string{"InputSchema", "Input2Schema", "Input3Schema"} {
		if !strings.Contains(schemas.String(), "export const "+schema+" = ") {
			t.Errorf("schemas lack %s:\n%s", schema, schemas.String())
		}
	}
}

// The declarations keep their place when a procedure or a package moves.
func TestDeclarationsAreSortedByName(t *testing.T) {
	var names, packages []string
	result, err := analysis.Analyze([]string{"."}, testdataDir("crosspkg"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, def := range codegen.Prepare(result, nil).Defs {
		packages = append(packages, def.PkgPath)
	}
	for _, declaration := range regexp.MustCompile(`(?m)^export (?:interface|type) (\w+)`).FindAllStringSubmatch(generateFromFixture(t, "crosspkg"), -1) {
		names = append(names, declaration[1])
	}
	names = names[:slices.Index(names, "AppRouter")]
	if slices.IsSorted(packages) || len(names) != len(packages) {
		t.Fatalf("the types %v of the packages %v show no order", names, packages)
	}
	if !slices.IsSorted(names) {
		t.Errorf("declarations are in the order %v", names)
	}
}

// Paths that share a segment share a namespace, however the procedures between
// them are ordered.
func TestProceduresNestByPath(t *testing.T) {
	void, text := typemap.Prim{Name: "void"}, typemap.Prim{Name: "string"}
	procs := []codegen.ProcEntry{
		{Path: "user.role.set", ProcType: "mutation", Input: text, Output: text},
		{Path: "health", ProcType: "query", Input: void, Output: text},
		{Path: "user.get", ProcType: "query", Input: void, Output: typemap.Ref{ID: "User"}},
		{Path: "user.role.watch", ProcType: "subscription", Input: void, Output: text},
	}
	var buf bytes.Buffer
	if err := codegen.WriteAppRouter(&buf, procs, nil); err != nil {
		t.Fatal(err)
	}
	want := `type AppRouterRecord = {
  health: $Query<void, string>;
  user: {
    get: $Query<void, User>;
    role: {
      set: $Mutation<string, string>;
      watch: $Subscription<void, string>;
    };
  };
};
`
	if !strings.Contains(buf.String(), want) {
		t.Errorf("output lacks\n%s\nin\n%s", want, buf.String())
	}
}

// A tag may refer to an alias that only a handler names, also where the call has
// type arguments or an equal registration comes first.
func TestAliasesThatHandlersNameAreDeclared(t *testing.T) {
	t.Parallel()
	result, err := analysis.Analyze([]string{"."}, testdataDir("aliases"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, nil)
	if len(gen.Procs) != 13 {
		t.Errorf("got %d procedures, want 13", len(gen.Procs))
	}
	var router, schemas bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"explicit: $Query<ID, Item>;", "twice: $Query<string, Item>;", "named: $Query<string, Named>;", "label: $Query<string, string>;", "event: $Query<void, Event<string>>;", "handled: $Query<void, Event<string>>;", "events: $Query<void, Event<string>[]>;", "page: $Query<void, Page<number>>;", "export type Label = string;", "export type Key = string;", "raw: $Query<void, Event<number>>;", "export type Slot = string;"} {
		if !containsLine(router.String(), line) {
			t.Errorf("types lack %q:\n%s", line, router.String())
		}
	}
	for _, schema := range []string{"IDSchema", "SlugSchema", "NameSchema", "CodeSchema"} {
		if !strings.Contains(schemas.String(), "export const "+schema+" = ") {
			t.Errorf("schemas lack %s:\n%s", schema, schemas.String())
		}
	}
	tstest.Compile(t, map[string]string{"trpc.ts": router.String(), "zod.ts": schemas.String()}, nil)
}

func TestZodUnsupportedComment(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "create", ProcType: "mutation", Input: typemap.Ref{ID: "RangeInput"}, Output: typemap.Prim{Name: "string"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "RangeInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "float64"}}, Name: "minVal",
					Validate: []typemap.ValidateRule{{Tag: "required"}, {Tag: "gte", Param: "0"}}},
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "float64"}}, Name: "maxVal",
					Validate: []typemap.ValidateRule{{Tag: "required"}, {Tag: "gte", Param: "0"}}},
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "label",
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

	if strings.Contains(output, "minVal: z.float64().gte(0), /*") {
		t.Error("minVal should not have unsupported comment")
	}

	if strings.Contains(output, "/* unsupported: gtefield") {
		t.Error("gtefield should not appear as unsupported")
	}

	if !strings.Contains(output, ".refine(") {
		t.Errorf("expected .refine() for cross-field validation.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "data.maxVal >= data.minVal") {
		t.Errorf("expected refine callback with correct field names.\nOutput:\n%s", output)
	}

	if !strings.Contains(output, "/* unsupported: custom_check */") {
		t.Errorf("label should have unsupported comment.\nOutput:\n%s", output)
	}
}

func TestZodInvalidParamComment(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "create", ProcType: "mutation", Input: typemap.Ref{ID: "Input"}, Output: typemap.Prim{Name: "string"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "Input",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Name: "count",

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
		{Path: "update", ProcType: "mutation", Input: typemap.Ref{ID: "UpdateInput"}, Output: typemap.Prim{Name: "string"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "UpdateInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "id", ZodOmit: true},
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "name"},
				{Tree: typemap.Prim{Name: "boolean", Go: &typemap.GoInfo{GoKind: "bool"}}, Name: "active"},
			},
		},
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	t.Log(output)

	if !strings.Contains(output, "id: z.custom<string>().optional(),") {
		t.Errorf("omitted field 'id' should be optional and unvalidated.\nOutput:\n%s", output)
	}

	if !strings.Contains(output, "name: z.string(),") {
		t.Errorf("non-omitted field 'name' should appear.\nOutput:\n%s", output)
	}
	if !strings.Contains(output, "active: z.boolean(),") {
		t.Errorf("non-omitted field 'active' should appear.\nOutput:\n%s", output)
	}
}

func TestZodOmitSkipsRefinement(t *testing.T) {
	procs := []codegen.ProcEntry{
		{Path: "update", ProcType: "mutation", Input: typemap.Ref{ID: "RangeInput"}, Output: typemap.Prim{Name: "string"}},
	}
	defs := []typemap.TypeDef{
		{
			Name: "RangeInput",
			Kind: typemap.TypeDefInterface,
			Fields: []typemap.Field{
				{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "id", ZodOmit: true},
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int32"}}, Name: "min_val"},
				{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int32"}}, Name: "max_val"},
			},
			Refinements: []typemap.Refinement{
				{Field: "max_val", Op: ">=", OtherField: "min_val", Tag: "gtefield"},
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

	if !strings.Contains(output, "data.max_val >= data.min_val") {
		t.Errorf("expected refinement for non-omitted fields.\nOutput:\n%s", output)
	}

	if strings.Count(output, ".refine(") != 1 {
		t.Errorf("expected exactly 1 .refine() (skipping one that references omitted field), got %d.\nOutput:\n%s",
			strings.Count(output, ".refine("), output)
	}
}

// A type parameter in a tstype shadows a generated type of the same name.
// A concrete schema supplies its argument. Only a declaration without
// a binding leaves the parameter unknown.
func TestZodOmitTypeParameterShadowsGeneratedType(t *testing.T) {
	text := typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}
	tagged := func(element typemap.Type) typemap.Opaque {
		return typemap.Opaque{Source: "Array<T>", Actual: typemap.Array{Elem: element}}
	}
	bound := tagged(text)
	bound.Arguments = map[string]typemap.Type{"T": text}
	chain := typemap.Ref{ID: "Chain", Args: []typemap.Type{text}, Zod: typemap.Ref{ID: "ChainText"}, Go: &typemap.GoInfo{GoKind: "struct", IsPointer: true}}
	defs := []typemap.TypeDef{
		{Name: "T", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "id", Tree: text}}},
		{Name: "Box", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"}, Fields: []typemap.Field{{Name: "value", Tree: tagged(typemap.Param{Name: "T"})}}},
		{
			Name: "Chain", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"},
			Fields: []typemap.Field{
				{Name: "seen", Tree: tagged(typemap.Param{Name: "T"}), ZodOmit: true},
				{Name: "next", Tree: typemap.Ref{ID: "Chain", Args: []typemap.Type{typemap.Param{Name: "T"}}}, Optional: true},
			},
			Specializations: []typemap.TypeDef{{
				Name: "ChainText", Kind: typemap.TypeDefInterface, Instance: typemap.Ref{ID: "Chain", Args: []typemap.Type{text}},
				Fields: []typemap.Field{{Name: "seen", Tree: bound, ZodOmit: true}, {Name: "next", Tree: chain, Optional: true}},
			}},
		},
		{Name: "Open", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"}, Fields: []typemap.Field{{Name: "pending", Tree: tagged(typemap.Param{Name: "T"}), ZodOmit: true}}},
		{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{
			{Name: "ignored", Tree: typemap.Ref{ID: "Box", Args: []typemap.Type{text}}, ZodOmit: true},
			{Name: "chain", Tree: chain},
			{Name: "needed", Tree: typemap.Ref{ID: "T"}},
		}},
	}
	procs := []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: typemap.Ref{ID: "Input"}, Output: text}}
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var buf bytes.Buffer
		if err := codegen.WriteZodSchemas(&buf, procs, defs, style, codegen.ZodOptions{Roots: []string{"Open"}}); err != nil {
			t.Fatal(err)
		}
		output := buf.String()
		seen := "seen: z.custom<Array<string>>().optional(),"
		if style == typemap.ZodMini {
			seen = "seen: z.optional(z.custom<Array<string>>()),"
		}
		for _, want := range []string{
			"type $Box<T> = { value: Array<T> };",
			"type $ChainText = { seen?: Array<string>; next?: $ChainText };",
			seen,
			"z.custom<Array<unknown>>()",
		} {
			if !strings.Contains(output, want) {
				t.Errorf("missing %q in:\n%s", want, output)
			}
		}
		if strings.Contains(output, "$T") {
			t.Errorf("type parameter T was written as the generated type T:\n%s", output)
		}
	}
}

// The declaration of an omitted field keeps its type arguments and its
// partial bases. A base without an object shape leaves the type unknown.
func TestZodOmitKeepsInheritance(t *testing.T) {
	t.Parallel()
	text := typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}
	extends := func(base typemap.Type) []typemap.Extend { return []typemap.Extend{{Base: base}} }
	omitted := func(name, id string, args ...typemap.Type) typemap.Field {
		return typemap.Field{Name: name, Tree: typemap.Ref{ID: id, Args: args}, ZodOmit: true}
	}
	defs := []typemap.TypeDef{
		{Name: "Base", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"}, Fields: []typemap.Field{{Name: "value", Tree: typemap.Param{Name: "T"}}}},
		{Name: "Derived", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"}, Bases: extends(typemap.Ref{ID: "Base", Args: []typemap.Type{typemap.Array{Elem: typemap.Param{Name: "T"}}}})},
		{
			Name: "Partly", Kind: typemap.TypeDefInterface, TypeParams: []string{"U"},
			Bases:  []typemap.Extend{{Base: typemap.Ref{ID: "Base", Args: []typemap.Type{typemap.Param{Name: "U"}}}, Partial: true}},
			Fields: []typemap.Field{{Name: "label", Tree: text}},
		},
		{Name: "Stamp", Kind: typemap.TypeDefInterface, Bases: extends(text), Fields: []typemap.Field{{Name: "zone", Tree: text}}},
		{Name: "Stamped", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"}, Bases: extends(typemap.Ref{ID: "Stamp"}), Fields: []typemap.Field{{Name: "note", Tree: typemap.Param{Name: "T"}}}},
		{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{
			omitted("derived", "Derived", text),
			omitted("partly", "Partly", text),
			omitted("stamp", "Stamp"),
			omitted("stamped", "Stamped", text),
			{Name: "name", Tree: text},
		}},
	}
	procs := []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: typemap.Ref{ID: "Input"}, Output: text}}
	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	output := buf.String()
	for _, want := range []string{
		"type $Base<T> = { value: T };",
		"interface $Derived<T> extends $Base<T[]> {}",
		"interface $Partly<U> extends Partial<$Base<U>> { label: string }",
		"type $Stamp = unknown;",
		"type $Stamped<T> = { note: T };",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in:\n%s", want, output)
		}
	}
	var client bytes.Buffer
	if err := codegen.WriteTypes(&client, defs); err != nil {
		t.Fatal(err)
	}
	tstest.Run(t, map[string]string{
		"client.ts":  client.String(),
		"schemas.ts": output,
		"main.ts": `import { InputSchema } from "./schemas";
import type { Input } from "./client";
const input: Input = { derived: { value: ["a"] }, partly: { label: "a" }, stamp: 1, stamped: { note: "a" }, name: "a" };
const parsed = InputSchema.parse(input);
const element: string = parsed.derived!.value[0]!;
const partial: string | undefined = parsed.partly!.value;
const note: string = parsed.stamped!.note;
// @ts-expect-error a slice of the argument reaches the base's parameter
const scalar: string = parsed.derived!.value;
// @ts-expect-error the base has no object shape to inherit
const zone: string = parsed.stamped!.zone;
if (parsed.derived !== input.derived || parsed.stamp !== input.stamp) throw new Error("unvalidated field was not preserved");
void [element, partial, note, scalar, zone];
`,
	}, "main.ts")
}

func TestZodOmitE2E(t *testing.T) {
	t.Parallel()
	dir := testdataDir("zodomit")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	genResult, err := generate(&buf, result)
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
		{ID: "a/models.User", Name: "User", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "name"}}},
		{ID: "b/models.User", Name: "User", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "email"}}},
	}
	procs := []codegen.ProcEntry{{Path: "get", ProcType: "query", Input: typemap.Ref{ID: "User"}, Output: typemap.Prim{Name: "string"}}}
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
		{Name: "Dict", Kind: typemap.TypeDefAlias, TypeParams: []string{"K", "V"}, Bounds: []typemap.Type{typemap.Prim{Name: "string"}, nil}, Alias: typemap.Record{Key: typemap.Param{Name: "K"}, Value: typemap.Param{Name: "V"}}},
		{Name: "Box", Kind: typemap.TypeDefInterface, TypeParams: []string{"K", "T"}, Bounds: []typemap.Type{typemap.Union{Members: []typemap.Type{typemap.Prim{Name: "string"}, typemap.Prim{Name: "number"}}}, nil}, Fields: []typemap.Field{{Name: "byKey", Tree: typemap.Record{Key: typemap.Param{Name: "K"}, Value: typemap.Param{Name: "T"}}}}},
		{Name: "Bag", Kind: typemap.TypeDefAlias, TypeParams: []string{"T"}, Alias: typemap.Array{Elem: typemap.Param{Name: "T"}}},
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
	return codegen.Prepare(result, nil)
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

// Doc comments and tsdoc tags are copied into JSDoc, where "*/" would end the
// block comment and run the rest of the text as code.
func TestJSDocKeepsCommentsInert(t *testing.T) {
	t.Parallel()
	injected := "Kind */ (globalThis as any).injected = true; /* x"
	defs := []typemap.TypeDef{
		{Name: "Kind", Kind: typemap.TypeDefUnion, Comment: injected, UnionMembers: []string{`"a"`}},
		{Name: "Item", Kind: typemap.TypeDefInterface, Comment: "Item.\n" + injected, Fields: []typemap.Field{
			{Name: "kind", Tree: typemap.Ref{ID: "Kind"}, Comment: injected},
		}},
	}
	var types, enums bytes.Buffer
	if err := codegen.WriteTypes(&types, defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteEnums(&enums, defs); err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{types.String(), enums.String()} {
		if !strings.Contains(output, "Kind * / (globalThis") {
			t.Errorf("comment not kept in JSDoc:\n%s", output)
		}
	}
	tstest.Run(t, map[string]string{
		"types.ts": types.String(),
		"enums.ts": enums.String(),
		"main.ts": `import { KindEnum } from "./enums";
import type { Item } from "./types";
const item: Item = { kind: KindEnum.a };
if ((globalThis as any).injected || item.kind !== "a") throw new Error("a doc comment ran as code");
`,
	}, "main.ts")
}

func TestWriteTypesDeclaresNoRouter(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	plain := func() *codegen.GenerateResult {
		result, err := analysis.Analyze([]string{"."}, testdataDir("basic"), analysis.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return codegen.Prepare(result, nil)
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
	t.Parallel()
	result, err := analysis.Analyze([]string{"."}, testdataDir("reservednames"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, nil)
	procs := append(slices.Clone(gen.Procs), codegen.ProcEntry{Path: "events", ProcType: "subscription", Input: typemap.Prim{Name: "void"}, Output: typemap.Prim{Name: "string"}})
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
	pkg := types.NewPackage("example.com/models", "models")
	for _, name := range own {
		mapper := typemap.NewMapper(nil)
		named := types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), new(types.Struct), nil)
		if got := typemap.Print(mapper.Resolve(mapper.Tree(named))); got == name {
			t.Errorf("generated files declare %s, but a Go type may still take that name", name)
		}
	}
}

// Go types named after TypeScript's Record and Partial, the built-in Error,
// keywords and the generated AppRouter and $GoWire declarations produce
// files that compile and validate.
func TestReservedTypeNamesGenerateValidTypeScript(t *testing.T) {
	t.Parallel()
	result, err := analysis.Analyze([]string{"."}, testdataDir("reservednames"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, nil)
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
  ranks: { 1: "first" },
  slots: [1, 2],
};
const input: RouterInputs["record"]["save"] = record;
const saved: RouterOutputs["record"]["save"] = { records: {} };
const labels: Record<string, string> = input.labels;
if (!(new Error("built-in") instanceof Error) || labels.env !== "test" || Object.keys(saved.records).length) throw new Error("built-ins shadowed");
ReservednamesRecordSchema.parse(record);
ReservednamesGoWireSchema.parse({ next: { next: {} } });
ReservednamesRecordSchema.parse({ ...record, slots: [0, 0] });
for (const invalid of [{ ...record, id: "" }, { ...record, errors: [{ message: "" }] }, { ...record, slots: [0, 1] }]) {
  if (ReservednamesRecordSchema.safeParse(invalid).success) throw new Error("accepted " + JSON.stringify(invalid));
}
`,
	}, "main.ts")
}

// A type parameter the declaration never uses takes an underscore, which
// exempts it from noUnusedLocals and noUnusedParameters. Strings, comments
// and property names that merely spell a parameter do not count as a use.
func TestTypeParametersMarkUnusedParameters(t *testing.T) {
	t.Parallel()
	defs := []typemap.TypeDef{
		{Name: "Kind", Kind: typemap.TypeDefUnion, TypeParams: []string{"P"}, UnionMembers: []string{`"queued"`, `"P"`}, Underlying: typemap.Prim{Name: "string"}},
		{Name: "ID", Kind: typemap.TypeDefAlias, TypeParams: []string{"T"}, Alias: typemap.Prim{Name: "string"}},
		{Name: "List", Kind: typemap.TypeDefAlias, TypeParams: []string{"T"}, Alias: typemap.Array{Elem: typemap.Param{Name: "T"}}},
		{Name: "Box", Kind: typemap.TypeDefInterface, TypeParams: []string{"T", "U"}, Fields: []typemap.Field{
			{Name: "value", Tree: typemap.Param{Name: "U"}, Comment: "T is not stored."},
			{Name: "label", Tree: typemap.Lit{Value: `"T"`}},
		}},
		{Name: "Keyed", Kind: typemap.TypeDefAlias, TypeParams: []string{"K", "V"}, Bounds: []typemap.Type{typemap.Prim{Name: "string"}, typemap.Param{Name: "K"}}, Alias: typemap.Prim{Name: "string"}},
		{Name: "Taken", Kind: typemap.TypeDefAlias, TypeParams: []string{"T", "_T"}, Alias: typemap.Prim{Name: "number"}},
		// A property named as a parameter does not use it.
		{Name: "Envelope", Kind: typemap.TypeDefInterface, TypeParams: []string{"P", "Q"}, Fields: []typemap.Field{
			{Name: "P", Tree: typemap.Prim{Name: "string"}},
			{Name: "payload", Tree: typemap.Param{Name: "Q"}},
		}},
		// Nor does one of an object nested in a field's type.
		{Name: "Inline", Kind: typemap.TypeDefInterface, TypeParams: []string{"T", "U"}, Fields: []typemap.Field{
			{Name: "inner", Tree: typemap.Object{Fields: []typemap.Field{{Name: "T", Tree: typemap.Prim{Name: "string"}}, {Name: "U", Optional: true, Tree: typemap.Param{Name: "U"}}}}},
			{Name: "list", Tree: typemap.Array{Elem: typemap.Object{Fields: []typemap.Field{{Name: "T", Tree: typemap.Prim{Name: "number"}}}}}},
		}},
	}
	var buf bytes.Buffer
	if err := codegen.WriteTypes(&buf, defs); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`export type Kind<_P> = "queued" | "P" | (string & {});`,
		"export type ID<_T> = string;",
		"export type List<T> = T[];",
		"export interface Box<_T, U> {",
		// K is used by V's constraint.
		"export type Keyed<K extends string, _V extends K> = string;",
		"export type Taken<__T, ___T> = number;",
		"export interface Envelope<_P, Q> {",
		"export interface Inline<_T, U> {",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	tstest.Compile(t, map[string]string{
		"types.ts": out,
		"use.ts": `import type { Kind, ID, List, Box, Keyed, Taken, Envelope, Inline } from "./types";
export type Use = [Kind<number>, ID<string>, List<number>, Box<boolean, string>, Keyed<"a", "a">, Taken<1, 2>, Envelope<1, 2>, Inline<1, 2>];
`,
	}, []string{"--noUnusedLocals", "--noUnusedParameters"})
}

// Go 1.27 takes identifier letters from Unicode 17, and TypeScript rejects
// the ones newer than its own tables. The types are built here because an
// older Go cannot parse source that names them.
func TestGeneratedNamesAreTypeScriptIdentifiers(t *testing.T) {
	t.Parallel()
	const newer = "\u1C89" // CYRILLIC CAPITAL LETTER TJE, from Unicode 16
	pkg := types.NewPackage("example.com/names", "names")
	named := func(name string, underlying types.Type) *types.Named {
		return types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), underlying, nil)
	}
	param := types.NewTypeParam(types.NewTypeName(token.NoPos, pkg, "P"+newer, nil), types.Universe.Lookup("any").Type())
	box := named("Box"+newer, nil)
	box.SetTypeParams([]*types.TypeParam{param})
	box.SetUnderlying(types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, pkg, "Value", param, false),
	}, []string{`json:"value"`}))
	boxOfString, err := types.Instantiate(nil, box, []types.Type{types.Typ[types.String]}, true)
	if err != nil {
		t.Fatal(err)
	}
	input := named("Input"+newer, types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, pkg, "Name", types.Typ[types.String], false),
		types.NewField(token.NoPos, pkg, "Box", boxOfString, false),
		types.NewField(token.NoPos, pkg, "Note"+newer, types.Typ[types.String], false),
	}, []string{`json:"name" validate:"required"`, `json:"box"`, ""}))

	gen := codegen.Prepare(&analysis.Result{Procedures: []analysis.Procedure{
		{Path: "create", Type: "mutation", InputType: input, OutputType: input},
	}}, nil)
	var router, enums bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteEnums(&enums, gen.Defs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"export interface Input_u1C89 {",
		"export interface Box_u1C89<P_u1C89> {",
		"value: P_u1C89;",
		// A property name is a string, which holds any character.
		`"Note` + newer + `": string;`,
	} {
		if !strings.Contains(router.String(), want) {
			t.Errorf("types missing %q:\n%s", want, router.String())
		}
	}
	sources := map[string]string{"trpc.ts": router.String(), "enums.ts": enums.String()}
	tstest.Compile(t, sources, []string{"--noUnusedLocals", "--noUnusedParameters"})
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var schemas bytes.Buffer
		if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, style, codegen.ZodOptions{}); err != nil {
			t.Fatal(err)
		}
		sources["zod.ts"] = schemas.String()
		sources["main.ts"] = `import type { Input_u1C89 } from "./trpc";
import { Input_u1C89Schema } from "./zod";

const input: Input_u1C89 = { name: "a", box: { value: "v" }, "Note` + newer + `": "n" };
if (!Input_u1C89Schema.safeParse(input).success) throw new Error("rejected a valid input");
if (Input_u1C89Schema.safeParse({ ...input, name: "" }).success) throw new Error("accepted an empty name");
`
		tstest.Run(t, sources, "main.ts")
	}
}

// A Go type may be named with letters outside ASCII that TypeScript accepts.
// The Zod module keeps the private declarations made for it, such as the
// shape type of a recursive type and the helpers of a fixed array.
func TestZodModuleDeclaresNonASCIITypeNames(t *testing.T) {
	t.Parallel()
	pkg := types.NewPackage("example.com/menú", "menu")
	named := func(name string) *types.Named {
		return types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), nil, nil)
	}
	field := func(name string, t types.Type) *types.Var { return types.NewField(token.NoPos, pkg, name, t, false) }
	category := named("Categoría")
	category.SetUnderlying(types.NewStruct([]*types.Var{
		field("Nombre", types.Typ[types.String]),
		field("Hijas", types.NewSlice(category)),
	}, []string{`json:"nombre" validate:"required"`, `json:"hijas"`}))
	coffee := named("Café")
	coffee.SetUnderlying(types.NewStruct([]*types.Var{
		field("Nombre", types.Typ[types.String]),
	}, []string{`json:"nombre" validate:"required"`}))
	menu := named("Menú")
	menu.SetUnderlying(types.NewStruct([]*types.Var{
		field("Categoria", category),
		field("Cafes", types.NewArray(coffee, 2)),
	}, []string{`json:"categoria"`, `json:"cafes" validate:"dive"`}))

	gen := codegen.Prepare(&analysis.Result{Procedures: []analysis.Procedure{
		{Path: "save", Type: "mutation", InputType: menu, OutputType: menu},
	}}, nil)
	var router bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var schemas bytes.Buffer
		if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, style, codegen.ZodOptions{}); err != nil {
			t.Fatal(err)
		}
		tstest.Run(t, map[string]string{
			"trpc.ts": router.String(),
			"zod.ts":  schemas.String(),
			"main.ts": `import { MenúSchema } from "./zod";

const valid = { categoria: { nombre: "a", hijas: [{ nombre: "b", hijas: [] }] }, cafes: [{ nombre: "c" }, { nombre: "d" }] };
if (!MenúSchema.safeParse(valid).success) throw new Error("rejected a valid menu");
if (MenúSchema.safeParse({ ...valid, categoria: { nombre: "", hijas: [] } }).success) throw new Error("accepted a category without a name");
// Without dive, validator leaves the elements of hijas alone.
if (!MenúSchema.safeParse({ ...valid, categoria: { nombre: "a", hijas: [{ nombre: "", hijas: [] }] } }).success) throw new Error("validated a nested category");
if (MenúSchema.safeParse({ ...valid, cafes: [{ nombre: "c" }, { nombre: "" }] }).success) throw new Error("accepted a coffee without a name");
`,
		}, "main.ts")
	}
}

// A fixed array anywhere in the output makes the generator write the public
// types again from what the schemas know. An alias of a generic instantiation
// is known to them under its specialization's name, which is no public type.
func TestAliasOfGenericInstanceKeepsItsPublicType(t *testing.T) {
	t.Parallel()
	pkg := types.NewPackage("example.com/pages", "pages")
	field := func(name string, t types.Type) *types.Var { return types.NewField(token.NoPos, pkg, name, t, false) }
	user := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "User", nil), types.NewStruct([]*types.Var{
		field("Name", types.Typ[types.String]),
	}, []string{`json:"name"`}), nil)
	param := types.NewTypeParam(types.NewTypeName(token.NoPos, pkg, "T", nil), types.Universe.Lookup("any").Type())
	page := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Page", nil), nil, nil)
	page.SetTypeParams([]*types.TypeParam{param})
	page.SetUnderlying(types.NewStruct([]*types.Var{field("Items", types.NewSlice(param))}, []string{`json:"items"`}))
	pageOfUser, err := types.Instantiate(nil, page, []types.Type{user}, true)
	if err != nil {
		t.Fatal(err)
	}
	userPage := types.NewAlias(types.NewTypeName(token.NoPos, pkg, "UserPage", nil), pageOfUser)
	input := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Input", nil), types.NewStruct([]*types.Var{
		field("Page", userPage),
		field("Matrix", types.NewArray(types.Typ[types.Int], 2)),
	}, []string{`json:"page"`, `json:"matrix"`}), nil)

	gen := codegen.Prepare(&analysis.Result{
		Procedures: []analysis.Procedure{{Path: "save", Type: "mutation", InputType: input, OutputType: userPage}},
		TypeMetas:  map[string]typemap.TypeMeta{typemap.TypeID(userPage.Obj()): {IsAlias: true}},
	}, nil)
	var router bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if want := "export type UserPage = Page<User>;"; !strings.Contains(router.String(), want) {
		t.Errorf("types missing %q:\n%s", want, router.String())
	}
	var schemas bytes.Buffer
	if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	tstest.Compile(t, map[string]string{"trpc.ts": router.String(), "zod.ts": schemas.String()}, []string{"--noUnusedLocals", "--noUnusedParameters"})
}

// A custom rule's predicate is the user's TypeScript. The linker keeps the
// imports it uses, also where a template literal holds text that would start
// a comment or a string in code.
func TestZodModuleKeepsImportsUsedAfterTemplateText(t *testing.T) {
	t.Parallel()
	program, err := typemap.CompileValidation(zodconfig.Config{
		Imports: map[string]string{"hosts": "./hosts", "names": "./names"},
		Rules: map[string]zodconfig.Rule{
			"ownurl": {Predicate: "(value) => value.startsWith(`https://${hosts.primary}/`)"},
			"quoted": {Predicate: "(value) => value !== `don't` && names.allowed(value)"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg := types.NewPackage("example.com/links", "links")
	link := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Link", nil), types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, pkg, "URL", types.Typ[types.String], false),
		types.NewField(token.NoPos, pkg, "Name", types.Typ[types.String], false),
	}, []string{`json:"url" validate:"ownurl"`, `json:"name" validate:"quoted"`}), nil)
	gen := codegen.Prepare(&analysis.Result{Procedures: []analysis.Procedure{
		{Path: "save", Type: "mutation", InputType: link, OutputType: link},
	}}, program)
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var schemas bytes.Buffer
		if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, style, codegen.ZodOptions{Validation: program}); err != nil {
			t.Fatal(err)
		}
		tstest.Run(t, map[string]string{
			"zod.ts":   schemas.String(),
			"hosts.ts": `export const primary = "example.com";` + "\n",
			"names.ts": `export const allowed = (value: string): boolean => value !== "admin";` + "\n",
			"main.ts": `import { LinkSchema } from "./zod";

if (!LinkSchema.safeParse({ url: "https://example.com/a", name: "alice" }).success) throw new Error("rejected a valid link");
if (LinkSchema.safeParse({ url: "https://other.test/a", name: "alice" }).success) throw new Error("accepted another host");
if (LinkSchema.safeParse({ url: "https://example.com/a", name: "admin" }).success) throw new Error("accepted a name that is not allowed");
if (LinkSchema.safeParse({ url: "https://example.com/a", name: "don't" }).success) throw new Error("accepted the quoted name");
`,
		}, "main.ts")
	}
}

// A generic type gets a schema of its own when neither its declaration nor
// its schema takes a parameter. A property named as the parameter takes none.
// A tstype tag hides the parameter from the declaration alone, and a schema
// written for that type would name one that does not exist.
func TestExportedGenericTypesGetSchemasWithoutParameters(t *testing.T) {
	t.Parallel()
	gen := prepareWithExportedTypes(t, testdataDir("genericscalars"), ".")
	for _, root := range []string{"Tagged", "Inline", "Dropped", "ReadOnly"} {
		if !slices.Contains(gen.Roots, root) {
			t.Errorf("roots %v lack %s, which uses no type parameter", gen.Roots, root)
		}
	}
	for _, name := range []string{"Hidden", "HiddenInline", "HiddenItems", "HiddenByKey", "HiddenPointer", "HiddenArgument", "HiddenOmitted"} {
		if slices.Contains(gen.Roots, name) {
			t.Errorf("roots %v hold %s, whose schema takes a type parameter", gen.Roots, name)
		}
		if want := (codegen.SkippedType{Name: name, Reason: "generic declaration; its instantiations get schemas", Declared: true}); !slices.Contains(gen.Skipped, want) {
			t.Errorf("skipped = %v, want %s in it", gen.Skipped, name)
		}
	}
	var types bytes.Buffer
	if err := codegen.WriteAppRouter(&types, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"export interface Inline<_T> {", "export interface Hidden<_T> {", "export interface HiddenItems<_T> {", "export interface ReadOnly<_T> {"} {
		if !strings.Contains(types.String(), want) {
			t.Errorf("types missing %q:\n%s", want, types.String())
		}
	}
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var schemas bytes.Buffer
		if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, style, codegen.ZodOptions{Roots: gen.Roots}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(schemas.String(), "export const InlineSchema") || strings.Contains(schemas.String(), "HiddenSchema") {
			t.Errorf("schemas should hold InlineSchema and no HiddenSchema:\n%s", schemas.String())
		}
		tstest.Compile(t, map[string]string{"trpc.ts": types.String(), "zod.ts": schemas.String()}, []string{"--noUnusedLocals", "--noUnusedParameters"})
	}
}

// Generic types over basic types, a phantom generic struct, and types named
// like the fixed Zod helpers generate files that compile, also under
// noUnusedLocals and noUnusedParameters for the types, and validate.
func TestGenericBasicTypesGenerateValidTypeScript(t *testing.T) {
	t.Parallel()
	result, err := analysis.Analyze([]string{"."}, testdataDir("genericscalars"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, nil)
	var router, enums bytes.Buffer
	if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
		t.Fatal(err)
	}
	if err := codegen.WriteEnums(&enums, gen.Defs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`export type Kind<_P> = "queued" | "exit" | (string & {});`,
		"export type ID<_T> = string;",
		"export type Level<_T> = 1 | number;",
		"export interface Ref<T> {",
		"export interface Tagged<_T> {",
		"kind: Kind<Queued>;",
		"by_kind: Partial<Record<Kind<Exit>, boolean>>;",
		"save: $Mutation<Input, Kind<Queued>>;",
	} {
		if !strings.Contains(router.String(), want) {
			t.Errorf("types missing %q:\n%s", want, router.String())
		}
	}
	tstest.Compile(t, map[string]string{"trpc.ts": router.String(), "enums.ts": enums.String()}, []string{"--noUnusedLocals", "--noUnusedParameters"})
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var schemas bytes.Buffer
		if err := codegen.WriteZodSchemas(&schemas, gen.Procs, gen.Defs, style, codegen.ZodOptions{}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(schemas.String(), "Kind_") {
			t.Errorf("instantiations of Kind should share KindSchema:\n%s", schemas.String())
		}
		tstest.Run(t, map[string]string{
			"trpc.ts":  router.String(),
			"zod.ts":   schemas.String(),
			"enums.ts": enums.String(),
			"main.ts": `import type { Input } from "./trpc";
import { InputSchema, KindSchema } from "./zod";
import { KindEnum } from "./enums";

const input: Input = {
  kind: KindEnum.queued,
  exit: "exit",
  id: "job-1",
  level: 1,
  kinds: ["queued", "custom"],
  by_kind: { exit: true },
  ref: { id: "exit-1" },
  tagged: { name: "t" },
  value: "on",
  issues: [{ count: 0 }, { count: 2 }],
  issue: { email: "ana@example.com", next: { email: "josé@example.com" } },
};
InputSchema.parse(input);
KindSchema.parse("anything");
for (const invalid of [{ ...input, exit: "queued" }, { ...input, id: "" }, { ...input, issues: [{ count: -1 }, { count: 0 }] }, { ...input, issue: { email: "ana", next: undefined } }]) {
  if (InputSchema.safeParse(invalid).success) throw new Error("accepted " + JSON.stringify(invalid));
}
`,
		}, "main.ts")
	}
}
