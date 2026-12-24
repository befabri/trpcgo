package analysis

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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
	if problems = append(problems, belowProcedures(procedures)...); len(problems) > 0 {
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

// packageError returns the first error of pkg, or if that is an import that is
// not there, what the go command says about it.
func packageError(pkg *packages.Package) error {
	first := pkg.Errors[0]
	for path, imported := range pkg.Imports {
		if len(imported.Errors) > 0 && strings.HasPrefix(first.Msg, "could not import "+path+" ") {
			return fmt.Errorf("package %s: %s", pkg.PkgPath, imported.Errors[0])
		}
	}
	hint := ""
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

// TypeMetas returns what the source says about the types that pkgs declare and
// about those they import from their own modules, so third-party enum types
// such as time.Duration never leak in as unions. Only the types conversion
// reaches are emitted, because registerUnion and registerAlias run lazily.
func TypeMetas(pkgs []*packages.Package) map[string]typemap.TypeMeta {
	metas := make(map[string]typemap.TypeMeta)
	rootModules := make(map[string]bool)
	rootPkgs := make(map[*packages.Package]bool)
	for _, pkg := range pkgs {
		rootPkgs[pkg] = true
		if pkg.Module != nil && pkg.Module.Path != "" {
			rootModules[pkg.Module.Path] = true
		}
		extractConstGroups(pkg, metas)
		extractTypeInfo(pkg, metas)
	}

	packages.Visit(pkgs, func(pkg *packages.Package) bool {
		if rootPkgs[pkg] {
			return true
		}
		if pkg.Module == nil || pkg.Module.Path == "" || !rootModules[pkg.Module.Path] {
			return false
		}
		extractConstGroups(pkg, metas)
		extractTypeInfo(pkg, metas)
		return true
	}, nil)
	return metas
}

// extractConstGroups appends the TypeScript literal of each constant pkg
// declares to the ConstValues of its named basic type.
func extractConstGroups(pkg *packages.Package, metas map[string]typemap.TypeMeta) {
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.CONST {
				continue
			}
			for _, spec := range genDecl.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range vs.Names {
					obj := pkg.TypesInfo.Defs[name]
					if obj == nil {
						continue
					}
					c, ok := obj.(*types.Const)
					if !ok {
						continue
					}
					named, ok := c.Type().(*types.Named)
					if !ok {
						continue
					}
					if _, ok := named.Underlying().(*types.Basic); !ok {
						continue
					}
					key := typemap.TypeID(named.Obj())
					meta := metas[key]
					meta.ConstValues = append(meta.ConstValues, constToTSLiteral(c))
					metas[key] = meta
				}
			}
		}
	}
}

// extractTypeInfo scans type declarations for aliases and comments.
func extractTypeInfo(pkg *packages.Package, metas map[string]typemap.TypeMeta) {
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				obj := pkg.TypesInfo.Defs[ts.Name]
				if obj == nil {
					continue
				}
				key := typemap.TypeID(obj)
				meta := metas[key]

				if ts.Assign.IsValid() {
					meta.IsAlias = true
				} else if tn, ok := obj.(*types.TypeName); ok {
					// A defined basic type is an alias unless it has constants,
					// which extractConstGroups must already have recorded.
					if _, isBasic := tn.Type().Underlying().(*types.Basic); isBasic {
						if len(meta.ConstValues) == 0 {
							meta.IsAlias = true
						}
					}
				}

				doc := ts.Doc
				if doc == nil && len(genDecl.Specs) == 1 {
					doc = genDecl.Doc
				}
				if doc != nil {
					meta.Comment = strings.TrimSpace(doc.Text())
				}

				if st, ok := ts.Type.(*ast.StructType); ok && st.Fields != nil {
					fieldComments := make(map[int]string)
					idx := 0
					for _, field := range st.Fields.List {
						n := max(len(field.Names), 1) // embedded fields have no names
						if field.Doc != nil {
							comment := strings.TrimSpace(field.Doc.Text())
							for j := range n {
								fieldComments[idx+j] = comment
							}
						}
						idx += n
					}
					if len(fieldComments) > 0 {
						meta.FieldComments = fieldComments
					}
				}

				metas[key] = meta
			}
		}
	}
}

