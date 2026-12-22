---
title: Security & Production
description: Configure validation, input strictness, request limits, CORS, errors, and subscriptions for production.
---

trpcgo checks request formats and enforces configurable limits. Use guards for authentication and authorization, and validators and middleware for application rules.

## Authenticate In Guards

Check authentication and authorization in [guards](/middleware/#guards). They run before trpcgo decodes the input, so a rejected request never reaches your input types' decoders, the validator, or any middleware:

```go
authed := trpcgo.Procedure().UseGuard(requireUser)

trpcgo.MustMutation(router, "user.update", updateUser, authed)
```

Middleware runs after decoding and validation. Keep only the checks that need the input there.

## Enable Runtime Validation

The generator reads `validate` tags to produce Zod schemas. To enforce those rules on the server, install a validator and pass it to the router:

```bash
go get github.com/go-playground/validator/v10
```

```go
import "github.com/go-playground/validator/v10"

validate := validator.New()

router := trpcgo.NewRouter(
    trpcgo.WithValidator(trpcgo.StructValidator(validate.Struct)),
)
```

`StructValidator` validates every struct in the input, including slice and map elements. See [Validation Option](/router-options/#validation-option) for what it skips and when to pass your own callback.

## Reject Unknown Fields

Strict input is enabled by default. It rejects unknown JSON object fields and trailing JSON tokens for typed procedure inputs:

```go
router := trpcgo.NewRouter(
    trpcgo.WithStrictInput(true),
)
```

Strict input also applies to `RawCall`. Set `trpcgo.WithStrictInput(false)` only when you intentionally want Go's normal `json.Unmarshal` behavior, which ignores unknown fields and accepts ambiguous keys.

Keys that tRPC clients add on their own are not rejected: `direction` on an [infinite query](/frontend-setup/#infinite-queries) whose input declares `cursor`, and `lastEventId` on a [reconnecting subscription](/subscriptions/#reconnect-input). When the input struct does not declare them, they are dropped before decoding. An input type with its own `UnmarshalJSON` receives them as the client sent them, so that method has to accept them. To receive one, declare a field with that exact JSON key, such as `json:"lastEventId"`. Registration fails when a field matches one only by case, such as an untagged `LastEventID`, since strict input would reject every key the client adds.

## Reject Ambiguous Keys

Strict input also rejects keys that JSON parsers read differently, so a proxy, gateway, or auth check that inspects the body sees the same input as your handler:

- A key repeated in one object, such as `{"role":"user","role":"admin"}`. Go keeps the last value, and other parsers may keep the first.
- A key that matches a struct field only by case, such as `ROLE` for `role`. Go accepts it, and `JSON.parse` reads it as another key.
- A number map key that JavaScript would write differently, such as `"01"` or `"+1"` in a `map[int]T`. Go reads it as entry 1, and `JSON.parse` reads it as another key.
- The key `__proto__` in a map or an `any` value. To Go it is a key like any other, and in JavaScript it can replace the prototype of an object that the members are copied into. A struct field may have that name.
- Input that is not valid UTF-8. Each parser replaces the invalid bytes in its own way, so two keys to Go can be one key to another parser.

Sending `{"role":"user","ROLE":"admin"}` to `user.update` returns:

```json
{"error":{"code":-32600,"message":"key \"ROLE\" must be spelled \"role\"","data":{"code":"BAD_REQUEST","httpStatus":400,"path":"user.update"}}}
```

Map keys keep their case, so `{"a":1,"A":2}` is two entries. Values decoded by their own `UnmarshalJSON` or `UnmarshalText` method, such as `json.RawMessage`, are left to that method.

The query string gets the same treatment. Strict input rejects a query string Go cannot parse, such as one that separates pairs with `;`, and a request that repeats the `input`, `batch`, `lastEventId`, or `Last-Event-Id` query parameter or the `Last-Event-Id` header. Go reads the first copy and drops a pair it cannot parse, while a proxy may read another.

## Keep Request Limits

The default limits are:

| Limit | Default |
| --- | --- |
| Max body/query input size | `1 MiB` |
| Max batch size | `10` procedures |
| SSE max duration | `30m` |
| SSE max connections | unlimited |

Tune them explicitly for public APIs:

```go
router := trpcgo.NewRouter(
    trpcgo.WithMaxBodySize(512<<10),
    trpcgo.WithMaxBatchSize(20),
    trpcgo.WithSSEMaxConnections(1000),
    trpcgo.WithSSEMaxDuration(10*time.Minute),
)
```

Use `-1` only when you intentionally want an unlimited setting. Set `WithSSEMaxConnections` on public APIs: each open stream holds a connection and a goroutine. Both SSE limits count a subscription from when its guards admit it, so requests that fail authentication never hold a slot.

## Set Server Timeouts

Serve with an `http.Server` whose timeouts bound slow clients, rather than `http.ListenAndServe`, which sets none:

```go
server := &http.Server{
    Addr:              ":8080",
    Handler:           mux,
    ReadHeaderTimeout: 5 * time.Second,
    ReadTimeout:       30 * time.Second,
    WriteTimeout:      30 * time.Second,
    IdleTimeout:       2 * time.Minute,
    HTTP2:             &http.HTTP2Config{WriteByteTimeout: 30 * time.Second},
}
log.Fatal(server.ListenAndServe())
```

Subscriptions set their own write deadline, one ping interval after `WithSSEMaxDuration`, so `WriteTimeout` does not cut them short and a client that stops reading is disconnected by then. Middleware that wraps the `http.ResponseWriter` must implement `Unwrap() http.ResponseWriter` for this. With `WithSSEMaxDuration(-1)`, `WriteTimeout` ends every stream instead.

Set `HTTP2.WriteByteTimeout` when the server speaks HTTP/2, which Go enables with TLS. An HTTP/2 connection carries many streams, and a client that reads nothing from it blocks the write that would end each one, so only this timeout frees them and their connection slots. Without it, the handler reports the problem once through `WithOnError`, or the standard logger.

Build with the latest patch release of your Go version. `net/http` security fixes ship in patch releases, and trpcgo requires at least Go 1.26.12 for that reason.

## Keep Dev Mode Off

`WithDev(true)` adds stack traces to error responses and enables dev generation behavior. Use it locally, not in production.

```go
router := trpcgo.NewRouter(
    trpcgo.WithDev(os.Getenv("APP_ENV") == "development"),
)
```

Plain Go errors are still masked, but stack traces can reveal implementation details. See [Errors](/errors/#sanitization) for which typed error messages are sent to clients.

Development mode is off by default. Checking explicitly for `development` keeps it off when `APP_ENV` is unset.

## Sanitize Error Formatting

Custom error formatters receive request context and raw JSON input. Do not echo secrets, auth tokens, cookies, or arbitrary context values into client responses.

Start with the sanitized fields in `input.Shape` and return an `ErrorEnvelope` to keep HTTP and SSE formatting intact. [Custom Error Formatter](/errors/#custom-error-formatter) shows an example. Use `WithOnError` for detailed server-side logs.

## Configure CORS

Use `trpc.WithCORS` when browsers call the API from another origin:

```go
trpcHandler := trpc.NewHandler(router, "/trpc",
    trpc.WithCORS(trpc.CORSConfig{
        AllowedOrigins:   []string{"https://app.example.com"},
        AllowedHeaders:   []string{"Authorization", "Content-Type", "Last-Event-Id", "trpc-accept", "X-Request-ID"},
        AllowCredentials: true,
    }),
    trpc.WithTrustedOrigins("https://app.example.com"),
)
```

Only set `AllowCredentials: true` when you intentionally use cookies or other credentialed browser requests, and do not combine it with wildcard origins. `AllowedHeaders` replaces the default list, so keep `Last-Event-Id` if clients resume subscriptions and keep `trpc-accept` if clients request JSONL batch streaming.

### Use Your Own CORS Middleware

When a router-level CORS middleware already fronts the handler, leave `WithCORS` off and let that middleware allow what a tRPC client sends. `trpc.Methods()` returns the served methods and `trpc.RequestHeaders()` the request headers browsers do not safelist, so the allow-lists track trpcgo instead of being retyped:

```go
cors.Handler(cors.Options{
    AllowedOrigins:   []string{"https://app.example.com"},
    AllowedMethods:   trpc.Methods(),
    AllowedHeaders:   trpc.RequestHeaders(),
    AllowCredentials: true,
})
```

Some middleware, go-chi/cors among them, also withholds `Access-Control-Allow-Origin` from actual responses whose method is unlisted, so include every method your other routes serve as well.

## Protect Cookie-Authenticated Browsers

CORS controls which browsers can read responses. It does not by itself protect cookie-authenticated mutation requests from cross-site form or fetch attempts.

The tRPC handler enables Origin/Referer CSRF protection by default for `POST` requests. Same-origin requests are allowed, and exact origins configured with `WithTrustedOrigins` may send cross-origin POSTs. CORS origins are not trusted for CSRF unless you also pass them to `WithTrustedOrigins`.

```go
trpcHandler := trpc.NewHandler(router, "/trpc",
    trpc.WithTrustedOrigins("https://app.example.com"),
)
```

When both `Origin` and `Referer` are missing, non-cookie API clients are allowed by default. Cookie-bearing POSTs are rejected without one of those headers. Use `trpc.WithCSRFRequireOrigin(true)` when every POST to the handler should carry `Origin` or `Referer`.

If the Go server runs behind TLS termination and receives internal `http` requests, add the public API origin with `WithPublicOrigin("https://api.example.com")`. Disable the built-in check with `trpc.WithCSRFProtection(false)` only when another layer enforces it.

By default, CSRF protection covers `POST` only. Queries and subscriptions normally use `GET`, so they can reach your handler even when the browser will block JavaScript from reading the response under CORS. Keep state changes in mutations, and check authentication and authorization in every protected procedure. `SameSite=Lax` or `Strict` session cookies also help by keeping cookies out of cross-site subscription requests.

When browsers authenticate with cookies, enable `trpc.WithSubscriptionOriginCheck(true)` to check their origin before a subscription handler runs. It extends the Origin/Referer check to GET/SSE subscriptions, accepting same-origin requests and origins allowed by `WithTrustedOrigins`, `WithPublicOrigin`, or `WithCORS`. Wildcard CORS does not allow cookie-bearing cross-origin subscriptions through this check. A request with neither header is rejected only when it carries a cookie, so non-cookie API clients can still connect. POST subscriptions go through the CSRF check first.

## Treat Reconnect IDs As Untrusted

For subscriptions, `Last-Event-Id` is merged into input as `lastEventId`, and the merged input must fit within `WithMaxBodySize`. Validate it like any other client input before using it as a cursor.

```go
type StreamInput struct {
    LastEventID string `json:"lastEventId,omitempty" validate:"omitempty,max=200"`
}
```

## Register Before Serving

Register every procedure, guard, and middleware before you create the handler. `trpc.NewHandler` seals its router, so no request meets a procedure whose guards are not all in place: a registration that comes later returns an error, and `Use` and `UseGuard` panic. `Merge` seals the routers it merges in the same way, so finish a router before you merge it.

## Generate In CI

For production builds, run static generation before building the frontend:

```bash
# From your Go module directory:
go generate ./...

# From your frontend directory:
npm run build
```

Do not rely on dev watch as a production build step.
