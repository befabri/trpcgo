---
title: CLI
description: Reference for the trpcgo generate command.
---

```bash
go tool trpcgo generate [flags] [packages]
```

If no package patterns are supplied, the CLI analyzes `.`. Use `./...` to include subpackages. Put flags before package patterns; flags after the first pattern are treated as package arguments.

These examples assume the CLI is registered as a Go tool. See [Installation](/install/) for setup.

## Flags

| Flag | Description |
| --- | --- |
| `-o`, `-output` | Write generated TypeScript router types to a file. Defaults to stdout. |
| `-dir` | Working directory for Go package resolution. Defaults to `.`. |
| `-w`, `-watch` | Follow the source and regenerate when it changes. |
| `-zod` | Write generated Zod schemas to a file. |
| `-zod-mini` | Generate schemas using `zod/mini` functional syntax. |
| `-zod-config` | Read custom validation rules from a JSON file. See [Custom Validation Rules](/zod-schemas/#custom-validation-rules). |
| `-zod-allow-unknown-fields` | Generate objects that accept unknown keys, matching `WithStrictInput(false)`. |
| `-enums` | Write runtime enum value objects to a file. |
| `-export-types` | Also generate every exported type the matched packages declare. See [Exported Types](/code-generation/#exported-types). |

## Examples

Generate TypeScript router types:

```bash
go tool trpcgo generate -o web/gen/trpc.ts ./...
```

Generate TypeScript router types and Zod schemas:

```bash
go tool trpcgo generate -o web/gen/trpc.ts --zod web/gen/zod.ts ./...
```

Generate runtime enum value objects:

```bash
go tool trpcgo generate -o web/gen/trpc.ts --enums web/gen/enums.ts ./...
```

Generate the types and Zod schemas of a package that declares no procedures:

```bash
go tool trpcgo generate -o web/gen/events.ts --zod web/gen/events.zod.ts --export-types ./events
```

Analyze a `server` directory from the repository root, with output in `web/gen`:

```bash
go tool trpcgo generate -dir ./server -o web/gen/trpc.ts --zod web/gen/zod.ts ./...
```

Watch during development:

```bash
go tool trpcgo generate -o web/gen/trpc.ts --zod web/gen/zod.ts -w ./...
```

## Detection Rules

The static analyzer detects calls to trpcgo registration functions:

- `Query`, `VoidQuery`, `Mutation`, `VoidMutation`, `Subscribe`, `VoidSubscribe`.
- `SubscribeWithFinal`, `VoidSubscribeWithFinal`.
- All `Must*` variants.

Procedure paths must be constant strings: a literal, a named constant of any package, or a concatenation of constants. Generation stops with an error that lists every registration it cannot generate:

- The path is not constant, such as a variable, a loop value or the parameter of a helper function.
- The path is not valid UTF-8.
- The registration function is used as a value instead of being called.
- The generated type of the input or output names a type parameter of the enclosing function.
- Another registration has the same path and a different kind, input or output. Two that agree, such as those of two routers, are one procedure.
- The options may or may not hold an output parser, which changes the output type.
- The path is below another procedure, as `user.get` is below `user`. The router serves both, and a tRPC client cannot reach the lower one.
- A name in the path is `then`, as in `user.then`. A tRPC client cannot reach it either.

```go
const users = "user."
trpcgo.MustQuery(router, users+"get", getUser) // generated

path := "user.get"
trpcgo.MustQuery(router, path, getUser) // error
```

Register each procedure where its path and types are known, and share options with [`Procedure()`](/procedures/#base-procedures) instead of a helper that registers.

The patterns name packages, not a router. If a program has two routers, register the procedures of each in packages of its own and generate one client at a time. In one package, each client would get the procedures of both.

The analyzer follows [options](/procedures/#procedure-options) through variables, parameters, struct fields, slices, and the results of functions. If an option may have several values, all of them have to lead to the same output type. A struct field may always be nil, so a parser in one is an error. The analyzer cannot follow the values of a map, a call through an interface or a function value, a slice whose elements are assigned, or several results that are passed on at once, as in `With(options())`. A registration with such an option is an error if an output parser that is written elsewhere could change its output type. The error names the option. It knows the matched packages and those they import. If another package passes options or type arguments to them, match it too.

Two slices may share an array after `append`, and then one writes over what the other has added. That is an error if an output parser is among it. `append(slices.Clip(options), more)` copies the array, and the error says where to write that.

Write the parser on the registration, or `trpcgo.WithOutputParser(nil)` as the last option if the procedure has none:

```go
trpcgo.MustQuery(router, "user.get", getUser, bases["user"]) // error

trpcgo.MustQuery(router, "user.get", getUser, bases["user"], trpcgo.OutputParser(toPublicUser)) // generated
```

No option can follow `options...`. Pass those to `Procedure`:

```go
trpcgo.MustQuery(router, "user.get", getUser, trpcgo.Procedure(options...).WithOutputParser(nil))
```

To leave a procedure out of the generated client, put `//trpcgo:skip` on the line directly above the call or at the end of it:

```go
//trpcgo:skip
trpcgo.MustQuery(router, debugPath, getDebugInfo)
```

A comment on a line of its own belongs to the registration that starts on the next line. Write other comments above it. Otherwise it belongs to the innermost registration on its line or around it, but not to one whose handler body it is in. A comment that belongs to none or to several is an error, and so is one that is spelled differently, such as `// trpcgo:skip`.

The analyzer does not read test files or files that build constraints leave out. Set `GOFLAGS=-tags=name` to include the files of a build tag.

The matched packages must compile, and so must the packages they import from your modules: the main module, the other modules of its workspace, and those that `go.mod` replaces with a directory. A package of any other module must compile only if the client needs one of its types.

An imported package may lack the files that its `go:embed` directives name, such as a frontend that is not built yet.

A warning names each package that the patterns do not match and that registers a path missing from the client, or one that cannot be read, if a matched package imports it, directly or not. Add its import path to the patterns to generate its procedures, with packages in place of any `.go` files. That fails if the warning says so, or if the package registers a path that conflicts with another. A package that no matched package imports is not loaded, so nothing is said about it.

## Output Paths

Output paths are relative to the directory where you run the command. `-dir` changes package resolution; it does not change where output files are written.

Create parent directories before generating files:

```bash
mkdir -p web/gen
go tool trpcgo generate -o web/gen/trpc.ts --zod web/gen/zod.ts --enums web/gen/enums.ts ./...
```

The CLI replaces the output files once all of them have been generated, also those whose content stays the same, so a `make` rule sees them as new. If one cannot be written, none of them changes. Source analysis errors leave existing files intact. So does a run whose patterns match no registration, as they may be wrong. Delete the file to generate a client without procedures. The dev watcher creates missing parent directories automatically.

## Watch Mode

Watch mode runs generation once, then follows the packages that the patterns match, the packages those import from your modules, and new directories below a `/...` pattern. It does not look for new packages in directories named `vendor`, `node_modules`, `testdata`, `dist`, `build`, or `coverage`, or in those whose name starts with `.` or `_`.

Changes to `.go` files, to `go.mod`, `go.sum`, `go.work`, and `vendor/modules.txt`, and to the `--zod-config` file trigger regeneration.

Watch mode and the dev watcher leave an output file alone whose content stays the same, so your bundler does not reload it.

The initial generation must succeed before watching starts. Later generation errors are logged, and the watcher continues running so it can retry after the next edit.
