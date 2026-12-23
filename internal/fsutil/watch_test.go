package fsutil

import (
	"errors"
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
		"app/api.v1/api.go":            "package api\n",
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
		{"api.v1/api.go", "api.v1/api.go"},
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
			if !strings.HasPrefix(tc.edited, "build/") { // No new package is expected there.
				if err := os.WriteFile(edited, source, 0o644); err != nil {
					t.Fatal(err)
				}
				next(t, w, "the same file again")
			}
			if len(*logs) > 0 {
				t.Errorf("logs: %q", *logs)
			}
		})
	}
}

// untilFollowed waits for the change after which w follows dir, as it is up to
// the timing whether one change or several are seen.
func untilFollowed(t *testing.T, w *SourceWatcher, dir string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; {
		next(t, w, "a change that leads to "+dir)
		if w.source[dir] && slices.Contains(w.watcher.WatchList(), dir) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is not watched: %v", dir, w.watcher.WatchList())
		}
	}
}

// What a path names can change without an edit of the source there.
func TestSourceWatcherFollowsWhatPathsLeadTo(t *testing.T) {
	const goMod = "module example.com/app\n\ngo 1.26\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../"
	const libMod = "module example.com/lib\n\ngo 1.26\n"
	importing := func(path string) string { return "package api\n\nimport _ \"" + path + "\"\n" }
	for _, tc := range []struct {
		name, pattern string
		before        map[string]string
		links         map[string]string // from the module, and from the link
		renamed       [2]string
		after         map[string]string
		edited, left  string // the source to follow at the end, and a directory not to
	}{
		{
			name: "parent renamed below a tree", pattern: "./...",
			renamed: [2]string{"services", "moved"},
			edited:  "moved/user/api/api.go", left: "services/user/api",
		},
		{
			name: "parent of an import renamed", pattern: "./api",
			before:  map[string]string{"api/api.go": importing("example.com/app/services/user/api")},
			renamed: [2]string{"services", "moved"},
			after:   map[string]string{"api/api.go": importing("example.com/app/moved/user/api")},
			edited:  "moved/user/api/api.go", left: "services/user",
		},
		{
			name: "import replaced by another", pattern: "./api",
			after:  map[string]string{"api/api.go": importing("example.com/app/other")},
			edited: "other/other.go", left: "model",
		},
		{
			name: "module replaced by another", pattern: "./api",
			before: map[string]string{"../lib2/go.mod": libMod, "../lib2/lib.go": "package lib\n"},
			after:  map[string]string{"go.mod": goMod + "lib2\n"},
			edited: "../lib2/lib.go", left: "../lib",
		},
		{
			name: "module of the workspace replaced by another", pattern: "./api",
			before: map[string]string{
				"../go.work":           "go 1.26\n\nuse (\n\t./app\n\t./other/used\n)\n",
				"go.mod":               "module example.com/app\n\ngo 1.26\n",
				"../other/used/go.mod": libMod, "../other/used/lib.go": "package lib\n",
				"../other/new/go.mod": libMod, "../other/new/lib.go": "package lib\n",
			},
			after:  map[string]string{"../go.work": "go 1.26\n\nuse (\n\t./app\n\t./other/new\n)\n"},
			edited: "../other/new/lib.go", left: "../other/used",
		},
		{
			name: "module replaced by another member of the workspace", pattern: "./api",
			before: map[string]string{
				"../go.work":       "go 1.26\n\nuse (\n\t./app\n\t./member\n)\n",
				"go.mod":           "module example.com/app\n\ngo 1.26\n\nrequire example.com/lib v0.0.0\n",
				"../member/go.mod": strings.Replace(goMod, "example.com/app", "example.com/member", 1) + "lib\n",
				"../lib2/go.mod":   libMod, "../lib2/lib.go": "package lib\n",
			},
			after:  map[string]string{"../member/go.mod": strings.Replace(goMod, "example.com/app", "example.com/member", 1) + "lib2\n"},
			edited: "../lib2/lib.go", left: "../lib",
		},
		{
			name: "link to a module replaced", pattern: "./api",
			before: map[string]string{
				"go.mod":         goMod + "link\n",
				"../lib2/go.mod": libMod, "../lib2/lib.go": "package lib\n",
			},
			links:  map[string]string{"../link": "lib/"},
			after:  map[string]string{"../link": "lib2/"},
			edited: "../lib2/lib.go", left: "../lib",
		},
		{
			name: "module behind a link replaced", pattern: "./api",
			before:  map[string]string{"go.mod": goMod + "link\n"},
			links:   map[string]string{"../link": "lib/"},
			renamed: [2]string{"../lib", "../gone"},
			after:   map[string]string{"../lib/go.mod": libMod, "../lib/lib.go": "package lib\n"},
			edited:  "../lib/lib.go", left: "../gone",
		},
		{
			name: "link behind a link replaced", pattern: "./api",
			before: map[string]string{
				"go.mod":         goMod + "link\n",
				"../lib2/go.mod": libMod, "../lib2/lib.go": "package lib\n",
				"../links/x": "",
			},
			links:  map[string]string{"../link": "links/lib", "../links/lib": "../lib"},
			after:  map[string]string{"../links/lib": "../lib2"},
			edited: "../lib2/lib.go", left: "../lib",
		},
		{
			name: "link above a module replaced", pattern: "./api",
			before: map[string]string{
				"go.mod":           goMod + "current/lib\n",
				"../v1/lib/go.mod": libMod, "../v1/lib/lib.go": "package lib\n",
				"../v2/lib/go.mod": libMod, "../v2/lib/lib.go": "package lib\n",
			},
			links:  map[string]string{"../current": "v1"},
			after:  map[string]string{"../current": "v2"},
			edited: "../v2/lib/lib.go", left: "../v1/lib",
		},
		{
			name: "module replaced where only that is watched", pattern: "example.com/lib",
			before: map[string]string{"../lib2/go.mod": libMod, "../lib2/lib.go": "package lib\n"},
			after:  map[string]string{"go.mod": goMod + "lib2\n"},
			edited: "../lib2/lib.go", left: "../lib",
		},
		{
			name: "first package of a replaced module", pattern: "example.com/empty/...",
			before: map[string]string{
				"go.mod":          goMod + "lib\n\nrequire example.com/empty v0.0.0\n\nreplace example.com/empty => ../empty\n",
				"../empty/go.mod": "module example.com/empty\n\ngo 1.26\n",
			},
			after:  map[string]string{"../empty/deep/deep.go": "package deep\n"},
			edited: "../empty/deep/deep.go",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
			link := func(name, target string) {
				_ = os.Remove(at(name))
				if err := os.Symlink(target, at(name)); err != nil {
					t.Skip(err)
				}
			}
			writeTree(t, dir, tc.before)
			for name, target := range tc.links {
				link(name, target)
			}
			w, _ := watchSource(t, dir, tc.pattern)
			if tc.renamed[0] != "" {
				if err := os.Rename(at(tc.renamed[0]), at(tc.renamed[1])); err != nil {
					t.Fatal(err)
				}
			}
			for name, content := range tc.after {
				if _, ok := tc.links[name]; ok {
					link(name, content)
				} else {
					writeTree(t, dir, map[string]string{name: content})
				}
			}
			untilFollowed(t, w, filepath.Dir(at(tc.edited)))
			if left := at(tc.left); tc.left != "" && (w.source[left] || slices.Contains(w.watcher.WatchList(), left)) {
				t.Errorf("%s is still watched: %v", left, w.watcher.WatchList())
			}
			writeTree(t, dir, map[string]string{tc.edited: "package " + strings.TrimSuffix(filepath.Base(tc.edited), ".go") + "\n\ntype Edited int\n"})
			next(t, w, "an edit where the path leads now")
		})
	}
}

