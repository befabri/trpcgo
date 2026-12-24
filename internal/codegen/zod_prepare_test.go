package codegen

import (
	"bytes"
	"go/importer"
	"go/token"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/zodconfig"
)

func numericGenericDefinitions() []typemap.TypeDef {
	return []typemap.TypeDef{{
		Name: "Box", Kind: typemap.TypeDefInterface, TypeParams: []string{"T"},
		Fields: []typemap.Field{{Name: "value", Tree: typemap.Param{Name: "T"}}},
		Specializations: []typemap.TypeDef{
			{Name: "BoxInt8", Kind: typemap.TypeDefInterface, Instance: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}}, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int8"}}, Name: "value"}}},
			{Name: "BoxInt16", Kind: typemap.TypeDefInterface, Instance: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}}, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int16"}}, Name: "value"}}},
		},
	}}
}

func TestZodRejectsUnresolvedProcedure(t *testing.T) {
	var out bytes.Buffer
	input := typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}}
	err := WriteZodSchemas(&out, []ProcEntry{{Path: "create", Input: input}}, numericGenericDefinitions(), typemap.ZodStandard, ZodOptions{})
	if err == nil || !strings.Contains(err.Error(), `procedure "create" input`) || out.Len() != 0 {
		t.Fatalf("missing concrete type: %v, %s", err, out.String())
	}
}

func TestZodSpecializationUsesConcreteNestedMetadata(t *testing.T) {
	defs := append(numericGenericDefinitions(), typemap.TypeDef{
		Name: "Input", Kind: typemap.TypeDefInterface,
		Fields: []typemap.Field{{Tree: typemap.Object{Fields: []typemap.Field{
			{Name: "narrow", Tree: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}, Zod: typemap.Ref{ID: "BoxInt8"}}},
			{Name: "wide", Tree: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}, Zod: typemap.Ref{ID: "BoxInt16"}}},
		}}, Name: "details",
		}},
	})
	procs := []ProcEntry{{Path: "input", Input: typemap.Ref{ID: "Input"}}, {Path: "narrow", Input: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}, Zod: typemap.Ref{ID: "BoxInt8"}}}, {Path: "wide", Input: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}, Zod: typemap.Ref{ID: "BoxInt16"}}}}
	for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
		var output bytes.Buffer
		if err := WriteZodSchemas(&output, procs, defs, style, ZodOptions{}); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"narrow: BoxInt8Schema", "wide: BoxInt16Schema", "z.gte(-128)", "z.gte(-32768)"} {
			if !strings.Contains(output.String(), want) {
				t.Errorf("concrete metadata lost %q:\n%s", want, output.String())
			}
		}
	}
	if typemap.Print(procs[1].Input) != "Box<number>" || typemap.Print(defs[1].Fields[0].Go().Inline.Fields[0].Tree) != "Box<number>" {
		t.Fatal("schema specialization mutated the public TypeScript definitions")
	}
}

func TestZodAmbiguousOutputTypesDoNotBlockInputs(t *testing.T) {
	defs := append(numericGenericDefinitions(),
		typemap.TypeDef{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "value", Tree: typemap.Prim{Name: "string"}}}},
		typemap.TypeDef{Name: "Output", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Name: "box", Tree: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "number"}}}}}},
	)
	var output bytes.Buffer
	if err := WriteZodSchemas(&output, []ProcEntry{{Path: "create", Input: typemap.Ref{ID: "Input"}, Output: typemap.Ref{ID: "Output"}}}, defs, typemap.ZodStandard, ZodOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "BoxInt8Schema") || strings.Contains(output.String(), "BoxInt16Schema") || !strings.Contains(output.String(), "InputSchema") {
		t.Fatalf("unexpected schema reachability: %s", output.String())
	}
}

