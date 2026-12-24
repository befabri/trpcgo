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
	// overwritten is set if a builder is changed through a pointer to it, which
	// stored holds the types of.
	overwritten bool
	stored      []types.Type
	// uses holds what each use of a generic function, method or type gives its
	// type parameters, by every one of them.
	uses map[*types.TypeParam][]*typeArguments
}

type typeArguments map[*types.TypeParam]types.Type

// source is an expression of a package, or a value nothing is known about if
// expr is nil.
type source struct {
	expr ast.Expr
	info *types.Info
}

type outputParser struct {
	pos      token.Position
	takes    types.Type // nil for WithOutputParser, which takes any value
	returns  types.Type
	name     string           // of the two types, set by of
	parse    source           // the function it is given
	open     *types.TypeParam // what it takes, if nothing says what that is
	returned *types.Func      // the function that does nothing with it but return it, if any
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
		uses:      make(map[*types.TypeParam][]*typeArguments),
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
	calls := callers{direct: make(map[*types.Func]bool), hidden: make(map[*types.Func]bool), dynamic: make(map[string][]*types.Signature)}
	for _, pkg := range importers {
		for _, file := range pkg.Syntax {
			f.readFile(file, pkg.TypesInfo, &calls)
		}
	}
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if pkg.TypesInfo == nil || pkg.Types == nil {
			return
		}
		for _, selection := range pkg.TypesInfo.Selections {
			if fn, ok := selection.Obj().(*types.Func); ok && ofInterface(fn) {
				calls.dynamic[fn.Name()] = append(calls.dynamic[fn.Name()], fn.Signature())
			}
		}
		if pkg.Module != nil && pkg.PkgPath != trpcgoPkgPath && !f.read[pkg.Types] && isGeneric(pkg.Types) {
			for _, file := range pkg.Syntax {
				f.readGeneric(file, pkg.TypesInfo, &calls)
			}
		}
	})
	for _, use := range calls.methods {
		if calls.mayBeDynamic(use.method) {
			f.use(use.args)
		}
	}
	for _, t := range f.stored {
		f.overwritten = f.overwritten || f.mayBeBuilder(t, make(map[*types.TypeParam]bool))
	}
	fed := f.isFed(&calls)
	shared := f.shared
	f.shared = nil
	for _, p := range shared {
		if fed || p.returned == nil || calls.uses(p.returned) {
			f.shared = append(f.shared, f.usesOf(p)...)
		}
	}
	for _, fn := range calls.declared {
		if !calls.direct[fn] || calls.hidden[fn] || calls.mayBeDynamic(fn) {
			for param := range fn.Signature().Params().Variables() {
				f.arguments[param] = append(f.arguments[param], source{})
			}
		}
	}
	return f
}

// isFed reports whether a package that is not loaded can hand an option to one
// that is read: to a function that nothing calls, or through a variable that is
// declared without a value.
func (f *optionFlow) isFed(calls *callers) bool {
	seen := make(map[types.Type]bool)
	for _, fn := range calls.declared {
		sig := fn.Signature()
		if !calls.uses(fn) && fn.Pkg().Name() != "main" && (holdsOption(sig, seen) || sig.Recv() != nil && holdsOption(sig.Recv().Type(), seen)) {
			return true
		}
	}
	for pkg := range f.read {
		for _, name := range pkg.Scope().Names() {
			if v, ok := pkg.Scope().Lookup(name).(*types.Var); ok && v.Exported() && f.zero[v] && pkg.Name() != "main" && holdsOption(v.Type(), seen) {
				return true
			}
		}
	}
	return false
}

// holdsOption reports whether a value of type t may hold a procedure option, or
// a function of type t take one. seen holds the types that do not.
func holdsOption(t types.Type, seen map[types.Type]bool) bool {
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	if named, ok := t.(*types.Named); ok {
		if pkg := named.Obj().Pkg(); pkg != nil && pkg.Path() == trpcgoPkgPath {
			return named.Obj().Name() == "ProcedureOption" || named.Obj().Name() == "ProcedureBuilder"
		}
		for arg := range named.TypeArgs().Types() {
			if holdsOption(arg, seen) {
				return true
			}
		}
	}
	switch t := t.Underlying().(type) {
	case interface{ Elem() types.Type }: // a pointer, a slice, an array, a map or a channel
		return holdsOption(t.Elem(), seen)
	case *types.Struct:
		for field := range t.Fields() {
			if holdsOption(field.Type(), seen) {
				return true
			}
		}
	case *types.Signature:
		for param := range t.Params().Variables() {
			if holdsOption(param.Type(), seen) {
				return true
			}
		}
	case *types.Interface:
		for method := range t.Methods() {
			for result := range method.Signature().Results().Variables() {
				if holdsOption(result.Type(), seen) {
					return true
				}
			}
		}
	}
	return false
}

