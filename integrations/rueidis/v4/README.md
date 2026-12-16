# Rueidis integration (v4)

Redis-backed building blocks for Melody v4, built on [`rueidis`](https://github.com/redis/rueidis):

- a [`Provider`](./provider.go) that opens a client from connection parameters under the caller's runtime and answers its owner, a [`Connection`](./connection.go);
- a distributed [`Locker`](./lock.go) implementing the core `lock/contract.Locker`;
- a [`TokenStore`](./token_store.go) implementing the security `RevocableTokenStore`;
- a [`NonceGuard`](./nonce_guard.go) implementing the security `NonceGuard` replay guard;
- a [`RateLimiter`](./rate_limit.go) implementing the HTTP `RateLimiter` contract across instances;
- a [`ServerSentEventBackplane`](./server_sent_event_backplane.go) that fans Server-Sent Events across instances;
- a [`SessionStorage`](./session_storage.go) implementing the framework's session `Storage` across instances;
- a Redis [`cache`](./cache) backend implementing the core `cache/contract.Backend`.

Import path: `github.com/precision-soft/melody/integrations/rueidis/v4`

## Names

The provider is handed the application namespace, and every component built over a connection derives its default name from it, so applications sharing one Redis differ by their namespace alone. The namespace is the framework's `MELODY_NAMESPACE`, read as `configuration.Kernel().Namespace()`, `melody` when nothing names one; `config.DefaultNamespace` keeps every name of the third major but the rate limiter's, whose hash counters stay off the third major's string counters.

| Component                   | Field                                    | Default                     |
|-----------------------------|------------------------------------------|-----------------------------|
| rate limiter                | `RateLimiterConfig.KeyPrefix`            | `<namespace>:rate_limiter:` |
| server-sent event backplane | `ServerSentEventBackplaneConfig.Channel` | `<namespace>:sse`           |
| nonce guard                 | `NonceGuardConfig.KeyPrefix`             | `<namespace>:nonce`         |
| token store                 | `TokenStoreConfig.KeyPrefix`             | `<namespace>:token`         |
| cache backend               | `cache.BackendConfig.KeyPrefix`          | `<namespace>:cache:`        |
| locker                      | `LockerConfig.KeyPrefix`                 | `<namespace>:lock:`         |
| session storage             | `SessionStorageConfig.KeyPrefix`         | `{<namespace>:session}:`    |

A name set on a component is used verbatim, the namespace not added to it. A framework lock name already carries the namespace, so the relay's lock is keyed `<namespace>:lock:<namespace>:outbox:relay` on Redis: the name keeps it for the lockers that have no prefix.

## Provider

[`NewProvider(namespace, ProviderConfig)`](./provider.go) builds a [`Provider`](./provider.go) from the application namespace and one [`ProviderConfig`](./provider_config.go) of `Client`, `Retry` and `Logger`, whose zero value is the default; a limit outside its rule panics at `NewProvider`, naming the field, and a namespace outside `config.ValidateNamespace` naming the argument, before any client is built. Every connection `Open` answers carries the namespace. `Open(runtimeInstance, parameters)` takes the caller's runtime and a [`ConnectionParameters`](./connection_parameters.go) literal (`Address`, `User`, `Password`) and answers the [`*Connection`](./connection.go) that owns the client it opened; a comma-separated address list is used as multiple init addresses. The runtime's context bounds the open: a context already done is refused before any client is built, the retry wait ends with it, answering the context's cause with the last dial error under `lastError` (cut at 512 bytes),
and the boot ping runs under the earlier of the context's deadline and `ClientConfig.BootPingTimeout`. A nil runtime is refused naming the door. `Ping(runtimeInstance, connection)` runs one round trip under the runtime's context and no deadline of its own.

```go
provider := rueidis.NewProvider(configuration.Kernel().Namespace(), rueidis.ProviderConfig{})

connection, err := provider.Open(resolver.Runtime(), rueidis.ConnectionParameters{Address: address, User: user, Password: password})
if err != nil {
    // connection error
}

client, err := connection.ClientWithRuntime(runtimeInstance)
```

The provider holds only the client, timeout and retry tuning and the journal the retry reports in; the address, user and password reach it through `ConnectionParameters` at open time. Handed the values rather than the configuration keys, it knows no key and names no credential, so it carries no marking door: arming the framework's credential redaction is the application's call, through the registrar's `RegisterSecretParameter` for a parameter it declares or `MarkParameterSecret` for one melody registered from the `.env` artifacts, the mark propagating to every parameter whose template reads the secret.

Configuration, every field left out being the documented default:

- [`ClientConfig`](./client_config.go) — client name, DB selection, TLS, the dial and write deadlines, the boot ping (`BootPingTimeout`, `BootPingDisabled`), the lazy dial (`LazyDial`, below) and the client-side cache (`ClientSideCacheEnabled`, `ClientSideCacheBytes`). The zero value pings on start and keeps the client-side cache off, so a partial literal is the safe default plus the change; a cache budget set while the cache is not enabled is refused, naming both fields.
  `BootPingTimeout` bounds the boot ping alone and is not passed into `rueidis.ClientOption`, so ordinary commands are not bounded by it. The network deadline a running application answers to is `ClientConfig.ConnectionWriteTimeout`, which the client also applies as the deadline of a command whose context carries none — and which does not end a READ: the client retries a read-only command on a fresh connection for as long as the context allows, so the budget that ends one is the per-call timeout of the service issuing it (`RateLimiterConfig.CallTimeout`,
  `TokenStoreConfig.CallTimeout`, `LockerConfig.CallTimeout`, `NonceGuardConfig.CallTimeout`, `ServerSentEventBackplaneConfig.CallTimeout`, `cache.BackendConfig.CallTimeout`).
  Against a store that accepts connections but stops answering, a call whose deadline ends while the client dials a pipeline slot it had not used yet can overrun that deadline by up to one second: the client closes that slot and waits a fixed second of its own for the reply to its closing `PING`.
- [`RetryConfig`](./retry_config.go) — the initial-connection retry (see below).

### Lazy dial

`ClientConfig.LazyDial` moves the dial out of `Open`. `Open` still refuses a nil runtime, a done context and an empty address, and `NewProvider` judges every field before, so a configuration outside its rule stays a construction error; the dial itself, its retry schedule and the boot ping move to the connection's first `ClientWithRuntime`, and with them everything only the store can answer: an unreachable address, a wrong credential, a refused database or TLS session.
Until then no socket is opened by the connection, so a process whose services send no command, a console command among them, never reaches the store; a server-sent event backplane is the exception, since building it starts its listener, which dials at once. One dial runs at a time, under the connection's own lifetime and the first caller's context values: every caller waits for it under its own context, a caller that stops waiting leaves the dial to the others, and a failed dial is answered to the callers that waited for it while the next call dials again.
`CloseWithContext` on a connection never dialled dials nothing. A dial in flight is answered as the close: its retry wait and boot ping end with the close, while the library's own connect, which takes no context, runs to its `DialTimeout`, and a client it dialled after the close is closed by that close, which waits for it under its deadline. A closed connection, eager or lazy, refuses `ClientWithRuntime`.
Every component of this package takes its client through the connection per call and waits for a lazy dial within its own `CallTimeout`, so an unreachable store surfaces at the first command in the component's own failure shape (a rate limiter's under its failure mode) and no faster than the dial's first attempt allows; the backplane's listener dials under its own lifetime, a failed dial waiting out the reconnect schedule. With `ModuleConfig.ConnectionBuiltAtBoot`, a lazy connection built at boot judges its address at boot and dials at the first command.

