package analysis

import (
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"sync"

	"github.com/befabri/trpcgo/internal/typemap"
	"golang.org/x/tools/go/packages"
)

// optionFlow says where the procedure options of a program come from, for the
// output parsers among them: a parser changes the type that the client gets. It
// knows the packages that are loaded, so not what another one calls or sets, and
// not what reflection does.
type optionFlow struct {
	fset *token.FileSet
	// sources holds every value that a variable or a field is given, and that a
	// function may return. What it does not hold, such as the elements of a
	// slice, cannot be followed.
	sources   map[types.Object][]source
	arguments map[types.Object][]source // of the calls, by parameter
	zero      map[types.Object]bool     // variables declared without a value
	// unnamed holds the types of the fields of struct types without a name, by
	// the name of the field. A value of one is assigned to any type with the
	// same fields.
	unnamed map[string][]types.Type
	read    map[*types.Package]bool
	builder types.Type // trpcgo.ProcedureBuilder
	// shared holds the parsers that are not written on a registration. An
	// option that cannot be followed may hold any of them.
	shared []outputParser
	// overwritten is set if a builder is changed through a pointer to it.
	overwritten bool
}

// source is an expression of a package, or a value nothing is known about if
// expr is nil.
type source struct {
	expr ast.Expr
	info *types.Info
}

type outputParser struct {
	pos     token.Position
	takes   types.Type // nil for WithOutputParser, which takes any value
	returns types.Type
	parse   source // the function it is given
}

// followOptions reads the packages below pkgs that can hold procedure options,
// which are those that import trpcgo, directly or not.
func followOptions(pkgs []*packages.Package) *optionFlow {
	f := &optionFlow{
		sources:   make(map[types.Object][]source),
		arguments: make(map[types.Object][]source),
		zero:      make(map[types.Object]bool),
		unnamed:   make(map[string][]types.Type),
		read:      make(map[*types.Package]bool),
	}
	var importers []*packages.Package
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if pkg.PkgPath == trpcgoPkgPath && pkg.Types != nil {
			if builder := pkg.Types.Scope().Lookup("ProcedureBuilder"); builder != nil {
				f.builder = builder.Type()
			}
		}
		if pkg.PkgPath == trpcgoPkgPath || pkg.Types == nil {
			return
		}
		for _, imported := range pkg.Imports {
			if imported.PkgPath == trpcgoPkgPath || f.read[imported.Types] {
				f.fset, f.read[pkg.Types] = pkg.Fset, true
				importers = append(importers, pkg)
				return
			}
		}
	})
	slices.SortFunc(importers, func(a, b *packages.Package) int { return cmp.Compare(a.PkgPath, b.PkgPath) })
	calls := callers{direct: make(map[*types.Func]bool), hidden: make(map[*types.Func]bool), dynamic: make(map[string]bool)}
	for _, pkg := range importers {
		for _, file := range pkg.Syntax {
			f.readFile(file, pkg.TypesInfo, &calls)
		}
	}
	for _, fn := range calls.declared {
		if !calls.direct[fn] || calls.hidden[fn] || fn.Signature().Recv() != nil && calls.dynamic[fn.Name()] {
			for param := range fn.Signature().Params().Variables() {
				f.arguments[param] = append(f.arguments[param], source{})
			}
		}
	}
	return f
}

// callers tells which parameters have a value that no direct call shows.
type callers struct {
	declared []*types.Func
	direct   map[*types.Func]bool
	hidden   map[*types.Func]bool // used as a value
	dynamic  map[string]bool      // names of the methods called through an interface
}

