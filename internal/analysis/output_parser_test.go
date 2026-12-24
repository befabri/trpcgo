package analysis_test

import (
	"cmp"
	"fmt"
	"go/types"
	"regexp"
	"strings"
	"testing"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/analysis/testdata/optionflow"
	"github.com/befabri/trpcgo/internal/analysis/testdata/outputparser"
	"github.com/befabri/trpcgo/internal/modtest"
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
			result, err := analysis.Analyze([]string{"."}, modtest.Fixture(t, name), analysis.Options{})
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
// What cannot be followed comes after a semicolon, or need not be said. For "want:
// clip options" the message offers to append to a slice without room.
func mayHold(source string) string {
	spread := regexp.MustCompile(`, ([\w.]+)\.\.\.\) +//`)
	return regexp.MustCompile(`(?m)("[a-z.]+")(.*// want: )(parser|clip)(.*)?$`).ReplaceAllStringFunc(source, func(line string) string {
		path := line[:strings.Index(line[1:], `"`)+2]
		if before, clip, ok := strings.Cut(line, "// want: clip "); ok {
			return before + "// want: the options of " + path + " may hold the output parser at api.go:25:38: append to slices.Clip(" + clip + ") there"
		}
		before, after, _ := strings.Cut(line, "// want: parser")
		at, lost, _ := strings.Cut(after, "; ")
		held := " the output parser" + cmp.Or(at, " at api.go:25:38")
		if lost != "" {
			held = " an output parser, such as the one" + cmp.Or(at, " at api.go:25:38") + ", as " + lost
		}
		advice := "write the parser on the registration, or trpcgo.WithOutputParser(nil) last if it has none"
		if options := spread.FindStringSubmatch(line); options != nil {
			advice = fmt.Sprintf("pass trpcgo.Procedure(%[1]s...).With and the parser, or trpcgo.Procedure(%[1]s...).WithOutputParser(nil) if it has none", options[1])
		}
		return before + "// want: the options of " + path + " may hold" + held + ": " + advice
	})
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

// Another package may call any function that returns a parser, and pass that on.
func TestAnalyzeReportsParsersThatNothingCalls(t *testing.T) {
	t.Parallel()
	header, _, _ := strings.Cut(parserHeader, "var Public")
	for _, unused := range []string{
		`func Unused[T any]() Option { return trpcgo.
OutputParser(func(v T) (string, error) { return "", nil }) }`,
		`func Unused() ([]Option, error) { return []Option{trpcgo.
OutputParser(name)}, nil }`,
	} {
		reportsWanted(t, map[string]string{"api.go": header, "unused.go": mayHold(`package api

import "github.com/befabri/trpcgo"

` + unused + `

var Options = map[string]Option{}

func Setup(r *trpcgo.Router, option func() Option) {
	trpcgo.MustVoidQuery(r, "called", get, option()) // want: parser at unused.go:6:1
	trpcgo.MustVoidQuery(r, "exported", get, Options["user"]) // want: parser at unused.go:6:1
}
`)})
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
	header, _, _ := strings.Cut(parserHeader, "var Public")
	for parser, list := range map[string]string{
		"OutputParser(public)": "",
		"OutputParser(func(Text[int]) (int, error) { return 0, nil })":    "",
		"OutputParser(func(list []T) (T, error) { return list[0], nil })": "// want: parser at lost.go:14:1",
	} {
		reportsWanted(t, map[string]string{"api.go": header, "lost.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Text[T any] struct{ value T }

func (Text[T]) MarshalText() ([]byte, error) { return nil, nil }

func first[T any]() Option { return trpcgo.
` + parser + ` }

func lost[T any](r *trpcgo.Router, options map[string]Option) {
	trpcgo.MustVoidQuery(r, "lost.list", func(context.Context) ([]User, error) { return nil, nil }, options["get"]) ` + list + `
	trpcgo.MustVoidQuery(r, "lost.interface", func(context.Context) (any, error) { return nil, nil }, options["get"]) // want: parser at lost.go:14:1
	trpcgo.MustVoidQuery(r, "lost.parameter", func(context.Context) (Text[T], error) { panic("") }, options["get"]) // want: parser at lost.go:14:1
}
`)})
	}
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
	for constraint, version := range map[string]string{
		"~string":                     "",
		"interface{ Compare(T) int }": "// want: parser at size.go:14:1",
	} {
		reportsWanted(t, map[string]string{"api.go": header, "size.go": mayHold(`package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Version struct{}

func (Version) Compare(Version) int { return 0 }

func Size[T ` + constraint + `]() Option { return trpcgo.
OutputParser(func(v T) (int, error) { return 0, nil }) }

func sizes(r *trpcgo.Router, options []Option) {
	trpcgo.MustVoidQuery(r, "size.any", func(context.Context) (any, error) { return nil, nil }, options...) // want: parser at size.go:14:1
	trpcgo.MustVoidQuery(r, "size.text", func(context.Context) (string, error) { return "", nil }, options...) // want: parser at size.go:14:1
	trpcgo.MustVoidQuery(r, "size.version", func(context.Context) (Version, error) { return Version{}, nil }, options...) ` + version + `
}
`)})
	}
}

// A function may call itself with a type that is always another one.
func TestAnalyzeReadsEndlessTypeArguments(t *testing.T) {
	t.Parallel()
	_, without := analyzeTimed(t, map[string]string{"api.go": parserHeader})
	_, with := analyzeTimed(t, map[string]string{"api.go": parserHeader, "endless.go": `package api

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
	if with > 10*without {
		t.Errorf("the analysis took %s, and %s without the calls", with, without)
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

func passed[P any](parse func(User) (P, error)) Option { return trpcgo.OutputParser(parse) }

// Nothing says what the type is, so there is none to declare elsewhere.
func register[P any](r *trpcgo.Router, parse func(User) (P, error)) {
	trpcgo.MustVoidQuery(r, "register.own", get, trpcgo.OutputParser(parse)) // want: the types of "register.own" depend on a type parameter
	trpcgo.MustVoidQuery(r, "register.passed", get, passed(parse)) // want: the types of "register.passed" depend on a type parameter
	trpcgo.MustVoidQuery(r, "register.other", get, parser[P]()) // want: the output parser of "register.other"` + names + `
}

func generic(r *trpcgo.Router) {
	register(r, public)
	trpcgo.MustVoidQuery(r, "generic.named", get, named[User]()) // want: the output parser of "generic.named"` + names + `
	trpcgo.MustVoidQuery(r, "generic.tagged", get, tagged[User]()) // want: the output parser of "generic.tagged"` + names + `
	trpcgo.MustVoidQuery(r, "generic.parser", get, parser[int]()) // want: the output parser of "generic.parser"` + names + `
}
`})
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
