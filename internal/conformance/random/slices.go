package random

import (
	"fmt"
	"strings"
)

const slicedTypes = `type (
	Option = t.ProcedureOption
	User   struct{ Name string }
	Public struct{ N int }
)

var (
	toPublic = t.OutputParser(func(User) (Public, error) { return Public{}, nil })
	toText   = t.OutputParser(func(User) (string, error) { return "", nil })
	_        = slices.Clip[[]Option]
)

// room returns a slice with n options and room for more.
func room(n int) []Option {
	options := make([]Option, 0, n+2)
	for range n {
		options = append(options, t.Use())
	}
	return options
}

func viewer() (Option, Option) { return t.Use(), toPublic }
func deref[T any](p *T) T { return *p }
func twice[T any](v T) (T, T) { return v, v }
`

// sliceWriter writes a package in which one slice of options goes to variables,
// fields and functions. Then something appends to one of them or changes it.
type sliceWriter struct {
	*optionWriter
	places  []string // that have the slice, or one made of it
	structs []sliceStruct
	setup   []string
	last    []string    // what Setup does after that, in any order
	steps   []sliceStep // what this program does
	parsers int         // how many options still set a parser
}

type sliceStep int

const (
	assigns sliceStep = iota
	appends
	grows
	changes
	copies
	helps
	appendsHelp
	registers
	holds
	callsMethod
	splits
	mounts
	passesTwo
	assignsTwo
	copiesStruct
	collects
	sliceSteps
)

// sliceStruct is a variable with a struct that has the slice.
type sliceStruct struct {
	name, typ string
	pointer   bool
}

func (w *optionWriter) sliced() string {
	s := &sliceWriter{optionWriter: w, parsers: 1 + w.r.IntN(2)}
	// A program that does everything hides each problem behind another one.
	for _, step := range w.r.Perm(int(sliceSteps))[:3+w.r.IntN(3)] {
		s.steps = append(s.steps, sliceStep(step))
	}
	first := pick(w.generator, "room(1)", "room(2)", "[]Option{t.Use(), nil}", "append([]Option{nil}, t.Use())")
	if w.chance(60) {
		s.gets(first)
	} else {
		s.holds(first)
	}
	for range 3 + w.r.IntN(7) {
		s.step()
	}
	for _, i := range w.r.Perm(len(s.last)) {
		s.add("%s", s.last[i])
	}
	for ; s.parsers > 0; s.parsers-- {
		s.add("%s", s.registration("append("+s.place()+", toPublic)"))
	}
	for _, i := range w.r.Perm(len(s.places)) {
		s.add("%s", s.registration(s.places[i]))
	}
	return w.file([]string{"slices"}, slicedTypes, strings.Join(s.setup, "\n\t"))
}

func (w *sliceWriter) add(format string, args ...any) {
	w.setup = append(w.setup, fmt.Sprintf(format, args...))
}

// gets gives slice to a new variable, one of Setup or of the package.
func (w *sliceWriter) gets(slice string) {
	if v := w.fresh("s"); w.chance(80) {
		w.add("%s := %s; _ = len(%s)", v, slice, v)
		w.places = append(w.places, v)
		return
	}
	v := w.fresh("S")
	w.declare("var %s []Option", v)
	w.add("%s = %s", v, slice)
	w.places = append(w.places, v)
}

// one returns an expression for an option.
func (w *sliceWriter) one() string {
	if w.parsers > 0 && w.chance(12) {
		w.parsers--
		return pick(w.generator, "toPublic", "toPublic", "toPublic", "toText", "t.Procedure(viewer())")
	}
	return pick(w.generator, "t.Use()", "nil")
}

func (w *sliceWriter) place() string { return pick(w.generator, w.places...) }

