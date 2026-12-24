package analysis_test

import (
	"fmt"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/modtest"
	"github.com/befabri/trpcgo/internal/typemap"
)

// findMeta finds a TypeMeta by the short type name (suffix after last ".").
func findMeta(metas map[string]typemap.TypeMeta, shortName string) (typemap.TypeMeta, bool) {
	for key, meta := range metas {
		if idx := strings.LastIndexByte(key, '.'); idx >= 0 {
			if key[idx+1:] == shortName {
				return meta, true
			}
		} else if key == shortName {
			return meta, true
		}
	}
	return typemap.TypeMeta{}, false
}

func TestAnalyzeBasic(t *testing.T) {
	t.Parallel()
	dir := modtest.Fixture(t, "basic")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Procedures) != 6 {
		t.Fatalf("got %d procedures, want 6", len(result.Procedures))
	}

	byPath := make(map[string]analysis.Procedure)
	for _, p := range result.Procedures {
		byPath[p.Path] = p
	}

	q := byPath["user.getById"]
	if q.Type != "query" {
		t.Errorf("user.getById type = %q, want query", q.Type)
	}
	if q.InputType == nil {
		t.Error("user.getById should have an input type")
	}
	if q.OutputType == nil {
		t.Error("user.getById should have an output type")
	}

	vq := byPath["user.listUsers"]
	if vq.Type != "query" {
		t.Errorf("user.listUsers type = %q, want query", vq.Type)
	}
	if vq.InputType != nil {
		t.Error("user.listUsers should have nil input type (void)")
	}

	m := byPath["user.createUser"]
	if m.Type != "mutation" {
		t.Errorf("user.createUser type = %q, want mutation", m.Type)
	}

	s := byPath["user.onCreated"]
	if s.Type != "subscription" {
		t.Errorf("user.onCreated type = %q, want subscription", s.Type)
	}
	if s.InputType != nil {
		t.Error("user.onCreated should have nil input type (void)")
	}

	sf := byPath["user.activity"]
	if sf.Type != "subscription" {
		t.Errorf("user.activity type = %q, want subscription", sf.Type)
	}
	if sf.InputType == nil {
		t.Error("user.activity should have an input type")
	}

	vf := byPath["user.allActivity"]
	if vf.Type != "subscription" {
		t.Errorf("user.allActivity type = %q, want subscription", vf.Type)
	}
	if vf.InputType != nil {
		t.Error("user.allActivity should have nil input type (void)")
	}
}

func TestAnalyzeSubscribeWithFinalVariants(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		fixture          string
		inputPath        string
		voidPath         string
		outputTypeSuffix string
	}{
		{
			name:             "non-must variants",
			fixture:          "basic",
			inputPath:        "user.activity",
			voidPath:         "user.allActivity",
			outputTypeSuffix: ".User",
		},
		{
			name:             "must variants",
			fixture:          "must",
			inputPath:        "item.streamFinal",
			voidPath:         "item.broadcastFinal",
			outputTypeSuffix: ".Item",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := analysis.Analyze([]string{"."}, modtest.Fixture(t, tt.fixture), analysis.Options{})
			if err != nil {
				t.Fatal(err)
			}

			byPath := make(map[string]analysis.Procedure)
			for _, p := range result.Procedures {
				byPath[p.Path] = p
			}

			inputProc, ok := byPath[tt.inputPath]
			if !ok {
				t.Fatalf("missing %q", tt.inputPath)
			}
			if inputProc.Type != "subscription" {
				t.Errorf("%q type = %q, want subscription", tt.inputPath, inputProc.Type)
			}
			if inputProc.InputType == nil {
				t.Errorf("%q should have input type", tt.inputPath)
			}
			if inputProc.OutputType == nil || !strings.HasSuffix(inputProc.OutputType.String(), tt.outputTypeSuffix) {
				t.Errorf("%q OutputType = %v, want suffix %q", tt.inputPath, inputProc.OutputType, tt.outputTypeSuffix)
			}

			voidProc, ok := byPath[tt.voidPath]
			if !ok {
				t.Fatalf("missing %q", tt.voidPath)
			}
			if voidProc.Type != "subscription" {
				t.Errorf("%q type = %q, want subscription", tt.voidPath, voidProc.Type)
			}
			if voidProc.InputType != nil {
				t.Errorf("%q should have nil input type, got %v", tt.voidPath, voidProc.InputType)
			}
			if voidProc.OutputType == nil || !strings.HasSuffix(voidProc.OutputType.String(), tt.outputTypeSuffix) {
				t.Errorf("%q OutputType = %v, want suffix %q", tt.voidPath, voidProc.OutputType, tt.outputTypeSuffix)
			}
		})
	}
}

func TestAnalyzeEnhanced(t *testing.T) {
	t.Parallel()
	dir := modtest.Fixture(t, "enhanced")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Procedures) != 3 {
		t.Fatalf("got %d procedures, want 3", len(result.Procedures))
	}

	t.Run("const group Status", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "Status")
		if !ok {
			t.Fatal("no metadata for Status")
		}
		vals := slices.Sorted(slices.Values(meta.ConstValues))

		want := []string{`"active"`, `"banned"`, `"pending"`}
		if len(vals) != len(want) {
			t.Fatalf("got %d const values %v, want %v", len(vals), vals, want)
		}
		for i := range want {
			if vals[i] != want[i] {
				t.Errorf("const[%d] = %s, want %s", i, vals[i], want[i])
			}
		}
	})

	t.Run("const group Priority", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "Priority")
		if !ok {
			t.Fatal("no metadata for Priority")
		}
		vals := slices.Sorted(slices.Values(meta.ConstValues))

		want := []string{"1", "2", "3"}
		if len(vals) != len(want) {
			t.Fatalf("got %d const values %v, want %v", len(vals), vals, want)
		}
		for i := range want {
			if vals[i] != want[i] {
				t.Errorf("const[%d] = %s, want %s", i, vals[i], want[i])
			}
		}
	})

	t.Run("type alias UserRole", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "UserRole")
		if !ok {
			t.Fatal("no metadata for UserRole")
		}
		if !meta.IsAlias {
			t.Error("UserRole should be marked as alias")
		}
		if meta.Comment != "UserRole is a type alias for string." {
			t.Errorf("UserRole comment = %q", meta.Comment)
		}
	})

	t.Run("type comment on User", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "User")
		if !ok {
			t.Fatal("no metadata for User")
		}
		if meta.Comment != "User represents a registered user." {
			t.Errorf("User comment = %q", meta.Comment)
		}
	})

	t.Run("field comments on User", func(t *testing.T) {
		meta, _ := findMeta(result.TypeMetas, "User")
		if len(meta.FieldComments) == 0 {
			t.Fatal("no field comments")
		}
		if c := meta.FieldComments[0]; c != "The unique identifier." {
			t.Errorf("field 0 comment = %q, want %q", c, "The unique identifier.")
		}
		if c := meta.FieldComments[1]; c != "Display name of the user." {
			t.Errorf("field 1 comment = %q, want %q", c, "Display name of the user.")
		}
	})

	t.Run("comment on Status type", func(t *testing.T) {
		meta, _ := findMeta(result.TypeMetas, "Status")
		if meta.Comment != "Status represents the account status." {
			t.Errorf("Status comment = %q", meta.Comment)
		}
	})

	t.Run("comment on Paginated type", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "Paginated")
		if !ok {
			t.Fatal("no metadata for Paginated")
		}
		if meta.Comment != "Paginated wraps a list with pagination info." {
			t.Errorf("Paginated comment = %q", meta.Comment)
		}
	})

	t.Run("no const values for non-const types", func(t *testing.T) {
		for _, name := range []string{"User", "GetUserInput", "CreateUserInput", "Paginated"} {
			meta, _ := findMeta(result.TypeMetas, name)
			if len(meta.ConstValues) > 0 {
				t.Errorf("%s should have no const values, got %v", name, meta.ConstValues)
			}
		}
	})
}

