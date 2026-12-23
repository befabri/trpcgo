package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// writeTree writes files below dir, which takes slashes.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// writeSourceModules writes the module example.com/app in app, and the module
// example.com/lib, which replaces a dependency of it, beside it in lib.
func writeSourceModules(t *testing.T) (app string) {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"app/go.mod":                   "module example.com/app\n\ngo 1.26\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n",
		"app/api/api.go":               "package api\n\nimport _ \"example.com/app/model\"\n",
		"app/model/model.go":           "package model\n\nimport _ \"example.com/lib\"\n",
		"app/other/other.go":           "package other\n",
		"app/services/user/api/api.go": "package api\n",
		"app/build/made/made.go":       "package made\n",
		"app/web/page.ts":              "",
		"lib/go.mod":                   "module example.com/lib\n\ngo 1.26\n",
		"lib/lib.go":                   "package lib\n",
	})
	return filepath.Join(dir, "app")
}

// watchSource follows patterns in dir from now on.
func watchSource(t *testing.T, dir string, patterns ...string) (*SourceWatcher, *[]string) {
	t.Helper()
	logs := new([]string)
	w, err := WatchSource(dir, patterns, func(format string, args ...any) { *logs = append(*logs, fmt.Sprintf(format, args...)) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if !w.Next() {
		t.Fatal("the first Next reports a closed watcher")
	}
	return w, logs
}

// next waits for a change that has to come.
func next(t *testing.T, w *SourceWatcher, change string) {
	t.Helper()
	noticed := make(chan bool, 1)
	go func() { noticed <- w.Next() }()
	select {
	case open := <-noticed:
		if !open {
			t.Fatalf("%s: the watcher is closed", change)
		}
	case <-time.After(30 * time.Second):
		_ = w.Close()
		t.Fatalf("%s: not noticed, watching %v", change, w.watcher.WatchList())
	}
}

func TestSourceWatcherFollowsWhatPatternsLoad(t *testing.T) {
	const api = "api/api.go"
	for _, tc := range []struct{ pattern, edited string }{
		{"./api", api},
		{"./api", "model/model.go"},
		{"./api", "../lib/lib.go"},
		{"{dir}/api", api},
		{"pattern=./api", api},
		{"file=api/api.go", api},
		{"api/api.go", api},
		{"./api/api.go", api},
		{"example.com/app/api", api},
		{"./...", api},
		{"./...", "build/made/made.go"},
		{"./.../api", "services/user/api/api.go"},
		{"example.com/app/.../api", "services/user/api/api.go"},
		{"example.com/...", "services/user/api/api.go"},
		{"work", api},
		{"all", api},
		{"...", api},
		{"example.com/lib", "../lib/lib.go"},
		{"example.com/lib/...", "../lib/lib.go"},
	} {
		t.Run(tc.pattern+" "+tc.edited, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			w, logs := watchSource(t, dir, strings.ReplaceAll(tc.pattern, "{dir}", filepath.ToSlash(dir)))
			edited := filepath.Join(dir, filepath.FromSlash(tc.edited))
			source, err := os.ReadFile(edited)
			if err != nil {
				t.Fatal(err)
			}
			// Editors write a file in place, or another that takes its name.
			if err := os.WriteFile(edited, append(source, "\ntype A int\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
			next(t, w, "a write")
			saved := filepath.Join(filepath.Dir(edited), "saved.tmp")
			if err := os.WriteFile(saved, append(source, "\ntype B int\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(saved, edited); err != nil {
				t.Fatal(err)
			}
			next(t, w, "a save by rename")
			if err := os.Remove(edited); err != nil {
				t.Fatal(err)
			}
			next(t, w, "a removal")
			if len(*logs) > 0 {
				t.Errorf("logs: %q", *logs)
			}
		})
	}
}

func TestSourceWatcherFollowsDirectoriesThatAppear(t *testing.T) {
	mkdir := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, pattern, moved, file string }{
		{"path", "./later", "", "later/x.go"},
		{"tree", "./later/...", "", "later/deep/x.go"},
		{"import path", "example.com/app/later", "", "later/x.go"},
		{"tree of an import path", "example.com/app/later/...", "", "later/deep/x.go"},
		{"deep path", "example.com/app/later/deep/api", "", "later/deep/api/x.go"},
		{"file", "file=later/x.go", "", "later/x.go"},
		{"below a tree", "./...", "", "other/later/x.go"},
		{"below a pattern with dots inside", "./.../api", "", "other/api/x.go"},
		{"below the main module", "work", "", "later/x.go"},
		{"below a replaced module", "example.com/lib/...", "", "../lib/later/x.go"},
		{"package made again", "./api", "api", "api/api.go"},
		{"package of an import path made again", "example.com/app/api", "api", "api/api.go"},
		{"package made again below a tree", "./...", "api", "api/api.go"},
		{"parent made again", "./services/user/api", "services", "services/user/api/api.go"},
		{"import made again", "./api", "model", "model/model.go"},
		{"replaced module made again", "example.com/lib", "../lib", "../lib/lib.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
			w, _ := watchSource(t, dir, tc.pattern)
			file := at(tc.file)
			if tc.moved != "" {
				if err := os.Rename(at(tc.moved), filepath.Join(t.TempDir(), "moved")); err != nil {
					t.Fatal(err)
				}
				next(t, w, "a move")
			}
			mkdir(t, filepath.Dir(file))
			if tc.moved == "../lib" {
				writeTree(t, dir, map[string]string{"../lib/go.mod": "module example.com/lib\n\ngo 1.26\n"})
			}
			writeTree(t, dir, map[string]string{tc.file: "package x\n"})
			// It is up to the timing whether one change or several are seen.
			for deadline := time.Now().Add(30 * time.Second); ; {
				next(t, w, "a new directory")
				if w.source[filepath.Dir(file)] && slices.Contains(w.watcher.WatchList(), filepath.Dir(file)) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s is not watched: %v", filepath.Dir(file), w.watcher.WatchList())
				}
			}
			writeTree(t, dir, map[string]string{tc.file: "package x\n\ntype X int\n"})
			next(t, w, "an edit in the new directory")
		})
	}
}

// An import may be written before the package it names.
func TestSourceWatcherFollowsAnImportThatAppears(t *testing.T) {
	dir := writeSourceModules(t)
	w, logs := watchSource(t, dir, "./api")
	writeTree(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/app/later\"\n"})
	next(t, w, "the import")
	writeTree(t, dir, map[string]string{"later/later.go": "package later\n"})
	next(t, w, "its package")
	if len(*logs) > 0 {
		t.Errorf("logs: %q", *logs)
	}
}

