// Package fsutil follows Go source on disk and replaces the files generated
// from it.
package fsutil

import (
	"context"
	"errors"
	"go/build"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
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
	files    []string
	logf     func(format string, args ...any)
	logged   map[string]bool

	ctx     context.Context // done once Close is called
	cancel  context.CancelFunc
	mu      sync.Mutex // held to add watches, so that none is added after Close
	watcher *fsnotify.Watcher
	started bool

	packages []string // the directories of what the patterns loaded last
	replaced []module // every module seen in the place of a dependency
	// Edits count in every source directory, which includes the needed ones
	// and the trees. A needed directory is one that a pattern names or that
	// holds a loaded package.
	source map[string]bool
	needed []string
	trees  []string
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
		file, err := filepath.Abs(file)
		if err != nil {
			return nil, err
		}
		w.files = append(w.files, file)
	}
	if w.watcher, err = fsnotify.NewWatcher(); err != nil {
		return nil, err
	}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	return w, nil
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
	for {
		select {
		case event, ok := <-w.watcher.Events:
			if !ok {
				return false
			}
			if w.concerns(event) {
				rested = time.After(DebounceInterval)
			}
		case err, ok := <-w.watcher.Errors:
			if !ok {
				return false
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				// The events that were dropped may have been edits.
				rested = time.After(DebounceInterval)
			} else {
				w.logOnce(err.Error(), "%v", err)
			}
		case <-rested:
			return true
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
	case slices.Contains(w.files, event.Name) || isModuleFile(event.Name) || isGoFile(event.Name) && w.source[filepath.Dir(event.Name)]:
		return true
	case !moved: // Windows reports a write to a directory for every file in it.
		return false
	case slices.ContainsFunc(w.needed, func(dir string) bool { return isWithin(event.Name, dir) }):
		return true
	}
	// A new directory is followed at once, and counts if it came with source.
	info, err := os.Lstat(event.Name)
	return created && err == nil && info.IsDir() && w.inTree(event.Name) && w.watchTree(event.Name)
}

// follow watches what the patterns load now, and reports whether the watcher
// is still open. An edit in a directory that was not watched yet may have
// changed that since it was read, so it goes on until none is new.
func (w *SourceWatcher) follow() bool {
	for {
		watched := w.watcher.WatchList()
		needed, trees := w.locate()
		if !w.watchAll(needed, trees) {
			return false
		}
		if !slices.ContainsFunc(w.watcher.WatchList(), func(dir string) bool { return !slices.Contains(watched, dir) }) {
			return true
		}
	}
}

// watchAll watches the needed directories and the trees, unless the watcher is
// closed.
func (w *SourceWatcher) watchAll(needed, trees []string) (open bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx.Err() != nil {
		return false
	}
	// A directory that is no longer needed keeps its watch, but its edits
	// count no more.
	w.source, w.needed, w.trees = make(map[string]bool), needed, trees
	for _, dir := range needed {
		w.watchAbove(dir)
		w.watch(dir)
	}
	for _, root := range trees {
		w.watchTree(root)
	}
	return true
}

// locate lists the packages and returns the directories that the patterns
// need, and the roots below which they match any directory.
func (w *SourceWatcher) locate() (needed, trees []string) {
	pkgs, err := packages.Load(&packages.Config{
		Context: w.ctx,
		Dir:     w.dir,
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps | packages.NeedModule,
	}, w.patterns...)
	paths := w.patterns
	if err == nil { // While go.mod does not parse, the last packages stay.
		w.packages = nil
		packages.Visit(pkgs, nil, func(pkg *packages.Package) {
			m := pkg.Module
			switch {
			case pkg.Dir == "":
				paths = append(slices.Clip(paths), pkg.PkgPath)
			case m != nil && m.Replace != nil && m.Replace.Version == "":
				if replaced := (module{m.Path, m.Dir}); !slices.Contains(w.replaced, replaced) {
					w.replaced = append(w.replaced, replaced)
				}
				w.packages = append(w.packages, pkg.Dir)
			case m != nil && m.Main, pkg.PkgPath == "command-line-arguments":
				w.packages = append(w.packages, pkg.Dir)
			}
		})
	}
	needed = slices.Clone(w.packages)
	for _, file := range w.files {
		needed = append(needed, filepath.Dir(file))
	}
	modules := sync.OnceValue(func() []module { return append(mainModules(w.ctx, w.dir), w.replaced...) })
	for i, path := range paths {
		dirs, tree := patternDirs(path, w.dir, modules)
		needed = append(needed, dirs...)
		if tree {
			trees = append(trees, dirs...)
		}
		if i >= len(w.patterns) {
			continue // A missing import is an error of the source, which reports it.
		}
		for _, dir := range dirs {
			if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
				w.logOnce(path+dir, "%s matches no package: %s does not exist", path, dir)
			}
		}
	}
	return needed, trees
}

// watch makes the edits in dir count.
func (w *SourceWatcher) watch(dir string) {
	w.source[dir] = true
	err := w.watcher.Add(dir)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return
	}
	key := err.Error()
	if errors.Is(err, fs.ErrPermission) {
		key += dir // Any other error, such as too many watches, is that of every directory.
	}
	w.logOnce(key, "cannot watch %s, so its edits are not noticed: %v", dir, err)
}

// watchAbove watches the directories around dir: when dir is replaced, or does
// not exist yet, only they tell. It ends at the module of the working
// directory, or at the directory that holds any other module.
func (w *SourceWatcher) watchAbove(dir string) {
	for parent := filepath.Dir(dir); parent != dir; dir, parent = parent, filepath.Dir(parent) {
		_, err := os.Stat(filepath.Join(dir, "go.mod"))
		if err == nil && isWithin(dir, w.dir) {
			return
		}
		_ = w.watcher.Add(parent)
		if err == nil {
			return
		}
	}
}

// watchTree watches root and the directories below it in which a /... pattern
// looks for packages. It reports whether they hold a Go file.
func (w *SourceWatcher) watchTree(root string) (hasSource bool) {
	// WalkDir follows a root that is a symlink, as go list does, only if it
	// ends in a separator.
	root += string(filepath.Separator)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil: // watch has reported it
		case !d.IsDir():
			hasSource = hasSource || isGoFile(path)
		case path != root && skipsDir(d.Name()):
			return filepath.SkipDir
		default:
			w.watch(filepath.Clean(path))
		}
		return nil
	})
	return hasSource
}

// inTree reports whether watchTree reaches path from the root of a tree.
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

// mainModules returns the main module of dir, or the modules of its workspace.
// It returns none where the go command fails, which then fails to load the
// packages too.
func mainModules(ctx context.Context, dir string) []module {
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Path}}\t{{.Dir}}")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var modules []module
	for line := range strings.Lines(string(out)) {
		if path, dir, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "\t"); ok && dir != "" {
			modules = append(modules, module{path, dir})
		}
	}
	return modules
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
	var home module
	for _, m := range modules() {
		if isWithinPath(m.path, base) && len(m.path) > len(home.path) {
			home = m
		}
		if tree && m.path != base && isWithinPath(base, m.path) {
			dirs = append(dirs, m.dir)
		}
	}
	if home.dir != "" {
		dirs = append(dirs, filepath.Join(home.dir, filepath.FromSlash(strings.TrimPrefix(base, home.path))))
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
