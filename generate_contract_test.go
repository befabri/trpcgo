package trpcgo_test

import (
	"bytes"
	"context"
	"encoding/json"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/testdata/typegraph"
	"github.com/befabri/trpcgo/testdata/validationcontract"
)

// The complete corpus runs in one module to expose interactions between helpers.
func TestZodValidationContract(t *testing.T) {
	testZodValidationCases(t, validationcontract.Cases(), inputPolicyAssertions)
}

// This module has no fixed arrays. Quoted decoding and scalar refinements
// must work without the fixed-array helpers being pulled in by another input.
func TestZodQuotedWireContract(t *testing.T) {
	cases := slices.Concat(validationcontract.WireCases, validationcontract.ScalarBoundaryCases, validationcontract.CrossFieldOmissionCases)
	runZodContract(t, zodContract{cases: cases, absent: []string{"function $goFixedArray"}})
}

// The string option depends on the pointer the field declares. The validator
// still sees the integer behind it, whichever representation Go uses.
func TestZodQuotedPointersMatchEncodingJSON(t *testing.T) {
	n := int8(7)
	var p typegraph.DefinedNumber = &n
	wire, err := json.Marshal(typegraph.QuotedPointerInput{Defined: p, Alias: &n, Nested: &p})
	if err != nil {
		t.Fatal(err)
	}
	script := `
import { QuotedPointerInputSchema as schema } from './schemas';
import type { QuotedPointerInput } from './trpc';
const wire = ` + string(wire) + `;
const input: QuotedPointerInput = wire;
const parsed: QuotedPointerInput = schema.parse(input);
const defined: typeof wire.defined | undefined = parsed.defined;
const alias: string | undefined = parsed.alias;
const nested: number | undefined = parsed.nested;
if (defined !== wire.defined || alias !== '7' || nested !== 7) throw new Error('wire value changed');
const empty: QuotedPointerInput = {};
schema.parse(empty);
const quoted = typeof wire.defined === 'string';
for (const invalid of [
 { defined: quoted ? 7 : '7' }, { alias: 7 }, { nested: '7' },
 { defined: quoted ? '0' : 0 }, { defined: quoted ? '128' : 128 },
]) {
 if (schema.safeParse(invalid).success) throw new Error('accepted ' + JSON.stringify(invalid));
}
`
	runTypeGraphContract(t, []string{"QuotedPointerInput"}, script)
}

type NumericTagNumberInput struct {
	Value int `json:"value" validate:"numeric"`
}

// numeric on a Go number must compile and keep rejecting nonnumeric object input.
func TestZodNumericTagContract(t *testing.T) {
	for _, mini := range []bool{false, true} {
		t.Run(zodStyleName(mini), func(t *testing.T) {
			r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
			t.Cleanup(func() { _ = r.Close() })
			trpcgo.MustQuery(r, "numericTag", func(context.Context, NumericTagNumberInput) (string, error) { return "ok", nil })
			checkGeneratedZod(t, r, `import { NumericTagNumberInputSchema as schema } from './schemas';
for (const value of [42, -42, 0]) schema.parse({value});
for (const value of [1.5, "42", true, null]) {
 if (schema.safeParse({value}).success) throw new Error('numeric accepted ' + JSON.stringify(value));
}`)
		})
	}
}

// Every tag the generator supports must be exercised by the shared corpus in
// both directions. The generator's table is the source of truth, so adding a
// tag without fixtures fails here; the Go oracle in examples/start-trpc/server
// additionally requires that the validator itself rejects a case for the tag.
func TestValidationContractCoversSupportedTags(t *testing.T) {
	cases := validationcontract.Cases()
	coverage, err := validationcontract.Coverage(cases, nil)
	if err != nil {
		t.Fatal(err)
	}
	problems := validationcontract.Uncovered(coverage, false)
	for _, problem := range problems {
		t.Error(problem)
	}
	if len(problems) > 0 {
		t.Log("add accepted and rejected cases to testdata/validationcontract for each tag above")
	}
}

const inputPolicyAssertions = `
import type { core } from 'zod';
const customRole: core.output<typeof schemas.PolicyEnumInputSchema>['role'] = 'application-defined';
const customStatus: core.output<typeof schemas.PolicyEnumInputSchema>['status'] = 2;
void customRole; void customStatus;
const provided = schemas.PolicyOmitInputSchema.parse({name:'ok',id:'supplied',keys:{}});
if (provided.id !== 'supplied') throw new Error('known omitted field was discarded');
const unvalidated = schemas.PolicyOmitInputSchema.parse({name:'ok',id:{supplied:true},keys:{}});
if (typeof unvalidated.id !== 'object') throw new Error('omitted field unexpectedly validated');
`

func TestZodIntegerMapDecodingContract(t *testing.T) {
	runTypeGraphContract(t, []string{"IntegerMapInput"}, integerMapContractScript)
}

const integerMapContractScript = `
import type * as z from 'zod';
import {IntegerMapInputSchema, RecursiveIntegerMapSchema} from './schemas';
import type {IntegerMapInput, RecursiveIntegerMap} from './trpc';

function assert(condition: unknown, message: string): asserts condition {
 if (!condition) throw new Error(message);
}
function equal(actual: unknown, expected: unknown, message: string): void {
 assert(JSON.stringify(actual) === JSON.stringify(expected), message + ': ' + JSON.stringify(actual));
}
const empty: IntegerMapInput = {values:{},nested:{},recursive:{}};
const recursive: RecursiveIntegerMap = {1:{2:{}}};
const recursiveInput: z.input<typeof RecursiveIntegerMapSchema> = recursive;
const recursiveOutput: RecursiveIntegerMap = RecursiveIntegerMapSchema.parse(recursiveInput);
const schemaInput: z.input<typeof IntegerMapInputSchema> = {...empty,recursive,next:empty};
const schemaOutput: IntegerMapInput = IntegerMapInputSchema.parse(schemaInput);
const nestedNumber: number = schemaOutput.next!.values[1]!;
// @ts-expect-error recursive maps keep their recursive object leaf type
const invalidLeaf: z.input<typeof RecursiveIntegerMapSchema> = {1:2};
void [recursiveOutput,nestedNumber,invalidLeaf];

// Keys are spelled as JavaScript writes the integer, so each names its own
// entry, and the parsed object keeps them.
const canonical = {values:{'0':3,'1':1,'-2':2,'127':0,'-128':1},nested:{'1':{'2':4}},recursive:{'1':{'-2':{}}}};
equal(IntegerMapInputSchema.parse(canonical), canonical, 'keys spelled as JavaScript writes them changed');

// Any other spelling of an integer is rejected, alone or beside the key it
// aliases: Go would fill the entry JavaScript spells differently.
for (const key of ['01','+1','+01','001','-0','+0','00','-00','-01',' 1','1 ','1.0','1e0','0x1','null','']) {
 assert(!IntegerMapInputSchema.safeParse({...empty,values:{[key]:1}}).success, 'key accepted: '+JSON.stringify(key));
 assert(!IntegerMapInputSchema.safeParse({...empty,values:{[key]:1,'1':2}}).success, 'key accepted beside 1: '+JSON.stringify(key));
}
assert(!IntegerMapInputSchema.safeParse({...empty,nested:{'1':{'01':1}}}).success, 'nested key spelled otherwise accepted');
assert(!IntegerMapInputSchema.safeParse({...empty,recursive:{'1':{'01':{}}}}).success, 'recursive key spelled otherwise accepted');

// Keys and values keep the Go type's range and kind.
for (const values of [{'128':1}, {'-129':1}, {'1':128}, {'1':'bad'}, {'1':1.5}]) {
 assert(!IntegerMapInputSchema.safeParse({...empty,values}).success, 'undecodable entry accepted: '+JSON.stringify(values));
}
`

