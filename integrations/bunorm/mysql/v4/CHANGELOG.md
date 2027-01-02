# Changelog

All notable changes to `precision-soft/melody/integrations/bunorm/mysql/v4` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `provider_config.go`: `ProviderConfig.Dialect` wraps the bun dialect every database of the provider is opened over, for the `BindDialect` of an encrypt module; a wrapper that answers nil fails the open.

## [v4.0.0-rc.2] - 2027-01-06 - Second Release Candidate of the Fourth Major

The second release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.2`. Its API stays frozen: until `v4.0.0` a change to it is a defect repair or a listed freeze exception.

### Fixed

- `provider.go`: a `PostBuildHook` that sets the driver's `Loc`, the setting that made times right under the third major, no longer shifts every time by the offset at each save: bun writes in the location the driver reads. A `Loc` bun cannot load by its name fails the open.
- `provider.go`: **Behavioural change**: `Open` refuses a session whose `sql_mode` holds `NO_BACKSLASH_ESCAPES`, where bun stored every backslash twice and an audit entry or an outbox header as broken JSON, and one with `autocommit` off, where a write outside a transaction was answered as done and lost. Set either in the hook's `Params`.
- `mysql_error.go`: `Provider.IsConnectionFailure`, and `ManagerRegistry.MarkOutage` through it, returns on an error whose `Unwrap` chain reaches itself.
- `mysql_error.go`: `Provider.IsConnectionFailure` reads error 1053, `Server shutdown in progress`, as a connection failure, so a statement a stopping server refuses is marked an outage and answered 503, and asks the read/write splitter for a ping of the replica, as the `pgsql` provider's 57P01 does.

### Documentation

- `README.md`, `timeout_config.go`: `ConnectTimeout` bounds the handshake of the opening connection alone; a later one is bounded by `ReadTimeout`.

## [v4.0.0-rc.1] - 2026-12-15 - First Release Candidate of the Fourth Major

The first release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.1`. Its API is frozen from this release: until `v4.0.0` a change to it is a defect repair.

### Added

- `provider.go`, `mysql_error.go`: `Provider.ProbeConnection`, the `bunorm.ConnectionProber` the read/write splitter requires of a replica's provider: one connection dialled outside the pool over the connector the pool was opened with, its TLS session and post-build hook included, pinged and closed under the probe's bound; a server refusing that connection at its cap, error 1040 (`max_connections`) or 1203 (`max_user_connections`), is answered under `bunorm.ErrProbeInconclusive`, so the splitter does not mark a replica whose pool still serves.
- `lock.go`: **Behavioural change**: `LockerConfig.Namespace` is put before every lock name the server is asked for, `<namespace>:<name>` folded within MySQL's 64 characters, and left empty is the schema the lock's connection is on, read at its first acquire, so two applications on one server, each on its own schema, no longer exclude each other under one name, as `GET_LOCK` is server-wide; lockers that must exclude each other across schemas declare the same `Namespace`.
- `provider_config.go`, `provider.go`: **Behavioural change**: the TLS session is judged again after `PostBuildHook`: a hook that leaves the connection without one, or with `AllowFallbackToPlaintext`, a nil `TLS` read through the driver's resolution of its `TLSConfig` name, or with a session checking no certificate (`InsecureSkipVerify` or `skip-verify` with neither `VerifyPeerCertificate` nor `VerifyConnection`), while `Insecure` is not set fails the open with the new `ErrPostBuildHookDroppedTls`; `Insecure` is the door of a plaintext connection.
- `provider.go`, `mysql_error.go`: `Provider.IsConnectionFailure`, the read/write splitter's reading of `ErrInvalidConn`, the driver's answer on a connection it found broken mid-query, as a connection failure.
- `module.go`, `database_source.go`: `ModuleConfig.DatabaseFactory`, resolved under the runtime of the first lock acquired and memoized on success, for a pool the bunorm `ManagerRegistry` opens; with `Locker` set exactly one of `Database` and `DatabaseFactory` is required, both refused naming `ModuleConfig.DatabaseFactory`.
- `provider.go`: `Provider.ValidateConnectionParameters`, so `NewManagerRegistry` refuses at construction a `Port` that is not a decimal port from 1 to 65535.
- This major includes every change of the third major up to v3.2.0; that history is in the third major's changelog.
- `provider_config.go`: `ProviderConfig`, the one struct a provider is built from, `Pool`, `Timeout`, `Retry`, `PostBuildHook`, `Insecure` and `TlsConfig`, its zero value the default.
- `lock.go`: `LockerConfig`, the one struct a locker is built from, `ReleaseTimeout` 5s when left out, at least 1ms, unlimited refused; `ModuleConfig.Locker` hands it from the module.
- `module.go`: the module's name is the exported constant `ModuleName`, so an application names it as a constant.

