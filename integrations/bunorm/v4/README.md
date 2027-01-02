# Bun ORM integration (v4)

This directory contains the **optional Bun ORM integration** for Melody v4.

The integration is split into independent Go modules so consumers depend only on what they need:

- Core (dialect-agnostic): [`./`](./)
- MySQL provider: [`../mysql/v4/`](../mysql/v4/)
- PostgreSQL provider: [`../pgsql/v4/`](../pgsql/v4/)
- Migration CLI commands: [`../migrate/v4/`](../migrate/v4/)
- Encrypted columns and the bulk `melody:encrypt:database` command, a package of the core module: [`./encrypt/`](./encrypt/)
- Entity audit trail, a package of the core module: [`./audit/`](./audit/)

Import path: `github.com/precision-soft/melody/integrations/bunorm/v4`

## What you get

- A dialect-agnostic **manager registry** ([`bunorm.ManagerRegistry`](./manager_registry.go)) that:
    - Caches one [`bunorm.Manager`](./manager.go) **1:1** per provider definition ([`bunorm.ProviderDefinition`](./provider_definition.go)).
    - Supports **exactly one default** provider (error if multiple defaults).
    - Falls back to the **first** provider as default if none is marked.
- A [`bunorm.Manager`](./manager.go) that owns a single Bun database handle and exposes `DefinitionName()`, `Database() *bun.DB`, and `CloseWithContext(context.Context) error`, which waits for the database's close up to the deadline and answers the deadline's error past it while the close goes on in the background.
- A [`bunorm.ReadWriteSplitter`](./split.go) that routes writes to a primary manager and reads to one or more replica managers held in the same registry.

## Connection parameters

A provider opens a database from an explicit [`bunorm.ConnectionParameters`](./connection_parameters.go) value (`Host`, `Port`, `Database`, `User`, `Password`) — the caller reads these from config/environment and passes them in. `SafeContext()` returns the parameters with the password omitted, suitable for logging.

The [`bunorm.Provider`](./provider.go) contract has one open door per purpose, each taking the runtime it runs under first:

```go
Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)
OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)
```

`Open` answers a fresh pool for request traffic, whose ownership passes to the registry. `OpenForMigration` answers the connection the migration commands run on, with whatever the provider tunes for a DDL statement that runs for minutes (the `mysql` and `pgsql` providers lift their read and write deadlines); a provider with nothing to tune answers its `Open`:

```go
func (instance *Provider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}
```

A provider refuses a nil runtime, or one carrying no context, and refuses a context already done before its attempt; its retry wait watches the runtime's context beside the clock. The registry hands each door the caller's runtime over a context its own `Close` also ends, so the retry wait stops when the caller leaves or the registry closes. The registry closes every database it decides not to keep, one handed back beside an error or one that lands after `Close`, so an `Open` answering a shared or memoized `*bun.DB` would have its live pool closed underneath it. A DDL statement cut by a request pool's read or write deadline is cut outside any transaction the database would roll back, which is why `OpenForMigration` lifts them. The registry is container-level on purpose: a `*bun.DB` is a connection pool, and per-unit work takes a transaction or a `Conn` from it, not a pool per scope.

## Usage

The pattern is:

1. Register a `*bunorm.ManagerRegistry` service (explicit id), built from one `ProviderDefinition` per database.
2. Register the default `*bunorm.Manager` as a service that can be autowired by type.
3. Consume `*bunorm.Manager` (default) in your services/handlers.
4. Optionally, resolve the registry and request a named manager for a non-default database.

### Service registration example

