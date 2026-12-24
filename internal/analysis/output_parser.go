package analysis

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"sync"

	"github.com/befabri/trpcgo/internal/typemap"
)

type outputParser struct {
	pos     token.Position
	takes   types.Type // nil for WithOutputParser, which takes any value
	returns types.Type
	name    string           // of the two types, set by of
	generic bool             // whether a type parameter is left in what it takes
	parse   source           // the function it is given
	open    *types.TypeParam // what it takes, if nothing says what that is
	// adapted is set if it was followed to a registration and takes the type of no
	// handler. Then it takes what a middleware makes of a result.
	adapted bool
}

// setsParser reports whether fn is OutputParser or one of the two functions
// named WithOutputParser.
func setsParser(fn *types.Func) bool {
	return fromTrpcgo(fn) && (fn.Name() == "OutputParser" || fn.Name() == "WithOutputParser")
}

// parserFrom returns the parser that the function called name sets with args,
// whether its type arguments are written or inferred.
func (f *optionFlow) parserFrom(name *ast.Ident, args []ast.Expr, info *types.Info) outputParser {
	p := outputParser{pos: f.fset.Position(name.Pos()), returns: types.Universe.Lookup("any").Type()}
	if args := info.Instances[name].TypeArgs; args.Len() == 2 {
		p.takes, p.returns = args.At(0), args.At(1)
	}
	if len(args) == 1 {
		p.parse = source{expr: args[0], info: info}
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
		p.generic = typemap.ContainsTypeParameter(p.takes)
	}
	p.name = types.TypeString(both, nil)
	return p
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

// mayTake reports whether p can parse the result of a handler that returns t, a
// type that holds a type parameter if generic is set. One that cannot fails every
// call, so nobody leaves it on such a procedure.
func (p outputParser) mayTake(t types.Type, generic bool) bool {
	if p.takes == nil || generic || types.Identical(p.takes, t) {
		return true
	}
	if param, ok := types.Unalias(p.takes).(*types.TypeParam); ok {
		constraint := param.Constraint().Underlying().(*types.Interface)
		return types.IsInterface(t) || typemap.ContainsTypeParameter(constraint) || types.Satisfies(t, constraint)
	}
	if p.generic {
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
	return false
}

// takesNoResult reports whether p cannot parse what any handler returns.
func (f *optionFlow) takesNoResult(p outputParser) bool {
	if p.takes == nil || p.generic || f.handled.At(p.takes) != nil {
		return false
	}
	takes := false
	f.handled.Iterate(func(t types.Type, generic any) { takes = takes || p.mayTake(t, generic.(bool)) })
	return !takes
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
// client gets. It returns an error if the options of call leave more than one.
func (f *optionFlow) setOutput(proc *Procedure, call *ast.CallExpr, info *types.Info) error {
	s := newOptionSearch(f, new(findings))
	s.none = s.settle(func() bool { return s.elements(source{call: call, first: 3, info: info}) }) || s.none
	if !s.none && len(s.list) == 0 { // Only a function that calls itself passes the option.
		s.none, s.unknown = true, true
	}
	generic := typemap.ContainsTypeParameter(proc.OutputType)
	var parsers, others parserSet
	sort := func(list []outputParser) {
		for _, p := range list {
			switch takes := p.mayTake(proc.OutputType, generic); {
			case takes && p.open != nil: // Then it is one that takes this type.
				parsers.add(p.with(typeArguments{p.open: proc.OutputType}))
			case takes || p.adapted:
				parsers.add(p)
			case !s.none:
				others.add(p)
			}
		}
	}
	if s.unknown {
		s.join(&f.shared)
	}
	sort(s.list)
	if len(parsers.list) == 0 && !s.none {
		parsers = others
	}
	if !s.none {
		proc.OutputType = parsers.list[0].returns
		for i := range proc.Others {
			proc.Others[i].OutputType = proc.OutputType
		}
	}
	for _, p := range parsers.list {
		if !sameOutput(proc.Type, p.returns, proc.OutputType) {
			return parsersError(proc.Path, parsers.list, call)
		}
		other := *proc
		other.OutputType, other.Others = p.returns, nil
		proc.Others = append(proc.Others, other)
	}
	return nil
}

// parsersError says that call, which registers path, may set any of parsers.
func parsersError(path string, parsers []outputParser, call *ast.CallExpr) error {
	slices.SortFunc(parsers, func(a, b outputParser) int { return comparePositions(a.pos, b.pos) })
	var at []string
	for _, p := range parsers {
		at = append(at, p.pos.String())
	}
	at = slices.Compact(at) // A generic function makes several at one place.
	advice := "write the parser on the registration, or trpcgo.WithOutputParser(nil) last if it has none"
	if call.Ellipsis.IsValid() { // Nothing can follow those.
		advice = fmt.Sprintf("pass trpcgo.Procedure(%[1]s...).With and the parser, or trpcgo.Procedure(%[1]s...).WithOutputParser(nil) if it has none", types.ExprString(call.Args[len(call.Args)-1]))
	}
	return fmt.Errorf("the options of %q may hold the output parser at %s: %s", path, strings.Join(at, " and at "), advice)
}

// parserSet holds each parser once.
type parserSet struct {
	list  []outputParser
	known map[parserKey][]int // where the list has them
}

type parserKey struct {
	pos  token.Position
	name string
}

func (s *parserSet) add(p outputParser) {
	key := parserKey{p.pos, p.name}
	for _, i := range s.known[key] {
		if types.Identical(p.types(), s.list[i].types()) {
			s.list[i].adapted = s.list[i].adapted || p.adapted
			return
		}
	}
	if s.known == nil {
		s.known = make(map[parserKey][]int)
	}
	s.known[key] = append(s.known[key], len(s.list))
	s.list = append(s.list, p)
}

// findings is what a search has found.
type findings struct {
	parserSet
	none    bool // the procedure may have no parser
	unknown bool // an option cannot be followed
	calls   int  // how many calls were read with their own arguments

	keeps  bool               // the answer of a search that is kept
	joined map[*findings]bool // those that are part of these
}

// join adds other, and returns its answer.
func (f *findings) join(other *findings) bool {
	if !f.joined[other] {
		if f.joined == nil {
			f.joined = make(map[*findings]bool)
		}
		f.joined[other] = true
		f.none, f.unknown = f.none || other.none, f.unknown || other.unknown
		for _, p := range other.list {
			f.add(p)
		}
	}
	return other.keeps
}

// optionSearch finds the output parser that the options of a registration set.
// The last one counts, so it reads options from the last to the first, up to
// one that surely sets or clears it.
type optionSearch struct {
	*optionFlow
	*findings
	scope scope

	// If the search reads the result of one call, these are the function, the
	// search that came to the call, the arguments, and those for the type
	// parameters. In the scope theCall, a parameter that is not in passed
	// belongs to the function that registers.
	function *types.Func
	caller   *optionSearch
	passed   map[types.Object]argument
	typeArgs typeArguments

	mayKeep map[types.Object]bool // may leave the parser that an option before it set
	visited map[types.Object]bool // false while its values are read
	cyclic  bool                  // whether one of those was needed for itself
	changed bool
}

// scope says which calls may have led to the code that a search reads.
type scope int

const (
	// theCall is the call of the function that registers, or from there one call
	// of each function whose result is read.
	theCall scope = iota
	// anyUse is what sets a variable that other functions share. Those may have
	// any type arguments, and from there each call is read by itself.
	anyUse
	// anyCall gives each function the arguments of all its calls. That is where a
	// function that calls itself leads to, and it always ends.
	anyCall
)

// argument is what a call passes, which only the search that read the call can
// read. These are its answers to option and isNil.
type argument struct{ keeps, isNil func() bool }

func newOptionSearch(f *optionFlow, found *findings) *optionSearch {
	return &optionSearch{optionFlow: f, findings: found, mayKeep: make(map[types.Object]bool), visited: make(map[types.Object]bool)}
}

// inner returns a search for what s has come to.
func (s *optionSearch) inner(scope scope) *optionSearch {
	inner := newOptionSearch(s.optionFlow, s.findings)
	inner.caller, inner.scope = s, scope
	return inner
}

// isReading reports whether s is part of a search for the result of fn.
func (s *optionSearch) isReading(fn *types.Func) bool {
	return s != nil && (s.function == fn || s.caller.isReading(fn))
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

// set adds p, or the possibility of no parser if p only removes the one set
// before it.
func (s *optionSearch) set(p outputParser) {
	if p.takes == nil && s.isNil(p.parse, make(map[types.Object]bool)) {
		s.none = true
		return
	}
	parsers := []outputParser{p.with(s.typeArgs)}
	if s.scope != theCall {
		parsers = s.usesOf(parsers[0])
	}
	for _, p := range parsers {
		p.adapted = s.scope != anyCall && s.takesNoResult(p)
		s.add(p)
	}
}

// elements reports whether the options in a slice may leave the parser that was
// set before them.
func (s *optionSearch) elements(slice source) bool {
	each := func(args []ast.Expr, read func(source) bool) bool {
		for _, arg := range slices.Backward(args) {
			if !read(source{expr: arg, info: slice.info}) {
				return false
			}
		}
		return true
	}
	if call := slice.call; call != nil {
		if args := call.Args[slice.first:]; !call.Ellipsis.IsValid() {
			return each(args, s.option)
		}
		slice.expr = call.Args[slice.first]
	}
	switch e := ast.Unparen(slice.expr).(type) {
	case *ast.CompositeLit:
		if elements, ok := sliceElements(e, slice.info); ok {
			return each(elements, s.option)
		}
	case *ast.CallExpr:
		switch fn := calledFunc(e, slice.info); {
		case isBuiltin(e, "make", slice.info): // An option that is nil does nothing.
			return true
		case isBuiltin(e, "append", slice.info):
			base := variableNamed(e.Args[0], slice.info)
			done, reading := s.visited[base]
			// What a variable gets itself is there when that is read.
			if grows := reading && !done && !s.aliased[base]; base != nil && !grows && !s.isFull(base, make(map[types.Object]bool)) {
				break
			}
			return s.elements(source{call: e, first: 1, info: slice.info}) && s.elements(source{expr: e.Args[0], info: slice.info})
		case isSliceCopy(fn) && !e.Ellipsis.IsValid():
			return each(e.Args, s.elements)
		case slice.info.Types[e.Fun].IsType() && len(e.Args) == 1:
			return s.elements(source{expr: e.Args[0], info: slice.info})
		case fn != nil && !fromTrpcgo(fn):
			return s.result(fn, e, slice.info)
		}
	case *ast.Ident, *ast.SelectorExpr:
		if slice.info.Types[e].IsNil() {
			return true
		}
		if variable := variableNamed(e, slice.info); variable != nil && !s.mayChange(variable, make(map[types.Object]bool)) {
			return s.object(variable)
		}
	}
	s.unknown = true
	return true
}

// option is elements for a single option.
func (s *optionSearch) option(value source) bool {
	switch e := ast.Unparen(value.expr).(type) {
	case *ast.CallExpr:
		switch fn := calledFunc(e, value.info); {
		case value.info.Types[e.Fun].IsType() && len(e.Args) == 1:
			return s.option(source{expr: e.Args[0], info: value.info})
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
		s.set(s.parserFrom(funcIdent(call.Fun), call.Args, info))
		return false
	case "Procedure", "With":
		if !s.elements(source{call: call, info: info}) {
			return false
		}
	case "Use", "UseGuard", "WithMeta", "OutputValidator", "WithOutputValidator":
	default:
		s.unknown = true
	}
	if fn.Signature().Recv() == nil {
		return true
	}
	return s.option(source{expr: ast.Unparen(call.Fun).(*ast.SelectorExpr).X, info: info})
}

// result is option for what call, a call of fn, returns.
func (s *optionSearch) result(fn *types.Func, call *ast.CallExpr, info *types.Info) bool {
	// Functions that each call the next one twice would be read without end. A
	// variable may have a value for every procedure, but is read only once.
	mostCalls := 1000
	if s.scope == anyUse {
		mostCalls = 100_000
	}
	switch {
	case s.scope == anyCall:
		return s.object(fn)
	case s.isReading(fn), s.calls >= mostCalls:
		return s.kept(fn, anyCall)
	}
	s.calls++
	inner := s.inner(s.scope)
	inner.function, inner.passed = fn, make(map[types.Object]argument)
	for param, value := range arguments(call, fn, info) {
		inner.passed[param] = argument{
			sync.OnceValue(func() bool { return s.read(param, value) }),
			sync.OnceValue(func() bool { return s.isNil(value, make(map[types.Object]bool)) }),
		}
	}
	inner.typeArgs = argumentsOfTypes(funcIdent(call.Fun), info)
	for param, arg := range inner.typeArgs { // of the function that calls
		inner.typeArgs[param], _ = typemap.Substitute(arg, s.typeArgs)
	}
	return inner.settle(func() bool { return inner.object(fn) })
}

// read is option for a value of obj, a variable or the result of a function, or
// elements if that holds a slice.
func (s *optionSearch) read(obj types.Object, value source) bool {
	t := obj.Type()
	if fn, ok := obj.(*types.Func); ok && fn.Signature().Results().Len() == 1 {
		t = fn.Signature().Results().At(0).Type()
	}
	if s.holdsOptions(t) {
		return s.elements(value)
	}
	return s.option(value)
}

// object is read for every value that obj may have.
func (s *optionSearch) object(obj types.Object) bool {
	if done, seen := s.visited[obj]; seen {
		s.cyclic = s.cyclic || !done
		return s.mayKeep[obj]
	}
	s.visited[obj] = false
	defer func() { s.visited[obj] = true }()
	_, variable := obj.(*types.Var)
	keeps := s.zero[obj] || isField(obj)
	if _, isStruct := obj.Type().Underlying().(*types.Struct); variable && (s.overwritten || s.zero[obj] && isStruct) {
		s.unknown, keeps = true, true // Something may set a part of it.
	}
	if argument, ok := s.passed[obj]; ok {
		keeps = argument.keeps() || keeps
		for _, value := range s.sources[obj] {
			keeps = s.read(obj, value) || keeps
		}
	} else if variable && (!isLocal(obj) || s.arguments[obj] != nil) && (s.scope == theCall || s.passed != nil) {
		// Another function, or another call of this one, may have set it.
		keeps = s.kept(obj, anyUse) || keeps
	} else {
		for _, value := range s.values(obj) {
			keeps = s.read(obj, value) || keeps
		}
	}
	if keeps && !s.mayKeep[obj] {
		s.mayKeep[obj], s.changed = true, true
	}
	return s.mayKeep[obj]
}

// kept is object for a scope in which nothing depends on the registration, so
// that one search answers for all of them.
func (s *optionSearch) kept(obj types.Object, scope scope) bool {
	answers := s.anyUse
	if scope == anyCall {
		answers = s.anyCall
	}
	answer, begun := answers[obj]
	if !begun {
		answers[obj] = nil
		answer = new(findings)
		search := newOptionSearch(s.optionFlow, answer)
		search.scope = scope
		answer.keeps = search.settle(func() bool { return search.object(obj) })
		answers[obj] = answer
	}
	if answer == nil { // It needs itself, so this search goes on alone until a function calls itself.
		inner := s.inner(scope)
		return inner.settle(func() bool { return inner.object(obj) })
	}
	return s.join(answer)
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
		return value.info.Types[call.Fun].IsType() && len(call.Args) == 1 && s.isNil(source{expr: call.Args[0], info: value.info}, seen)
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
		s = s.inner(anyUse)
	}
	return !slices.ContainsFunc(values, func(value source) bool { return !s.isNil(value, seen) })
}
