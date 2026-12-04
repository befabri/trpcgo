package trpcgo

import (
	"context"
	"fmt"
	"reflect"
	"slices"
)

// ProcedureType distinguishes queries, mutations, and subscriptions.
type ProcedureType string

const (
	ProcedureQuery        ProcedureType = "query"
	ProcedureMutation     ProcedureType = "mutation"
	ProcedureSubscription ProcedureType = "subscription"
)

// HandlerFunc is the procedure handler signature. The input parameter is
// the already-decoded struct (or nil for void procedures). Middleware receives
// the same decoded input — no json.RawMessage at any layer.
type HandlerFunc func(ctx context.Context, input any) (any, error)

// procedure is an internal registration entry.
type procedure struct {
	typ             ProcedureType
	handler         HandlerFunc
	guards          []Guard
	middleware      []Middleware
	meta            any
	inputType       reflect.Type
	reservedKeys    []string // protocol keys strict input drops, see reservedInputKeys
	keyPlan         *keyPlan
	outputType      reflect.Type
	outputValidator func(any) error
	outputParser    func(any) (any, error)
	// chain is the handler in its middleware, kept from one snapshot of the
	// router to the next. The router's lock guards the field.
	chain *middlewareChain
}

// ProcedureOption configures a single procedure registration.
// Implement this interface via [Use], [WithMeta], or [Procedure].
type ProcedureOption interface {
	applyProcedureOption(*procedureConfig)
}

// procedureOptionFunc is the internal adapter that lets a plain function
// satisfy ProcedureOption without exposing procedureConfig publicly.
type procedureOptionFunc func(*procedureConfig)

func (f procedureOptionFunc) applyProcedureOption(c *procedureConfig) { f(c) }

type procedureConfig struct {
	guards           []Guard
	middleware       []Middleware
	meta             any
	outputValidator  func(any) error
	outputParser     func(any) (any, error)
	parsedOutputType reflect.Type // non-nil when OutputParser[O,P] provides a concrete P
}

func collectProcedureConfig(opts []ProcedureOption) procedureConfig {
	var cfg procedureConfig
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		opt.applyProcedureOption(&cfg)
	}
	return cfg
}

// Use adds per-procedure middleware. It can be passed directly to any
// registration function or to [Procedure] when building a base procedure.
func Use(mw ...Middleware) ProcedureOption {
	return procedureOptionFunc(func(c *procedureConfig) {
		c.middleware = append(c.middleware, mw...)
	})
}

// UseGuard adds per-procedure guards, which run after the global ones and
// before the input is decoded. It can be passed directly to any registration
// function or to [Procedure] when building a base procedure. Registration
// fails if a guard is nil.
func UseGuard(guards ...Guard) ProcedureOption {
	return procedureOptionFunc(func(c *procedureConfig) {
		c.guards = append(c.guards, guards...)
	})
}

// WithMeta attaches metadata to a procedure, accessible in middleware
// via [GetProcedureMeta].
func WithMeta(meta any) ProcedureOption {
	return procedureOptionFunc(func(c *procedureConfig) {
		c.meta = meta
	})
}

// WithOutputValidator sets a per-procedure output validator. The validator is
// called with the handler's return value after a successful handler call. It may
// reject invalid outputs but cannot transform them. If the validator returns an
// error, the client receives an INTERNAL_SERVER_ERROR. For subscriptions, the
// validator runs on each emitted item before any output parser.
//
// Use [OutputValidator] for a typed alternative.
func WithOutputValidator(fn func(any) error) ProcedureOption {
	return procedureOptionFunc(func(c *procedureConfig) {
		c.outputValidator = fn
	})
}