func (w *sliceWriter) step() {
	switch place := w.place(); pick(w.generator, w.steps...) {
	case assigns:
		w.gets(place)
	case appends:
		w.gets("append(" + place + ", " + w.one() + ")")
	case grows:
		w.add("%s = append(%s, %s)", place, place, w.one())
	case changes:
		if w.parsers > 0 && w.chance(40) {
			w.parsers--
			w.add("if len(%s) > 0 { %s[len(%s)-1] = toPublic }", place, place, place)
		}
	case copies:
		w.gets(pick(w.generator, "slices.Clip("+place+")", place+"[:len("+place+"):len("+place+")]", "slices.Clone("+place+")", "slices.Concat("+place+", "+place+")"))
	case helps:
		w.gets(w.passes() + "(" + place + ", " + w.one() + ")")
	case appendsHelp:
		w.gets("append(" + w.passes() + "(" + place + ", nil), " + w.one() + ")")
	case registers:
		w.registers(place)
	case holds:
		w.holds(place)
	case callsMethod:
		if len(w.structs) == 0 {
			w.holds(place)
		}
		w.calls(pick(w.generator, w.structs...))
	case splits:
		w.splits(place)
	case mounts:
		w.mounts(place)
	case passesTwo:
		w.passesTwo(place)
	case assignsTwo:
		builder := w.fresh("b")
		w.add("%s, %s := append(%s, %s), t.Procedure(append(%s, %s)...)", w.fresh("s"), builder, place, w.one(), place, w.one())
		w.places = append(w.places, fmt.Sprint("s", w.names))
		w.last = append(w.last, w.register("r", w.path(), "User", []string{builder}, false))
	case copiesStruct:
		if len(w.structs) == 0 {
			w.holds(place)
		}
		w.copiesStruct(pick(w.generator, w.structs...))
	case collects:
		w.collects(place)
	}
}

// collects adds a slice of slices that has slice as an element.
func (w *sliceWriter) collects(slice string) {
	v := w.fresh("g")
	switch w.r.IntN(3) {
	case 0:
		w.add("%s := [][]Option{%s}", v, slice)
	case 1:
		w.add("%s := append([][]Option{}, %s)", v, w.longer(slice))
	default:
		w.add("var %s [][]Option; %s = append(%s, nil, %s); %s = %s[1:]", v, v, v, slice, v, v)
	}
	w.places = append(w.places, v+"[0]")
}

// longer returns an expression for slice, or for one with more elements.
func (w *sliceWriter) longer(slice string) string {
	switch w.r.IntN(5) {
	case 0:
		return slice
	case 1:
		return w.passes() + "(" + slice + ", " + w.one() + ")"
	case 2:
		return "slices.Clip(append(" + slice + ", " + w.one() + "))"
	default:
		return "append(" + slice + ", " + w.one() + ")"
	}
}

// splits adds two slices that one function returns.
func (w *sliceWriter) splits(place string) {
	name, a, b := w.fresh("split"), w.fresh("s"), w.fresh("s")
	if w.chance(15) {
		w.add("%s, %s := twice(%s); _, _ = len(%s), len(%s)", a, b, place, a, b)
		w.places = append(w.places, a, b)
		return
	}
	switch first, second := w.longer("options"), w.longer("options"); w.r.IntN(3) {
	case 0:
		w.declare("func %s(options []Option) (a, b []Option) {\n\ta = %s\n\tb = %s\n\treturn\n}", name, first, second)
	case 1:
		w.declare("func %s(options []Option) ([]Option, Option) {\n\treturn %s, t.Procedure(%s...)\n}", name, first, second)
		w.add("%s, %s := %s(%s); _ = len(%s)", a, b, name, place, a)
		w.places = append(w.places, a)
		w.last = append(w.last, w.register("r", w.path(), "User", []string{b}, false))
		return
	default:
		w.declare("func %s(options []Option) ([]Option, []Option) {\n\treturn %s, %s\n}", name, first, second)
	}
	w.add("%s, %s := %s(%s); _, _ = len(%s), len(%s)", a, b, name, place, a, b)
	w.places = append(w.places, a, b)
}

// mounts adds a function that registers once the others have run.
func (w *sliceWriter) mounts(place string) {
	name, mount, before := w.fresh("mount"), w.fresh("mounted"), ""
	if w.chance(50) {
		before = "options = append(options, " + w.one() + ")\n\t"
	}
	registered := w.registration(pick(w.generator, "options", w.longer("options")))
	w.declare("func %s(options ...Option) func(*t.Router) {\n\t%sreturn func(r *t.Router) {\n\t\t%s\n\t}\n}", name, before, registered)
	w.add("%s := %s(%s...)", mount, name, place)
	w.last = append(w.last, mount+"(r)")
}

