# Changelog

All notable changes to `precision-soft/melody/integrations/rueidis` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v1.2.4] - 2026-12-24 - Writes Outlive Another Caller's Expired Dial

### Fixed

- cache, rate limit: a redis write waiting for a connection another caller was dialling no longer fails with `dial tcp …: i/o timeout` when that caller's deadline ends the dial; it is run again, at most three more times, while its own context stands. The dialler's own timeout is run again too.
- provider: `Ping` is run again the same way.

## [v1.2.3] - 2026-12-23 - Writes Outlive Another Caller's Cancelled Dial

### Fixed

- cache, rate limit: a redis write that shares a new connection with other callers no longer fails with `context canceled` when the caller whose context the connection was dialled under is cancelled; it is run again on a new connection, at most three more times, while its own context stands, and a write over several keys runs again only the keys that failed so.
- provider: `Ping` no longer answers `context canceled` for another caller's cancelled dial while the store is up; it is run again the same way.

## [v1.2.2] - 2026-11-06 - Bounded Error Chain Search

### Fixed

- rate limit: a store failure whose `Unwrap` chain reaches itself no longer holds the limiter that classifies it.

## [v1.2.1] - 2026-10-19 - Documented Timeout Defaults

### Fixed

- documentation: the README says that a non-positive `ConnectTimeout` or `CommandTimeout` reads as the default, the one exception to a configuration taken whole.

## [v1.2.0] - 2026-08-18 - Wiring-Time Credential Redaction, Cluster-Wide Cache Sweeps and Bounded Rate-Limiter Calls

### Added

- `Connection` — the closer the container's teardown recognizes, wrapping a client whose own `Close` returns nothing: register it as the service that owns the client and resolve the client through it, and the ordered shutdown closes the one owner exactly once. Every application wired the same wrapper by hand or leaked the client's connections at teardown
- `NewBackendWithCommandTimeout` and `NewBackendServiceWithCommandTimeout` — the ctx-less half of the cache contract runs under a bound: the `cachecontract.Backend` methods carry no context, so a request-path read against a store that accepts connections but stops answering hung the handler with nothing but the client's write timeout in the way — while the rate limiter in the same package already bounded its own calls for exactly that reason. A non-positive value reads as unbounded, the exact behaviour of the existing constructors

### Changed

- every refusal the provider writes names the configuration parameter the address was read from and the deadlines that governed the attempt, beside the safe connection values. "redis address is empty" named a package rather than a key to go and set, and "redis connection failed" carried the address alone — the shape the bunorm siblings' failed dial has carried since it was written. The password is never part of it: the safe context still decides what may be rendered
- `NewBackend` and its siblings say what the shipped default prefix implies: it is the same string in every melody application, so two applications on one redis share a namespace — a `Get` answers whatever the other wrote under the same name, and a foreign JSON document of another shape decodes without error and is served as a hit rather than treated as a miss, while a `Clear` from either empties the other's entries. The client's `SelectDb` defaults to `0`, so the databases do not separate them either

