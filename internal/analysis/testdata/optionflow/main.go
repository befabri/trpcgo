// Package optionflow registers procedures whose options come from elsewhere:
// from variables, parameters, fields, functions, and other packages. The tests
// run Setup, and compare what the analysis finds with what the router has.
package optionflow

import (
	"context"
	"slices"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis/testdata/optionflow/shared"
)

func getUser(context.Context) (shared.User, error)       { return shared.User{}, nil }
func listUsers(context.Context) ([]shared.User, error)   { return nil, nil }
func getPost(context.Context) (shared.Post, error)       { return shared.Post{}, nil }
func getComment(context.Context) (shared.Comment, error) { return shared.Comment{}, nil }
func getStamp(context.Context) (stamp, error)            { return 0, nil }
func watch(context.Context) (<-chan shared.User, error)  { return nil, nil }
func same(next trpcgo.HandlerFunc) trpcgo.HandlerFunc    { return next }

func Setup(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "imported.variable", getUser, shared.Public)
	trpcgo.MustVoidQuery(r, "imported.function", getUser, shared.Sanitized())
	trpcgo.MustVoidQuery(r, "imported.chain", getUser, shared.Public.Use(same).WithMeta("meta"))
	trpcgo.MustVoidQuery(r, "imported.base", getUser, trpcgo.Procedure(shared.Public))
	trpcgo.MustVoidQuery(r, "imported.none", getUser, shared.Viewer)
	trpcgo.MustVoidQuery(r, "imported.nil", getUser, shared.Public, trpcgo.WithOutputParser(shared.None))
	trpcgo.MustVoidQuery(r, "imported.conversion", getUser, trpcgo.ProcedureOption((shared.Public)))
	trpcgo.MustVoidSubscribe(r, "imported.stream", watch, shared.Public)

	trpcgo.MustVoidQuery(r, "imported.plain", getUser, shared.PlainBase())
	trpcgo.MustVoidQuery(r, "imported.public", getUser, shared.PublicBase())

	parameters(r, shared.Public, shared.Viewer)
	parameters(trpcgo.NewRouter(), shared.Public.Use(same), shared.Viewer.With())
	group{r}.method(shared.Public)
	countdown(r, shared.Public, 2)
	generic(r, getUser, shared.Public)

	trpcgo.MustVoidQuery(r, "function.inner", getUser, inner())

	// Each call of a function has its own arguments.
	trpcgo.MustVoidQuery(r, "function.parser", getUser, with(shared.Public))
	trpcgo.MustVoidQuery(r, "function.none", getUser, with(shared.Viewer))
	trpcgo.MustVoidQuery(r, "function.both", getUser, with(shared.Public), with(shared.Viewer))
	trpcgo.MustVoidQuery(r, "function.nested", getUser,
		with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(
			with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(with(
				shared.Public,
			)))))))))))))))))))),
		)))))))))))))))))))),
	)
	trpcgo.MustVoidQuery(r, "function.deep.none", getUser, outer(shared.Viewer))
	trpcgo.MustVoidQuery(r, "function.deep.parser", getUser, outer(shared.Public))
	trpcgo.MustVoidQuery(r, "function.recursive", getUser, again(shared.Public, 3))
	trpcgo.MustVoidQuery(r, "function.generic", getUser, scrub(func(u *shared.User) { u.Password = "" }))
	trpcgo.MustVoidQuery(r, "function.generic2", getComment, scrubbed(func(c *shared.Comment) { c.Text = "" }))
	users := policy[shared.User]{func(u *shared.User) { u.Password = "" }}
	trpcgo.MustVoidQuery(r, "function.method", getUser, users.parser())
	trpcgo.MustVoidQuery(r, "function.method2", getUser, struct{ policy[shared.User] }{users}.again())
	trpcgo.MustVoidQuery(r, "function.method3", getUser, users.shared())
	pass(r, func(*shared.User) {})
	var filled keeper
	keep(&filled, func(*shared.User) {})
	trpcgo.MustVoidQuery(r, "function.filled", getUser, filled.option)
	trpcgo.MustVoidQuery(r, "function.other", getComment, trpcgo.Procedure(shared.Viewer, with(trpcgo.Use(same))))
	trpcgo.MustVoidQuery(r, "function.reassigned", getUser, replaced(shared.Public))
	trpcgo.MustVoidQuery(r, "function.type", getStamp, trpcgo.Procedure().With(twice(shared.Text)))

	base := shared.Public
	base = base.Use(same)
	trpcgo.MustVoidQuery(r, "variable.itself", getUser, base)
	viewer := shared.Viewer
	viewer = viewer.Use(same)
	trpcgo.MustVoidQuery(r, "variable.viewer", getUser, viewer)
	first := trpcgo.Procedure()
	second := first
	first = second
	trpcgo.MustVoidQuery(r, "variable.each", getUser, shared.Public, second, first)
	trpcgo.MustVoidQuery(r, "variable.nil", getUser, nil, trpcgo.ProcedureOption(nil))
	a, b := trpcgo.Procedure(), trpcgo.Procedure().Use(same)
	for range 3 {
		a, b = b, a
	}
	trpcgo.MustVoidQuery(r, "variable.swapped", getUser, a, b)
	trpcgo.MustVoidQuery(r, "variable.kept", getUser, kept(shared.Public))
	func() {
		trpcgo.MustVoidQuery(r, "variable.captured", getUser, base, viewer)
	}()

	s := server{viewer: shared.Viewer}
	s.viewer = s.viewer.Use(same)
	trpcgo.MustVoidQuery(r, "field.none", getUser, s.viewer)
	trpcgo.MustVoidQuery(r, "field.positional", getUser, server{shared.Viewer, nil}.viewer)

	pointers := []*pointer{{held: shared.Viewer}}
	number := new(counter)
	*number = counter{1} // changes no builder
	increment(&number.n)
	one := 1
	update(&number.n, &one)
	event := new(trpcgo.TrackedEvent[int])
	*event = trpcgo.Tracked("id", 1)
	_ = struct{ viewer int }{number.n} // holds no option
	trpcgo.MustVoidQuery(r, "field.pointer", getUser, pointers[0].held)
	trpcgo.MustVoidQuery(r, "field.generic", getUser, unbox(box[*trpcgo.ProcedureBuilder]{shared.Viewer}))

	none, both := shared.None, shared.None
	for range 3 {
		none, both = both, none
	}
	trpcgo.MustVoidQuery(r, "parser.nil", getUser, shared.Public, trpcgo.WithOutputParser(none))
	trpcgo.MustVoidQuery(r, "parser.typed", getUser, trpcgo.OutputParser[shared.User, shared.PublicUser](nil))
	trpcgo.MustVoidQuery(r, "parser.other", getPost, shared.Public)
	var never func(any) (any, error)
	trpcgo.MustVoidQuery(r, "parser.never", getUser, shared.Public, trpcgo.WithOutputParser(never))
	var unset trpcgo.ProcedureOption
	trpcgo.MustVoidQuery(r, "variable.unset", getUser, unset)
	trpcgo.MustVoidQuery(r, "parser.assigned", getUser, trpcgo.WithOutputParser(Redact))
	call := untyped
	call(r, func(v any) (any, error) { return v, nil })
	optional(r, shared.Viewer)

	valid := trpcgo.OutputValidator(func(shared.User) error { return nil })
	trpcgo.MustVoidQuery(r, "validator.typed", getUser, valid)
	trpcgo.MustVoidQuery(r, "validator.untyped", getUser, trpcgo.WithOutputValidator(func(any) error { return nil }))
	trpcgo.MustVoidQuery(r, "validator.after", getUser, shared.Public, valid)
	trpcgo.MustVoidQuery(r, "validator.base", getUser, shared.Public.With(valid).WithOutputValidator(nil).UseGuard())

	// A parser written on a registration is on no other.
	text := func(c shared.Comment) (string, error) { return c.Text, nil }
	trpcgo.MustVoidQuery(r, "written.argument", getComment, trpcgo.Procedure(trpcgo.OutputParser(text)))
	trpcgo.MustVoidQuery(r, "written.receiver", getComment, trpcgo.Procedure(trpcgo.OutputParser(text)).Use(same))
	trpcgo.MustVoidQuery(r, "written.elsewhere", getComment, []trpcgo.ProcedureOption{shared.Viewer}...)

	// Nothing says what a map holds. A parser after it decides, and one for
	// another type is not in it.
	options := map[string]trpcgo.ProcedureOption{"public": shared.Public, "viewer": shared.Viewer, "checked": shared.Checked()}
	trpcgo.MustVoidQuery(r, "unknown.typed", getUser, options["public"], trpcgo.OutputParser(func(shared.User) (int, error) { return 0, nil }))
	trpcgo.MustVoidQuery(r, "unknown.untyped", getUser, trpcgo.Procedure(options["public"]).WithOutputParser(func(v any) (any, error) { return v, nil }))
	trpcgo.MustVoidQuery(r, "unknown.cleared", getUser, options["public"], trpcgo.WithOutputParser(nil))
	trpcgo.MustVoidQuery(r, "unknown.list", listUsers, options["viewer"])
	trpcgo.MustVoidQuery(r, "unknown.checked", getPost, options["checked"])

	lists(r, shared.Public)
}

