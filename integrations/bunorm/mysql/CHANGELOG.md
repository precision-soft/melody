# Changelog

All notable changes to `precision-soft/melody/integrations/bunorm/mysql` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v1.2.3] - 2026-12-10 - Dependency Advisory

### Security

- `go.mod`: `filippo.io/edwards25519` v1.1.1, raised from v1.1.0, the indirect requirement of `github.com/go-sql-driver/mysql`, past GO-2026-4503.

## [v1.2.2] - 2026-11-06 - Bounded Error Chain Search

### Fixed

- provider: a post-build hook's error whose `Unwrap` chain reaches itself no longer holds the open that classifies it.
- mysql: `IsDuplicateKey` returns on an error whose `Unwrap` chain reaches itself.

## [v1.2.1] - 2026-10-19 - IPv6 Host Joining, Pinged First Connection, Refused Empty Host and Backoff Floor

### Changed

- documentation: the readme documents `IsDuplicateKey`, which answers whether an error, or one it wraps, is the driver's duplicate key refusal (1062), and `ConnectionConfig` with `NewConnectionConfig`, the record whose `SafeContext` carries every failed open without the password, both published with no line in the readme; the third major's binding now documents them.

### Fixed

- the IPv6 host: a bare literal dials the host it names, a host carrying a colon bracketed unless it already is, a host name and an IPv4 literal joined as before, where the address joined as `host:port` made `::1` into `::1:3306` and go-sql-driver re-joined it into `[::1:3306]:3306`, a host that does not exist, dialled through the whole retry budget under "database connection failed after max retry attempts" with nothing naming the malformed address, only `[::1]` working; the default verifying TLS config verifies the host without brackets or zone, so `[::1]` and `fe80::1%eth0`, which the dialer reaches, can be verified, no certificate carrying brackets or a zone.
- the first connection is established by a ping under the connect timeout and the caller's context before bun is handed the pool, the dialect query running over it, where bun's dialect query dialled it with no context, so a peer that accepted the connection and never sent the server greeting blocked `OpenForMigration` for ever, its pool lifting the read deadline, and held the request pool's open for its whole read deadline; a healthy server sees no difference.
- documentation: the README says how the host is joined with the port: an IPv6 literal bare or in brackets, a bare one bracketed, a bracketed one kept, a scoped literal keeping its zone.
- an empty host is refused by name before the driver configuration is built, where the address `:port` the driver made from it is the local system to a dialer, so a host left unset connected the application to whatever listened on that port on its own machine, with the configured credentials and the dialect handshake, instead of failing; the database and the user are left to the server, which refuses an empty one by name, and an empty password stays a legitimate value.
- the retry backoff has a floor of one millisecond, applied to the initial delay and to the ceiling, where the guards refused only a non-positive delay and left one nanosecond as the smallest wait an operator could ask for, shorter than the dial it separates; the growth is a single exponentiation capped before the conversion, where it was walked once per attempt already made, O (attempt²) over a run, and left early only past the ceiling, which a multiplier of exactly 1 never reaches, so a large attempt count still cannot overflow into a negative duration, and an attempt of zero reads as the first attempt.

## [v1.2.0] - 2026-08-18 - Verified TLS by Default, Context-Threaded Retries and Word-Bounded Transient Markers

### Added

- opening a connection routes bun's own diagnostic channel into the application's journal, once per process, through `bunorm.RouteDiagnostics`: bun's reports of a declaration mistake — an unknown struct tag option, a query carrying arguments and no placeholders — arrive as warning records instead of unstructured lines on standard error. See the `bunorm` changelog for the door itself, and this package's readme for the one line that deliberately stays on standard error: the dialect writes `can't discover MySQL version` through the standard library's default logger, not bun's, so routing it would mean taking `log.SetOutput` for the whole process

- `WithInsecure` and `WithTlsConfig`, the two provider options its pgsql sibling already carried: `WithInsecure(true)` leaves the connection plaintext, the deliberate opt-out from the verified default; `WithTlsConfig` hands the connector an explicit configuration — a pinned server certificate, a client certificate — taking precedence over both the default and `WithInsecure`
- `Provider.OpenForMigrationContext` — the provider implements `bunorm.MigrationContextOpener`: the migration open runs under the caller's context, so an already-cancelled migration is refused before the attempt and a cancellation arriving mid-attempt is honoured at the next cancellable step instead of sleeping out the retry budget. `OpenForMigration` is the same call under `context.Background()`, so no existing call site changes

