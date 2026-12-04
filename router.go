package trpcgo

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
)

// Router holds registered procedures. Use [trpc.NewHandler] from the
// protocol sub-package to serve them over HTTP.
type Router struct {
	mu           sync.RWMutex
	procedures   map[string]*procedure
	guards       []Guard
	middleware   []Middleware
	generation   uint64
	procedureMap *ProcedureMap
	// sealed is set once a handler serves the router. Its procedures, guards
	// and middleware are final from then on.
	sealed         bool
	opts           routerOptions
	sseConnections atomic.Int64
	watcherOnce    sync.Once
	closeOnce      sync.Once
	done           chan struct{} // closed by Close() to stop the watcher goroutine
}

// NewRouter creates a new Router with the given options.
func NewRouter(opts ...Option) *Router {
	r := &Router{
		procedures: make(map[string]*procedure),
		done:       make(chan struct{}),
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
	return r
}

// errSealed reports a change to a router that a handler serves.
var errSealed = errors.New("the router is sealed: a handler serves it as it was set up, so register procedures and add guards and middleware before trpc.NewHandler")

// Seal ends the router's setup and returns its procedures with their guards
// and middleware chains. A protocol handler calls it when it is created.
//
// A sealed router no longer changes: registering a procedure and
// [Router.Merge] return an error, and [Router.Use] and [Router.UseGuard]
// panic. What a handler serves is then what was set up before it, with every
// guard in place, and a procedure or a guard that comes too late is reported
// where it is added instead of being served half configured or not at all.
// To serve other procedures, set up another router.
//
// Sealing again, as a second handler for the router does, returns the same
// procedures.
func (r *Router) Seal() *ProcedureMap {
	r.mu.Lock()
	r.sealed = true
	r.mu.Unlock()
	return r.BuildProcedureMap()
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
		return fmt.Errorf("trpcgo: procedure %q: %w", path, errSealed)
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
// A copied procedure keeps the global guards its source router has at the
// time, which run after this router's global guards and before the
// procedure's own, so merging never drops an admission check. Global
// middleware and options on source routers are NOT copied.
func (r *Router) Merge(sources ...*Router) error {
	for _, src := range sources {
		switch src {
		case nil:
			return errors.New("trpcgo: Merge: nil router")
		case r:
			return errors.New("trpcgo: Merge: a router cannot merge itself")
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return fmt.Errorf("trpcgo: Merge: %w", errSealed)
	}

	type entry struct {
		path   string
		proc   *procedure
		guards []Guard // the source router's global guards
	}
	var toAdd []entry
	seen := make(map[string]bool)
	for _, src := range sources {
		src.mu.RLock()
		guards := slices.Clone(src.guards)
		for path, proc := range src.procedures {
			if _, exists := r.procedures[path]; exists {
				src.mu.RUnlock()
				return fmt.Errorf("trpcgo: Merge: duplicate procedure %q", path)
			}
			if seen[path] {
				src.mu.RUnlock()
				return fmt.Errorf("trpcgo: Merge: duplicate procedure %q across sources", path)
			}
			if r.opts.strictInput {
				if err := reservedKeyFieldError(path, proc.typ, proc.inputType); err != nil {
					src.mu.RUnlock()
					return fmt.Errorf("trpcgo: Merge: %w", err)
				}
			}
			seen[path] = true
			toAdd = append(toAdd, entry{path, proc, guards})
		}
		src.mu.RUnlock()
	}

	for _, e := range toAdd {
		proc := *e.proc
		proc.guards = entryGuards(e.guards, proc.guards)
		r.procedures[e.path] = &proc
	}
	if len(toAdd) > 0 {
		r.generation++
	}
	return nil
}

// MergeRouters creates a new Router combining procedures from all sources.
// Returns an error if any two routers define a procedure at the same path.
// The returned router has default options and no global middleware.
func MergeRouters(routers ...*Router) (*Router, error) {
	merged := NewRouter()
	if err := merged.Merge(routers...); err != nil {
		return nil, err
	}
	return merged, nil
}

// Close stops the file watcher goroutine (if running) and releases resources.
// Safe to call multiple times.
func (r *Router) Close() error {
	r.closeOnce.Do(func() {
		close(r.done)
	})
	return nil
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