// lists registers with slices of options that nothing changes.
func lists(r *trpcgo.Router, more ...trpcgo.ProcedureOption) {
	none := []trpcgo.ProcedureOption{trpcgo.Use(same)}
	trpcgo.MustVoidQuery(r, "list.none", getUser, none...)
	trpcgo.MustVoidQuery(r, "list.parameter", getUser, more...)
	public := append(none, shared.Public)
	trpcgo.MustVoidQuery(r, "list.appended", getUser, public...)
	trpcgo.MustVoidQuery(r, "list.appendedTo", getUser, none...)
	trpcgo.MustVoidQuery(r, "list.builder", getUser, trpcgo.Procedure(public...).Use(same))
	trpcgo.MustVoidQuery(r, "list.cleared", getUser, trpcgo.Procedure(public...).WithOutputParser(nil))
	trpcgo.MustVoidQuery(r, "list.cloned", getUser, slices.Clone(public)...)
	trpcgo.MustVoidQuery(r, "list.joined", getUser, slices.Concat(public, none)...)
	trpcgo.MustVoidQuery(r, "list.last", getUser, []trpcgo.ProcedureOption{shared.Public, trpcgo.WithOutputParser(nil)}...)
	var empty []trpcgo.ProcedureOption
	trpcgo.MustVoidQuery(r, "list.empty", getUser, empty...)
	if empty != nil || len(public) == 0 {
		return
	}
	made := make([]trpcgo.ProcedureOption, 0, 2)
	made = append(made, trpcgo.Use(same))
	made = append(made, trpcgo.WithMeta(1))
	trpcgo.MustVoidQuery(r, "list.made", getUser, made...)

	// Each call of a function has its own arguments here, too.
	trpcgo.MustVoidQuery(r, "list.authed.none", getUser, authed())
	trpcgo.MustVoidQuery(r, "list.authed.one", getUser, authed(trpcgo.WithMeta(1), shared.Public))
	trpcgo.MustVoidQuery(r, "list.authed.slice", getUser, authed(public...))
	trpcgo.MustVoidQuery(r, "list.admin.one", getUser, admin(shared.Public))
	trpcgo.MustVoidQuery(r, "list.admin.none", getUser, admin())
	trpcgo.MustVoidQuery(r, "list.returned.one", getUser, logged(shared.Public)...)
	trpcgo.MustVoidQuery(r, "list.returned.none", getUser, logged()...)
	trpcgo.MustVoidQuery(r, "list.extended.one", getUser, extend(none, shared.Public)...)
	trpcgo.MustVoidQuery(r, "list.extended.none", getUser, extend(none)...)

	alias := public
	trpcgo.MustVoidQuery(r, "list.alias", getUser, alias...)
	routes := &routes{plain: none}
	routes.plain = append(none, trpcgo.WithMeta(1))
	trpcgo.MustVoidQuery(r, "list.field", getUser, routes.plain...)
}