func TestAnalyzeCrossPackageEnums(t *testing.T) {
	t.Parallel()
	// Status is declared in crosspkg/domain, which "." does not match.
	dir := modtest.Fixture(t, "crosspkg")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("imported enum becomes a const group in declaration order", func(t *testing.T) {
		meta, ok := result.TypeMetas["example.com/crosspkg/domain.Status"]
		if !ok {
			t.Fatal("no metadata for domain.Status — cross-package const group not discovered")
		}
		want := []string{`"PENDING"`, `"RUNNING"`, `"DONE"`, `"FAILED"`}
		if len(meta.ConstValues) != len(want) {
			t.Fatalf("Status const values = %v, want %v", meta.ConstValues, want)
		}
		for i := range want {
			if meta.ConstValues[i] != want[i] {
				t.Errorf("const[%d] = %s, want %s (source order must be preserved)", i, meta.ConstValues[i], want[i])
			}
		}
		if !strings.Contains(meta.Comment, "Status is a recording status.") {
			t.Errorf("Status comment = %q, want imported type comment", meta.Comment)
		}
	})

	t.Run("transitive imported enum becomes a const group", func(t *testing.T) {
		meta, ok := result.TypeMetas["example.com/crosspkg/workflow.Phase"]
		if !ok {
			t.Fatal("no metadata for workflow.Phase — transitive const group not discovered")
		}
		want := []string{`"queued"`, `"processing"`, `"completed"`}
		if len(meta.ConstValues) != len(want) {
			t.Fatalf("Phase const values = %v, want %v", meta.ConstValues, want)
		}
		for i := range want {
			if meta.ConstValues[i] != want[i] {
				t.Errorf("const[%d] = %s, want %s", i, meta.ConstValues[i], want[i])
			}
		}
	})

	t.Run("same-package enum still works", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "Role")
		if !ok {
			t.Fatal("no metadata for Role")
		}
		if len(meta.ConstValues) != 3 {
			t.Errorf("Role const values = %v, want 3", meta.ConstValues)
		}
	})

	t.Run("stdlib enum is not pulled in", func(t *testing.T) {
		meta, ok := findMeta(result.TypeMetas, "Duration")
		if ok && len(meta.ConstValues) > 0 {
			t.Errorf("time.Duration leaked a const group: %v", meta.ConstValues)
		}
	})
}

func TestAnalyzeMustVariants(t *testing.T) {
	t.Parallel()
	dir := modtest.Fixture(t, "must")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"item.get":            "query",
		"item.list":           "query",
		"item.create":         "mutation",
		"item.reset":          "mutation",
		"item.stream":         "subscription",
		"item.broadcast":      "subscription",
		"item.streamFinal":    "subscription",
		"item.broadcastFinal": "subscription",
	}

	if len(result.Procedures) != len(want) {
		t.Fatalf("got %d procedures, want %d", len(result.Procedures), len(want))
	}

	byPath := make(map[string]analysis.Procedure)
	for _, p := range result.Procedures {
		byPath[p.Path] = p
	}

	for path, wantType := range want {
		p, ok := byPath[path]
		if !ok {
			t.Errorf("missing procedure %q", path)
			continue
		}
		if p.Type != wantType {
			t.Errorf("%q type = %q, want %q", path, p.Type, wantType)
		}
	}

	for _, path := range []string{"item.get", "item.create", "item.stream", "item.streamFinal"} {
		p, ok := byPath[path]
		if !ok {
			t.Errorf("missing procedure %q (cannot check InputType)", path)
			continue
		}
		if p.InputType == nil {
			t.Errorf("%q should have a non-nil InputType", path)
		}
	}
	for _, path := range []string{"item.list", "item.reset", "item.broadcast", "item.broadcastFinal"} {
		p, ok := byPath[path]
		if !ok {
			t.Errorf("missing procedure %q (cannot check InputType)", path)
			continue
		}
		if p.InputType != nil {
			t.Errorf("%q should have nil InputType, got %v", path, p.InputType)
		}
	}
}

// The tests of registrations are not parallel. A load holds the source of
// trpcgo and of all it imports, and the parallel tests hold several already.