// Inherited fields must sit where their embedded Go field is declared: the
// generated case-insensitive key matcher picks the first field in that order,
// as encoding/json does.
func TestExpandZodInheritanceKeepsGoFieldOrder(t *testing.T) {
	base := typemap.TypeDef{Name: "Emb", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Name: "ab"}}}
	own := []typemap.Field{{Tree: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int"}}, Name: "aB"}, {Tree: typemap.Array{Elem: typemap.Prim{Name: "number"}, Go: &typemap.GoInfo{GoKind: "array"}}, Name: "arr"}}
	for _, tc := range []struct {
		name      string
		extendsAt []int
		want      []string
	}{
		{name: "declared between own fields", extendsAt: []int{1}, want: []string{"aB", "ab", "arr"}},
		{name: "declared last", extendsAt: []int{2}, want: []string{"aB", "arr", "ab"}},
		{name: "legacy metadata places bases first", want: []string{"ab", "aB", "arr"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defs := map[string]typemap.TypeDef{
				"Emb":   base,
				"Outer": {Name: "Outer", Kind: typemap.TypeDefInterface, Fields: slices.Clone(own), Bases: []typemap.Extend{{Base: typemap.Ref{ID: "Emb"}}}, ExtendsAt: tc.extendsAt},
			}
			expanded, err := expandZodInheritance(defs, map[string]bool{"Outer": true, "Emb": true})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, field := range expanded["Outer"].Fields {
				got = append(got, field.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("field order = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestZodScopeErrorsBeforeOutput(t *testing.T) {
	field := func(tree typemap.Type, kind, tag string) typemap.Field {
		return typemap.Field{Tree: typemap.WithGo(tree, typemap.GoInfo{GoKind: kind}), Name: "value", Validate: typemap.ParseValidateTag("validate:" + strconv.Quote(tag))}
	}
	for _, tc := range []struct {
		name    string
		field   typemap.Field
		path    string
		message string
	}{
		{"missing dive type", field(nil, "slice", "dive"), "Input.value", "dive requires concrete Go type metadata"},
		{"dive scalar", field(typemap.Prim{Name: "string"}, "string", "dive,min=1"), "Input.value", "dive requires"},
		{"dive past bytes", field(typemap.Prim{Name: "string"}, "[]byte", "dive,dive"), "Input.value[]", "dive requires an array, slice or map, got number"},
		{"dive past a reference without elements", field(typemap.Ref{ID: "Forest"}, "slice", "dive,dive"), "Input.value[]", "dive requires concrete Go element metadata"},
		{"rule past a reference without elements", field(typemap.Ref{ID: "Forest"}, "slice", "dive,min=1"), "Input.value[]", "dive requires concrete Go element metadata"},
		{"keys past a reference without keys", field(typemap.Ref{ID: "Tree"}, "map", "dive,keys,dive,endkeys"), "Input.value{key}", "keys requires concrete Go key metadata"},
		{"keys array", field(typemap.Array{Elem: typemap.Prim{Name: "string"}}, "slice", "dive,keys,min=1,endkeys"), "Input.value", "keys/endkeys requires a map"},
		{"unclosed keys", field(typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Prim{Name: "string"}}, "map", "dive,keys,min=1"), "Input.value", "endkeys"},
		{"misplaced endkeys", field(typemap.Prim{Name: "string"}, "string", "endkeys"), "Input.value", "endkeys"},
		{"nested field path", field(typemap.Prim{Name: "string"}, "string", "eqfield=Parent.Name"), "Input.value", "nested field references"},
		{"indexed field path", field(typemap.Prim{Name: "string"}, "string", "eqfield=Items[0]"), "Input.value", "nested field references"},
		{"nested path in OR", field(typemap.Prim{Name: "string"}, "string", "email|eqfield=Parent.Name"), "Input.value", "nested field references"},
		{"empty rule", field(typemap.Prim{Name: "string"}, "string", "min=1,,max=3"), "Input.value", "empty validation rule"},
		{"empty OR branch", field(typemap.Prim{Name: "string"}, "string", "email|"), "Input.value", "empty validation rule"},
		{"implicit anonymous element", typemap.Field{Tree: typemap.Array{Elem: typemap.Object{Fields: []typemap.Field{
			{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "bad", Validate: []typemap.ValidateRule{{Tag: "dive"}}},
		}, Go: &typemap.GoInfo{GoKind: "struct"}}, Go: &typemap.GoInfo{GoKind: "slice"}},

			Name: "value",
		}, "Input.value[].bad", "dive requires"},
		{"composite uniqueness", typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Ref{ID: "Item", Go: &typemap.GoInfo{GoKind: "struct"}}, Go: &typemap.GoInfo{GoKind: "map"}}, Name: "value", Validate: []typemap.ValidateRule{{Tag: "unique"}}}, "Input.value", "unique"},
		{"__proto__ key", typemap.Field{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "__proto__"}, "Input.__proto__", "Zod skips"},
		{"omitted __proto__ key", typemap.Field{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "__proto__", ZodOmit: true}, "Input.__proto__", "Zod skips"},
		{"unsupported float map key", typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "float64"}}, Value: typemap.Prim{Name: "string"}, Go: &typemap.GoInfo{GoKind: "map"}}, Name: "value"}, "Input.value{key}", "encoding/json does not read a map key of kind"},
		{"unsupported pointer map key", typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "int", IsPointer: true}}, Value: typemap.Prim{Name: "string"}, Go: &typemap.GoInfo{GoKind: "map"}}, Name: "value"}, "Input.value{key}", "encoding/json does not read a map key of kind"},
		{"unsupported nested float map key", typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Value: typemap.Record{Key: typemap.Prim{Name: "number", Go: &typemap.GoInfo{GoKind: "float32"}}, Value: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Go: &typemap.GoInfo{GoKind: "map"}}, Go: &typemap.GoInfo{GoKind: "map"}}, Name: "value"}, "Input.value[]{key}", "encoding/json does not read a map key of kind"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
				var out bytes.Buffer
				err := WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, []typemap.TypeDef{{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{tc.field}}}, style, ZodOptions{})
				if err == nil || !strings.Contains(err.Error(), tc.path) || !strings.Contains(err.Error(), tc.message) {
					t.Fatalf("error = %v, want path %q and %q", err, tc.path, tc.message)
				}
				if out.Len() != 0 {
					t.Fatalf("invalid schema wrote partial output: %s", out.String())
				}
			}
		})
	}
}

