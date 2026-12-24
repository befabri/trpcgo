package analysis_test

import (
	"fmt"
	"go/types"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/befabri/trpcgo/internal/analysis"
	"golang.org/x/tools/go/packages"
)

// A registration that has a parser on some calls only has no one type.
func TestAnalyzeReportsOptionsThatDiffer(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "flow.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func branches(r *trpcgo.Router, dev bool) {
	var option Option
	if !dev {
		option = Public
	}
	trpcgo.MustVoidQuery(r, "branch.nil", get, option) // want: parser
	base := trpcgo.Procedure()
	if !dev {
		base = base.With(Public)
	}
	trpcgo.MustVoidQuery(r, "branch.base", get, base) // want: parser
	either := trpcgo.Procedure(trpcgo.OutputParser(name))
	if dev {
		either = Public
	}
	trpcgo.MustVoidQuery(r, "branch.either", get, either) // want: parser at api.go:25:38 and at flow.go:16:36
}

func called(r *trpcgo.Router, base Builder) {
	trpcgo.MustVoidQuery(r, "called.twice", get, base) // want: parser
}

func callers(a, b *trpcgo.Router) {
	called(a, Public)
	called(b, trpcgo.Procedure())
}

func pick(dev bool) Option {
	if dev {
		return trpcgo.Use(same)
	}
	return Public
}

func replaced(option Option) Option {
	if option == nil {
		option = Public
	}
	return option
}

func recursive(option Option, n int) Option {
	if n == 0 {
		return option
	}
	return recursive(trpcgo.Use(same), n-1)
}

func mutual(option Option, n int) Option {
	return other(option, n)
}

func other(option Option, n int) Option {
	if n == 0 {
		return option
	}
	return mutual(trpcgo.Use(same), n-1)
}

var last Option = trpcgo.Use(same)

// previous returns the option of the call before.
func previous(option Option) Option {
	before := last
	last = option
	return before
}

func results(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "result.recursive", get, recursive(Public, 1)) // want: parser
	trpcgo.MustVoidQuery(r, "result.mutual", get, mutual(Public, 1)) // want: parser
	previous(Public)
	trpcgo.MustVoidQuery(r, "result.previous", get, previous(trpcgo.Use(same))) // want: parser
	trpcgo.MustVoidQuery(r, "result.replaced", get, replaced(trpcgo.Use(same))) // want: parser
	trpcgo.MustVoidQuery(r, "result.either", get, pick(true)) // want: parser
}

var initialized Builder

func init() { initialized = Public }

type server struct{ public, viewer Builder }

func (s server) register(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "field.public", get, s.public) // want: parser
	trpcgo.MustVoidQuery(r, "field.viewer", get, s.viewer)
	trpcgo.MustVoidQuery(r, "variable.init", get, initialized) // want: parser
}

var _ = server{public: Public, viewer: trpcgo.Procedure()}

type positional struct{ public, viewer Builder }

func positions(r *trpcgo.Router) {
	p := positional{Public, trpcgo.Procedure()}
	trpcgo.MustVoidQuery(r, "position.public", get, p.public) // want: parser
	trpcgo.MustVoidQuery(r, "position.viewer", get, p.viewer)
}
`)})
}

// A parser that the generator cannot follow would leave the client with the type
// of the handler.
func TestAnalyzeReportsOptionsThatMayHoldAParser(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "lost.go": mayHold(`package api

import (
	"example.test/lib"
	"github.com/befabri/trpcgo"
)

type routes interface{ register(r *trpcgo.Router, option Option) }

type implementation struct{}

func (implementation) register(r *trpcgo.Router, option Option) {
	trpcgo.MustVoidQuery(r, "lost.interface", get, option) // want: parser
}

func (implementation) value(r *trpcgo.Router, option Option) {
	trpcgo.MustVoidQuery(r, "lost.method", get, option) // want: parser
}

func value(r *trpcgo.Router, option Option) {
	trpcgo.MustVoidQuery(r, "lost.value", get, option) // want: parser
}

func Exported(r *trpcgo.Router, option Option) {
	if option == nil {
		option = trpcgo.Use(same)
	}
	trpcgo.MustVoidQuery(r, "lost.uncalled", get, option) // want: parser
}

func again(r *trpcgo.Router, option Option) {
	again(r, option)
	trpcgo.MustVoidQuery(r, "lost.again", get, option) // want: parser
}