// passesTwo adds a call of a function that gets two slices.
func (w *sliceWriter) passesTwo(place string) {
	name, second := w.fresh("both"), w.longer(place)
	if w.chance(30) {
		w.declare("func %s(r *t.Router, a []Option, b Option) {\n\t%s\n\t%s\n}", name, w.registration("a"), w.register("r", w.path(), "User", []string{"b"}, false))
		second = "t.Procedure(" + second + "...)"
	} else {
		w.declare("func %s(r *t.Router, a, b []Option) {\n\t%s\n\t%s\n}", name, w.registration("a"), w.registration("b"))
	}
	w.add("%s(r, %s, %s)", name, w.longer(place), second)
}

// copiesStruct adds a struct with the same slice as s.
func (w *sliceWriter) copiesStruct(s sliceStruct) {
	value := "deref(" + s.name + ")"
	if !s.pointer {
		value = s.name
	}
	made := sliceStruct{name: w.fresh("m"), typ: s.typ}
	switch w.r.IntN(4) {
	case 0:
		w.add("%s, _ := map[string]%s{\"\": %s}[\"\"]; _ = %s", made.name, s.typ, value, made.name)
	case 1:
		w.add("%s := slices.Clone([]%s{%s})[0]; _ = %s", made.name, s.typ, value, made.name)
	case 2:
		w.add("%s := deref(&[1]%s{%s})[0]; _ = %s", made.name, s.typ, value, made.name)
	default:
		w.add("%s := %s; _ = %s", made.name, value, made.name)
	}
	w.structs, w.places = append(w.structs, made), append(w.places, made.name+".options")
}

// holds adds a struct that has slice in a field.
func (w *sliceWriter) holds(slice string) {
	typ := w.fresh("Module")
	w.declare("type %s struct{ options []Option }", typ)
	s := sliceStruct{name: w.fresh("m"), typ: typ, pointer: w.chance(50)}
	address := ""
	if s.pointer {
		address = "&"
	}
	w.add("%s := %s%s{options: %s}; _ = %s", s.name, address, typ, slice, s.name)
	w.structs, w.places = append(w.structs, s), append(w.places, s.name+".options")
}

// passes returns the name of a function that returns the slice it is given, or one
// made of it.
func (w *sliceWriter) passes() string {
	if len(w.helpers) > 0 && w.chance(40) {
		return pick(w.generator, w.helpers...).name
	}
	name, typ, params := w.fresh("f"), "Option", ""
	body := pick(w.generator,
		"return append(options, more...)",
		"options = append(options, more...)\n\treturn options",
		"other := options\n\treturn other",
		"other := options\n\tif len(more) > 1 {\n\t\tother = nil\n\t}\n\treturn other",
		"all := append([]Option{t.Use()}, options...)\n\tall = append(all, more...)\n\treturn all",
		"return slices.Clip(options)",
		"return slices.Clip(append(options, more...))",
		"generic", "typeset", "keeps", "collects", "literal", "defers")
	switch body {
	case "generic":
		typ, params, body = "T", "[T any]", pick(w.generator, "return append(options, more...)", "return options")
	case "typeset":
		w.declare("func %s[S ~[]E, E any](options S, more ...E) S {\n\t%s\n}", name, pick(w.generator,
			"return append(options, more...)", "return options", "if len(more) > 1 {\n\t\toptions[0] = more[0]\n\t}\n\treturn options"))
	case "defers":
		body = "defer func() { _ = len(append(options, " + w.one() + ")) }()\n\treturn append(options, more...)"
	case "keeps":
		kept := w.fresh("Kept")
		w.declare("var %s []Option", kept)
		w.places = append(w.places, kept)
		body = kept + " = options\n\treturn options"
	case "collects":
		kept := w.fresh("Kept")
		w.declare("var %s = [][]Option{nil}", kept)
		w.places = append(w.places, kept+"[len("+kept+")-1]")
		body = kept + " = append(" + kept + ", options)\n\treturn options"
	case "literal":
		w.declare("var %s = func(options []Option, more ...Option) []Option { return append(options, more...) }", name)
	}
	if body != "literal" && body != "typeset" {
		w.declare("func %s%s(options []%s, more ...%s) []%s {\n\t%s\n}", name, params, typ, typ, typ, body)
	}
	switch { // A builder among the options would not make the type parameter an Option.
	case body == "typeset":
		name += "[[]Option, Option]"
	case params != "":
		name += "[Option]"
	}
	w.helpers = append(w.helpers, helper{name: name})
	return name
}

