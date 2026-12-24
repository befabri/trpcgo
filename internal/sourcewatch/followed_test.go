package sourcewatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/befabri/trpcgo/internal/modtest"
	"github.com/fsnotify/fsnotify"
)

func TestWatcherFollowsWhatPatternsLoad(t *testing.T) {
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

// What a path names can change without an edit of the source there.
func TestWatcherFollowsWhatPathsLeadTo(t *testing.T) {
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
			modtest.WriteFiles(t, dir, tc.before)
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
					modtest.WriteFiles(t, dir, map[string]string{name: content})
				}
			}
			untilFollowed(t, w, filepath.Dir(at(tc.edited)))
			if left := at(tc.left); tc.left != "" && (w.source[left] || slices.Contains(w.watcher.WatchList(), left)) {
				t.Errorf("%s is still watched: %v", left, w.watcher.WatchList())
			}
			modtest.WriteFiles(t, dir, map[string]string{tc.edited: "package " + strings.TrimSuffix(filepath.Base(tc.edited), ".go") + "\n\ntype Edited int\n"})
			next(t, w, "an edit where the path leads now")
		})
	}
}

// A directory is watched after the packages are listed. An import that is written
// in between counts too.
func TestWatcherSeesEditsMadeWhileItStarts(t *testing.T) {
	dir := writeSourceModules(t)
	modtest.WriteFiles(t, dir, map[string]string{"later/later.go": "package later\n"})
	edited := false
	w, err := New(dir, []string{"./api", "./missing"}, func(string, ...any) {
		if !edited { // The packages are listed, and nothing is watched yet.
			edited = true
			modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/app/later\"\n"})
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

// So does one in the file that a source file links to.
func TestWatcherSeesEditsOfALinkedFileMadeWhileItStarts(t *testing.T) {
	dir, outside := writeSourceModules(t), t.TempDir()
	shared := filepath.Join(outside, "shared.go")
	modtest.WriteFiles(t, outside, map[string]string{"shared.go": "package api\n"})
	modtest.WriteFiles(t, dir, map[string]string{"later/later.go": "package later\n", "api/first.go": "package api\n"})
	w, logs := watchSource(t, dir, "./api")
	edited := false
	w.logf = func(string, ...any) {
		if !edited { // The packages are listed, and the file is not watched yet.
			edited = true
			modtest.WriteFiles(t, outside, map[string]string{"shared.go": "package api\n\nimport _ \"example.com/app/later\"\n"})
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
func TestWatcherFollowsARenameDuringAPass(t *testing.T) {
	dir := writeSourceModules(t)
	renamed := false
	w, err := New(dir, []string{"./...", "./other"}, func(string, ...any) {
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

// A directory that comes back has no watch, whatever was there before.
// Windows ends a watch by the path of the directory, which has none there once it
// is moved. The watch goes on with the old path, also for the new one.
func TestWatcherFollowsAMoveThatItsWatchesDoNot(t *testing.T) {
	for _, source := range []string{"", "package deep\n"} {
		t.Run(fmt.Sprintf("source %q", source), func(t *testing.T) {
			dir := writeSourceModules(t)
			at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
			if err := os.MkdirAll(at("services/user/deep"), 0o755); err != nil {
				t.Fatal(err)
			}
			if source != "" {
				modtest.WriteFiles(t, dir, map[string]string{"services/user/deep/deep.go": source})
			}
			w, logs := watchSource(t, dir, "./...")
			w.removeWatch = func(dir string) error {
				if _, err := os.Stat(dir); err != nil {
					return err
				}
				return w.watcher.Remove(dir)
			}
			if err := os.Rename(at("services/user"), at("other/user")); err != nil {
				t.Fatal(err)
			}
			untilFollowed(t, w, at("other/user/deep"))
			modtest.WriteFiles(t, dir, map[string]string{"other/user/deep/more.go": "package deep\n"})
			next(t, w, "a file in a directory that was moved with another")
			if len(*logs) > 0 {
				t.Errorf("logs: %q", *logs)
			}
		})
	}
}

func TestWatcherFollowsAnEmptyDirectoryMadeAgain(t *testing.T) {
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

// The events of a directory that was removed can come after the one made in its
// place is followed, and that may be renamed by then.
func TestWatcherFollowsADirectoryMadeAgainAndMoved(t *testing.T) {
	dir := writeSourceModules(t)
	at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
	w, _ := watchSource(t, dir, "./...")
	if err := os.MkdirAll(at("made/deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.concerns(fsnotify.Event{Name: at("made"), Op: fsnotify.Create})
	if err := os.Rename(at("made"), at("moved")); err != nil {
		t.Fatal(err)
	}
	for _, event := range []fsnotify.Event{
		{Name: at("made/deep"), Op: fsnotify.Remove}, {Name: at("made"), Op: fsnotify.Remove},
		{Name: at("made"), Op: fsnotify.Create}, {Name: at("made"), Op: fsnotify.Rename},
		{Name: at("moved"), Op: fsnotify.Create},
	} {
		w.concerns(event)
	}
	watched := w.watcher.WatchList()
	if !slices.Contains(watched, at("moved/deep")) || slices.Contains(watched, at("made/deep")) {
		t.Errorf("moved/deep is not watched under its name: %v", watched)
	}
	// Not every system reports the new directory after the old one is removed.
	w.concerns(fsnotify.Event{Name: at("moved"), Op: fsnotify.Remove})
	if watched := w.watcher.WatchList(); !slices.Contains(watched, at("moved")) || !slices.Contains(watched, at("moved/deep")) {
		t.Errorf("moved is there and not watched: %v", watched)
	}
}

// Editors and builds rename files all the time.
func TestWatcherLooksForWhatARenameMovesInOneStep(t *testing.T) {
	dir := writeSourceModules(t)
	files := make(map[string]string)
	for i := range 200 {
		files[fmt.Sprintf("many/%d/x.go", i)] = "package x\n"
	}
	modtest.WriteFiles(t, dir, files)
	w, _ := watchSource(t, dir, "./...")
	renamed := fsnotify.Event{Name: filepath.Join(dir, "data.json"), Op: fsnotify.Rename}
	if steps := testing.AllocsPerRun(10, func() { w.concerns(renamed) }); steps > 10 {
		t.Errorf("the rename of a file allocates %v times beside %d watches", steps, len(w.watcher.WatchList()))
	}
}

func TestWatcherKeepsNothingOfRemovedDirectories(t *testing.T) {
	dir := writeSourceModules(t)
	w, _ := watchSource(t, dir, "./...")
	before, below := len(w.watched), len(w.below)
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
	if len(w.below) > below || len(w.below[dir]) > before {
		t.Errorf("%d directories hold others and the module %d, want no more than %d and %d", len(w.below), len(w.below[dir]), below, before)
	}
}

// A tree that is moved in may get its first source while the watcher looks at it.
func TestWatcherFollowsSourceMadeWhileItLooks(t *testing.T) {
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
			modtest.WriteFiles(t, dir, map[string]string{"tree/d000/x.go": "package x\n"})
			next(t, w, "source in a tree that was moved in")
		})
	}
}

// The module that an import names may be replaced by a directory which no other
// import has led to.
func TestWatcherFollowsAnImportFromAModuleNotUsedYet(t *testing.T) {
	dir := writeSourceModules(t)
	modtest.WriteFiles(t, dir, map[string]string{"model/model.go": "package model\n"})
	w, _ := watchSource(t, dir, "./api")
	modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/lib/later\"\n"})
	next(t, w, "the import")
	modtest.WriteFiles(t, dir, map[string]string{"../lib/later/later.go": "package later\n"})
	untilFollowed(t, w, filepath.Join(filepath.Dir(dir), "lib", "later"))
}

func TestWatcherFollowsLinkedFiles(t *testing.T) {
	for _, pattern := range []string{"./api", "./..."} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			outside := t.TempDir()
			modtest.WriteFiles(t, outside, map[string]string{"real/shared.go": "package api\n", "real/zod.json": "{}", "real/sub/x": ""})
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
			w, err := New(dir, []string{pattern}, t.Logf, filepath.Join(outside, "zod.json"))
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			w.Next()
			modtest.WriteFiles(t, outside, map[string]string{"real/shared.go": "package api\n\ntype Shared int\n"})
			next(t, w, "an edit of the file that a source file links to")
			modtest.WriteFiles(t, outside, map[string]string{"real/zod.json": "{ }"})
			next(t, w, "an edit of the file that the configuration links to")
			shared := filepath.Join(outside, "real", "shared.go")
			if err := os.Remove(shared); err != nil {
				t.Fatal(err)
			}
			next(t, w, "the removal of the file that a source file links to")
			modtest.WriteFiles(t, outside, map[string]string{"real/shared.go": "package api\n"})
			next(t, w, "the same file again")
		})
	}
}

// What leads to the file that a source file links to can change as well.
func TestWatcherFollowsThePathToALinkedFile(t *testing.T) {
	dir, store := writeSourceModules(t), t.TempDir()
	at := func(name string) string { return filepath.Join(store, name) }
	modtest.WriteFiles(t, store, map[string]string{"v1/f.go": "package api\n", "v2/f.go": "package api\n\ntype Second int\n"})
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

func TestWatcherFollowsALongChainOfLinks(t *testing.T) {
	const links = 40 // Linux follows no more.
	dir, outside := writeSourceModules(t), t.TempDir()
	target := filepath.Join(outside, "end.go")
	modtest.WriteFiles(t, outside, map[string]string{"end.go": "package api\n"})
	for i := range links {
		link := filepath.Join(outside, fmt.Sprintf("link%d", i))
		if i == links-1 {
			link = filepath.Join(dir, "api", "link.go")
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skip(err)
		}
		target = link
	}
	w, _ := watchSource(t, dir, "./api")
	modtest.WriteFiles(t, outside, map[string]string{"end.go": "package api\n\ntype End int\n"})
	next(t, w, "an edit at the end of the links")
}

func TestWatcherFollowsDirectoriesThatAppear(t *testing.T) {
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
				modtest.WriteFiles(t, dir, map[string]string{"../lib/go.mod": "module example.com/lib\n\ngo 1.26\n"})
			}
			modtest.WriteFiles(t, dir, map[string]string{tc.file: "package x\n"})
			untilFollowed(t, w, filepath.Dir(file))
			modtest.WriteFiles(t, dir, map[string]string{tc.file: "package x\n\ntype X int\n"})
			next(t, w, "an edit in the new directory")
		})
	}
}