### Changed

- **Behavioural change**: `Open` builds the bun dialect with `mysqldialect.WithTimeLocation("UTC")`, so every time is written in UTC, the audit trail's and the application's alike, the zone the driver reads a `DATETIME` back in, where a non-UTC process wrote its local wall clock and read it back shifted; rows written so by an earlier build are corrected once with `CONVERT_TZ(<column>, '<zone>', '+00:00')`. See the framework's `UPGRADE.md`.
- **Behavioural change**: `Open` refuses a host carrying a colon that is not an IPv6 literal, `db:3306`, under `bunorm.ErrConnectionHostIsInvalid` as a configuration error, where it was bracketed as an IPv6 literal, its failed lookup filed under `ErrDatabaseUnreachable`.
- **Breaking** — `go.mod`: the module requires go 1.26, its go directive raised from `1.25.0` to `1.26.0`, the floor the whole fourth major declares; a consumer builds it with Go 1.26 or later.
- the typed-nil checks read `exception.IsNil` of the framework in place of the module's own copy; the behaviour is unchanged.
- **Breaking** — `post_build_hook.go`, `provider.go`, `README.md`: `PostBuildHook` takes the runtime first, `func(runtimeInstance, driverConfig) error`, handed the opener's runtime over a context ending at the connect timeout and done once the open returns, where it took a bare `context.Context`; with a hook set, `Open` and `OpenForMigration` refuse a runtime whose scope is nil as an error naming `runtimeInstance` and `ProviderConfig.PostBuildHook`.
- **Breaking** — `lock.go`, `README.md`: `Locker.CreateLock(name, lockcontract.CreateLockOptions)` and the lock's `Refresh(runtimeInstance, lockcontract.RefreshOptions)` take the fourth major's options structs, both ignored by a session lock as the ttl was.
- `lock.go`, `README.md`: the locker's GoDoc and the readme say a session lock is not a shared lease: the locker does not answer `lockcontract.SharedLeaseLocker`, and the cron tick dedup warns over it.
- **Breaking** — `module.go`, `service_resolver.go`: `ModuleConfig.Locker` is a `*LockerConfig`, nil registering no locker and a pointer registering it, one handed with a nil database refused at `RegisterServices` naming `ModuleConfig.Locker`; `AsLocker`, the refusal of a locker configuration with the locker off, the exported `RegisterLockerService` and `ServiceRegistrar` are removed, the module being the door.
- **Breaking** — `provider.go`: `Open` and `OpenForMigration` refuse a typed-nil logger as `mysql provider logger is a typed nil`, naming `mysql.Provider.Open.logger`, where it read as the emergency logger; a nil logger is still the emergency logger.
- **Breaking** — `lock.go`: `CreateLock` answers `(lockcontract.Lock, error)`, a nil error for any ttl.
- **Breaking** with the framework: the fourth major's runtime is read from `v4/container/contract` and built through `v4/container/runtime`, a runtime resolving through its scope only; `runtime.New` and `Runtime.Container()` are gone. See the framework's `UPGRADE.md`.
- **Breaking** — `provider.go`: `NewProvider` refuses `Insecure: true` beside a non-nil `TlsConfig`, naming both fields, where `TlsConfig` won in silence.
- **Breaking** — `provider.go`: `Open(runtimeInstance, parameters, logger)` and `OpenForMigration(runtimeInstance, parameters, logger)` take the runtime first and open under its context, the bodies of the removed `OpenContext` and `OpenForMigrationContext`; a nil runtime, a typed nil and one carrying no context are refused with "the runtime is nil or carries no context" before bun's diagnostics are routed, where a nil context read as `context.Background()`. The refusal before the attempt and the one cutting a retry's backoff carry the context's cause with the cancellation under it, so `errors.Is` matches a cause set through `WithCancelCause` and `context.Canceled` alike.
- **Breaking** — `provider.go`: `NewProvider` takes one `ProviderConfig`, resolved once, a limit outside its rule panicking naming the field before any database is opened; `ProviderOption`, `WithPoolConfig`, `WithTimeoutConfig`, `WithRetryConfig`, `WithPostBuildHook`, `WithInsecure` and `WithTlsConfig` are removed.
- **Breaking** — `pool_config.go`, `timeout_config.go`, `retry_config.go`: the fields are `bound` limits, absent for the default: pool 25 / 5, lifetime 5m and idle time 1m at least 1s; connect 10s, read and write 30s, at least 1ms; retry 3 attempts at least 1, 500ms and 5s at least 1ms. Unlimited is `bound.UnlimitedCount()` / `bound.UnlimitedDuration()`, admitted on the pool and on the read and write deadlines, refused on the connect timeout and every retry field; `MaxIdleConnections: bound.Of(0)` keeps no idle connection; `BackoffMultiplier` 0 the default 2, below 1 or NaN refused where it fell back to 2; a delay under 1ms refused where it was raised to 1ms. `DefaultPoolConfig`, `NewPoolConfig`, `DefaultTimeoutConfig`, `NewTimeoutConfig`, `DefaultRetryConfig`, `NewRetryConfig` and `Unlimited` are removed.
- **Behavioural change** — `provider.go`: a left-out `RetryConfig` is the default retry, three attempts, where an absent one made a single attempt; `RetryConfig{MaxAttempts: bound.Of(1)}` is the single attempt, and it journals its terminal failure and marks it logged as the last attempt of a retry does. An empty `ConnectionParameters.Port` dials 3306.
- **Breaking** — `lock.go`, `service_resolver.go`: `NewLocker` takes the database and a `LockerConfig`, a `ReleaseTimeout` outside its rule panicking naming the field where a non-positive one took 5s; `LockerOption` and `WithLockReleaseTimeout` are removed.
- **Breaking** — `connection_config.go`: `ConnectionConfig`, `NewConnectionConfig` and the five getters are removed; the provider reads the `bunorm.ConnectionParameters` it is handed, and the failed-open errors carry its `SafeContext`, the pool and the deadlines named as `unlimited` or the value.
- **Breaking** — `lock.go`: `Locker.CreateLock` and the lock's `Refresh` take the ttl as a `bound.Duration`, the fourth major's lock contract form; the session lock still ignores it, every state admitted, `bound.UnlimitedDuration()` its honest spelling.
- `provider.go`: the log records are built through `exception.LogContext(err, exception.LogContextOptions{...})`, the fourth major's form, which takes the extra context in a struct; nothing of this module's own surface changes.
- **Breaking** — `retry_config.go`: `RetryConfig.InitialDelay`, `MaxDelay` and `BackoffMultiplier` are one `RetryConfig.Backoff bound.Backoff` (500ms, 5s, 2), resolved by `bound.ResolveBackoff` and refused naming `RetryConfig.Backoff.<field>`; a `Max` below `Initial` is refused where the first wait was capped; the open retry waits `ResolvedBackoff.Delay(attempt)`, the sequence on the defaults unchanged.