func TestZodScopeTraversalStopsAtNamedReference(t *testing.T) {
	// Recursion ends at a reference. A dive into a named map still checks
	// its underlying key type before reaching that reference.
	key := typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}
	child := typemap.Ref{ID: "Recursive", Go: &typemap.GoInfo{GoKind: "map", Key: key, Element: typemap.Ref{ID: "Recursive"}}}
	field := typemap.Field{Name: "value", Tree: typemap.Record{Key: key, Value: child, Go: &typemap.GoInfo{GoKind: "map"}}}
	defs := map[string]typemap.TypeDef{"Input": {Fields: []typemap.Field{field}}}
	if err := validateZodScopes([]string{"Input"}, defs, false); err != nil {
		t.Fatal(err)
	}
	defs["Input"].Fields[0].Validate = typemap.ParseValidateTag(`validate:"dive,dive,keys,dive,endkeys"`)
	if err := validateZodScopes([]string{"Input"}, defs, false); err == nil || !strings.Contains(err.Error(), "Input.value[]{key}") || !strings.Contains(err.Error(), "dive requires") {
		t.Fatalf("explicit nested scope was skipped: %v", err)
	}
}

func TestZodScopeTraversalChecksUnannotatedNestedTypes(t *testing.T) {
	// Nil descriptors do not identify a cycle. All levels of a manually supplied
	// TypeScript container still need checking, even without validate:dive.
	field := typemap.Field{Tree: typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Record{Key: typemap.Prim{Name: "string"}, Value: typemap.Array{Elem: typemap.Ref{ID: "Box", Args: []typemap.Type{typemap.Prim{Name: "string"}}}}}, Go: &typemap.GoInfo{GoKind: "map"}}, Name: "value"}
	defs := map[string]typemap.TypeDef{"Input": {Kind: typemap.TypeDefInterface, Fields: []typemap.Field{field}}}
	err := validateZodScopes([]string{"Input"}, defs, false)
	if err == nil || !strings.Contains(err.Error(), "Input.value[][][]") || !strings.Contains(err.Error(), "requires concrete Go type metadata") {
		t.Fatalf("nested type validation was skipped: %v", err)
	}
}

func TestZodConfigurationErrorsBeforeOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config zodconfig.Config
		tag    string
		want   string
	}{
		{name: "strict unsupported", config: zodconfig.Config{Strict: true}, tag: `validate:"businessRule"`, want: "Input.value: rule \"businessRule\" has no client counterpart"},
		{name: "strict invalid", config: zodconfig.Config{Strict: true}, tag: `validate:"min=no"`, want: "cannot validate Go kind string"},
		{name: "custom kind", config: zodconfig.Config{Rules: map[string]zodconfig.Rule{"even": {Predicate: "v => true", GoKinds: []string{"int"}}}}, tag: `validate:"even"`, want: "cannot validate Go kind string"},
		{name: "alias OR", config: zodconfig.Config{Aliases: map[string]string{"bounded": "min=2"}}, tag: `validate:"bounded|eq=x"`, want: "alias \"bounded\" must be a complete rule"},
		{name: "alias param", config: zodconfig.Config{Aliases: map[string]string{"bounded": "min=2"}}, tag: `validate:"bounded=4"`, want: "alias \"bounded\" must be a complete rule"},
		{name: "unknown struct", config: zodconfig.Config{StructRules: map[string][]zodconfig.StructRule{"Typo": {{Predicate: "v => true"}}}}, want: "must identify one generated Go type"},
		{name: "import collision", config: zodconfig.Config{Imports: map[string]string{"InputSchema": "./validators"}}, want: "conflicts with a generated schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program, err := typemap.CompileValidation(tc.config)
			if err != nil {
				t.Fatal(err)
			}
			field := typemap.Field{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "value"}
			typemap.ApplyValidation(&field, tc.tag, program)
			var out bytes.Buffer
			err = WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, []typemap.TypeDef{{Name: "Input", ID: "pkg.Input", PkgPath: "pkg", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{field}}}, typemap.ZodStandard, ZodOptions{Validation: program})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
			if out.Len() != 0 {
				t.Fatalf("wrote partial schema: %s", out.String())
			}
		})
	}
}

// Every run on types with several mistakes reports the same one.
func TestZodPreparationReportsTheFirstMistake(t *testing.T) {
	defs, reachable := make(map[string]typemap.TypeDef), make(map[string]bool)
	for _, name := range []string{"A", "B", "C"} {
		defs[name] = typemap.TypeDef{Name: name, Kind: typemap.TypeDefInterface, Bases: []typemap.Extend{{Base: typemap.Ref{ID: name}}}}
		reachable[name] = true
	}
	for range 20 {
		if _, err := expandZodInheritance(defs, reachable); err == nil || err.Error() != `cyclic Zod inheritance at "A"` {
			t.Fatalf("the error is %v, want the one for A", err)
		}
		config := zodconfig.Config{Imports: map[string]string{"BSchema": "./b", "ASchema": "./a"}}
		if _, err := resolveZodStructRules(config, defs, reachable); err == nil || !strings.Contains(err.Error(), `"ASchema"`) {
			t.Fatalf("the error is %v, want the one for ASchema", err)
		}
	}
}

