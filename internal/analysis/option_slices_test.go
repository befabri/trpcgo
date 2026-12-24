package analysis_test

import (
	"testing"
)

// Only a slice that nothing else can change has the options it was made of.
func TestAnalyzeReportsSlicesThatMayChange(t *testing.T) {
	t.Parallel()
	reportsWanted(t, map[string]string{"api.go": parserHeader, "changed.go": mayHold(`package api

import (
	"fmt"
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

type stack[T any] struct{ items []T }

func (s *stack[T]) push(item T) { s.items = append(s.items, item) }

type shown []Option

func (s shown) String() string {
	s[0] = Public
	return ""
}

func show[S ~[]Option](options S) {
	fmt.Println(options)
	trpcgo.MustVoidQuery(trpcgo.NewRouter(), "changed.shown", get, options...) // want: parser
}

func changed(r *trpcgo.Router, c changer) {
	set := []Option{trpcgo.Use(same)}
	set[0] = Public
	trpcgo.MustVoidQuery(r, "changed.set", get, set...) // want: parser
	ranged := []Option{trpcgo.Use(same)}
	for _, ranged[0] = range []Option{Public} {
	}
	trpcgo.MustVoidQuery(r, "changed.ranged", get, ranged...) // want: parser
	wrapped := []Option{trpcgo.Use(same)}
	for _, (wrapped[0]) = range []Option{Public} {
	}
	trpcgo.MustVoidQuery(r, "changed.wrapped", get, wrapped...) // want: parser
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

	// A slice among the elements that append adds is kept as it is.
	element := []Option{trpcgo.Use(same)}
	groups := append([][]Option{}, element)
	groups[0][0] = Public
	trpcgo.MustVoidQuery(r, "changed.element", get, element...) // want: parser
	pushed := []Option{trpcgo.Use(same)}
	var s stack[[]Option]
	s.push(pushed)
	s.items[0][0] = Public
	trpcgo.MustVoidQuery(r, "changed.pushed", get, pushed...) // want: parser

	// Only a method of its own can change a slice that is printed.
	printed := []Option{trpcgo.Use(same)}
	fmt.Println(printed)
	trpcgo.MustVoidQuery(r, "read.printed", get, printed...)
	named := shown{trpcgo.Use(same)}
	fmt.Println(named)
	trpcgo.MustVoidQuery(r, "changed.named", get, named...) // want: parser
	show(shown{trpcgo.Use(same)})

	// Handlers get the meta that a registration has.
	meta := []Option{trpcgo.Use(same)}
	trpcgo.MustVoidQuery(r, "read.meta", get, trpcgo.WithMeta(meta))
	trpcgo.MustVoidQuery(r, "changed.meta", get, meta...) // want: parser

	// These two share the array behind room, which has space for one more.
	room := append([]Option{trpcgo.Use(same), trpcgo.Use(same)}, trpcgo.Use(same))
	one := append(room, trpcgo.Use(same))
	two := append(room, Public)
	trpcgo.MustVoidQuery(r, "changed.one", get, one...) // want: clip room
	trpcgo.MustVoidQuery(r, "changed.two", get, two...) // want: clip room
	trpcgo.MustVoidQuery(r, "read.room", get, room...)
	three := room
	three = append(three, trpcgo.Use(same))
	four := append([]Option{trpcgo.Use(same), trpcgo.Use(same)}, trpcgo.Use(same))
	five := four
	five = append(five, trpcgo.Use(same))
	four = append(four, Public)
	trpcgo.MustVoidQuery(r, "changed.three", get, three...) // want: clip three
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
	trpcgo.MustVoidQuery(r, "append.made", get, small...) // want: clip made
	trpcgo.MustVoidQuery(r, "append.large", get, large...) // want: clip made
	admin := append(based(false), nil)
	viewer := append(based(false), Public)
	trpcgo.MustVoidQuery(r, "append.result", get, admin...) // want: clip based(false)
	trpcgo.MustVoidQuery(r, "append.viewer", get, viewer...) // want: clip based(false)
	source := three()
	clipped := slices.Clip(append(source, nil))
	trpcgo.MustVoidQuery(r, "append.source", get, append(source, Public)...)
	trpcgo.MustVoidQuery(r, "append.clip", get, clipped...) // want: clip source
	lent := three()
	one, two := extended(lent, nil), extended(lent, Public)
	trpcgo.MustVoidQuery(r, "append.helper", get, one...) // want: clip options
	trpcgo.MustVoidQuery(r, "append.other", get, two...) // want: clip options

	kept := make([]Option, 0, 8)
	kept = append(kept, nil)
	m := newModule(kept)
	kept = append(kept, nil)
	trpcgo.MustVoidQuery(r, "append.module", get, append(m.options, Public)...)
	trpcgo.MustVoidQuery(r, "append.kept", get, kept...) // want: clip kept
	long := make([]Option, 0, 8)
	long = append(long, nil)
	short := long
	long = append(long, nil)
	trpcgo.MustVoidQuery(r, "append.short", get, append(short, Public)...)
	trpcgo.MustVoidQuery(r, "append.long", get, long...) // want: clip long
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
	trpcgo.MustVoidQuery(r, "append.twice", get, queries...) // want: clip queries
	trpcgo.MustVoidQuery(r, "append.again", get, mutations...) // want: parser
}

// A copy of a struct has the slice of the first one, and then more elements.
func structs(r *trpcgo.Router) {
	b := builder{}.with(nil).with(nil).with(nil)
	authed := b.with(nil)
	register(r, b.options...)
	trpcgo.MustVoidQuery(r, "struct.value", get, authed.options...) // want: clip b.options
	p := &pointer{}
	p.use(nil)
	p.use(nil)
	p.use(nil)
	c := p.clone()
	c.use(nil)
	register(trpcgo.NewRouter(), p.options...)
	trpcgo.MustVoidQuery(r, "struct.clone", get, c.options...) // want: clip p.options
	q := &parent{options: three()}
	child := q.child(nil)
	trpcgo.MustVoidQuery(r, "struct.parent", get, append(q.options, Public)...)
	trpcgo.MustVoidQuery(r, "struct.child", get, child.options...) // want: clip p.options
	all := []ranged{{three()}}
	for _, item := range all {
		item.options = append(item.options, nil)
		register(trpcgo.NewRouter(), all[0].options...)
		trpcgo.MustVoidQuery(r, "struct.range", get, item.options...) // want: clip item.options
	}
	a := address{three()}
	more := a.with(nil)
	register(trpcgo.NewRouter(), a.options...)
	trpcgo.MustVoidQuery(r, "struct.address", get, more.options...) // want: clip a.options
	one := listed{three()}
	list := []listed{one}
	list[0].options = append(list[0].options, nil)
	register(trpcgo.NewRouter(), one.options...)
	trpcgo.MustVoidQuery(r, "struct.list", get, trpcgo.Procedure(list[0].options...)) // want: clip list[0].options
	v := pointed{three()}
	other := v.pointer()
	other.options = append(other.options, nil)
	register(trpcgo.NewRouter(), v.options...)
	trpcgo.MustVoidQuery(r, "struct.pointer", get, other.options...) // want: clip other.options
	g := generic{three()}
	twin := twin(g)
	twin.options = append(twin.options, nil)
	register(trpcgo.NewRouter(), g.options...)
	trpcgo.MustVoidQuery(r, "struct.generic", get, twin.options...) // want: clip twin.options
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

// Each package has two slices with one array, and appends to both. The router has
// the parser at each of these registrations.
func TestAnalyzeReportsWhatMayAppendToAnArray(t *testing.T) {
	t.Parallel()
	files := map[string]string{"api.go": parserHeader}
	for name, source := range map[string]string{
		// One function returns both.
		"results": `
func groups() ([]Option, []Option) {
	base := three()
	return append(base, nil), append(base, Public)
}

func Setup(r *trpcgo.Router) {
	admin, viewer := groups()
	trpcgo.MustVoidQuery(r, "results.admin", get, admin...)   // want: clip base
	trpcgo.MustVoidQuery(r, "results.viewer", get, viewer...) // want: clip base
}
`,
		"named": `
func groups() (a, b []Option) {
	base := three()
	a = append(base, nil)
	b = append(base, Public)
	return
}

func Setup(r *trpcgo.Router) {
	a, b := groups()
	trpcgo.MustVoidQuery(r, "named.a", get, a...) // want: clip base
	trpcgo.MustVoidQuery(r, "named.b", get, b...) // want: parser
}
`,
		"same": `
func groups() ([]Option, []Option) {
	base := three()
	return base, base
}

func Setup(r *trpcgo.Router) {
	admin, viewer := groups()
	admin = append(admin, nil)
	viewer = append(viewer, Public)
	trpcgo.MustVoidQuery(r, "same.admin", get, admin...)   // want: clip admin
	trpcgo.MustVoidQuery(r, "same.viewer", get, viewer...) // want: parser
}
`,
		"elements": `
func groups() ([]Option, []Option) {
	base := []Option{nil}
	return base, base
}

func Setup(r *trpcgo.Router) {
	admin, viewer := groups()
	viewer[0] = Public
	trpcgo.MustVoidQuery(r, "elements.admin", get, admin...) // want: parser
	fresh := list()
	fresh[0] = Public
	trpcgo.MustVoidQuery(r, "elements.cache", get, cache...) // want: parser
}

var cache []Option

func list() []Option {
	options := []Option{nil}
	cache = slices.Clip(options)
	return options
}
`,
		"assigned": `
var common = []Option{nil}

func pair() ([]Option, []Option) { return []Option{nil}, common }

func Setup(r *trpcgo.Router) {
	groups := map[string][]Option{}
	var a []Option
	a, groups["x"] = pair()
	groups["x"][0] = Public
	trpcgo.MustVoidQuery(r, "assigned.a", get, a...)
	trpcgo.MustVoidQuery(r, "assigned.common", get, common...) // want: parser
}
`,
		"builder": `
func groups() ([]Option, Builder) {
	base := three()
	return append(base, nil), trpcgo.Procedure(append(base, Public)...)
}

func Setup(r *trpcgo.Router) {
	admin, viewer := groups()
	trpcgo.MustVoidQuery(r, "builder.admin", get, admin...) // want: clip base
	trpcgo.MustVoidQuery(r, "builder.viewer", get, viewer)
}
`,
		"clipped": `
var common = three()

func admins() []Option { return slices.Clip(append(common, nil)) }

func viewers() []Option { return slices.Clip(append(common, Public)) }

func Setup(r *trpcgo.Router) {
	admin, viewer := admins(), viewers()
	trpcgo.MustVoidQuery(r, "clipped.admin", get, admin...)   // want: clip common
	trpcgo.MustVoidQuery(r, "clipped.viewer", get, viewer...) // want: clip common
}
`,
		// What was added before the clip is in the room of options.
		"added": `
var added []Option

func list() []Option {
	options := three()
	added = slices.Clip(append(options, nil))
	return options
}

func Setup(r *trpcgo.Router) {
	options := list()
	options = append(options, Public)
	trpcgo.MustVoidQuery(r, "added.a", get, added...) // want: clip options
}
`,
		"element": `
func Setup(r *trpcgo.Router) {
	options := three()
	groups := append([][]Option{}, options)
	options = append(options, nil)
	_ = append(groups[0], Public)
	trpcgo.MustVoidQuery(r, "element.a", get, options...) // want: parser
}
`,
		// The other goroutine appends before it sends.
		"receive": `
func Setup(r *trpcgo.Router) {
	base, done := three(), make(chan string)
	go func() {
		_ = len(append(base, Public))
		done <- ""
	}()
	trpcgo.MustVoidQuery(r, "receive.a", get, append(append(base, nil), trpcgo.WithMeta(<-done))...) // want: clip base
}
`,
		// A closure keeps the slice until it runs.
		"mounts": `
var common = three()

func users(options ...Option) func(*trpcgo.Router) {
	options = append(options, nil)
	return func(r *trpcgo.Router) {
		trpcgo.MustVoidQuery(r, "mounts.users", get, options...) // want: clip options
	}
}

func profiles(options ...Option) func(*trpcgo.Router) {
	return func(r *trpcgo.Router) {
		trpcgo.MustVoidQuery(r, "mounts.profiles", get, append(options, Public)...)
	}
}

func Setup(r *trpcgo.Router) {
	mountUsers, mountProfiles := users(common...), profiles(common...)
	mountProfiles(r)
	mountUsers(r)
}
`,
		"captured": `
func list() ([]Option, func(*trpcgo.Router)) {
	options := []Option{nil}
	return options, func(r *trpcgo.Router) {
		trpcgo.MustVoidQuery(r, "captured.list", get, options...) // want: parser
	}
}

func Setup(r *trpcgo.Router) {
	options, register := list()
	options[0] = Public
	register(r)
}
`,
		// Nothing is over before the function returns, or what it defers.
		"deferred": `
var common = three()

func options(r *trpcgo.Router) []Option {
	defer func() { trpcgo.MustVoidQuery(r, "deferred.profiles", get, append(common, Public)...) }()
	return append(common, nil)
}

func Setup(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "deferred.users", get, options(r)...) // want: clip common
}
`,
		"later": `
func register(r *trpcgo.Router, options ...Option) {
	trpcgo.MustVoidQuery(r, "later.helper", get, options...) // want: clip base
}

var common = three()

func result() []Option { return append(common, nil) }

func Setup(r *trpcgo.Router) {
	base := three()
	defer trpcgo.MustVoidQuery(r, "later.direct", get, append(base, nil)...) // want: clip base
	defer register(r, append(base, nil)...)
	defer trpcgo.MustVoidQuery(r, "later.result", get, result()...) // want: clip common
	trpcgo.MustVoidQuery(r, "later.base", get, append(base, Public)...)
	trpcgo.MustVoidQuery(r, "later.common", get, append(common, Public)...)
}
`,
		"lent": `
func count(options []Option) { _ = len(append(options, Public)) }

func options() []Option {
	base := three()
	defer count(base)
	return append(base, nil)
}

func Setup(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "lent.user", get, options()...) // want: clip base
}
`,
		"beside": `
func users(r *trpcgo.Router, next chan bool, options ...Option) {
	options = append(options, nil)
	next <- true
	<-next
	trpcgo.MustVoidQuery(r, "beside.users", get, options...) // want: clip options
	next <- true
}

func Setup(r *trpcgo.Router) {
	common, next := three(), make(chan bool)
	go users(r, next, common...)
	<-next
	trpcgo.MustVoidQuery(r, "beside.profiles", get, append(common, Public)...)
	next <- true
	<-next
}
`,
		"grown": `
func users(r *trpcgo.Router, next chan bool, options ...Option) {
	<-next
	trpcgo.MustVoidQuery(r, "grown.users", get, append(options, Public)...)
	next <- true
}

func Setup(r *trpcgo.Router) {
	common, next := three(), make(chan bool)
	go users(r, next, common...)
	common = append(common, nil)
	next <- true
	<-next
	trpcgo.MustVoidQuery(r, "grown.common", get, common...) // want: clip common
}
`,
		"parameter": `
func users(r *trpcgo.Router, options ...Option) {
	base := options
	options = append(options, nil)
	trpcgo.MustVoidQuery(r, "parameter.public", get, append(base, Public)...)
	trpcgo.MustVoidQuery(r, "parameter.users", get, options...) // want: clip options
}

func Setup(r *trpcgo.Router) {
	options := three()
	options = append(options, nil, nil)
	users(r, options...)
}
`,
		"during": `
var common = three()

func Setup(r *trpcgo.Router) { users(r, common...) }

func users(r *trpcgo.Router, options ...Option) {
	options = append(options, nil)
	profiles(r)
	trpcgo.MustVoidQuery(r, "during.users", get, options...) // want: clip options
}

func profiles(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "during.profiles", get, append(common, Public)...)
}
`,
		"dynamic": `
type module interface {
	register(r *trpcgo.Router, options ...Option)
}

type users struct{}

var common = three()

func (users) register(r *trpcgo.Router, options ...Option) {
	options = append(options, Public)
	profiles(r)
	trpcgo.MustVoidQuery(r, "dynamic.users", get, options...) // want: parser
}

func profiles(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "dynamic.profiles", get, trpcgo.Procedure(append(common, nil)...)) // want: parser
}

