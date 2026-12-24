package analysis

import (
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

// optionSlices says which slices of options may come to hold others than those
// that the program gives them. Setting an element changes it for all that have the
// slice, and what two append to one with room goes to the same place.
//
// What a function returns counts as a variable, as does a field, whatever struct
// it is in. A slice that goes where nothing here can follow it is lost, and then
// anything may happen to it. Only that no other goroutine appends to a slice at the
// same time is taken for granted.
type optionSlices struct {
	option types.Type // trpcgo.ProcedureOption

	// given holds who gets the slice of a variable, and got from whom it has one.
	given, got map[*types.Var][]gift
	// lost gets the slices that are lost sight of or whose elements something sets.
	// kept gets those that something known has at another time, such as a closure.
	lost, kept *types.Var
	// appends holds the calls of append that write to the array of a variable if that
	// has room.
	appends map[*types.Var][]source
	arrays  map[*types.Var]*array

	// known holds the answers of the methods with these names.
	known struct {
		mayChange      answers[*types.Var, change]
		hasRoom, stays answers[*types.Var, bool]
		isAlone        [2]answers[*types.Var, bool]
		isOptions      answers[*types.TypeParam, bool]
		keepsAdded     answers[source, bool]
	}
}

// answers are those to one question about everything it is asked of.
type answers[K comparable, T any] map[K]T

func (a *answers[K, T]) of(key K, ask func() T) T {
	answer, known := (*a)[key]
	if !known {
		if *a == nil {
			*a = make(answers[K, T])
		}
		answer = ask()
		(*a)[key] = answer
	}
	return answer
}

// A gift is a slice that to gets from the variable from.
type gift struct {
	from, to *types.Var
	at       token.Pos
	added    bool // append adds elements on the way, which copies a slice without room
	clipped  bool // to gets it without room
	returned bool // to is a result of the function with the variable from
	called   bool // from is a result of the function that is called
	passed   bool // to is a parameter of the function that is called
}

// array is the memory that the slices of several variables may share.
type array struct {
	appends []source // that write to it
	lost    bool     // whether something that cannot be followed may do so as well

	// These are nil until something asks. own is what the appends may set, which
	// depends on the arrays in nested, and sets is that with those.
	own, sets *findings
	nested    []*array
}

func newOptionSlices() optionSlices {
	unknown := func() *types.Var { return types.NewVar(token.NoPos, nil, "", types.Typ[types.Invalid]) }
	return optionSlices{
		given:   make(map[*types.Var][]gift),
		got:     make(map[*types.Var][]gift),
		lost:    unknown(),
		kept:    unknown(),
		appends: make(map[*types.Var][]source),
		arrays:  make(map[*types.Var]*array),
	}
}

// holdsOptions reports whether t is a slice of procedure options, or in a generic
// declaration may be one.
func (f *optionSlices) holdsOptions(t types.Type) bool {
	if t == nil || f.option == nil {
		return false
	}
	switch under := t.Underlying().(type) {
	case *types.Slice:
		_, open := types.Unalias(under.Elem()).(*types.TypeParam)
		return open || types.AssignableTo(under.Elem(), f.option)
	case *types.Interface: // of a type parameter such as S ~[]E
		_, open := types.Unalias(t).(*types.TypeParam)
		return open && f.termHoldsOptions(under)
	}
	return false
}

func (f *optionSlices) termHoldsOptions(constraint *types.Interface) bool {
	for t := range constraint.EmbeddedTypes() {
		switch t := t.(type) {
		case *types.Union:
			for term := range t.Terms() {
				if f.holdsOptions(term.Type()) {
					return true
				}
			}
		default:
			if inner, ok := t.Underlying().(*types.Interface); ok && f.termHoldsOptions(inner) || !ok && f.holdsOptions(t) {
				return true
			}
		}
	}
	return false
}

// mayHoldOptions is holdsOptions before every use of a type parameter is known.
func (f *optionSlices) mayHoldOptions(t types.Type) bool {
	if t == nil {
		return false
	}
	_, open := types.Unalias(t).(*types.TypeParam)
	return open || f.holdsOptions(t)
}

// isOptions reports whether t is a slice of procedure options, or a type parameter
// that something uses for one, which is known once everything is read.
func (f *optionFlow) isOptions(t types.Type) bool {
	param, open := types.Unalias(t).(*types.TypeParam)
	if !open {
		return f.holdsOptions(t)
	}
	return f.known.isOptions.of(param, func() bool {
		instances, all := f.instances(param)
		return !all || slices.ContainsFunc(instances, f.holdsOptions)
	})
}

// sliceOrigin says where the slice that an expression is comes from. Without a
// variable or a base it is a new one.
type sliceOrigin struct {
	known    bool
	variable *types.Var // that has it, or stands for the result of call
	name     *ast.Ident // of the variable or the function
	call     *ast.CallExpr
	base     ast.Expr // the slice whose memory it has, unless append copies that
	room     bool     // whether it may have room for more elements, if no variable has it
	// It has the elements of slices, one after the other, and then those listed.
	slices, elements []ast.Expr
}

func (value source) origin() sliceOrigin {
	if value.call != nil {
		if passesResults(value.call, value.info) {
			return sliceOrigin{}
		}
		return sliceOrigin{known: true, elements: value.call.Args[value.first:]}
	}
	switch e := ast.Unparen(value.expr).(type) {
	case *ast.CompositeLit:
		elements, inOrder := sliceElements(e, value.info)
		return sliceOrigin{known: inOrder, elements: elements}
	case *ast.Ident, *ast.SelectorExpr:
		if value.info.Types[e].IsNil() {
			return sliceOrigin{known: true}
		}
		if variable := variableNamed(e, value.info); variable != nil {
			return sliceOrigin{known: true, variable: variable, name: funcIdent(e)}
		}
	case *ast.SliceExpr:
		if isClip(e, value.info) {
			return sliceOrigin{known: true, base: e.X, slices: []ast.Expr{e.X}}
		}
	case *ast.CallExpr:
		return value.originOf(e)
	}
	return sliceOrigin{}
}

// originOf is origin for what call returns.
func (value source) originOf(call *ast.CallExpr) sliceOrigin {
	fn, spread := calledFunc(call, value.info), call.Ellipsis.IsValid()
	switch {
	case value.info.Types[call.Fun].IsType() && len(call.Args) == 1:
		value.expr = call.Args[0]
		return value.origin()
	case isBuiltin(call, "make", value.info): // An option that is nil does nothing.
		return sliceOrigin{known: true, room: true}
	case len(call.Args) == 0 && (fn == nil || isSliceFunc(fn, "Clip")): // The value of a variable, or this does not compile.
	case isBuiltin(call, "append", value.info) && !passesResults(call, value.info):
		listed := len(call.Args)
		if !spread {
			listed = 1
		}
		return sliceOrigin{known: true, call: call, base: call.Args[0], room: true, slices: call.Args[:listed], elements: call.Args[listed:]}
	case isSliceCopy(fn) && !spread && !passesResults(call, value.info):
		return sliceOrigin{known: true, room: true, slices: call.Args}
	case isSliceFunc(fn, "Clip"):
		return sliceOrigin{known: true, base: call.Args[0], slices: call.Args}
	case fn != nil && !fromTrpcgo(fn) && value.result < fn.Signature().Results().Len():
		return sliceOrigin{known: true, variable: fn.Signature().Results().At(value.result), name: funcIdent(call.Fun), call: call}
	}
	return sliceOrigin{}
}

// isClip reports whether e is s[:len(s):len(s)], which has all elements of s and
// no room for more.
func isClip(e *ast.SliceExpr, info *types.Info) bool {
	isLen := func(bound ast.Expr) bool {
		call, ok := ast.Unparen(bound).(*ast.CallExpr)
		return ok && isBuiltin(call, "len", info) && len(call.Args) == 1 && types.ExprString(call.Args[0]) == types.ExprString(e.X)
	}
	return e.Low == nil && e.Slice3 && variableNamed(e.X, info) != nil && isLen(e.High) && isLen(e.Max)
}

// isSliceCopy reports whether fn returns a slice of its own with the elements of
// those it is given, one after the other.
func isSliceCopy(fn *types.Func) bool {
	return isSliceFunc(fn, "Clone") || isSliceFunc(fn, "Concat")
}

func isSliceFunc(fn *types.Func, name string) bool {
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == "slices" && fn.Name() == name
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

// mayAppend reports whether evaluating one of exprs may append to a slice.
func mayAppend(exprs []ast.Expr, info *types.Info) bool {
	found := false
	for _, expr := range exprs {
		ast.Inspect(expr, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.UnaryExpr:
				found = found || n.Op == token.ARROW // Another goroutine may before it sends.
			case *ast.CallExpr:
				found = found || !info.Types[n.Fun].IsType() && !makesOption(calledFunc(n, info)) && !isBuiltin(n, "len", info) && !isBuiltin(n, "make", info)
			}
			return !found
		})
	}
	return found
}