// OutputValidator creates a typed per-procedure output validator. The function
// receives the exact output type O and returns an error if the output is
// invalid. It cannot transform the value and does not affect generated output
// types. If the validator returns an error the client receives an
// INTERNAL_SERVER_ERROR.
//
// For subscriptions where O = [TrackedEvent][T], the validator receives the
// full TrackedEvent before unwrapping, so the validator type should also be
// [TrackedEvent][T]. The type assertion is checked at runtime:
// if the output value cannot be asserted to O the validator returns
// INTERNAL_SERVER_ERROR rather than panicking.
func OutputValidator[O any](fn func(O) error) ProcedureOption {
	oType := reflect.TypeFor[O]()
	return procedureOptionFunc(func(c *procedureConfig) {
		c.outputValidator = func(v any) error {
			typed, err := coerceOutputValue[O](v, oType)
			if err != nil {
				return err
			}
			return fn(typed)
		}
	})
}

// WithOutputParser sets a per-procedure output parser. The parser is called with
// the handler's return value after a successful handler call. It can validate,
// transform, or sanitize the output — the value it returns is what gets sent to
// the client. If the parser returns an error, the client receives an
// INTERNAL_SERVER_ERROR. For subscriptions, the parser runs on each emitted item.
//
// Use [OutputParser] for a typed alternative. Because the
// parser takes and returns any, generated types fall back to unknown unless a
// typed [OutputParser] override is also present.
func WithOutputParser(fn func(any) (any, error)) ProcedureOption {
	return procedureOptionFunc(func(c *procedureConfig) {
		c.parsedOutputType = nil
		c.outputParser = fn
	})
}

// OutputParser creates a typed per-procedure output parser. The function receives
// the exact output type O and returns a value of type P to send to the client.
// It can validate (O == P, return unchanged), transform (return a reshaped value),
// or sanitize (strip fields). If the parser returns an error the client receives an
// INTERNAL_SERVER_ERROR.
//
// Codegen is aware of the [O, P] type pair: both [Router.GenerateTS] (reflection)
// and [trpcgo generate] (static analysis) emit P as the TypeScript output type,
// keeping the generated contract in sync with what the client actually receives.
// [WithOutputParser] (untyped) degrades codegen to unknown because the exact
// post-parse shape is not statically knowable — use this typed form when the
// output type changes.
//
// For subscriptions where O = [TrackedEvent][T], the parser receives the full
// TrackedEvent so it can inspect the ID and payload together. If the returned
// value also implements [TrackedEvent] its ID is propagated to the SSE stream;
// otherwise the item is sent without an ID.
//
// The type assertion is checked at runtime: if the output value cannot be asserted
// to O the parser returns INTERNAL_SERVER_ERROR rather than panicking.
func OutputParser[O, P any](fn func(O) (P, error)) ProcedureOption {
	oType := reflect.TypeFor[O]()
	return procedureOptionFunc(func(c *procedureConfig) {
		c.parsedOutputType = reflect.TypeFor[P]()
		c.outputParser = func(v any) (any, error) {
			typed, err := coerceOutputValue[O](v, oType)
			if err != nil {
				return nil, err
			}
			return fn(typed)
		}
	})
}

func coerceOutputValue[O any](v any, oType reflect.Type) (O, error) {
	var zero O
	if v == nil {
		if oType != nil && isNilAssignable(oType) {
			return zero, nil
		}
		return zero, fmt.Errorf("output type mismatch: expected %T, got %T", *new(O), v)
	}
	typed, ok := v.(O)
	if !ok {
		return zero, fmt.Errorf("output type mismatch: expected %T, got %T", *new(O), v)
	}
	return typed, nil
}

func isNilAssignable(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return true
	default:
		return false
	}
}

// ProcedureBuilder is a reusable base procedure that accumulates guards,
// middleware, and metadata. It is immutable: every chain method returns a
// new instance.
// A *ProcedureBuilder satisfies [ProcedureOption] and can be passed directly
// to any registration function.
//
// Usage:
//
//	authedProcedure := trpcgo.Procedure().UseGuard(requireUser)
//	adminProcedure  := authedProcedure.UseGuard(requireAdmin).WithMeta(roleMeta{})
//
//	trpcgo.MustQuery(router, "user.list", listUsers, authedProcedure)
//	trpcgo.MustMutation(router, "admin.ban", banUser, adminProcedure)
type ProcedureBuilder struct {
	opts []ProcedureOption
}