// An import may be written before the package it names.
func TestWatcherFollowsAnImportThatAppears(t *testing.T) {
	dir := writeSourceModules(t)
	w, logs := watchSource(t, dir, "./api")
	modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/app/later\"\n"})
	next(t, w, "the import")
	modtest.WriteFiles(t, dir, map[string]string{"later/later.go": "package later\n"})
	next(t, w, "its package")
	if len(*logs) > 0 {
		t.Errorf("logs: %q", *logs)
	}
}

// An import that "go get" adds a module for is saved before the module is there.
func TestWatcherFollowsModuleFiles(t *testing.T) {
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
		modtest.WriteFiles(t, dir, map[string]string{name: string(source) + "\n"})
		next(t, w, name)
	}
}

// After "go get" nothing loads until "go mod vendor" has run, which writes the
// list of modules last. "go work vendor" does the same beside go.work.
func TestWatcherFollowsVendoredModules(t *testing.T) {
	for _, tc := range []struct {
		command, vendor, modules string
		workspace                map[string]string
	}{
		{command: "go mod vendor", vendor: "vendor"},
		{command: "go work vendor", vendor: "../vendor", modules: "## workspace\n", workspace: map[string]string{"../go.work": "go 1.26\n\nuse ./app\n"}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			vendor := filepath.Join(dir, filepath.FromSlash(tc.vendor))
			vendored := func(version string) {
				modtest.WriteFiles(t, vendor, map[string]string{"example.com/dep/dep.go": "package dep\n"})
				modtest.WriteFiles(t, vendor, map[string]string{"modules.txt": tc.modules + "# example.com/dep " + version + "\n## explicit\nexample.com/dep\n"})
			}
			requires := func(version string) {
				modtest.WriteFiles(t, dir, map[string]string{"go.mod": "module example.com/app\n\ngo 1.26\n\nrequire example.com/dep " + version + "\n"})
			}
			modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n\nimport _ \"example.com/dep\"\n"})
			modtest.WriteFiles(t, dir, tc.workspace)
			requires("v1.0.0")
			vendored("v1.0.0")
			w, _ := watchSource(t, dir, "./api")
			requires("v1.1.0")
			next(t, w, "go get")
			vendored("v1.1.0")
			next(t, w, tc.command)
			if err := os.RemoveAll(vendor); err != nil {
				t.Fatal(err)
			}
			next(t, w, "the removal of the vendored modules")
			vendored("v1.1.0")
			next(t, w, tc.command+" again")
		})
	}
}