- `Provider.OpenContext` — the provider implements `bunorm.ContextOpener`: the retry sleeps watch the caller's context alongside the clock, so a shutdown that cancels it reaches a retry loop in flight instead of sleeping through the whole remaining budget, and the cancellation is reported with the last attempt's own failure as context
- `Provider.OpenForMigration` — the provider implements `bunorm.MigrationProvider` and opens the same database with the driver deadlines lifted: `ReadTimeout` and `WriteTimeout` are per-connection settings baked into the connector, sized for request traffic, and a DDL statement that legitimately runs past them is cut mid-statement with "invalid connection", outside any transaction MySQL would roll back. The connect timeout stays armed, the pool is kept to the two connections a sequential migration run needs, and no connection is recycled mid-run — a lifetime rotation under a running statement is the same cut by another name

### Changed

- the provider negotiates a verified TLS handshake by default, the security posture its pgsql sibling already carried. The provider set no TLS on the connector, so it connected in plaintext and offered no option to turn TLS on — the only path was mutating `*mysql.Config` inside a `PostBuildHook`. It now builds a verifying `tls.Config` (the system roots, the configured host as the name to verify against, `MinVersion` TLS 1.2) by default, refusing the driver's `AllowFallbackToPlaintext` and `skip-verify` spellings that would downgrade silently or negotiate TLS without checking the certificate. **Behavioural change**: a mysql that speaks no TLS now fails the dial where it previously connected in plaintext; a caller reached over a trusted network or against such a server arms `WithInsecure(true)` explicitly, the same opt-out spelled the same way as pgsql
- the `bun` requirement moves to `v1.2.17`, with the dialect and driver packages in lockstep: the dialects verify at init that their version equals bun's and panic otherwise. v1.2.16 swallowed the failure of a migration read from a `.sql` file, which `integrations/bunorm/migrate` answered with `[success]` and exit 0 over a schema that never changed; the whole family moves together so no binary can assemble a mismatched pair

- `Provider.Open` marks the configured password parameter secret through the configuration's own `MarkSecret` — the component told authoritatively which parameter holds the credential arms the framework's redaction for it, so the introspection output masks the password and every template derived from it without the application repeating the knowledge
- the terminal failure record of the retry loop is the log of that failure: it is written in full through the exception context and the returned error carries the already-logged mark, so the exit handler no longer writes the same outage a second time. An alert counting error records saw one outage twice on the SQL providers and once on redis

### Fixed

- the transient classifier matches its markers as words rather than as bare substrings. The short spellings fired inside ordinary identifiers — `eof` sits inside a table named `geofences`, `timeout` inside a `session_timeout` column — so a permanent failure was retried for the whole budget and then reported as "failed after max retry attempts" rather than as non-transient, costing the delay and telling the operator the wrong thing about what is really a schema error. A boundary is any character that is not a letter, a digit or an underscore, so the spellings carrying spaces and slashes match exactly as before, and the `io.EOF` and `net.Error` checks above the scan are untouched. **Behavioural change**: a failure whose message merely contains a marker inside a word now fails fast instead of exhausting the retry budget — see the framework's `UPGRADE.md`
- a retry cancelled during its backoff hands on the failure it was retrying as structured context rather than as a flattened string. The cause stays the cancellation, because the classification upstream reads it, but the outage arrived as `openErr.Error()` in a single field — the exact flattening the comment eleven lines above condemns for the retry warning, which lifts the failure's own context and its cause chain. The record now carries the host and port dialled, the pool sizing and the deadlines that governed the attempt, so one failure has one record shape whether or not the caller happened to cancel
- the diagnostic of a failed connection names the endpoint the dial actually reached. The connection context is built from the configuration parameters before the post-build hook runs, and the hook may rewrite the address — it is handed the very field for it — so a ping failure named the configured host and port while the attempt had gone somewhere else. The dialled address is carried beside the configured connection rather than folded into it, so a record where the two differ says so
- the negotiated TLS posture is proven where the driver receives it, not only in the helper that computes it. The helper had its own test, but nothing observed that its answer reached the connector, so a deleted assignment would have left every default connection in plaintext with the suite green. The post-build hook is handed the configuration the connector is built from, and three tests read the posture through it: the verifying default with the configured host as the name to verify against, the one plaintext path behind `WithInsecure`, and an explicit `WithTlsConfig` reaching the driver exactly as it was given

- documentation: the readme states that a supplied `PoolConfig` or `TimeoutConfig` has every non-positive field replaced by the default, the same field-by-field fill it presented as `RetryConfig`'s exception — what makes `RetryConfig` different is absence alone. The diagnostics section stops saying an application has one journal either way: the routing is taken once per process, so a first open handed no logger wins it with a no-op and drops the diagnostics of every provider opened afterwards

- the zero-connect-timeout test message stops claiming a deadline-free dial: a non-positive `ConnectTimeout` is resolved to the default connect deadline before it reaches the driver — the documented normalization — and the failure message now says so instead of describing a no-deadline semantics the provider refuses to have