func pair() (Option, error) { return Public, nil }

func deferred() (option Option) {
	defer func() { option = Public }()
	return nil
}

func variadic(r *trpcgo.Router, options ...Option) {
	trpcgo.MustVoidQuery(r, "lost.variadic", get, options...) // want: parser
	trpcgo.MustVoidQuery(r, "lost.element", get, options[0]) // want: parser
	trpcgo.MustVoidQuery(r, "lost.base", get, trpcgo.Procedure(options...)) // want: parser
	for _, option := range options {
		trpcgo.MustVoidQuery(r, "lost.range", get, option) // want: parser
	}
}

func returned(r *trpcgo.Router) (option Option) {
	defer func() {
		trpcgo.MustVoidQuery(r, "lost.returned", get, option) // want: parser
	}()
	option = trpcgo.Use(same)
	return Public
}

type builder trpcgo.ProcedureBuilder

func (b *builder) register(r *trpcgo.Router) {
	if b == nil {
		b = (*builder)(trpcgo.Procedure())
	}
	trpcgo.MustVoidQuery(r, "lost.receiver", get, (*trpcgo.ProcedureBuilder)(b)) // want: parser
}

// Each variable has a value that can be followed, and one that cannot.
func partly(r *trpcgo.Router, options map[Option]Option) {
	var declared, _ = pair()
	assigned, key, value, twice := trpcgo.Use(same), trpcgo.Use(same), trpcgo.Use(same), Option(Public)
	if declared == nil {
		declared = trpcgo.Use(same)
		assigned, _ = pair()
		twice = options[nil]
	}
	for key, value = range options {
	}
	trpcgo.MustVoidQuery(r, "partly.declared", get, declared) // want: parser
	trpcgo.MustVoidQuery(r, "partly.assigned", get, assigned) // want: parser
	trpcgo.MustVoidQuery(r, "partly.key", get, key) // want: parser
	trpcgo.MustVoidQuery(r, "partly.value", get, value) // want: parser
	trpcgo.MustVoidQuery(r, "partly.twice", get, twice) // want: parser
}

type wrapped struct{ Option }

type other struct{ held Builder }

type held struct{ held Builder }

type named struct{ first Builder }

type aliased struct{ second Builder }

type alias = struct{ second Builder }

type generic[T any] struct{ third T }

type plain struct{ fourth Builder }

func unnamed[T any](value T) struct{ fourth T } { return struct{ fourth T }{value} }

func set(option *Option) { *option = Public }

func lost(r *trpcgo.Router, in chan Option, all map[string]Option, anything any) {
	var hidden routes = implementation{}
	hidden.register(r, Public)
	implementation{}.register(r, trpcgo.Use(same))
	method := implementation{}.value
	method(r, Public)
	implementation{}.value(r, trpcgo.Use(same))
	call := value
	call(r, Public)
	value(r, trpcgo.Use(same))

	trpcgo.MustVoidQuery(r, "lost.deferred", get, deferred()) // want: parser
	trpcgo.MustVoidQuery(r, "kept.after", get, Public, deferred()) // It has this parser or the same.
	trpcgo.MustVoidQuery(r, "lost.map", get, all["public"]) // want: parser
	trpcgo.MustVoidQuery(r, "kept.map", failure, all["public"]) // no User is an error
	trpcgo.MustVoidQuery(r, "lost.channel", get, <-in) // want: parser
	trpcgo.MustVoidQuery(r, "lost.assertion", get, anything.(Option)) // want: parser
	trpcgo.MustVoidQuery(r, "lost.wrapped", get, wrapped{Public}) // want: parser
	switch option := anything.(type) {
	case Option:
		if option == nil {
			option = trpcgo.Use(same)
		}
		trpcgo.MustVoidQuery(r, "lost.switch", get, option) // want: parser
	}
	pointed := trpcgo.Use(same)
	set(&pointed)
	trpcgo.MustVoidQuery(r, "lost.pointer", get, pointed) // want: parser
	func(option Option) {
		if option == nil {
			option = trpcgo.Use(same)
		}
		trpcgo.MustVoidQuery(r, "lost.closure", get, option) // want: parser
	}(Public)
	with := trpcgo.Procedure().With
	trpcgo.MustVoidQuery(r, "lost.with", get, with(Public)) // want: parser
	trpcgo.MustVoidQuery(r, "lost.expression", get, (*trpcgo.ProcedureBuilder).With(trpcgo.Procedure(), Public)) // want: parser
	trpcgo.MustVoidQuery(r, "lost.converted", get, held(other{Public}).held) // want: parser
	_ = held{trpcgo.Procedure()}
	first := named{trpcgo.Procedure()}
	first = struct{ first Builder }{Public}
	trpcgo.MustVoidQuery(r, "lost.unnamed", get, first.first) // want: parser
	second := aliased{trpcgo.Procedure()}
	second = alias{Public}
	trpcgo.MustVoidQuery(r, "lost.alias", get, second.second) // want: parser
	third := generic[Builder]{trpcgo.Procedure()}
	third = struct{ third Builder }{Public}
	trpcgo.MustVoidQuery(r, "lost.generic", get, third.third) // want: parser
	fourth := plain{trpcgo.Procedure()}
	fourth = unnamed(Public)
	trpcgo.MustVoidQuery(r, "lost.result", get, fourth.fourth) // want: parser
	trpcgo.MustVoidQuery(r, "lost.library", get, lib.NewBox(Public).Held) // want: parser
	_ = lib.Box[Builder]{Held: trpcgo.Procedure()}
}
`),
		// The generator reads no package that does not import trpcgo.
		"lib/lib.go": `package lib

