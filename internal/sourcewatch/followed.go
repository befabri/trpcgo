package sourcewatch

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/fsutil"
	"github.com/fsnotify/fsnotify"
	"golang.org/x/tools/go/packages"
)

// followed is what the patterns load now. Its paths have no symlinks, as one
// directory reached in two ways has one watch, which reports one path.
type followed struct {
	source  map[string]bool            // directories whose Go files count
	trees   []string                   // roots below which a new directory counts
	files   map[string]bool            // other files that count
	entries map[string]bool            // the directories and links that lead to these
	watched map[string]bool            // the directories to watch for all of it
	below   map[string]map[string]bool // by directory, those in it that are watched or hold one that is
	fresh   []string                   // the directories to watch that have no watch yet
	added   map[string]bool            // the paths that addPath has seen
}

// follow watches what the patterns load now, and reports whether the watcher
// is still open. An edit in a directory that was not watched yet may have
// changed that since it was read, so it goes on until none with source is new.
func (w *Watcher) follow() (open bool) {
	w.unsettled = true
	for try := 0; w.unsettled && try < 3; try++ {
		old, watcher := make(map[string]bool), w.watcher
		for _, dir := range watcher.WatchList() {
			old[dir] = true
		}
		if !w.watch(w.locate()) {
			return false
		}
		if w.watcher != watcher {
			clear(old)
		}
		holdsFile := make(map[string]bool)
		for file := range w.files {
			holdsFile[filepath.Dir(file)] = true
		}
		w.unsettled = slices.ContainsFunc(w.watcher.WatchList(), func(dir string) bool {
			return !old[dir] && (holdsFile[dir] || w.source[dir] && holdsSource(dir))
		})
	}
	return true
}

// holdsSource reports whether dir has a Go file.
func holdsSource(dir string) bool {
	entries, _ := os.ReadDir(dir)
	return slices.ContainsFunc(entries, func(entry fs.DirEntry) bool { return isGoFile(entry.Name()) })
}

// watch watches what the packages in the needed directories, those below the
// trees and the files consist of, and nothing else. It does nothing if the
// watcher is closed.
func (w *Watcher) watch(needed, trees, files []string) (open bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx.Err() != nil {
		return false
	}
	w.followed = followed{source: make(map[string]bool), files: make(map[string]bool), entries: make(map[string]bool), watched: make(map[string]bool), below: make(map[string]map[string]bool), added: make(map[string]bool)}
	for _, dir := range slices.Concat(needed, trees) {
		w.addPath(dir)
	}
	for _, dir := range needed {
		if dir, err := filepath.EvalSymlinks(dir); err == nil {
			w.addSource(dir, false)
		}
	}
	for _, root := range trees {
		if root, err := filepath.EvalSymlinks(root); err == nil {
			w.trees = append(w.trees, root)
			w.addSource(root, true)
		}
	}
	for _, file := range files {
		w.addFile(file)
	}
	// The others end first: the watch of a directory that was renamed would serve
	// for its new path as well, and report the old one.
	for _, path := range w.watcher.WatchList() {
		if !w.watched[path] && !w.stale {
			w.endWatch(path)
		}
	}
	if w.stale {
		w.renew()
	}
	w.watchFresh()
	return true
}

// endWatch ends the watch of dir. Windows finds it by the path, so not once the
// directory is at another one.
func (w *Watcher) endWatch(dir string) {
	if err := w.removeWatch(dir); err != nil && !errors.Is(err, fsnotify.ErrNonExistentWatch) {
		w.stale = true
	}
}

// renew goes on with a watcher that has no watches yet.
func (w *Watcher) renew() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		w.logOnce(err.Error(), "edits in directories that were moved may not be noticed: %v", err)
		return
	}
	_ = w.watcher.Close()
	w.watcher, w.stale = watcher, false
	go w.receive(watcher)
}

// add makes dir one of the directories to watch.
func (w *Watcher) add(dir string) {
	if w.watched[dir] {
		return
	}
	w.watched[dir] = true
	w.fresh = append(w.fresh, dir)
	for parent := filepath.Dir(dir); parent != dir && !w.below[parent][dir]; dir, parent = parent, filepath.Dir(parent) {
		if w.below[parent] == nil {
			w.below[parent] = make(map[string]bool)
		}
		w.below[parent][dir] = true
	}
}

// forget ends the watches of dir and below it, and reports whether there were
// any. The watch of a directory goes along when one above it is renamed, and
// keeps reporting the old path.
func (w *Watcher) forget(dir string) (watched bool) {
	for path := range w.below[dir] {
		watched = w.forget(path) || watched
	}
	delete(w.below, dir)
	delete(w.below[filepath.Dir(dir)], dir)
	if !w.watched[dir] {
		return watched
	}
	delete(w.watched, dir)
	delete(w.source, dir)
	w.endWatch(dir)
	return true
}

