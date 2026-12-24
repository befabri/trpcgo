package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/modtest"
)

// On Windows a path without a drive is not absolute, also if it starts at the root.
func TestAbsPathWithoutADrive(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"real/x": ""})
	t.Chdir(dir)
	rooted := filepath.ToSlash(strings.TrimPrefix(dir, filepath.VolumeName(dir)))
	for path, want := range map[string]string{
		rooted + "/gen/client.ts":     filepath.Join(dir, "gen", "client.ts"),
		rooted + "/real/../client.ts": filepath.Join(dir, "client.ts"),
		rooted + "/gen/":              filepath.Join(dir, "gen") + string(filepath.Separator),
		"gen/client.ts":               filepath.Join(dir, "gen", "client.ts"),
		"gen/":                        filepath.Join(dir, "gen") + string(filepath.Separator),
	} {
		if got, err := AbsPath(path); err != nil || got != want {
			t.Errorf("AbsPath(%q) = %s, %v, want %s", path, got, err, want)
		}
	}
}

// A link leads to the working directory, and others to directories in it.
func TestAbsPathThroughLinks(t *testing.T) {
	dir, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	modtest.WriteFiles(t, dir, map[string]string{"real/deep/x": ""})
	if err := errors.Join(os.Symlink(dir, link), os.Symlink(filepath.Join("real", "deep"), filepath.Join(dir, "middle"))); err != nil {
		t.Skip(err)
	}
	t.Chdir(link)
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
