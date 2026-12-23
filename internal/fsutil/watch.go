// Package fsutil follows Go source on disk and replaces the files generated
// from it.
package fsutil

import (
	"context"
	"errors"
	"go/build"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

// DebounceInterval is how long the source has to rest after an edit, so that
// a save of several files is one change.
const DebounceInterval = 300 * time.Millisecond

// SourceWatcher follows the Go source that package patterns load: the
// packages they match, what those import from modules that can be edited, and
// every directory below a /... pattern, where a package may appear.
type SourceWatcher struct {
	dir      string
	patterns []string
	// dirPatterns are the patterns with file= before those that name a file as
	// the go command does, which it knows only while the file is there.
	dirPatterns []string
	extra       []string // files that count besides the source
	logf        func(format string, args ...any)
	logged      map[string]bool

	ctx     context.Context // done once Close is called
	cancel  context.CancelFunc
	mu      sync.Mutex // held to add watches, so that none is added after Close
	watcher *fsnotify.Watcher
	started bool
	// unsettled is set if new source kept appearing during the last pass, which
	// may have missed some. The next one waits for no edit.
	unsettled bool
	reports   reports

	packages []string // the directories of what the patterns loaded last
	followed
}

// followed is what the patterns load now. Its paths have no symlinks, as one
// directory reached in two ways has one watch, which reports one path.
type followed struct {
	source  map[string]bool // directories whose Go files count
	trees   []string        // roots below which a new directory counts
	files   map[string]bool // other files that count
	entries map[string]bool // the directories and links that lead to these
	watched map[string]bool // the directories to watch for all of it
	fresh   []string        // those of them that have no watch yet
	added   map[string]bool // the paths that addPath has seen
}

// reports holds what the watcher below has reported and nobody has read yet.
type reports struct {
	mu     sync.Mutex
	events []fsnotify.Event
	errors []error
	ready  chan struct{} // holds one value if there is something to read
	ended  chan struct{}
}

// WatchSource follows the source that patterns load in dir, and the given
// files. What cannot be watched is reported once with logf. Nothing is watched
// before the first call of [SourceWatcher.Next].
func WatchSource(dir string, patterns []string, logf func(format string, args ...any), files ...string) (*SourceWatcher, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	w := &SourceWatcher{dir: dir, patterns: patterns, logf: logf, logged: make(map[string]bool)}
	for _, file := range files {
		file, err := AbsPath(file)
		if err != nil {
			return nil, err
		}
		w.extra = append(w.extra, file)
	}
	for _, pattern := range patterns {
		info, err := os.Stat(absIn(dir, pattern))
		if err == nil && !info.IsDir() && strings.HasSuffix(pattern, ".go") {
			pattern = "file=" + pattern
		}
		w.dirPatterns = append(w.dirPatterns, pattern)
	}
	if w.watcher, err = fsnotify.NewWatcher(); err != nil {
		return nil, err
	}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	w.reports.ready, w.reports.ended = make(chan struct{}, 1), make(chan struct{})
	go w.receive()
	return w, nil
}

// receive takes every report at once. The watcher below holds a lock until an
// error is taken, and needs the same lock to add and to remove a watch.
func (w *SourceWatcher) receive() {
	defer close(w.reports.ended)
	add := func(add func(r *reports)) {
		w.reports.mu.Lock()
		add(&w.reports)
		w.reports.mu.Unlock()
		select {
		case w.reports.ready <- struct{}{}:
		default:
		}
	}
	const most = 1 << 16
	for {
		select {
		case event, ok := <-w.watcher.Events:
			if !ok {
				return
			}
			add(func(r *reports) {
				if len(r.events) == most {
					r.events, r.errors = nil, append(r.errors, fsnotify.ErrEventOverflow)
				}
				r.events = append(r.events, event)
			})
		case err, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			add(func(r *reports) { r.errors = append(r.errors, err) })
		}
	}
}

// take returns what was reported since the last call.
func (r *reports) take() ([]fsnotify.Event, []error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	events, errs := r.events, r.errors
	r.events, r.errors = nil, nil
	return events, errs
}

// Next waits for the next change and reports whether the watcher is still
// open. The first call returns without a change. A change that is made after
// Next returns leads to another one, so whoever reads the source then misses
// nothing.
func (w *SourceWatcher) Next() bool {
	if w.started && !w.wait() {
		return false
	}
	w.started = true
	return w.follow()
}

// Close ends the watcher and a call of Next that waits.
func (w *SourceWatcher) Close() error {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.watcher.Close()
}

// wait returns once the source has changed and rests, or false when the
// watcher is closed.
func (w *SourceWatcher) wait() bool {
	var rested <-chan time.Time
	if w.unsettled {
		rested = time.After(DebounceInterval)
	}
	for {
		select {
		case <-w.reports.ended:
			return false
		case <-rested:
			return true
		case <-w.reports.ready:
		}
		events, errs := w.reports.take()
		changed := false
		for _, event := range events {
			changed = w.concerns(event) || changed
		}
		for _, err := range errs {
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				changed = true // The events that were dropped may have been edits.
			} else {
				w.logOnce(err.Error(), "%v", err)
			}
		}
		if changed {
			rested = time.After(DebounceInterval)
		}
	}
}

