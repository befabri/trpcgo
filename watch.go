package trpcgo

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/fsutil"
	"github.com/befabri/trpcgo/internal/sourcewatch"
	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/zodconfig"
)

// watchOpts holds the resolved options of the watcher.
type watchOpts struct {
	dir                   string
	patterns              []string
	output                string
	zodOutput             string
	enumsOutput           string
	zodStyle              typemap.ZodStyle
	zodValidation         zodconfig.Config
	zodAllowUnknownFields bool
	exportTypes           bool
}

// devWatcher rewrites the generated files whenever the source they come from
// changes.
type devWatcher struct {
	watchOpts
	source *sourcewatch.Watcher

	mu     sync.Mutex // held by a pass once it has read the source
	closed bool

	warned    []string // the warnings of the last pass
	generated bool     // whether a pass has found something to generate
	idle      bool     // whether it was logged that none has
}

// startWatcher starts the dev watcher, unless the router is closed already.
func (r *Router) startWatcher() {
	if r.opts.typeOutput == "" {
		return
	}
	cwd, err := os.Getwd()
	if err != nil {
		log.Printf("trpcgo: watcher: failed to get working directory: %v", err)
		return
	}
	for _, path := range []string{r.opts.typeOutput, r.opts.zodOutput, r.opts.enumsOutput} {
		if path != "" && !filepath.IsAbs(path) {
			log.Printf("trpcgo: watcher: the working directory was gone when the router was made, so %q leads nowhere", path)
			return
		}
	}
	patterns := r.opts.watchPackages
	if len(patterns) == 0 {
		patterns = []string{"."}
	}
	r.watcherMu.Lock()
	defer r.watcherMu.Unlock()
	if r.closed {
		return
	}
	source, err := sourcewatch.New(cwd, patterns, func(format string, args ...any) {
		log.Printf("trpcgo: watcher: "+format, args...)
	})
	if err != nil {
		log.Printf("trpcgo: cannot watch the source: %v", err)
		return
	}
	log.Printf("trpcgo: watching the source of %s in %s", strings.Join(patterns, ", "), cwd)
	r.watcher = &devWatcher{watchOpts: r.watchOpts(cwd, patterns), source: source}
	go r.watcher.run()
}

// watchOpts returns the options of r for the files generated from the packages
// that patterns match in dir.
func (r *Router) watchOpts(dir string, patterns []string) watchOpts {
	return watchOpts{
		dir:                   dir,
		patterns:              patterns,
		output:                r.opts.typeOutput,
		zodOutput:             r.opts.zodOutput,
		enumsOutput:           r.opts.enumsOutput,
		zodStyle:              r.zodStyle(),
		zodValidation:         r.opts.zodValidation.Clone(),
		zodAllowUnknownFields: !r.opts.strictInput,
		exportTypes:           r.opts.exportTypes,
	}
}

func (r *Router) zodStyle() typemap.ZodStyle {
	if r.opts.zodMini {
		return typemap.ZodMini
	}
	return typemap.ZodStandard
}

func (w *devWatcher) run() {
	for w.source.Next() {
		w.regenerate()
	}
}

// close ends the watcher. A pass that is reading the source at this moment
// ends without writing.
func (w *devWatcher) close() error {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return w.source.Close()
}

// absPath returns p as an absolute path, keeping an empty p empty. It is still
// relative if the working directory is gone. A write says what else is wrong
// with the path, as that may change until then.
func absPath(p string) string {
	if p == "" {
		return ""
	}
	abs, _ := fsutil.AbsPath(p)
	return abs
}