- the readme's retry fill-in rule states the multiplier's real floor: it claimed every listed value fills in when the supplied field is zero or non-positive, while for `BackoffMultiplier` the code replaces any supplied value below `1`, `NaN` included, with the default `2.0`, and keeps exactly `1` as a valid constant backoff — so a configured `0.5` was documented as honoured and was not
- bun's diagnostics are routed into the journal on the retry-less open path too: the `bunorm.RouteDiagnostics` call sat only in the retry loop, so the default provider — one built without a `RetryConfig` — opened its connection and left bun's declaration mistakes as unstructured lines on standard error, exactly the state the routing was added to end. The call now lives in the one open funnel every door shares — `Open`, `OpenContext`, the retry loop and the migration door alike

- `provider.go` — the retry warning carries the diagnostic shape the terminal records carry: the host and port dialed, the pool sizing, the deadlines that governed the attempt and the cause chain, lifted through `exception.LogContext` the way the three records above it already are. The first two records an operator sees when a database is down had the failure flattened to `openErr.Error()` — a message and nothing to act on — and only the third, terminal one named the database

- `provider.go` — the caller's own cancellation is a clean stop, recorded at warning under its own name and not retried. The transient classifier reads error types and message markers, none of which a cancellation carries, so a SIGTERM that cancelled the open mid-deploy fell through to the terminal branch and paged whoever was on call with "database connection failed with non-transient error" against a perfectly healthy database — the fifth site of a class the framework's fourth pass classified at four others, and the one that this module's own early refusal created. A cancellation that lands while an attempt waits out its backoff is recorded and marked the same way, so it does not travel up as a bare resolution failure for some later writer to file at error. Only `context.Canceled`: the ping budget derives from the connect timeout, so a deadline here can be the database itself

- `provider.go` — the connection-failure record carries the pool sizing and the deadlines that governed the attempt, the pgsql sibling's diagnostic shape; it named only the address that refused, so the same outage read differently depending on which provider reported it
- `provider.go` — every non-positive field of `PoolConfig` and `TimeoutConfig` falls back to the constructor default, the way the retry configuration already did. A zero reaches the provider far more often from an environment key nobody set than from a caller who means "no limit": on `database/sql` a zero maximum is an UNLIMITED pool and a zero lifetime means connections that are never recycled, while on this driver a zero read or write deadline means no deadline at all — so the zero-value configuration disarmed exactly the protections the nil configuration installs, and a negative one put the deadline in the past, failing every dial instantly with an i/o timeout no network event caused. **Behavioural change**: a configuration that relied on zero meaning "unlimited" now receives the documented defaults; the migration connection keeps its deliberately lifted deadlines and disabled recycling
- `provider.go` — transient-error detection recognises a connection abort through explicit markers for both spellings its platforms give it (`software caused connection abort` and `established connection was aborted`), aligning with the pgsql provider

- README — the retry paragraph states what the code does with a zero `ConnectTimeout`: every non-positive value falls back to the 10s default before the connector is built, so the dial, ping and hook always run under a deadline — the claim that zero "leaves both unbounded" described a state `resolvedTimeoutConfig` cannot produce

## [v1.1.5] - 2026-07-24 - Server Shutdown Transient Marker

### Fixed

- the connection retry treats `Server shutdown in progress` as transient, so a restarting server is retried instead of failing the open on the first attempt

## [v1.1.4] - 2026-07-17 - Connection-Retry Backoff Clamps

### Fixed

- `provider.go` — the connection retry backoff rejects degenerate values: a non-positive `InitialDelay` or `MaxDelay` and a `BackoffMultiplier` that is not at least 1 — a NaN included, which fails every comparison and so slipped through a below-1 check, poisoned the float-space growth and converted to a negative duration — fall back to the defaults instead of collapsing every retry into an immediate re-dial (a negative delay made the sleep return immediately; a sub-1 multiplier decayed the delay toward zero). A multiplier of exactly 1 remains a valid constant backoff.

## [v1.1.3] - 2026-07-06 - Connection-Retry Backoff Overflow and Transient-Error Coverage

### Fixed

- `provider.go` — the connection-retry backoff no longer collapses to zero at very high attempt counts: `computeBackoffDelay` now grows the delay in float space and returns `MaxDelay` as soon as it is reached, instead of converting `float64(initialDelay) * multiplier` to `time.Duration` first — for an aggressive `RetryConfig` (e.g. `MaxAttempts >= 37` with the default 2× multiplier) the product overflowed `int64` to a negative duration that slipped past the `> MaxDelay` cap, so `time.Sleep` returned immediately and late attempts re-dialled with no backoff.
- `provider.go` — `isTransientError` now also treats bare `EOF`/`unexpected EOF`, `use of closed network connection`, `connection closed`, and `connection reset` as transient, so a graceful peer close during the RESP/handshake phase of a cold-starting server is retried instead of hard-failing on the first attempt.