// Named constants come from static analysis only, so this contract has no
// reflection leg. Accepted values must decode to the same Go value as the input.
func TestZodDecodedNamedEnumContract(t *testing.T) {
	pkg := typeGraphPackage(t)
	forEachStyle(t, func(t *testing.T, mini bool) {
		mapper := typemap.NewMapper(map[string]typemap.TypeMeta{
			pkg.Path() + ".Replacement":  {ConstValues: []string{`"�"`, `"ok"`}},
			pkg.Path() + ".FloatChoice":  {ConstValues: []string{"1", "2"}},
			pkg.Path() + ".NarrowChoice": {ConstValues: []string{"0.1", "1.0000001192092896"}},
		})
		input := typemap.Print(mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("DecodedEnumInput").Type())))
		procs := []codegen.ProcEntry{{Path: "input", ProcType: "query", Input: typemap.Ref{ID: input}, Output: typemap.Prim{Name: "string"}}}
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeStaticContract(t, dir, mini, procs, mapper.Defs(), codegen.ZodOptions{})
		writeTestSources(t, dir, map[string]string{"validate.ts": decodedEnumScript})
		assertTypeScriptCompiles(t, dir, "schemas.ts", "trpc.ts", "validate.ts")
		out := runTypeScript(t, dir, "validate.ts")
		var results []struct {
			Input  json.RawMessage `json:"input"`
			Output json.RawMessage `json:"output"`
		}
		if err := json.Unmarshal(out, &results); err != nil || len(results) != 9 {
			t.Fatalf("invalid runtime results: %v\n%s", err, out)
		}
		for _, result := range results {
			var before, after typegraph.DecodedEnumInput
			if err := json.Unmarshal(result.Input, &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(result.Output, &after); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("open scalar validation changed decoded Go values: before=%#v after=%#v", before, after)
			}
		}
	})
}

// A oneof narrows a field of a named scalar type exactly as it narrows an
// unnamed scalar, whether constants make the type a union or not. The named
// type itself stays open. Static analysis alone knows the constants.
func TestZodOneofNarrowsNamedScalars(t *testing.T) {
	pkg := typeGraphPackage(t)
	forEachStyle(t, func(t *testing.T, mini bool) {
		mapper := typemap.NewMapper(map[string]typemap.TypeMeta{
			pkg.Path() + ".OneofRole":  {ConstValues: []string{`"admin"`, `"editor"`}},
			pkg.Path() + ".OneofLevel": {ConstValues: []string{"1", "2"}},
		})
		input := typemap.Print(mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("OneofNamedInput").Type())))
		procs := []codegen.ProcEntry{{Path: "input", ProcType: "query", Input: typemap.Ref{ID: input}, Output: typemap.Prim{Name: "string"}}}
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeStaticContract(t, dir, mini, procs, mapper.Defs(), codegen.ZodOptions{})
		writeTestSources(t, dir, map[string]string{"validate.ts": oneofNamedScript})
		assertTypeScriptCompiles(t, dir, "schemas.ts", "trpc.ts", "validate.ts")
		runTypeScript(t, dir, "validate.ts")
	})
}

const oneofNamedScript = `import type { core } from 'zod';
import { OneofNamedInputSchema as schema, OneofRoleSchema, OneofLevelSchema } from './schemas';
import type { OneofNamedInput } from './trpc';
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends (<T>() => T extends B ? 1 : 2) ? true : false;
type Output = core.output<typeof schema>;
const exact: [
  Equal<Output['role'], 'admin' | 'editor'>,
  Equal<Output['optional'], '' | 'admin' | 'editor' | undefined>,
  Equal<Output['level'], 1 | 2>,
  Equal<Output['code'], 'x' | 'y'>,
  Equal<Output['open'], string>,
] = [true, true, true, true, true];
const valid = { role: 'admin', level: 1, code: 'x', open: 'unlisted' } as const;
// Parsed values remain valid procedure inputs.
const parsed: OneofNamedInput = schema.parse(valid);
void [exact, parsed];
schema.parse({ ...valid, optional: '' });
schema.parse({ ...valid, optional: 'editor' });
OneofRoleSchema.parse('unlisted');
OneofLevelSchema.parse(100);
for (const [invalid, path] of [[{ role: 'viewer' }, 'role'], [{ optional: 'viewer' }, 'optional'], [{ level: 3 }, 'level'], [{ level: 128 }, 'level'], [{ code: 'z' }, 'code']] as const) {
  const result = schema.safeParse({ ...valid, ...invalid });
  if (result.success || !result.error.issues.some(issue => issue.code === 'invalid_value' && issue.path.join('.') === path)) throw new Error('oneof did not reject ' + JSON.stringify(invalid) + ' with invalid_value');
}
`

const decodedEnumScript = `import { DecodedEnumInputSchema, ReplacementSchema } from './schemas';
import type { DecodedEnumInput, Replacement } from './trpc';
const baseline: DecodedEnumInput = { value: '�', quoted: '"�"', float: '1', narrow: '0.1', sparse: {} };
const parsed = DecodedEnumInputSchema.parse(baseline);
const literal: string = parsed.value;
const named: Replacement = ReplacementSchema.parse('\ud800');
// Go constants do not close the underlying scalar type.
const arbitrary: typeof parsed.value = 'unknown';
void literal; void named; void arbitrary;
const valid = [
  baseline,
  {...baseline, value: '\ud800', quoted: '"\udc00"', float: '0x1p1', narrow: '0.100000001'},
  {...baseline, value: 'ok', quoted: '"ok"', float: '0x_1p0', narrow: '1.0000000596046447753906250000000000001'},
  {...baseline, sparse: {'\ud800': 1}},
  {...baseline, optional: 'null'},
  {...baseline, optional: '0x1p1'},
  {...baseline, value: '😀', quoted: '"\\ud83d\\ude00"'},
  {...baseline, value: 'unknown', quoted: '"unknown"', sparse: {'unknown': 1}},
  {...baseline, float: '1_0', narrow: '1.000000059604644775390625'},
];
const results = valid.map(input => {
  const output = DecodedEnumInputSchema.parse(input);
  return { input, output };
});
for (const input of [
  {...baseline, quoted: 'unknown'},
  {...baseline, float: '1x'},
  {...baseline, float: '1e999'},
  {...baseline, narrow: '3.5e38'},
  {...baseline, sparse: {'unknown': 128}},
  {...baseline, optional: '0'},
]) { if (DecodedEnumInputSchema.safeParse(input).success) throw new Error('underlying scalar constraint lost: ' + JSON.stringify(input)); }
console.log(JSON.stringify(results));
`

// Integer-key maps must work in a module without fixed arrays. All other
// regression cases also run in the combined corpus.
func TestZodIntegerMapObjectContract(t *testing.T) {
	testZodValidationCases(t, validationcontract.MapDecodingCases, mapObjectAssertions)
}

