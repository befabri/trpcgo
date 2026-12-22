package trpcgo_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/internal/typetest"
	"github.com/befabri/trpcgo/testdata/fieldcomposition"
	amodels "github.com/befabri/trpcgo/testdata/namecollision/a/models"
	bmodels "github.com/befabri/trpcgo/testdata/namecollision/b/models"
	"github.com/befabri/trpcgo/testdata/ssecompat"
	"github.com/befabri/trpcgo/testdata/typecontracts"
	"github.com/befabri/trpcgo/testdata/typegraph"
	"github.com/befabri/trpcgo/testdata/validationconfig"
	"github.com/befabri/trpcgo/testdata/validationcontract"
)

type GenPage[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
	Page  int `json:"page"`
}

type GenPair[A any, B any] struct {
	First  A `json:"first"`
	Second B `json:"second"`
}

type GenAlpha struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type GenBeta struct {
	ID    string `json:"id"`
	Score int    `json:"score"`
}

type GenGamma struct {
	ID   string `json:"id"`
	Flag bool   `json:"flag"`
}

type WithRawJSON struct {
	Data json.RawMessage `json:"data"`
	Name string          `json:"name"`
}

type WithAnyField struct {
	Payload any    `json:"payload"`
	Label   string `json:"label"`
}

type WithFixedArray struct {
	Coords [3]float64 `json:"coords"`
	Tags   [2]string  `json:"tags"`
}

type WithIntKeyMap struct {
	Lookup map[int]string `json:"lookup"`
}

type WithDoublePtr struct {
	Value **string `json:"value"`
}

type WithBytes struct {
	Photo []byte `json:"photo"`
	Name  string `json:"name"`
}

type CgAddress struct {
	Street string `json:"street"`
	City   string `json:"city"`
}

type WithNested struct {
	Name    string    `json:"name"`
	Address CgAddress `json:"address"`
}

type TreeNode struct {
	Label    string     `json:"label"`
	Children []TreeNode `json:"children"`
}

type WithTSSkip struct {
	Visible string `json:"visible"`
	Hidden  string `json:"hidden" tstype:"-"`
}

type WithTSOverride struct {
	Raw  string `json:"raw" tstype:"Record<string, unknown>"`
	Name string `json:"name"`
}

type WithReadonly struct {
	ID   string `json:"id" tstype:",readonly"`
	Name string `json:"name"`
}

type WithRequired struct {
	Avatar *string `json:"avatar" tstype:",required"`
	Bio    *string `json:"bio"`
}

type WithJSONSkip struct {
	Public string `json:"public"`
	Secret string `json:"-"`
}

type PtrBase struct {
	ID        string `json:"id"`
	CreatedAt string `json:"createdAt"`
}

type WithPtrEmbed struct {
	*PtrBase
	Name string `json:"name"`
}

type WithUnexported struct {
	Public  string `json:"public"`
	private string //lint:ignore U1000 intentionally unexported for test
}

type AllNumerics struct {
	I   int     `json:"i"`
	I8  int8    `json:"i8"`
	I16 int16   `json:"i16"`
	I32 int32   `json:"i32"`
	I64 int64   `json:"i64"`
	U   uint    `json:"u"`
	U8  uint8   `json:"u8"`
	U16 uint16  `json:"u16"`
	U32 uint32  `json:"u32"`
	U64 uint64  `json:"u64"`
	F32 float32 `json:"f32"`
	F64 float64 `json:"f64"`
}

type WithBool struct {
	Active  bool  `json:"active"`
	Deleted *bool `json:"deleted"`
}

type CgInner struct {
	Value string `json:"value"`
}

type CgMiddle struct {
	Inner CgInner `json:"inner"`
	Count int     `json:"count"`
}

type CgOuter struct {
	Middle CgMiddle `json:"middle"`
	Name   string   `json:"name"`
}

type NestedMapConfig struct {
	Settings map[string]map[string]int `json:"settings"`
}

type KeyboardKey struct {
	Key string `json:"key"`
}

type Keyboard struct {
	Keys [][]KeyboardKey `json:"keys"`
}

type Endpoint struct {
	URL    string `json:"url"`
	Method string `json:"method"`
}

type APIConfig struct {
	Endpoints map[string]Endpoint `json:"endpoints"`
}

type BatchResult struct {
	Results []map[string]int `json:"results"`
}

type GroupedTags struct {
	Groups map[string][]string `json:"groups"`
}

type WithOmitzero struct {
	Name      string `json:"name"`
	CreatedAt string `json:"created_at,omitzero"`
}

type MultiOptional struct {
	Required    string  `json:"required"`
	OmitEmpty   string  `json:"omitEmpty,omitempty"`
	OmitZero    string  `json:"omitZero,omitzero"`
	Pointer     *string `json:"pointer"`
	PtrOmit     *string `json:"ptrOmit,omitempty"`
	PtrRequired *string `json:"ptrRequired" tstype:",required"`
}

type DeeplyNestedMap struct {
	Data map[string]map[string][]int `json:"data"`
}

type Timestamps struct {
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type Metadata struct {
	Version int    `json:"version"`
	Source  string `json:"source"`
}

type FullEntity struct {
	Timestamps
	Metadata
	Name string `json:"name"`
}

type NoJSONTags struct {
	PublicName  string
	PublicCount int
	privateVal  string //lint:ignore U1000 intentionally unexported for test
}

type OptionalVariants struct {
	Always    string  `json:"always"`
	OmitE     string  `json:"omitE,omitempty"`
	OmitZ     string  `json:"omitZ,omitzero"`
	Ptr       *string `json:"ptr"`
	PtrOmitE  *string `json:"ptrOmitE,omitempty"`
	ForcedReq *string `json:"forcedReq" tstype:",required"`
}

type ExBase struct {
	ID string `json:"id"`
}

type ExUser struct {
	ExBase `tstype:",extends"`
	Name   string `json:"name"`
}

type ExWithPtrExtends struct {
	*ExBase `tstype:",extends"`
	Name    string `json:"name"`
}

type ExWithPtrReqExtends struct {
	*ExBase `tstype:",extends,required"`
	Name    string `json:"name"`
}

type ExAuditFields struct {
	CreatedBy string `json:"createdBy"`
	UpdatedBy string `json:"updatedBy"`
}

type ExMultiExtends struct {
	ExBase        `tstype:",extends"`
	ExAuditFields `tstype:",extends"`
	Title         string `json:"title"`
}

type WithTSDoc struct {
	Host string `json:"host" ts_doc:"The hostname to connect to"`
	Port int    `json:"port" ts_doc:"Port number (1-65535)"`
	Name string `json:"name"`
}

type WithJSONNumber struct {
	Value json.Number `json:"value"`
	Name  string      `json:"name"`
}

type ZodLoginInput struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required,min=8,max=128"`
}

type ZodCreateItemInput struct {
	Name  string   `json:"name" validate:"required,min=1,max=100"`
	Tags  []string `json:"tags" validate:"max=10,dive,min=1,max=50"`
	Count int      `json:"count" validate:"gte=0,lte=1000"`
}

type ZodOptionalInput struct {
	Query  string `json:"query,omitempty"`
	Limit  *int   `json:"limit"`
	Offset int    `json:"offset"`
}

type ZodBase struct {
	ID string `json:"id" validate:"required"`
}

type ZodDerived struct {
	ZodBase `tstype:",extends"`
	Name    string `json:"name" validate:"required,min=1"`
}

type ZodMultiBase struct {
	ZodBase       `tstype:",extends"`
	ExAuditFields `tstype:",extends"`
	Title         string `json:"title" validate:"required"`
}

type ZodPtrExtends struct {
	*ZodBase `tstype:",extends"`
	Label    string `json:"label"`
}

type ZodCyclicNode struct {
	ZodBase  `tstype:",extends"`
	Children []ZodCyclicNode `json:"children"`
}

type ZodUnsupportedInput struct {
	MinVal float64 `json:"minVal" validate:"required,gte=0"`
	MaxVal float64 `json:"maxVal" validate:"required,gte=0,gtefield=MinVal"`
	Label  string  `json:"label" validate:"required,custom_check"`
}

type ZodCrossFieldInput struct {
	MinVal   int32 `json:"min_val" validate:"min=1"`
	MaxVal   int32 `json:"max_val" validate:"min=1,gtefield=MinVal"`
	StartVal int32 `json:"start_val" validate:"min=1"`
	EndVal   int32 `json:"end_val" validate:"min=1,gtefield=StartVal"`
}

type ZodCrossFieldAllOps struct {
	A int32 `json:"a"`
	B int32 `json:"b" validate:"gtefield=A"`
	C int32 `json:"c" validate:"ltefield=A"`
	D int32 `json:"d" validate:"gtfield=A"`
	E int32 `json:"e" validate:"ltfield=A"`
	F int32 `json:"f" validate:"eqfield=A"`
	G int32 `json:"g" validate:"nefield=A"`
}

type ZodOmitInput struct {
	ID     string `json:"id" zod_omit:"true"`
	Name   string `json:"name" validate:"required,min=1"`
	Active bool   `json:"active"`
}