## [v1.1.2] - 2026-06-16 - Honor Zero ConnectTimeout on the Connection Ping

### Fixed

- `provider.go` — `Open` no longer fails the connection ping when `ConnectTimeout` is `0`. The ping context was built unconditionally with `context.WithTimeout(ctx, timeoutConfig.ConnectTimeout)`, so a configured zero timeout produced an already-expired context and `PingContext` returned `context.DeadlineExceeded` against a healthy database. The ping context is now guarded with `if 0 < timeoutConfig.ConnectTimeout`, back-porting the `v3` fix.

## [v1.1.1] - 2026-02-17 - Fix Transient Error Detection for DNS Errors

### Fixed

- `provider.go` — `isTransientError()` now walks wrapped errors via `errors.Unwrap()` loop instead of inspecting only the top-level message
- `provider.go` — added detection for `*net.DNSError` so DNS-related transient failures trigger a retry

## [v1.1.0] - 2026-02-17 - Add PostBuildHook and ProviderOption Infrastructure

### Added

- `post_build_hook.go` — `mysql.PostBuildHook` function type: `func(ctx context.Context, resolver containercontract.Resolver, driverConfig *driver.Config) error`; runs after defaults and typed configs, before SQL connector creation (enables `TLSConfig` mutation and other driver-level customization)
- `provider_option.go` — `mysql.ProviderOption` builder type; `mysql.WithPostBuildHook(hook)` option constructor
- `retry_config.go` — `RetryConfig` extracted into dedicated file

### Changed

- `provider.go` — `NewProvider()` and `NewProviderWithConfig()` now accept `...ProviderOption` variadic parameters
- `provider.go` — removed exported `DefaultRetryConfig()` — retry config still configurable through `ProviderOption`
- `README.md` — expanded with advanced connector customization examples

### Fixed

- `provider.go` — connection error handling improved to support hook-based TLS customization

## [v1.0.1] - 2026-02-07 - Add Retry Mechanism with Exponential Backoff

### Added

- `provider.go` — `Provider.openWithRetry()` implementing exponential backoff; `computeBackoffDelay()`; `isTransientError()` detecting connection-refused / I/O-timeout patterns
- Retry configuration: `RetryConfig` with `MaxAttempts`, `InitialDelay`, `MaxDelay`, `BackoffMultiplier`; `DefaultRetryConfig()` — 3 attempts, 500ms initial delay, 5s max delay, 2.0× backoff multiplier

### Changed

- `provider.go` — `Provider.Open()` delegates to `openWithRetry()` when retry config is present

## [v1.0.0] - 2026-02-05 - Initial Release — MySQL Provider for bunorm

### Added

- `provider.go` — `mysql.Provider` implementing `bunorm.Provider`; opens `*bun.DB` via `go-sql-driver/mysql` + `mysqldialect`; `mysql.NewProvider(hostParamName, portParamName, databaseParamName, userParamName, passwordParamName)` constructor; `NewProviderWithConfig()` variant accepting pre-built `PoolConfig` and `TimeoutConfig`
- `pool_config.go` — `mysql.PoolConfig` with `MaxOpenConnections`, `MaxIdleConnections`, `ConnectionMaxLifetime`, `ConnectionMaxIdleTime`
- `timeout_config.go` — `mysql.TimeoutConfig` with `ConnectTimeout`, `ReadTimeout`, `WriteTimeout`
- `connection_config.go` — `mysql.ConnectionConfig` holding connection details; `SafeContext()` excludes password from logs
- Builder methods: `Provider.WithPoolConfig()`, `WithTimeoutConfig()`
- `mysql_error.go` — MySQL-specific error detection utilities

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.2.3...HEAD

[v1.2.3]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.2.2...integrations/bunorm/mysql/v1.2.3

[v1.2.2]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.2.1...integrations/bunorm/mysql/v1.2.2

[v1.2.1]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.2.0...integrations/bunorm/mysql/v1.2.1

[v1.2.0]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.1.5...integrations/bunorm/mysql/v1.2.0

[v1.1.5]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.1.4...integrations/bunorm/mysql/v1.1.5

[v1.1.4]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.1.3...integrations/bunorm/mysql/v1.1.4

[v1.1.3]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.1.2...integrations/bunorm/mysql/v1.1.3

[v1.1.2]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.1.1...integrations/bunorm/mysql/v1.1.2

[v1.1.1]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.1.0...integrations/bunorm/mysql/v1.1.1

[v1.1.0]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.0.1...integrations/bunorm/mysql/v1.1.0

[v1.0.1]: https://github.com/precision-soft/melody/compare/integrations/bunorm/mysql/v1.0.0...integrations/bunorm/mysql/v1.0.1

[v1.0.0]: https://github.com/precision-soft/melody/releases/tag/integrations/bunorm/mysql/v1.0.0