// concerns reports whether event may change what the patterns load.
func (w *SourceWatcher) concerns(event fsnotify.Event) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	created := event.Has(fsnotify.Create)
	moved := created || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename)
	switch {
	case w.ctx.Err() != nil || !moved && !event.Has(fsnotify.Write):
		return false
	case event.Has(fsnotify.Rename) && w.forget(event.Name):
		return true
	case event.Has(fsnotify.Remove): // The watch of a directory is gone with it.
		delete(w.watched, event.Name)
		delete(w.source, event.Name)
	}
	switch {
	case w.files[event.Name] || isModuleFile(event.Name) || isGoFile(event.Name) && w.source[filepath.Dir(event.Name)]:
		return true
	case !moved: // Windows reports a write to a directory for every file in it.
		return false
	case w.entries[event.Name]:
		return true
	}
	// A new directory is followed at once, and counts if it came with source.
	info, err := os.Lstat(event.Name)
	if !created || err != nil || !info.IsDir() || !w.inTree(event.Name) {
		return false
	}
	// What is made before the watches are there is found by another look.
	hasSource := w.addTree(event.Name)
	for range 3 {
		if len(w.fresh) == 0 {
			return hasSource
		}
		w.watchFresh()
		hasSource = w.addTree(event.Name) || hasSource
	}
	return true
}

// forget ends the watches of dir and below it, and reports whether there were
// any. The watch of a directory goes along when one above it is renamed, and
// keeps reporting the old path.
func (w *SourceWatcher) forget(dir string) (watched bool) {
	for _, path := range w.watcher.WatchList() {
		if isWithin(dir, path) {
			_ = w.watcher.Remove(path)
			watched = true
		}
	}
	gone := func(path string, _ bool) bool { return isWithin(dir, path) }
	maps.DeleteFunc(w.watched, gone)
	maps.DeleteFunc(w.source, gone)
	return watched
}

