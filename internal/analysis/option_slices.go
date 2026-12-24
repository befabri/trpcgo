package analysis

import (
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
// it is in. That nobody appends to a slice while a function runs that was given it
// is taken for granted.
type optionSlices struct {
	option types.Type // trpcgo.ProcedureOption

	// given holds who else gets the slice of a variable.
	given map[*types.Var][]gift
	// changed holds the variables with a slice whose elements something sets, or
	// that is lost sight of. Then lost gets it.
	changed map[*types.Var]bool
	lost    *types.Var
	// extended holds the variables whose slice another one gets with more elements.
	extended map[*types.Var]bool
	// copied holds the fields that two structs may have with one slice, and one of
	// them then with more elements.
	copied map[*types.Var]bool

	// known holds the answers of the methods with these names.
	known struct {
		mayChange, hasRoom, stays, isBrief answers
		isAlone                            [2]answers
	}
}

// answers are those to one question about every variable.
type answers map[*types.Var]bool

func (a *answers) of(variable *types.Var, ask func() bool) bool {
	answer, known := (*a)[variable]
	if !known {
		if *a == nil {
			*a = make(answers)
		}
		answer = ask()
		(*a)[variable] = answer
	}
	return answer
}

// A gift is a slice that to gets from another variable. added is set if append
// adds elements on the way, which copies a slice without room, and clipped if to
// gets it without room.
type gift struct {
	to             *types.Var
	added, clipped bool
}

func newOptionSlices() optionSlices {
	lost := types.NewVar(token.NoPos, nil, "", types.Typ[types.Invalid])
	return optionSlices{
		given:    make(map[*types.Var][]gift),
		changed:  map[*types.Var]bool{lost: true},
		lost:     lost,
		extended: make(map[*types.Var]bool),
		copied:   make(map[*types.Var]bool),
	}
}

// holdsOptions reports whether t is a slice of procedure options, or in a generic
// declaration may be one.
func (f *optionSlices) holdsOptions(t types.Type) bool {
	if t == nil || f.option == nil {
		return false
	}
	slice, ok := t.Underlying().(*types.Slice)
	if !ok {
		return false
	}
	_, open := types.Unalias(slice.Elem()).(*types.TypeParam)
	return open || types.AssignableTo(slice.Elem(), f.option)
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
	case len(call.Args) == 0 && (fn == nil || isSliceFunc(fn, "Clip")): // This does not compile.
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

// give notes that value.to gets the slice that value is. Without one, something
// only reads the elements. at is where value.to gets it, if an expression says so.
func (r *optionReader) give(value source, at ast.Expr) {
	to, extended, added, clipped := value.to, false, false, false
	for {
		from := value.origin()
		switch {
		case from.variable != nil:
			r.onlyRead[from.name] = true
			if from.variable == to {
				if to.IsField() && (at == nil || types.ExprString(at) != types.ExprString(value.expr)) {
					r.copied[to] = true
				}
				return
			}
			r.extended[from.variable] = r.extended[from.variable] || extended
			if to != nil {
				r.given[from.variable] = append(r.given[from.variable], gift{to, added, clipped})
			}
			return
		case from.base == nil:
			return
		case from.room:
			r.followed[from.call] = true
			extended, added = true, added || len(from.elements) > 0
		default:
			if added { // Something copied the slice that has no room.
				to = nil
			}
			extended, clipped = false, true
		}
		value.expr = from.base
	}
}

// reads notes that something only reads the slice that expr is.
func (r *optionReader) reads(expr ast.Expr) { r.give(source{expr: expr, info: r.info}, nil) }

func isPointer(t types.Type) bool {
	_, ok := t.Underlying().(*types.Pointer)
	return ok
}

// usesInPlace notes that expr, if it is a struct, is used where it is.
func (r *optionReader) usesInPlace(expr ast.Expr) { r.inPlace[ast.Unparen(expr)] = true }

// readStruct notes a copy if expr is a struct that something has, unless it is
// known to be used in place.
func (r *optionReader) readStruct(expr ast.Expr) {
	if value := r.info.Types[expr]; value.IsValue() && !r.inPlace[expr] {
		r.noteCopy(value.Type)
	}
}

// noteCopy notes that two structs of type t have the same slices from now on.
func (r *optionReader) noteCopy(t types.Type) {
	anyOf(t, func(t types.Type) (_ bool, held []types.Type) {
		if st, ok := t.Underlying().(*types.Struct); ok {
			for field := range st.Fields() {
				if r.holdsOptions(field.Type()) {
					r.copied[field.Origin()] = true
				}
				held = append(held, field.Type())
			}
		}
		return false, held
	})
}

// mayChange reports whether something may set an element of the slice that
// variable has, through any of those that have it.
func (f *optionFlow) mayChange(variable *types.Var) bool {
	return f.known.mayChange.of(variable, func() bool {
		return anyOf(variable, func(v *types.Var) (changed bool, next []*types.Var) {
			for _, g := range f.given[v] {
				isCopy := g.added && !f.hasRoom(v) || isResult(g.to) && isLocal(v) && f.isAlone(v, withElements)
				if !isCopy {
					next = append(next, g.to)
				}
			}
			return f.changed[v], next
		})
	})
}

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

// keepsRoom reports whether the elements that append adds to slice stay there as
// long as slice.to has it. trpcgo and other functions that copy a slice read it
// before anyone else can append.
func (f *optionFlow) keepsRoom(slice source) bool {
	if slice.to == nil || f.isBrief(slice.to) {
		return true
	}
	variable, known := f.holder(slice, withRoom)
	if !known || variable == nil {
		return known
	}
	return f.isAlone(variable, withRoom) && !(f.copied[variable] && (f.extended[variable] || len(f.given[variable]) > 0))
}

// sharing is what somebody else may have of a slice: the elements that it has, or
// only the room for more, which matters to append.
type sharing int

const (
	withElements sharing = iota
	withRoom
)

// isAlone reports whether nobody else has the slice of variable, or with withRoom
// one with room. For the result of a function, that is whoever calls it.
func (f *optionFlow) isAlone(variable *types.Var, what sharing) bool {
	return f.known.isAlone[what].of(variable, func() bool {
		return !anyOf(variable, func(v *types.Var) (shared bool, next []*types.Var) {
			for _, g := range f.given[v] {
				// A variable is gone when its function returns, and so is a slice that was
				// only passed.
				gone := isResult(g.to) && isLocal(v) || isPassed(g.to) && !f.stays(g.to)
				if !isResult(v) && !gone && !(what == withRoom && g.clipped) {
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
			switch {
			case what == withRoom && !f.hasRoom(from.variable):
				return nil, true
			case from.call != nil, from.variable == value.to, isResult(value.to):
				return from.variable, true
			}
			return nil, false
		case from.base == nil, what == withRoom && !from.room:
			return nil, true
		}
		value = source{expr: from.base, info: value.info, to: value.to}
	}
}

// isParameter reports whether variable is a parameter or a receiver.
func isParameter(variable *types.Var) bool {
	return variable.Kind() == types.ParamVar || variable.Kind() == types.RecvVar
}

// isResult reports whether variable stands for what a function returns. One with
// a name is a variable of the function as well.
func isResult(variable *types.Var) bool {
	return variable.Kind() == types.ResultVar && variable.Name() == ""
}

// isPassed reports whether variable is a parameter or a result, so has a slice only
// from one function to the other.
func isPassed(variable *types.Var) bool {
	return variable.Kind() == types.ParamVar || isResult(variable)
}

// isBrief reports whether nobody has the slice of variable, a parameter or a
// result, for longer than the call, or a second time during it.
func (f *optionFlow) isBrief(variable *types.Var) bool {
	return isPassed(variable) && f.known.isBrief.of(variable, func() bool {
		return !f.stays(variable) && !slices.ContainsFunc(f.arguments[variable], func(argument source) bool {
			from := argument.root()
			return from != nil && slices.ContainsFunc(f.given[from], func(g gift) bool {
				return g.to != variable && g.to.Kind() == types.ParamVar && g.to.Parent() == variable.Parent()
			})
		})
	})
}

// root returns the variable whose memory the slice that value is may have.
func (value source) root() *types.Var {
	for {
		from := value.origin()
		if from.base == nil {
			return from.variable
		}
		value = source{expr: from.base, info: value.info}
	}
}

// stays reports whether something has the slice of variable, a parameter or a
// result, once the call is over.
func (f *optionFlow) stays(variable *types.Var) bool {
	return f.known.stays.of(variable, func() bool {
		return anyOf(variable, func(v *types.Var) (stays bool, next []*types.Var) {
			for _, g := range f.given[v] {
				if isPassed(g.to) || g.to.Kind() == types.LocalVar && !isResult(v) {
					next = append(next, g.to)
				} else {
					stays = true
				}
			}
			return stays || f.changed[v], next
		})
	})
}
