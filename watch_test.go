package trpcgo

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/befabri/trpcgo/internal/modtest"
	"github.com/befabri/trpcgo/internal/tstest"
	"github.com/befabri/trpcgo/zodconfig"
)

// logBuffer collects what a test and the watcher it started log.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *logBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func captureLog(t *testing.T) *logBuffer {
	t.Helper()
	buf := new(logBuffer)
	old := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return buf
}

// regenerateFromSource is the first pass of a watcher with opts.
func regenerateFromSource(opts watchOpts) {
	(&devWatcher{watchOpts: opts}).regenerate()
}

// waitUntil waits for what the watcher does in its own time.
func waitUntil(t *testing.T, logs *logBuffer, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not after a minute, logs:\n%s", what, logs)
		}
	}
}

// goroutineIn reports whether a goroutine runs a function or a package of one
// of the names.
func goroutineIn(names ...string) bool {
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	return slices.ContainsFunc(names, func(name string) bool { return bytes.Contains(stacks, []byte(name)) })
}

// watcherRuns reports whether a goroutine of a watcher is left.
func watcherRuns() bool { return goroutineIn("fsnotify", "devWatcher") }

// registration is the source of a package that registers one query.
func registration(pkg, path string) string {
	return `package ` + pkg + `

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Role string

const Admin Role = "admin"

type Input struct {
	Role Role
}

func Register(r *trpcgo.Router) {
	trpcgo.MustQuery(r, "` + path + `", func(context.Context, Input) (string, error) { return "", nil })
}
`
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// generatedFile returns the content of path, which is empty where there is
// no file.
func generatedFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// startDevWatcher starts the watcher of a router in dir, as trpc.NewHandler
// does, and ends it with the test.
func startDevWatcher(t *testing.T, logs *logBuffer, dir string, opts ...Option) *Router {
	t.Helper()
	t.Chdir(dir)
	r := NewRouter(append([]Option{WithDev(true)}, opts...)...)
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		waitUntil(t, logs, "end of the watcher", func() bool { return !watcherRuns() })
	})
	r.StartDevWatcher()
	return r
}

// The package in the working directory is what a watcher without patterns
// reads, so it is where one that lost its patterns writes a wrong client from.
func TestWatcherKeepsToItsPatterns(t *testing.T) {
	logs := captureLog(t)
	dir := writeWatchAnalysisModule(t, "package watched\n")
	writeFile(t, filepath.Join(dir, "cmd", "main.go"), registration("main", "unrelated"))
	private := filepath.Join(dir, "api", "private")
	if err := errors.Join(os.Mkdir(filepath.Dir(private), 0o755), os.Mkdir(private, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadDir(private); err == nil {
		t.Skip("this user reads every directory")
	}
	for _, pattern := range []string{"example.com/watched/api", "../api"} {
		t.Run(pattern, func(t *testing.T) {
			writeFile(t, filepath.Join(dir, "api", "api.go"), registration("api", "first"))
			output := filepath.Join(t.TempDir(), "router.ts")
			startDevWatcher(t, logs, filepath.Join(dir, "cmd"), WithTypeOutput(output), WithWatchPackages(pattern))
			waitUntil(t, logs, "first pass", func() bool { return generatedFile(t, output) != "" })
			if client := generatedFile(t, output); !strings.Contains(client, "first: $Query") {
				t.Fatalf("the client is that of another router:\n%s", client)
			}
			writeFile(t, filepath.Join(dir, "api", "api.go"), registration("api", "second"))
			waitUntil(t, logs, "edit", func() bool { return strings.Contains(generatedFile(t, output), "second: $Query") })
		})
	}
}

func TestWatcherFollowsItsPatterns(t *testing.T) {
	for _, tc := range []struct {
		pattern, file string
		later         bool // whether the file is there only after the start
	}{
		{pattern: "", file: "router.go"},
		{pattern: "work", file: "api/api.go"},
		{pattern: "example.com/watched/later/...", file: "later/api.go", later: true},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			logs := captureLog(t)
			dir := writeWatchAnalysisModule(t, "package watched\n")
			file := filepath.Join(dir, filepath.FromSlash(tc.file))
			pkg := "api"
			if tc.pattern == "" {
				pkg = "watched"
			}
			if !tc.later {
				writeFile(t, file, registration(pkg, "initial"))
			}
			output := filepath.Join(t.TempDir(), "router.ts")
			startDevWatcher(t, logs, dir, WithTypeOutput(output), WithWatchPackages(tc.pattern))
			waitUntil(t, logs, "first pass", func() bool {
				if tc.later {
					return strings.Contains(logs.String(), "keeping previous")
				}
				return strings.Contains(generatedFile(t, output), "initial: $Query")
			})
			for _, path := range []string{"first", "second"} {
				writeFile(t, file, registration(pkg, path))
				waitUntil(t, logs, "client of "+path, func() bool { return strings.Contains(generatedFile(t, output), path+": $Query") })
			}
		})
	}
}

