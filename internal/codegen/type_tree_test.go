package codegen_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
)

func TestTypeTreesHoldTheTypesOfEveryFixture(t *testing.T) {
	t.Parallel()
	var dirs []string
	for _, pattern := range []string{"../analysis/testdata/*", "../../testdata/*", "../../examples/start-trpc/server"} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, matches...)
	}
	var corpus typeCorpus
	for _, dir := range dirs {
		if sources, _ := filepath.Glob(filepath.Join(dir, "*.go")); len(sources) == 0 {
			continue
		}
		result, err := analysis.Analyze([]string{"./..."}, dir, analysis.Options{ExportedTypes: true})
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		prepare := func() *codegen.GenerateResult { return codegen.Prepare(result, nil) }
		gen := prepare()
		corpus.check(t, dir, gen.Procs, gen.Defs)
		checkSameFiles(t, dir, prepare)
	}
	corpus.finish(t)
}

// checkSameFiles generates the files of a fixture again and again. Go maps have
// another order each time, which must not show.
func checkSameFiles(t *testing.T, fixture string, prepare func() *codegen.GenerateResult) {
	t.Helper()
	generate := func() []string {
		gen := prepare()
		var files strings.Builder
		if err := codegen.WriteAppRouter(&files, gen.Procs, gen.Defs); err != nil {
			t.Fatalf("%s: %v", fixture, err)
		}
		if err := codegen.WriteZodSchemas(&files, gen.Procs, gen.Defs, typemap.ZodStandard, codegen.ZodOptions{Roots: gen.Roots}); err != nil {
			t.Fatalf("%s: %v", fixture, err)
		}
		return strings.Split(files.String(), "\n")
	}
	first := generate()
	for run := range 60 {
		again := generate()
		if slices.Equal(again, first) {
			continue
		}
		line := 0
		for again[line] == first[line] {
			line++
		}
		t.Errorf("%s: line %d of run %d is\n%s\nand was\n%s", fixture, line+1, run+2, again[line], first[line])
		return
	}
}

// typeCorpus counts what the type trees of the fixtures hold, so that a check
// of nothing fails.
type typeCorpus struct{ refs, tags int }

// check holds every reference in the trees to the declaration it names.
func (c *typeCorpus) check(t *testing.T, fixture string, procs []codegen.ProcEntry, defs []typemap.TypeDef) {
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
			check(d.Underlying)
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

func (c *typeCorpus) finish(t *testing.T) {
	t.Helper()
	if c.refs == 0 || c.tags == 0 {
		t.Errorf("checked %d references and %d tags", c.refs, c.tags)
	}
}
