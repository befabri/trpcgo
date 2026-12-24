package codegen_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
)

func TestRender(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, fixture string
		opts          codegen.RenderOptions
		want          map[codegen.Output]string // what each output holds, or "" if it is empty
		lacks         string                    // what the types do not hold
	}{
		{
			name: "types alone", fixture: "crosspkg",
			want:  map[codegen.Output]string{codegen.Types: "export type AppRouter = ", codegen.ZodSchemas: "", codegen.EnumValues: ""},
			lacks: "export const",
		},
		{
			name: "every output", fixture: "crosspkg", opts: codegen.RenderOptions{Zod: true, Enums: true},
			want: map[codegen.Output]string{codegen.Types: "export type AppRouter = ", codegen.ZodSchemas: `import { z } from "zod";`, codegen.EnumValues: "export const RoleEnum = {"},
		},
		{
			name: "mini", fixture: "enhanced", opts: codegen.RenderOptions{Zod: true, ZodMini: true},
			want: map[codegen.Output]string{codegen.ZodSchemas: `import * as z from "zod/mini"`},
		},
		{
			name: "strict objects", fixture: "enhanced", opts: codegen.RenderOptions{Zod: true},
			want: map[codegen.Output]string{codegen.ZodSchemas: "export const CreateUserInputSchema = z.strictObject("},
		},
		{
			name: "objects with unknown fields", fixture: "enhanced", opts: codegen.RenderOptions{Zod: true, AllowUnknownFields: true},
			want: map[codegen.Output]string{codegen.ZodSchemas: "export const CreateUserInputSchema = z.looseObject("},
		},
		{
			name: "exported types without a procedure", fixture: "protocol", opts: codegen.RenderOptions{ExportedTypes: true, Zod: true},
			want:  map[codegen.Output]string{codegen.Types: "export interface Envelope {", codegen.ZodSchemas: "export const HeartbeatSchema = "},
			lacks: "@trpc/server",
		},
		{
			name: "exported types beside procedures", fixture: "basic", opts: codegen.RenderOptions{ExportedTypes: true, Zod: true},
			want: map[codegen.Output]string{codegen.Types: "export type AppRouter = ", codegen.ZodSchemas: "export const UserSchema = "},
		},
		{
			name: "no procedure", fixture: "protocol",
			want: map[codegen.Output]string{codegen.Types: "export type AppRouter = "},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			result, err := analysis.Analyze([]string{"."}, testdataDir(tc.fixture), analysis.Options{ExportedTypes: tc.opts.ExportedTypes})
			if err != nil {
				t.Fatal(err)
			}
			rendered, err := codegen.Render(codegen.Prepare(result, nil), tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			for output, want := range tc.want {
				if got := string(rendered[output]); !strings.Contains(got, want) || want == "" && got != "" {
					t.Errorf("%s lack %q:\n%s", output, want, got)
				}
			}
			if types := string(rendered[codegen.Types]); tc.lacks != "" && strings.Contains(types, tc.lacks) {
				t.Errorf("types hold %q:\n%s", tc.lacks, types)
			}
		})
	}
}

func TestRenderSaysWhichOutputFails(t *testing.T) {
	gen := &codegen.GenerateResult{Defs: []typemap.TypeDef{{ID: "a.User", Name: "User"}, {ID: "b.User", Name: "User"}}}
	rendered, err := codegen.Render(gen, codegen.RenderOptions{Zod: true, Enums: true})
	if failed, ok := errors.AsType[*codegen.RenderError](err); !ok || failed.Output != codegen.Types || !strings.HasPrefix(err.Error(), "types: type name User is generated for both ") {
		t.Errorf("error = %v, want one about the types", err)
	}
	if rendered != nil {
		t.Errorf("rendered %d outputs although one fails", len(rendered))
	}
}