func TestWatcherWritesNothingAfterClose(t *testing.T) {
	logs := captureLog(t)
	dir := writeWatchAnalysisModule(t, registration("watched", "get"))
	for _, duringPass := range []bool{false, true} {
		t.Run(fmt.Sprintf("during a pass %t", duringPass), func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "router.ts")
			r := startDevWatcher(t, logs, dir, WithTypeOutput(output))
			for running := !duringPass; !running; running = goroutineIn("analysis.Analyze") {
				if generatedFile(t, output) != "" { // The pass was over before it was seen.
					if err := errors.Join(r.Close(), os.Remove(output)); err != nil {
						t.Fatal(err)
					}
					r = startDevWatcher(t, logs, dir, WithTypeOutput(output))
				}
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			logs.Reset()
			writeFile(t, output, "of the next server")
			waitUntil(t, logs, "end of the watcher", func() bool { return !watcherRuns() })
			if got := generatedFile(t, output); got != "of the next server" {
				t.Errorf("a closed watcher wrote:\n%s", got)
			}
			if logs.String() != "" {
				t.Errorf("a closed watcher logged:\n%s", logs)
			}
		})
	}
}

// A handler may be made after its router is closed.
func TestClosedRouterStartsNoWatcher(t *testing.T) {
	r := NewRouter(WithDev(true), WithTypeOutput(filepath.Join(t.TempDir(), "router.ts")))
	if err := errors.Join(r.Close(), r.Close()); err != nil {
		t.Fatal(err)
	}
	r.StartDevWatcher()
	if r.watcher != nil || watcherRuns() {
		t.Error("a closed router started a watcher")
	}
}

func TestRouterWithoutTypeOutputStartsNoWatcher(t *testing.T) {
	r := NewRouter(WithDev(true), WithZodOutput(filepath.Join(t.TempDir(), "zod.ts")))
	r.StartDevWatcher()
	if r.watcher != nil {
		t.Error("there is nothing to write")
	}
}

// A pass whose types did not change writes the schemas alone, and there the path
// is one that it does not know of any other file.
func TestWatcherRefusesOnePathForTwoFiles(t *testing.T) {
	logs := captureLog(t)
	path := filepath.Join(t.TempDir(), "out.ts")
	writeFile(t, path, "old")
	opts := watchOpts{dir: watchAnalysisFixtureDir(t, "enhanced"), patterns: []string{"."}, output: path, zodOutput: path}
	for range 2 {
		regenerateFromSource(opts)
		if got := generatedFile(t, path); got != "old" {
			t.Errorf("wrote:\n%s", got)
		}
		if !strings.Contains(logs.String(), "are the path of two files") {
			t.Errorf("logs lack the reason:\n%s", logs)
		}
	}
}

// The path means a file beside the directory that the link leads to, also while
// the directories at its end are missing.
func TestWatcherOutputBesideALinkedDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "releases", "current", "x"), "")
	writeFile(t, filepath.Join(dir, "generated", "client.ts"), "of another program")
	if err := os.Symlink(filepath.Join("releases", "current"), filepath.Join(dir, "current")); err != nil {
		t.Skip(err)
	}
	r := NewRouter(WithTypeOutput(dir + "/current/../generated/client.ts"))
	opts := r.watchOpts(watchAnalysisFixtureDir(t, "enhanced"), []string{"."})
	regenerateFromSource(opts)
	if got := generatedFile(t, filepath.Join(dir, "generated", "client.ts")); got != "of another program" {
		t.Errorf("wrote over another file:\n%s", got)
	}
	if got := generatedFile(t, filepath.Join(dir, "releases", "generated", "client.ts")); !strings.Contains(got, "AppRouter") {
		t.Errorf("wrote no client beside the linked directory: %q", got)
	}
}

// The directory that the path goes through may be made later, and the program may
// have changed its own directory until then.
func TestWatcherOutputThroughADirectoryMadeLater(t *testing.T) {
	fixture, dir, other := watchAnalysisFixtureDir(t, "enhanced"), t.TempDir(), t.TempDir()
	t.Chdir(dir)
	r := NewRouter(WithTypeOutput("web/src/../client.ts"))
	writeFile(t, filepath.Join(other, "web", "src", "x"), "")
	writeFile(t, filepath.Join(other, "web", "client.ts"), "of another program")
	t.Chdir(other)
	opts := r.watchOpts(fixture, []string{"."})
	regenerateFromSource(opts)
	if _, err := os.Stat(filepath.Join(dir, "web")); !os.IsNotExist(err) {
		t.Errorf("made a directory for a path that does not lead anywhere: %v", err)
	}
	writeFile(t, filepath.Join(dir, "web", "src", "x"), "")
	regenerateFromSource(opts)
	if got := generatedFile(t, filepath.Join(dir, "web", "client.ts")); !strings.Contains(got, "AppRouter") {
		t.Errorf("wrote no client: %q", got)
	}
	if got := generatedFile(t, filepath.Join(other, "web", "client.ts")); got != "of another program" {
		t.Errorf("wrote over another file:\n%s", got)
	}
}

