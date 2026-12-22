package conformance

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/conformance/judge"
	"github.com/befabri/trpcgo/internal/tstest"
	"github.com/befabri/trpcgo/internal/typemap"
)

// A failure is a disagreement between the files of a generator and the
// server.
type failure struct {
	typ       string
	generator string // "cli" or "runtime"
	kind      string
	json      string // the JSON text it is about, if any
	detail    string
}

func (f failure) String() string {
	s := fmt.Sprintf("%s (%s): %s", f.typ, f.generator, f.kind)
	if f.json != "" {
		s += "\n\tJSON: " + f.json
	}
	if f.detail != "" {
		s += "\n\t" + f.detail
	}
	return s
}

const (
	noGeneration   = "generation fails"
	noCompile      = "the generated files do not compile"
	noSchema       = "no schema is exported for the type"
	unlikeEach     = "the CLI and the runtime generator write different types"
	unlikeOutput   = "Go sends JSON that the generated type does not allow"
	unlikeInput    = "a parsed value is not assignable to the procedure input"
	acceptsTooFew  = "the generated type and the server accept JSON that the schema rejects"
	acceptsTooMuch = "the schema accepts JSON that the server rejects"
)

// brokenRule starts the reason of a value that decodes and breaks a rule.
const brokenRule = "trpc error BAD_REQUEST: input validation failed"

var generators = []string{"cli", "runtime"}

// check compares the reports with the files of the runtime generator, which
// judge.Run wrote to dir, and with those of the CLI, which it generates from
// the package at pkg.
//
// answer asks the server about JSON that only the schemas write: what they
// return for a text is what a client sends.
func check(t *testing.T, dir, pkg string, reports []judge.Report, answer func([]judge.Question) []judge.Case) []failure {
	t.Helper()
	reports = slices.DeleteFunc(slices.Clone(reports), func(r judge.Report) bool { return r.Refused != "" })
	modules := tstest.ModulesDir(t)
	if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	var failures []failure
	generated := make(map[[2]string]bool)
	failed := generateStatic(t, dir, pkg, reports)
	for _, report := range reports {
		for generator, message := range map[string]string{"cli": failed[report.Name], "runtime": report.GenerationError} {
			if message != "" {
				failures = append(failures, failure{report.Name, generator, noGeneration, "", message})
				continue
			}
			generated[[2]string{report.Name, generator}] = true
		}
	}

	allowed, more := compile(t, dir, modules, reports, generated)
	failures = append(failures, more...)
	accepted, more := parseAll(t, dir, reports, generated)
	failures = append(failures, more...)
	answers := make(map[judge.Question]judge.Case)
	var questions []judge.Question
	for _, report := range reports {
		for _, generator := range generators {
			for _, results := range accepted[report.Name+"/"+generator] {
				for _, result := range results {
					q := judge.Question{Name: report.Name, JSON: result.Output}
					if _, asked := answers[q]; !asked && q.JSON != "" {
						answers[q] = judge.Case{}
						questions = append(questions, q)
					}
				}
			}
		}
	}
	for i, c := range answer(questions) {
		answers[questions[i]] = c
	}

	for _, report := range reports {
		for _, generator := range generators {
			if !generated[[2]string{report.Name, generator}] {
				continue
			}
			for i, c := range report.Cases {
				allows := allowed[key(report.Name, generator, i)]
				// A value that breaks its own rules is not one the type
				// describes: required makes a field present.
				if c.Sent && !allows.output && !strings.HasPrefix(c.Reason, brokenRule) {
					failures = append(failures, failure{report.Name, generator, unlikeOutput, c.JSON, allows.why})
				}
				for style, results := range accepted[report.Name+"/"+generator] {
					if results == nil || c.Exact {
						continue // reported by parseAll, or no input
					}
					sent, about := c, ""
					if output := results[i].Output; output != "" {
						sent, about = answers[judge.Question{Name: report.Name, JSON: output}], " about the parsed value "+output
					}
					switch {
					case results[i].Issues == "" && !sent.Accepted && !sent.Own:
						failures = append(failures, failure{report.Name, generator, acceptsTooMuch, c.JSON, style + ": the server says " + sent.Reason + about})
					case results[i].Issues != "" && c.Accepted && allows.input:
						failures = append(failures, failure{report.Name, generator, acceptsTooFew, c.JSON, style + ": the schema says " + results[i].Issues})
					}
				}
			}
		}
	}
	oneWay := make(map[string]bool)
	for _, report := range reports {
		oneWay[report.Name] = report.OneWay
	}
	failures = slices.DeleteFunc(failures, func(f failure) bool {
		return oneWay[f.typ] && (f.kind == unlikeInput || f.kind == acceptsTooFew)
	})
	slices.SortStableFunc(failures, func(a, b failure) int {
		return strings.Compare(a.typ+a.generator+a.kind, b.typ+b.generator+b.kind)
	})
	return failures
}