type Box[T any] struct{ Held T }

func NewBox[T any](held T) Box[T] { return Box[T]{held} }
`})
}

// A dependency need not compile, and what it says of its options is unknown.
func TestAnalyzeReportsOptionsOfBrokenDependency(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "broken.go": mayHold(`package api

import (
	"example.test/lib"
	"github.com/befabri/trpcgo"
)

func broken(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "broken.conversion", get, lib.Conversion) // want: parser
	trpcgo.MustVoidQuery(r, "broken.result", get, lib.Result()) // want: parser
	trpcgo.MustVoidQuery(r, "broken.results", get, lib.Results()) // want: parser
	trpcgo.MustVoidQuery(r, "broken.fields", get, lib.Fields.Option) // want: parser
	trpcgo.MustVoidQuery(r, "broken.missing", get, lib.Missing) // want: parser
	trpcgo.MustVoidQuery(r, "broken.argument", get, lib.Argument)
	trpcgo.MustVoidQuery(r, "broken.slices", get, trpcgo.Procedure(lib.Slices...)) // want: parser
	trpcgo.MustVoidQuery(r, "broken.spread", get, lib.Spread) // want: parser
	trpcgo.MustVoidQuery(r, "broken.short", get, lib.Short) // want: parser
}
`), "vendor/example.test/lib/lib.go": `package lib

import "github.com/befabri/trpcgo"

type Options struct{ Option trpcgo.ProcedureOption }

var Conversion trpcgo.ProcedureOption = trpcgo.ProcedureOption()

func Result() trpcgo.ProcedureOption { return }

func Results() trpcgo.ProcedureOption { return trpcgo.Use(), missing() }

func Results() {}

var Fields = Options{missing, 1, 2}

var Missing trpcgo.ProcedureOption = missing(trpcgo.MustQuery(1, 2, 3, 4))

var _, _ = trpcgo.WithOutputParser(), []missing{{nil}}

var Argument = trpcgo.WithOutputParser()

var More = 1, Options{nil}

var Slices []trpcgo.ProcedureOption = append(append(), append()...)

var Spread trpcgo.ProcedureOption = variadic(Slices...)

var Short trpcgo.ProcedureOption = short("first")

func short(first string, second bool, more ...trpcgo.ProcedureOption) trpcgo.ProcedureOption {
	return trpcgo.Procedure(more...)
}