// A relative path would lead to wherever the program goes next.
func TestWatcherWithoutAWorkingDirectory(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Skip(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("the working directory still has a name")
	}
	r := NewRouter(WithDev(true), WithTypeOutput("client.ts"))
	t.Chdir(t.TempDir())
	r.startWatcher()
	if r.watcher != nil {
		t.Error("the watcher runs")
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
}

// Closing one router leaves the watcher of another alone.
func TestWatchersOfTwoRouters(t *testing.T) {
	logs := captureLog(t)
	dir := writeWatchAnalysisModule(t, "package watched\n")
	out := t.TempDir()
	outputs, routers := make(map[string]string), make(map[string]*Router)
	for _, name := range []string{"admin", "public"} {
		writeFile(t, filepath.Join(dir, name, name+".go"), registration(name, name))
		outputs[name] = filepath.Join(out, name+".ts")
		routers[name] = startDevWatcher(t, logs, dir, WithTypeOutput(outputs[name]), WithWatchPackages("./"+name))
	}
	client := func(name, path string) {
		t.Helper()
		waitUntil(t, logs, "client "+name+" of "+path, func() bool { return strings.Contains(generatedFile(t, outputs[name]), path+": $Query") })
	}
	client("admin", "admin")
	client("public", "public")
	if err := routers["admin"].Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"admin", "public"} {
		writeFile(t, filepath.Join(dir, name, name+".go"), registration(name, "edited"))
	}
	client("public", "edited")
	if strings.Contains(generatedFile(t, outputs["admin"]), "edited") {
		t.Error("the closed watcher wrote")
	}
}

// A checkout changes many files at once.
func TestWatcherAfterManyEdits(t *testing.T) {
	logs := captureLog(t)
	dir := writeWatchAnalysisModule(t, registration("watched", "get"))
	output := filepath.Join(t.TempDir(), "router.ts")
	startDevWatcher(t, logs, dir, WithTypeOutput(output), WithWatchPackages("./..."))
	waitUntil(t, logs, "first pass", func() bool { return strings.Contains(generatedFile(t, output), "get: $Query") })
	for i := range 200 {
		name := fmt.Sprintf("p%d", i)
		writeFile(t, filepath.Join(dir, name, name+".go"), registration(name, name))
	}
	waitUntil(t, logs, "client of every package", func() bool { return strings.Count(generatedFile(t, output), ": $Query<") == 201 })
}

// Types beside the schemas of another pass type-check an app that validates
// with stale rules.
func TestWatcherWritesAllFilesOrNone(t *testing.T) {
	logs := captureLog(t)
	source := registration("watched", "get")
	dir, out := writeWatchAnalysisModule(t, source), t.TempDir()
	opts := watchOpts{
		dir: dir, patterns: []string{"."},
		output: filepath.Join(out, "types", "router.ts"), zodOutput: filepath.Join(out, "schemas", "zod.ts"), enumsOutput: filepath.Join(out, "enums", "enums.ts"),
	}
	read := func() []string {
		return []string{generatedFile(t, opts.output), generatedFile(t, opts.zodOutput), generatedFile(t, opts.enumsOutput)}
	}
	regenerateFromSource(opts)
	good := read()
	if slices.Contains(good, "") {
		t.Fatalf("files are missing: %q, logs:\n%s", good, logs)
	}
	writeFile(t, filepath.Join(dir, "router.go"), strings.NewReplacer("Role Role\n", "Name Role\n", `"admin"`, `"member"`).Replace(source))
	// A directory in the place of the schemas cannot be replaced.
	if err := os.Rename(opts.zodOutput, opts.zodOutput+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(opts.zodOutput, 0o755); err != nil {
		t.Fatal(err)
	}
	regenerateFromSource(opts)
	if err := errors.Join(os.Remove(opts.zodOutput), os.Rename(opts.zodOutput+".old", opts.zodOutput)); err != nil {
		t.Fatal(err)
	}
	if got := read(); !slices.Equal(got, good) {
		t.Errorf("files of two passes: %q, want %q", got, good)
	}
	if !strings.Contains(logs.String(), "trpcgo: failed to write the generated files: ") || !strings.Contains(logs.String(), opts.zodOutput) {
		t.Errorf("logs do not name the file that cannot be written:\n%s", logs)
	}
	regenerateFromSource(opts)
	for i, content := range read() {
		if content == good[i] || content == "" {
			t.Errorf("file %d was not written once it could be:\n%s", i, content)
		}
	}
	if left, err := filepath.Glob(filepath.Join(out, "*", ".*")); err != nil || len(left) > 0 {
		t.Errorf("temporary files are left: %v, %v", left, err)
	}
}

// A pattern that never matched is likely wrong. One that did, and no longer
// does, is an edit.
func TestWatcherEmptiesItsFilesAfterTheLastProcedure(t *testing.T) {
	logs := captureLog(t)
	source := registration("watched", "get")
	dir, out := writeWatchAnalysisModule(t, source), t.TempDir()
	w := &devWatcher{watchOpts: watchOpts{
		dir: dir, patterns: []string{"."},
		output: filepath.Join(out, "router.ts"), zodOutput: filepath.Join(out, "zod.ts"), enumsOutput: filepath.Join(out, "enums.ts"),
	}}
	w.regenerate()
	if !strings.Contains(generatedFile(t, w.output), "get: $Query") || !strings.Contains(generatedFile(t, w.enumsOutput), "RoleEnum") {
		t.Fatalf("the first pass generated nothing, logs:\n%s", logs)
	}
	writeFile(t, filepath.Join(dir, "router.go"), strings.Replace(source, "\ttrpcgo.Must", "\t//trpcgo:skip\n\ttrpcgo.Must", 1))
	w.regenerate()
	if types := generatedFile(t, w.output); !strings.Contains(types, "export type AppRouter") || strings.Contains(types, "$Query<") {
		t.Errorf("types without a procedure:\n%s", types)
	}
	if _, err := os.Stat(w.zodOutput); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("schemas without a procedure: %v", err)
	}
	if enums := generatedFile(t, w.enumsOutput); enums == "" || strings.Contains(enums, "RoleEnum") {
		t.Errorf("enums without a procedure:\n%s", enums)
	}

	writeFile(t, w.output, "of a good client")
	logs.Reset()
	w = &devWatcher{watchOpts: w.watchOpts}
	for range 2 {
		w.regenerate()
	}
	if got := generatedFile(t, w.output); got != "of a good client" {
		t.Errorf("a pattern that matches nothing wrote:\n%s", got)
	}
	if got := strings.Count(logs.String(), "no procedure registrations found in ., keeping previous generated files"); got != 1 {
		t.Errorf("said %d times that nothing is registered, want once:\n%s", got, logs)
	}
}

