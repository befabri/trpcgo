package analysis

import (
	"cmp"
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
	handled := *proc
	options := rest(call, 3, info)
	options.waits = f.later[call]
	s := newOptionSearch(f, new(findings))
	s.none = s.settle(func() bool { return s.option(options) }) || s.none
	if !s.none && len(s.list) == 0 { // Only a function that calls itself passes the option.
		s.none = s.loseExpr(call.Args[len(call.Args)-1])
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
			if s.lost.cure != "" { // That helps only if nothing else is unclear.
				if err := f.trust().setOutput(&handled, call, info); err != nil {
					return err
				}
			}
			return parsersError(proc.Path, parsers.list, s.lost, call)
		}
		other := *proc
		other.OutputType, other.Others = p.returns, nil
		proc.Others = append(proc.Others, other)
	}
	return nil
}

// trust returns f with trusting set. What was found so far depends on it only
// where a shared array matters, which is in anyUse and anyCall.
func (f *optionFlow) trust() *optionFlow {
	if f.trusted == nil {
		trusting := *f
		trusting.trusting = true
		trusting.anyUse, trusting.anyCall = make(map[*types.Var]*findings), make(map[*types.Var]*findings)
		f.trusted = &trusting
	}
	return f.trusted
}

// parsersError says that call, which registers path, may set any of parsers. If
// lost says why, those may be all that the program has, and one is enough to name.
func parsersError(path string, parsers []outputParser, lost doubt, call *ast.CallExpr) error {
	slices.SortFunc(parsers, func(a, b outputParser) int { return comparePositions(a.pos, b.pos) })
	var at []string
	for _, p := range parsers {
		at = append(at, p.pos.String())
	}
	at = slices.Compact(at) // A generic function makes several at one place.
	held := "the output parser at " + strings.Join(at, " and at ")
	if lost.what != "" {
		held = "an output parser, such as the one at " + at[0] + ", as " + lost.what
	}
	advice := cmp.Or(lost.cure, "write the parser on the registration, or trpcgo.WithOutputParser(nil) last if it has none")
	if lost.cure == "" && call.Ellipsis.IsValid() { // Nothing can follow those.
		advice = fmt.Sprintf("pass trpcgo.Procedure(%[1]s...).With and the parser, or trpcgo.Procedure(%[1]s...).WithOutputParser(nil) if it has none", types.ExprString(call.Args[len(call.Args)-1]))
	}
	return fmt.Errorf("the options of %q may hold %s: %s", path, held, advice)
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
	none    bool  // the procedure may have no parser
	unknown bool  // an option cannot be followed
	lost    doubt // the first reason for more than one answer, if that has a place
	calls   int   // how many calls were read with their own arguments

	keeps  bool               // the answer of a search that is kept
	joined map[*findings]bool // those that are part of these
}

// doubt is why a registration may have a parser or not, and what to write in the
// program if that is something special.
type doubt struct{ what, cure string }

// matter reports whether the options of a search do more than leave the parser that
// was set before them.
func (f *findings) matter() bool { return f != nil && (f.none || f.unknown || len(f.list) > 0) }

