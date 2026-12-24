package random

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
)

// OptionPackages are the sources of the packages that the programs of [Options]
// import, by path below their module. Neither knows trpcgo.
var OptionPackages = map[string]string{
	"lib": `package lib

type Factory[T any] interface{ Build() T }

func Resolve[T any](provider Factory[T]) T { return provider.Build() }

func Get[T any](provider interface{ Get() T }) []T { return []T{provider.Get()} }

func Collect[T any](factories ...Factory[T]) (all []T) {
	for _, factory := range factories {
		all = append(all, factory.Build())
	}
	return all
}
`,
	"start": `package start

type Module interface{ Install() }

func All(modules ...Module) {
	for _, module := range modules {
		module.Install()
	}
}
`,
}

// OptionKind says what a program of [Options] is about.
type OptionKind int

const (
	// Known programs give each option one value that the source shows, so nothing
	// in them is a reason to refuse a procedure.
	Known OptionKind = iota
	// Sliced programs are about slices of options.
	Sliced
	// Alone is a program that may have an effect on what is known of others.
	Alone
)

// Options returns the source of the package called name in the program that seed
// and index stand for. Its function Setup registers procedures whose options, and
// so the output parser among them, reach the registration in a random way.
//
// The packages it imports are those of [OptionPackages] in module. The comment
// /*path*/ is on the line above each registration.
func Options(seed uint64, index int, name, module string) (source string, kind OptionKind) {
	w := &optionWriter{generator: &generator{r: rand.New(rand.NewPCG(seed, uint64(index)))}, name: name, module: module, full: make(map[string]bool)}
	if index%2 == 1 {
		return w.sliced(), Sliced
	}
	switch index / 2 % 8 {
	case 1, 5:
		return w.installed(), Alone
	case 3:
		return w.built(), Alone
	case 7:
		return w.passed(), Alone
	}
	w.known = true
	return w.passed(), Known
}

type optionWriter struct {
	*generator
	name, module string
	known        bool     // whether every option has one value that the source shows
	decls        []string // of the package
	helpers      []helper
	globals      []string        // variables of the package
	locals       []string        // what only Setup can name
	full         map[string]bool // the slices that a literal makes, by variable
	registered   int
}

// helper is a function that returns an option.
type helper struct {
	name   string // with its type arguments
	params []kindOfParam
	list   bool // whether it returns a slice of options
}

type kindOfParam int

const (
	optionParam kindOfParam = iota
	boolParam
	depthParam // how often the function calls itself
	restParam  // options...
)

func (w *optionWriter) fresh(prefix string) string {
	w.names++
	return fmt.Sprint(prefix, w.names)
}

func (w *optionWriter) declare(format string, args ...any) {
	w.decls = append(w.decls, fmt.Sprintf(format, args...))
}

// optionTypes are what handlers return and parsers take.
var optionTypes = []string{"User", "User", "Public", "string", "ID", "[]User"}

// register returns a registration of a handler that returns typ.
func (w *optionWriter) register(router, path, typ string, options []string, spread bool) string {
	args := ""
	if len(options) > 0 {
		args = ", " + strings.Join(options, ", ")
	}
	if spread {
		args += "..."
	}
	return fmt.Sprintf("/*%s*/\n\tt.MustVoidQuery(%s, %q, func(context.Context) (%s, error) { var v %s; return v, nil }%s)", path, router, path, typ, typ, args)
}

func (w *optionWriter) path() string {
	w.registered++
	return fmt.Sprintf("%s.r%d", w.name, w.registered-1)
}

func (w *optionWriter) file(imports []string, types, setup string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\nimport (\n\t\"context\"\n\n\tt \"github.com/befabri/trpcgo\"\n", w.name)
	for _, path := range imports {
		if OptionPackages[path] != "" {
			path = w.module + "/" + path
		}
		fmt.Fprintf(&b, "\t%q\n", path)
	}
	fmt.Fprintf(&b, ")\n\n%s\n%s\n\nfunc Setup(r *t.Router) {\n\t%s\n}\n", types, strings.Join(w.decls, "\n\n"), setup)
	return b.String()
}

