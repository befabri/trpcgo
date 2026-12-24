package trpcgo

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/befabri/trpcgo/zodconfig"
)

const defaultMaxBatchSize int = 10 //

func defaultMaxBodySize() int64 { return 1 << 20 } // 1 MB

func defaultSSEMaxDuration() time.Duration { return 30 * time.Minute } // 30 minutes

type routerOptions struct {
	allowBatching                 bool
	allowMethodOverride           bool
	isDev                         bool
	strictInput                   bool
	maxBodySize                   int64
	maxBatchSize                  int
	onError                       func(ctx context.Context, err *Error, path string)
	createContext                 func(ctx context.Context, r *http.Request) context.Context
	errorFormatter                func(ErrorFormatterInput) any
	validator                     func(any) error
	ssePingInterval               time.Duration
	sseMaxDuration                time.Duration
	sseMaxConnections             int
	sseReconnectAfterInactivityMs int
	typeOutput                    string
	zodOutput                     string
	enumsOutput                   string
	zodMini                       bool
	exportTypes                   bool
	zodValidation                 zodconfig.Config
	watchPackages                 []string
}

// ErrorFormatterInput is passed to a custom error formatter.
// It includes the default error shape so the formatter can extend or replace it.
//
// Security: Ctx carries the full request context, which may contain auth tokens
// or other sensitive values. Avoid including context values in formatted error responses.
type ErrorFormatterInput struct {
	Error *Error
	Type  ProcedureType
	Path  string
	Input json.RawMessage // raw JSON input; nil for pre-execution errors
	Ctx   context.Context
	Shape ErrorEnvelope // the default tRPC error shape
}

// Option configures a Router.
type Option func(*routerOptions)

// WithBatching enables or disables batch request support.
func WithBatching(enabled bool) Option {
	return func(o *routerOptions) {
		o.allowBatching = enabled
	}
}

// WithMethodOverride allows clients to override HTTP method (send queries as POST).
func WithMethodOverride(enabled bool) Option {
	return func(o *routerOptions) {
		o.allowMethodOverride = enabled
	}
}

// WithOnError sets a callback invoked when a procedure returns an error.
// A recovered panic arrives with a [PanicError] cause, also from RawCall and
// Call, whose other errors bypass the hook. Without a hook, panics are logged
// to the standard logger.
func WithOnError(fn func(ctx context.Context, err *Error, path string)) Option {
	return func(o *routerOptions) {
		o.onError = fn
	}
}

// WithContextCreator sets a function that creates the base context for each request.
// The ctx argument is the request's existing context (r.Context()), so values and
// cancellation propagate automatically when the returned context is derived from it.
func WithContextCreator(fn func(ctx context.Context, r *http.Request) context.Context) Option {
	return func(o *routerOptions) {
		o.createContext = fn
	}
}

// WithSSEPingInterval sets the keep-alive ping interval for SSE subscriptions.
// Default is 10 seconds, which an interval of 0 or less selects.
func WithSSEPingInterval(d time.Duration) Option {
	return func(o *routerOptions) {
		o.ssePingInterval = max(d, 0)
	}
}

// WithSSEMaxDuration sets the maximum duration of an SSE subscription,
// counted from when its guards admit it, so decoding its input and setting
// up its resolver count. When it passes, the server sends a "return" event
// and closes the connection. httpSubscriptionLink treats this as completion;
// start a new subscription to continue listening.
//
// The stream's writes fail one ping interval after the duration, so a client
// that stops reading cannot hold it open. This write deadline replaces the
// http.Server WriteTimeout for the stream, and middleware that wraps the
// ResponseWriter must implement Unwrap() http.ResponseWriter for the stream
// to set it. Over HTTP/2 the deadline ends a stream only while its connection
// can be written to, so the server also needs HTTP2.WriteByteTimeout, which
// closes a connection whose client reads nothing.
//
// Default is 30 minutes. Set to -1 for unlimited. Passing 0 keeps the default.
func WithSSEMaxDuration(d time.Duration) Option {
	return func(o *routerOptions) {
		switch {
		case d > 0:
			o.sseMaxDuration = d
		case d < 0:
			o.sseMaxDuration = 0 // internal 0 = unlimited (no timer created)
		}
		// d == 0: no-op, keep default
	}
}

