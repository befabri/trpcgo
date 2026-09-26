// Package tstest type-checks and runs generated TypeScript in tests, and reads
// the names TypeScript reserves, using the compiler and Zod runtime locked in
// testdata/zodruntime, so no test depends on another project's installed
// versions.
package tstest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Run writes sources into a fresh directory that resolves the locked packages,
// type-checks every TypeScript file in strict mode and executes main with tsx.
// The test is skipped when the Node dependencies are not installed, except in
// CI, where their absence is a failure.
func Run(t testing.TB, sources map[string]string, main string) {
	t.Helper()
	dir := Compile(t, sources, nil)
	run := exec.CommandContext(t.Context(), filepath.Join(ModulesDir(t), ".bin", "tsx"), main)
	run.Dir = dir
	if output, err := run.CombinedOutput(); err != nil {
		t.Fatalf("TypeScript contract failed: %v\n%s", err, output)
	}
}

// Compile writes sources into a fresh directory that resolves the locked
// packages and type-checks every TypeScript file in strict mode, with flags
// added to the compiler options. It returns the directory.
func Compile(t testing.TB, sources map[string]string, flags []string) string {
	t.Helper()
	modules := ModulesDir(t)
	dir := t.TempDir()
	if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	var files []string
	for name, source := range sources {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, name)
	}
	slices.Sort(files)
	args := append([]string{"--noEmit", "--strict", "--skipLibCheck", "--target", "ES2022", "--module", "ES2022", "--moduleResolution", "bundler"}, flags...)
	compile := exec.CommandContext(t.Context(), filepath.Join(modules, ".bin", "tsc"), append(args, files...)...)
	compile.Dir = dir
	if output, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("TypeScript does not compile: %v\n%s", err, output)
	}
	return dir
}

// ModulesDir returns the locked node_modules directory. The test is skipped
// when the Node dependencies are not installed, except in CI, where their
// absence is a failure.
func ModulesDir(t testing.TB) string {
	t.Helper()
	modules, err := installedModules()
	if err != nil {
		if os.Getenv("CI") != "" || !os.IsNotExist(err) {
			t.Fatal(err)
		}
		t.Skip("run npm ci --prefix testdata/zodruntime to execute TypeScript contracts")
	}
	return modules
}

func installedModules() (string, error) {
	_, file, _, _ := runtime.Caller(0)
	modules := filepath.Join(filepath.Dir(file), "..", "..", "testdata", "zodruntime", "node_modules")
	if _, err := os.Stat(filepath.Join(modules, ".bin", "tsx")); err != nil {
		return "", err
	}
	return modules, nil
}
