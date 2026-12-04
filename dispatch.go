package trpcgo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log"
	"maps"
	"net/http"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// ProcedureEntry is a read-only handle to a registered procedure with
// a pre-computed middleware chain. Obtained from [ProcedureMap].
// Safe for concurrent use.
type ProcedureEntry struct {
	path            string
	typ             ProcedureType
	meta            any
	inputType       reflect.Type
	reservedKeys    []string
	keyPlan         *keyPlan
	outputType      reflect.Type
	guards          []Guard
	handler         HandlerFunc
	outputValidator func(any) error
	outputParser    func(any) (any, error)
}

// Type returns the procedure type (query, mutation, subscription).
func (e *ProcedureEntry) Type() ProcedureType { return e.typ }

// Meta returns the user-defined metadata attached via [WithMeta].
func (e *ProcedureEntry) Meta() any { return e.meta }

// InputType returns the Go input type, or nil for void procedures.
func (e *ProcedureEntry) InputType() reflect.Type { return e.inputType }

// OutputType returns the Go output type.
func (e *ProcedureEntry) OutputType() reflect.Type { return e.outputType }

// ProcedureMap is a frozen snapshot of registered procedures with
// pre-computed middleware chains. Safe for concurrent use without locking.
//
// Protocol handler packages use this to build HTTP handlers that serve
// procedures over the tRPC wire format.
type ProcedureMap struct {
	entries    map[string]*ProcedureEntry
	generation uint64
}

// Lookup returns the procedure entry for the given path.
func (pm *ProcedureMap) Lookup(path string) (*ProcedureEntry, bool) {
	e, ok := pm.entries[path]
	return e, ok
}

// All returns an iterator over all registered procedures.
// Iteration order is not guaranteed.
func (pm *ProcedureMap) All() iter.Seq2[string, *ProcedureEntry] {
	return func(yield func(string, *ProcedureEntry) bool) {
		for path, entry := range pm.entries {
			if !yield(path, entry) {
				return
			}
		}
	}
}

// Len returns the number of registered procedures.
func (pm *ProcedureMap) Len() int {
	return len(pm.entries)
}

// BuildProcedureMap creates a frozen snapshot of all registered procedures
// with their guards and pre-computed middleware chains. The router keeps the
// snapshot until a registration, guard or middleware changes it, so a
// protocol handler that calls this for each request serves the router as it
// is at the time, at the cost of a lock.
//
// The snapshot is independent of the Router — subsequent registrations or
// middleware additions do not affect it.
//
// A procedure keeps its middleware chain from one snapshot to the next, so
// its middleware wraps it once and whatever that keeps for the procedure
// lasts. Only [Router.Use] builds the chains again: global middleware added
// later wraps every procedure anew.
func (r *Router) BuildProcedureMap() *ProcedureMap {
	if cached := r.currentProcedureMap(); cached != nil {
		return cached
	}
	// One snapshot is built at a time. Requests that find the router
	// changed wait here for the first of them and share what it built.
	if !r.build.TryLock() {
		// A middleware that calls the router while it wraps a procedure
		// would wait here for the snapshot it is part of.
		if id := goroutineID(); id != 0 && id == r.builder.Load() {
			panic("trpcgo: a middleware called its router while it wraps a procedure; Call, RawCall, BuildProcedureMap and trpc.NewHandler belong in the handler it returns")
		}
		r.build.Lock()
	}
	r.builder.Store(goroutineID())
	defer func() {
		r.builder.Store(0)
		r.build.Unlock()
	}()
	r.mu.RLock()
	if cached := r.procedureMap; cached != nil && cached.generation == r.generation {
		r.mu.RUnlock()
		return cached
	}
	generation := r.generation
	procedures, guards, middleware := maps.Clone(r.procedures), slices.Clone(r.guards), slices.Clone(r.middleware)
	r.mu.RUnlock()

	// Middleware is application code that may call Use, so it wraps the
	// procedures outside the router lock.
	if r.chains == nil {
		r.chains = make(map[*procedure]middlewareChain)
	}
	entries := make(map[string]*ProcedureEntry, len(procedures))
	for path, proc := range procedures {
		chain, ok := r.chains[proc]
		if !ok || chain.global != len(middleware) {
			chain = middlewareChain{handler: applyMiddleware(proc.handler, middleware, proc.middleware), global: len(middleware)}
			r.chains[proc] = chain
		}
		entries[path] = &ProcedureEntry{
			path:            path,
			typ:             proc.typ,
			meta:            proc.meta,
			inputType:       proc.inputType,
			reservedKeys:    proc.reservedKeys,
			keyPlan:         proc.keyPlan,
			outputType:      proc.outputType,
			guards:          entryGuards(guards, proc.guards),
			handler:         chain.handler,
			outputValidator: proc.outputValidator,
			outputParser:    proc.outputParser,
		}
	}
	result := &ProcedureMap{entries: entries, generation: generation}
	r.mu.Lock()
	if r.generation == generation {
		r.procedureMap = result
	}
	r.mu.Unlock()
	return result
}

