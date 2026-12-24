package fsutil

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/befabri/trpcgo/internal/modtest"
)

func TestReplaceFiles(t *testing.T) {
	dir := t.TempDir()
	kept, target, link, created, stale := filepath.Join(dir, "kept.ts"), filepath.Join(dir, "target.ts"), filepath.Join(dir, "link.ts"), filepath.Join(dir, "created.ts"), filepath.Join(dir, "stale.ts")
	modtest.WriteFiles(t, dir, map[string]string{"kept.ts": "old", "target.ts": "old", "stale.ts": "old"})
	if err := os.Chmod(kept, 0o666); err != nil { // of which the umask would take a part
		t.Fatal(err)
	}
	mode := fileMode(t, kept)
	if err := os.Symlink("target.ts", link); err != nil {
		t.Skip(err)
	}
	files := []File{{kept, []byte("new")}, {link, []byte("new")}, {created, []byte("new")}, {stale, nil}, {filepath.Join(dir, "none.ts"), nil}}
	for _, file := range files[:4] {
		if file.isCurrent() {
			t.Errorf("%s is current before it is written", file.Path)
		}
	}
	if _, err := ReplaceFiles(files, false); err != nil {
		t.Fatal(err)
	}
	if got, want := readFiles(t, kept, target, created, stale), []string{"new", "new", "new", "missing"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
	if got := fileMode(t, kept); got != mode {
		t.Errorf("permissions = %o, want %o", got, mode)
	}
	requireSymlink(t, link)
	requireNoAtomicTemps(t, kept)
	for _, file := range files {
		if !file.isCurrent() {
			t.Errorf("%s is not current after it was written", file.Path)
		}
	}
}

// What follows a file takes a new one for a change, whatever it holds.
func TestReplaceFilesKeepsWhatIsCurrent(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	files := []File{{at("same.ts"), []byte("same")}, {at("old.ts"), []byte("new")}, {at("created.ts"), []byte("new")}, {at("stale.ts"), nil}, {at("none.ts"), nil}}
	for _, tc := range []struct {
		keepCurrent bool
		changed     []string
	}{
		{true, []string{"old.ts", "created.ts", "stale.ts"}},
		{false, []string{"same.ts", "old.ts", "created.ts", "stale.ts"}},
	} {
		modtest.WriteFiles(t, dir, map[string]string{"same.ts": "same", "old.ts": "old", "stale.ts": "old"})
		if err := os.RemoveAll(at("created.ts")); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(at("same.ts"))
		if err != nil {
			t.Fatal(err)
		}
		changed, err := ReplaceFiles(files, tc.keepCurrent)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, file := range changed {
			names = append(names, filepath.Base(file.Path))
		}
		if !slices.Equal(names, tc.changed) {
			t.Errorf("keeping current files = %t: changed %q, want %q", tc.keepCurrent, names, tc.changed)
		}
		if got, want := readFiles(t, at("same.ts"), at("old.ts"), at("created.ts"), at("stale.ts")), []string{"same", "new", "new", "missing"}; !slices.Equal(got, want) {
			t.Errorf("files = %q, want %q", got, want)
		}
		after, err := os.Stat(at("same.ts"))
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(before, after) != tc.keepCurrent {
			t.Errorf("keeping current files = %t: same.ts is the file it was = %t", tc.keepCurrent, !tc.keepCurrent)
		}
	}
	// Nothing is left to do then, and nothing is reported.
	if changed, err := ReplaceFiles(files, true); err != nil || len(changed) > 0 {
		t.Errorf("changed %v, %v, want no file", changed, err)
	}
}

func TestReplaceFilesCreatesAFileAsWriteFileDoes(t *testing.T) {
	dir := t.TempDir()
	path, reference := filepath.Join(dir, "generated.ts"), filepath.Join(dir, "reference.ts")
	if _, err := ReplaceFiles([]File{{path, []byte("generated")}}, false); err != nil {
		t.Fatal(err)
	}
	if got := readFiles(t, path); got[0] != "generated" {
		t.Errorf("content = %q, want %q", got[0], "generated")
	}
	// A comparison keeps its meaning under any umask and on Windows.
	if err := os.WriteFile(reference, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := fileMode(t, path), fileMode(t, reference); got != want {
		t.Errorf("permissions = %o, want %o", got, want)
	}
	requireNoAtomicTemps(t, path)
}

// Files of two passes side by side would type-check an app against rules it
// does not validate with.
func TestReplaceFilesChangesAllOrNone(t *testing.T) {
	failure := errors.New("disk is full")
	mkdir := func(t *testing.T, path string) {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(t *testing.T, path string) {
		modtest.WriteFiles(t, filepath.Dir(path), map[string]string{filepath.Base(path): "old"})
	}
	for _, tc := range []struct {
		name  string
		last  func(t *testing.T, path string) // makes what is at the last path
		stale bool                            // whether the last file is to be removed
		fail  func(ops *atomicWriteOps)
		want  string // the error
	}{
		{name: "destination is a directory", last: mkdir, want: "not a regular file"},
		{name: "removal of a directory", last: mkdir, stale: true, want: "not a regular file"},
		{name: "missing directory", last: func(t *testing.T, path string) {
			if err := os.Remove(filepath.Dir(path)); err != nil {
				t.Fatal(err)
			}
		}, want: "creating temporary file"},
		{name: "rename", last: write, fail: func(ops *atomicWriteOps) {
			ops.replace = func(from, to string) error {
				if filepath.Base(to) == "last.ts" {
					return failure
				}
				return os.Rename(from, to)
			}
		}, want: "disk is full"},
		{name: "removal", last: write, stale: true, fail: func(ops *atomicWriteOps) {
			ops.replace = func(from, to string) error {
				if filepath.Base(from) == "last.ts" {
					return failure
				}
				return os.Rename(from, to)
			}
		}, want: "disk is full"},
		{name: "copy of a previous file", last: write, fail: func(ops *atomicWriteOps) {
			made := 0
			ops.createTemp = func(dir, base string, perm fs.FileMode) (atomicTemp, error) {
				if made++; made > 3 { // The new files are complete.
					return nil, failure
				}
				return createAtomicTempFile(dir, base, perm)
			}
		}, want: "disk is full"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, last := t.TempDir(), File{Path: filepath.Join(t.TempDir(), "last.ts"), Data: []byte("new")}
			first, created, stale := filepath.Join(dir, "first.ts"), filepath.Join(dir, "created.ts"), filepath.Join(dir, "stale.ts")
			modtest.WriteFiles(t, dir, map[string]string{"first.ts": "old", "stale.ts": "old"})
			if err := os.Chmod(first, 0o666); err != nil { // of which the umask would take a part
				t.Fatal(err)
			}
			mode := fileMode(t, first)
			if tc.last != nil {
				tc.last(t, last.Path)
			}
			before, _ := os.ReadFile(last.Path)
			if tc.stale {
				last.Data = nil
			}
			ops := systemOps
			if tc.fail != nil {
				tc.fail(&ops)
			}
			_, err := replaceFiles([]File{{first, []byte("new")}, {created, []byte("new")}, {stale, nil}, last}, false, ops)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one with %q", err, tc.want)
			}
			if got, want := readFiles(t, first, created, stale), []string{"old", "missing", "old"}; !slices.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
			if after, _ := os.ReadFile(last.Path); !bytes.Equal(after, before) {
				t.Errorf("the last file holds %q, want %q", after, before)
			}
			if got := fileMode(t, first); got != mode {
				t.Errorf("permissions = %o, want %o", got, mode)
			}
			for _, path := range []string{first, last.Path} {
				if left, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); err != nil || len(left) > 0 {
					t.Errorf("temporary files are left: %v, %v", left, err)
				}
			}
		})
	}
}

