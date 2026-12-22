package conformance

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/conformance/judge"
	"github.com/befabri/trpcgo/internal/conformance/random"
)

var (
	seed  = flag.Uint64("seed", 1, "seed of the random types")
	count = flag.Int("types", 300, "how many random types to check")
	only  = flag.Int("only", -1, "check the random type with this index alone")
)

// TestRandomTypes checks types nobody thought of. CI runs the default seed,
// and the weekly workflow a new one with more types. A failure prints how to
// run its type again, and the smallest type that fails in the same way.
func TestRandomTypes(t *testing.T) {
	var programs []*random.Program
	for i := range *count {
		if *only < 0 || i == *only {
			programs = append(programs, random.Generate(*seed, i))
		}
	}
	if *only >= *count {
		programs = append(programs, random.Generate(*seed, *only))
	}
	const batch = 150 // types in one Go package
	const shrunk = 5  // failures worth the time to shrink
	failed := 0
	for list := range slices.Chunk(programs, batch) {
		for i, failures := range runPrograms(t, list) {
			if len(failures) == 0 {
				continue
			}
			p, f := list[i], failures[0]
			replay := fmt.Sprintf("Replay with: go test -run TestRandomTypes . -seed %d -only %d", p.Seed, p.Index)
			if failed++; failed > shrunk {
				t.Errorf("%d disagreements about a random type. %s\n%v", len(failures), replay, f)
				continue
			}
			smallest, left := shrink(t, p, f)
			t.Errorf("%d disagreements about a random type. %s\n\n%s\nThe smallest type that still fails:\n\n%s\n%v",
				len(failures), replay, p.Source("Input"), smallest.Source("Input"), left)
		}
	}
}

// shrink returns the smallest program it finds that fails as p does, one part
// less at a time, with its failure.
func shrink(t *testing.T, p *random.Program, f failure) (*random.Program, failure) {
	const candidates = 60
	for {
		list := random.Smaller(p)
		found := false
		for tries := range slices.Chunk(list, candidates) {
			for i, failures := range runPrograms(t, tries) {
				if at := slices.IndexFunc(failures, func(g failure) bool { return g.kind == f.kind && g.generator == f.generator }); at >= 0 {
					p, f, found = tries[i], failures[at], true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			return p, f
		}
	}
}

// runPrograms compiles the programs into one Go package, judges them and
// returns the failures of each.
func runPrograms(t *testing.T, programs []*random.Program) [][]failure {
	t.Helper()
	pkg, out := t.TempDir(), t.TempDir()
	var source, types strings.Builder
	names := make(map[string]int, len(programs))
	for i, p := range programs {
		name := fmt.Sprintf("R%d", i)
		names[name] = i
		source.WriteString(p.Source(name) + "\n")
		fmt.Fprintf(&types, "\t\tjudge.Of[%s](),\n", name)
	}
	var file strings.Builder
	file.WriteString("package main\n\nimport (\n\t\"github.com/befabri/trpcgo/internal/conformance/judge\"\n")
	for _, name := range random.Used(source.String()) {
		fmt.Fprintf(&file, "\t%q\n", random.Imports[name])
	}
	// inputs sets the values of the types it knows.
	if !strings.Contains(source.String(), "inputs.") {
		fmt.Fprintf(&file, "\t_ %q\n", random.Imports["inputs"])
	}
	fmt.Fprintf(&file, ")\n\nfunc main() {\n\tjudge.Main(\n%s\t)\n}\n\n%s", types.String(), source.String())
	writeModule(t, pkg, file.String())

	program := filepath.Join(pkg, "judge.exe")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir = pkg
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("running the random types: %v\n%s\n%s", err, output, file.String())
		}
	}
	run("go", "build", "-o", program, ".")
	run(program, out)
	var reports []judge.Report
	readJSON(t, filepath.Join(out, "reports.json"), &reports)
	answer := func(questions []judge.Question) []judge.Case {
		data, err := json.Marshal(questions)
		if err == nil {
			err = os.WriteFile(filepath.Join(out, "questions.json"), data, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		run(program, "answer", out)
		var answers []judge.Case
		readJSON(t, filepath.Join(out, "answers.json"), &answers)
		return answers
	}
	failures := make([][]failure, len(programs))
	for _, f := range check(t, out, pkg, reports, answer) {
		i := names[f.typ]
		failures[i] = append(failures[i], f)
	}
	return failures
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, into)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// writeModule writes a module beside this one, which may import the internal
// packages of trpcgo, with the versions this module uses.
func writeModule(t *testing.T, dir, source string) {
	t.Helper()
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	module, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	const self = "github.com/befabri/trpcgo/internal/conformance"
	mod := strings.Replace(string(module), "module "+self, "module "+self+"/generated", 1)
	mod = strings.Replace(mod, "=> ../..", "=> "+filepath.Join(here, "..", ".."), 1)
	mod += "\nrequire " + self + " v0.0.0-00010101000000-000000000000\n\nreplace " + self + " => " + here + "\n"
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"go.mod": mod, "go.sum": string(sum), "main.go": source} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
