// Package fsutil replaces files, all of them or none, and reads paths as the
// system does.
package fsutil

import (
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

// atomicTemp is a temporary file as [os.File] has it.
type atomicTemp interface {
	io.WriteCloser
	Name() string
	Chmod(mode fs.FileMode) error
	Sync() error
}

// atomicWriteOps are the operations that a test makes fail.
type atomicWriteOps struct {
	createTemp    func(dir, base string, perm fs.FileMode) (atomicTemp, error)
	replace       func(from, to string) error
	syncDirectory func(dir string) error
}

var systemOps = atomicWriteOps{createTemp: createAtomicTempFile, replace: os.Rename, syncDirectory: syncDirectory}

// File is a file that [ReplaceFiles] writes. One without data is removed.
type File struct {
	Path string
	Data []byte
}

// isCurrent reports whether the file on disk is as f says already.
func (f File) isCurrent() bool {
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

// checkPaths returns an error if two files have one path, whatever links lead
// there, also if only some disks take the paths for one.
func checkPaths(files []File) error {
	type place struct{ name, path string }
	taken := make(map[string]place) // by the path without its case
	for _, f := range files {
		path, err := AbsPath(f.Path)
		if err != nil {
			return err
		}
		if d, err := resolveDestination(path); err == nil {
			path = d.path
		}
		if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			path = filepath.Join(dir, filepath.Base(path))
		}
		other, ok := taken[strings.ToLower(path)]
		switch {
		case ok && other.path == path:
			return fmt.Errorf("%q and %q are the path of two files", other.name, f.Path)
		case ok:
			return fmt.Errorf("%q and %q are the path of two files, as some disks ignore case", other.name, f.Path)
		}
		taken[strings.ToLower(path)] = place{f.Path, path}
	}
	return nil
}

// ReplaceFiles writes files so that all of them change or none, and returns those
// it has written or removed. With keepCurrent set, it leaves alone those that are
// as they should be, which what follows a file would take for a change.
//
// What each file needs is on disk before the first is replaced, and a failure
// after that puts back those replaced before it. The error says where a file is
// that cannot be put back. Another process that writes the same files at the same
// time can still mix its own with these.
//
// A reader never observes a part of a file, as a single rename replaces it. On
// Windows Go documents os.Rename as non-atomic, and a concurrent reader may
// briefly find the file missing.
//
// Destination handling mirrors [os.WriteFile]: a new file is created with
// permissions 0o644 (subject to the process umask), an existing regular file
// keeps its permission bits, and symlinks are followed so the link stays in
// place and its final target is replaced (a dangling link's target is created).
// Directories and other non-regular destinations are rejected.
//
// Because a destination is replaced rather than rewritten in place, it gets a
// new inode: hard links to the old file are not updated, and only permission
// bits (not ownership, ACLs, or extended attributes) carry over. A crash can
// leave stray ".<name>.tmp-<random>" entries in the destination directory, where
// <name> is the destination basename truncated to 64 bytes.
func ReplaceFiles(files []File, keepCurrent bool) (changed []File, err error) {
	return replaceFiles(files, keepCurrent, systemOps)
}

func replaceFiles(files []File, keepCurrent bool, ops atomicWriteOps) (changed []File, err error) {
	if err := checkPaths(files); err != nil {
		return nil, err
	}
	var prepared []*preparedFile
	defer func() {
		for _, file := range prepared {
			err = errors.Join(err, file.discard())
		}
	}()
	for _, f := range files {
		if keepCurrent && f.isCurrent() {
			continue
		}
		file, err := f.prepare(ops)
		if err != nil {
			return nil, err
		}
		if file != nil {
			prepared, changed = append(prepared, file), append(changed, f)
		}
	}
	// Nothing can fail once the last file is replaced, so it needs no copy.
	for _, file := range prepared[:max(0, len(prepared)-1)] {
		if err := file.backUp(ops); err != nil {
			return nil, err
		}
	}
	for i, file := range prepared {
		if err := file.replace(ops); err != nil {
			for _, replaced := range slices.Backward(prepared[:i]) {
				err = errors.Join(err, replaced.putBack(ops))
			}
			return nil, err
		}
	}
	for _, file := range prepared {
		err = errors.Join(err, file.discard(), file.syncDirectory(ops))
	}
	return changed, err
}

// preparedFile is a change of a destination that needs only renames.
type preparedFile struct {
	destination
	temp   string // the complete new file beside the destination, until it is there
	backup string // the old file, or a copy, if the change can be undone
	remove bool   // whether to move the destination to backup, and no file to it
}

// prepare returns the change that f needs, or nil if there is nothing to remove.
func (f File) prepare(ops atomicWriteOps) (*preparedFile, error) {
	if len(f.Data) == 0 {
		return prepareRemoval(f.Path)
	}
	dest, err := resolveDestination(f.Path)
	if err != nil {
		return nil, err
	}
	temp, err := dest.writeTemp(f.Data, ops)
	if err != nil {
		return nil, err
	}
	return &preparedFile{destination: dest, temp: temp}, nil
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
	backup := filepath.Join(filepath.Dir(path), tempFilePrefix(filepath.Base(path))+rand.Text())
	return &preparedFile{destination: destination{path: path, exists: true}, backup: backup, remove: true}, nil
}

// backUp copies the file that will be replaced, if there is one.
func (f *preparedFile) backUp(ops atomicWriteOps) error {
	if f.remove || !f.exists {
		return nil
	}
	data, err := os.ReadFile(f.path)
	if err != nil {
		return fmt.Errorf("reading %q to put it back after a failure: %w", f.path, err)
	}
	f.backup, err = f.writeTemp(data, ops)
	return err
}

func (f *preparedFile) replace(ops atomicWriteOps) error {
	if f.remove {
		if err := ops.replace(f.path, f.backup); err != nil {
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

// putBack undoes replace. If that fails, the old file stays where it is.
func (f *preparedFile) putBack(ops atomicWriteOps) error {
	if f.backup == "" {
		return os.Remove(f.path)
	}
	backup := f.backup
	f.backup = ""
	if err := ops.replace(backup, f.path); err != nil {
		return fmt.Errorf("the previous %q could not be put back and is now %q: %w", f.path, backup, err)
	}
	return f.syncDirectory(ops)
}

// discard removes the files beside the destination that nothing needs any more.
func (f *preparedFile) discard() (err error) {
	for _, name := range []*string{&f.temp, &f.backup} {
		if *name != "" {
			err = errors.Join(err, removeTemp(*name))
			*name = ""
		}
	}
	return err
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
func resolveDestination(path string) (destination, error) {
	current, err := cleanPath(path)
	if err != nil {
		return destination{}, fmt.Errorf("resolving destination %q: %w", path, err)
	}
	followed := 0
	for {
		info, err := os.Lstat(current)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return destination{path: current, perm: 0o644}, nil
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
			if current, err = LinkTarget(current, target); err != nil {
				return destination{}, fmt.Errorf("resolving destination %q: %w", path, err)
			}
		case info.Mode().IsRegular():
			return destination{path: current, perm: info.Mode().Perm(), exists: true}, nil
		default:
			return destination{}, fmt.Errorf("atomic write destination %q is not a regular file", current)
		}
	}
}

// writeTemp writes data to a temporary file beside the destination and returns
// its name.
func (d destination) writeTemp(data []byte, ops atomicWriteOps) (name string, err error) {
	temp, err := ops.createTemp(filepath.Dir(d.path), filepath.Base(d.path), d.perm)
	if err != nil {
		return "", fmt.Errorf("creating temporary file for %q: %w", d.path, err)
	}
	err = d.fill(temp, data)
	if closeErr := temp.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("closing temporary file for %q: %w", d.path, closeErr))
	}
	if err != nil {
		return "", errors.Join(err, removeTemp(temp.Name()))
	}
	return temp.Name(), nil
}

// fill makes temp what the destination is to be.
func (d destination) fill(temp atomicTemp, data []byte) error {
	// OpenFile applies the process umask, which is what we want for a new
	// destination. When replacing an existing file, restore its exact bits.
	if d.exists {
		if err := temp.Chmod(d.perm); err != nil {
			return fmt.Errorf("setting permissions on temporary file for %q: %w", d.path, err)
		}
	}
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("writing temporary file for %q: %w", d.path, err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("syncing temporary file for %q: %w", d.path, err)
	}
	return nil
}

// removeTemp removes a temporary file, which may be gone.
func removeTemp(name string) error {
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing temporary file %q: %w", name, err)
	}
	return nil
}

// createAtomicTempFile creates a uniquely named temporary file next to the
// destination. It deliberately uses O_EXCL with the caller's perm instead of
// os.CreateTemp so a brand-new destination honors the process umask exactly
// like os.WriteFile would.
func createAtomicTempFile(dir, base string, perm fs.FileMode) (atomicTemp, error) {
	prefix := tempFilePrefix(base)
	for range maxTempFileAttempts {
		name := filepath.Join(dir, prefix+rand.Text())
		file, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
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

// isDirSyncUnsupported reports whether a directory Sync failed only because the
// filesystem cannot fsync directories (EINVAL or ENOTSUP, as seen on some FUSE,
// 9p, and network mounts). The rename has already completed by then, so such
// failures are tolerated rather than reported as a failed write.
func isDirSyncUnsupported(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported)
}