// The compiler accepts more than a literal path and a plain function, and so
// does the analysis. Each procedure here is one the running router serves. The
// Must functions of trpcgo hand their path on, which is no registration.
func TestAnalyzeConstantPaths(t *testing.T) {
	t.Parallel()
	result, err := analysis.Analyze([]string{".", "github.com/befabri/trpcgo"}, modtest.Fixture(t, "constantpaths"), analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string)
	for _, p := range result.Procedures {
		got[p.Path] = p.Type + " " + shortTypeName(p.InputType) + " " + shortTypeName(p.OutputType)
	}
	want := map[string]string{
		"item.local":            "query Input Item",
		"item.joined":           "query Input Item",
		"item.imported":         "query Input Item",
		"item.typed":            "query Input Item",
		"item.parenthesized":    "query Input Item",
		"item.escaped":          "query Input Item",
		"item.raw":              "query Input Item",
		"handler.named":         "query Input Item",
		"handler.alias":         "query Input Item",
		"handler.nil":           "query Input Item",
		"handler.stream":        "subscription void Item",
		"handler.parenthesized": "query Input Item",
		// The names in the handler are those of the client.
		"handler.explicit":       "query InputAlias ItemAlias",
		"handler.explicitStream": "subscription void ItemAlias",
		"handler.generic":        "query InputAlias Item",
		"handler.inferred":       "query InputAlias Item",
	}
	for path := range want {
		if got[path] != want[path] {
			t.Errorf("%s = %q, want %q", path, got[path], want[path])
		}
		delete(got, path)
	}
	if len(got) > 0 {
		t.Errorf("procedures nothing registers: %v", got)
	}
}

// writeModule writes a module that uses trpcgo to a temporary directory. The
// user edits the module lib, which a directory replaces, but not the modules in
// the directory vendor.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	files = maps.Clone(files)
	for name := range files {
		if strings.HasPrefix(name, "vendor/") {
			return modtest.WriteVendored(t, files)
		}
	}
	files["go.mod"] = modtest.GoMod(t, modtest.Module, "example.test/lib")
	files["lib/go.mod"] = modtest.GoMod(t, "example.test/lib")
	return modtest.Write(t, files)
}

// apiHeader starts the main file of a module whose package registers get.
const apiHeader = `package api

import (
	"context"
	"errors"

	"github.com/befabri/trpcgo"
	"example.test/api/other"
	"example.test/lib"
)

type Input struct {
	ID string
}

type Alias = Input

func get(ctx context.Context, in Input) (Input, error) { return in, nil }

func every(r *trpcgo.Router) (*trpcgo.Router, string, func(context.Context, Input) (Input, error)) {
	return r, "every.get", get
}

var _ = errors.Join
var _ = other.Register
var _ = lib.Known
`

// brokenLibrary is a package that nobody edits and that does not compile. Its
// constant Unknown has the type string and no value.
const brokenLibrary = `package lib

const (
	Known          = "lib.known"
	Unknown string = missing + "unknown"
)
`

const otherPackage = `package other

import (
	"context"

	"github.com/befabri/trpcgo"
)

func Constant(r *trpcgo.Router) { trpcgo.MustVoidQuery(r, "twice.packages", func(context.Context) (string, error) { return "", nil }) }

func Register(r *trpcgo.Router, name string) {
	trpcgo.MustVoidQuery(r, name, func(context.Context) (string, error) { return name, nil }) // want: the path is not a constant string: name
}
`

// procedurePackage returns the source of a package that registers a procedure
// below the comment.
func procedurePackage(name, comment string) string {
	return fmt.Sprintf(`package %[1]s

import (
	"context"

	"github.com/befabri/trpcgo"
)

func Register(r *trpcgo.Router) {
	%[2]s
	trpcgo.MustVoidQuery(r, "%[1]s.get", func(context.Context) (string, error) { return "", nil })
}
`, name, comment)
}

// lostOption matches what a message says if an option cannot be followed.
var lostOption = regexp.MustCompile(`an (output parser), such as the one( at \S+), as .* at \S+ (?:cannot be followed|may [a-z ]+\S*)(: )`)

// reportsWanted analyzes a module of files and returns the error. A line of the
// sources with a want comment has to be reported, and one below a next comment,
// and no other. A comment need not say which option cannot be followed.
func reportsWanted(t *testing.T, files map[string]string) error {
	t.Helper()
	dir := writeModule(t, files)
	var want []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		for i, line := range strings.Split(files[name], "\n") {
			if _, message, ok := strings.Cut(line, "// want: "); ok {
				want = append(want, fmt.Sprintf("%s:%d: %s", name, i+1, message))
			}
			if _, message, ok := strings.Cut(line, "// next: "); ok {
				want = append(want, fmt.Sprintf("%s:%d: %s", name, i+2, message))
			}
		}
	}
	_, err := analysis.Analyze([]string{"./..."}, dir, analysis.Options{})
	if err == nil {
		t.Fatal("no error")
	}
	var got []string
	position := regexp.MustCompile(`(?m)^\s*(\S+\.go):(\d+):\d+: (.*)$`)
	for _, match := range position.FindAllStringSubmatch(err.Error(), -1) {
		name, err := filepath.Rel(dir, match[1])
		if err != nil {
			t.Fatal(err)
		}
		message := strings.ReplaceAll(match[3], dir+string(filepath.Separator), "")
		line := fmt.Sprintf("%s:%s: %s", filepath.ToSlash(name), match[2], message)
		if !slices.Contains(want, line) {
			line = lostOption.ReplaceAllString(line, "the $1$2$3")
		}
		got = append(got, line)
	}
	if !slices.Equal(got, want) {
		t.Errorf("reported\n%s\nwant\n%s\nin\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"), err)
	}
	return err
}

