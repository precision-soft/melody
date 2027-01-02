# Bun ORM PostgreSQL provider (v4)

PostgreSQL provider for the Melody v4 [`bunorm`](../../v4) integration. It implements [`bunorm.Provider`](../../v4/provider.go) and produces a Bun database handle configured with the PostgreSQL dialect.

Import path: `github.com/precision-soft/melody/integrations/bunorm/pgsql/v4`

## Provider

[`pgsql.NewProvider`](./provider.go) builds a [`pgsql.Provider`](./provider.go) from one [`ProviderConfig`](./provider_config.go). Connection details (`Host`, `Port`, `Database`, `User`, `Password`) are supplied at open time through the [`bunorm.ConnectionParameters`](../../v4/connection_parameters.go) the manager registry passes to `Open`, an empty `Port` dialling `5432` — the provider itself holds only dialect, transport and driver tuning. The provider implements `bunorm.ConnectionParametersValidator`, so `NewManagerRegistry` refuses an empty `User`, which the driver cannot open with, and a `Port` that is not a decimal port from 1 to 65535 at construction; `Open` refuses such a port as a configuration error, never as an outage. The database it opens carries `*pgdialect.Dialect` itself. Because the provider is given values rather than the configuration keys they came from, arming the framework's credential redaction is the application's call: declare the parameter with the parameter
registrar's `RegisterSecretParameter`, or declare the `.env` key `Secret` in `ApplicationConfig.EnvironmentKeys`, which marks the parameter it feeds; `MarkParameterSecret` takes a parameter name, never a key.

```go
provider := pgsql.NewProvider(pgsql.ProviderConfig{})
```

Register it through the core registry by attaching it to a [`bunorm.ProviderDefinition`](../../v4/provider_definition.go) (see the [bunorm README](../../v4/README.md)).