// regenerate rewrites the generated files from static analysis. Any failure
// keeps every previous file, so the types and schemas always match.
func (w *devWatcher) regenerate() {
	program, err := typemap.CompileValidation(w.zodValidation)
	if err != nil {
		log.Printf("trpcgo: invalid Zod validation configuration, keeping previous generated files: %v", err)
		return
	}
	result, err := analysis.Analyze(w.patterns, w.dir, analysis.Options{ExportedTypes: w.exportTypes})

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if err != nil {
		log.Printf("trpcgo: cannot generate from source, keeping previous generated files: %v", err)
		return
	}
	for _, warning := range result.Warnings {
		if !slices.Contains(w.warned, warning) {
			log.Printf("trpcgo: warning: %s", warning)
		}
	}
	w.warned = result.Warnings
	genResult := codegen.Prepare(result, result.TypeMetas, program)
	if len(genResult.Procs) > 0 || len(genResult.Defs) > 0 {
		w.generated = true
	} else if !w.generated {
		// The patterns may be wrong, which must not empty a good client. Once
		// they have matched something, its removal is an edit like any other.
		if !w.idle {
			w.idle = true
			log.Printf("trpcgo: no procedure registrations found in %s, keeping previous generated files (WithWatchPackages names the packages that register them)", strings.Join(w.patterns, ", "))
		}
		return
	}

	files, err := renderFiles(genResult, program, w.watchOpts)
	if err != nil {
		log.Printf("trpcgo: codegen failed, keeping previous generated files: %v", err)
		return
	}
	w.write(files)
}

// write replaces the files that differ from the ones on disk, as writing the
// others would trigger Vite HMR.
func (w *devWatcher) write(files *generatedFiles) {
	labels := make(map[string]string)
	var all, changed []fsutil.File
	for _, output := range []struct {
		path, label string
		data        *bytes.Buffer
	}{
		{w.output, "types", &files.types}, {w.zodOutput, "zod schemas", &files.zod}, {w.enumsOutput, "enum values", &files.enums},
	} {
		if output.path == "" {
			continue
		}
		path, err := fsutil.AbsPath(output.path)
		if err != nil {
			log.Printf("trpcgo: failed to write the generated files: %v", err)
			return
		}
		file := fsutil.File{Path: path, Data: output.data.Bytes()}
		all = append(all, file)
		if file.IsCurrent() {
			continue
		}
		labels[file.Path] = output.label
		changed = append(changed, file)
	}
	err := fsutil.CheckPaths(all)
	for _, file := range changed {
		if err == nil {
			err = os.MkdirAll(filepath.Dir(file.Path), 0o755)
		}
	}
	if err == nil {
		err = fsutil.ReplaceFiles(changed)
	}
	if err != nil {
		log.Printf("trpcgo: failed to write the generated files: %v", err)
		return
	}
	for _, file := range changed {
		if len(file.Data) == 0 {
			log.Printf("trpcgo: removed %s (no typed inputs)", file.Path)
		} else {
			log.Printf("trpcgo: %s regenerated → %s", labels[file.Path], file.Path)
		}
	}
}

// generatedFiles holds the files of one pass. A file without an output path is
// empty, and so are schemas that no input needs.
type generatedFiles struct{ types, zod, enums bytes.Buffer }

func renderFiles(gen *codegen.GenerateResult, program *typemap.ValidationProgram, opts watchOpts) (*generatedFiles, error) {
	files := new(generatedFiles)
	var err error
	if opts.exportTypes && len(gen.Procs) == 0 {
		// A package without procedures may be used where @trpc/server is not
		// installed.
		err = codegen.WriteTypes(&files.types, gen.Defs)
	} else {
		err = codegen.WriteAppRouter(&files.types, gen.Procs, gen.Defs)
	}
	if err != nil {
		return nil, fmt.Errorf("types: %w", err)
	}
	if opts.zodOutput != "" {
		if err := codegen.WriteZodSchemas(&files.zod, gen.Procs, gen.Defs, opts.zodStyle, codegen.ZodOptions{AllowUnknownFields: opts.zodAllowUnknownFields, Validation: program, Roots: gen.Roots}); err != nil {
			return nil, fmt.Errorf("zod schemas: %w", err)
		}
	}
	if opts.enumsOutput != "" {
		if err := codegen.WriteEnums(&files.enums, gen.Defs); err != nil {
			return nil, fmt.Errorf("enum values: %w", err)
		}
	}
	return files, nil
}