```go
package main

import (
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/logging"
)

const (
    ServiceManagerDefaultId = "service.bunorm.default_manager"

    ManagerPrimaryName = "primary"
    ManagerAdminName   = "admin"
)

/* the parameters the application declares, each fed by a key of its own in ApplicationConfig.EnvironmentKeys */
const (
    parameterPrimaryHost     = "database.primary.host"
    parameterPrimaryPort     = "database.primary.port"
    parameterPrimaryDatabase = "database.primary.database"
    parameterPrimaryUser     = "database.primary.user"
    parameterPrimaryPassword = "database.primary.password"
    parameterAdminHost       = "database.admin.host"
    parameterAdminPort       = "database.admin.port"
    parameterAdminDatabase   = "database.admin.database"
    parameterAdminUser       = "database.admin.user"
    parameterAdminPassword   = "database.admin.password"
)

func RegisterDatabaseServices(registrar applicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        melodybunorm.ServiceManagerRegistry,
        func(resolver containercontract.Resolver) (*melodybunorm.ManagerRegistry, error) {
            configuration := config.ConfigMustFromResolver(resolver.Runtime().Context(), resolver)

            return melodybunorm.NewManagerRegistry(
                []melodybunorm.ProviderDefinition{
                    melodybunorm.ProviderDefinition{
                        Name:     ManagerPrimaryName,
                        Provider: melodymysql.NewProvider(melodymysql.ProviderConfig{}),
                        Parameters: melodybunorm.ConnectionParameters{
                            Host:     configuration.MustGet(parameterPrimaryHost).MustString(),
                            Port:     configuration.MustGet(parameterPrimaryPort).MustString(),
                            Database: configuration.MustGet(parameterPrimaryDatabase).MustString(),
                            User:     configuration.MustGet(parameterPrimaryUser).MustString(),
                            Password: configuration.MustGet(parameterPrimaryPassword).MustString(),
                        },
                        IsDefault: true,
                    },
                    melodybunorm.ProviderDefinition{
                        Name:     ManagerAdminName,
                        Provider: melodymysql.NewProvider(melodymysql.ProviderConfig{}),
                        Parameters: melodybunorm.ConnectionParameters{
                            Host:     configuration.MustGet(parameterAdminHost).MustString(),
                            Port:     configuration.MustGet(parameterAdminPort).MustString(),
                            Database: configuration.MustGet(parameterAdminDatabase).MustString(),
                            User:     configuration.MustGet(parameterAdminUser).MustString(),
                            Password: configuration.MustGet(parameterAdminPassword).MustString(),
                        },
                    },
                },
                melodybunorm.ManagerRegistryConfig{Logger: logging.LoggerMustFromResolver(resolver.Runtime().Context(), resolver)},
            )
        },
        containercontract.RegisterOptions{},
    )

    registrar.RegisterService(
        ServiceManagerDefaultId,
        func(resolver containercontract.Resolver) (*melodybunorm.Manager, error) {
            registry := container.MustFromResolver[*melodybunorm.ManagerRegistry](resolver.Runtime().Context(), resolver, melodybunorm.ServiceManagerRegistry)

            return melodybunorm.For(resolver.Runtime(), registry).DefaultManager()
        },
        containercontract.RegisterOptions{},
    )
}
```