type ZodOmitWithRefine struct {
	ID     int32 `json:"id" zod_omit:"true"`
	MinVal int32 `json:"min_val" validate:"min=1,gtefield=ID"`
	MaxVal int32 `json:"max_val" validate:"min=1,gtefield=MinVal"`
}

type ZodInt64Input struct {
	BigSigned   int64  `json:"bigSigned"`
	BigUnsigned uint64 `json:"bigUnsigned"`
	NormalInt   int32  `json:"normalInt"`
}

type ZodNewTagsInput struct {
	Host    string `json:"host" validate:"hostname"`
	Token   string `json:"token" validate:"base64url"`
	Hash    string `json:"hash" validate:"hexadecimal,min=64,max=64"`
	ID      string `json:"id" validate:"ulid"`
	Mac     string `json:"mac" validate:"mac"`
	Subnet  string `json:"subnet" validate:"cidrv4"`
	Code    string `json:"code" validate:"uppercase"`
	Website string `json:"website" validate:"startswith=https://,min=10"`
	File    string `json:"file" validate:"endswith=.json"`
	Path    string `json:"path" validate:"contains=/api/"`
}

type DriftPrivateUser struct {
	ID          string `json:"id"`
	SecretToken string `json:"secretToken"`
}

type DriftPublicUser struct {
	ID string `json:"id"`
}

// declarations.
func TestTypeTreesHoldTheTypesReflectionRenders(t *testing.T) {
	routers := map[string]func() *trpcgo.Router{
		"typecontracts": func() *trpcgo.Router { return typecontracts.NewRouter() },
		"ssecompat":     ssecompat.Router,
		"typegraph": func() *trpcgo.Router {
			r := trpcgo.NewRouter()
			typegraph.Register(r, typegraph.Names()...)
			return r
		},
		"validationcontract": func() *trpcgo.Router {
			r := trpcgo.NewRouter()
			validationcontract.RegisterCases(r, validationcontract.Cases())
			return r
		},
		"validationconfig": func() *trpcgo.Router {
			r := trpcgo.NewRouter()
			validationconfig.Register(r)
			return r
		},
	}
	var corpus typetest.Corpus
	for name, router := range routers {
		r := router()
		procs, defs := r.GeneratedTypes()
		corpus.Check(t, name, procs, defs)
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}
	corpus.Finish(t)
}

// The two generators expose the same concrete schema names even though
// only the static mapper can also emit generic TypeScript declarations.
func TestGenericSchemaNamesMatchReflection(t *testing.T) {
	names := typegraph.Names()
	pkg := typeGraphPackage(t)
	mapper := typemap.NewMapper(nil)
	for _, name := range names {
		mapper.Tree(pkg.Scope().Lookup(name).Type())
	}
	static := make(map[string]string)
	for _, def := range mapper.Defs() {
		for _, instance := range def.Specializations {
			static[instance.ID] = instance.Name
		}
	}

	r := trpcgo.NewRouter()
	t.Cleanup(func() { _ = r.Close() })
	typegraph.Register(r, names...)
	_, defs := r.GeneratedTypes()
	reflected := make(map[string]string)
	for _, def := range defs {
		if strings.Contains(def.ID, "[") {
			reflected[def.ID] = def.Name
		}
	}
	if len(static) == 0 || !maps.Equal(static, reflected) {
		t.Errorf("generic declarations differ:\nstatic %v\nreflection %v", static, reflected)
	}
}