// The only copy of a file must not go with the temporary files.
func TestReplaceFilesKeepsWhatItCannotPutBack(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	modtest.WriteFiles(t, dir, map[string]string{"first.ts": "old first", "stale.ts": "old stale", "last.ts": "old last"})
	failure, failed := errors.New("disk is gone"), false
	ops := systemOps
	ops.replace = func(from, to string) error {
		if failed = failed || filepath.Base(to) == "last.ts"; failed {
			return failure
		}
		return os.Rename(from, to)
	}
	_, err := replaceFiles([]File{{at("first.ts"), []byte("new")}, {at("created.ts"), []byte("new")}, {at("stale.ts"), nil}, {at("last.ts"), []byte("new")}}, false, ops)
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v, want one about the disk", err)
	}
	for _, name := range []string{"first.ts", "stale.ts"} {
		saved := regexp.MustCompile(regexp.QuoteMeta(strconv.Quote(at(name))) + ` could not be put back and is now (".*?"): `).FindStringSubmatch(err.Error())
		if saved == nil {
			t.Errorf("the error does not say where %s is: %v", name, err)
			continue
		}
		path, err := strconv.Unquote(saved[1])
		if err != nil {
			t.Fatal(err)
		}
		if got, want := readFiles(t, path), []string{"old " + strings.TrimSuffix(name, ".ts")}; !slices.Equal(got, want) {
			t.Errorf("%s holds %q, want %q", path, got, want)
		}
	}
	if got, want := readFiles(t, at("created.ts"), at("last.ts")), []string{"missing", "old last"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
	if left, err := filepath.Glob(at(".*")); err != nil || len(left) != 2 {
		t.Errorf("left %v, %v, want the two files that could not be put back", left, err)
	}
}

