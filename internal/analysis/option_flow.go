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
	fset            *token.FileSet
	option, builder types.Type              // trpcgo.ProcedureOption and ProcedureBuilder
	knows           map[*types.Package]bool // the packages that import trpcgo, directly or not

	// sources holds every value that a variable or a field is given, and that a
	// function may return. What it does not hold, such as the values of a map,
	// cannot be followed.
	sources map[types.Object][]source
	// zero holds the variables that are declared without a value, and the
	// functions that return none after a panic that they recover from.
	zero map[types.Object]bool
	// unnamed holds the types of the fields of struct types without a name, by
	// the name of the field. A value of one is assigned to any type with the
	// same fields.
	unnamed map[string][]types.Type
	// overwritten is set if the program has the struct behind a builder as a
	// value or a type argument, and so may change a builder in place.
	overwritten bool

	// changed holds the variables with a slice of options whose elements something
	// sets, or that is lost sight of. handedTo holds the variables and parameters
	// that get the slice of another, and aliased the variables on both sides.
	changed  map[types.Object]bool
	handedTo map[types.Object][]types.Object
	aliased  map[types.Object]bool

	arguments map[types.Object][]source // of the calls, by parameter
	// typeUses holds what each use of a generic function, method or type gives
	// its type parameters, by every one of them.
	typeUses map[*types.TypeParam][]*typeArguments

	written []outputParser // those that a registration does not have for itself
	// shared is what an option that cannot be followed may hold: any of those.
	shared  findings
	handled typeutil.Map // what handlers return, and whether that holds a type parameter

	// The answers of searches that are the same for every registration.
	anyUse, anyCall map[types.Object]*findings
}

// source is an expression of a package, or the arguments of call from first on,
// which a parameter such as options ...trpcgo.ProcedureOption holds. Without
// either, nothing is known about the value.
type source struct {
	expr  ast.Expr
	info  *types.Info
	call  *ast.CallExpr
	first int
}

