# LOCK

The [`lock`](../../lock) package provides a distributed/named lock abstraction: a `Locker` creates named `Lock` values that can be acquired, released, and refreshed. The core package ships a dependency-free in-memory implementation; durable backends live in integrations.

## Scope

Locking is opt-in. The core defines the contract and an in-memory `Locker` (single-process, useful for tests and single-instance deployments). For cross-process locking, use an integration-backed `Locker` — Redis via [`rueidis`](../../../integrations/rueidis), MySQL `GET_LOCK` via [`bunorm/mysql`](../../../integrations/bunorm/mysql), or PostgreSQL session advisory locks via [`bunorm/pgsql`](../../../integrations/bunorm/pgsql) — which implement the same contract.

## Subpackages

- [`lock/contract`](../../lock/contract)\
  Public contracts for `Lock` and `Locker`.

## Responsibilities

- Define the abstraction:
    - [`Lock`](../../lock/contract/lock.go) — `Acquire` (non-blocking try), `Release`, `Refresh(runtime, RefreshOptions)`, its `Ttl` a `bound.Duration`, the lock's creation ttl when left out
    - [`Locker`](../../lock/contract/lock.go) — `CreateLock(name, CreateLockOptions) (Lock, error)`, its `Ttl` a `bound.Duration`; a lease locker refuses an unlimited one there, its cause `ErrUnlimitedTtlRefused`; it reaches no store
    - [`SharedLeaseLocker`](../../lock/contract/lock.go) — optional: `LeasesAcrossReplicas(runtimeInstance) (bool, error)`, answered true by a locker whose locks are leases every replica reaches (the Redis one), forwarded by the lazy locker, not answered by the in-memory, MySQL and PostgreSQL lockers; it refuses nothing, the cron tick dedup warns over a locker without it
    - [`LeasesAcrossReplicas(runtimeInstance, locker)`](../../lock/contract/lock.go) — the answer of a locker, false for one that does not answer `SharedLeaseLocker`
    - [`LockTtlRule()`](../../lock/contract/lock.go), [`ResolveLeaseTtl`](../../lock/contract/lock.go) and [`ResolveLeaseRefreshTtl`](../../lock/contract/lock.go) — the one reading every locker gives the ttl
- Provide an in-memory implementation:
    - [`InMemoryLocker`](../../lock/in_memory.go)
    - [`NewInMemoryLocker`](../../lock/in_memory.go)
- Provide the patterns built on the contract, so consumers do not hand-roll them:
    - [`CreateLock`](../../lock/create_lock.go) — asks a locker for a lock and refuses one answering neither a lock nor an error with `the locker answered no lock`, naming the lock; `RunExclusive`, `LeaderGate`, `NewExclusiveCommand`, the lazy locker and the outbox relay create their locks through it
    - [`RunExclusive`](../../lock/run_exclusive.go) — one run at a time across instances around a callback, the lock released when it returns
    - [`ExclusiveCommand`](../../lock/exclusive_command.go) — the same, as a CLI command decorator
    - [`LeaderGate`](../../lock/leader_gate.go) — become leader, renew, release on shutdown
    - [`NewLazyLocker`](../../lock/lazy_locker.go) — a `Locker` that resolves the registered one at its locks' first use
    - [`ResolvedLocker`](../../lock/lazy_locker.go) — the locker a lazy one resolves to, any other locker itself
- Provide container resolver helpers:
    - [`ServiceLocker`](../../lock/service_resolver.go)
    - [`LockerMustFromResolver`](../../lock/service_resolver.go)

## Semantics