// Exercise the object API beyond the contract cases. These assertions also
// ensure the key checks preserve precise public schema types.
const mapObjectAssertions = `
import type { core } from 'zod';
type MapInput = core.input<typeof schemas.MapRoundtripSchema>;
type MapOutput = core.output<typeof schemas.MapRoundtripSchema>;
type InputIsExact = Assert<Equal<MapInput, { values: Record<string, number> }>>;
type OutputIsExact = Assert<Equal<MapOutput, { values: Record<string, number> }>>;
// @ts-expect-error map values remain numeric
const invalidInput: MapInput = { values: { '1': 'wrong' } };
// @ts-expect-error map output cannot become any or unknown
const invalidOutput: MapOutput = { values: { '1': 'wrong' } };
void [invalidInput, invalidOutput];

function assertMap(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message);
}
for (const values of [{ '1': 1, '01': 2 }, { '+1': 1, '1': 2 }, { '-0': 1, '0': 2 }, { '01': 1 }]) {
  const result = schemas.MapRoundtripSchema.safeParse({ values });
  assertMap(!result.success, 'ordinary object accepted a key spelled otherwise than JavaScript writes it');
  assertMap(result.error.issues.some(issue => issue.code === 'invalid_key' && issue.path[0] === 'values'), 'a key spelled otherwise needs a key error at its map: ' + JSON.stringify(result.error.issues));
}
const distinct = schemas.MapRoundtripSchema.parse({ values: { '1': 7, '2': 2 } });
assertMap(JSON.stringify(distinct) === '{"values":{"1":7,"2":2}}', 'keys spelled as JavaScript writes them changed');
for (const values of [null, [], 'wrong', 1, { 'invalid': 1 }, { '1': 'wrong' }]) {
  assertMap(!schemas.MapRoundtripSchema.safeParse({ values }).success, 'map schema accepted a value Go rejects');
}
`

// Array padding and zero-value omission also run without integer-map schemas.
func TestZodFixedArrayContract(t *testing.T) {
	testZodValidationCases(t, slices.Concat(validationcontract.FixedArrayCases, validationcontract.ArrayZeroCases), fixedArrayContextAssertions, arrayZeroContextAssertions)
}

// The decoder's synthesized nils must be visible in schema output types, while
// the ordinary named schemas retain their independent nullability policy.
const fixedArrayContextAssertions = `
import type { core } from 'zod';
type PointerOutput = core.output<typeof schemas.FixedArrayNilPointersSchema>;
type PointerOutputExact = Assert<Equal<PointerOutput, { values: (number | null)[] }>>;
type RequiredPointerOutput = core.output<typeof schemas.FixedArrayRequiredPointersSchema>;
type RequiredPointerOutputExact = Assert<Equal<RequiredPointerOutput, { values: number[] }>>;
type RecursiveArrayOutput = core.output<typeof schemas.FixedArrayNilRecursiveSchema>;
type RecursiveElement = RecursiveArrayOutput['values'][number];
type Rows = core.output<typeof schemas.FixedArrayRowsSchema>;
type NestedRow = NonNullable<Rows['next']>['rows'][number];
type PaddedRowTags = Assert<Equal<NestedRow['tags'], string[] | null>>;
const nilRecursiveElement: RecursiveElement = { value: 0, next: null, children: null };
// @ts-expect-error contextual recursive values must retain numeric scalar types
const badRecursiveElement: RecursiveElement = { value: 'wrong', next: null, children: null };
void [nilRecursiveElement, badRecursiveElement];
function assertArray(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message);
}
const zeros = schemas.FixedArrayNilStructsSchema.parse({ values: [] });
assertArray(JSON.stringify(zeros) === '{"values":[{"pointer":null,"items":null,"lookup":null,"bytes":null},{"pointer":null,"items":null,"lookup":null,"bytes":null}]}', 'zero struct did not preserve all nil fields');
assertArray(!schemas.FixedArrayNilItemSchema.safeParse({ pointer: null, items: null, lookup: null, bytes: null }).success, 'context changed ordinary named null policy');
assertArray(schemas.FixedArrayNilItemSchema.safeParse({ pointer: 1, items: [], lookup: {}, bytes: '' }).success, 'ordinary non-null control failed');
const nested = schemas.FixedArrayNilRecursiveSchema.parse({ values: [{ next: { value: 1 } }] });
assertArray(nested.values[0]?.next?.value === 1 && nested.values[0]?.next?.children === null, 'new pointer target did not receive Go zero fields');
const rows = schemas.FixedArrayRowsSchema.parse({ rows: [], next: { rows: [{ tags: ['a'] }] } });
assertArray(rows.rows[0]?.tags === null && rows.next?.rows[1]?.tags === null, 'an alias lost its nil slice during padding');
const original = { values: [{ pointer: 1 }] };
schemas.FixedArrayNilStructsSchema.parse(original);
assertArray(JSON.stringify(original) === '{"values":[{"pointer":1}]}', 'array decoding mutated its object input');
const nilEmbedded = schemas.FixedArrayEmbeddedPointersSchema.parse({ values: [] });
assertArray(JSON.stringify(nilEmbedded) === '{"values":[{"label":""}]}', 'padding allocated a nil embedded pointer');
const allocatedEmbedded = schemas.FixedArrayEmbeddedPointersSchema.parse({ values: [{ name: 'ok' }] });
assertArray(allocatedEmbedded.values[0]?.items === null && allocatedEmbedded.values[0]?.count === 0, 'allocating an embedded parent did not initialize its siblings');
const allocatedOuter = schemas.FixedArrayNestedEmbeddedPointersSchema.parse({ values: [{ marker: 'x' }] });
assertArray(allocatedOuter.values[0]?.name === undefined && allocatedOuter.values[0]?.marker === 'x', 'allocating an outer embedded parent allocated its nested pointer');
`

func TestZodFixedArrayClientContract(t *testing.T) {
	pkg := validationContractTypes(t)
	forEachGeneration(t, func(t *testing.T, mini, static bool) {
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		copyTypeScriptAssertions(t, dir)
		if static {
			seen := map[string]bool{}
			var sourceProcs []analysis.Procedure
			for _, tc := range validationcontract.FixedArrayCases {
				if seen[tc.Type] {
					continue
				}
				seen[tc.Type] = true
				typ := pkg.types[tc.Type]
				sourceProcs = append(sourceProcs, analysis.Procedure{Path: tc.Type, Type: "query", InputType: typ, OutputType: typ})
			}
			generic := pkg.types["ArrayClientGenericInput"]
			genericBase := pkg.types["ArrayClientBox"].(*types.Named)
			pointerBox, err := types.Instantiate(nil, genericBase, []types.Type{types.NewPointer(types.Typ[types.Int])}, true)
			if err != nil {
				t.Fatal(err)
			}
			for path, typ := range map[string]types.Type{"generic": generic, "genericPointer": pointerBox, "override": pkg.types["ArrayClientOverride"], "pointerEcho": pkg.types["FixedArrayNilPointers"], "structEcho": pkg.types["FixedArrayNilStructs"], "recursiveEcho": pkg.types["FixedArrayNilRecursive"]} {
				sourceProcs = append(sourceProcs, analysis.Procedure{Path: path, Type: "query", InputType: typ, OutputType: typ})
			}
			list := types.NewSlice(pointerBox)
			sourceProcs = append(sourceProcs, analysis.Procedure{Path: "genericPointerList", Type: "query", OutputType: list})
			sourceProcs = append(sourceProcs, analysis.Procedure{Path: "treeNodes", Type: "query", OutputType: types.NewArray(pkg.types["FixedArrayTreeNode"], 2)})
			gen := codegen.Prepare(&analysis.Result{Procedures: sourceProcs}, pkg.metas, nil)
			writeStaticContract(t, dir, mini, gen.Procs, gen.Defs, codegen.ZodOptions{})
		} else {
			r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
			t.Cleanup(func() { _ = r.Close() })
			validationcontract.RegisterCases(r, validationcontract.FixedArrayCases)
			trpcgo.MustQuery(r, "pointerEcho", func(_ context.Context, input validationcontract.FixedArrayNilPointers) (validationcontract.FixedArrayNilPointers, error) {
				return input, nil
			})
			trpcgo.MustQuery(r, "structEcho", func(_ context.Context, input validationcontract.FixedArrayNilStructs) (validationcontract.FixedArrayNilStructs, error) {
				return input, nil
			})
			trpcgo.MustQuery(r, "recursiveEcho", func(_ context.Context, input validationcontract.FixedArrayNilRecursive) (validationcontract.FixedArrayNilRecursive, error) {
				return input, nil
			})
			trpcgo.MustVoidQuery(r, "genericPointerList", func(context.Context) ([]validationcontract.ArrayClientBox[*int], error) { return nil, nil })
			trpcgo.MustVoidQuery(r, "treeNodes", func(context.Context) (nodes [2]validationcontract.FixedArrayTreeNode, err error) { return nodes, nil })
			trpcgo.MustQuery(r, "generic", func(_ context.Context, input validationcontract.ArrayClientGenericInput) (validationcontract.ArrayClientGenericInput, error) {
				return input, nil
			})
			trpcgo.MustQuery(r, "genericPointer", func(_ context.Context, input validationcontract.ArrayClientBox[*int]) (validationcontract.ArrayClientBox[*int], error) {
				return input, nil
			})
			trpcgo.MustQuery(r, "override", func(_ context.Context, input validationcontract.ArrayClientOverride) (validationcontract.ArrayClientOverride, error) {
				return input, nil
			})
			if err := r.GenerateZod(filepath.Join(dir, "schemas.ts")); err != nil {
				t.Fatal(err)
			}
			if err := r.GenerateTS(filepath.Join(dir, "trpc.ts")); err != nil {
				t.Fatal(err)
			}
		}
		writeTestSources(t, dir, map[string]string{"client.ts": fixedArrayClientAssertions + fixedArrayOutputAssertions})
		assertTypeScriptCompiles(t, dir, "trpc.ts", "schemas.ts", "client.ts")
	})
}

