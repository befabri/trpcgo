package analysis_test

import (
	"cmp"
	"fmt"
	"go/types"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/analysis/testdata/optionflow"
	"github.com/befabri/trpcgo/internal/analysis/testdata/outputparser"
	"golang.org/x/tools/go/packages"
)

// The router knows which parser each procedure has, so it is the judge.
func TestAnalyzeFindsTheOutputTypeThatTheRouterHas(t *testing.T) {
	t.Parallel()
	optionflow.Redact = func(any) (any, error) { return nil, nil }
	for name, setup := range map[string]func(*trpcgo.Router){"outputparser": outputparser.Setup, "optionflow": optionflow.Setup} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			router := trpcgo.NewRouter()
			setup(router)
			result, err := analysis.Analyze([]string{"."}, testdataDir(name), analysis.Options{})
			if err != nil {
				t.Fatal(err)
			}
			registered := router.BuildProcedureMap()
			for _, p := range result.Procedures {
				entry, ok := registered.Lookup(p.Path)
				if !ok {
					t.Errorf("%s is not registered", p.Path)
					continue
				}
				got := types.TypeString(types.Unalias(p.OutputType), func(pkg *types.Package) string { return pkg.Name() })
				if types.Identical(p.OutputType, types.Universe.Lookup("any").Type()) {
					got = "interface {}" // as reflect writes it
				}
				if want := entry.OutputType().String(); got != want {
					t.Errorf("%s sends %s, want %s", p.Path, got, want)
				}
			}
			if len(result.Procedures) != registered.Len() {
				t.Errorf("found %d procedures of %d", len(result.Procedures), registered.Len())
			}
		})
	}
}

// parserHeader is a package with a parser in the variable Public.
const parserHeader = `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type User struct{ ID, Password string }

type PublicUser struct{ ID string }

type Option = trpcgo.ProcedureOption

type Builder = *trpcgo.ProcedureBuilder

func get(context.Context) (User, error) { return User{}, nil }

func public(User) (PublicUser, error) { return PublicUser{}, nil }

func name(User) (string, error) { return "", nil }

func same(next trpcgo.HandlerFunc) trpcgo.HandlerFunc { return next }

var Public = trpcgo.Procedure(trpcgo.OutputParser(public))

func failure(context.Context) (error, error) { return nil, nil }
`

// mayHold writes out the comments "want: parser" and "want: parser at position",
// for a registration that may have such a parser, by default the one in Public.
func mayHold(source string) string {
	spread := regexp.MustCompile(`, (\w+)\.\.\.\) //`)
	return regexp.MustCompile(`(?m)("[a-z.]+")(.*// want: )parser( at .*)?$`).ReplaceAllStringFunc(source, func(line string) string {
		path := line[:strings.Index(line[1:], `"`)+2]
		before, at, _ := strings.Cut(line, "// want: parser")
		advice := "write the parser on the registration, or trpcgo.WithOutputParser(nil) last if it has none"
		if options := spread.FindStringSubmatch(line); options != nil {
			advice = fmt.Sprintf("pass trpcgo.Procedure(%[1]s...).With and the parser, or trpcgo.Procedure(%[1]s...).WithOutputParser(nil) if it has none", options[1])
		}
		return before + "// want: the options of " + path + " may hold the output parser" + cmp.Or(at, " at api.go:25:38") + ": " + advice
	})
}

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

	option, _ := pair()
	trpcgo.MustVoidQuery(r, "lost.results", get, option) // want: parser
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
	trpcgo.MustVoidQuery(r, "broken.conversion", get, lib.Conversion) // want: parser at api.go:25:38 and at vendor/example.test/lib/lib.go:19:19 and at vendor/example.test/lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.result", get, lib.Result()) // want: parser at api.go:25:38 and at vendor/example.test/lib/lib.go:19:19 and at vendor/example.test/lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.results", get, lib.Results()) // want: parser at api.go:25:38 and at vendor/example.test/lib/lib.go:19:19 and at vendor/example.test/lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.fields", get, lib.Fields.Option) // want: parser at api.go:25:38 and at vendor/example.test/lib/lib.go:19:19 and at vendor/example.test/lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.missing", get, lib.Missing) // want: parser at api.go:25:38 and at vendor/example.test/lib/lib.go:19:19 and at vendor/example.test/lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.argument", get, lib.Argument)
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
}