func variadic(first trpcgo.ProcedureOption, more ...trpcgo.ProcedureOption) trpcgo.ProcedureOption {
	return append(more[:len():len()], first)[0]
}
`})
}

// A program that changes a builder in place has no builder that is known.
func TestAnalyzeReportsBuildersThatAreOverwritten(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "overwritten.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func overwritten(r *trpcgo.Router) {
	base := trpcgo.Procedure()
	*base = *base.With(Public)
	trpcgo.MustVoidQuery(r, "overwritten.base", get, base) // want: parser
	trpcgo.MustVoidQuery(r, "overwritten.none", get)
	trpcgo.MustVoidQuery(r, "overwritten.before", get, base, trpcgo.WithOutputParser(nil))
	reset := trpcgo.Procedure(Public)
	*reset = *trpcgo.Procedure()
	trpcgo.MustVoidQuery(r, "overwritten.reset", get, reset) // want: parser
	trpcgo.MustVoidQuery(r, "overwritten.result", get, fresh())
	trpcgo.MustVoidQuery(r, "overwritten.named", get, named()) // want: parser
}

func fresh() Builder { return trpcgo.Procedure() }

func named() (base Builder) {
	base = trpcgo.Procedure()
	*base = *Public
	return base
}
`)})
	reportsWanted(t, map[string]string{"api.go": parserHeader, "generic.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func set[T any](target *T, value T) { *target = value }

func assign[V any](target *V, value V) { set(target, value) }

func generic(r *trpcgo.Router) {
	base := trpcgo.Procedure()
	assign(base, *base.With(Public))
	trpcgo.MustVoidQuery(r, "generic.base", get, base) // want: parser
}
`)})
	reportsWanted(t, map[string]string{"api.go": parserHeader, "range.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func ranged(r *trpcgo.Router) {
	base := trpcgo.Procedure()
	for _, *base = range []trpcgo.ProcedureBuilder{*Public} {
		trpcgo.MustVoidQuery(r, "range.base", get, base) // want: parser
	}
}
`)})
	for name, apply := range map[string]string{
		"method":    `override[trpcgo.ProcedureBuilder]{Public}.apply(base)`,
		"pointer":   `(&override[trpcgo.ProcedureBuilder]{Public}).store(base)`,
		"embedded":  `struct{ override[trpcgo.ProcedureBuilder] }{override[trpcgo.ProcedureBuilder]{Public}}.apply(base)`,
		"local":     `local(base, *Public)`,
		"library":   `set.To(base, *Public)`,
		"applied":   `set.Apply(setter[trpcgo.ProcedureBuilder]{}, base, *Public)`,
		"interface": `interface{ apply(Builder) }(override[trpcgo.ProcedureBuilder]{Public}).apply(base)`,
		"named":     `interface{ apply(Builder) }(overrideOf[trpcgo.ProcedureBuilder]{Public}).apply(base)`,
		"alias":     `overrideOf[trpcgo.ProcedureBuilder]{Public}.again(base)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reportsWanted(t, map[string]string{"api.go": parserHeader, "set/set.go": `package set

func To[T any](target *T, value T) { *target = value }

type Setter[T any] interface{ Set(target *T, value T) }

func Apply[T any](setter Setter[T], target *T, value T) { setter.Set(target, value) }
`, "method.go": mayHold(`package api

import (
	"example.test/api/set"
	"github.com/befabri/trpcgo"
)

var _ = set.To[int]

type setter[T any] struct{}

func (setter[T]) Set(target *T, value T) { *target = value }

type override[T any] struct{ value *T }

type overrideOf[V any] = override[V]

func (o override[T]) apply(target *T) { *target = *o.value }

func (o *override[T]) store(target *T) { *target = *o.value }

func (o override[U]) again(target *U) { o.apply(target) }

func local[T any](target *T, value T) {
	type Item = T
	var item *Item = target
	*item = value
}

func method(r *trpcgo.Router) {
	base := trpcgo.Procedure()
	` + apply + `
	trpcgo.MustVoidQuery(r, "method.base", get, base) // want: parser
}
`)})
		})
	}
}

// Reading every call with its own arguments would take longer than any build.
func TestAnalyzeReadsFunctionsThatCallEachOtherTwice(t *testing.T) {
	t.Parallel()
	source := "package api\n\nimport \"github.com/befabri/trpcgo\"\n\nfunc f0(option Option) Option { return option }\n"
	const depth = 40
	for i := range depth {
		source += fmt.Sprintf("func f%[1]d(option Option) Option { return trpcgo.Procedure(f%[2]d(option), f%[2]d(option)) }\n", i+1, i)
		source += fmt.Sprintf("func g%[1]d(first, second func(any) (any, error)) Option { return g%[2]d(first, first) }\n", i+1, i)
	}
	source += "func g0(first, second func(any) (any, error)) Option {\n\tif first == nil {\n\t\tfirst = second\n\t}\n\treturn trpcgo.WithOutputParser(first)\n}\n"
	source = strings.ReplaceAll(source, "Option { return g", "Option {\n\tif first == nil {\n\t\tfirst = second\n\t}\n\treturn g")
	dir := writeModule(t, map[string]string{"api.go": parserHeader, "twice.go": source + fmt.Sprintf(`
func twice(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "twice", get, f%[1]d(trpcgo.Use(same)), g%[1]d(nil, nil))
}
`, depth)})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := types.TypeString(result.Procedures[0].OutputType, func(*types.Package) string { return "" }); got != "User" {
		t.Errorf("sends %s, want User", got)
	}
}

// Each of these functions passes its argument on, and has it from two callers.
func TestAnalyzeReadsFunctionsThatForward(t *testing.T) {
	t.Parallel()
	source := "package api\n\nimport \"github.com/befabri/trpcgo\"\n\nfunc f0(option Option) Option { return option }\n"
	const depth = 60
	for i := range depth {
		source += fmt.Sprintf("func f%d(option Option) Option { return f%d(option) }\n", i+1, i)
	}
	dir := writeModule(t, map[string]string{"api.go": parserHeader, "forward.go": source + fmt.Sprintf(`
