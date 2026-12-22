package random

import (
	"slices"
	"strings"
)

// Smaller returns the programs that differ from p by one part less, the
// smallest first. All of them are valid Go.
func Smaller(p *Program) []*Program {
	var list []*Program
	for _, d := range p.Decls() {
		for _, body := range simpler(d.Body, true) {
			if smaller := p.with(d, body); smaller.valid() && smaller.Size() < p.Size() {
				list = append(list, smaller)
			}
		}
	}
	slices.SortStableFunc(list, func(a, b *Program) int { return a.Size() - b.Size() })
	return list
}

// with returns a copy of p in which the declaration d has another body.
func (p *Program) with(d *Decl, body Expr) *Program {
	copies := make(map[*Decl]*Decl)
	var expr func(Expr) Expr
	decl := func(old *Decl) *Decl {
		if known := copies[old]; known != nil {
			return known
		}
		c := *old
		copies[old] = &c
		if old == d {
			c.Body = body
		}
		c.Body = expr(c.Body)
		return &c
	}
	expr = func(e Expr) Expr {
		switch e := e.(type) {
		case Name:
			if e.Decl != nil {
				e.Decl = decl(e.Decl)
			}
			e.Args = slices.Clone(e.Args)
			for i, arg := range e.Args {
				e.Args[i] = expr(arg)
			}
			return e
		case Pointer:
			return Pointer{expr(e.Elem)}
		case Slice:
			return Slice{expr(e.Elem)}
		case Array:
			return Array{e.Len, expr(e.Elem)}
		case Map:
			return Map{expr(e.Key), expr(e.Elem)}
		case Struct:
			e.Fields = slices.Clone(e.Fields)
			for i, f := range e.Fields {
				e.Fields[i].Type = expr(f.Type)
			}
			return e
		}
		return e
	}
	// The copy of a recursive declaration has to be known before its body.
	return &Program{Root: decl(p.Root), Seed: p.Seed, Index: p.Index}
}

// simpler returns the types that take one step away from e.
func simpler(e Expr, root bool) []Expr {
	var list []Expr
	inner := func(child Expr, wrap func(Expr) Expr) {
		for _, s := range simpler(child, false) {
			list = append(list, wrap(s))
		}
	}
	if !root {
		if n, ok := e.(Name); !ok || n.Text != "int" && n.Text != "string" {
			list = append(list, Name{Text: "int"}, Name{Text: "string"})
		}
	}
	switch e := e.(type) {
	case Name:
		if e.Decl != nil && len(e.Args) == 0 && !root {
			if _, basic := e.Decl.Body.(Name); basic {
				list = append(list, e.Decl.Body)
			}
		}
		for i, arg := range e.Args {
			list = append(list, arg)
			inner(arg, func(s Expr) Expr {
				n := e
				n.Args = slices.Clone(e.Args)
				n.Args[i] = s
				return n
			})
		}
	case Pointer:
		if !root {
			list = append(list, e.Elem)
		}
		inner(e.Elem, func(s Expr) Expr { return Pointer{s} })
	case Slice:
		if !root {
			list = append(list, e.Elem)
		}
		inner(e.Elem, func(s Expr) Expr { return Slice{s} })
	case Array:
		if !root {
			list = append(list, e.Elem)
		}
		if e.Len > 1 {
			list = append(list, Array{1, e.Elem})
		}
		inner(e.Elem, func(s Expr) Expr { return Array{e.Len, s} })
	case Map:
		if !root {
			list = append(list, e.Elem)
		}
		if n, ok := e.Key.(Name); ok && n.Text != "string" {
			list = append(list, Map{Name{Text: "string"}, e.Elem})
		}
		inner(e.Elem, func(s Expr) Expr { return Map{e.Key, s} })
	case Struct:
		for i, f := range e.Fields {
			list = append(list, Struct{slices.Delete(slices.Clone(e.Fields), i, i+1)})
			with := func(f Field) {
				fields := slices.Clone(e.Fields)
				fields[i] = f
				list = append(list, Struct{fields})
			}
			for j := range f.Options {
				g := f
				g.Options = slices.Delete(slices.Clone(f.Options), j, j+1)
				with(g)
			}
			if f.Tag != "" {
				g := f
				g.Tag = ""
				with(g)
			}
			for _, rules := range fewerRules(f.Rules) {
				g := f
				g.Rules = rules
				with(g)
			}
			if f.Embedded {
				if p, ok := f.Type.(Pointer); ok {
					g := f
					g.Type = p.Elem
					with(g)
				}
				continue
			}
			for _, s := range simpler(f.Type, false) {
				g := f
				g.Type = s
				if kindOf(s) != kindOf(f.Type) {
					g.Rules = nil
					g.Options = slices.DeleteFunc(slices.Clone(g.Options), func(o string) bool { return o == "string" })
				} else if len(f.Rules) > 0 && slices.Contains(f.Rules, "dive") {
					g.Rules = f.Rules[:slices.Index(f.Rules, "dive")+1]
				}
				with(g)
			}
		}
	}
	return list
}

// fewerRules returns rules without one of them. What follows a dive goes with
// it, and so does the block of a keys.
func fewerRules(rules []string) [][]string {
	var list [][]string
	for i, rule := range rules {
		end := i + 1
		switch rule {
		case "dive":
			end = len(rules)
		case "keys":
			end = slices.Index(rules, "endkeys") + 1
		case "endkeys":
			continue
		}
		if i > 0 && rules[i-1] == "keys" {
			continue
		}
		list = append(list, slices.Delete(slices.Clone(rules), i, end))
	}
	return list
}

// valid reports whether Go accepts p, given that it accepted what p was made
// from.
func (p *Program) valid() bool {
	for _, d := range p.Decls() {
		if holdsItself(d.Body, d, nil) {
			return false
		}
		if n, ok := d.Body.(Name); ok && n.Decl == nil && strings.Contains(n.Text, ".") {
			return false // a defined type without the methods
		}
		for _, e := range all(d.Body) {
			s, ok := e.(Struct)
			if !ok {
				continue
			}
			for _, f := range s.Fields {
				if !f.Embedded {
					continue
				}
				if _, ok := embeds(f).Body.(Struct); !ok {
					return false
				}
			}
		}
	}
	return true
}

func all(e Expr) []Expr {
	list := []Expr{e}
	for _, child := range children(e) {
		list = append(list, all(child)...)
	}
	return list
}

// holdsItself reports whether a value of e holds one of d with no pointer,
// slice or map between them, or an alias or a pointer refers to itself with
// nothing else.
func holdsItself(e Expr, d *Decl, seen []*Decl) bool {
	switch e := e.(type) {
	case Name:
		if e.Decl == nil {
			return false
		}
		if e.Decl == d {
			return true
		}
		if slices.Contains(seen, e.Decl) {
			return false
		}
		seen = append(seen, e.Decl)
		if holdsItself(e.Decl.Body, d, seen) {
			return true
		}
		return slices.ContainsFunc(e.Args, func(arg Expr) bool { return holdsItself(arg, d, seen) })
	case Array:
		return holdsItself(e.Elem, d, seen)
	case Pointer:
		// type P *P and type P **T with T P are valid Go that nothing uses.
		if n, ok := e.Elem.(Name); ok && n.Decl != nil && kindOf(n.Decl.Body) == pointer {
			return holdsItself(e.Elem, d, seen)
		}
	case Struct:
		return slices.ContainsFunc(e.Fields, func(f Field) bool { return holdsItself(f.Type, d, seen) })
	}
	return false
}
