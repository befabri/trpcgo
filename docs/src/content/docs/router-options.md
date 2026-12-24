---
title: Router & Options
description: Configure the trpcgo runtime, serve procedures over HTTP, and merge routers.
---

`Router` owns procedure registrations and runtime configuration.

```go
router := trpcgo.NewRouter(
    trpcgo.WithBatching(true),
    trpcgo.WithStrictInput(true),
    trpcgo.WithValidator(trpcgo.StructValidator(validate.Struct)),
)
defer router.Close()
```

## Serve A Router

Use the `trpc` package to serve a router over the tRPC HTTP protocol:

```go
mux := http.NewServeMux()
mux.Handle("/trpc/", trpc.NewHandler(router, "/trpc"))
```

The base path is stripped before procedure lookup. With base path `/trpc`, `/trpc/user.get` maps to procedure `user.get`.

:::caution
`trpc.NewHandler` seals the router. Register procedures, merge routers, and add global guards and middleware before you create the handler; afterwards they fail.
:::

## Request Options

| Option | Default | Behavior |
| --- | --- | --- |
| `WithBatching(bool)` | `true` | Enables tRPC batch requests with `?batch=1`. |
| `WithMethodOverride(bool)` | `false` | Allows queries to be called with `POST`. |
| `WithMaxBodySize(n)` | `1 MiB` | Limits POST bodies and GET `input` query values. `-1` disables the limit. |
| `WithMaxBatchSize(n)` | `10` | Limits procedures in one batch. `-1` disables the limit. |
| `WithStrictInput(bool)` | `true` | Rejects unknown JSON object fields, ambiguous keys, and trailing JSON tokens. |

Strict input uses Go's `json.Decoder.DisallowUnknownFields` and is enabled by default. Unknown object fields and values that do not match the Go input type return `BAD_REQUEST`; malformed JSON and trailing JSON tokens return `PARSE_ERROR`. Ambiguous keys and input that is not valid UTF-8 also return `BAD_REQUEST`, with a message such as `duplicate key "role" in input`. See [Reject Ambiguous Keys](/security-production/#reject-ambiguous-keys).

Set `WithStrictInput(false)` for Go's normal `json.Unmarshal` behavior: unknown object fields are ignored, field names match in any case, number map keys take any spelling Go parses, invalid UTF-8 becomes replacement characters, and the last of several keys for one field or map entry wins. The first copy of a repeated query parameter is used. Malformed JSON and trailing tokens are still rejected.