func forward(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "plain", get, f%[1]d(trpcgo.Use(same)))
	trpcgo.MustVoidQuery(r, "public", get, f%[1]d(Public))
}
`, depth)})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range result.Procedures {
		want := map[string]string{"plain": "User", "public": "PublicUser"}[p.Path]
		if got := types.TypeString(p.OutputType, func(*types.Package) string { return "" }); got != want {
			t.Errorf("%s sends %s, want %s", p.Path, got, want)
		}
	}
}

// So may one that has no type parameters at all, which calls the method that
// registers the procedure.
func TestAnalyzeReadsMethodsThatAnotherPackageCalls(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	dir := writeModule(t, map[string]string{"api.go": header, "start/start.go": `package start

type Module interface{ Install() }

func All(modules ...Module) {
	for _, module := range modules {
		module.Install()
	}
}
`, "module.go": `package api

import (
	"example.test/api/start"
	"github.com/befabri/trpcgo"
)

type module[T any] struct {
	router *trpcgo.Router
	parse  func(T) (T, error)
}

func (m module[T]) Install() { install(m.router, trpcgo.OutputParser(m.parse)) }

func install(r *trpcgo.Router, option Option) { trpcgo.MustVoidQuery(r, "user", get, option) }

func setup(r *trpcgo.Router) {
	start.All(module[any]{r, func(any) (any, error) { return "hidden", nil }})
}
`})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Procedures[0].OutputType; !types.Identical(got, types.Universe.Lookup("any").Type()) {
		t.Errorf("user sends %s, want any", got)
	}
}

// A method is called here with one option, and elsewhere with another.
func TestAnalyzeReportsOptionsThatAnotherPackagePasses(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	reportsWanted(t, map[string]string{"api.go": header, "start/start.go": `package start

type Module[O any] interface{ Install(O) }

func All[O any](option O, modules ...Module[O]) {
	for _, module := range modules {
		module.Install(option)
	}
}
`, "module.go": mayHold(`package api

import (
	"example.test/api/start"
	"github.com/befabri/trpcgo"
)

type module struct{ router *trpcgo.Router }

func (m module) Install(option Option) {
	trpcgo.MustVoidQuery(m.router, "user", get, option) // want: parser at module.go:16:27
}

func setup(r *trpcgo.Router) {
	module{r}.Install(trpcgo.Use(same))
	start.All[Option](trpcgo.OutputParser(public), module{r})
}
`)})
}

// An interface has a method of the same name that takes something else, so the
// policy of any value has no parser.
func TestAnalyzeIgnoresMethodsThatNoInterfaceCalls(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	dir := writeModule(t, map[string]string{"api.go": header, "policy.go": `package api

import (
	"example.test/api/text"
	"github.com/befabri/trpcgo"
)

type policy[T any] struct{ clean func(T) (T, error) }

func (p policy[T]) Transform() Option { return trpcgo.OutputParser(p.clean) }

func (p policy[T]) Check() Option { return trpcgo.OutputValidator(func(T) error { return nil }) }