func (f *optionFlow) readFile(file *ast.File, info *types.Info, calls *callers) {
	declared := make(map[*ast.StructType]bool) // is the type of a declaration
	named := make(map[*ast.Ident]bool)         // names the function of a call
	onProcedure := make(map[*ast.Ident]bool)   // names a parser written on a registration
	unknown := func(fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, field := range fields.List {
			for _, name := range field.Names {
				f.add(info.Defs[name], source{})
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.TypeSpec:
			if st, ok := n.Type.(*ast.StructType); ok && !n.Assign.IsValid() {
				declared[st] = true
			}
		case *ast.StructType:
			if !declared[n] {
				f.addUnnamed(info.TypeOf(n))
			}
		case *ast.ValueSpec:
			for i, name := range n.Names {
				switch {
				case len(n.Values) == 0:
					f.zero[info.Defs[name]] = true
				case len(n.Values) == len(n.Names):
					f.assign(name, source{n.Values[i], info}, info)
				default:
					f.assign(name, source{}, info)
				}
			}
		case *ast.AssignStmt:
			for i, target := range n.Lhs {
				if len(n.Lhs) == len(n.Rhs) {
					f.assign(target, source{n.Rhs[i], info}, info)
				} else {
					f.assign(target, source{}, info)
				}
			}
		case *ast.RangeStmt:
			f.assign(n.Key, source{}, info)
			f.assign(n.Value, source{}, info)
		case *ast.UnaryExpr:
			if n.Op == token.AND { // The pointer may set it.
				f.assign(n.X, source{}, info)
			}
		case *ast.CaseClause:
			f.add(info.Implicits[n], source{})
		case *ast.CompositeLit:
			f.readFields(n, info)
		case *ast.FuncLit:
			unknown(n.Type.Params)
		case *ast.FuncType:
			unknown(n.Results)
		case *ast.FuncDecl:
			unknown(n.Recv)
			if fn, ok := info.Defs[n.Name].(*types.Func); ok {
				f.readResults(n.Body, fn, info)
				calls.declared = append(calls.declared, fn)
			}
		case *ast.CallExpr:
			f.addUnnamed(info.TypeOf(n)) // The function may be in a package that is not read.
			fn := calledFunc(n, info)
			if fn == nil {
				f.readConversion(n, info)
				break
			}
			named[funcIdent(n.Fun)] = true
			calls.direct[fn] = true
			for param, value := range arguments(n, fn, info) {
				f.arguments[param] = append(f.arguments[param], value)
			}
			if registers(fn) && len(n.Args) > 3 {
				for _, option := range n.Args[3:] {
					parsersWritten(option, info, onProcedure)
				}
			}
			if name := funcIdent(n.Fun); setsParser(fn) && !onProcedure[name] {
				f.shared = append(f.shared, f.parserSet(name, n.Args, info))
			}
		case *ast.Ident:
			fn := funcNamed(n, info)
			if fn == nil {
				break
			}
			if recv := fn.Signature().Recv(); recv != nil && types.IsInterface(recv.Type()) {
				calls.dynamic[fn.Name()] = true
			}
			calls.hidden[fn] = calls.hidden[fn] || !named[n]
			if setsParser(fn) && !named[n] {
				f.shared = append(f.shared, f.parserSet(n, nil, info))
			}
		}
		return true
	})
}

// values returns every value of obj, one of them unknown if nothing says all of
// them. The zero value is not among them.
func (f *optionFlow) values(obj types.Object) []source {
	if !f.read[obj.Pkg()] {
		return []source{{}}
	}
	values := slices.Concat(f.sources[obj], f.arguments[obj])
	fromUnnamed := func(t types.Type) bool {
		return types.Identical(t, obj.Type()) || typemap.ContainsTypeParameter(t) || typemap.ContainsTypeParameter(obj.Type())
	}
	// A package that is not loaded may set an exported variable.
	private := f.zero[obj] && (!obj.Exported() || obj.Parent() != obj.Pkg().Scope())
	if len(values) == 0 && !private || isField(obj) && slices.ContainsFunc(f.unnamed[obj.Name()], fromUnnamed) {
		values = append(values, source{})
	}
	return values
}

func isField(obj types.Object) bool {
	variable, ok := obj.(*types.Var)
	return ok && variable.IsField()
}

func (f *optionFlow) add(obj types.Object, value source) {
	if obj != nil {
		f.sources[obj] = append(f.sources[obj], value)
	}
}

// addUnnamed adds the fields of t if it is a struct type without a name.
func (f *optionFlow) addUnnamed(t types.Type) {
	if st, ok := types.Unalias(t).(*types.Struct); ok {
		for field := range st.Fields() {
			f.unnamed[field.Name()] = append(f.unnamed[field.Name()], field.Type())
		}
	}
}

// assign adds value to the variable or the field that target names, if any.
func (f *optionFlow) assign(target ast.Expr, value source, info *types.Info) {
	if variable := variableNamed(target, info); variable != nil {
		f.add(variable, value)
		return
	}
	if star, ok := ast.Unparen(target).(*ast.StarExpr); ok && info.TypeOf(star) != nil {
		f.overwritten = f.overwritten || f.mayBeBuilder(info.TypeOf(star))
	}
}

// mayBeBuilder reports whether t is the struct behind a *trpcgo.ProcedureBuilder,
// by any name, or a type parameter that can stand for it.
func (f *optionFlow) mayBeBuilder(t types.Type) bool {
	if f.builder == nil {
		return false
	}
	if param, ok := types.Unalias(t).(*types.TypeParam); ok {
		constraint, ok := param.Constraint().Underlying().(*types.Interface)
		return !ok || types.Satisfies(f.builder, constraint)
	}
	return types.Identical(t.Underlying(), f.builder.Underlying())
}