func TestAnalyzeReportsEveryRegistrationItCannotGenerate(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"api.go": apiHeader + `
func paths(r *trpcgo.Router, name string) error {
	path := "user.get"
	trpcgo.MustQuery(r, path, get) // want: the path is not a constant string: path
	trpcgo.MustQuery(
		r,
		name+".get", // want: the path is not a constant string: name + ".get"
		get,
	)
	for _, n := range []string{"a", "b"} {
		if err := trpcgo.Query(r, n, get); err != nil { // want: the path is not a constant string: n
			return err
		}
	}
	trpcgo.MustQuery(r, "user.constant", get)
	trpcgo.MustQuery(r, "raw.\xfe", get) // want: the path "raw.\xfe" is not valid UTF-8
	trpcgo.MustQuery(r, "raw.\ufffd", get)
	return trpcgo.Query(every(r)) // want: the path is not a constant string: trpcgo.Query(every(r))
}

func imported(r *trpcgo.Router) {
	trpcgo.MustQuery(r, lib.Known, get)
	trpcgo.MustQuery(r, lib.Unknown, get) // want: the path is not a constant string: lib.Unknown
}

func values(r *trpcgo.Router) {
	register := trpcgo.MustQuery[Input, Input] // want: trpcgo.MustQuery is used as a value, which hides the paths it registers
	register(r, "value.get", get)
}

type Page[T any] struct{ Items []T }

type Service[T any] struct{}

func (Service[T]) get(ctx context.Context, in Input) (Page[T], error) { return Page[T]{}, nil }

func (s Service[T]) Register(r *trpcgo.Router) {
	trpcgo.MustQuery(r, "service.get", s.get) // want: the types of "service.get" depend on a type parameter
}

func generic[T any](r *trpcgo.Router) {
	type Local struct{ Value T }
	trpcgo.MustVoidQuery(r, "generic.local", func(context.Context) (Local, error) { return Local{}, nil }) // want: the types of "generic.local" depend on a type parameter
	trpcgo.MustQuery(r, "generic.known", get)

	// JSON reads neither field, so the client has neither.
	type Hidden struct {
		ID     string
		value  T
		Hidden T ` + "`json:\"-\"`" + `
	}
	trpcgo.MustVoidQuery(r, "generic.hidden", func(context.Context) (Hidden, error) { return Hidden{}, nil })
	trpcgo.MustVoidQuery(r, "generic.dash", func(context.Context) (struct{ Dash T ` + "`json:\"-,\"`" + ` }, error) { panic("") }) // want: the types of "generic.dash" depend on a type parameter

	// Nothing generated names T where another field hides the one that holds
	// it, a tag replaces or drops its type, or a method writes the value.
	type Body struct{ ID T }
	type Shadowed struct {
		Body
		ID string
	}
	trpcgo.MustVoidQuery(r, "generic.shadowed", func(context.Context) (Page[Shadowed], error) { panic("") })
	trpcgo.MustVoidQuery(r, "generic.promoted", func(context.Context) (struct{ Body }, error) { panic("") }) // want: the types of "generic.promoted" depend on a type parameter
	type Tagged struct {
		ID     T ` + "`tstype:\"string\"`" + `
		Secret T ` + "`tstype:\"-\"`" + `
	}
	trpcgo.MustVoidQuery(r, "generic.tagged", func(context.Context) (*Tagged, error) { panic("") })
	type Coded struct {
		Text     Text[T]
		Document map[string]*Document[T]
	}
	trpcgo.MustVoidQuery(r, "generic.methods", func(context.Context) ([]Coded, error) { panic("") })

	// A type that a tag replaces is declared, as the tag may name it.
	type Behind struct {
		Value Body ` + "`tstype:\"unknown\"`" + `
	}
	trpcgo.MustVoidQuery(r, "generic.behind", func(context.Context) (Behind, error) { panic("") }) // want: the types of "generic.behind" depend on a type parameter

	// The schema of an input checks what the tag replaces.
	trpcgo.MustQuery(r, "generic.tagged.input", func(context.Context, Tagged) (string, error) { panic("") }) // want: the types of "generic.tagged.input" depend on a type parameter
	type Unchecked struct {
		ID T ` + "`tstype:\"string\" zod_omit:\"true\"`" + `
	}
	trpcgo.MustQuery(r, "generic.unchecked", func(context.Context, Unchecked) (string, error) { panic("") })

	// A generic type of the function has parameters of its own, besides T.
	type Pair[A any] struct{ First, Second A }
	trpcgo.MustVoidQuery(r, "generic.own", func(context.Context) (Pair[int], error) { panic("") })
	type Mixed[A any] struct {
		Own   A
		Outer T
	}
	trpcgo.MustVoidQuery(r, "generic.outer", func(context.Context) (Mixed[int], error) { panic("") }) // want: the types of "generic.outer" depend on a type parameter

	// The server unwraps an event that JSON would leave out.
	type Unwrapped struct {
		trpcgo.TrackedEvent[T] ` + "`json:\"-\"`" + `
	}
	trpcgo.MustVoidSubscribe(r, "generic.unwrapped", func(context.Context) (<-chan Unwrapped, error) { panic("") }) // want: the types of "generic.unwrapped" depend on a type parameter

	// The Go type of an event does not hold T, and its client type names it.
	trpcgo.MustVoidQuery(r, "generic.event", func(context.Context) (Event[T], error) { return Event[T]{}, nil }) // want: the types of "generic.event" depend on a type parameter
	trpcgo.MustVoidQuery(r, "generic.events", func(context.Context) ([]Login[T], error) { return nil, nil }) // want: the types of "generic.events" depend on a type parameter
}

type Text[T any] struct{ value T }

func (Text[T]) MarshalText() ([]byte, error) { return nil, nil }

type Document[T any] struct{ Value T }

func (Document[T]) MarshalJSON() ([]byte, error) { return nil, nil }

type Event[P any] = struct {
	Payload any ` + "`tstype:\"P\"`" + `
}

type Login[P any] = Event[P]
`,
		"second.go": `package api

import "github.com/befabri/trpcgo"

func second(r *trpcgo.Router, path string) {
	trpcgo.MustQuery(r, path, get) // want: the path is not a constant string: path
}
`,
		"api_test.go": `package api

import (
	"testing"

	"github.com/befabri/trpcgo"
)

func TestAPI(t *testing.T) {
	t.Parallel()
	path := "test.get"
	trpcgo.MustQuery(trpcgo.NewRouter(), path, get)
}
`,
		"twice.go": `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

type TextEvent = Event[string]

type Stamp struct{ At int }

func (*Stamp) MarshalText() ([]byte, error) { return nil, nil }

func number(context.Context) (int, error)             { return 0, nil }
func text(context.Context) (string, error)            { return "", nil }
func logout(context.Context) ([]Event[string], error) { return nil, nil }
func logins(context.Context) ([]Event[Input], error)  { return nil, nil }
func texts(context.Context) (*[]TextEvent, error)     { return nil, nil }
func value(context.Context) (Stamp, error)            { return Stamp{}, nil }
func pointer(context.Context) (*Stamp, error)         { return nil, nil }

func event(context.Context) (<-chan trpcgo.TrackedEvent[Input], error)      { return nil, nil }
func oneEvent(context.Context) (<-chan *trpcgo.TrackedEvent[Alias], error)  { return nil, nil }
func embeddedEvent(context.Context) (<-chan struct{ trpcgo.TrackedEvent[Input] }, error) { return nil, nil }
func deepEvent(context.Context) (<-chan **trpcgo.TrackedEvent[Input], error) { return nil, nil }

func twice(r *trpcgo.Router, dev bool) {
	if dev {
		trpcgo.MustQuery(r, "twice.same", get)
		trpcgo.MustQuery(r, "twice.kind", get)
		trpcgo.MustVoidQuery(r, "twice.input", func(context.Context) (Input, error) { return Input{}, nil })
		trpcgo.MustVoidQuery(r, "twice.output", number)
		trpcgo.MustVoidQuery(r, "twice.tag", logins)
		trpcgo.MustVoidQuery(r, "twice.alias", logout)
		trpcgo.MustQuery(r, "twice.pointer", get)
		trpcgo.MustVoidQuery(r, "twice.method", value)
		trpcgo.MustVoidSubscribe(r, "twice.event", event)
	} else {
		trpcgo.MustQuery(r, "twice.same", get)
		trpcgo.MustMutation(r, "twice.kind", get) // want: "twice.kind" has another kind or other types at twice.go:31:3: narrow the patterns, move one to another package or skip one of the two
		trpcgo.MustQuery(r, "twice.input", get) // want: "twice.input" has another kind or other types at twice.go:32:3: narrow the patterns, move one to another package or skip one of the two
		trpcgo.MustVoidQuery(r, "twice.output", text) // want: "twice.output" has another kind or other types at twice.go:33:3: narrow the patterns, move one to another package or skip one of the two
		// The two events have one Go type, and the client names their arguments.
		trpcgo.MustVoidQuery(r, "twice.tag", logout) // want: "twice.tag" has another kind or other types at twice.go:34:3: narrow the patterns, move one to another package or skip one of the two
	}
	trpcgo.MustVoidQuery(r, "twice.alias", texts)
	trpcgo.MustQuery(r, "twice.pointer", func(context.Context, *Input) (*Alias, error) { return nil, nil })
	// The method of the pointer writes text, and the plain value is an object.
	trpcgo.MustVoidQuery(r, "twice.method", pointer) // want: "twice.method" has another kind or other types at twice.go:37:3: narrow the patterns, move one to another package or skip one of the two
	trpcgo.MustVoidSubscribe(r, "twice.event", oneEvent)
	trpcgo.MustVoidSubscribe(r, "twice.event", embeddedEvent)
	// An event behind two pointers is not unwrapped.
	trpcgo.MustVoidSubscribe(r, "twice.event", deepEvent) // want: "twice.event" has another kind or other types at twice.go:38:3: narrow the patterns, move one to another package or skip one of the two
	trpcgo.MustQuery(r, "twice.packages", get) // want: "twice.packages" has another kind or other types at other/other.go:9:35: narrow the patterns, move one to another package or skip one of the two
}
`,
		"parents.go": `package api

import "github.com/befabri/trpcgo"

const parent = "parent"

func parents(r *trpcgo.Router) {
	trpcgo.MustQuery(r, parent+".far.below", get) // want: "parent.far.below" is below the procedure "parent" at parents.go:13:2, where a tRPC client cannot reach it: rename one, narrow the patterns, move one to another package or skip one of the two
	trpcgo.MustQuery(r, "parental", get)
	trpcgo.MustQuery(r, "other.then", get) // want: "other.then" has the name "then", which a tRPC client keeps for promises, so it cannot reach the procedure: rename it or skip the procedure
	trpcgo.MustQuery(r, "then.get", get) // want: "then.get" has the name "then", which a tRPC client keeps for promises, so it cannot reach the procedure: rename it or skip the procedure
	trpcgo.MustQuery(r, "other.thenable", get)
	trpcgo.MustQuery(r, parent, get)
	trpcgo.MustQuery(r, "parent.child", get) // want: "parent.child" is below the procedure "parent" at parents.go:13:2, where a tRPC client cannot reach it: rename one, narrow the patterns, move one to another package or skip one of the two
}
`,
		"comments.go": `package api

import (
	"context"

	"github.com/befabri/trpcgo"
)

func wrap(string) {}

// A comment that skips nothing leaves a procedure in the client that its author
// took out.
//
//trpcgo:skip // want: //trpcgo:skip is not on a registration: write it alone on the line directly above one
func comments(r *trpcgo.Router) {
	wrap("a") //trpcgo:skip // want: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	trpcgo.MustQuery(r, "comments.next", get)
	for { //trpcgo:skip // want: //trpcgo:skip is not on a registration: write it alone on the line directly above one
		trpcgo.MustQuery(r, "comments.loop", get)
	}
	join(trpcgo.Query(r, "comments.a", get), trpcgo.Query(r, "comments.b", get)) //trpcgo:skip // want: //trpcgo:skip is on several registrations: write it alone on the line above one
	//trpcgo:skip // want: //trpcgo:skip is on several registrations: write it alone on the line above one
	join(trpcgo.Query(r, "comments.c", get), trpcgo.Query(r, "comments.d", get))
	join(trpcgo.Query(r, "comments.e", func(ctx context.Context, in Input) (Input, error) {
		return in, nil
	}), trpcgo.Query(r, "comments.f", get)) //trpcgo:skip // want: //trpcgo:skip is on several registrations: write it alone on the line above one
}

func join(...error) {}

// A comment on a registration that is commented out skips no other, and nothing
// tells such a comment from a sentence.
func disabled(r *trpcgo.Router) {
	// next: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	//trpcgo:skip
	// Only the operators call it.
	trpcgo.MustQuery(r, "disabled.explained", get)
	// next: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	//trpcgo:skip
	// (MustQuery)(r, "disabled.gone", get)
	trpcgo.MustQuery(r, "disabled.parenthesized", get)
	// next: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	//trpcgo:skip
	// trpcgo.MustQuery(r, "disabled.gone", get)
	trpcgo.MustQuery(r, "disabled.line", get)
	// next: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	//trpcgo:skip
	/* if err := trpcgo.Query[Input](
		r, "disabled.gone", get); err != nil {
	} */
	trpcgo.MustQuery(r, "disabled.block", get)
	// register := trpcgo.MustQuery
	// next: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	//trpcgo:skip
	// (r, "disabled.gone", get)
	trpcgo.MustQuery(r, "disabled.around", get)
	// next: //trpcgo:skip is not on a registration: write it alone on the line directly above one
	//trpcgo:skip

	trpcgo.MustQuery(r, "disabled.blank", get)
}

func inBody(r *trpcgo.Router) {
	trpcgo.MustQuery(r, "body.alone", func(ctx context.Context, in Input) (Input, error) {
		//trpcgo:skip // want: //trpcgo:skip is not on a registration: write it alone on the line directly above one
		wrap("a")
		wrap("b") //trpcgo:skip // want: //trpcgo:skip is not on a registration: write it alone on the line directly above one
		return in, nil
	})
}

func almost(r *trpcgo.Router) {
	// next: "// trpcgo:skip" is not the comment //trpcgo:skip
	// trpcgo:skip
	trpcgo.MustQuery(r, "almost.space", get)
	// next: "//trpcgo:Skip" is not the comment //trpcgo:skip
	//trpcgo:Skip
	trpcgo.MustQuery(r, "almost.case", get)
	// next: "//trpcgo:skip: for operators" is not the comment //trpcgo:skip
	//trpcgo:skip: for operators
	trpcgo.MustQuery(r, "almost.colon", get)
	// next: "//trpcgo: skip" is not the comment //trpcgo:skip
	//trpcgo: skip
	trpcgo.MustQuery(r, "almost.after", get)
	// next: "/* trpcgo:skip */" is not the comment //trpcgo:skip
	/* trpcgo:skip */
	trpcgo.MustQuery(r, "almost.block", get)
	// next: "//trpcgo :skip" is not the comment //trpcgo:skip
	//trpcgo :skip
	trpcgo.MustQuery(r, "almost.before", get)
	// next: "//trpcgo : skip" is not the comment //trpcgo:skip
	//trpcgo : skip
	trpcgo.MustQuery(r, "almost.around", get)
	// next: "// trpcgo :skip" is not the comment //trpcgo:skip
	// trpcgo :skip
	trpcgo.MustQuery(r, "almost.spaces", get)
	// next: "// trpcgo : skip" is not the comment //trpcgo:skip
	// trpcgo : skip
	trpcgo.MustQuery(r, "almost.words", get)
	// next: "/* trpcgo: Skip */" is not the comment //trpcgo:skip
	/* trpcgo: Skip */
	trpcgo.MustQuery(r, "almost.blockWords", get)
	// next: "//trpcgo:skip-ci" is not the comment //trpcgo:skip
	//trpcgo:skip-ci
	trpcgo.MustQuery(r, "almost.longer", get)
	// next: "//trpcgo:ignore" is not the comment //trpcgo:skip
	//trpcgo:ignore
	trpcgo.MustQuery(r, "almost.unknown", get)

	// trpcgo: the client calls these, so none has a //trpcgo:skip comment.
	// trpcgo:skipping them would break it, and the tags of the image are
	// trpcgo:skip-list and
	//	trpcgo:skip-ci
	//trpcgo: skipped by nobody
	// trpcgo: skip nothing here.
	trpcgo.MustQuery(r, "prose.line", get)
	/*
		//trpcgo:skip
		trpcgo.MustQuery(r, "prose.disabled", get)
	*/
	// //trpcgo:skip
	trpcgo.MustQuery(r, "prose.commented", get)
}
`,
		"vendor/example.test/lib/lib.go": brokenLibrary,
		"other/other.go":                 otherPackage,
	}
	err := reportsWanted(t, files)
	if !strings.Contains(err.Error(), "//trpcgo:skip on the call") {
		t.Errorf("the error does not say how to leave a procedure out:\n%v", err)
	}
}