func TestZodExplicitServerOnlyRule(t *testing.T) {
	c := zodconfig.Config{Strict: true, Rules: map[string]zodconfig.Rule{"database": {ServerOnly: true}}}
	p, err := typemap.CompileValidation(c)
	if err != nil {
		t.Fatal(err)
	}
	f := typemap.Field{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "value"}
	typemap.ApplyValidation(&f, `validate:"database"`, p)
	var out bytes.Buffer
	if err := WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, []typemap.TypeDef{{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{f}}}, typemap.ZodStandard, ZodOptions{Validation: p}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "server-only: database") {
		t.Fatalf("server-only rule lost its diagnostic:\n%s", out.String())
	}
}

func TestZodStructRuleUsesQualifiedIdentity(t *testing.T) {
	config := zodconfig.Config{StructRules: map[string][]zodconfig.StructRule{"example.org/api.Input": {{Predicate: "data => data.value === 'ok'"}}}}
	program, err := typemap.CompileValidation(config)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "ApiInput"}}}, []typemap.TypeDef{{Name: "ApiInput", ID: "example.org/api.Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "value"}}}}, typemap.ZodMini, ZodOptions{Validation: program})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "data.value === 'ok'") {
		t.Fatal("qualified struct rule was not emitted")
	}
}

// Functions of a package can declare types of one name. A rule for that name that
// reached one of them alone would leave the others to the server without a word.
func TestZodStructRuleNamesOneType(t *testing.T) {
	defs, inputs := make(map[string]typemap.TypeDef), make(map[string]bool)
	declare := func(name, goName, id string, input bool) {
		defs[name] = typemap.TypeDef{Name: name, ID: id, GoName: goName, PkgPath: "x/api", Kind: typemap.TypeDefInterface}
		inputs[name] = input
	}
	declare("Range", "x/api.Range", "x/api.Range", true)
	declare("Range2", "x/api.Range", "x/api.Range in f", true)
	declare("Span", "x/api.Span", "x/api.Span in f", true)
	declare("Span2", "x/api.Span", "x/api.Span in g", true)
	declare("Sent", "x/api.Sent", "x/api.Sent in f", false)
	declare("Sent2", "x/api.Sent", "x/api.Sent in g", true)
	declare("Page_1", "x/api.Page[x/api.Span]", "x/api.Page[x/api.Span in f]", true)
	declare("Page_2", "x/api.Page[x/api.Span]", "x/api.Page[x/api.Span in g]", true)
	for key, want := range map[string]string{
		"Range": "Range", "x/api.Range": "Range", "Range2": "Range2", "x/api.Range2": "Range2",
		"Span": "matched Span and Span2", "x/api.Span": "matched Span and Span2", "Span2": "Span2",
		"Sent": "Sent2", "x/api.Sent": "Sent2",
		"Page_1": "Page_1", "x/api.Page[x/api.Span]": "matched Page_1 and Page_2",
		"api.Range": "matched none",
	} {
		rules, err := resolveZodStructRules(zodconfig.Config{StructRules: map[string][]zodconfig.StructRule{key: {{Predicate: "v => true"}}}}, defs, inputs)
		got := strings.Join(slices.Sorted(maps.Keys(rules)), " and ")
		if err != nil {
			_, got, _ = strings.Cut(strings.TrimSuffix(err.Error(), ")"), "(")
		}
		if got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
}

func TestCustomPredicateHoistingClonesMetadata(t *testing.T) {
	config := zodconfig.Config{Rules: map[string]zodconfig.Rule{"safe": {Predicate: "check.safe"}}, Imports: map[string]string{"check": "./rules"}, StructRules: map[string][]zodconfig.StructRule{"Input": {{Predicate: "data.struct", Path: []string{"value"}}}}}
	config.Imports["data"] = "./rules"
	program, err := typemap.CompileValidation(config)
	if err != nil {
		t.Fatal(err)
	}
	field := typemap.Field{Tree: typemap.Prim{Name: "string", Go: &typemap.GoInfo{GoKind: "string"}}, Name: "value", Optional: true}
	typemap.ApplyValidation(&field, `validate:"safe"`, program)
	defs := []typemap.TypeDef{{Name: "Input", Kind: typemap.TypeDefInterface, Fields: []typemap.Field{field}}}
	before := typemap.ResolveTypeDef(defs[0], nil)
	configBefore := config.Clone()
	var first, second bytes.Buffer
	for _, output := range []*bytes.Buffer{&first, &second} {
		if err := WriteZodSchemas(output, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, defs, typemap.ZodStandard, ZodOptions{Validation: program}); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(defs[0], before) || !reflect.DeepEqual(config, configBefore) {
		t.Fatal("schema generation mutated mapper metadata or caller configuration")
	}
	if first.String() != second.String() {
		t.Fatal("repeated schema generation changed predicate bindings")
	}
	if strings.Count(first.String(), "check.safe") != 1 || strings.Count(first.String(), "data.struct") != 1 {
		t.Fatalf("original predicate expressions were not hoisted once:\n%s", first.String())
	}
	if !strings.Contains(first.String(), "const $goCustomPredicate0: () => (...args: any[]) => unknown = () => (check.safe)") {
		t.Fatalf("predicate did not retain module scope:\n%s", first.String())
	}
}

// taggedInput returns the declarations of a struct type Input whose one field
// has the type and the validate tag given.
func taggedInput(t types.Type, tag string, program *typemap.ValidationProgram) []typemap.TypeDef {
	mapper := typemap.NewMapper(nil)
	mapper.SetValidation(program)
	value := types.NewField(token.NoPos, nil, "Value", t, false)
	name := types.NewTypeName(token.NoPos, types.NewPackage("fixture", "fixture"), "Input", nil)
	mapper.Tree(types.NewNamed(name, types.NewStruct([]*types.Var{value}, []string{"json:\"value\" validate:" + strconv.Quote(tag)}), nil))
	return mapper.Defs()
}

// importedType returns a type of the standard library.
func importedType(t *testing.T, pkg, name string) types.Type {
	t.Helper()
	imported, err := importer.Default().Import(pkg)
	if err != nil {
		t.Fatal(err)
	}
	return imported.Scope().Lookup(name).Type()
}

func TestZodRejectsValidatorKindPanics(t *testing.T) {
	collections := []string{"oneof=1", "lowercase", "uppercase", "url"}
	for _, tc := range []struct {
		kind  string
		typ   types.Type
		rules []string
	}{
		{"float32", types.Typ[types.Float32], []string{"oneof=1 2"}},
		{"float64", types.Typ[types.Float64], []string{"oneof=1 2"}},
		{"bool", types.Typ[types.Bool], []string{"oneof=1", "min=1", "max=1", "len=1", "gt=1", "gte=1", "lt=1", "lte=1", "lowercase", "uppercase", "url"}},
		{"struct", types.NewStruct(nil, nil), []string{"oneof=1", "min=1", "max=1", "len=1", "gt=1", "gte=1", "lt=1", "lte=1", "eq=1", "ne=1", "lowercase", "uppercase", "url"}},
		{"time.Time", importedType(t, "time", "Time"), []string{"oneof=1", "len=1", "eq=1", "ne=1", "lowercase", "uppercase", "url"}},
		{"slice", types.NewSlice(types.Typ[types.Int]), collections},
		{"array", types.NewArray(types.Typ[types.Int], 1), collections},
		{"map", types.NewMap(types.Typ[types.String], types.Typ[types.Int]), collections},
		{"[]byte", types.NewSlice(types.Typ[types.Byte]), collections},
	} {
		for _, rule := range tc.rules {
			t.Run(tc.kind+"/"+rule, func(t *testing.T) {
				for _, scope := range []string{"field", "pointer", "dive", "nested dive", "OR", "omission", "alias"} {
					t.Run(scope, func(t *testing.T) {
						typ, tag, path := tc.typ, rule, "Input.value"
						config := zodconfig.Config{}
						switch scope {
						case "pointer":
							typ = types.NewPointer(types.NewPointer(typ))
						case "dive":
							typ = types.NewSlice(types.NewPointer(typ))
							tag, path = "dive,"+rule, path+"[]"
						case "nested dive":
							typ = types.NewMap(types.Typ[types.String], types.NewSlice(typ))
							tag, path = "dive,dive,"+rule, path+"[][]"
						case "OR":
							tag = "required|" + rule
						case "omission":
							tag = "omitempty," + rule
						case "alias":
							config.Aliases = map[string]string{"choice": rule}
							tag = "choice"
						}
						kind := tc.kind
						if kind == "[]byte" {
							kind = "slice"
						}
						name, _, _ := strings.Cut(rule, "=")
						assertValidatorPanic(t, typ, tag, path+": rule "+strconv.Quote(name)+" panics in validator on Go kind "+kind, config)
					})
				}
			})
		}
	}
	// Key rules must use the key kind rather than the map or value kind.
	assertValidatorPanic(t, types.NewMap(types.Typ[types.Int], types.Typ[types.String]),
		"dive,keys,lowercase,endkeys", `Input.value{key}: rule "lowercase" panics in validator on Go kind int`, zodconfig.Config{})
}

// assertValidatorPanic checks that no schema is written for a field whose rule
// would panic on the server.
func assertValidatorPanic(t *testing.T, typ types.Type, tag, want string, config zodconfig.Config) {
	t.Helper()
	for _, strict := range []bool{false, true} {
		config.Strict = strict
		program, err := typemap.CompileValidation(config)
		if err != nil {
			t.Fatal(err)
		}
		defs := taggedInput(typ, tag, program)
		for _, style := range []typemap.ZodStyle{typemap.ZodStandard, typemap.ZodMini} {
			var out bytes.Buffer
			err := WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, defs, style, ZodOptions{Validation: program})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("strict=%v style=%v: error=%v, want %q", strict, style, err, want)
			}
			if out.Len() != 0 {
				t.Fatalf("generation error wrote partial output: %s", out.String())
			}
		}
	}
}