// readFields adds the fields that a struct literal sets.
func (f *optionFlow) readFields(literal *ast.CompositeLit, info *types.Info) {
	fields := structFields(info.TypeOf(literal))
	for i, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok && fields != nil {
			f.assign(pair.Key, source{pair.Value, info}, info)
		} else if i < len(fields) {
			f.add(fields[i], source{element, info})
		}
	}
}

// readConversion adds the fields of a struct that call converts from another
// struct type, whose fields are variables of their own.
func (f *optionFlow) readConversion(call *ast.CallExpr, info *types.Info) {
	if converted := info.Types[call.Fun]; converted.IsType() {
		for _, field := range structFields(converted.Type) {
			f.add(field, source{})
		}
	}
}

// structFields returns the fields of t, a struct or a pointer to one.
func structFields(t types.Type) []types.Object {
	if t == nil {
		return nil
	}
	if ptr, ok := t.Underlying().(*types.Pointer); ok {
		t = ptr.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	fields := make([]types.Object, st.NumFields())
	for i := range fields {
		fields[i] = st.Field(i).Origin()
	}
	return fields
}

// readResults adds what fn returns if it has one result. A deferred call can
// change a result with a name.
func (f *optionFlow) readResults(body *ast.BlockStmt, fn *types.Func, info *types.Info) {
	results := fn.Signature().Results()
	if body == nil || results.Len() != 1 || results.At(0).Name() != "" {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if statement, ok := n.(*ast.ReturnStmt); ok && len(statement.Results) == 1 {
			f.add(fn, source{statement.Results[0], info})
		}
		_, inner := n.(*ast.FuncLit)
		return !inner
	})
}

// arguments returns what call gives to the parameters of fn, except the slice of
// the last one.
func arguments(call *ast.CallExpr, fn *types.Func, info *types.Info) map[types.Object]source {
	params := fn.Signature().Params()
	fixed := params.Len()
	if fn.Signature().Variadic() {
		fixed--
	}
	values := make(map[types.Object]source, fixed)
	for i := range fixed {
		if len(call.Args) < fixed { // f(g()), where g returns every argument
			values[params.At(i)] = source{}
		} else {
			values[params.At(i)] = source{call.Args[i], info}
		}
	}
	return values
}

// parsersWritten adds to names each parser that a registration sets with option
// itself. Such a parser is no other's: only trpcgo gets the value.
func parsersWritten(option ast.Expr, info *types.Info, names map[*ast.Ident]bool) {
	call, ok := ast.Unparen(option).(*ast.CallExpr)
	if !ok || !fromTrpcgo(calledFunc(call, info)) {
		return
	}
	names[funcIdent(call.Fun)] = true
	if method, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		parsersWritten(method.X, info, names)
	}
	for _, arg := range call.Args {
		parsersWritten(arg, info, names)
	}
}

// setsParser reports whether fn is OutputParser or one of the two functions
// named WithOutputParser.
func setsParser(fn *types.Func) bool {
	return fromTrpcgo(fn) && (fn.Name() == "OutputParser" || fn.Name() == "WithOutputParser")
}

// parserSet returns the parser that the function called name sets with args,
// whether its type arguments are written or inferred.
func (f *optionFlow) parserSet(name *ast.Ident, args []ast.Expr, info *types.Info) outputParser {
	p := outputParser{pos: f.fset.Position(name.Pos()), returns: types.Universe.Lookup("any").Type()}
	if args := info.Instances[name].TypeArgs; args.Len() == 2 {
		p.takes, p.returns = args.At(0), args.At(1)
	}
	if len(args) == 1 {
		p.parse = source{args[0], info}
	}
	return p
}

// mayTake reports whether p can parse the result of a handler that returns t.
// One that cannot fails every call, so nobody leaves it on such a procedure.
func (p outputParser) mayTake(t types.Type) bool {
	if p.takes == nil || typemap.ContainsTypeParameter(p.takes) || typemap.ContainsTypeParameter(t) {
		return true
	}
	takes, takesAny := p.takes.Underlying().(*types.Interface)
	returned, returnsAny := t.Underlying().(*types.Interface)
	switch {
	case takesAny && returnsAny:
		return true
	case takesAny:
		return types.Implements(t, takes)
	case returnsAny:
		return isNilable(p.takes) || types.Implements(p.takes, returned)
	}
	return types.Identical(p.takes, t)
}

// isNilable reports whether a parser that takes t takes nil as well.
func isNilable(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Map, *types.Slice, *types.Signature, *types.Chan:
		return true
	}
	return false
}