// A directory is watched after the packages are listed. An import that is written
// in between counts too.
func TestSourceWatcherSeesEditsMadeWhileItStarts(t *testing.T) {
	dir := writeSourceModules(t)
	writeTree(t, dir, map[string]string{"later/later.go": "package later\n"})
	edited := false
	w, err := WatchSource(dir, []string{"./api", "./missing"}, func(string, ...any) {
		if !edited { // The packages are listed, and nothing is watched yet.
			edited = true
			writeTree(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/app/later\"\n"})
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if !w.Next() || !edited {
		t.Fatal("the first Next has not listed the packages")
	}
	if later := filepath.Join(dir, "later"); !w.source[later] || !slices.Contains(w.watcher.WatchList(), later) {
		t.Errorf("%s is not watched: %v", later, w.watcher.WatchList())
	}
}

// An import that "go get" adds a module for is saved before the module is there.
func TestSourceWatcherFollowsModuleFiles(t *testing.T) {
	dir := writeSourceModules(t)
	w, _ := watchSource(t, dir, "./api")
	for _, name := range []string{"go.mod", "go.sum", "go.work"} {
		source, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && name == "go.mod" {
			t.Fatal(err)
		}
		if name == "go.work" {
			source = []byte("go 1.26\n\nuse .\n")
		}
		writeTree(t, dir, map[string]string{name: string(source) + "\n"})
		next(t, w, name)
	}
}

// While go.mod does not parse nothing loads, which must not lose the source.
func TestSourceWatcherKeepsItsSourceWhileNothingLoads(t *testing.T) {
	dir := writeSourceModules(t)
	w, _ := watchSource(t, dir, "example.com/app/api")
	writeTree(t, dir, map[string]string{"go.mod": "module example.com/app\n\nbroken\n", "api/api.go": "package api\n"})
	next(t, w, "an edit beside a broken go.mod")
	if len(w.packages) == 0 {
		t.Fatal("no package is left")
	}
	writeTree(t, dir, map[string]string{"model/model.go": "package model\n"})
	next(t, w, "an edit after it")
}

func TestSourceWatcherThroughASymlink(t *testing.T) {
	dir := writeSourceModules(t)
	link := filepath.Join(filepath.Dir(dir), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	w, _ := watchSource(t, link, "./...")
	writeTree(t, dir, map[string]string{"api/api.go": "package api\n"})
	next(t, w, "a write to the directory of the link")
	writeTree(t, link, map[string]string{"new/new.go": "package new\n"})
	next(t, w, "a new directory below the link")
}

func TestSourceWatcherConcerns(t *testing.T) {
	dir := writeSourceModules(t)
	writeTree(t, dir, map[string]string{"new/deep/new.go": "package deep\n", "node_modules/pkg/index.js": ""})
	at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
	tree, _ := watchSource(t, dir, "./...")
	one, _ := watchSource(t, dir, "./api")
	for _, tc := range []struct {
		watcher *SourceWatcher
		path    string
		op      fsnotify.Op
		want    bool
	}{
		{tree, "api/api.go", fsnotify.Write, true},
		{tree, "api/api.go", fsnotify.Write | fsnotify.Chmod, true},
		{tree, "api/api.go", fsnotify.Chmod, false},
		{tree, "api/new.go", fsnotify.Create, true},
		{tree, "api/api.go", fsnotify.Rename, true},
		{tree, "api/api.go", fsnotify.Remove, true},
		{tree, "api/.#api.go", fsnotify.Create, false},
		{tree, "api/_api.go", fsnotify.Write, false},
		{tree, "api/api.go.tmp", fsnotify.Write, false},
		{tree, "go.mod", fsnotify.Chmod, false},
		{tree, "go.work.sum", fsnotify.Write, false}, // which the go command writes itself
		{tree, "web/page.ts", fsnotify.Write, false},
		{tree, "web/page.go", fsnotify.Create, true},
		{tree, "api", fsnotify.Write, false}, // as Windows reports a file in it
		{tree, "api", fsnotify.Remove, true},
		{tree, "web", fsnotify.Remove, false},
		{tree, "web", fsnotify.Create, false},
		{tree, "new", fsnotify.Create, true},
		{tree, "node_modules", fsnotify.Create, false},
		{tree, "node_modules/pkg", fsnotify.Create, false},
		{one, "api/api.go", fsnotify.Write, true},
		{one, "model/model.go", fsnotify.Write, true},
		{one, "../lib/lib.go", fsnotify.Write, true},
		{one, "other/other.go", fsnotify.Write, false},
		{one, "main.go", fsnotify.Create, false},
		{one, "new", fsnotify.Create, false},
		{one, "api/sub", fsnotify.Create, false},
	} {
		if got := tc.watcher.concerns(fsnotify.Event{Name: at(tc.path), Op: tc.op}); got != tc.want {
			t.Errorf("%v: %s %s concerns it = %t, want %t", tc.watcher.patterns, tc.op, tc.path, got, tc.want)
		}
	}
	for _, unwanted := range []string{"node_modules", "node_modules/pkg", "build"} {
		if tree.source[at(unwanted)] {
			t.Errorf("%s is watched as source", unwanted)
		}
	}
	alone, _ := watchSource(t, dir, "./other")
	watched := alone.watcher.WatchList()
	slices.Sort(watched)
	if want := []string{dir, at("other")}; !slices.Equal(watched, want) {
		t.Errorf("./other watches %v, want %v", watched, want)
	}
}

func TestSourceWatcherFollowsFiles(t *testing.T) {
	dir := writeSourceModules(t)
	config := filepath.Join(t.TempDir(), "config", "zod.json")
	w, err := WatchSource(dir, []string{"./api"}, t.Logf, config)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Next()
	for _, content := range []string{"{}", "{ }"} { // The directory is new, too.
		writeTree(t, filepath.Dir(config), map[string]string{"zod.json": content})
		next(t, w, "a write of "+content)
	}
	if w.concerns(fsnotify.Event{Name: filepath.Join(filepath.Dir(config), "other.json"), Op: fsnotify.Write}) {
		t.Error("another file concerns it")
	}
}

func TestSourceWatcherLogsOnce(t *testing.T) {
	dir := writeSourceModules(t)
	private := filepath.Join(dir, "private")
	if err := os.Mkdir(private, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadDir(private); err == nil {
		t.Skip("this user reads every directory")
	}
	w, logs := watchSource(t, dir, "./...", "./.../api", "example.com/app/later/...")
	for range 2 {
		writeTree(t, dir, map[string]string{"api/api.go": "package api\n"})
		next(t, w, "a write")
	}
	want := []string{
		"example.com/app/later/... matches no package: " + filepath.Join(dir, "later") + " does not exist",
		"cannot watch " + private + ", so its edits are not noticed: permission denied",
	}
	if !slices.Equal(*logs, want) {
		t.Errorf("logs = %q, want %q", *logs, want)
	}
}

func TestSourceWatcherAfterDroppedEvents(t *testing.T) {
	w, logs := watchSource(t, writeSourceModules(t), "./api")
	go func() { w.watcher.Errors <- fsnotify.ErrEventOverflow }()
	next(t, w, "an overflow")
	if len(*logs) > 0 {
		t.Errorf("logs: %q", *logs)
	}
}

func TestSourceWatcherClose(t *testing.T) {
	w, _ := watchSource(t, writeSourceModules(t), "./...")
	ended := make(chan bool)
	go func() { ended <- w.Next() }()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if <-ended || w.Next() {
		t.Error("Next reports a change of a closed watcher")
	}
	if err := w.Close(); err != nil {
		t.Errorf("a second Close: %v", err)
	}
	if watched := w.watcher.WatchList(); len(watched) > 0 {
		t.Errorf("still watching %v", watched)
	}
}

func TestPatternDirs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOWORK", "")
	writeTree(t, root, map[string]string{
		"go.work":       "go 1.26\n\nuse (\n\t./app\n\t./lib\n\t./nested\n)\n",
		"app/go.mod":    "module example.com/app\n\ngo 1.26\n",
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
		{"...", []string{"app", "lib", "nested"}, true},
		{"work", []string{"app", "lib", "nested"}, true},
		{"all", []string{"app", "lib", "nested"}, true},
		{"example.com/application", nil, false},
		{"github.com/nats-io/nats.go", nil, false},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			dir := filepath.Join(root, "app")
			dirs, tree := patternDirs(strings.ReplaceAll(tc.pattern, "{root}", filepath.ToSlash(root)), dir, func() []module { return mainModules(t.Context(), dir) })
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
