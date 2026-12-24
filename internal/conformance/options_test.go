package conformance

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/conformance/random"
	"github.com/befabri/trpcgo/internal/modtest"
)

var programs = flag.Int("programs", 64, "how many random programs with procedure options to check")

// TestRandomOptions checks that the analysis finds the output type that the
// router has, in programs nobody thought of. It may refuse a procedure whose
// options have several values or are hidden, but not be wrong about one. To run
// one program again, add its seed and -only with the number in its name.
func TestRandomOptions(t *testing.T) {
	t.Parallel()
	files := make(map[string]string)
	for name, source := range random.OptionPackages {
		files[name+"/"+name+".go"] = source
	}
	var names []string
	groups := make(map[random.OptionKind][]string)
	for i := range *programs {
		if *only < 0 || i == *only {
			name := fmt.Sprintf("p%d", i)
			names = append(names, name)
			source, kind := random.Options(*seed, i, name, modtest.Module)
			files[name+"/p.go"] = source
			groups[kind] = append(groups[kind], name)
		}
	}
	files["router/main.go"] = routerProgram(names)
	dir := modtest.Write(t, files)
	sent := routerTypes(t, dir)

	var checked, refused atomic.Int64
	check := func(t *testing.T, kind random.OptionKind, names []string) {
		t.Parallel()
		found, reasons := outputTypes(t, dir, names)
		for path, want := range sent {
			name, _, _ := strings.Cut(path, ".")
			if !slices.Contains(names, name) {
				continue
			}
			got, known := found[path]
			switch {
			case reasons[path] != "":
				if refused.Add(1); kind == random.Known {
					t.Errorf("nothing hides an option of this procedure:\n%s in\n%s", reasons[path], files[name+"/p.go"])
				}
			case !known:
				t.Errorf("%s is not among what the analysis finds in\n%s", path, files[name+"/p.go"])
			default:
				if checked.Add(1); got != want {
					t.Errorf("%s sends %s, and the analysis finds %s in\n%s", path, want, got, files[name+"/p.go"])
				}
			}
		}
		// One that refuses everything is never wrong.
		if len(reasons) > 100 && len(found) < len(reasons)/4 {
			t.Errorf("the analysis refuses %d procedures and knows %d", len(reasons), len(found))
		}
	}
	t.Run("programs", func(t *testing.T) {
		for kind, names := range groups {
			if kind != random.Alone {
				t.Run(fmt.Sprint("kind", kind), func(t *testing.T) { check(t, kind, names) })
				continue
			}
			for _, name := range names {
				t.Run(name, func(t *testing.T) { check(t, kind, []string{name}) })
			}
		}
	})
	t.Logf("%d procedures checked, %d refused, seed %d", checked.Load(), refused.Load(), *seed)
}

// routerProgram returns a program that prints the output type of every procedure
// that the packages register and that can be called, by path.
func routerProgram(packages []string) string {
	var imports, setups strings.Builder
	for _, name := range packages {
		fmt.Fprintf(&imports, "\t%q\n", modtest.Module+"/"+name)
		fmt.Fprintf(&setups, "\t\t%s.Setup,\n", name)
	}
	return `package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"

	"github.com/befabri/trpcgo"
` + imports.String() + `)

func main() {
	log.SetOutput(io.Discard)
	types := make(map[string]string)
	for _, setup := range []func(*trpcgo.Router){
` + setups.String() + `	} {
		r := trpcgo.NewRouter()
		setup(r)
		for path, entry := range r.BuildProcedureMap().All() {
			if _, err := r.RawCall(context.Background(), path, nil); err == nil {
				types[path] = entry.OutputType().String()
			}
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(types); err != nil {
		panic(err)
	}
}
`
}

func routerTypes(t *testing.T, dir string) map[string]string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "run", "./router")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	output, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w\n%s", err, bytes.TrimSpace(exit.Stderr))
		}
		t.Fatalf("running the random programs: %v", err)
	}
	sent := make(map[string]string)
	if err := json.Unmarshal(output, &sent); err != nil {
		t.Fatal(err)
	}
	for path, typ := range sent {
		sent[path] = plain(typ)
	}
	return sent
}

// outputTypes returns the output types that the analysis finds in the packages of
// dir with the given names, by path, and why it refuses the other procedures.
func outputTypes(t *testing.T, dir string, names []string) (found, reasons map[string]string) {
	t.Helper()
	patterns := make([]string, len(names))
	for i, name := range names {
		patterns[i] = "./" + name
	}
	reasons = make(map[string]string)
	result, err := analysis.Analyze(patterns, dir, analysis.Options{})
	if err != nil {
		for _, match := range regexp.MustCompile(`(?m)^\s.*: the (?:options|types) of "((\w+)\.\w+)" (?:may hold|depend).*`).FindAllStringSubmatch(err.Error(), -1) {
			reasons[match[1]] = match[0]
			file := filepath.Join(dir, match[2], "p.go")
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			source = bytes.Replace(source, []byte("/*"+match[1]+"*/"), []byte("//trpcgo:skip"), 1)
			if err := os.WriteFile(file, source, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if len(reasons) > 0 {
			result, err = analysis.Analyze(patterns, dir, analysis.Options{})
		}
		if err != nil {
			t.Fatalf("the analysis fails, seed %d: %v", *seed, err)
		}
	}
	found = make(map[string]string, len(result.Procedures))
	for _, p := range result.Procedures {
		found[p.Path] = plain(types.TypeString(types.Unalias(p.OutputType), nil))
	}
	return found, reasons
}

// plain returns the name of a type as go/types or reflect writes it with the last
// element of each package and without the alias in it. Until Go 1.27, go/types
// wrote the empty interface as any.
func plain(typ string) string {
	typ = regexp.MustCompile(`[\w.-]+/`).ReplaceAllString(typ, "")
	typ = regexp.MustCompile(`\w+\.ID\b`).ReplaceAllString(typ, "string")
	return strings.NewReplacer("interface {}", "any", "interface{}", "any").Replace(typ)
}

// The plain name of a type is the same from both sides.
func TestPlainTypeNames(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]string{
		"example.test/api/p3.Box[[]example.test/api/p3.User]": "p3.Box[[]p3.User]",
		"p3.Box[[]example.test/api/p3.User]":                  "p3.Box[[]p3.User]",
		"example.test/api/p3.Box[example.test/api/p3.ID]":     "p3.Box[string]",
		"interface {}": "any",
		"interface{}":  "any",
		"[]string":     "[]string",
	} {
		if got := plain(typ); got != want {
			t.Errorf("plain(%q) = %q, want %q", typ, got, want)
		}
	}
}