const passedTypes = `type (
	Option  = t.ProcedureOption
	User    struct{ Name string }
	Public  struct{ N int }
	Wrapped struct{ V any }
	ID      = string
	Box[T any]    struct{ V T }
	Policy[T any] struct{ v []T }
	Set[T any]    struct{ v *T }
	Hold          struct{ A, B Option }
	View          Hold
	Held          struct{ Option }
)

func (Policy[T]) clean() Option { return keep[T]() }
func (Policy[U]) label() Option { return t.OutputParser(func(U) (string, error) { return "", nil }) }
func (p Policy[V]) again() Option { return p.clean() }
func (p *Policy[V]) pointer() Option { return p.label() }
func (s Set[T]) apply(to *T) { *to = *s.v }
func store[T any](to *T, v T) { *to = v }
func keep[T any]() Option { return t.OutputParser(func(v T) (T, error) { return v, nil }) }
func name[T any]() Option { return t.OutputParser(func(T) (string, error) { return "", nil }) }
func box[T any]() Option { return t.OutputParser(func(v T) (Box[T], error) { return Box[T]{v}, nil }) }
func pair[T, P any]() Option { return t.OutputParser(func(T) (P, error) { var v P; return v, nil }) }
func chain[W any]() Option { return t.Procedure(keep[W]()).With(box[W]()) }
func wrapKeep[W any]() Option { return t.Procedure(t.Use(), keep[W]()) }
func keepAny() Option { return t.OutputParser(func(v any) (any, error) { return v, nil }) }
func wrap(next t.HandlerFunc) t.HandlerFunc {
	return func(ctx context.Context, in any) (any, error) { v, err := next(ctx, in); return Wrapped{v}, err }
}
func unwrap() Option { return t.OutputParser(func(Wrapped) (Public, error) { return Public{}, nil }) }
`

// passed returns a package that passes options through helpers, variables and
// fields.
func (w *optionWriter) passed() string {
	for range 1 + w.r.IntN(4) {
		if w.chance(35) {
			global := w.fresh("G")
			w.declare("var %s Option = %s", global, w.option(2, nil, ""))
			w.globals = append(w.globals, global)
		}
		w.helper()
	}
	var setup []string
	if !w.known && w.chance(30) {
		setup = append(setup, "h := Hold{A: "+w.option(2, nil, "")+"}", "h.B = "+w.option(2, nil, ""))
		if w.chance(30) {
			setup = append(setup, "(*View)(&h).A = "+w.option(1, nil, ""))
		}
		w.locals = append(w.locals, "h.A", "h.B")
	}
	if !w.known && w.chance(15) {
		held := w.fresh("held")
		setup = append(setup, "var "+held+" Held")
		if w.chance(70) {
			setup = append(setup, held+".Option = "+w.option(1, nil, ""))
		} else {
			setup = append(setup, held+".Option = t.Use()")
		}
		w.locals = append(w.locals, held)
	}
	if !w.known && w.chance(12) {
		other := "t.Procedure(" + w.option(1, nil, "") + ")"
		setup = append(setup, "base := t.Procedure("+w.option(1, nil, "")+")",
			pick(w.generator, "*base = *"+other, "store(base, *"+other+")", "Set[t.ProcedureBuilder]{"+other+"}.apply(base)"))
		w.locals = append(w.locals, "base")
	}
	lines, vars := w.body(nil, "", false)
	setup = append(setup, lines...)
	for range 2 + w.r.IntN(5) {
		var options []string
		for range w.r.IntN(4) {
			options = append(options, w.option(3, vars, ""))
		}
		typ, path := pick(w.generator, optionTypes...), w.path()
		if w.chance(20) {
			setup = append(setup, w.register("r", path, typ, []string{w.list(2, vars, "")}, true))
		} else {
			setup = append(setup, w.register("r", path, typ, options, false))
		}
	}
	if v := pick(w.generator, append(vars, "")...); !w.known && v != "" && !strings.HasPrefix(v, "t.") { // too late for any registration
		setup = append(setup, v+" = "+w.option(1, nil, ""))
	}
	return w.file(nil, passedTypes, strings.Join(setup, "\n\t"))
}