The provider itself is registered through the core registry as shown above. Like the [MySQL provider](../../mysql/v4/README.md), the package also ships an application-level service, an advisory-lock [`Locker`](./lock.go), with a registration helper and a self-registering application module for it (see [Distributed lock](#distributed-lock) below).

### Configuration

- `Pool` — connection-pool sizing, a [`PoolConfig`](./pool_config.go).
- `Timeout` — every deadline the driver applies, a [`TimeoutConfig`](./timeout_config.go) naming the connect timeout and the read and write deadlines, because without explicit read and write deadlines `pgdriver` applies its own defaults — 10 seconds per read and 5 per write — which cut long statements with nothing in this configuration to mention they exist. For statements that must outlive even the configured deadlines, [`OpenForMigration`](./provider.go) opens a dedicated connection with the read and write deadlines lifted, which is what the migration commands run on.
- `Retry` — connection retry/backoff, a [`RetryConfig`](./retry_config.go). Left out, it is the **default retry**, three attempts; a single attempt is written `RetryConfig{MaxAttempts: bound.Of(1)}`. Only transient failures are retried; a certificate verdict is not, whatever words its message quotes.
- `Dialect` — wraps the bun dialect of every database the provider opens, nil for bun's own; see "Several applications with their own keys in one process" in the [encrypt README](../../v4/encrypt/README.md).
- `PostBuildHook` — advanced connector customization (see below).
- `Insecure` / `TlsConfig` — TLS controls (see below).

### Defaults

Every limit is a [`bound`](../../../../v4/bound) limit: left out it takes the listed default, `bound.Of(value)` sets it, and `bound.UnlimitedDuration()` / `bound.UnlimitedCount()` lift it where the field admits it. The configuration is resolved once, at `NewProvider`, and a value outside its rule panics there, naming the field (`TimeoutConfig.ConnectTimeout`, for instance), before any database is opened.

| Config          | Field                   | Default | Minimum | Unlimited                                           |
|-----------------|-------------------------|---------|---------|-----------------------------------------------------|
| `PoolConfig`    | `MaxOpenConnections`    | `50`    | `1`     | admitted, no cap                                    |
| `PoolConfig`    | `MaxIdleConnections`    | `25`    | `0`     | admitted, clamped by `database/sql` to the open cap |
| `PoolConfig`    | `ConnectionMaxLifetime` | `5m`    | `1s`    | admitted, never recycled                            |
| `PoolConfig`    | `ConnectionMaxIdleTime` | `1m`    | `1s`    | admitted, never recycled                            |
| `TimeoutConfig` | `ConnectTimeout`        | `5s`    | `1ms`   | refused                                             |
| `TimeoutConfig` | `ReadTimeout`           | `30s`   | `1ms`   | admitted, no deadline                               |
| `TimeoutConfig` | `WriteTimeout`          | `30s`   | `1ms`   | admitted, no deadline                               |
| `RetryConfig`   | `MaxAttempts`           | `3`     | `1`     | refused                                             |
| `RetryConfig`   | `Backoff.Initial`       | `500ms` | `1ms`   | refused; never above `Backoff.Max`                  |
| `RetryConfig`   | `Backoff.Max`           | `5s`    | `1ms`   | refused                                             |
| `RetryConfig`   | `Backoff.Factor`        | `2`     | `1`     | a plain float; below `1` or `NaN` refused           |

The pool caps (`50` / `25`) and the connect timeout (`5s`) are the earlier majors' pgsql defaults, kept so an upgrade does not shrink a pool tuned on them; they differ from the `mysql` provider's `25` / `5` and `10s`. Every PostgreSQL connection is a server process and `max_connections` is `100` by default, so size `MaxOpenConnections` against it across every process and replica that opens the database. `MaxIdleConnections: bound.Of(0)` keeps no idle connection, for a serverless or proxy-pooled database. The connect timeout cannot be lifted: it bounds the dial, the initial ping, the first connection's handshake within it, and the post-build hook, and a database that never answers must still fail the open. pgdriver bounds only the dial of a later connection by it: that connection's TLS and startup handshake runs under the query's context and `ReadTimeout` / `WriteTimeout`, so under `OpenForMigration`'s unlimited deadlines a server that accepts the dial and never answers holds it until
the query's context ends. Only transient failures are retried; a non-transient error fails at once. Every terminal failure is journaled through the logger the open is handed and marked as logged, a single attempt's included.

## Opening under a runtime, and opening for migrations

- [`Provider.Open`](./provider.go) is the pooled door of [`bunorm.Provider`](../../v4/provider.go) and opens under the runtime it is handed: a nil runtime, or one carrying no context, is refused before anything is routed, a context already done is refused before the attempt, and the retry sleeps watch the context alongside the clock, so a caller that leaves or a registry that closes reaches a retry loop in flight instead of sleeping through the whole remaining budget. The registry hands the caller's runtime over a context its own close also ends.
- [`Provider.OpenForMigration`](./provider.go) is the migration door of the same contract, under the runtime as `Open` is, and opens the same database with the read and write deadlines lifted, the connect timeout still armed, over a pool of the two connections a sequential migration run needs and with no connection recycled mid-run.

The host may be an IPv6 literal, bare (`::1`) or in brackets (`[::1]`), with the port configured separately: a bare literal is bracketed before the port is joined, a bracketed one is kept as written, and a scoped literal such as `fe80::1%eth0` is joined the same way without its zone changing. The default verifying TLS config checks the server certificate against the host without the brackets and without the zone, since no certificate carries either.

## Where bun's own diagnostics go

Opening a connection through this provider routes bun's own diagnostic channel — the declaration mistakes bun reports through a package-level logger of its own — into the logger handed to the open, as `warning` records under the message `bun diagnostic`, exactly as the mysql provider does; see [the mysql readme](../../mysql/v4/README.md#where-buns-own-diagnostics-go) for the whole rule. The latest routing wins, and an open handed no logger, like one refused under an already-cancelled context, routes nothing and leaves the channel where the last routing put it.

## TLS

The provider is **secure-by-default**: `pgdriver` negotiates a TLS handshake on every Postgres connection.

- `Insecure` — default `false`. Set `true` to disable TLS entirely and connect over plain TCP (for local development or non-TLS endpoints).
- `TlsConfig` — forwards a copy of a caller-built `*crypto/tls.Config` to `pgdriver.WithTLSConfig(...)`, one per open, so a post-build hook that changes the connector's session touches no other pool; a copy that verifies (`InsecureSkipVerify` unset) and names no `ServerName` is given the host's, which pgdriver does not fill and the handshake requires. Set beside `Insecure: true`, `NewProvider` refuses both.

```go
/* connect against a local Postgres that does not expose TLS */
provider := pgsql.NewProvider(pgsql.ProviderConfig{Insecure: true})
```

```go
/* force TLS with a pinned root CA */
rootCaPool := x509.NewCertPool()
rootCaPool.AppendCertsFromPEM(rootCaPem)

provider := pgsql.NewProvider(pgsql.ProviderConfig{
    TlsConfig: &tls.Config{
        ServerName: "db.example.com",
        RootCAs:    rootCaPool,
        MinVersion: tls.VersionTLS12,
    },
})
```

## Distributed lock

[`pgsql.NewLocker(database, config)`](./lock.go) returns a `lock/contract.Locker` backed by PostgreSQL session advisory locks (`pg_try_advisory_lock` / `pg_advisory_unlock`) — the Postgres counterpart of the [MySQL `GET_LOCK` locker](../../mysql/v4/README.md). Lock names are hashed with FNV-1a (64-bit) into the two 32-bit halves of the advisory key. A nil database and a `ReleaseTimeout` outside its rule panic, the latter naming the field.

```go
/* database is a *bun.DB */
locker := pgsql.NewLocker(database, pgsql.LockerConfig{})

namedLock, _ := locker.CreateLock("import:catalog", lockcontract.CreateLockOptions{Ttl: bound.UnlimitedDuration()})

acquired, acquireErr := namedLock.Acquire(runtime)
if nil != acquireErr {
    /* a connection or query error */
    return acquireErr
}

if false == acquired {
    /* another holder owns the lock: do not proceed */
    return nil
}
defer namedLock.Release(runtime)
```

- **Try-acquire only.** `Acquire` issues `SELECT pg_try_advisory_lock($1, $2)` — a non-blocking attempt that returns immediately. A failed acquisition returns `(false, nil)`, not an error.
- **Session-pinned.** Each held lock pins a dedicated `*sql.Conn` for its lifetime; `Release` runs `pg_advisory_unlock` on that same connection — on a context without the caller's cancellation, bounded by [`LockerConfig.ReleaseTimeout`](./lock.go) (5s by default, at least 1ms, unlimited refused) or by the caller's own deadline when that one is earlier and still ahead — before returning it to the pool. A release cut by either deadline ends the session, which frees the lock server-side.
- **No transaction-pooling proxy.** A session advisory lock lives on one backend session, so the locker needs a direct connection or a proxy pooling by session: behind one pooling by transaction the unlock can land on another session, which the server answers `false`, and `Release` then fails and ends the pinned session rather than report a lock still held as released. `Acquire` and `Refresh` judge by the pinned connection alone, a reentrant `Acquire` and every `Refresh` answering held while its ping answers, so behind such a proxy they report a lock the server may have handed to another session as still held: only the release detects it.
- **Reentrant within a `Lock`.** Calling `Acquire` on a lock that is already held asks the pinned session whether it still holds the advisory lock in `pg_locks` and returns `(true, nil)`; if it does not, its session ended or the lock let go while the session lives on (`pg_advisory_unlock_all`, a transaction-pooling proxy), the session is ended and the lock taken afresh on a fresh connection.
- **No TTL.** Session advisory locks do not auto-expire — the `CreateLockOptions.Ttl` passed to `CreateLock` is a limit the locker ignores, every state of it admitted, as are the `RefreshOptions` of its `Refresh`; `bound.UnlimitedDuration()` is the honest spelling. The lock is released by `Release` or when its connection drops (e.g. the process dies). For TTL-based auto-expiry, use the Redis backend in [`integrations/rueidis/v4`](../../../rueidis/v4). A session lock is not a shared lease: the locker does not answer `lockcontract.SharedLeaseLocker`, and the cron tick dedup warns over it.
- **`Refresh` is an ownership probe.** Because there is nothing to extend, `Refresh` asks the pinned session, on a fresh context bounded by the release timeout, whether it still holds the advisory lock in `pg_locks`. A session that answers that it does not, the lock let go by `pg_advisory_unlock_all` or a pooler while the session lives on, and a probe that fails on a session that no longer answers a ping, one that outlasts the release timeout included, fail the refresh — the connection is then discarded, ending the session and with it anything it holds, and a "lock is no longer held" error returned, matching the lost-lock signal of the other backends; a probe that fails on a session still answering its ping reads the lock as held, since a session lock lives exactly as long as its session. A transient cause such as a cancelled or expired request context can never be mistaken for a lost lock, because the probe does not use the caller's context.

### Registering it

The module publishes the locker under the core locker service name, so handlers resolve it through `lock.LockerMustFromResolver` without naming this package. `ModuleConfig.Locker` is the locker's configuration: nil registers none, a pointer registers it, and one handed with neither `Database` nor `DatabaseFactory`, or with both, is refused at boot naming the field. `Database` is a pool built before the module registers; `DatabaseFactory` is resolved under the runtime of the first lock acquired and memoized on success, for a pool the bunorm `ManagerRegistry` opens, which the container does not close. A lock's `Acquire` refuses a nil runtime naming `Lock.Acquire`:

```go
app.RegisterModule(pgsql.NewModule(pgsql.ModuleConfig{Database: database, Locker: &pgsql.LockerConfig{}}))
```

```go
app.RegisterModule(pgsql.NewModule(pgsql.ModuleConfig{
    DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        return registry.Database(runtimeInstance, "primary")
    },
    Locker: &pgsql.LockerConfig{},
}))
```

The configuration is resolved at the registration, so a refused `ReleaseTimeout` panics at the wiring, not at the first lock. A process that wires two lock backends registers the second under a name of its own: the module claims the framework's one locker name, and the point of that name is that an application asks for "the locker" and receives whichever backend it configured.

## Recognising a duplicate key

[`pgsql.IsDuplicateKey(err)`](./pgsql_error.go) answers whether `err`, or any error it wraps, carries the SQLSTATE `23505` (`unique_violation`), read through whichever driver shape the chain holds: pgdriver's `Field('C')`, or the `SQLState()` pgx's `pgconn.PgError` and lib/pq's error answer. It reads the typed code alone, never the rendered message: a text that happens to contain those digits, a quoted value or a constraint name, would pass a substring probe, while a driver error wrapped in an exception whose message hides its cause would fail one; `errors.As` sees through the wrapping either way. A repository uses it to turn a unique key's refusal into its own domain error instead of a 500.

## Advanced connector customization

For driver options not exposed by the typed configs, use a post-build hook set as `ProviderConfig.PostBuildHook`, with the [`pgsql.PostBuildHook`](./post_build_hook.go) signature. The hook runs during `Open`, after Melody defaults and typed configs are applied and before the SQL database is opened, handed the opener's runtime, its context ending at the connect timeout. That runtime is whichever caller's opened the pool, the boot's, a command's or the first request's, and its context ends when the open returns: the hook resolves through the runtime's scope what it needs and keeps the services, never the runtime, and reads nothing scoped to a request. A runtime whose scope is nil is refused naming `ProviderConfig.PostBuildHook` when a hook is set.

```go
provider := pgsql.NewProvider(pgsql.ProviderConfig{
    PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
        /* Insecure leaves TLSConfig nil, so the hook must not assume one is there */
        tlsConfig := connector.Config().TLSConfig
        if nil == tlsConfig {
            return nil
        }

        tlsConfig.MinVersion = tls.VersionTLS13

        return nil
    },
})
```

The TLS session is judged again after the hook, at the open it runs in, not at boot: a hook that leaves `TLSConfig` nil, or sets `InsecureSkipVerify` with neither a `VerifyPeerCertificate` nor a `VerifyConnection` of its own, while `Insecure` is not set fails the open with `ErrPostBuildHookDroppedTls`.