func constToTSLiteral(c *types.Const) string {
	val := c.Val()
	switch val.Kind() {
	case constant.String:
		return fmt.Sprintf("%q", constant.StringVal(val))
	case constant.Float:
		// ExactString renders fractions as rationals such as 1/2, which is not
		// a TypeScript numeric literal.
		if basic, ok := c.Type().Underlying().(*types.Basic); ok && basic.Kind() == types.Float32 {
			// Float32Val rounds the exact value once; converting through
			// float64 first can double-round near a float32 midpoint.
			f, _ := constant.Float32Val(val)
			return strconv.FormatFloat(float64(f), 'g', -1, 32)
		}
		f, _ := constant.Float64Val(val)
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return val.ExactString()
}

// registrationFuncs maps each function that registers a procedure to the kind
// of procedure. Their type parameters are the input, unless the function is a
// Void variant, and the output.
var registrationFuncs = map[string]string{
	"Query":                      "query",
	"VoidQuery":                  "query",
	"Mutation":                   "mutation",
	"VoidMutation":               "mutation",
	"Subscribe":                  "subscription",
	"VoidSubscribe":              "subscription",
	"SubscribeWithFinal":         "subscription",
	"VoidSubscribeWithFinal":     "subscription",
	"MustQuery":                  "query",
	"MustVoidQuery":              "query",
	"MustMutation":               "mutation",
	"MustVoidMutation":           "mutation",
	"MustSubscribe":              "subscription",
	"MustVoidSubscribe":          "subscription",
	"MustSubscribeWithFinal":     "subscription",
	"MustVoidSubscribeWithFinal": "subscription",
}

// problem is why a registration cannot be generated. A client that lacks a
// procedure compiles until something calls it, so none is left out silently.
type problem struct {
	pos     token.Position
	message string
}

func problemsError(problems []problem) error {
	slices.SortFunc(problems, func(a, b problem) int { return comparePositions(a.pos, b.pos) })
	var text strings.Builder
	text.WriteString("cannot generate every registered procedure:\n")
	for _, p := range problems {
		fmt.Fprintf(&text, "\t%s: %s\n", p.pos, p.message)
	}
	text.WriteString("call the registration function with a constant path where the types are known, or put //trpcgo:skip on the call to leave the procedure out of the generated client")
	return errors.New(text.String())
}

func comparePositions(a, b token.Position) int {
	return cmp.Or(cmp.Compare(a.Filename, b.Filename), cmp.Compare(a.Offset, b.Offset))
}

// onePerPath returns the first procedure of each path, with the others of the
// path, in the order of their positions, and a problem for each later one that
// needs another client. Two routers, or two branches of a program, may each
// register a path.
func onePerPath(procedures []Procedure) ([]Procedure, []problem) {
	slices.SortFunc(procedures, func(a, b Procedure) int { return comparePositions(a.Pos, b.Pos) })
	var first []Procedure
	var problems []problem
	index := make(map[string]int)
	for _, p := range procedures {
		i, taken := index[p.Path]
		if !taken {
			index[p.Path] = len(first)
			first = append(first, p)
			continue
		}
		if kept := first[i]; p.Type != kept.Type || !typemap.SameClient(p.InputType, kept.InputType) || !sameOutput(p.Type, p.OutputType, kept.OutputType) {
			problems = append(problems, problem{p.Pos, fmt.Sprintf("%q has another kind or other types at %s: narrow the patterns or skip one of the two", p.Path, kept.Pos)})
		}
		first[i].Others = append(append(first[i].Others, p), p.Others...)
	}
	return first, problems
}

// sameOutput reports whether procedures of the given kind that send a and b need
// the same client.
func sameOutput(kind string, a, b types.Type) bool {
	if kind == "subscription" {
		return typemap.SameSubscription(a, b)
	}
	return typemap.SameClient(a, b)
}

// belowProcedures returns a problem for each path that another is the parent
// of, such as get for get.item. The router serves both, and a tRPC client takes
// a name for a procedure or for a router, never for both.
func belowProcedures(procedures []Procedure) []problem {
	positions := make(map[string]token.Position, len(procedures))
	for _, p := range procedures {
		positions[p.Path] = p.Pos
	}
	var problems []problem
	for _, p := range procedures {
		for i, char := range p.Path {
			if parent, taken := positions[p.Path[:i]]; char == '.' && taken {
				problems = append(problems, problem{p.Pos, fmt.Sprintf("%q is below the procedure %q at %s, where a tRPC client cannot reach it: rename one, narrow the patterns or skip one of the two", p.Path, p.Path[:i], parent)})
				break
			}
		}
	}
	return problems
}

// registrations returns the procedures pkg registers, except those a skip
// comment leaves out, and what keeps it from reading the others. metas describes
// the types, and options the procedure options.
func registrations(pkg *packages.Package, metas map[string]typemap.TypeMeta, options *optionFlow) ([]Procedure, []problem) {
	const needsBroken = "the types of %q need source that does not compile: %v"
	var procedures []Procedure
	var problems []problem
	report := func(pos token.Pos, format string, args ...any) {
		problems = append(problems, problem{pkg.Fset.Position(pos), fmt.Sprintf(format, args...)})
	}
	for _, file := range pkg.Syntax {
		uses := registrationUses(file, pkg.TypesInfo)
		skipped := skippedUses(file, pkg.Fset, uses, report)
		for _, use := range uses {
			if skipped[use] {
				continue
			}
			call, called := use.(*ast.CallExpr)
			path, constant := constantPath(use, pkg.TypesInfo)
			switch {
			case !called:
				report(use.Pos(), "trpcgo.%s is used as a value, which hides the paths it registers", use.(*ast.Ident).Name)
				continue
			case len(call.Args) < 3:
				report(call.Pos(), "the path is not a constant string: %s", types.ExprString(call))
				continue
			case !constant:
				report(call.Args[1].Pos(), "the path is not a constant string: %s", types.ExprString(call.Args[1]))
				continue
			case !utf8.ValidString(path):
				// TypeScript has no name for such a path, and two would share one.
				report(call.Args[1].Pos(), "the path %q is not valid UTF-8", path)
				continue
			}
			proc, known := readProcedure(call, path, pkg.TypesInfo)
			if !known {
				report(call.Pos(), needsBroken, path, importError(pkg, ""))
				continue
			}
			proc.Pos = pkg.Fset.Position(call.Pos())
			handled := proc.sent()
			parsers := options.setOutput(&proc, call, pkg.TypesInfo)
			if len(parsers) > 0 {
				var at []string
				for _, p := range parsers {
					at = append(at, p.pos.String())
				}
				at = slices.Compact(at) // A generic function makes several at one place.
				advice := "write the parser on the registration, or trpcgo.WithOutputParser(nil) last if it has none"
				if call.Ellipsis.IsValid() { // Nothing can follow those.
					advice = fmt.Sprintf("pass trpcgo.Procedure(%[1]s...).With and the parser, or trpcgo.Procedure(%[1]s...).WithOutputParser(nil) if it has none", types.ExprString(call.Args[3]))
				}
				report(call.Pos(), "the options of %q may hold the output parser at %s: %s", path, strings.Join(at, " and at "), advice)
				continue
			}
			sent := proc.sent()
			if open := typemap.WritesTypeParameter(proc.InputType, true, metas); open || typemap.WritesTypeParameter(sent, false, metas) {
				if open || typemap.WritesTypeParameter(handled, false, metas) {
					report(call.Pos(), "the types of %q depend on a type parameter", path)
				} else {
					report(call.Pos(), "the output parser of %q returns a type that names a type parameter of the function that sets it: declare that type outside of the function, with a parameter of its own", path)
				}
				continue
			}
			if pkg.IllTyped {
				from, broken := typemap.WritesBrokenType(proc.InputType, true, metas)
				if !broken {
					from, broken = typemap.WritesBrokenType(sent, false, metas)
				}
				if broken {
					report(call.Pos(), needsBroken, path, importError(pkg, from))
					continue
				}
			}
			for i, other := range proc.Others { // Of these, only the names matter.
				if typemap.WritesTypeParameter(other.InputType, true, metas) {
					proc.Others[i].InputType = proc.InputType
				}
				if typemap.WritesTypeParameter(other.OutputType, false, metas) {
					proc.Others[i].OutputType = proc.OutputType
				}
			}
			procedures = append(procedures, proc)
		}
	}
	return procedures, problems
}

// unmatchedWarnings returns a warning for each package that the matched ones
// import and that registers a path missing from generated, or one that cannot be
// read, without being matched. Patterns are how a module with several routers
// picks one, so this is no error.
func unmatchedWarnings(matched []*packages.Package, patterns []string, generated []Procedure, options *optionFlow) []string {
	// The go command takes files or packages, not both.
	files := slices.ContainsFunc(patterns, func(pattern string) bool {
		return strings.HasSuffix(pattern, ".go") && !strings.HasPrefix(pattern, "file=")
	})
	inClient := make(map[string]bool, len(generated))
	for _, p := range generated {
		inClient[p.Path] = true
	}
	var warnings []string
	packages.Visit(matched, nil, func(pkg *packages.Package) {
		if pkg.Imports[trpcgoPkgPath] == nil || slices.Contains(matched, pkg) || pkg.Module != nil && pkg.Module.Path == trpcgoPkgPath {
			return
		}
		lacking, hidden := false, false
		for _, file := range pkg.Syntax {
			uses := registrationUses(file, pkg.TypesInfo)
			skipped := skippedUses(file, pkg.Fset, uses, func(token.Pos, string, ...any) {})
			for _, use := range uses {
				path, constant := constantPath(use, pkg.TypesInfo)
				lacking = lacking || !skipped[use] && constant && !inClient[path]
				hidden = hidden || !skipped[use] && !constant
			}
		}
		// Matching the package helps only if it can be read then.
		obstacle := ""
		if len(pkg.Errors) > 0 {
			obstacle = pkg.Errors[0].Error()
		} else if _, unread := registrations(pkg, TypeMetas([]*packages.Package{pkg}), options); len(unread) > 0 {
			obstacle = fmt.Sprintf("%s: %s", unread[0].pos, unread[0].message)
		}
		switch warning := pkg.PkgPath + " registers procedures that the generated client lacks"; {
		case lacking && obstacle != "":
			warnings = append(warnings, warning+" and that cannot be generated: "+obstacle)
		case lacking && files:
			warnings = append(warnings, warning)
		case lacking:
			warnings = append(warnings, warning+": add it to the package patterns")
		case hidden:
			warnings = append(warnings, pkg.PkgPath+" registers procedures whose paths cannot be read: "+obstacle)
		}
	})
	slices.Sort(warnings)
	return warnings
}

// constantPath returns the path that use, a use of a registration function,
// gives as a constant string.
func constantPath(use ast.Node, info *types.Info) (string, bool) {
	call, called := use.(*ast.CallExpr)
	if !called || len(call.Args) < 3 { // f(g()), where g returns every argument
		return "", false
	}
	// The constant of a package that does not compile may have no value.
	path := info.Types[call.Args[1]].Value
	if path == nil || path.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(path), true
}

// registrationUses returns the calls of registration functions in file, and the
// identifier of each such function that is used without a call.
func registrationUses(file *ast.File, info *types.Info) []ast.Node {
	var uses []ast.Node
	called := make(map[*ast.Ident]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			// Inspect reaches the call before the name of its function.
			if id := funcIdent(n.Fun); registers(funcNamed(id, info)) {
				called[id] = true
				uses = append(uses, n)
			}
		case *ast.Ident:
			if !called[n] && registers(funcNamed(n, info)) {
				uses = append(uses, n)
			}
		}
		return true
	})
	return uses
}