// setOutput gives proc, which has the types of its handler, the type that the
// client gets. If the options of call leave more than one, it returns the
// parsers they may hold instead.
func (f *optionFlow) setOutput(proc *Procedure, call *ast.CallExpr, info *types.Info) []outputParser {
	s := newOptionSearch(f, new(findings))
	s.none = s.settle(func() bool { return s.options(call.Args[3:], call.Ellipsis.IsValid(), info) }) || s.none
	if !s.none && len(s.parsers) == 0 { // Only a function that calls itself passes the option.
		s.none, s.unknown = true, true
	}
	if s.unknown {
		for _, p := range f.shared {
			s.found(p)
		}
	}
	takes := func(p outputParser) bool { return p.mayTake(proc.OutputType) }
	if s.none || slices.ContainsFunc(s.parsers, takes) {
		s.parsers = slices.DeleteFunc(s.parsers, func(p outputParser) bool { return !takes(p) })
	}
	if !s.none {
		proc.OutputType = s.parsers[0].returns
		for i := range proc.Others {
			proc.Others[i].OutputType = proc.OutputType
		}
	}
	for _, p := range s.parsers {
		if !sameOutput(proc.Type, p.returns, proc.OutputType) {
			slices.SortFunc(s.parsers, func(a, b outputParser) int { return comparePositions(a.pos, b.pos) })
			return s.parsers
		}
		other := *proc
		other.OutputType, other.Others = p.returns, nil
		proc.Others = append(proc.Others, other)
	}
	return nil
}

// optionSearch finds the output parser that the options of a registration set.
// The last one counts, so it reads options from the last to the first, up to
// one that surely sets or clears it.
type optionSearch struct {
	*optionFlow
	*findings
	// passed holds the arguments of the call whose result is read. Without them,
	// a parameter may have the argument of any call.
	passed map[types.Object]argument
	pooled bool // whether the calls it reads have the arguments of any call, too

	keeps   map[types.Object]bool // may leave the parser that an option before it set
	visited map[types.Object]bool // false while its values are read
	cyclic  bool                  // whether one of those was needed for itself
	changed bool
}

// argument is what a call passes, which only the search that read the call can
// read. keeps is its answer to option.
type argument struct {
	source
	from  *optionSearch
	keeps func() bool
}

type findings struct {
	parsers []outputParser
	none    bool // the procedure may have no parser
	unknown bool // an option cannot be followed
	calls   int  // how many calls were read with their own arguments
}

func newOptionSearch(f *optionFlow, found *findings) *optionSearch {
	return &optionSearch{optionFlow: f, findings: found, keeps: make(map[types.Object]bool), visited: make(map[types.Object]bool)}
}

// settle returns what search does once its answer does not change: a variable
// may get its value from itself, and so change that of one read before it.
func (s *optionSearch) settle(search func() bool) (keeps bool) {
	for again := true; again; again = s.cyclic && s.changed {
		s.cyclic, s.changed = false, false
		clear(s.visited)
		keeps = search()
	}
	return keeps
}

// found adds p, or the possibility of no parser if p only removes the one set
// before it.
func (s *optionSearch) found(p outputParser) {
	switch {
	case p.takes == nil && s.isNil(p.parse, make(map[types.Object]bool)):
		s.none = true
	case !slices.ContainsFunc(s.parsers, func(known outputParser) bool { return known.pos == p.pos }):
		s.parsers = append(s.parsers, p)
	}
}

// options reports whether args may leave the parser that was set before them.
func (s *optionSearch) options(args []ast.Expr, spread bool, info *types.Info) bool {
	for i, arg := range slices.Backward(args) {
		if spread && i == len(args)-1 {
			s.unknown = true // the elements of a slice
		} else if !s.option(source{arg, info}) {
			return false
		}
	}
	return true
}

// option is options for one of them.
func (s *optionSearch) option(value source) bool {
	switch e := ast.Unparen(value.expr).(type) {
	case *ast.CallExpr:
		switch fn := calledFunc(e, value.info); {
		case value.info.Types[e.Fun].IsType() && len(e.Args) == 1:
			return s.option(source{e.Args[0], value.info})
		case fromTrpcgo(fn):
			return s.builtin(e, fn, value.info)
		case fn != nil:
			return s.result(fn, e, value.info)
		}
	case *ast.Ident, *ast.SelectorExpr:
		if value.info.Types[e].IsNil() {
			return true
		}
		if variable := variableNamed(e, value.info); variable != nil {
			return s.object(variable)
		}
	}
	s.unknown = true
	return true
}

