// Package trpc provides an HTTP handler that serves trpcgo procedures using
// the tRPC wire format. Use [NewHandler] to create an http.Handler from a
// [trpcgo.Router].
package trpc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/befabri/trpcgo"
)

// Handler is an http.Handler that serves trpcgo procedures over the tRPC
// wire protocol. Create one via [NewHandler].
type Handler struct {
	router     *trpcgo.Router
	basePath   string
	opts       handlerOptions
	noDeadline sync.Once // reports a ResponseWriter without write deadlines
	noTimeout  sync.Once // reports an HTTP/2 server without a write timeout
}

// NewHandler creates a tRPC HTTP handler from a trpcgo Router.
// basePath is the URL prefix stripped before procedure lookup
// (e.g., "/trpc" means /trpc/user.getById → procedure "user.getById").
//
// The handler serves the router as it is when each request arrives: a
// procedure, guard or middleware added to the router later applies to the
// requests that follow.
func NewHandler(r *trpcgo.Router, basePath string, opts ...HandlerOption) *Handler {
	r.StartDevWatcher()
	handlerOpts := defaultHandlerOptions()
	for _, opt := range opts {
		opt(&handlerOpts)
	}
	// Building the procedures now runs the router's middleware constructors
	// before the first request instead of during it.
	r.BuildProcedureMap()
	return &Handler{
		router:   r,
		basePath: basePath,
		opts:     handlerOpts,
	}
}

type callResult struct {
	response any
	status   int
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.handleCORS(w, r) {
		return
	}
	if h.rejectUnsupportedMethod(w, r) {
		return
	}
	if h.rejectInvalidContentType(w, r) {
		return
	}
	if h.rejectCSRF(w, r) {
		return
	}
	if h.rejectAmbiguousRequest(w, r) {
		return
	}

	// The router's procedures are read once, here. The router keeps the map
	// until it changes, so a guard or a procedure added after the handler was
	// created is served like the rest, and a request never sees two routers.
	procedures := h.router.BuildProcedureMap()
	isBatch := isBatchRequest(r)
	if h.rejectInvalidBatch(w, r, isBatch, procedures) {
		return
	}

	calls, err := h.parseCalls(r, isBatch, procedures)
	if err != nil {
		h.writeParseError(w, err)
		return
	}
	if h.rejectSubscriptionOrigin(w, r, calls) {
		return
	}

	ctx, cancel := h.requestContext(r)
	defer cancel()
	ctx = trpcgo.WithResponseMetadata(ctx)
	if !isBatch && calls[0].isSubscription() {
		h.serveSubscription(ctx, w, r, calls[0])
		return
	}

	if isBatch && r.Header.Get("trpc-accept") == "application/jsonl" {
		h.writeJSONLStream(ctx, w, r, calls)
		return
	}

	results := h.executeCalls(ctx, r, calls)
	h.writeCallResults(ctx, w, isBatch, results)
}

// errMaxDuration is the cause that cancels a subscription at
// WithSSEMaxDuration.
var errMaxDuration = errors.New("trpc: subscription reached its maximum duration")

// serveSubscription runs a subscription call and streams its result. Its
// guards run first; the connection slot and the maximum duration start once
// they admit it, before its input is decoded and its resolver runs, so a
// request over the limit never reaches the resolver and a slow setup counts.
func (h *Handler) serveSubscription(ctx context.Context, w http.ResponseWriter, r *http.Request, call parsedRequest) {
	if !flushes(w) {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "streaming not supported"), "", ctx, "")
		return
	}
	proc := call.proc
	ctx, err := h.startCall(ctx, r, call)
	if err == nil {
		var admitted context.Context
		if admitted, err = h.router.Admit(ctx, proc); err == nil {
			ctx = admitted
		}
	}
	if err == nil && proc.InputType() != nil {
		call.input, err = mergeLastEventId(r, call.input, h.router.MaxBodySize())
	}
	if err != nil {
		response, status := h.failCall(ctx, err, call, trpcgo.ProcedureSubscription)
		h.writeSingleResult(ctx, w, callResult{response: response, status: status})
		return
	}

	tracked, ok := h.trackSSEConnection(w, ctx, call)
	if !ok {
		return
	}
	if tracked {
		defer h.router.TrackSSEConnection(-1)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if d := h.router.SSEMaxDuration(); d > 0 {
		timer := time.AfterFunc(d, func() { cancel(errMaxDuration) })
		defer timer.Stop()
		h.limitWrites(ctx, w, r, call.path, time.Now().Add(d))
	}

	result, err := h.router.ExecuteEntry(ctx, proc, call.input)
	switch {
	case err != nil && context.Cause(ctx) == errMaxDuration && (errors.Is(err, context.Canceled) || errors.Is(err, errMaxDuration)):
		// The resolver stopped because the subscription reached its
		// maximum duration while it set up, which ends it as it would end
		// a stream.
		if sw, err := h.openStream(ctx, w); err == nil {
			endStream(ctx, sw)
		}
	case err != nil:
		response, status := h.failCall(ctx, err, call, trpcgo.ProcedureSubscription)
		h.writeSingleResult(ctx, w, callResult{response: response, status: status})
	case !trpcgo.IsStreamResult(result):
		h.writeSingleResult(ctx, w, callResult{response: trpcgo.NewResultEnvelope(result), status: http.StatusOK})
	default:
		h.handleStream(ctx, w, result, call)
	}
}