// Rewriting a file with what it holds would trigger Vite HMR.
func TestWatcherLeavesFilesThatDoNotChange(t *testing.T) {
	logs := captureLog(t)
	source := registration("watched", "get")
	dir, out := writeWatchAnalysisModule(t, source), t.TempDir()
	opts := watchOpts{dir: dir, patterns: []string{"."}, output: filepath.Join(out, "router.ts"), zodOutput: filepath.Join(out, "zod.ts")}
	regenerateFromSource(opts)
	before, err := os.Stat(opts.zodOutput)
	if err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	writeFile(t, filepath.Join(dir, "router.go"), strings.NewReplacer("(string, error)", "(int, error)", `return "", nil`, "return 0, nil").Replace(source))
	regenerateFromSource(opts)
	after, err := os.Stat(opts.zodOutput)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("the schemas were replaced by the same ones")
	}
	if want := "trpcgo: types regenerated → " + opts.output + "\n"; !strings.HasSuffix(logs.String(), want) || strings.Contains(logs.String(), "zod schemas") {
		t.Errorf("logs = %q, want %q alone", logs, want)
	}
}

func TestWatchOpts(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	config := zodconfig.Config{TagName: "binding", Aliases: map[string]string{"name": "required"}}
	opts := NewRouter(
		WithTypeOutput(filepath.Join("gen", "router.ts")),
		WithZodOutput(filepath.Join("gen", "schemas.ts")),
		WithEnumsOutput(filepath.Join("gen", "enums.ts")),
		WithZodMini(true),
		WithExportTypes(true),
		WithStrictInput(false),
		WithZodValidation(config),
	).watchOpts(dir, []string{"./api"})
	config.Aliases["name"] = "max=1"
	want := watchOpts{
		dir:                   dir,
		patterns:              []string{"./api"},
		output:                filepath.Join(dir, "gen", "router.ts"),
		zodOutput:             filepath.Join(dir, "gen", "schemas.ts"),
		enumsOutput:           filepath.Join(dir, "gen", "enums.ts"),
		zodMini:               true,
		zodValidation:         zodconfig.Config{TagName: "binding", Aliases: map[string]string{"name": "required"}},
		zodAllowUnknownFields: true,
		exportTypes:           true,
	}
	if !reflect.DeepEqual(opts, want) {
		t.Errorf("options = %+v, want %+v", opts, want)
	}
}

func watchAnalysisFixtureDir(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "internal", "analysis", "testdata", name)
}

func writeWatchAnalysisModule(t *testing.T, source string) string {
	t.Helper()
	return modtest.Write(t, map[string]string{"go.mod": modtest.GoMod(t, "example.com/watched"), "router.go": source})
}

func TestAbsPath(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string // empty means check it became absolute
	}{
		{"empty", "", ""},
		{"already absolute", "/usr/local/bin", "/usr/local/bin"},
		{"relative", "gen/trpc.ts", ""}, // will be resolved to cwd + path
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := absPath(tt.input)
			if tt.want != "" {
				if got != tt.want {
					t.Errorf("absPath(%q) = %q, want %q", tt.input, got, tt.want)
				}
			} else if tt.input == "" {
				if got != "" {
					t.Errorf("absPath(%q) = %q, want empty", tt.input, got)
				}
			} else {
				// Relative input should become absolute.
				if !filepath.IsAbs(got) {
					t.Errorf("absPath(%q) = %q, expected absolute path", tt.input, got)
				}
			}
		})
	}
}

func TestWithWatchPackagesFiltersEmptyPatterns(t *testing.T) {
	r := NewRouter(WithWatchPackages("./internal/...", "", "./trpc"))

	want := []string{"./internal/...", "./trpc"}
	if len(r.opts.watchPackages) != len(want) {
		t.Fatalf("watchPackages = %v, want %v", r.opts.watchPackages, want)
	}
	for i := range want {
		if r.opts.watchPackages[i] != want[i] {
			t.Fatalf("watchPackages = %v, want %v", r.opts.watchPackages, want)
		}
	}
}