// callers tells which parameters have a value that no direct call shows.
type callers struct {
	declared []*types.Func
	direct   map[*types.Func]bool
	hidden   map[*types.Func]bool          // used as a value
	dynamic  map[string][]*types.Signature // of the methods called through an interface, in any package
	methods  []methodUse                   // of the types that are written with type arguments
}

// uses reports whether the program that is loaded calls fn or has it as a value.
func (c *callers) uses(fn *types.Func) bool {
	runs := fn.Name() == "init" || fn.Name() == "main" && fn.Pkg().Name() == "main"
	return runs && fn.Signature().Recv() == nil || c.direct[fn] || c.hidden[fn] || c.mayBeDynamic(fn)
}

// mayBeDynamic reports whether fn is a method that a call through an interface
// may reach.
func (c *callers) mayBeDynamic(fn *types.Func) bool {
	return fn.Signature().Recv() != nil && slices.ContainsFunc(c.dynamic[fn.Name()], func(called *types.Signature) bool {
		return maySatisfy(fn.Signature().Params(), called.Params()) && maySatisfy(fn.Signature().Results(), called.Results())
	})
}

// maySatisfy reports whether a and b are the same types, whatever their type
// parameters are.
func maySatisfy(a, b *types.Tuple) bool {
	if a.Len() != b.Len() {
		return false
	}
	for i := range a.Len() {
		x, y := a.At(i).Type(), b.At(i).Type()
		if !types.Identical(x, y) && !typemap.ContainsTypeParameter(x) && !typemap.ContainsTypeParameter(y) {
			return false
		}
	}
	return true
}

type methodUse struct {
	method *types.Func
	args   typeArguments // of the parameters that the receiver has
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
	returned := make(map[*ast.Ident]*types.Func) // names a parser that a function only returns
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
		case *ast.SelectorExpr: // So may a method that has the pointer.
			if method := info.Selections[n]; method != nil && method.Kind() != types.FieldVal {
				_, takesPointer := method.Obj().(*types.Func).Signature().Recv().Type().(*types.Pointer)
				if _, isPointer := method.Recv().Underlying().(*types.Pointer); takesPointer && !isPointer {
					f.assign(n.X, source{}, info)
				}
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
				names := make(map[*ast.Ident]bool)
				for _, result := range resultsReturned(n.Body) {
					parsersHeld(result, info, names)
				}
				for name := range names {
					returned[name] = fn
				}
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
				p := f.parserSet(name, n.Args, info)
				p.returned = returned[name]
				f.shared = append(f.shared, p)
			}
		case *ast.Ident:
			f.use(argumentsOfTypes(n, info))
			calls.methods = append(calls.methods, methodsOf(n, info)...)
			fn := funcNamed(n, info)
			if fn == nil {
				break
			}
			calls.hidden[fn] = calls.hidden[fn] || !named[n]
			if setsParser(fn) && !named[n] {
				f.shared = append(f.shared, f.parserSet(n, nil, info))
			}
		}
		return true
	})
}

// isGeneric reports whether pkg declares anything with type parameters.
func isGeneric(pkg *types.Package) bool {
	if pkg == nil {
		return false
	}
	return slices.ContainsFunc(pkg.Scope().Names(), func(name string) bool {
		switch t := pkg.Scope().Lookup(name).Type().(type) {
		case *types.Signature:
			return t.TypeParams().Len() > 0
		case interface{ TypeParams() *types.TypeParamList }: // an alias or a defined type
			return t.TypeParams().Len() > 0
		}
		return false
	})
}

// readGeneric reads a file of a package that does not import trpcgo, and so has
// options and builders as type arguments only.
func (f *optionFlow) readGeneric(file *ast.File, info *types.Info, calls *callers) {
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, target := range n.Lhs {
				f.store(target, info)
			}
		case *ast.RangeStmt:
			f.store(n.Key, info)
			f.store(n.Value, info)
		case *ast.Ident:
			f.use(argumentsOfTypes(n, info))
			calls.methods = append(calls.methods, methodsOf(n, info)...)
		}
		return true
	})
}