// currentProcedureMap returns the snapshot of the router as it is now, or
// nil when it has changed since one was built.
func (r *Router) currentProcedureMap() *ProcedureMap {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if cached := r.procedureMap; cached != nil && cached.generation == r.generation {
		return cached
	}
	return nil
}

// goroutineID returns the number the runtime gives the calling goroutine, or
// 0 if a stack trace no longer starts with it. The runtime has no other way
// to tell a goroutine its own identity; golang.org/x/net/http2 reads it the
// same way for its own checks.
func goroutineID() uint64 {
	var buf [64]byte
	fields := bytes.Fields(buf[:runtime.Stack(buf[:], false)])
	if len(fields) < 2 || string(fields[0]) != "goroutine" {
		return 0
	}
	id, _ := strconv.ParseUint(string(fields[1]), 10, 64)
	return id
}

// middlewareChain is a procedure's handler wrapped in its own middleware and
// in the router's global middleware, of which there were global when it was
// built. Global middleware is only ever added, so their number tells whether
// the chain is current.
type middlewareChain struct {
	handler HandlerFunc
	global  int
}

// entryGuards returns the guards a procedure runs: the global ones, shared
// by every entry that adds none, then its own.
func entryGuards(global, own []Guard) []Guard {
	if len(own) == 0 {
		return global
	}
	return slices.Concat(global, own)
}

// ExecuteEntry runs the procedure's guards, decodes raw JSON input, validates
// it, and runs the procedure's middleware and handler. This is the
// protocol-agnostic execution path for use by handler packages that
// implement their own HTTP wire format. It skips the guards once for a
// context from [Router.Admit], which has run them already.
//
// The returned result may be a stream (for subscription procedures).
// Use [IsStreamResult] to check and [ConsumeStream] to read items.
//
// A panic in the call becomes INTERNAL_SERVER_ERROR with a [PanicError]
// cause. Callers report it through [Router.ErrorCallback] before sanitizing;
// without a callback it is logged to the standard logger.
func (r *Router) ExecuteEntry(ctx context.Context, entry *ProcedureEntry, raw json.RawMessage) (result any, err error) {
	defer r.recoverCall(entry, &err)
	return r.executeCommon(ctx, entry, raw)
}

// Admit runs the guards of entry and returns the context the call goes on
// with. The first [Router.ExecuteEntry] of entry under that context, or one
// derived from it, skips the guards, so a protocol handler can admit a call
// before committing resources to it, such as a subscription's connection
// slot. Every other execution runs them, including a call made inside the
// admitted one.
//
// A panic in a guard becomes INTERNAL_SERVER_ERROR, as in ExecuteEntry.
func (r *Router) Admit(ctx context.Context, entry *ProcedureEntry) (admitted context.Context, err error) {
	defer r.recoverCall(entry, &err)
	if len(entry.guards) == 0 {
		return ctx, nil
	}
	if ctx, err = admit(ctx, entry.guards); err != nil {
		return nil, err
	}
	return context.WithValue(ctx, admissionKey{}, &admission{entry: entry}), nil
}

type admissionKey struct{}

// admission records that a call to entry passed its guards. The first
// execution of entry under it uses it up.
type admission struct {
	entry *ProcedureEntry
	used  atomic.Bool
}

// admitted reports whether ctx carries an unused admission of entry, and
// uses it up.
func admitted(ctx context.Context, entry *ProcedureEntry) bool {
	a, ok := ctx.Value(admissionKey{}).(*admission)
	return ok && a.entry == entry && a.used.CompareAndSwap(false, true)
}