// The package other is not among the patterns, so nothing there is an error.
func TestAnalyzeSkipsMarkedRegistrations(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"api.go": apiHeader + `
func register[T any](r *trpcgo.Router, name string, fn func(context.Context, T) (T, error)) error {
	//trpcgo:skip
	trpcgo.MustQuery(r, name, get)
	trpcgo.MustQuery(r, "kept.above", get)

	trpcgo.MustQuery(r, name, get) //trpcgo:skip
	trpcgo.MustQuery(r, "kept.trailing", get)

	// Only the operators call it.
	//
	//trpcgo:skip not for the client
	trpcgo.MustQuery(r, "skip.constant", get)

	// Only the operators call it, until the Query API of the client is ready.
	//
	// See the mutation (or subscription) below.
	//trpcgo:skip
	trpcgo.MustQuery(r, name, get)

	// trpcgo.MustQuery(r, "disabled", get)
	//trpcgo:skip
	trpcgo.MustQuery(r, name, get)

	trpcgo.MustQuery(
		r,
		name, //trpcgo:skip
		get,
	)
	trpcgo.MustQuery(r, name, func(ctx context.Context, in Input) (Input, error) {
		return in, nil
	}) //trpcgo:skip
	trpcgo.MustQuery(r, name, func(ctx context.Context, in Input) (Input, error) { //trpcgo:skip
		return in, nil
	})
	trpcgo.MustQuery(r, "kept.closure", get)

	//trpcgo:skip
	trpcgo.MustQuery(r, "skip.generic", fn)

	//trpcgo:skip
	value := trpcgo.MustQuery[Input, Input]
	value(r, name, get)

	//trpcgo:skip
	if err := trpcgo.Query(r, name, get); err != nil {
		return err
	}
	trpcgo.MustQuery(
		r,
		//trpcgo:skip
		name,
		get,
	)
	// One client is right for both routers.
	trpcgo.MustQuery(r, "kept.twice", get)
	trpcgo.MustQuery(trpcgo.NewRouter(), "kept.twice", func(ctx context.Context, in Alias) (Alias, error) { return in, nil })
	//trpcgo:skip
	trpcgo.MustMutation(r, "kept.twice", get)
	trpcgo.MustQuery(r, "kept.around", func(ctx context.Context, in Input) (Input, error) {
		//trpcgo:skip
		trpcgo.MustQuery(r, name, get)
		trpcgo.MustQuery(r, name, get) //trpcgo:skip
		return in, nil
	})
	return errors.Join(
		//trpcgo:skip
		trpcgo.Query(r, name, get),
		trpcgo.Query(r, "kept.joined", get),
	)
}
`,
		"vendor/example.test/lib/lib.go": brokenLibrary,
		"other/other.go":                 otherPackage,
		"imports.go": `package api

import (
	_ "example.test/api/imports"
	_ "example.test/lib/broken"
	_ "example.test/lib/procedures"
)
`,
		"imports/imports.go": `package imports

import (
	_ "example.test/api/deep"
	_ "example.test/api/hidden"
	_ "example.test/api/known"
	_ "example.test/api/marked"
	_ "example.test/api/silent"
	_ "github.com/befabri/trpcgo/trpc"
)
`,
		"deep/deep.go":             procedurePackage("deep", ""),
		"hidden/hidden.go":         "package hidden\n\nimport \"github.com/befabri/trpcgo\"\n\nvar Register = trpcgo.MustVoidQuery[string]\n",
		"known/known.go":           strings.Replace(procedurePackage("known", ""), "known.get", "kept.above", 1),
		"marked/marked.go":         procedurePackage("marked", "//trpcgo:skip"),
		"silent/silent.go":         "package silent\n\nimport \"github.com/befabri/trpcgo\"\n\nvar Router = trpcgo.NewRouter()\n",
		"unimported/unimported.go": procedurePackage("unimported", ""),
		"vendor/example.test/lib/procedures/procedures.go": procedurePackage("procedures", ""),
		"vendor/example.test/lib/broken/broken.go": procedurePackage("broken", `var get = missing
	trpcgo.MustQuery(r, "broken.type", get)
	trpcgo.MustQuery[string, string](r, "broken.input", func() (string, error) { return "", nil })
	trpcgo.MustQuery[string, string](r, "broken.output", func(string, string) {})
	trpcgo.MustQuery[string, string](r, "broken.options", get...)`),
	})
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range result.Procedures {
		got = append(got, p.Path)
	}
	if want := []string{"kept.above", "kept.trailing", "kept.closure", "kept.twice", "kept.around", "kept.joined"}; !slices.Equal(got, want) {
		t.Errorf("procedures = %v, want %v", got, want)
	}

	// Adding the package other would fail, so its warning says why.
	const lacks = " registers procedures that the generated client lacks"
	warnings := []string{
		"example.test/api/deep" + lacks + ": add it to the package patterns",
		"example.test/api/hidden registers procedures whose paths cannot be read: " + filepath.Join(dir, "hidden", "hidden.go") + ":5:23: trpcgo.MustVoidQuery is used as a value, which hides the paths it registers",
		"example.test/api/other" + lacks + " and that cannot be generated: " + filepath.Join(dir, "other", "other.go") + ":12:26: the path is not a constant string: name",
		"example.test/lib/broken" + lacks + " and that cannot be generated: " + filepath.Join(dir, "vendor", "example.test", "lib", "broken", "broken.go") + ":10:12: undefined: missing",
		"example.test/lib/procedures" + lacks + ": add it to the package patterns",
	}
	if !slices.Equal(result.Warnings, warnings) {
		t.Errorf("warnings = %q, want %q", result.Warnings, warnings)
	}

	// The go command takes files or packages, not both.
	result, err = analysis.Analyze([]string{"api.go", "imports.go"}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i, warning := range warnings {
		warnings[i] = strings.TrimSuffix(warning, ": add it to the package patterns")
	}
	if !slices.Equal(result.Warnings, warnings) {
		t.Errorf("warnings for files = %q, want %q", result.Warnings, warnings)
	}

	// An import of the module itself that does not compile gives handlers types
	// that say nothing, while the package that registers them compiles.
	broken := filepath.Join(dir, "other", "other.go")
	if err := os.WriteFile(broken, []byte("package other\n\nfunc Register(in Missing) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := analysis.Analyze([]string{"."}, dir, analysis.Options{}); err == nil || !strings.Contains(err.Error(), broken+":3:18: undefined: Missing (to read files behind a build tag, set GOFLAGS=-tags=name)") {
		t.Errorf("error = %v, want the one of %s", err, broken)
	}
}

// brokenTypes is a package that does not compile. Its client would be right about
// the types whose names say so.
const brokenTypes = `package lib

import "context"

type Item struct {
	Kind Missing
}

type RightTagged struct {
	Kind Missing ` + "`tstype:\"string\"`" + `
}

type RightHidden struct {
	Kind Missing ` + "`json:\"-\"`" + `
	kind Missing
}

type Service struct{}

func (Service) Get(context.Context, string) (string, error) { return "", nil }

func New() Missing { return Service{} }

func Get(context.Context, Missing) (string, error) { return "", nil }
`

// The user edits a module that a directory replaces, so its first error is the
// one to fix.
func TestAnalyzeStopsAtBrokenModuleThatADirectoryReplaces(t *testing.T) {
	t.Parallel()
	for name, source := range map[string]string{
		"field":  `trpcgo.MustVoidQuery(r, "get", func(context.Context) (lib.Item, error) { return lib.Item{}, nil })`,
		"method": `service := lib.New(); trpcgo.MustQuery(r, "get", service.Get)`,
		"unused": `trpcgo.MustVoidQuery(r, "get", func(context.Context) (string, error) { return "", lib.New().Err })`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeModule(t, map[string]string{"lib/lib.go": brokenTypes, "api.go": `package api

import (
	"context"

	"example.test/lib"
	"github.com/befabri/trpcgo"
)

var _ context.Context

func Register(r *trpcgo.Router) {
	` + source + `
}
`})
			_, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
			want := "package example.test/lib: " + filepath.Join(dir, "lib", "lib.go") + ":6:7: undefined: Missing (to read files behind a build tag, set GOFLAGS=-tags=name)"
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %s", err, want)
			}
		})
	}
}