// limitWrites sets the write deadline of a subscription that ends at end. A
// write to a client that stopped reading blocks where the stream cannot see
// its end, so the deadline ends that write too. It falls one ping interval
// after the end, leaving the return event time to go out: HTTP/2 resets a
// stream once its deadline passes.
//
// The deadline stays set when the handler returns. The server writes the end
// of the response after that, and clears the deadline itself before the
// connection's next request.
func (h *Handler) limitWrites(ctx context.Context, w http.ResponseWriter, r *http.Request, path string, end time.Time) {
	server, _ := r.Context().Value(http.ServerContextKey).(*http.Server)
	if err := http.NewResponseController(w).SetWriteDeadline(end.Add(h.pingInterval())); err != nil {
		// Only a writer an http.Server hands out has a connection behind it;
		// an in-memory one such as httptest.ResponseRecorder has none.
		if errors.Is(err, http.ErrNotSupported) && server != nil {
			h.reportNoDeadline(ctx, w, path)
		}
		return
	}
	// An HTTP/2 stream's deadline resets the stream, which takes a write to
	// the connection. While a client reads nothing from the connection, that
	// write waits with every other one, and only the connection's own write
	// timeout ends them.
	if r.ProtoMajor == 2 && server != nil && (server.HTTP2 == nil || server.HTTP2.WriteByteTimeout <= 0) {
		h.reportNoTimeout(ctx, path)
	}
}

// reportNoDeadline reports, once per handler, that w cannot take a write
// deadline, so WithSSEMaxDuration cannot end a stream whose client stops
// reading, and a server WriteTimeout ends every stream. It goes to the error
// callback, or to the standard logger without one.
func (h *Handler) reportNoDeadline(ctx context.Context, w http.ResponseWriter, path string) {
	h.noDeadline.Do(func() {
		err := trpcgo.WrapError(trpcgo.CodeInternalServerError, "subscription write deadline not supported",
			fmt.Errorf("%T cannot set a write deadline; a ResponseWriter wrapper must implement Unwrap() http.ResponseWriter", w))
		if cb := h.router.ErrorCallback(); cb != nil {
			cb(ctx, err, path)
			return
		}
		log.Printf("trpc: %v", err)
	})
}

// reportNoTimeout reports, once per handler, that the HTTP/2 server has no
// WriteByteTimeout, so a client that stops reading its connection holds the
// connection's streams and their slots past WithSSEMaxDuration. It goes to
// the error callback, or to the standard logger without one.
func (h *Handler) reportNoTimeout(ctx context.Context, path string) {
	h.noTimeout.Do(func() {
		err := trpcgo.WrapError(trpcgo.CodeInternalServerError, "subscription write timeout not set",
			errors.New("the HTTP/2 server has no write timeout; set http.Server.HTTP2.WriteByteTimeout"))
		if cb := h.router.ErrorCallback(); cb != nil {
			cb(ctx, err, path)
			return
		}
		log.Printf("trpc: %v", err)
	})
}

func (h *Handler) pingInterval() time.Duration {
	return cmp.Or(h.router.SSEPingInterval(), 10*time.Second)
}

