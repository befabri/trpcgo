package analysis

import (
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"github.com/befabri/trpcgo/internal/typemap"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// optionFlow says where the procedure options of a program come from, for the
// output parsers among them: a parser changes the type that the client gets. It
// knows the packages that are loaded, so not what another one calls or sets, and
// not what reflection does.
type optionFlow struct {
	optionSlices
	fset    *token.FileSet
	builder types.Type              // trpcgo.ProcedureBuilder
	knows   map[*types.Package]bool // the packages that import trpcgo, directly or not

	// sources holds every value that a variable or a field is given, and that a
	// function may return, by its result. What it does not hold, such as the
	// values of a map, cannot be followed.
	sources map[*types.Var][]source
	// zero holds the variables that are declared without a value, and the results
	// of functions that return none after a panic that they recover from.
	zero map[*types.Var]bool
	// unnamed holds the types of the fields of struct types without a name, by
	// the name of the field. A value of one is assigned to any type with the
	// same fields.
	unnamed map[string][]types.Type
	// overwritten is set if the program has the struct behind a builder as a
	// value or a type argument, and so may change a builder in place.
	overwritten bool

	arguments map[*types.Var][]source // of the calls, by parameter
	// typeUses holds what each use of a generic function, method or type gives
	// its type parameters, by every one of them.
	typeUses map[*types.TypeParam][]*typeArguments

	written []outputParser // those that a registration does not have for itself
	// shared is what an option that cannot be followed may hold: any of those.
	shared  findings
	handled typeutil.Map // what handlers return, and whether that holds a type parameter

	// The answers of searches that are the same for every registration.
	anyUse, anyCall map[*types.Var]*findings
}

// source is an expression of a package, or the arguments of call from first on,
// which a parameter such as options ...trpcgo.ProcedureOption holds. Without
// either, nothing is known about the value.
type source struct {
	expr   ast.Expr
	result int // which one it is, if expr calls a function with several
	call   *ast.CallExpr
	first  int
	info   *types.Info
	to     *types.Var // the variable that gets it, or nil if something reads it at once
}

// typ returns the type of the expression.
func (value source) typ() types.Type {
	t := value.info.TypeOf(value.expr)
	if results, ok := t.(*types.Tuple); ok && value.result < results.Len() {
		return results.At(value.result).Type()
	}
	return t
}

// passesResults reports whether call has the form f(g()), where g returns several
// arguments.
func passesResults(call *ast.CallExpr, info *types.Info) bool {
	if len(call.Args) != 1 {
		return false
	}
	_, several := info.TypeOf(call.Args[0]).(*types.Tuple)
	return several
}

// rest returns the arguments of call from first on as the slice of a parameter.
func rest(call *ast.CallExpr, first int, info *types.Info) source {
	switch {
	case first > len(call.Args): // This does not compile either.
	case !call.Ellipsis.IsValid():
		return source{call: call, first: first, info: info}
	case first < len(call.Args):
		return source{expr: call.Args[first], info: info}
	}
	return source{} // This does not compile.
}

// followOptions reads the packages below pkgs that can hold procedure options,
// which are those that import trpcgo, directly or not.
func followOptions(pkgs []*packages.Package) *optionFlow {
	f := &optionFlow{
		optionSlices: newOptionSlices(),
		knows:        make(map[*types.Package]bool),
		sources:      make(map[*types.Var][]source),
		zero:         make(map[*types.Var]bool),
		unnamed:      make(map[string][]types.Type),
		arguments:    make(map[*types.Var][]source),
		typeUses:     make(map[*types.TypeParam][]*typeArguments),
		anyUse:       make(map[*types.Var]*findings),
		anyCall:      make(map[*types.Var]*findings),
	}
	calls := &callers{
		by: make(map[*types.Func][]*types.Func), hidden: make(map[*types.Func]bool), dynamic: make(map[string][]*types.Signature),
		deferred: make(map[*types.Func][]*types.Func), recovers: make(map[*types.Func]bool),
	}
	var importers []*packages.Package
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if pkg.Types == nil || pkg.TypesInfo == nil {
			return
		}
		for _, selection := range pkg.TypesInfo.Selections {
			if fn, ok := selection.Obj().(*types.Func); ok && ofInterface(fn) {
				calls.dynamic[fn.Name()] = append(calls.dynamic[fn.Name()], fn.Signature())
			}
		}
		if pkg.PkgPath == trpcgoPkgPath {
			if option, builder := pkg.Types.Scope().Lookup("ProcedureOption"), pkg.Types.Scope().Lookup("ProcedureBuilder"); option != nil && builder != nil {
				f.option, f.builder = option.Type(), builder.Type()
			}
			return
		}
		for _, imported := range pkg.Imports {
			if imported.PkgPath == trpcgoPkgPath || f.knows[imported.Types] {
				f.fset, f.knows[pkg.Types] = pkg.Fset, true
				importers = append(importers, pkg)
				return
			}
		}
	})
	slices.SortFunc(importers, func(a, b *packages.Package) int { return cmp.Compare(a.PkgPath, b.PkgPath) })
	for _, pkg := range importers {
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				r := &optionReader{optionFlow: f, info: pkg.TypesInfo, calls: calls, named: make(map[*ast.Ident]bool), own: make(map[*ast.Ident]bool), onlyRead: make(map[*ast.Ident]bool), followed: make(map[*ast.CallExpr]bool), inPlace: make(map[ast.Expr]bool)}
				ast.Inspect(decl, r.read)
			}
		}
	}
	for _, use := range calls.methods {
		if calls.mayBeDynamic(use.method) {
			f.use(use.args)
		}
	}
	for _, fn := range calls.declared {
		unseen := calls.hidden[fn] || calls.mayBeDynamic(fn)
		if unseen || !calls.isEntered(fn) {
			for param := range fn.Signature().Params().Variables() {
				f.arguments[param] = append(f.arguments[param], source{})
			}
		}
		recovers := slices.ContainsFunc(calls.deferred[fn], func(deferred *types.Func) bool { return calls.recovers[deferred] })
		for result := range fn.Signature().Results().Variables() {
			f.changed[result] = f.changed[result] || unseen
			f.zero[result] = f.zero[result] || recovers
		}
	}
	search := newOptionSearch(f, &f.shared)
	search.scope = anyCall
	for _, p := range f.written {
		search.set(p)
	}
	return f
}