// follow watches what the patterns load now, and reports whether the watcher
// is still open. An edit in a directory that was not watched yet may have
// changed that since it was read, so it goes on until none with source is new.
func (w *SourceWatcher) follow() (open bool) {
	w.unsettled = true
	for try := 0; w.unsettled && try < 3; try++ {
		watched := w.watcher.WatchList()
		if !w.watch(w.locate()) {
			return false
		}
		holdsFile := make(map[string]bool)
		for file := range w.files {
			holdsFile[filepath.Dir(file)] = true
		}
		w.unsettled = slices.ContainsFunc(w.watcher.WatchList(), func(dir string) bool {
			return !slices.Contains(watched, dir) && (holdsFile[dir] || w.source[dir] && holdsSource(dir))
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
func (w *SourceWatcher) watch(needed, trees, files []string) (open bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx.Err() != nil {
		return false
	}
	w.followed = followed{source: make(map[string]bool), files: make(map[string]bool), entries: make(map[string]bool), watched: make(map[string]bool), added: make(map[string]bool)}
	for _, dir := range slices.Concat(needed, trees) {
		w.addPath(dir)
	}
	for _, dir := range needed {
		if dir, err := filepath.EvalSymlinks(dir); err == nil {
			w.addSource(dir)
		}
	}
	for _, root := range trees {
		if root, err := filepath.EvalSymlinks(root); err == nil {
			w.trees = append(w.trees, root)
			w.addTree(root)
		}
	}
	for _, file := range files {
		w.addFile(file)
	}
	// The others end first: the watch of a directory that was renamed would serve
	// for its new path as well, and report the old one.
	for _, path := range w.watcher.WatchList() {
		if !w.watched[path] {
			_ = w.watcher.Remove(path)
		}
	}
	w.watchFresh()
	return true
}

// add makes dir one of the directories to watch.
func (w *SourceWatcher) add(dir string) {
	if !w.watched[dir] {
		w.watched[dir] = true
		w.fresh = append(w.fresh, dir)
	}
}

// watchFresh watches the directories that have no watch yet.
func (w *SourceWatcher) watchFresh() {
	fresh := w.fresh
	w.fresh = nil
	for _, dir := range fresh {
		err := w.watcher.Add(dir)
		if err == nil || !w.source[dir] || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		key := err.Error()
		if errors.Is(err, fs.ErrPermission) {
			key += dir // Any other error, such as too many watches, is that of every directory.
		}
		w.logOnce(key, "cannot watch %s, so its edits are not noticed: %v", dir, err)
	}
}

// locate lists the packages and returns the directories that the patterns
// need, the roots below which they match any directory, and the files that count
// wherever they are.
func (w *SourceWatcher) locate() (needed, trees, files []string) {
	pkgs, err := packages.Load(&packages.Config{
		Context: w.ctx,
		Dir:     w.dir,
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps | packages.NeedModule,
	}, w.patterns...)
	paths := w.dirPatterns
	if err == nil { // While go.mod does not parse, the last packages stay.
		w.packages = nil
		packages.Visit(pkgs, nil, func(pkg *packages.Package) {
			m := pkg.Module
			switch {
			case pkg.Dir == "":
				paths = append(slices.Clip(paths), pkg.PkgPath)
			case m != nil && (m.Main || m.Replace != nil && m.Replace.Version == ""), pkg.PkgPath == "command-line-arguments":
				w.packages = append(w.packages, pkg.Dir)
			}
		})
	}
	files = slices.Clone(w.extra)
	workspace := ""
	for i, file := range goOutput(w.ctx, w.dir, "env", "GOMOD", "GOWORK") {
		if filepath.IsAbs(file) && file != os.DevNull {
			files = append(files, file)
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
func (w *SourceWatcher) addPath(path string) {
	beyond := false
	for parent := filepath.Dir(path); parent != path && !w.added[path]; path, parent = parent, filepath.Dir(parent) {
		_, err := os.Stat(filepath.Join(path, "go.mod"))
		isModule := err == nil
		beyond = beyond || isModule && isWithin(path, w.dir)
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
			if target, err := linkTarget(entry, strings.TrimRight(link, string(filepath.Separator))); err == nil {
				w.addPath(target)
			}
		}
		beyond = beyond || isModule
	}
}

// addFile adds the file at path, which may not be there yet.
func (w *SourceWatcher) addFile(path string) {
	w.addPath(path)
	if file, err := filepath.EvalSymlinks(path); err == nil {
		w.files[file] = true
	}
}

// addSource adds the Go files in dir, and those elsewhere that they link to.
func (w *SourceWatcher) addSource(dir string) {
	w.source[dir] = true
	w.add(dir)
	entries, _ := os.ReadDir(dir) // watchFresh reports an error
	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink != 0 && isGoFile(entry.Name()) {
			w.addFile(filepath.Join(dir, entry.Name()))
		}
	}
}

// addTree adds root and the directories below it in which a /... pattern looks
// for packages. It reports whether they hold a Go file.
func (w *SourceWatcher) addTree(root string) (hasSource bool) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil: // watchFresh reports it
		case !d.IsDir():
			hasSource = hasSource || isGoFile(path)
		case path != root && skipsDir(d.Name()):
			return filepath.SkipDir
		default:
			w.addSource(path)
		}
		return nil
	})
	return hasSource
}

// inTree reports whether addTree reaches path from the root of a tree.
func (w *SourceWatcher) inTree(path string) bool {
	return slices.ContainsFunc(w.trees, func(root string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && filepath.IsLocal(rel) && !slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), skipsDir)
	})
}

func (w *SourceWatcher) logOnce(key, format string, args ...any) {
	if !w.logged[key] {
		w.logged[key] = true
		w.logf(format, args...)
	}
}