// flushes reports whether http.ResponseController can flush w: whether w,
// or a writer it unwraps to, has a Flush or FlushError method.
func flushes(w http.ResponseWriter) bool {
	for {
		switch t := w.(type) {
		case http.Flusher, interface{ FlushError() error }:
			return true
		case interface{ Unwrap() http.ResponseWriter }:
			w = t.Unwrap()
		default:
			return false
		}
	}
}

func (h *Handler) rejectUnsupportedMethod(w http.ResponseWriter, r *http.Request) bool {
	if slices.Contains(transportMethods, r.Method) {
		return false
	}
	w.Header().Set("Allow", strings.Join(transportMethods, ", "))
	h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeMethodNotSupported, "only "+strings.Join(transportMethods, " and ")+" are supported"), "", nil, "")
	return true
}

func (h *Handler) rejectAmbiguousRequest(w http.ResponseWriter, r *http.Request) bool {
	if !h.router.StrictInput() {
		return false
	}
	if err := ambiguousRequest(r); err != nil {
		h.writeErrorResponse(w, err, "", nil, "")
		return true
	}
	return false
}

func (h *Handler) rejectInvalidBatch(w http.ResponseWriter, r *http.Request, isBatch bool, procedures *trpcgo.ProcedureMap) bool {
	if !isBatch {
		return false
	}
	if !h.router.AllowBatching() {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeBadRequest, "batching is not enabled"), "", nil, "")
		return true
	}
	paths := parsePaths(r, h.basePath)
	if max := h.router.MaxBatchSize(); max > 0 && len(paths) > max {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeBadRequest, fmt.Sprintf("batch size %d exceeds limit of %d", len(paths), max)), "", nil, "")
		return true
	}
	if hasBatchSubscription(procedures, paths) {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeBadRequest, "subscriptions cannot be batched"), "", nil, "")
		return true
	}
	return false
}

func hasBatchSubscription(procedures *trpcgo.ProcedureMap, paths []string) bool {
	for _, path := range paths {
		if proc, ok := procedures.Lookup(path); ok && proc.Type() == trpcgo.ProcedureSubscription {
			return true
		}
	}
	return false
}

// parseCalls returns the calls of r, each with the procedure it names in
// procedures.
func (h *Handler) parseCalls(r *http.Request, isBatch bool, procedures *trpcgo.ProcedureMap) ([]parsedRequest, error) {
	calls, err := parseRequest(r, h.basePath, isBatch, h.router.MaxBodySize(), h.router.StrictInput())
	for i := range calls {
		calls[i].proc, _ = procedures.Lookup(calls[i].path)
	}
	return calls, err
}

func (h *Handler) writeParseError(w http.ResponseWriter, err error) {
	if trpcErr, ok := errors.AsType[*trpcgo.Error](err); ok {
		h.writeErrorResponse(w, trpcErr, "", nil, "")
		return
	}
	h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "internal server error"), "", nil, "")
}

func (h *Handler) requestContext(r *http.Request) (context.Context, context.CancelFunc) {
	ctx := r.Context()
	cc := h.router.ContextCreator()
	if cc == nil {
		return ctx, func() {}
	}
	userCtx := cc(ctx, r)
	if userCtx == ctx {
		return ctx, func() {}
	}
	return mergeContexts(ctx, userCtx)
}

func (h *Handler) executeCalls(ctx context.Context, r *http.Request, calls []parsedRequest) []callResult {
	results := make([]callResult, len(calls))
	for i, call := range calls {
		resp, status := h.executeCall(ctx, r, call)
		results[i] = callResult{response: resp, status: status}
	}
	return results
}

func (h *Handler) writeCallResults(ctx context.Context, w http.ResponseWriter, isBatch bool, results []callResult) {
	if !isBatch {
		h.writeSingleResult(ctx, w, results[0])
		return
	}
	h.writeBatchResults(ctx, w, results)
}

func (h *Handler) writeSingleResult(ctx context.Context, w http.ResponseWriter, result callResult) {
	w.Header().Set("Content-Type", "application/json")
	data, err := json.Marshal(result.response)
	if err != nil {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "failed to serialize response"), "", ctx, "")
		return
	}
	trpcgo.ApplyResponseMetadata(ctx, w)
	w.WriteHeader(result.status)
	_, _ = w.Write(data)
}

