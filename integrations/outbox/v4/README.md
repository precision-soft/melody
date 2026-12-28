# Melody outbox integration (v4)

A transactional-outbox implementation for the [`messagebus`](https://github.com/precision-soft/melody) package over [Bun](https://bun.uptrace.dev/): business writes and the messages they produce commit in one database transaction, and a relay drains the outbox table to any `messagebus/contract.Transport` (for example the AMQP integration) with retry, exponential backoff and a dead-letter terminal state.

## Installation

```bash
go get github.com/precision-soft/melody/integrations/outbox/v4
```

```go
import outbox "github.com/precision-soft/melody/integrations/outbox/v4"
```

## Requirements

Claiming is atomic through `SELECT ... FOR UPDATE SKIP LOCKED`, so the backing database must support it: **PostgreSQL** or **MySQL 8+**. MariaDB is not supported, although `NewStore` cannot tell it from MySQL. On MySQL the table needs `id` as its primary key, as the store's own schema creates it. Two relay instances never publish the same row even without a distributed lock.

## The table

`Store.SchemaStatements()` answers the statements that create the store's table and its claim index for the store's dialect, each idempotent through `IF NOT EXISTS`: on MySQL one `CREATE TABLE` declaring the index `<table>_claim` on `(transport, status, id, available_at)` inside it, on PostgreSQL the `CREATE TABLE` and a `CREATE INDEX` (`ClaimIndexSuffix` names the suffix; a name past 63 characters is cut and ended by the table name's hash). `Store.EnsureSchema(runtimeInstance)` executes exactly those statements, for demos and tests, a nil runtime refused naming `outbox.Store.EnsureSchema`; on PostgreSQL, whose `IF NOT EXISTS` is not safe against a concurrent creation, it runs them in one transaction holding an advisory lock named after the table (`pg_advisory_xact_lock`), so replicas booting together on a database without the table all succeed; a table that exists keeps its columns and gains the index when it lacks it, on either dialect: through `CREATE INDEX IF NOT EXISTS` on
PostgreSQL, and on MySQL, which has no such clause, through `CREATE INDEX` when `information_schema.STATISTICS` of the current schema does not name it, so a second run is a no-op; a call that loses a concurrent creation of the index reads it back, from `pg_indexes`
or `information_schema.STATISTICS`, and accepts it. On PostgreSQL the index is built without `CONCURRENTLY`, so on an existing table it blocks writes, `Enqueue` included, while it builds; on a large table build it first with `CREATE INDEX CONCURRENTLY IF NOT EXISTS`, under the name `<table>_claim`, and `EnsureSchema` then finds it. An index of that name on other columns, the `(transport, status, available_at)` of an earlier build, is refused under `ErrClaimIndexStale`, naming the columns found, until it is dropped, as is an index PostgreSQL holds as invalid, which a `CREATE INDEX CONCURRENTLY` leaves when it fails and shows while it runs, so deploy once the build ended. Keep `id` the primary key of the table: on MySQL the claim names that index, and a table where `id` is only unique is refused. A production schema runs the same statements from a `bunorm/migrate` migration, so the DDL has one source:

```go
func upOutbox(ctx context.Context, database *bun.DB) error {
    statements, statementsErr := outbox.NewStore(database, Codec{}, outbox.StoreConfig{}).SchemaStatements()
    if nil != statementsErr {
        return statementsErr
    }

    for _, statement := range statements {
        if _, execErr := database.ExecContext(ctx, statement); nil != execErr {
            return execErr
        }
    }

    return nil
}
```

The table is `StoreConfig.TableName`, `DefaultTableName` (`melody_outbox`) when left out, a plain identifier of at most 64 characters (`^[A-Za-z_][A-Za-z0-9_]{0,63}$`), 63 on PostgreSQL, which cuts a longer identifier, refused at `NewStore` naming the field; `Store.TableName()` answers it. Every query binds that table, so two stores over one database write disjoint tables:

| Column              | Purpose                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
|---------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `id`                | Row id; also the stable message id consumers deduplicate on: `melody-outbox-<id>`, `melody-outbox-<table>-<id>` for a table other than `melody_outbox`, since two tables number their rows alike.                                                                                                                                                                                                                                                                                            |
| `type_name`         | Codec type name used to rebuild the Go message.                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `payload`           | Codec-encoded message body; `LONGBLOB` on MySQL, `BYTEA` on PostgreSQL.                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `status`            | `pending` → `inflight` → `sent` / `dead`.                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `attempts`          | Send failures — drives backoff and the `MaxAttempts` dead-letter.                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `delivery_attempts` | Every delivery the relay attempts — drives the `MaxDeliveryAttempts` crash-poison cap; a claim charges none, so a hand-back leaves it as it is.                                                                                                                                                                                                                                                                                                                                              |
| `available_at`      | When the row is next due (backoff scheduling + visibility timeout); the three times are `DATETIME(6)` on MySQL, as precise as PostgreSQL's `TIMESTAMPTZ`, and the store writes and compares every one in UTC, whatever the process's zone, since the driver reads a `DATETIME` back as UTC.                                                                                                                                                                                                  |
| `sent_at`           | When `MarkSent` resolved the row, NULL until then (`TIMESTAMPTZ` on PostgreSQL, `DATETIME(6)` on MySQL); `PruneSent` judges it; a table of the third major gains it by hand.                                                                                                                                                                                                                                                                                                                 |
| `headers`           | The JSON object of the enqueue's `EnqueueOptions.Headers`, NULL for none (`TEXT` on PostgreSQL, `LONGTEXT` on MySQL, whose `TEXT` holds 65,535 bytes, fewer than a raised `Headers.MaxBytes` encodes to once escaped); the relay publishes it as a `messagebus.HeadersStamp`, and a row whose stored headers do not decode is dead-lettered with `headers: ` before its error; a table of the third major gains it by hand.                                                                  |
| `transport`         | The destination `EnqueueOptions.Transport` named, NULL for none (`VARCHAR(64)`); a relay claims the rows of its `RelayConfig.TransportName` alone; a table of the third major gains it by hand.                                                                                                                                                                                                                                                                                              |
| `last_error`        | Last send/decode failure WITH its cause chain (capped to fit the narrowest default column), for operators.                                                                                                                                                                                                                                                                                                                                                                                   |
| `claim_token`       | Fencing token, rewritten on every claim. Every transition write (`RecordDeliveryAttempt`, `MarkSent`, `MarkDead`, the retry reschedule, the uncharged hand-back) is guarded on `claim_token = ?` as well as the in-flight status, so a stale run whose claim already lapsed and was re-claimed by another instance matches no row and cannot clobber the new owner. Guarding on status alone is not enough: a re-claim returns the row to the very in-flight state the stale run also holds. |

## Usage

### Encode/decode your messages

The application supplies the `MessageCodec` because only it knows its message types — a JSON codec over a small type registry is the typical implementation:

```go
type Codec struct{}

func (instance Codec) Encode(message any) (string, []byte, error) { /* switch on your types */ }

func (instance Codec) Decode(typeName string, payload []byte) (any, error) { /* inverse */ }
```

For a table owned by the application's migrations, the two columns of an older table:

```sql
-- MySQL
ALTER TABLE melody_outbox ADD COLUMN headers LONGTEXT NULL, ADD COLUMN transport VARCHAR(64) NULL;
-- PostgreSQL
ALTER TABLE melody_outbox ADD COLUMN IF NOT EXISTS headers TEXT NULL, ADD COLUMN IF NOT EXISTS transport VARCHAR(64) NULL;
```

With two relays, the claim index on `(transport, status, id, available_at)` keeps each claim on its own rows: a claim reads its candidates without a lock and locks them by id with `SKIP LOCKED`, and when another claim holds some of them it reads once more past them, so a second relay claims the rows behind the first's batch instead of answering none, while a third relay holding those too leaves it the rest for its next tick. The claim reads the index one status at a time in id order, so a backlog is claimed without walking the sent history; a table created before the statements carried it gains it at the next `EnsureSchema`, or by hand where `EnsureSchema` does not run.

### Enqueue inside your transaction

```go
store := outbox.NewStore(database, Codec{}, outbox.StoreConfig{})

transactionErr := bunorm.RunInTransaction(runtimeInstance, database, bunorm.TransactionOptions{}, func(unitRuntime containercontract.Runtime) error {
    executor := bunorm.Executor(unitRuntime, database)

    if _, insertErr := executor.NewInsert().Model(&order).Exec(unitRuntime.Context()); nil != insertErr {
        return insertErr
    }

    /* commits atomically with the business write — the point of the pattern */
    return store.Enqueue(unitRuntime, executor, OrderPlaced{OrderId: order.Id}, outbox.EnqueueOptions{
        Headers: map[string]string{"request-id": requestId},
    })
})
```

`Enqueue` takes the unit's runtime and inserts through `executor`, the transaction `bunorm.Executor` answers for it, under the runtime's context; a nil runtime, a typed-nil one and one carrying no context are refused before anything is written. [`EnqueueOptions`](./repository.go) declares beside the message:

- `Headers` travel with the message to the consumer as a `messagebus.HeadersStamp`, judged by `messagebus.ValidateHeaders` under `StoreConfig.Headers` (32 headers and 8 KiB by default, unlimited refused), a refusal caused by `messagebus.ErrHeadersRefused` and naming `StoreConfig.Headers.MaxCount` / `.MaxBytes`;
- `Transport` names the relay that publishes the row: the relay whose `RelayConfig.TransportName` equals it; left out, the relay that names none. A name is 1 to 64 characters of letters, digits, `.`, `_`, `:` and `-` beginning with a letter or a digit, refused naming `EnqueueOptions.Transport`. A row named for a transport no relay names is never published.

A v3 relay still running on the same table claims the rows of every transport name, publishes them through its own transport and drops their headers: stop every v3 relay before a producer enqueues with `Transport` or `Headers`.

### Wire the relay through the module

```go
app.RegisterModule(
    outbox.NewModule(outbox.ModuleConfig{
        Store: func(resolver containercontract.Resolver) (*outbox.Store, error) {
            database, resolveErr := container.FromResolver[*bun.DB](resolver.Runtime().Context(), resolver, serviceDatabase)
            if nil != resolveErr {
                return nil, resolveErr
            }

            return outbox.NewStore(database, Codec{}, outbox.StoreConfig{}), nil
        },
        Relay: func(resolver containercontract.Resolver) (*outbox.Relay, error) {
            store, resolveErr := container.FromResolver[*outbox.Store](resolver.Runtime().Context(), resolver, outbox.ServiceStore)
            if nil != resolveErr {
                return nil, resolveErr
            }

            return outbox.NewRelay(store, amqpTransport, Codec{}, outbox.RelayConfig{
                /* optional: Locker (e.g. the rueidis locker) as a single-drainer optimization; SKIP LOCKED already makes concurrent relays safe */
                /* optional overrides: BatchSize, MaxAttempts, Backoff, VisibilityTimeout, MaxDeliveryAttempts, LockName, LockTtl, LockerFailureOpen, ResolutionTimeout, UnavailableBackoff */
            }), nil
        },
    }),
)
```

`ModuleConfig.Store` and `ModuleConfig.Relay` are the providers the module registers under the canonical container names `service.outbox.store` / `service.outbox.relay`, run at first resolution, so a database not available before boot is opened when the store is first used; a test that wants a prebuilt relay registers `func(resolver) (*outbox.Relay, error) { return relay, nil }` (resolvable through `StoreMustFromResolver` / `RelayMustFromResolver`; code that holds a runtime, a handler enqueuing a message, reads the store with `StoreMustFromRuntime(runtimeInstance)`) and exposes the relay lifecycle command. A nil `Relay` registers no relay and no command, and a `RelayCommand` configuration with no `Relay` fails the boot naming the field, since no command would read it. `ModuleConfig.StoreBuiltAtBoot` builds the store inside `Boot`, under the boot runtime, so a factory that calls `EnsureSchema(resolver.Runtime())` ensures the schema before the first request and a failure follows
`ModuleConfig.StoreBootFailure`, `BootFailureWarns` when left out (the boot goes on with a warning and the first resolution tries again); a boot mode with no `Store`, and a failure mode on a store not built at boot, fail the boot naming the field. In the warning mode a cli process builds the store at its first use; `BootFailureFailsBoot` builds it in every process, a command included, and fails its boot when the database does not answer.

The relay sends through its transport and never closes it, and the registered `*Relay` has no `CloseWithContext` of its own — so the transport behind the relay is closed by nobody unless the composition root registers it with the container, through `messagebus.RegisterTransports` or as a service of its own, for the ordered teardown to close. The same rule the [`ModuleConfig`](./module.go) GoDoc gives for factories holds here: a transport (or database) opened privately and handed to the relay lives exactly as long as the process. The framework's `v4/.example` registers its outbox transport as `service.outbox.transport` for that reason.

### Send rows to several queues

A relay sends every row through the one transport it is given. The rows reach several queues in one of two ways:

- **Every row to every queue:** with the amqp transport, give the relay's transport and each consumer's transport the same `Exchange` with `ExchangeKind: amqp091.ExchangeFanout`, and each its own `Queue`. The relay's transport declares and binds its own queue too, so give it the queue of one of the consumers, under the same queue settings, since the broker refuses a queue declared twice with different ones: a queue nobody reads only grows. The broker keeps nothing for a queue that is not declared yet, so start each new consumer once before the relay sends rows meant for it.
- **Each message type to its own queue:** write a transport that picks another by the message's type. The relay calls `Send` alone.

```go
type routedTransport struct {
    messagebuscontract.Transport

    byType map[reflect.Type]messagebuscontract.Transport
}

func (instance *routedTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    if transport, routed := instance.byType[reflect.TypeOf(envelope.Message())]; true == routed {
        return transport.Send(runtimeInstance, envelope)
    }

    return instance.Transport.Send(runtimeInstance, envelope)
}
```

Return the error of the inner `Send` as it is: its outage mark decides whether the row is charged. The relay sees one transport, so a failed send ends the batch for every queue behind it, as [Delivery semantics](#delivery-semantics) says. Register each inner transport with the container, which closes them.

### Relay defaults

The repository, the transport and the codec are `NewRelay`'s arguments, a nil one refused naming the argument. Every [`RelayConfig`](./relay.go) tunable is optional; a field left out takes the default below, and a value outside its rule, a zero or an unlimited one included, panics at `NewRelay` naming the field:

| Field                 | Default                                  | Meaning                                                                                                                                                                                                                                                                                                |
|-----------------------|------------------------------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `BatchSize`           | `100`                                    | Rows claimed per `RunOnce`; at least 1 and at most 100000, refused above it because it flows into a slice pre-allocation. `Store.ClaimDueMessages` refuses a limit above the same ceiling and a non-positive one by name, since bun writes no `LIMIT` for it and the claim would take the whole table. |
| `MaxAttempts`         | `12`                                     | Send failures after which the row is dead-lettered; at least 1.                                                                                                                                                                                                                                        |
| `MaxDeliveryAttempts` | `2 × MaxAttempts` (`24`)                 | Claims after which the row is dead-lettered as crash-poison. Must exceed `MaxAttempts` — every retry re-claim counts toward it, so a value at or below it is refused naming both fields rather than dead-lettering a normally-retrying row; the derived default saturates at `math.MaxInt`.            |
| `Backoff.Initial`     | `15s`                                    | Delay before the first retry; at least 1ms, never above `Backoff.Max`, refused naming both.                                                                                                                                                                                                            |
| `Backoff.Max`         | `10m`                                    | Cap on the grown delay; at least 1ms.                                                                                                                                                                                                                                                                  |
| `Backoff.Factor`      | `2.0`                                    | Growth per prior attempt. A value below `1`, or NaN, is refused.                                                                                                                                                                                                                                       |
| `VisibilityTimeout`   | `5m`                                     | How long a claimed row stays hidden before it re-surfaces — the net that recovers rows whose claimer crashed. Must comfortably exceed the time to drain one batch; at least 1s, a lease like `LockTtl`.                                                                                                |
| `LockTtl`             | `30s`                                    | Lease TTL for the optional single-drainer `Locker`; at least 1s. The lease is refreshed at half of it. A refresh that fails is not retried: the claimed batch is drained under its claim tokens, to its end or to a failed send, then the failure is reported.                                         |
| `TransportName`       | empty                                    | The destination this relay drains: `ClaimDueMessages` is handed `ClaimOptions{Transport: TransportName}`, so a relay claims the rows enqueued for its name alone and the relay that names none only the rows that name none. One relay per name; a malformed name panics naming the field.             |
| `LockName`            | `<namespace>:outbox:relay[:<transport>]` | Lock name used with that `Locker`, verbatim when set; the default opens with the application namespace, read at each run from the runtime's configuration, `melody` without one, and ends with `:<TransportName>` for a named relay, so the relays of two names never wait on each other.              |
| `ResolutionTimeout`   | `5s`                                     | Bound on one resolution write — sent, rescheduled or dead — run on its own detached context so a signal between a send and its mark does not republish the row; at least 1ms.                                                                                                                          |
| `UnavailableBackoff`  | `15s`, `1m`, `2.0`                       | A `bound.Backoff`: the wait of a row whose send met an unreachable transport (a failure marked by `exception.MarkInfrastructureFailure`), no attempt charged; `Initial` first, grown by its own `Factor` per consecutive outage pass up to `Max`; both at least 1ms.                                   |
| `LockerFailureOpen`   | `false`                                  | A `Locker` that fails to create or acquire the lock ends the run (`false`) or lets it drain without the lease (`true`), journalled once per outage, when the error carries `exception.MarkInfrastructureFailure`; `true` with no `Locker` panics naming both fields.                                   |

`Locker` itself has no default — without one, `SKIP LOCKED` alone already makes concurrent relays safe.

### Run the relay

```bash
melody:outbox:relay [--interval 1s] [--idle-backoff 1s] [--limit 0]
```

The command drains batches until interrupted (SIGINT/SIGTERM stop the loop; a signal that lands mid-batch aborts the drain: a send it cuts hands its row back due at once with its attempts unchanged, and the rows the batch had not reached are handed back through `Repository.ReleaseClaims`, re-surfacing after `VisibilityTimeout` when the release fails): `--interval` is the poll cadence, `--idle-backoff` the sleep after an empty batch (the interval when absent), each a positive go duration (`RelayIntervalFlagName`, `RelayIdleBackoffFlagName` name them for a script), a value that is not one, an empty or a padded one, refused by the flag parse before the run, naming the flag, `--limit N` stops after `N` batches (for cron-style invocations), `0` the default running until interrupted and a negative value refused by the flag parse. Consecutive batch failures back off exponentially, by `RelayCommandConfig.ErrorBackoff`, a `bound.Backoff` whose `Initial` left out is the run's `--interval`
(capped at `Max`), doubled per consecutive failure and capped at `Max` (one minute when left
out, at least 1ms, unlimited refused), so a repository outage does not tight-loop; the module builds its command with `ModuleConfig.RelayCommand`, and `NewRelayCommand(config)` resolves `service.outbox.relay` from the run's scope at the first batch, keeping it for the run, a failed resolution backed off and retried like a failed batch and a nil yield an error. `NewLazyRepository`, built during boot over the container with no `service.outbox.store` registered, fails the boot, naming the line that called it. A cancellation exits clean, but a genuine batch failure that merely coincides with the parent context's deadline is returned — a supervisor sees the failed drain. `Relay.RunOnce` stays available for embedding the drain into a custom loop.

### Operations

```bash
melody:outbox:requeue-dead --id 41 --id 42 [--limit 1000] [--store service.outbox.store]
melody:outbox:requeue-dead --all [--limit 1000] [--store service.outbox.store]
melody:outbox:prune-sent --older-than 168h [--limit 1000] [--store service.outbox.store]
```

The module registers both commands beside a `Store` (`RequeueDeadCommandName`, `PruneSentCommandName`), configured by `ModuleConfig.RequeueDeadCommand` and `ModuleConfig.PruneSentCommand`, whose `Disabled` keeps the module from registering that command, and a `PruneSentCommand` set beyond `Disabled` without a `Store` is refused at registration naming the field; each resolves the store `--store` names, `service.outbox.store` when left out, at run time, so registering them opens no database and a second store over the same database is reached by its service id, and prints one line with its count. `requeue-dead` returns dead rows to pending through `Repository.RequeueDead`, their counters reset: the rows named by `--id` (repeatable, comma-separated admitted, each a positive integer), or every dead row under `--all`; a run naming neither, or both, is refused before the store is resolved, so a script whose list filtered down to nothing never requeues every dead row. Under `--all` it makes
ONE pass over every dead row in id order, `--limit` rows per batch (1000 when left out, `DefaultMaintenanceBatchSize`, at least 1 and at most 100000), each batch read past the last id of the one before and the pass bounded by the highest dead id at its start: a row that dies again during the pass is not visited twice, one that dies ahead of the cursor below that highest id is requeued with the others, and one above it is left for the next run; no total cap is set, the ceiling bounds the pass. With `--id`, `--limit` bounds how many ids may be named. `prune-sent` deletes the rows sent before now minus `--older-than`, read once from the runtime's clock: the flag has no default, since a destructive cut-off is never implied, and is at least `PruneSentCommandConfig.MinimumAge`, 1m when left out, `bound.Of(0)` turning the check off and a negative or unlimited value refused at construction. It prunes in the same single keyset pass, `--limit` rows per batch (1000 when left out, at least 1 and
at most 100000), bounded by the highest such id at its start. On either command a SIGINT or SIGTERM lets the batch in flight finish, within `StoreConfig.MaintenanceBatchTimeout`, and ends the pass before the next one; the line is printed behind `interrupted: ` with the total so far and the command fails. A pass whose last batch absorbed the signal, a batch shorter than `--limit` or one reaching the pass's highest id, left no matching row unvisited: it prints the plain line and exits 0. The flags are named by `RequeueDeadIdFlagName`, `RequeueDeadAllFlagName`, `RequeueDeadLimitFlagName`, `PruneSentOlderThanFlagName`, `PruneSentLimitFlagName` and `MaintenanceStoreFlagName`.

## The repository

[`Repository`](./repository.go) is the persistence the relay drives, implemented by `*Store` and by `NewLazyRepository`. Every door takes the runtime it runs under first and reads its context; a nil runtime, a typed nil and one carrying no context are refused with `the runtime is nil or carries no context`. Every door takes one options struct last, empty where the door asks nothing more today, so a later field is not a new method. The relay resolves rows through five doors:

- `ClaimDueMessages(runtimeInstance, ClaimOptions{Transport, Limit, Visibility}) ([]Pending, error)` claims up to `Limit` due rows of `Transport`, a `bound.Count`, `DefaultClaimLimit` (100) when left out, at least 1, at most 100000, unlimited refused, and hides them for `Visibility`, a `bound.Duration`, `DefaultClaimVisibility` (5m) when left out, at least 1ms, unlimited refused, each refusal naming its field before any query. The relay hands its resolved `BatchSize` and `VisibilityTimeout`, whose defaults are the same two constants.
- `RecordDeliveryAttempt(runtimeInstance, id, claimToken, RecordDeliveryAttemptOptions{}) (RecordDeliveryAttemptResult, error)`, whose `DeliveryAttempts` is the row's delivery count after the increment and `Claimed` false, with no count, when the row is no longer held under the token, and `MarkSent(runtimeInstance, id, claimToken, MarkSentOptions{})`.
- `Reschedule(runtimeInstance, id, claimToken, RescheduleOptions{Attempts, AvailableAt, LastError, Uncharged})` hands the row back to pending at `AvailableAt` with `Attempts` written as the row's failed sends; with `Uncharged` it hands the row back as never tried, its `attempts` unchanged and the claim's delivery attempt taken back, and a non-zero `Attempts` beside it is refused naming `RescheduleOptions.Attempts`.
- `MarkDead(runtimeInstance, id, claimToken, MarkDeadOptions{Attempts, LastError})`.

Beside them, three maintenance doors:

- `ReleaseClaims(runtimeInstance, ids, claimToken, ReleaseClaimsOptions{}) (released int, err error)` hands back the rows among `ids` still claimed under the token: pending again and available now, `attempts` and `delivery_attempts` unchanged; rows re-claimed under another token, sent or dead are untouched, empty `ids` release nothing, and an empty token or more ids than 100000 are refused before the store is touched. The relay calls it when a batch ends on a failure, with the rows after the one it stopped at only: the row whose write failed keeps its claim until `VisibilityTimeout`, so a row the transport published and whose `MarkSent` failed is not published again on the next pass, and a failure at the last row releases nothing. A failed hold write stops at the row it failed for, a cancelled hold at the first row it did not write. The release runs detached from the run's cancellation and bounded by `ResolutionTimeout`; a failed release writes one `outbox relay claim release failed`
  ERROR record and never
  replaces the batch's own error, the visibility timeout re-surfacing the rows.
- `RequeueDead(runtimeInstance, RequeueDeadOptions{Ids, Limit}) (requeued int, err error)` returns dead rows to pending, available now, `attempts` and `delivery_attempts` reset to 0 and `last_error` kept; a nil or empty `Ids` selects every dead row, so a caller that filtered its list down to nothing checks it before calling. Without `Ids` the store makes one keyset pass up to the highest dead id at its start, `Limit` rows per batch, 0 meaning `DefaultMaintenanceBatchSize` (1000), a negative one or one above 100000 refused, the runtime's context ending it between batches with the count so far, a pass whose last batch absorbed the cancellation answering complete; each batch, its select and its statements, one per 10,000 rows and each committed on its own, runs detached from the cancellation and bounded by `StoreConfig.MaintenanceBatchTimeout`, 30s when left out, at least 1ms, `bound.UnlimitedDuration()` leaving it to the database, which bounds the pass's first read of the highest id too, under the run's cancellation, a batch or that read
  outliving it ending the pass with "outbox maintenance batch exceeded its timeout" naming the
  bound and the count so far; with `Ids`, `Limit` (a `bound.Count`) bounds how many may be named, left out or `bound.Of(0)` meaning 100000, unlimited refused, more refused naming `RequeueDeadOptions.Ids` rather than cut. The selection and the update are separate statements, one pair of them per 10,000 ids, each committed on its own: a concurrent requeue can answer a count below the rows selected, never requeue a row twice, and a failure past the first 10,000 leaves those requeued, the count beside the error.
- `PruneSent(runtimeInstance, PruneSentOptions{SentBefore, Limit}) (pruned int, err error)` deletes rows sent (`sent_at`, written by `MarkSent`) before `SentBefore`, a sent row with no send time never pruned; a zero `SentBefore` is refused naming `PruneSentOptions.SentBefore` before the store is touched; one keyset pass as above, bounded by the highest such id at its start, `Limit` rows per batch, a `bound.Count`: left out or `bound.Of(0)` meaning `DefaultMaintenanceBatchSize`, at most 100000, unlimited and a negative value refused.

A claim answers each row as a [`Pending`](./message.go): the codec type name and payload that rebuild the message, `Attempts`, the failed sends that drive the backoff and the `MaxAttempts` dead-letter, and `DeliveryAttempts`, the row's stored delivery count at claim time, a snapshot: the relay advances it per row at delivery time (`RecordDeliveryAttempt`) and the value after that increment drives the `MaxDeliveryAttempts` cap. `ClaimToken` is the fencing token the claim stamped on the row, handed back to every transition write so a stale run cannot overwrite a row another instance has since claimed again; `MarkSent`, `Reschedule` and `MarkDead` answer `ErrClaimLost` when the fence matched no row, and the relay then leaves the row to the instance holding it: no failure of the run, no `dead-lettered` or `send failed` record, the batch going on. `Headers` is the stored JSON object of the enqueue's headers, empty for none, decoded into a `messagebus.HeadersStamp`; `Transport` is the
destination the row was enqueued for, empty for none; `Table` is the table the row was claimed from, empty or `DefaultTableName` for the default one, and carried into the message id.

## Delivery semantics

- **At-least-once**: a transport success followed by a crash before `MarkSent` redelivers the row. Every publish carries the deterministic `messagebus.MessageIdStamp` `melody-outbox-<id>`, `melody-outbox-<table>-<id>` for another table (the AMQP transport round-trips it as the message id) so consumers can deduplicate. During an outage the count of such duplicates has no bound: a confirmation the broker answers late, a channel lost with its connection before it, or a nack, is marked as an outage and republished on every outage pass whose probe fails too, so a consumer that does not deduplicate gets as many copies as the outage has passes. A nack does not mean no queue took the message: an exchange fanning it out to several queues, one of them full under `reject-publish`, is nacked while every other queue enqueues it, so those queues get one more copy per pass for as long as the full one stays full.
- **Retry**: a failed send the run's cancellation did not cut reschedules the row with exponential backoff (`Backoff.Initial` × `Backoff.Factor` per prior attempt, capped at `Backoff.Max`, overflow-safe) and dead-letters it at `MaxAttempts`, and, once that write succeeded, writes one `outbox message send failed` ERROR record naming the row, its type and the attempt it was charged, with the transport's cause; a contained send panic keeps its own `outbox delivery panicked` record instead.
- **An unreachable transport charges nothing**: a send the transport marks with `exception.MarkInfrastructureFailure` is taken for an outage. The amqp transport marks every publish failure but the broker's verdict on the message — an unroutable return, a channel the broker closed over a live connection (an oversize body, a missing exchange) — the caller's own cancellation and a closing transport; a nack is an outage, so a queue full under `reject-publish` holds its rows uncharged for as long as it is full, except that when the same transport still delivers another row, the probe below charges the nacked one. The relay then sends the next row of the batch once, as a probe: delivered, or refused on a verdict the transport answered about its own message, the failure was the message's after all and is charged an attempt, so a message a healthy broker refuses cannot be retried uncharged for ever, and the charged row holds the rows after the probe as any failed send does, the probe the one
  row sent ahead of it; marked too, or with no next row, the outage is counted once and the failed row, with a probe that was marked as well, goes back through
  `Repository.Reschedule` with `RescheduleOptions.Uncharged`: pending again after `UnavailableBackoff.Initial` (growing by `UnavailableBackoff.Factor` per consecutive outage pass up to `UnavailableBackoff.Max`), its `attempts` unchanged and the claim's delivery attempt taken back, so an outage of any length reaches neither `MaxAttempts` nor `MaxDeliveryAttempts`. The first hand-back of an outage whose write succeeds writes one `outbox message send failed` ERROR record carrying `transportUnavailable`, the later ones none; a delivered row, or a failure the broker answered, ends the outage, the delivered row writing `outbox relay transport answers again` at INFO.
- **A failed send ends the batch**: an unmarked failure is charged to the failed row alone, and the relay stops at the first failed send, marked or not, rather than try every claimed row against the same transport. The rows the batch had not reached go back to pending uncharged, available again when the failed row is tried again (or would have been, when the failure dead-lettered it), with a `last_error` naming the row that held them. The price is head-of-line blocking: once the broker is back, the held rows wait out the failed row's current backoff (at most `Backoff.Max`), and a message the broker refuses holds every row behind it for its own backoff each time it is due, until it reaches `MaxAttempts`. The stop has no door, by design: ordering is the contract within one relay's batch, each row delivered after the rows written before it, and a row sent past a failure would overtake it. That is the whole promise: the held rows never leave before the row that held them, the probe of a
  marked failure (above) the one row that can, but a row written
  after them is claimed by the next poll and can leave first, so across batches the order is the claim's, not the writes'. Across relay instances the order holds only under a `Locker`: two relays without one claim disjoint
  batches, so a later row can leave before an earlier one.
- **Poison**: an undecodable row dead-letters immediately; a row that keeps crashing or hanging the relay between claim and resolve dead-letters once the delivery attempts the relay records for it — one each time a claim's run reaches the row, a batch-mate it never reached charged nothing and a hand-back after an outage taking its claim's back — exceed `MaxDeliveryAttempts` (default 2 × `MaxAttempts`; the attempt after the cap is the one that buries it). A panic raised by the codec's `Decode` or the transport's `Send` is contained per row and charged as the failure the collaborator would have returned — a decode panic dead-letters the row, a send panic takes the retry path — with the panic in `last_error` under a `panic: ` prefix and an `outbox delivery panicked` record in the process log; after a decode panic the batch goes on, a send panic ends it like any failed send. A panic raised by the repository is not contained.
- **Crash recovery**: a claimed row re-surfaces after `VisibilityTimeout` if its claimer died.
- **Clocks**: the visibility window is computed and compared on the application hosts' wall clocks, not the database's, so inter-replica clock skew subtracts directly from `VisibilityTimeout` — a replica running ahead can re-claim early and duplicate a publish. Keep the fleet's clocks synced; the `MessageIdStamp` dedup covers the residual duplicates the at-least-once contract already admits.
- **Locker (optional)**: with a `lock/contract.Locker` only one instance drains at a time; the lease is refreshed mid-batch (twice per `LockTtl`). The lease is an optimisation, not what keeps two instances apart — the claim tokens are — so a lease lost mid-batch does not abort the drain: the claimed rows stay this run's, the batch is drained to its end or to a failed send, and the refresh failure is reported after it, for the command's loop to log and back off on. A failed `Acquire` is a different answer from a lease another instance holds: the lease store unreachable, the run returns the error before it claims a row, so with a `Locker` wired an outage of the lease store stops delivery. `RelayConfig.LockerFailureOpen` delivers through it instead: a failure to create or acquire the lock that the locker marked through `exception.MarkInfrastructureFailure`, as the rueidis locker marks a store that cannot answer, is journalled `outbox relay locker failed, draining without the lease` at
  WARNING once per outage, `outbox relay locker answers again` at INFO once when the locker answers again, and the run drains without the lease, the claim tokens fencing the rows as they do with no `Locker`. The trade is duplicate work, never a duplicate send beyond what at-least-once already admits: two relays draining at once claim disjoint batches, with no order held across them, and no row is sent twice within one claim. A lease the locker answered as held elsewhere still answers 0; fail-open is for a locker that cannot answer, never for one that said no: an unmarked error, a refusal of the lock name or the ttl, ends the run as without the field, and so does the run's own cancellation, journalled as nothing.
