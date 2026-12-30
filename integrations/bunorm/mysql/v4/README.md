# Bun ORM MySQL provider (v4)

MySQL provider for the Melody v4 [`bunorm`](../../v4) integration: it implements [`bunorm.Provider`](../../v4/provider.go) and produces a Bun database handle configured with the MySQL dialect. The module also carries a MySQL-backed implementation of the Melody core [`lock`](https://github.com/precision-soft/melody) contract, built on MySQL advisory locks (`GET_LOCK` / `RELEASE_LOCK`): a drop-in `lock/contract.Locker` for applications that already run a MySQL database through `bunorm` and want a distributed named lock without standing up Redis, described under [Distributed lock](#distributed-lock).

Import path: `github.com/precision-soft/melody/integrations/bunorm/mysql/v4`

## Provider

The same module also ships the MySQL dialect [`Provider`](./provider.go) for the core [`bunorm`](../../v4) registry. [`mysql.NewProvider`](./provider.go) takes one [`ProviderConfig`](./provider_config.go); connection details (`Host`, `Port`, `Database`, `User`, `Password`) are supplied at open time through the [`bunorm.ConnectionParameters`](../../v4/connection_parameters.go) the manager registry passes to `Open`, an empty `Port` dialling `3306`. The provider implements `bunorm.ConnectionParametersValidator`, so `NewManagerRegistry` refuses a `Port` that is not a decimal port from 1 to 65535 at construction, and `Open` refuses one as a configuration error, never as an outage. Pool, timeout and retry tuning lives in its `Pool`, `Timeout` and `Retry` fields, a [`PoolConfig`](./pool_config.go), a [`TimeoutConfig`](./timeout_config.go) and a [`RetryConfig`](./retry_config.go), and its `PostBuildHook` reaches driver options the typed fields do not expose, through the
[`mysql.PostBuildHook`](./post_build_hook.go) signature: the hook is handed the opener's runtime, its context ending at the connect timeout. That runtime is whichever caller's opened the pool, the boot's, a command's or the first request's, and its context ends when the open returns: the hook resolves through the runtime's scope what it needs and keeps the services, never the runtime, and reads nothing scoped to a request. A runtime whose scope is nil is refused naming `ProviderConfig.PostBuildHook` when a hook is set. The TLS session is judged again after the hook, at the open it runs in, not at boot, a nil `TLS` read as the driver resolves the `TLSConfig` name (a name registered with `RegisterTLSConfig` is a session): a hook that leaves no session, a plaintext fallback (`AllowFallbackToPlaintext`, `preferred`) or a session checking no certificate (`InsecureSkipVerify` or `skip-verify` with neither `VerifyPeerCertificate` nor `VerifyConnection`) while `Insecure` is not set fails the
open with `ErrPostBuildHookDroppedTls`.

`ProviderConfig.Dialect` wraps the bun dialect of every database the provider opens, nil for bun's own; see "Several applications with their own keys in one process" in the [encrypt README](../../v4/encrypt/README.md).

The bun database writes every `time.Time` in the zone the driver reads a `DATETIME` back in, UTC unless the `PostBuildHook` sets the driver's `Loc`, so a time comes back as the instant it was written whatever the process's zone; under a `Loc` with daylight saving, the hour that repeats in autumn is ambiguous. A `Loc` bun cannot load by its name, `time.FixedZone` among them, fails the open. With `TIMESTAMP` columns set `time_zone` to `'+00:00'` in the hook's `Params`: under a session zone with daylight saving the server refuses the hour that zone skips. Rows a non-UTC process wrote through an earlier build hold its local wall clock and are corrected once with `CONVERT_TZ(<column>, '<zone>', '+00:00')`, unless that build's hook set `Loc` to the process's zone and this one keeps it; under that hook a column written from UTC values, `time.Now().UTC()`, was read back shifted, and holds UTC.

The open reads the session's `sql_mode` and `autocommit` once and refuses `NO_BACKSLASH_ESCAPES`, under which every backslash bun writes is stored twice, and `autocommit=0`, under which a write outside a transaction is answered as done and undone when its connection closes. Set either in the hook's `Params` where the server's default differs. Keep a strict `sql_mode` and `utf8mb4` tables: a relaxed session cuts or replaces text it cannot store without an error.

```go
provider := mysql.NewProvider(mysql.ProviderConfig{
    Pool:  mysql.PoolConfig{MaxOpenConnections: bound.Of(50)},
    Retry: mysql.RetryConfig{MaxAttempts: bound.Of(5)},
})
```

Because the provider is given values rather than the configuration keys they came from, arming the framework's credential redaction is the application's call: declare the parameter with the parameter registrar's `RegisterSecretParameter`, or declare the `.env` key `Secret` in `ApplicationConfig.EnvironmentKeys`, which marks the parameter it feeds; `MarkParameterSecret` takes a parameter name, never a key. The mark propagates to every parameter whose template reads the secret, so the assembled dsn is redacted with it.

### Defaults

Every limit is a [`bound`](../../../../v4/bound) limit: left out it takes the listed default, `bound.Of(value)` sets it, and `bound.UnlimitedDuration()` / `bound.UnlimitedCount()` lift it where the field admits it. The configuration is resolved once, at `NewProvider`, and a value outside its rule panics there, naming the field (`TimeoutConfig.ConnectTimeout`, for instance), before any database is opened.

| Config          | Field                   | Default | Minimum | Unlimited                                           |
|-----------------|-------------------------|---------|---------|-----------------------------------------------------|
| `PoolConfig`    | `MaxOpenConnections`    | `25`    | `1`     | admitted, no cap                                    |
| `PoolConfig`    | `MaxIdleConnections`    | `5`     | `0`     | admitted, clamped by `database/sql` to the open cap |
| `PoolConfig`    | `ConnectionMaxLifetime` | `5m`    | `1s`    | admitted, never recycled                            |
| `PoolConfig`    | `ConnectionMaxIdleTime` | `1m`    | `1s`    | admitted, never recycled                            |
| `TimeoutConfig` | `ConnectTimeout`        | `10s`   | `1ms`   | refused                                             |
| `TimeoutConfig` | `ReadTimeout`           | `30s`   | `1ms`   | admitted, no deadline                               |
| `TimeoutConfig` | `WriteTimeout`          | `30s`   | `1ms`   | admitted, no deadline                               |
| `RetryConfig`   | `MaxAttempts`           | `3`     | `1`     | refused                                             |
| `RetryConfig`   | `Backoff.Initial`       | `500ms` | `1ms`   | refused; never above `Backoff.Max`                  |
| `RetryConfig`   | `Backoff.Max`           | `5s`    | `1ms`   | refused                                             |
| `RetryConfig`   | `Backoff.Factor`        | `2`     | `1`     | a plain float; below `1` or `NaN` refused           |

`MaxIdleConnections: bound.Of(0)` keeps no idle connection, for a serverless or proxy-pooled database. The connect timeout cannot be lifted: it bounds the dial, and for the connection the open makes also the handshake, the initial `PingContext` and the post-build hook, since a database that never answers must still fail the open. The handshake of a connection the pool opens later is bounded by `ReadTimeout`, or by the caller's context alone where that is lifted.

A left-out `RetryConfig` is the **default retry**, three attempts; a single attempt is written `RetryConfig{MaxAttempts: bound.Of(1)}`. Only transient failures are retried; a non-transient error fails at once. A connection dropped during the authentication exchange (`ErrInvalidConn`) is transient; a certificate verdict is not, whatever words its message quotes. Every terminal failure is journaled through the logger the open is handed and marked as logged, a single attempt's included.

The lock's own release/verify round trips are bounded separately by [`LockerConfig.ReleaseTimeout`](./lock.go): `5s` by default, at least `1ms`, unlimited refused. A release handed a runtime whose context carries an earlier deadline, still ahead, ends at that one, and the session it could not release on is ended, which frees the lock server-side.

### Recognising a duplicate key, and the connection record

[`mysql.IsDuplicateKey(err)`](./mysql_error.go) answers whether `err`, or any error it wraps, is the driver's `*mysql.MySQLError` with number `1062` (`ER_DUP_ENTRY`). A repository uses it to turn a unique key's refusal into its own domain error instead of a 500:

```go
if _, insertErr := database.NewInsert().Model(row).Exec(ctx); nil != insertErr {
    if true == mysql.IsDuplicateKey(insertErr) {
        return ErrUsernameAlreadyExists
    }

    return insertErr
}
```

It says nothing about which key refused; read the key clause of the driver's message when a table carries more than one.

The failed-open errors carry the `SafeContext` of the `ConnectionParameters` the open was handed: the host, the port, the database and the user, with the password left out, so a diagnostic never prints the credential — but for a cancellation before the attempt, which carries no context.

### Opening under a runtime, and opening for migrations

- [`Provider.Open`](./provider.go) is the pooled door of [`bunorm.Provider`](../../v4/provider.go) and opens under the runtime it is handed: a nil runtime, or one carrying no context, is refused before anything is routed, a context already done is refused before the attempt, and the retry sleeps watch the context alongside the clock, so a caller that leaves or a registry that closes reaches a retry loop in flight instead of sleeping through the whole remaining budget. The registry hands the caller's runtime over a context its own close also ends.
- [`Provider.OpenForMigration`](./provider.go) is the migration door of the same contract, under the runtime as `Open` is, and opens the same database with the driver deadlines lifted: `ReadTimeout` and `WriteTimeout` are per-connection settings baked into the connector, sized for request traffic, and a DDL statement that legitimately runs past them is cut mid-statement with "invalid connection", outside any transaction MySQL would roll back. The connect timeout stays armed, the pool is kept to the two connections a sequential migration run needs, and no connection is recycled mid-run.

### Transport security

The host may be an IPv6 literal, bare (`::1`) or in brackets (`[::1]`), with the port configured separately: a bare literal is bracketed before the port is joined, a bracketed one is kept as written, and a scoped literal such as `fe80::1%eth0` is joined the same way without its zone changing. The default verifying TLS config checks the server certificate against the host without the brackets and without the zone, since no certificate carries either.

The provider negotiates a **verified TLS handshake by default**: it builds a `tls.Config` from the system roots, verifies the server certificate against the configured host, and requires TLS 1.2 or higher. A server that speaks no TLS fails the dial rather than falling back to plaintext, and the driver's `skip-verify` spelling — TLS negotiated but the certificate never checked — is not used, because it is trivially machine-in-the-middled.

Two `ProviderConfig` fields shape it:

- `Insecure: true` disables TLS entirely, leaving a plaintext connection. It is the deliberate opt-out for a database reached over a trusted network or one that speaks no TLS — the same field, spelled the same way, as the pgsql provider.
- `TlsConfig` hands the connector a copy of an explicit `*tls.Config` — a pinned server certificate, a client certificate — replacing the default, one per open, so a post-build hook or the driver filling the server name touches no other pool; set beside `Insecure: true`, `NewProvider` refuses both.

```go
/* plaintext, for a trusted network or a server without TLS */
provider := mysql.NewProvider(mysql.ProviderConfig{
    Insecure: true,
})
```

### Where bun's own diagnostics go

Bun reports the developer's declaration mistakes — an unknown struct tag option, an unknown `on_update` or `on_delete` rule on a relation, a query carrying arguments and no placeholders — through a package-level logger of its own. Opening a connection through this provider routes that logger into the application's journal, once per process, so those arrive as `warning` records under the message `bun diagnostic` with the line in the context. Without it they are written to standard error as unstructured text, which a deployment whose journal is a JSON file never sees. The pgsql provider does the same. Bun's logger is one variable for the whole process, so it is set exactly once — but what is set is a forwarder onto a destination every routing REPLACES, so the latest routing wins: a process that builds, closes and rebuilds its application has each lifecycle take the channel back, and a registry's `CloseWithContext` hands back the routing it left live; `bunorm.RouteDiagnostics` routes the
channel by hand. A `nil` logger routes nothing rather than installing a silent destination, and neither does an open refused under an already-cancelled context, so an open handed no journal leaves the channel where the last routing put it — or on standard error, where bun writes when nobody routed at all.

One line does **not** travel that way. When the mysql dialect cannot read the server version it writes

```
can't discover MySQL version: <error>
```

through the **standard library's** default logger, not through bun's, so nothing this provider sets can reach it. Routing it means `log.SetOutput`, which replaces the destination of the standard logger for the whole process — every dependency that logs through it, and your own `log` calls with it. That is the application's decision, not this package's, so if you want it, take it in your composition root:

```go
log.SetOutput(logging.NewStandardErrorLogger(logger, "standard logger").Writer())
```

In practice the line is harmless: bun writes it only after the boot ping has succeeded, the open then returns the database without an error, and no melody record is written for it.

## Distributed lock

```go
import (
    "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
)

/* database is a *bun.DB */
locker := mysql.NewLocker(database, mysql.LockerConfig{})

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

`NewLocker(database, config)` takes the `*bun.DB` handle and a [`LockerConfig`](./lock.go), and implements `lock/contract.Locker`; `CreateLock(name, CreateLockOptions)` returns a `lock/contract.Lock` and a nil error for any ttl. A nil database and a `ReleaseTimeout` outside its rule panic, the latter naming the field.

### Plug-and-play registration

The module registers the locker under the core `lock.ServiceLocker` service name, so handlers resolve it with `lock.LockerMustFromResolver`. `ModuleConfig.Locker` is the locker's configuration: nil registers none, a pointer registers it, and one handed with neither `Database` nor `DatabaseFactory`, or with both, is refused at boot naming the field. `Database` is a pool built before the module registers; `DatabaseFactory` is resolved under the runtime of the first lock acquired and memoized on success, for a pool the bunorm `ManagerRegistry` opens, which the container does not close. A lock's `Acquire` refuses a nil runtime naming `Lock.Acquire`:

```go
app.RegisterModule(mysql.NewModule(mysql.ModuleConfig{Database: database, Locker: &mysql.LockerConfig{}}))
```

```go
app.RegisterModule(mysql.NewModule(mysql.ModuleConfig{
    DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        return registry.Database(runtimeInstance, "primary")
    },
    Locker: &mysql.LockerConfig{},
}))
```

The configuration is resolved at the registration, so a refused `ReleaseTimeout` panics at the wiring, not at the first lock.

### Semantics

- **Try-acquire only.** `Acquire` issues `SELECT GET_LOCK(?, 0)` — a non-blocking attempt that returns immediately, consistent with the in-memory and Redis backends. A failed acquisition returns `(false, nil)`, not an error.
- **Names carry a namespace.** A user-level lock is server-wide, so every name is asked for as `<namespace>:<name>`, folded within MySQL's 64 characters: [`LockerConfig.Namespace`](./lock.go), left empty the schema the lock's connection is on, read at its first acquire. Two applications on one server, each on its own schema, do not exclude each other under one name; lockers that must exclude each other across schemas declare the same `Namespace`. A third-major process asks for the bare name, so it and a fourth-major one do not exclude each other during a rolling upgrade.
- **Names fold by case.** MySQL compares user-level lock names without case, so two names that differ only by letter case are one lock on this backend and two on the pgsql and rueidis ones; name locks in one case.
- **Session-pinned.** Each held lock owns a dedicated `*sql.Conn` that is pinned for the lifetime of the lock. MySQL advisory locks are scoped to the connection that took them, so `Release` (`SELECT RELEASE_LOCK(?)`) and the ownership check run on that same connection, which is then closed and returned to the pool. A release the server answers `0` (another session holds the lock) or `NULL` (nobody does), a proxy having moved the session, ends that session rather than pooling it and answers an error, as the PostgreSQL locker does for its `false`.
- **Reentrant within a `Lock`.** Calling `Acquire` again on a lock that is already held re-verifies ownership first — it issues `SELECT IS_USED_LOCK(?) = CONNECTION_ID()` on the pinned connection (on a fresh, bounded context, so a cancelled request context cannot look like a lost lock) and returns `(true, nil)` when it still holds the lock. If the session answers that it no longer holds the lock, or the pinned connection is dead — MySQL released the lock together with the session — the pinned connection is dropped and a fresh one re-acquires, instead of falsely reporting the lost lock as still held. A probe that fails on a session still alive is read as still held: a `GET_LOCK` lives exactly as long as its session, so releasing on a stalled answer would admit a second holder into the exclusive section.
- **No TTL.** MySQL advisory locks are connection-lifetime: they do not auto-expire. The `CreateLockOptions.Ttl` passed to `CreateLock` is a limit the locker ignores, every state of it admitted, as are the `RefreshOptions` of its `Refresh`, and is **not** honored as an expiry; `bound.UnlimitedDuration()` is the honest spelling — the lock is released by `Release` or when its connection drops (e.g. the process dies). For TTL-based auto-expiry, use the Redis backend in [`integrations/rueidis/v4`](../../../rueidis/v4). A session lock is not a shared lease: the locker does not answer `lockcontract.SharedLeaseLocker`, and the cron tick dedup warns over it.
- **`Refresh` verifies ownership.** Because there is nothing to extend, `Refresh` instead confirms the lock is still held on its connection via `SELECT IS_USED_LOCK(?) = CONNECTION_ID()` and returns a "lock is no longer held" error if the lease was lost — matching the lost-lock signal of the in-memory and Redis backends.

See the core [`LOCK.md`](../../../../v4/.documentation/package/LOCK.md) package documentation for the contract and backend comparison.
