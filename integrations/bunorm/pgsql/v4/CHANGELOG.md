# Changelog

All notable changes to `precision-soft/melody/integrations/bunorm/pgsql/v4` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `provider_config.go`: `ProviderConfig.Dialect` wraps the bun dialect every database of the provider is opened over, for the `BindDialect` of an encrypt module; a wrapper that answers nil fails the open.

## [v4.0.0-rc.1] - 2026-12-15 - First Release Candidate of the Fourth Major

The first release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.1`. Its API is frozen from this release: until `v4.0.0` a change to it is a defect repair.

### Added

- `provider.go`, `pgsql_error.go`: `Provider.ProbeConnection`, the `bunorm.ConnectionProber` the read/write splitter requires of a replica's provider: one connection dialled outside the pool over the connector the pool was opened with, its TLS session and post-build hook included, pinged and closed under the probe's bound; a server refusing that connection at its cap, SQLSTATE 53300 (`too_many_connections`: `max_connections`, a role's or a database's connection limit), is answered under `bunorm.ErrProbeInconclusive`, so the splitter does not mark a replica whose pool still serves.
- `provider_config.go`, `provider.go`: **Behavioural change**: the TLS session is judged again after `PostBuildHook`: a hook that leaves the connection without one, or with a session checking no certificate (`InsecureSkipVerify` with neither `VerifyPeerCertificate` nor `VerifyConnection`), while `Insecure` is not set fails the open with the new `ErrPostBuildHookDroppedTls`; `Insecure` is the door of a plaintext connection.
- `provider.go`, `pgsql_error.go`: `Provider.IsConnectionFailure`, the read/write splitter's reading of the SQLSTATE class 08 and of 57P01, 57P02 and 57P03, the states a server gives a session it ends or refuses, as a connection failure.
- `module.go`, `database_source.go`: `ModuleConfig.DatabaseFactory`, resolved under the runtime of the first lock acquired and memoized on success, for a pool the bunorm `ManagerRegistry` opens; with `Locker` set exactly one of `Database` and `DatabaseFactory` is required, both refused naming `ModuleConfig.DatabaseFactory`.
- `provider.go`: `Provider.ValidateConnectionParameters`, so `NewManagerRegistry` refuses at construction an empty `User` and a `Port` that is not a decimal port from 1 to 65535.
- This major includes every change of the third major up to v3.3.0; that history is in the third major's changelog.
- `provider_config.go`: `ProviderConfig`, the one struct a provider is built from, `Pool`, `Timeout`, `Retry`, `PostBuildHook`, `Insecure` and `TlsConfig`, its zero value the default.
- `lock.go`: `LockerConfig`, the one struct a locker is built from, `ReleaseTimeout` 5s when left out, at least 1ms, unlimited refused; `ModuleConfig.Locker` hands it from the module.
- `module.go`: the module's name is the exported constant `ModuleName`, so an application names it as a constant.

### Changed

- **Behavioural change**: `Open` refuses a host carrying a colon that is not an IPv6 literal, `db:3306`, under `bunorm.ErrConnectionHostIsInvalid` as a configuration error, where it was bracketed as an IPv6 literal, its failed lookup filed under `ErrDatabaseUnreachable`.
- **Breaking** — `go.mod`: the module requires go 1.26, its go directive raised from `1.25.0` to `1.26.0`, the floor the whole fourth major declares; a consumer builds it with Go 1.26 or later.
- `go.mod`: requires `github.com/jackc/pgx/v5` v5.9.2, the first release no Go vulnerability advisory names, for the live tests that run the encrypt `Migrator` on pgx beside bun's `pgdriver`; no package of the module imports it. `golang.org/x/text` is v0.41.0 and `golang.org/x/sync` v0.22.0, the first `x/text` release no Go vulnerability advisory names, since pgx reaches it.
- the typed-nil checks read `exception.IsNil` of the framework in place of the module's own copy; the behaviour is unchanged.
- **Behavioural change** — `provider.go`: the database `Open` answers carries `*pgdialect.Dialect` itself, where a wrapper with the same default schema hid it from a type assertion. See `UPGRADE.md`.
- **Breaking** — `post_build_hook.go`, `provider.go`, `README.md`: `PostBuildHook` takes the runtime first, `func(runtimeInstance, connector) error`, handed the opener's runtime over a context ending at the connect timeout and done once the open returns, where it took a bare `context.Context`; with a hook set, `Open` and `OpenForMigration` refuse a runtime whose scope is nil as an error naming `runtimeInstance` and `ProviderConfig.PostBuildHook`.
- **Breaking** — `lock.go`, `README.md`: `Locker.CreateLock(name, lockcontract.CreateLockOptions)` and the lock's `Refresh(runtimeInstance, lockcontract.RefreshOptions)` take the fourth major's options structs, both ignored by a session lock as the ttl was.
- `lock.go`, `README.md`: the locker's GoDoc and the readme say a session lock is not a shared lease: the locker does not answer `lockcontract.SharedLeaseLocker`, and the cron tick dedup warns over it.
- **Breaking** — `module.go`, `service_resolver.go`: `ModuleConfig.Locker` is a `*LockerConfig`, nil registering no locker and a pointer registering it, one handed with a nil database refused at `RegisterServices` naming `ModuleConfig.Locker`; `AsLocker`, the refusal of a locker configuration with the locker off, the exported `RegisterLockerService` and `ServiceRegistrar` are removed, the module being the door.
- **Breaking** — `provider.go`: `Open` and `OpenForMigration` refuse a typed-nil logger as `pgsql provider logger is a typed nil`, naming `pgsql.Provider.Open.logger`, where it read as the emergency logger; a nil logger is still the emergency logger.
- **Breaking** — `lock.go`: `CreateLock` answers `(lockcontract.Lock, error)`, a nil error for any ttl.
- **Breaking** with the framework: the fourth major's runtime is read from `v4/container/contract` and built through `v4/container/runtime`, a runtime resolving through its scope only; `runtime.New` and `Runtime.Container()` are gone. See the framework's `UPGRADE.md`.
- **Breaking** — `provider.go`: `NewProvider` refuses `Insecure: true` beside a non-nil `TlsConfig`, naming both fields, where `TlsConfig` won in silence.
- **Breaking** — `provider.go`: `Open(runtimeInstance, parameters, logger)` and `OpenForMigration(runtimeInstance, parameters, logger)` take the runtime first and open under its context, the bodies of the removed `OpenContext` and `OpenForMigrationContext`; a nil runtime, a typed nil and one carrying no context are refused with "the runtime is nil or carries no context" before bun's diagnostics are routed, where a nil context read as `context.Background()`. The refusal before the attempt and the one cutting a retry's backoff carry the context's cause with the cancellation under it, so `errors.Is` matches a cause set through `WithCancelCause` and `context.Canceled` alike.
- **Breaking** — `provider.go`: `NewProvider` takes one `ProviderConfig`, resolved once, a limit outside its rule panicking naming the field before any database is opened; `ProviderOption`, `WithPoolConfig`, `WithTimeoutConfig`, `WithRetryConfig`, `WithPostBuildHook`, `WithInsecure` and `WithTlsConfig` are removed.
- **Breaking** — `pool_config.go`, `timeout_config.go`, `retry_config.go`: the fields are `bound` limits, absent for the default: pool 50 / 25, lifetime 5m and idle time 1m at least 1s; connect 5s, read and write 30s, at least 1ms; retry 3 attempts at least 1, 500ms and 5s at least 1ms. Unlimited is `bound.UnlimitedCount()` / `bound.UnlimitedDuration()`, admitted on the pool and on the read and write deadlines, refused on the connect timeout and every retry field; `MaxIdleConnections: bound.Of(0)` keeps no idle connection; `BackoffMultiplier` 0 the default 2, below 1 or NaN refused where it fell back to 2; a delay under 1ms refused where it was raised to 1ms. `DefaultPoolConfig`, `NewPoolConfig`, `DefaultTimeoutConfig`, `NewTimeoutConfig`, `DefaultRetryConfig`, `NewRetryConfig` and `Unlimited` are removed, and so is `NewTimeoutConfigWithDeadlines`, the name the third major gave the three-duration form.
- **Behavioural change** — `provider.go`: a left-out `RetryConfig` is the default retry, three attempts, where an absent one made a single attempt; `RetryConfig{MaxAttempts: bound.Of(1)}` is the single attempt, and it journals its terminal failure and marks it logged as the last attempt of a retry does. An empty `ConnectionParameters.Port` dials 5432.
- **Breaking** — `lock.go`, `service_resolver.go`: `NewLocker` takes the database and a `LockerConfig`, a `ReleaseTimeout` outside its rule panicking naming the field where a non-positive one took 5s; `LockerOption` and `WithLockReleaseTimeout` are removed.
- **Breaking** — `connection_config.go`: `ConnectionConfig`, `NewConnectionConfig` and the five getters are removed; the provider reads the `bunorm.ConnectionParameters` it is handed, and the failed-open errors carry its `SafeContext`, the pool and the deadlines named as `unlimited` or the value.
- **Breaking** — `lock.go`: `Locker.CreateLock` and the lock's `Refresh` take the ttl as a `bound.Duration`, the fourth major's lock contract form; the session lock still ignores it, every state admitted, `bound.UnlimitedDuration()` its honest spelling.
- `provider.go`: the log records are built through `exception.LogContext(err, exception.LogContextOptions{...})`, the fourth major's form, which takes the extra context in a struct; nothing of this module's own surface changes.
- **Breaking** — `retry_config.go`: `RetryConfig.InitialDelay`, `MaxDelay` and `BackoffMultiplier` are one `RetryConfig.Backoff bound.Backoff` (500ms, 5s, 2), resolved by `bound.ResolveBackoff` and refused naming `RetryConfig.Backoff.<field>`; a `Max` below `Initial` is refused where the first wait was capped; the open retry waits `ResolvedBackoff.Delay(attempt)`, the sequence on the defaults unchanged.

### Fixed

- `lock.go`: `Acquire` on a held lock and `Refresh` ask the pinned session whether it still holds the advisory lock in `pg_locks`, so a session alive but no longer holding it, after `pg_advisory_unlock_all` or behind a transaction-pooling proxy, is ended and the lock taken afresh, or the refresh fails with `lock is no longer held`, where a ping answered it held; the README's Reentrant and Refresh lines follow.
- `lock.go`: the release after a failed `pg_try_advisory_lock` unlocks only when the session holds the lock and returns a session that answers to the pool, where a healthy session that never took the lock was discarded after a server warning; the check parenthesises the key halves before their casts, since the driver writes a negative half inline and `-1::oid` reads as a minus applied to an oid, which refused the statement and discarded the session for every name with a negative half.
- `OpenForMigration` refuses a typed-nil logger naming `pgsql.Provider.OpenForMigration.logger`, where the refusal named the `Open` it delegates to.
- `ProviderConfig.TlsConfig` reaches the connector as a copy per open, the host filled in as its `ServerName` when it verifies and names none, where a configuration carrying only roots or a client certificate failed every open (`either ServerName or InsecureSkipVerify must be specified`) and a post-build hook changing the session changed the caller's shared configuration under every pool.
- `database_source.go`: the acquires waiting on a lock database factory that panicked receive the panic value in their refusal's context and, an error value, as its cause, where they received `pgsql lock database factory panicked` alone; a factory that leaves its goroutine through Go's Goexit refuses them with `pgsql lock database factory left its goroutine without returning` and lets the goroutine leave, where it told them it panicked with `<nil>` and raised a nil-panic error.
- `provider.go`: a certificate verdict (`tls.CertificateVerificationError`, `x509.HostnameError`, `x509.UnknownAuthorityError`, `x509.CertificateInvalidError`) is classified before the message markers, so a certificate naming a host such as `timeout.internal` is refused at once, not retried and filed under `bunorm.ErrDatabaseUnreachable`.
- `README.md`: the rueidis link points at its fourth major; `Refresh` is said to fail on any failed ping, a timed-out one included, discarding the session; the samples follow the project style.
- `database_source.go`: the locker's `DatabaseFactory` runs one resolution at a time without holding a lock across it: an acquire arriving meanwhile shares its answer, a refusal included, or leaves when its own context ends, and one whose opener left by its own cancellation opens again under its own, where each waiting acquirer ran a full open in turn behind a mutex, deaf to its context, so a database down at start cost every concurrent acquire the whole open budget one after another.
- `provider.go`: an open is filed as cancelled by the caller only when the caller's context has ended, where a `PostBuildHook` answering a `context.Canceled` from a context of its own was filed so, at warning and never retried; it is now the hook's failure, recorded at error as a non-transient one. A cancellation during the retry sleep records the cancellation as its `cause`, the failed open's message and cause chain kept under `lastOpenError`, `lastOpenCause`, `lastOpenCauseChain` and `lastOpenCauseContextChain`, where the open's `cause` and `causeChain` stood in for it.
- `lock.go`: `Acquire` refuses a nil or typed-nil runtime naming `Lock.Acquire`, where it panicked.
- `provider.go`: `Open` refuses a `Port` that is not a decimal port from 1 to 65535 as a configuration error, where it reached the dialer as a host lookup, was retried through the budget and was filed under `bunorm.ErrDatabaseUnreachable`; the transient classification's GoDoc sits on its function.
- `lock.go`: a `pg_advisory_unlock` the server answers `false`, a session that does not hold the lock, as behind a proxy pooling by transaction, fails the release and ends the session, where the answer was discarded, `Release` answered nil and the lock stayed held by the pooled session.
- `lock.go`: `Release` ends at the earlier of the locker's `ReleaseTimeout` and the deadline of the runtime it is handed while that one is still ahead, on that runtime's context without its cancellation, where it released on a detached budget of its own, so a `RunExclusive` or `LeaderGate` release budget shorter than the locker's was a stall of the locker's; a release cut by either deadline ends the session, which frees the lock server-side, and names `releaseTimeout` and `deadline`.
- provider: a post-build hook's error whose `Unwrap` chain reaches itself no longer holds the open that classifies it.
- pgsql: `IsDuplicateKey` returns on an error whose `Unwrap` chain reaches itself.

### Security

- `go.mod`: `golang.org/x/crypto` v0.52.0 and `go.opentelemetry.io/otel` v1.41.0, past the versions the advisories name. None of them reached code this module calls.
- `go.mod`: `golang.org/x/crypto` is raised from `v0.52.0` to `v0.59.0`, the first tagged version that fixes GO-2026-6303, GO-2026-5932, GO-2026-6354 and GO-2026-6355, and `go.opentelemetry.io/otel` with `otel/trace` from `v1.41.0` to `v1.47.0`, the one that fixes GO-2026-5158, GO-2026-6974 and GO-2026-6975; both versions require go 1.26, which the module now declares, and `golang.org/x/sys`, `golang.org/x/text` and `golang.org/x/sync` follow to `v0.50.0`, `v0.44.0` and `v0.25.0`, the versions they require. The module-level vulnerability baseline holds no row of this module.

### Documentation

- `README.md`: `NewLocker`'s refusals of a nil database and an out-of-rule `ReleaseTimeout`; the GoDoc keeps one short line. The readme also documents `IsDuplicateKey`, and the GoDoc of the module, provider, timeout and lock declarations keeps one short line.

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/bunorm/pgsql/v4.0.0-rc.1...HEAD

[v4.0.0-rc.1]: https://github.com/precision-soft/melody/releases/tag/integrations/bunorm/pgsql/v4.0.0-rc.1
