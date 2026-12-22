package codegen

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/typemap"
)

func TestArrayOmissionPreservesWireChecksAndWidensLiterals(t *testing.T) {
	length := int64(2)
	field := typemap.Field{Tree: typemap.Array{Elem: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Go: &typemap.GoInfo{GoKind: "array", ArrayLen: &length}}, Validate: []typemap.ValidateRule{{Tag: "omitempty"}}}
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		t.Run(fmt.Sprint(style), func(t *testing.T) {
			var out bytes.Buffer
			imported := "zod"
			if style == typemap.ZodMini {
				imported = "zod/mini"
			}
			fmt.Fprintf(&out, "import * as z from %q;\n", imported)
			var helpers zodModule
			checks := newZodSchemaChecks()
			writeZodMergeHelpers(&helpers, nil, nil, style)
			writeZodWireChecks(&helpers, nil, nil, style, checks, false)
			writeZodArrayRuleHelpers(&helpers, nil, nil, style)
			out.WriteString(allStatements(&helpers))
			schema := applyZodArrayRules("z.array(z.literal(1))", field, style, checks, "z.array(z.int())")
			runtime, body := typemap.HoistZodRuntimeHelpers(strings.Join(checks.declarations(), "\n") + "\nconst schema = " + schema + ";\n")
			out.WriteString(runtime + body)
			out.WriteString(`const zero: number[] = schema.parse([0, 0]);
if(zero.length !== 2) throw new Error('zero output lost');
schema.parse([1,1]);
for(const value of [['0',0],[0.1,0],[2,0]]) {
 if(schema.safeParse(value).success) throw new Error('omission bypassed type or element validation');
}
`)
			runHelperProgram(t, map[string]string{"main.ts": out.String()})
		})
	}
}

func TestArrayZeroValidationDiagnostics(t *testing.T) {
	timeType := importedType(t, "time", "Time")
	omitted := types.NewStruct([]*types.Var{types.NewField(token.NoPos, nil, "Hidden", types.Typ[types.String], false)}, []string{`json:"hidden" zod_omit:"true"`})
	for _, tc := range []struct {
		elem types.Type
		want string
	}{
		{omitted, "schema omission"},
		{timeType, ""},
		{types.NewPointer(timeType), ""},
		{types.NewMap(types.Typ[types.String], types.Typ[types.Int]), ""},
	} {
		length := int64(1)
		f := typemap.Field{Tree: typemap.Array{Go: &typemap.GoInfo{GoKind: "array", ArrayLen: &length, Equality: typemap.DescribeTypesEquality(types.NewArray(tc.elem, length))}}, Validate: []typemap.ValidateRule{{Tag: "required"}}}
		err := validateZodArrayRules(f)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("[1]%s: %v; want %q", tc.elem, err, tc.want)
		}
	}
}
