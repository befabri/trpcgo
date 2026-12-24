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
	"strings"
	"sync"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/conformance/random"
	"github.com/befabri/trpcgo/internal/modtest"
)

var programs = flag.Int("programs", 32, "how many random programs with procedure options to check")

// TestRandomOptions checks that the analysis finds the output type that the
// router has, in programs nobody thought of. It may refuse a procedure whose
// options have several values or are hidden, but not be wrong about one. To run
// one program again, add its seed and -only with the number in its name.
func TestRandomOptions(t *testing.T) {
	t.Parallel()
	files, known := make(map[string]string), make(map[string]bool)
	for name, source := range random.OptionPackages {
		files[name+"/"+name+".go"] = source
	}
	var names []string
	for i := range *programs {
		if *only < 0 || i == *only {
			name := fmt.Sprintf("p%d", i)
			names = append(names, name)
			files[name+"/p.go"], known[name] = random.Options(*seed, i, name, modtest.Module)
		}
	}
	files["router/main.go"] = routerProgram(names)
	dir := modtest.Write(t, files)
	sent := routerTypes(t, dir)

	var mu sync.Mutex
	checked, refused := 0, 0
	t.Run("programs", func(t *testing.T) {
		for _, name := range names {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				source := files[name+"/p.go"]
				found, reasons, err := outputTypes(dir, name)
				if err != nil {
					t.Fatalf("the analysis fails: %v\n%s", err, source)
				}
				if known[name] && len(reasons) > 0 {
					t.Errorf("nothing hides an option of these procedures:\n%s\n%s", strings.Join(reasons, "\n"), source)
				}
				mu.Lock()
				defer mu.Unlock()
				refused += len(reasons)
				for path, got := range found {
					want, ok := sent[path]
					if !ok {
						continue // Every call of it fails.
					}
					if checked++; got != want {
						t.Errorf("%s sends %s, and the analysis finds %s in\n%s", path, want, got, source)
					}
				}
			})
		}
	})
	t.Logf("%d procedures checked, %d refused, seed %d", checked, refused, *seed)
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

// outputTypes returns the output types that the analysis finds in a package, by
// path, and why it refuses the other procedures.
func outputTypes(dir, name string) (found map[string]string, reasons []string, err error) {
	analyze := func() (*analysis.Result, error) {
		return analysis.Analyze([]string{"./" + name}, dir, analysis.Options{})
	}
	result, err := analyze()
	if err != nil {
		file := filepath.Join(dir, name, "p.go")
		source, readErr := os.ReadFile(file)
		if readErr != nil {
			return nil, nil, readErr
		}
		paths := regexp.MustCompile(`(?m)^\s.*: the (?:options|types) of "([^"]+)" (?:may hold|depend)`).FindAllStringSubmatch(err.Error(), -1)
		for _, path := range paths {
			reasons = append(reasons, path[0])
			source = bytes.Replace(source, []byte("/*"+path[1]+"*/"), []byte("//trpcgo:skip"), 1)
		}
		if writeErr := os.WriteFile(file, source, 0o644); len(paths) == 0 || writeErr != nil {
			return nil, nil, errors.Join(err, writeErr)
		}
		if result, err = analyze(); err != nil {
			return nil, nil, err
		}
	}
	found = make(map[string]string, len(result.Procedures))
	for _, p := range result.Procedures {
		found[p.Path] = plain(types.TypeString(types.Unalias(p.OutputType), nil))
	}
	return found, reasons, nil
}

// plain returns the name of a type as go/types or reflect writes it without the
// packages and the alias in it. Until Go 1.27, go/types wrote the empty interface
// as any.
func plain(typ string) string {
	typ = regexp.MustCompile(`[\w./-]*\.(\w+)`).ReplaceAllString(typ, "$1")
	typ = regexp.MustCompile(`\bID\b`).ReplaceAllString(typ, "string")
	return strings.NewReplacer("interface {}", "any", "interface{}", "any").Replace(typ)
}

// The plain name of a type is the same from both sides.
func TestPlainTypeNames(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]string{
		"example.test/api/p3.Box[[]example.test/api/p3.User]": "Box[[]User]",
		"p3.Box[[]example.test/api/p3.User]":                  "Box[[]User]",
		"example.test/api/p3.Box[example.test/api/p3.ID]":     "Box[string]",
		"interface {}": "any",
		"interface{}":  "any",
		"[]string":     "[]string",
	} {
		if got := plain(typ); got != want {
			t.Errorf("plain(%q) = %q, want %q", typ, got, want)
		}
	}
}
