package fsutil

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

const (
	maxTempFileAttempts = 100
	// maxSymlinkFollows bounds how many symlinks resolveDestination follows,
	// matching the Linux MAXSYMLINKS limit: a chain of exactly 40 links is
	// accepted, the 41st fails.
	maxSymlinkFollows = 40
	// maxTempBaseLen caps how much of the destination basename is embedded in
	// the temporary filename, so the temp name stays under common 255-byte
	// component limits even for very long destination names.
	maxTempBaseLen = 64
)

type atomicTemp interface {
	io.Writer
	io.Closer
	Sync() error
}

type atomicWriteOps struct {
	replace       func(string, string) error
	syncDirectory func(string) error
}

// AtomicWriteFile writes a regular file by creating and syncing a temporary
// file in the destination directory, then replacing the destination with a
// single rename. Readers never observe a partially written file: the content
// is complete and flushed to disk before the destination is touched.
//
// On Unix the rename is atomic, so readers see either the old file or the new
// one. On Windows Go documents os.Rename as non-atomic; content is still never
// partial, but a concurrent reader may briefly find the destination missing.
//
// Destination handling mirrors [os.WriteFile]: a new file is created with perm
// (subject to the process umask), an existing regular file keeps its
// permission bits, and symlinks are followed so the link stays in place and its
// final target is replaced (a dangling link's target is created). Directories
// and other non-regular destinations are rejected.
//
// If write returns an error, the destination is left unchanged. The writer
// passed to write is buffered and is only valid during the call; the callback
// must not retain or close it.
//
// Because the destination is replaced rather than rewritten in place, it gets a
// new inode: hard links to the old file are not updated, and only permission
// bits (not ownership, ACLs, or extended attributes) carry over. A crash
// between creating and renaming the temporary file can leave a stray
// ".<name>.tmp-<random>" entry in the destination directory, where <name> is
// the destination basename truncated to 64 bytes.
func AtomicWriteFile(path string, perm fs.FileMode, write func(io.Writer) error) error {
	return atomicWriteFile(path, perm, write, atomicWriteOps{
		replace:       os.Rename,
		syncDirectory: syncDirectory,
	})
}

// isDirSyncUnsupported reports whether a directory Sync failed only because the
// filesystem cannot fsync directories (EINVAL or ENOTSUP, as seen on some FUSE,
// 9p, and network mounts). The rename has already completed by then, so such
// failures are tolerated rather than reported as a failed write.
func isDirSyncUnsupported(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported)
}

func atomicWriteFile(path string, perm fs.FileMode, write func(io.Writer) error, ops atomicWriteOps) error {
	file, err := prepareFile(path, perm, write)
	if err != nil {
		return err
	}
	if err := file.replace(ops); err != nil {
		return errors.Join(err, file.discard())
	}
	return file.syncDirectory(ops)
}

// File is a file that [ReplaceFiles] writes. One without data is removed.
type File struct {
	Path string
	Data []byte
}

// IsCurrent reports whether the file on disk is as f says already.
func (f File) IsCurrent() bool {
	if len(f.Data) == 0 {
		_, err := os.Lstat(f.Path)
		return errors.Is(err, fs.ErrNotExist)
	}
	// Reading a pipe would wait for a writer.
	if info, err := os.Stat(f.Path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(f.Path)
	return err == nil && bytes.Equal(data, f.Data)
}

// CheckPaths returns an error if two files have one path, whatever links lead
// there.
func CheckPaths(files []File) error {
	paths := make(map[string]string)
	for _, f := range files {
		path, err := AbsPath(f.Path)
		if err != nil {
			return err
		}
		if d, err := resolveDestination(path, 0); err == nil {
			path = d.path
		}
		if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			path = filepath.Join(dir, filepath.Base(path))
		}
		if other, taken := paths[path]; taken {
			return fmt.Errorf("%q and %q are the path of two files", other, f.Path)
		}
		paths[path] = f.Path
	}
	return nil
}

// ReplaceFiles writes files as [AtomicWriteFile] does, so that all of them
// change or none: what each needs is on disk before the first is replaced, and
// a failure after that puts back those replaced before it. Another process that
// writes the same files at the same time can still mix its own with these.
func ReplaceFiles(files []File) error {
	return replaceFiles(files, atomicWriteOps{replace: os.Rename, syncDirectory: syncDirectory})
}