Keys that tRPC clients add on their own are not rejected. Infinite queries send `direction` to a query whose input declares `cursor`, and a reconnecting subscription sends `lastEventId`. When the input struct does not declare them, strict input drops them before decoding. To receive one, declare a field with that exact JSON key, such as `json:"lastEventId"`; registration fails when a field matches one only by case. An input type with its own `UnmarshalJSON` receives both keys as the client sent them, so that method has to accept them. See [Infinite Queries](/frontend-setup/#infinite-queries) and [Reconnect Input](/subscriptions/#reconnect-input).

For `WithMaxBodySize` and `WithMaxBatchSize`, `0` leaves the current setting unchanged. Use `-1` to remove a limit.

## Handler Options

`trpc.NewHandler` accepts options for HTTP-layer behavior:

```go
handler := trpc.NewHandler(router, "/trpc",
    trpc.WithCORS(trpc.CORSConfig{
        AllowedOrigins:   []string{"https://app.example.com"},
        AllowCredentials: true,
    }),
    trpc.WithTrustedOrigins("https://app.example.com"),
)
```

| Option | Default | Behavior |
| --- | --- | --- |
| `trpc.WithContentTypeEnforcement(bool)` | `true` | Requires `Content-Type: application/json` for `POST` requests with bodies. |
| `trpc.WithCSRFProtection(bool)` | `true` | Rejects cross-origin `POST` requests unless the `Origin` or `Referer` is same-origin or trusted. |
| `trpc.WithCSRFRequireOrigin(bool)` | `false` | Rejects all `POST` requests that lack both `Origin` and `Referer`. Cookie-bearing POSTs are rejected without those headers even when this is false. |
| `trpc.WithSubscriptionOriginCheck(bool)` | `false` | Rejects browser subscription requests whose `Origin` or `Referer` is not same-origin, trusted, public, or CORS-allowed. Cookie-bearing subscriptions without either header are rejected. |
| `trpc.WithPublicOrigin(origin)` / `trpc.WithPublicOrigins(origins...)` | none | Treats exact public API origins as same-origin for deployments behind TLS-terminating proxies. |
| `trpc.WithTrustedOrigins(origins...)` | none | Adds exact scheme+host origins that may send cross-origin `POST` requests. |
| `trpc.WithCORS(config)` | disabled | Handles CORS preflights and response headers for configured origins. CORS origins do not grant CSRF trust. |

Handler options are separate from router options because they depend on HTTP deployment details. `WithCORS` accepts exact origins such as `https://app.example.com`; wildcard CORS (`*`) can emit `Access-Control-Allow-Origin: *` when credentials are disabled, but it is not trusted by the CSRF check. For cross-origin browser mutations, configure both CORS read access with `WithCORS` and POST trust with `WithTrustedOrigins`.

`WithSubscriptionOriginCheck(true)` checks subscription origins before their handlers run, accepting same-origin requests and origins from `WithTrustedOrigins`, `WithPublicOrigin`, or `WithCORS`. POST subscriptions go through the normal CSRF check first.

`CORSConfig.AllowedHeaders` replaces the default allow-list. The default is `Authorization`, `Content-Type`, `Last-Event-Id`, and `trpc-accept`; include those headers when you add custom headers and still need auth, tRPC JSONL, or subscription resume support. `trpc.RequestHeaders()` returns that default list and `trpc.Methods()` the default `AllowedMethods`, for CORS layers configured outside the handler.

Configured origins must be exact `http` or `https` scheme+host values with no path, query, fragment, or user info. Header values such as `Referer` may include a path; trpcgo extracts their origin before comparison.

## Validation Option

`WithValidator` runs after JSON decoding and before middleware. It receives every typed input, including primitives, slices, maps, and nil pointers; procedures without an input skip it.

```go
validate := validator.New()

router := trpcgo.NewRouter(
    trpcgo.WithValidator(trpcgo.StructValidator(validate.Struct)),
)
```

`validate.Struct` returns an error for anything but a struct, so wrap it with `StructValidator`. The wrapper finds every struct in the input, through pointers, slices, arrays, and map values, and validates each one. Errors from several elements are joined, each prefixed with its path, such as `[2]`. Validation stops at the hundredth failing element.

`StructValidator` skips primitive values, `time.Time` values, and nil pointers inside collections. A nil pointer at the root, from a JSON `null` or a missing input, still reaches `validate.Struct`, which rejects it.

Pass your own callback when a scalar or collection input needs rules of its own, for example through `validate.Var`.

`validate` tags do not trigger server-side validation unless you configure this option. A validation failure returns `BAD_REQUEST` with the message `input validation failed`.

## Context And Error Options

| Option | Behavior |
| --- | --- |
| `WithContextCreator(fn)` | Derives the request context from `r.Context()` and `*http.Request`. |
| `WithOnError(fn)` | Receives procedure errors for server-side logging before response formatting. |
| `WithErrorFormatter(fn)` | Changes the serialized error shape sent to clients. |
| `WithDev(bool)` | Adds stack traces to error responses and enables dev generation behavior. |

Example context creator:

```go
router := trpcgo.NewRouter(
    trpcgo.WithContextCreator(func(ctx context.Context, r *http.Request) context.Context {
        if reqID := r.Header.Get("X-Request-ID"); reqID != "" {
            ctx = context.WithValue(ctx, requestIDKey, reqID)
        }
        return ctx
    }),
)
```

The returned context still cancels when the original request context cancels.

## SSE Options

| Option | Default | Behavior |
| --- | --- | --- |
| `WithSSEPingInterval(d)` | `10s` | Sends keep-alive `ping` events. |
| `WithSSEMaxDuration(d)` | `30m` | Closes streams with a `return` event after the duration, counted from when guards admit the subscription. `-1` means unlimited. |
| `WithSSEReconnectAfterInactivity(d)` | disabled | Sends `reconnectAfterInactivityMs` in the `connected` event. |
| `WithSSEMaxConnections(n)` | unlimited | Rejects extra streams with `TOO_MANY_REQUESTS` once guards admit them, before their resolvers run. |

Use a positive ping interval; `0` uses the default of 10 seconds. For `WithSSEMaxDuration` and `WithSSEMaxConnections`, `0` leaves the current setting unchanged and `-1` removes the limit.

A stream's writes fail one ping interval after its maximum duration, so a client that stops reading cannot keep it open. The stream sets this write deadline itself, which `http.Server.WriteTimeout` does not cut short; with an unlimited duration, `WriteTimeout` applies. Middleware that wraps the `http.ResponseWriter` must implement `Unwrap() http.ResponseWriter`, as chi's and httpsnoop's wrappers do, for the stream to set its deadline. Without it, the handler reports the problem once through `WithOnError`, or the standard logger. Over HTTP/2, also set `http.Server.HTTP2.WriteByteTimeout`; see [Set Server Timeouts](/security-production/#set-server-timeouts).

## Generation Options

| Option | Behavior |
| --- | --- |
| `WithTypeOutput(path)` | Writes generated TypeScript in dev mode. |
| `WithZodOutput(path)` | Writes generated Zod schemas in dev mode. |
| `WithZodMini(bool)` | Uses `zod/mini` functional syntax. |
| `WithZodValidation(config)` | Adds [custom validation rules](/zod-schemas/#custom-validation-rules) to generated schemas. |
| `WithEnumsOutput(path)` | Writes runtime enum value objects in dev mode. |
| `WithWatchPackages(patterns...)` | Names the packages that the dev watcher reads, such as `./cmd/api` or `./internal/...`. Defaults to `.`. |
| `WithExportTypes(bool)` | Makes the dev watcher also generate the [exported types](/code-generation/#exported-types) of the watched packages, as `--export-types` does. |

Dev generation starts when `trpc.NewHandler` is constructed and `WithDev(true)` plus `WithTypeOutput(...)` are set. Zod and enum output also require `WithTypeOutput(...)`. Call `router.Close()` during shutdown to stop the watcher.

## Router Merging

Use router merging to split registrations across packages.

```go
userRouter := trpcgo.NewRouter()
trpcgo.MustQuery(userRouter, "user.list", listUsers)

adminRouter := trpcgo.NewRouter()
trpcgo.MustMutation(adminRouter, "admin.ban", banUser)

apiRouter := trpcgo.NewRouter()
if err := apiRouter.Merge(userRouter, adminRouter); err != nil {
    log.Fatal(err)
}
```

`Merge` is atomic: if any duplicate path is found, no procedures are copied. It copies procedures with their guards, middleware, metadata, and output hooks. The global guards and global middleware of a source router stay on the procedures copied from it, so `adminRouter.UseGuard(requireAdmin)` still protects `admin.ban` after the merge. They run after the merging router's own and before the procedure's, so put a middleware on the source router or on the merging router, not on both, or it runs twice for the merged procedures. `Merge` seals its source routers, as a handler seals its router: finish a router before you merge it, because a procedure, guard, or middleware added to it afterwards fails. Source router options are not copied: the validator, the error formatter, and the limits are those of the router that serves the call.

`MergeRouters(...)` creates a new router with default options and no global guards or middleware of its own.