- `rate_limit.go` — the call-timeout option's GoDoc stops claiming a package-wide "zero-means-default convention" the cache subpackage documents the inverse of: the limiter's options and the provider's connect timeout read non-positive as the default, while the cache backend's command timeout deliberately reads it as unbounded and says so on its own constructor
- `provider.go` — the user and password parameters read through `MustString`, the convention of the bunorm siblings: a credential registered with the wrong type panics at boot naming the parameter and the type, where `String()` folded it to `""` and connected with no credential at all — green against a passwordless development store, "redis connection failed" pointing at the network against a secured one. **Breaking** at runtime for a configuration already carrying a wrong-typed credential, which was silently ignored until now
- `provider.go` — `Open` marks the configured password parameter secret through the configuration's own `MarkSecret`, so the introspection output masks the credential and every template derived from it
- `cache/backend.go` — `ClearByPrefixCtx` refuses the empty prefix the way every other operation refuses the empty key: the explicit branch routed `""` to `ClearCtx`, so a prefix assembled at run time that came out empty — `"tenant:" + id` with an unresolved id — wiped the whole namespace instead of being refused, measured live with two unrelated key groups deleted by one call. A caller that means the whole namespace has `Clear`, which says so. **Breaking** for a caller that used `ClearByPrefix("")` as a synonym of `Clear`
- `cache/backend.go` — `Close` marks the backend closed and every later operation refuses with the exact answer the in-memory backend behind the same contract gives, while the shared client — owned by the composition root — stays untouched and keeps serving its other borrowers. A closed backend served forever, so a teardown-ordering bug was caught immediately in every in-memory-backed environment and was invisible behind redis
- `cache/backend.go` — `SetMultipleCtx` judges the ttl before the empty early-return, the order the in-memory backend judges it in, and the counter refusals of `IncrementCtx`/`DecrementCtx` are wrapped with the key they happened on — the raw store error named neither the key nor the operation, and the counter path is the one a caller most often logs verbatim
- `client_config.go` — `ClientConfig`'s GoDoc states the zero-value trap out loud: the documented defaults are `PingOnStart: true` and `DisableCache: true` while a Go struct starts both at `false`, so a partial literal written to tune one field silently disarms the boot ping and turns client-side caching ON — a subsystem with a 128 MiB per-connection budget and RESP3 requirements. Start from `DefaultClientConfig()`. Measured while narrowing the finding: the dial stays bounded either way (the library normalizes a zero dial timeout to its own 5s default) and a dead address refuses eagerly at client creation even with the ping off
- `cache/backend.go` — `SetCtx`/`SetMultipleCtx` refuse a negative ttl instead of storing the value with no expiry at all. The `0 < ttl` branch folded a negative duration into the persist case, so the one entry the caller had computed to be already unreadable — `expiresAt.Sub(now)` past its deadline — was the one entry written forever, and a cached authorization decision written that way never lapsed. The in-memory backend behind the same `cache.Backend` contract refuses the identical call, so swapping the backends turned an error into a permanent entry. Zero keeps meaning no expiry on both, which is what separates it from the negative value. **Breaking** at runtime for a caller that relied on a negative ttl persisting.

### Fixed

- the boot-ping test says what the code does. `TestProvider_Open_ZeroConnectTimeoutPingsWithoutDeadline` asserted the opposite of `resolveConnectTimeout`, which reads a non-positive connect timeout as the default rather than as "unbounded", and it passed only because it asserted a successful open against a healthy store — it never entered the guard it named. It is now `TestProvider_Open_AZeroConnectTimeoutPingsUnderTheDefaultBound` and asserts that the bound taken is the default one

- documentation: the readme stops selling `TimeoutConfig` as the connect and command deadlines of the client. Neither field reaches `rueidis.ClientOption`: both bound the provider's own ping round trips, while the deadlines a running application answers to are `ClientConfig.DialTimeout` and `ConnWriteTimeout`, now named where the configuration is introduced. The rate-limiter section stops listing a lock among the namespaces this major shares a Redis instance with — this major ships no lock. The end-to-end registration example wraps the client in a `Connection` rather than registering the bare client, which is the leak that type was added for. The released `v1.0.0` block named four `ClientConfig` fields and three `TimeoutConfig` fields that have never existed on any major; they are replaced with the fields the tag actually shipped

- `README.md` — the token store registration sample compiles. It registered through `containercontract.Builder.Set`, a type and a method no major declares — the container contract offers `Registrar.Register`/`MustRegister` — and it used `containercontract`, `redis` and `runtimecontract` without importing them while importing `security` and `securitycontract` without using them, so a reader who copied it got five compiler errors out of the block the document offers as the way to wire the store. It now registers through `Application.RegisterService` with the provider signature the cache samples above it already use, names the constants it reads, and returns the `*RedisTokenStore` the constructor answers

