package trpcgo

import (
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
	zodMini               bool
	zodValidation         zodconfig.Config
	zodAllowUnknownFields bool
	exportTypes           bool
}

// renderOptions returns those of o for the generator. program is the compiled
// zodValidation.
func (o watchOpts) renderOptions(program *typemap.ValidationProgram) codegen.RenderOptions {
	return codegen.RenderOptions{
		ExportedTypes:      o.exportTypes,
		Zod:                o.zodOutput != "",
		ZodMini:            o.zodMini,
		AllowUnknownFields: o.zodAllowUnknownFields,
		Validation:         program,
		Enums:              o.enumsOutput != "",
	}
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
		zodMini:               r.opts.zodMini,
		zodValidation:         r.opts.zodValidation.Clone(),
		zodAllowUnknownFields: !r.opts.strictInput,
		exportTypes:           r.opts.exportTypes,
	}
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

const watchPackagesHint = " (WithWatchPackages names the packages that register procedures)"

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
		hint := ""
		if strings.Contains(err.Error(), ": no Go files in ") { // The main package may be below the working directory.
			hint = watchPackagesHint
		}
		log.Printf("trpcgo: cannot generate from source, keeping previous generated files: %v%s", err, hint)
		return
	}
	for _, warning := range result.Warnings {
		if !slices.Contains(w.warned, warning) {
			hint := ""
			if strings.HasSuffix(warning, " package patterns") {
				hint = watchPackagesHint
			}
			log.Printf("trpcgo: warning: %s%s", warning, hint)
		}
	}
	w.warned = result.Warnings
	genResult := codegen.Prepare(result, program)
	if len(genResult.Procs) > 0 || len(genResult.Defs) > 0 {
		w.generated = true
	} else if !w.generated {
		// The patterns may be wrong, which must not empty a good client. Once
		// they have matched something, its removal is an edit like any other.
		if !w.idle {
			w.idle = true
			log.Printf("trpcgo: no procedure registrations found in %s, keeping previous generated files%s", strings.Join(w.patterns, ", "), watchPackagesHint)
		}
		return
	}

	rendered, err := codegen.Render(genResult, w.renderOptions(program))
	if err != nil {
		log.Printf("trpcgo: codegen failed, keeping previous generated files: %v", err)
		return
	}
	if err := w.write(rendered); err != nil {
		log.Printf("trpcgo: failed to write the generated files: %v", err)
	}
}

// write replaces the files that differ from the ones on disk, as writing the
// others would trigger Vite HMR.
func (w *devWatcher) write(rendered map[codegen.Output][]byte) error {
	var files []fsutil.File
	outputs := make(map[string]codegen.Output)
	for _, file := range []struct {
		path   string
		output codegen.Output
	}{
		{w.output, codegen.Types}, {w.zodOutput, codegen.ZodSchemas}, {w.enumsOutput, codegen.EnumValues},
	} {
		if file.path == "" {
			continue
		}
		path, err := fsutil.AbsPath(file.path)
		if err != nil {
			return err
		}
		data := rendered[file.output]
		if len(data) > 0 {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
		}
		files = append(files, fsutil.File{Path: path, Data: data})
		outputs[path] = file.output
	}
	changed, err := fsutil.ReplaceFiles(files, true)
	for _, file := range changed {
		if len(file.Data) == 0 {
			log.Printf("trpcgo: removed %s (no typed inputs)", file.Path)
		} else {
			log.Printf("trpcgo: %s regenerated → %s", outputs[file.Path], file.Path)
		}
	}
	return err
}