// helper declares a function that returns an option, and calls it from then on.
func (w *optionWriter) helper() {
	name, typ := w.fresh("f"), ""
	if w.chance(35) {
		typ = "T"
	}
	var params []kindOfParam
	for range w.r.IntN(3) {
		params = append(params, pick(w.generator, optionParam, optionParam, boolParam))
		if w.known {
			params[len(params)-1] = optionParam
		}
	}
	if !w.known && w.chance(30) {
		params = append(params, depthParam)
	}
	if w.chance(30) {
		params = append(params, restParam)
	}
	list := !slices.Contains(params, depthParam) && w.chance(25)
	lines, vars := w.body(params, typ, list)
	if !w.known && len(params) > 0 && params[len(params)-1] == restParam {
		rest := fmt.Sprint("p", len(params)-1)
		switch w.r.IntN(8) {
		case 0:
			lines = append(lines, "if len("+rest+") > 0 { "+rest+"[0] = "+w.option(1, vars, typ)+" }")
		case 1:
			lines = append(lines, rest+" = append("+rest+", "+w.option(1, vars, typ)+")")
		}
	}
	if !w.known && w.chance(8) {
		lines = append([]string{"defer func() { _ = recover() }()"}, lines...)
		if w.chance(50) {
			lines = append(lines, `if len(lines) == 0 { panic("") }`)
			lines = append([]string{"var lines []int"}, lines...)
		}
	}
	var signature []string
	for i, p := range params {
		signature = append(signature, fmt.Sprintf("p%d %s", i, [...]string{"Option", "bool", "int", "...Option"}[p]))
		if p != depthParam {
			continue
		}
		again := name
		if typ != "" {
			again += "[" + pick(w.generator, "T", "T", "ID", "User") + "]"
		}
		lines = append(lines, fmt.Sprintf("if p%d > 0 { return %s(%s) }", i, again, strings.Join(w.arguments(params, vars, typ, fmt.Sprintf("p%d-1", i)), ", ")))
	}
	lines = append(lines, w.returns(list, vars, typ))
	result := "Option"
	if list {
		result = "[]Option"
	}
	open := ""
	if typ != "" {
		open = "[T any]"
	}
	w.declare("func %s%s(%s) %s {\n\t%s\n}", name, open, strings.Join(signature, ", "), result, strings.Join(lines, "\n\t"))
	if typ == "" {
		w.helpers = append(w.helpers, helper{name, params, list})
		return
	}
	for range 1 + w.r.IntN(2) {
		w.helpers = append(w.helpers, helper{name + "[" + pick(w.generator, optionTypes...) + "]", params, list})
	}
}

func (w *optionWriter) returns(list bool, vars []string, typ string) string {
	if list {
		result := w.list(2, vars, typ)
		if w.known && strings.HasPrefix(result, "p") { // The caller may change its parameter.
			result = "append([]Option{}, " + result + "...)"
		}
		return "return " + result
	}
	return "return " + w.option(2, vars, typ)
}

// call returns a call of h.
func (w *optionWriter) call(h helper, vars []string, typ string) string {
	return h.name + "(" + strings.Join(w.arguments(h.params, vars, typ, fmt.Sprint(w.r.IntN(3))), ", ") + ")"
}

// list returns an expression for a slice of options.
func (w *optionWriter) list(depth int, vars []string, typ string) string {
	var elements []string
	for range w.r.IntN(3) {
		elements = append(elements, w.option(depth-1, vars, typ))
	}
	literal := "[]Option{" + strings.Join(elements, ", ") + "}"
	if depth <= 0 {
		return literal
	}
	switch n := w.r.IntN(10); {
	case n < 3:
		base := w.list(depth-1, vars, typ)
		if w.known && !strings.ContainsAny(base, "({") && !w.full[base] {
			base = literal // Another slice may share the room behind that one.
		}
		if n == 0 {
			return "append(" + base + ", " + w.list(depth-1, vars, typ) + "...)"
		}
		return "append(" + base + ", " + w.option(depth-1, vars, typ) + ")"
	case n < 6:
		// The slices among vars are in calls of Procedure.
		for _, v := range vars {
			if inner, ok := strings.CutPrefix(v, "t.Procedure("); ok && w.chance(50) {
				return strings.TrimSuffix(inner, "...)")
			}
		}
	case n < 8:
		for _, h := range w.helpers {
			if h.list && w.chance(50) {
				return w.call(h, vars, typ)
			}
		}
	}
	return literal
}

// arguments returns what a call gives to params.
func (w *optionWriter) arguments(params []kindOfParam, vars []string, typ, depth string) []string {
	var args []string
	for _, p := range params {
		switch p {
		case optionParam:
			args = append(args, w.option(1, vars, typ))
		case boolParam:
			args = append(args, pick(w.generator, "true", "false"))
		case depthParam:
			args = append(args, depth)
		case restParam:
			if w.chance(25) {
				args = append(args, w.list(1, vars, typ)+"...")
				break
			}
			for range w.r.IntN(3) {
				args = append(args, w.option(1, vars, typ))
			}
		}
	}
	return args
}