- `RateLimiter` records a store failure itself when the application gave no error observer, instead of refusing every call in silence. Two of its three doors return nothing at all — `Allow` answers a bool and `Reset` answers nothing — so under the fail-closed default a redis outage refused every request and reached no channel whatsoever: no record, no error, no metric, and on `Reset` a successful login that should have cleared an account's lockout left it locked with no trace of the attempt. Measured against a dead store: nothing anywhere before, one record per call now. The record is filed at the level the http middleware picks for the same failure — the caller's own cancellation at warning, a store failure at error — and through the request's own logger when there is one, so it lands in the same journal it always did. It is then marked already-logged and the two http sites honour the mark, so a refused request during an outage still produces exactly one record rather than two. An
  observer given through `WithRateLimiterOnError` replaces the record rather than adding to it and leaves the error unmarked: an observer may be a counter rather than a journal, so nothing about that path changes
- the counter refusals of the cache backend are named the way the in-memory sibling names them. On an open backend with a valid key, three distinct mistakes by the caller — a delta that overflows when negated, a counter driven past the int64 ceiling, an increment over a payload that is not a canonical number — all arrived under `cache counter operation failed`, which is also the answer to a genuine store outage: neither the operator nor the application could tell a bug in the call from redis being down. Redis refuses all three itself, so what was missing was never the refusal but its name; the redis error stays the cause in every branch, and a store error matching none of them keeps the generic message, which from here on really does mean the store failed. The shared backend contract makes the grammar of a refusal part of the promise, and the counters were the half left outside it
- the diagnostic context of a connection refusal reports the dial timeout that **governed** the attempt rather than the one that was configured, mirroring the connect timeout on the line above it. The custom dialer is installed only for a positive `ClientConfig.DialTimeout`, so a zero or negative value — the footgun of a partial `ClientConfig` literal, which this package's own GoDoc warns about — ran under rueidis's own five seconds while the record said `"0s"`. Measured: the dial failed after five seconds under it, and an operator reading `0s` as "no dial bound, misconfigured" was chasing a deadline that never existed
- `go.mod` — the melody requirement names `v1.18.0`, the oldest release that carries `Configuration.MarkSecret`, which `provider.go` has called since the credential masking landed. The module pinned `v1.16.0` and therefore did not build outside melody's own workspace: a consumer adding it to an unrelated application got `configuration.MarkSecret undefined` from `go build`, while the workspace's own module resolution hid it here. The pin is the oldest version that compiles, not the newest that exists, so the requirement still states the real floor

- `rate_limit.go` — the fixed-window script arms the expiry on any call that finds the key carrying none, not only on the call that creates the counter. A key that reached the store without a ttl — a `PERSIST`, a writer that set it by hand — never lapsed: the counter climbed past the limit and stayed there, so every request keyed on it was refused for as long as the key lived, which under the fail-closed default is a permanent refusal nothing in the application can lift. The ttl is read inside the script, so the check and the arming stay atomic

