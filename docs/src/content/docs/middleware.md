---
title: Middleware & Metadata
description: Guard and wrap procedure handlers, attach metadata, and derive request context.
---

A call runs its guards, then decodes and validates its input, then runs its middleware and handler.

## Guards

A guard admits or rejects a call before its input is decoded:

```go
type Guard func(ctx context.Context) (context.Context, error)
```

Authenticate in guards. A rejected request never reaches your input types' decoders, the validator, or any middleware, and a client sending invalid input gets `UNAUTHORIZED` instead of validation details:

```go
func requireUser(ctx context.Context) (context.Context, error) {
    user, err := sessions.Lookup(ctx)
    if err != nil {
        return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "login required")
    }
    return context.WithValue(ctx, userKey, user), nil
}

router.UseGuard(rateLimit)

trpcgo.MustMutation(router, "user.update", updateUser,
    trpcgo.UseGuard(requireUser),
)
```

The returned context carries on to later guards, middleware, and the handler; return `ctx` to keep it as it is. Global guards run first, then per-procedure guards in the order you pass them. A procedure [merged](/router-options/#router-merging) from another router keeps that router's global guards, which run after the merging router's own. Add global guards before you create the handler or merge the router into another, as with middleware; `UseGuard` panics afterwards. A guard sees the procedure through `GetProcedureMeta(ctx)` but not its input, so keep checks that need the input, such as access to the record it names, in middleware.

## Middleware

Middleware has this shape:

```go
type Middleware func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc
```

`HandlerFunc` receives the decoded Go input, or `nil` for a void procedure. Input decoding and any configured validation happen before middleware, so invalid requests never enter the middleware chain.

The router calls a middleware once for each procedure, however many handlers serve the router. A value the middleware creates before it returns the handler, such as a rate limiter, belongs to that procedure and is kept.

### Global Middleware

Global middleware applies to every procedure on a router. Add it before you create the handler or merge the router into another; `Use` panics afterwards.

```go
router.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
    return func(ctx context.Context, input any) (any, error) {
        meta, _ := trpcgo.GetProcedureMeta(ctx)
        start := time.Now()

        result, err := next(ctx, input)

        log.Printf("[%s] %s took %s", meta.Type, meta.Path, time.Since(start))
        return result, err
    }
})
```

### Per-Procedure Middleware

Use `trpcgo.Use(...)` on a single procedure or a base procedure builder.

```go
trpcgo.MustMutation(router, "user.create", createUser,
    trpcgo.Use(auditLog, requireOrgAccess),
)
```

Global middleware runs first, followed by per-procedure middleware in the order you pass it, then the handler. A procedure [merged](/router-options/#router-merging) from another router keeps that router's global middleware, which runs after the merging router's own. Code after `next(ctx, input)` runs in reverse order as each call returns. Return an error without calling `next` to stop the call before it reaches the handler.

## Server-Side Calls

Call a procedure from Go with `Call` for typed input and output, or `RawCall` for JSON input:

```go
user, err := trpcgo.Call[CreateUserInput, User](router, ctx, "user.create", input)

result, err := router.RawCall(ctx, "user.create", json.RawMessage(`{"name":"Alice"}`))
```

Both support queries and mutations; to use a subscription from Go, call its handler directly. `Call` and `RawCall` run the same guards and middleware as HTTP calls, in the router's configuration at the time of the call.

## Procedure Metadata

Attach arbitrary metadata with `WithMeta`:

```go
type RouteMeta struct {
    AuthRequired bool
    AuditAction  string
}

trpcgo.MustMutation(router, "user.create", createUser,
    trpcgo.WithMeta(RouteMeta{AuthRequired: true, AuditAction: "user.create"}),
)
```

Read metadata in guards and middleware:

```go
func requireAuth(ctx context.Context) (context.Context, error) {
    routeMeta, _ := trpcgo.GetMeta[RouteMeta](ctx)
    if routeMeta.AuthRequired && ctx.Value(userKey) == nil {
        return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "login required")
    }
    return ctx, nil
}

router.UseGuard(requireAuth)
```

`ProcedureMeta` contains:

| Field | Meaning |
| --- | --- |
| `Path` | Registered procedure path, such as `user.create`. |
| `Type` | `query`, `mutation`, or `subscription`. |
| `Meta` | The value passed to `WithMeta`. |

`GetMeta[T]` returns the zero value and `false` when metadata is missing or has a different Go type. Check the boolean when your middleware requires metadata to be present.

## Request Context

Use `WithContextCreator` to derive the context passed to guards and procedures from the incoming HTTP request.

```go
router := trpcgo.NewRouter(
    trpcgo.WithContextCreator(func(ctx context.Context, r *http.Request) context.Context {
        token := r.Header.Get("Authorization")
        if token != "" {
            ctx = context.WithValue(ctx, authTokenKey, token)
        }
        return ctx
    }),
)
```

Derive the returned context from `ctx` to keep existing request values. Cancellation follows both contexts: if either the original request context or the returned context is canceled, procedure execution sees cancellation. The context creator runs once per HTTP request, so calls in a batch share its values.

## Response Headers And Cookies

Handlers and middleware can set HTTP response metadata through the context:

```go
trpcgo.SetResponseHeader(ctx, "X-Trace-ID", traceID)
trpcgo.SetCookie(ctx, &http.Cookie{Name: "session", Value: sessionID, Path: "/"})
```

See [Response Metadata](/response-metadata/) for details and `RawCall` behavior.