### Owning the client

`rueidis.Client.Close` returns nothing, so the raw client cannot join the container's ordered teardown — which closes a value through `CloseWithContext(context.Context) error` or through a closer its registration declared in `RegisterOptions.Closer`, and nothing else; the raw client carries neither. `Open` answers the [`Connection`](./connection.go) that owns the client, whose `CloseWithContext` is the one close: once, the deadline answered as an error. [`NewConnection(client, namespace, rueidis.ConnectionConfig{})`](./connection.go) wraps a client built elsewhere in the same shape, a nil client or a malformed namespace panicking naming the argument; `connection.Namespace()` answers the namespace. Commands through `connection.ClientWithRuntime(runtimeInstance)` are safe while the owner keeps the lifecycle; closing the raw client oneself loses the ordered teardown, the idempotent close and the deadline answer.
[`ModuleConfig.Connection`](./module.go) registers the owner's factory as the connection service. Every client-backed service of
this package — the locker, the token store, the cache backend — resolves the connection as its dependency, so the teardown closes the connection after them; a run that resolves no connection leaves nothing to close. Every value in this package that could close a client it merely borrows — the cache backend, the rate limiter — deliberately declines to. The client's close takes no context, so it runs on a goroutine of its own and the wait for it ends at the deadline, answering the deadline's error while the close finishes on its own; every later call waits on that same close.

### Connection retry

`Open` re-dials a **transient** failure — a Redis that is not accepting connections yet — with capped exponential backoff, so a cold-start race between containers does not hard-fail the boot. An absent [`RetryConfig`](./retry_config.go) is the default retry; a single attempt is written `MaxAttempts: bound.Of(1)`. A non-transient error is never retried and is returned immediately.

```go
provider := rueidis.NewProvider(namespace, rueidis.ProviderConfig{
    Retry: rueidis.RetryConfig{MaxAttempts: bound.Of(10), Backoff: bound.Backoff{Initial: bound.Of(time.Second)}},
})
```

| Field             | Default | Rule                                                                                         |
|-------------------|---------|----------------------------------------------------------------------------------------------|
| `MaxAttempts`     | `3`     | Total attempts, the first included; at least `1`, unlimited refused.                         |
| `Backoff.Initial` | `500ms` | Delay before the second attempt; at least `1ms`, unlimited refused, never above `Max`.       |
| `Backoff.Max`     | `5s`    | Cap on the grown delay; at least `1ms`, unlimited refused.                                   |
| `Backoff.Factor`  | `2.0`   | Growth per attempt, `0` the default; below `1` or `NaN` refused, exactly `1` a constant one. |

Every attempt is reported in the journal `ProviderConfig.Logger` names: a warning per retry, an error when the attempts run out — a single attempt included — and an info line when a later attempt succeeds; the warning and the error carry under `error` the failed open's whole cause chain, the dial's own error among it, as the refusal of a retry wait ended by the caller's context carries it, bounded, under `lastError`. The provider is built before the container resolves a logger, so without one the records reach the emergency logger — standard error, outside the application's journal — rather than nothing.

### Defaults

| Config         | Field                    | Default   | Rule                                             |
|----------------|--------------------------|-----------|--------------------------------------------------|
| `ClientConfig` | `ClientName`             | empty     |                                                  |
| `ClientConfig` | `SelectDatabase`         | `0`       |                                                  |
| `ClientConfig` | `TlsConfig`              | `nil`     | `nil` dials in clear, named off loopback         |
| `ClientConfig` | `DialTimeout`            | `5s`      | at least `1ms`, unlimited refused                |
| `ClientConfig` | `ConnectionWriteTimeout` | `5s`      | at least `1ms`, unlimited refused                |
| `ClientConfig` | `BootPingTimeout`        | `3s`      | at least `1ms`, unlimited refused                |
| `ClientConfig` | `BootPingDisabled`       | `false`   |                                                  |
| `ClientConfig` | `LazyDial`               | `false`   |                                                  |
| `ClientConfig` | `ClientSideCacheEnabled` | `false`   |                                                  |
| `ClientConfig` | `ClientSideCacheBytes`   | `128 MiB` | at least `1`, unlimited refused, needs the cache |

`Open` without `ClientConfig.TlsConfig` over an address that is not `localhost` or a loopback address writes, once per address of the provider, so two applications in one process each write their own line, the warning `rueidis.plaintextAddress` (`BootWarningNamePlaintextAddress`) in the runtime's journal, naming the address and never a credential: the password and every value cross the network in clear. A `TlsConfig` is the remedy; the module declares the code, so `MELODY_BOOT_WARNINGS_IGNORED` may name it for a store reached over a network the deployment trusts.

## Distributed lock

[`NewLocker(connection, LockerConfig)`](./lock.go) returns a `lock/contract.Locker`; `CreateLock(name, lockcontract.CreateLockOptions{Ttl: ttl})` returns a `lock/contract.Lock` backed by a Redis key `<namespace>:lock:<name>` with a TTL, and an error for a ttl it refuses. The ttl is a `bound.Duration` resolved through `lockcontract.ResolveLeaseTtl` at `CreateLock` and `lockcontract.ResolveLeaseRefreshTtl` at `Refresh(runtime, lockcontract.RefreshOptions{Ttl: ttl})`: 30s when left out at `CreateLock`, the lock's own ttl when left out at `Refresh`, at least 1ms, and `bound.UnlimitedDuration()` refused, naming `CreateLockOptions.Ttl` or `RefreshOptions.Ttl`, since a key with no expiry would strand the lock forever when its holder died. `Acquire` is a non-blocking try (returns `(false, nil)` when another holder owns the key), `Release` deletes the key only if still owned, and `Refresh` extends the TTL, returning a "lock is no longer held" error if the lease was lost. The locker answers
`lockcontract.SharedLeaseLocker`: a lease lives in Redis under its key, reached by every replica of the namespace. A handle holding no lease releases without a round trip, and a release drops its claim only once the store answered, since a release whose round trip never landed leaves the lease standing under a token only that handle can name.

Every door is one Lua round trip on the caller's runtime context, capped at the locker's call timeout; the framework's `RunExclusive` and `LeaderGate` renew under deadlines of their own, a tighter one winning, and release under no deadline of theirs, so the call timeout bounds the release.