// ofInterface reports whether fn is a method of an interface.
func ofInterface(fn *types.Func) bool {
	recv := fn.Signature().Recv()
	return recv != nil && types.IsInterface(recv.Type())
}

// use adds what one use gives to type parameters.
func (f *optionFlow) use(args typeArguments) {
	for param := range args {
		f.uses[param] = append(f.uses[param], &args)
	}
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
	} else {
		f.store(target, info)
	}
}

// store adds the type of target if it is what a pointer leads to.
func (f *optionFlow) store(target ast.Expr, info *types.Info) {
	if star, ok := ast.Unparen(target).(*ast.StarExpr); ok && info.TypeOf(star) != nil {
		f.stored = append(f.stored, types.Unalias(info.TypeOf(star)))
	}
}

// isBuilder reports whether t is the struct behind a *trpcgo.ProcedureBuilder, by
// any name.
func (f *optionFlow) isBuilder(t types.Type) bool {
	return f.builder != nil && types.Identical(t.Underlying(), f.builder.Underlying())
}

// mayBeBuilder is isBuilder, for a type parameter if a use gives it that struct.
func (f *optionFlow) mayBeBuilder(t types.Type, seen map[*types.TypeParam]bool) bool {
	param, ok := types.Unalias(t).(*types.TypeParam)
	if !ok {
		return f.isBuilder(t)
	}
	if seen[param] {
		return false
	}
	seen[param] = true
	return slices.ContainsFunc(f.uses[param], func(use *typeArguments) bool { return f.mayBeBuilder((*use)[param], seen) })
}

// instances returns t as each use of the generic functions, methods and types
// around it has it. It returns t itself, too, where nothing says what a type
// parameter is, and where there is no last instance. There may be more than it
// returns if all is false.
func (f *optionFlow) instances(t types.Type) (closed []types.Type, all bool) {
	type instance struct {
		types.Type
		name string
		uses []*typeArguments // that led to it
	}
	const most = 1000
	found := []instance{{Type: t, name: types.TypeString(t, nil)}}
	named := map[string][]types.Type{found[0].name: {t}}
	for i := 0; i < len(found); i++ {
		from, used := found[i], false
		for _, param := range typemap.TypeParameters(from.Type) {
			for _, use := range f.uses[param] {
				t, changed := typemap.Substitute(from.Type, *use)
				if !changed {
					continue
				}
				used = true
				// A function that calls itself with an alias of its type parameter
				// gives one Go type names without end, one for each use again.
				if slices.Contains(from.uses, use) {
					if !slices.ContainsFunc(found, func(known instance) bool {
						return types.Identical(known.Type, t) && typemap.SameClient(known.Type, t)
					}) {
						closed = append(closed, found[0].Type)
					}
					continue
				}
				name := types.TypeString(t, nil)
				if slices.ContainsFunc(named[name], func(known types.Type) bool { return types.Identical(known, t) }) {
					continue
				}
				if len(found) == most {
					return closed, false
				}
				found = append(found, instance{t, name, append(slices.Clone(from.uses), use)})
				named[name] = append(named[name], t)
			}
			if used { // A use gives all the parameters of its function an argument.
				break
			}
		}
		if !used {
			closed = append(closed, from.Type)
		}
	}
	if len(closed) == 0 { // Only the function itself calls it.
		closed = append(closed, t)
	}
	return closed, true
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
	if results.Len() != 1 || results.At(0).Name() != "" {
		return
	}
	for _, result := range resultsReturned(body) {
		f.add(fn, source{result, info})
	}
}

// resultsReturned returns what the return statements of a function with body
// return.
func resultsReturned(body *ast.BlockStmt) []ast.Expr {
	if body == nil {
		return nil
	}
	var results []ast.Expr
	ast.Inspect(body, func(n ast.Node) bool {
		if statement, ok := n.(*ast.ReturnStmt); ok {
			results = append(results, statement.Results...)
		}
		_, inner := n.(*ast.FuncLit)
		return !inner
	})
	return results
}

