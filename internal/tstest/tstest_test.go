package tstest

import (
	"os"
	"path/filepath"
	"testing"
)

// The tests that only type-check generated files rely on Check to say what is
// wrong with them.
func TestCheck(t *testing.T) {
	dir := t.TempDir()
	if err := Check(t.Context(), filepath.Join(dir, "missing"), dir, nil, nil); err == nil {
		t.Error("a compiler that does not run finds nothing wrong")
	}
	compiler := Compiler(ModulesDir(t))
	for _, tc := range []struct {
		name, source string
		valid        bool
	}{
		{"valid", "export const n: number = 1;\n", true},
		{"type error", "export const n: number = '';\n", false},
		{"unused in a test program", "const n = 1;\nexport {};\n", true},
		{"unused in a generated file", GeneratedHeader + "\nconst n = 1;\nexport {};\n", false},
		{"type error beside an unused value", "const n: number = '';\nexport {};\n", false},
	} {
		if err := os.WriteFile(filepath.Join(dir, "main.ts"), []byte(tc.source), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Check(t.Context(), compiler, dir, nil, []string{"main.ts"}); tc.valid != (err == nil) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if err := Check(t.Context(), compiler, dir, nil, []string{"absent.ts"}); err == nil {
		t.Error("a file that is not there compiles")
	}
}