// followOptions reads the packages below pkgs that can hold procedure options,
// which are those that import trpcgo, directly or not.
func followOptions(pkgs []*packages.Package) *optionFlow {
	f := &optionFlow{
		knows:     make(map[*types.Package]bool),
		sources:   make(map[types.Object][]source),
		zero:      make(map[types.Object]bool),
		unnamed:   make(map[string][]types.Type),
		changed:   make(map[types.Object]bool),
		handedTo:  make(map[types.Object][]types.Object),
		aliased:   make(map[types.Object]bool),
		arguments: make(map[types.Object][]source),
		typeUses:  make(map[*types.TypeParam][]*typeArguments),
		anyUse:    make(map[types.Object]*findings),
		anyCall:   make(map[types.Object]*findings),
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
				r := &optionReader{optionFlow: f, info: pkg.TypesInfo, calls: calls, named: make(map[*ast.Ident]bool), own: make(map[*ast.Ident]bool), onlyRead: make(map[*ast.Ident]bool)}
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
		if !calls.isEntered(fn) || calls.hidden[fn] || calls.mayBeDynamic(fn) {
			for param := range fn.Signature().Params().Variables() {
				f.arguments[param] = append(f.arguments[param], source{})
			}
		}
		if slices.ContainsFunc(calls.deferred[fn], func(deferred *types.Func) bool { return calls.recovers[deferred] }) {
			f.zero[fn] = true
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
	seen := map[*types.Func]bool{fn: true}
	for queue := []*types.Func{fn}; len(queue) > 0; queue = queue[1:] {
		for _, caller := range c.by[queue[0]] {
			if len(c.by[caller]) == 0 || c.hidden[caller] {
				return true
			}
			if !seen[caller] {
				seen[caller] = true
				queue = append(queue, caller)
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

	typeOf   ast.Expr            // of the type that is declared
	named    map[*ast.Ident]bool // names the function of a call
	own      map[*ast.Ident]bool // names a parser that a registration has for itself
	onlyRead map[*ast.Ident]bool // names a slice whose elements stay as they are
}

func (r *optionReader) read(n ast.Node) bool {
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
			switch {
			case len(n.Values) == 0:
				r.zero[r.info.Defs[name]] = true
			case len(n.Values) == len(n.Names):
				r.assign(name, source{expr: n.Values[i], info: r.info})
			default:
				r.assign(name, source{})
			}
		}
	case *ast.AssignStmt:
		for i, target := range n.Lhs {
			r.reads(target)
			if len(n.Lhs) == len(n.Rhs) {
				r.assign(target, source{expr: n.Rhs[i], info: r.info})
			} else {
				r.assign(target, source{})
			}
		}
	case *ast.RangeStmt:
		r.assign(n.Key, source{})
		r.assign(n.Value, source{})
		r.reads(n.X)
	case *ast.BinaryExpr:
		r.reads(n.X)
		r.reads(n.Y)
	case *ast.UnaryExpr:
		if n.Op == token.AND { // The pointer may set it.
			r.assign(n.X, source{})
		}
	case *ast.StarExpr:
		r.overwritten = r.overwritten || r.isBuilder(r.info.TypeOf(n))
	case *ast.SelectorExpr: // So may a method that has the pointer.
		if method := r.info.Selections[n]; method != nil && method.Kind() != types.FieldVal {
			_, takesPointer := method.Obj().(*types.Func).Signature().Recv().Type().(*types.Pointer)
			if _, isPointer := method.Recv().Underlying().(*types.Pointer); takesPointer && !isPointer {
				r.assign(n.X, source{})
			}
		}
	case *ast.CaseClause:
		r.addSource(r.info.Implicits[n], source{})
	case *ast.CompositeLit:
		r.readFields(n)
	case *ast.FuncLit:
		r.unknown(n.Type.Params)
	case *ast.FuncType:
		r.unknown(n.Results)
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
			r.addSource(r.info.Defs[name], source{})
		}
	}
}

// readFunction adds what fn returns if it has one result. A deferred call can
// change a result with a name.
func (r *optionReader) readFunction(fn *types.Func, body *ast.BlockStmt) {
	r.in = fn
	r.calls.declared = append(r.calls.declared, fn)
	if body == nil {
		return
	}
	results := fn.Signature().Results()
	inspectBody(body, func(n ast.Node) {
		switch n := n.(type) {
		case *ast.ReturnStmt:
			if results.Len() == 1 && results.At(0).Name() == "" {
				for _, result := range n.Results {
					r.addSource(fn, source{expr: result, info: r.info})
					// Nobody else has a variable of the function once that returns.
					if v := variableNamed(result, r.info); v != nil && isLocal(v) && body.Pos() < v.Pos() && v.Pos() < body.End() {
						r.reads(result)
					}
				}
			}
		case *ast.DeferStmt:
			if literal, ok := ast.Unparen(n.Call.Fun).(*ast.FuncLit); ok {
				inspectBody(literal.Body, func(n ast.Node) {
					if call, ok := n.(*ast.CallExpr); ok && isBuiltin(call, "recover", r.info) {
						r.zero[fn] = true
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
	if isBuiltin(call, "append", r.info) || isBuiltin(call, "len", r.info) || isSliceCopy(fn) {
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
		if value.call != nil && call.Ellipsis.IsValid() {
			value.expr = call.Args[value.first]
		}
		if fromTrpcgo(fn) {
			r.reads(value.expr) // It copies what it keeps.
		} else if variable := variableNamed(value.expr, r.info); variable != nil && r.knows[fn.Pkg()] && !ofInterface(fn) && r.holdsOptions(param.Type()) {
			r.reads(value.expr)
			r.handedTo[variable] = append(r.handedTo[variable], param)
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

// reads notes that the slice that expr names has the same elements afterwards.
func (r *optionReader) reads(expr ast.Expr) {
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		r.onlyRead[e] = true
	case *ast.SelectorExpr:
		r.onlyRead[e.Sel] = true
	}
}

// holdsOptions reports whether t is a slice of procedure options.
func (f *optionFlow) holdsOptions(t types.Type) bool {
	slice, ok := t.Underlying().(*types.Slice)
	return ok && f.option != nil && types.AssignableTo(slice.Elem(), f.option)
}

// mayChange reports whether the elements of the slice that variable holds may be
// others than those it was given. seen holds the variables asked about.
func (f *optionFlow) mayChange(variable types.Object, seen map[types.Object]bool) bool {
	if seen[variable] {
		return false
	}
	seen[variable] = true
	return f.changed[variable] || slices.ContainsFunc(f.handedTo[variable], func(param types.Object) bool { return f.mayChange(param, seen) })
}

// isFull reports whether append copies the slice that variable holds, as that has
// no room for more. Two slices made from one with room share what is in there.
func (f *optionFlow) isFull(variable types.Object, seen map[types.Object]bool) bool {
	if seen[variable] {
		return true
	}
	seen[variable] = true
	return !slices.ContainsFunc(f.values(variable), func(value source) bool {
		if value.call != nil {
			if !value.call.Ellipsis.IsValid() {
				return false
			}
			value.expr = value.call.Args[value.first]
		}
		switch e := ast.Unparen(value.expr).(type) {
		case *ast.CompositeLit:
			return false
		case *ast.Ident, *ast.SelectorExpr:
			from := variableNamed(e, value.info)
			return !value.info.Types[e].IsNil() && (from == nil || !f.isFull(from, seen))
		}
		return true
	})
}

// isBuiltin reports whether call calls the function of Go itself called name.
func isBuiltin(call *ast.CallExpr, name string, info *types.Info) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	return ok && info.Uses[id] == types.Universe.Lookup(name)
}

// isSliceCopy reports whether fn returns a slice of its own with the elements of
// those it is given, one after the other.
func isSliceCopy(fn *types.Func) bool {
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == "slices" && (fn.Name() == "Clone" || fn.Name() == "Concat")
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

// sliceElements returns the elements of a slice literal that writes them in order.
func sliceElements(literal *ast.CompositeLit, info *types.Info) ([]ast.Expr, bool) {
	t := info.TypeOf(literal)
	if t == nil {
		return nil, false
	}
	_, isSlice := t.Underlying().(*types.Slice)
	if !isSlice || slices.ContainsFunc(literal.Elts, func(e ast.Expr) bool { _, keyed := e.(*ast.KeyValueExpr); return keyed }) {
		return nil, false
	}
	return literal.Elts, true
}

// values returns every value of obj, one of them unknown if nothing says all of
// them. The zero value is not among them.
func (f *optionFlow) values(obj types.Object) []source {
	if !f.knows[obj.Pkg()] {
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

func (r *optionReader) addSource(obj types.Object, value source) {
	if obj == nil {
		return
	}
	r.sources[obj] = append(r.sources[obj], value)
	if slice := variableNamed(value.expr, r.info); slice != nil && r.holdsOptions(obj.Type()) {
		r.reads(value.expr)
		r.handedTo[slice] = append(r.handedTo[slice], obj)
		r.aliased[slice], r.aliased[obj] = true, true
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
		r.addSource(variable, value)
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
			r.assign(pair.Key, source{expr: pair.Value, info: r.info})
		} else if i < len(fields) {
			r.addSource(fields[i], source{expr: element, info: r.info})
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
	if _, pointer := converted.Type.Underlying().(*types.Pointer); pointer {
		fields = append(fields, structFields(r.info.TypeOf(call.Args[0]))...)
	}
	for _, field := range fields {
		r.addSource(field, source{})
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

// arguments returns what call gives to the parameters of fn.
func arguments(call *ast.CallExpr, fn *types.Func, info *types.Info) map[types.Object]source {
	params := fn.Signature().Params()
	fixed := params.Len()
	if fn.Signature().Variadic() {
		fixed--
	}
	values := make(map[types.Object]source, params.Len())
	for i := range params.Len() {
		switch {
		case len(call.Args) < fixed: // f(g()), where g returns every argument
			values[params.At(i)] = source{}
		case i == fixed:
			values[params.At(i)] = source{call: call, first: i, info: info}
		default:
			values[params.At(i)] = source{expr: call.Args[i], info: info}
		}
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
