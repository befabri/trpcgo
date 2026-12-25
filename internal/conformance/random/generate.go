package random

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/befabri/trpcgo/internal/conformance/judge"
)

// Imports are the packages a program may name, for the file that holds it.
var Imports = map[string]string{
	"inputs":  "github.com/befabri/trpcgo/internal/conformance/inputs",
	"decimal": "github.com/shopspring/decimal",
	"json":    "encoding/json",
	"sql":     "database/sql",
	"time":    "time",
	"uuid":    "github.com/google/uuid",
}

// Generate returns the type that seed and index stand for.
func Generate(seed uint64, index int) *Program {
	g := &generator{r: rand.New(rand.NewPCG(seed, uint64(index)))}
	root := &Decl{Name: "Root"}
	g.open = append(g.open, root)
	if g.chance(85) {
		root.Body = g.structure(3)
	} else {
		root.Body = g.collection(3)
	}
	return &Program{Root: root, Seed: seed, Index: index}
}

type generator struct {
	r *rand.Rand
	// done are the declarations that have a body, open the ones being
	// written. A type can refer to an open one only behind a pointer, a slice
	// or a map.
	done, open []*Decl
	names      int
	params     []string // of the declaration being written
}

func open(gap judge.Gap) bool {
	_, ok := judge.Open[gap]
	return ok
}

func (g *generator) chance(percent int) bool { return g.r.IntN(100) < percent }

func pick[T any](g *generator, list ...T) T { return list[g.r.IntN(len(list))] }

func (g *generator) declare() *Decl {
	g.names++
	return &Decl{Name: "T" + fmt.Sprint(g.names)}
}

var (
	strKinds   = []string{"string"}
	intKinds   = []string{"int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64"}
	floatKinds = []string{"float64", "float32"}
	// selfWritten are types with a JSON form of their own.
	selfWritten = []string{"time.Time", "uuid.UUID", "decimal.Decimal", "inputs.Level", "inputs.Color", "inputs.Either", "inputs.Amount"}
	keyKinds    = []string{"string", "string", "int", "int8", "uint16", "int64", "uuid.UUID", "inputs.Level"}
)

func (g *generator) leaf() Expr {
	switch n := g.r.IntN(100); {
	case n < 30:
		return Name{Text: "string"}
	case n < 55:
		return Name{Text: pick(g, intKinds...)}
	case n < 63:
		return Name{Text: "bool"}
	case n < 70:
		return Name{Text: pick(g, floatKinds...)}
	case n < 76:
		return Slice{Name{Text: "byte"}}
	case n < 82:
		return Name{Text: "any"}
	case n < 85:
		return Name{Text: "json.RawMessage"}
	case n < 87:
		return Name{Text: pick(g, "time.Duration", "sql.NullString")}
	}
	return Name{Text: pick(g, selfWritten...)}
}

// expr returns a type. behind reports that a pointer, a slice or a map
// stands between it and the declaration being written.
func (g *generator) expr(depth int, behind bool) Expr {
	if len(g.params) > 0 && g.chance(40) {
		return Param{pick(g, g.params...)}
	}
	if depth <= 0 {
		return g.leaf()
	}
	switch n := g.r.IntN(100); {
	case n < 42:
		return g.leaf()
	case n < 52:
		return Pointer{g.expr(depth-1, true)}
	case n < 72:
		return g.collection(depth)
	case n < 77:
		return g.structure(depth - 1)
	case n < 83 && behind && len(g.open) > 0 && len(g.params) == 0:
		return Name{Decl: pick(g, g.open...)}
	case n < 88 && len(g.done) > 0:
		if d := pick(g, g.done...); len(d.Params) == 0 {
			return Name{Decl: d}
		}
		return g.leaf()
	}
	return g.named(depth)
}

func (g *generator) collection(depth int) Expr {
	switch n := g.r.IntN(100); {
	case n < 50:
		return Slice{g.expr(depth-1, true)}
	case n < 65:
		return Array{1 + g.r.IntN(3), g.expr(depth-1, false)}
	}
	key := pick(g, keyKinds...)
	return Map{Name{Text: key}, g.expr(depth-1, true)}
}

