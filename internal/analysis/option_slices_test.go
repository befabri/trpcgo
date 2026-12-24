package analysis_test

import "testing"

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
	trpcgo.MustVoidQuery(r, "read.room", get, room...)
	three := room
	three = append(three, trpcgo.Use(same))
	four := append([]Option{trpcgo.Use(same), trpcgo.Use(same)}, trpcgo.Use(same))
	five := four
	five = append(five, trpcgo.Use(same))
	four = append(four, Public)
	trpcgo.MustVoidQuery(r, "changed.three", get, three...) // want: parser
	trpcgo.MustVoidQuery(r, "changed.five", get, five...) // want: parser

	returned := []Option{trpcgo.Use(same)}
	trpcgo.MustVoidQuery(r, "read.kept", get, trpcgo.Procedure(kept(returned)...))
	trpcgo.MustVoidQuery(r, "read.returned", get, returned...)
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

// Two slices with one array share its elements, and the room behind them. The
// router has the parser at each of these registrations, and the values that the
// slice was given do not show it.
func TestAnalyzeReportsSlicesThatShareAnArray(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "shared.go": mayHold(`package api

import (
	"slices"

	"github.com/befabri/trpcgo"
)

// three returns a slice with room for one more.
func three() []Option { return append([]Option{nil, nil}, nil) }

var common = []Option{nil}

func aliased() []Option {
	alias := common
	return alias
}

var cache []Option

func cached() []Option {
	options := []Option{nil}
	cache = options
	return options
}

func elements(r *trpcgo.Router) {
	aliased()[0] = Public
	trpcgo.MustVoidQuery(r, "elements.alias", get, common...) // want: parser
	fresh := cached()
	fresh[0] = Public
	trpcgo.MustVoidQuery(r, "elements.cache", get, cache...) // want: parser
	none := []Option{nil}
	same := with(none)
	same[0] = Public
	trpcgo.MustVoidQuery(r, "elements.with", get, none...) // want: parser
	all := []Option{nil}
	clipped := slices.Clip(all)
	clipped[0] = Public
	trpcgo.MustVoidQuery(r, "elements.clip", get, all...) // want: parser
	room := three()
	groups := map[string][]Option{"more": append(room, nil)}
	groups["more"][0] = Public
	trpcgo.MustVoidQuery(r, "elements.group", get, room...) // want: parser
	items := []Option{nil}
	held := list[Option]{items}
	items[0] = Public
	trpcgo.MustVoidQuery(r, "elements.generic", get, trpcgo.Procedure(held.all()...)) // want: parser
	set := &set[Option]{[]Option{nil}}
	set.first(Public)
	trpcgo.MustVoidQuery(r, "elements.set", get, set.items...) // want: parser
	argument := []Option{nil}
	argument[0] = Public
	trpcgo.MustVoidQuery(r, "elements.argument", get, trpcgo.Procedure(itself(argument)...)) // want: parser
	a := first{[]Option{nil}}
	b := second(a)
	b.options[0] = Public
	trpcgo.MustVoidQuery(r, "elements.converted", get, a.options...) // want: parser
	value := hidden
	value()[0] = Public
	trpcgo.MustVoidQuery(r, "elements.value", get, unseen...) // want: parser
}

func with(options []Option, more ...Option) []Option { return append(options, more...) }

type list[T any] struct{ items []T }

func (l list[T]) all() []T { return l.items }

type set[T any] struct{ items []T }

func (s *set[T]) first(item T) { s.items[0] = item }

func itself[T any](value T) T { return value }

type first struct{ options []Option }

type second struct{ options []Option }

var unseen = []Option{nil}

func hidden() []Option { return unseen }

var base = three()

func based(none bool) []Option {
	options := base
	if none {
		options = nil
	}
	return options
}

func appended(r *trpcgo.Router) {
	made := make([]Option, 1, 8)
	small, large := append(made, nil), append(made, Public)
	trpcgo.MustVoidQuery(r, "append.made", get, small...) // want: parser
	trpcgo.MustVoidQuery(r, "append.large", get, large...) // want: parser
	admin := append(based(false), nil)
	viewer := append(based(false), Public)
	trpcgo.MustVoidQuery(r, "append.result", get, admin...) // want: parser
	trpcgo.MustVoidQuery(r, "append.viewer", get, viewer...) // want: parser
	source := three()
	clipped := slices.Clip(append(source, nil))
	trpcgo.MustVoidQuery(r, "append.source", get, append(source, Public)...)
	trpcgo.MustVoidQuery(r, "append.clip", get, clipped...) // want: parser
	lent := three()
	one, two := extended(lent, nil), extended(lent, Public)
	trpcgo.MustVoidQuery(r, "append.helper", get, one...) // want: parser
	trpcgo.MustVoidQuery(r, "append.other", get, two...) // want: parser

	kept := make([]Option, 0, 8)
	kept = append(kept, nil)
	m := newModule(kept)
	kept = append(kept, nil)
	trpcgo.MustVoidQuery(r, "append.module", get, append(m.options, Public)...)
	trpcgo.MustVoidQuery(r, "append.kept", get, kept...) // want: parser
	long := make([]Option, 0, 8)
	long = append(long, nil)
	short := long
	long = append(long, nil)
	trpcgo.MustVoidQuery(r, "append.short", get, append(short, Public)...)
	trpcgo.MustVoidQuery(r, "append.long", get, long...) // want: parser
	both(r, append(three(), nil), append(three(), Public))
	twice := three()
	grow(r, twice, twice)
}

func extended(options []Option, more ...Option) []Option { return append(options, more...) }

type module struct{ options []Option }

func newModule(options []Option) *module { return &module{options: options} }

func both(r *trpcgo.Router, queries, mutations []Option) {
	trpcgo.MustVoidQuery(r, "append.queries", get, queries...)
	trpcgo.MustVoidQuery(r, "append.mutations", get, mutations...)
}

func grow(r *trpcgo.Router, queries, mutations []Option) {
	queries = append(queries, nil)
	mutations = append(mutations, Public)
	trpcgo.MustVoidQuery(r, "append.twice", get, queries...) // want: parser
	trpcgo.MustVoidQuery(r, "append.again", get, mutations...) // want: parser
}

// A copy of a struct has the slice of the first one, and then more elements.
func structs(r *trpcgo.Router) {
	b := builder{}.with(nil).with(nil).with(nil)
	authed := b.with(nil)
	register(r, b.options...)
	trpcgo.MustVoidQuery(r, "struct.value", get, authed.options...) // want: parser
	p := &pointer{}
	p.use(nil)
	p.use(nil)
	p.use(nil)
	c := p.clone()
	c.use(nil)
	register(trpcgo.NewRouter(), p.options...)
	trpcgo.MustVoidQuery(r, "struct.clone", get, c.options...) // want: parser
	q := &parent{options: three()}
	child := q.child(nil)
	trpcgo.MustVoidQuery(r, "struct.parent", get, append(q.options, Public)...)
	trpcgo.MustVoidQuery(r, "struct.child", get, child.options...) // want: parser
	all := []ranged{{three()}}
	for _, item := range all {
		item.options = append(item.options, nil)
		register(trpcgo.NewRouter(), all[0].options...)
		trpcgo.MustVoidQuery(r, "struct.range", get, item.options...) // want: parser
	}
	a := address{three()}
	more := a.with(nil)
	register(trpcgo.NewRouter(), a.options...)
	trpcgo.MustVoidQuery(r, "struct.address", get, more.options...) // want: parser
	one := listed{three()}
	list := []listed{one}
	list[0].options = append(list[0].options, nil)
	register(trpcgo.NewRouter(), one.options...)
	trpcgo.MustVoidQuery(r, "struct.list", get, trpcgo.Procedure(list[0].options...)) // want: parser
	v := pointed{three()}
	other := v.pointer()
	other.options = append(other.options, nil)
	register(trpcgo.NewRouter(), v.options...)
	trpcgo.MustVoidQuery(r, "struct.pointer", get, other.options...) // want: parser
	g := generic{three()}
	twin := twin(g)
	twin.options = append(twin.options, nil)
	register(trpcgo.NewRouter(), g.options...)
	trpcgo.MustVoidQuery(r, "struct.generic", get, twin.options...) // want: parser
}

type listed struct{ options []Option }

type pointed struct{ options []Option }

func (p pointed) pointer() *pointed { return &p }

type generic struct{ options []Option }

func twin[T any](value T) *T { return &value }

func register(r *trpcgo.Router, options ...Option) {
	trpcgo.MustVoidQuery(r, "struct.registered", get, append(options, Public)...)
}

type builder struct{ options []Option }

func (b builder) with(option Option) builder {
	b.options = append(b.options, option)
	return b
}

type pointer struct{ options []Option }

func (p *pointer) use(option Option) { p.options = append(p.options, option) }

func (p *pointer) clone() *pointer {
	c := *p
	return &c
}

type parent struct{ options []Option }

func (p *parent) child(options ...Option) *parent { return &parent{options: append(p.options, options...)} }

type ranged struct{ options []Option }

type address struct{ options []Option }

func (a address) with(option Option) *address {
	a.options = append(a.options, option)
	return &a
}
`)})
}