// recoverCall turns a panic in a call to entry into the error panicError
// returns. It must be the deferred function itself, where recover works.
func (r *Router) recoverCall(entry *ProcedureEntry, err *error) {
	if value := recover(); value != nil {
		*err = r.panicError(entry, value)
	}
}

// panicError returns INTERNAL_SERVER_ERROR with a [PanicError] cause for a
// panic with value in a call to entry, and logs it when no WithOnError hook
// reports it.
func (r *Router) panicError(entry *ProcedureEntry, value any) error {
	cause := &PanicError{Value: value, Stack: debug.Stack()}
	if r.opts.onError == nil {
		path := ""
		if entry != nil {
			path = entry.path
		}
		log.Printf("trpcgo: procedure %q: %v", path, cause)
	}
	return WrapError(CodeInternalServerError, "internal server error", cause)
}

func (r *Router) executeCommon(ctx context.Context, entry *ProcedureEntry, raw json.RawMessage) (any, error) {
	if len(entry.guards) > 0 && !admitted(ctx, entry) {
		var err error
		if ctx, err = admit(ctx, entry.guards); err != nil {
			return nil, err
		}
	}
	input, err := r.decodeInput(entry, raw)
	if err != nil {
		return nil, err
	}
	if err := r.validateInput(entry.inputType, input); err != nil {
		return nil, err
	}

	output, err := entry.handler(ctx, input)
	if err != nil {
		return nil, err
	}

	return r.prepareOutput(entry, output)
}

// prepareOutput applies the output hooks of entry to the output of a query or
// mutation. A subscription's stream takes them instead, with the error a
// panic becomes, and StreamConsumer.Recv applies them to each item after the
// call has returned.
func (r *Router) prepareOutput(entry *ProcedureEntry, output any) (any, error) {
	if s, ok := output.(hookable); ok {
		s.setHooks(entry.outputValidator, entry.outputParser, func(value any) error { return r.panicError(entry, value) })
		return output, nil
	}
	if entry.outputValidator == nil && entry.outputParser == nil {
		return output, nil
	}
	return applyOutputHooks(output, entry.outputValidator, entry.outputParser)
}

func (r *Router) decodeInput(entry *ProcedureEntry, raw json.RawMessage) (any, error) {
	if entry.inputType == nil {
		return nil, nil
	}
	ptr := reflect.New(entry.inputType)
	if len(raw) > 0 {
		if err := r.decodeRawInput(ptr, raw, entry.reservedKeys, entry.keyPlan); err != nil {
			return nil, err
		}
	}
	return ptr.Elem().Interface(), nil
}

// decodeRawInput fills ptr from raw. Strict decoding drops the reserved
// protocol keys that the input struct does not declare, decodes the rest, and
// then checks the keys of raw itself against keys, the input type's plan. The
// check reads raw rather than the stripped copy, so a repeated reserved key
// is rejected like any other, and it runs after decoding, so it only walks
// JSON the decoder accepted.
func (r *Router) decodeRawInput(ptr reflect.Value, raw json.RawMessage, reserved []string, keys *keyPlan) error {
	if r.opts.strictInput {
		// Every decoder replaces invalid UTF-8 in its own way, so two keys
		// here can be one key to a layer in front of the server.
		if !utf8.Valid(raw) {
			return NewError(CodeBadRequest, "input is not valid UTF-8")
		}
		decoded := raw
		if len(reserved) > 0 {
			decoded = stripTopLevelKeys(raw, reserved)
		}
		if err := decodeStrictInput(ptr, decoded); err != nil {
			return err
		}
		return checkInputKeys(keys, raw)
	}
	if err := json.Unmarshal(raw, ptr.Interface()); err != nil {
		return NewError(CodeParseError, "failed to parse input")
	}
	return nil
}

func decodeStrictInput(ptr reflect.Value, raw json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(ptr.Interface()); err != nil {
		return strictInputError(err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return strictInputError(err)
		}
		return NewError(CodeParseError, "failed to parse input")
	}
	return nil
}