// Procedure creates a new [ProcedureBuilder], optionally pre-seeded with
// existing options or other builders.
func Procedure(base ...ProcedureOption) *ProcedureBuilder {
	return &ProcedureBuilder{opts: slices.Clone(base)}
}

// Use returns a new [ProcedureBuilder] with the given middleware appended.
// The receiver is not modified.
func (b *ProcedureBuilder) Use(mw ...Middleware) *ProcedureBuilder {
	next := append(slices.Clone(b.opts), Use(mw...))
	return &ProcedureBuilder{opts: next}
}

// UseGuard returns a new [ProcedureBuilder] with the given guards appended.
// The receiver is not modified.
func (b *ProcedureBuilder) UseGuard(guards ...Guard) *ProcedureBuilder {
	next := append(slices.Clone(b.opts), UseGuard(guards...))
	return &ProcedureBuilder{opts: next}
}

// WithMeta returns a new [ProcedureBuilder] with the metadata set.
// The receiver is not modified.
func (b *ProcedureBuilder) WithMeta(meta any) *ProcedureBuilder {
	next := append(slices.Clone(b.opts), WithMeta(meta))
	return &ProcedureBuilder{opts: next}
}

// With returns a new [ProcedureBuilder] with the given options appended.
// Unlike [Use] (middleware-only), With accepts any [ProcedureOption], including
// [OutputValidator] and [OutputParser]. The receiver is not modified.
//
// [trpcgo generate] can discover [OutputParser] calls passed directly to With.
// [WithOutputParser] (untyped) degrades codegen to unknown — use a typed
// [OutputParser] when the output type changes.
func (b *ProcedureBuilder) With(opts ...ProcedureOption) *ProcedureBuilder {
	return &ProcedureBuilder{opts: slices.Concat(b.opts, opts)}
}

// WithOutputValidator returns a new [ProcedureBuilder] with an untyped output
// validator set. The receiver is not modified.
func (b *ProcedureBuilder) WithOutputValidator(fn func(any) error) *ProcedureBuilder {
	next := append(slices.Clone(b.opts), WithOutputValidator(fn))
	return &ProcedureBuilder{opts: next}
}

// WithOutputParser returns a new [ProcedureBuilder] with an untyped output
// parser set. The receiver is not modified. Generated output types fall back to
// unknown unless a typed [OutputParser] is also present.
func (b *ProcedureBuilder) WithOutputParser(fn func(any) (any, error)) *ProcedureBuilder {
	next := append(slices.Clone(b.opts), WithOutputParser(fn))
	return &ProcedureBuilder{opts: next}
}

// applyProcedureOption applies the builder's accumulated options so that
// *ProcedureBuilder satisfies [ProcedureOption].
func (b *ProcedureBuilder) applyProcedureOption(c *procedureConfig) {
	if b == nil {
		return
	}
	for _, opt := range b.opts {
		if opt == nil {
			continue
		}
		opt.applyProcedureOption(c)
	}
}

func makeHandler[I any, O any](fn func(ctx context.Context, input I) (O, error)) HandlerFunc {
	return func(ctx context.Context, input any) (any, error) {
		return fn(ctx, typedInput[I](input))
	}
}

// typedInput converts decoded input to I. JSON null decodes into an interface
// as nil, on which input.(I) would panic.
func typedInput[I any](input any) I {
	if input == nil {
		var zero I
		return zero
	}
	return input.(I)
}

func makeVoidHandler[O any](fn func(ctx context.Context) (O, error)) HandlerFunc {
	return func(ctx context.Context, _ any) (any, error) {
		return fn(ctx)
	}
}