[`NewManagerRegistry`](./manager_registry.go) takes the provider definitions as a slice, then a [`ManagerRegistryConfig`](./manager_registry.go) whose `Logger` is handed to every `Provider.Open` and `Provider.OpenForMigration`; it captures no context. It fails with `ErrNoProviderDefinitions` when no definition is given, and refuses a definition by its position and name, in this order: an empty name, a nil provider, an empty `Parameters.Host` (`ErrConnectionHostIsRequired`) or `Parameters.Database` (`ErrConnectionDatabaseIsRequired`), the field named in the refusal's context, a `Parameters.Host` carrying a colon that is not an IPv6 literal, a `host:port` (`ErrConnectionHostIsInvalid`, naming `ProviderDefinition.Parameters.Host`; `ValidateHost` is the check), a `Parameters.Port` that is not a decimal port from 1 to 65535 (`ErrConnectionPortIsInvalid`, naming `ProviderDefinition.Parameters.Port`), parameters the provider refuses when it implements `ConnectionParametersValidator`
(`ErrConnectionParametersRefused`, the provider's refusal beside it; the `pgsql` provider refuses an empty `User` there), a duplicate name, and more than one default. `User` and `Password` stay free, since a socket or a trust-authenticated local database has neither, and an empty `Port` dials the driver's default. Because this major hands providers the connection values rather than the configuration keys they came from, this registry declares no credential of its own and carries no marking door: arming the framework's redaction is the application's call, through the parameter registrar's own `RegisterSecretParameter` for a parameter the application declares and a `.env` key declared `Secret` in `ApplicationConfig.EnvironmentKeys`, which marks the parameter it feeds; `MarkParameterSecret` takes a parameter name, never a key. The mark propagates to every parameter whose template reads the secret, so the assembled dsn is redacted with it and `debug:parameters` masks the password in a
process that never opens a connection. Opening a connection also routes bun's own diagnostic channel into the application's journal through `RouteDiagnostics`.

Bun's logger is one variable for the whole process, so it is SET once — but what is set is a forwarder onto a destination `RouteDiagnostics` replaces whenever it is called with a different logger, and the destination is what decides where a record goes; a routing on the logger already installed changes nothing, so the providers routing on every open allocate nothing. A process that builds, closes and rebuilds its application therefore has each lifecycle take the channel back, where the first one used to keep it for the life of the process and every later lifecycle's diagnostics were dropped into a logger that was closed. `ResetDiagnostics()` hands the channel back to standard error, which is where bun writes when nobody routes it at all; it is the door for a host process that keeps its own reporting for bun. The registry's own `CloseWithContext` hands the channel back only when it is its own — routed to the registry's logger — so a second registry in the same process keeps its channel
through the first one's teardown. Two registries built on one logger are two owners, not one: each hands its providers the logger under an identity of its own, so whichever opened last holds the channel, and a close hands it back only while that registry's own routing is the live one — the survivor's routing is left in place, and its next open takes the channel again.

Every door that opens takes the runtime it runs under first — `Manager(runtimeInstance, name)`, `MustManager`, `Database`, `MustDatabase`, `DefaultManager(runtimeInstance)`, `MustDefaultManager`, `DefaultDatabase`, `MustDefaultDatabase` and `MigrationDatabase(runtimeInstance, name)` — and the provider is handed that runtime over a context the caller's own context and the registry's `CloseWithContext` both end, so a request that goes away, a cli run that is cancelled or a teardown stops a retry loop instead of sleeping through its whole budget. A nil runtime, a typed nil and one carrying no context are refused with "the runtime is nil or carries no context", one carrying no scope with "the runtime carries no scope", before the registry is locked; a caller whose context is already done is refused before an open starts, nothing dialled, held or memoized, and a manager already opened is answered whatever the context. Concurrent callers of one name coalesce onto one open, the first
caller's: a waiter whose own context ends leaves with that context's cause, the open going on for its opener, and when the open ended by its opener's context, a waiter whose context is still live opens again, so no caller ever receives another caller's cancellation. The container applies the same rule to a provider that opens a database, so callers coalesced on the container's creation above the registry are not failed by the first caller's hang-up either. A failed open is never memoized. `HasProviderDefinition`, `CloseMigrationDatabase` and `CloseWithContext` take no runtime.

The logger is written once, at construction, so the registry is built where the application's logger exists — inside its provider, as the sample does, resolving the logging service. Left out, it is the emergency logger, standard error; a typed nil holding no value is refused as `manager registry logger is a typed nil`, naming `ManagerRegistryConfig.Logger`.

A provider receives the registry's own logger, which carries the application's under an identity the registry owns: read it through `loggingcontract.Logger` and do not assert its concrete type. It forwards the logger's level threshold, and it is how the registry recognises a routing made through it whatever the logger's own comparability — a logger held by value, carrying a slice, a map or a func, is recognised at the registry's `CloseWithContext` like any other. `CloseWithContext` retires the logger handed out, and a routing through a retired logger routes nothing, so an open still in flight when the registry closed cannot take bun's channel back onto it.

**Register the registry with a provider that RESOLVES the logging service rather than one that captures a pre-built registry.** The container records a teardown dependency at the moment one service resolves another and closes dependents before their dependencies, so a resolving provider gets the registry closed ahead of the journal for free — which is what lets its `CloseWithContext` tear down the pools and hand bun's channel back while the journal is still open. A capturing provider resolves nothing, declares nothing, and leaves the two closes ordered by coincidence; where a provider genuinely has nothing to resolve, the registration's `RegisterOptions.TeardownDependencyNames` writes the same edge declaratively.

`CloseWithContext(ctx)` ends every pool the registry memoized, then WAITS for the opens that were still in flight when it published its refusal — and it ENDS them: the refusal fires the registry's close signal, which ends the context of every open in flight and which every provider of this repository honours in its retry sleeps and its dials, so an open in flight returns instead of dialling on, an open that returns ends its own freshly opened database against the closed flag, and nothing leaks, and no further attempt routes bun's diagnostics back onto the logger the teardown hands back. The wait ends with the deadline of the context handed to `CloseWithContext`, the door the framework container's ordered teardown calls under its budget; a direct teardown that wants no bound hands `context.Background()`. A dial a driver does not cut on cancellation ends when the driver gives up, which can outlive a teardown, so the answer then names the opens it stopped waiting for rather than having
ended them. A nil context waits without a bound. The pools are torn down whatever the deadline says: the deadline bounds only the wait, for each pool's close, the migration connections' included, whose close goes on in the background past it, and for the opens in flight.

`MigrationDatabase(runtimeInstance, name)` answers the connection the provider's `OpenForMigration` opened for the definition, opened once per name and shared. It and `CloseMigrationDatabase` refuse an empty name under `ErrProviderDefinitionNameIsRequired`, as every door of the registry does; `DefaultProviderDefinitionName()` names the default definition for a caller that has no name. A provider with nothing to tune answers its `Open` there, a second pool kept apart from the request pool; one that answers the very `*bun.DB` the registry holds as that name's pool is recognised by identity and shared with it, neither kept as a migration connection nor closed by a release, whichever of `MigrationDatabase` and `Manager` opened it first. A caller whose context is already done is refused before anything is opened or held, a connection already kept for the name included. `CloseMigrationDatabase(name)` releases one hold on the dedicated migration connection for one definition — every
`MigrationDatabase` takes a hold, so two migration commands in one process share the connection — and with the last hold ends it and forgets it, so the next `MigrationDatabase` for that name opens a fresh one. That connection is not a request pool and must not live like one: it deliberately lifts the driver's read and write deadlines and recycles nothing, which is right for a DDL statement that runs for minutes and wrong for anything that then sits idle. The migration commands call it on their way out; the registry's `CloseWithContext` stays the net underneath for whatever did not. An empty name selects the default definition, a name with no migration connection is not an error, and a closed registry refuses it.

[`HasProviderDefinition(name)`](./manager_registry.go) answers whether a definition is registered under the name, without opening anything — the question of a command that only labels a manager. The `migrate` module's `db:create` asks it, since it writes its file from the migrations collection alone and no longer opens the database that used to validate `--manager`.

### Consuming the default database

```go
package main

import melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"

type ApiService struct {
    databaseManager *melodybunorm.Manager
}

func NewApiService(databaseManager *melodybunorm.Manager) *ApiService {
    return &ApiService{databaseManager: databaseManager}
}

func (instance *ApiService) Database() {
    database := instance.databaseManager.Database()
    _ = database
}
```

### Consuming a non-default database

```go
adminManager := melodybunorm.MustFromRuntime(runtimeInstance, melodybunorm.ServiceManagerRegistry).MustManager(ManagerAdminName)
adminDatabase := adminManager.Database()
```

### The bound registry

A handler, a command or a subscriber calls the registry through [`bunorm.Bound`](./bound.go), the registry bound to the runtime it runs under: its nine doors, `Manager`, `MustManager`, `Database`, `MustDatabase`, `DefaultManager`, `MustDefaultManager`, `DefaultDatabase`, `MustDefaultDatabase` and `MigrationDatabase`, take no runtime, and `Runtime()` and `Registry()` answer the two halves. `FromRuntime(runtimeInstance, serviceName)` resolves the registry the application registered under its own name through the runtime's scope and binds it, the module registering none, and answers a missing one as the error beside the zero view; `MustFromRuntime(runtimeInstance, serviceName)` panics there instead; `For(runtimeInstance, registry)` binds a registry already in hand and allocates nothing. The view is a value for one request, one run or one delivery, never kept in a service, a goroutine that outlives the runtime or a field; a call that needs another deadline binds again over
`runtime.WithContext`.

```go
boundRegistry, bindErr := melodybunorm.FromRuntime(runtimeInstance, melodybunorm.ServiceManagerRegistry)
if nil != bindErr {
    return nil, bindErr
}

reportDatabase, openErr := boundRegistry.Database(ManagerAdminName)
```

A zero view, or one over no registry, refuses its five error doors with `manager registry is nil`, and its four `Must…` doors panic with that refusal. `MigrationDatabase` takes its hold through the view; the hold is released through `boundRegistry.Registry().CloseMigrationDatabase(name)`, which takes no runtime, as `HasProviderDefinition` and `CloseWithContext` do. The splitter has no view: `splitter.Reader(runtimeInstance)` is one call per query function. The wiring generator refuses a constructor argument of type `bunorm.Bound`, by value or by pointer: bind it inside the method, from the runtime.

### A database that does not answer

`registry.MarkOutage(name, err)` marks a failure of the connection `name` as an infrastructure failure when it says the database does not answer, so the error renderer answers it `503` with `Retry-After`; `registry.IsOutage(name, err)` gives the same judgement as a boolean. The signs are an open failure filed under `ErrDatabaseUnreachable`, `driver.ErrBadConn`, `io.EOF`, `io.ErrUnexpectedEOF`, a `net.Error`, and whatever the connection's provider classifies through `ConnectionFailureClassifier` (the `mysql` provider's invalid connection and its error 1053, a server shutting down, and the `pgsql` provider's SQLSTATE class 08 and 57P01–57P03). `context.Canceled` is never an outage, and `context.DeadlineExceeded` is one only when it ended a dial the host never answered or an open filed under `ErrDatabaseUnreachable`: a caller that left, or ran out of time over a statement, says nothing about the database. Any other failure, `nil` included, comes back as it was. A name the registry holds no
definition under, and a nil registry, are judged on the signs alone. Through the bound view the two methods are reached as `boundRegistry.Registry().MarkOutage(name, err)`.

```go
func (instance *ProductRepository) All(runtimeInstance containercontract.Runtime) (_ []*Product, resultErr error) {
    defer func() { resultErr = instance.registry.MarkOutage(ManagerCatalogueName, resultErr) }()

    /* ... */
}
```

In a message handler the same mark earns the message the [outage retry](../../../v4/.documentation/package/MESSAGEBUS.md#usage): it is requeued until the database answers, for up to an hour, without spending `RetryPolicy.MaxRetries`. It takes a transport that carries the retry state, the in-memory one or `integrations/amqp/v4` from `v4.1.0`; over another the failure counts against `MaxRetries`.

### Read/write splitting

```go
splitter := melodybunorm.NewReadWriteSplitter(registry, ManagerPrimaryName, melodybunorm.ReadWriteSplitterConfig{
    ReplicaNames: []string{"replica-1", "replica-2"},
})

/* always the primary */
writer, _ := splitter.Writer(runtimeInstance)

/* a replica, or the primary when none is configured */
reader, _ := splitter.Reader(runtimeInstance)
```

`Reader` round-robins the replicas and serves the primary in a replica's place while it is not open yet and when it is **unreachable** — an open failure its provider classified as transient and could not get past, answered by `ErrDatabaseUnreachable`: the outage where reading from the primary is the availability trade the splitter exists to make. Every other failure is refused instead of absorbed — a closed registry, a provider that answered neither a database nor an error, and every refusal the provider or the server gave by name (a parameter left empty, a password the server refused, a database that does not exist): each is a wiring error, permanent by nature, and folding it into the fallback routed every read to the primary forever with no signal. The `pgsql` and `mysql` providers file an outage under the class through `MarkDatabaseUnreachable`; a provider of your own that files nothing has every failure read as a refusal, the direction that surfaces a misconfiguration. When the
primary then fails too, the error carries the primary failure as its cause and names the replica failure beside it. `Writer` opens the primary under the caller's runtime. A replica not open yet is dialled in the background, one dial at a time, under a run over a scope of its own, so a `PostBuildHook` resolving through the scope outlives the reader's request, with a context that keeps the caller's values but neither its deadline nor its cancellation, bounded by its provider's own open budget and by the registry's close; the readers meanwhile are served by the primary, so neither an unopened nor a blackholed replica holds or fails a read, and the replica takes its reads once its pool is open. A refusal that dial meets is remembered for the retry interval, the replica's reads refused with it, the read that judges it again once the interval lapsed included, and the journal writing an error once; a panic of the provider during the dial is read as such a refusal, and a failure a closed scope
caused is remembered as nothing. An empty replica name, and a primary or replica name the registry holds no definition under, `ErrProviderDefinitionNotFound` in the chain, are refused at construction, naming the index or the field. `NewReadWriteSplitter` also panics on a nil registry and an empty primary name, and on a `ReplicaRetryInterval` or a `ProbeTimeout` outside its rule, naming the field. `MarkDatabaseUnreachable(openErr)` files the failure as a link under the provider's exception, which keeps its message and its context, and unwraps to the failure the provider saw: `errors.Is` answers `ErrDatabaseUnreachable`, `errors.As` still reaches the driver error, and a journal that renders the cause chain reads the class once, where the driver failure stood.

`ReadWriteSplitterConfig.PrimaryFallbackDisabled` turns the fall-back off, for a primary sized for writes only: a reader of a replica not open yet waits for its dial until the reader's own context ends, the dial going on, and the read of an unreachable replica is refused, `read/write splitter replica is unreachable and the primary fallback is disabled`, naming `ReadWriteSplitterConfig.PrimaryFallbackDisabled` under `field` with the replica failure, `ErrDatabaseUnreachable` in its chain, as its cause, and the primary is not opened. The replica is still remembered for the retry interval, so its reads fail inside it without dialling it again, and the journal's warning says the reads are refused.

An unreachable replica is remembered for `ReadWriteSplitterConfig.ReplicaRetryInterval`, five seconds when left out, at least 1ms, unlimited refused, since a replica never dialled again is a silent primary-only split: inside it the replica's share of the reads goes to the primary without dialling it again, so a dead replica no longer costs every read a connect timeout, and the first read after it starts a background dial of the replica, alone: that reader and the readers beside it keep the primary until the dial ends, however long it takes, and a failed probe is dated when its dial ends, so a blackholed replica is not dialled again by another reader every interval. A replica opened once and down afterwards is judged too, while its pool stays memoized: a background probe pings every open replica each `ReplicaRetryInterval`, until the registry is closed, and a query on a replica that fails on its connection — a bad connection, an end of stream, a network error, a deadline, or what the
provider reads as one through `ConnectionFailureClassifier`, the `mysql` provider's invalid connection and its error 1053, a server shutting down, and the `pgsql` provider's SQLSTATE class 08 and 57P01–57P03 — asks for a ping of it, one at a time per replica; a caller's cancel asks for none. A failed ping marks the replica unreachable and an answered one forgets it, so a slow query on a healthy replica moves nothing. Each ping goes over a connection of its own, dialled outside the replica's pool over the connector the pool was opened with through the provider's `ConnectionProber`, pinged and closed, so a pool whose every connection is held by hung reads hides neither a dead replica nor a healthy one; the dial and the ping are bounded by `ReadWriteSplitterConfig.ProbeTimeout`, one second when left out, at least 1ms, unlimited refused, so a blackholed replica is marked within it, a timeout or a refusal of that connection marking it. A refusal the provider files under
`ErrProbeInconclusive`, through `MarkProbeInconclusive(err)`, moves no mark either way: the `mysql` provider files error 1040 (`max_connections`) and 1203 (`max_user_connections`), the `pgsql` provider SQLSTATE 53300 (`too_many_connections`), the answer of a server at its connection cap, which is alive and whose pool keeps the connections it already holds; a replica marked before stays marked until a probe answers. Every replica's provider implements `ConnectionProber`, as the `mysql` and `pgsql` providers do; a provider of your own keeps its connector in a `ProbeConnectors`, `Remember` at its open and `Probe` from its `ProbeConnection`, and one that implements nothing is refused by `NewReadWriteSplitter` with `ErrReplicaProviderCannotProbe`, naming the replica. Once the interval of a marked replica whose pool is open lapses, the first reader keeps the primary and asks for a ping in the background; only the dial a lapsed interval started forgets a mark, a memoized pool answering
proving nothing. A query already handed a replica's pool is not rerouted when the replica dies under it. The query watch covers the replica's opens after the splitter is built: a replica already open is covered by the probe alone, since bun adds a query hook to a pool in use without a lock, and a warning names it. `ReadWriteSplitterConfig.HealthProbeDisabled` stops the probe, for replicas a proxy already judges, and `ReadWriteSplitterConfig.QueryFailureWatchDisabled` stops the watch. The watch sees the queries that go through bun: a query on the raw `*sql.DB` beneath it passes no hook. A replica already open when the splitter is built, or whose pool is shared with a migration connection already in use, is not watched, and under `HealthProbeDisabled` nothing judges it after its open; the warning says so. The probe runs per splitter and stops with the registry alone, a splitter having no stop of its own, so build one splitter per registry and primary. The move is journaled once each way
through the registry's logger, a warning naming the replica, the primary and the interval when reads move to the primary, and an info when the replica takes them back:

```go
splitter := melodybunorm.NewReadWriteSplitter(registry, ManagerPrimaryName, melodybunorm.ReadWriteSplitterConfig{
    ReplicaNames:         []string{"replica-1", "replica-2"},
    ReplicaRetryInterval: bound.Of(30 * time.Second),
})
```

## Transactions

`RunInTransaction(runtimeInstance, database, TransactionOptions{}, unitOfWork)` runs a unit of work in a transaction begun on `database` under the runtime's context, and hands the unit a runtime that carries it. A repository queries through `Executor(runtimeInstance, database)`, which answers the transaction the runtime carries for that database and the database itself outside a unit, so a repository called inside a unit rides the unit's connection instead of waiting on the pool for a second one: with every pooled connection held by a transaction waiting that way, an application deadlocks on itself.

```go
func (instance *InvoiceRepository) Save(runtimeInstance containercontract.Runtime, invoice *Invoice) error {
    _, insertErr := melodybunorm.Executor(runtimeInstance, instance.database).NewInsert().Model(invoice).Exec(runtimeInstance.Context())

    return insertErr
}

runErr := melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
    if saveErr := invoices.Save(transactionRuntime, invoice); nil != saveErr {
        return saveErr
    }

    return ledger.Record(transactionRuntime, invoice)
})
```

- The unit's nil commits, a typed nil read as one and answered as a plain nil; an error rolls back and is answered as the unit gave it, a failed rollback joined to it; a panic rolls back and is raised again with its own value.
- A call under a runtime that already carries a transaction of the same database joins it: no begin and no commit, the outermost unit decides, so an inner unit answering nil commits nothing on its own. There is no savepoint: an inner failure the outer unit swallows still commits the inner unit's writes.
- A transaction of another database is not joined: the call begins its own, and the first database's transaction stays reachable through `Executor` inside it. The two commit one after the other, not atomically.
- `TransactionOptions{Isolation, ReadOnly}` is handed to the driver; the zero value is the driver's default. A joined call asking another isolation, or read-only of a writable transaction, is refused naming the field; a transaction bound by hand through `audit.WithDatabase` states no options, so a call joining it is not judged on them and its binder decides.
- A database is recognised by its connection pool, the `*sql.DB` under the `*bun.DB`: a clone such as `database.WithNamedArg(...)`, a second `*bun.DB` over the same pool and a transaction bound by hand through `audit.WithDatabase(ctx, tx)` are all the same database, so they join the unit's transaction instead of waiting on the pool. `Executor` for a clone or a second `*bun.DB`, a hand-bound transaction's included, answers a handle whose queries that database builds and runs on the unit's transaction: its named arguments apply to every query, its query hooks fire for the builders and `ExecContext`, and raw `QueryContext` and `QueryRowContext` fire no query hook of either database, since bun runs them on the `*sql.Tx` itself. That handle refuses `BeginTx` and `RunInTx`, whose `bun.Tx` would be built by the database that began the transaction and drop the asking database's named arguments and hooks; a nested unit is `RunInTransaction` under the unit's runtime.
- The runtime a unit receives must not outlive the unit. Under a runtime kept past its unit, `RunInTransaction` refuses with `ErrUnitOfWorkEnded` and runs nothing, and `Executor` still answers the ended transaction, so every statement through it fails with `sql.ErrTxDone` instead of falling back to the database. A transaction bound by hand has no unit to mark it ended, so it must not outlive its own commit or rollback: under it `RunInTransaction` joins and every statement fails with `sql.ErrTxDone`.
- The audit package reads the same binding: inside a unit, `audit.Tracker` joins the unit's transaction of its own database and a `Recorder` writes its entries through it. A `Tracker` or a `BunStorage` over a clone or a second `*bun.DB` of the unit's pool writes through the handle `Executor` answers for it, so its own named arguments and hooks apply.

## Dialect providers

- MySQL provider: [`../mysql/v4/`](../mysql/v4/)
- PostgreSQL provider: [`../pgsql/v4/`](../pgsql/v4/)

Each dialect module implements [`bunorm.Provider`](./provider.go): it builds the driver connector, constructs a Bun database handle with the correct dialect, and performs an initial `PingContext`, failing fast on an error unless a `RetryConfig` retries a transient one with backoff. Both expose typed `PoolConfig`/`TimeoutConfig` and an optional post-build hook for driver options not surfaced by the typed configs.
