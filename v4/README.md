<p align="center">
    <img src="../.assets/logo.png" alt="Melody" width="128"/>
</p>

# Melody

Melody is a Go framework focused on building **HTTP applications and CLI commands** on top of the same runtime, container, configuration, logging, and validation infrastructure.

The repository also contains a complete userland showcase under [`./.example/`](./.example/).

> **v4 is a release candidate, `v4.0.0-rc.2`.** Its API froze on 2026-12-15 and until `v4.0.0`, planned for the end of January 2027,
> only defect repairs land, with the few additions the changelog marks as freeze exceptions; for production today use v3, the stable, actively maintained version. See
> [Project status](#project-status).

## Getting started

v4 requires Go 1.26 or later: every module of the fourth major declares `go 1.26.0`. In a Go module of your own (`go mod init <module path>` starts one), install it:

```bash
go get github.com/precision-soft/melody/v4
```

A minimal HTTP application:

```go
package main

import (
    nethttp "net/http"

    "github.com/precision-soft/melody/v4/application"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func main() {
    ctx, stop := application.NewSignalContext()
    defer stop()

    app := application.NewApplication(ctx, application.ApplicationConfig{})

    app.RegisterHttpRoute(
        "/health",
        func(
            runtimeInstance melodycontainercontract.Runtime,
            writer nethttp.ResponseWriter,
            request melodyhttpcontract.Request,
        ) (melodyhttpcontract.Response, error) {
            return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok"})
        },
        melodyhttpcontract.RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    app.Run()
}
```

A process refuses to boot when its `.env` files do not set `MELODY_ENV`, since the default would select the development files and turn the debug tooling on, so the sample carries a one-line `.env` beside its `go.mod`. Run it, `go mod tidy` first so that `go.sum` holds what the framework imports, then call the endpoint (the HTTP server listens on `:8080` by default):

```bash
echo 'MELODY_ENV=dev' > .env
go mod tidy
go run .
curl http://localhost:8080/health
# {"status":"ok"}
```

For a realistic, fully wired application — modules, services, security, sessions, events, CLI commands, and every platform integration — see [`.example/README.md`](./.example/README.md).

## Project status

v4 is a release candidate, `v4.0.0-rc.2`: every compatibility break of the major landed before its freeze on 2026-12-15, each recorded in [`UPGRADE.md`](./.documentation/UPGRADE.md) and [`CHANGELOG.md`](./CHANGELOG.md) under `v4.0.0-rc.1`, and until `v4.0.0`, planned for the end of January 2027, only defect repairs land, with the few additions the changelog marks as freeze exceptions.
v3 is the actively maintained version. v3.14.0 is its last feature release — the next features ship in v4 — and it keeps receiving security fixes and patch-level defect fixes; v1 and v2 are feature-frozen and receive patch-level defect and security fixes through 2027-08-17 and 2027-09-08 respectively, eighteen months from the release of the major that replaced each. Within v3, APIs that need to change are first marked with a `/* Deprecated: ... */` doc comment and kept working, with the v4 cut slated for the end of January 2027, where the accumulated deprecations are removed. See the repository [`README.md`](../README.md#versions--project-status) and
[`CONTRIBUTING.md`](../CONTRIBUTING.md).

## Why Melody

Melody is designed for teams that want:

- A single **service container** and **runtime lifecycle** shared by HTTP and CLI entrypoints.
- Deterministic wiring: behavior is assembled through modules, services, and explicit registration rather than global state.
- Clear boundaries between userland APIs (what you build on) and framework internals (what you do not depend on).

## Architecture

At a high level, a Melody application is assembled as follows:

- **Application** ([code](./application/)) wires modules and services into a **container** ([code](./container/)).
- A **runtime** ([code](./container/runtime/)) carries one phase's context and scope (the boot, one http request, one cli run) to the code that runs in it; the application owns the lifecycle and closes the scopes.
- **HTTP** ([code](./http/)) runs middleware and dispatches handlers under a request runtime over a request scope.
- **CLI** ([code](./cli/)) runs commands inside the same runtime/container infrastructure.
- Cross-cutting packages are wired as services: [logging](./logging/), [event](./event/), [validation](./validation/), [cache](./cache/), [session](./session/), [security](./security/).

The HTTP and CLI entrypoints share the same runtime and container; boot wiring happens once, then each request or command runs in its own scope:

```
  Application                  boot order:
  modules · services · config  modules (pre-config) -> config resolve -> http routes
        |                                            -> modules (post-config) -> container -> CLI
        | wires
        v
  Kernel
  container · config · clock · event dispatcher · http router
        |
        | creates a scope per request / command
        v
  Runtime  -----------------------------+
        |                               |
        v                               v
  HTTP entry                      CLI entry
  middleware -> handler           command execution
```

## Extensibility

Melody is extended primarily through:

- **Modules**: register services and configuration defaults.
- **Services**: your container registrations (including overriding framework defaults where supported).
- **Events**: subscribe to lifecycle and domain events.
- **HTTP middleware**: compose request behavior around handlers.
- **CLI commands**: register commands within the CLI integration.

Some APIs are intentionally closed to keep behavior deterministic and to avoid dependency on internal wiring. When an extension point exists, it is documented explicitly in the relevant package documentation.

## Build tags

Melody supports two independent embedding modes controlled by build tags:

1. Environment configuration (`.env`-style files)
2. Static assets (filesystem vs embedded)

These are intentionally independent so you can embed one family while keeping the other on the filesystem.

---

### 1) Environment configuration (`.env`)

**Build tag:**

- `melody_env_embedded`

#### Behavior

- **Without** `melody_env_embedded`\
  Environment configuration is loaded from filesystem `.env` files (for example `.env`, `.env.local`). This is the default for local development.

- **With** `melody_env_embedded`\
  Environment configuration is embedded into the binary at build time (via Go `embed`). The runtime reads the embedded `.env` content instead of the filesystem.

#### Build examples

```bash
# filesystem env (default)
go build -o app .

# embedded env
go build -tags melody_env_embedded -o app .
```

---

### 2) Static assets

**Build tag:**

- `melody_static_embedded`

#### Behavior

- **Without** `melody_static_embedded`\
  Static assets are served from the filesystem (for example from an application-provided `public/` directory). This is the default for local development.

- **With** `melody_static_embedded`\
  Static assets are embedded into the binary at build time (via Go `embed`). The HTTP layer serves the embedded assets.

#### Build examples

```bash
# filesystem static (default)
go build -o app .

# embedded static assets
go build -tags melody_static_embedded -o app .
```

---

### Combining build tags

You can combine the tags to embed both families:

```bash
go build -tags "melody_env_embedded melody_static_embedded" -o app .
```

For a complete example that shows the same build-tag matrix applied end-to-end in a userland application, see [`.example/README.md`](./.example/README.md).

## Documentation

Melody documentation follows a strict, canonical structure. The documentation canon is defined in [`.documentation/DOCUMENTATION.md`](./.documentation/DOCUMENTATION.md) and is normative for all Markdown files in this repository.

Key entry points:

- [Guides](./.documentation/guide/README.md): installation, a tutorial, the migration from v3 and one guide per task
- Framework entry document: [`README.md`](./README.md)
- Example application documentation: [`.example/README.md`](./.example/README.md)
- Contribution and code style rules: [`CONTRIBUTING.md`](../CONTRIBUTING.md)
- Package documentation (API reference): [`.documentation/package/`](./.documentation/package/)
- Roadmap (future plans): [`.documentation/ROADMAP.md`](./.documentation/ROADMAP.md)

## Packages

Each package below links to its source folder and its package documentation.

- **APPLICATION** — [code](./application/) | [docs](.documentation/package/APPLICATION.md)\
  High-level application bootstrap, module registration, and run modes.

- **ATOMICFILE** — [code](./atomicfile/) | [docs](.documentation/package/ATOMICFILE.md)\
  Crash-safe file replacement: a temporary file, fsynced, renamed over the destination, the directory fsynced.

- **BAG** — [code](./bag/) | [docs](.documentation/package/BAG.md)\
  Typed value access patterns and conversion semantics used by configuration.

- **BOUND** — [code](./bound/) | [docs](.documentation/package/BOUND.md)\
  The three-state limit (absent, a value, unlimited) every limit and timeout is written with.

- **CACHE** — [code](./cache/) | [docs](.documentation/package/CACHE.md)\
  In-process caching contracts and implementations.

- **CLI** — [code](./cli/) | [docs](.documentation/package/CLI.md)\
  CLI contracts, command registration, and execution model.

- **CLOCK** — [code](./clock/) | [docs](.documentation/package/CLOCK.md)\
  Clock abstraction for deterministic time and testing.

- **CONFIG** — [code](./config/) | [docs](.documentation/package/CONFIG.md)\
  Configuration loading and composition (file-based, env artifacts).

- **CONTAINER** — [code](./container/) | [docs](.documentation/package/CONTAINER.md)\
  Dependency injection container, scopes, service factories, and lifecycle.

- **DEBUG** — [code](./debug/) | [docs](.documentation/package/DEBUG.md)\
  Built-in CLI debug commands (container, events, router, middleware, parameters, version).

- **EVENT** — [code](./event/) | [docs](.documentation/package/EVENT.md)\
  Deterministic event dispatching and subscriber/listener contracts.

- **EXCEPTION** — [code](./exception/) | [docs](.documentation/package/EXCEPTION.md)\
  Error wrappers, context propagation, and fail-fast helpers.

- **HTTP** — [code](./http/) | [docs](.documentation/package/HTTP.md)\
  HTTP server, router integration, middleware execution, request orchestration.

- **HTTPCLIENT** — [code](./httpclient/) | [docs](.documentation/package/HTTPCLIENT.md)\
  Outbound HTTP client contracts and helpers.

- **INTERNAL** — [code](./internal/) | [docs](.documentation/package/INTERNAL.md)\
  Framework-internal helper utilities, not intended for userland consumption; APIs may change without notice.

- **KERNEL** — [code](./kernel/) | [docs](.documentation/package/KERNEL.md)\
  Kernel integration points that connect application, runtime, and HTTP/CLI wiring.

- **LOCK** — [code](./lock/) | [docs](.documentation/package/LOCK.md)\
  Named distributed-lock contracts with an in-memory locker (Redis/SQL backends via integrations).

- **LOGGING** — [code](./logging/) | [docs](.documentation/package/LOGGING.md)\
  Structured logging contracts and framework logging conventions.

- **MAILER** — [code](./mailer/) | [docs](.documentation/package/MAILER.md)\
  Email sending over a pluggable transport (SMTP, in-memory) with RFC 5322 / MIME rendering.

- **MESSAGEBUS** — [code](./messagebus/) | [docs](.documentation/package/MESSAGEBUS.md)\
  Transport-agnostic asynchronous message bus, middleware stack, routing, and consumer worker.

- **OPENAPI** — [code](./openapi/) | [docs](.documentation/package/OPENAPI.md)\
  OpenAPI 3.0.3 document generation from routes and Go types.

- **RUNTIME** — [code](./container/runtime/) | [docs](.documentation/package/RUNTIME.md)\
  The runtime a phase hands its code: its context, its scope and its kind.

- **SECURITY** — [code](./security/) | [docs](.documentation/package/SECURITY.md)\
  Access control rules, authentication integration points, and security wiring.

- **SERIALIZER** — [code](./serializer/) | [docs](.documentation/package/SERIALIZER.md)\
  Serialization contracts and helpers for request/response boundaries.

- **SESSION** — [code](./session/) | [docs](.documentation/package/SESSION.md)\
  Session storage contracts and request/session lifecycle integration.

- **SESSION STORAGETEST** — [code](./session/storagetest/) | [docs](.documentation/package/SESSION.md#a-storage-of-your-own)\
  The conformance table of `sessioncontract.Storage`, run by the tests of a storage.

- **STORAGE** — [code](./storage/) | [docs](.documentation/package/STORAGE.md)\
  Object-storage contracts with a local filesystem backend (S3-compatible backend via integrations).

- **TRANSLATION** — [code](./translation/) | [docs](.documentation/package/TRANSLATION.md)\
  Message catalogs with an ICU-subset formatter (placeholders, plural, select).

- **VALIDATION** — [code](./validation/) | [docs](.documentation/package/VALIDATION.md)\
  DTO validation engine, constraints, and errors.

- **VERSION** — [code](./version/) | [docs](.documentation/package/VERSION.md)\
  Version metadata and helpers.

- **WIRING** — [code](./wiring/) | [docs](.documentation/package/WIRING.md)\
  Container autowiring code generation: constructor scanning, bind sets, and the generate command.

## Example application

The full userland showcase lives under `./.example/`. Start here:

- [`.example/README.md`](.example/README.md)

## Contributing

Development workflow and contribution rules:

- [`CONTRIBUTING.md`](../CONTRIBUTING.md)