func fresh() Builder { return trpcgo.Procedure() }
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

// A nil interface is a value that a parser of pointers takes.
func TestAnalyzeReportsParsersThatTakeNil(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": strings.Replace(parserHeader, "var Public = trpcgo.Procedure(trpcgo.OutputParser(public))", "", 1), "nil.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func takesNil(r *trpcgo.Router) {
	options := []Option{trpcgo.OutputParser(func(*User) (string, error) { return "", nil })}
	trpcgo.MustVoidQuery(r, "nil.interface", failure, options[0]) // want: parser at nil.go:6:29
	trpcgo.MustVoidQuery(r, "nil.struct", get, options[0])
}
`)})
}

// Each of these functions may be nil where only one of its values is seen.
func TestAnalyzeKeepsParserWhoseFunctionIsUnknown(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{"api.go": parserHeader, "function.go": `package api

import (
	"example.test/api/hook"
	"github.com/befabri/trpcgo"
)

type loaded struct{ Load func(any) (any, error) }

type genericHook[T any] struct{ Generic func(T) (T, error) }

var (
	_ = loaded{nil}
	_ = genericHook[string]{nil}
)

type hooks struct{ parse func(any) (any, error) }

type filter func(any) (any, error)

func (f *filter) configure() { *f = parse }

func parse(v any) (any, error) { return v, nil }

var last func(any) (any, error) = nil

// previous sets the parser of the call before.
func previous(parse func(any) (any, error)) Option {
	before := last
	last = parse
	return trpcgo.WithOutputParser(before)
}

func orDefault(fn func(any) (any, error)) Option {
	if fn == nil {
		fn = parse
	}
	return trpcgo.WithOutputParser(fn)
}

func function(r *trpcgo.Router) {
	h := hooks{nil}
	h = struct{ parse func(any) (any, error) }{parse}
	trpcgo.MustVoidQuery(r, "function.field", get, trpcgo.WithOutputParser(h.parse))
	previous(parse)
	trpcgo.MustVoidQuery(r, "function.previous", get, previous(nil))
	trpcgo.MustVoidQuery(r, "function.default", get, orDefault(nil))
	var configured filter
	configured.configure()
	trpcgo.MustVoidQuery(r, "function.address", get, trpcgo.WithOutputParser(configured))
	var fromPackage loaded = hook.Load()
	trpcgo.MustVoidQuery(r, "function.package", get, trpcgo.WithOutputParser(fromPackage.Load))
	var generic genericHook[any] = struct{ Generic func(any) (any, error) }{parse}
	trpcgo.MustVoidQuery(r, "function.generic", get, trpcgo.WithOutputParser(generic.Generic))
}
`, "hook/hook.go": `package hook

func Load() struct{ Load func(any) (any, error) } {
	return struct{ Load func(any) (any, error) }{func(v any) (any, error) { return v, nil }}
}
`})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Procedures) != 6 {
		t.Errorf("got %d procedures, want 6", len(result.Procedures))
	}
	for _, p := range result.Procedures {
		if !types.Identical(p.OutputType, types.Universe.Lookup("any").Type()) {
			t.Errorf("%s sends %s, want any", p.Path, p.OutputType)
		}
	}
}

// The parser is made where its types are named, and set where they are not.
func TestAnalyzeReportsParsersMadeByAValue(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": strings.Replace(parserHeader, "var Public = trpcgo.Procedure(trpcgo.OutputParser(public))", "", 1), "made.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func made(r *trpcgo.Router) {
	parser := trpcgo.OutputParser[User, PublicUser]
	trpcgo.MustVoidQuery(r, "made.value", get, parser(public)) // want: parser at made.go:6:19
}
`)})
}