// What a failure could not put back is not replaced.
func TestReplaceFilesKeepsWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	first, last := filepath.Join(dir, "first.ts"), filepath.Join(dir, "last.ts")
	modtest.WriteFiles(t, dir, map[string]string{"first.ts": "old", "last.ts": "old"})
	for _, path := range []string{first, last} {
		if err := os.Chmod(path, 0o200); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.ReadFile(first); err == nil {
		t.Skip("this user reads every file")
	}
	if _, err := ReplaceFiles([]File{{first, []byte("new")}, {last, []byte("new")}}, false); err == nil {
		t.Error("no error")
	}
	if _, err := ReplaceFiles([]File{{last, []byte("new")}}, false); err != nil {
		t.Errorf("a file alone: %v", err)
	}
	for _, path := range []string{first, last} {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := readFiles(t, first, last), []string{"old", "new"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
	requireNoAtomicTemps(t, first)
}

// failingTemp is a temporary file on a disk that fails.
type failingTemp struct {
	atomicTemp
	writeErr, syncErr, closeErr error
	closed                      *bool
}

func (f failingTemp) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.atomicTemp.Write(p)
}

func (f failingTemp) Sync() error { return cmp.Or(f.syncErr, f.atomicTemp.Sync()) }

func (f failingTemp) Close() error {
	*f.closed = true
	return errors.Join(f.closeErr, f.atomicTemp.Close())
}

func TestReplaceFilesReportsAFailedWrite(t *testing.T) {
	writeErr, syncErr, closeErr := errors.New("write failed"), errors.New("sync failed"), errors.New("close failed")
	for _, tc := range []struct {
		name string
		temp failingTemp
		want []error
	}{
		{"write", failingTemp{writeErr: writeErr, syncErr: syncErr}, []error{writeErr}},
		{"write and close", failingTemp{writeErr: writeErr, closeErr: closeErr}, []error{writeErr, closeErr}},
		{"sync and close", failingTemp{syncErr: syncErr, closeErr: closeErr}, []error{syncErr, closeErr}},
		{"close", failingTemp{closeErr: closeErr}, []error{closeErr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			existing, created := filepath.Join(dir, "existing.ts"), filepath.Join(dir, "created.ts")
			modtest.WriteFiles(t, dir, map[string]string{"existing.ts": "old"})
			closed := new(bool)
			ops := systemOps
			ops.createTemp = func(dir, base string, perm fs.FileMode) (atomicTemp, error) {
				temp, err := createAtomicTempFile(dir, base, perm)
				tc.temp.atomicTemp, tc.temp.closed = temp, closed
				return tc.temp, err
			}
			for _, path := range []string{existing, created} {
				*closed = false
				_, err := replaceFiles([]File{{path, []byte("new")}}, false, ops)
				for _, want := range tc.want {
					if !errors.Is(err, want) {
						t.Errorf("error = %v, want one that has %q", err, want)
					}
				}
				if tc.temp.writeErr != nil && errors.Is(err, syncErr) {
					t.Errorf("error = %v although nothing was written to sync", err)
				}
				if !*closed {
					t.Error("the temporary file is still open")
				}
				requireNoAtomicTemps(t, path)
			}
			if got, want := readFiles(t, existing, created), []string{"old", "missing"}; !slices.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
		})
	}
}

// The error must not read as if nothing was written.
func TestReplaceFilesReportsADirectoryItCannotSync(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"existing.ts": "old"})
	syncErr := errors.New("directory sync failed")
	ops := systemOps
	ops.syncDirectory = func(string) error { return syncErr }
	for _, name := range []string{"existing.ts", "created.ts"} {
		path := filepath.Join(dir, name)
		_, err := replaceFiles([]File{{path, []byte("new")}}, false, ops)
		if !errors.Is(err, syncErr) || !strings.Contains(err.Error(), "replaced") {
			t.Errorf("error = %v, want %v for a replaced file", err, syncErr)
		}
		if got := readFiles(t, path); got[0] != "new" {
			t.Errorf("content = %q, want the completed replacement", got[0])
		}
		requireNoAtomicTemps(t, path)
	}
}

func TestReplaceFilesReadersNeverSeePartialContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generated.ts")
	// Large enough that a non-atomic write would be observable mid-way.
	a := bytes.Repeat([]byte("a"), 1<<20)
	b := bytes.Repeat([]byte("b"), 1<<20)
	if err := os.WriteFile(path, a, 0o600); err != nil {
		t.Fatal(err)
	}

	const rounds = 50
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bad atomic.Int32
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			content, err := os.ReadFile(path)
			if err != nil {
				// The rename window can race a reader on some platforms; only
				// content is under test here.
				continue
			}
			if !bytes.Equal(content, a) && !bytes.Equal(content, b) {
				bad.Add(1)
			}
		}
	})

	for i := range rounds {
		payload := a
		if i%2 == 0 {
			payload = b
		}
		if _, err := ReplaceFiles([]File{{path, payload}}, false); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()

	if n := bad.Load(); n != 0 {
		t.Fatalf("reader observed %d partially written file(s)", n)
	}
	requireNoAtomicTemps(t, path)
}

func TestReplaceFilesConcurrentWritersSamePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generated.ts")
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			if _, err := ReplaceFiles([]File{{path, fmt.Appendf(nil, "writer-%02d", i)}}, false); err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if got := readFiles(t, path); !strings.HasPrefix(got[0], "writer-") || len(got[0]) != len("writer-00") {
		t.Errorf("content = %q, want one complete writer's output", got[0])
	}
	requireNoAtomicTemps(t, path)
}

func TestReplaceFilesTakesAPathOnce(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"out.ts": "old"})
	out, link := filepath.Join(dir, "out.ts"), filepath.Join(dir, "link.ts")
	view := filepath.Join(t.TempDir(), "view")
	if err := errors.Join(os.Symlink("out.ts", link), os.Symlink(dir, view)); err != nil {
		t.Skip(err)
	}
	for _, files := range [][]File{
		{{out, []byte("types")}, {filepath.Join(view, "out.ts"), nil}},
		{{out, []byte("types")}, {out, nil}},
		{{out, []byte("types")}, {link, []byte("schemas")}},
	} {
		if _, err := ReplaceFiles(files, false); err == nil || !strings.Contains(err.Error(), "two files") {
			t.Errorf("error = %v, want one about two files", err)
		}
		if got := readFiles(t, out); got[0] != "old" {
			t.Errorf("content = %q, want the old one", got[0])
		}
	}
	t.Chdir(view)
	if _, err := ReplaceFiles([]File{{"out.ts", []byte("types")}, {filepath.Join(view, "out.ts"), nil}}, false); err == nil || !strings.Contains(err.Error(), "two files") {
		t.Errorf("error = %v, want one about a relative path", err)
	}
	if got := readFiles(t, out); got[0] != "old" {
		t.Errorf("content = %q, want the old one", got[0])
	}
}

// TypeScript and the go command refuse such names as well, on every system.
func TestReplaceFilesRefusesNamesThatDifferOnlyInCase(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"gen/api.ts": "old", "Gen/x": ""})
	at := func(name string) string { return filepath.Join(dir, filepath.FromSlash(name)) }
	for _, other := range []string{"gen/API.ts", "Gen/api.ts"} {
		_, err := ReplaceFiles([]File{{at("gen/api.ts"), []byte("types")}, {at(other), []byte("schemas")}}, false)
		if want := fmt.Sprintf("%q and %q are the path of two files, as some disks ignore case", at("gen/api.ts"), at(other)); err == nil || err.Error() != want {
			t.Errorf("error = %v, want %s", err, want)
		}
	}
	if got := readFiles(t, at("gen/api.ts")); got[0] != "old" {
		t.Errorf("content = %q, want the old one", got[0])
	}
}

