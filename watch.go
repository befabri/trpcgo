package trpcgo

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/fsutil"
	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/zodconfig"
	"github.com/fsnotify/fsnotify"
)

// watchOpts holds resolved paths for the watcher goroutine.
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
	warned                *[]string // the warnings of the last pass, or nil
}

type watcherConfig struct {
	watcher         *fsnotify.Watcher
	opts            watchOpts
	done            <-chan struct{}
	handleDirCreate func(*fsnotify.Watcher, string) error
}

// startWatcher regenerates the TypeScript types and Zod schemas from source
// whenever a .go file under the working directory changes.
func (r *Router) startWatcher() {
	cfg, err := r.newWatcherConfig()
	if err != nil {
		return
	}
	r.runWatcher(cfg)
}

func (r *Router) newWatcherConfig() (watcherConfig, error) {
	if r.opts.typeOutput == "" {
		return watcherConfig{}, os.ErrInvalid
	}
	cwd, err := os.Getwd()
	if err != nil {
		log.Printf("trpcgo: watcher: failed to get working directory: %v", err)
		return watcherConfig{}, err
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("trpcgo: watcher: failed to create: %v", err)
		return watcherConfig{}, err
	}
	patterns, handleDirCreate, err := r.configureWatchScope(watcher, cwd)
	if err != nil {
		_ = watcher.Close()
		return watcherConfig{}, err
	}
	return watcherConfig{
		watcher:         watcher,
		done:            r.done,
		handleDirCreate: handleDirCreate,
		opts:            r.watchOpts(cwd, patterns),
	}, nil
}

// watchOpts returns the options of r for the files generated from the packages
// that patterns match in dir.
func (r *Router) watchOpts(dir string, patterns []string) watchOpts {
	return watchOpts{
		dir:                   dir,
		patterns:              patterns,
		output:                absPath(r.opts.typeOutput),
		zodOutput:             absPath(r.opts.zodOutput),
		enumsOutput:           absPath(r.opts.enumsOutput),
		zodStyle:              r.zodStyle(),
		zodValidation:         r.opts.zodValidation.Clone(),
		zodAllowUnknownFields: !r.opts.strictInput,
		exportTypes:           r.opts.exportTypes,
	}
}

func (r *Router) configureWatchScope(watcher *fsnotify.Watcher, cwd string) ([]string, func(*fsnotify.Watcher, string) error, error) {
	usingPackageScope := false
	var patternRoots []string
	if len(r.opts.watchPackages) > 0 {
		var unrooted []string
		patternRoots, unrooted = fsutil.PatternRoots(r.opts.watchPackages, cwd)
		for _, pattern := range unrooted {
			log.Printf("trpcgo: watcher: %s is not in the main module, so its edits are not watched", pattern)
		}
		for _, root := range patternRoots {
			if _, err := os.Stat(root); os.IsNotExist(err) {
				log.Printf("trpcgo: watcher: %s does not exist, so nothing is watched there yet", root)
			}
		}
		if err := fsutil.WatchScopedRecursive(watcher, patternRoots, cwd); err != nil {
			log.Printf("trpcgo: watcher: failed to watch package-scoped dirs, falling back to full watch: %v", err)
		} else {
			usingPackageScope = true
			log.Printf("trpcgo: watching package-scoped directories under %s (patterns: %s)", cwd, strings.Join(r.opts.watchPackages, ", "))
		}
	}

	patterns := []string{"."}
	if !usingPackageScope {
		if err := fsutil.WatchRecursive(watcher, cwd); err != nil {
			log.Printf("trpcgo: watcher: failed to watch %s: %v", cwd, err)
			return nil, nil, err
		}
		log.Printf("trpcgo: watching Go directories under %s", cwd)
	} else {
		patterns = append([]string(nil), r.opts.watchPackages...)
	}

	handleDirCreate := fsutil.WatchRecursive
	if usingPackageScope {
		handleDirCreate = fsutil.WatchGoInScope(patternRoots)
	}
	return patterns, handleDirCreate, nil
}

func (r *Router) zodStyle() typemap.ZodStyle {
	if r.opts.zodMini {
		return typemap.ZodMini
	}
	return typemap.ZodStandard
}

func (r *Router) runWatcher(cfg watcherConfig) {
	go func() {
		r.runWatcherLoop(cfg, time.After, regenerateFromSource)
	}()
}