type routes struct{ plain []trpcgo.ProcedureOption }

func authed(options ...trpcgo.ProcedureOption) *trpcgo.ProcedureBuilder {
	return trpcgo.Procedure(options...).Use(same)
}

func admin(options ...trpcgo.ProcedureOption) trpcgo.ProcedureOption {
	return authed(options...).WithMeta(len(options))
}

func logged(options ...trpcgo.ProcedureOption) []trpcgo.ProcedureOption {
	all := append([]trpcgo.ProcedureOption{trpcgo.Use(same)}, options...)
	return all
}

func extend(options []trpcgo.ProcedureOption, more ...trpcgo.ProcedureOption) []trpcgo.ProcedureOption {
	for _, option := range more {
		_ = option
	}
	return append(options, more...)
}

func parameters(r *trpcgo.Router, public, viewer *trpcgo.ProcedureBuilder) {
	trpcgo.MustVoidQuery(r, "parameter.public", getUser, public)
	trpcgo.MustVoidQuery(r, "parameter.viewer", getUser, viewer)
	trpcgo.MustVoidQuery(r, "parameter.last", getUser, public, viewer)
	trpcgo.MustVoidQuery(r, "parameter.both", getUser, viewer.With(public))
	either := viewer
	if r == nil {
		either = public
	}
	trpcgo.MustVoidQuery(r, "parameter.either", getPost, either) // public takes no post
}