func TestWithWatchPackagesLeavesUnsetWhenOnlyEmpty(t *testing.T) {
	r := NewRouter(WithWatchPackages("", ""))
	if r.opts.watchPackages != nil {
		t.Fatalf("watchPackages = %v, want nil", r.opts.watchPackages)
	}
}

func TestRegenerateFromSourceWritesMiniZodWithTypedInputs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")
	zodOut := filepath.Join(dir, "schemas.ts")

	regenerateFromSource(watchOpts{
		dir:       watchAnalysisFixtureDir(t, "enhanced"),
		patterns:  []string{"."},
		output:    typesOut,
		zodOutput: zodOut,
		zodMini:   true,
	})

	typesData, err := os.ReadFile(typesOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(typesData), "$Mutation<CreateUserInput, User>") {
		t.Fatalf("types output missing user.create mutation:\n%s", string(typesData))
	}

	zodData, err := os.ReadFile(zodOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zodData), `import * as z from "zod/mini"`) {
		t.Fatalf("zod output is not Zod Mini:\n%s", zodData)
	}
	tstest.Run(t, map[string]string{"schemas.ts": string(zodData), "check.ts": `import { CreateUserInputSchema } from "./schemas";
const valid = { name: "Ada", email: "ada@example.com", tags: ["x"] };
CreateUserInputSchema.parse(valid);
if (CreateUserInputSchema.safeParse({ ...valid, email: "ada" }).success) throw new Error("invalid email accepted");
`}, "check.ts")
}

func TestRegenerateFromSourceWritesEnums(t *testing.T) {
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")
	enumsOut := filepath.Join(dir, "enums.ts")

	regenerateFromSource(watchOpts{
		dir:         watchAnalysisFixtureDir(t, "crosspkg"),
		patterns:    []string{"."},
		output:      typesOut,
		enumsOutput: enumsOut,
	})

	enumsData, err := os.ReadFile(enumsOut)
	if err != nil {
		t.Fatal(err)
	}
	enums := string(enumsData)
	for _, want := range []string{
		"export const RoleEnum = {",
		`viewer: "viewer",`,
		"export const StatusEnum = {",
		"} as const;",
	} {
		if !strings.Contains(enums, want) {
			t.Fatalf("enums output missing %q:\n%s", want, enums)
		}
	}

	if strings.Contains(enums, "DurationEnum") {
		t.Fatalf("stdlib Duration leaked an enum object:\n%s", enums)
	}

	typesData, err := os.ReadFile(typesOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(typesData), "export const") {
		t.Fatalf("runtime const leaked into the type-only file:\n%s", string(typesData))
	}
}

func TestRegenerateFromSourceEnumsHeaderOnlyWhenNoEnums(t *testing.T) {
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")
	enumsOut := filepath.Join(dir, "enums.ts")

	regenerateFromSource(watchOpts{
		dir:         watchAnalysisFixtureDir(t, "basic"),
		patterns:    []string{"."},
		output:      typesOut,
		enumsOutput: enumsOut,
	})

	data, err := os.ReadFile(enumsOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "export const") {
		t.Fatalf("basic fixture has no enums; file should be header-only:\n%s", string(data))
	}
}

func TestRegenerateFromSourceSkipsEnumsWhenOutputUnset(t *testing.T) {
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")
	enumsOut := filepath.Join(dir, "enums.ts")

	regenerateFromSource(watchOpts{
		dir:      watchAnalysisFixtureDir(t, "crosspkg"),
		patterns: []string{"."},
		output:   typesOut,
		// enumsOutput intentionally unset
	})

	if _, err := os.Stat(enumsOut); !os.IsNotExist(err) {
		t.Fatalf("enums file should not be written when output unset, stat err = %v", err)
	}
}