// So does one in the file that a source file links to.
func TestSourceWatcherSeesEditsOfALinkedFileMadeWhileItStarts(t *testing.T) {
	dir, outside := writeSourceModules(t), t.TempDir()
	shared := filepath.Join(outside, "shared.go")
	writeTree(t, outside, map[string]string{"shared.go": "package api\n"})
	writeTree(t, dir, map[string]string{"later/later.go": "package later\n", "api/first.go": "package api\n"})
	w, logs := watchSource(t, dir, "./api")
	edited := false
	w.logf = func(string, ...any) {
		if !edited { // The packages are listed, and the file is not watched yet.
			edited = true
			writeTree(t, outside, map[string]string{"shared.go": "package api\n\nimport _ \"example.com/app/later\"\n"})
		}
	}
	w.patterns, w.dirPatterns = append(w.patterns, "./missing"), append(w.dirPatterns, "./missing")
	if err := os.Symlink(shared, filepath.Join(dir, "api", "shared.go")); err != nil {
		t.Skip(err)
	}
	next(t, w, "the link")
	if later := filepath.Join(dir, "later"); !edited || !w.source[later] || !slices.Contains(w.watcher.WatchList(), later) {
		t.Errorf("%s is not watched: %v, logs %q", later, w.watcher.WatchList(), *logs)
	}
}