// TestGeneratedClientContracts checks actual tRPC calls and Zod inference with
// positive and negative assertions instead of a snapshot, so a formatting
// change passes and a weakened type fails.
func TestGeneratedClientContracts(t *testing.T) {
	t.Parallel()
	fixture := filepath.Join("testdata", "typecontracts")
	for _, static := range []bool{false, true} {
		t.Run(mapperName(static), func(t *testing.T) {
			dir := t.TempDir()
			symlinkNodeModules(t, dir)
			for _, name := range []string{"assertions.ts", "client.ts", "schemas.contract.ts"} {
				data, err := os.ReadFile(filepath.Join(fixture, name))
				if err != nil {
					t.Fatal(err)
				}
				writeTestSources(t, dir, map[string]string{name: string(data)})
			}
			if static {
				result, err := analysis.Analyze([]string{"."}, fixture, analysis.Options{})
				if err != nil {
					t.Fatal(err)
				}
				gen := codegen.Prepare(result, result.TypeMetas, nil)
				var router, standard, mini bytes.Buffer
				if err := codegen.WriteAppRouter(&router, gen.Procs, gen.Defs); err != nil {
					t.Fatal(err)
				}
				if err := codegen.WriteZodSchemas(&standard, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
					t.Fatal(err)
				}
				if err := codegen.WriteZodSchemas(&mini, gen.Procs, gen.Defs, typemap.ZodMini, codegen.ZodOptions{}); err != nil {
					t.Fatal(err)
				}
				writeTestSources(t, dir, map[string]string{"trpc.ts": router.String(), "schemas.ts": standard.String(), "schemas-mini.ts": mini.String()})
			} else {
				for _, mini := range []bool{false, true} {
					r := typecontracts.NewRouter(trpcgo.WithZodMini(mini))
					t.Cleanup(func() { _ = r.Close() })
					name := "schemas.ts"
					if mini {
						name = "schemas-mini.ts"
					} else if err := r.GenerateTS(filepath.Join(dir, "trpc.ts")); err != nil {
						t.Fatal(err)
					}
					if err := r.GenerateZod(filepath.Join(dir, name)); err != nil {
						t.Fatal(err)
					}
				}
			}
			// The value Go sends, for the contracts to hold the generic
			// instances to, and to parse with both schema modules.
			sent, err := json.Marshal(typecontracts.WireValue())
			if err != nil {
				t.Fatal(err)
			}
			writeTestSources(t, dir, map[string]string{
				"wire.ts": "export const goWire = " + string(sent) + ";\n",
				"wire.run.ts": `import { WireSchema } from './schemas';
import { WireSchema as WireMini } from './schemas-mini';
import { goWire } from './wire';
for (const schema of [WireSchema, WireMini]) {
  if (JSON.stringify(schema.parse(goWire)) !== JSON.stringify(goWire)) throw new Error('the schema changed what Go sent');
}
`,
			})
			// Procedures and fields write arrays of anonymous structs
			// inline, even when an alias names the element.
			router, err := os.ReadFile(filepath.Join(dir, "trpc.ts"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				"modes: { mode: 'a' | 'b' }[];", "modes: $Query<void, { mode: 'a' | 'b' }[]>;",
				"rows: { tags: string[] | null }[];", "rows: $Query<void, { tags: string[] | null }[]>;",
			} {
				if !strings.Contains(string(router), want) {
					t.Errorf("trpc.ts lacks %s", want)
				}
			}
			if static {
				// An instance keeps its generic name where TypeScript
				// instantiates the declaration to Go's type.
				for _, want := range []string{
					"numbers: Payload<number>;", "plain: PayloadAlias<number>;", "text: Quoted<string>;", "value: Holder<Item>;",
					"alias: { data: string; check: number[] };",
				} {
					if !strings.Contains(string(router), want) {
						t.Errorf("trpc.ts lacks %s", want)
					}
				}
			}
			assertTypeScriptCompiles(t, dir, "client.ts", "schemas.contract.ts", "wire.run.ts")
			runTypeScript(t, dir, "wire.run.ts")
		})
	}
}

// A fixed array may need the body of an alias, with its Go zero values,
// in place of the alias name. The tags in that body still refer to the
// alias's type parameters. Only the static mapper sees those parameters.
func TestFixedArrayAliasOverrides(t *testing.T) {
	dir := t.TempDir()
	symlinkNodeModules(t, dir)
	copyTypeScriptAssertions(t, dir)
	writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type Item struct { Tags []string }
type Author struct { Name string }
type Wrapper[T any] = struct {
    Items []T
    Data any ` + "`" + `tstype:"Array<T>"` + "`" + `
    Pick any ` + "`" + `tstype:"<Item>(v: T) => Item"` + "`" + `
    Meta []struct { Label any ` + "`" + `tstype:"{ T: T; pick<T>(v: T): T }"` + "`" + ` }
}
type Note[U any] = struct {
    By any ` + "`" + `json:"by,omitempty" zod_omit:"true" tstype:"ReadonlyArray<U>"` + "`" + `
}
type AuthorNote = Note[Author]
type Saved = AuthorNote
type Wrapped = Wrapper[Item]
type MappedFlags[T any] = struct {
    Value any ` + "`" + `tstype:"{ [K in keyof T]: boolean }"` + "`" + `
}
type Choice[T any] = struct {
    Items []T
    Kind any ` + "`" + `tstype:"T extends true ? 'yes' : 'no'"` + "`" + `
}
type NumericFlags = MappedFlags[[]int]
type MappedData[T any] = struct {
    Items []T
    Value any ` + "`" + `tstype:"{ [K in (keyof (T))]: boolean }"` + "`" + `
}
type Options[T any] struct {
    Enabled any ` + "`" + `json:"enabled,omitempty" tstype:"{ [K in keyof T]: boolean }" zod_omit:"true"` + "`" + `
}
type Labels[T ~string] struct {
    Values any ` + "`" + `json:"values,omitempty" tstype:"{ [K in keyof T]: Record<T, K> }" zod_omit:"true"` + "`" + `
}
type T string
type Outer[U any] = Wrapper[struct{ X any ` + "`" + `tstype:"U"` + "`" + ` }]
type Input struct {
    Rows [2]Wrapper[Item]
    Note Note[Author]
    Saved Saved
    Ptr *Saved
    Wrapped [2]Wrapped
    Nested [2]Outer[Item]
    Flags [2]NumericFlags
    Direct [2]MappedFlags[[]int]
    Expanded [2]MappedData[[]int]
    Options Options[[]int]
    Labels Labels[string]
    Named Labels[T]
    Choices [2]Choice[bool]
    Choice Choice[bool]
}
`})
	pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
	mapper := typemap.NewMapper(map[string]typemap.TypeMeta{
		"example.com/fixture.Wrapper":      {IsAlias: true},
		"example.com/fixture.Note":         {IsAlias: true},
		"example.com/fixture.AuthorNote":   {IsAlias: true},
		"example.com/fixture.Saved":        {IsAlias: true},
		"example.com/fixture.Wrapped":      {IsAlias: true},
		"example.com/fixture.Outer":        {IsAlias: true},
		"example.com/fixture.MappedFlags":  {IsAlias: true},
		"example.com/fixture.NumericFlags": {IsAlias: true},
		"example.com/fixture.MappedData":   {IsAlias: true},
		"example.com/fixture.Choice":       {IsAlias: true},
	})
	input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
	rows := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type().Underlying().(*types.Struct).Field(0).Type()))
	procs := []codegen.ProcEntry{
		{Path: "save", ProcType: "mutation", Input: input, Output: rows},
		{Path: "list", ProcType: "query", Input: typemap.Prim{Name: "void"}, Output: rows},
	}
	forEachStyle(t, func(t *testing.T, mini bool) {
		writeStaticContract(t, dir, mini, procs, mapper.Defs(), codegen.ZodOptions{})
		writeTestSources(t, dir, map[string]string{"check.ts": `import type { Assert, Equal } from './assertions';
import type { Item, Author, Input, RouterOutputs } from './trpc';
import { InputSchema } from './schemas';
export type Items = Assert<Equal<Input["Rows"][number]["Items"], { Tags: string[] | null }[] | null>>;
export type Data = Assert<Equal<Input["Rows"][number]["Data"], Item[]>>;
export type Wrapped = Assert<Equal<Input["Wrapped"], Input["Rows"]>>;
export type Nested = Assert<Equal<Input["Nested"][number]["Data"], { X: Item }[]>>;
// Mapping over keyof T preserves arrays when TypeScript instantiates T.
export type Direct = Assert<Equal<Input["Direct"][number]["Value"], boolean[]>>;
export type Chained = Assert<Equal<Input["Flags"][number]["Value"], boolean[]>>;
export type Expanded = Assert<Equal<Input["Expanded"][number]["Value"], boolean[]>>;
// A conditional type that tests T distributes over its argument.
export type Distributed = Assert<Equal<Input["Choices"][number]["Kind"], 'yes' | 'no'>>;
export type Instantiated = Assert<Equal<Input["Choices"][number]["Kind"], Input["Choice"]["Kind"]>>;
export type Enabled = Assert<Equal<ReturnType<typeof InputSchema.parse>["Options"]["enabled"], boolean[] | undefined>>;
export type Values = Assert<Equal<ReturnType<typeof InputSchema.parse>["Labels"]["values"], string | undefined>>;
export type Named = Assert<Equal<ReturnType<typeof InputSchema.parse>["Named"]["values"], string | undefined>>;
export type Pick = Assert<Equal<Input["Rows"][number]["Pick"], <R>(v: Item) => R>>;
export type Label = Assert<Equal<NonNullable<Input["Rows"][number]["Meta"]>[number]["Label"], { T: Item; pick<T>(v: T): T }>>;
export type Result = Assert<Equal<RouterOutputs["list"][number]["Data"], Item[]>>;
export type AuthorList = Assert<Equal<ReturnType<typeof InputSchema.parse>["Note"]["by"], ReadonlyArray<Author> | undefined>>;
export type SavedList = Assert<Equal<ReturnType<typeof InputSchema.parse>["Saved"]["by"], ReadonlyArray<Author> | undefined>>;
export type PointerList = Assert<Equal<NonNullable<ReturnType<typeof InputSchema.parse>["Ptr"]>["by"], ReadonlyArray<Author> | undefined>>;
`})
		assertTypeScriptCompiles(t, dir, "check.ts")
	})
}

// The generated files grow with the types they describe and no faster. A
// generic level around a recursive type adds one schema, and an alias that
// holds the one below twice doubles the text it is written out as, whatever
// leads back to the top of the nest.
func TestGeneratedSizeFollowsTheTypes(t *testing.T) {
	nested := func(declaration string) func(int) string {
		return func(depth int) string {
			return declaration + "\ntype F []" + strings.Repeat("L[", depth) + "F" + strings.Repeat("]", depth) + "\ntype Input struct{ Rows F }"
		}
	}
	for _, shape := range []struct {
		name   string
		source func(depth int) string
		// from and to are the depths compared, and limit the growth allowed
		// from one to the next.
		from, to int
		limit    float64
	}{
		{"generic slice in a recursive slice", nested("type L[T any] []T"), 6, 12, 1.5},
		{"generic alias in a recursive slice", nested("type L[T any] = []T"), 6, 12, 1.5},
		{"generic struct in a recursive slice", nested("type L[T any] struct{ One T; Many []T }"), 6, 12, 1.5},
		{"defined pointer to nested aliases", func(depth int) string {
			var b strings.Builder
			fmt.Fprintf(&b, "type P *A%d\ntype A0 = struct{ Next P; V int }\n", depth)
			for i := 1; i <= depth; i++ {
				fmt.Fprintf(&b, "type A%d = struct{ X, Y A%d }\n", i, i-1)
			}
			fmt.Fprintf(&b, "type Input struct{ Rows A%d }", depth)
			return b.String()
		}, 3, 6, 2.5},
	} {
		t.Run(shape.name, func(t *testing.T) {
			size := func(depth int) int {
				dir := t.TempDir()
				writeTestSources(t, dir, map[string]string{"fixture.go": "package fixture\n" + shape.source(depth)})
				pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
				metas := make(map[string]typemap.TypeMeta)
				for _, name := range pkg.Scope().Names() {
					if object, ok := pkg.Scope().Lookup(name).(*types.TypeName); ok && object.IsAlias() {
						metas[typemap.TypeID(object)] = typemap.TypeMeta{IsAlias: true}
					}
				}
				mapper := typemap.NewMapper(metas)
				input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
				procs := []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: input}}
				defs := mapper.Defs()
				var router, schemas bytes.Buffer
				if err := codegen.WriteAppRouter(&router, procs, defs); err != nil {
					t.Fatal(err)
				}
				if err := codegen.WriteZodSchemas(&schemas, procs, defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
					t.Fatal(err)
				}
				return router.Len() + schemas.Len()
			}
			before := size(shape.from)
			for depth := shape.from + 1; depth <= shape.to; depth++ {
				after := size(depth)
				if float64(after) > shape.limit*float64(before) {
					t.Fatalf("%d bytes at depth %d and %d at depth %d: more than %.1f times as many", before, depth-1, after, depth, shape.limit)
				}
				before = after
			}
		})
	}
}

func TestGenerateDisambiguatesSamePackageNames(t *testing.T) {
	t.Parallel()
	forEachGeneration(t, func(t *testing.T, mini, static bool) {
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		copyTypeScriptAssertions(t, dir)
		if static {
			var procedures []analysis.Procedure
			for _, prefix := range []string{"a", "b"} {
				pkg := parseFixture(t, "github.com/befabri/trpcgo/testdata/namecollision/"+prefix+"/models", "testdata/namecollision/"+prefix+"/models/user.go")
				procedures = append(procedures, analysis.Procedure{Path: prefix + ".get", Type: "query", InputType: pkg.Scope().Lookup("User").Type(), OutputType: types.Typ[types.String]})
			}
			gen := codegen.Prepare(&analysis.Result{Procedures: procedures}, nil, nil)
			writeStaticContract(t, dir, mini, gen.Procs, gen.Defs, codegen.ZodOptions{})
		} else {
			r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
			t.Cleanup(func() { _ = r.Close() })
			trpcgo.MustQuery(r, "a.get", func(context.Context, amodels.User) (string, error) { return "", nil })
			trpcgo.MustQuery(r, "b.get", func(context.Context, bmodels.User) (string, error) { return "", nil })
			if err := r.GenerateTS(filepath.Join(dir, "trpc.ts")); err != nil {
				t.Fatal(err)
			}
			if err := r.GenerateZod(filepath.Join(dir, "schemas.ts")); err != nil {
				t.Fatal(err)
			}
		}
		writeTestSources(t, dir, map[string]string{"validate.ts": nameCollisionAssertions})
		assertTypeScriptCompiles(t, dir, "trpc.ts", "schemas.ts", "validate.ts")
		runTypeScript(t, dir, "validate.ts")
	})
}

const nameCollisionAssertions = `
import type { core } from 'zod';
import type { Assert, Equal } from './assertions';
import type { RouterInputs, AModelsUser, BModelsUser } from './trpc';
import { AModelsUserSchema as a, BModelsUserSchema as b } from './schemas';
type AFields = Assert<Equal<AModelsUser, {name: string}>>;
type BFields = Assert<Equal<BModelsUser, {email: string}>>;
type AProcedure = Assert<Equal<RouterInputs['a']['get'], {name: string}>>;
type BProcedure = Assert<Equal<RouterInputs['b']['get'], {email: string}>>;
type ASchemaInput = Assert<Equal<core.input<typeof a>, {name: string}>>;
type BSchemaInput = Assert<Equal<core.input<typeof b>, {email: string}>>;
type ASchemaOutput = Assert<Equal<core.output<typeof a>, {name: string}>>;
type BSchemaOutput = Assert<Equal<core.output<typeof b>, {email: string}>>;
const name = {name: 'Ada'};
const email = {email: 'ada@example.com'};
if (a.parse(name).name !== name.name || b.parse(email).email !== email.email) throw new Error('distinct field values lost');
for (const value of [email, {}, {name: ''}, {name: 1}]) {
 if (a.safeParse(value).success) throw new Error('name schema accepted ' + JSON.stringify(value));
}
for (const value of [name, {}, {email: ''}, {email: 'invalid'}, {email: 1}]) {
 if (b.safeParse(value).success) throw new Error('email schema accepted ' + JSON.stringify(value));
}
`

type (
	CompositionRecursiveBase       = fieldcomposition.CompositionRecursiveBase
	CompositionRecursiveDerived    = fieldcomposition.CompositionRecursiveDerived
	CompositionRecursivePointer    = fieldcomposition.CompositionRecursivePointer
	CompositionRecursiveAudit      = fieldcomposition.CompositionRecursiveAudit
	CompositionRecursiveMulti      = fieldcomposition.CompositionRecursiveMulti
	CompositionForwardBase         = fieldcomposition.CompositionForwardBase
	CompositionForwardDerived      = fieldcomposition.CompositionForwardDerived
	CompositionExtendsA            = fieldcomposition.CompositionExtendsA
	CompositionExtendsB            = fieldcomposition.CompositionExtendsB
	CompositionExtendsWrapper      = fieldcomposition.CompositionExtendsWrapper
	CompositionHiddenBase          = fieldcomposition.CompositionHiddenBase
	CompositionHiddenDerived       = fieldcomposition.CompositionHiddenDerived
	CompositionHiddenExtended      = fieldcomposition.CompositionHiddenExtended
	CompositionHiddenDeep          = fieldcomposition.CompositionHiddenDeep
	CompositionHiddenEmbedding     = fieldcomposition.CompositionHiddenEmbedding
	CompositionNumericBase         = fieldcomposition.CompositionNumericBase
	CompositionHiddenAmbiguous     = fieldcomposition.CompositionHiddenAmbiguous
	CompositionJSONExcluded        = fieldcomposition.CompositionJSONExcluded
	CompositionRangeBase           = fieldcomposition.CompositionRangeBase
	CompositionRangeDerived        = fieldcomposition.CompositionRangeDerived
	CompositionRangeShadowedTarget = fieldcomposition.CompositionRangeShadowedTarget
	CompositionLowerBound          = fieldcomposition.CompositionLowerBound
	CompositionScopedRange         = fieldcomposition.CompositionScopedRange
	CompositionNestedRange         = fieldcomposition.CompositionNestedRange
	CompositionCaseEnum            = fieldcomposition.CompositionCaseEnum
)

func TestGenerateMutualRecursiveEmbedding(t *testing.T) {
	t.Parallel()
	r := trpcgo.NewRouter()
	trpcgo.MustQuery(r, "check", func(_ context.Context, in CompositionExtendsA) (CompositionExtendsA, error) { return in, nil })
	trpcgo.MustQuery(r, "b", func(_ context.Context, in CompositionExtendsB) (CompositionExtendsB, error) { return in, nil })
	trpcgo.MustQuery(r, "wrapper", func(_ context.Context, in CompositionExtendsWrapper) (CompositionExtendsWrapper, error) {
		return in, nil
	})
	checkGeneratedRouterContract(t, r, `
import type { RouterOutputs } from './trpc';
const value: RouterOutputs['check'] = { a: 'x', b: 1 };
const withoutPointer: RouterOutputs['check'] = { a: 'x' };
const b: RouterOutputs['b'] = { b: 1 };
const wrapper: RouterOutputs['wrapper'] = { a: 'x', b: 1, c: true };
// @ts-expect-error the direct a field remains required
const missing: RouterOutputs['check'] = { b: 1 };
// @ts-expect-error the promoted b field remains numeric
const wrong: RouterOutputs['check'] = { a: 'x', b: 'bad' };
void [value, withoutPointer, b, wrapper, missing, wrong];
`)
	for _, mini := range []bool{false, true} {
		t.Run(zodStyleName(mini), func(t *testing.T) {
			r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
			trpcgo.MustQuery(r, "a", func(context.Context, CompositionExtendsA) (string, error) { return "ok", nil })
			trpcgo.MustQuery(r, "b", func(context.Context, CompositionExtendsB) (string, error) { return "ok", nil })
			trpcgo.MustQuery(r, "wrapper", func(context.Context, CompositionExtendsWrapper) (string, error) { return "ok", nil })
			checkGeneratedZod(t, r, `
import { CompositionExtendsASchema as a, CompositionExtendsBSchema as b, CompositionExtendsWrapperSchema as wrapper } from './schemas.ts';
a.parse({ a: 'x' });
a.parse({ a: 'x', b: 1 });
b.parse({ b: 1 });
wrapper.parse({ a: 'x', b: 1, c: true });
if (a.safeParse({ b: 1 }).success) throw new Error('direct required field became optional');
if (a.safeParse({ a: 'x', b: 'bad' }).success) throw new Error('promoted field lost its type');
`)
		})
	}
}

// SelfPointer is a pointer type that reaches itself. Go encodes only null
// from it, so its field generates as unknown.
type SelfPointer *SelfPointer

type SelfPointerOutput struct {
	Value SelfPointer `json:"value"`
}

// Registration and generation end for a pointer type that reaches itself. An
// input may not hold one: encoding/json never finishes decoding into it.
func TestGenerateSelfReferencingPointer(t *testing.T) {
	r := trpcgo.NewRouter()
	done := make(chan error, 1)
	go func() {
		err := trpcgo.Query(r, "in", func(_ context.Context, in SelfPointerOutput) (string, error) { return "ok", nil })
		if err == nil || !strings.Contains(err.Error(), "points only to itself") {
			done <- fmt.Errorf("registering the type as an input: %v", err)
			return
		}
		trpcgo.MustVoidQuery(r, "out", func(context.Context) (SelfPointerOutput, error) { return SelfPointerOutput{}, nil })
		dir := t.TempDir()
		err = r.GenerateTS(filepath.Join(dir, "trpc.ts"))
		if types, _ := os.ReadFile(filepath.Join(dir, "trpc.ts")); err == nil && !strings.Contains(string(types), "value?: unknown;") {
			err = fmt.Errorf("generated types do not hold the field as unknown:\n%s", types)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("registration or generation did not end for a pointer type that reaches itself")
	}
}

// A program generates the files the CLI generated from its source, so the
// two must agree on every name. reflect knows the main package only as
// "main", which changes the prefix a reserved name takes and the name of a
// generic instantiation unless generation reads the import path from the
// build.
func TestRuntimeGenerationNamesMainPackageTypesAsTheCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a program")
	}
	repo, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sums, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"go.mod": "module example.com/modf\n\ngo 1.26.12\n\nrequire github.com/befabri/trpcgo v0.0.0\n\nreplace github.com/befabri/trpcgo => " + filepath.ToSlash(repo) + "\n",
		"go.sum": string(sums),
		"main.go": `package main

import (
	"context"
	"os"

	"github.com/befabri/trpcgo"
)

type Error struct {
	Message string ` + "`json:\"message\"`" + `
}

type Item struct {
	Name string ` + "`json:\"name\" validate:\"required\"`" + `
}

type Box[T any] struct {
	Value T ` + "`json:\"value\"`" + `
}

type Input struct {
	Err   Error                ` + "`json:\"err\"`" + `
	Box   Box[Item]            ` + "`json:\"box\"`" + `
	Boxes Box[map[string]*Item] ` + "`json:\"boxes\"`" + `
	Blank Box[struct { _ int; X string }]
	Private Box[struct { x int; X string }]
	Exported Box[struct { X string }]
	Tagged Box[struct { X string ` + "`json:\"a main.Foo y\"`" + `; Y Item }]
	Method Box[interface{ read(Item) int }]
}

func register(r *trpcgo.Router) {
	trpcgo.MustMutation(r, "save", func(context.Context, Input) (Input, error) { return Input{}, nil })
}

func main() {
	r := trpcgo.NewRouter()
	register(r)
	if err := r.GenerateTS(os.Args[1]); err != nil {
		panic(err)
	}
	if err := r.GenerateZod(os.Args[2]); err != nil {
		panic(err)
	}
}
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := exec.CommandContext(t.Context(), "go", "run", ".", "trpc.ts", "zod.ts")
	run.Dir = dir
	run.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("running the program: %v\n%s", err, out)
	}
	runtimeTypes, err := os.ReadFile(filepath.Join(dir, "trpc.ts"))
	if err != nil {
		t.Fatal(err)
	}
	runtimeSchemas, err := os.ReadFile(filepath.Join(dir, "zod.ts"))
	if err != nil {
		t.Fatal(err)
	}

	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gen := codegen.Prepare(result, result.TypeMetas, nil)
	var staticSchemas bytes.Buffer
	if err := codegen.WriteZodSchemas(&staticSchemas, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	exported := func(source string) []string {
		var names []string
		for _, match := range regexp.MustCompile(`(?m)^export const (\S+)`).FindAllStringSubmatch(source, -1) {
			names = append(names, match[1])
		}
		slices.Sort(names)
		return names
	}
	if static, runtime := exported(staticSchemas.String()), exported(string(runtimeSchemas)); len(static) == 0 || !slices.Equal(static, runtime) {
		t.Errorf("schemas: the CLI exports %v, the program %v", static, runtime)
	}
	// Error is a TypeScript global, so the type takes a prefix from the
	// package's path.
	if !strings.Contains(string(runtimeTypes), "export interface ModfError {") || !strings.Contains(staticSchemas.String(), "export const ModfErrorSchema") {
		t.Errorf("the type named Error is not ModfError in both:\n%s", runtimeTypes)
	}
}

func TestGenerateExcludedFieldDominance(t *testing.T) {
	t.Parallel()
	r := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(r, "check", func(context.Context) (CompositionHiddenDerived, error) { return CompositionHiddenDerived{}, nil })
	trpcgo.MustVoidQuery(r, "extended", func(context.Context) (CompositionHiddenExtended, error) { return CompositionHiddenExtended{}, nil })
	trpcgo.MustVoidQuery(r, "embedding", func(context.Context) (CompositionHiddenEmbedding, error) { return CompositionHiddenEmbedding{}, nil })
	trpcgo.MustVoidQuery(r, "ambiguous", func(context.Context) (CompositionHiddenAmbiguous, error) { return CompositionHiddenAmbiguous{}, nil })
	trpcgo.MustVoidQuery(r, "jsonExcluded", func(context.Context) (CompositionJSONExcluded, error) { return CompositionJSONExcluded{}, nil })
	checkGeneratedRouterContract(t, r, `
import type { RouterOutputs } from './trpc';
declare const value: RouterOutputs['check'];
// @ts-expect-error the dominant field is explicitly excluded from TypeScript
value.value;
declare const extended: RouterOutputs['extended'];
// @ts-expect-error hidden fields do not reappear through an extends clause
extended.value;
declare const embedding: RouterOutputs['embedding'];
// @ts-expect-error an excluded embedded field still shadows a deeper field
embedding.value;
declare const ambiguous: RouterOutputs['ambiguous'];
// @ts-expect-error exclusions do not remove encoding/json's ambiguity
ambiguous.value;
const jsonExcluded: RouterOutputs['jsonExcluded'] = { value: 'visible embedded value' };
void jsonExcluded;
`)
	for _, mini := range []bool{false, true} {
		t.Run(zodStyleName(mini), func(t *testing.T) {
			r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
			trpcgo.MustQuery(r, "check", func(context.Context, CompositionHiddenDerived) (string, error) { return "ok", nil })
			trpcgo.MustQuery(r, "extended", func(context.Context, CompositionHiddenExtended) (string, error) { return "ok", nil })
			trpcgo.MustQuery(r, "embedding", func(context.Context, CompositionHiddenEmbedding) (string, error) { return "ok", nil })
			trpcgo.MustQuery(r, "ambiguous", func(context.Context, CompositionHiddenAmbiguous) (string, error) { return "ok", nil })
			checkGeneratedZod(t, r, `
import { CompositionHiddenDerivedSchema, CompositionHiddenExtendedSchema, CompositionHiddenEmbeddingSchema, CompositionHiddenAmbiguousSchema } from './schemas.ts';
for (const schema of [CompositionHiddenDerivedSchema, CompositionHiddenExtendedSchema, CompositionHiddenEmbeddingSchema, CompositionHiddenAmbiguousSchema]) {
  schema.parse({});
  if ('value' in schema.shape) throw new Error('excluded or ambiguous property was emitted');
  if (schema.safeParse({ value: 123 }).success) throw new Error('strict schema accepted an excluded or ambiguous property');
}
`)
		})
	}
}

func TestStaticFieldComposition(t *testing.T) {
	t.Parallel()
	// Type-check the same fixture file so reflection and go/types see identical types.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "testdata/fieldcomposition/types.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	typeFile := &ast.File{Name: file.Name}
	for _, decl := range file.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.TYPE {
			typeFile.Decls = append(typeFile.Decls, gen)
		}
	}
	pkg := typeCheck(t, "example.com/fieldcomposition", fset, []*ast.File{typeFile})

	t.Run("hidden_shadow", func(t *testing.T) {
		for _, name := range []string{"CompositionHiddenDerived", "CompositionHiddenExtended", "CompositionHiddenEmbedding", "CompositionHiddenAmbiguous"} {
			m := typemap.NewMapper(nil)
			typ := pkg.Scope().Lookup(name).Type()
			m.Tree(typ)
			for _, def := range m.Defs() {
				if def.Name == name && (len(def.Fields) != 0 || len(def.Bases) != 0) {
					t.Fatalf("%s: excluded dominant field reappeared: %+v", name, def)
				}
			}
			if got := typemap.Print(m.Tree(typ.Underlying())); got != "Record<string, never>" {
				t.Fatalf("%s: anonymous object did not apply the same exclusion rules: %s", name, got)
			}
		}
	})

	t.Run("inherited_refinement", func(t *testing.T) {
		m := typemap.NewMapper(nil)
		m.Tree(pkg.Scope().Lookup("CompositionRangeDerived").Type())
		m.Tree(pkg.Scope().Lookup("CompositionNestedRange").Type())
		m.Tree(pkg.Scope().Lookup("CompositionRangeShadowedTarget").Type())
		for _, def := range m.Defs() {
			if def.Name == "CompositionRangeDerived" {
				if len(def.Refinements) != 1 || def.Refinements[0].Field != "max" || def.Refinements[0].OtherField != "min" {
					t.Fatalf("inherited max >= min constraint was lost: %+v", def.Refinements)
				}
			}
			if def.Name == "CompositionNestedRange" && (len(def.Refinements) != 1 || def.Refinements[0].Field != "upper-bound" || def.Refinements[0].OtherField != "lower-bound") {
				t.Fatalf("promoted reference lost its scope: %+v", def.Refinements)
			}
			if def.Name == "CompositionRangeShadowedTarget" && len(def.Refinements) != 0 {
				t.Fatalf("refinement was rebound to a different Go field: %+v", def.Refinements)
			}
		}
	})

	t.Run("mutual_extends", func(t *testing.T) {
		m := typemap.NewMapper(nil)
		output := m.Tree(pkg.Scope().Lookup("CompositionExtendsA").Type())
		procs := []codegen.ProcEntry{{Path: "check", ProcType: "query", Input: typemap.Prim{Name: "void"}, Output: m.Resolve(output)}}
		var generated bytes.Buffer
		if err := codegen.WriteAppRouter(&generated, procs, m.Defs()); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "trpc.ts"), generated.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		assertTypeScriptCompiles(t, dir, "trpc.ts")
	})
}

type GenRecursive[T any] struct {
	Value    T                 `json:"value"`
	Count    int               `json:"count"`
	Children []GenRecursive[T] `json:"children"`
}

func TestGenerateRecursiveGenericContracts(t *testing.T) {
	t.Parallel()
	for _, mini := range []bool{false, true} {
		t.Run(zodStyleName(mini), func(t *testing.T) {
			r := trpcgo.NewRouter(trpcgo.WithZodMini(mini))
			trpcgo.MustQuery(r, "number", func(_ context.Context, in GenRecursive[int]) (GenRecursive[int], error) { return in, nil })
			trpcgo.MustQuery(r, "text", func(_ context.Context, in GenRecursive[string]) (GenRecursive[string], error) { return in, nil })
			checkGeneratedZod(t, r, `
import * as schemas from './schemas.ts';
// Private $go variants sit beside the public schemas; only public schemas
// count.
const all = Object.entries(schemas).filter(([name]) => !name.startsWith('$') && name.endsWith('Schema')).map(([, schema]) => schema as { safeParse(input: unknown): { success: boolean } });
if (all.length !== 2) throw new Error('instantiations were not specialized');
for (const value of [1, 'text']) {
  const input = { value, count: 1, children: [{ value, count: 2, children: [] }] };
  if (all.filter(schema => schema.safeParse(input).success).length !== 1) throw new Error('recursive instantiation lost its type');
  if (all.some(schema => schema.safeParse({ ...input, count: 'invalid' }).success)) throw new Error('concrete count lost its type');
}
`)
			checkGeneratedRouterContract(t, r, `
import type { RouterOutputs } from './trpc';
declare const text: RouterOutputs['text'];
declare const number: RouterOutputs['number'];
const value: string = text.children[0].value;
const count: number = text.count;
const numeric: number = number.children[0].value;
void [value, count, numeric];
`)
		})
	}
}

// A generic declaration in an omitted field keeps its type parameters,
// including the ones a base declares. Concrete array variants bind the
// free parameters in copied tstype tags to their arguments.
func TestGenericOmittedFieldTypes(t *testing.T) {
	dir := t.TempDir()
	symlinkNodeModules(t, dir)
	writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type Internal struct { Code int }
type Note struct { Code Internal ` + "`" + `tstype:"number"` + "`" + ` }
type Person struct { ID string }
type Audit struct { Next *Audit; Who Person ` + "`" + `json:"who" tstype:"string"` + "`" + ` }
type Item struct { Tags []string }
type Pair[T any] struct {
    Values [2]T
    Rows []struct{ Value string ` + "`" + `json:"value,omitempty" tstype:"Array<T>" zod_omit:"true"` + "`" + ` }
}
type Tagged[U any] struct { Items []U ` + "`" + `tstype:"ReadonlyArray<U>"` + "`" + ` }
type Listing[T any] struct { Tagged[[]T] ` + "`" + `tstype:",extends"` + "`" + ` }
type Input struct {
    Pair Pair[Item]
    Note Note ` + "`" + `json:"note,omitempty" zod_omit:"true"` + "`" + `
    Copy string ` + "`" + `json:"copy,omitempty" tstype:"Pair<Item>" zod_omit:"true"` + "`" + `
    Audit Audit ` + "`" + `json:"audit,omitempty" zod_omit:"true"` + "`" + `
    Listing Listing[string] ` + "`" + `json:"listing,omitempty" zod_omit:"true"` + "`" + `
}`})
	pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
	mapper := typemap.NewMapper(nil)
	input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
	for _, mini := range []bool{false, true} {
		writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{Roots: []string{"Audit"}})
		writeTestSources(t, dir, map[string]string{"check.ts": `import type { Input } from './trpc';
import { InputSchema, AuditSchema } from './schemas';
declare const value: ReturnType<typeof InputSchema.parse>;
export const code: number | undefined = value.note?.Code;
export const who: string | undefined = value.audit?.Next?.who;
declare const checked: ReturnType<typeof AuditSchema.parse>;
export const id: string | undefined = checked.Next?.who.ID;
export const copy: Input["copy"] = value.copy;
declare const input: Input;
export const item: Array<{ Tags: string[] }> | undefined = input.Pair.Rows[0]?.value;
export const listing: Input["listing"] = value.listing;
export const rows: ReadonlyArray<string[]> | undefined = value.listing?.Items;
`})
		assertTypeScriptCompiles(t, dir, "check.ts")
	}
}