func TestRegenerateFromSourcePreservesFilesOnAnalysisError(t *testing.T) {
	logs := captureLog(t)
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")
	zodOut := filepath.Join(dir, "schemas.ts")
	if err := os.WriteFile(typesOut, []byte("existing types"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zodOut, []byte("existing zod"), 0o644); err != nil {
		t.Fatal(err)
	}

	regenerateFromSource(watchOpts{
		dir:       filepath.Join(dir, "missing"),
		patterns:  []string{"."},
		output:    typesOut,
		zodOutput: zodOut,
	})

	if got, err := os.ReadFile(typesOut); err != nil || string(got) != "existing types" {
		t.Fatalf("types output = %q, %v; want preserved", got, err)
	}
	if got, err := os.ReadFile(zodOut); err != nil || string(got) != "existing zod" {
		t.Fatalf("zod output = %q, %v; want preserved", got, err)
	}
	if !strings.Contains(logs.String(), "trpcgo: cannot generate from source, keeping previous generated files: loading packages: ") {
		t.Fatalf("preserved files and the reason were not logged, logs:\n%s", logs.String())
	}
}

// A client without the procedure would compile, so the watcher keeps the last
// complete one and says which registration it cannot read.
func TestRegenerateFromSourceKeepsFilesWhenARegistrationIsUnread(t *testing.T) {
	logs := captureLog(t)
	source := func(path string) string {
		return `package watched

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Input struct{ ID string }

func Setup(r *trpcgo.Router, name string) {
	get := func(context.Context, Input) (string, error) { return "", nil }
	trpcgo.MustQuery(r, "user.get", get)
	trpcgo.MustQuery(r, ` + path + `, get)
}
`
	}
	moduleDir := writeWatchAnalysisModule(t, source(`"user.list"`))
	dir := t.TempDir()
	opts := watchOpts{
		dir:         moduleDir,
		patterns:    []string{"."},
		output:      filepath.Join(dir, "router.ts"),
		zodOutput:   filepath.Join(dir, "schemas.ts"),
		enumsOutput: filepath.Join(dir, "enums.ts"),
	}
	regenerateFromSource(opts)
	read := func() map[string]string {
		files := make(map[string]string)
		for _, path := range []string{opts.output, opts.zodOutput, opts.enumsOutput} {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v, logs:\n%s", err, logs.String())
			}
			files[path] = string(data)
		}
		return files
	}
	good := read()
	if !strings.Contains(good[opts.output], "list: $Query<Input, string>") {
		t.Fatalf("the first pass generated no user.list:\n%s", good[opts.output])
	}

	if err := os.WriteFile(filepath.Join(moduleDir, "router.go"), []byte(source("name")), 0o644); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	regenerateFromSource(opts)
	if got := read(); !maps.Equal(got, good) {
		t.Errorf("the previous files changed: %v", got)
	}
	if want := "trpcgo: cannot generate from source, keeping previous generated files: "; !strings.Contains(logs.String(), want) {
		t.Errorf("logs do not contain %q:\n%s", want, logs.String())
	}
	if want := filepath.Join(moduleDir, "router.go") + ":14:22: the path is not a constant string: name"; !strings.Contains(logs.String(), want) {
		t.Errorf("logs do not contain %q:\n%s", want, logs.String())
	}
}

// The main package is often below the directory that the server starts in, which
// is what a watcher without patterns reads.
func TestWatcherSaysHowToNameThePackages(t *testing.T) {
	const hint = " (WithWatchPackages names the packages that register procedures)\n"
	for _, tc := range []struct{ name, file, source, want string }{
		{"no Go file", "srv/main.go", registration("main", "get"), "no Go files in {dir}" + hint},
		{"files for another system", "router.go", "//go:build ignore\n\npackage watched\n", "build constraints exclude all Go files in {dir}\n"},
		{"no procedure", "router.go", "package watched\n", "no procedure registrations found in ., keeping previous generated files" + hint},
		{"broken source", "router.go", "package watched\n\nvar x = y\n", "undefined: y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			dir := modtest.Write(t, map[string]string{tc.file: tc.source})
			regenerateFromSource(watchOpts{dir: dir, patterns: []string{"."}, output: filepath.Join(t.TempDir(), "router.ts")})
			want := strings.ReplaceAll(tc.want, "{dir}", dir)
			if !strings.Contains(logs.String(), want) || strings.Contains(logs.String(), "WithWatchPackages") != strings.HasSuffix(want, hint) {
				t.Errorf("logs = %q, want %q", logs, want)
			}
		})
	}
}

func TestWatcherLogsAWarningOnce(t *testing.T) {
	logs := captureLog(t)
	moduleDir := writeWatchAnalysisModule(t, "package watched\n\nimport _ \"example.com/watched/admin\"\n")
	if err := os.Mkdir(filepath.Join(moduleDir, "admin"), 0o755); err != nil {
		t.Fatal(err)
	}
	admin := `package admin

import (
	"context"

	"github.com/befabri/trpcgo"
)

func Register(r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "admin.get", func(context.Context) (string, error) { return "", nil })
}
`
	if err := os.WriteFile(filepath.Join(moduleDir, "admin", "admin.go"), []byte(admin), 0o644); err != nil {
		t.Fatal(err)
	}
	w := &devWatcher{watchOpts: watchOpts{dir: moduleDir, patterns: []string{"."}, output: filepath.Join(t.TempDir(), "router.ts")}}
	for range 3 {
		w.regenerate()
	}
	if got := strings.Count(logs.String(), "trpcgo: warning: example.com/watched/admin registers procedures"); got != 1 {
		t.Errorf("logged the warning %d times, want once:\n%s", got, logs)
	}
}