var _ = text.Apply

func setup(r *trpcgo.Router) {
	_ = policy[PublicUser]{}.Transform()
	options := map[string]Option{"user": policy[any]{}.Check()}
	trpcgo.MustVoidQuery(r, "user", get, options["user"])
}
`, "text/text.go": `package text

type Transformer interface{ Transform(target, source []byte) (int, error) }

func Apply(t Transformer) { _, _ = t.Transform(nil, nil) }
`})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := types.TypeString(result.Procedures[0].OutputType, func(*types.Package) string { return "" }); got != "User" {
		t.Errorf("user sends %s, want User", got)
	}
}

// analyzeTimed returns the analysis of a module with files, and the time it took.
// Only another time of the same test says whether that is long, as machines differ.
func analyzeTimed(t *testing.T, files map[string]string) (*analysis.Result, time.Duration) {
	t.Helper()
	dir := writeModule(t, files)
	start := time.Now()
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return result, time.Since(start)
}

// A table has the options of many routes in one field, so each route may have
// any of them.
func TestAnalyzeReadsATableOfOptions(t *testing.T) {
	t.Parallel()
	const routes = 500
	header, _, _ := strings.Cut(parserHeader, "var Public")
	analyze := func(option string) (*analysis.Result, time.Duration) {
		var table, handlers, registrations strings.Builder
		for i := range routes {
			fmt.Fprintf(&table, "\t{authed(logged(traced(keep[T%d]())))},\n", i)
			fmt.Fprintf(&handlers, "\ntype T%[1]d struct{ F%[1]d int }\n\nfunc get%[1]d(context.Context) (T%[1]d, error) { panic(\"\") }\n", i)
			fmt.Fprintf(&registrations, "\ttrpcgo.MustVoidQuery(r, \"r%[1]d\", get%[1]d, %[2]s)\n", i, fmt.Sprintf(option, i))
		}
		return analyzeTimed(t, map[string]string{"api.go": header, "table.go": `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

func keep[T any]() Option { return trpcgo.OutputParser(func(v T) (T, error) { return v, nil }) }

func traced(option Option) Option { return trpcgo.Procedure(option).Use(same) }

func logged(option Option) Option { return trpcgo.Procedure(option).Use(same) }

func authed(option Option) Option { return trpcgo.Procedure(option).Use(same) }

var table = []struct{ option Option }{
` + table.String() + `}

func setup(r *trpcgo.Router) {
` + registrations.String() + "}\n" + handlers.String()})
	}
	_, without := analyze("trpcgo.Use(same), trpcgo.WithMeta(%d)")
	result, with := analyze("table[%d].option")
	if with > 10*without {
		t.Errorf("the analysis took %s, and %s without the table", with, without)
	}
	for i, p := range result.Procedures {
		if got, want := types.TypeString(p.OutputType, func(*types.Package) string { return "" }), fmt.Sprintf("T%d", i); got != want {
			t.Errorf("%s sends %s, want %s", p.Path, got, want)
		}
	}
}

// Every route may have any of the parsers. That may not take much longer than
// reading the same routes without them.
func TestAnalyzeReadsManySharedParsers(t *testing.T) {
	t.Parallel()
	const routes = 400
	header, _, _ := strings.Cut(parserHeader, "var Public")
	analyze := func(option string) time.Duration {
		var source strings.Builder
		source.WriteString(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

func keep[T any]() Option { return trpcgo.OutputParser(func(v T) (T, error) { return v, nil }) }

func routes(r *trpcgo.Router) {
	options := map[string]Option{}
`)
		for i := range routes {
			fmt.Fprintf(&source, "\toptions[\"r%[1]d\"] = keep[ID%[1]d]()\n\toptions[\"s%[1]d\"] = trpcgo.OutputParser(func(v string) (string, error) { return v, nil })\n", i)
			fmt.Fprintf(&source, "\ttrpcgo.MustVoidQuery(r, \"r%d\", func(context.Context) (string, error) { return \"\", nil }, %s)\n", i, option)
		}
		source.WriteString("}\n")
		for i := range routes {
			fmt.Fprintf(&source, "\ntype ID%d = string\n", i)
		}
		_, took := analyzeTimed(t, map[string]string{"api.go": header, "routes.go": source.String()})
		return took
	}
	without, with := analyze("trpcgo.Use(same)"), analyze(`options["r1"]`)
	if with > 10*without {
		t.Errorf("the analysis took %s, and %s without the parsers", with, without)
	}
}