// A module that is downloaded may not compile here, for want of a build tag or a C
// library. That stops only what needs its broken source.
func TestAnalyzeReportsTypesOfBrokenDependency(t *testing.T) {
	t.Parallel()
	const needs = ` need source that does not compile: package example.test/lib: vendor/example.test/lib/lib.go:6:7: undefined: Missing (to read files behind a build tag, set GOFLAGS=-tags=name)`
	reportsWanted(t, map[string]string{"vendor/example.test/lib/lib.go": brokenTypes, "api.go": `package api

import (
	"context"

	"example.test/lib"
	"github.com/befabri/trpcgo"
)

type Page[T any] struct{ Items []T }

type Input struct{ Item *lib.Item }

func returns[T any]() func(context.Context) (T, error) { panic("") }

func Register(r *trpcgo.Router) {
	service := lib.New()
	trpcgo.MustQuery(r, "method", service.Get) // want: the types of "method"` + needs + `
	trpcgo.MustQuery[string, string](r, "written", service.Get) // want: the types of "written"` + needs + `
	trpcgo.MustQuery(r, "function", lib.Get) // want: the types of "function"` + needs + `
	trpcgo.MustVoidQuery(r, "field", returns[lib.Item]()) // want: the types of "field"` + needs + `
	trpcgo.MustVoidQuery(r, "argument", returns[Page[lib.Item]]()) // want: the types of "argument"` + needs + `
	trpcgo.MustQuery(r, "input", func(context.Context, Input) (string, error) { return "", nil }) // want: the types of "input"` + needs + `
	trpcgo.MustVoidQuery(r, "tagged", returns[lib.RightTagged]())
	trpcgo.MustVoidQuery(r, "hidden", returns[lib.RightHidden]())
	trpcgo.MustVoidQuery(r, "other", returns[Page[string]]())
}
`})

	dir := writeModule(t, map[string]string{"vendor/example.test/lib/lib.go": brokenTypes, "api.go": `package api

import "example.test/lib"

type Exported struct{ Items []lib.Item }
`})
	_, err := analysis.Analyze([]string{"."}, dir, analysis.Options{ExportedTypes: true})
	if want := filepath.Join(dir, "api.go") + ":5:6: the type Exported" + strings.Replace(needs, " need ", " needs ", 1); err == nil || strings.ReplaceAll(err.Error(), filepath.Join(dir, "vendor"), "vendor") != want {
		t.Errorf("error = %v, want %s", err, want)
	}
}