// A schema that fails to render holds back the types too: new types beside the
// previous schemas would type-check an app that validates with stale rules.
func TestRegenerateFromSourceKeepsTypesWhenZodFails(t *testing.T) {
	logs := captureLog(t)
	moduleDir := writeWatchAnalysisModule(t, `package watched

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Input struct {
	Name string `+"`json:\"name\" validate:\"dive\"`"+`
}

func Setup() *trpcgo.Router {
	r := trpcgo.NewRouter()
	trpcgo.MustQuery(r, "named", func(context.Context, Input) (string, error) { return "ok", nil })
	return r
}
`)
	outDir := t.TempDir()
	typesOut := filepath.Join(outDir, "router.ts")
	zodOut := filepath.Join(outDir, "schemas.ts")
	for path, data := range map[string]string{typesOut: "existing types", zodOut: "existing zod"} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	regenerateFromSource(watchOpts{dir: moduleDir, patterns: []string{"."}, output: typesOut, zodOutput: zodOut})

	for path, want := range map[string]string{typesOut: "existing types", zodOut: "existing zod"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q preserved", path, got, err, want)
		}
	}
	if !strings.Contains(logs.String(), "codegen failed, keeping previous generated files: zod schemas: ") || !strings.Contains(logs.String(), "Input.name") {
		t.Fatalf("failed render was not logged with its field, logs:\n%s", logs.String())
	}
}

func TestRegenerateFromSourceSkipsZodWhenOutputUnset(t *testing.T) {
	logs := captureLog(t)
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")

	regenerateFromSource(watchOpts{
		dir:      watchAnalysisFixtureDir(t, "enhanced"),
		patterns: []string{"."},
		output:   typesOut,
	})

	if data, err := os.ReadFile(typesOut); err != nil || !strings.Contains(string(data), "$Mutation<CreateUserInput, User>") {
		t.Fatalf("types output = %q, %v; want user.create mutation", data, err)
	}
	if strings.Contains(logs.String(), "zod schemas") {
		t.Fatalf("zod generation should be skipped when zod output is unset, logs:\n%s", logs.String())
	}
}

func TestRegenerateFromSourceRemovesStaleZodWhenNoTypedInputs(t *testing.T) {
	logs := captureLog(t)
	moduleDir := writeWatchAnalysisModule(t, `package watched

import (
	"context"

	"github.com/befabri/trpcgo"
)

func Setup() *trpcgo.Router {
	r := trpcgo.NewRouter()
	trpcgo.VoidQuery(r, "health", func(context.Context) (string, error) { return "ok", nil })
	return r
}
`)
	outDir := t.TempDir()
	typesOut := filepath.Join(outDir, "router.ts")
	zodOut := filepath.Join(outDir, "schemas.ts")
	if err := os.WriteFile(zodOut, []byte("stale zod"), 0o644); err != nil {
		t.Fatal(err)
	}

	regenerateFromSource(watchOpts{
		dir:       moduleDir,
		patterns:  []string{"."},
		output:    typesOut,
		zodOutput: zodOut,
	})

	if data, err := os.ReadFile(typesOut); err != nil || !strings.Contains(string(data), "$Query<void, string>") {
		t.Fatalf("types output = %q, %v; want health query", data, err)
	}
	if _, err := os.Stat(zodOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("zod file stat error = %v, want os.ErrNotExist", err)
	}
	if !strings.Contains(logs.String(), "removed "+zodOut+" (no typed inputs)") {
		t.Fatalf("stale zod removal was not logged, logs:\n%s", logs.String())
	}
}

func TestRegenerateFromSourceUsesValidationConfiguration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	opts := watchOpts{dir: filepath.Join(watchAnalysisFixtureDir(t, "basic"), "..", "..", "..", "..", "testdata", "validationconfig"), patterns: []string{"."}, output: filepath.Join(dir, "trpc.ts"), zodOutput: filepath.Join(dir, "schemas.ts"), zodAllowUnknownFields: true, zodValidation: zodconfig.Config{TagName: "binding", Aliases: map[string]string{"requiredText": "required,min=2", "afterStart": "gtfield=Start", "nonemptyList": "min=1,dive,required"}}}
	regenerateFromSource(opts)
	output, err := os.ReadFile(opts.zodOutput)
	if err != nil {
		t.Fatal(err)
	}
	contract, err := os.ReadFile(filepath.Join("testdata", "validationconfig", "contract.ts"))
	if err != nil {
		t.Fatal(err)
	}
	tstest.Run(t, map[string]string{"schemas.ts": string(output), "minimum.ts": "export const minimum = 2;\n", "contract.ts": string(contract)}, "contract.ts")
	beforeTypes, err := os.ReadFile(opts.output)
	if err != nil {
		t.Fatal(err)
	}
	opts.zodValidation.Aliases = map[string]string{"cycle": "cycle"}
	regenerateFromSource(opts)
	afterTypes, _ := os.ReadFile(opts.output)
	afterZod, _ := os.ReadFile(opts.zodOutput)
	if string(beforeTypes) != string(afterTypes) || string(output) != string(afterZod) {
		t.Fatal("invalid config replaced previous generated outputs")
	}
}

