package trpcgo

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
)

// Router holds registered procedures. Use [trpc.NewHandler] from the
// protocol sub-package to serve them over HTTP.
//
// A router is set up first and used after: a handler that serves it, and
// another router that merges it, take it as it is and seal it, as
// [Router.Seal] describes.
type Router struct {
	// id orders the locks of the routers in a merge. See lockOrder.
	id           atomic.Uint64
	mu           sync.RWMutex
	procedures   map[string]*procedure
	guards       []Guard
	middleware   []Middleware
	generation   uint64
	procedureMap *ProcedureMap
	// sealed is set once a handler serves the router or another router
	// merges it. Its procedures, guards and middleware are final from then on.
	sealed         bool
	opts           routerOptions
	sseConnections atomic.Int64
	watcherOnce    sync.Once
	watcherMu      sync.Mutex  // guards the fields below
	watcher        *devWatcher // nil unless started
	closed         bool
}

// routerIDs numbers the routers of the process.
var routerIDs atomic.Uint64

// lockOrder returns the router's place in the one order in which a merge
// locks its routers. A router gets it the first time it is asked, so one
// that NewRouter did not make has a place of its own too.
func (r *Router) lockOrder() uint64 {
	if id := r.id.Load(); id != 0 {
		return id
	}
	r.id.CompareAndSwap(0, routerIDs.Add(1))
	return r.id.Load()
}

// NewRouter creates a new Router with the given options.
func NewRouter(opts ...Option) *Router {
	r := &Router{
		procedures: make(map[string]*procedure),
		opts: routerOptions{
			allowBatching:  true,
			strictInput:    true,
			maxBodySize:    defaultMaxBodySize(),
			maxBatchSize:   defaultMaxBatchSize,
			sseMaxDuration: defaultSSEMaxDuration(),
		},
	}
	for _, opt := range opts {
		opt(&r.opts)
	}
	// The program may change its directory before the watcher starts.
	for _, path := range []*string{&r.opts.typeOutput, &r.opts.zodOutput, &r.opts.enumsOutput} {
		*path = absPath(*path)
	}
	return r
}

// errSealed reports a change to a router that is in use.
var errSealed = errors.New("the router is sealed: a handler serves it, or another router merged it, as it was set up. Register procedures, merge routers and add guards and middleware before that")

// Seal ends the router's setup and returns its procedures with their guards
// and middleware chains. A protocol handler calls it when it is created, and
// [Router.Merge] seals the routers it merges.
//
// A sealed router no longer changes: registering a procedure and merging
// routers into it return an error, and [Router.Use] and [Router.UseGuard]
// panic.
// What a handler serves is then what was set up before it, with every guard
// in place, and a procedure or a guard that comes too late is reported where
// it is added instead of being left out without a word. To serve other
// procedures, set up another router.
//
// Sealing again, as a second handler for the router does, returns the same
// procedures.
func (r *Router) Seal() *ProcedureMap {
	r.mu.Lock()
	r.sealed = true
	r.mu.Unlock()
	procedures := r.BuildProcedureMap()
	// Whoever seals the router learns of a middleware that panics, not only
	// the first to build its procedures. A procedure another goroutine is
	// wrapping at this moment is left to it.
	procedures.prepare()
	return procedures
}

// Use adds global middleware that applies to all procedures. It panics once
// the router is sealed, where the middleware would wrap nothing.
func (r *Router) Use(mw ...Middleware) {
	if len(mw) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		panic("trpcgo: Use: " + errSealed.Error())
	}
	r.middleware = append(r.middleware, mw...)
	r.generation++
}

// UseGuard adds global guards, which run before every procedure's own
// guards and before its input is decoded. It panics if a guard is nil, which
// would fail every call, and once the router is sealed, where the guard
// would admit no call.
func (r *Router) UseGuard(guards ...Guard) {
	if slices.ContainsFunc(guards, func(g Guard) bool { return g == nil }) {
		panic("trpcgo: UseGuard: nil guard")
	}
	if len(guards) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		panic("trpcgo: UseGuard: " + errSealed.Error())
	}
	r.guards = append(r.guards, guards...)
	r.generation++
}

// register adds a procedure whose handler returns outputType, configured by
// cfg. A void procedure has a nil inputType.
func (r *Router) register(path string, typ ProcedureType, handler HandlerFunc, inputType, outputType reflect.Type, cfg procedureConfig) error {
	if slices.ContainsFunc(cfg.guards, func(g Guard) bool { return g == nil }) {
		return fmt.Errorf("trpcgo: procedure %q: nil guard", path)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return fmt.Errorf("trpcgo: procedure %q: %v", path, errSealed)
	}
	if _, exists := r.procedures[path]; exists {
		return fmt.Errorf("trpcgo: procedure %q already registered", path)
	}
	if r.opts.strictInput {
		if err := reservedKeyFieldError(path, typ, inputType); err != nil {
			return fmt.Errorf("trpcgo: %w", err)
		}
	}
	var plan *keyPlan
	if inputType != nil {
		b := planBuilder{plans: make(map[reflect.Type]*keyPlan)}
		plan = b.value(reflect.PointerTo(inputType), false)
		if b.selfPointer != nil {
			// encoding/json allocates pointers without end when it decodes
			// anything but null into such a type.
			return fmt.Errorf("trpcgo: procedure %q: input type %s decodes through %s, a pointer type that points only to itself", path, inputType, b.selfPointer)
		}
	}
	r.procedures[path] = &procedure{
		typ:             typ,
		handler:         handler,
		guards:          cfg.guards,
		middleware:      cfg.middleware,
		meta:            cfg.meta,
		inputType:       inputType,
		reservedKeys:    reservedInputKeys(typ, inputType),
		keyPlan:         plan,
		outputType:      effectiveOutputType(outputType, cfg),
		outputValidator: cfg.outputValidator,
		outputParser:    cfg.outputParser,
	}
	r.generation++
	return nil
}