func key(name, generator string, i int) string { return name + "/" + generator + "/" + strconv.Itoa(i) }

// generateStatic writes the files the CLI generates for each type on its own,
// so that one type cannot hide what another breaks, and returns the errors by
// type.
func generateStatic(t *testing.T, dir, pkg string, reports []judge.Report) map[string]string {
	t.Helper()
	result, err := analysis.Analyze([]string{"."}, pkg, analysis.Options{ExportedTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	failed := make(map[string]string)
	for _, report := range reports {
		i := slices.IndexFunc(result.ExportedTypes, func(e analysis.ExportedType) bool { return e.Name == report.Name })
		if i < 0 {
			t.Fatalf("%s declares no type %s", pkg, report.Name)
		}
		typ := result.ExportedTypes[i].Type
		alone := *result
		alone.ExportedTypes = nil
		alone.Procedures = []analysis.Procedure{{Path: judge.Procedure, Type: "query", InputType: typ, OutputType: typ}}
		if err := writeStatic(filepath.Join(dir, report.Name, "cli"), &alone); err != nil {
			failed[report.Name] = err.Error()
		}
	}
	return failed
}

func writeStatic(dir string, result *analysis.Result) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	write := func(name string, generate func(*strings.Builder) error) error {
		var b strings.Builder
		if err := generate(&b); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, name), []byte(b.String()), 0o644)
	}
	gen := codegen.Prepare(result, result.TypeMetas, nil)
	if err := write(judge.Files.Types, func(b *strings.Builder) error { return codegen.WriteAppRouter(b, gen.Procs, gen.Defs) }); err != nil {
		return err
	}
	for name, style := range map[string]typemap.ZodStyle{judge.Files.Zod: typemap.ZodStandard, judge.Files.ZodMini: typemap.ZodMini} {
		if err := write(name, func(b *strings.Builder) error {
			return codegen.WriteZodSchemas(b, gen.Procs, gen.Defs, style, codegen.ZodOptions{})
		}); err != nil {
			return err
		}
	}
	return nil
}

// allowance is what the generated TypeScript types say about one JSON text.
type allowance struct {
	input, output bool
	why           string // the compiler's message when output is false
}

// constantKeys are the inputs with a map whose key type has constants. Only the
// CLI reads those, and it writes a Partial record that lists them.
var constantKeys = map[string]bool{"RoleInput": true, "ConstantKeysInput": true, "Stamp3Input": true}

// sameTypes holds the types of the CLI against those of the runtime generator.
const sameTypes = `import type { RouterInputs as CLI } from './trpc';
import type { RouterInputs as Runtime } from '../runtime/trpc';
export const toRuntime: Runtime['echo'] = null! as CLI['echo'];
export const toCLI: CLI['echo'] = null! as Runtime['echo'];
`

var diagnosticLine = regexp.MustCompile(`^(\S+)/(cli|runtime)/([a-z]+)\.ts\((\d+),\d+\): error (.*)`)