A door's error is marked by `exception.MarkInfrastructureFailure` only when the store could not answer: a dial or network failure, the call timeout, and the replies `LOADING`, `CLUSTERDOWN`, `TRYAGAIN`, `READONLY` and `MASTERDOWN`, from a store that cannot serve now. Any other reply the store gave (`WRONGTYPE`, `NOPERM`, `OOM` and the like), a reply the lock cannot read, this process's own closed connection and the caller's own cancellation or deadline are left unmarked. A marked error met inside a request answers 503 with `Retry-After` through the error renderer, and the outbox relay's `LockerFailureOpen` drains without its lease on it; an unmarked one answers 500 and ends a relay run.

An `Acquire` whose reply was lost gives back, detached and best-effort, the lease it may have taken; when that give-back fails as well, the key keeps a token this handle no longer knows, and the same handle is refused like any other until the ttl lapses — the cost of a lost reply is one lost round, bounded by the ttl.

- [`LockerConfig.KeyPrefix`](./lock.go) — opens every lock's key, used verbatim: `<namespace>:lock:` when left out, so applications sharing a store never take each other's locks and no lock lands on a key of another type.
- [`LockerConfig.CallTimeout`](./lock.go) — bounds one round trip of `Acquire`, `Release` and `Refresh`: 1s when left out, at least 1ms, unlimited refused, a value outside the rule panicking at `NewLocker` naming the field. Unbounded, a store that accepts connections but stops answering holds each call for the client's own connection timeout — five seconds at the provider's default — which is what a readiness handler taking the lock on the request path, or a leader gate campaigning on the caller's context, then waits on every attempt; melody's http kernel attaches no deadline to a request.

## Token store

[`NewTokenStore(connection, TokenStoreConfig)`](./token_store.go) returns a `*TokenStore` implementing the security `GenerationRevocableTokenStore`. Every door takes the caller's runtime first, refuses a nil one, and runs each round trip on the runtime's context capped by `CallTimeout`, so a write is cancelled with the request; a context already done is refused before any round trip. A round trip that did not answer returns an error marked with `exception.MarkInfrastructureFailure`, naming `TokenStoreConfig.CallTimeout` when that bound's own deadline passed, and so does a call the caller's own cancellation or deadline ended; a reply the store gave (`WRONGTYPE`, `NOPERM`, `OOM` and the like, every reply but `LOADING`, `CLUSTERDOWN`, `TRYAGAIN`, `READONLY` and `MASTERDOWN`), a reply that cannot be read, this process's own closed connection and a refused argument return an unmarked one; no door panics. A stored entry whose claims are not JSON is an unmarked error at `Lookup`; an entry of
another shape than the one `Put` writes, or one carrying no generation, is refused at `Lookup` as revoked, removed by `Delete` and `DeleteByUser` and overwritten by `Put`. Code holding a runtime calls the store through the view bound to it, `security.TokenStoreFromRuntime(runtimeInstance, rueidis.ServiceTokenStore)`, which answers the view and the error of a missing store and whose doors take no runtime, or `security.TokenStoreMustFromRuntime` where a missing store is a panic; a provider reads it through `GenerationRevocableTokenStoreMustFromResolver`.

A token is stored under `{<prefix>}:token:<hex SHA-256 of the token>`, and the user's index set holds that key, so neither the keyspace, `MONITOR`, the slow log nor a backup holds a credential. The digest is unkeyed, which is sound for a random credential: a token must carry at least 128 bits of entropy, since a guessable one is found from its digest by whoever reads the keyspace. The entry is a hash: the claims, JSON with camelCase keys, under `claims`, the user and the device the scripts match on under `user` and `device`, and the revocation generations the token was issued under, `userGeneration` and `deviceGeneration`. The generations live in `{<prefix>}:generation:<user>`, a hash of the field `user` and one `device:<device>` per revoked device, in the same hash slot as every other key of the store; they never expire, since a counter that expired would start again from zero and hand back the tokens issued under the generations it had passed, so they cost one small hash per user
that ever revoked. An evicted or lost counter fails closed: the hash comes back under another incarnation, so every token stamped before the loss, a json web token included, is refused, and an evicted token is gone. A `noeviction` policy is still the advice, since an eviction signs users out, but it no longer guards revocation.

- `Put` — store claims for a token under a `bound.Duration` ttl, read against the security contract's `TokenTtlRule()`: an absent ttl and one under a second are refused naming the ttl, and `bound.UnlimitedDuration()` stores with no expiry, ended only by `Delete`, `DeleteByUser` or `RevokeAll`. The script that writes the entry reads the user's and the device's current generation and stamps them in the same step, so a `RevokeAll` lands before the stamp, and the token carries the new generation, or after the write, and the token is revoked; never between. The user identifier must be valid UTF-8, refused at every door that writes or matches it.
- `Lookup` — resolve claims for a token string. An error from it, a failed round trip or an unreadable record, is what the bearer source answers the unavailable token for: `503` with `Retry-After` on a protected route, the request served on a public one.
- `Delete` — revoke a single token.
- `RevokeAll(runtime, userIdentifier, securitycontract.RevocationOptions{DeviceIdentifier: device})` — raise the user's revocation generation, or the device's alone under a device, by one `HINCRBY`, and answer the generation it left current. Every token of that user, or of that one device, issued before it stops resolving, including an entry written after the call that carries the generation before it, and every token issued after it resolves at once: no clock takes part, so a sign-in right after a password change or a "sign out everywhere" gets a token that works. A token carries both the user's and its device's generation and is revoked when either moved, so a user-wide revocation is not undone by a device-scoped one. **This is what ends a user's sessions.** A device identifier, like the user identifier, must be valid UTF-8: the stored claims are JSON, which rewrites an invalid byte, so `Put` and `RevokeAll` refuse one naming `Claims.DeviceIdentifier` or
  `RevocationOptions.DeviceIdentifier`.
- `RevocationGeneration(runtime, userIdentifier, securitycontract.RevocationOptions{DeviceIdentifier: device})` — read the generation a token issued now would carry; the zero generation means nothing has been revoked. The generation carries the hash's `incarnation`: for an identifier a write accepts, the read creates the incarnation when the hash holds none and makes the hash persistent, so a stateless token outlives no hash it was stamped from. A json web token issuer writes it through `security.JwtIssueOptions.RevocationGeneration`, read before the signature, and `security.JwtTokenValidatorConfig.RevocationGenerationStore` compares it, incarnation included, so a json web token stamped before the hash was lost is refused though its counters match the restarted ones.

A carried generation is compared with the current one, any difference revoking the token, one ahead of the current counter included, so a counter the store lost fails closed. The generation hash carries an `incarnation` drawn when it is created, which every `Put` stamps on its token and `Lookup` compares, so a token stamped at generation zero is refused once its user's hash was lost and created again, and a hash no `RevokeAll` raised and no `RevocationGeneration` read made persistent expires with the user's tokens. A user's revoked devices are ordered in `{<prefix>}:devices:<user>`; past `TokenStoreConfig.MaxDeviceGenerations`, 1024 when left out, `bound.UnlimitedCount()` its door, the revoke script folds the least recently revoked devices into the user's counter, revoking the user's tokens. The issue instant a `Put` stamps from `Clock` takes no part in revocation: `TokenStoreConfig.MaximumClockSkew` reads it only to refuse a token stamped further ahead of the reading node than the
skew, as issued in the future.