func TestReplaceFilesFollowsLinks(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, filepath.FromSlash(name)) }
	modtest.WriteFiles(t, dir, map[string]string{"target.ts": "old", "gen/x": ""})
	for _, link := range []struct{ name, target string }{
		// A relative target starts in the directory of its link.
		{"middle.ts", "target.ts"}, {"generated.ts", at("middle.ts")}, {"dangling.ts", at("gen/created.ts")},
	} {
		if err := os.Symlink(link.target, at(link.name)); err != nil {
			t.Skip(err)
		}
	}
	if _, err := ReplaceFiles([]File{{at("generated.ts"), []byte("new")}, {at("dangling.ts"), []byte("created")}}, false); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"middle.ts", "generated.ts", "dangling.ts"} {
		requireSymlink(t, at(link))
	}
	if got, want := readFiles(t, at("target.ts"), at("gen/created.ts")), []string{"new", "created"}; !slices.Equal(got, want) {
		t.Errorf("the targets hold %q, want %q", got, want)
	}
	requireNoAtomicTemps(t, at("target.ts"))
	requireNoAtomicTemps(t, at("gen/created.ts"))
}

// Linux follows 40 links and fails with ELOOP at the next.
func TestReplaceFilesFollowsAsManyLinksAsLinux(t *testing.T) {
	for _, tc := range []struct {
		links int
		want  string // the content of the target
		err   string
	}{
		{maxSymlinkFollows, "new", ""},
		{maxSymlinkFollows + 1, "old", "too many levels of symbolic links"},
	} {
		t.Run(fmt.Sprint(tc.links), func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "target.ts")
			modtest.WriteFiles(t, dir, map[string]string{"target.ts": "old"})
			next := target
			for i := range tc.links {
				link := filepath.Join(dir, fmt.Sprintf("link%02d.ts", i))
				if err := os.Symlink(next, link); err != nil {
					t.Skip(err)
				}
				next = link
			}
			_, err := ReplaceFiles([]File{{next, []byte("new")}}, false)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("error = %v, want %q", err, tc.err)
			}
			if got := readFiles(t, target); got[0] != tc.want {
				t.Errorf("the target holds %q, want %q", got[0], tc.want)
			}
		})
	}
}

func TestReplaceFilesRefusesALoopOfLinks(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.ts"), filepath.Join(dir, "b.ts")
	if err := errors.Join(os.Symlink(b, a), os.Symlink(a, b)); err != nil {
		t.Skip(err)
	}
	if _, err := ReplaceFiles([]File{{a, []byte("new")}}, false); err == nil || !strings.Contains(err.Error(), "too many levels of symbolic links") {
		t.Errorf("error = %v, want one about the links", err)
	}
}

// Without the symlinks in it, middle/../out.ts is a file elsewhere.
func TestReplaceFilesThroughALinkedDirectory(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"real/deep/x": "", "real/out.ts": "old", "out.ts": "of another program"})
	for name, target := range map[string]string{
		"middle": filepath.Join("real", "deep"), "link.ts": "middle/../out.ts",
		"real/link.ts": "linked.ts", "lost.ts": "gone/../out.ts",
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skip(err)
		}
	}
	if _, err := ReplaceFiles([]File{{filepath.Join(dir, "link.ts"), []byte("new")}}, false); err != nil {
		t.Fatal(err)
	}
	middle := filepath.Join(dir, "middle") + string(filepath.Separator)
	if _, err := ReplaceFiles([]File{{middle + "../link.ts", []byte("new")}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := ReplaceFiles([]File{{filepath.Join(dir, "lost.ts"), []byte("new")}}, false); err == nil {
		t.Error("no error for a link through a directory that is not there")
	}
	got := readFiles(t, filepath.Join(dir, "real", "out.ts"), filepath.Join(dir, "real", "linked.ts"), filepath.Join(dir, "out.ts"), filepath.Join(dir, "linked.ts"))
	if want := []string{"new", "new", "of another program", "missing"}; !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

func TestReplaceFilesRefusesADirectory(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"keep": "old", "real/x": ""})
	link := filepath.Join(dir, "link")
	if err := os.Symlink("real", link); err != nil {
		t.Skip(err)
	}
	if _, err := ReplaceFiles([]File{{filepath.Join(dir, "keep") + string(filepath.Separator), []byte("new")}}, false); err == nil {
		t.Error("no error for a file with a separator at its end")
	}
	for _, file := range []File{{link, []byte("new")}, {link, nil}} {
		if _, err := ReplaceFiles([]File{file}, false); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("error = %v for a link to a directory", err)
		}
	}
	if got := readFiles(t, filepath.Join(dir, "keep")); got[0] != "old" {
		t.Errorf("content = %q, want the old one", got[0])
	}
	requireSymlink(t, link)
}

