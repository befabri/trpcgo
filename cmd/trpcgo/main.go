// Trpcgo generates TypeScript types, Zod schemas and enum values from the
// tRPC procedures registered in Go packages.
package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/fsutil"
	"github.com/befabri/trpcgo/internal/sourcewatch"
	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/zodconfig"
)

type generateOptions struct {
	patterns              []string
	dir                   string
	output                string
	zod                   string
	zodMini               bool
	zodConfig             string
	zodAllowUnknownFields bool
	enums                 string
	exportTypes           bool
	keepCurrent           bool // whether to leave a file alone that would not change
	found                 bool // whether the patterns have matched a registration before
	stdout                io.Writer
	stderr                io.Writer
}

var (
	errUsage = errors.New("usage")
	errFlag  = errors.New("flag parse")
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, errFlag) {
			os.Exit(2)
		}
		if !errors.Is(err, errUsage) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) < 1 || args[0] != "generate" {
		fmt.Fprintln(stderr, "Usage: trpcgo generate [flags] [packages]")
		return errUsage
	}
	return runGenerate(args[1:], stdout, stderr)
}

func runGenerate(args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: trpcgo generate [flags] [packages]")
		fs.PrintDefaults()
	}
	output := fs.String("o", "", "output file path (default: stdout)")
	fs.StringVar(output, "output", "", "output file path (default: stdout)")
	dir := fs.String("dir", ".", "working directory for package resolution")
	watch := fs.Bool("watch", false, "watch Go files and regenerate on change")
	fs.BoolVar(watch, "w", false, "watch Go files and regenerate on change")
	zodOutput := fs.String("zod", "", "output path for Zod 4 validation schemas")
	zodMini := fs.Bool("zod-mini", false, "generate zod/mini functional syntax")
	zodConfig := fs.String("zod-config", "", "JSON file declaring validation aliases, rules and imports")
	zodAllowUnknownFields := fs.Bool("zod-allow-unknown-fields", false, "allow unknown object properties, matching WithStrictInput(false)")
	enumsOutput := fs.String("enums", "", "output path for runtime enum value objects")
	exportTypes := fs.Bool("export-types", false, "also generate every exported type the matched packages declare")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errFlag
	}

	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"."}
	}

	opts := generateOptions{
		patterns:              patterns,
		dir:                   *dir,
		output:                *output,
		zod:                   *zodOutput,
		zodMini:               *zodMini,
		zodConfig:             *zodConfig,
		zodAllowUnknownFields: *zodAllowUnknownFields,
		enums:                 *enumsOutput,
		exportTypes:           *exportTypes,
		stdout:                stdout,
		stderr:                stderr,
	}

	if !*watch {
		return generate(opts)
	}
	return watchGenerate(context.Background(), opts)
}

// watchGenerate generates once, which has to succeed, and then after every
// change until ctx is done.
func watchGenerate(ctx context.Context, opts generateOptions) error {
	var files []string
	if opts.zodConfig != "" {
		files = append(files, opts.zodConfig)
	}
	source, err := sourcewatch.New(opts.dir, opts.patterns, func(format string, args ...any) {
		log.Printf("Watcher: "+format, args...)
	}, files...)
	if err != nil {
		return fmt.Errorf("watching the source: %w", err)
	}
	defer func() { _ = source.Close() }()
	defer context.AfterFunc(ctx, func() { _ = source.Close() })()

	opts.keepCurrent = true // A bundler would reload what is written again.
	source.Next()
	if err := generate(opts); err != nil {
		return err
	}
	opts.found = true // From here on, removing the last registration is an edit like any other.
	log.Printf("Watching the source of %s...", strings.Join(opts.patterns, ", "))
	for source.Next() {
		log.Println("Change detected, regenerating...")
		if err := generate(opts); err != nil {
			log.Printf("Error: %v", err)
		} else {
			log.Println("Done.")
		}
	}
	return nil
}

func generate(opts generateOptions) error {
	opts.stdout = cmp.Or(opts.stdout, io.Writer(os.Stdout))
	opts.stderr = cmp.Or(opts.stderr, io.Writer(os.Stderr))

	var config zodconfig.Config
	if opts.zodConfig != "" {
		file, err := os.Open(opts.zodConfig)
		if err != nil {
			return fmt.Errorf("reading Zod validation configuration: %w", err)
		}
		config, err = zodconfig.Decode(file)
		_ = file.Close()
		if err != nil {
			return err
		}
	}
	program, err := typemap.CompileValidation(config)
	if err != nil {
		return fmt.Errorf("compiling Zod validation: %w", err)
	}
	result, err := analysis.Analyze(opts.patterns, opts.dir, analysis.Options{ExportedTypes: opts.exportTypes})
	if err != nil {
		return fmt.Errorf("analysis: %w", err)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(opts.stderr, "Warning: %s\n", warning)
	}

	gen := codegen.Prepare(result, program)
	if opts.exportTypes {
		// The count shows when a pattern such as ./... matched more packages
		// than intended.
		fmt.Fprintf(opts.stderr, "Including %d exported type(s) and %d procedure(s)\n", len(gen.Roots), len(gen.Procs))
		for _, skipped := range gen.Skipped {
			if skipped.Declared && opts.zod == "" {
				continue
			}
			fmt.Fprintf(opts.stderr, "Warning: no schema for exported type %s: %s\n", skipped.Name, skipped.Reason)
		}
	}
	empty := len(gen.Procs) == 0 && len(gen.Roots) == 0
	if empty {
		fmt.Fprintln(opts.stderr, "Warning: no tRPC procedure registrations found")
	}

	rendered, err := codegen.Render(gen, codegen.RenderOptions{
		ExportedTypes:      opts.exportTypes,
		Zod:                opts.zod != "",
		ZodMini:            opts.zodMini,
		AllowUnknownFields: opts.zodAllowUnknownFields,
		Validation:         program,
		Enums:              opts.enums != "",
	})
	if err != nil {
		return fmt.Errorf("generating %w", err)
	}
	if empty && !opts.found && opts.output != "" {
		// The patterns may be wrong, which must not empty a good client.
		if current, err := os.ReadFile(opts.output); err == nil && len(current) > 0 && !bytes.Equal(current, rendered[codegen.Types]) {
			return fmt.Errorf("keeping %s, as %s may be the wrong packages: delete it to generate a client without procedures", opts.output, strings.Join(opts.patterns, " "))
		}
	}
	if opts.output == "" {
		if _, err := opts.stdout.Write(rendered[codegen.Types]); err != nil {
			return fmt.Errorf("writing TypeScript output: %w", err)
		}
	}
	files := slices.DeleteFunc([]fsutil.File{
		{Path: opts.output, Data: rendered[codegen.Types]},
		{Path: opts.zod, Data: rendered[codegen.ZodSchemas]},
		{Path: opts.enums, Data: rendered[codegen.EnumValues]},
	}, func(file fsutil.File) bool { return file.Path == "" })
	changed, err := fsutil.ReplaceFiles(files, opts.keepCurrent)
	if err != nil {
		return fmt.Errorf("writing output files: %w", err)
	}
	for _, file := range changed {
		if len(file.Data) == 0 {
			fmt.Fprintf(opts.stderr, "Removed %s (no typed inputs)\n", file.Path)
		}
	}
	return nil
}