// WithOutputParser(nil) may remove a parser, and adds none.
func TestAnalyzeReportsParsersThatMayBeRemoved(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": strings.Replace(parserHeader, "var Public = trpcgo.Procedure(trpcgo.OutputParser(public))", "", 1), "removed.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func removed(r *trpcgo.Router) {
	options := map[string]Option{"none": trpcgo.WithOutputParser(nil)}
	trpcgo.MustVoidQuery(r, "removed.none", get, options["none"])
	trpcgo.MustVoidQuery(r, "removed.parser", get, trpcgo.Procedure(trpcgo.OutputParser(public)).With(options["none"])) // want: parser at removed.go:8:73
}
`)})
}

// Any of these parsers may take the user that get returns.
func TestAnalyzeReportsParsersThatMayTakeTheOutput(t *testing.T) {
	t.Parallel()
	for column, source := range map[string]string{
		"21": `var Shared = trpcgo.OutputParser(func(any) (string, error) { return "", nil })`,
		"45": `func Shared[T any]() Option { return trpcgo.OutputParser(func(T) (string, error) { return "", nil }) }`,
	} {
		t.Run(column, func(t *testing.T) {
			t.Parallel()
			reportsWanted(t, map[string]string{"api.go": strings.Replace(parserHeader, "var Public = trpcgo.Procedure(trpcgo.OutputParser(public))", source, 1), "lost.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

func lost(r *trpcgo.Router, options map[string]Option) {
	trpcgo.MustVoidQuery(r, "lost.map", get, options["get"]) // want: parser at api.go:25:` + column + `
	trpcgo.MustVoidQuery(r, "lost.any", func(context.Context) (any, error) { return nil, nil }, options["get"]) // want: parser at api.go:25:` + column + `
}
`)})
		})
	}
}

// What a parser of any value returns is not known.
func TestAnalyzeReportsParsersOfAnyValue(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	reportsWanted(t, map[string]string{"api.go": header, "lost.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func lost(r *trpcgo.Router) {
	options := map[string]Option{"any": trpcgo.OutputParser(func(v any) (any, error) { return v, nil })}
	trpcgo.MustVoidQuery(r, "lost.any", get, options["any"]) // want: parser at lost.go:6:45
}
`)})
}

// One of the calls gives the parser the type of the handler.
func TestAnalyzeReportsParsersOfAGenericFunction(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "label.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func label[T any](name func(T) string) Option {
	return trpcgo.OutputParser(func(v T) (string, error) { return name(v), nil })
}

func userFirst(kind int) Option {
	switch kind {
	case 0:
		return label(func(User) string { return "" })
	case 1:
		return label(func(PublicUser) string { return "" })
	}
	return trpcgo.Use(same)
}

func userLast(kind int) Option {
	switch kind {
	case 0:
		return label(func(PublicUser) string { return "" })
	case 1:
		return label(func(User) string { return "" })
	}
	return trpcgo.Use(same)
}

func labels(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "label.first", get, userFirst(0)) // want: parser at label.go:6:16
	trpcgo.MustVoidQuery(r, "label.last", get, userLast(1)) // want: parser at label.go:6:16
}
`)})
}

