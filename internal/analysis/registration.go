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
	"strings"
	"unicode/utf8"

	"github.com/befabri/trpcgo/internal/typemap"
	"golang.org/x/tools/go/packages"
)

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
	path    string // of the procedure, if it is known
	hidden  bool   // whether it is a registration whose path is not known
	open    bool   // whether its types are known only where something calls the function around it
}

func problemsError(problems []problem) error {
	slices.SortFunc(problems, func(a, b problem) int { return comparePositions(a.pos, b.pos) })
	var text strings.Builder
	text.WriteString("cannot generate every registered procedure:\n")
	for _, p := range problems {
		fmt.Fprintf(&text, "\t%s: %s\n", p.pos, p.message)
	}
	if slices.ContainsFunc(problems, func(p problem) bool { return p.hidden || p.open }) {
		text.WriteString("call the registration function with a constant path where the types are known, or ")
	}
	text.WriteString("put //trpcgo:skip on the call to leave the procedure out of the generated client")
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
			problems = append(problems, problem{pos: p.Pos, message: fmt.Sprintf("%q has another kind or other types at %s: narrow the patterns, move one to another package or skip one of the two", p.Path, kept.Pos)})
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

// unreachable returns a problem for each path that the router serves and a tRPC
// client cannot call. A client takes a name for a procedure or for a router, never
// for both, so get hides get.item. The name then would make it look like a promise.
func unreachable(procedures []Procedure) []problem {
	positions := make(map[string]token.Position, len(procedures))
	for _, p := range procedures {
		positions[p.Path] = p.Pos
	}
	var problems []problem
	for _, p := range procedures {
		if slices.Contains(strings.Split(p.Path, "."), "then") {
			problems = append(problems, problem{pos: p.Pos, message: fmt.Sprintf("%q has the name \"then\", which a tRPC client keeps for promises, so it cannot reach the procedure: rename it or skip the procedure", p.Path)})
			continue
		}
		for i, char := range p.Path {
			if parent, taken := positions[p.Path[:i]]; char == '.' && taken {
				problems = append(problems, problem{pos: p.Pos, message: fmt.Sprintf("%q is below the procedure %q at %s, where a tRPC client cannot reach it: rename one, narrow the patterns, move one to another package or skip one of the two", p.Path, p.Path[:i], parent)})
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
	var procedures []Procedure
	var problems []problem
	report := func(pos token.Pos, format string, args ...any) *problem {
		problems = append(problems, problem{pos: pkg.Fset.Position(pos), message: fmt.Sprintf(format, args...)})
		return &problems[len(problems)-1]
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
				report(use.Pos(), "trpcgo.%s is used as a value, which hides the paths it registers", use.(*ast.Ident).Name).hidden = true
				continue
			case len(call.Args) < 3:
				report(call.Pos(), "the path is not a constant string: %s", types.ExprString(call)).hidden = true
				continue
			case !constant:
				report(call.Args[1].Pos(), "the path is not a constant string: %s", types.ExprString(call.Args[1])).hidden = true
				continue
			case !utf8.ValidString(path):
				// TypeScript has no name for such a path, and two would share one.
				report(call.Args[1].Pos(), "the path %q is not valid UTF-8", path).path = path
				continue
			}
			proc, err := procedureOf(call, path, pkg, metas, options)
			if err != nil {
				p := report(call.Pos(), "%v", err)
				p.path, p.open = path, errors.Is(err, errOpenTypes)
				continue
			}
			procedures = append(procedures, proc)
		}
	}
	return procedures, problems
}

var errOpenTypes = errors.New("depend on a type parameter")

// procedureOf returns the procedure that call, a registration in pkg, has at path,
// or what keeps it out of a client.
func procedureOf(call *ast.CallExpr, path string, pkg *packages.Package, metas map[string]typemap.TypeMeta, options *optionFlow) (Procedure, error) {
	needsBroken := func(from string) error {
		return fmt.Errorf("the types of %q need source that does not compile: %v", path, importError(pkg, from))
	}
	proc, known := readProcedure(call, path, pkg.TypesInfo)
	if !known {
		return proc, needsBroken("")
	}
	proc.Pos = pkg.Fset.Position(call.Pos())
	handled := proc.sent()
	if err := options.setOutput(&proc, call, pkg.TypesInfo); err != nil {
		return proc, err
	}
	sent := proc.sent()
	if open := typemap.WritesTypeParameter(proc.InputType, true, metas); open || typemap.WritesTypeParameter(sent, false, metas) {
		if open || typemap.WritesTypeParameter(handled, false, metas) || namesOnlyParametersAround(call, sent, pkg) {
			return proc, fmt.Errorf("the types of %q %w", path, errOpenTypes)
		}
		return proc, fmt.Errorf("the output parser of %q returns a type that names a type parameter of the function that sets it: declare that type outside of the function, with a parameter of its own", path)
	}
	if pkg.IllTyped {
		from, broken := typemap.WritesBrokenType(proc.InputType, true, metas)
		if !broken {
			from, broken = typemap.WritesBrokenType(sent, false, metas)
		}
		if broken {
			return proc, needsBroken(from)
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
	return proc, nil
}

// namesOnlyParametersAround reports whether every type parameter that t refers to
// is one of the declaration that call is in.
func namesOnlyParametersAround(call ast.Node, t types.Type, pkg *packages.Package) bool {
	return !slices.ContainsFunc(typemap.TypeParameters(t), func(param *types.TypeParam) bool {
		pos := param.Obj().Pos()
		return !slices.ContainsFunc(pkg.Syntax, func(file *ast.File) bool {
			return slices.ContainsFunc(file.Decls, func(decl ast.Decl) bool {
				return decl.Pos() <= pos && pos < decl.End() && decl.Pos() <= call.Pos() && call.Pos() < decl.End()
			})
		})
	})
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
		found, unread := registrations(pkg, TypeMetas([]*packages.Package{pkg}), options)
		lacking := slices.ContainsFunc(found, func(p Procedure) bool { return !inClient[p.Path] }) ||
			slices.ContainsFunc(unread, func(p problem) bool { return p.path != "" && !inClient[p.path] })
		hidden := slices.ContainsFunc(unread, func(p problem) bool { return p.hidden })
		// Matching the package helps only if it can be read then.
		obstacle := ""
		if len(pkg.Errors) > 0 {
			obstacle = pkg.Errors[0].Error()
		} else if len(unread) > 0 {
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
func skippedUses(file *ast.File, fset *token.FileSet, uses []ast.Node, report func(token.Pos, string, ...any) *problem) map[ast.Node]bool {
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
	switch {
	case !ok: // nil
		return written, true
	case handler.Params().Len() < args.Len(), handler.Results().Len() == 0:
		return proc, false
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