// That list may be written after the watcher has looked for it and before its
// directory is watched.
func TestWatcherSeesModulesVendoredWhileItLooks(t *testing.T) {
	dir := writeSourceModules(t)
	modtest.WriteFiles(t, dir, map[string]string{"later/later.go": "package later\n"})
	w, _ := watchSource(t, dir, "./api")
	vendor := filepath.Join(dir, "vendor")
	w.addWatch = func(dir string) error {
		if dir == vendor {
			modtest.WriteFiles(t, dir, map[string]string{"modules.txt": "# example.com/dep v1.0.0\n## explicit\nexample.com/dep\n"})
		}
		return w.watcher.Add(dir)
	}
	modtest.WriteFiles(t, dir, map[string]string{
		"go.mod":                        "module example.com/app\n\ngo 1.26\n\nrequire example.com/dep v1.0.0\n",
		"vendor/example.com/dep/dep.go": "package dep\n",
		"api/api.go":                    "package api\n\nimport (\n\t_ \"example.com/app/later\"\n\t_ \"example.com/dep\"\n)\n",
	})
	next(t, w, "go get")
	if later := filepath.Join(dir, "later"); !w.source[later] || !slices.Contains(w.watcher.WatchList(), later) {
		t.Errorf("%s is not watched: %v", later, w.watcher.WatchList())
	}
}