// body returns statements of a function that returns an option, or a list of them,
// and the variables that a later one can name.
func (w *optionWriter) body(params []kindOfParam, typ string, list bool) (lines, vars []string) {
	condition := ""
	for i, p := range params {
		switch p {
		case optionParam:
			vars = append(vars, fmt.Sprint("p", i))
		case boolParam:
			condition = fmt.Sprint("p", i)
		case restParam:
			vars = append(vars, fmt.Sprintf("t.Procedure(p%d...)", i))
		}
	}
	set := func(value string) string {
		for range 4 {
			if v := pick(w.generator, vars...); !strings.HasPrefix(v, "t.") {
				return v + " = " + value
			}
		}
		return "_ = " + value
	}
	for range w.r.IntN(4) {
		n := w.r.IntN(7)
		if w.known {
			n = 0
		}
		switch {
		case w.chance(25):
			v, list := w.fresh("l"), w.list(2, vars, typ)
			w.full[v] = strings.HasPrefix(list, "[]")
			lines = append(lines, v+" := "+list+"; _ = len("+v+")")
			if !w.known {
				lines = append(lines, pick(w.generator, "", v+" = append("+v+", "+w.option(1, vars, typ)+")", "if len("+v+") > 0 { "+v+"[0] = "+w.option(1, vars, typ)+" }",
					"other := "+v+"; if len(other) > 0 { store[Option](&other[0], "+w.option(1, vars, typ)+") }", "_ = append("+v+", "+w.option(1, vars, typ)+")"))
				if !strings.HasPrefix(lines[len(lines)-1], "other") {
					vars = append(vars, "t.Procedure("+v+"...)")
				} else {
					lines[len(lines)-1] = "{ " + lines[len(lines)-1] + " }"
				}
			}
			vars = append(vars, "t.Procedure("+v+"...)")
		case n < 3 || len(vars) == 0:
			v := w.fresh("v")
			lines = append(lines, fmt.Sprintf("var %s Option = %s; _ = %s", v, w.option(2, vars, typ), v))
			vars = append(vars, v)
		case n == 3:
			lines = append(lines, set(w.option(2, vars, typ)))
		case condition != "":
			lines = append(lines, "if "+condition+" { "+set(w.option(2, vars, typ))+" }")
		case n == 5:
			lines = append(lines, "for _, x := range []Option{"+w.option(1, vars, typ)+"} { "+set("x")+" }")
		default:
			v := w.fresh("v")
			lines = append(lines, fmt.Sprintf("var %s Option; store[Option](&%s, %s)", v, v, w.option(1, vars, typ)))
			vars = append(vars, v)
		}
	}
	if condition != "" && w.chance(40) {
		lines = append(lines, "if "+condition+" { "+w.returns(list, vars, typ)+" }")
	}
	return lines, vars
}

// option returns an expression for an option. typ is the type parameter of the
// function around it, if it has one, for the parsers it names.
func (w *optionWriter) option(depth int, vars []string, typ string) string {
	n := w.r.IntN(23)
	if depth <= 0 {
		switch {
		case n < 9:
			return w.plain()
		case n < 15 && len(vars) > 0:
			return pick(w.generator, vars...)
		case n < 18:
			return w.parser(typ)
		}
		return w.generic(typ)
	}
	inner := func() string { return w.option(depth-1, vars, typ) }
	switch {
	case n < 3:
		return w.plain()
	case n < 5:
		return w.parser(typ)
	case n < 8:
		return w.generic(typ)
	case n < 11 && len(vars) > 0:
		return pick(w.generator, vars...)
	case n < 12:
		return "t.Procedure(" + inner() + ")"
	case n < 13:
		return "t.Procedure(" + inner() + ", " + inner() + ")"
	case n == 13:
		return "t.Procedure(" + inner() + ").With(" + inner() + ")"
	case n < 17 && len(w.helpers) > 0:
		h := pick(w.generator, w.helpers...)
		if h.list {
			return "t.Procedure(" + w.call(h, vars, typ) + "...)"
		}
		return w.call(h, vars, typ)
	case n == 17 && len(w.globals) > 0:
		return pick(w.generator, w.globals...)
	case n == 18 && len(w.locals) > 0:
		return pick(w.generator, w.locals...)
	case n == 19 && !w.known:
		return fmt.Sprintf("[]Option{%s, %s}[%d]", inner(), inner(), w.r.IntN(2))
	case n == 20 && !w.known:
		return "func() Option { return " + inner() + " }()"
	case n == 21:
		return "t.Procedure(t.Use(wrap), " + pick(w.generator, "unwrap()", inner()) + ")"
	}
	return "Option(" + inner() + ")"
}