// A directory that is renamed during a pass has a watch under its old path when
// the new one is found.
func TestSourceWatcherFollowsARenameDuringAPass(t *testing.T) {
	dir := writeSourceModules(t)
	renamed := false
	w, err := WatchSource(dir, []string{"./...", "./other"}, func(string, ...any) {
		renamed = true // The packages are listed, and ./other is gone.
		if err := os.Rename(filepath.Join(dir, "services"), filepath.Join(dir, "moved")); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	w.Next()
	if err := os.RemoveAll(filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	next(t, w, "a removal")
	if !renamed {
		t.Fatal("the rename came too late")
	}
	if moved := filepath.Join(dir, "moved", "user", "api"); !slices.Contains(w.watcher.WatchList(), moved) {
		t.Errorf("%s is not watched: %v", moved, w.watcher.WatchList())
	}
}

// The watcher below holds a lock while it reports that a directory is gone, which
// the handling of an event needs as well.
func TestSourceWatcherReceivesErrorsAtAnyTime(t *testing.T) {
	const moved = 100
	dir, trash := writeSourceModules(t), t.TempDir()
	at := func(i int) string { return filepath.Join(dir, "many", fmt.Sprint(i)) }
	for i := range moved {
		writeTree(t, at(i), map[string]string{"x.go": "package x\n"})
	}
	w, _ := watchSource(t, dir, "./...")
	for i := range moved {
		gone := filepath.Join(trash, fmt.Sprint(i))
		if err := errors.Join(os.Rename(at(i), gone), os.RemoveAll(gone)); err != nil {
			t.Fatal(err)
		}
	}
	next(t, w, "directories that are gone")
}

// Tests and builds make and remove directories all the time.
func TestSourceWatcherFinishesWhileDirectoriesComeAndGo(t *testing.T) {
	for _, file := range []string{"", "x.go"} {
		t.Run("with "+file, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			w, err := WatchSource(dir, []string{"./..."}, func(string, ...any) {})
			if err != nil {
				t.Fatal(err)
			}
			stop, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(stopped)
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					case <-time.After(5 * time.Millisecond):
					}
					made := filepath.Join(dir, "tmp", fmt.Sprint(i))
					_ = os.MkdirAll(made, 0o755)
					if file != "" {
						_ = os.WriteFile(filepath.Join(made, file), []byte("package x\n"), 0o644)
					}
					_ = os.RemoveAll(filepath.Join(dir, "tmp", fmt.Sprint(i-5)))
				}
			}()
			defer func() { close(stop); <-stopped; _ = w.Close() }()
			next(t, w, "the first pass")
			if file == "" {
				writeTree(t, dir, map[string]string{"api/api.go": "package api\n\ntype Edited int\n"})
				next(t, w, "an edit")
			}
		})
	}
}

// A directory that comes back has no watch, whatever was there before.
func TestSourceWatcherFollowsAnEmptyDirectoryMadeAgain(t *testing.T) {
	dir := writeSourceModules(t)
	made := filepath.Join(dir, "made")
	if err := os.Mkdir(made, 0o755); err != nil {
		t.Fatal(err)
	}
	w, _ := watchSource(t, dir, "./...")
	go func() {
		// Neither ends the wait below, which sees one after the other.
		_ = os.Remove(made)
		time.Sleep(100 * time.Millisecond)
		_ = os.Mkdir(made, 0o755)
		time.Sleep(100 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(made, "x.go"), []byte("package x\n"), 0o644)
	}()
	next(t, w, "source in the new directory")
}

func TestSourceWatcherKeepsNothingOfRemovedDirectories(t *testing.T) {
	dir := writeSourceModules(t)
	w, _ := watchSource(t, dir, "./...")
	before := len(w.watched)
	go func() {
		made := func(i int) string { return filepath.Join(dir, fmt.Sprint("made", i)) }
		for i := range 50 {
			_ = os.Mkdir(made(i), 0o755)
		}
		time.Sleep(200 * time.Millisecond)
		for i := range 50 {
			_ = os.Remove(made(i))
		}
		time.Sleep(200 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, "api", "api.go"), []byte("package api\n"), 0o644)
	}()
	if !w.wait() {
		t.Fatal("the watcher is closed")
	}
	if len(w.watched) > before || len(w.source) > before {
		t.Errorf("%d directories to watch and %d of source, want no more than %d", len(w.watched), len(w.source), before)
	}
}

