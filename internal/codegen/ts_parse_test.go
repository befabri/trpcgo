package codegen_test

import (
	"path/filepath"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
)

// Every type the static generator renders for the fixtures reads into a tree
// that keeps no text but its tstype tags and refers only to declarations.
func TestTypeTreesHoldTheTypesOfEveryFixture(t *testing.T) {
	var dirs []string
	for _, pattern := range []string{"../analysis/testdata/*", "../../testdata/*", "../../examples/start-trpc/server"} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, matches...)
	}
	types, tagged := 0, 0
	for _, dir := range dirs {
		if sources, _ := filepath.Glob(filepath.Join(dir, "*.go")); len(sources) == 0 {
			continue
		}
		result, err := analysis.Analyze([]string{"./..."}, dir, analysis.Options{ExportedTypes: true})
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		gen := codegen.Prepare(result, result.TypeMetas, nil)
		for _, text := range codegen.TypeTexts(gen.Procs, gen.Defs) {
			if err := text.Check(); err != nil {
				t.Errorf("%s: %v", dir, err)
			}
			types++
			if len(text.Tags) > 0 {
				tagged++
			}
		}
	}
	// The fixtures hold both kinds, or the test checks nothing.
	if tagged == 0 || tagged == types {
		t.Errorf("read %d types, %d of them with a tstype tag", types, tagged)
	}
}