// skipLike matches a comment that is, or was meant as, a directive of trpcgo.
// Prose may start with the name and a colon, and a space follows those. A
// longer name such as trpcgo:skip-ci is prose as well, but not where Go reads a
// directive: trpcgo has no other, so //trpcgo:skip-ci does nothing.
var skipLike = regexp.MustCompile(`(?i)^(//|/\*)\s*trpcgo\s*(:skip([^\w-]|$)|:\s*skip\s*(\*/)?$)|^//trpcgo(:\S|\s*:\s*skip([^\w-]|$))`)

// skippedUses returns the uses that a //trpcgo:skip comment leaves out, and
// reports each such comment that is not on exactly one of them. A comment that
// stands alone is on the use that starts on the next line. Another, and one with
// no use below it, is on the innermost use around it, though not from inside the
// body of its handler.
func skippedUses(file *ast.File, fset *token.FileSet, uses []ast.Node, report func(token.Pos, string, ...any)) map[ast.Node]bool {
	line := func(pos token.Pos) int { return fset.PositionFor(pos, false).Line }
	matching := func(on func(use ast.Node, start, end int) bool) []ast.Node {
		return slices.DeleteFunc(slices.Clone(uses), func(use ast.Node) bool { return !on(use, line(use.Pos()), line(use.End())) })
	}
	skipped := make(map[ast.Node]bool)
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if !skipLike.MatchString(comment.Text) {
				continue
			}
			if directive, ok := ast.ParseDirective(comment.Pos(), comment.Text); !ok || directive.Name != "skip" {
				text, _, _ := strings.Cut(comment.Text, "\n")
				report(comment.Pos(), "%q is not the comment //trpcgo:skip", text)
				continue
			}
			at := line(comment.Pos())
			var on []ast.Node
			if !hasCode(file, line, at) {
				// Not below another comment, which may be a registration that
				// is commented out.
				on = matching(func(_ ast.Node, start, _ int) bool { return start == at+1 })
			}
			if len(on) == 0 {
				on = innermost(matching(func(use ast.Node, start, end int) bool {
					return start == at || at == end || start < at && at < end && !inLiteral(use, comment.Pos())
				}))
			}
			switch len(on) {
			case 0:
				report(comment.Pos(), "//trpcgo:skip is not on a registration: write it alone on the line directly above one")
			case 1:
				skipped[on[0]] = true
			default:
				report(comment.Pos(), "//trpcgo:skip is on several registrations: write it alone on the line above one")
			}
		}
	}
	return skipped
}