// strictInputError maps a strict decoding error to its client error. Only the
// message identifies an unknown field, and the error type decides nothing:
// Go 1.27's default decoder returns *json.UnmarshalTypeError for malformed
// quoted numbers, times and Base64 values that earlier decoders return bare.
func strictInputError(err error) error {
	if _, ok := errors.AsType[*json.SyntaxError](err); ok {
		return NewError(CodeParseError, "failed to parse input")
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return NewError(CodeParseError, "failed to parse input")
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		return NewError(CodeBadRequest, "unknown field in input")
	}
	return NewError(CodeBadRequest, "invalid input type")
}

func (r *Router) validateInput(inputType reflect.Type, input any) error {
	if !r.shouldValidateInput(inputType) {
		return nil
	}
	if err := r.opts.validator(input); err != nil {
		return WrapError(CodeBadRequest, "input validation failed", err)
	}
	return nil
}

func (r *Router) shouldValidateInput(inputType reflect.Type) bool {
	// The callback owns validation semantics for the registered input type.
	// A typed nil pointer, map, slice or interface is still an actual input;
	// only void procedures have no input type and bypass validation.
	return r.opts.validator != nil && inputType != nil
}

// IsStreamResult reports whether a procedure result is a subscription stream.
// Protocol handler packages use this to detect streams and switch to SSE handling.
func IsStreamResult(result any) bool {
	_, ok := result.(streamConsumable)
	return ok
}

// StreamConsumer provides protocol-agnostic access to a subscription stream.
// Protocol handlers use it to read items and write SSE events in their own
// wire format. Create one via [ConsumeStream].
type StreamConsumer struct {
	recv            func(ctx context.Context) (any, bool)
	outputValidator func(any) error
	outputParser    func(any) (any, error)
	panicError      func(value any) error
}

// ConsumeStream extracts a [StreamConsumer] from a streaming procedure result.
// Returns nil if the result is not a stream. The consumer reads items from the
// underlying channel with output validation/parsing applied.
//
// The stream should be consumed by exactly one reader.
func ConsumeStream(result any) *StreamConsumer {
	if sc, ok := result.(streamConsumable); ok {
		return sc.streamConsumer()
	}
	return nil
}

// Recv returns the next item from the stream. It blocks until an item is
// available, the stream is closed, or the context is cancelled.
//
// On success, data is the payload (with TrackedEvent unwrapped), id is the
// event ID (empty if not tracked), and retry is the reconnect interval in
// milliseconds (0 if not set). Returns io.EOF when the stream ends — data
// may be non-nil on EOF if the stream has a final return value.
//
// A panic in an output hook or in the stream's final value function becomes
// INTERNAL_SERVER_ERROR with a [PanicError] cause, as in
// [Router.ExecuteEntry].
func (sc *StreamConsumer) Recv(ctx context.Context) (data any, id string, retry int, err error) {
	defer sc.recoverPanic(&err)
	item, ok := sc.recv(ctx)
	if !ok && item == nil {
		return nil, "", 0, io.EOF
	}

	processed, err := applyOutputHooks(item, sc.outputValidator, sc.outputParser)
	if err != nil {
		return nil, "", 0, err
	}
	item = processed

	if !ok {
		return item, "", 0, io.EOF
	}

	if te, isTracked := item.(tracked); isTracked {
		id := te.trackID()
		// Reject rather than sanitize: a rewritten ID is a different resume
		// token, and an SSE id field cannot carry CR, LF, or NUL.
		if id == "" || strings.ContainsAny(id, "\r\n\x00") {
			return nil, "", 0, NewError(CodeInternalServerError, "invalid tracked event ID")
		}
		return te.trackData(), id, te.trackRetry(), nil
	}

	return item, "", 0, nil
}

// recoverPanic turns a panic in Recv into its error. It must be the deferred
// function itself, where recover works.
func (sc *StreamConsumer) recoverPanic(err *error) {
	value := recover()
	switch {
	case value == nil:
	case sc.panicError != nil:
		*err = sc.panicError(value)
	default:
		*err = WrapError(CodeInternalServerError, "internal server error", &PanicError{Value: value, Stack: debug.Stack()})
	}
}

// streamConsumable is implemented by streaming results to provide a
// StreamConsumer for protocol handler packages.
type streamConsumable interface {
	streamConsumer() *StreamConsumer
}