- `DeleteByUser(runtime, userIdentifier)` — reclaim the keys and index entries of a user's tokens; it re-reads each indexed member's owner so a recycled token string belonging to another user is never touched, Returns the count removed, what it removed before a failure beside the error. This is **cleanup, not revocation**: the walk is an `SSCAN` cursor, which does not promise to return a member added while it is in progress, so a token issued during the call survives it. Use `RevokeAll` to make tokens unusable and this to reclaim what it made unusable.
- `PurgeExpired(runtime)` — prune index members whose tokens have expired, answering what it pruned before a failure beside the error. On a cluster it, like the cache backend's `Clear` and `ClearByPrefix`, first asks every node the client knows its `ROLE` and `SCAN`s only the masters, since a replica holds a copy of its master's keys: a replica is skipped, and one that does not answer is skipped when a master that answered names it its replica, so a replica that is down no longer fails the walk. The match is on the address as written: a master's `ROLE` names its replicas by the ip and port they announce, so a down replica is skipped only when the client knows it by that same address; a client whose nodes are known by hostname, or a replica announcing another address (`replica-announce-ip`, a NAT), fails the walk on a down replica, closed rather than open. A node that does not answer and that no master names may be a master and fails the walk, naming its address
  (`redis node answered no role and no master names it a replica`); a client whose nodes are all replicas is refused rather than walking nothing. A node that answers `ROLE` with a server error, an ACL user without the `@admin` category or a proxy that does not know the command, is walked as every node was before, a replica costing a walk of its own; such a deployment keeps the old exposure to a replica that is down. Each `ROLE` is one round trip bounded by `CallTimeout`.

[`TokenStoreConfig`](./token_store.go), every field left out being the default and a value outside its rule panicking at `NewTokenStore`, naming the field:

- `KeyPrefix` — the key prefix, used verbatim: `<namespace>:token` when left out.
- `CallTimeout` — bounds one round trip of every door: 1s when left out, at least 1ms, unlimited refused. Unbounded, a store that accepts connections but stops answering would hold `Put`, `Delete`, `Lookup` and `RevokeAll` — each one Lua script, which the client does not retry — for the client's write deadline and hold `DeleteByUser`, `PurgeExpired` and `RevocationGeneration` for good, since the client retries their read-only `SSCAN`, `SCAN` and `HMGET` commands for as long as a context without deadline allows — and melody's http kernel attaches none to a request. Every door keeps a request deadline that is tighter than the timeout, and a round trip the timeout cut answers an infrastructure failure naming this field. The bound is per round trip, so a walk over a large user's index gets one budget per batch.
- `ScanCount` — the batch size of the `SSCAN`/`SCAN` walks: 256 when left out, at least 1, unlimited refused.
- `Clock` — the clock stamping a token's issue instant, read by the future-issue check alone; nil is the system clock, and the module fills it from the container when the config names none.
- `MaximumClockSkew` — how far an issue instant another node stamped may sit ahead of the reading node before `Lookup` refuses the token as issued in the future: 30s when left out; 0 is the strict door, which refuses any issue instant ahead of the reading clock, so it fits only nodes whose clocks agree to the instant; at least 0, unlimited refused, since an unbounded tolerance admits any future issue instant. It governs that check alone: revocation compares generations.
- `MaxIdentifierBytes` — the longest user or device identifier `Put` and `RevokeAll` accept, refused before any round trip naming the identifier's field and its length, never its bytes: 255 when left out, at least 1, and `bound.UnlimitedCount()` admits any length; `RevocationGeneration` refuses no identifier.

## Nonce guard

[`NewNonceGuard(connection, NonceGuardConfig)`](./nonce_guard.go) returns a `*NonceGuard` implementing the security `NonceGuard` contract — the shared replay guard for multi-instance HMAC deployments. `Remember(runtime, nonce, ttl)` takes the ttl as a `bound.Duration` read against the security contract's `NonceTtlRule()` — an absent ttl, one under a millisecond and an unlimited one are refused as the error, naming the ttl — and records the nonce with a millisecond expiry in a single atomic round-trip (`SET NX PX` via a Lua script) and reports whether it was already seen, so there is no check-then-set race between instances. Because the recorded nonces live in Redis, a nonce replayed against **any** application instance is detected — something the in-process `security.InMemoryNonceGuard` cannot do.

- `NonceGuardConfig.KeyPrefix` — the key prefix, used verbatim; empty is the default `<namespace>:nonce`.
- `NonceGuardConfig.CallTimeout` — bounds one round trip of `Remember`: 1s when left out, at least 1ms, unlimited refused, a value outside the rule panicking at `NewNonceGuard` naming the field. Unbounded, a store that accepts connections but stops answering would hold the record for the client's write deadline — and every authenticator that consults the guard runs on the request path, where melody's http kernel attaches none. A request that already carries a tighter deadline keeps it.

```go
nonceGuard := rueidis.NewNonceGuard(connection, rueidis.NonceGuardConfig{})

tokenSource := security.NewHmacTokenSource(secrets, applications, security.HmacTokenSourceConfig{
    NonceGuard: nonceGuard,
})
```

The same guard fits any `security/contract.NonceGuard` slot, for example the TOTP authenticator's `ReplayGuard`. An error from `Remember` is what the HMAC source answers the unavailable token for: `503` with `Retry-After` on a protected route.

## Rate limiter

[`NewRateLimiter(connection, name, limit, window, RateLimiterConfig)`](./rate_limit.go) is a Redis-backed fixed-window limiter shared by every application instance — the distributed drop-in for the in-process limiters of the core `http/middleware` package. It implements `http/contract.RateLimiter`, so it goes straight into `middleware.RateLimitMiddleware`: `Allow(runtimeInstance, key, httpcontract.AllowOptions{})` charges one call on the runtime's context capped by the call timeout and answers a `RateLimitDecision`, `Remaining` and `Limit` on every call and `RetryAfter`, the counter's ttl, on a denial, `Reset(runtimeInstance, key)` drops one counter and answers its failure, and `Refund(runtimeInstance, key, units, httpcontract.RefundOptions{Window: decision.Window})` takes back up to `units` calls from the counter in one script, never below zero, its ttl kept, an absent counter left absent and a counter of another window left as it is: the counter is a hash holding the count and the
window's name, taken from the server's clock when the counter is created, which an admitted decision answers as `Window`, and a key of another type is left as it is, the call answering `WRONGTYPE` under the failure mode; `Name()` answers the name it was built with. The counter is incremented atomically in a single Lua round trip, so N instances enforce one shared limit; because the window is fixed rather than sliding, up to twice the limit can pass across a window edge. A counter is keyed `<KeyPrefix><name>:<key>`, under the
`<namespace>:rate_limiter:` prefix by default, not the third major's `melody:rate_limit:`, whose string counters a third-major replica sharing the store keeps incrementing during a rolling deploy, so two limiters over one client never share a counter, a limiter keeps its counters when its limit or window changes, and the limiter shares a Redis instance with the cache, the lock and the token store without colliding. The name is 1 to 64 bytes of `[A-Za-z0-9._-]`, the colon left out so the key splits one way only; a malformed name, a limit below 1 and a window below 1ms panic at construction naming the argument.