// give adds args for params, and returns given, which may be nil before.
func (given typeArguments) give(params *types.TypeParamList, args *types.TypeList) typeArguments {
	for i := range min(params.Len(), args.Len()) {
		if given == nil {
			given = make(typeArguments)
		}
		given[params.At(i)] = args.At(i)
	}
	return given
}

// argumentsOfTypes returns what name gives to the type parameters of the
// function, the receiver of the method, or the type that it stands for.
func argumentsOfTypes(name *ast.Ident, info *types.Info) (given typeArguments) {
	instance := info.Instances[name]
	switch obj := info.Uses[name].(type) {
	case *types.Func:
		given = given.give(obj.Signature().TypeParams(), instance.TypeArgs)
		if recv := obj.Signature().Recv(); recv != nil {
			t := types.Unalias(recv.Type())
			if ptr, ok := t.(*types.Pointer); ok {
				t = types.Unalias(ptr.Elem())
			}
			if named, ok := t.(*types.Named); ok {
				given = given.give(obj.Origin().Signature().RecvTypeParams(), named.TypeArgs())
			}
		}
	case *types.TypeName:
		switch t := obj.Type().(type) {
		case *types.Alias:
			given = given.give(t.TypeParams(), instance.TypeArgs)
		case *types.Named:
			given = given.give(t.TypeParams(), instance.TypeArgs)
		}
	}
	return given
}

// methodsOf returns the methods of the type that name stands for, if it is
// written with type arguments.
func methodsOf(name *ast.Ident, info *types.Info) []methodUse {
	instance, ok := info.Instances[name]
	if !ok {
		return nil
	}
	named, ok := types.Unalias(instance.Type).(*types.Named)
	if !ok {
		return nil
	}
	var uses []methodUse
	for method := range named.Origin().Methods() {
		uses = append(uses, methodUse{method, typeArguments(nil).give(method.Signature().RecvTypeParams(), named.TypeArgs())})
	}
	return uses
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

// parsersWritten adds to names each parser that option itself sets, as a
// registration or a function that returns it has it. Such a parser is no
// other's: only trpcgo gets the value.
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

// parsersHeld is parsersWritten, for a slice or a struct of options as well.
func parsersHeld(value ast.Expr, info *types.Info, names map[*ast.Ident]bool) {
	literal, ok := ast.Unparen(value).(*ast.CompositeLit)
	if !ok {
		parsersWritten(value, info, names)
		return
	}
	for _, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok {
			element = pair.Value
		}
		parsersHeld(element, info, names)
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
	return p.of(p.types())
}

// with returns p with args for the type parameters of its types.
func (p outputParser) with(args typeArguments) outputParser {
	both, changed := typemap.Substitute(p.types(), args)
	if !changed {
		return p
	}
	return p.of(both)
}

// types returns the two types of p in one, so that a use of the function around
// it gives both the same arguments.
func (p outputParser) types() types.Type {
	if p.takes == nil {
		return types.NewStruct(nil, nil)
	}
	return types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, nil, "Takes", p.takes, false),
		types.NewField(token.NoPos, nil, "Returns", p.returns, false),
	}, nil)
}

// of returns p with the types that [outputParser.types] returned.
func (p outputParser) of(both types.Type) outputParser {
	if st := both.(*types.Struct); st.NumFields() == 2 {
		p.takes, p.returns = st.Field(0).Type(), st.Field(1).Type()
	}
	p.name = types.TypeString(both, nil)
	return p
}

// equals reports whether p and other are one, up to the names of their types.
func (p outputParser) equals(other outputParser) bool {
	return p.pos == other.pos && p.name == other.name && types.Identical(p.types(), other.types())
}

// usesOf returns p as each use of the generic functions around it has it.
func (f *optionFlow) usesOf(p outputParser) []outputParser {
	var parsers []outputParser
	instances, all := f.instances(p.types())
	for _, t := range instances {
		p := p.of(t)
		p.open, _ = types.Unalias(p.takes).(*types.TypeParam)
		parsers = append(parsers, p)
	}
	if !all {
		parsers = append(parsers, p)
	}
	return parsers
}