// While go.mod does not parse nothing loads, which must not lose the source.
func TestWatcherKeepsItsSourceWhileNothingLoads(t *testing.T) {
	dir := writeSourceModules(t)
	w, _ := watchSource(t, dir, "example.com/app/api")
	modtest.WriteFiles(t, dir, map[string]string{"go.mod": "module example.com/app\n\nbroken\n", "api/api.go": "package api\n"})
	next(t, w, "an edit beside a broken go.mod")
	if len(w.packages) == 0 {
		t.Fatal("no package is left")
	}
	modtest.WriteFiles(t, dir, map[string]string{"model/model.go": "package model\n"})
	next(t, w, "an edit after it")
}

func TestWatcherThroughASymlink(t *testing.T) {
	dir := writeSourceModules(t)
	link := filepath.Join(filepath.Dir(dir), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	w, _ := watchSource(t, link, "./...")
	modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n"})
	next(t, w, "a write to the directory of the link")
	modtest.WriteFiles(t, link, map[string]string{"new/new.go": "package new\n"})
	next(t, w, "a new directory below the link")
}

func TestWatcherFollowsFiles(t *testing.T) {
	dir := writeSourceModules(t)
	config := filepath.Join(t.TempDir(), "config", "zod.json")
	w, err := New(dir, []string{"./api"}, t.Logf, config)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Next()
	for _, content := range []string{"{}", "{ }"} { // The directory is new, too.
		modtest.WriteFiles(t, filepath.Dir(config), map[string]string{"zod.json": content})
		next(t, w, "a write of "+content)
	}
	if w.concerns(fsnotify.Event{Name: filepath.Join(filepath.Dir(config), "other.json"), Op: fsnotify.Write}) {
		t.Error("another file concerns it")
	}
}

func TestWatcherLogsOnce(t *testing.T) {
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
		modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n"})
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

// Every directory after the one that meets a limit of the system meets it too, and
// some systems name a file in each.
func TestWatcherLogsALimitOfTheSystemOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  func(dir string) error // as fsnotify returns it there
		want string
	}{
		{"inotify", func(string) error { return syscall.ENOSPC }, "no space left on device (raise fs.inotify.max_user_watches)"},
		{"kqueue", func(dir string) error { return fmt.Errorf("%q: %w", filepath.Join(dir, "x.go"), syscall.EMFILE) }, "too many open files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeSourceModules(t)
			logs := new([]string)
			w, err := New(dir, []string{"./..."}, func(format string, args ...any) { *logs = append(*logs, fmt.Sprintf(format, args...)) })
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = w.Close() }()
			watched := []string{dir, filepath.Join(dir, "api")}
			w.addWatch = func(dir string) error {
				if !slices.Contains(watched, dir) {
					return tc.err(dir)
				}
				return w.watcher.Add(dir)
			}
			w.Next()
			modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n"})
			next(t, w, "an edit in a directory that is watched")
			if err := os.Mkdir(filepath.Join(dir, "new"), 0o755); err != nil {
				t.Fatal(err)
			}
			modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n\ntype A int\n"})
			next(t, w, "an edit after a new directory")
			before, after, _ := strings.Cut(strings.Join(*logs, "\n"), ", such as ")
			unwatched, reason, _ := strings.Cut(after, ", so their edits are not noticed: ")
			if want := "cannot watch 9 directories"; before != want || !strings.HasPrefix(unwatched, filepath.Dir(dir)) || reason != tc.want {
				t.Errorf("logs = %q, want %q such as one of them, for %q", *logs, want, tc.want)
			}
		})
	}
}