// A constant path is no help for a registration that has one.
func TestAnalyzeAdvisesAConstantPathWhereThatHelps(t *testing.T) {
	t.Parallel()
	const advice = "\ncall the registration function with a constant path where the types are known, or put //trpcgo:skip on the call"
	for name, tc := range map[string]struct {
		source string
		helps  bool
	}{
		"path":     {`func register(r *trpcgo.Router, path string) { trpcgo.MustVoidQuery(r, path, get) }`, true},
		"value":    {`var register = trpcgo.MustVoidQuery[User]`, true},
		"types":    {`func register[T any](r *trpcgo.Router, get func(context.Context) (T, error)) { trpcgo.MustVoidQuery(r, "user", get) }`, true},
		"conflict": {`func register(r *trpcgo.Router) { trpcgo.MustVoidQuery(r, "user", get); trpcgo.MustVoidQuery(r, "user", failure) }`, false},
		"parent":   {`func register(r *trpcgo.Router) { trpcgo.MustVoidQuery(r, "user", get); trpcgo.MustVoidQuery(r, "user.get", get) }`, false},
		"options":  {`func register(r *trpcgo.Router, options map[string]Option) { trpcgo.MustVoidQuery(r, "user", get, options["user"]) }`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeModule(t, map[string]string{"api.go": parserHeader + "\n" + tc.source + "\n"})
			_, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
			if err == nil || !strings.HasSuffix(err.Error(), "put //trpcgo:skip on the call to leave the procedure out of the generated client") {
				t.Fatalf("error = %v, want one that ends with how to skip the call", err)
			}
			if got := strings.Contains(err.Error(), advice); got != tc.helps {
				t.Errorf("error = %v, want advice on the path: %v", err, tc.helps)
			}
		})
	}
}