// callers tells which parameters have a value that no direct call shows.
type callers struct {
	declared []*types.Func
	by       map[*types.Func][]*types.Func // the functions with a direct call, nil for the value of a variable
	hidden   map[*types.Func]bool          // used as a value
	dynamic  map[string][]*types.Signature // of the methods called through an interface, in any package
	methods  []methodUse                   // of the types that are written with type arguments
	deferred map[*types.Func][]*types.Func // what a function defers
	recovers map[*types.Func]bool
}

// isEntered reports whether the program calls fn, other than from a function
// that only fn leads to.
func (c *callers) isEntered(fn *types.Func) bool {
	return anyOf(fn, func(fn *types.Func) (bool, []*types.Func) {
		return slices.ContainsFunc(c.by[fn], func(caller *types.Func) bool { return len(c.by[caller]) == 0 || c.hidden[caller] }), c.by[fn]
	})
}

// anyOf reports whether found holds for start or for one of those it leads to.
func anyOf[T comparable](start T, found func(T) (bool, []T)) bool {
	seen := map[T]bool{start: true}
	for queue := []T{start}; len(queue) > 0; queue = queue[1:] {
		ok, next := found(queue[0])
		if ok {
			return true
		}
		for _, n := range next {
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return false
}

// mayBeDynamic reports whether fn is a method that a call through an interface
// may reach.
func (c *callers) mayBeDynamic(fn *types.Func) bool {
	return fn.Signature().Recv() != nil && slices.ContainsFunc(c.dynamic[fn.Name()], func(called *types.Signature) bool {
		return maySatisfy(fn.Signature().Params(), called.Params()) && maySatisfy(fn.Signature().Results(), called.Results())
	})
}

// ofInterface reports whether fn is a method of an interface.
func ofInterface(fn *types.Func) bool {
	recv := fn.Signature().Recv()
	return recv != nil && types.IsInterface(recv.Type())
}

// optionReader reads one declaration of a package.
type optionReader struct {
	*optionFlow
	info  *types.Info
	calls *callers
	in    *types.Func // the function that is declared, if it is one

	typeOf   ast.Expr               // of the type that is declared
	named    map[*ast.Ident]bool    // names the function of a call
	own      map[*ast.Ident]bool    // names a parser that a registration has for itself
	onlyRead map[*ast.Ident]bool    // names a slice whose elements stay as they are
	followed map[*ast.CallExpr]bool // appends to a slice for something that is known
	inPlace  map[ast.Expr]bool      // is a struct that nothing copies there
}

func (r *optionReader) read(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.StarExpr, *ast.IndexExpr, *ast.TypeAssertExpr, *ast.UnaryExpr:
		r.readStruct(n.(ast.Expr))
	}
	switch n := n.(type) {
	case *ast.TypeSpec:
		if !n.Assign.IsValid() {
			r.typeOf = n.Type
		}
	case *ast.StructType:
		if n != r.typeOf {
			r.addUnnamed(r.info.TypeOf(n))
		}
	case *ast.ValueSpec:
		for i, name := range n.Names {
			if variable := variableNamed(name, r.info); len(n.Values) == 0 && variable != nil {
				r.zero[variable] = true
			} else if len(n.Values) > 0 {
				r.assign(name, r.valueOf(n.Values, i, len(n.Names)))
			}
		}
	case *ast.AssignStmt:
		for i, target := range n.Lhs {
			r.reads(target)
			r.usesInPlace(target)
			r.assign(target, r.valueOf(n.Rhs, i, len(n.Lhs)))
		}
	case *ast.RangeStmt:
		r.assign(n.Key, source{})
		r.assign(n.Value, source{})
		if t := r.info.TypeOf(n.Value); t != nil {
			r.noteCopy(t)
		}
		r.reads(n.X)
	case *ast.BinaryExpr:
		r.reads(n.X)
		r.reads(n.Y)
	case *ast.UnaryExpr:
		if n.Op == token.AND {
			r.mayBeSet(n.X)
			if variable := variableNamed(n.X, r.info); variable == nil || !isParameter(variable) { // which is a copy itself
				r.usesInPlace(n.X)
			}
		}
	case *ast.StarExpr:
		r.overwritten = r.overwritten || r.isBuilder(r.info.TypeOf(n))
	case *ast.SelectorExpr:
		r.usesInPlace(n.X)
		if method := r.info.Selections[n]; method != nil && method.Kind() != types.FieldVal {
			if isPointer(method.Obj().(*types.Func).Signature().Recv().Type()) && !isPointer(method.Recv()) {
				r.mayBeSet(n.X)
			}
		}
	case *ast.CaseClause:
		if variable, ok := r.info.Implicits[n].(*types.Var); ok {
			r.addSource(variable, source{}, nil)
			r.noteCopy(variable.Type())
		}
	case *ast.CompositeLit:
		r.readFields(n)
	case *ast.FuncLit:
		r.unknown(n.Type.Params)
		r.unknown(n.Type.Results)
	case *ast.FuncDecl:
		r.unknown(n.Recv)
		if fn, ok := r.info.Defs[n.Name].(*types.Func); ok {
			r.readFunction(fn, n.Body)
		}
	case *ast.CallExpr:
		r.readCall(n)
	case *ast.Ident:
		r.readName(n)
	}
	return true
}

// unknown adds a value nothing is known about to what fields declares.
func (r *optionReader) unknown(fields *ast.FieldList) {
	if fields == nil {
		return
	}
	for _, field := range fields.List {
		for _, name := range field.Names {
			r.mayBeSet(name)
		}
	}
}

// mayBeSet notes that something may give the variable that expr names, if any, a
// value that nothing is known about, as whatever has a pointer to it.
func (r *optionReader) mayBeSet(expr ast.Expr) {
	if variable := variableNamed(expr, r.info); variable != nil {
		r.sources[variable] = append(r.sources[variable], source{})
	}
}

// valueOf returns the i-th of the n values that exprs are, one for each or one for
// all, such as a call.
func (r *optionReader) valueOf(exprs []ast.Expr, i, n int) source {
	switch len(exprs) {
	case n:
		return source{expr: exprs[i], info: r.info}
	case 1:
		return source{expr: exprs[0], result: i, info: r.info}
	}
	return source{} // This does not compile.
}

// readFunction adds what fn returns.
func (r *optionReader) readFunction(fn *types.Func, body *ast.BlockStmt) {
	r.in = fn
	r.calls.declared = append(r.calls.declared, fn)
	if body == nil {
		return
	}
	results := fn.Signature().Results()
	for result := range results.Variables() {
		if result.Name() != "" {
			r.zero[result] = true
			if r.holdsOptions(result.Type()) { // The function shares it with each that calls it.
				r.sources[result] = append(r.sources[result], source{})
			}
		}
	}
	inspectBody(body, func(n ast.Node) {
		switch n := n.(type) {
		case *ast.ReturnStmt:
			for i := range results.Len() {
				if len(n.Results) > 0 {
					r.addSource(results.At(i), r.valueOf(n.Results, i, results.Len()), nil)
				}
			}
			for _, result := range n.Results { // Nobody else has a variable of the function then.
				if variable := variableNamed(result, r.info); variable != nil && variable.Kind() == types.LocalVar {
					r.usesInPlace(result)
				}
			}
		case *ast.DeferStmt:
			if literal, ok := ast.Unparen(n.Call.Fun).(*ast.FuncLit); ok {
				inspectBody(literal.Body, func(n ast.Node) {
					if call, ok := n.(*ast.CallExpr); ok && isBuiltin(call, "recover", r.info) {
						for result := range results.Variables() {
							r.zero[result] = true
						}
					}
				})
			} else if deferred := calledFunc(n.Call, r.info); deferred != nil {
				r.calls.deferred[fn] = append(r.calls.deferred[fn], deferred)
			}
		case *ast.CallExpr:
			if isBuiltin(n, "recover", r.info) {
				r.calls.recovers[fn] = true
			}
		}
	})
}

// inspectBody calls visit for every node of a function, without those of the
// functions that it declares.
func inspectBody(body *ast.BlockStmt, visit func(ast.Node)) {
	ast.Inspect(body, func(n ast.Node) bool {
		visit(n)
		_, inner := n.(*ast.FuncLit)
		return !inner
	})
}

func (r *optionReader) readCall(call *ast.CallExpr) {
	r.addUnnamed(r.info.TypeOf(call)) // The function may be in a package that is not read.
	fn := calledFunc(call, r.info)
	switch {
	case isBuiltin(call, "append", r.info) && len(call.Args) > 0:
		if !r.followed[call] {
			r.give(source{expr: call, info: r.info, to: r.lost}, nil)
		}
		for _, arg := range call.Args[1:] {
			r.reads(arg)
		}
	case isBuiltin(call, "len", r.info), isSliceCopy(fn):
		for _, arg := range call.Args {
			r.reads(arg)
		}
	}
	if fn == nil {
		r.readConversion(call)
		return
	}
	name := funcIdent(call.Fun)
	r.named[name] = true
	r.calls.by[fn] = append(r.calls.by[fn], r.in)
	for param, value := range arguments(call, fn, r.info) {
		r.arguments[param] = append(r.arguments[param], value)
		if _, isStruct := param.Type().Underlying().(*types.Struct); isStruct && r.knows[fn.Pkg()] && value.expr != nil {
			r.usesInPlace(value.expr)
		}
		if fromTrpcgo(fn) {
			r.reads(value.expr) // It copies what it keeps.
		} else if r.knows[fn.Pkg()] && !ofInterface(fn) && r.holdsOptions(param.Type()) {
			r.give(value, nil)
		}
	}
	for result := range fn.Signature().Results().Variables() {
		if !r.onlyRead[name] && r.holdsOptions(result.Type()) {
			r.changed[result] = true
		}
	}
	if registers(fn) {
		if args := r.info.Instances[name].TypeArgs; args.Len() > 0 {
			returns := args.At(args.Len() - 1)
			r.handled.Set(returns, typemap.ContainsTypeParameter(returns))
		}
		for _, option := range call.Args[min(3, len(call.Args)):] {
			r.ownParsers(option)
		}
	}
	if setsParser(fn) && !r.own[name] {
		r.written = append(r.written, r.parserFrom(name, call.Args, r.info))
	}
}

func (r *optionReader) readName(name *ast.Ident) {
	for arg := range r.info.Instances[name].TypeArgs.Types() {
		r.overwritten = r.overwritten || r.isBuilder(arg)
	}
	r.use(argumentsOfTypes(name, r.info))
	r.calls.methods = append(r.calls.methods, methodsOf(name, r.info)...)
	if v, ok := r.info.Uses[name].(*types.Var); ok && !r.onlyRead[name] && r.holdsOptions(v.Type()) {
		r.changed[v.Origin()] = true
	}
	if fn := funcNamed(name, r.info); fn != nil && !r.named[name] {
		r.calls.hidden[fn] = true
		if setsParser(fn) {
			r.written = append(r.written, r.parserFrom(name, nil, r.info))
		}
	}
}

// isBuiltin reports whether call calls the function of Go itself called name.
func isBuiltin(call *ast.CallExpr, name string, info *types.Info) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	return ok && info.Uses[id] == types.Universe.Lookup(name)
}

