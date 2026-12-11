// Package typetest checks the type trees produced by both generators.
package typetest

import (
	"testing"

	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
)

type Corpus struct{ refs, tags int }

func (c *Corpus) Check(t *testing.T, fixture string, procs []codegen.ProcEntry, defs []typemap.TypeDef) {
	t.Helper()
	names := map[string]string{}
	for _, d := range defs {
		names[d.ID] = d.Name
		for _, s := range d.Specializations {
			names[s.ID] = s.Name
		}
	}
	var check func(typemap.Type)
	check = func(tree typemap.Type) {
		switch n := tree.(type) {
		case typemap.Ref:
			c.refs++
			if names[n.ID] == "" || n.Name != names[n.ID] {
				t.Errorf("%s: %s resolved to %q, declaration is %q", fixture, n.ID, n.Name, names[n.ID])
			}
			if n.Go != nil {
				if n.Go.Key != nil {
					check(n.Go.Key)
				}
				if n.Go.Element != nil {
					check(n.Go.Element)
				}
				if n.Go.Inline != nil {
					for _, f := range n.Go.Inline.Fields {
						check(f.Tree)
					}
				}
			}
			for _, a := range n.Args {
				check(a)
			}
			if n.Zod != nil {
				check(n.Zod)
			}
		case typemap.Opaque:
			c.tags++
			if n.Source == "" || n.Actual == nil {
				t.Errorf("%s: incomplete override %q", fixture, n.Source)
			} else {
				check(n.Actual)
			}
		case typemap.Array:
			check(n.Elem)
		case typemap.Record:
			check(n.Key)
			check(n.Value)
		case typemap.Object:
			for _, f := range n.Fields {
				check(f.Tree)
			}
		case typemap.Union:
			for _, m := range n.Members {
				check(m)
			}
		case typemap.Prim, typemap.Lit, typemap.Param:
		default:
			t.Errorf("%s: unexpected type %T", fixture, n)
		}
	}
	var declaration func(typemap.TypeDef)
	declaration = func(d typemap.TypeDef) {
		for _, b := range d.Bases {
			check(b.Base)
		}
		for _, b := range d.Bounds {
			if b != nil {
				check(b)
			}
		}
		for _, f := range d.Fields {
			check(f.Tree)
		}
		if d.Alias != nil {
			check(d.Alias)
		}
		if d.Instance != nil {
			check(d.Instance)
		}
		if d.Underlying != nil {
			check(d.Underlying.Tree)
		}
		for _, s := range d.Specializations {
			declaration(s)
		}
	}
	for _, d := range defs {
		declaration(d)
	}
	for _, p := range procs {
		check(p.Input)
		check(p.Output)
	}
}

func (c *Corpus) Finish(t *testing.T) {
	t.Helper()
	if c.refs == 0 || c.tags == 0 {
		t.Errorf("checked %d references and %d tags", c.refs, c.tags)
	}
}