// named returns a new declaration, or an instance of a new generic one.
func (g *generator) named(depth int) Expr {
	d := g.declare()
	params := g.params
	defer func() { g.params = params }()
	if g.chance(30) && len(params) == 0 {
		open := g.open
		g.params, g.open = []string{"P", "Q"}[:1+g.r.IntN(2)], nil
		d.Params = g.params
		d.Body = g.structure(depth - 1)
		g.open, g.params = open, nil
		args := make([]Expr, len(d.Params))
		for i := range args {
			args[i] = g.expr(min(depth-1, 1), false)
		}
		g.done = append(g.done, d)
		return Name{Decl: d, Args: args}
	}
	g.params = nil
	if g.chance(15) && len(g.open) > 0 {
		// An alias cannot refer to itself.
		d.Alias = true
		d.Body = g.expr(depth-1, false)
		g.done = append(g.done, d)
		return Name{Decl: d}
	}
	g.open = append(g.open, d)
	switch n := g.r.IntN(100); {
	case n < 55:
		d.Body = g.structure(depth - 1)
	case n < 75:
		d.Body = g.collection(depth - 1)
	case n < 85:
		d.Body = Pointer{g.expr(depth-1, true)}
		if t := target(d.Body); t == nil || kindOf(t) == selfish {
			// The original decoder of encoding/json does not call methods
			// through a defined pointer, so Go does not read what it writes.
			d.Body = Pointer{Name{Text: "string"}}
		}
	default:
		d.Body = Name{Text: pick(g, append(slices.Concat(strKinds, strKinds, floatKinds), intKinds...)...)}
	}
	g.open = g.open[:len(g.open)-1]
	g.done = append(g.done, d)
	return Name{Decl: d}
}

func (g *generator) structure(depth int) Struct {
	keys := []string{"a", "b", "c", "d", "e", "f"}
	g.r.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
	var s Struct
	for i := range 1 + g.r.IntN(4) {
		f := Field{Name: "F" + fmt.Sprint(i), JSON: keys[i]}
		if len(g.params) == 0 && g.chance(12) {
			if embedded, ok := g.embedded(depth, s); ok {
				s.Fields = append(s.Fields, embedded)
				continue
			}
		}
		if open(judge.ShadowedRules) {
			// No field hides another one with the same name.
			g.names++
			f.JSON += fmt.Sprint(g.names)
		} else if g.chance(8) {
			f.JSON = ""
		}
		f.Type = g.expr(depth, false)
		k := kindOf(f.Type)
		switch {
		case k == pointer && g.chance(60), g.chance(12):
			f.Options = append(f.Options, pick(g, "omitempty", "omitempty", "omitzero"))
		case g.chance(6) && slices.Contains([]kind{str, integer, float, boolean}, kindOf(f.Type)):
			f.Options = append(f.Options, "string")
		}
		if reaches(f.Type, g.open, nil) && k == pointer && len(f.Options) == 0 {
			f.Options = []string{"omitempty"} // a value has to end somewhere
		}
		if g.chance(45) {
			f.Rules = g.rules(f.Type, s.Fields)
			if reaches(f.Type, g.open, nil) {
				// No value ends that has to hold another one of its type.
				f.Rules = slices.DeleteFunc(f.Rules, func(rule string) bool { return rule == "required" })
			}
			if slices.Contains(f.Rules, "required") && k != pointer {
				// Go leaves out a zero that breaks the rule all the same.
				f.Options = slices.DeleteFunc(f.Options, func(option string) bool { return option != "string" })
			}
		}
		s.Fields = append(s.Fields, f)
	}
	if g.chance(15) {
		s.Fields = slices.Insert(s.Fields, g.r.IntN(len(s.Fields)+1), g.hidden(depth))
	}
	return s
}

// hidden returns a field that JSON does not have, and a client neither.
func (g *generator) hidden(depth int) Field {
	if g.chance(50) {
		return Field{Name: "h", Type: g.expr(depth, false)}
	}
	// The validator reads this one, so it holds no struct with rules.
	f := Field{Name: "H", Type: g.leaf(), JSON: "-"}
	if g.chance(50) {
		f.Type = Pointer{f.Type}
	}
	return f
}

// reaches reports whether e leads to one of open.
func reaches(e Expr, open, seen []*Decl) bool {
	if n, ok := e.(Name); ok && n.Decl != nil {
		if slices.Contains(open, n.Decl) {
			return true
		}
		if !slices.Contains(seen, n.Decl) && reaches(n.Decl.Body, open, append(seen, n.Decl)) {
			return true
		}
	}
	return slices.ContainsFunc(children(e), func(e Expr) bool { return reaches(e, open, seen) })
}