// --- Router config accessors for protocol handler packages ---

// IsDev reports whether the router is in development mode.
func (r *Router) IsDev() bool { return r.opts.isDev }

// StartDevWatcher starts the file watcher if dev mode and type generation
// are configured. Called by trpc.NewHandler during construction.
func (r *Router) StartDevWatcher() {
	if !r.opts.isDev {
		return
	}
	r.watcherOnce.Do(r.startWatcher)
}

// MaxBodySize returns the configured maximum request body size in bytes.
// Returns 0 for unlimited.
func (r *Router) MaxBodySize() int64 { return r.opts.maxBodySize }

// SSEPingInterval returns the configured SSE keep-alive ping interval.
func (r *Router) SSEPingInterval() time.Duration { return r.opts.ssePingInterval }

// SSEMaxDuration returns the configured SSE maximum duration.
// Returns 0 for unlimited.
func (r *Router) SSEMaxDuration() time.Duration { return r.opts.sseMaxDuration }

// MaxSSEConnections returns the configured SSE connection limit.
// Returns 0 for unlimited.
func (r *Router) MaxSSEConnections() int { return r.opts.sseMaxConnections }

// SSEReconnectAfterInactivityMs returns the configured reconnect-after-inactivity
// value in milliseconds sent to SSE clients.
func (r *Router) SSEReconnectAfterInactivityMs() int { return r.opts.sseReconnectAfterInactivityMs }

// TrackSSEConnection atomically adjusts the SSE connection count by delta
// and returns the new count. Protocol handlers use this to enforce connection limits.
func (r *Router) TrackSSEConnection(delta int64) int64 {
	return r.sseConnections.Add(delta)
}

// ContextCreator returns the user-supplied context creator function, or nil.
func (r *Router) ContextCreator() func(context.Context, *http.Request) context.Context {
	return r.opts.createContext
}

// ErrorCallback returns the user-supplied error callback, or nil.
func (r *Router) ErrorCallback() func(context.Context, *Error, string) {
	return r.opts.onError
}

// AllowBatching reports whether batch requests are enabled.
func (r *Router) AllowBatching() bool { return r.opts.allowBatching }

// MaxBatchSize returns the maximum batch size. Returns 0 for unlimited.
func (r *Router) MaxBatchSize() int { return r.opts.maxBatchSize }

// AllowMethodOverride reports whether queries can be sent as POST.
func (r *Router) AllowMethodOverride() bool { return r.opts.allowMethodOverride }

// StrictInput reports whether strict input parsing is enabled.
func (r *Router) StrictInput() bool { return r.opts.strictInput }

// ErrorFormatter returns the user-supplied error formatter function, or nil.
func (r *Router) ErrorFormatter() func(ErrorFormatterInput) any {
	return r.opts.errorFormatter
}

// Validator returns the user-supplied input validator function, or nil.
func (r *Router) Validator() func(any) error {
	return r.opts.validator
}

// --- Exported helpers for protocol handler packages ---

// WithProcedureMeta injects procedure metadata into the context.
// Protocol handler packages call this before executing a procedure
// so middleware can access metadata via [GetProcedureMeta].
func WithProcedureMeta(ctx context.Context, pm ProcedureMeta) context.Context {
	return context.WithValue(ctx, ctxKeyProcedureMeta, pm)
}

// ApplyResponseMetadata writes accumulated cookies and headers from
// [SetCookie] and [SetResponseHeader] calls to the ResponseWriter.
// Must be called before WriteHeader.
func ApplyResponseMetadata(ctx context.Context, w http.ResponseWriter) {
	rm := getResponseMetadata(ctx)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	for key, values := range rm.headers {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	for _, c := range rm.cookies {
		http.SetCookie(w, c)
	}
}

// SanitizeError converts an arbitrary error to a client-safe [*Error].
// If the error is already a [*Error], internal details are stripped.
// Non-tRPC errors are replaced with a generic INTERNAL_SERVER_ERROR.
func SanitizeError(err error) *Error {
	if err == nil {
		return nil
	}
	if trpcErr, ok := errors.AsType[*Error](err); ok {
		return sanitizeErrorForClient(trpcErr)
	}
	return NewError(CodeInternalServerError, "internal server error")
}