// compile type-checks the generated files and every JSON text as a literal of
// the procedure's types, in one program. Each text stands on two lines, so a
// line of the compiler's output tells which text it rejects.
func compile(t *testing.T, dir, modules string, reports []judge.Report, generated map[[2]string]bool) (map[string]allowance, []failure) {
	t.Helper()
	const header = `import type { RouterInputs, RouterOutputs } from './trpc';
import type * as std from './zod';
import type * as mini from './zodmini';
import type { core } from 'zod';
`
	const parsedLine = 5 // and the next, one for each style
	const firstLine = 7
	var files []string
	for _, report := range reports {
		for _, generator := range generators {
			if !generated[[2]string{report.Name, generator}] {
				continue
			}
			var b strings.Builder
			b.WriteString(header)
			for _, style := range []string{"std", "mini"} {
				fmt.Fprintf(&b, "export const %sParsed: RouterInputs['echo'] = null! as core.output<typeof %s.%sSchema>;\n", style, style, report.Name)
			}
			for i, c := range report.Cases {
				literal := typeScriptLiteral(c.JSON)
				fmt.Fprintf(&b, "export const i%d: RouterInputs['echo'] = %s;\nexport const o%d: RouterOutputs['echo'] = %s;\n", i, literal, i, literal)
			}
			path := filepath.Join(report.Name, generator, "check.ts")
			if err := os.WriteFile(filepath.Join(dir, path), []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
			files = append(files, path)
		}
		if generated[[2]string{report.Name, "cli"}] && generated[[2]string{report.Name, "runtime"}] && !constantKeys[report.Name] {
			path := filepath.Join(report.Name, "cli", "same.ts")
			if err := os.WriteFile(filepath.Join(dir, path), []byte(sameTypes), 0o644); err != nil {
				t.Fatal(err)
			}
			files = append(files, path)
		}
	}
	args := append([]string{"--noEmit", "--strict", "--skipLibCheck", "--target", "ES2022", "--module", "ES2022", "--moduleResolution", "bundler", "--pretty", "false"}, tstest.UnusedFlags...)
	// The files are too many for a command line.
	if err := os.WriteFile(filepath.Join(dir, "files.rsp"), []byte(strings.Join(append(args, files...), "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), tstest.Compiler(modules), "@files.rsp")
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()

	allowed := make(map[string]allowance)
	for _, report := range reports {
		for _, generator := range generators {
			for i := range report.Cases {
				allowed[key(report.Name, generator, i)] = allowance{input: true, output: true}
			}
		}
	}
	var failures []failure
	reported := make(map[[2]string]bool)
	diagnostics := 0
	for line := range strings.Lines(string(output)) {
		match := diagnosticLine.FindStringSubmatch(line)
		if match == nil {
			continue // the rest of a message
		}
		diagnostics++
		name, generator, file := match[1], match[2], match[3]
		number, _ := strconv.Atoi(match[4])
		message := strings.TrimSpace(match[5])
		switch {
		case file == "same":
			failures = append(failures, failure{name, generator, unlikeEach, "", message})
		case file != "check" || number < parsedLine:
			if at := [2]string{name, generator}; !reported[at] {
				reported[at] = true
				failures = append(failures, failure{name, generator, noCompile, "", fmt.Sprintf("%s.ts:%d %s", file, number, message)})
			}
		case number < firstLine:
			kind := unlikeInput
			if strings.Contains(message, "does not exist on type 'typeof import(") {
				kind = noSchema
			}
			failures = append(failures, failure{name, generator, kind, "", message})
		default:
			i := (number - firstLine) / 2
			at := key(name, generator, i)
			allows := allowed[at]
			if (number-firstLine)%2 == 0 {
				allows.input = false
			} else {
				allows.output, allows.why = false, message
			}
			allowed[at] = allows
		}
	}
	if err != nil && diagnostics == 0 {
		t.Fatalf("tsc: %v\n%s", err, output)
	}
	return allowed, failures
}

var protoKey = regexp.MustCompile(`"(?:[^"\\]|\\.)*"(:?)`)

// typeScriptLiteral returns JSON as a TypeScript expression of the same
// value. In an object literal a plain __proto__ sets the prototype.
func typeScriptLiteral(text string) string {
	return protoKey.ReplaceAllStringFunc(text, func(s string) string {
		if s == `"__proto__":` {
			return `["__proto__"]:`
		}
		return s
	})
}

// parsed is what a schema says about a text.
type parsed struct {
	Issues string // "" when it accepts the text
	Output string // the value it returns, where that is not the text's own
}

const parseScript = `
import { readFileSync, writeFileSync } from 'node:fs';
type Job = { module: string; schema: string; texts: string[] };
const jobs: Job[] = JSON.parse(readFileSync('jobs.json', 'utf8'));
type Parsed = { Issues: string; Output: string };
const out: (Parsed[] | string)[] = [];
for (const job of jobs) {
  try {
    const schema = (await import(job.module))[job.schema];
    if (!schema) { out.push(''); continue; } // the compiler reports it
    out.push(job.texts.map((text) => {
      const input = JSON.stringify(JSON.parse(text));
      const result = schema.safeParse(JSON.parse(text));
      if (!result.success) return { Issues: JSON.stringify(result.error.issues).slice(0, 400), Output: '' };
      const output = JSON.stringify(result.data);
      return { Issues: '', Output: output === input ? '' : output };
    }));
  } catch (error) {
    out.push(String(error));
  }
}
writeFileSync('results.json', JSON.stringify(out));
`

// parseAll parses every JSON text with every schema in one process. It
// returns, by type and generator and then by style, what the schema says
// about each text.
func parseAll(t *testing.T, dir string, reports []judge.Report, generated map[[2]string]bool) (map[string]map[string][]parsed, []failure) {
	t.Helper()
	type job struct {
		Module string   `json:"module"`
		Schema string   `json:"schema"`
		Texts  []string `json:"texts"`
		at     string
		style  string
		report judge.Report
	}
	var jobs []job
	styles := map[string]string{"zod": judge.Files.Zod, "zod/mini": judge.Files.ZodMini}
	for _, report := range reports {
		texts := make([]string, len(report.Cases))
		for i, c := range report.Cases {
			texts[i] = c.JSON
		}
		for _, generator := range generators {
			if !generated[[2]string{report.Name, generator}] {
				continue
			}
			for _, style := range slices.Sorted(maps.Keys(styles)) {
				jobs = append(jobs, job{"./" + report.Name + "/" + generator + "/" + styles[style], report.Name + "Schema", texts, report.Name + "/" + generator, style, report})
			}
		}
	}
	data, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"jobs.json": data, "parse.mts": []byte(parseScript)} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := tstest.Script(t.Context(), dir, "parse.mts")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("parsing with the generated schemas: %v\n%s", err, output)
	}
	var raw []json.RawMessage
	if data, err = os.ReadFile(filepath.Join(dir, "results.json")); err == nil {
		err = json.Unmarshal(data, &raw)
	}
	if err != nil || len(raw) != len(jobs) {
		t.Fatalf("reading the results: %v", err)
	}
	results := make(map[string]map[string][]parsed)
	var failures []failure
	for i, job := range jobs {
		if results[job.at] == nil {
			results[job.at] = make(map[string][]parsed)
		}
		var verdicts []parsed
		if err := json.Unmarshal(raw[i], &verdicts); err != nil {
			var message string
			if _ = json.Unmarshal(raw[i], &message); message == "" {
				continue
			}
			_, generator, _ := strings.Cut(job.at, "/")
			failures = append(failures, failure{job.report.Name, generator, noCompile, "", job.style + ": " + message})
		}
		results[job.at][job.style] = verdicts
	}
	return results, failures
}