// builtin is option for a call of trpcgo.
func (s *optionSearch) builtin(call *ast.CallExpr, fn *types.Func, info *types.Info) bool {
	switch fn.Name() {
	case "OutputParser", "WithOutputParser":
		s.found(s.parserSet(funcIdent(call.Fun), call.Args, info))
		return false
	case "Procedure", "With":
		if !s.options(call.Args, call.Ellipsis.IsValid(), info) {
			return false
		}
	case "Use", "UseGuard", "WithMeta", "OutputValidator", "WithOutputValidator":
	default:
		s.unknown = true
	}
	if fn.Signature().Recv() == nil {
		return true
	}
	return s.option(source{ast.Unparen(call.Fun).(*ast.SelectorExpr).X, info})
}

// result is option for what call, a call of fn, returns.
func (s *optionSearch) result(fn *types.Func, call *ast.CallExpr, info *types.Info) bool {
	// Functions that call themselves, or each the next one twice, would be read
	// without end.
	const mostCalls = 1000
	switch {
	case s.pooled:
		return s.object(fn)
	case s.calls == mostCalls:
		return s.withAnyCall(fn)
	}
	s.calls++
	inner := newOptionSearch(s.optionFlow, s.findings)
	inner.passed = make(map[types.Object]argument)
	for param, value := range arguments(call, fn, info) {
		inner.passed[param] = argument{value, s, sync.OnceValue(func() bool { return s.option(value) })}
	}
	return inner.settle(func() bool { return inner.object(fn) })
}

// withAnyCall is object for the arguments of any call.
func (s *optionSearch) withAnyCall(obj types.Object) bool {
	pooled := newOptionSearch(s.optionFlow, s.findings)
	pooled.pooled = true
	return pooled.settle(func() bool { return pooled.object(obj) })
}

// object is option for the value of a variable or the result of a function.
func (s *optionSearch) object(obj types.Object) bool {
	if done, seen := s.visited[obj]; seen {
		s.cyclic = s.cyclic || !done
		return s.keeps[obj]
	}
	s.visited[obj] = false
	defer func() { s.visited[obj] = true }()
	_, variable := obj.(*types.Var)
	keeps := s.zero[obj] || isField(obj)
	if variable && s.overwritten {
		s.unknown, keeps = true, true
	}
	if argument, ok := s.passed[obj]; ok {
		keeps = argument.keeps() || keeps
		for _, value := range s.sources[obj] {
			keeps = s.option(value) || keeps
		}
	} else if variable && s.passed != nil && !isLocal(obj) {
		// Another call may have set it.
		outside := newOptionSearch(s.optionFlow, s.findings)
		keeps = outside.settle(func() bool { return outside.object(obj) }) || keeps
	} else {
		for _, value := range s.values(obj) {
			keeps = s.option(value) || keeps
		}
	}
	if keeps && !s.keeps[obj] {
		s.keeps[obj], s.changed = true, true
	}
	return s.keeps[obj]
}

// isLocal reports whether obj is declared in a function.
func isLocal(obj types.Object) bool {
	return !isField(obj) && obj.Pkg() != nil && obj.Parent() != obj.Pkg().Scope()
}

// isNil reports whether value is nil whichever of its sources it has.
func (s *optionSearch) isNil(value source, seen map[types.Object]bool) bool {
	expr := ast.Unparen(value.expr)
	if expr == nil {
		return false
	}
	if value.info.Types[expr].IsNil() {
		return true
	}
	if call, ok := expr.(*ast.CallExpr); ok {
		return value.info.Types[call.Fun].IsType() && len(call.Args) == 1 && s.isNil(source{call.Args[0], value.info}, seen)
	}
	variable := variableNamed(expr, value.info)
	if variable == nil {
		return false
	}
	if seen[variable] {
		return true
	}
	seen[variable] = true
	values := s.values(variable)
	if argument, ok := s.passed[variable]; ok {
		if !argument.from.isNil(argument.source, make(map[types.Object]bool)) {
			return false
		}
		values = s.sources[variable]
	} else if s.passed != nil && !isLocal(variable) {
		s = newOptionSearch(s.optionFlow, s.findings)
	}
	return !slices.ContainsFunc(values, func(value source) bool { return !s.isNil(value, seen) })
}

// variableNamed returns the variable or field that expr names, or nil.
func variableNamed(expr ast.Expr, info *types.Info) *types.Var {
	var name *ast.Ident
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		name = e
	case *ast.SelectorExpr:
		name = e.Sel
	default:
		return nil
	}
	if variable, ok := info.ObjectOf(name).(*types.Var); ok {
		return variable.Origin()
	}
	return nil
}
