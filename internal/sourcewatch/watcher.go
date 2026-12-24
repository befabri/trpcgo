// Package sourcewatch follows the Go source that package patterns load.
package sourcewatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/befabri/trpcgo/internal/fsutil"
	"github.com/fsnotify/fsnotify"
)

// debounceInterval is how long the source has to rest after an edit, so that
// a save of several files is one change.
const debounceInterval = 300 * time.Millisecond

// Watcher follows the Go source that package patterns load: the packages they
// match, what those import from modules that can be edited, and every directory
// below a /... pattern, where a package may appear.
type Watcher struct {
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
	mu      sync.Mutex // held to change what is watched, so that nothing is after Close
	watcher *fsnotify.Watcher
	// addWatch and removeWatch are those of watcher, which a test replaces.
	addWatch, removeWatch func(dir string) error
	// stale is set if watcher may report the old path of a directory that was
	// moved. Then the next pass starts another one.
	stale   bool
	started bool
	// unsettled is set if new source kept appearing during the last pass, which
	// may have missed some. The next one waits for no edit.
	unsettled bool
	reports   reports

	packages []string // the directories of what the patterns loaded last
	followed
}

// reports holds what the watcher below has reported and nobody has read yet.
type reports struct {
	mu     sync.Mutex
	events []fsnotify.Event
	errors []error
	ready  chan struct{} // holds one value if there is something to read
}

// New follows the source that patterns load in dir, and the given files. What
// cannot be watched is reported once with logf. Nothing is watched before the
// first call of [Watcher.Next].
func New(dir string, patterns []string, logf func(format string, args ...any), files ...string) (*Watcher, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	w := &Watcher{dir: dir, patterns: patterns, logf: logf, logged: make(map[string]bool)}
	for _, file := range files {
		file, err := fsutil.AbsPath(file)
		if err != nil {
			return nil, err
		}
		w.extra = append(w.extra, file)
	}
	for _, pattern := range patterns {
		info, err := os.Stat(fsutil.AbsIn(dir, pattern))
		if err == nil && !info.IsDir() && strings.HasSuffix(pattern, ".go") {
			pattern = "file=" + pattern
		}
		w.dirPatterns = append(w.dirPatterns, pattern)
	}
	if w.watcher, err = fsnotify.NewWatcher(); err != nil {
		return nil, err
	}
	w.addWatch = func(dir string) error { return w.watcher.Add(dir) }
	w.removeWatch = func(dir string) error { return w.watcher.Remove(dir) }
	w.ctx, w.cancel = context.WithCancel(context.Background())
	w.reports.ready = make(chan struct{}, 1)
	go w.receive(w.watcher)
	return w, nil
}

// receive takes every report of watcher at once. That holds a lock until an
// error is taken, and needs the same lock to add and to remove a watch.
func (w *Watcher) receive(watcher *fsnotify.Watcher) {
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
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			add(func(r *reports) {
				if len(r.events) == most {
					r.events, r.errors = nil, append(r.errors, fsnotify.ErrEventOverflow)
				}
				r.events = append(r.events, event)
			})
		case err, ok := <-watcher.Errors:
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
func (w *Watcher) Next() bool {
	if w.started && !w.wait() {
		return false
	}
	w.started = true
	return w.follow()
}

// Close ends the watcher and a call of Next that waits.
func (w *Watcher) Close() error {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.watcher.Close()
}

// wait returns once the source has changed and rests, or false when the
// watcher is closed.
func (w *Watcher) wait() bool {
	var rested <-chan time.Time
	if w.unsettled {
		rested = time.After(debounceInterval)
	}
	for {
		select {
		case <-w.ctx.Done():
			return false
		case <-rested:
			return true
		case <-w.reports.ready:
		}
		events, errs := w.reports.take()
		changed, wasStale := false, w.stale
		for _, event := range events {
			changed = w.concerns(event) || changed
		}
		for _, err := range errs {
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				w.stale = true // What was dropped may be an edit, or a move.
			} else {
				w.logOnce(err.Error(), "%v", err)
			}
		}
		// A stale watcher needs a pass, but not for every event until then: a log
		// that grows beside the source would never let it rest.
		if changed || w.stale && !wasStale {
			rested = time.After(debounceInterval)
		}
	}
}

// concerns reports whether event may change what the patterns load.
func (w *Watcher) concerns(event fsnotify.Event) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	created, renamed := event.Has(fsnotify.Create), event.Has(fsnotify.Rename)
	gone := renamed || event.Has(fsnotify.Remove)
	if w.ctx.Err() != nil || !created && !gone && !event.Has(fsnotify.Write) {
		return false
	}
	if gone && w.forget(event.Name) {
		// What is in a renamed directory has no events of its own, and one that is
		// made again is a new directory only below a tree.
		if renamed || !w.inTree(event.Name) {
			return true
		}
		created = true // It may be there again.
	}
	switch {
	case w.files[event.Name] || isModuleFile(event.Name) || isGoFile(event.Name) && w.source[filepath.Dir(event.Name)]:
		return true
	case !created && !gone: // Windows reports a write to a directory for every file in it.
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
	hasSource := w.addSource(event.Name, true)
	for range 3 {
		if len(w.fresh) == 0 {
			return hasSource
		}
		w.watchFresh()
		hasSource = w.addSource(event.Name, true) || hasSource
	}
	return true
}

func (w *Watcher) logOnce(key, format string, args ...any) {
	if !w.logged[key] {
		w.logged[key] = true
		w.logf(format, args...)
	}
}