// Safe Go rules without a Zod translation must retain the default-mode comment
// and strict-mode error. In particular time comparisons must not be mistaken
// for ordinary struct panics, nor json.Number for a numeric oneof.
func TestZodKeepsSafeUntranslatedKinds(t *testing.T) {
	timeType := importedType(t, "time", "Time")
	namedTime := types.NewNamed(types.NewTypeName(token.NoPos, types.NewPackage("fixture", "fixture"), "Clock", nil), timeType.Underlying(), nil)
	for _, tc := range []struct {
		typ types.Type
		tag string
	}{
		{types.NewSlice(types.Typ[types.Int]), "eq=1"},
		{types.NewMap(types.Typ[types.String], types.Typ[types.Int]), "ne=1"},
		{timeType, "gt"},
		{timeType, "min=1"},
		{namedTime, "max=1"},
		{types.Typ[types.Int], "email"},
	} {
		for _, strict := range []bool{false, true} {
			program, err := typemap.CompileValidation(zodconfig.Config{Strict: strict})
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, taggedInput(tc.typ, tc.tag, program), typemap.ZodStandard, ZodOptions{Validation: program})
			if strict {
				if err == nil || !strings.Contains(err.Error(), "cannot validate Go kind") || out.Len() != 0 {
					t.Errorf("strict %s on %s: error=%v, output length=%d", tc.tag, tc.typ, err, out.Len())
				}
			} else if err != nil || !strings.Contains(out.String(), "invalid zod params:") {
				t.Errorf("default %s on %s: error=%v; missing unsupported translation comment", tc.tag, tc.typ, err)
			}
		}
	}
	for _, typ := range []types.Type{types.Typ[types.Int], types.Typ[types.String], importedType(t, "encoding/json", "Number")} {
		var out bytes.Buffer
		if err := WriteZodSchemas(&out, []ProcEntry{{Input: typemap.Ref{ID: "Input"}}}, taggedInput(typ, "oneof=1 2", nil), typemap.ZodStandard, ZodOptions{}); err != nil {
			t.Errorf("valid oneof on %s: %v", typ, err)
		}
	}
}