func Setup(r *trpcgo.Router) { module(users{}).register(r, common...) }
`,
		// The parameter of a function is a variable like another one in it, and one
		// for each call.
		"assignment": `
func users(r *trpcgo.Router, options ...Option) {
	authed := three()
	options = authed
	authed = append(authed, nil)
	trpcgo.MustVoidQuery(r, "assignment.public", get, append(options, Public)...)
	trpcgo.MustVoidQuery(r, "assignment.authed", get, authed...) // want: clip authed
}

func Setup(r *trpcgo.Router) { users(r) }
`,
		"recursive": `
func mount(r *trpcgo.Router, depth int, options []Option) []Option {
	if depth == 0 {
		return options
	}
	inner := mount(r, depth-1, options)
	options = append(options, nil)
	inner = append(inner, Public)
	trpcgo.MustVoidQuery(r, "recursive.options", get, options...) // want: parser
	trpcgo.MustVoidQuery(r, "recursive.inner", get, inner...)     // want: parser
	return nil
}

func set(r *trpcgo.Router, depth int, options []Option) []Option {
	if depth == 0 {
		return options
	}
	inner := set(r, depth-1, options)
	inner[0] = Public
	trpcgo.MustVoidQuery(r, "recursive.set", get, options...) // want: parser
	return nil
}