type group struct{ router *trpcgo.Router }

func (g group) method(public trpcgo.ProcedureOption) {
	trpcgo.MustVoidQuery(g.router, "parameter.method", getUser, public)
}

func countdown(r *trpcgo.Router, public *trpcgo.ProcedureBuilder, n int) {
	if n > 0 {
		countdown(r, public.Use(same), n-1)
		return
	}
	trpcgo.MustVoidQuery(r, "parameter.recursive", getUser, public)
}

func generic[T any](r *trpcgo.Router, get func(context.Context) (shared.User, error), option T) {
	trpcgo.MustVoidQuery(r, "parameter.generic", get, any(option).(trpcgo.ProcedureOption), shared.Sanitized())
}

func kept[T any](option T) T { return option }

type server struct{ viewer, admin *trpcgo.ProcedureBuilder }

type pointer struct{ held *trpcgo.ProcedureBuilder }

type counter struct{ n int }

func update[T any](target, value *T) { *target = *value }

func increment[T ~int](n *T) { *n++; *n = *n + 1 }

type box[T any] struct{ held T }

func unbox[T any](b box[T]) T { return b.held }

// Redact is set by the tests, which the analysis does not load.
var Redact func(any) (any, error)

func untyped(r *trpcgo.Router, parse func(any) (any, error)) {
	trpcgo.MustVoidQuery(r, "parser.unknown", getUser, trpcgo.WithOutputParser(parse))
}

func optional(r *trpcgo.Router, viewer *trpcgo.ProcedureBuilder, _ ...trpcgo.ProcedureOption) {
	trpcgo.MustVoidQuery(r, "parameter.optional", getUser, viewer)
}

type stamp int

func (stamp) String() string { return "" }

// scrub returns a parser that keeps the type.
func scrub[T any](hide func(*T)) trpcgo.ProcedureOption {
	return trpcgo.OutputParser(func(v T) (T, error) { hide(&v); return v, nil })
}

// policy makes the parser of one type in a method.
type policy[T any] struct{ hide func(*T) }

func (p policy[T]) parser() trpcgo.ProcedureOption { return scrub(p.hide) }

func (p *policy[T]) shared() trpcgo.ProcedureOption { return scrub(p.hide) }

func (p policy[U]) again() trpcgo.ProcedureOption { return p.parser() }

func pass[T any](r *trpcgo.Router, hide func(*T)) { passed(r, scrub(hide)) }

func passed(r *trpcgo.Router, option trpcgo.ProcedureOption) {
	trpcgo.MustVoidQuery(r, "function.passed", getUser, option)
}

type keeper struct{ option trpcgo.ProcedureOption }

func keep[T any](k *keeper, hide func(*T)) { k.option = scrub(hide) }

func scrubbed[V any](hide func(*V)) trpcgo.ProcedureOption { return trpcgo.Procedure(scrub(hide)) }

func with(option trpcgo.ProcedureOption) *trpcgo.ProcedureBuilder { return trpcgo.Procedure(option) }

func outer(option trpcgo.ProcedureOption) trpcgo.ProcedureOption { return with(option) }

func again(option trpcgo.ProcedureOption, n int) trpcgo.ProcedureOption {
	if n == 0 {
		return option
	}
	return again(trpcgo.Procedure(option), n-1)
}

func twice(option trpcgo.ProcedureOption) trpcgo.ProcedureOption { return kept(kept(option)) }

func replaced(option trpcgo.ProcedureOption) trpcgo.ProcedureOption {
	option = shared.Public.With(option)
	return option
}

func inner() trpcgo.ProcedureOption {
	use := func(public func() trpcgo.ProcedureOption) trpcgo.ProcedureOption { return public() }
	use(func() trpcgo.ProcedureOption { return shared.Public })
	return shared.Viewer
}