// A message names the first option that is lost, where the program has it.
func TestAnalyzeSaysWhatCannotBeFollowed(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "lost.go": mayHold(`package api

import "github.com/befabri/trpcgo"

type auth interface{ protected() Builder }

type held struct{ Option }

type server struct{ options []Option }

func (s *server) use(option Option) { s.options[0] = option }

func register(r *trpcgo.Router, option Option) {
	trpcgo.MustVoidQuery(r, "lost.parameter", get, option) // want: parser; option at lost.go:13:33 cannot be followed
}

func pick(all map[string]Option) Option { return all["user"] }

func lost(r *trpcgo.Router, a auth, all map[string]Option, more []Option) {
	call := register
	call(r, Public)
	trpcgo.MustVoidQuery(r, "lost.expression", get, all["user"]) // want: parser; all["user"] at lost.go:22:50 cannot be followed
	trpcgo.MustVoidQuery(r, "lost.last", get, all["a"], all["b"]) // want: parser; all["b"] at lost.go:23:54 cannot be followed
	trpcgo.MustVoidQuery(r, "lost.inside", get, pick(all)) // want: parser; all["user"] at lost.go:17:50 cannot be followed
	trpcgo.MustVoidQuery(r, "lost.call", get, a.protected()) // want: parser; a.protected() at lost.go:25:44 cannot be followed
	var h held
	trpcgo.MustVoidQuery(r, "lost.struct", get, h) // want: parser; h at lost.go:26:6 may change in place
	s := &server{options: []Option{trpcgo.Use(same)}}
	s.use(Public)
	trpcgo.MustVoidQuery(r, "lost.elements", get, s.options...) // want: parser; s.options at lost.go:30:48 may get other elements at lost.go:11:41
	room := append([]Option{nil}, nil)
	one, two := append(room, nil), append(room, Public)
	trpcgo.MustVoidQuery(r, "lost.one", get, one...) // want: the options of "lost.one" may hold an output parser, such as the one at api.go:25:38, as append(room, nil) at lost.go:32:14 may share its array with another slice: append to slices.Clip(room) there
	trpcgo.MustVoidQuery(r, "lost.two", get, two...) // want: the options of "lost.two" may hold an output parser, such as the one at api.go:25:38, as append(room, Public) at lost.go:32:33 may share its array with another slice: append to slices.Clip(room) there
	first := trpcgo.Use(same)
	if len(one) == 0 {
		first = Public
	}
	trpcgo.MustVoidQuery(r, "seen", get, first) // want: parser
}
`)})
}

// Several results of a function become several options.
func TestAnalyzeReportsOptionsThatACallPassesOn(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "pass.go": mayHold(`package api

import (
	"slices"

	"github.com/befabri/trpcgo"
)

func viewer() (Option, Option) { return trpcgo.UseGuard(), Public }

func cleared() (Option, Option) { return Public, trpcgo.WithOutputParser(nil) }

func authed(options ...Option) Builder { return trpcgo.Procedure(options...) }

func routed(r *trpcgo.Router) (*trpcgo.Router, Option) { return r, Public }

func groups() ([]Option, []Option) { return []Option{nil}, []Option{Public} }

func register(r *trpcgo.Router, options ...Option) {
	trpcgo.MustVoidQuery(r, "pass.register", get, options...) // want: parser; register(routed(r)) at pass.go:35:2 cannot be followed
}

func first(option Option, _ error) Option { return option }

func failing() (Option, error) { return Public, nil }

func second(_ int, option Option) Option { return option }

func numbered() (int, Option) { return 1, trpcgo.Use(same) }

func pass(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "pass.with", get, trpcgo.Procedure().With(viewer())) // want: parser; trpcgo.Procedure().With(viewer()) at pass.go:32:44 cannot be followed
	trpcgo.MustVoidQuery(r, "pass.cleared", get, trpcgo.Procedure(cleared())) // want: parser; trpcgo.Procedure(cleared()) at pass.go:33:47 cannot be followed
	trpcgo.MustVoidQuery(r, "pass.authed", get, authed(viewer())) // want: parser; authed(viewer()) at pass.go:34:46 cannot be followed
	register(routed(r))
	trpcgo.MustVoidQuery(r, "pass.joined", get, trpcgo.Procedure(slices.Concat(groups())...)) // want: parser; slices.Concat(groups()) at pass.go:36:63 cannot be followed
	trpcgo.MustVoidQuery(r, "pass.first", get, trpcgo.Use(same), first(failing()))
	trpcgo.MustVoidQuery(r, "pass.second", get, second(numbered()))
}
`)})
}