const fixedArrayClientAssertions = `
import type {RouterInputs, RouterOutputs, FixedArrayNilItem, FixedArrayNilNode, ArrayClientOverride} from './trpc';
import * as schemas from './schemas';
import type {Assert, Equal} from './assertions';
const generic = schemas.ArrayClientGenericInputSchema.parse({pointer:{values:[]},scalar:{values:[]},embedded:{values:[]}});
type GenericKeys = Assert<Equal<keyof typeof generic, 'pointer' | 'scalar' | 'embedded'>>;
type PointerElements = Assert<Equal<typeof generic.pointer.values, (number | null)[]>>;
type ScalarElements = Assert<Equal<typeof generic.scalar.values, number[]>>;
type EmbeddedElements = Assert<Equal<typeof generic.embedded.values, (number | null)[]>>;
type PointerInputElements = Assert<Equal<RouterInputs['genericPointer']['values'], (number | null)[]>>;
type PointerOutputElements = Assert<Equal<RouterOutputs['genericPointer']['values'], (number | null)[]>>;
type GenericInputElements = Assert<Equal<RouterInputs['generic']['pointer']['values'], (number | null)[]>>;
type GenericOutputElements = Assert<Equal<RouterOutputs['generic']['scalar']['values'], number[]>>;
// @ts-expect-error synthesized nullable elements retain their numeric type
const badPointer: typeof generic.pointer = {values:['wrong']};
// @ts-expect-error scalar instantiation cannot inherit pointer nullability
const badScalar: typeof generic.scalar = {values:[null]};
void [badPointer,badScalar];
const genericInput: RouterInputs['generic'] = generic;
const genericPointer: RouterInputs['genericPointer'] = generic.pointer;
const genericList: RouterOutputs['genericPointerList'] = [generic.pointer];
const genericOutput: RouterOutputs['genericPointer'] = generic.pointer;
const override: ArrayClientOverride = {values:'explicit override'};
// @ts-expect-error explicit tstype still wins over the Go array representation
const badOverride: ArrayClientOverride = {values:[null]};
void [genericInput,genericPointer,genericOutput,override,badOverride];
const pointers: RouterInputs['FixedArrayNilPointers'] = schemas.FixedArrayNilPointersSchema.parse({values:[]});
const maps: RouterInputs['FixedArrayNilMaps'] = schemas.FixedArrayNilMapsSchema.parse({values:[]});
const slices: RouterInputs['FixedArrayNilSlices'] = schemas.FixedArrayNilSlicesSchema.parse({values:[]});
const structs: RouterInputs['FixedArrayNilStructs'] = schemas.FixedArrayNilStructsSchema.parse({values:[]});
const recursive: RouterInputs['FixedArrayNilRecursive'] = schemas.FixedArrayNilRecursiveSchema.parse({values:[]});
const aliases: RouterInputs['FixedArrayNilAliases'] = schemas.FixedArrayNilAliasesSchema.parse({values:[]});
const rows: RouterInputs['FixedArrayRows'] = schemas.FixedArrayRowsSchema.parse({rows:[],next:{rows:[]}});
// @ts-expect-error ordinary structs retain their existing null policy
const ordinary: FixedArrayNilItem = {pointer:null,items:null,lookup:null,bytes:null};
// @ts-expect-error ordinary recursive nodes retain their existing null policy
const ordinaryNode: FixedArrayNilNode = {value:0,next:null,children:null};
void [pointers,maps,slices,structs,recursive,aliases,rows,ordinary,ordinaryNode];
`

const fixedArrayOutputAssertions = `
const pointerOutput: RouterOutputs['pointerEcho'] = schemas.FixedArrayNilPointersSchema.parse({values:[]});
const structOutput: RouterOutputs['structEcho'] = schemas.FixedArrayNilStructsSchema.parse({values:[]});
const recursiveOutput: RouterOutputs['recursiveEcho'] = schemas.FixedArrayNilRecursiveSchema.parse({values:[]});
type PointerOutputExact = Assert<Equal<typeof pointerOutput, {values: (number | null)[]}>>;
type MapInputElements = Assert<Equal<RouterInputs['FixedArrayNilMaps']['values'][number], Record<string, number> | null>>;
type SliceInputElements = Assert<Equal<RouterInputs['FixedArrayNilSlices']['values'][number], number[] | null>>;
type StructPointer = Assert<Equal<typeof structOutput.values[number]['pointer'], number | null | undefined>>;
type RecursiveValue = Assert<Equal<typeof recursiveOutput.values[number]['value'], number>>;
// A recursive map keeps its own nulls at every level, as a whole output too.
const trees: RouterInputs['FixedArrayTrees'] = schemas.FixedArrayTreesSchema.parse({nodes:[{tree:{a:{b:null}}}]});
const treeNodes: RouterOutputs['treeNodes'] = trees.nodes;
type TreeValue = Assert<Equal<NonNullable<typeof treeNodes[number]['tree']>[string], typeof treeNodes[number]['tree']>>;
const forests: RouterInputs['FixedArrayForestRows'] = schemas.FixedArrayForestRowsSchema.parse({rows:[{forest:[[null]]}]});
void [pointerOutput,structOutput,recursiveOutput,trees,treeNodes,forests];
`

const arrayZeroContextAssertions = `
const omittedPointers = schemas.ArrayZeroOmitRequiredPointersSchema.parse({values:[]});
const nullable: number | null | undefined = omittedPointers.values?.[0];
const nilElement: NonNullable<typeof omittedPointers.values>[number] = null;
void nullable; void nilElement;
`