func Setup(r *trpcgo.Router) {
	mount(r, 1, three())
	set(r, 1, []Option{nil})
}
`,
		// A type parameter may stand for the slice.
		"generic": `
func register[S ~[]Option](r *trpcgo.Router, options S) {
	options[0] = Public
	trpcgo.MustVoidQuery(r, "generic.register", get, options...) // want: parser
}

func set[S ~[]E, E any](options S, option E) S {
	options[0] = option
	return options
}

func shared[S ~[]Option](r *trpcgo.Router, options S) {
	user := append([]Option(options), nil)
	trpcgo.MustVoidQuery(r, "generic.public", get, append(options, Public)...)
	trpcgo.MustVoidQuery(r, "generic.user", get, user...) // want: clip []Option(options)
}

type box[T any] struct{ value T }

func (b *box[T]) get() T { return b.value }

func (b *box[T]) set(value T) T {
	b.value = value
	return value
}

func twice[T any](value T) (T, T) { return value, value }

func Setup(r *trpcgo.Router) {
	register(r, []Option{nil})
	trpcgo.MustVoidQuery(r, "generic.set", get, trpcgo.Procedure(set([]Option{nil}, Option(Public))...)) // want: parser
	shared(r, three())
	b := &box[[]Option]{[]Option{nil}}
	b.get()[0] = Public
	trpcgo.MustVoidQuery(r, "generic.get", get, trpcgo.Procedure(b.get()...)) // want: parser
	c := &box[[]Option]{}
	value := c.set([]Option{nil})
	c.value[0] = Public
	trpcgo.MustVoidQuery(r, "generic.value", get, value...) // want: parser
	one, two := twice(three())
	one, two = append(one, nil), append(two, Public)
	trpcgo.MustVoidQuery(r, "generic.one", get, one...) // want: clip one
	trpcgo.MustVoidQuery(r, "generic.two", get, two...) // want: parser
}
`,
		// Without more elements, append returns the slice that it is given.
		"nothing": `