### Fixed

- `lock.go`: `Release` reads `SELECT RELEASE_LOCK(?)`, and a session that does not hold the lock, `0` or `NULL`, a proxy having moved it, is ended rather than pooled and the release answers an error, as the PostgreSQL locker does, where `DO RELEASE_LOCK(?)` discarded the answer and returned `nil`.
- `OpenForMigration` refuses a typed-nil logger naming `mysql.Provider.OpenForMigration.logger`, where the refusal named the `Open` it delegates to.
- `ProviderConfig.TlsConfig` reaches the driver as a copy per open, where a post-build hook changing the session, or the driver filling its server name, changed the caller's shared configuration under every pool.
- `database_source.go`: the acquires waiting on a lock database factory that panicked receive the panic value in their refusal's context and, an error value, as its cause, where they received `mysql lock database factory panicked` alone; a factory that leaves its goroutine through Go's Goexit refuses them with `mysql lock database factory left its goroutine without returning` and lets the goroutine leave, where it told them it panicked with `<nil>` and raised a nil-panic error.
- `provider.go`: an open whose connection the server or a proxy dropped during the authentication exchange, `ErrInvalidConn` from the driver, is transient, retried and on the last attempt filed under `bunorm.ErrDatabaseUnreachable`, so a read/write splitter serves the primary in place of the replica, where it was a refusal; a certificate verdict (`tls.CertificateVerificationError`, `x509.HostnameError`, `x509.UnknownAuthorityError`, `x509.CertificateInvalidError`) is classified before the message markers, so a certificate naming a host such as `timeout.internal` is refused at once, not retried and filed unreachable.
- `README.md`: titled after the provider and opening with it, the locker under its own `Distributed lock` section, as the pgsql twin; the diagnostics paragraph names `CloseWithContext` and `bunorm.RouteDiagnostics`, where it named a registry `SetLogger` the fourth major does not have; the rueidis link points at its fourth major; the samples follow the project style.
- `database_source.go`: the locker's `DatabaseFactory` runs one resolution at a time without holding a lock across it: an acquire arriving meanwhile shares its answer, a refusal included, or leaves when its own context ends, and one whose opener left by its own cancellation opens again under its own, where each waiting acquirer ran a full open in turn behind a mutex, deaf to its context, so a database down at start cost every concurrent acquire the whole open budget one after another.
- `provider.go`: an open is filed as cancelled by the caller only when the caller's context has ended, where a `PostBuildHook` answering a `context.Canceled` from a context of its own was filed so, at warning and never retried; it is now the hook's failure, recorded at error as a non-transient one. A cancellation during the retry sleep records the cancellation as its `cause`, the failed open's message and cause chain kept under `lastOpenError`, `lastOpenCause`, `lastOpenCauseChain` and `lastOpenCauseContextChain`, where the open's `cause` and `causeChain` stood in for it.
- `lock.go`: `Acquire` refuses a nil or typed-nil runtime naming `Lock.Acquire`, where it panicked.
- `provider.go`: `Open` refuses a `Port` that is not a decimal port from 1 to 65535 as a configuration error, where it reached the dialer as a host lookup, was retried through the budget and was filed under `bunorm.ErrDatabaseUnreachable`; the transient classification's GoDoc sits on its function.
- `lock.go`: `Release` ends at the earlier of the locker's `ReleaseTimeout` and the deadline of the runtime it is handed while that one is still ahead, on that runtime's context without its cancellation, where it released on a detached budget of its own, so a `RunExclusive` or `LeaderGate` release budget shorter than the locker's was a stall of the locker's; a release cut by either deadline ends the session, which frees the lock server-side, and names `releaseTimeout` and `deadline`.
- provider: a post-build hook's error whose `Unwrap` chain reaches itself no longer holds the open that classifies it.
- mysql: `IsDuplicateKey` returns on an error whose `Unwrap` chain reaches itself.

### Security

- `go.mod`: `filippo.io/edwards25519` v1.1.1, past the version the advisory names. It did not reach code this module calls.
- `go.mod`: `golang.org/x/mod` is raised from `v0.33.0` to `v0.40.0`, the version that fixes GO-2026-6179 and GO-2026-6180, and `golang.org/x/sys` from `v0.41.0` to `v0.44.0`, the one that fixes GO-2026-5024; `github.com/joho/godotenv`, which the module's build needs with the workspace off, is listed.

### Documentation

- the long GoDoc of `ModuleConfig`, `PostBuildHook`, `LockerConfig.ReleaseTimeout`, `LockerConfig.Namespace` and `ErrPostBuildHookDroppedTls` keeps one short line, the contract staying in `README.md`.

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v4.0.0-rc.2...HEAD

[v4.0.0-rc.2]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v4.0.0-rc.1...integrations/bunorm/mysql/v4.0.0-rc.2

[v4.0.0-rc.1]: https://github.com/precision-soft/melody/releases/tag/integrations/bunorm/mysql/v4.0.0-rc.1