// A tree that is moved in may get its first source while the watcher looks at it.
func TestSourceWatcherFollowsSourceMadeWhileItLooks(t *testing.T) {
	for try := range 5 {
		t.Run(fmt.Sprint(try), func(t *testing.T) {
			t.Parallel()
			dir, outside := writeSourceModules(t), filepath.Join(t.TempDir(), "tree")
			for i := range 500 {
				if err := os.MkdirAll(filepath.Join(outside, fmt.Sprintf("d%03d", i), "deep"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			w, _ := watchSource(t, dir, "./...")
			if err := os.Rename(outside, filepath.Join(dir, "tree")); err != nil {
				t.Skip(err)
			}
			time.Sleep(time.Duration(try*3) * time.Millisecond)
			writeTree(t, dir, map[string]string{"tree/d000/x.go": "package x\n"})
			next(t, w, "source in a tree that was moved in")
		})
	}
}

// The module that an import names may be replaced by a directory which no other
// import has led to.
func TestSourceWatcherFollowsAnImportFromAModuleNotUsedYet(t *testing.T) {
	dir := writeSourceModules(t)
	writeTree(t, dir, map[string]string{"model/model.go": "package model\n"})
	w, _ := watchSource(t, dir, "./api")
	writeTree(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/lib/later\"\n"})
	next(t, w, "the import")
	writeTree(t, dir, map[string]string{"../lib/later/later.go": "package later\n"})
	untilFollowed(t, w, filepath.Join(filepath.Dir(dir), "lib", "later"))
}

func TestSourceWatcherFollowsLinkedFiles(t *testing.T) {
	dir := writeSourceModules(t)
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"real/shared.go": "package api\n", "real/zod.json": "{}", "real/sub/x": ""})
	for name, target := range map[string]string{
		filepath.Join(dir, "api", "shared.go"): filepath.Join(outside, "real", "shared.go"),
		filepath.Join(outside, "deep"):         filepath.Join("real", "sub"),
		// Cleaned, the path would name a file beside the link.
		filepath.Join(outside, "zod.json"): filepath.Join("deep") + "/../zod.json",
	} {
		if err := os.Symlink(target, name); err != nil {
			t.Skip(err)
		}
	}
	w, err := WatchSource(dir, []string{"./api"}, t.Logf, filepath.Join(outside, "zod.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Next()
	writeTree(t, outside, map[string]string{"real/shared.go": "package api\n\ntype Shared int\n"})
	next(t, w, "an edit of the file that a source file links to")
	writeTree(t, outside, map[string]string{"real/zod.json": "{ }"})
	next(t, w, "an edit of the file that the configuration links to")
	shared := filepath.Join(outside, "real", "shared.go")
	if err := os.Remove(shared); err != nil {
		t.Fatal(err)
	}
	next(t, w, "the removal of the file that a source file links to")
	writeTree(t, outside, map[string]string{"real/shared.go": "package api\n"})
	next(t, w, "the same file again")
}

// What leads to the file that a source file links to can change as well.
func TestSourceWatcherFollowsThePathToALinkedFile(t *testing.T) {
	dir, store := writeSourceModules(t), t.TempDir()
	at := func(name string) string { return filepath.Join(store, name) }
	writeTree(t, store, map[string]string{"v1/f.go": "package api\n", "v2/f.go": "package api\n\ntype Second int\n"})
	link := func(target string) {
		_ = os.Remove(at("active"))
		if err := os.Symlink(target, at("active")); err != nil {
			t.Skip(err)
		}
	}
	link("v1")
	if err := os.Symlink(filepath.Join(at("active"), "f.go"), filepath.Join(dir, "api", "linked.go")); err != nil {
		t.Skip(err)
	}
	w, _ := watchSource(t, dir, "./api")
	link("v2")
	next(t, w, "another target of the link in the middle")
	if err := errors.Join(os.Rename(at("v2"), at("old")), os.Rename(at("v1"), at("v2"))); err != nil {
		t.Fatal(err)
	}
	next(t, w, "another directory at the target")
}

// The system follows no more links than these.
func TestSourceWatcherFollowsALongChainOfLinks(t *testing.T) {
	dir, outside := writeSourceModules(t), t.TempDir()
	target := filepath.Join(outside, "end.go")
	writeTree(t, outside, map[string]string{"end.go": "package api\n"})
	for i := range maxSymlinkFollows {
		link := filepath.Join(outside, fmt.Sprintf("link%d", i))
		if i == maxSymlinkFollows-1 {
			link = filepath.Join(dir, "api", "link.go")
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skip(err)
		}
		target = link
	}
	w, _ := watchSource(t, dir, "./api")
	writeTree(t, outside, map[string]string{"end.go": "package api\n\ntype End int\n"})
	next(t, w, "an edit at the end of the links")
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
			untilFollowed(t, w, filepath.Dir(file))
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
