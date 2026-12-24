package analysis

import (
	"cmp"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
	"golang.org/x/tools/go/packages"
)

const trpcgoPkgPath = "github.com/befabri/trpcgo"

// Procedure represents a discovered tRPC procedure registration.
type Procedure struct {
	Path       string     // e.g., "user.getById"
	Type       string     // "query", "mutation", "subscription"
	InputType  types.Type // nil for void input
	OutputType types.Type
	Pos        token.Position // of the registration
	// Others need the same client: the later registrations of Path, and other
	// ways in which the source writes these types. Theirs may name aliases that
	// these do not.
	Others []Procedure
}

// sent returns the type of the values that the client gets.
func (p Procedure) sent() types.Type {
	if p.Type == "subscription" {
		return typemap.SubscriptionPayload(p.OutputType)
	}
	return p.OutputType
}

// ExportedType is an exported named type declared in a matched package.
type ExportedType struct {
	ID   string // package path and name
	Name string
	Type types.Type
}

// Result contains the full output of analysis.
type Result struct {
	Procedures []Procedure
	TypeMetas  map[string]typemap.TypeMeta
	// ExportedTypes is sorted by ID and set only under [Options.ExportedTypes].
	ExportedTypes []ExportedType
	// Warnings say what the patterns leave out, for the caller to print.
	Warnings []string
}

// Options selects what Analyze collects besides procedure registrations.
type Options struct {
	// ExportedTypes collects the exported named types the matched packages
	// declare, so types no procedure mentions can be generated too.
	ExportedTypes bool
}

// LoadMode is what the generator reads of a package and of those it imports.
// It leaves out packages.NeedEmbedFiles, which reports a go:embed directive
// whose files are missing: a frontend is often built after its client is
// generated, and the server that embeds it cannot be built before.
const LoadMode = packages.NeedName | packages.NeedTypes | packages.NeedSyntax |
	packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps |
	packages.NeedModule

// Analyze loads the given Go package patterns and finds all tRPC procedure registrations,
// along with type metadata (const groups, type aliases, comments). It fails when
// the patterns match a registration it cannot read and that no //trpcgo:skip
// comment leaves out, two of one path that need different clients, or one whose
// path is the parent of another.
func Analyze(patterns []string, dir string, opts Options) (*Result, error) {
	pkgs, err := packages.Load(&packages.Config{Mode: LoadMode, Dir: dir}, patterns...)
	if err != nil {
		return nil, fmt.Errorf("loading packages: %w", err)
	}

	if err := sourceError(pkgs); err != nil {
		return nil, err
	}

	metas := TypeMetas(pkgs)
	options := followOptions(pkgs)
	var procedures []Procedure
	var problems []problem
	var exported []ExportedType

	for _, pkg := range pkgs {
		if opts.ExportedTypes {
			types, err := exportedTypes(pkg, metas)
			if err != nil {
				return nil, err
			}
			exported = append(exported, types...)
		}
		// The Must functions of trpcgo itself register the path they are given.
		if pkg.PkgPath != trpcgoPkgPath {
			found, unread := registrations(pkg, metas, options)
			procedures = append(procedures, found...)
			problems = append(problems, unread...)
		}
	}

	procedures, conflicts := onePerPath(procedures)
	problems = append(problems, conflicts...)
	if problems = append(problems, unreachable(procedures)...); len(problems) > 0 {
		return nil, problemsError(problems)
	}

	// packages.Load does not promise an order, and output must not change
	// between runs.
	slices.SortFunc(exported, func(a, b ExportedType) int { return cmp.Compare(a.ID, b.ID) })

	return &Result{Procedures: procedures, TypeMetas: metas, ExportedTypes: exported, Warnings: unmatchedWarnings(pkgs, patterns, procedures, options)}, nil
}

// IsEditable reports whether m is a module that the user edits: the main module,
// another of the workspace, or one that go.mod replaces by a directory.
func IsEditable(m *packages.Module) bool {
	return m != nil && (m.Main || m.Replace != nil && m.Replace.Version == "")
}

// sourceError returns the first error of the matched packages and of what they
// import from the modules that the user edits. A matched package may compile
// without error and still have an invalid type or constant from such an import.
// The error of an import comes before those it causes.
func sourceError(pkgs []*packages.Package) error {
	var first error
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if first == nil && len(pkg.Errors) > 0 && (slices.Contains(pkgs, pkg) || IsEditable(pkg.Module)) {
			first = packageError(pkg)
		}
	})
	return first
}

// packageError returns what the go command says about the first import of pkg that
// is not there, or else the first error of pkg.
func packageError(pkg *packages.Package) error {
	for _, path := range slices.Sorted(maps.Keys(pkg.Imports)) {
		for _, err := range pkg.Imports[path].Errors {
			if err.Kind == packages.ListError {
				return fmt.Errorf("package %s: %s", pkg.PkgPath, err)
			}
		}
	}
	first, hint := pkg.Errors[0], ""
	if strings.HasPrefix(first.Msg, "undefined: ") {
		hint = " (to read files behind a build tag, set GOFLAGS=-tags=name)"
	}
	return fmt.Errorf("package %s: %s%s", pkg.PkgPath, first, hint)
}

// importError returns the first error of the package from, which pkg imports,
// directly or not, or of another such package if that has none.
func importError(pkg *packages.Package, from string) error {
	var first, named error
	packages.Visit([]*packages.Package{pkg}, nil, func(pkg *packages.Package) {
		if len(pkg.Errors) == 0 {
			return
		}
		first = cmp.Or(first, packageError(pkg))
		if pkg.PkgPath == from {
			named = packageError(pkg)
		}
	})
	return cmp.Or(named, first)
}

// exportedTypes returns the exported named types declared at pkg's package
// scope. An imported package contributes only the types a field references. It
// fails for a type that needs source that does not compile.
func exportedTypes(pkg *packages.Package, metas map[string]typemap.TypeMeta) ([]ExportedType, error) {
	if pkg.Types == nil {
		return nil, nil
	}
	scope := pkg.Types.Scope()
	var out []ExportedType
	for _, name := range scope.Names() {
		obj, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || !obj.Exported() {
			continue
		}
		if pkg.IllTyped {
			if from, broken := typemap.WritesBrokenType(obj.Type(), true, metas); broken {
				return nil, fmt.Errorf("%s: the type %s needs source that does not compile: %w", pkg.Fset.Position(obj.Pos()), obj.Name(), importError(pkg, from))
			}
		}
		out = append(out, ExportedType{ID: typemap.TypeID(obj), Name: obj.Name(), Type: obj.Type()})
	}
	return out, nil
}