// An inherited field's tstype is scoped to its declaring generic type.
// The tag may also bind names of its own, including its type argument's
// name in the TypeScript or Zod module.
func TestInheritedOmittedOverrideArguments(t *testing.T) {
	dir := t.TempDir()
	symlinkNodeModules(t, dir)
	writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type Owner struct { ID int }
type U struct { Other bool }
type T struct { ID string }
type Tagged[U any] struct {
    External string ` + "`" + `json:"external,omitempty" tstype:"{ external: T; own: U }" zod_omit:"true"` + "`" + `
    Items []U ` + "`" + `json:"items,omitempty" tstype:"ReadonlyArray<U>" zod_omit:"true"` + "`" + `
    Project string ` + "`" + `json:"project,omitempty" tstype:"<Owner>(value: U) => Owner" zod_omit:"true"` + "`" + `
    Pick string ` + "`" + `json:"pick,omitempty" tstype:"<$Owner>(value: U) => $Owner" zod_omit:"true"` + "`" + `
    Rows []struct {
        Data string ` + "`" + `json:"data,omitempty" tstype:"{ U: U }" zod_omit:"true"` + "`" + `
    } ` + "`" + `json:"rows" tstype:"Array<{ data?: { U: U } }>"` + "`" + `
}
type Direct struct {
    Tagged[Owner] ` + "`" + `tstype:",extends"` + "`" + `
    Next *Direct ` + "`" + `json:"next,omitempty"` + "`" + `
}
type Indirect[T any] struct { Tagged[[]T] ` + "`" + `tstype:",extends"` + "`" + ` }
type Listing[T any] struct { Indirect[T] ` + "`" + `tstype:",extends"` + "`" + ` }
type Entries[T any] []struct {
    Value string ` + "`" + `json:"value,omitempty" tstype:"{ value: T }" zod_omit:"true"` + "`" + `
}
type Embedded[V any] struct {
    Label string
    Values []V ` + "`" + `json:"values,omitempty" tstype:"ReadonlyArray<V>" zod_omit:"true"` + "`" + `
}
type Promoted[T any] struct { Embedded[[]T] }
type Flattened struct {
    Embedded[int] ` + "`" + `tstype:",extends"` + "`" + `
    Label string
}
type Input struct {
    Direct Direct
    Nested Listing[string]
    Entries Entries[bool]
    Promoted Promoted[string]
    Flattened Flattened
    Other U
    Used T
}`})
	pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
	mapper := typemap.NewMapper(nil)
	input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
	forEachStyle(t, func(t *testing.T, mini bool) {
		writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
		writeTestSources(t, dir, map[string]string{"check.ts": `import type { Input, Owner } from './trpc';
import { InputSchema } from './schemas';
const owner: Owner = { ID: 8 };
const input: Input = {
 Direct: { items: [owner], rows: [{ data: { U: owner } }], next: { rows: [] } },
 Nested: { items: [['a']], rows: [{ data: { U: ['a'] } }], external: { external: { ID: 'x' }, own: ['a'] } },
 Entries: [{ value: { value: true } }],
 Promoted: { Label: 'a', values: [['b']] },
 Flattened: { Label: 'c', values: [1] },
 Other: { Other: true },
 Used: { ID: 'x' },
};
const parsed = InputSchema.parse(input);
const assigned: Input = parsed;
const nested: string[] = parsed.Nested.rows[0]!.data!.U;
const actual: Owner = parsed.Direct.items![0]!;
const entry: boolean = parsed.Entries[0]!.value!.value;
const external: string = parsed.Nested.external!.external.ID;
const promoted: string[] = parsed.Promoted.values![0]!;
const flattened: number = parsed.Flattened.values![0]!;
function use(next: NonNullable<typeof parsed.Direct.next>) {
 const projected: number = next.project!<number>(owner);
 const picked: string = next.pick!<string>(owner);
 // @ts-expect-error the local type parameter is only the return type
 next.project!<string>('wrong');
 // @ts-expect-error the tag's $Owner must not capture the argument
 next.pick!<number>(123);
 return [projected, picked];
}
if (parsed.Direct.items !== input.Direct.items || parsed.Direct.rows[0]!.data !== input.Direct.rows[0]!.data) throw new Error('an omitted field changed');
void [assigned, nested, actual, entry, external, promoted, flattened, use];
`})
		assertTypeScriptCompiles(t, dir, "check.ts")
		runTypeScript(t, dir, "check.ts")
	})
}

// A type parameter in a tstype shadows a generated type of the same
// name in a generic declaration and in each concrete schema.
func TestOmittedOverrideParameterShadowsGeneratedType(t *testing.T) {
	dir := t.TempDir()
	symlinkNodeModules(t, dir)
	writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type T struct { ID int }
type Box[T any] struct { Value []T ` + "`" + `tstype:"Array<T>"` + "`" + ` }
type Chain[T any] struct {
    Seen []T ` + "`" + `json:"seen,omitempty" tstype:"Array<T>" zod_omit:"true"` + "`" + `
    Next *Chain[T] ` + "`" + `json:"next,omitempty"` + "`" + `
}
type Input struct {
    Ignored Box[string] ` + "`" + `json:"ignored,omitempty" zod_omit:"true"` + "`" + `
    Chain Chain[string] ` + "`" + `json:"chain"` + "`" + `
    Needed T ` + "`" + `json:"needed"` + "`" + `
}`})
	pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
	mapper := typemap.NewMapper(nil)
	input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
	for _, mini := range []bool{false, true} {
		writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
		writeTestSources(t, dir, map[string]string{"check.ts": `import type { Input } from './trpc';
import { InputSchema } from './schemas';
import type { Equal } from './assertions';
const input: Input = { ignored: { Value: ['a'] }, chain: { next: { seen: ['b'] } }, needed: { ID: 1 } };
const parsed = InputSchema.parse(input);
export const ignored: Input["ignored"] = parsed.ignored;
export const kept: Equal<typeof parsed.ignored, Input["ignored"]> = true;
export const seen: Equal<NonNullable<typeof parsed.chain.next>["seen"], Array<string> | undefined> = true;
if (parsed.ignored !== input.ignored || parsed.chain.next?.seen !== input.chain.next?.seen) throw new Error('unvalidated field was not preserved');
if (InputSchema.safeParse({ ...input, needed: { ID: 'one' } }).success) throw new Error('validated field accepted a string');
`})
		assertTypeScriptCompiles(t, dir, "check.ts")
		runTypeScript(t, dir, "check.ts")
	}
}