// inLiteral reports whether pos is in a function literal that node holds.
func inLiteral(node ast.Node, pos token.Pos) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		literal, ok := n.(*ast.FuncLit)
		found = found || ok && literal.Pos() <= pos && pos < literal.End()
		return !found
	})
	return found
}

// innermost returns the nodes that hold no other of the nodes.
func innermost(nodes []ast.Node) []ast.Node {
	return slices.DeleteFunc(slices.Clone(nodes), func(outer ast.Node) bool {
		return slices.ContainsFunc(nodes, func(inner ast.Node) bool {
			return inner != outer && outer.Pos() <= inner.Pos() && inner.End() <= outer.End()
		})
	})
}

// hasCode reports whether anything but a comment starts or ends on the line at.
func hasCode(file *ast.File, line func(token.Pos) int, at int) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		switch n.(type) {
		case nil, *ast.Comment, *ast.CommentGroup:
		default:
			found = found || line(n.Pos()) == at || line(n.End()) == at
		}
		return !found
	})
	return found
}

// readProcedure returns the procedure that call registers at path, with what its
// handler returns. It does not know a handler from source that does not compile.
func readProcedure(call *ast.CallExpr, path string, info *types.Info) (proc Procedure, known bool) {
	id := funcIdent(call.Fun)
	// What the call instantiates is the same however the handler is written.
	args := info.Instances[id].TypeArgs
	if args.Len() == 0 || info.TypeOf(call.Args[2]) == nil {
		return proc, false
	}
	written := Procedure{Path: path, Type: registrationFuncs[id.Name], OutputType: args.At(args.Len() - 1)}
	if args.Len() == 2 {
		written.InputType = args.At(0)
	}
	handler, ok := info.TypeOf(call.Args[2]).Underlying().(*types.Signature)
	if !ok { // nil
		return written, true
	}
	// The names in the handler come first. A tag may refer to an alias that only
	// one of the two names.
	proc = written
	if proc.InputType != nil {
		proc.InputType = handler.Params().At(1).Type()
	}
	proc.OutputType = handler.Results().At(0).Type()
	if stream, ok := types.Unalias(proc.OutputType).(*types.Chan); ok && proc.Type == "subscription" {
		proc.OutputType = stream.Elem()
	}
	proc.Others = []Procedure{written}
	if proc.InputType != nil {
		proc.InputType = typemap.BindTags(proc.InputType, written.InputType)
	}
	proc.OutputType = typemap.BindTags(proc.OutputType, written.OutputType)
	return proc, true
}

// registers reports whether fn is a function that registers a procedure.
func registers(fn *types.Func) bool {
	return fromTrpcgo(fn) && fn.Signature().Recv() == nil && registrationFuncs[fn.Name()] != ""
}

func fromTrpcgo(fn *types.Func) bool {
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == trpcgoPkgPath
}

// calledFunc returns the declaration of the function or method that call names,
// or nil if it calls a value or a method expression, which takes the receiver
// as an argument.
func calledFunc(call *ast.CallExpr, info *types.Info) *types.Func {
	if method, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok && info.Types[method.X].IsType() {
		return nil
	}
	return funcNamed(funcIdent(call.Fun), info)
}

// funcNamed returns the declaration of the function or method that name stands
// for, or nil.
func funcNamed(name *ast.Ident, info *types.Info) *types.Func {
	if fn, ok := info.Uses[name].(*types.Func); ok {
		return fn.Origin()
	}
	return nil
}

// funcIdent returns the identifier that names the function of a call, or nil.
func funcIdent(expr ast.Expr) *ast.Ident {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.SelectorExpr:
			return e.Sel
		case *ast.Ident:
			return e
		default:
			return nil
		}
	}
}
