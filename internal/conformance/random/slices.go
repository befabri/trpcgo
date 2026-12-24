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
`

// sliceWriter writes a package in which one slice of options goes to variables,
// fields and functions. Then something appends to one of them or changes it.
type sliceWriter struct {
	*optionWriter
	places  []string // that have the slice, or one made of it
	structs []sliceStruct
	setup   []string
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
	sliceSteps
)

// sliceStruct is a variable with a struct that has the slice.
type sliceStruct struct{ name, typ string }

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
		return pick(w.generator, "toPublic", "toPublic", "toPublic", "toText")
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
	}
}

// holds adds a struct that has slice in a field.
func (w *sliceWriter) holds(slice string) {
	typ := w.fresh("Module")
	w.declare("type %s struct{ options []Option }", typ)
	s := sliceStruct{w.fresh("m"), typ}
	w.add("%s := %s%s{options: %s}; _ = %s", s.name, pick(w.generator, "", "&"), typ, slice, s.name)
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
		"generic", "keeps", "literal")
	switch body {
	case "generic":
		typ, params, body = "T", "[T any]", pick(w.generator, "return append(options, more...)", "return options")
	case "keeps":
		kept := w.fresh("Kept")
		w.declare("var %s []Option", kept)
		w.places = append(w.places, kept)
		body = kept + " = options\n\treturn options"
	case "literal":
		w.declare("var %s = func(options []Option, more ...Option) []Option { return append(options, more...) }", name)
	}
	if body != "literal" {
		w.declare("func %s%s(options []%s, more ...%s) []%s {\n\t%s\n}", name, params, typ, typ, typ, body)
	}
	w.helpers = append(w.helpers, helper{name: name})
	return name
}

// calls adds a method to the type of s, and a call.
func (w *sliceWriter) calls(s sliceStruct) {
	receiver, method, one := pick(w.generator, "*", "*", ""), w.fresh("with"), w.one()
	switch w.r.IntN(7) {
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
	default:
		w.declare("func (m %s) %s(more ...Option) %s {\n\tm.options = append(m.options, more...)\n\treturn m\n}", s.typ, method, s.typ)
	}
	made := sliceStruct{w.fresh("m"), s.typ}
	w.add("%s := %s.%s(%s); _ = %s", made.name, s.name, method, one, made.name)
	w.structs, w.places = append(w.structs, made), append(w.places, made.name+".options")
}

// registers adds a call of a function that registers with the slice it is given.
func (w *sliceWriter) registers(place string) {
	name := w.fresh("register")
	options := []string{"options"}
	var body []string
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
	w.add("%s(r, %s...)", name, place)
	if w.chance(25) {
		w.add("%s(t.NewRouter(), %s...)", name, w.place())
	}
}

func (w *sliceWriter) registration(slice string) string {
	return w.register("r", w.path(), "User", []string{slice}, true)
}