// makesOption reports whether fn is a function of trpcgo that only returns a
// procedure option or a builder.
func makesOption(fn *types.Func) bool {
	if !fromTrpcgo(fn) || fn.Signature().Results().Len() != 1 {
		return false
	}
	t := types.Unalias(fn.Signature().Results().At(0).Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && (named.Obj().Name() == "ProcedureOption" || named.Obj().Name() == "ProcedureBuilder")
}

// extended returns the slice to whose array value, a call of append, writes if
// there is room, and the call that does it first. The slice has no variable if
// nobody else can have that array.
func (value source) extended() (sliceOrigin, *ast.CallExpr) {
	var first *ast.CallExpr
	from := value.origin()
	for from.base != nil && from.room {
		first, value.expr = from.call, from.base
		from = value.origin()
	}
	return from, first
}

// give notes that value.to gets the slice that value is. Without one, something
// only reads the elements.
func (r *optionReader) give(value source) {
	g := gift{to: value.to, returned: value.returned, passed: value.passed}
	if value.expr != nil {
		g.at = value.expr.Pos()
	}
	for {
		from := value.origin()
		switch {
		case from.variable != nil:
			r.onlyRead[from.name] = true
			g.from, g.called = from.variable, from.call != nil
			if g.called && value.waits {
				r.note(gift{from: g.from, to: r.kept, called: true})
			}
			// A function that calls itself has another variable in each call.
			if g.to != nil && (g.to != g.from || g.passed) {
				r.note(g)
			}
			return
		case from.base == nil:
			return
		case from.room:
			r.followed[from.call] = true
			g.added = g.added || len(from.elements) > 0
			value.waits = value.waits || mayAppend(from.call.Args[1:], r.info)
		default:
			if g.added { // Something copied the slice that has no room.
				g.to = nil
			}
			g.clipped = true
		}
		value.expr = from.base
	}
}

func (f *optionSlices) note(g gift) {
	f.given[g.from] = append(f.given[g.from], g)
	f.got[g.to] = append(f.got[g.to], g)
}

// loseSlice notes that the slice of variable is lost sight of at pos.
func (f *optionSlices) loseSlice(variable *types.Var, pos token.Pos) {
	f.note(gift{from: variable, to: f.lost, at: pos})
}

// reads notes that something only reads the slice that expr is.
func (r *optionReader) reads(expr ast.Expr) { r.give(source{expr: expr, info: r.info}) }

// change is where something may set an element of a slice.
type change struct {
	found bool
	at    token.Pos // if the program says it
}

// mayChange returns what may set an element of the slice that variable has,
// through any of those that have it.
func (f *optionFlow) mayChange(variable *types.Var) change {
	return f.known.mayChange.of(variable, func() (c change) {
		c.found = anyOf(variable, func(v *types.Var) (lost bool, next []*types.Var) {
			for _, g := range f.given[v] {
				ofItsOwn := (g.called || g.returned) && f.isAlone(v, withElements)
				if f.shares(g) && !ofItsOwn {
					if g.to == f.lost {
						c.at = g.at
						return true, nil
					}
					next = append(next, g.to)
				}
			}
			return false, next
		})
		return c
	})
}

// shares reports whether both variables have the same memory after g.
func (f *optionFlow) shares(g gift) bool { return !g.added || f.hasRoom(g.from) }

// hasRoom reports whether the slice of variable may have room for more elements.
// Otherwise append copies it.
func (f *optionFlow) hasRoom(variable *types.Var) bool {
	return f.known.hasRoom.of(variable, func() bool {
		return anyOf(variable, func(v *types.Var) (room bool, next []*types.Var) {
			for _, value := range f.values(v) {
				from := value.origin()
				if from.variable != nil {
					next = append(next, from.variable)
				}
				room = room || !from.known || from.room
			}
			return room, next
		})
	})
}

// arrayOf returns the array that variable may share with others.
func (f *optionFlow) arrayOf(variable *types.Var) *array {
	if a := f.arrays[variable]; a != nil {
		return a
	}
	a := new(array)
	anyOf(variable, func(v *types.Var) (bool, []*types.Var) {
		f.arrays[v] = a
		if f.hasRoom(v) {
			a.appends = append(a.appends, f.appends[v]...)
		}
		next, lost := f.sharers(v)
		a.lost = a.lost || lost
		return false, next
	})
	return a
}

// sharers returns the variables that have the array of variable from it, or gave
// it that array, with the room for more. lost is set if something that cannot be
// followed has that, too.
func (f *optionFlow) sharers(variable *types.Var) (others []*types.Var, lost bool) {
	apart := func(g gift) bool {
		return g.clipped || !f.shares(g) || g.called && f.isAlone(g.from, withRoom) // so each call makes one
	}
	for _, g := range f.given[variable] {
		switch {
		case g.to == f.kept || apart(g):
		case g.to == f.lost:
			lost = true
		default:
			others = append(others, g.to)
		}
	}
	for _, g := range f.got[variable] {
		if !apart(g) {
			others = append(others, g.from)
		}
	}
	return others, lost
}

// keepsAdded reports whether the elements that append adds to slice stay there
// for as long as slice.to has it. Whoever has a shorter slice of the same array
// may append to that.
func (f *optionFlow) keepsAdded(slice source) bool {
	if f.trusting || slice.to == nil && !slice.waits { // trpcgo copies it at once.
		return true
	}
	return f.known.keepsAdded.of(slice, func() bool { return f.keepsForLong(slice) })
}

// keepsForLong is keepsAdded for a slice that something has while the program goes
// on.
func (f *optionFlow) keepsForLong(slice source) bool {
	variable, known := f.holder(slice, withRoom)
	from, _ := slice.extended()
	fresh := from.call != nil // so it has no other name yet
	switch {
	case known && variable == nil:
		return true
	case known && (fresh || !slice.waits) && f.isAlone(variable, withRoom):
		return true
	}
	return slice.returned && !slice.waits && len(f.given[slice.to]) == 0 // Only trpcgo has the result.
}

// sharing is what somebody else may have of a slice: the elements that it has, or
// only the room for more, which matters to append.
type sharing int

const (
	withElements sharing = iota
	withRoom
)

// isAlone reports whether nobody else has the slice of variable, or with withRoom
// one with room, while the function runs that variable belongs to. The one for the
// result of a function is what each call returns.
func (f *optionFlow) isAlone(variable *types.Var, what sharing) bool {
	return f.known.isAlone[what].of(variable, func() bool {
		return !anyOf(variable, func(v *types.Var) (shared bool, next []*types.Var) {
			if !isLocal(v) {
				return true, nil
			}
			var result *types.Var
			for _, g := range f.given[v] {
				switch {
				case g.called: // The function is over, and so is what it deferred.
				case g.returned && !isResult(v) && (result == nil || result == g.to):
					result = g.to // So it is here, if the slice is not returned twice.
				case g.returned:
					return true, nil
				case what == withRoom && g.clipped && !g.added: // What was added is in the room.
				case g.passed && !f.stays(g.to):
				default:
					return true, nil
				}
			}
			for _, value := range f.values(v) {
				held, known := f.holder(value, what)
				if !known {
					return true, nil
				}
				if held != nil {
					next = append(next, held)
				}
			}
			return false, next
		})
	})
}

// holder returns the variable that value.to has the slice from, if that is no copy
// and nobody else has it then: value.to itself, the result of a function, or a
// variable of the function that returns it. known is not set if somebody may.
func (f *optionFlow) holder(value source, what sharing) (variable *types.Var, known bool) {
	for {
		from := value.origin()
		switch {
		case !from.known:
			return nil, false
		case from.variable != nil:
			if what == withRoom && !f.hasRoom(from.variable) {
				return nil, true
			}
			return from.variable, from.call != nil || value.returned || from.variable == value.to
		case from.base == nil, what == withRoom && !from.room:
			return nil, true
		}
		value.expr = from.base
	}
}

// isResult reports whether variable stands for what a function returns. One with
// a name is a variable of the function as well.
func isResult(variable *types.Var) bool { return variable.Kind() == types.ResultVar }

// stays reports whether something has the slice of variable, a parameter or a
// result, once the call is over.
func (f *optionFlow) stays(variable *types.Var) bool {
	return f.known.stays.of(variable, func() bool {
		return anyOf(variable, func(v *types.Var) (stays bool, next []*types.Var) {
			for _, g := range f.given[v] {
				ofTheCall := !g.called && (g.to.Kind() == types.LocalVar || g.to.Kind() == types.ParamVar)
				if !g.passed && !g.returned && !ofTheCall {
					return true, nil
				}
				next = append(next, g.to)
			}
			return false, next
		})
	})
}

// readShared adds what the array of slice may hold in place of what append adds
// to slice.
func (s *optionSearch) readShared(slice source) {
	from, call := slice.extended()
	a := &array{lost: true}
	if from.variable != nil {
		a = s.arrayOf(from.variable)
	}
	if s.nested != nil {
		*s.nested = append(*s.nested, a)
		return
	}
	sets := s.setsOf(a)
	if !sets.matter() {
		return
	}
	s.lost = cmp.Or(s.lost, doubt{
		what: s.at(types.ExprString(call), call.Pos()) + " may share its array with another slice",
		cure: "append to slices.Clip(" + types.ExprString(call.Args[0]) + ") there",
	})
	s.join(sets)
}

// setsOf returns what the elements that something appends to a may set.
func (f *optionFlow) setsOf(a *array) *findings {
	if a.sets == nil {
		a.sets = new(findings)
		anyOf(a, func(part *array) (bool, []*array) {
			a.sets.join(f.readAppends(part))
			return false, part.nested
		})
	}
	return a.sets
}

// readAppends returns what the elements may set as any call may have them.
func (f *optionFlow) readAppends(a *array) *findings {
	if a.own == nil {
		a.own = &findings{unknown: a.lost}
		s := newOptionSearch(f, a.own)
		s.scope, s.nested = anyCall, &a.nested
		s.settle(func() bool {
			for _, value := range a.appends {
				from := value.origin()
				for _, element := range slices.Concat(from.slices[1:], from.elements) {
					s.option(source{expr: element, info: value.info})
				}
			}
			return true
		})
	}
	return a.own
}