- `Acquire` is a single, non-blocking attempt: it returns `(true, nil)` when the lock is taken and `(false, nil)` when it is already held by someone else.
- A `Lock` value owns its acquisition. `Release` and `Refresh` only affect the lock while this instance still owns one, and answer the no-op and the lost-lease error respectively when it owns none. Re-acquiring with the same `Lock` instance is reentrant on every backend.
- **How that ownership is NAMED differs per backend**, and the difference shows only when a call ends without an answer. [`InMemoryLocker`](../../lock/in_memory.go) stamps one token per `Lock` HANDLE, at `CreateLock`; it needs no more, because its acquire is a map write under a mutex and cannot half-succeed. The Redis backend mints one token per ACQUISITION and a re-acquisition extends the stored value instead of replacing it, so an acquire whose reply was lost can give back the lease it may have taken — it names its own attempt — without ever reclaiming one its caller is still inside. That give-back is detached and best-effort, and when it fails too — the same outage, inside the call timeout — the lease stays on a token the handle no longer knows, so THIS handle is refused like any other until the ttl lapses: the price of a lost reply is one lost round of a campaign, never two holders. The MySQL and PostgreSQL backends have no token and no lease at all: ownership there IS the pinned
  connection, which is why their reentrancy is described under Footguns & caveats in terms of that connection rather than of a token. Three kinds follow: the Redis backend holds leases every replica reaches and answers `SharedLeaseLocker`, the in-memory one holds leases inside the process, and the MySQL and PostgreSQL ones hold session locks; the last two do not answer it.
- **A `Lock` value is safe to drive from more than one goroutine**: every backend serialises its own three doors on the handle. The cost of that serialisation is that the doors WAIT for one another — a `Refresh` issued while an `Acquire` or a `Release` is in flight on the same handle is held until it returns, bounded by that call's own budget — so a lease shorter than twice that budget should be renewed from the goroutine that acquired it. What the serialisation does NOT buy is safety across handles for the same name — that is what the lock itself is for — nor a guarantee that work started under a lease is still inside it when the lease lapses, which is what `Refresh` exists to tell you.
- `Release` is best-effort and idempotent: releasing a lock this instance no longer holds is a no-op and reports no error (the Redis convention). `Refresh` is the authoritative liveness check — it returns an error when the lease has been lost. Use `Refresh`, not `Release`, to detect a lost lock.
- **The database lockers finish a probe their caller stopped waiting for.** `Refresh` on MySQL and PostgreSQL asks its pinned session on a context of its own, so a cancelled caller is never read as a lost lock. On a database that stopped answering, a `RunExclusive` or a leader gate being stopped returns up to two release timeouts late, 10s by default.
- **A store outage is an infrastructure failure on the Redis backend.** [`integrations/rueidis/v4`](../../../integrations/rueidis/v4/README.md)'s lock marks an error of `Acquire`, `Release` or `Refresh` through `exception.MarkInfrastructureFailure` when the store could not answer (a dial or network failure, its call timeout, a `LOADING`, `CLUSTERDOWN`, `TRYAGAIN`, `READONLY` or `MASTERDOWN` reply), never a reply the store gave otherwise, its own closed connection or the caller's cancellation. A marked error that reaches the error renderer answers 503 with `Retry-After`, an unmarked one 500; `exception.IsInfrastructureFailure` reads the mark, and a custom locker marks its own outages the same way.
- [`CreateLockOptions`](../../lock/contract/lock.go)`.Ttl` is the lease duration, a `bound.Duration` read against [`LockTtlRule()`](../../lock/contract/lock.go): 30s when left out, at least 1ms, `bound.UnlimitedDuration()` the session-style lock that holds until its connection drops. [`RefreshOptions`](../../lock/contract/lock.go)`.Ttl` is the lease a `Refresh` writes from now, the ttl the lock was created with when left out. The lease lockers, [`InMemoryLocker`](../../lock/in_memory.go) and the Redis backend, resolve them through [`ResolveLeaseTtl`](../../lock/contract/lock.go) at `Acquire` and [`ResolveLeaseRefreshTtl`](../../lock/contract/lock.go) at `Refresh`, and answer a ttl below 1ms or an unlimited one as the error, naming `CreateLockOptions.Ttl` or `RefreshOptions.Ttl`, so every lock they hand out lapses once its holder stops renewing it and a refresh cannot turn a leased lock into a permanent one. The in-memory locker opportunistically purges expired holders during `Acquire`,
  every `InMemoryLockerConfig.PurgeEvery` acquisitions; call `PurgeExpired()` (for example from a periodic task) to reclaim memory for locks that expire without an explicit `Release`. The Redis backend sets the key TTL; the MySQL and PostgreSQL backends have no TTL (their locks are held until release or connection close), so they ignore both options, every state of their ttl admitted, and their `Refresh` has nothing to extend — it instead verifies the lock is still held on its connection and returns an error if it has been lost, matching the lost-lock signal of the other backends.

