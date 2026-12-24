package optionflow

import (
	"slices"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis/testdata/optionflow/shared"
)

type option = trpcgo.ProcedureOption

// lists registers with slices of options that nothing changes.
func lists(r *trpcgo.Router, more ...option) {
	none := []option{trpcgo.Use(same)}
	trpcgo.MustVoidQuery(r, "list.none", getUser, none...)
	trpcgo.MustVoidQuery(r, "list.parameter", getUser, more...)
	public := append(none, shared.Public)
	trpcgo.MustVoidQuery(r, "list.appended", getUser, public...)
	trpcgo.MustVoidQuery(r, "list.appendedTo", getUser, none...)
	trpcgo.MustVoidQuery(r, "list.builder", getUser, trpcgo.Procedure(public...).Use(same))
	trpcgo.MustVoidQuery(r, "list.cleared", getUser, trpcgo.Procedure(public...).WithOutputParser(nil))
	trpcgo.MustVoidQuery(r, "list.cloned", getUser, slices.Clone(public)...)
	trpcgo.MustVoidQuery(r, "list.joined", getUser, slices.Concat(public, none)...)
	trpcgo.MustVoidQuery(r, "list.last", getUser, []option{shared.Public, trpcgo.WithOutputParser(nil)}...)
	var empty []option
	trpcgo.MustVoidQuery(r, "list.empty", getUser, empty...)
	if empty != nil || len(public) == 0 {
		return
	}
	made := make([]option, 0, 2)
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

type routes struct{ plain []option }

func authed(options ...option) *trpcgo.ProcedureBuilder {
	return trpcgo.Procedure(options...).Use(same)
}

func admin(options ...option) option {
	return authed(options...).WithMeta(len(options))
}

func logged(options ...option) []option {
	all := append([]option{trpcgo.Use(same)}, options...)
	return all
}

func extend(options []option, more ...option) []option {
	for _, option := range more {
		_ = option
	}
	return append(options, more...)
}

// grownLists registers with slices that have room for more options. Nobody
// appends to one while another slice with more has its array.
func grownLists(r *trpcgo.Router) {
	var options []option
	options = append(options, trpcgo.Use(same))
	options = append(options, trpcgo.Use(same), trpcgo.Use(same))
	users(r, options...)
	users(trpcgo.NewRouter(), append(options, trpcgo.WithMeta("users"))...)
	trpcgo.MustVoidQuery(r, "grown.extended", getUser, extend(options, shared.Public)...)
	options = append(options, trpcgo.WithMeta(1))
	trpcgo.MustVoidQuery(r, "grown.options", getUser, options...)

	admin := append(options[:len(options):len(options)], trpcgo.WithMeta("admin"))
	viewer := append(slices.Clip(options), shared.Public)
	trpcgo.MustVoidQuery(r, "grown.admin", getUser, admin...)
	trpcgo.MustVoidQuery(r, "grown.viewer", getUser, viewer...)
	owned := append(made(), trpcgo.WithMeta("owned"))
	trpcgo.MustVoidQuery(r, "grown.owned", getUser, owned...)
	trpcgo.MustVoidQuery(r, "grown.made", getUser, append(made(), shared.Public)...)
	editor := edited(slices.Clip(options))
	options = append(options, trpcgo.WithMeta(3))
	trpcgo.MustVoidQuery(r, "grown.editor", getUser, editor...)
	trpcgo.MustVoidQuery(r, "grown.again", getUser, options...)
	groups := map[string][]option{"viewer": append(plain, shared.Public)}
	groups["viewer"][0] = shared.Public
	trpcgo.MustVoidQuery(r, "grown.plain", getUser, append(plain, trpcgo.WithMeta(len(groups)))...)
	trpcgo.MustVoidQuery(r, "grown.getter", getUser, plainOptions()...)

	a := newAPI(trpcgo.Use(same), trpcgo.Use(same), trpcgo.Use(same))
	a.use(trpcgo.WithMeta(1))
	a.register(r)
	trpcgo.MustVoidQuery(r, "grown.all", getUser, a.all()...)
	s := newSite(trpcgo.Use(same), trpcgo.Use(same), trpcgo.Use(same))
	s.register(r)
}

// made returns another slice each time.
func made() []option {
	options := []option{trpcgo.Use(same)}
	options = append(options, trpcgo.Use(same), trpcgo.Use(same))
	return options
}

func edited(options []option) []option { return append(options, trpcgo.WithMeta("editor")) }

var plain = []option{trpcgo.Use(same)}

func plainOptions() []option { return plain }

// users keeps no slice that it is given.
func users(r *trpcgo.Router, options ...option) {
	trpcgo.MustVoidQuery(r, "grown.users.list", getUser, options...)
	trpcgo.MustVoidQuery(r, "grown.users.get", getUser, append(options, shared.Public)...)
	options = append(options, trpcgo.WithMeta(2))
	trpcgo.MustVoidQuery(r, "grown.users.last", getUser, options...)
}

// site is a value that no other function keeps.
type site struct{ options []option }

func newSite(options ...option) site {
	var s site
	s.options = append(s.options, options...)
	return s
}

func (s site) register(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "grown.site.list", getUser, s.options...)
	trpcgo.MustVoidQuery(r, "grown.site.get", getUser, append(s.options, shared.Public)...)
	if count(s) > 0 {
		users(trpcgo.NewRouter(), s.options...)
	}
}

func count(s site) int { return len(s.options) }

// api is one struct that every function has by its pointer.
type api struct{ options []option }

func newAPI(options ...option) *api {
	var a api
	a.options = append(a.options, options...)
	return &a
}

func (a *api) use(more ...option) { a.options = append(a.options, more...) }

func (a *api) all() []option { return a.options }

func (a *api) register(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "grown.api.list", getUser, a.options...)
	trpcgo.MustVoidQuery(r, "grown.api.get", getUser, append(a.options, shared.Public)...)
	users(trpcgo.NewRouter(), a.options...)
	trpcgo.MustVoidQuery(r, "grown.api.last", getUser, a.options...)
}

// pairs registers with what functions return beside something else.
func pairs(r *trpcgo.Router) {
	base, err := both()
	if err != nil {
		return
	}
	trpcgo.MustVoidQuery(r, "pair.base", getUser, base)
	viewer, public := swapped()
	trpcgo.MustVoidQuery(r, "pair.viewer", getUser, viewer)
	trpcgo.MustVoidQuery(r, "pair.public", getUser, public)
	var options, _ = listed()
	trpcgo.MustVoidQuery(r, "pair.options", getUser, options...)
	first, second := named()
	trpcgo.MustVoidQuery(r, "pair.named", getUser, shared.Public, first, second)
}

func both() (*trpcgo.ProcedureBuilder, error) { return trpcgo.Procedure().Use(same), nil }

func builders() (option, option) { return shared.Public, shared.Viewer }

func forwarded() (option, option) { return builders() }

func swapped() (option, option) {
	public, viewer := forwarded()
	return viewer, public
}

func listed() ([]option, error) {
	options := []option{trpcgo.Use(same)}
	options = append(options, trpcgo.WithMeta(1), trpcgo.WithMeta(2))
	return options, nil
}

func named() (first, second option) {
	first = trpcgo.Use(same)
	return first, second
}
