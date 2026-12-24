package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/befabri/trpcgo/internal/modtest"
)

// A path relative to a working directory that a link leads to is that of a file
// named in full.
func TestPathsInALinkedWorkingDirectory(t *testing.T) {
	dir, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	modtest.WriteFiles(t, dir, map[string]string{"real/deep/x": "", "client.ts": "old"})
	if err := errors.Join(os.Symlink(dir, link), os.Symlink(filepath.Join("real", "deep"), filepath.Join(dir, "middle"))); err != nil {
		t.Skip(err)
	}
	t.Chdir(link)
	if err := CheckPaths([]File{{"client.ts", nil}, {filepath.Join(link, "client.ts"), nil}}); err == nil {
		t.Error("no error for one file named in two ways")
	}
	for path, want := range map[string]string{
		"client.ts":                filepath.Join(link, "client.ts"),
		"./real/../client.ts":      filepath.Join(link, "client.ts"),
		"middle/../client.ts":      filepath.Join(dir, "real", "client.ts"),
		filepath.Join(dir, "x.ts"): filepath.Join(dir, "x.ts"),
	} {
		got, err := AbsPath(path)
		if err != nil {
			t.Fatal(err)
		}
		if resolved, err := filepath.EvalSymlinks(filepath.Dir(want)); err == nil && got != want && got != filepath.Join(resolved, filepath.Base(want)) {
			t.Errorf("AbsPath(%q) = %s, want %s", path, got, want)
		}
	}
	// The directories at the end may be missing, and none before "..".
	real, err := filepath.EvalSymlinks(filepath.Join(dir, "real"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := AbsPath("middle/../new/deep/client.ts"); err != nil || got != filepath.Join(real, "new", "deep", "client.ts") {
		t.Errorf("AbsPath = %s, %v, want a file below %s", got, err, real)
	}
	for _, path := range []string{"gone/../client.ts", "gone/../new/client.ts", "middle/../gone/../client.ts"} {
		if got, err := AbsPath(path); err == nil {
			t.Errorf("AbsPath(%q) = %s, want an error", path, got)
		}
	}
}