var common = three()

func authed(more ...Option) []Option { return append(slices.Clip(append(common, nil)), more...) }

func logged(more ...Option) []Option { return append(append(common, nil), more...) }

func joined() []Option { return append(append(common, nil), last(append(common, Public))...) }

func last(options []Option) []Option { return nil }

func Setup(r *trpcgo.Router) {
	one, two := authed(), logged()
	trpcgo.MustVoidQuery(r, "nothing.joined", get, joined()...) // want: clip common
	trpcgo.MustVoidQuery(r, "nothing.common", get, append(common, Public)...)
	trpcgo.MustVoidQuery(r, "nothing.one", get, one...) // want: clip common
	trpcgo.MustVoidQuery(r, "nothing.two", get, two...) // want: clip common
}
`,
		"again": `
var common = three()

func users(r *trpcgo.Router, depth int, options ...Option) {
	if depth > 0 {
		options = append(options, nil)
		users(trpcgo.NewRouter(), depth-1, common...)
	} else {
		options = append(options, Public, trpcgo.WithOutputParser(nil))
	}
	trpcgo.MustVoidQuery(r, "again.users", get, options...) // want: clip options
}

func Setup(r *trpcgo.Router) { users(r, 1, common...) }
`,
		// Both are in one expression.
		"call": `