// embedded returns an embedded field of a declared struct that s does not
// embed yet.
func (g *generator) embedded(depth int, s Struct) (Field, bool) {
	var d *Decl
	for _, known := range g.done {
		if open(judge.ShadowedRules) {
			break // A type embedded twice hides its own fields.
		}
		if _, ok := known.Body.(Struct); ok && len(known.Params) == 0 && !known.Alias && g.chance(50) {
			d = known
		}
	}
	if d == nil {
		d = g.declare()
		g.open = append(g.open, d)
		d.Body = g.structure(depth - 1)
		g.open = g.open[:len(g.open)-1]
		g.done = append(g.done, d)
	}
	for _, f := range s.Fields {
		if f.Embedded && embeds(f) == d {
			return Field{}, false
		}
	}
	f := Field{Embedded: true, Type: Name{Decl: d}}
	behind := g.chance(35) && !(open(judge.PointerBases) && inherits(d))
	if behind {
		f.Type = Pointer{f.Type}
	}
	if g.chance(20) {
		g.names++
		f.JSON = "nested" + fmt.Sprint(g.names)
		if g.chance(50) {
			f.Options = []string{"omitempty"}
		}
	} else if g.chance(30) && !(behind && open(judge.PointerBases)) {
		f.Tag = `tstype:",extends"`
	}
	return f, true
}

// inherits reports whether d, or a struct that it embeds, extends a base.
func inherits(d *Decl) bool {
	s, _ := d.Body.(Struct)
	return slices.ContainsFunc(s.Fields, func(f Field) bool {
		return f.Embedded && (strings.Contains(f.Tag, "extends") || embeds(f) != nil && inherits(embeds(f)))
	})
}

func embeds(f Field) *Decl {
	e := f.Type
	if p, ok := e.(Pointer); ok {
		e = p.Elem
	}
	n, _ := e.(Name)
	return n.Decl
}

type kind int

const (
	other kind = iota
	str
	integer
	float
	boolean
	bytes
	dynamic // any
	selfish // writes itself
	pointer
	slice
	array
	mapping
	structure
	param
)

// kindOf returns the kind of e, following declarations.
func kindOf(e Expr) kind {
	switch e := e.(type) {
	case Name:
		switch {
		case e.Decl != nil:
			return kindOf(e.Decl.Body)
		case slices.Contains(strKinds, e.Text):
			return str
		case slices.Contains(intKinds, e.Text), e.Text == "time.Duration", e.Text == "byte":
			return integer
		case slices.Contains(floatKinds, e.Text):
			return float
		case e.Text == "bool":
			return boolean
		case e.Text == "any":
			return dynamic
		case e.Text == "sql.NullString":
			return structure
		}
		return selfish
	case Pointer:
		return pointer
	case Slice:
		if n, ok := e.Elem.(Name); ok && base(n) == "byte" {
			return bytes
		}
		return slice
	case Array:
		return array
	case Map:
		return mapping
	case Struct:
		return structure
	case Param:
		return param
	}
	return other
}

func base(n Name) string {
	for n.Decl != nil {
		next, ok := n.Decl.Body.(Name)
		if !ok {
			return ""
		}
		n = next
	}
	if n.Text == "uint8" {
		return "byte"
	}
	return n.Text
}

// elem returns what a dive on e enters.
func elem(e Expr) Expr {
	switch e := e.(type) {
	case Name:
		if e.Decl != nil && len(e.Decl.Params) == 0 {
			return elem(e.Decl.Body)
		}
	case Pointer:
		return elem(e.Elem)
	case Slice:
		return e.Elem
	case Array:
		return e.Elem
	case Map:
		return e.Elem
	}
	return nil
}

func target(e Expr) Expr {
	for range 8 {
		switch n := e.(type) {
		case Name:
			if n.Decl == nil || len(n.Decl.Params) > 0 || kindOf(n.Decl.Body) != pointer {
				return e
			}
			e = n.Decl.Body
		case Pointer:
			e = n.Elem
		default:
			return e
		}
	}
	return nil // a pointer to itself
}

