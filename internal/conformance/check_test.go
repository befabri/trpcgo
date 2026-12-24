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

// A failure is a disagreement between the generated files and the server.
type failure struct {
	typ    string
	kind   string
	json   string // the JSON text it is about, if any
	detail string
}

func (f failure) String() string {
	s := fmt.Sprintf("%s: %s", f.typ, f.kind)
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
	unlikeOutput   = "Go sends JSON that the generated type does not allow"
	tooNarrow      = "the generated type leaves out what Go sends"
	tooWide        = "the generated type allows what Go does not send"
	unlikeInput    = "a parsed value is not assignable to the procedure input"
	acceptsTooFew  = "the generated type and the server accept JSON that the schema rejects"
	acceptsTooMuch = "the schema accepts JSON that the server rejects"
)

// brokenRule starts the reason of a value that decodes and breaks a rule.
const brokenRule = "trpc error BAD_REQUEST: input validation failed"

// check compares the reports with the files of the CLI, which it generates in
// dir from the package at pkg.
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
	reports, failures := generate(t, dir, pkg, reports)
	allowed, more := compile(t, dir, modules, reports)
	failures = append(failures, more...)
	accepted, more := parseAll(t, dir, reports)
	failures = append(failures, more...)
	answers := make(map[judge.Question]judge.Case)
	var questions []judge.Question
	for _, report := range reports {
		for _, results := range accepted[report.Name] {
			for _, result := range results {
				q := judge.Question{Name: report.Name, JSON: result.Output}
				if _, asked := answers[q]; !asked && q.JSON != "" {
					answers[q] = judge.Case{}
					questions = append(questions, q)
				}
			}
		}
	}
	for i, c := range answer(questions) {
		answers[questions[i]] = c
	}

	for _, report := range reports {
		for i, c := range report.Cases {
			allows := allowed[key(report.Name, i)]
			// A value that breaks its own rules is not one the type
			// describes: required makes a field present.
			if c.Sent && !allows.output && !strings.HasPrefix(c.Reason, brokenRule) {
				failures = append(failures, failure{report.Name, unlikeOutput, c.JSON, allows.why})
			}
			for style, results := range accepted[report.Name] {
				if results == nil || c.Exact {
					continue // reported by parseAll, or no input
				}
				sent, about := c, ""
				if output := results[i].Output; output != "" {
					sent, about = answers[judge.Question{Name: report.Name, JSON: output}], " about the parsed value "+output
				}
				switch {
				case results[i].Issues == "" && !sent.Accepted && !sent.Own:
					failures = append(failures, failure{report.Name, acceptsTooMuch, c.JSON, style + ": the server says " + sent.Reason + about})
				case results[i].Issues != "" && c.Accepted && allows.input:
					failures = append(failures, failure{report.Name, acceptsTooFew, c.JSON, style + ": the schema says " + results[i].Issues})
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
		return strings.Compare(a.typ+a.kind, b.typ+b.kind)
	})
	return failures
}

func key(name string, i int) string { return name + "/" + strconv.Itoa(i) }

// The files generated for one type.
const (
	typesFile   = "trpc.ts"
	zodFile     = "zod.ts"
	zodMiniFile = "zodmini.ts"
)

// generate writes the files of each type on its own, so that one type cannot
// hide what another breaks. It returns the reports of the types that have files.
func generate(t *testing.T, dir, pkg string, reports []judge.Report) ([]judge.Report, []failure) {
	t.Helper()
	result, err := analysis.Analyze([]string{"."}, pkg, analysis.Options{ExportedTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	var generated []judge.Report
	var failures []failure
	for _, report := range reports {
		i := slices.IndexFunc(result.ExportedTypes, func(e analysis.ExportedType) bool { return e.Name == report.Name })
		if i < 0 {
			t.Fatalf("%s declares no type %s", pkg, report.Name)
		}
		typ := result.ExportedTypes[i].Type
		alone := *result
		alone.ExportedTypes = nil
		alone.Procedures = []analysis.Procedure{{Path: judge.Procedure, Type: "query", InputType: typ, OutputType: typ}}
		if err := writeFiles(filepath.Join(dir, report.Name), &alone); err != nil {
			failures = append(failures, failure{report.Name, noGeneration, "", err.Error()})
			continue
		}
		generated = append(generated, report)
	}
	return generated, failures
}

func writeFiles(dir string, result *analysis.Result) (err error) {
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
	gen := codegen.Prepare(result, nil)
	if err := write(typesFile, func(b *strings.Builder) error { return codegen.WriteAppRouter(b, gen.Procs, gen.Defs) }); err != nil {
		return err
	}
	for name, style := range map[string]typemap.ZodStyle{zodFile: typemap.ZodStandard, zodMiniFile: typemap.ZodMini} {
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

var diagnosticLine = regexp.MustCompile(`^(\S+)/([a-z]+)\.ts\((\d+),\d+\): error (.*)`)

// compile type-checks the generated files and every JSON text as a literal of
// the procedure's types, in one program. Each text stands on two lines, so a
// line of the compiler's output tells which text it rejects.
func compile(t *testing.T, dir, modules string, reports []judge.Report) (map[string]allowance, []failure) {
	t.Helper()
	const header = `import type { RouterInputs, RouterOutputs } from './trpc';
import type * as std from './zod';
import type * as mini from './zodmini';
import type { core } from 'zod';
`
	const parsedLine = 7 // and the next, one for each style
	const leastLine, mostLine = 9, 10
	const firstLine = 11
	var files []string
	for _, report := range reports {
		var b strings.Builder
		b.WriteString(header)
		fmt.Fprintf(&b, "declare namespace Least { %s }\ndeclare namespace Most { %s }\n", report.Least, report.Most)
		for _, style := range []string{"std", "mini"} {
			fmt.Fprintf(&b, "export const %sParsed: RouterInputs['echo'] = null! as core.output<typeof %s.%sSchema>;\n", style, style, report.Name)
		}
		b.WriteString("export const least: RouterInputs['echo'] = null! as Least.Value;\nexport const most: Most.Value = null! as RouterInputs['echo'];\n")
		for i, c := range report.Cases {
			literal := typeScriptLiteral(c.JSON)
			fmt.Fprintf(&b, "export const i%d: RouterInputs['echo'] = %s;\nexport const o%d: RouterOutputs['echo'] = %s;\n", i, literal, i, literal)
		}
		path := filepath.Join(report.Name, "check.ts")
		if err := os.WriteFile(filepath.Join(dir, path), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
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
		for i := range report.Cases {
			allowed[key(report.Name, i)] = allowance{input: true, output: true}
		}
	}
	var failures []failure
	reported := make(map[string]bool)
	diagnostics := 0
	explained := false // The lines after the message say where the types differ.
	for line := range strings.Lines(string(output)) {
		match := diagnosticLine.FindStringSubmatch(line)
		if match == nil {
			if explained {
				failures[len(failures)-1].detail += "\n\t" + strings.TrimSpace(line)
			}
			continue
		}
		diagnostics++
		explained = false
		name, file := match[1], match[2]
		number, _ := strconv.Atoi(match[3])
		message := strings.TrimSpace(match[4])
		switch {
		case file != "check" || number < parsedLine:
			if !reported[name] {
				reported[name] = true
				failures = append(failures, failure{name, noCompile, "", fmt.Sprintf("%s.ts:%d %s", file, number, message)})
			}
		case number == leastLine:
			failures = append(failures, failure{name, tooNarrow, "", message})
			explained = true
		case number == mostLine:
			failures = append(failures, failure{name, tooWide, "", message})
			explained = true
		case number < leastLine:
			kind := unlikeInput
			if strings.Contains(message, "does not exist on type 'typeof import(") {
				kind = noSchema
			}
			failures = append(failures, failure{name, kind, "", message})
		default:
			i := (number - firstLine) / 2
			at := key(name, i)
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
// returns, by type and then by style, what the schema says about each text.
func parseAll(t *testing.T, dir string, reports []judge.Report) (map[string]map[string][]parsed, []failure) {
	t.Helper()
	type job struct {
		Module string   `json:"module"`
		Schema string   `json:"schema"`
		Texts  []string `json:"texts"`
		name   string
		style  string
	}
	var jobs []job
	styles := map[string]string{"zod": zodFile, "zod/mini": zodMiniFile}
	for _, report := range reports {
		texts := make([]string, len(report.Cases))
		for i, c := range report.Cases {
			texts[i] = c.JSON
		}
		for _, style := range slices.Sorted(maps.Keys(styles)) {
			jobs = append(jobs, job{"./" + report.Name + "/" + styles[style], report.Name + "Schema", texts, report.Name, style})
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
		if results[job.name] == nil {
			results[job.name] = make(map[string][]parsed)
		}
		var verdicts []parsed
		if err := json.Unmarshal(raw[i], &verdicts); err != nil {
			var message string
			if _ = json.Unmarshal(raw[i], &message); message == "" {
				continue
			}
			failures = append(failures, failure{job.name, noCompile, "", job.style + ": " + message})
		}
		results[job.name][job.style] = verdicts
	}
	return results, failures
}