// Previously these inputs crashed before the writer could emit z.lazy. The
// contract now verifies successful TS compilation, inferred recursive types,
// and validation of nested values with both mappers and Zod variants.
func TestZodRecursiveContainerContract(t *testing.T) {
	script := `
import { RecursiveInputSchema, RecursiveMapSchema, RecursiveSliceSchema } from './schemas';
import type { RecursiveInput } from './trpc';
const input: RecursiveInput = { map: { a: { b: {} } }, slice: [[], [[]]], mutual: { a: [{ b: [] }] } };
const parsed = RecursiveInputSchema.parse(input);
const map: typeof parsed.map = { a: {} };
const slice: typeof parsed.slice = [[], [[]]];
// @ts-expect-error recursive map leaves must be maps
const wrongMap: typeof parsed.map = { a: 1 };
// @ts-expect-error recursive slice leaves must be arrays
const wrongSlice: typeof parsed.slice = [1];
for (const invalid of [
 {...input,map:{a:1}}, {...input,slice:[1]}, {...input,mutual:{a:[{b:1}]}}
]) { if (RecursiveInputSchema.safeParse(invalid).success) throw new Error('invalid recursive leaf accepted'); }
RecursiveMapSchema.parse({a:{b:{}}});
RecursiveSliceSchema.parse([[],[[]]]);
void [map,slice,wrongMap,wrongSlice];
`
	runTypeGraphContract(t, []string{"RecursiveInput", "RecursiveMap", "RecursiveSlice"}, script)
}

// Cycles through anonymous structs used to overflow the stack in both
// mappers. Types stay recursive, and validation follows Go at every depth:
// the root menu enters its elements and dive re-enters nested menus, while a
// struct field without dive never enters its collection.
func TestZodAnonymousRecursionContract(t *testing.T) {
	script := `
import { AnonymousMenuSchema, AnonymousRecursionInputSchema } from './schemas';
import type { AnonymousMenu, AnonymousRecursionInput } from './trpc';
const input: AnonymousRecursionInput = {
 menu: [{ label: 'a', children: [{ label: 'b', children: [] }] }],
 tree: { a: { size: 1, kids: { b: { size: 1, kids: {} } } } },
 chain: [{ next: [{}] }],
 list: [{ value: 1, next: [{ value: -128, next: [] }] }],
 link: { next: {} },
};
const parsed: AnonymousRecursionInput = AnonymousRecursionInputSchema.parse(input);
const menu: AnonymousMenu = AnonymousMenuSchema.parse(input.menu);
const label: string = menu[0]!.children[0]!.label;
// @ts-expect-error recursive elements keep their structure
const wrong: number = parsed.menu[0]!.children[0]!.label;
for (const invalid of [[{ label: '', children: [] }], [{ label: 'a', children: [{ label: '', children: [] }] }]]) {
 if (AnonymousMenuSchema.safeParse(invalid).success) throw new Error('menu element accepted: ' + JSON.stringify(invalid));
}
AnonymousRecursionInputSchema.parse({ ...input, menu: [{ label: '', children: [] }], tree: { a: { size: 0, kids: {} } } });
if (AnonymousRecursionInputSchema.safeParse({ ...input, list: [{ value: 1, next: [{ value: 128, next: [] }] }] }).success) throw new Error('int8 overflow accepted in a recursive list');
void [label, wrong];
`
	runTypeGraphContract(t, []string{"AnonymousMenu", "AnonymousRecursionInput"}, script)
}

func TestZodConcreteGenericContract(t *testing.T) {
	script := `
import { GenericInputSchema } from './schemas';
import type { GenericInput } from './trpc';
const input: GenericInput = { text: { value:'ok', values:['yes'], next:{value:'nested',values:[]} }, number:{value:1,values:[2]}, wide:{value:128,values:[256]}, items:[1,2] };
const parsed = GenericInputSchema.parse(input);
const text: string = parsed.text.next!.value;
const number: number = parsed.number.value;
// @ts-expect-error string generic retains its concrete type
const wrong: number = parsed.text.value;
for (const invalid of [
 {...input,text:{value:1,values:[]}}, {...input,text:{value:'ok',values:[1]}},
 {...input,text:{value:'ok',values:[],next:{value:1,values:[]}}},
 {...input,number:{value:128,values:[]}}, {...input,number:{value:1,values:[128]}},
 {...input,number:{value:0,values:[]}}, {...input,wide:{value:32768,values:[]}}, {...input,items:[0]}, {...input,items:[128]}
]) { if (GenericInputSchema.safeParse(invalid).success) throw new Error('invalid concrete generic value accepted: '+JSON.stringify(invalid)); }
void [text,number,wrong];
`
	runTypeGraphContract(t, []string{"GenericInput"}, script)
}

// The static mapper binds free uses of a type parameter to its argument.
// Reflection does not retain the parameter name in a tstype tag.
func TestZodOmittedOverrideNamesTypeParameter(t *testing.T) {
	script := `
import type { output } from 'zod';
import { PageInputSchema } from './schemas';
import type { PageInput } from './trpc';
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends (<T>() => T extends B ? 1 : 2) ? true : false;
const input: PageInput = { regions: { items: ['north'], first: { T: 'north' }, total: 1 } };
const parsed = PageInputSchema.parse(input);
const assigned: PageInput = parsed;
const items: Equal<output<typeof PageInputSchema>['regions']['items'], PageInput['regions']['items']> = true;
const first: Equal<output<typeof PageInputSchema>['regions']['first'], PageInput['regions']['first']> = true;
const pick: Equal<output<typeof PageInputSchema>['regions']['pick'], (<U>(item: U) => U) | undefined> = true;
const byKey: Equal<output<typeof PageInputSchema>['regions']['byKey'], { a?: 'a'; b?: 'b' } | undefined> = true;
const element: Equal<output<typeof PageInputSchema>['regions']['element'], string | undefined> = true;
const declared: Equal<PageInput['regions']['pick'], (<U>(item: U) => U) | undefined> = true;
if (parsed.regions.items !== input.regions.items) throw new Error('unvalidated field was not preserved');
if (PageInputSchema.safeParse({ regions: { total: 'one' } }).success) throw new Error('validated field accepted a string');
void [assigned, items, first, pick, byKey, element, declared];
`
	forEachStyle(t, func(t *testing.T, mini bool) {
		generateTypeGraphContract(t, mini, true, []string{"PageInput"}, script)
	})
}