- `rate_limit.go` — the caller's own cancellation is named apart from a store failure: a client that disconnected while the limiter's round trip was in flight surfaced as `redis rate limiter store failure`, so the operator chased a redis outage that was a client hanging up. The failure-mode answer applies either way — the request is already gone — and the call-timeout deadline stays a store failure, since that budget exists to catch the store being slow
- `cache/backend.go` — `SetMultiple` walks its batch over sorted keys, so the validation refusal names the same malformed key on every call instead of one chosen by map iteration — the nondeterminism the response reporting one step below already refuses
- `cache/backend.go` — a multi-batch wipe that fails part-way answers at the operation's extent: the batches before the failure are irreversibly gone, and an error whose counts covered only the failing batch could not say whether the wipe destroyed nothing or nearly everything — a cancellation mid-`Clear` left exactly that ambiguity. A single-batch operation keeps the batch report, whose counts already are the operation's
- `cache/backend.go` — a failing `SetMultiple` batch collects every failing response before reporting one, names the sorted-first key and carries `failedKeyCount` beside `requestedCount` — the convention `firstDeleteFailure` states in the same file. Returning on the first failure of a map-ordered walk named a different key for the same failing batch on every call, and hid that the entries after it also failed
- `cache/backend_service.go` — the service's `Close` reaches the handles `WithContext` minted: a derived handle reads its owner's closed flag alongside its own, so after the teardown ends the service, the runtime door — `BackendFromRuntime`, which mints a handle per request — refuses like every other path instead of quietly serving through a client whose owner already ended this backend. A sibling backend built directly over the same client stays independent, deliberately: the client belongs to whoever built it
- `cache/backend.go` — `Clear`/`ClearByPrefix` walk every node of the deployment rather than whichever one the client happened to pick. `SCAN` names no key, so a cluster client routes it to a single arbitrary node: the clear deleted that node's share of the matching keys and reported success, and an invalidation the caller read as complete left the other shards' entries live until their ttl. The scan now runs over `Client.Nodes()`, which answers the one client itself on a non-cluster deployment, so the single-node path is the same walk over one node.
- `provider.go` — the boot ping takes the default connect timeout when `TimeoutConfig.ConnectTimeout` is left at zero, instead of running on a context with no deadline. A config naming only the command timeout — the natural way to tune one of the two — left the health check unbounded, so a store that accepted the connection without answering hung boot forever while holding a client the caller could not yet close. `Ping` one screen below already read its own zero as the default, as does `WithRateLimiterCallTimeout`.
- `cache/backend.go` — a failing batch operation names the entry that failed. `DeleteMultiple`, `Clear` and `ClearByPrefix` discarded the per-key answer `rueidis.MDel` returns and re-raised the bare store error, `SetMultiple` returned the first failing response with no key attached at all (and, since the commands were built from map iteration, reported a different one of two bad items on each identical call), and `Many` dropped the key whose payload could not be read although the loop variable held it. Each now carries the key — chosen by sorting where the source is a map, so two identical failures report identically — plus how many of the batch failed, and the store's own error stays reachable through the chain. Key-validation refusals name the offending key too, which in a batch call is the only way to tell which of the keys handed in was malformed.
- `rate_limit.go` — `RateLimiter.AllowWithRuntime` now applies the configured call timeout. It passed the runtime context straight through, and melody's http kernel attaches no deadline to a request context, so `WithRateLimiterCallTimeout` was dead on the exact path every http middleware uses: a Redis TCP black-hole (a partial partition, not a clean refusal) made every gated request hang under the recommended `FailureModeClosed` instead of failing fast. The runtime context is now capped with the call timeout (`context.WithTimeout` keeps the earlier deadline, so a request carrying a tighter one still wins), governing both entry points.

### Security

- `provider.go` — the redis password parameter was marked secret only inside `Open`, which runs at the first dial, so a process that never resolves the client — a console run, `debug:parameters` above all — printed the live credential unmasked in both the table and the JSON document, while the database password in the same output was masked. `Provider.SecretParameterNames` now names the credential the way the bunorm providers do, and the new `MarkSecretParameters` arms the framework's redaction at wiring time through the tolerant configuration door — a resolver without a configuration service leaves the marking undone instead of failing; the marking inside `Open` stays as the cover for a wiring that never calls it

## [v1.1.0] - 2026-07-11 - Distributed Rate Limiter and Forwarded-Client-IP Resolver

### Added

- `rate_limit.go` — `NewRateLimiter(client, limit, window, options...)`: a Redis-backed fixed-window rate limiter implementing both `http/contract.RateLimiter` and the new `http/contract.RuntimeRateLimiter`, so N application instances enforce one shared limit — the distributed drop-in for the in-process middleware limiters, whose per-replica counters make a login rate limit meaningless behind a load balancer. The counter is one atomic Lua round trip (`INCR` + `PEXPIRE` on creation); the fixed window admits up to 2x the limit across a window edge. Store failures follow a configurable policy defaulting to fail-closed (deny when Redis is unreachable) — `WithRateLimiterFailureMode(FailureModeOpen)` selects availability instead; `WithRateLimiterOnError` observes failures on the void `Allow` path, `WithRateLimiterCallTimeout` (default 250ms) bounds it, and `WithRateLimiterKeyPrefix` namespaces the keys. Requires the melody version with `RuntimeRateLimiter` (unreleased at the time of this
  entry). Back-port from `v3`.