// mayTake reports whether p can parse the result of a handler that returns t.
// One that cannot fails every call, so nobody leaves it on such a procedure.
func (p outputParser) mayTake(t types.Type) bool {
	if p.takes == nil || typemap.ContainsTypeParameter(t) {
		return true
	}
	if param, ok := types.Unalias(p.takes).(*types.TypeParam); ok {
		constraint := param.Constraint().Underlying().(*types.Interface)
		return types.IsInterface(t) || typemap.ContainsTypeParameter(constraint) || types.Satisfies(t, constraint)
	}
	if typemap.ContainsTypeParameter(p.takes) {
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
	s := newOptionSearch(f, &findings{known: make(map[parserKey][]outputParser)})
	s.none = s.settle(func() bool { return s.options(call.Args[3:], call.Ellipsis.IsValid(), info) }) || s.none
	if !s.none && len(s.parsers) == 0 { // Only a function that calls itself passes the option.
		s.none, s.unknown = true, true
	}
	if s.unknown {
		for _, p := range f.shared {
			s.found(p)
		}
	}
	for i, p := range s.parsers {
		if p.open != nil && p.mayTake(proc.OutputType) { // Then it is one that takes this type.
			s.parsers[i] = p.with(typeArguments{p.open: proc.OutputType})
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
	reads  *types.Func   // the function whose result is read, if any
	caller *optionSearch // the search that led to this one
	// passed holds the arguments of the call whose result is read. Without them,
	// a parameter may have the argument of any call.
	passed   map[types.Object]argument
	typeArgs typeArguments // of that call
	pooled   bool          // whether the calls it reads have the arguments of any call, too
	outside  bool          // whether any use of a generic function may have led here

	keeps   map[types.Object]bool // may leave the parser that an option before it set
	visited map[types.Object]bool // false while its values are read
	cyclic  bool                  // whether one of those was needed for itself
	changed bool
}

// argument is what a call passes, which only the search that read the call can
// read. These are its answers to option and isNil.
type argument struct{ keeps, isNil func() bool }

type findings struct {
	parsers []outputParser
	known   map[parserKey][]outputParser // the same
	none    bool                         // the procedure may have no parser
	unknown bool                         // an option cannot be followed
	calls   int                          // how many calls were read with their own arguments
}

type parserKey struct {
	pos  token.Position
	name string
}

func (f *findings) add(p outputParser) {
	key := parserKey{p.pos, p.name}
	if !slices.ContainsFunc(f.known[key], p.equals) {
		f.parsers = append(f.parsers, p)
		f.known[key] = append(f.known[key], p)
	}
}

// inner returns a search for what s has come to.
func (s *optionSearch) inner() *optionSearch {
	inner := newOptionSearch(s.optionFlow, s.findings)
	inner.caller = s
	return inner
}

// isReading reports whether s is part of a search for the result of fn.
func (s *optionSearch) isReading(fn *types.Func) bool {
	return s != nil && (s.reads == fn || s.caller.isReading(fn))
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
	case s.outside:
		for _, p := range s.usesOf(p.with(s.typeArgs)) {
			s.findings.add(p)
		}
	default:
		s.findings.add(p.with(s.typeArgs))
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
	// Functions that each call the next one twice would be read without end.
	const mostCalls = 1000
	switch {
	case s.pooled:
		return s.object(fn)
	case s.isReading(fn), s.calls == mostCalls:
		return s.withAnyCall(fn)
	}
	s.calls++
	inner := s.inner()
	inner.reads = fn
	inner.passed, inner.outside = make(map[types.Object]argument), s.outside
	for param, value := range arguments(call, fn, info) {
		inner.passed[param] = argument{
			sync.OnceValue(func() bool { return s.option(value) }),
			sync.OnceValue(func() bool { return s.isNil(value, make(map[types.Object]bool)) }),
		}
	}
	inner.typeArgs = argumentsOfTypes(funcIdent(call.Fun), info)
	for param, arg := range inner.typeArgs { // of the function that calls
		inner.typeArgs[param], _ = typemap.Substitute(arg, s.typeArgs)
	}
	return inner.settle(func() bool { return inner.object(fn) })
}

// withAnyCall is object for the arguments of any call.
func (s *optionSearch) withAnyCall(obj types.Object) bool {
	pooled := s.inner()
	pooled.pooled, pooled.outside = true, true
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
	} else if variable && (!isLocal(obj) || s.arguments[obj] != nil) && (s.passed != nil || !s.outside) {
		// Another function, or another call of this one, may have set it.
		outside := s.inner()
		outside.outside = true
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
		if !argument.isNil() {
			return false
		}
		values = s.sources[variable]
	} else if s.passed != nil && !isLocal(variable) {
		s = s.inner()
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