// Merge copies all procedures from the source routers into this router.
// Returns an error if any procedure path already exists, or if strict input
// in this router cannot serve a procedure, as registration reports it.
// The operation is atomic: on error, no procedures are added.
//
// A copied procedure keeps the global guards and the global middleware of
// its source router. They run after this router's own and before the
// procedure's, so what a router does for its procedures it still does once
// they are merged: no admission check and no middleware is left behind.
// Options on source routers are NOT copied: the validator, the error
// formatter and the limits are those of the router that serves the call.
//
// A merge seals its sources, as [Router.Seal] describes: a guard, a
// middleware or a procedure added to one of them afterwards would never
// reach its copies.
func (r *Router) Merge(sources ...*Router) error {
	for _, src := range sources {
		switch src {
		case nil:
			return errors.New("trpcgo: Merge: nil router")
		case r:
			return errors.New("trpcgo: Merge: a router cannot merge itself")
		}
	}
	if len(sources) == 0 {
		return nil
	}
	// Every router of the merge stays locked until it is done, so that the
	// copies and the seal of their sources happen at once. The locks are
	// taken in one order, whichever router merges which.
	locked := make(map[*Router]bool, 1+len(sources))
	var routers []*Router
	for _, router := range append([]*Router{r}, sources...) {
		if !locked[router] {
			locked[router] = true
			routers = append(routers, router)
		}
	}
	slices.SortFunc(routers, func(a, b *Router) int { return cmp.Compare(a.lockOrder(), b.lockOrder()) })
	for _, router := range routers {
		router.mu.Lock()
		defer router.mu.Unlock()
	}
	if r.sealed {
		return fmt.Errorf("trpcgo: Merge: %v", errSealed)
	}

	type entry struct {
		path       string
		proc       *procedure
		guards     []Guard      // the source router's global guards
		middleware []Middleware // and its global middleware
	}
	var toAdd []entry
	seen := make(map[string]bool)
	for _, src := range sources {
		guards, middleware := slices.Clone(src.guards), slices.Clone(src.middleware)
		for path, proc := range src.procedures {
			if _, exists := r.procedures[path]; exists {
				return fmt.Errorf("trpcgo: Merge: duplicate procedure %q", path)
			}
			if seen[path] {
				return fmt.Errorf("trpcgo: Merge: duplicate procedure %q across sources", path)
			}
			if r.opts.strictInput {
				if err := reservedKeyFieldError(path, proc.typ, proc.inputType); err != nil {
					return fmt.Errorf("trpcgo: Merge: %w", err)
				}
			}
			seen[path] = true
			toAdd = append(toAdd, entry{path, proc, guards, middleware})
		}
	}

	for _, e := range toAdd {
		proc := *e.proc
		proc.guards = entryGuards(e.guards, proc.guards)
		// The source's global middleware goes around the copy as middleware
		// of its own, inside this router's global middleware, which wraps
		// the copy anew.
		proc.middleware = slices.Concat(e.middleware, proc.middleware)
		proc.chain = nil
		r.procedures[e.path] = &proc
	}
	if len(toAdd) > 0 {
		r.generation++
	}
	for _, src := range sources {
		src.sealed = true
	}
	return nil
}

// MergeRouters creates a new Router combining procedures from all sources.
// Returns an error if any two routers define a procedure at the same path.
// The returned router has default options and no global guards or
// middleware of its own; its procedures keep those of their sources, and
// the sources are sealed, as [Router.Merge] describes.
func MergeRouters(routers ...*Router) (*Router, error) {
	merged := NewRouter()
	if err := merged.Merge(routers...); err != nil {
		return nil, err
	}
	return merged, nil
}

// Close stops the dev watcher. Once it returns, no generated file is written
// any more, even if a pass was running, and a watcher that has not started
// never starts. Safe to call multiple times.
func (r *Router) Close() error {
	r.watcherMu.Lock()
	defer r.watcherMu.Unlock()
	r.closed = true
	if r.watcher == nil {
		return nil
	}
	return r.watcher.close()
}

func applyOutputHooks(output any, outputValidator func(any) error, outputParser func(any) (any, error)) (any, error) {
	if outputValidator != nil {
		if err := outputValidator(output); err != nil {
			return nil, fmt.Errorf("output validator: %w", err)
		}
	}
	if outputParser != nil {
		parsed, err := outputParser(output)
		if err != nil {
			return nil, fmt.Errorf("output parser: %w", err)
		}
		output = parsed
	}
	return output, nil
}