### Fixed

- `rate_limit.go` — `WithRateLimiterCallTimeout` falls back to the default call timeout for a non-positive duration instead of building an already-cancelled context. That context forced every `Allow`/`Reset` onto the store-failure path — deny-all under `FailureModeClosed`, allow-all under `FailureModeOpen` — no matter whether Redis was actually reachable.

## [v1.0.2] - 2026-06-25 - Floor Sub-Millisecond Set TTL

### Fixed

- `cache/backend.go` — `SetCtx`/`SetMultipleCtx` passed a positive sub-millisecond TTL straight to `PX`, which rueidis truncates to `PX 0` (Redis rejects it with `ERR invalid expire time`), so the value was never stored. A sub-millisecond TTL is now floored to one millisecond via `floorPositiveExpiry`, matching the `v2`/`v3` fix.
- `cache/backend.go` — `Backend.Close` closed the `rueidis.Client`, but that client is owned by the `Provider` (which closes it in `Provider.Close`) and is shared with the backend, so at shutdown the container closed the same client twice — once through `BackendService.Close` → `Backend.Close`, once through the provider. `Backend.Close` is now a no-op (`return nil`); the backend does not own the client. Ported from the `v2`/`v3` fix.

## [v1.0.1] - 2026-06-16 - Glob-Escape the Cache Clear Prefix

### Fixed

- `cache/backend.go` — `Clear`/`ClearByPrefix` now glob-escape the literal key prefix before appending the `*` wildcard for `SCAN MATCH`, so a prefix (or a `ClearByPrefix` argument) containing a glob metacharacter (`*`, `?`, `[`, `]`, `\`) no longer mismatches the literally-stored keys (silently skipping the delete) or over-matches siblings. Ported from the `v3` fix.

## [v1.0.0] - 2026-02-11 - Initial Release — Redis Client Integration

### Added

- `provider.go` — `rueidis.Provider` implementing Redis connection provider; `NewProvider(addressParamName, userParamName, passwordParamName)` reads credentials through Melody config; `NewProviderWithConfig()` variant accepting pre-built `ClientConfig` and `TimeoutConfig`
- `client_config.go` — `rueidis.ClientConfig` with `ClientName`, `SelectDb`, `DisableCache`, `TlsConfig`, `PingOnStart`, `DialTimeout`, `ConnWriteTimeout`
- `timeout_config.go` — `rueidis.TimeoutConfig` with `ConnectTimeout` and `CommandTimeout`
- `connection_config.go` — `rueidis.ConnectionConfig` holding address, user, password; `SafeContext()` elides password from logs
- Builder methods: `Provider.WithClientConfig()`, `WithTimeoutConfig()`
- `cache/backend.go` — `cache.Backend` wrapper around `rueidis.Client` with `Get()`, `Set()`, `Delete()`, `Has()`, `ClearByPrefix()`, `Many()`, `SetMultiple()`, `DeleteMultiple()`, `Increment()`, `Decrement()`
- `cache/backend_service.go` — `cache.BackendService` wrapper; `WithContext()` binds a backend to a specific context; `BackendFromRuntime()` obtains a backend from the Melody runtime with bound context

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.2.4...HEAD

[v1.2.4]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.2.3...integrations/rueidis/v1.2.4

[v1.2.3]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.2.2...integrations/rueidis/v1.2.3

[v1.2.2]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.2.1...integrations/rueidis/v1.2.2

[v1.2.1]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.2.0...integrations/rueidis/v1.2.1

[v1.2.0]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.1.0...integrations/rueidis/v1.2.0

[v1.1.0]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.0.2...integrations/rueidis/v1.1.0

[v1.0.2]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.0.1...integrations/rueidis/v1.0.2

[v1.0.1]: https://github.com/precision-soft/melody/compare/integrations/rueidis/v1.0.0...integrations/rueidis/v1.0.1

[v1.0.0]: https://github.com/precision-soft/melody/releases/tag/integrations/rueidis/v1.0.0