// ownParsers notes each parser that option itself sets, as a registration has
// it. Such a parser is no other's: only trpcgo gets the value.
func (r *optionReader) ownParsers(option ast.Expr) {
	switch e := ast.Unparen(option).(type) {
	case *ast.CompositeLit:
		elements, _ := sliceElements(e, r.info)
		for _, element := range elements {
			r.ownParsers(element)
		}
	case *ast.CallExpr:
		if !fromTrpcgo(calledFunc(e, r.info)) {
			return
		}
		r.own[funcIdent(e.Fun)] = true
		if method, ok := ast.Unparen(e.Fun).(*ast.SelectorExpr); ok {
			r.ownParsers(method.X)
		}
		for _, arg := range e.Args {
			r.ownParsers(arg)
		}
	}
}

// values returns every value of obj, one of them unknown if nothing says all of
// them. The zero value is not among them.
func (f *optionFlow) values(obj *types.Var) []source {
	if !f.knows[obj.Pkg()] {
		return []source{{}}
	}
	values := slices.Concat(f.sources[obj], f.arguments[obj])
	fromUnnamed := func(t types.Type) bool {
		return types.Identical(t, obj.Type()) || typemap.ContainsTypeParameter(t) || typemap.ContainsTypeParameter(obj.Type())
	}
	// A package that is not loaded may set an exported variable.
	private := f.zero[obj] && (!obj.Exported() || obj.Parent() != obj.Pkg().Scope())
	if len(values) == 0 && !private || obj.IsField() && slices.ContainsFunc(f.unnamed[obj.Name()], fromUnnamed) {
		values = append(values, source{})
	}
	return values
}