func (h *Handler) writeBatchResults(ctx context.Context, w http.ResponseWriter, results []callResult) {
	w.Header().Set("Content-Type", "application/json")
	addVary(w.Header(), "trpc-accept")
	responses := make([]any, len(results))
	for i, res := range results {
		responses[i] = res.response
	}
	data, err := json.Marshal(responses)
	if err != nil {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "failed to serialize response"), "", ctx, "")
		return
	}
	statusCode := determineBatchStatus(results)
	trpcgo.ApplyResponseMetadata(ctx, w)
	w.WriteHeader(statusCode)
	_, _ = w.Write(data)
}

func (h *Handler) executeCall(ctx context.Context, r *http.Request, call parsedRequest) (any, int) {
	ctx, err := h.startCall(ctx, r, call)
	if err != nil {
		return h.failCall(ctx, err, call, call.procedureType())
	}
	result, err := h.router.ExecuteEntry(ctx, call.proc, call.input)
	if err != nil {
		return h.failCall(ctx, err, call, call.procedureType())
	}
	return trpcgo.NewResultEnvelope(result), http.StatusOK
}

// startCall checks that call names a procedure and that the request's method
// may call it. It returns ctx carrying the procedure's metadata, also when
// the method is refused.
func (h *Handler) startCall(ctx context.Context, r *http.Request, call parsedRequest) (context.Context, error) {
	if call.proc == nil {
		return ctx, trpcgo.NewError(trpcgo.CodeNotFound, "procedure not found")
	}
	ctx = procedureContext(ctx, call)
	if err := validateMethod(r.Method, call.proc.Type(), h.router.AllowMethodOverride()); err != nil {
		return ctx, err
	}
	return ctx, nil
}

// failCall reports err, which ended call, to the error callback and returns
// the client's response and HTTP status. Any error but a *trpcgo.Error
// reaches the client as INTERNAL_SERVER_ERROR.
func (h *Handler) failCall(ctx context.Context, err error, call parsedRequest, typ trpcgo.ProcedureType) (any, int) {
	trpcErr, ok := errors.AsType[*trpcgo.Error](err)
	if cb := h.router.ErrorCallback(); cb != nil {
		reported := trpcErr
		if !ok {
			reported = trpcgo.WrapError(trpcgo.CodeInternalServerError, "internal server error", err)
		}
		cb(ctx, reported, call.path)
	}
	if !ok {
		trpcErr = trpcgo.NewError(trpcgo.CodeInternalServerError, "internal server error")
	}
	return h.fmtError(trpcErr, call, ctx, typ), trpcgo.HTTPStatusFromCode(trpcErr.Code)
}

// fmtError formats an error of call using the router's error formatter.
func (h *Handler) fmtError(err *trpcgo.Error, call parsedRequest, ctx context.Context, typ trpcgo.ProcedureType) any {
	return h.router.FormatError(err, call.path, call.input, procedureContext(ctx, call), typ)
}

// procedureContext returns ctx carrying the metadata of the procedure call
// names, if it names one.
func procedureContext(ctx context.Context, call parsedRequest) context.Context {
	if call.proc == nil {
		return ctx
	}
	if meta, present := trpcgo.GetProcedureMeta(ctx); present && meta.Path == call.path {
		return ctx
	}
	return trpcgo.WithProcedureMeta(ctx, trpcgo.ProcedureMeta{Path: call.path, Type: call.proc.Type(), Meta: call.proc.Meta()})
}

func validateMethod(method string, typ trpcgo.ProcedureType, allowOverride bool) *trpcgo.Error {
	switch typ {
	case trpcgo.ProcedureQuery:
		if method == http.MethodGet || allowOverride {
			return nil
		}
		if method == http.MethodPost {
			return trpcgo.NewError(trpcgo.CodeMethodNotSupported, "queries must use GET (or enable methodOverride)")
		}
	case trpcgo.ProcedureMutation:
		if method == http.MethodPost {
			return nil
		}
		return trpcgo.NewError(trpcgo.CodeMethodNotSupported, "mutations must use POST")
	case trpcgo.ProcedureSubscription:
		return nil
	}
	return nil
}

func determineBatchStatus(results []callResult) int {
	if len(results) == 0 {
		return http.StatusOK
	}
	first := results[0].status
	allSame := true
	for _, r := range results[1:] {
		if r.status != first {
			allSame = false
			break
		}
	}
	if allSame {
		return first
	}
	return http.StatusMultiStatus
}