// The type checker only says that it could not import a package that is not there.
func TestAnalyzeSaysHowToAddAMissingModule(t *testing.T) {
	t.Parallel()
	dir := modtest.Write(t, map[string]string{
		"api.go":       "package api\n\nimport _ \"example.test/api/store\"\n",
		"store/api.go": "package store\n\nimport \"example.test/missing/uuid\"\n\nvar ID = uuid.New()\n",
	})
	for _, pattern := range []string{".", "./..."} {
		_, err := analysis.Analyze([]string{pattern}, dir, analysis.Options{})
		if err == nil || !strings.Contains(err.Error(), "store/api.go:3:8: no required module provides package example.test/missing/uuid; to add it:\n\tgo get example.test/missing/uuid") {
			t.Errorf("error for %s = %v, want how to add the module", pattern, err)
		}
	}

	// If the module is missing at the end of a chain of imports as well as at its
	// start, the type checker only says that the name trpcgo is undefined.
	dir = t.TempDir()
	modtest.WriteFiles(t, dir, map[string]string{
		"go.mod":         "module example.test/api\n\ngo 1.26.12\n",
		"api.go":         "package api\n\nimport (\n\t_ \"example.test/api/users\"\n\t\"github.com/befabri/trpcgo\"\n)\n\nvar router *trpcgo.Router\n",
		"users/users.go": "package users\n\nimport _ \"example.test/api/procs\"\n",
		"procs/procs.go": "package procs\n\nimport \"github.com/befabri/trpcgo\"\n\nvar Base *trpcgo.ProcedureBuilder\n",
	})
	_, err := analysis.Analyze([]string{"./..."}, dir, analysis.Options{})
	if err == nil || !strings.Contains(err.Error(), "no required module provides package github.com/befabri/trpcgo; to add it:\n\tgo get github.com/befabri/trpcgo") {
		t.Errorf("error = %v, want how to add trpcgo", err)
	}
}

func shortTypeName(t types.Type) string {
	if t == nil {
		return "void"
	}
	return types.TypeString(t, func(*types.Package) string { return "" })
}

func TestAnalyzeExportedTypes(t *testing.T) {
	t.Parallel()
	dir := modtest.Fixture(t, "protocol")
	result, err := analysis.Analyze([]string{"."}, dir, analysis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Procedures) != 0 || len(result.ExportedTypes) != 0 {
		t.Fatalf("without the option got %d procedures and exported types %v, want none", len(result.Procedures), result.ExportedTypes)
	}

	result, err = analysis.Analyze([]string{"."}, dir, analysis.Options{ExportedTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, exported := range result.ExportedTypes {
		names = append(names, exported.Name)
		if want := "example.com/protocol." + exported.Name; exported.ID != want || exported.Type == nil {
			t.Errorf("exported type %s has ID %q and type %v, want ID %q", exported.Name, exported.ID, exported.Type, want)
		}
	}
	// Sorted by ID, without the unexported routing.
	want := []string{"Batch", "Dispatch", "Envelope", "Heartbeat", "Heartbeats", "JobID", "JobState", "Runner"}
	if !slices.Equal(names, want) {
		t.Errorf("exported types = %v, want %v", names, want)
	}
}

func TestAnalyzeExportedTypesExcludesImportedPackages(t *testing.T) {
	t.Parallel()
	result, err := analysis.Analyze([]string{"."}, modtest.Fixture(t, "crosspkg"), analysis.Options{ExportedTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, exported := range result.ExportedTypes {
		names = append(names, exported.Name)
	}
	// Job, Status and Phase are declared in imported packages.
	if want := []string{"GetInput", "Role", "VideoResponse"}; !slices.Equal(names, want) {
		t.Errorf("exported types = %v, want %v", names, want)
	}
}