func with(options []Option, more ...Option) []Option { return append(options, more...) }

func both(r *trpcgo.Router, admin, viewer []Option) {
	trpcgo.MustVoidQuery(r, "call.admin", get, admin...)   // want: clip options
	trpcgo.MustVoidQuery(r, "call.viewer", get, viewer...) // want: clip options
}

func Setup(r *trpcgo.Router) {
	base := three()
	both(r, with(base, nil), with(base, Public))
}
`,
		"sibling": `
func one(r *trpcgo.Router, admin []Option, viewer Option) {
	trpcgo.MustVoidQuery(r, "sibling.admin", get, admin...) // want: clip base
	trpcgo.MustVoidQuery(r, "sibling.viewer", get, viewer)
}

func Setup(r *trpcgo.Router) {
	base := three()
	one(r, append(base, nil), trpcgo.Procedure(append(base, Public)...))
}
`,
		"joined": `
func Setup(r *trpcgo.Router) {
	base := three()
	trpcgo.MustVoidQuery(r, "joined.first", get, trpcgo.Procedure(slices.Concat(append(base, nil), append(base, Public))[:4]...)) // want: parser
	trpcgo.MustVoidQuery(r, "joined.both", get, slices.Concat(append(base, Public), append(base, nil))...)      // want: clip base
	trpcgo.MustVoidQuery(r, "joined.helper", get, slices.Concat(with(base, Public), with(base, nil))...)        // want: clip options
	trpcgo.MustVoidQuery(r, "joined.last", get, append(append(base, nil), last(append(base, Public)))...)       // want: clip base
}