// The dev watcher rewrites the files the CLI wrote. Without the option, its
// first pass dropped the exported types the CLI's --export-types had put
// there.
func TestRegenerateFromSourceExportsTypes(t *testing.T) {
	dir := writeWatchAnalysisModule(t, `package watched

import (
	"context"

	"github.com/befabri/trpcgo"
)

type Job struct {
	ID string `+"`json:\"id\" validate:\"required\"`"+`
}

// JobUpdate reaches the browser over a socket, not through a procedure.
type JobUpdate struct {
	ID       string `+"`json:\"id\"`"+`
	Progress int    `+"`json:\"progress\" validate:\"min=0,max=100\"`"+`
}

func Register(r *trpcgo.Router) {
	trpcgo.MustMutation(r, "job.save", func(context.Context, Job) (Job, error) { return Job{}, nil })
}
`)
	generate := func(t *testing.T, dir string, export bool) (types, zod string) {
		t.Helper()
		out := t.TempDir()
		regenerateFromSource(watchOpts{
			dir:         dir,
			patterns:    []string{"."},
			output:      filepath.Join(out, "trpc.ts"),
			zodOutput:   filepath.Join(out, "zod.ts"),
			exportTypes: export,
		})
		typesData, err := os.ReadFile(filepath.Join(out, "trpc.ts"))
		if err != nil {
			t.Fatal(err)
		}
		zodData, err := os.ReadFile(filepath.Join(out, "zod.ts"))
		if err != nil {
			t.Fatal(err)
		}
		return string(typesData), string(zodData)
	}
	for _, export := range []bool{false, true} {
		types, zod := generate(t, dir, export)
		if !strings.Contains(types, "export type AppRouter") || !strings.Contains(zod, "export const JobSchema") {
			t.Fatalf("export types = %v: procedure types missing:\n%s\n%s", export, types, zod)
		}
		if strings.Contains(types, "export interface JobUpdate") != export || strings.Contains(zod, "export const JobUpdateSchema") != export {
			t.Errorf("export types = %v: JobUpdate in types = %v, in schemas = %v", export, strings.Contains(types, "export interface JobUpdate"), strings.Contains(zod, "export const JobUpdateSchema"))
		}
	}

	// A package without procedures generates its exported types alone, for a
	// frontend that has no tRPC package.
	types, zod := generate(t, watchAnalysisFixtureDir(t, "protocol"), true)
	if strings.Contains(types, "AppRouter") || strings.Contains(types, "@trpc/server") || !strings.Contains(types, "export interface ") {
		t.Errorf("types of a package without procedures:\n%s", types)
	}
	if !strings.Contains(zod, "Schema = ") {
		t.Errorf("schemas of a package without procedures:\n%s", zod)
	}

	// A package of generic types alone has declarations to write and no
	// schema, so the files of an earlier pass must not stay as they were.
	generics := writeWatchAnalysisModule(t, `package watched

type Box[T any] struct {
	Value T `+"`json:\"value\"`"+`
}
`)
	out := t.TempDir()
	typesOut, zodOut, enumsOut := filepath.Join(out, "trpc.ts"), filepath.Join(out, "zod.ts"), filepath.Join(out, "enums.ts")
	for _, path := range []string{typesOut, zodOut} {
		if err := os.WriteFile(path, []byte("// from an earlier pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Without the option the package has nothing to generate, which keeps
	// the files: source that lost its procedures is usually mid-edit.
	regenerateFromSource(watchOpts{dir: generics, patterns: []string{"."}, output: typesOut, zodOutput: zodOut, enumsOutput: enumsOut})
	if data, err := os.ReadFile(typesOut); err != nil || !strings.HasPrefix(string(data), "// from an earlier pass") {
		t.Errorf("types rewritten for a package with nothing to generate: %v\n%s", err, data)
	}
	regenerateFromSource(watchOpts{dir: generics, patterns: []string{"."}, output: typesOut, zodOutput: zodOut, enumsOutput: enumsOut, exportTypes: true})
	if data, err := os.ReadFile(typesOut); err != nil || !strings.Contains(string(data), "export interface Box<T>") {
		t.Errorf("types of a package of generic types: %v\n%s", err, data)
	}
	if _, err := os.Stat(zodOut); !os.IsNotExist(err) {
		t.Errorf("schemas of an earlier pass were kept: %v", err)
	}
	if _, err := os.Stat(enumsOut); err != nil {
		t.Errorf("enums file: %v", err)
	}
}

func TestRegenerateFromSourceWritesTypesAndZod(t *testing.T) {
	dir := t.TempDir()
	typesOut := filepath.Join(dir, "router.ts")
	zodOut := filepath.Join(dir, "schemas.ts")

	regenerateFromSource(watchOpts{
		dir:       watchAnalysisFixtureDir(t, "enhanced"),
		patterns:  []string{"."},
		output:    typesOut,
		zodOutput: zodOut,
	})

	typesData, err := os.ReadFile(typesOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(typesData), "export type AppRouter") {
		t.Fatalf("types output missing AppRouter:\n%s", typesData)
	}
	zodData, err := os.ReadFile(zodOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zodData), "Schema") {
		t.Fatalf("zod output missing schemas:\n%s", zodData)
	}
}

func TestRegenerateFromSourcePreservesExistingOnAnalyzeError(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "router.ts")
	old := []byte("old content")
	if err := os.WriteFile(out, old, 0o644); err != nil {
		t.Fatal(err)
	}

	regenerateFromSource(watchOpts{
		dir:      filepath.Join(dir, "missing"),
		patterns: []string{"."},
		output:   out,
	})

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(old) {
		t.Fatalf("output changed on analyze error: %q", got)
	}
}