// rules returns validate rules that the validator runs on a field of type e
// after the fields in before.
func (g *generator) rules(e Expr, before []Field) []string {
	var rules []string
	k := kindOf(e)
	// The rules that ask whether an array is all zero fail generation there.
	// zod-validation.md says so.
	if k == array && holdsRaw(e, true, nil) {
		return nil
	}
	if k == param || k == other {
		return nil
	}
	if k == pointer {
		rules = append(rules, pick(g, "required", "omitempty", "omitnil"))
		if e = target(e); e == nil {
			return rules
		}
		k = kindOf(e)
	} else if g.chance(30) {
		rules = append(rules, pick(g, "omitempty", "omitempty", "omitzero", "omitnil"))
	}
	if k == structure && holdsRaw(e, false, nil) {
		// Whether such a struct is zero, only Go can tell. The schema says so in
		// a comment, as zod-validation.md describes. See OmittedUUIDInput.
		rules = nil
	} else if g.chance(35) && !slices.Contains(rules, "required") {
		rules = append(rules, "required")
	}
	add := func(list ...string) { rules = append(rules, pick(g, list...)) }
	switch k {
	case str:
		add("min=2", "max=3", "len=3", "oneof=low high", "email", "eq=a", "ne=a", "contains=a", "alphanum", "startswith=a|len=1", "uuid")
	case integer:
		add("min=1", "max=10", "gt=0", "lt=5", "oneof=1 2 3", "ne=2", "eq=1|gt=5")
	case float:
		add("min=1", "max=2.5", "gt=0", "ne=1.5")
	case bytes:
		add("min=1", "max=2", "len=3")
	case slice, array, mapping:
		if k != array && g.chance(50) {
			add("min=1", "max=2", "len=2", "gt=0")
		}
		if inner := elem(e); inner != nil && g.chance(60) {
			rules = append(rules, "dive")
			if m, ok := follow(e).(Map); ok && g.chance(40) && kindOf(m.Key) == str {
				rules = append(rules, "keys", pick(g, "min=1", "oneof=a low", "ne=a"), "endkeys")
			}
			if g.chance(70) {
				rules = append(rules, g.rules(inner, nil)...)
			}
		}
	case structure:
		if g.chance(15) {
			add("structonly", "nostructlevel")
		}
	}
	for _, f := range before {
		if !f.Embedded && g.chance(15) && (k == str || k == integer) && sameName(f.Type, e) {
			rules = append(rules, pick(g, "eqfield=", "nefield=", "gtfield=", "ltefield=")+f.Name)
			break
		}
	}
	return rules
}

// holdsRaw reports whether a value of e holds JSON that the generator cannot
// tell from a zero value: a json.RawMessage or a type that writes itself. With
// bases, one behind an embedded pointer counts, as its fields are those of e.
func holdsRaw(e Expr, bases bool, seen []*Decl) bool {
	switch n := e.(type) {
	case Param:
		return true // whatever takes its place
	case Name:
		if n.Decl == nil {
			return kindOf(n) == selfish && n.Text != "time.Time"
		}
		if slices.Contains(seen, n.Decl) {
			return false
		}
		seen = append(seen, n.Decl)
		return holdsRaw(n.Decl.Body, bases, seen) || slices.ContainsFunc(n.Args, func(arg Expr) bool { return holdsRaw(arg, bases, seen) })
	case Struct:
		return slices.ContainsFunc(n.Fields, func(f Field) bool {
			if base, ok := f.Type.(Pointer); ok && bases && f.Embedded && f.JSON == "" {
				return holdsRaw(base.Elem, bases, seen)
			}
			return holdsRaw(f.Type, bases, seen)
		})
	case Pointer, Slice, Map:
		return false
	}
	return slices.ContainsFunc(children(e), func(child Expr) bool { return holdsRaw(child, bases, seen) })
}

func sameName(a, b Expr) bool {
	x, ok := a.(Name)
	y, also := b.(Name)
	return ok && also && x.Text == y.Text && x.Decl == y.Decl
}

func follow(e Expr) Expr {
	for {
		n, ok := e.(Name)
		if !ok || n.Decl == nil {
			return e
		}
		e = n.Decl.Body
	}
}

// Used returns the package names that source refers to.
func Used(source string) []string {
	var used []string
	for name := range Imports {
		if strings.Contains(source, name+".") {
			used = append(used, name)
		}
	}
	slices.Sort(used)
	return used
}