## Usage

Userland takes a lock through [`RunExclusive`](#run-a-block-exclusively) or [`LeaderGate`](#elect-a-leader): they acquire under the caller's runtime, renew the lease while the work runs, hand the work a runtime cancelled before the lease could lapse, and release on a runtime the caller's cancellation does not reach.

```go
locker := lock.NewInMemoryLocker(lock.InMemoryLockerConfig{})

ran, runErr := lock.RunExclusive(runtimeInstance, locker, "picking:order:42", lock.ExclusiveOptions{Ttl: bound.Of(30 * time.Second)}, func(heldRuntime containercontract.Runtime) error {
    return pickOrder(heldRuntime, "42")
})
```

The lock has no runtime-bound view, unlike [cache](CACHE.md#the-bound-view), [storage](STORAGE.md#the-bound-view), the token store, the [http client](HTTPCLIENT.md#the-bound-view) and the bunorm registry: a lock acts between runtimes, it is taken under one and must be released even when that one has ended, and a view bound to a request would hand `Release` a context the request's cancellation ends, leaving the lock held until its ttl. The [`Lock`](../../lock/contract/lock.go) doors are for [implementing a locker](#implementing-a-locker).

Redis-backed (`integrations/rueidis`):

```go
locker := rueidis.NewLocker(connection, rueidis.LockerConfig{})
```

A lock of the redis locker is keyed `<namespace>:lock:<name>`, the connection's application namespace opening it, so applications sharing a store never take each other's locks; `LockerConfig.KeyPrefix` sets the prefix verbatim. A replica of the third major locks the bare name, so a job under a redis lock is upgraded by stopping every replica of the third major first.

MySQL-backed (`integrations/bunorm/mysql`):

```go
locker := mysql.NewLocker(database, mysql.LockerConfig{})
```

PostgreSQL-backed (`integrations/bunorm/pgsql`), the Postgres counterpart of the MySQL locker, built on session advisory locks (`pg_try_advisory_lock` / `pg_advisory_unlock`); lock names are hashed (FNV-1a, 64-bit) onto PostgreSQL's integer advisory-lock keys:

```go
locker := pgsql.NewLocker(database, pgsql.LockerConfig{})
```

### Run a block exclusively

[`RunExclusive`](../../lock/run_exclusive.go) acquires the named lock, runs the callback while holding it, and always releases afterwards, so the `ttl` acts only as crash-safety and never as the run cadence. It returns `(false, nil)` **without running the callback** when another holder owns the lock — so of N instances launched together, one runs the work. It is overlap protection, not a per-tick dedup: the lock is released when the callback returns, so two instances launched further apart than the work lasts both run it. The in-process cron runner deduplicates ticks itself ([`integrations/cron`](../../../integrations/cron/v4/README.md)), holding a lock for a window past the run with no renewal; on a session-style locker such a hold is a pinned connection.

```go
ran, runErr := lock.RunExclusive(
    runtimeInstance,
    locker,
    "billing:settle",
    lock.ExclusiveOptions{
        Ttl: bound.Of(30 * time.Second),
    },
    func(childRuntime containercontract.Runtime) error {
        return settleInvoices(childRuntime)
    },
)
```

While the callback runs, the lease is refreshed on a background goroutine at half the `ttl`. What decides is the lease clock: `RunExclusive` remembers the instant the last renewal it saw land lapses, dated from when that renewal was issued, and the lease's **demotion instant** is half a cadence before it — a quarter of the `ttl`. A timer demotes at that instant if no renewal has landed by then, whatever the store is doing, and every renewal is issued under a deadline that ends there, so a store that accepts the call and never answers cannot carry the demotion to the lapse, when a contender may already acquire. A renewal that fails is retried once, halfway to the demotion instant, so a single dropped renewal is survived by the one behind it; a renewal that answers only after the demotion instant does not save the lease, because nothing could tell in time that it would. A store whose renewals ignore their context cannot hold the demotion back either: each renewal runs on its own
goroutine, the callback is told to stop at the instant, and the lock is released once the renewal still on the wire has answered, so the release never overtakes it.

A stop ends the work, not the lease: the callback's runtime is cancelled, while the renewal runs on a context detached from the stop, so the lease is still renewed while the callback winds down and the lock is released when it returns; no peer acquires it in between. `ExclusiveOptions.StopRenewalLimit` bounds that renewal, 30s by default, at least 1ms and not below the refresh interval, unlimited renewing until the callback returns: past it the renewal ends, the lease lapses by itself and the run answers `exclusive run lost the lock lease while running` with the limit in its cause, since a callback that ignores its context can then overlap a peer. The runtime does not hand the lock package the application's teardown timeout, so align the two by hand: on defaults the teardown timeout is 10s, the limit 30s and Kubernetes' grace period 30s, so set the limit strictly below the forced exit of the process, or the release never lands and the limit never fires. When the limit passes a warning
is written at once, since the work may never return to carry the error. A session-style lock (an unlimited ttl) has no lease to lapse: its probe runs until the callback returns, and a `StopRenewalLimit` set beside it is refused naming the field, as a `ProbeInterval` beside a lease ttl is. A renewal that fails while the work winds down is judged by the lease clock like any other, so the lock store has to stay open until the work returns: a client closed under it reads as a lost lease. The leader gate's blocking `OnElected` hook is under the same rule, through `LeaderGateConfig.StopRenewalLimit`, and `OnLost` receives the limit's error.

Once the lease can no longer be saved, the demotion **cancels the child runtime** handed to the callback — the lease may now belong to another instance, so leader-only work must stop rather than keep going alongside it — and `RunExclusive` returns `(true, <exclusive run lost the lock lease while running>)` wrapping the renewal failure and carrying the callback's own error in its context.

`LeaderGate` demotes on the same lease clock, with one addition. A renewal that fails while the lease still runs costs nothing — the lease is the store's own promise that nobody else gets this lock until it lapses — so the gate stays in its term and the next renewal lands. It leaves when either the lease reaches its demotion instant with no renewal landed **or** `MaxConsecutiveRefreshFailures` renewals fail back to back, three by default. Renewals that land clear the count, so scattered losses on a lossy link never accumulate into a demotion.

The threshold covers the one case the lease clock cannot see: a gate configured with a cadence far denser than its lease would otherwise keep leader work running for the whole lease against a store that has plainly gone. At the default cadence of half the ttl it is unreachable — three renewals already outlast the lease — so an ordinary deployment is governed by the lease alone. Set it to `bound.UnlimitedCount()` to remove it entirely and leave only the lease clock. In session mode (an unlimited `ttl`) there is no lease and no lease clock, so the threshold is the only demotion signal, and an unlimited threshold beside an unlimited `ttl` is refused at construction, naming both fields, since the gate would then have no signal to end a term at all.

An `Acquire` that errors fails **closed**: `(false, err)`, because an unreachable store must not double-run the work. A shutdown is not an error: when the runtime context is already cancelled, an `Acquire` that fails with that cancellation returns `(false, nil)`, so a graceful stop does not read as a failed run. Either way the lock is released once, best effort and unlogged, on a context detached from the cancellation, since the store may have taken it before its answer was lost; the leader gate does the same before it backs off. The release always runs on a context detached from the run's cancellation, with no deadline of the helper's, the locker bounding its own release (the mysql and pgsql lockers by `LockerConfig.ReleaseTimeout`, the redis one by its call timeout), so a `SIGTERM` between a cron tick and its release cannot leave the lock held until the `ttl` lapses; a release that fails anyway — a store hiccup exactly at release time — is logged with the lock name and the cause,
because the lock then does stay held for up to a full `ttl` and the skips it causes would otherwise blame a run that is not happening.

[`ExclusiveOptions`](../../lock/run_exclusive.go) is everything the run declares beyond its locker and its lock name, its zero value the default: `Ttl`, 30s, at least 2ms, since under it the renewal cadence is floored at 1ms and a lease of 1.5ms or less is demoted before its first renewal, unlimited the session-style lock. An unlimited `Ttl` selects session-lock behaviour: there is no lease to extend, so the renewal becomes a liveness probe every `ProbeInterval`, 15s when left out, at least 1ms, unlimited refused, since a session never probed is lost unnoticed; `ProbeInterval` set beside a lease `Ttl`, which is renewed and never probed, is refused naming the field.

### Decorate a CLI command

[`NewExclusiveCommand`](../../lock/exclusive_command.go) wraps any `cli/contract.Command` in `RunExclusive` — overlap protection for a command launched on several instances: one run at a time, and a run shorter than the skew between two launches runs once per launch. The instances that do not get the lock **skip quietly with a zero exit code** (logging at info level through the runtime logger), so cron stays green everywhere.

```go
command := lock.NewExclusiveCommand(
    command.NewBillingSettleCommand(),
    locker,
    lock.ExclusiveCommandConfig{
        Ttl: bound.Of(30 * time.Second),
    },
)
```

[`ExclusiveCommandConfig`](../../lock/exclusive_command.go) carries `LockName`, `Ttl`, `StopRenewalLimit` (for a lease `Ttl` alone; set it to the cron runner's `ShutdownTimeout` when its commands may wind down longer than 30s) and `ProbeInterval` (for an unlimited `Ttl` alone), read as `ExclusiveOptions` reads them and resolved when the command is built, a refusal panicking naming the field. `LockName` left empty is the application namespace, `:command:` and the wrapped command's name, read at each run from the runtime's configuration, `melody:command:<name>` under the default namespace or with no configuration; a name set is used verbatim. Name one for when two differently-named commands must share one lock or one command needs distinct locks per deployment. `Name`, `Description` and `Flags` delegate to the wrapped command, so the decorator is transparent to the CLI.

### Elect a leader

[`NewLeaderGate`](../../lock/leader_gate.go) is the become-leader, renew-periodically, release-on-shutdown pattern for a long-running worker. `Run` blocks until the runtime context is cancelled and returns `nil` on a clean shutdown, so start it with `go gate.Run(runtimeInstance)` and gate the work on `IsLeader()`, or hook `OnElected`/`OnLost`.

```go
gate := lock.NewLeaderGate(
    locker,
    "importer:leader",
    lock.LeaderGateConfig{
        Ttl: bound.Of(30 * time.Second),
        OnElected: func(termRuntime containercontract.Runtime) {
            runImportLoop(termRuntime)
        },
        OnLost: func(termRuntime containercontract.Runtime, cause error) {
            logLostLeadership(cause)
        },
        OnCampaignError: func(termRuntime containercontract.Runtime, cause error) {
            logStoreOutage(cause)
        },
    },
)

go func() {
    if runErr := gate.Run(runtimeInstance); nil != runErr {
        logger.Error("leader gate stopped", exception.LogContext(runErr, exception.LogContextOptions{}))
    }
}()
```

[`LeaderGateConfig`](../../lock/leader_gate.go) is everything the gate declares beyond its locker and its lock name, resolved when the gate is built; every zero value is the default, the intervals derived from the `ttl`, and a field below its minimum panics naming it. A `RefreshInterval` above half the `ttl` is refused, naming the field and the ceiling, because a cadence slower than half the lease lets the lease lapse before the first refresh and two instances would both report leadership.

| Field                           | Default                                                    | Minimum                         | Unlimited                                                |
|---------------------------------|------------------------------------------------------------|---------------------------------|----------------------------------------------------------|
| `Ttl`                           | 30s                                                        | 2ms                             | the session-style lock, probed instead of renewed        |
| `RetryInterval`                 | half the `ttl`, at least 1s; 1s under an unlimited `ttl`   | 1ms                             | refused                                                  |
| `RefreshInterval`               | half the `ttl`, at least 1ms; 15s under an unlimited `ttl` | 1ms, and at most half the `ttl` | refused                                                  |
| `MaxConsecutiveRefreshFailures` | 3                                                          | 1                               | the lease clock alone; refused beside an unlimited `ttl` |
| `MaxCampaignBackoff`            | 1m, never below `RetryInterval`                            | 1ms                             | refused                                                  |
| `StopRenewalLimit`              | 30s                                                        | 1ms, at least `RefreshInterval` | renews until the hook returns                            |

The three hooks, none by default:

| Hook              | Meaning                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
|-------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `OnElected`       | runs on the `Run` goroutine right after election. A stop that arrives while the winning acquire runs releases the lock and opens no term, so it is not called. Its runtime carries a context cancelled when the lease is lost, so leader-only work stops instead of running alongside the new holder. While it blocks, the gate cannot campaign again. A panic out of it ends the term: the lock is released, `OnLost` (or the journal) receives the panic as the cause, and the gate campaigns again after `RetryInterval` |
| `OnLost`          | runs right after leadership is lost — to a failed renewal, whose error is the `cause`, or to a panic out of `OnElected`, which reaches it as the cause of a "leader gate hook panicked" error. Does **not** run on a clean shutdown, nor for `OnElected` panicking on its stopped context; it does run when a stopped term passes `StopRenewalLimit` or loses its lease while `OnElected` winds down                                                                                                                        |
| `OnCampaignError` | runs for every campaign that could not even ask the store who leads                                                                                                                                                                                                                                                                                                                                                                                                                                                         |

**The lease renewal is started before `OnElected` is invoked, and keeps running for the whole time the hook runs** — so a hook that legitimately outlives the `ttl` does not lose the lease under itself. Were it the other way round, nothing would renew while the hook worked: a hook outliving the `ttl` would see its lease reach the demotion instant with no renewal landed, the gate would demote on the lease clock and cancel the hook's runtime, and a second instance could acquire the lock.

An unlimited `Ttl` needs a session-style locker. [`NewLeaderGate`](../../lock/leader_gate.go) creates the lock once at construction and panics naming `LeaderGateConfig.Ttl` when the locker's `CreateLock` refuses the ttl, as the in-memory and the rueidis lockers do, a decorator over them included. A lazy locker answers its refusal at its first use, so `NewLazyLocker` is answered at the first campaign: `Run` reports the refusal once, through `OnCampaignError` when it is wired and as an error record otherwise, ends at once and returns it, with [`ErrUnlimitedTtlRefused`](../../lock/contract/lock.go) as its cause. [`NewExclusiveCommand`](../../lock/exclusive_command.go) panics the same way, naming `ExclusiveCommandConfig.Ttl`.

`Run` never aborts on any other `Acquire` error (a store outage): it backs off by doubling, capped at `MaxCampaignBackoff`, 1 minute by default, but never faster than `RetryInterval`, and resumes campaigning. Because such errors never abort it, they are also never returned: with no `OnCampaignError` wired, the gate logs each failed campaign through the runtime's logger — a store that stays down would otherwise be indistinguishable from a deployment that simply has no work to lead. A wired hook replaces the record rather than being echoed by it, and every hook runs behind a recover: a panicking hook is logged with its stack instead of unwinding the bare goroutine `Run` is documented to be started on and killing the process with the lock held. What the recover must not keep alive is the term: a panic out of `OnElected` ends the term it was leading — the lock is released, `OnLost` or the journal receives the panic as the lost cause with the hook's name, and the gate campaigns again after
`RetryInterval`, where another replica may win — because a gate parked on a term whose work died would renew a lease under nothing, answer `IsLeader` and report no failure, the false leader a crashed process used to prevent by handing the work over. `OnLost` and `OnCampaignError` run outside any term, so their panics end nothing. Both `Run` and `RunExclusive` refuse, before any lock is taken, a runtime whose scope is a typed nil: they re-wrap the runtime through `runtime.WithContext`, once inside the deferred release, and a refusal there kept the lock held for its whole ttl.

A lease is measured on the process's monotonic clock, which stops on Linux while the host is suspended. After a suspension longer than the ttl another replica may hold the lock while `IsLeader` still answers true here, and a `RunExclusive` callback still runs, until the next renewal is refused; the lock hands out no fencing token, so work that must not overlap carries a guard of its own in the store it writes to, a version column or a conditional write.

Each campaign creates a **fresh** `Lock`: every `CreateLock` mints a new owner token, and reusing a lock after losing it would alias tokens with whoever took it over.

### Resolve the locker lazily

A CLI command or an HTTP middleware assembled during boot needs a `Locker` before the container is safe to resolve from. [`NewLazyLocker(resolver)`](../../lock/lazy_locker.go) returns a `Locker` whose locks resolve `service.lock.locker` at their first `Acquire`, `Release` or `Refresh`, or when the lazy locker is asked `LeasesAcrossReplicas` or handed to `ResolvedLocker`, under the runtime handed to it: its context bounds the wait on a locker another goroutine is building, and the locker's provider reads its kind, `KindRequest` in a handler, `KindRun` in a command; a successful resolution is reused thereafter. [`ResolvedLocker(runtimeInstance, locker)`](../../lock/lazy_locker.go) answers the locker a lazy one resolves to and any other locker itself, so a diagnostic names the backend behind the wrapper. Built during boot over the container with no `service.lock.locker` registered, it fails the boot, naming the line that called `NewLazyLocker`.

```go
locker := lock.NewLazyLocker(resolver)

exclusiveCommand := lock.NewExclusiveCommand(inner, locker, lock.ExclusiveCommandConfig{})
```

A failed resolution never panics: `CreateLock` resolves nothing and always hands back a lock, whose method reports the resolution error it met, so `LeaderGate` and `RunExclusive` see it as the acquire error they already handle (and fail closed), and the resolution is retried at the next method call.

## Implementing a locker

A backend implements [`Locker`](../../lock/contract/lock.go) and its [`Lock`](../../lock/contract/lock.go): `CreateLock` reaches no store, `Acquire` is one non-blocking attempt, `Release` bounds its own round trip and may be handed a context that is never done, and `Refresh` answers the lost lease as an error; a lease locker reads the ttl through `ResolveLeaseTtl` and `ResolveLeaseRefreshTtl`.

A test or a backend probe that drives the doors itself releases on a runtime detached from its cancellation, as the helpers do: a backend that runs the release under the runtime's context, the redis locker among them, refuses a request that already ended, and the lock stays held until its ttl. The mysql and pgsql lockers detach the release themselves; the in-memory one refuses a nil runtime and an ended one at every door, as the redis locker does:

```go
pickingLock, createErr := locker.CreateLock("picking:order:42", lockcontract.CreateLockOptions{Ttl: bound.Of(30 * time.Second)})
if nil != createErr {
    return createErr
}

acquired, acquireErr := pickingLock.Acquire(runtimeInstance)
if nil != acquireErr || false == acquired {
    return acquireErr
}

defer pickingLock.Release(runtime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
```

## Footguns & caveats

- Locking is opt-in and userland-wired; the framework registers no default `Locker`.
- [`InMemoryLocker`](../../lock/in_memory.go) is single-process only — it does not coordinate across instances. Use a Redis or MySQL backend for horizontal scaling.
- MySQL `GET_LOCK` is per-session: the backend pins a dedicated connection for the lifetime of a held lock and releases it on `Release`. It has no lease expiry, so a crashed process releases the lock only when its connection closes.
- A reentrant `Acquire` on a MySQL lock re-verifies that its pinned connection still holds the lock before returning `(true, nil)`; if that connection was dropped (so MySQL already released the lock), it transparently re-acquires on a fresh connection instead of falsely reporting the lost lock as still held.
- PostgreSQL session advisory locks mirror the MySQL semantics: the backend pins a dedicated connection per held lock (released on `Release` or connection close, so a crashed process releases the lock when its connection closes) and a reentrant `Acquire` re-verifies the pinned connection still holds the lock before returning `(true, nil)`. Release always runs on a fresh context, so a cancelled request context cannot leave the advisory lock held on a connection returned to the pool. Names are FNV-1a-hashed to the 64-bit advisory key, so two distinct names can in principle collide onto the same lock.
- `Acquire` does not block or retry; implement waiting in userland if needed — or use [`RunExclusive`](../../lock/run_exclusive.go) / [`LeaderGate`](../../lock/leader_gate.go), which campaign on a cadence rather than blocking.
- `RunExclusive` and `LeaderGate` both **fail closed** on an acquire error: the work does not run. A store outage therefore stops the exclusive work rather than risking two instances doing it at once.
- `LeaderGate.Run` swallows store outages by design and returns `nil` on a clean shutdown, so its return value carries a diagnostic only for an unlimited ttl a lease lock refuses. Each failed campaign and each lost term is logged through the runtime's logger unless the matching hook is wired, in which case the hook owns the record.
- `ExclusiveCommand` exits **zero** when another instance holds the lock. That is what keeps a cron fleet green, but it also means "did not run" is not distinguishable from "ran successfully" by exit code alone; read the info-level skip log instead.
- An unlimited `ttl` handed to `RunExclusive` or `LeaderGate` selects session-lock behaviour (probe instead of renew). Passing one to a *lease* backend, the Redis or the in-memory locker, is a misconfiguration, not a mode switch: `CreateLock` refuses it, naming the ttl, so `NewLeaderGate` and `NewExclusiveCommand` refuse it at construction, a lazy locker at its first use, which ends `Run` and fails `RunExclusive`.

## Userland API

### Contracts (`lock/contract`)

- [`Lock`](../../lock/contract/lock.go) — the door a locker implements; userland runs under `RunExclusive` or `LeaderGate`
- [`Locker`](../../lock/contract/lock.go)
- [`CreateLockOptions`](../../lock/contract/lock.go) — `Ttl`, read against `LockTtlRule()`
- [`RefreshOptions`](../../lock/contract/lock.go) — `Ttl`, the lock's creation ttl when left out
- [`LockTtlRule()`](../../lock/contract/lock.go) — 30s, at least 1ms, unlimited admitted
- [`ResolveLeaseTtl(ttl bound.Duration) (time.Duration, error)`](../../lock/contract/lock.go) — the reading of a lease locker at `Acquire`, unlimited refused
- [`ResolveLeaseRefreshTtl(ttl bound.Duration) (time.Duration, error)`](../../lock/contract/lock.go) — the same at `Refresh`, a refusal naming `RefreshOptions.Ttl`

### Types and constructors (`lock`)

- [`InMemoryLocker`](../../lock/in_memory.go)
- [`NewInMemoryLocker(config InMemoryLockerConfig) *InMemoryLocker`](../../lock/in_memory.go) — [`InMemoryLockerConfig`](../../lock/in_memory.go) holds `Clock`, the system clock when left out, a typed nil refused naming `InMemoryLockerConfig.Clock`, and `PurgeEvery`, the acquisitions between two sweeps of the expired holders, `DefaultInMemoryLockerPurgeEvery` (512) when left out, at least 1, `bound.UnlimitedCount()` leaving the sweep to `PurgeExpired`, a refused value a panic naming the field
    - `PurgeExpired() int` — reclaims memory for locks that expired without an explicit `Release`, returning the count purged

### Exclusive execution (`lock`)

- [`RunExclusive(runtimeInstance containercontract.Runtime, locker lockcontract.Locker, name string, options ExclusiveOptions, callback func(containercontract.Runtime) error) (bool, error)`](../../lock/run_exclusive.go)
- [`ExclusiveOptions`](../../lock/run_exclusive.go) — `Ttl`, `StopRenewalLimit`, `ProbeInterval`
- [`ExclusiveCommand`](../../lock/exclusive_command.go) — implements `cli/contract.Command`
    - [`NewExclusiveCommand(command clicontract.Command, locker lockcontract.Locker, config ExclusiveCommandConfig) *ExclusiveCommand`](../../lock/exclusive_command.go)
- [`ExclusiveCommandConfig`](../../lock/exclusive_command.go) — `LockName`, `Ttl`, `StopRenewalLimit`, `ProbeInterval`

### Leader election (`lock`)

- [`LeaderGate`](../../lock/leader_gate.go)
    - [`NewLeaderGate(locker lockcontract.Locker, name string, config LeaderGateConfig) *LeaderGate`](../../lock/leader_gate.go)
    - `Run(runtimeInstance containercontract.Runtime) error`
    - `IsLeader() bool`
- [`LeaderGateConfig`](../../lock/leader_gate.go) — `Ttl`, `RetryInterval`, `RefreshInterval`, `MaxConsecutiveRefreshFailures`, `MaxCampaignBackoff`, `StopRenewalLimit`, `OnElected`, `OnLost`, `OnCampaignError`

### Container helpers (`lock`)

- [`const ServiceLocker`](../../lock/service_resolver.go) (`"service.lock.locker"`)
- [`LockerMustFromRuntime(containercontract.Runtime) lockcontract.Locker`](../../lock/service_resolver.go)
- [`LockerMustFromResolver(context.Context, containercontract.Resolver) lockcontract.Locker`](../../lock/service_resolver.go)
- [`NewLazyLocker(resolver containercontract.Resolver) lockcontract.Locker`](../../lock/lazy_locker.go)
- [`ResolvedLocker(runtimeInstance containercontract.Runtime, locker lockcontract.Locker) (lockcontract.Locker, error)`](../../lock/lazy_locker.go)