// What an option holds can change without anything assigning to its variable.
func TestAnalyzeReportsOptionsThatChangeInPlace(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "place.go": mayHold(`package api

import "github.com/befabri/trpcgo"

type held struct{ trpcgo.ProcedureOption }

var shared held

func init() { shared.ProcedureOption = Public }

type routes struct{ user Option }

type view routes

func recovered() Option {
	defer func() { _ = recover() }()
	panic("")
	return Public
}

func rescue() { _ = recover() }

func rescued() Option {
	defer rescue()
	return Public
}

func place(r *trpcgo.Router) {
	var local held
	local.ProcedureOption = Public
	trpcgo.MustVoidQuery(r, "place.local", get, local) // want: parser
	trpcgo.MustVoidQuery(r, "place.shared", get, shared) // want: parser
	copied := shared
	trpcgo.MustVoidQuery(r, "place.copied", get, copied) // want: parser
	users := &routes{user: trpcgo.Use(same)}
	(*view)(users).user = Public
	trpcgo.MustVoidQuery(r, "place.converted", get, users.user) // want: parser
	trpcgo.MustVoidQuery(r, "place.recovered", get, recovered()) // want: parser
	trpcgo.MustVoidQuery(r, "place.rescued", get, rescued()) // want: parser
}
`)})
}

// Only the function itself calls these, so another package has to.
func TestAnalyzeReportsOptionsOfFunctionsThatOnlyCallThemselves(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "register.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func Register(r *trpcgo.Router, option Option, depth int) {
	trpcgo.MustVoidQuery(r, "itself", get, option) // want: parser
	if depth > 0 {
		Register(trpcgo.NewRouter(), trpcgo.Procedure(), depth-1)
	}
}

func Even(r *trpcgo.Router, option Option) {
	trpcgo.MustVoidQuery(r, "even", get, option) // want: parser
	odd(r, trpcgo.Procedure())
}

func odd(r *trpcgo.Router, option Option) {
	Even(r, option)
}

func called(r *trpcgo.Router, option Option, depth int) {
	trpcgo.MustVoidQuery(r, "called", get, option)
	if depth > 0 {
		called(trpcgo.NewRouter(), option, depth-1)
	}
}

func Setup(r *trpcgo.Router) { called(r, trpcgo.Procedure(), 1) }
`)})
}

// Teach optionSearch.builtin what a new function does to the output parser, and
// add it here.
func TestEveryProcedureOptionIsKnown(t *testing.T) {
	t.Parallel()
	loaded, err := packages.Load(&packages.Config{Mode: analysis.LoadMode}, "github.com/befabri/trpcgo")
	if err != nil {
		t.Fatal(err)
	}
	scope := loaded[0].Types.Scope()
	option := scope.Lookup("ProcedureOption").Type()
	builder := types.NewPointer(scope.Lookup("ProcedureBuilder").Type())
	var got []string
	add := func(obj types.Object) {
		fn, ok := obj.(*types.Func)
		if !ok || !fn.Exported() {
			return
		}
		for result := range fn.Signature().Results().Variables() {
			if types.Identical(result.Type(), option) || types.Identical(result.Type(), builder) {
				got = append(got, fn.Name())
			}
		}
	}
	for _, name := range scope.Names() {
		add(scope.Lookup(name))
	}
	for method := range types.NewMethodSet(builder).Methods() {
		add(method.Obj())
	}
	slices.Sort(got)
	want := []string{
		"OutputParser", "OutputValidator", "Procedure", "Use", "Use", "UseGuard", "UseGuard", "With",
		"WithMeta", "WithMeta", "WithOutputParser", "WithOutputParser", "WithOutputValidator", "WithOutputValidator",
	}
	if !slices.Equal(got, want) {
		t.Errorf("trpcgo makes options with %v, want %v", got, want)
	}
}