// handleStream writes SSE for a subscription result using the tRPC SSE
// format until ctx ends.
func (h *Handler) handleStream(ctx context.Context, w http.ResponseWriter, result any, call parsedRequest) {
	consumer := trpcgo.ConsumeStream(result)
	if consumer == nil {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "invalid stream result"), "", ctx, "")
		return
	}
	sw, err := h.openStream(ctx, w)
	if err != nil {
		return
	}

	pingInterval := h.pingInterval()
	pingTicker := time.NewTicker(pingInterval)
	defer pingTicker.Stop()

	// A stream reports one error, the one that ends it. The loop below
	// reports the error of an item it takes. The goroutine that reads the
	// stream reports the error of an item the loop has left without taking,
	// which nothing else would, unless the stream had ended with another.
	var reported atomic.Bool
	report := func(err error) {
		if !reported.CompareAndSwap(false, true) {
			return
		}
		// The error callback is application code. The stream ends with the
		// error whatever the callback does.
		defer func() {
			if value := recover(); value != nil {
				log.Printf("trpc: subscription %q: panic reporting a stream error: %v\n%s", call.path, value, debug.Stack())
			}
		}()
		h.reportStreamError(ctx, err, call)
	}

	type recvResult struct {
		data  any
		id    string
		retry int
		err   error
	}
	// Unbuffered, so an item is sent exactly when the loop takes it.
	recvCh := make(chan recvResult)
	left := make(chan struct{})
	defer close(left)
	go func() {
		// A panic on this goroutine would end the process. The stream ends
		// with an error in its place.
		defer func() {
			if value := recover(); value != nil {
				log.Printf("trpc: subscription %q: panic reading the stream: %v\n%s", call.path, value, debug.Stack())
				select {
				case recvCh <- recvResult{err: trpcgo.NewError(trpcgo.CodeInternalServerError, "internal server error")}:
				case <-left:
				}
			}
		}()
		for {
			data, id, retry, err := consumer.Recv(ctx)
			select {
			case recvCh <- recvResult{data, id, retry, err}:
				if err != nil {
					return
				}
			case <-left:
				if err != nil && err != io.EOF {
					report(err)
				}
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			endStream(ctx, sw)
			return
		case <-pingTicker.C:
			writeSSENamedEvent(sw, "ping", nil)
		case item := <-recvCh:
			if ctx.Err() != nil {
				if item.err != nil && item.err != io.EOF {
					report(item.err)
				}
				endStream(ctx, sw)
				return
			}
			if h.writeStreamItem(ctx, sw, item, call, report) {
				_ = sw.flush()
				return
			}
			pingTicker.Reset(pingInterval)
		}
		if sw.flush() != nil {
			return
		}
	}
}

// openStream writes the SSE response headers and the connected event, which
// carries the client options of the tRPC protocol.
func (h *Handler) openStream(ctx context.Context, w http.ResponseWriter) (*streamWriter, error) {
	sw := &streamWriter{ResponseWriter: w, rc: http.NewResponseController(w)}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Connection", "keep-alive")
	trpcgo.ApplyResponseMetadata(ctx, w)
	w.WriteHeader(http.StatusOK)

	connData, _ := json.Marshal(struct {
		ReconnectAfterInactivityMs int `json:"reconnectAfterInactivityMs,omitempty"`
	}{
		ReconnectAfterInactivityMs: h.router.SSEReconnectAfterInactivityMs(),
	})
	writeSSENamedEvent(sw, "connected", connData)
	return sw, sw.flush()
}

// endStream ends a stream whose context is done. One that reached its
// maximum duration gets the return event, which tRPC clients treat as
// completion; one whose client went away gets nothing.
func endStream(ctx context.Context, sw *streamWriter) {
	if context.Cause(ctx) == errMaxDuration {
		writeSSENamedEvent(sw, "return", nil)
		_ = sw.flush()
	}
}

// streamWriter keeps the first error from writing or flushing a stream,
// which then stops. It records write errors because a wrapping
// ResponseWriter with only a Flush method hides flush errors.
type streamWriter struct {
	http.ResponseWriter
	rc  *http.ResponseController
	err error
}

func (s *streamWriter) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.ResponseWriter.Write(p)
	s.err = err
	return n, err
}

// flush sends what the stream has written and returns its first error.
func (s *streamWriter) flush() error {
	if s.err == nil {
		s.err = s.rc.Flush()
	}
	return s.err
}

