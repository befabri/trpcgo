// Package random declares Go types at random. A seed and an index give one
// type, always the same, and Smaller finds what is left of it that still
// fails.
package random

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// An Expr is a Go type expression.
type Expr interface{ isExpr() }

// Name is a predeclared or imported type, or a declaration of the program
// with its type arguments.
type Name struct {
	Text string
	Decl *Decl // nil for a type the program does not declare
	Args []Expr
}

type (
	Pointer struct{ Elem Expr }
	Slice   struct{ Elem Expr }
	Array   struct {
		Len  int
		Elem Expr
	}
	Map    struct{ Key, Elem Expr }
	Struct struct{ Fields []Field }
	Param  struct{ Name string }
)

// Field is a struct field. An embedded field has no JSON name.
type Field struct {
	Name     string
	Type     Expr
	Embedded bool
	JSON     string
	Options  []string // after the JSON name
	Rules    []string // of the validate tag
	Tag      string   // further tags
}

// Decl is a type declaration.
type Decl struct {
	Name   string
	Params []string
	Body   Expr
	Alias  bool
}

func (Name) isExpr()    {}
func (Pointer) isExpr() {}
func (Slice) isExpr()   {}
func (Array) isExpr()   {}
func (Map) isExpr()     {}
func (Struct) isExpr()  {}
func (Param) isExpr()   {}

// Program is a type and the declarations it refers to.
type Program struct {
	Root *Decl
	// Seed and Index are what Generate made it from.
	Seed  uint64
	Index int
}

// Decls returns the root and every declaration it reaches, in that order.
func (p *Program) Decls() []*Decl {
	var decls []*Decl
	var visit func(Expr)
	add := func(d *Decl) {
		if d != nil && !slices.Contains(decls, d) {
			decls = append(decls, d)
			visit(d.Body)
		}
	}
	visit = func(e Expr) {
		if n, ok := e.(Name); ok {
			add(n.Decl)
		}
		for _, child := range children(e) {
			visit(child)
		}
	}
	add(p.Root)
	return decls
}

func children(e Expr) []Expr {
	switch e := e.(type) {
	case Name:
		return e.Args
	case Pointer:
		return []Expr{e.Elem}
	case Slice:
		return []Expr{e.Elem}
	case Array:
		return []Expr{e.Elem}
	case Map:
		return []Expr{e.Key, e.Elem}
	case Struct:
		list := make([]Expr, len(e.Fields))
		for i, f := range e.Fields {
			list[i] = f.Type
		}
		return list
	}
	return nil
}

// Size is the number of parts of the program, which Smaller reduces.
func (p *Program) Size() int {
	size := 0
	var visit func(Expr)
	visit = func(e Expr) {
		size++
		if s, ok := e.(Struct); ok {
			for _, f := range s.Fields {
				size += 1 + len(f.Options) + len(f.Rules)
			}
		}
		for _, child := range children(e) {
			visit(child)
		}
	}
	for _, d := range p.Decls() {
		size += 1 + len(d.Params)
		visit(d.Body)
	}
	return size
}

// Source returns the declarations with prefix in place of the name of the
// root and before the name of every other one.
func (p *Program) Source(prefix string) string {
	var b strings.Builder
	name := func(d *Decl) string {
		if d == p.Root {
			return prefix
		}
		return prefix + d.Name
	}
	var expr func(e Expr, indent string) string
	expr = func(e Expr, indent string) string {
		switch e := e.(type) {
		case Name:
			text := e.Text
			if e.Decl != nil {
				text = name(e.Decl)
			}
			if len(e.Args) > 0 {
				args := make([]string, len(e.Args))
				for i, arg := range e.Args {
					args[i] = expr(arg, indent)
				}
				text += "[" + strings.Join(args, ", ") + "]"
			}
			return text
		case Param:
			return e.Name
		case Pointer:
			return "*" + expr(e.Elem, indent)
		case Slice:
			return "[]" + expr(e.Elem, indent)
		case Array:
			return "[" + strconv.Itoa(e.Len) + "]" + expr(e.Elem, indent)
		case Map:
			return "map[" + expr(e.Key, indent) + "]" + expr(e.Elem, indent)
		case Struct:
			if len(e.Fields) == 0 {
				return "struct{}"
			}
			var s strings.Builder
			s.WriteString("struct {\n")
			for _, f := range e.Fields {
				s.WriteString(indent + "\t")
				if !f.Embedded {
					s.WriteString(f.Name + " ")
				}
				s.WriteString(expr(f.Type, indent+"\t"))
				if tag := f.tag(); tag != "" {
					s.WriteString(" `" + tag + "`")
				}
				s.WriteString("\n")
			}
			s.WriteString(indent + "}")
			return s.String()
		}
		panic(fmt.Sprintf("unknown expression %T", e))
	}
	for i, d := range p.Decls() {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("type " + name(d))
		if len(d.Params) > 0 {
			b.WriteString("[" + strings.Join(d.Params, ", ") + " any]")
		}
		if d.Alias {
			b.WriteString(" =")
		}
		b.WriteString(" " + expr(d.Body, "") + "\n")
	}
	return b.String()
}

func (f Field) tag() string {
	var tags []string
	if f.JSON != "" || len(f.Options) > 0 {
		tags = append(tags, "json:"+strconv.Quote(strings.Join(append([]string{f.JSON}, f.Options...), ",")))
	}
	if len(f.Rules) > 0 {
		tags = append(tags, "validate:"+strconv.Quote(strings.Join(f.Rules, ",")))
	}
	if f.Tag != "" {
		tags = append(tags, f.Tag)
	}
	return strings.Join(tags, " ")
}
