package trpcgo

import (
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
)

// Router holds registered procedures. Use [trpc.NewHandler] from the
// protocol sub-package to serve them over HTTP.
type Router struct {
	mu             sync.RWMutex
	procedures     map[string]*procedure
	middleware     []Middleware
	generation     uint64
	procedureMap   *ProcedureMap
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

// Use adds global middleware that applies to all procedures.
func (r *Router) Use(mw ...Middleware) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.middleware = append(r.middleware, mw...)
	if len(mw) > 0 {
		r.generation++
	}
}

func (r *Router) register(path string, typ ProcedureType, handler HandlerFunc, mw []Middleware, meta any, inputType, outputType reflect.Type, outputValidator func(any) error, outputParser func(any) (any, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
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
		plan = inputKeyPlan(inputType)
	}
	r.procedures[path] = &procedure{
		typ:             typ,
		handler:         handler,
		middleware:      mw,
		meta:            meta,
		inputType:       inputType,
		reservedKeys:    reservedInputKeys(typ, inputType),
		keyPlan:         plan,
		outputType:      outputType,
		outputValidator: outputValidator,
		outputParser:    outputParser,
	}
	r.generation++
	return nil
}

// Merge copies all procedures from the source routers into this router.
// Returns an error if any procedure path already exists.
// The operation is atomic: on error, no procedures are added.
// Global middleware and options on source routers are NOT copied.
func (r *Router) Merge(sources ...*Router) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	type entry struct {
		path string
		proc *procedure
	}
	var toAdd []entry
	seen := make(map[string]bool)
	for _, src := range sources {
		src.mu.RLock()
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
			toAdd = append(toAdd, entry{path, proc})
		}
		src.mu.RUnlock()
	}

	for _, e := range toAdd {
		r.procedures[e.path] = &procedure{
			typ:             e.proc.typ,
			handler:         e.proc.handler,
			middleware:      e.proc.middleware,
			meta:            e.proc.meta,
			inputType:       e.proc.inputType,
			reservedKeys:    e.proc.reservedKeys,
			keyPlan:         e.proc.keyPlan,
			outputType:      e.proc.outputType,
			outputValidator: e.proc.outputValidator,
			outputParser:    e.proc.outputParser,
		}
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