// module is a module whose source can be edited.
type module struct{ path, dir string }

// editableModules returns the main module of dir, or the modules of its
// workspace, and those that a directory replaces. It returns none where the go
// command fails, which then fails to load the packages too.
func editableModules(ctx context.Context, dir, workspace string) []module {
	var modules []module
	replaced := func(file string, replace []*modfile.Replace) {
		for _, r := range replace {
			if r.New.Version == "" {
				modules = append(modules, module{r.Old.Path, absIn(filepath.Dir(file), r.New.Path)})
			}
		}
	}
	for _, line := range goOutput(ctx, dir, "list", "-m", "-f", "{{.Path}}\t{{.Dir}}\t{{.GoMod}}") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || fields[1] == "" {
			continue
		}
		modules = append(modules, module{fields[0], fields[1]})
		if data, err := os.ReadFile(fields[2]); err == nil {
			if parsed, err := modfile.Parse(fields[2], data, nil); err == nil {
				replaced(fields[2], parsed.Replace)
			}
		}
	}
	if data, err := os.ReadFile(workspace); err == nil {
		if parsed, err := modfile.ParseWork(workspace, data, nil); err == nil {
			replaced(workspace, parsed.Replace)
		}
	}
	return modules
}

// goOutput returns the lines that the go command prints, or none if it fails.
func goOutput(ctx context.Context, dir string, args ...string) []string {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
}

// patternDirs returns the directories in which pattern looks for packages,
// whether they exist or not. With tree set, it looks below them too. A pattern
// that names nothing in dir or in modules has none.
func patternDirs(pattern, dir string, modules func() []module) (dirs []string, tree bool) {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "pattern=")
	file, isFile := strings.CutPrefix(pattern, "file=")
	if isFile || isLocalPath(file) && strings.HasSuffix(file, ".go") {
		return []string{absIn(dir, filepath.Dir(file))}, false
	}
	base, _, tree := strings.Cut(pattern, "...")
	switch {
	case pattern == "all" || pattern == "work":
		base, tree = "", true
	case tree: // The last element may go on after the dots, or before them.
		base = base[:strings.LastIndex(base, "/")+1]
	}
	if isLocalPath(base) {
		return []string{absIn(dir, base)}, tree
	}

	base = strings.TrimSuffix(base, "/")
	home := "" // the module of base
	for _, m := range modules() {
		if isWithinPath(m.path, base) && len(m.path) > len(home) {
			home = m.path
		}
	}
	for _, m := range modules() {
		if home != "" && m.path == home { // More than one directory may replace it.
			dirs = append(dirs, filepath.Join(m.dir, filepath.FromSlash(strings.TrimPrefix(base, home))))
		} else if tree && m.path != base && isWithinPath(base, m.path) {
			dirs = append(dirs, m.dir)
		}
	}
	return dirs, tree
}

// isLocalPath reports whether pattern is a path on disk and no import path.
func isLocalPath(pattern string) bool {
	return build.IsLocalImport(pattern) || filepath.IsAbs(pattern)
}

func absIn(dir, path string) string {
	if path = filepath.FromSlash(path); filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// isWithinPath reports whether the import path is base or below it. Every
// path is below the empty one.
func isWithinPath(base, path string) bool {
	return base == "" || path == base || strings.HasPrefix(path, base+"/")
}

// isWithin reports whether the directory path is root or below it.
func isWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// isGoFile reports whether the go command reads a file of that name. Editors
// put lock files such as .#api.go beside the source.
func isGoFile(path string) bool {
	return filepath.Ext(path) == ".go" && !isHidden(filepath.Base(path))
}

// isModuleFile reports whether a file of that name tells the go command which
// modules to load, as "go get" changes them.
func isModuleFile(path string) bool {
	name := filepath.Base(path)
	return name == "go.mod" || name == "go.sum" || name == "go.work"
}

// isHidden reports whether the go command ignores a file or a directory of
// that name below a /... pattern.
func isHidden(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// skipsDir reports whether no package is expected in a directory of that name.
// If a pattern does find one there, it is watched as a loaded package.
func skipsDir(name string) bool {
	switch name {
	case "vendor", "node_modules", "testdata", "dist", "build", "coverage":
		return true
	}
	return isHidden(name)
}
