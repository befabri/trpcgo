package analysis_test

import (
	"cmp"
	"fmt"
	"go/types"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/analysis/testdata/optionflow"
	"github.com/befabri/trpcgo/internal/analysis/testdata/outputparser"
	"golang.org/x/tools/go/packages"
)

// The router knows which parser each procedure has, so it is the judge.
func TestAnalyzeFindsTheOutputTypeThatTheRouterHas(t *testing.T) {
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
	return regexp.MustCompile(`(?m)("[a-z.]+")(.*// want: )parser( at .*)?$`).ReplaceAllStringFunc(source, func(line string) string {
		path := line[:strings.Index(line[1:], `"`)+2]
		before, at, _ := strings.Cut(line, "// want: parser")
		return before + "// want: the options of " + path + " may hold the output parser" + cmp.Or(at, " at api.go:25:38") +
			": write the parser on the registration, or trpcgo.WithOutputParser(nil) last if it has none"
	})
}

// A registration that has a parser on some calls only has no one type.
func TestAnalyzeReportsOptionsThatDiffer(t *testing.T) {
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
	reportsWanted(t, map[string]string{"api.go": parserHeader, "broken.go": mayHold(`package api

import (
	"example.test/lib"
	"github.com/befabri/trpcgo"
)

func broken(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "broken.conversion", get, lib.Conversion) // want: parser at api.go:25:38 and at lib/lib.go:19:19 and at lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.result", get, lib.Result()) // want: parser at api.go:25:38 and at lib/lib.go:19:19 and at lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.results", get, lib.Results()) // want: parser at api.go:25:38 and at lib/lib.go:19:19 and at lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.fields", get, lib.Fields.Option) // want: parser at api.go:25:38 and at lib/lib.go:19:19 and at lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.missing", get, lib.Missing) // want: parser at api.go:25:38 and at lib/lib.go:19:19 and at lib/lib.go:21:23
	trpcgo.MustVoidQuery(r, "broken.argument", get, lib.Argument)
}
`), "lib/lib.go": `package lib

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

func generic(r *trpcgo.Router) {
	base := trpcgo.Procedure()
	set(base, *base.With(Public))
	trpcgo.MustVoidQuery(r, "generic.base", get, base) // want: parser
}
`)})
}

// Reading every call with its own arguments would take longer than any build.
func TestAnalyzeReadsFunctionsThatCallEachOtherTwice(t *testing.T) {
	source := "package api\n\nimport \"github.com/befabri/trpcgo\"\n\nfunc f0(option Option) Option { return option }\n"
	const depth = 40
	for i := range depth {
		source += fmt.Sprintf("func f%[1]d(option Option) Option { return trpcgo.Procedure(f%[2]d(option), f%[2]d(option)) }\n", i+1, i)
	}
	dir := writeModule(t, map[string]string{"api.go": parserHeader, "twice.go": source + fmt.Sprintf(`
func twice(r *trpcgo.Router) { trpcgo.MustVoidQuery(r, "twice", get, f%d(trpcgo.Use(same))) }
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
	if len(result.Procedures) != 5 {
		t.Errorf("got %d procedures, want 5", len(result.Procedures))
	}
	for _, p := range result.Procedures {
		if !types.Identical(p.OutputType, types.Universe.Lookup("any").Type()) {
			t.Errorf("%s sends %s, want any", p.Path, p.OutputType)
		}
	}
}

// The parser is made where its types are named, and set where they are not.
func TestAnalyzeReportsParsersMadeByAValue(t *testing.T) {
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
	reportsWanted(t, map[string]string{"api.go": strings.Replace(parserHeader, "var Public = trpcgo.Procedure(trpcgo.OutputParser(public))", "", 1), "removed.go": mayHold(`package api

import "github.com/befabri/trpcgo"

func removed(r *trpcgo.Router) {
	options := []Option{trpcgo.WithOutputParser(nil)}
	trpcgo.MustVoidQuery(r, "removed.none", get, options...)
	trpcgo.MustVoidQuery(r, "removed.parser", get, trpcgo.Procedure(trpcgo.OutputParser(public)).With(options...)) // want: parser at removed.go:8:73
}
`)})
}

// Any of these parsers may take the user that get returns.
func TestAnalyzeReportsParsersThatMayTakeTheOutput(t *testing.T) {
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

// So may the parser of one type take what a handler of any type returns.
func TestAnalyzeReportsParsersThatMayTakeAnyOutput(t *testing.T) {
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

// The function that makes a parser does not know its types here.
func TestAnalyzeReportsParserOfTypeParameter(t *testing.T) {
	reportsWanted(t, map[string]string{"api.go": parserHeader, "generic.go": `package api

import "github.com/befabri/trpcgo"

func parser[T, P any](fn func(T) (P, error)) Option { return trpcgo.OutputParser(fn) }

func generic(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "generic.parser", get, parser(public)) // want: the types of "generic.parser" depend on a type parameter
}
`})
}

// Teach optionSearch.builtin what a new function does to the output parser, and
// add it here.
func TestEveryProcedureOptionIsKnown(t *testing.T) {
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