```go
limiter := rueidis.NewRateLimiter(connection, "login", 60, time.Minute, rueidis.RateLimiterConfig{})

rateLimit := middleware.RateLimitMiddleware(limiter, middleware.RateLimitConfig{})
```

[`RateLimiterConfig`](./rate_limit.go), every field being the default when left out, and a value outside its rule panicking at `NewRateLimiter`, naming the field:

- `KeyPrefix` — opens every counter, used verbatim; empty is the default `<namespace>:rate_limiter:`. A prefix ends with its separator, or `app:x` with the name `y` and `app:` with the name `xy` share a counter.
- `FailureMode` — `RateLimiterFailureClosed` when left out, or `RateLimiterFailureOpen`; any other value is refused, so a misspelt mode is not read as closed.
- `CallTimeout` — bounds one store round trip on top of the runtime's context: 250ms when left out, at least 1ms, unlimited refused.

**The limiter is fail-closed by default.** When Redis cannot be reached, every limited route denies traffic — the right default for login and one-time-password endpoints, where an outage must not lift the limit, but it also means a Redis outage takes those routes down with it. Pick `RateLimiterFailureOpen` deliberately for plain traffic shaping, where a store outage must not become an outage of every limited route. A store failure is returned beside the failure mode's decision, marked with `exception.MarkInfrastructureFailure` under both modes and unrecorded, so the http middleware and `RateLimitGate` record it once and, under the closed mode, answer the denial `503` with the kernel's `Retry-After`, not `429`, and do not call `OnLimitExceeded`; the caller's own cancellation or deadline is not marked. Marked are only the failures of a store that could not answer, by the lock's rule (a dial or network failure, the call timeout, `LOADING`, `CLUSTERDOWN`, `TRYAGAIN`, `READONLY`,
`MASTERDOWN`); a reply the store gave, `WRONGTYPE`, `NOPERM`, `OOM` or a reply of another shape, and this process's own closed connection are returned unmarked, the failure mode's decision beside them, so the middleware answers them as the application's error rather than an outage. A failed `Reset` is returned to its caller, who records it: a failed reset leaves an account's budget spent after a successful login. Construction panics on a nil connection.

## Server-Sent Event backplane

[`NewServerSentEventBackplane(connection, hub, ServerSentEventBackplaneConfig)`](./server_sent_event_backplane.go) makes the core `http.ServerSentEventHub` fan its broadcasts out across every application instance behind a load balancer over a Redis pub/sub channel — without it, a `Broadcast` reaches only the clients connected to the instance that emitted it. Each broadcast is published to a shared channel tagged with a per-instance random origin; a dedicated subscription forwards the events of other instances into the hub via `DeliverLocal` and skips the echo of its own origin, so nothing is delivered twice. The subscription re-subscribes with bounded backoff after a connection drop. The same hub backs the WebSocket integration, so both transports fan out cluster-wide.

The wire is `http.ServerSentEventBackplaneMessage`, marked with the format version and read by its exact keys. `ServerSentEventBackplaneConfig.SupportedFormatVersions` is the application's `Kernel().SupportedFormatVersions()`: a message an instance of the third major published, its event under the Go field names, is translated when `FormatVersion3` is listed, nil being the current version and `FormatVersion3`, and dropped as undecodable otherwise; a version without a translator or listed twice panics at `NewServerSentEventBackplane` naming the field.

```go
hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
backplane := rueidis.NewServerSentEventBackplane(connection, hub, rueidis.ServerSentEventBackplaneConfig{})
defer func() {
    _ = backplane.CloseWithContext(ctx)
}()
```

`NewServerSentEventBackplane` resolves its configuration first and then calls `hub.SetBackplane` itself, so a refused configuration leaves the hub without a backplane and, after construction, `hub.Broadcast(runtimeInstance, topic, event)` replicates automatically. `Publish` runs under the context of the runtime the broadcast was handed: a done context is refused before the event is encoded, with `sse backplane publish refused: the caller's context is done` and the context's cause, a nil runtime refused naming `door` `rueidis.ServerSentEventBackplane.Publish`, and the round trip is capped by `CallTimeout` within that context and ended by the backplane's close. The connection is caller-owned; `CloseWithContext` detaches the backplane and stops the subscription goroutine cleanly, but does not close the client. Delivery is best-effort like Server-Sent Events itself; `hub.BackplaneFailures()` counts broadcasts that could not be published.

[`ServerSentEventBackplaneConfig`](./server_sent_event_backplane.go), every field left out being the default, and a value outside its rule panicking at `NewServerSentEventBackplane`, naming the field:

- `Channel` — the shared pub/sub channel every instance publishes to and subscribes on, used verbatim; empty is the default `<namespace>:sse`, so applications sharing a Redis instance are kept apart by their namespaces.
- `Logger` — a `logging/contract.Logger` for subscription failures and reconnect attempts; nil is the emergency logger, standard error, and a typed nil is refused naming `ServerSentEventBackplaneConfig.Logger`.
- `Reconnect` — the backoff the subscription re-subscribes with after a connection drop, a [`ReconnectConfig`](./reconnect_config.go) whose `Backoff` is a `bound.Backoff`: `Initial` 1s and `Max` 30s when left out, both at least 1ms, unlimited refused; `Factor` 2 when left out, exactly 1 a constant backoff. A factor below 1 or NaN is refused, since it would decay the wait toward zero, and so is an initial backoff above the cap, naming both fields.
- `CallTimeout` — bounds one publish round trip: 1s when left out, at least 1ms, unlimited refused. The caller is typically an http handler broadcasting an event, and its context carries no deadline, so without a bound an unresponsive store holds the request instead of failing it. A publish that runs out of time is counted in `hub.BackplaneFailures()` like any other failed replication — the event reaches the local subscribers but not the other instances — so surface that counter as a metric if cross-instance delivery matters, and raise the timeout for a store whose round trip legitimately exceeds it. The timeout derives from the backplane's own context, so `CloseWithContext` also cancels a publish still in flight.

## Cache backend

Package: [`cache`](./cache). [`cache.NewBackend(connection, BackendConfig)`](./cache/backend.go) wraps the connection's client and exposes one runtime-first door per operation (`Get`, `Set`, `Delete`, `Has`, `Clear`, `ClearByPrefix`, `Many`, `SetMultiple`, `DeleteMultiple`, `Increment`, `Decrement`), `Set` and `SetMultiple` taking the `cachecontract.SetOptions` after the ttl, each round trip bounded by the earlier of the caller's deadline and `CallTimeout`. [`cache.NewBackendService(connection, BackendConfig)`](./cache/backend_service.go) is a container-friendly singleton wrapper implementing the core `cache/contract.Backend`. Both answer the core contract's `MaxKeyLength()` and `Closed()`: `MaxKeyLength()` answers `BackendConfig.MaxKeyLength` and `Closed()` whether `CloseWithContext` ran, so a `cache.NamespacedBackend` over either refuses a namespace that leaves no room for a key and answers a closed backend before it judges the key. The `rueidis.Client` is owned by the application,
not the backend: `Backend.CloseWithContext` does not close the client, so the same client can be shared with the locker, token store, and server-sent-event backplane without one component tearing it down for the others — close the client once during application shutdown.