func replaceFiles(files []File, ops atomicWriteOps) (err error) {
	var prepared []*preparedFile
	var undo []func() error
	defer func() {
		if err != nil {
			for _, restore := range slices.Backward(undo) {
				err = errors.Join(err, restore())
			}
		}
		for _, file := range prepared {
			err = errors.Join(err, file.discard())
		}
	}()
	writeData := func(data []byte) func(io.Writer) error {
		return func(w io.Writer) error { _, err := w.Write(data); return err }
	}
	if err := CheckPaths(files); err != nil {
		return err
	}
	for _, f := range files {
		prepare := func() (*preparedFile, error) { return prepareFile(f.Path, 0o644, writeData(f.Data)) }
		if len(f.Data) == 0 {
			prepare = func() (*preparedFile, error) { return prepareRemoval(f.Path) }
		}
		file, err := prepare()
		if err != nil {
			return err
		}
		if file == nil {
			continue
		}
		prepared = append(prepared, file)
	}
	// Nothing can fail once the last file is replaced, so it needs no copy.
	previous := make([][]byte, len(prepared))
	for i, file := range prepared[:max(0, len(prepared)-1)] {
		if file.exists && !file.removed {
			if previous[i], err = os.ReadFile(file.path); err != nil {
				return fmt.Errorf("reading %q to put it back after a failure: %w", file.path, err)
			}
		}
	}
	for i, file := range prepared {
		if err := file.replace(ops); err != nil {
			return err
		}
		undo = append(undo, func() error {
			switch {
			case file.removed:
				return ops.replace(file.temp, file.path)
			case !file.exists:
				return os.Remove(file.path)
			}
			return AtomicWriteFile(file.path, file.perm, writeData(previous[i]))
		})
	}
	undo = nil
	for _, file := range prepared {
		err = errors.Join(err, file.discard(), file.syncDirectory(ops))
	}
	return err
}

// preparedFile is a complete temporary file beside the destination it is to
// replace.
type preparedFile struct {
	destination
	temp    string // empty once it has replaced the destination
	removed bool   // whether temp is the name to move the destination to
}

// prepareRemoval returns the removal of the file or the symlink at path, or nil
// if there is none.
func prepareRemoval(path string) (*preparedFile, error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	// A link goes itself, if it leads to a file or nowhere.
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("inspecting %q: %w", path, err)
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%q is to be removed and is not a regular file", path)
	}
	if path, err = cleanPath(path); err != nil {
		return nil, err
	}
	temp := filepath.Join(filepath.Dir(path), tempFilePrefix(filepath.Base(path))+rand.Text())
	return &preparedFile{destination: destination{path: path, exists: true}, temp: temp, removed: true}, nil
}

func prepareFile(path string, perm fs.FileMode, write func(io.Writer) error) (_ *preparedFile, err error) {
	if write == nil {
		return nil, errors.New("atomic write: nil write callback")
	}

	dest, err := resolveDestination(path, perm)
	if err != nil {
		return nil, err
	}
	temp, err := createAtomicTempFile(filepath.Dir(dest.path), filepath.Base(dest.path), dest.perm)
	if err != nil {
		return nil, fmt.Errorf("creating temporary file for %q: %w", dest.path, err)
	}
	file := &preparedFile{destination: dest, temp: temp.Name()}
	complete := false
	defer func() {
		if !complete { // also when write panics
			err = errors.Join(err, file.discard())
		}
	}()

	// OpenFile applies the process umask, which is what we want for a new
	// destination. When replacing an existing file, restore its exact bits.
	if dest.exists {
		if chmodErr := temp.Chmod(dest.perm); chmodErr != nil {
			return nil, errors.Join(
				fmt.Errorf("setting permissions on temporary file for %q: %w", dest.path, chmodErr),
				closeAtomicTemp(temp, dest.path),
			)
		}
	}
	if err := writeAtomicTemp(temp, dest.path, write); err != nil {
		return nil, err
	}
	complete = true
	return file, nil
}

func (f *preparedFile) replace(ops atomicWriteOps) error {
	if f.removed {
		if err := ops.replace(f.path, f.temp); err != nil {
			return fmt.Errorf("removing %q: %w", f.path, err)
		}
		return nil
	}
	if err := ops.replace(f.temp, f.path); err != nil {
		return fmt.Errorf("replacing %q: %w", f.path, err)
	}
	f.temp = ""
	return nil
}

// discard removes the temporary file unless it has replaced the destination.
func (f *preparedFile) discard() error {
	if f.temp == "" {
		return nil
	}
	if err := os.Remove(f.temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing temporary file %q: %w", f.temp, err)
	}
	return nil
}

func (f *preparedFile) syncDirectory(ops atomicWriteOps) error {
	if err := ops.syncDirectory(filepath.Dir(f.path)); err != nil {
		// The rename already happened; report that the durability step failed
		// rather than implying the file was not written.
		return fmt.Errorf("replaced %q but syncing its directory failed: %w", f.path, err)
	}
	return nil
}

// destination describes where an atomic write lands after following symlinks.
type destination struct {
	path   string      // final path to replace; never a symlink
	perm   fs.FileMode // permission bits for the new file
	exists bool        // whether path is an existing regular file
}