func (w *optionWriter) plain() string {
	return pick(w.generator, "t.Use()", "t.WithMeta(1)", "t.OutputValidator(func(User) error { return nil })", "t.Procedure()")
}

func (w *optionWriter) parser(typ string) string {
	if typ == "" {
		typ = pick(w.generator, optionTypes...)
	}
	returns := pick(w.generator, append([]string{"any"}, optionTypes...)...)
	switch w.r.IntN(9) {
	case 5:
		typ = "any"
	case 6:
		return "t.WithOutputParser(func(v any) (any, error) { return v, nil })"
	case 7:
		return "t.WithOutputParser(nil)"
	case 8:
		return "keepAny()"
	}
	return fmt.Sprintf("t.OutputParser(func(%s) (%s, error) { var v %s; return v, nil })", typ, returns, returns)
}

func (w *optionWriter) generic(typ string) string {
	if typ == "" {
		typ = pick(w.generator, optionTypes...)
	}
	switch name := pick(w.generator, "keep", "name", "box", "chain", "wrapKeep", "clean", "label", "again", "pointer", "pair"); name {
	case "clean", "label", "again", "pointer":
		return "(&Policy[" + typ + "]{})." + name + "()"
	case "pair":
		return "pair[" + typ + ", " + pick(w.generator, optionTypes...) + "]()"
	default:
		return name + "[" + typ + "]()"
	}
}

const builtTypes = `type User struct{ Key string }
type Public struct{ Name string }
type Option = t.ProcedureOption
type Output[T any] struct{ target *T }
func (o *Output[T]) Use(from T) { *o.target = from }
type Setter[T any] interface{ Use(T) }
func apply[T any](s Setter[T], v T) { s.Use(v) }
func format[T any](in T) (T, error) { return in, nil }
func stringify[T any](T) (string, error) { return "text", nil }
func tunnel[T any](o T) T { return o }
func consume[T any](o T) T { type X = T; var value X = o; return value }
func many[T any](to *T, vs []T) { for _, *to = range vs {} }
func set[T any](to *T, v T) { type X = T; var dst *X = to; *dst = v }
`

const (
	filterType = `type Filter[T any] struct{ parse func(T) (T, error) }
func (f Filter[T]) Build() Option { return t.OutputParser(f.parse) }
`
	convertTypes = `type Convert[From, To any] struct{}
func (f Convert[A, B]) Build() Option { return t.OutputParser(func(A) (B, error) { var v B; return v, nil }) }
func (f Convert[A, B]) Get() Option { return f.Build() }
type Wrap[A, B any] struct{ Convert[A, B] }
type Pair[A, B any] = Convert[A, B]
`
	localFactory = `type Factory[T any] interface{ Build() T }
func resolve[T any](f Factory[T]) T { return f.Build() }
type Marker[T any] struct{ parse func(T) (T, error) }
func (m Marker[T]) Check() Option { return t.OutputParser(m.parse) }
`
)

