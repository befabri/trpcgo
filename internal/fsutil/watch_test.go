package fsutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestDebounceInterval(t *testing.T) {
	if DebounceInterval != 300*time.Millisecond {
		t.Fatalf("DebounceInterval = %s, want 300ms", DebounceInterval)
	}
}

func TestWatchRecursive(t *testing.T) {
	root := t.TempDir()

	// Create directory tree:
	//   root/
	//     a/
	//       b/
	//     .git/       (skipped)
	//     vendor/     (skipped)
	//     node_modules/ (skipped)
	//     .claude/    (skipped)
	//     c/
	skippedDirs := []string{".git", ".claude", ".turbo", ".next", ".cache", "vendor", "node_modules", "testdata", "dist", "build", "coverage"}
	dirs := []string{"a", "a/b", "c"}
	dirs = append(dirs, skippedDirs...)
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watcher.Close() }()

	if err := WatchRecursive(watcher, root); err != nil {
		t.Fatal(err)
	}

	watched := map[string]bool{}
	for _, p := range watcher.WatchList() {
		rel, _ := filepath.Rel(root, p)
		watched[rel] = true
	}

	// Should be watched.
	for _, want := range []string{".", "a", filepath.Join("a", "b"), "c"} {
		if !watched[want] {
			t.Errorf("expected %q to be watched, but it wasn't", want)
		}
	}

	// Should NOT be watched.
	for _, skip := range skippedDirs {
		if watched[skip] {
			t.Errorf("expected %q to be skipped, but it was watched", skip)
		}
	}
}

func TestIsGoWriteOrCreate(t *testing.T) {
	tests := []struct {
		name  string
		event fsnotify.Event
		want  bool
	}{
		{name: "go write", event: fsnotify.Event{Name: "router.go", Op: fsnotify.Write}, want: true},
		{name: "go create", event: fsnotify.Event{Name: filepath.Join("pkg", "router.go"), Op: fsnotify.Create}, want: true},
		{name: "go chmod", event: fsnotify.Event{Name: "router.go", Op: fsnotify.Chmod}, want: false},
		{name: "non-go write", event: fsnotify.Event{Name: "router.ts", Op: fsnotify.Write}, want: false},
		{name: "extension suffix only", event: fsnotify.Event{Name: "router.go.tmp", Op: fsnotify.Write}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsGoWriteOrCreate(tt.event); got != tt.want {
				t.Fatalf("IsGoWriteOrCreate(%v) = %v, want %v", tt.event, got, tt.want)
			}
		})
	}
}

func TestHandleDirEventWithRequiresCreateDirectory(t *testing.T) {
	root := t.TempDir()
	dirPath := filepath.Join(root, "pkg")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(root, "main.go")
	if err := os.WriteFile(filePath, []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}

	called := 0
	watchFn := func(*fsnotify.Watcher, string) error {
		called++
		return nil
	}
	HandleDirEventWith(nil, fsnotify.Event{Name: filePath, Op: fsnotify.Create}, watchFn)
	HandleDirEventWith(nil, fsnotify.Event{Name: dirPath, Op: fsnotify.Write}, watchFn)

	if called != 0 {
		t.Fatalf("watchFn called %d times, want 0 for file create and directory write", called)
	}
}

func TestIsDirMissingPath(t *testing.T) {
	if isDir(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("isDir returned true for a missing path")
	}
}

func TestWatchRecursiveIncludesEmptyDirs(t *testing.T) {
	// Regression: pre-existing directories with no .go files must be watched
	// so that creating the first .go file there fires a watcher event.
	root := t.TempDir()

	// A dir that exists but has no .go files.
	emptyDir := filepath.Join(root, "internal", "newpkg")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// An unrelated dir with a .go file.
	goDir := filepath.Join(root, "cmd")
	if err := os.MkdirAll(goDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goDir, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watcher.Close() }()

	if err := WatchRecursive(watcher, root); err != nil {
		t.Fatal(err)
	}

	watched := map[string]bool{}
	for _, p := range watcher.WatchList() {
		watched[p] = true
	}

	if !watched[emptyDir] {
		t.Errorf("pre-existing empty dir %q is not watched; first .go file creation would be missed", emptyDir)
	}
}
