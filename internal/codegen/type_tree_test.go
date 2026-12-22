package codegen_test

import (
	"path/filepath"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typetest"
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
	var corpus typetest.Corpus
	for _, dir := range dirs {
		if sources, _ := filepath.Glob(filepath.Join(dir, "*.go")); len(sources) == 0 {
			continue
		}
		result, err := analysis.Analyze([]string{"./..."}, dir, analysis.Options{ExportedTypes: true})
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		gen := codegen.Prepare(result, result.TypeMetas, nil)
		corpus.Check(t, dir, gen.Procs, gen.Defs)
	}
	corpus.Finish(t)
}