// built returns a package whose options come from generic types, some of them
// through a library that does not know trpcgo.
func (w *optionWriter) built() string {
	types := []string{"User", "Public", "string", "int", "bool"}
	from := pick(w.generator, types...)
	to := from
	for to == from {
		to = pick(w.generator, types...)
	}
	policy := func() string {
		return pick(w.generator, "Convert", "Wrap", "Pair") + "[" + from + ", " + to + "]{}"
	}
	var imports, setup []string
	declared := builtTypes
	var option func() string
	spread := false
	switch w.r.IntN(8) {
	case 0:
		imports, declared = []string{"lib"}, declared+convertTypes
		option = func() string { return "lib.Resolve[Option](" + policy() + ")" }
	case 1:
		imports, declared = []string{"lib"}, declared+filterType
		option = func() string {
			return "lib.Resolve(Filter[any]{func(any) (any, error) { var v " + to + "; return v, nil }})"
		}
	case 2:
		imports, declared, spread = []string{"lib"}, declared+convertTypes, true
		option = func() string { return pick(w.generator, "lib.Get[Option](", "lib.Collect[Option](") + policy() + ")" }
	case 3:
		declared += filterType + convertTypes + localFactory
		option = func() string { return "resolve[Option](" + policy() + ")" }
	case 4:
		declared += filterType + convertTypes + localFactory
		option = func() string {
			return pick(w.generator, "tunnel("+policy()+".Build())", "consume("+policy()+".Get())", policy()+".Build()", policy()+".Get()")
		}
	case 5:
		declared += filterType + convertTypes + localFactory
		option = func() string {
			return pick(w.generator, "t.Procedure("+policy()+".Build())", "t.Procedure().With("+policy()+".Get())", policy()+".Get()", "t.OutputParser(stringify["+from+"])")
		}
	default:
		declared += filterType + convertTypes + localFactory
		builder := "*t.Procedure(Convert[" + from + ", " + to + "]{}.Build())"
		setup = append(setup, "base := t.Procedure()", pick(w.generator, "set(base, "+builder+")",
			"apply(&Output[t.ProcedureBuilder]{base}, "+builder+")", "many(base, []t.ProcedureBuilder{"+builder+"})"))
		option = func() string { return "base" }
	}
	for range 6 {
		options := []string{option()}
		if before := pick(w.generator, "", "t.WithMeta(3)", "t.OutputParser(format["+from+"])"); before != "" && !spread {
			options = append([]string{before}, options...)
		}
		setup = append(setup, w.register("r", w.path(), from, options, spread))
	}
	return w.file(imports, declared, strings.Join(setup, "\n\t"))
}

const installedTypes = `type (
	Option = t.ProcedureOption
	User   struct{ Name string }
	Public struct{ N int }
)

func keep[T, P any](f func(T) (P, error)) Option { return t.OutputParser(f) }
`

// installed returns a package whose modules register in a method, which a package
// without generics or trpcgo calls.
func (w *optionWriter) installed() string {
	types := []string{"User", "Public", "string", "int", "any"}
	handled := pick(w.generator, types[:4]...)
	var cases, used, unused []string
	if w.chance(40) {
		returns := pick(w.generator, types...)
		w.declare("func Helper() Option { return t.OutputParser(func(%s) (%s, error) { var v %s; return v, nil }) }", handled, returns, returns)
	}
	for i := range 1 + w.r.IntN(3) {
		path, receiver := w.path(), pick(w.generator, "", "*")
		same := w.chance(60)
		to := "P"
		if same {
			to = "T"
		}
		option := pick(w.generator, "t.OutputParser(m.parse)", "m.option()", "keep(m.parse)", "t.Use()")
		install := fmt.Sprintf(pick(w.generator, "install(m.r, %q, %s)", "m.with(%q, %s)", "install(m.r, %q, t.Procedure(%s))"), path, option)
		w.declare("type M%d[T, P any] struct { r *t.Router; parse func(T) (%s, error) }", i, to)
		w.declare("func (m %sM%d[T, P]) option() Option { return t.OutputParser(m.parse) }", receiver, i)
		w.declare("func (m %sM%d[T, P]) with(path string, o Option) { install(m.r, path, o) }", receiver, i)
		w.declare("func (m %sM%d[T, P]) Install() { %s }", receiver, i, install)
		if w.chance(40) {
			w.declare("func (m %sM%d[T, P]) Unused() Option { return t.OutputParser(m.parse) }", receiver, i)
		}
		for n := range 1 + w.r.IntN(3) {
			takes := pick(w.generator, handled, handled, "any", pick(w.generator, types...))
			returns := takes
			if !same {
				returns = pick(w.generator, types...)
			}
			value := fmt.Sprintf("M%d[%s, %s]{r, func(%s) (%s, error) { var v %s; return v, nil }}", i, takes, returns, takes, returns, returns)
			if receiver != "" {
				value = "&" + value
			}
			if n == 0 {
				used = append(used, value)
			} else {
				unused = append(unused, value)
			}
		}
		cases = append(cases, fmt.Sprintf("case %q:\n\t%s", path, w.register("r", path, handled, []string{"o"}, false)))
	}
	w.declare("func install(r *t.Router, path string, o Option) {\n\tswitch path {\n\t%s\n\t}\n}", strings.Join(cases, "\n\t"))
	setup := []string{"start.All(" + strings.Join(used, ", ") + ")", "if r == nil {"}
	for _, value := range unused {
		setup = append(setup, pick(w.generator, "\t("+value+").Install()", "\tstart.All("+value+")"))
	}
	return w.file([]string{"start"}, installedTypes, strings.Join(append(setup, "}"), "\n\t"))
}