// A tag is bound in the scope of the declaration that wrote it, whichever
// reference is mapped first. Go keeps one instance for the identical struct
// literals of ScopedItems, ScopedCounts and ScopedPlain, so their one schema
// leaves the name unknown. The argument a tag takes is written as a field of
// its type is. Reflection does not retain the parameter name in a tstype tag.
func TestZodTagArgumentsFollowTheirDeclaration(t *testing.T) {
	script := `
import type { output } from 'zod';
import { ScopedInputSchema } from './schemas';
import type { ScopedInput, Scope, ScopeItem } from './trpc';
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends (<T>() => T extends B ? 1 : 2) ? true : false;
type Parsed = output<typeof ScopedInputSchema>;
type Tag<T extends { held: { value: { tagged?: unknown } } }> = NonNullable<T['held']['value']['tagged']>;
const items: Equal<Tag<ScopedInput['items']>, ScopeItem> = true;
const counts: Equal<Tag<ScopedInput['counts']>, number> = true;
const plain: Equal<Tag<ScopedInput['plain']>, Scope> = true;
const promoted: Equal<Tag<ScopedInput>, { note: string }> = true;
const other: Equal<Tag<ScopedInput['other']>, { note: string }> = true;
type Shared = { value: { tagged?: unknown } };
const shared: Equal<Parsed['held'] | Parsed['other' | 'items' | 'counts' | 'plain']['held'], Shared> = true;
const pointer: Equal<NonNullable<NonNullable<ScopedInput['pointer']>['tagged']>, ScopeItem[]> = true;
const parsedPointer: Equal<NonNullable<NonNullable<Parsed['pointer']>['tagged']>, ScopeItem[]> = true;
// The element of the tag is the type of the field beside it.
const bytes: Equal<NonNullable<ScopedInput['bytes']['tagged']>[number], ScopedInput['bytes']['value']> = true;
const padded: Equal<NonNullable<ScopedInput['padded']['tagged']>[number], (number | null)[]> = true;
const text: Equal<NonNullable<ScopedInput['text']['tagged']>, ReadonlyArray<string>> = true;
const parsedBytes: Equal<NonNullable<Parsed['bytes']['tagged']>, NonNullable<ScopedInput['bytes']['tagged']>> = true;
const parsedPadded: Equal<NonNullable<Parsed['padded']['tagged']>, NonNullable<ScopedInput['padded']['tagged']>> = true;
const held = { value: {} };
const input: ScopedInput = {
  held, other: { held }, items: { held: { value: { tagged: { name: 'a' } } } }, counts: { held: { value: { tagged: 1 } } },
  plain: { held: { value: { tagged: { id: 1 } } } }, scope: { id: 1 }, pointer: { items: [{ name: 'a' }], tagged: [{ name: 'b' }] },
  bytes: { value: { payload: 'AQ==', check: [1, 2] } }, padded: { value: [null, 1] }, text: { value: 'AQ==' },
};
const parsed = ScopedInputSchema.parse(input);
const assigned: Pick<ScopedInput, 'scope' | 'pointer' | 'bytes' | 'padded' | 'text'> = parsed;
if (parsed.items.held.value.tagged !== input.items.held.value.tagged) throw new Error('unvalidated field was not preserved');
void [items, counts, plain, promoted, other, shared, pointer, parsedPointer, bytes, padded, text, parsedBytes, parsedPadded, assigned];
`
	forEachStyle(t, func(t *testing.T, mini bool) {
		generateTypeGraphContract(t, mini, true, []string{"ScopedInput"}, script)
	})
}

// A generic type can pass on a struct whose tag names its own parameter: to
// itself, to another generic type, or into a fixed array, where the client
// writes the instance out too. No generated file may name the parameter
// outside the declaration that has it.
func TestZodNestedTagArgumentsNameNoParameter(t *testing.T) {
	script := `
import { NestedTagInputSchema } from './schemas';
import type { NestedTagInput, ScopeItem } from './trpc';
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends (<T>() => T extends B ? 1 : 2) ? true : false;
type Loop = NonNullable<NestedTagInput['loop']['next']>;
const loop: Equal<Loop['value'], { tagged?: ScopeItem }> = true;
type Boxed = NonNullable<NestedTagInput['boxed']['next']>;
const boxed: Equal<Boxed['value'], { value: { tagged?: ScopeItem[] } }> = true;
const twice: Equal<NestedTagInput['twice']['held']['held'], { value: { tagged?: ScopeItem } }> = true;
const input: NestedTagInput = {
  loop: { value: { name: 'a' }, next: { value: { tagged: { name: 'b' } } } },
  boxed: { value: { name: 'a' }, next: { value: { value: { tagged: [{ name: 'b' }] } } } },
  twice: { held: { held: { value: { tagged: { name: 'a' } } } } },
  rows: { rows: [{ value: { tagged: 1, items: null } }, { value: null }], row: { value: { tagged: 1, items: [1] } } },
};
const parsed = NestedTagInputSchema.parse(input);
if (parsed.loop.next?.value.tagged !== input.loop.next?.value.tagged) throw new Error('unvalidated field was not preserved');
if (NestedTagInputSchema.safeParse({ ...input, loop: { value: { name: 1 } } }).success) throw new Error('validated field accepted a number');
void [loop, boxed, twice];
`
	forEachStyle(t, func(t *testing.T, mini bool) {
		generateTypeGraphContract(t, mini, true, []string{"NestedTagInput"}, script)
	})
}

func TestZodAnonymousMetadataContract(t *testing.T) {
	script := `
import { InlineInputSchema } from './schemas';
const input = { optionalName:'',details:{count:1,name:'ok',low:1,high:2},items:[{name:'ok'}],map:{one:{count:1}} };
const parsed = InlineInputSchema.parse({...input,next:input});
const name: string = parsed.next!.details.name;
// Unvalidated fields keep their TypeScript type in recursive positions too.
const secret: string | undefined = parsed.next!.details.secret;
// @ts-expect-error the field is a string, not an arbitrary value
const secretNumber: number | undefined = parsed.next!.details.secret;
if ('secret' in parsed.next!.details) throw new Error('absent recursive unvalidated field was materialized');
const opaque = { arbitrary: true };
const withSecret = InlineInputSchema.parse({ ...input, next: { ...input, details: { ...input.details, secret: opaque } } });
if ((withSecret.next!.details.secret as unknown) !== opaque) throw new Error('recursive unvalidated field was not preserved');
for (const invalid of [
 {...input,details:{...input.details,count:0}}, {...input,details:{...input.details,count:128}},
 {...input,details:{...input.details,name:'x'}}, {...input,details:{...input.details,high:0}},
 {...input,items:[{name:'x'}]}, {...input,map:{one:{count:0}}},
 {...input,next:{...input,details:{...input.details,name:'x'}}}
]) { if(InlineInputSchema.safeParse(invalid).success) throw new Error('anonymous field metadata lost: '+JSON.stringify(invalid)); }
void [name,secret];
`
	runTypeGraphContract(t, []string{"InlineInput"}, script)
}

func TestZodEnumReferencesAndSparseKeysContract(t *testing.T) {
	forEachStyle(t, func(t *testing.T, mini bool) {
		pkg := typeGraphPackage(t)
		mapper := typemap.NewMapper(map[string]typemap.TypeMeta{
			pkg.Path() + ".State":    {ConstValues: []string{`"ready"`, `"done"`}},
			pkg.Path() + ".Level":    {ConstValues: []string{"1", "2"}},
			pkg.Path() + ".Fraction": {ConstValues: []string{"0.1", "0.5"}},
			pkg.Path() + ".Ratio":    {ConstValues: []string{"0.125", "1"}},
		})
		input := typemap.Print(mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("EnumInput").Type())))
		procs := []codegen.ProcEntry{{Path: "enum", ProcType: "query", Input: typemap.Ref{ID: input}, Output: typemap.Prim{Name: "string"}}}
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeStaticContract(t, dir, mini, procs, mapper.Defs(), codegen.ZodOptions{})
		script := `
import { EnumInputSchema } from './schemas';
import type { EnumInput } from './trpc';
const input: EnumInput = {state:'ready',sparse:{ready:1},numeric:{1:'ok'}};
EnumInputSchema.parse(input);
EnumInputSchema.parse({state:'done',sparse:{},numeric:{}});
for (const fraction of ['0.1', '0.10000000001', '0x1p-1']) {
 const wire = {...input, fraction, ratio:'0x1p0'};
 const parsed = EnumInputSchema.parse(wire);
 if (parsed.fraction !== fraction || parsed.ratio !== wire.ratio) throw new Error('quoted enum lost its wire value');
}
const open: EnumInput = {state:'unknown',sparse:{other:1},numeric:{3:'ok'}};
for (const value of [
 open, {...input,state:'unknown'}, {...input,sparse:{unknown:1}},
 {...input,numeric:{3:'ok'}}, {...input,fraction:'0.2'}, {...input,ratio:'0x1p1'}
]) { EnumInputSchema.parse(value); }
for (const value of [
 {...input,sparse:{ready:128}}, {...input,sparse:{other:-129}},
 {...input,fraction:'1x'}, {...input,ratio:'1e999'}
]) { if(EnumInputSchema.safeParse(value).success) throw new Error('underlying scalar constraint lost: '+JSON.stringify(value)); }
void open;
`
		writeTestSources(t, dir, map[string]string{"validate.ts": script})
		assertTypeScriptCompiles(t, dir, "trpc.ts", "schemas.ts", "validate.ts")
		runTypeScript(t, dir, "validate.ts")
	})
}