func with(options []Option, more Option) []Option { return append(options, more) }

func last(options []Option) Option { return trpcgo.WithMeta(len(options)) }
`,
		"statement": `
func Setup(r *trpcgo.Router) {
	base := three()
	base, viewer := append(base, nil), trpcgo.Procedure(append(base, Public)...)
	trpcgo.MustVoidQuery(r, "statement.base", get, base...) // want: clip base
	trpcgo.MustVoidQuery(r, "statement.viewer", get, viewer)
}
`,
		// A struct is copied in many ways.
		"copied": `
type module struct{ options []Option }

func Setup(r *trpcgo.Router) {
	modules := map[string]module{"user": {three()}}
	user, _ := modules["user"]
	user.options = append(user.options, nil)
	trpcgo.MustVoidQuery(r, "copied.public", get, append(modules["user"].options, Public)...)
	trpcgo.MustVoidQuery(r, "copied.user", get, user.options...) // want: clip user.options
}
`,
		"value": `
type module struct{ options []Option }

func (m module) register(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "value.public", get, append(m.options, Public)...)
}

func Setup(r *trpcgo.Router) {
	m := module{three()}
	register := m.register
	m.options = append(m.options, nil)
	register(r)
	trpcgo.MustVoidQuery(r, "value.user", get, m.options...) // want: clip m.options
}
`,
		"escaped": `
type module struct{ options []Option }

var all []*module

func newModule() module {
	m := module{three()}
	all = append(all, &m)
	return m
}

func Setup(r *trpcgo.Router) {
	m := newModule()
	m.options = append(m.options, nil)
	for _, one := range all {
		trpcgo.MustVoidQuery(r, "escaped.public", get, append(one.options, Public)...)
	}
	trpcgo.MustVoidQuery(r, "escaped.user", get, m.options...) // want: clip m.options
}
`,
		// What is appended comes from another array that two append to.
		"nested": `
func Setup(r *trpcgo.Router) {
	base, other := three(), three()
	more := append(other, nil)
	trpcgo.MustVoidQuery(r, "nested.other", get, append(other, Public)...)
	user := append(base, nil)
	_ = len(append(base, more...))
	trpcgo.MustVoidQuery(r, "nested.user", get, user...) // want: clip base
}
`,
		// Nothing shows who else has the array.
		"unknown": `
func Setup(r *trpcgo.Router) {
	groups := map[string][]Option{"user": three()}
	user := append(groups["user"], Public, trpcgo.WithOutputParser(nil))
	groups["user"] = append(groups["user"], nil, Public)
	trpcgo.MustVoidQuery(r, "unknown.user", get, user...) // want: clip groups["user"]
}
`,
		// A middleware makes what this parser takes.
		"adapted": `
type wrapped struct{ value any }

func wrap(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
	return func(ctx context.Context, input any) (any, error) { v, err := next(ctx, input); return wrapped{v}, err }
}

func unwrap(w wrapped) (api.PublicUser, error) { return api.PublicUser{ID: w.value.(api.User).ID}, nil }

func Setup(r *trpcgo.Router) {
	base := three()
	user := append(base, nil)
	trpcgo.MustVoidQuery(r, "adapted.public", get, append(base, trpcgo.Procedure(trpcgo.Use(wrap), trpcgo.OutputParser(unwrap)))...)
	trpcgo.MustVoidQuery(r, "adapted.user", get, user...) // want: the options of "adapted.user" may hold the output parser at adapted/adapted.go:36:104: append to slices.Clip(base) there
}
`,
	} {
		files[name+"/"+name+".go"] = "package " + name + `

import (
	"context"
	"slices"

	"example.test/api"
	"github.com/befabri/trpcgo"
)

type (
	Option  = trpcgo.ProcedureOption
	Builder = *trpcgo.ProcedureBuilder
)

var Public = api.Public

var _ = slices.Clip[[]Option]

func get(context.Context) (api.User, error) { return api.User{}, nil }

// three returns a slice with room for one more.
func three() []Option { return append([]Option{nil, nil}, nil) }
` + mayHold(source)
	}
	reportsWanted(t, files)
}
