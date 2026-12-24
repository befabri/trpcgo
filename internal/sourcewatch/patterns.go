package sourcewatch

import (
	"context"
	"go/build"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/befabri/trpcgo/internal/fsutil"
	"golang.org/x/mod/modfile"
)

// module is a module whose source can be edited.
type module struct{ path, dir string }

// editableModules returns the main module of dir, or the modules of its
// workspace, and those that a directory replaces. It returns none where the go
// command fails, which then fails to load the packages too.
func editableModules(ctx context.Context, dir, workspace string) []module {
	var modules []module
	replaced := func(file string, replace []*modfile.Replace) {
		for _, r := range replace {
			if r.New.Version == "" {
				modules = append(modules, module{r.Old.Path, fsutil.AbsIn(filepath.Dir(file), r.New.Path)})
			}
		}
	}
	for _, line := range goOutput(ctx, dir, "list", "-m", "-f", "{{.Path}}\t{{.Dir}}\t{{.GoMod}}") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || fields[1] == "" {
			continue
		}
		modules = append(modules, module{fields[0], fields[1]})
		if data, err := os.ReadFile(fields[2]); err == nil {
			if parsed, err := modfile.Parse(fields[2], data, nil); err == nil {
				replaced(fields[2], parsed.Replace)
			}
		}
	}
	if data, err := os.ReadFile(workspace); err == nil {
		if parsed, err := modfile.ParseWork(workspace, data, nil); err == nil {
			replaced(workspace, parsed.Replace)
		}
	}
	return modules
}

// goOutput returns the lines that the go command prints, or none if it fails.
func goOutput(ctx context.Context, dir string, args ...string) []string {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
}

// patternDirs returns the directories in which pattern looks for packages,
// whether they exist or not. With tree set, it looks below them too. A pattern
// that names nothing in dir or in modules has none.
func patternDirs(pattern, dir string, modules func() []module) (dirs []string, tree bool) {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "pattern=")
	file, isFile := strings.CutPrefix(pattern, "file=")
	if isFile || isLocalPath(file) && strings.HasSuffix(file, ".go") {
		return []string{fsutil.AbsIn(dir, filepath.Dir(file))}, false
	}
	base, _, tree := strings.Cut(pattern, "...")
	switch {
	case pattern == "all" || pattern == "work":
		base, tree = "", true
	case tree: // The last element may go on after the dots, or before them.
		base = base[:strings.LastIndex(base, "/")+1]
	}
	if isLocalPath(base) {
		return []string{fsutil.AbsIn(dir, base)}, tree
	}

	base = strings.TrimSuffix(base, "/")
	home := "" // the module of base
	for _, m := range modules() {
		if isWithinPath(m.path, base) && len(m.path) > len(home) {
			home = m.path
		}
	}
	for _, m := range modules() {
		if home != "" && m.path == home { // More than one directory may replace it.
			dirs = append(dirs, filepath.Join(m.dir, filepath.FromSlash(strings.TrimPrefix(base, home))))
		} else if tree && m.path != base && isWithinPath(base, m.path) {
			dirs = append(dirs, m.dir)
		}
	}
	return dirs, tree
}

// isLocalPath reports whether pattern is a path on disk and no import path.
func isLocalPath(pattern string) bool {
	return build.IsLocalImport(pattern) || filepath.IsAbs(pattern)
}

// isWithinPath reports whether the import path is base or below it. Every
// path is below the empty one.
func isWithinPath(base, path string) bool {
	return base == "" || path == base || strings.HasPrefix(path, base+"/")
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
