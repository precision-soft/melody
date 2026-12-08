# DEBUG

The [`debug`](../../debug) package provides built-in CLI debug commands for inspecting Melody runtime wiring.

## Scope

This package exposes `clicontract.Command` implementations that can be registered into a Melody CLI command context.

The commands are intended for diagnostics and local debugging (container services, events, HTTP router, middleware order, parameters, and version metadata).

## Responsibilities

- Provide ready-to-register debug commands:
    - container services (`debug:container`)
    - event listeners (`debug:events`)
    - HTTP router routes (`debug:router`)
    - HTTP middleware order (`debug:middleware`)
    - parameters (`debug:parameters`)
    - version metadata (`debug:version`)

`debug:parameters` lists parameters only, never a key: the columns are the parameter, the `environmentKey` that feeds it, its `template`, the value, `default`, `overridden` and `secret`; an overridden row keeps the key it stopped reading. It reports a `secret` column: a parameter declared as holding a credential (see [CONFIG](CONFIG.md#secret-parameters)) renders its value as `********` — or `(empty)` when it carries none, including a nil value — with the length withheld, while an ordinary parameter prints in the clear. `--reveal` ([`ParameterCommandRevealFlagName`](../../debug/command_parameter.go)) prints a secret parameter's template and value in clear, the `secret` column still `true`; it is refused outside the development environment naming the flag and the environment, before any value is read, so a command registered by hand in a deployed process cannot be made to print a credential. The masking is otherwise doorless, as the journal's is
([LOGGING](LOGGING.md#redaction-and-escaping)).

`debug:container` and `debug:middleware` describe by default and build only on request. The bare `debug:container` listing runs no provider: it reports names, lifetimes, built state and a type — the built instance's own for a service already built, the provider's declared return type for one not built yet and for a scoped one —, and the resolve sweep that builds services sits behind `--build`; naming a single service still resolves it. The bare `debug:middleware` listing describes the pipeline — the selection and ordering the build would run, with the inactive entries carrying their reasons — and only `--build` runs the real factories, under a recover so a panicking factory renders as a failure with its cause instead of killing the command. The inspection runs in a cli run, after `Boot` returned: a factory that calls a door under `kernelInstance.BootRuntime()` reports `ErrBootFinished` as its build error.

The `--build` sweep reports its failures on the envelope, so it fails a deployment gate the way the single-service door always has: `app debug:container --build --format=json || exit 1` exits non-zero when any windowed service does not resolve, with `error.code = "debug.buildFailed"`, the failure count and the failed names in the details, and the first failure as the cause. A scoped registration whose provider needs a request-phase service, the request context, cannot be built in a console run, whose scope refuses that name under `containercontract.ErrRuntimeKindRefused`: the sweep lists it as not built, `notBuilt: "not built: needs a request"` ([`ContainerSweepNotBuiltNeedsRequest`](../../debug/command_container.go)) in JSON and a `SERVICES (NOT BUILT)` block in the table, and counts it as no failure, so the gate stays green for a healthy application. The security context is a phase value of a request and of a run, installed by a run only when the command sets one: a scoped
registration needing it in a run that set none is answered `container.ErrPhaseServiceNotInstalled` and listed as `notBuilt: "not built: needs a phase value the run did not install"` ([`ContainerSweepNotBuiltPhaseValueNotInstalled`](../../debug/command_container.go)), no failure either. A provider that asks for a phase service by type, its concrete type or its contract type (`httpcontract.RequestContext`, `applicationcontract.ProcessContext`), as the wiring generator does, is judged the same way, since the application binds the phase types to their reserved names. A container registration refused the same way is a failure, since a process service cannot read a request. `errorCauseChain` and `errorContextJson` keep one JSON type across every row of one document — an empty array and `{}` on a service that resolved — so `jq '.data.items[].errorCauseChain[]'` and `.errorContextJson | fromjson` work on the whole listing; the table keeps the empty cell.

**The `debug:*` family is registered on the development environment alone**, `debug:router` excepted — [`bootCli`](../../application/application_cli.go) appends the rest only when `Kernel().Environment()` is `EnvironmentDevelopment`, or in every environment when the application sets [`ApplicationConfig.DebugCommandsEnabled`](../../application/application_new.go), a Go field and no key, since the commands dump the container, the parameters, the listeners and the middlewares. The two framework command families take a name the application also registers differently, on purpose: a `debug:*` command is a diagnostic whose output a gate trusts, so an application command under its name refuses the boot as any duplicate does, while a core command (`melody:routes:manifest`, the openapi generator, `melody:messagebus:consume`) is a default the application may replace, so it is skipped when the application registered the name first. A deployed application without the field therefore does not have `debug:container` at all: the invocation falls to the unknown-command path, which exits `2` with `cli command not found`. A shell gate written as `|| exit 1` still fires there, but for the wrong reason — it is reporting a missing command, not a failing service. A gate that must exercise the container runs against a process booted in the development environment, or a binary built with the field set. Under the field `debug:parameters --reveal` is still
refused outside development: the values stay masked.

`debug:container` reports why a failing service failed, not only that it did: the causes below the resolution error render as `caused by` lines in the table views — at every verbosity: the ladder `-v`/`-vv`/`-vvv` cuts the error message and the context JSON of a list row, never the causes, and the cut marker ` ...` sits on the last rendered line — as `errorCauseChain` in the JSON items, and on the envelope error's cause details. The error context is read through the `ContextProvider` contract, so an `HttpException` or a userland context-bearing error contributes its context too, and it is read from the first link of the resolution chain that carries one: a provider without a context answers an empty map, so an `HttpException` wrapping the error that carries the host renders that error's context, while a link above it that has a context of its own wins. The walk is the cause chain's own, nine links deep like the `caused by` list — a context sitting below that bound is not rendered; the
nine are a cycle guard against an `Unwrap` of the application's own that never ends, on a development command whose reader wants the first causes, so they are fixed. A provider whose `Context()` panics no longer ends the command: the panic is rendered as a `contextPanicked` entry in its place, and that entry counts as the link's context, so it wins over a real context further down the chain. The rendered context is redacted by key name — keys containing `trace` or `stack` are dropped, case-insensitively, while full verbosity (`-vvv`, verbosity level three and above) keeps the whole context — which is a diagnostic-noise filter; the one credential rule is the journal's: the value under a key holding `password` in any case (`dbPassword`, `DB_PASSWORD`) is written `xxxxx`, at every verbosity and at any depth, and the user information of a url or a dsn in any text is cut. Beyond that an error context has no secret declaration the way parameters do, so keeping credentials out of error contexts is the producer's responsibility. The context JSON is truncated to the table-cell width only in the table format; the JSON document always carries it whole.

`debug:events --format=json --verbose` carries the per-listener detail — source, owner, the resolved `listenerName`, `runsAfterFailure` and `config`, the `ListenerConfig` registered: `priority`, `name`, `tags` and `failure` with `required`, `maySkipRequiredListeners` and `replacesResponseAfterFailure` — under `data.listeners`, and the events an owner declared, each with its `config.tagsToRunAfterFailure`, under `data.declarations`, beside the event list under `data.events`; the verbose table renders the same as the `tags` and `after failure` columns of `LISTENERS`, the latter reading `yes (may replace)` for a listener that may replace the response after a failure, and a `DECLARED EVENTS` block, which behind an application lists the framework's twelve events; without `--verbose` the JSON `data` stays the plain list payload. The **declaration** of the listeners a serving process wires and this one does not is on `data.servingProcessListeners` at every verbosity, beside the listing rather
than instead of it, because it exists so that "is access control wired?" is not answered with an absence meaning "not in this process". `--order` reaches both halves of the document: it orders the events, while inside one event the listener rows keep the dispatch order their `order` field reports. The table summary's `SUBSCRIBERS` total counts distinct subscribers across the whole dispatcher, while the per-event column counts them per event.

The `subscriber types` column, and `subscriberOwnerCount` in the JSON document, count the distinct subscriber TYPES that contributed listeners, not installations: two instances of one subscriber type count once.

The `debug:container` list summary orders its segments `total | shown | ok | error` when a window is applied: only the windowed services are resolved, so the ok/error split answers the shown rows, not the total. The listing and the `--build` sweep both order the services by name, `--order=desc` reversing it, before `--limit` and `--offset` window them, so a window names the same services either way, and the sweep's JSON page keeps that order across its ok, failed and not-built items; the table groups them in blocks.

`debug:container` also renders the container's teardown plan, read through the `TeardownPlan()` door of the concrete container (see [CONTAINER](CONTAINER.md)): the `TEARDOWN (DEPENDENCY WAVES)` block — `TEARDOWN (SEQUENTIAL)` under `ContainerConfig.TeardownSequential` — lists every built service with its `wave`, the services it is `closed before`, the services `closed after` it, an `ordering` that reads `proved` when the graph relates the service to anything in either direction and `none` when nothing does, and a `group` — the serial group of the wave the service is closed one after the other WITH, empty for a service in none: two services seen holding each other, or a ring of them, carry no edge and no ordering, but a wave closes them one at a time rather than together, and the figure is what says so. On the `TEARDOWN (SEQUENTIAL)` block the rows are printed in the order the sequential teardown closes them and the `wave` column is what the waves would run; the two agree only under
waves, since the sequential teardown honours every edge but closes creation latest-first among what is free, so a wave-zero row can stand below a wave-one row it has no relation to. The `none` rows are the ones to read first: under waves a service nothing orders closes beside everything else in its wave. The block renders the same on the default listing, on the `--build` sweep and on the single-service door, kept to the window the listing applied while the wave index stays the whole plan's; the JSON document carries the same answer as a `teardown` object — `wave`, `node`, `closedBefore`, `closedAfter`, `ordering`, `group` — beside each built service, and omits the key on a registration the plan does not list (never built, or scoped — a scoped registration allowed to share its name with a built container service carries no key either, on the `--build` sweep too, whose items carry their `lifetime` so the two rows of one name are told apart), so `jq '.data.items[] |
select(.teardown.ordering == "none")'` names the services nothing orders. The block is windowed on the container services the listing shows: a window holding only such a scoped twin shows no row for it, and neither does the single-service door asked by the twin name, which answers the scoped registration a console process reaches. An `ordering` of `cycle` marks a service ON a ring the drain could not open — not the pure dependencies of its members, which the drain releases once the ring is closed and closes after it, in the order their edges prove: a ring is closed one service at a time, in creation order, the teardown reports its members, and a plan that shows one is one to read before shipping. The table prints a type alias by the type's own string, `type:*pkg.T`. A name the plan folded onto another — two names handed one pointer, or a service registered under a name and resolved through its type — answers with the entry of the node it was collapsed onto: `node` names that node, the
table row prints it `service:a (also service:b)`, and a listing windowed on either name shows the row. A container that does not carry the door renders no block.

## Flags and output

Every debug command declares [`output.DebugFlags()`](../../cli/output/standard_flag.go) as its flag set — `debug:container` and `debug:middleware` appending their own `--build` beside it, `debug:parameters` its `--reveal` — and renders its result through [`output.Render`](../../cli/output/renderer.go), so all six share one interface. `DebugFlags()` is [`output.StandardFlags()`](../../cli/output/standard_flag.go) with `--quiet` defaulted to `false`, since a debug command's headers are the point. See [CLI](CLI.md#standard-output-flags) for the full table of flags and defaults.

Shared behaviours — the first, second and last applying to every command on this page, the middle two to the command each one names:

- **`--format=json` prints the envelope document and nothing else** — no headers, no banners, no trailing prose, and on a single line — so `app debug:router --format=json | jq '.data'` works directly and a stream of documents can be read line by line. `--format=json-pretty` is the same document indented for reading by hand. Selecting JSON also **implies `--no-color`**: [`NormalizeOptions`](../../cli/output/option_parser.go) forces it, so passing `--no-color=false` alongside does not put ANSI escapes back into the document.
- **A command whose envelope carries an error exits non-zero.** [`Render`](../../cli/output/renderer.go) writes the envelope and then returns an exit error with code `1` when `Envelope.Error` is set, so `app debug:container app.repository.order || exit 1` fails a deployment gate on a service that does not resolve, instead of passing because the command "ran". The error travels unmarked, so the exit path also writes it to the application log — the rendered envelope is the report a shell sees, the log record the one a deployment keeps.
- **A route attribute the encoder cannot represent degrades instead of emptying the document.** Route attributes are arbitrary `any` from userland — the `Attributes` field of [`RouteOptions`](../../http/contract/route_option.go), handed to the router through `Handle` — and one unserializable value used to make the whole `debug:router --format=json` envelope fail to marshal, leaving zero bytes on stdout. A value that marshals keeps its JSON type; only one that cannot degrades to its `%v` rendering, which names the attribute rather than losing the report — after a cycle-guarded walk has replaced any self-referencing value with a marker, because `fmt` has no cycle detection and a route attribute pointing at itself would otherwise kill the process instead of degrading.
- **`debug:middleware` items always carry `reason`**, empty where there is nothing to say. `--build` cannot fill `name` and `priority`: the build provider hands back the built chain alone, and correlating it with the described pipeline by position would be a guess, since the description also lists the inactive entries the build never produces. Read the default listing — which describes without building — when the name is what you need.
- **`--format` and `--order` reject an unrecognised value** at argument-parsing time (`unsupported output format "…", expected "table", "json" or "json-pretty"`; `unsupported sort order "…", expected "asc" or "desc"`) rather than silently falling back to the default.

## Exported API

### Commands

- [`ContainerCommand`](../../debug/command_container.go)
    - [`NewContainerCommand(serviceContainer containercontract.Container) *ContainerCommand`](../../debug/command_container.go): the command describes the container it is built over, since a runtime reaches no container; the application hands it its own at registration.
- [`EventCommand`](../../debug/command_event.go)
    - [`NewEventCommand(deferredListenerProvider DeferredListenerProvider) *EventCommand`](../../debug/command_event.go)
- [`DeferredListener`](../../debug/command_event.go)
- [`DeferredListenerProvider`](../../debug/command_event.go)
- [`RouterCommand`](../../debug/command_router.go)
- [`ParameterCommand`](../../debug/command_parameter.go)
    - [`ParameterCommandRevealFlagName`](../../debug/command_parameter.go): `reveal`, the flag that prints a secret parameter in clear, refused outside the development environment
- [`VersionCommand`](../../debug/command_version.go)
- [`MiddlewareCommand`](../../debug/command_middleware.go)
- [`const ContainerCommandName`](../../debug/command_container.go) (`debug:container`), [`EventCommandName`](../../debug/command_event.go) (`debug:events`), [`MiddlewareCommandName`](../../debug/command_middleware.go) (`debug:middleware`), [`ParameterCommandName`](../../debug/command_parameter.go) (`debug:parameters`), [`RouterCommandName`](../../debug/command_router.go) (`debug:router`), [`VersionCommandName`](../../debug/command_version.go) (`debug:version`) — the names the commands register under

### Constructors and helpers

- [`NewMiddlewareCommand(descriptionProvider MiddlewareDescriptionProvider, buildProvider MiddlewareBuildProvider) *MiddlewareCommand`](../../debug/command_middleware.go) — describes the pipeline without building it and builds it under `--build`; panics on a nil provider, and a zero-value command built around the constructors renders its refusal on the envelope (`error.code = "debug.providerNil"`) before failing with the exit-coded error; return empty results from the providers when there is nothing to list
- [`MiddlewareDescriptionProvider`](../../debug/command_middleware.go)
- [`MiddlewareBuildProvider`](../../debug/command_middleware.go)

## Usage

```go
package main

import (
    "context"

    "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/container"
    "github.com/precision-soft/melody/v4/debug"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    middlewarepipeline "github.com/precision-soft/melody/v4/http/middleware/pipeline"
    "github.com/precision-soft/melody/v4/container/runtime"
)

func main() {
    ctx := context.Background()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    /* a container built by hand is closed by the hand that built it: there is no exit handler here to close it */
    defer func() {
        _ = serviceContainer.CloseWithContext(context.Background())
    }()

    scope := serviceContainer.NewScope()

    runtimeInstance := runtime.NewRun(
        ctx,
        scope,
    )

    rootCli := cli.NewRoot(
        "example",
        "example application",
        cli.RootConfig{Version: "v1.0.0"},
    )

    /* Register returns nothing: it fails fast through exception.Panic on a nil argument, an empty name or a duplicate name */
    rootCli.Register(debug.NewContainerCommand(serviceContainer), runtimeInstance)
    /* the zero value leaves the deferred-listener provider nil, so data.servingProcessListeners is omitted; debug.NewEventCommand(provider) is what fills it, and is what the framework's own wiring uses */
    rootCli.Register(&debug.EventCommand{}, runtimeInstance)
    rootCli.Register(&debug.ParameterCommand{}, runtimeInstance)
    rootCli.Register(&debug.RouterCommand{}, runtimeInstance)

    rootCli.Register(
        debug.NewMiddlewareCommand(
            func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
                return []middlewarepipeline.MiddlewareDescription{}, nil, nil
            },
            func() ([]httpcontract.Middleware, error) {
                return []httpcontract.Middleware{}, nil
            },
        ),
        runtimeInstance,
    )

    rootCli.Register(
        &debug.VersionCommand{},
        runtimeInstance,
    )

    /* the registered command's action closes runtimeInstance.Scope() after it runs; the container is closed by the deferred Close above */
    runErr := rootCli.Run(
        ctx,
        []string{"example", "debug:version"},
    )
    if nil != runErr {
        exception.Panic(
            exception.NewError(
                "debug command run failed",
                nil,
                runErr,
            ),
        )
    }
}

var _ clicontract.Command = (*debug.ContainerCommand)(nil)
```