// A package that knows nothing of trpcgo may call the method that makes it.
func TestAnalyzeReportsParsersMadeThroughALibrary(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	reportsWanted(t, map[string]string{"api.go": header, "provide/provide.go": `package provide

type Factory[T any] interface{ Build() T }

func From[T any](factory Factory[T]) T { return factory.Build() }
`, "factory.go": mayHold(`package api

import (
	"example.test/api/provide"
	"github.com/befabri/trpcgo"
)

type filter[T any] struct{ parse func(User) (T, error) }

func (f filter[T]) Build() Option { return trpcgo.OutputParser(f.parse) }

func factory(r *trpcgo.Router) {
	_ = filter[User]{}.Build()
	trpcgo.MustVoidQuery(r, "factory", get, provide.From(filter[string]{name})) // want: parser at factory.go:10:51
}
`)})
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

// Nothing here says which types the program has that is built from the package.
func TestAnalyzeKeepsTypesOpenThatOnlyAnotherPackageGives(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	dir := writeModule(t, map[string]string{"api.go": header, "profile.go": `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Profile[T any] struct{ Filter func(T) (T, error) }

var Default = Profile[User]{func(u User) (User, error) { return u, nil }}

func (p Profile[T]) Install(r *trpcgo.Router) { install(r, trpcgo.OutputParser(p.Filter)) }

func install(r *trpcgo.Router, option Option) {
	trpcgo.MustVoidQuery(r, "profile", func(context.Context) (any, error) { return nil, nil }, option)
}
`})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Procedures[0].OutputType; !types.Identical(got, types.Universe.Lookup("any").Type()) {
		t.Errorf("profile sends %s, want any", got)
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

// Another package may call any function that returns a parser, and pass that on.
func TestAnalyzeReportsParsersThatNothingCalls(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	reportsWanted(t, map[string]string{"api.go": header, "unused.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func Unused() Option { return trpcgo.OutputParser(name) }

func UnusedToo[T any]() ([]Option, error) {
	return []Option{trpcgo.OutputParser(func(v T) (string, error) { return "", nil })}, nil
}

var Options = map[string]Option{}

func Setup(r *trpcgo.Router, option func() Option) {
	trpcgo.MustVoidQuery(r, "called", get, option()) // want: parser at unused.go:5:38 and at unused.go:8:25
	trpcgo.MustVoidQuery(r, "exported", get, Options["user"]) // want: parser at unused.go:5:38 and at unused.go:8:25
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

// A table has the options of many routes in one field, so each route may have
// any of them.
func TestAnalyzeReadsATableOfOptions(t *testing.T) {
	t.Parallel()
	const routes = 500
	header, _, _ := strings.Cut(parserHeader, "var Public")
	var table, handlers, registrations strings.Builder
	for i := range routes {
		fmt.Fprintf(&table, "\t{authed(logged(traced(keep[T%d]())))},\n", i)
		fmt.Fprintf(&handlers, "\ntype T%[1]d struct{ F%[1]d int }\n\nfunc get%[1]d(context.Context) (T%[1]d, error) { panic(\"\") }\n", i)
		fmt.Fprintf(&registrations, "\ttrpcgo.MustVoidQuery(r, \"r%[1]d\", get%[1]d, table[%[1]d].option)\n", i)
	}
	dir := writeModule(t, map[string]string{"api.go": header, "table.go": `package api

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
	start := time.Now()
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the analysis took %s", took)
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
		dir := writeModule(t, map[string]string{"api.go": header, "routes.go": source.String()})
		start := time.Now()
		if _, err := analysis.Analyze([]string{"."}, dir, analysis.Options{}); err != nil {
			t.Fatal(err)
		}
		return time.Since(start)
	}
	without, with := analyze("trpcgo.Use(same)"), analyze(`options["r1"]`)
	if with > 10*without {
		t.Errorf("the analysis took %s, and %s without the parsers", with, without)
	}
}

// A type that the search has not come to may be the one.
func TestAnalyzeReportsParsersOfTooManyTypes(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	var source strings.Builder
	source.WriteString("package api\n\nimport \"github.com/befabri/trpcgo\"\n\nfunc keep[T any]() Option { return trpcgo.OutputParser(func(v T) (T, error) { return v, nil }) }\n\nfunc many(r *trpcgo.Router) {\n\toptions := []Option{\n")
	for i := range 1100 {
		fmt.Fprintf(&source, "\t\tkeep[[%d]int](),\n", i)
	}
	source.WriteString("\t\tkeep[any](),\n\t}\n\ttrpcgo.MustVoidQuery(r, \"many\", get, options[1100]) // want: parser at many.go:5:43\n}\n")
	reportsWanted(t, map[string]string{"api.go": header, "many.go": mayHold(source.String())})
}

// The client tells apart what Go does not: a tag names the type parameter.
func TestAnalyzeReportsParsersThatOnlyTagsTellApart(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	names, options := "", ""
	for i := range 30 {
		names += fmt.Sprintf("type ID%d = string\n", i)
		options += fmt.Sprintf("event[ID%d](), ", i)
	}
	reportsWanted(t, map[string]string{"api.go": header, "event.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Event[T any] = struct { Value any "tstype:\"T\"" }

func event[T any]() Option { return trpcgo.OutputParser(func(string) (Event[T], error) { return Event[T]{}, nil }) }

func events(r *trpcgo.Router) {
	options := []Option{` + options + `event[int]()}
	trpcgo.MustVoidQuery(r, "event", func(context.Context) (string, error) { return "", nil }, event[string](), options[30]) // want: parser at event.go:11:44
}

` + names)})
}

// So may the parser of one type take what a handler of any type returns.
func TestAnalyzeReportsParsersThatMayTakeAnyOutput(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "lost.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Text[T any] struct{ value T }

func (Text[T]) MarshalText() ([]byte, error) { return nil, nil }

var _ = trpcgo.OutputParser(func(Text[int]) (int, error) { return 0, nil })

func first[T any]() Option { return trpcgo.OutputParser(func(list []T) (T, error) { return list[0], nil }) }

func lost[T any](r *trpcgo.Router, options map[string]Option) {
	trpcgo.MustVoidQuery(r, "lost.list", func(context.Context) ([]User, error) { return nil, nil }, options["get"]) // want: parser at lost.go:15:44
	trpcgo.MustVoidQuery(r, "lost.interface", func(context.Context) (any, error) { return nil, nil }, options["get"]) // want: parser at api.go:25:38 and at lost.go:13:16 and at lost.go:15:44
	trpcgo.MustVoidQuery(r, "lost.parameter", func(context.Context) (Text[T], error) { panic("") }, options["get"]) // want: parser at api.go:25:38 and at lost.go:13:16 and at lost.go:15:44
}
`)})
}

// Shared options may have parsers that no procedure here could have.
func TestAnalyzeIgnoresParsersThatCannotTakeTheOutput(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	dir := writeModule(t, map[string]string{"api.go": header, "options.go": `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

func Trim[T ~string]() Option { return trpcgo.OutputParser(func(v T) (T, error) { return v, nil }) }

func Name[T interface{ Name() string }]() Option {
	return trpcgo.OutputParser(func(v T) (string, error) { return v.Name(), nil })
}

// policy cleans users, and checks values of any type.
type policy[T any] struct{}

func (policy[T]) clean() Option { return trpcgo.OutputParser(func(v T) (T, error) { return v, nil }) }

func (policy[T]) check() Option { return trpcgo.OutputValidator(func(T) error { return nil }) }

func options(r *trpcgo.Router) {
	options := map[string]Option{"any": policy[any]{}.check(), "user": policy[User]{}.clean(), "public": policy[PublicUser]{}.check()}
	trpcgo.MustVoidQuery(r, "user", get, options["user"])
	trpcgo.MustVoidQuery(r, "count", func(context.Context) (int, error) { return 0, nil }, options["any"])
}
`})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range result.Procedures {
		want := map[string]string{"user": "User", "count": "int"}[p.Path]
		if got := types.TypeString(p.OutputType, func(*types.Package) string { return "" }); got != want {
			t.Errorf("%s sends %s, want %s", p.Path, got, want)
		}
	}
}

// A value of any type may be a string.
func TestAnalyzeReportsParsersOfAConstraint(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	reportsWanted(t, map[string]string{"api.go": header, "size.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

func Size[T ~string]() Option { return trpcgo.OutputParser(func(v T) (int, error) { return len(v), nil }) }

func Compare[T interface{ Compare(T) int }]() Option {
	return trpcgo.OutputParser(func(v T) (int, error) { return v.Compare(v), nil })
}

type Version struct{}

func (Version) Compare(Version) int { return 0 }

func sizes(r *trpcgo.Router, options []Option) {
	trpcgo.MustVoidQuery(r, "size.any", func(context.Context) (any, error) { return nil, nil }, options...) // want: parser at size.go:9:47 and at size.go:12:16
	trpcgo.MustVoidQuery(r, "size.text", func(context.Context) (string, error) { return "", nil }, options...) // want: parser at size.go:9:47 and at size.go:12:16
	trpcgo.MustVoidQuery(r, "size.version", func(context.Context) (Version, error) { return Version{}, nil }, options...) // want: parser at size.go:12:16
}
`)})
}

// A function may call itself with a type that is always another one.
func TestAnalyzeReadsEndlessTypeArguments(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{"api.go": parserHeader, "endless.go": `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Event[T any] = struct { Value any "tstype:\"T\"" }

type Wide[A, B, C, D, E, F any] = struct { Value any }

func widen[T any](target *T, value T, depth int) {
	*target = value
	if depth > 0 {
		var next Wide[T, T, T, T, T, T]
		widen(&next, Wide[T, T, T, T, T, T]{value}, depth-1)
	}
}

func fill[T any](target *T, value T, depth int) Option {
	*target = value
	if depth > 0 {
		var next Event[T]
		return fill(&next, Event[T]{value}, depth-1)
	}
	return trpcgo.OutputParser(func(T) (string, error) { return "", nil })
}

func wrap[T any](depth int) Option {
	if depth > 0 {
		return wrap[Event[T]](depth - 1)
	}
	return trpcgo.OutputParser(func(v T) (T, error) { return v, nil })
}

func endless(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "wrapped", func(context.Context) (int, error) { return 0, nil }, wrap[int](0))
	var n int
	trpcgo.MustVoidQuery(r, "number", func(context.Context) (int, error) { return 0, nil }, fill(&n, 1, 1), trpcgo.WithOutputParser(nil))
}
`})
	start := time.Now()
	if _, err := analysis.Analyze([]string{"."}, dir, analysis.Options{}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the analysis took %s", took)
	}
}

// A type that the function declares has its type parameters, and a tag may name
// one.
func TestAnalyzeReportsParserOfTypeParameter(t *testing.T) {
	t.Parallel()
	const names = " returns a type that names a type parameter of the function that sets it: declare that type outside of the function, with a parameter of its own"
	reportsWanted(t, map[string]string{"api.go": parserHeader, "generic.go": `package api

import "github.com/befabri/trpcgo"

func parser[T any]() Option {
	type Boxed struct{ Value T }
	return trpcgo.OutputParser(func(User) (Boxed, error) { return Boxed{}, nil })
}

func tagged[T any]() Option {
	return trpcgo.OutputParser(func(v T) (struct {
		Current  T
		Previous any "tstype:\"T | null\""
	}, error) {
		panic("")
	})
}

func named[T any]() Option {
	type Snapshot = T
	type Pair = struct {
		Current  Snapshot
		Previous any "tstype:\"Snapshot | null\""
	}
	return trpcgo.OutputParser(func(v T) (Pair, error) { return Pair{Current: v}, nil })
}

func generic(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "generic.named", get, named[User]()) // want: the output parser of "generic.named"` + names + `
	trpcgo.MustVoidQuery(r, "generic.tagged", get, tagged[User]()) // want: the output parser of "generic.tagged"` + names + `
	trpcgo.MustVoidQuery(r, "generic.parser", get, parser[int]()) // want: the output parser of "generic.parser"` + names + `
}
`})
}

// Only a slice that nothing else can change has the options it was made of.
func TestAnalyzeReportsSlicesThatMayChange(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "changed.go": mayHold(`package api

import (
	"slices"

	"github.com/befabri/trpcgo"
)

func change(options []Option) { options[0] = Public }

func changeAll(options ...Option) { options[0] = Public }

func forward(options ...Option) { changeAll(options...) }

type changer interface{ change([]Option) }

func kept(options []Option) []Option { return options }

func itself[T any](value T) T { return value }

func grown(dev bool) []Option {
	options := []Option{trpcgo.Use(same)}
	if dev {
		options = append(options, Public)
	}
	return options
}

func changed(r *trpcgo.Router, c changer) {
	set := []Option{trpcgo.Use(same)}
	set[0] = Public
	trpcgo.MustVoidQuery(r, "changed.set", get, set...) // want: parser
	original := []Option{trpcgo.Use(same)}
	alias := original
	alias[0] = Public
	trpcgo.MustVoidQuery(r, "changed.original", get, original...) // want: parser
	trpcgo.MustVoidQuery(r, "changed.alias", get, alias...) // want: parser
	argument := []Option{trpcgo.Use(same)}
	change(argument)
	trpcgo.MustVoidQuery(r, "changed.argument", get, argument...) // want: parser
	spread := []Option{trpcgo.Use(same)}
	forward(spread...)
	trpcgo.MustVoidQuery(r, "changed.spread", get, spread...) // want: parser
	dynamic := []Option{trpcgo.Use(same)}
	c.change(dynamic)
	trpcgo.MustVoidQuery(r, "changed.dynamic", get, dynamic...) // want: parser
	pointed := []Option{trpcgo.Use(same)}
	first := &pointed[0]
	*first = Public
	trpcgo.MustVoidQuery(r, "changed.pointed", get, pointed...) // want: parser
	copied := []Option{trpcgo.Use(same)}
	copy(copied, []Option{Public})
	trpcgo.MustVoidQuery(r, "changed.copied", get, copied...) // want: parser
	sorted := []Option{Public, trpcgo.WithOutputParser(nil)}
	slices.Reverse(sorted)
	trpcgo.MustVoidQuery(r, "changed.sorted", get, sorted...) // want: parser

	// These two share the array behind room, which has space for one more.
	room := append([]Option{trpcgo.Use(same), trpcgo.Use(same)}, trpcgo.Use(same))
	one := append(room, trpcgo.Use(same))
	two := append(room, Public)
	trpcgo.MustVoidQuery(r, "changed.one", get, one...) // want: parser
	trpcgo.MustVoidQuery(r, "changed.two", get, two...) // want: parser
	trpcgo.MustVoidQuery(r, "changed.room", get, room...)
	three := room
	three = append(three, trpcgo.Use(same))
	four := append([]Option{trpcgo.Use(same), trpcgo.Use(same)}, trpcgo.Use(same))
	five := four
	five = append(five, trpcgo.Use(same))
	four = append(four, Public)
	trpcgo.MustVoidQuery(r, "changed.three", get, three...) // want: parser
	trpcgo.MustVoidQuery(r, "changed.five", get, five...) // want: parser

	returned := []Option{trpcgo.Use(same)}
	trpcgo.MustVoidQuery(r, "changed.kept", get, trpcgo.Procedure(kept(returned)...)) // want: parser
	trpcgo.MustVoidQuery(r, "changed.returned", get, returned...) // want: parser
	generic := []Option{trpcgo.Use(same)}
	itself(generic)[0] = Public
	trpcgo.MustVoidQuery(r, "changed.generic", get, generic...) // want: parser
	made := make([]Option, 1)
	made[0] = Public
	trpcgo.MustVoidQuery(r, "changed.made", get, made...) // want: parser
	trpcgo.MustVoidQuery(r, "changed.grown", get, trpcgo.Procedure(grown(true)...)) // want: parser
	trpcgo.MustVoidQuery(r, "changed.keyed", get, trpcgo.Procedure([]Option{1: Public, 0: nil}...)) // want: parser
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

// A parser that takes the type of no handler takes what a middleware makes of a
// result, so the procedure that leads to it has it.
func TestAnalyzeReportsParsersOfWhatMiddlewareReturns(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "middleware.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type versioned struct{ value any }

func version(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
	return func(ctx context.Context, input any) (any, error) { v, err := next(ctx, input); return versioned{v}, err }
}

func latest(versioned) (PublicUser, error) { return PublicUser{}, nil }

type bases struct{ versioned Builder }

func middleware(r *trpcgo.Router, dev bool) {
	b := bases{trpcgo.Procedure(trpcgo.Use(version), trpcgo.OutputParser(latest))}
	trpcgo.MustVoidQuery(r, "middleware.field", get, b.versioned) // want: parser at middleware.go:20:58
	option := trpcgo.Procedure()
	if dev {
		option = option.Use(version).With(trpcgo.OutputParser(latest))
	}
	trpcgo.MustVoidQuery(r, "middleware.branch", get, option) // want: parser at middleware.go:24:44
	options := map[string]Option{}
	trpcgo.MustVoidQuery(r, "middleware.other", func(context.Context) (int, error) { return 0, nil }, options["none"])
}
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