// resolveDestination follows symlinks from path to the regular file (or
// not-yet-existing file) an atomic write should replace.
func resolveDestination(path string, fallback fs.FileMode) (destination, error) {
	current, err := cleanPath(path)
	if err != nil {
		return destination{}, fmt.Errorf("resolving destination %q: %w", path, err)
	}
	followed := 0
	for {
		info, err := os.Lstat(current)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return destination{path: current, perm: fallback.Perm()}, nil
		case err != nil:
			return destination{}, fmt.Errorf("inspecting destination %q: %w", current, err)
		case info.Mode()&fs.ModeSymlink != 0:
			if followed == maxSymlinkFollows {
				return destination{}, fmt.Errorf("resolving destination %q: too many levels of symbolic links", path)
			}
			followed++
			target, err := os.Readlink(current)
			if err != nil {
				return destination{}, fmt.Errorf("reading symlink %q: %w", current, err)
			}
			if current, err = linkTarget(current, target); err != nil {
				return destination{}, fmt.Errorf("resolving destination %q: %w", path, err)
			}
		case info.Mode().IsRegular():
			return destination{path: current, perm: info.Mode().Perm(), exists: true}, nil
		default:
			return destination{}, fmt.Errorf("atomic write destination %q is not a regular file", current)
		}
	}
}

// linkTarget returns the path that the symlink at path leads to with target.
func linkTarget(path, target string) (string, error) {
	if !filepath.IsAbs(target) {
		target = filepath.Dir(path) + string(filepath.Separator) + target
	}
	return cleanPath(target)
}

// AbsPath is [filepath.Abs], but keeps the meaning of a path such as
// link/../file. If the link is not there, it returns the path with its ".." and
// an error.
func AbsPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		dir, err := os.Getwd()
		if err != nil {
			return path, err
		}
		path = dir + string(filepath.Separator) + path
	}
	cleaned, err := cleanPath(path)
	if err != nil {
		return path, err
	}
	return cleaned, nil
}

// cleanPath is [filepath.Clean], but keeps the meaning of a path such as
// link/../file, which is beside the directory that the link leads to.
func cleanPath(path string) (string, error) {
	dir, base := filepath.Split(path)
	if base == "" { // A directory, which no file is.
		return path, nil
	}
	if !strings.Contains(dir, "..") && base != ".." {
		return filepath.Clean(path), nil
	}
	read, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) && base != ".." {
		// The directories at the end are still to be made.
		parent, err := cleanPath(strings.TrimRight(dir, string(filepath.Separator)))
		return filepath.Join(parent, base), err
	}
	if err != nil {
		return "", err
	}
	lexical := filepath.Clean(path)
	if cleaned, err := os.Stat(filepath.Dir(lexical)); base != ".." && err == nil && os.SameFile(read, cleaned) {
		return lexical, nil
	}
	dir, err = filepath.EvalSymlinks(dir)
	return filepath.Join(dir, base), err
}

// createAtomicTempFile creates a uniquely named temporary file next to the
// destination. It deliberately uses O_EXCL with the caller's perm instead of
// os.CreateTemp so a brand-new destination honors the process umask exactly
// like os.WriteFile would.
func createAtomicTempFile(dir, base string, perm fs.FileMode) (*os.File, error) {
	prefix := tempFilePrefix(base)
	for range maxTempFileAttempts {
		name := filepath.Join(dir, prefix+rand.Text())
		file, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return file, err
	}
	return nil, fmt.Errorf("could not create a unique temporary file after %d attempts", maxTempFileAttempts)
}

// tempFilePrefix returns the temporary filename prefix for a destination
// basename. The basename is kept so a stray temp file left by a crash is
// recognizable, but truncated on a rune boundary so the full temp name fits
// the 255-byte component limit of common filesystems.
func tempFilePrefix(base string) string {
	if len(base) > maxTempBaseLen {
		cut := maxTempBaseLen
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		base = base[:cut]
	}
	return "." + base + ".tmp-"
}

// writeAtomicTemp runs write against a buffered view of file, then flushes,
// syncs, and closes it. On any failure the file is closed and the joined error
// is returned; the caller removes the temporary file.
func writeAtomicTemp(file atomicTemp, path string, write func(io.Writer) error) error {
	// Every return path below closes the file explicitly. If write panics,
	// nothing does, so close here before the panic unwinds past the caller's
	// temp-file removal (Windows cannot remove an open file).
	finished := false
	defer func() {
		if !finished {
			_ = file.Close()
		}
	}()

	buffered := bufio.NewWriter(file)
	err := write(buffered)
	finished = true
	if err != nil {
		return errors.Join(
			fmt.Errorf("writing temporary file for %q: %w", path, err),
			closeAtomicTemp(file, path),
		)
	}
	if err := buffered.Flush(); err != nil {
		return errors.Join(
			fmt.Errorf("writing temporary file for %q: %w", path, err),
			closeAtomicTemp(file, path),
		)
	}
	if err := file.Sync(); err != nil {
		return errors.Join(
			fmt.Errorf("syncing temporary file for %q: %w", path, err),
			closeAtomicTemp(file, path),
		)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("closing temporary file for %q: %w", path, err)
	}
	return nil
}

func closeAtomicTemp(file io.Closer, path string) error {
	if err := file.Close(); err != nil {
		return fmt.Errorf("closing temporary file for %q: %w", path, err)
	}
	return nil
}