// calls adds a method to the type of s, and a call.
func (w *sliceWriter) calls(s sliceStruct) {
	receiver, method, one := pick(w.generator, "*", "*", ""), w.fresh("with"), w.one()
	made := sliceStruct{typ: s.typ, pointer: true}
	switch w.r.IntN(8) {
	case 0, 1:
		w.declare("func (m *%s) %s(more ...Option) { m.options = append(m.options, more...) }", s.typ, method)
		w.add("%s.%s(%s)", s.name, method, one)
		return
	case 2:
		w.declare("func (m %s%s) %s(more ...Option) []Option { return m.options }", receiver, s.typ, method)
		w.gets(s.name + "." + method + "(" + one + ")")
		return
	case 3:
		w.declare("func (m %s%s) %s(more ...Option) *%s { return &%s{options: append(m.options, more...)} }", receiver, s.typ, method, s.typ, s.typ)
	case 4:
		w.declare("func (m *%s) %s(more ...Option) *%s {\n\tc := *m\n\tc.options = append(c.options, more...)\n\treturn &c\n}", s.typ, method, s.typ)
	case 5:
		w.declare("func (m %s) %s(more ...Option) *%s {\n\tm.options = append(m.options, more...)\n\treturn &m\n}", s.typ, method, s.typ)
	case 6:
		// The method has a copy of the struct from here on.
		w.declare("func (m %s) %s(more ...Option) func(*t.Router) {\n\treturn func(r *t.Router) {\n\t\t%s\n\t}\n}", s.typ, method, w.registration("append(m.options, more...)"))
		mount := w.fresh("mounted")
		w.add("%s := %s.%s(%s)", mount, s.name, method, one)
		w.last = append(w.last, mount+"(r)")
		return
	default:
		w.declare("func (m %s) %s(more ...Option) %s {\n\tm.options = append(m.options, more...)\n\treturn m\n}", s.typ, method, s.typ)
		made.pointer = false
	}
	made.name = w.fresh("m")
	w.add("%s := %s.%s(%s); _ = %s", made.name, s.name, method, one, made.name)
	w.structs, w.places = append(w.structs, made), append(w.places, made.name+".options")
}

// registers adds a call of a function that registers with the slice it is given.
func (w *sliceWriter) registers(place string) {
	name := w.fresh("register")
	options := []string{"options"}
	var body []string
	if strings.HasPrefix(place, "S") && w.chance(60) { // Another function has the slice while this one runs.
		during := w.fresh("during")
		w.declare("func %s(r *t.Router) {\n\t%s\n}", during, w.registration("append("+place+", "+w.one()+")"))
		body = append(body, "options = append(options, "+w.one()+")", during+"(r)")
	}
	for range 1 + w.r.IntN(3) {
		switch of := pick(w.generator, options...); w.r.IntN(5) {
		case 0:
			body = append(body, of+" = append("+of+", "+w.one()+")")
		case 1:
			v := w.fresh("v")
			body = append(body, v+" := append("+of+", "+w.one()+"); _ = len("+v+")")
			options = append(options, v)
		case 2:
			body = append(body, w.registration("append("+of+", "+w.one()+")"))
		default:
			body = append(body, w.registration(of))
		}
	}
	w.declare("func %s(r *t.Router, options ...Option) {\n\t%s\n}", name, strings.Join(body, "\n\t"))
	later := ""
	if w.chance(15) {
		later = "defer "
	}
	w.add("%s%s(r, %s...)", later, name, place)
	if w.chance(25) {
		w.add("%s(t.NewRouter(), %s...)", name, w.place())
	}
}

func (w *sliceWriter) registration(slice string) string {
	return w.register("r", w.path(), "User", []string{slice}, true)
}