// WithSSEReconnectAfterInactivity tells the client to reconnect after
// the given duration of inactivity. This is sent in the SSE connected
// event as reconnectAfterInactivityMs, matching tRPC's protocol.
// Default is 0 (disabled).
func WithSSEReconnectAfterInactivity(d time.Duration) Option {
	return func(o *routerOptions) {
		o.sseReconnectAfterInactivityMs = int(d.Milliseconds())
	}
}

// WithSSEMaxConnections sets the maximum number of concurrent SSE
// subscriptions. A subscription counts from when its guards admit it until
// its stream ends, so a request over the limit is rejected with
// TOO_MANY_REQUESTS (429) before its input is decoded or its resolver runs.
// Default is 0 (unlimited). Set to -1 to explicitly disable the limit.
// Passing 0 keeps the default.
func WithSSEMaxConnections(n int) Option {
	return func(o *routerOptions) {
		switch {
		case n > 0:
			o.sseMaxConnections = n
		case n < 0:
			o.sseMaxConnections = 0 // unlimited
		}
		// n == 0: no-op, keep default
	}
}

// WithDev enables development mode. When true, error responses include
// Go stack traces in the data.stack field, matching tRPC's isDev behavior.
// With [WithTypeOutput], creating a handler also starts a watcher that writes
// the generated files again whenever the Go source changes.
func WithDev(enabled bool) Option {
	return func(o *routerOptions) {
		o.isDev = enabled
	}
}

// WithMaxBodySize sets the maximum allowed request body size in bytes.
// Default is 1 MB. Set to -1 for no limit. Passing 0 keeps the default.
func WithMaxBodySize(n int64) Option {
	return func(o *routerOptions) {
		switch {
		case n > 0:
			o.maxBodySize = n
		case n < 0:
			o.maxBodySize = 0 // internal 0 = unlimited (readBody skips MaxBytesReader)
		}
		// n == 0: no-op, keep default
	}
}

// WithMaxBatchSize sets the maximum number of procedures allowed in a single
// batch request. Default is 10. Set to -1 for no limit. Passing 0 keeps the default.
func WithMaxBatchSize(n int) Option {
	return func(o *routerOptions) {
		switch {
		case n > 0:
			o.maxBatchSize = n
		case n < 0:
			o.maxBatchSize = 0 // internal 0 = unlimited (batch check skipped)
		}
		// n == 0: no-op, keep default
	}
}

// WithStrictInput configures strict JSON input parsing. When true, typed
// procedure inputs that contain unknown fields or trailing JSON tokens are
// rejected. Unknown fields return BAD_REQUEST; malformed JSON and trailing
// tokens return PARSE_ERROR. This uses json.Decoder's DisallowUnknownFields
// under the hood and is enabled by default.
//
// Strict input also rejects, with BAD_REQUEST, what a JSON parser in front
// of the server may read differently than Go: a key repeated in one object,
// a key that matches a struct field only by case, a number map key
// JavaScript would spell differently, input that is not valid UTF-8, and a
// query string or batch with parts Go would ignore.
//
// Keys that tRPC clients add on their own are not rejected as unknown:
// "direction", which infinite queries send to a query whose input declares
// "cursor", and "lastEventId", which a reconnecting subscription sends. When
// the input struct does not declare them, they are dropped before decoding.
// A field that would receive one of them only by case fails registration.
// An input type with its own UnmarshalJSON receives them as the client sent
// them.
func WithStrictInput(enabled bool) Option {
	return func(o *routerOptions) {
		o.strictInput = enabled
	}
}

