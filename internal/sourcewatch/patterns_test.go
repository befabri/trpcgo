package sourcewatch

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/modtest"
)

func TestPatternDirs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOWORK", "")
	modtest.WriteFiles(t, root, map[string]string{
		"go.work":       "go 1.26\n\nuse (\n\t./app\n\t./lib\n\t./nested\n)\n\nreplace replaced.test/work => ./work\n\nreplace replaced.test/twice => ./used\n",
		"app/go.mod":    "module example.com/app\n\ngo 1.26\n\nreplace replaced.test/mod => ../mod\n\nreplace replaced.test/version => replaced.test/other v1.0.0\n\nreplace replaced.test/twice v1.0.0 => ../unused\n",
		"lib/go.mod":    "module example.com/lib\n\ngo 1.26\n",
		"nested/go.mod": "module example.com/app/nested\n\ngo 1.26\n",
	})
	for _, tc := range []struct {
		pattern string
		want    []string // below root
		tree    bool
	}{
		{".", []string{"app"}, false},
		{"./...", []string{"app"}, true},
		{"./cmd/api", []string{"app/cmd/api"}, false},
		{"../lib", []string{"lib"}, false},
		{"./internal/...", []string{"app/internal"}, true},
		{"./.../api", []string{"app"}, true},
		{"./internal/a.../api", []string{"app/internal"}, true},
		{"{root}/elsewhere", []string{"elsewhere"}, false},
		{"{root}/elsewhere/...", []string{"elsewhere"}, true},
		{"pattern=./cmd/api", []string{"app/cmd/api"}, false},
		{"file=cmd/api/main.go", []string{"app/cmd/api"}, false},
		{"file={root}/lib/lib.go", []string{"lib"}, false},
		{"./cmd/api/main.go", []string{"app/cmd/api"}, false},
		{"example.com/app", []string{"app"}, false},
		{"example.com/app/internal/api", []string{"app/internal/api"}, false},
		{"example.com/app/internal/...", []string{"app/internal"}, true},
		{"example.com/app/internal/.../api", []string{"app/internal"}, true},
		{"example.com/app/...", []string{"app", "nested"}, true},
		{"example.com/app/nested/x", []string{"nested/x"}, false},
		{"example.com/lib/deep", []string{"lib/deep"}, false},
		{"example.com/...", []string{"app", "lib", "nested"}, true},
		{"...", []string{"app", "lib", "mod", "nested", "unused", "used", "work"}, true},
		{"work", []string{"app", "lib", "mod", "nested", "unused", "used", "work"}, true},
		{"all", []string{"app", "lib", "mod", "nested", "unused", "used", "work"}, true},
		{"replaced.test/mod/x", []string{"mod/x"}, false},
		{"replaced.test/work/...", []string{"work"}, true},
		{"replaced.test/version", nil, false},
		{"replaced.test/twice/x", []string{"unused/x", "used/x"}, false},
		{"replaced.test/twice/...", []string{"unused", "used"}, true},
		{"example.com/application", nil, false},
		{"github.com/nats-io/nats.go", nil, false},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			dir := filepath.Join(root, "app")
			dirs, tree := patternDirs(strings.ReplaceAll(tc.pattern, "{root}", filepath.ToSlash(root)), dir, func() []module { return editableModules(t.Context(), dir, filepath.Join(root, "go.work")) })
			slices.Sort(dirs)
			var want []string
			for _, name := range tc.want {
				want = append(want, filepath.Join(root, filepath.FromSlash(name)))
			}
			if !slices.Equal(dirs, want) || tree != tc.tree {
				t.Errorf("dirs = %v, tree = %t, want %v, %t", dirs, tree, want, tc.tree)
			}
		})
	}
}
