# Melody integrations

Integrations are optional modules that connect Melody to third-party systems (databases, Redis, message brokers, object storage, observability). Each integration is a **separate Go module** with its own version line, so you only pull in what you use.

**v3 is the actively maintained line.** New integration features target the fourth major; v3 receives security and patch-level defect fixes, and v1/v2 bindings fixes only (see the repository [`CONTRIBUTING.md`](../CONTRIBUTING.md) and [`SECURITY.md`](../SECURITY.md)). Every integration also has a **v4** binding, a release candidate (`v4.0.0-rc.2`, or `v4.0.0-rc.1` where nothing changed since) built against the fourth major of the framework; the object storage binding moved there from `awss3` to `aws/s3`.

## Available integrations

| Integration        | What it provides                                                                                                         | Version lines     | Docs                                                                       |
|--------------------|--------------------------------------------------------------------------------------------------------------------------|-------------------|----------------------------------------------------------------------------|
| **amqp**           | RabbitMQ transport for the message bus (publisher confirms, auto-reconnect, dead-lettering).                             | v3 / v4           | [v3](./amqp/v3/README.md) · [v4](./amqp/v4/README.md)                      |
| **awss3**          | S3-compatible object-storage backend for the `storage` package.                                                          | v3                | [v3](./awss3/v3/README.md)                                                 |
| **aws/s3**         | S3-compatible object-storage backend for the `storage` package, the fourth major's home of `awss3`.                      | v4                | [v4](./aws/s3/v4/README.md)                                                |
| **bunorm**         | [Bun](https://bun.uptrace.dev/) ORM database access; column encryption and audit helpers ship in the v3 and v4 bindings. | v1 / v2 / v3 / v4 | [README](./bunorm/README.md) · [v4](./bunorm/v4/README.md)                 |
| **bunorm/migrate** | Database migration CLI commands.                                                                                         | v1 / v2 / v3 / v4 | [README](./bunorm/migrate/README.md) · [v4](./bunorm/migrate/v4/README.md) |
| **bunorm/mysql**   | MySQL driver wiring; the distributed-lock backend ships in the v3 and v4 bindings.                                       | v1 / v2 / v3 / v4 | [README](./bunorm/mysql/README.md) · [v4](./bunorm/mysql/v4/README.md)     |
| **bunorm/pgsql**   | PostgreSQL driver wiring; the distributed-lock backend ships in the v3 and v4 bindings.                                  | v1 / v2 / v3 / v4 | [README](./bunorm/pgsql/README.md) · [v4](./bunorm/pgsql/v4/README.md)     |
| **cron**           | Crontab generation from registered schedules (`melody:cron:generate`).                                                   | v1 / v2 / v3 / v4 | [README](./cron/README.md) · [v4](./cron/v4/README.md)                     |
| **opentelemetry**  | Distributed tracing (OTLP) and HTTP metrics (Prometheus exposition) as middlewares.                                      | v3 / v4           | [v3](./opentelemetry/v3/README.md) · [v4](./opentelemetry/v4/README.md)    |
| **outbox**         | Transactional outbox for the message bus (atomic enqueue, relay with retry and dead-letter).                             | v3 / v4           | [v3](./outbox/v3/README.md) · [v4](./outbox/v4/README.md)                  |
| **rueidis**        | Redis-backed cache and rate limiter; the distributed lock, token store and SSE backplane ship in the v3 and v4 bindings. | v1 / v2 / v3 / v4 | [README](./rueidis/README.md) · [v4](./rueidis/v4/README.md)               |
| **websocket**      | WebSocket support (connection hub, bound to the server-sent-event hub).                                                  | v3 / v4           | [v3](./websocket/v3/README.md) · [v4](./websocket/v4/README.md)            |

## Usage

Most integrations ship a `module.go` with a `NewModule` facade and `Register*` helpers that follow the same plug-and-play pattern, so wiring one looks the same as wiring any other. See each integration's README for import paths and a minimal example, and [`../v3/.example`](../v3/.example) and [`../v4/.example`](../v4/.example) for them wired together in one runnable application per major.

Some deliberately do not, and are wired by hand instead:

| Integration                                                                      | Why no module                                                                                                                                                |
|----------------------------------------------------------------------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [`bunorm`](./bunorm/) (all majors)                                               | the core registry is built from application-owned `ProviderDefinition` values; register the `ManagerRegistry` and the default `Manager` as your own services |
| [`bunorm/pgsql`](./bunorm/pgsql/) v1 / v2                                        | the application registers the provider; the advisory-lock `Locker` and the module that registers it ship in the v3 and v4 bindings                           |
| [`bunorm/mysql`](./bunorm/mysql/) v1 / v2                                        | the module ships only in the v3 binding (with `RegisterLockerService`) and the v4 binding (`ModuleConfig.Locker`)                                            |
| [`rueidis`](./rueidis/) v1 / v2                                                  | the module ships only in the v3 and v4 bindings                                                                                                              |
| [`bunorm/v3/audit`](./bunorm/v3/audit/), [`bunorm/v4/audit`](./bunorm/v4/audit/) | a `Recorder`/`Tracker` is constructed and held by application code, not resolved by name                                                                     |