// WithErrorFormatter sets a custom error formatter that transforms error
// responses. The function receives the default error shape and can return
// a modified or entirely different shape. This matches tRPC's errorFormatter.
//
// For SSE, an ErrorEnvelope or *ErrorEnvelope result is unwrapped to its Error
// field; any other value is sent as-is and needs numeric code, message, and
// data fields for tRPC clients.
func WithErrorFormatter(fn func(ErrorFormatterInput) any) Option {
	return func(o *routerOptions) {
		o.errorFormatter = fn
	}
}

// WithValidator sets a function that validates procedure inputs.
// The function is called once with every typed input after JSON decoding,
// including scalar, map, slice and typed nil inputs. Void procedures skip it.
//
// A validator that accepts only structs, such as validate.Struct, rejects a
// slice or scalar root. Wrap it with [StructValidator] so every struct in the
// input is validated and other roots are left alone:
//
//	router := trpcgo.NewRouter(trpcgo.WithValidator(trpcgo.StructValidator(validate.Struct)))
//
// Supply a plain callback when root scalars or collections need rules of
// their own, for example through validate.Var.
func WithValidator(fn func(any) error) Option {
	return func(o *routerOptions) {
		o.validator = fn
	}
}

// WithTypeOutput enables automatic TypeScript type generation.
// The path specifies where the TypeScript AppRouter type file is written.
// In dev mode the file watcher writes it from the Go source at startup and
// after every change. Elsewhere use the trpcgo generate command.
func WithTypeOutput(path string) Option {
	return func(o *routerOptions) {
		o.typeOutput = path
	}
}

// WithZodOutput enables automatic Zod schema generation alongside
// TypeScript types. Requires WithTypeOutput to be set. The file watcher
// regenerates both files when Go source changes are detected.
func WithZodOutput(path string) Option {
	return func(o *routerOptions) {
		o.zodOutput = path
	}
}

// WithZodMini switches Zod schema output to zod/mini functional syntax.
// Only has effect when WithZodOutput is also set.
func WithZodMini(enabled bool) Option {
	return func(o *routerOptions) {
		o.zodMini = enabled
	}
}

// WithExportTypes makes the dev watcher also generate every exported type the
// watched packages declare, each with a Zod schema, as the CLI's
// --export-types flag does. Set it when the CLI writes the watcher's files
// with that flag, and give WithWatchPackages the CLI's package patterns, so
// both write the same files.
func WithExportTypes(enabled bool) Option {
	return func(o *routerOptions) {
		o.exportTypes = enabled
	}
}

// WithZodValidation declares client counterparts for configured Go validation.
// It does not register or execute server validators. The CLI reads the same
// configuration from the JSON file given with --zod-config.
// Configuration is copied so later caller mutations cannot affect generation.
func WithZodValidation(config zodconfig.Config) Option {
	config = config.Clone()
	return func(o *routerOptions) {
		o.zodValidation = config
	}
}

// WithEnumsOutput writes runtime `as const` objects for named string enums in
// dev mode. Requires WithTypeOutput.
func WithEnumsOutput(path string) Option {
	return func(o *routerOptions) {
		o.enumsOutput = path
	}
}

// WithWatchPackages sets the Go package patterns (go list syntax, e.g.
// "./cmd/api", "./internal/...") that the dev watcher generates from. It
// follows the packages they match, what those import from modules that can be
// edited, and new directories below a /... pattern.
//
// When unset, the watcher reads the package in the working directory. This
// option is only used by the dev watcher path (WithDev + WithTypeOutput).
func WithWatchPackages(patterns ...string) Option {
	return func(o *routerOptions) {
		out := make([]string, 0, len(patterns))
		for _, p := range patterns {
			if p == "" {
				continue
			}
			out = append(out, p)
		}
		if len(out) > 0 {
			o.watchPackages = out
		}
	}
}