func (h *Handler) trackSSEConnection(w http.ResponseWriter, ctx context.Context, call parsedRequest) (tracked bool, ok bool) {
	max := h.router.MaxSSEConnections()
	if max <= 0 {
		return false, true
	}
	n := h.router.TrackSSEConnection(1)
	if n <= int64(max) {
		return true, true
	}
	h.router.TrackSSEConnection(-1)
	// A guard may have returned a context of its own, without the
	// procedure's metadata.
	h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeTooManyRequests, "too many concurrent subscriptions"), call.path, procedureContext(ctx, call), trpcgo.ProcedureSubscription)
	return false, false
}

func (h *Handler) writeStreamItem(ctx context.Context, w http.ResponseWriter, item struct {
	data  any
	id    string
	retry int
	err   error
}, call parsedRequest, report func(error)) bool {
	// Recv returns bare io.EOF as the end-of-stream sentinel. errors.Is would
	// also match a user output-hook error that wraps io.EOF and silently turn
	// that failure into a clean return.
	if item.err == io.EOF {
		writeStreamReturn(w, item.data)
		return true
	}
	if item.err != nil {
		report(item.err)
		h.writeFormattedStreamError(ctx, w, trpcgo.SanitizeError(item.err), call)
		return true
	}
	data, err := json.Marshal(item.data)
	if err != nil {
		failure := trpcgo.NewError(trpcgo.CodeInternalServerError, "failed to serialize subscription data")
		report(failure)
		h.writeFormattedStreamError(ctx, w, failure, call)
		return true
	}
	writeSSEData(w, data, item.id, item.retry)
	return false
}

// reportStreamError reports err, which ended the stream of call, to the
// error callback as failCall does.
func (h *Handler) reportStreamError(ctx context.Context, err error, call parsedRequest) {
	cb := h.router.ErrorCallback()
	if cb == nil {
		return
	}
	reported, ok := errors.AsType[*trpcgo.Error](err)
	if !ok {
		reported = trpcgo.WrapError(trpcgo.CodeInternalServerError, "internal server error", err)
	}
	cb(ctx, reported, call.path)
}

func writeStreamReturn(w http.ResponseWriter, data any) {
	if data == nil {
		writeSSENamedEvent(w, "return", nil)
		return
	}
	returnData, _ := json.Marshal(data)
	writeSSENamedEvent(w, "return", returnData)
}

func (h *Handler) writeFormattedStreamError(ctx context.Context, w http.ResponseWriter, err *trpcgo.Error, call parsedRequest) {
	formatted := h.fmtError(err, call, ctx, trpcgo.ProcedureSubscription)
	// Only ErrorEnvelope is unwrapped; a custom value with an "error"
	// property is sent as-is.
	switch envelope := formatted.(type) {
	case trpcgo.ErrorEnvelope:
		formatted = envelope.Error
	case *trpcgo.ErrorEnvelope:
		if envelope != nil {
			formatted = envelope.Error
		}
	}
	errData, marshalErr := json.Marshal(formatted)
	if marshalErr != nil {
		fallback := trpcgo.DefaultErrorEnvelope(trpcgo.NewError(trpcgo.CodeInternalServerError, "internal server error"), call.path, false)
		errData, _ = json.Marshal(fallback.Error)
	}
	writeSSENamedEvent(w, "serialized-error", errData)
}

// writeJSONLStream handles JSONL batch responses with concurrent execution.
func (h *Handler) writeJSONLStream(ctx context.Context, w http.ResponseWriter, r *http.Request, calls []parsedRequest) {
	if !flushes(w) {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "streaming not supported"), "", ctx, "")
		return
	}
	rc := http.NewResponseController(w)

	n := len(calls)

	head := make(map[string]any, n)
	for i := range n {
		head[fmt.Sprintf("%d", i)] = []any{[]any{0}, []any{nil, 0, i}}
	}
	headData, err := json.Marshal(head)
	if err != nil {
		h.writeErrorResponse(w, trpcgo.NewError(trpcgo.CodeInternalServerError, "failed to serialize response"), "", ctx, "")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Transfer-Encoding", "chunked")
	addVary(w.Header(), "trpc-accept")
	trpcgo.ApplyResponseMetadata(ctx, w)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(headData)
	_, _ = w.Write([]byte("\n"))
	_ = rc.Flush()

	type indexedResult struct {
		index    int
		response any
	}
	ch := make(chan indexedResult, n)
	for i, call := range calls {
		go func(idx int, c parsedRequest) {
			// ExecuteEntry recovers the call's own panics, which leaves the
			// error callback and the error formatter. A panic on this
			// goroutine would end the process, so the reply is built without
			// calling either again.
			defer func() {
				if value := recover(); value != nil {
					log.Printf("trpc: batch call %q: panic reporting or formatting an error: %v\n%s", c.path, value, debug.Stack())
					trpcErr := trpcgo.NewError(trpcgo.CodeInternalServerError, "internal server error")
					ch <- indexedResult{index: idx, response: trpcgo.DefaultErrorEnvelope(trpcErr, c.path, false)}
				}
			}()
			resp, _ := h.executeCall(ctx, r, c)
			ch <- indexedResult{index: idx, response: resp}
		}(i, call)
	}

	for range n {
		res := <-ch
		chunkData := h.marshalJSONLResult(ctx, res.index, res.response, calls[res.index])
		_, _ = w.Write(chunkData)
		_, _ = w.Write([]byte("\n"))
		_ = rc.Flush()
	}
}

