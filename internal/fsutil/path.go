package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AbsPath is [filepath.Abs], but keeps the meaning of a path such as
// link/../file, and the separator after a directory, which no file is. If the link
// is not there, it returns the path with its ".." and an error.
func AbsPath(path string) (string, error) {
	abs, err := filepath.Abs(path) // On Windows, only this knows the drive of /file.
	if err != nil {
		return path, err
	}
	if _, file := filepath.Split(path); file == "" {
		return abs + string(filepath.Separator), nil
	}
	if runtime.GOOS == "windows" || !strings.Contains(path, "..") { // Windows reads ".." as Abs does.
		return abs, nil
	}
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

// AbsIn returns path, which may have slashes on every system, as an absolute
// one. A relative path starts in dir.
func AbsIn(dir, path string) string {
	if path = filepath.FromSlash(path); filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// IsWithin reports whether the directory path is root or below it.
func IsWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// LinkTarget returns the path that the symlink at path leads to with target.
func LinkTarget(path, target string) (string, error) {
	if !filepath.IsAbs(target) {
		target = filepath.Dir(path) + string(filepath.Separator) + target
	}
	return cleanPath(target)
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
