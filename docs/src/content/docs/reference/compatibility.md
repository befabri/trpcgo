---
title: Compatibility
description: Supported Go, tRPC client, HTTP, Zod, and CORS expectations.
---

## Go

trpcgo requires Go 1.26.12 or newer. Go 1.27 is supported with and without `GOEXPERIMENT=nojsonv2`.

The module's `go.mod` sets this minimum. Earlier Go 1.26 releases have `net/http` vulnerabilities that a client can reach, including HTTP/2 crashes and memory exhaustion. Build production servers with the latest patch release of your Go version.

Generate with the Go toolchain that builds your server, and regenerate after changing it. Generated schemas follow its Unicode tables and its `encoding/json` decoder, which Go 1.27 changed. See [Go Versions](/reference/zod-validation/#go-versions).

## tRPC Client

Generated router types target tRPC v11 client packages.

The generated `AppRouter` type imports from `@trpc/server`, which should be installed in the frontend package alongside `@trpc/client`. Keep both packages on the same v11 version. The server package supplies TypeScript types; your server still runs in Go.

### Subscription Limitations

Use `httpSubscriptionLink` for typed SSE subscriptions. Its callbacks handle events as follows:

| Feature | Behavior |
| --- | --- |
| Tracked events | `onData` receives `{ id: string; data: T }` for `TrackedEvent[T]` items. IDs must be nonempty and contain no CR, LF, or NUL characters. |
| Streamed errors | Non-retryable errors reach `onError`. Retryable errors appear in `state.error` in `onConnectionStateChange` while the link reconnects. |
| Final values | `return` calls `onComplete`. Its payload is not passed to `onData`; use a raw `EventSource` or send the result as a normal stream item. |
| Duration limit | The server sends `return` and closes the connection. Start a new subscription to continue listening. |

See [Subscriptions](/subscriptions/) for tracked events, reconnect input, and final values, and [Errors](/errors/#streaming-errors) for retryable error codes.

If your generated subscription types describe `TrackedEvent[T]` as `T`, regenerate them and update callbacks to read the payload from `event.data`. Raw `EventSource` handlers for `serialized-error` should read `JSON.parse(event.data)` directly; the default SSE error has no outer `error` property. Custom formatter handling is described in [Streaming Errors](/errors/#streaming-errors).

## Generated Types

Generated files keep generic declarations such as `Page<T>`.

Generated files compile with or without `strict`, `noUnusedLocals`, and `noUnusedParameters`, so projects that enable them, such as Vite templates, need no exceptions for generated code. A Zod module declares only the helpers, checks, and types its schemas use. Zod itself recommends `strict`.

`router.GenerateTS` and `router.GenerateZod` were removed in v0.16.0. [Add the command](/install/) to your module and run [`go tool trpcgo generate`](/reference/cli/) instead, and use the [dev watcher](/code-generation/#dev-watcher) during development. Both read the source, so an instance such as `Page[User]` is `Page<User>` in `trpc.ts` and no longer a name like `Page_1f0c…`. Its schema keeps such a name. The command reads packages, not a router: if a program has two, register the procedures of each in packages of its own. Nor does it see the router's options: pass `--zod-mini`, `--zod-config`, and `--zod-allow-unknown-fields` where you set `WithZodMini`, `WithZodValidation`, and `WithStrictInput(false)`. It also fails on a path built at run time, such as one from a loop or a helper: see [Detection Rules](/reference/cli/#detection-rules). Use `RouterInputs` and `RouterOutputs` to refer to procedure types without importing the generated interfaces directly.

## Zod

Generated schemas need Zod 4.6.6 or newer. Releases before 4.5 count string lengths in `min`, `max`, and `len` checks differently from the server, and releases before 4.6.6 can run out of memory validating a large array ([GHSA-mrhx-c7xc-m3w5](https://github.com/advisories/GHSA-mrhx-c7xc-m3w5)). Generated modules fail to type-check against a Zod older than 4.6.

```bash
npm install zod@^4.6.6
```

Use `--zod-mini` or `WithZodMini(true)` to generate `zod/mini` functional syntax instead of standard chained syntax.

See [Zod Validation](/reference/zod-validation/) for how generated schemas match validator and `encoding/json` in edge cases.

## Validator

Generated schemas match go-playground/validator v10.30.6 or newer. An older validator accepts values the schemas reject, such as a ULID that starts above `7`.

```bash
go get github.com/go-playground/validator/v10@latest
```

## HTTP

The runtime is plain `net/http`. No web framework is required.

You can mount `trpc.NewHandler(router, basePath)` behind any router or middleware stack that can serve an `http.Handler`.

## CORS

trpcgo includes optional CORS handling through `trpc.WithCORS`. You can also handle CORS in your web framework, HTTP middleware, reverse proxy, or edge layer.

## Serialization

trpcgo uses JSON over the tRPC HTTP protocol.

Notable mappings:

- `time.Time` is represented as an RFC 3339 string in TypeScript.
- `[]byte` is represented as a base64 string.
- `json.RawMessage`, `any`, and `interface{}` become `unknown`.
- `int64` and `uint64` generate number-based Zod schemas because JSON sends numbers, not JavaScript `bigint` values.

JavaScript numbers cannot represent every 64-bit integer exactly. Send large identifiers as strings when they can exceed `Number.MAX_SAFE_INTEGER` (`9,007,199,254,740,991`). A TypeScript type override alone does not change Go's JSON encoding.

Generated optional fields do not automatically accept JSON `null`. See [Struct Tags](/struct-tags/) for pointer fields, `omitempty`, and required fields.

## Example App

`examples/start-trpc/` contains a complete Go server and TanStack Start frontend showing:

- Queries, mutations, void procedures, and SSE subscriptions.
- Generated `AppRouter`, `RouterInputs`, and `RouterOutputs`.
- Generated Zod schemas used for form validation.
- Middleware, metadata, custom error formatting, and server-side `Call`.