// marshalJSONLResult encodes one JSONL result chunk. The head has already
// promised the client a result at this index, so a value that cannot be
// encoded is replaced by an error envelope rather than dropped.
func (h *Handler) marshalJSONLResult(ctx context.Context, index int, response any, call parsedRequest) []byte {
	marshal := func(value any) ([]byte, error) {
		return json.Marshal([]any{index, 0, []any{[]any{value}}})
	}
	data, err := marshal(response)
	if err == nil {
		return data
	}
	ctx = procedureContext(ctx, call)
	serializationErr := trpcgo.WrapError(trpcgo.CodeInternalServerError, "internal server error", err)
	if cb := h.router.ErrorCallback(); cb != nil {
		cb(ctx, serializationErr, call.path)
	}
	data, err = marshal(h.fmtError(serializationErr, call, ctx, call.procedureType()))
	if err != nil {
		// DefaultErrorEnvelope holds only strings and integers, so bypassing
		// the formatter guarantees this marshal succeeds.
		data, _ = marshal(trpcgo.DefaultErrorEnvelope(trpcgo.NewError(trpcgo.CodeInternalServerError, "internal server error"), call.path, false))
	}
	return data
}

func (h *Handler) writeErrorResponse(w http.ResponseWriter, err *trpcgo.Error, path string, ctx context.Context, typ trpcgo.ProcedureType) {
	w.Header().Set("Content-Type", "application/json")
	var formatted any
	if ctx != nil {
		formatted = h.router.FormatError(err, path, nil, ctx, typ)
	} else {
		formatted = trpcgo.DefaultErrorEnvelope(err, path, h.router.IsDev())
	}
	data, marshalErr := json.Marshal(formatted)
	if marshalErr != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if ctx != nil {
		trpcgo.ApplyResponseMetadata(ctx, w)
	}
	w.WriteHeader(trpcgo.HTTPStatusFromCode(err.Code))
	_, _ = w.Write(data)
}

// writeSSENamedEvent writes an SSE event with an explicit event type.
func writeSSENamedEvent(w http.ResponseWriter, event string, data []byte) {
	_, _ = fmt.Fprintf(w, "event: %s\n", event)
	if len(data) > 0 {
		_, _ = fmt.Fprintf(w, "data: %s\n", data)
	} else {
		_, _ = fmt.Fprint(w, "data: \n")
	}
	_, _ = fmt.Fprint(w, "\n")
}

// writeSSEData writes a data-only SSE message (default "message" event type).
func writeSSEData(w http.ResponseWriter, data []byte, id string, retry int) {
	_, _ = fmt.Fprintf(w, "data: %s\n", data)
	if id != "" {
		// The ID was validated in StreamConsumer.Recv; do not rewrite it here.
		_, _ = fmt.Fprintf(w, "id: %s\n", id)
	}
	if retry > 0 {
		_, _ = fmt.Fprintf(w, "retry: %d\n", retry)
	}
	_, _ = fmt.Fprint(w, "\n")
}

// mergeContexts returns a context that carries values from valuesCtx but
// cancels when either cancelCtx or valuesCtx is done.
func mergeContexts(cancelCtx, valuesCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(valuesCtx)
	stop := context.AfterFunc(cancelCtx, func() {
		cancel(cancelCtx.Err())
	})
	return ctx, func() {
		stop()
		cancel(nil)
	}
}