// A named constant type's raw JSON check follows its Go kind: a boolean
// constant type accepts JSON booleans, and an int8 one keeps its bounds.
func TestZodNamedConstantWireKinds(t *testing.T) {
	forEachStyle(t, func(t *testing.T, mini bool) {
		pkg := typeGraphPackage(t)
		mapper := typemap.NewMapper(map[string]typemap.TypeMeta{
			pkg.Path() + ".Flag":  {ConstValues: []string{"true", "false"}},
			pkg.Path() + ".Level": {ConstValues: []string{"1", "2"}},
		})
		input := typemap.Print(mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("FlagInput").Type())))
		procs := []codegen.ProcEntry{{Path: "flag", ProcType: "query", Input: typemap.Ref{ID: input}, Output: typemap.Prim{Name: "string"}}}
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeStaticContract(t, dir, mini, procs, mapper.Defs(), codegen.ZodOptions{})
		script := `
import { FlagInputSchema, FlagSchema } from './schemas';
for (const raw of ['{"flag":true,"level":1}', '{"flag":false,"level":-128}']) {
 if (!FlagInputSchema.safeParse(JSON.parse(raw)).success) throw new Error('named boolean rejected: ' + raw);
}
if (!FlagSchema.safeParse(true).success) throw new Error('named boolean schema rejected true');
for (const raw of ['{"flag":1,"level":1}', '{"flag":"true","level":1}', '{"flag":null,"level":128}', '{"flag":true,"level":1.5}', 'null']) {
 if (raw === 'null' ? FlagSchema.safeParse(1).success : FlagInputSchema.safeParse(JSON.parse(raw)).success) throw new Error('wrong wire kind accepted: ' + raw);
}
`
		writeTestSources(t, dir, map[string]string{"validate.ts": script})
		assertTypeScriptCompiles(t, dir, "trpc.ts", "schemas.ts", "validate.ts")
		runTypeScript(t, dir, "validate.ts")
	})
}

func TestZodGenericProcedureInputIdentity(t *testing.T) {
	forEachStyle(t, func(t *testing.T, mini bool) {
		pkg := typeGraphPackage(t)
		mapper := typemap.NewMapper(nil)
		var procs []codegen.ProcEntry
		for _, name := range []string{"NarrowInput", "WideInput"} {
			typ := pkg.Scope().Lookup(name).Type()
			procs = append(procs, codegen.ProcEntry{Path: name, ProcType: "query", Input: mapper.Tree(typ), Output: typemap.Prim{Name: "string"}})
		}
		for i := range procs {
			procs[i].Input = mapper.Resolve(procs[i].Input)
		}
		if typemap.Print(procs[0].Input) != typemap.Print(procs[1].Input) || typemap.PrintZod(procs[0].Input) == typemap.PrintZod(procs[1].Input) {
			t.Fatalf("Go identity must survive TypeScript erasure: %#v", procs)
		}
		var out bytes.Buffer
		if err := codegen.WriteZodSchemas(&out, procs, mapper.Defs(), zodStyle(mini), codegen.ZodOptions{}); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		script := "import {" + typemap.PrintZod(procs[0].Input) + "Schema as narrow," + typemap.PrintZod(procs[1].Input) + "Schema as wide} from './schemas';\n" + `
const input = {value:128,values:[256],next:{value:512,values:[]}};
wide.parse(input);
if(narrow.safeParse(input).success) throw new Error('narrow numeric generic selected wide schema');
if(wide.safeParse({...input,value:32768}).success) throw new Error('wide generic ignored int16 bounds');
`
		for name, data := range map[string][]byte{"schemas.ts": out.Bytes(), "validate.ts": []byte(script)} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		assertTypeScriptCompiles(t, dir, "schemas.ts", "validate.ts")
		runTypeScript(t, dir, "validate.ts")
	})
}

func TestZodGenericInheritanceIdentity(t *testing.T) {
	script := `
import {GenericExtendedInputSchema} from './schemas';
import type {GenericExtendedInput} from './trpc';
const input: GenericExtendedInput = {narrow:{value:1,label:'narrow'},wide:{value:128,label:'wide'}};
GenericExtendedInputSchema.parse(input);
for(const invalid of [{...input,narrow:{value:128,label:'bad'}},{...input,wide:{value:32768,label:'bad'}}]) {
 if(GenericExtendedInputSchema.safeParse(invalid).success) throw new Error('generic inheritance lost concrete Go kind');
}
`
	runTypeGraphContract(t, []string{"GenericExtendedInput"}, script)
}

// An omitted field keeps the same inherited types in the schema's output
// as it has in the generated client.
func TestZodOmittedInheritanceKeepsPublicTypes(t *testing.T) {
	script := `
import type { output } from 'zod';
import { OmittedInheritanceInputSchema } from './schemas';
import type { OmittedInheritanceInput } from './trpc';
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends (<T>() => T extends B ? 1 : 2) ? true : false;
const input: OmittedInheritanceInput = {
 concrete: { value: 1, label: 'a' },
 renamed: { value: true },
 slice: { value: ['a'] },
 map: { value: { a: 1 } },
 nested: { value: [{ a: true }], label: true },
 partial: { label: 'a' },
 both: { value: 1, byKey: { a: [1] } },
 ambiguous: { label: 'a' },
 checked: 1,
};
const parsed = OmittedInheritanceInputSchema.parse(input);
const assigned: OmittedInheritanceInput = parsed;
const same: Equal<output<typeof OmittedInheritanceInputSchema>, OmittedInheritanceInput> = true;
const element: string = parsed.slice!.value[0]!;
const entry: boolean = parsed.nested!.value[0]!.a!;
// @ts-expect-error the slice binds the base's parameter to an array
const scalar: string = parsed.slice!.value;
// @ts-expect-error ambiguous embedded fields are excluded
const dropped: unknown = parsed.ambiguous!.value;
for (const key of ['concrete', 'renamed', 'slice', 'map', 'nested', 'partial', 'both', 'ambiguous'] as const) {
 if (parsed[key] !== input[key]) throw new Error('unvalidated field was not preserved: ' + key);
}
if (OmittedInheritanceInputSchema.safeParse({ ...input, checked: 0 }).success) throw new Error('validated field lost its rule');
void [assigned, same, element, entry, scalar, dropped];
`
	runTypeGraphContract(t, []string{"OmittedInheritanceInput"}, script)
}