`Increment` and `Decrement` write the count and its expiry in one Lua script, as the `cachecontract.CounterOptions` say: `INCRBY`, then `PEXPIRE` when the call creates the key, finds it without an expiry or `RefreshTtl` is set, or `PERSIST` for an unlimited ttl with `RefreshTtl` set, which removes an expiry the key carries; an unlimited ttl without `RefreshTtl` leaves the key's expiry as it is. The cache's redis user needs `EVALSHA` and `EVAL`, and, since a script's commands run under the caller's permissions, the commands the script runs: `INCRBY`, `PTTL`, `PEXPIRE`, `PERSIST` and `GET`.

`Backend.CloseWithContext` does end the backend: every later operation answers `cache backend is closed` rather than serving over a client whose owner already tore this backend down. A refusal of a malformed key names it by its first 128 bytes, a key too long with its length and `MaxKeyLength` beside it. `ClearByPrefix` refuses the empty prefix rather than reading it as the whole namespace: a prefix assembled at run time that comes out empty would otherwise wipe everything, which is the one outcome a prefixed delete exists to prevent — `Clear` is the door that means the whole namespace.

`ClearByPrefix` is what a [`cache.NamespacedBackend`](../../../v4/.documentation/package/CACHE.md#namespaces) over this backend runs for its `Clear`, and it costs a scan: a `SCAN MATCH <Prefix><prefix>*` walk of the whole keyspace, master by master on a cluster, the masters found by a `ROLE` round trip to each node as `PurgeExpired` describes, `ScanCount` keys a page, whatever share of it the prefix holds, then `UNLINK` of what matched, one `DeleteBatch` at a time, one command a batch on a standalone server and one per hash slot of the batch on a cluster, so the memory is reclaimed off the server's main thread. The prefix is matched literally, its glob characters (`*`, `?`, `[`, `]`, `\`) escaped, and always inside the backend's own `Prefix`, so it never reaches a key another backend or another application wrote. Each `SCAN` and `UNLINK` round trip is bounded by `CallTimeout` and the walk by the caller's context; a failure part-way leaves what it unlinked unlinked and names
`deletedBeforeFailure`, and the next call finishes the rest. A namespace cleared often over a large store is better served by keys that expire.

[`BackendConfig`](./cache/backend.go), every field left out being the default, and a value outside its rule answered as the error of `NewBackend` and `NewBackendService`, naming the field:

- `KeyPrefix` — the whole of the backend's isolation, used verbatim; empty is the default `<namespace>:cache:`, so applications and environments sharing a store are kept apart by their namespaces.
- `ScanCount` — the `COUNT` hint of the `SCAN` walk `Clear` and `ClearByPrefix` run: 1000 when left out, at least 1, unlimited refused. The walk deletes as it goes, one `DeleteBatch` at a time, so memory holds a batch whatever the key count; a failure part-way leaves the keys deleted so far deleted, its context naming `deletedBeforeFailure`, and a later `Clear` finishes the rest.
- `DeleteBatch` — how many keys one `UNLINK` batch of `Clear` and `ClearByPrefix` carries: 500 when left out, at least 1, unlimited refused.
- `MaxKeyLength` — the key bound the refusals are measured against, on the key the caller hands in, before the prefix: 1024 when left out, at least 1, unlimited refused.
- `CallTimeout` — bounds every round trip on top of the runtime's context, the earlier deadline winning, each `SCAN` and `UNLINK` round trip of a `Clear` or a `ClearByPrefix` on its own while the runtime's context bounds the walk, so the size of a namespace is not capped by it: 1s when left out, at least 1ms, unlimited refused. Unbounded, a request-path read against a store that accepts connections but stops answering would be retried for as long as the context allows and hang the handler. A round trip the call timeout cut answers `cache round trip was cut by BackendConfig.CallTimeout`, naming the field, the timeout and the door, with `cache.ErrCallTimeout` in its chain; one the caller's own deadline or cancellation cut answers the context's error without it, wrapped on `Increment` and `Decrement` under `cache counter operation failed`, so `errors.Is` holds where the identity and the message do not. Both still match `context.DeadlineExceeded`:

```go
if true == errors.Is(err, cache.ErrCallTimeout) {
    /* the store was slow, not the caller out of time */
}
```

### BackendFromRuntime

Helpers: [`cache.BackendFromRuntime`](./cache/backend_service.go) and `cache.BackendMustFromRuntime`

Answer the registered service's `*Backend`; every operation takes the caller's runtime first, so the request's deadline travels with each call. `BackendFromRuntime` answers a service absent or mistyped as the error, beside nil; `BackendMustFromRuntime` panics there instead:

```go
package main

func main() {
    backend, bindErr := rueidiscache.BackendFromRuntime(runtimeInstance, cache.ServiceCacheBackend)
    if nil != bindErr {
        return
    }

    backend.Get(runtimeInstance, "my-key")
}
```

## Session storage

[`NewSessionStorage(connection, SessionStorageConfig)`](./session_storage.go) returns a `*SessionStorage` implementing the framework's whole `sessioncontract.Storage` — `Load`, `Save`, `Delete`, `Touch`, `Shorten`, `Admit`, `CloseWithContext` — shared by every instance of the namespace: a session signed in on one replica is read, slid, capped and signed out on any other. Every door takes the caller's runtime first and refuses, in the contract's order, a nil runtime, a closed storage, a bad id, ttl, interval, account, limit or retention, then a done context (answered bare, unmarked), before any round trip; each door is one round trip, a Lua script but for `Load`, which makes a second one only to remove a value that does not decode, and `Admit` and `Shorten`, which first read the values so the script can store them without `_admissionPending` and with the recorded `_ttl` and `_storedTtl`, swapping them only while they are still the ones read, and `Touch` under the manager, which asks the
script whether the entry is due first, so a request between two touches costs one round trip, and only then reads the values and stores them with the touch's `_writtenAt` and `_storedTtl` in the write that moves the expiry, a save landing in between keeping its own values and the touch writing nothing, and `MaxValueBytes` refusing a `Save` alone, as the file storage's does, so these rewrites are written past it; a door's wait for a lazy dial and its round trips share `CallTimeout`. An error from a store or a dial that could not answer is marked with `exception.MarkInfrastructureFailure`, naming `SessionStorageConfig.CallTimeout` under `bound` when that bound cut it, so the kernel answers `503 session_unavailable` and never signs the user out. `CloseWithContext` refuses every later call and leaves the connection, which the container owns, open. It passes the framework's conformance table, [`storagetest.Run`](../../../v4/session/storagetest/storagetest.go), live, the rows the in-memory
and file storages run.

A door's error is marked by `exception.MarkInfrastructureFailure` by the same rule as the lock's: a dial or network failure, the call timeout and the replies `LOADING`, `CLUSTERDOWN`, `TRYAGAIN`, `READONLY` and `MASTERDOWN` are marked; any other reply (`WRONGTYPE` and the like), a reply the storage cannot read, this process's own closed connection and the caller's cancellation or deadline are not. The framework's session manager hands the storage's error on with the mark it carries, so a deterministic refusal answers 500 at request level and an outage 503.

Keys, under the prefix (`{<namespace>:session}:` when `KeyPrefix` is left out):

- `<prefix><hex SHA-256 of the id>` — a hash holding the values (`values`, the document `session.EncodeValues` writes, marked `"_melody": 4`) and the account's digest (`account`); its expiry is the store's own, `PEXPIRE` of the ttl at every save, none under an unlimited ttl, so a lapsed session is absent with no sweep. The store never holds nor receives a session id: every key, field, member and script argument carries the id's digest, so neither a reader of its data nor a reader of its command stream (`MONITOR`, a slow log, a replica) can replay a session cookie. A stored value no build can read — not json, without the marker, without its `values` object, or marked with an unreadable, repeated, current or earlier version — is removed with its place in the account's index at the load that meets it and answered absent, with one warning on `Logger`. A value marked with a later format version, which a later build sharing the store during a rolling deploy or a rollback reads, is answered
  absent and kept, with only the format version refusal warning.
- `<prefix>account:<hex SHA-256 of the account>` — the sorted set of the digests of the account's admitted ids, scored by the server's microsecond (`TIME`), raised past the newest so the order holds within one microsecond. Its expiry follows its longest-lived live entry after every save, touch, delete and admission: raised when an entry outlives it, recomputed from its members when the longest-lived one is shortened, removed or moved away, persisted while one entry has no expiry and given one back when that entry gets a ttl. A save of an entry held under no account, one that lapsed while a request held it included, records it here under the account its values carry, unless they mark the save that precedes the admission (`session.SavedAccount`).
- `<prefix>tombstone:<hex SHA-256 of the id>` — the fence: `rotated` or `deleted`, for the retention the manager hands in `DeleteOptions.Retention` / `AdmitOptions.Retention` (`ManagerConfig.TombstoneRetention`); absent writes none, unlimited is refused.
- `<prefix>live` — the count of `MaxSessions`: a sorted set of the digests of every stored entry, scored by the entry's expiry in milliseconds of the server's clock (`+inf` for none), with no expiry of its own; one member per live session, and one `r:<digest>` member per place a rotation reserved for its new id, scored by the reservation's end. `<prefix>live:cursor` holds the audit's position and the end of its last clean pass. Neither is kept under an unlimited cap: an unlimited storage removes both at its first save with `UNLINK`, freed off the server's thread, so the keys a bounded instance left over the prefix go — the ones it left before that save: a bounded instance still saving after it, the old ones of a rolling deploy from a cap to none, writes them again, with no expiry, and they stay until an unlimited instance restarts or `UNLINK <prefix>live <prefix>live:cursor` is run once the deploy ends. The other way, a rolling deploy from none to a cap, each old unlimited instance's
  first save removes the set the new bounded ones began to keep, so the cap under-counts, admitting more, never fewer, until every entry stored before is saved, touched or lapses. Every instance sharing a prefix must share the cap setting: an unlimited instance's saves are not counted and its deletes leave members the audit must remove, and the storage cannot tell the two settings apart over one prefix.

The fence across instances: a manager's tombstones are its own process's, so a request on instance A that loaded a session before instance B signed it out would write it back. `Delete` writes the tombstone in the same script that drops the entry and its place in the account's index, and `Save` refuses while it stands, answering an error whose chain holds `session.ErrSessionDeleted`, and `session.ErrSessionRotated` too after a rotation, so the kernel keeps the cookie the rotating request set and expires a signed-out one. A deletion of an id a rotation fenced keeps `rotated` as the cause and refreshes its retention, so a stale copy that one instance ends at its absolute lifetime never turns the rotation into a sign-out for the others. `Touch` moves the store's expiry (`PTTL`, compare, `PEXPIRE`) only when the entry is older than the interval; an entry saved with no expiry is never given one by a touch. `Admit` takes the id out of the account's index when its entry is held under no
account or another one, enters it with `ZADD` scored past the index's newest member unless `ZSCORE` finds it there, then, under a cap, drops the members whose entry is gone or held under another account, removes the account's oldest past the limit, never the id it admits, and fences each as `deleted` for `AdmitOptions.Retention`, in one script, so two sign-ins of one account on two instances are counted one after the other; it answers `EvictedCount` and no id, since the store keeps none, and the script's own fence stands in for the manager's burial on every instance. Under an unlimited cap the admission walks only 128 members of the index, from a random rank and wrapping past its end, so repeated sign-ins reach every member, dropping those whose entry is gone or held under another account, then records the entry and moves the index's expiry, so an account signing in again and again keeps an index about the size of its live sessions.

The cap: `MaxSessions` bounds the sessions the store holds at once across every instance sharing the prefix. The save of a new id, after the fence check, drops the members whose score has passed, reads the count and, at the cap, audits the set from the cursor, 128 members a batch, removing those whose entry is gone, until the count falls under the cap, it read `MaxSessionsAuditBatch` members, 8,192 by default, or one whole pass found every member held, and is refused when still at the cap: `the redis session storage is full`, naming `SessionStorageConfig.MaxSessions`, with `session.ErrStorageFull` in the chain marked an infrastructure failure, answered `503` with `Retry-After` and no cookie, nothing written. The save of a stored id, a touch and a shorten are never refused and move the member's score; a delete, the removal of an undecodable value and an admission's eviction remove it; all in the script that makes the change, so two instances never both take the last place. Nothing is
evicted to make room. A sign-in over a stored session is never refused as full: the rotation's delete, handed the new id in `DeleteOptions.ReplacedBy`, removes the old entry and reserves its place for the new id in one script, so no other writer can take it, and the new id's save takes the reservation instead of the count; a second rotation of the new id before its save hands the reservation on to the next id in its delete's script, and a delete of the new id frees it, which the manager runs for a rotated session the request clears or ends without saving; a reservation otherwise never saved lapses when the old entry would have, or after the retention for an entry with no expiry. A sign-in whose session was never stored is a new session. A refused save reads about 10 ms of the server (measured at 50,000 to 200,000 members); the pass goes on from the cursor at the next refused save, and once a whole pass, over as many refused saves as it takes, found every member held, the set counts as
clean for one second, or one millisecond per hundred members past 100,000 (ten seconds at the default cap), and a refusal inside that window audits one batch, so a flood of new sessions against a full store costs one whole pass a window. The count drifts two ways. An entry gone before its score, removed by an `allkeys-*` eviction or an operator's `DEL`, over-counts until the audit or its score removes it: up to `MaxSessions / MaxSessionsAuditBatch` new sessions (about 122 at the defaults, none at a cap at or under the batch) are refused before the pass reaches it, more only inside a clean window that began before it went. An entry with no member, stored while the cap was unlimited or before the set existed, or the set itself evicted, under-counts: the cap admits more than it should until those entries are saved, touched or lapse, never fewer.

The store must run `maxmemory-policy noeviction`. A `volatile-*` policy evicts the keys that carry an expiry, which every entry, account index and tombstone does, and an `allkeys-*` policy evicts any key: either may evict an entry before its expiry, which signs a user out, an account index, which lets the account hold sessions past its cap until each of its sessions is saved again and re-enters it, a tombstone, which lets a signed-out session's in-flight write bring it back, or the live set, which lets the store hold sessions past `MaxSessions`. Under `noeviction` a full store refuses the write, which the storage answers as an outage (`503`), never as a sign-out.

On a cluster every key a script touches must share one slot: the scripts declare the keys the caller can name (the entry, its tombstone, the account's index, the live set and its cursor) in `KEYS` and build the ones only the store knows (the index's members and their fences, the index an entry moves away from) from the prefix, so the prefix carries a hash tag. The default prefix does, `{<namespace>:session}:`, which keeps every session of the namespace in one slot of one shard; a `KeyPrefix` without a hash tag is refused at the first call on a cluster client, naming `SessionStorageConfig.KeyPrefix`.

[`SessionStorageConfig`](./session_storage.go), every field left out being the default and a value outside its rule panicking at `NewSessionStorage`, naming the field:

- `KeyPrefix` — the key prefix, used verbatim: `{<namespace>:session}:` when left out; on a cluster client it must carry a hash tag.
- `MaxValueBytes` — the largest encoded session `Save` stores, refused before any round trip naming the field, its cause `session.ErrSessionValueTooLarge` as the file storage's: 1 MiB when left out, at least 1 KiB, `bound.UnlimitedCount()` admitted. Size it against the store's memory: one entry per live session, plus one index per signed-in account and one tombstone per session ended within the retention.
- `CallTimeout` — bounds every door, the lazy dial and the round trip together: 1s when left out, at least 1ms, unlimited refused.
- `Logger` — receives the warning of a stored value refused by its format version, at most once a minute, and the warning `a stored session that does not decode was removed` (`UndecodableSessionRemovedMessage`), naming the key; nil journals nothing, a typed nil is refused. The module's `Session` role hands the container's logger when the field is left out.
- `SupportedFormatVersions` — the application's `Kernel().SupportedFormatVersions()`, resolved as `session.FileStorageConfig`'s; no earlier major wrote a redis session, so a value without the marker is refused whatever the list.
- `MaxSessions` — the sessions the store holds at once across instances: `DefaultSessionStorageMaxSessions`, 1,000,000, when left out, at least 1, `bound.UnlimitedCount()` for no cap and no count. Set in Go alone; the framework's `MELODY_HTTP_SESSION_MAX_SESSIONS` sizes the in-process storages and is not read here. A million entries of a typical size take 0.3 to 1 GiB, plus about 160 bytes each in the live set (measured with `MEMORY USAGE`: 32 MB at 200,000 members), 160 MB at the default cap.
- `MaxSessionsAuditBatch` — the members one refused save audits for entries gone behind the storage's back: `DefaultSessionStorageMaxSessionsAuditBatch`, 8,192, when left out, at least 128, unlimited refused, each refused at construction naming the field. A refused save costs about 1µs of the server a member it reads, so the default is about 10 ms; up to `MaxSessions / MaxSessionsAuditBatch` new sessions can be refused before the pass reaches a dead member, none when `MaxSessions` is at or under it, except inside a clean window for an entry that went after the window began.

The scripts use nothing past Redis 6.2. Registered through the module's `Session` role, the storage writes the boot warning `rueidis.sessionUnboundedTtl` when `MELODY_HTTP_SESSION_TTL` is `unlimited`, since every request that arrives without a session cookie and reads the session can then leave an entry no expiry removes, and under a bounded `MaxSessions` the warning says every new session is refused once the store holds that many, its context carrying `maxSessions`; `MELODY_BOOT_WARNINGS_IGNORED` may name it. The storage is the container's: a session manager built by hand over it keeps `session.ManagerConfig.OwnsStorage` false. The framework's manager (`application`) resolves it under `session.ServiceSessionStorage` and leaves the storage to the container.

## Plug-and-play registration

`rueidis.ConnectionMustFromRuntime(runtimeInstance)` and `rueidis.ConnectionMustFromResolver(ctx, resolver)` answer the registered connection the constructors taking a `*Connection` (the cache backend, the rate limiter, the nonce guard) are handed. The modules are the registration door. [`rueidis.NewModule`](./module.go) registers the connection service its `Connection` factory builds and, each behind a pointer to its configuration, the locker, the revocable token store and the session storage over it; [`rueidiscache.NewModule`](./cache/module.go) registers the cache backend over the same connection service. A provider resolves each through the matching `*MustFromResolver` helper, and a handler holding a runtime reads the client of the connection with `ClientMustFromRuntime(runtimeInstance)`:

```go
app.RegisterModule(rueidis.NewModule(rueidis.ModuleConfig{
    Connection: func(resolver containercontract.Resolver) (*rueidis.Connection, error) {
        return provider.Open(resolver.Runtime(), parameters)
    },
    ConnectionBuiltAtBoot: true,
    ConnectionBootFailure: container.BootFailureFailsBoot,
    Locker:                &rueidis.LockerConfig{},
    TokenStore:            &rueidis.TokenStoreConfig{},
    Session:               &rueidis.SessionStorageConfig{},
}))
app.RegisterModule(rueidiscache.NewModule(rueidiscache.ModuleConfig{Backend: rueidiscache.BackendConfig{}}))
```

| Field                   | Registers                                                    | Left out                                                 |
|-------------------------|--------------------------------------------------------------|----------------------------------------------------------|
| `Connection`            | `rueidis.ServiceConnection`, `"service.rueidis.connection"`  | nothing                                                  |
| `ConnectionBuiltAtBoot` | the connection built inside `Boot`, under the boot runtime   | built at its first resolution                            |
| `ConnectionBootFailure` | the registrar's boot failure mode of that build              | `BootFailureWarns`                                       |
| `Locker`                | core `lock.ServiceLocker`                                    | no locker; `&LockerConfig{}` is the default locker       |
| `TokenStore`            | `rueidis.ServiceTokenStore`, `"service.rueidis.token_store"` | no store; `&TokenStoreConfig{}` is the default store     |
| `Session`               | core `session.ServiceSessionStorage`                         | no storage; `&SessionStorageConfig{}` is the default one |

The module copies the configurations it is handed at `NewModule`, so a later edit of the caller's value is not observed, and resolves each at `RegisterServices`, so a value outside its rule fails the boot rather than the first resolve. A role with no `Connection`, `ConnectionBuiltAtBoot` with no `Connection`, and a `ConnectionBootFailure` with no connection built at boot are refused at boot naming the field. In the warning mode a cli process builds the connection at its first use; `BootFailureFailsBoot` connects in every process, a command included, and fails its boot when the store does not answer. The cache backend declares the connection as the service it is closed before, so an application that registers the cache module and no connection is refused at boot.
