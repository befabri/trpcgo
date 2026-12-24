// Package trpcgo is a Go-first tRPC framework that lets you define procedures
// in Go and automatically generates TypeScript types for @trpc/client.
//
// Write Go structs and handlers, run [trpcgo generate], and get a fully typed
// TypeScript AppRouter — no manual type definitions needed.
//
// # Quick Start
//
// Define a router with procedures:
//
//	r := trpcgo.NewRouter(trpcgo.WithDev(true), trpcgo.WithTypeOutput("gen/trpc.ts"))
//	defer r.Close()
//
//	trpcgo.Query(r, "user.get", func(ctx context.Context, input GetUserInput) (User, error) {
//		return User{ID: input.ID, Name: "Alice"}, nil
//	})
//
//	// import "github.com/befabri/trpcgo/trpc"
//	http.Handle("/trpc/", trpc.NewHandler(r, "/trpc"))
//
// # Procedures
//
// Six registration functions cover all tRPC procedure types — each returns an
// error if the path is already registered:
//
//   - [Query] and [VoidQuery] for read operations (GET)
//   - [Mutation] and [VoidMutation] for write operations (POST)
//   - [Subscribe] and [VoidSubscribe] for real-time streams (SSE)
//
// Must* variants ([MustQuery], [MustVoidQuery], [MustMutation], [MustVoidMutation],
// [MustSubscribe], [MustVoidSubscribe]) panic on duplicate registration and are
// the idiomatic choice for application bootstrap code.
//
// Use [Procedure] to create a reusable base procedure that bundles guards,
// middleware, and metadata — the Go equivalent of tRPC's composable
// procedure builder. A [Guard] runs before the input is decoded, as tRPC
// middleware declared before .input() does:
//
//	authedProcedure := trpcgo.Procedure().UseGuard(requireUser)
//	adminProcedure  := authedProcedure.UseGuard(requireAdmin).WithMeta(roleMeta{})
//
//	trpcgo.MustQuery(r, "user.list", listUsers, authedProcedure)
//	trpcgo.MustMutation(r, "admin.ban", banUser, adminProcedure)
//
// # Router Options
//
// Configure the router with functional options:
//
//   - [WithBatching] — enable/disable batch request support
//   - [WithMethodOverride] — allow POST for queries
//   - [WithMaxBodySize] — request body size limit (default 1 MB)
//   - [WithMaxBatchSize] — max procedures per batch (default 10)
//   - [WithStrictInput] — reject unknown fields and trailing JSON tokens (enabled by default)
//   - [WithValidator] — input validation (e.g. go-playground/validator)
//   - [WithDev] — development mode with stack traces and file watcher
//   - [WithErrorFormatter] — custom error response shapes
//   - [WithContextCreator] — custom context per request
//   - [WithOnError] — error callback for logging
//   - [WithSSEPingInterval], [WithSSEMaxDuration], [WithSSEMaxConnections] — SSE tuning
//   - [WithTypeOutput], [WithZodOutput], [WithZodMini], [WithExportTypes] — code generation
//   - [WithWatchPackages] — packages that the dev watcher reads (default the working directory)
//
// # Guards and Middleware
//
// A call runs its guards, then decodes and validates its input, then runs its
// middleware and handler. Authenticate in a [Guard], so a rejected request
// never reaches the input's decoder or the validator. Global guards and
// middleware apply to all procedures via [Router.UseGuard] and [Router.Use];
// per-procedure ones are set with the [UseGuard] and [Use] procedure options.
// Access procedure metadata with [GetProcedureMeta] or the typed [GetMeta].
// Compose multiple middleware with [Chain].
//
// # Error Handling
//
// Return [Error] values from handlers with JSON-RPC 2.0 error codes.
// Use [NewError], [NewErrorf], or [WrapError] to create errors.
// All 20 standard tRPC error codes are provided as constants (e.g.
// [CodeNotFound], [CodeUnauthorized], [CodeTooManyRequests]).
// Use [HTTPStatusFromCode] and [NameFromCode] for code conversions.
//
// # Merging and Lifecycle
//
// Combine procedures from multiple routers with [MergeRouters] or [Router.Merge].
// A merged procedure keeps the global guards and the global middleware of the
// router it came from.
// Set a router up before a handler serves it or another router merges it:
// both seal it, see [Router.Seal].
// Call [Router.Close] to stop the file watcher on shutdown.
//
// # Server-Side Calls
//
// Invoke procedures from Go without HTTP using [Call] (typed) or
// [Router.RawCall] (untyped). Both run the procedure's guards and full
// middleware chain.
//
// See the project README for full documentation, frontend setup guides,
// struct tag reference, and working examples:
// https://github.com/befabri/trpcgo
package trpcgo