// A tag can name a parameter whose argument is a generic alias. Where the
// alias does not stand for what Go sends, the tag names that type instead, as
// a field of the parameter's type does.
func TestTagArgumentFollowsAliasOverBytes(t *testing.T) {
	t.Parallel()
	forEachStyle(t, func(t *testing.T, mini bool) {
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type Row[T any] = []T
type Page[T any] struct {
    Rows any ` + "`" + `json:"rows,omitempty" tstype:"Array<T>" zod_omit:"true"` + "`" + `
    First T ` + "`" + `json:"first"` + "`" + `
}
type Input struct {
    Bytes Page[Row[byte]] ` + "`" + `json:"bytes"` + "`" + `
    Counts Page[Row[int]] ` + "`" + `json:"counts"` + "`" + `
}`})
		pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
		mapper := typemap.NewMapper(map[string]typemap.TypeMeta{"example.com/fixture.Row": {IsAlias: true}})
		input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
		writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
		writeTestSources(t, dir, map[string]string{"check.ts": `import type { output } from 'zod';
import type { Equal } from './assertions';
import type { Input } from './trpc';
import { InputSchema } from './schemas';
export const bytes: Equal<Input['bytes'], { rows?: string[]; first: string }> = true;
export const counts: Equal<Input['counts']['rows'], number[][] | undefined> = true;
export const parsed: Equal<output<typeof InputSchema>['bytes'], Input['bytes']> = true;
`})
		assertTypeScriptCompiles(t, dir, "check.ts")
	})
}

// The type an alias stands for need not hold all the alias's parameters, as
// when only a tstype tag names one. Go then has one type for instances that
// differ in TypeScript. Each reference keeps the arguments it was written
// with, in any order of the references, and a declaration that several share
// leaves unknown what they do not agree on.
func TestAliasArgumentsGoDoesNotHold(t *testing.T) {
	const types = `package fixture
type T struct { Pkg bool ` + "`" + `json:"pkg"` + "`" + ` }
type Item struct { N string ` + "`" + `json:"n"` + "`" + ` }
type Login struct { User string ` + "`" + `json:"user"` + "`" + ` }
type Logout struct { Reason int ` + "`" + `json:"reason"` + "`" + ` }
type Event[P any] = struct { Payload any ` + "`" + `json:"payload,omitempty" tstype:"P" zod_omit:"true"` + "`" + ` }
type ID[P any] = string
type Row[X any] = struct { V X ` + "`" + `json:"v"` + "`" + ` }
type Box[V any] struct { Value V ` + "`" + `json:"value"` + "`" + ` }
type Page[V any] struct {
    Items []V ` + "`" + `json:"items"` + "`" + `
    After any ` + "`" + `json:"after,omitempty" tstype:"V" zod_omit:"true"` + "`" + `
}
type Many[V any] struct { P any ` + "`" + `json:"p,omitempty" tstype:"ReadonlyArray<V>" zod_omit:"true"` + "`" + ` }
type Rows[V any] []struct {
    Row any ` + "`" + `json:"row,omitempty" tstype:"V" zod_omit:"true"` + "`" + `
    N int ` + "`" + `json:"n" validate:"min=1"` + "`" + `
}
type Base struct {
    Q any ` + "`" + `json:"q,omitempty" tstype:"T" zod_omit:"true"` + "`" + `
    V struct { P any ` + "`" + `json:"p,omitempty" tstype:"T" zod_omit:"true"` + "`" + ` } ` + "`" + `json:"v"` + "`" + `
}
type Members[T any] struct {
    Keys Page[ID[T]] ` + "`" + `json:"keys"` + "`" + `
    Parent Box[*ID[T]] ` + "`" + `json:"parent"` + "`" + `
}
type Feed[T any] struct {
    Last Event[Event[struct { Row any ` + "`" + `json:"row,omitempty" tstype:"T"` + "`" + ` }]] ` + "`" + `json:"last"` + "`" + `
}
type Lists[T any] struct {
    F Many[Row[*struct { P any ` + "`" + `json:"p,omitempty" tstype:"T"` + "`" + ` }]] ` + "`" + `json:"f"` + "`" + `
}
type Promoted[T any] struct { Base; D T ` + "`" + `json:"d"` + "`" + ` }
`
	const inputs = `type Input struct {
    %s
    Members Members[Item] ` + "`" + `json:"members"` + "`" + `
    Feed Feed[Item] ` + "`" + `json:"feed"` + "`" + `
    Lists Lists[Item] ` + "`" + `json:"lists"` + "`" + `
    Rows Rows[Item] ` + "`" + `json:"rows" validate:"dive"` + "`" + `
    Promoted Promoted[Item] ` + "`" + `json:"promoted"` + "`" + `
    Own T ` + "`" + `json:"own"` + "`" + `
}`
	logins := `Login Box[Event[Login]] ` + "`" + `json:"login"` + "`" + `
    LoginRows [2]Box[Event[Login]] ` + "`" + `json:"loginRows"` + "`" + `
    LoginNext Box[*Event[Login]] ` + "`" + `json:"loginNext"` + "`"
	logouts := strings.NewReplacer("Login", "Logout", "login", "logout").Replace(logins)
	const check = `import type { output } from 'zod';
import type { Equal } from './assertions';
import type { Input, Item, Login, Logout, T } from './trpc';
import { InputSchema } from './schemas';
type Parsed = output<typeof InputSchema>;
type Payload<B extends { value?: { payload?: unknown } }> = NonNullable<B['value']>['payload'];
export const checks: [
  Equal<Payload<Input['login']>, Login | undefined>,
  Equal<Payload<Input['logout']>, Logout | undefined>,
  Equal<Payload<Input['loginRows'][number]>, Login | undefined>,
  Equal<Payload<Input['logoutRows'][number]>, Logout | undefined>,
  // A pointer makes the value optional, which takes a declaration both share.
  Equal<Input['loginNext'], { value?: { payload?: unknown } }>,
  Equal<Input['logoutNext'], { value?: { payload?: unknown } }>,
  Equal<Parsed['login'], { value: { payload?: unknown } }>,
  Equal<Input['members'], { keys: { items: string[]; after?: string }; parent: { value?: string } }>,
  Equal<Parsed['members'], Input['members']>,
  Equal<Input['feed'], { last: { payload?: { payload?: { row?: Item } } } }>,
  Equal<Input['lists'], { f: { p?: ReadonlyArray<{ v?: { p?: unknown } }> } }>,
  Equal<Input['rows'], { row?: Item; n: number }[]>,
  Equal<Parsed['rows'], Input['rows']>,
  Equal<Input['promoted'], { q?: T; v: { p?: T }; d: Item }>,
  Equal<Parsed['promoted'], Input['promoted']>,
] = [true, true, true, true, true, true, true, true, true, true, true, true, true, true, true];
`
	metas := make(map[string]typemap.TypeMeta)
	for _, alias := range []string{"Event", "ID", "Row"} {
		metas["example.com/fixture."+alias] = typemap.TypeMeta{IsAlias: true}
	}
	forEachStyle(t, func(t *testing.T, mini bool) {
		for _, fields := range []string{logins + "\n" + logouts, logouts + "\n" + logins} {
			dir := t.TempDir()
			symlinkNodeModules(t, dir)
			writeTestSources(t, dir, map[string]string{"fixture.go": types + fmt.Sprintf(inputs, fields), "check.ts": check})
			pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
			mapper := typemap.NewMapper(metas)
			input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
			writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
			assertTypeScriptCompiles(t, dir, "check.ts")
		}
	})
}

// The argument of a tag can lead to instances that no field holds. Each is
// written from its Go type, however many aliases lie between.
func TestTagArgumentsFollowAliasChains(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	symlinkNodeModules(t, dir)
	writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type Tag[T any] struct { P any ` + "`" + `json:"p" tstype:"T"` + "`" + ` }
type RowB[T any] = struct { G Tag[RowC[T]] ` + "`" + `json:"g"` + "`" + ` }
type RowC[T any] = struct { H Tag[RowD[T]] ` + "`" + `json:"h"` + "`" + ` }
type RowD[T any] = struct { I []T ` + "`" + `json:"i"` + "`" + ` }
type Input struct { X Tag[RowB[byte]] ` + "`" + `json:"x"` + "`" + ` }`, "check.ts": `import type { Equal } from './assertions';
import type { Input } from './trpc';
export const bytes: Equal<Input['x']['p']['g']['p']['h']['p']['i'], string> = true;
`})
	pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
	metas := make(map[string]typemap.TypeMeta)
	for _, alias := range []string{"RowB", "RowC", "RowD"} {
		metas["example.com/fixture."+alias] = typemap.TypeMeta{IsAlias: true}
	}
	mapper := typemap.NewMapper(metas)
	input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
	writeStaticContract(t, dir, false, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
	assertTypeScriptCompiles(t, dir, "check.ts")
}

// A declaration that several references share has the constraint of a
// parameter in place of the arguments, as TypeScript accepts nothing wider
// there. Declarations with different constraints share both. An alias of an
// instance keeps the arguments it was declared with.
func TestSharedDeclarationsKeepConstraints(t *testing.T) {
	t.Parallel()
	forEachStyle(t, func(t *testing.T, mini bool) {
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type Slug string
type ID[K ~string] = string
type Key[K ~string] = struct { Of any ` + "`" + `json:"of" tstype:"Record<K, number>"` + "`" + ` }
type Either[K ~int | ~string] = struct { By any ` + "`" + `json:"by" tstype:"Record<K, number>"` + "`" + ` }
type Box[T any] struct { Value T ` + "`" + `json:"value"` + "`" + ` }
type Page[T any] struct {
    Items []T ` + "`" + `json:"items"` + "`" + `
    After any ` + "`" + `json:"after,omitempty" tstype:"T" zod_omit:"true"` + "`" + `
}
type Slugs[T ~string] struct { F Box[*struct { P any ` + "`" + `json:"p,omitempty" tstype:"Record<T, number>"` + "`" + ` }] ` + "`" + `json:"f"` + "`" + ` }
type Lists[T ~int | ~string] struct { F Box[*struct { P any ` + "`" + `json:"p,omitempty" tstype:"readonly T[]"` + "`" + ` }] ` + "`" + `json:"f"` + "`" + ` }
type Counts[T ~int] struct { F Box[*struct { P any ` + "`" + `json:"p,omitempty" tstype:"Record<T, number>"` + "`" + ` }] ` + "`" + `json:"f"` + "`" + ` }
type Event[P any] = struct { Payload any ` + "`" + `json:"payload,omitempty" tstype:"P"` + "`" + ` }
type SlugBox = Box[Event[Slug]]
type Input struct {
    ID Box[*ID[Slug]] ` + "`" + `json:"id"` + "`" + `
    Page Page[ID[Slug]] ` + "`" + `json:"page"` + "`" + `
    Key Box[*Key[Slug]] ` + "`" + `json:"key"` + "`" + `
    Either Box[*Either[Slug]] ` + "`" + `json:"either"` + "`" + `
    Slugs Slugs[Slug] ` + "`" + `json:"slugs"` + "`" + `
    Counts Counts[int] ` + "`" + `json:"counts"` + "`" + `
    Lists Lists[Slug] ` + "`" + `json:"lists"` + "`" + `
    Rows [2]SlugBox ` + "`" + `json:"rows"` + "`" + `
}`, "check.ts": `import type { output } from 'zod';
import type { Equal } from './assertions';
import type { InputSchema } from './schemas';
import type { Input } from './trpc';
export const checks: [
  Equal<Input['id'], { value?: string }>,
  Equal<Input['page'], { items: string[]; after?: string }>,
  Equal<output<typeof InputSchema>['page'], Input['page']>,
  Equal<Input['key'], { value?: { of: Record<string, number> } }>,
  Equal<Input['either'], { value?: { by: Record<string | number, number> } }>,
  Equal<Input['slugs'], { f: { value?: { p?: Record<string | number, number> } } }>,
  Equal<Input['counts'], Input['slugs']>,
  Equal<Input['lists'], { f: { value?: { p?: readonly (string | number)[] } } }>,
  Equal<Input['rows'], { value: { payload?: string } }[]>,
] = [true, true, true, true, true, true, true, true, true];
`})
		pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
		metas := make(map[string]typemap.TypeMeta)
		for _, alias := range []string{"ID", "Key", "Either", "Event", "SlugBox"} {
			metas["example.com/fixture."+alias] = typemap.TypeMeta{IsAlias: true}
		}
		mapper := typemap.NewMapper(metas)
		input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
		writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
		assertTypeScriptCompiles(t, dir, "check.ts")
	})
}

// TypeScript resolves the arguments of an alias at once. A declared pointer to
// an instance of one, such as type P *List[P], says what the instance stands
// for, or the alias would refer to itself in a circle.
func TestRecursivePointersToInstancesCompile(t *testing.T) {
	t.Parallel()
	forEachStyle(t, func(t *testing.T, mini bool) {
		dir := t.TempDir()
		symlinkNodeModules(t, dir)
		writeTestSources(t, dir, map[string]string{"fixture.go": `package fixture
type L[T any] []T
type P *L[P]
type M[V any] map[string]V
type PM *M[PM]
type Wrap[T any] = struct { V T ` + "`" + `json:"v"` + "`" + `; N int ` + "`" + `json:"n"` + "`" + ` }
type PW *Wrap[PW]
type Page[T any] []T
type Tree[T any] *Page[Tree[T]]
type LP = L[PL]
type PL *LP
type AL[T any] = L[T]
type PA *AL[PA]
type Q[T any] *struct { N Q[T] ` + "`" + `json:"n"` + "`" + `; V T ` + "`" + `json:"v"` + "`" + ` }
type PQ *Q[PQ]
type Tagged[T any] []struct { V T ` + "`" + `json:"v"` + "`" + `; X any ` + "`" + `json:"x,omitempty" tstype:"T" zod_omit:"true"` + "`" + ` }
type PT *Tagged[PT]
type State string
const ( On State = "on"; Off State = "off" )
type ME[V any] map[State]V
type PE *ME[PE]
type QR[T any] *struct { N QR[T] ` + "`" + `json:"n"` + "`" + `; R []T ` + "`" + `json:"r"` + "`" + `; X any ` + "`" + `json:"x,omitempty" tstype:"T" zod_omit:"true"` + "`" + ` }
type PR *QR[PR]
type AQ = QR[PZ]
type PZ *AQ
type G[T any] *struct { N G[T] ` + "`" + `json:"n"` + "`" + `; B QR[G[T]] ` + "`" + `json:"b"` + "`" + ` }
type H[T any] *QR[H[T]]
type Input struct {
    P P ` + "`" + `json:"p,omitempty"` + "`" + `
    Map PM ` + "`" + `json:"map,omitempty"` + "`" + `
    Wrap PW ` + "`" + `json:"wrap,omitempty"` + "`" + `
    Tree Tree[int8] ` + "`" + `json:"tree,omitempty"` + "`" + `
    Alias PL ` + "`" + `json:"alias,omitempty"` + "`" + `
    Aliases PA ` + "`" + `json:"aliases,omitempty"` + "`" + `
    Pointer PQ ` + "`" + `json:"pointer,omitempty"` + "`" + `
    Kept PR ` + "`" + `json:"kept,omitempty"` + "`" + `
    KeptAlias PZ ` + "`" + `json:"keptAlias,omitempty"` + "`" + `
    Generic H[string] ` + "`" + `json:"generic,omitempty"` + "`" + `
    Inner G[int] ` + "`" + `json:"inner,omitempty"` + "`" + `
    Tagged PT ` + "`" + `json:"tagged,omitempty"` + "`" + `
    Enum PE ` + "`" + `json:"enum,omitempty"` + "`" + `
}`, "check.ts": `import type { Equal } from './assertions';
import { InputSchema } from './schemas';
import type { H, Input, P, PM, PR, PW, Tree } from './trpc';
export const checks: [
  Equal<P, (P | null)[]>,
  Equal<PM, { [key: string]: PM | null }>,
  Equal<PW, { v?: PW; n: number }>,
  Equal<Tree<number>, (Tree<number> | null)[]>,
  Equal<PR['r'], (PR | null)[]>,
  Equal<PR['x'], PR | undefined>,
  Equal<H<string>['r'], (H<string> | null)[]>,
] = [true, true, true, true, true, true, true];
const input: Input = { p: [[], [[], null]], map: { a: { b: {}, c: null } }, wrap: { n: 1, v: { n: 2 } }, tree: [[]], kept: { r: [{ r: [] }] }, enum: { on: { off: {} } } };
const parsed: Input = InputSchema.parse(input);
void parsed;
for (const invalid of [{ p: [[1]] }, { map: { a: { b: 1 } } }, { wrap: { n: 1, v: { n: 'x' } } }, { tree: [['x']] }, { kept: { r: [{ r: 1 }] } }]) {
  if (InputSchema.safeParse(invalid).success) throw new Error('not validated: ' + JSON.stringify(invalid));
}
`})
		pkg := parseFixture(t, "example.com/fixture", filepath.Join(dir, "fixture.go"))
		metas := map[string]typemap.TypeMeta{"example.com/fixture.State": {ConstValues: []string{`"on"`, `"off"`}}}
		for _, alias := range []string{"Wrap", "LP", "AL", "AQ"} {
			metas["example.com/fixture."+alias] = typemap.TypeMeta{IsAlias: true}
		}
		mapper := typemap.NewMapper(metas)
		input := mapper.Resolve(mapper.Tree(pkg.Scope().Lookup("Input").Type()))
		writeStaticContract(t, dir, mini, []codegen.ProcEntry{{Path: "save", ProcType: "mutation", Input: input, Output: typemap.Prim{Name: "string"}}}, mapper.Defs(), codegen.ZodOptions{})
		assertTypeScriptCompiles(t, dir, "check.ts")
		runTypeScript(t, dir, "check.ts")
	})
}