func (r *Router) runWatcherLoop(cfg watcherConfig, after func(time.Duration) <-chan time.Time, regenerate func(watchOpts)) {
	defer func() { _ = cfg.watcher.Close() }()
	if after == nil {
		after = time.After
	}
	if regenerate == nil {
		regenerate = regenerateFromSource
	}

	cfg.opts.warned = new([]string)
	// The first pass replaces the reflect-generated types with the richer
	// static-analysis output.
	regenerate(cfg.opts)

	var debounce <-chan time.Time
	for {
		select {
		case <-cfg.done:
			return

		case event, ok := <-cfg.watcher.Events:
			if !ok {
				return
			}
			fsutil.HandleDirEventWith(cfg.watcher, event, cfg.handleDirCreate)

			if !fsutil.IsGoWriteOrCreate(event) {
				continue
			}
			debounce = after(fsutil.DebounceInterval)

		case <-debounce:
			debounce = nil
			regenerate(cfg.opts)

		case _, ok := <-cfg.watcher.Errors:
			if !ok {
				return
			}
		}
	}
}

// absPath returns p as an absolute path, keeping an empty p empty.
func absPath(p string) string {
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

// regenerateFromSource rewrites the generated files from static analysis. Any
// failure keeps every previous file, so the types and schemas always match.
func regenerateFromSource(opts watchOpts) {
	program, err := typemap.CompileValidation(opts.zodValidation)
	if err != nil {
		log.Printf("trpcgo: invalid Zod validation configuration, keeping previous generated files: %v", err)
		return
	}
	result, err := analysis.Analyze(opts.patterns, opts.dir, analysis.Options{ExportedTypes: opts.exportTypes})
	if err != nil {
		log.Printf("trpcgo: cannot generate from source, keeping previous generated files: %v", err)
		return
	}
	for _, warning := range result.Warnings {
		if opts.warned == nil || !slices.Contains(*opts.warned, warning) {
			log.Printf("trpcgo: warning: %s", warning)
		}
	}
	if opts.warned != nil {
		*opts.warned = result.Warnings
	}
	genResult := codegen.Prepare(result, result.TypeMetas, program)
	if len(genResult.Procs) == 0 && len(genResult.Defs) == 0 {
		return
	}

	files, err := renderFiles(genResult, program, opts)
	if err != nil {
		log.Printf("trpcgo: codegen failed, keeping previous generated files: %v", err)
		return
	}

	// Write nothing until every render has succeeded.
	writeIfChanged(opts.output, files.types.Bytes(), "types")
	if opts.zodOutput != "" {
		if files.zod.Len() == 0 {
			if removed, err := fsutil.RemoveIfExists(opts.zodOutput); err != nil {
				log.Printf("trpcgo: removing stale %s failed: %v", opts.zodOutput, err)
			} else if removed {
				log.Printf("trpcgo: removed %s (no typed inputs)", opts.zodOutput)
			}
		} else {
			writeIfChanged(opts.zodOutput, files.zod.Bytes(), "zod schemas")
		}
	}
	if opts.enumsOutput != "" {
		writeIfChanged(opts.enumsOutput, files.enums.Bytes(), "enum values")
	}
}

// generatedFiles holds the files of one pass. A file without an output path is
// empty, and so are schemas that no input needs.
type generatedFiles struct{ types, zod, enums bytes.Buffer }

func renderFiles(gen *codegen.GenerateResult, program *typemap.ValidationProgram, opts watchOpts) (*generatedFiles, error) {
	files := new(generatedFiles)
	var err error
	if len(gen.Procs) == 0 {
		// Exported types alone, as the CLI writes them: a package without
		// procedures may be used where @trpc/server is not installed.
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

// writeIfChanged writes data to path only if it differs from the existing
// file contents. This avoids unnecessary writes that would trigger Vite HMR.
func writeIfChanged(path string, data []byte, label string) {
	existing, _ := os.ReadFile(path)
	if bytes.Equal(existing, data) {
		return
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("trpcgo: failed to create output directory: %v", err)
		return
	}

	if err := fsutil.AtomicWriteFile(path, 0o644, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}); err != nil {
		log.Printf("trpcgo: failed to write %s: %v", label, err)
		return
	}

	log.Printf("trpcgo: %s regenerated → %s", label, path)
}
