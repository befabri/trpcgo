// Package modtest writes Go modules that use this checkout of trpcgo, for tests
// that load source.
package modtest

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

// Module is the name of the module that [Write] and [WriteVendored] write.
const Module = "example.test/api"

const trpcgo = "github.com/befabri/trpcgo"

// Write writes files to a temporary directory and returns that. The go.mod and
// go.sum of files replace those of a module that has nothing but trpcgo.
func Write(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	WriteTo(t, dir, files)
	return dir
}

// WriteTo is Write for the directory dir.
func WriteTo(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	all := map[string]string{"go.mod": GoMod(t, Module), "go.sum": read(t, "go.sum")}
	maps.Copy(all, files)
	WriteFiles(t, dir, all)
}

// WriteFiles writes files below dir and nothing else. Their names have slashes on
// every system.
func WriteFiles(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), fs.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// WriteVendored is Write for a module whose dependencies are in its directory
// vendor. The packages of files below vendor are those of a module that is
// downloaded, which nobody edits, as opposed to one that a directory replaces.
func WriteVendored(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	packages := make(map[string][]string) // by module
	for name := range files {
		if below, ok := strings.CutPrefix(name, "vendor/"); ok {
			parts := strings.SplitN(path.Dir(below), "/", 3)
			module := path.Join(parts[:min(2, len(parts))]...)
			if pkg := path.Dir(below); !slices.Contains(packages[module], pkg) {
				packages[module] = append(packages[module], pkg)
			}
		}
	}
	packages[trpcgo] = []string{trpcgo, trpcgo + "/trpc"}
	version := goVersion(t)
	var requires, list strings.Builder
	for _, module := range slices.Sorted(maps.Keys(packages)) {
		fmt.Fprintf(&requires, "\t%s v0.0.0\n", module)
		fmt.Fprintf(&list, "# %s v0.0.0\n## explicit; go %s\n%s\n", module, version, strings.Join(slices.Sorted(slices.Values(packages[module])), "\n"))
	}
	all := map[string]string{
		"go.mod":             fmt.Sprintf("module %s\n\ngo %s\n\nrequire (\n%s)\n", Module, version, &requires),
		"vendor/modules.txt": list.String(),
	}
	maps.Copy(all, files)
	WriteFiles(t, dir, all)
	link := filepath.Join(dir, "vendor", filepath.FromSlash(trpcgo))
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(Root(t), link); err != nil {
		t.Fatal(err)
	}
	return dir
}

// GoMod returns the go.mod of a module that uses this checkout. Each of local is
// the path of a module in a directory below it that has the last element of the
// path as its name.
func GoMod(t testing.TB, module string, local ...string) string {
	t.Helper()
	root := parse(t)
	file := new(modfile.File)
	add := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	add(file.AddModuleStmt(module))
	add(file.AddGoStmt(root.Go.Version))
	add(file.AddRequire(trpcgo, "v0.0.0"))
	add(file.AddReplace(trpcgo, "", filepath.ToSlash(Root(t)), ""))
	for _, required := range root.Require {
		file.AddNewRequire(required.Mod.Path, required.Mod.Version, true)
	}
	for _, path := range local {
		add(file.AddRequire(path, "v0.0.0"))
		add(file.AddReplace(path, "", "./"+path[strings.LastIndex(path, "/")+1:], ""))
	}
	file.Cleanup()
	text, err := file.Format()
	add(err)
	return string(text)
}

// Root returns the directory of this checkout.
func Root(t testing.TB) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("the source of the test is unknown")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// Fixture returns the directory of a package among the test data of the analysis.
func Fixture(t testing.TB, name string) string {
	t.Helper()
	return filepath.Join(Root(t), "internal", "analysis", "testdata", name)
}

func parse(t testing.TB) *modfile.File {
	t.Helper()
	file, err := modfile.Parse("go.mod", []byte(read(t, "go.mod")), nil)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func goVersion(t testing.TB) string {
	t.Helper()
	return parse(t).Go.Version
}

func read(t testing.TB, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(Root(t), name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