// join adds other, and returns its answer.
func (f *findings) join(other *findings) bool {
	if !f.joined[other] {
		if f.joined == nil {
			f.joined = make(map[*findings]bool)
		}
		f.joined[other] = true
		f.none, f.unknown, f.lost = f.none || other.none, f.unknown || other.unknown, cmp.Or(f.lost, other.lost)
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
	passed   map[*types.Var]argument
	typeArgs typeArguments

	mayKeep map[*types.Var]bool // may leave the parser that an option before it set
	visited map[*types.Var]bool // false while its values are read
	cyclic  bool                // whether one of those was needed for itself
	changed bool

	// nested, if the search reads what is appended to an array, gets the other
	// arrays that this depends on.
	nested *[]*array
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
	return &optionSearch{optionFlow: f, findings: found, mayKeep: make(map[*types.Var]bool), visited: make(map[*types.Var]bool)}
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
	if p.takes == nil && s.isNil(p.parse, make(map[*types.Var]bool)) {
		s.none = true
		return
	}
	parsers := []outputParser{p.with(s.typeArgs)}
	if s.scope != theCall {
		parsers = s.usesOf(parsers[0])
	}
	for _, p := range parsers {
		p.adapted = (s.scope != anyCall || s.nested != nil) && s.takesNoResult(p)
		s.add(p)
	}
}

// option reports whether value, an option or a slice of them, may leave the parser
// that was set before it.
func (s *optionSearch) option(value source) bool {
	if value.call != nil || value.expr != nil && s.isOptions(value.typ()) {
		return s.elements(value)
	}
	switch e := ast.Unparen(value.expr).(type) {
	case *ast.CallExpr:
		switch fn := calledFunc(e, value.info); {
		case value.info.Types[e.Fun].IsType() && len(e.Args) == 1:
			return s.option(source{expr: e.Args[0], info: value.info})
		case fromTrpcgo(fn):
			return s.builtin(e, fn, value.info)
		case fn != nil && value.result < fn.Signature().Results().Len():
			return s.result(fn, value.result, e, value.info)
		}
	case *ast.Ident, *ast.SelectorExpr:
		if value.info.Types[e].IsNil() {
			return true
		}
		if variable := variableNamed(e, value.info); variable != nil {
			return s.object(variable)
		}
	}
	return s.loseExpr(value.expr)
}

// lose notes that what the program calls name at pos may hold any option, and why.
// Any may leave a parser. What is found first says it best, but the result of a
// function has no name.
func (s *optionSearch) lose(name string, pos token.Pos, why string) bool {
	s.unknown = true
	if s.lost.what == "" && name != "" {
		s.lost.what = s.at(name, pos) + " " + why
	}
	return true
}

func (s *optionSearch) loseExpr(expr ast.Expr) bool {
	if expr == nil {
		return s.lose("", token.NoPos, "")
	}
	return s.lose(types.ExprString(expr), expr.Pos(), "cannot be followed")
}

// at names what the program has at pos.
func (f *optionFlow) at(name string, pos token.Pos) string {
	return fmt.Sprintf("%s at %s", name, f.fset.Position(pos))
}

// elements is option for a slice.
func (s *optionSearch) elements(slice source) bool {
	from := slice.origin()
	switch {
	case !from.known && slice.call != nil:
		return s.loseExpr(slice.call)
	case !from.known:
		return s.loseExpr(slice.expr)
	case from.base != nil && from.room && !s.keepsAdded(slice):
		s.readShared(slice)
		s.option(source{expr: from.base, info: slice.info})
		return true
	case from.call != nil && from.variable != nil:
		return s.result(calledFunc(from.call, slice.info), slice.result, from.call, slice.info)
	case from.variable != nil:
		if change := s.mayChange(from.variable); change.found {
			why := "may get other elements"
			if change.at.IsValid() {
				why += fmt.Sprintf(" at %s", s.fset.Position(change.at))
			}
			return s.lose(types.ExprString(slice.expr), slice.expr.Pos(), why)
		}
		return s.object(from.variable)
	case from.base != nil && !from.room:
		slice.expr = from.base
		return s.option(slice)
	}
	all := slices.Concat(from.slices, from.elements)
	for i, element := range slices.Backward(all) {
		value := source{expr: element, info: slice.info, waits: i < len(from.slices) && mayAppend(all[i+1:], slice.info)}
		if from.base != nil && i == 0 && len(from.elements) == 0 { // Without more, append returns the first slice.
			value.to, value.returned, value.passed, value.waits = slice.to, slice.returned, slice.passed, value.waits || slice.waits
		}
		if !s.option(value) {
			return false
		}
	}
	return true
}

// builtin is option for a call of trpcgo.
func (s *optionSearch) builtin(call *ast.CallExpr, fn *types.Func, info *types.Info) bool {
	switch fn.Name() {
	case "OutputParser", "WithOutputParser":
		s.set(s.parserFrom(funcIdent(call.Fun), call.Args, info))
		return false
	case "Procedure", "With":
		if !s.option(rest(call, 0, info)) {
			return false
		}
	case "Use", "UseGuard", "WithMeta", "OutputValidator", "WithOutputValidator":
	default:
		s.lose(types.ExprString(call), call.Pos(), "is new to this generator")
	}
	if fn.Signature().Recv() == nil {
		return true
	}
	return s.option(source{expr: ast.Unparen(call.Fun).(*ast.SelectorExpr).X, info: info})
}

// result is option for what call, a call of fn, returns as its i-th result.
func (s *optionSearch) result(fn *types.Func, i int, call *ast.CallExpr, info *types.Info) bool {
	result := fn.Signature().Results().At(i)
	// Functions that each call the next one twice would be read without end. A
	// variable may have a value for every procedure, but is read only once.
	mostCalls := 1000
	if s.scope == anyUse {
		mostCalls = 100_000
	}
	defer func() {
		if s.unknown { // The result has no name to say this of.
			s.loseExpr(call)
		}
	}()
	switch {
	case s.scope == anyCall:
		return s.object(result)
	case s.isReading(fn), s.calls >= mostCalls:
		return s.kept(result, anyCall)
	}
	s.calls++
	inner := s.inner(s.scope)
	inner.function, inner.passed = fn, make(map[*types.Var]argument)
	for param, value := range arguments(call, fn, info) {
		inner.passed[param] = argument{
			sync.OnceValue(func() bool { return s.option(value) }),
			sync.OnceValue(func() bool { return s.isNil(value, make(map[*types.Var]bool)) }),
		}
	}
	inner.typeArgs = argumentsOfTypes(funcIdent(call.Fun), info)
	for param, arg := range inner.typeArgs { // of the function that calls
		inner.typeArgs[param], _ = typemap.Substitute(arg, s.typeArgs)
	}
	return inner.settle(func() bool { return inner.object(result) })
}

// object is option for every value that obj may have.
func (s *optionSearch) object(obj *types.Var) bool {
	if done, seen := s.visited[obj]; seen {
		s.cyclic = s.cyclic || !done
		return s.mayKeep[obj]
	}
	s.visited[obj] = false
	defer func() { s.visited[obj] = true }()
	keeps := s.zero[obj] || obj.IsField()
	isVariable := !isResult(obj) || obj.Name() != ""
	if _, isStruct := obj.Type().Underlying().(*types.Struct); s.overwritten && isVariable || s.zero[obj] && isStruct {
		keeps = s.lose(obj.Name(), obj.Pos(), "may change in place")
	}
	read := func(values []source) {
		for _, value := range values {
			if value.call == nil && value.expr == nil {
				keeps = s.lose(obj.Name(), obj.Pos(), "cannot be followed")
			} else {
				keeps = s.option(value) || keeps
			}
		}
	}
	if argument, ok := s.passed[obj]; ok {
		keeps = argument.keeps() || keeps
		read(s.sources[obj])
	} else if (!isLocal(obj) || s.arguments[obj] != nil) && (s.scope == theCall || s.passed != nil) {
		// Another function, or another call of this one, may have set it.
		keeps = s.kept(obj, anyUse) || keeps
	} else {
		read(s.values(obj))
	}
	if keeps && !s.mayKeep[obj] {
		s.mayKeep[obj], s.changed = true, true
	}
	return s.mayKeep[obj]
}

// kept is object for a scope in which nothing depends on the registration, so
// that one search answers for all of them.
func (s *optionSearch) kept(obj *types.Var, scope scope) bool {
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
func isLocal(obj *types.Var) bool {
	return !obj.IsField() && obj.Pkg() != nil && obj.Parent() != obj.Pkg().Scope()
}

// isNil reports whether value is nil whichever of its sources it has.
func (s *optionSearch) isNil(value source, seen map[*types.Var]bool) bool {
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
