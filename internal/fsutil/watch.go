// Package fsutil provides filesystem utilities for the trpcgo watcher.
package fsutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

// DebounceInterval is the time to wait after a file change before
// triggering regeneration. Shared by both the runtime watcher and CLI.
const DebounceInterval = 300 * time.Millisecond

// IsGoWriteOrCreate reports whether an fsnotify event should trigger
// regeneration of generated TypeScript or Zod files.
func IsGoWriteOrCreate(event fsnotify.Event) bool {
	return filepath.Ext(event.Name) == ".go" && event.Op&(fsnotify.Write|fsnotify.Create) != 0
}

// skipDirs are directory names that should never be watched.
var skipDirs = map[string]bool{
	".git":         true,
	".claude":      true,
	".turbo":       true,
	".next":        true,
	".cache":       true,
	"vendor":       true,
	"node_modules": true,
	"testdata":     true,
	"dist":         true,
	"build":        true,
	"coverage":     true,
}

// WatchRecursive adds root and all its subdirectories to watcher,
// skipping directories in skipDirs. It does not start an event loop.
func WatchRecursive(watcher *fsnotify.Watcher, root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // best-effort: skip unreadable dirs
		}
		if !d.IsDir() {
			return nil
		}
		if shouldSkipDir(d.Name()) {
			return filepath.SkipDir
		}
		return watcher.Add(path)
	})
}

// HandleDirEventWith watches a directory that event created, with watchFn.
// fsnotify itself drops the watch of one that is removed.
func HandleDirEventWith(watcher *fsnotify.Watcher, event fsnotify.Event, watchFn func(*fsnotify.Watcher, string) error) {
	if event.Op&fsnotify.Create != 0 && isDir(event.Name) {
		_ = watchFn(watcher, event.Name)
	}
}

func shouldSkipDir(name string) bool {
	return skipDirs[name]
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	return fi.IsDir()
}