func TestZodOmittedSpecializationsMatchClient(t *testing.T) {
	script := `
import { OmittedPacketInputSchema } from './schemas';
import type { OmittedPacketInput } from './trpc';
const data = { payload: 'AA==', check: [1, 2] };
const padded = { payload: null, check: [0, 0] };
const input: OmittedPacketInput = {
 container: { data },
 data: { ...data, next: data },
 numbers: { payload: [1], check: [] },
 link: { data, next: { data } },
 batch: [{ data: padded }],
 rows: [{ data: padded, next: { data } }],
 checked: 1,
};
const parsed = OmittedPacketInputSchema.parse(input);
const assigned: OmittedPacketInput = parsed;
const direct: string = parsed.data!.next!.payload;
const contained: string = parsed.container.data!.payload;
const numbers: number[] = parsed.numbers!.payload;
const nested: string = parsed.link!.next!.data.payload;
const batch: typeof parsed.batch = input.batch;
const rows: typeof parsed.rows = input.rows;
// @ts-expect-error a byte slice is a base64 string, even under a recursive reference
const wrong: number[] = parsed.rows[0]!.next!.data!.payload;
if (parsed.data !== input.data || parsed.batch !== input.batch) throw new Error('omitted data was transformed');
if (!OmittedPacketInputSchema.safeParse({ ...input, data: false }).success) throw new Error('omitted data was validated');
if (OmittedPacketInputSchema.safeParse({ ...input, checked: 0 }).success) throw new Error('checked field lost its rule');
void [assigned, direct, contained, numbers, nested, batch, rows, wrong];
`
	runTypeGraphContract(t, []string{"OmittedPacketInput"}, script)
}

func TestZodExplicitRequiredOverridesOmission(t *testing.T) {
	script := `
import {RequiredOmitInputSchema} from './schemas';
import type {RequiredOmitInput} from './trpc';
const input: RequiredOmitInput = {text:'',pointer:'ok@example.com',map:{},details:{value:''}};
const parsed = RequiredOmitInputSchema.parse({...input,next:input});
const text: string = parsed.text;
const nestedText: string = parsed.next!.text;
const inlineText: string = parsed.next!.details.value;
// @ts-expect-error explicit required fields remain mandatory in TypeScript
const missing: RequiredOmitInput = {pointer:'ok@example.com',map:{},details:{value:''}};
for (const key of ['text','pointer','map']) {
 const invalid: Record<string,unknown> = {...input}; delete invalid[key];
 if(RequiredOmitInputSchema.safeParse(invalid).success) throw new Error('tstype required lost to omission: '+key);
}
for(const invalid of [{...input,details:{}},{...input,pointer:''},{...input,text:'x'},{...input,next:{pointer:'ok@example.com',map:{},details:{value:''}}}]) {
 if(RequiredOmitInputSchema.safeParse(invalid).success) throw new Error('explicit required or supplied-value validation lost');
}
void [text,nestedText,inlineText,missing];
`
	runTypeGraphContract(t, []string{"RequiredOmitInput"}, script)
}

// The two Go instances share GenericInlineNode<number> in TypeScript. Their
// anonymous recursive fields must still select their own lazy schema and
// retain their distinct integer bounds at every depth.
func TestZodGenericAnonymousRecursionIdentity(t *testing.T) {
	script := `
import {GenericInlineRecursiveInputSchema} from './schemas';
import type {GenericInlineRecursiveInput} from './trpc';
const input: GenericInlineRecursiveInput = {
 narrow:{value:127,inline:{next:{value:-128,inline:{next:{value:0,inline:{}}}}},children:[{next:{value:-128,inline:{}}}],byName:{one:{next:{value:127,inline:{}}}}},
 wide:{value:32767,inline:{next:{value:-32768,inline:{next:{value:128,inline:{}}}}},children:[{next:{value:32767,inline:{}}}],byName:{one:{next:{value:-32768,inline:{}}}}},
};
const parsed = GenericInlineRecursiveInputSchema.parse(input);
const narrowValue: number = parsed.narrow.inline.next!.inline.next!.value;
const wideValue: number = parsed.wide.inline.next!.inline.next!.value;
const childValue: number = parsed.narrow.children![0]!.next!.value;
const mapValue: number = parsed.wide.byName!.one!.next!.value;
// @ts-expect-error recursive generic values retain their number type
const wrong: string = parsed.wide.inline.next!.value;
for (const invalid of [
 {...input,narrow:{value:128,inline:{}}},
 {...input,wide:{value:32768,inline:{}}},
 {...input,narrow:{value:1,inline:{next:{value:128,inline:{}}}}},
 {...input,narrow:{value:1,inline:{next:{value:1,inline:{next:{value:-129,inline:{}}}}}}},
 {...input,wide:{value:1,inline:{next:{value:32768,inline:{}}}}},
 {...input,wide:{value:1,inline:{next:{value:1,inline:{next:{value:-32769,inline:{}}}}}}},
 {...input,wide:{value:1,inline:{next:{value:'invalid',inline:{}}}}},
 {...input,narrow:{value:1,inline:{},children:[{next:{value:128,inline:{}}}]}},
 {...input,wide:{value:1,inline:{},children:[{next:{value:32768,inline:{}}}]}},
 {...input,narrow:{value:1,inline:{},byName:{one:{next:{value:-129,inline:{}}}}}},
 {...input,wide:{value:1,inline:{},byName:{one:{next:{value:-32769,inline:{}}}}}},
]) {
 if (GenericInlineRecursiveInputSchema.safeParse(invalid).success) {
  throw new Error('anonymous recursive generic lost its concrete Go type: '+JSON.stringify(invalid));
 }
}
void [narrowValue,wideValue,childValue,mapValue,wrong];
`
	runTypeGraphContract(t, []string{"GenericInlineRecursiveInput"}, script)
}

func TestZodValidationDiagnosticsAgreeAcrossMappers(t *testing.T) {
	forEachStyle(t, func(t *testing.T, mini bool) {
		pkg := typeGraphPackage(t)
		mapper := typemap.NewMapper(nil)
		input := typemap.Print(mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("DiagnosticInput").Type())))
		var static bytes.Buffer
		if err := codegen.WriteZodSchemas(&static, []codegen.ProcEntry{{Input: typemap.Ref{ID: input}}}, mapper.Defs(), zodStyle(mini), codegen.ZodOptions{}); err != nil {
			t.Fatal(err)
		}
		r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
		t.Cleanup(func() { _ = r.Close() })
		trpcgo.MustQuery(r, "diagnostic", func(context.Context, typegraph.DiagnosticInput) (string, error) { return "", nil })
		path := filepath.Join(t.TempDir(), "schemas.ts")
		if err := r.GenerateZod(path); err != nil {
			t.Fatal(err)
		}
		reflection, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(reflection) != static.String() {
			t.Fatalf("mapper diagnostics differ\nreflection:\n%s\nstatic:\n%s", reflection, static.String())
		}
		output := static.String()
		if strings.Count(output, "invalid zod params: email") != 1 {
			t.Fatalf("email on int must have one invalid-kind diagnostic; valid map keys and nested values must not be flagged:\n%s", output)
		}
		for _, name := range []string{"validMap:", "nestedMaps:"} {
			found := false
			for line := range strings.SplitSeq(output, "\n") {
				if strings.Contains(line, name) {
					found = true
					if strings.Contains(line, "invalid zod params") {
						t.Fatalf("valid typed map scope gained a false diagnostic: %s", line)
					}
				}
			}
			if !found {
				t.Fatalf("missing field %s:\n%s", name, output)
			}
		}
		// The typed map scopes still validate their keys and values.
		checkGeneratedZodFile(t, r.GenerateZod, `
import { DiagnosticInputSchema as schema } from './schemas';
const valid = { invalid: 1, validMap: { 'a@b.co': 1 }, nestedMaps: [{ 'a@b.co': 1 }] };
schema.parse(valid);
for (const invalid of [{ ...valid, validMap: { bad: 1 } }, { ...valid, validMap: { 'a@b.co': 0 } }, { ...valid, nestedMaps: [{ bad: 1 }] }]) {
  if (schema.safeParse(invalid).success) throw new Error('map scope lost validation: ' + JSON.stringify(invalid));
}
`)
	})
}