func TestReplaceFilesUnresolvableDestinations(t *testing.T) {
	dir := t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{"file": "x"})
	for name, path := range map[string]string{
		"parent is a regular file":       filepath.Join(dir, "file", "generated.ts"),
		"parent directory missing":       filepath.Join(dir, "missing", "generated.ts"),
		"symlink into missing directory": filepath.Join(dir, "link.ts"),
	} {
		t.Run(name, func(t *testing.T) {
			if filepath.Base(path) == "link.ts" {
				if err := os.Symlink(filepath.Join(dir, "missing", "target.ts"), path); err != nil {
					t.Skip(err)
				}
			}
			if _, err := ReplaceFiles([]File{{path, []byte("new")}}, false); err == nil {
				t.Error("no error")
			}
			if left, err := filepath.Glob(filepath.Join(dir, ".*")); err != nil || len(left) > 0 {
				t.Errorf("temporary files are left: %v, %v", left, err)
			}
		})
	}
}

// Common filesystems allow 255 bytes, which the temporary name must not exceed.
func TestReplaceFilesWithALongName(t *testing.T) {
	path := filepath.Join(t.TempDir(), strings.Repeat("n", 250))
	if _, err := ReplaceFiles([]File{{path, []byte("long")}}, false); err != nil {
		t.Fatal(err)
	}
	if got := readFiles(t, path); got[0] != "long" {
		t.Errorf("content = %q, want %q", got[0], "long")
	}
	requireNoAtomicTemps(t, path)
}

// Reading a pipe waits for a writer, and none may come.
func TestIsCurrentReadsNoPipe(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe.ts")
	if err := exec.Command("mkfifo", pipe).Run(); err != nil {
		t.Skip(err)
	}
	current := make(chan bool, 1)
	go func() { current <- File{pipe, []byte("new")}.isCurrent() }()
	select {
	case got := <-current:
		if got {
			t.Error("a pipe is current")
		}
	case <-time.After(10 * time.Second):
		t.Error("still reading the pipe")
	}
}

func TestTempFilePrefix(t *testing.T) {
	tests := []struct {
		name string
		base string
		want string
	}{
		{name: "short", base: "router.ts", want: ".router.ts.tmp-"},
		{name: "exact limit", base: strings.Repeat("a", maxTempBaseLen), want: "." + strings.Repeat("a", maxTempBaseLen) + ".tmp-"},
		{name: "truncated", base: strings.Repeat("a", maxTempBaseLen+10), want: "." + strings.Repeat("a", maxTempBaseLen) + ".tmp-"},
		{
			name: "truncates on rune boundary",
			// 63 ASCII bytes then a 3-byte rune: cutting at 64 would split it.
			base: strings.Repeat("a", maxTempBaseLen-1) + "\u65e5" + strings.Repeat("b", 10),
			want: "." + strings.Repeat("a", maxTempBaseLen-1) + ".tmp-",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tempFilePrefix(tt.base)
			if got != tt.want {
				t.Fatalf("tempFilePrefix(%q) = %q, want %q", tt.base, got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("tempFilePrefix(%q) = %q is not valid UTF-8", tt.base, got)
			}
		})
	}
}

func TestIsDirSyncUnsupported(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "einval", err: &fs.PathError{Op: "sync", Path: "dir", Err: syscall.EINVAL}, want: true},
		{name: "unsupported", err: fmt.Errorf("sync: %w", errors.ErrUnsupported), want: true},
		{name: "other", err: errors.New("disk on fire"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isDirSyncUnsupported(tt.err); got != tt.want {
				t.Fatalf("isDirSyncUnsupported(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// readFiles returns what the files hold, and "missing" for one that is not there.
func readFiles(t *testing.T, paths ...string) []string {
	t.Helper()
	var contents []string
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			data = []byte("missing")
		} else if err != nil {
			t.Fatal(err)
		}
		contents = append(contents, string(data))
	}
	return contents
}

func fileMode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func requireSymlink(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symlink (mode %v)", path, info.Mode())
	}
}

func requireNoAtomicTemps(t *testing.T, destination string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(destination))
	if err != nil {
		t.Fatal(err)
	}
	prefix := tempFilePrefix(filepath.Base(destination))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			t.Errorf("temporary file was not removed: %s", entry.Name())
		}
	}
}