// watchFresh watches the directories that have no watch yet.
func (w *Watcher) watchFresh() {
	fresh := w.fresh
	w.fresh = nil
	failed := make(map[string][]string) // the directories by what the system says
	for _, dir := range fresh {
		err := w.addWatch(dir)
		switch {
		case err == nil || !w.source[dir] || errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, fs.ErrPermission):
			w.logOnce(dir, "cannot watch %s, so its edits are not noticed: %v", dir, err)
		default: // A limit is met by every directory after it. The error itself may name each.
			for inner := err; inner != nil; inner = errors.Unwrap(inner) {
				err = inner
			}
			failed[err.Error()] = append(failed[err.Error()], dir)
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(failed)) {
		dirs := failed[reason]
		what, whose := dirs[0], "its"
		if len(dirs) > 1 {
			what, whose = fmt.Sprintf("%d directories, such as %s", len(dirs), dirs[0]), "their"
		}
		hint := ""
		if reason == noSpace {
			hint = " (raise fs.inotify.max_user_watches)"
		}
		w.logOnce(reason, "cannot watch %s, so %s edits are not noticed: %s%s", what, whose, reason, hint)
	}
}

// noSpace is what Linux says when the user has no inotify watches left, and no
// disk is full. It is a text because Plan 9 has no syscall.ENOSPC.
const noSpace = "no space left on device"

// locate lists the packages and returns the directories that the patterns
// need, the roots below which they match any directory, and the files that count
// wherever they are.
func (w *Watcher) locate() (needed, trees, files []string) {
	pkgs, err := packages.Load(&packages.Config{
		Context: w.ctx,
		Dir:     w.dir,
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps | packages.NeedModule,
	}, w.patterns...)
	paths := w.dirPatterns
	if err == nil { // While go.mod does not parse, the last packages stay.
		w.packages = nil
		packages.Visit(pkgs, nil, func(pkg *packages.Package) {
			switch {
			case pkg.Dir == "":
				paths = append(slices.Clip(paths), pkg.PkgPath)
			case analysis.IsEditable(pkg.Module), pkg.PkgPath == "command-line-arguments":
				w.packages = append(w.packages, pkg.Dir)
			}
		})
	}
	files = slices.Clone(w.extra)
	workspace := ""
	for i, file := range goOutput(w.ctx, w.dir, "env", "GOMOD", "GOWORK") {
		if filepath.IsAbs(file) && file != os.DevNull {
			// "go mod vendor" writes the list of modules last, and the source does
			// not load before.
			files = append(files, file, filepath.Join(filepath.Dir(file), "vendor", "modules.txt"))
			if i == 1 {
				workspace = file
			}
		}
	}
	needed = slices.Clone(w.packages)
	modules := sync.OnceValue(func() []module { return editableModules(w.ctx, w.dir, workspace) })
	if workspace != "" { // Every module of it may replace one.
		for _, m := range modules() {
			files = append(files, filepath.Join(m.dir, "go.mod"))
		}
	}
	for i, path := range paths {
		dirs, tree := patternDirs(path, w.dir, modules)
		if tree {
			trees = append(trees, dirs...)
		} else {
			needed = append(needed, dirs...)
		}
		if i >= len(w.patterns) {
			continue // A missing import is an error of the source, which reports it.
		}
		for _, dir := range dirs {
			if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
				w.logOnce(path+dir, "%s matches no package: %s does not exist", w.patterns[i], dir)
			}
		}
	}
	return needed, trees, files
}

// addPath adds what leads to path: the entries of the directories around it, of
// which only those tell when path is replaced or does not exist yet, and where
// links among them lead. Beyond the module of the working directory, and the
// directory that holds any other module, only the links count.
func (w *Watcher) addPath(path string) {
	beyond := false
	for parent := filepath.Dir(path); parent != path && !w.added[path]; path, parent = parent, filepath.Dir(parent) {
		_, err := os.Stat(filepath.Join(path, "go.mod"))
		isModule := err == nil
		beyond = beyond || isModule && fsutil.IsWithin(path, w.dir)
		if !beyond {
			w.added[path] = true
		}
		dir, err := filepath.EvalSymlinks(parent)
		if err != nil {
			continue
		}
		entry := filepath.Join(dir, filepath.Base(path))
		link, notLink := os.Readlink(entry)
		if beyond && notLink != nil {
			continue
		}
		known := w.entries[entry]
		w.entries[entry] = true
		w.add(dir)
		if notLink == nil && !known {
			if target, err := fsutil.LinkTarget(entry, strings.TrimRight(link, string(filepath.Separator))); err == nil {
				w.addPath(target)
			}
		}
		beyond = beyond || isModule
	}
}

// addFile adds the file at path, which may not be there yet.
func (w *Watcher) addFile(path string) {
	w.addPath(path)
	if file, err := filepath.EvalSymlinks(path); err == nil {
		path = file
	}
	w.files[path] = true
}

// addSource adds the Go files in root, and those elsewhere that they link to.
// With below set, it does the same for the directories below root in which a /...
// pattern looks for packages. It reports whether there is a Go file.
func (w *Watcher) addSource(root string, below bool) (hasSource bool) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil: // watchFresh reports it
		case d.IsDir() && path != root && (!below || skipsDir(d.Name())):
			return filepath.SkipDir
		case d.IsDir():
			w.source[path] = true
			w.add(path)
		case isGoFile(path):
			hasSource = true
			if d.Type()&fs.ModeSymlink != 0 {
				w.addFile(path)
			}
		}
		return nil
	})
	return hasSource
}

// inTree reports whether addSource reaches path from the root of a tree.
func (w *Watcher) inTree(path string) bool {
	return slices.ContainsFunc(w.trees, func(root string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && filepath.IsLocal(rel) && !slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), skipsDir)
	})
}
