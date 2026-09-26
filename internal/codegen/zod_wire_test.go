package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/befabri/trpcgo/internal/typemap"
)

func runHelperProgram(t *testing.T, sources map[string]string) {
	t.Helper()
	compiler := os.Getenv("TRPCGO_TSC")
	if compiler == "" {
		compiler = filepath.Join("..", "..", "testdata", "zodruntime", "node_modules", "typescript", "bin", "tsc")
	} else if !filepath.IsAbs(compiler) {
		compiler = filepath.Join("..", "..", compiler)
	}
	compiler, err := filepath.Abs(compiler)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(compiler); err != nil {
		if os.Getenv("CI") != "" || os.Getenv("TRPCGO_TSC") != "" || !os.IsNotExist(err) {
			t.Fatalf("TypeScript compiler unavailable: %v", err)
		}
		t.Skip("run npm ci --prefix testdata/zodruntime for helper runtime contracts")
	}
	dir := t.TempDir()
	modules, err := filepath.Abs(filepath.Join("..", "..", "testdata", "zodruntime", "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var files []string
	for name, source := range sources {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, name)
	}
	slices.Sort(files)
	args := append([]string{"--strict", "--skipLibCheck", "--target", "ES2022", "--module", "ES2022", "--moduleResolution", "bundler"}, files...)
	compile := exec.CommandContext(t.Context(), compiler, args...)
	compile.Dir = dir
	if output, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("helper program does not compile: %v\n%s", err, output)
	}
	run := exec.CommandContext(t.Context(), "node", "main.js")
	run.Dir = dir
	if output, err := run.CombinedOutput(); err != nil {
		t.Fatalf("helper runtime contract: %v\n%s", err, output)
	}
}

// A fixed-array element decodes onto its zero value, so its object merges
// onto that value as Go merges it.
func TestGoMergeRuntime(t *testing.T) {
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var module zodModule
		if style == typemap.ZodMini {
			module.add(`import * as z from "zod/mini";`)
		} else {
			module.add(`import {z} from "zod";`)
		}
		writeZodMergeHelpers(&module, nil, nil, style)
		checks := newZodSchemaChecks()
		writeZodWireChecks(&module, nil, nil, style, checks, false)
		for _, declaration := range checks.declarations() {
			module.add(declaration)
		}
		runHelperProgram(t, map[string]string{"main.ts": allStatements(&module) + goMergeAssertions})
	}
}

const goMergeAssertions = `
function assert(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message);
}
function equal(actual: unknown, expected: unknown, message: string): void {
  assert(JSON.stringify(actual) === JSON.stringify(expected), message + ': ' + JSON.stringify(actual));
}
const scalar: $GoJSONDecoder = (value, previous) => value === null && previous !== undefined ? previous : value;
const details: readonly (readonly [string,$GoJSONDecoder])[] = [['values',value => value],['label',scalar]];
const fields: readonly (readonly [string,$GoJSONDecoder])[] = [
 ['details',(value,previous) => value === null && previous !== undefined ? previous : $goMergeObject(value,previous,details)],
 ['count',scalar],
];
const zero = {details:{values:null,label:''},count:0};
const input = {details:{label:'kept'}};
equal($goMergeObject(input,zero,fields),{details:{values:null,label:'kept'},count:0},'object did not merge onto the zero value');
equal(input,{details:{label:'kept'}},'merging mutated the input');
assert($goMergeObject(input,undefined,fields) === input,'an object without a previous value changed');
equal($goMergeObject({count:null,details:null},{details:{values:null,label:'x'},count:3},fields),{details:{values:null,label:'x'},count:3},'null reset a scalar or struct');

// Keys match fields exactly. Another spelling stays a key of its own, which a
// strict object rejects, as strict input rejects it on the server.
equal($goMergeObject({COUNT:1},zero,fields),{details:{values:null,label:''},count:0,COUNT:1},'a case variant selected a field');
equal($goMergeObject({a:1,A:2},{a:0},[['a',scalar]]),{a:1,A:2},'keys differing in case merged into one field');

const structs = (value: unknown) => $goMergeArray(value,(item) => $goMergeObject(item,{a:0,b:0},[['a',scalar],['b',scalar]]));
equal(structs([{a:3},{b:4}]),[{a:3,b:0},{a:0,b:4}],'slice elements did not decode onto their zero value');
assert(structs(null) === null && structs('x') === 'x','a value that is not an array changed');
const sourceArray = [{a:1}];
structs(sourceArray);
equal(sourceArray,[{a:1}],'slice merging mutated its input');

const schema = $goDecodeStruct(z.object({value:z.number()}),value => $goMergeObject(value,{value:0},[['value',scalar]]));
equal(schema.parse({}),{value:0},'wrapper did not decode onto the zero value');
equal(schema.parse({value:2}),{value:2},'wrapper lost the supplied value');
const wrong = schema.safeParse({value:'bad'});
assert(!wrong.success,'wrapper accepted a value of the wrong type');
equal(wrong.error.issues.map(issue => [issue.code,issue.path]),[['invalid_type',['value']]],'wrapper lost the failing value or its path');
const schemaInput: z.core.input<typeof schema> = {value:1};
const schemaOutput: {value:number} = schema.parse(schemaInput);
void schemaOutput;
`
