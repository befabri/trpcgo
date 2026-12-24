package sourcewatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/befabri/trpcgo/internal/modtest"
	"github.com/fsnotify/fsnotify"
)

// writeSourceModules writes the module example.com/app in app, and the module
// example.com/lib, which replaces a dependency of it, beside it in lib.
func writeSourceModules(t *testing.T) (app string) {
	t.Helper()
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{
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
func watchSource(t *testing.T, dir string, patterns ...string) (*Watcher, *[]string) {
	t.Helper()
	logs := new([]string)
	w, err := New(dir, patterns, func(format string, args ...any) { *logs = append(*logs, fmt.Sprintf(format, args...)) })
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
func next(t *testing.T, w *Watcher, change string) {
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

// untilFollowed waits for the change after which w follows dir, as it is up to
// the timing whether one change or several are seen.
func untilFollowed(t *testing.T, w *Watcher, dir string) {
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

// A pass that asks for another one without a change would generate for ever.
func TestWatcherRestsWhileNothingChanges(t *testing.T) {
	dir := writeSourceModules(t)
	for _, pattern := range []string{"./...", "./api", "file=api/api.go"} {
		if w, _ := watchSource(t, dir, pattern); w.unsettled {
			t.Errorf("%s: the watcher looks again although nothing has changed", pattern)
		}
	}
}

func TestWatcherConcerns(t *testing.T) {
	dir := writeSourceModules(t)
	modtest.WriteFiles(t, dir, map[string]string{"new/deep/new.go": "package deep\n", "node_modules/pkg/index.js": "", "other/deep/deep.go": "package deep\n"})
	at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
	tree, _ := watchSource(t, dir, "./...")
	one, _ := watchSource(t, dir, "./api")
	for _, tc := range []struct {
		watcher *Watcher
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
		{one, "api", fsnotify.Rename, true},
		{one, ".", fsnotify.Remove, true}, // What is made in its place is no new directory below a tree.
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

// The watcher below holds a lock while it reports that a directory is gone, which
// the handling of an event needs as well.
func TestWatcherReceivesErrorsAtAnyTime(t *testing.T) {
	const moved = 100
	dir, trash := writeSourceModules(t), t.TempDir()
	at := func(i int) string { return filepath.Join(dir, "many", fmt.Sprint(i)) }
	for i := range moved {
		modtest.WriteFiles(t, at(i), map[string]string{"x.go": "package x\n"})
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
func TestWatcherFinishesWhileDirectoriesComeAndGo(t *testing.T) {
	for _, file := range []string{"", "x.go"} {
		t.Run("with "+file, func(t *testing.T) {
			t.Parallel()
			dir := writeSourceModules(t)
			w, err := New(dir, []string{"./..."}, func(string, ...any) {})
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
				modtest.WriteFiles(t, dir, map[string]string{"api/api.go": "package api\n\ntype Edited int\n"})
				next(t, w, "an edit")
			}
		})
	}
}

func TestWatcherAfterDroppedEvents(t *testing.T) {
	w, logs := watchSource(t, writeSourceModules(t), "./api")
	go func() { w.watcher.Errors <- fsnotify.ErrEventOverflow }()
	next(t, w, "an overflow")
	if len(*logs) > 0 {
		t.Errorf("logs: %q", *logs)
	}
}

// A server may write its log beside the source, which concerns nobody.
func TestWatcherAfterDroppedEventsBesideALog(t *testing.T) {
	dir := writeSourceModules(t)
	w, _ := watchSource(t, dir, "./...")
	log, err := os.Create(filepath.Join(dir, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(debounceInterval / 10):
				_, _ = log.WriteString("a line\n")
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
		_ = log.Close()
	}()
	go func() { w.watcher.Errors <- fsnotify.ErrEventOverflow }()
	next(t, w, "an overflow")
}

// The events that were dropped may tell that two directories have each other's
// names now. The watches below them still report the old ones.
func TestWatcherAfterDroppedRenames(t *testing.T) {
	for _, parent := range []string{"services/user", "more/user"} {
		t.Run(parent, func(t *testing.T) {
			dir := writeSourceModules(t)
			at := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
			modtest.WriteFiles(t, dir, map[string]string{"more/user/api/api.go": "package api\n"})
			w, _ := watchSource(t, dir, "./...")
			if err := errors.Join(os.Rename(at("services"), at("tmp")), os.Rename(at("more"), at("services")), os.Rename(at("tmp"), at("more"))); err != nil {
				t.Fatal(err)
			}
			for quiet := 0; quiet < 10; quiet++ {
				if events, _ := w.reports.take(); len(events) > 0 {
					quiet = 0
				}
				time.Sleep(10 * time.Millisecond)
			}
			go func() { w.watcher.Errors <- fsnotify.ErrEventOverflow }()
			next(t, w, "an overflow")
			go func() {
				_ = os.Mkdir(at(parent+"/new"), 0o755)
				time.Sleep(100 * time.Millisecond) // until it has a watch
				_ = os.WriteFile(at(parent+"/new/x.go"), []byte("package x\n"), 0o644)
			}()
			next(t, w, "source in a directory that is new after it")
		})
	}
}

func TestWatcherClose(t *testing.T) {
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