// addSource adds value to those of variable, which gets it at the expression at if
// that is not nil.
func (r *optionReader) addSource(variable *types.Var, value source, at ast.Expr) {
	value.to = variable
	r.sources[variable] = append(r.sources[variable], value)
	if r.holdsOptions(variable.Type()) {
		r.give(value, at)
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
func (r *optionReader) assign(target ast.Expr, value source) {
	if variable := variableNamed(target, r.info); variable != nil {
		r.addSource(variable, value, target)
	}
}

// isBuilder reports whether t is the struct behind a *trpcgo.ProcedureBuilder, by
// any name.
func (f *optionFlow) isBuilder(t types.Type) bool {
	return f.builder != nil && t != nil && types.Identical(t.Underlying(), f.builder.Underlying())
}

// readFields adds the fields that a struct literal sets.
func (r *optionReader) readFields(literal *ast.CompositeLit) {
	fields := structFields(r.info.TypeOf(literal))
	for i, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok && fields != nil {
			r.reads(pair.Key)
			if field := variableNamed(pair.Key, r.info); field != nil {
				r.addSource(field, source{expr: pair.Value, info: r.info}, nil)
			}
		} else if i < len(fields) {
			r.addSource(fields[i], source{expr: element, info: r.info}, nil)
		}
	}
}

// readConversion adds the fields of a struct that call converts from another
// struct type, whose fields are variables of their own. Two pointers lead to one
// struct, so what one sets the other has.
func (r *optionReader) readConversion(call *ast.CallExpr) {
	converted := r.info.Types[call.Fun]
	if !converted.IsType() || len(call.Args) != 1 {
		return
	}
	fields := structFields(converted.Type)
	for _, field := range structFields(r.info.TypeOf(call.Args[0])) {
		r.changed[field] = true
		if isPointer(converted.Type) {
			fields = append(fields, field)
		}
	}
	for _, field := range fields {
		r.sources[field] = append(r.sources[field], source{})
	}
}

// structFields returns the fields of t, a struct or a pointer to one.
func structFields(t types.Type) []*types.Var {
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
	fields := make([]*types.Var, st.NumFields())
	for i := range fields {
		fields[i] = st.Field(i).Origin()
	}
	return fields
}

// arguments returns what call gives to the parameters of fn.
func arguments(call *ast.CallExpr, fn *types.Func, info *types.Info) map[*types.Var]source {
	params := fn.Signature().Params()
	fixed := params.Len()
	if fn.Signature().Variadic() {
		fixed--
	}
	values := make(map[*types.Var]source, params.Len())
	for i := range params.Len() {
		var value source
		switch {
		case i == fixed:
			value = rest(call, i, info)
		case passesResults(call, info):
			value = source{expr: call.Args[0], result: i, info: info}
		case i < len(call.Args): // or it does not compile
			value = source{expr: call.Args[i], info: info}
		}
		value.to = params.At(i)
		values[params.At(i)] = value
	}
	return values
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
