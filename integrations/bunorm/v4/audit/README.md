# audit — per-field change audit trail for bun

Records who changed what, when, as a per-field before/after diff, for [bun](https://bun.uptrace.dev/) models. Go-native equivalent of a Doctrine unit-of-work audit listener.

## Change set

`ChangeSet(before, after)` diffs two struct values of one type by `bun` column name (an after of another type reads as absent; `Recorder.Record{Insert,Update,Delete}` refuses such a pair, naming both types), recording only changed fields (relations and `bun.BaseModel` are skipped; the exported fields of other embedded structs are flattened in, matching how bun promotes their columns, and one bun leaves out of the row, because a field nearer the root or another embedded field holds its column, is left out too; a struct embedded under a prefix, `embed:address_`, is one field, recorded whole). Sensitive fields are recorded as changed but masked to `<redacted>`:

- tag a field `audit:"redact"`, or
- type it as any encrypted column type — `encrypt.EncryptedString`, `encrypt.EncryptedDeterministicString`, or the compartment-bound `encrypt.EncryptedStringFor[R]` / `EncryptedDeterministicStringFor[R]` forms — all recognised through the `encrypt.EncryptedColumn` marker interface (auto-redacted).

A tag or an encrypted column anywhere inside a column's value masks the value whole. An unexported field counts where the trail could show it: in an embedded struct, which promotes its fields, and anywhere inside a type with a `MarshalJSON`, a `MarshalText` or a `MarshalJSONTo` of its own, an `Option[T]` over a struct that holds a tagged field for one. What such a type keeps in an unexported `any` is not seen: tag the column.

The masking of the encrypted column types has one door, per registry: `RegistryConfig.EncryptedColumnsUnmasked` records a field typed as an encrypted column, behind a pointer or not, with its plaintext for every entity of the registry, for a trail that must show what a value was and is itself kept where the column's plaintext may be. The zero value masks, since the trail otherwise holds in clear what the column stores sealed. A field tagged `audit:"redact"`, and every field of an embed so tagged, stays masked under the door, and so does a field whose value holds an encrypted column inside it — a struct, a slice, a map or an `any` — which is masked whole: the column type renders only the placeholder through its own JSON, so the field is never half shown. The door is per registry rather than per entity, so the trail that holds the card numbers is not the one entity it was set on and forgotten; a registry per trail separates the entities that must stay masked.

The `changes` column the schema helper creates is `text` on PostgreSQL and `LONGTEXT` on MySQL, whose `TEXT` caps at 65,535 bytes, since a change set stores the old and the new value of every changed field and a strict server refuses a longer entry, rolling the tracked write back with it. A MySQL audit table created before, or declared by hand with `TEXT`, keeps that cap: widen it with `ALTER TABLE melody_audit MODIFY changes LONGTEXT`, `EnsureSchema` leaving an existing table as it is. The transaction table's `extras` column, the JSON of `TransactionOptions.Extras`, is `LONGTEXT` on MySQL for the same reason: widen an older one with `ALTER TABLE melody_audit_transaction MODIFY extras LONGTEXT`.

Additional fields can be dropped globally or per entity via the `Registry` (see below). Ignored fields are matched by **bun column name** (the first tag segment, or the Go field name where no tag names one: an untagged field, an empty first segment, or a tag starting with an option such as `bun:"type:jsonb"` or `bun:"default:0"`, which bun reads as no column name) — the same name the change-set records. A field recorded under its Go name is also ignored by the column bun reads it into: its `column:` option (`bun:"column:login_at"` → `login_at`), else the column bun derives from the Go name (`LastLogin` → `last_login`); a tagged column, `bun:"state"`, goes by that column alone, and an `embed:` field by its recorded name alone.

## Recording

### Automatic capture (recommended)

`Tracker` runs the bun write and records the matching entry in one call. Its doors, the recorder's, the storages' and `BeginTransaction` take the runtime of the operation: the transaction an entry rides, the actor and the audit transaction id travel on the runtime's context, so code inside a unit of `bunorm.RunInTransaction` hands the unit's runtime, and code holding a bare bun transaction re-bases its runtime over it, `runtime.WithContext(runtimeInstance, audit.WithDatabase(ctx, tx))`. `WithActor`, `ActorFromContext` and `WithDatabase` stay context helpers: they only put a value on, or read one off, the context the runtime is then re-based over. The tracker's `Insert`, `Update` and `Delete` take an `audit.TrackOptions` last and the recorder's `RecordInsert`, `RecordUpdate` and `RecordDelete` an `audit.RecordOptions`, both empty today. An **update** loads the current row by primary key first (`SELECT ... FOR UPDATE`), so the recorded before-image is the row as the database held it,
never the model the caller happened to pass:

```go
recorder := audit.NewRecorder(audit.NewBunStorage(appDb), audit.RecorderConfig{})
tracker := audit.NewTracker(appDb, recorder)

actorRuntime := runtime.WithContext(runtimeInstance, audit.WithActor(runtimeInstance.Context(), "user-42"))
tracker.Update(actorRuntime, "user", "42", &user, audit.TrackOptions{})          /* SELECT old, UPDATE, record diff — all in one transaction */
tracker.Delete(actorRuntime, "user", "42", &User{Id: 42}, audit.TrackOptions{})  /* DELETE, record the identifier — no before-image unless the entity opted in */
```

The entry rides the write's transaction only when the storage writes over the tracker's connection pool, the same `*bun.DB` or another over its `*sql.DB`; a `BunStorage` over another database writes the entry on its own database before the write commits, so a refused entry still rolls the write back, but an entry stays when the write's commit then fails.

A **delete** does not load a before-image by default: it records the identifier, the actor and the time, and the trail asserts nothing about the deleted row's column values (see [Deletes](#deletes) for why, and for the per-entity `CaptureDeleteBeforeImage` opt-in that does load and lock the row). Two consequences follow from that default:

- an audited delete costs no extra `SELECT` round trip, and deleting a row that is already absent is a silent no-op — nothing is deleted and nothing is audited (unlike `Update`, which errors when the row it must read is gone).
- deleted contents are **not** recoverable from the trail. A compliance trail that must retain them has to opt the entity in — see [Deletes](#deletes).

Pass `""` as the id to let the `Tracker` derive it from the model's bun primary key after the write — the common case for an autoincrement key, unknown until the INSERT populates the model. A caller-supplied id still wins, and a composite key is joined with `:`. `Tracker.Insert` handed a pointer to a slice records one entry per row, each under its own primary key, and refuses a caller-supplied id beside it before writing, since one id cannot name several rows. On MySQL a slice whose autoincrement keys are not all set is inserted row by row, under a savepoint, because one statement does not answer the identifiers it generated.

> bun exposes no unit-of-work changeset, and a global query hook cannot recover old values for an
> arbitrary `UPDATE`, so automatic capture is driven through these helpers (writes go through the model
> with a primary key). Each `Tracker` operation runs the data write and the audit-entry insert in a single
> transaction (`RunInTx`): if the audit row fails to persist, the data change is rolled back, so a mutation
> is never committed without its audit record. The lower-level `Recorder.Record{Insert,Update,Delete}` API
> is available when you already hold before/after yourself; hand it a runtime re-based over `audit.WithDatabase(ctx, tx)`
> to have those calls write the audit entry through your own unit-of-work transaction, keeping it atomic
> with the data change. The two doors are **alternatives**: a `Tracker` refuses a runtime whose context carries a
> caller-made `WithDatabase` binding anywhere in it, a unit of another database on top of it
> included, because running its own transaction inside yours does not compose — it deadlocks the pool —
> and the refusal names the `Recorder` path to take instead.
> Inside a unit of `bunorm.RunInTransaction` neither binding is needed: a `Tracker` over the unit's
> database, recognised by its connection pool, joins the unit's transaction, the unit deciding the commit,
> and a `Recorder` writes through it. A `Tracker` joined to a unit commits or rolls back with that unit:
> its own failure does not undo the unit unless the unit returns it, so a unit that swallows the
> `Tracker`'s error commits the data change without its audit entry. A `BunStorage` whose runtime's context carries
> both a unit over its own database and a `WithDatabase` binding of another one writes through the unit,
> whichever of the two is nested inside the other; the caller-made binding is ridden only when no unit
> over the storage's own database is carried.

### Actor

The actor is read from the runtime's context: `runtime.WithContext(runtimeInstance, audit.WithActor(runtimeInstance.Context(), "user-42"))`.

## Storage backends

The recorder writes through a pluggable `Storage`:

```go
recorder := audit.NewRecorder(audit.NewBunStorage(auditDb), audit.RecorderConfig{
    Registry: registry, /* nil for a registry over audit.DefaultTable */
    Logger:   logger,   /* dead-letter: entries that fail to store are logged, not dropped */
})
```

Left out, `Logger` is the emergency logger, standard error, shared with an `AsyncStorage` left without one, so an entry both would dead-letter is journaled once; a typed nil is refused naming `RecorderConfig.Logger`. The failed save's error is answered to the caller either way. A `Recorder` that reads an `ErrAsyncStorageQueueFull` or `ErrAsyncStorageClosed` journals the entry itself unless the storage journaled it through the recorder's own logger, so a lost entry reaches one journal in every assembly; a logger whose dynamic type cannot be compared is read as two journals, the entry journaled by both rather than by neither.

`Storage.Save(runtimeInstance, table, entries []Entry, SaveOptions{})` takes the entries as a slice; a nil or empty slice is a no-op on every storage of this package, and a storage of your own answers the same. Every storage of the package refuses a nil runtime, a typed-nil one and one carrying no context with `the runtime is nil or carries no context`; `SaveOptions` is empty today.

- `NewBunStorage(db)` — rows in an audit table (default).
- `NewFileStorage(path, FileStorageConfig{})` — JSON-lines append, the file created at `FileStorageConfig.FileMode`, `DefaultFileStorageFileMode` (`0640`) when left out, a mode with a bit outside `0777` or without the owner's read and write refused with a panic naming the field (fsynced per batch); a runtime whose context is already cancelled is refused before the file is opened. A line is `{"table":…,"entry":{"id","transactionId","entity","entityId","operation","changes","actor","createdAt"}}`, every key in camelCase, `changes` the JSON array the entry holds, or a JSON string when the entry's `Changes` is not a JSON array. The `id` key is optional: a line carries none for an entry no storage numbered, the only kind the file storage writes. An open or a write already parked in the kernel is not interrupted by a cancellation.
- `NewAsyncStorage(delegate, serviceContainer, AsyncStorageConfig{BufferSize, Logger, BatchSize})` — wraps any of the above to persist on a background worker so an audited write never waits for the delegate. The container is required, a nil one panics naming the argument: the worker hands the delegate a run runtime of its own, `runtime.NewRun` over a fresh scope of that container closed after the flush, under the worker's context, never the runtime that queued the entry, whose request may be over by then. `BufferSize` is 1024 when left out, at least 1, unlimited refused, `Logger` the dead-letter logger, `BatchSize` the most entries of one table the worker hands the delegate in one `Save`, taken from what the queue already holds so a lone entry is never held back, 100 when left out, at least 1, unlimited refused, a refused batch dead-lettering every entry it carried, and a field outside its rule or a typed-nil logger panics naming the field. An entry the queue cannot take — the buffer
  is full, or the storage is closed — is dead-lettered and reported to the caller as `ErrAsyncStorageQueueFull` or `ErrAsyncStorageClosed`, the refusal naming each entry it dropped under `refused` — its position in the call beside its identity, since two entries of one call can carry the same one — so a caller retries those alone; a save the worker could not complete is dead-lettered on the worker. Dead-letters go to the emergency logger when the config names none, so a lost entry is journaled in every assembly; the `Dropped()`/`Failed()` counters keep the tally. A `Save` calls the dead-letter logger after it has released the storage, so a logger that closes the storage from its own failure handling does not wait on the call that journals through it. A save whose runtime's context carries a database binding — a `Tracker`'s unit of work, or a `WithDatabase` caller — goes through the delegate **synchronously**, under the caller's runtime, where the delegate can ride that transaction, a
  `BunStorage` over the transaction's own database or under a caller's binding, so the atomicity promise above survives the async wrapper; a delegate that cannot ride it, a `FileStorage` or a `BunStorage` over another database, gains nothing from an inline write, and its entries are queued like an unbound save. The question is `TransactionRider`, which `BunStorage` answers; a `Storage` the application wraps around a `BunStorage` forwards it to the storage it wraps, or its entries are queued. `CloseWithContext` splits a deadline its caller declares into two stretches: it drains the queue during the first, then cancels the worker's context: a delegate that reads it aborts the wedged save and the remainder is dead-lettered; one that does not read it but finishes inside the second stretch has stored what it held, and the close counts the dead-lettered and the stored apart instead of calling them all dead-lettered; one still parked after the second stretch — a write parked in a syscall, a
  custom `Storage` that ignores its context — is abandoned, with `CloseWithContext` reporting how many entries stayed behind it. With no deadline the close drains the queue and joins the worker however long it takes, the application's `MELODY_TEARDOWN_TIMEOUT` being the bound a teardown hands it. A cancellation of the caller's context landing during either stretch ends it, the way a spent deadline does, and the answer carries the context's error as its cause, so `errors.Is(closeErr, context.Canceled)` holds; the entries still outstanding stay unconfirmed. A deadline already passed when the close begins cancels the worker at once, and the answer counts what was outstanding. The close never closes the delegate, which its owner closes; a close with nothing outstanding answers nil at once, and a second close while the first drains waits for its answer.
- `NewAsyncStorageFromRuntime(delegate, resolver.Runtime(), AsyncStorageConfig{...})` — the same storage for a provider, which holds no container: each flush runs under a run over a scope of its own, opened from one the constructor opens of that runtime, so a storage registered in the scope still stores what is queued when the scope closes. A nil runtime, or one that opens no child run, panics naming `parentRuntime`; the boot runtime opens none, so neither the storage nor a service that resolves it, a recorder say, is registered with `BuiltAtBoot`.
  Register it in the container, with `Register`: one worker and one queue then serve the whole application, where a storage registered in the scope starts its own for every request that resolves it, and the close of that scope waits for its queue to drain.
- any custom `Storage` implementation.

A recorder built by hand over an `AsyncStorage` sets `RecorderConfig.OwnsStorage`, so its `CloseWithContext` closes the storage — the drain goroutine ends nowhere else. Left out, the recorder does **not** own the storage: on the container path both are registered services and the container closes each one itself. A nil close context means no deadline, for the storage and the recorder alike, and a later `CloseWithContext` of the storage waits for the first one's answer and answers it too, or, when its own context ends first, an error carrying that context's cause, never `nil` while entries are still draining. `WithActor` refuses a nil parent context naming it, and `ActorFromContext` answers no actor for a nil context. `Registry.EnsureSchema` refuses a nil database with `audit schema database is nil`.

> Table names registered via `NewRegistry`'s `RegistryConfig.DefaultTable` or `Registry.Register` must be plain SQL identifiers
> (`^[A-Za-z_][A-Za-z0-9_]*$`) — they flow unquoted through `ModelTableExpr` into DDL/DML, so an invalid
> name panics at registration.

### Failed saves and transaction outcomes

A dead-letter records an audit entry that was attempted, not one that was committed. Its change-set masks every encrypted column whatever `RegistryConfig.EncryptedColumnsUnmasked` says: the door unmasks the trail, which is kept where the column's plaintext may be, never the journal. On a `Tracker` path the save error is returned into the transaction and rolls the data change back, so the dead-letter can describe a change that never committed; confirm the transaction's outcome before replaying one.

`Storage.Save` promises no atomic batch. An unbound `AsyncStorage.Save` attempts every entry and can queue some while refusing the rest; the refusal names the refused entries under `refused`, so retry those alone, never the whole batch, which would store the queued ones twice. `FileStorage.Save` can fail after it appended the entries before the failing one, so a failed batch is not retried whole there either. A write that was cut, on a full disk or by a crash, leaves one line no parser reads; the next `Save` starts a line of its own, so whoever reads the file passes over a line that is empty or does not parse. An unbound async save confirms the entry was queued, not that it was stored; for a transactional outcome save under a database-bound runtime.

## Per-entity tables, ignored fields & transaction grouping

`Registry` routes entities to dedicated tables and configures ignored fields:

```go
registry := audit.NewRegistry(audit.RegistryConfig{
    DefaultTable:        "melody_audit",
    GlobalIgnoredFields: []string{"updated_at"},
}).
    Register("user", audit.EntityOptions{Table: "user_audit", IgnoredFields: []string{"last_login"}})

registry.EnsureSchema(runtimeInstance, auditDb) /* creates the audit and transaction tables if absent and indexes each audit table; call it at boot, from the service the trail's writer resolves */
```

`EnsureSchema` indexes every audit table by the row a trail audits, `(entity, entity_id)`, and by the transaction that wrote it, `transaction_id`, on a table it creates and on one that already exists. An index is named after its table, `<table>_entity_idx` and `<table>_transaction_idx`, a name past 63 characters cut and told apart by a hash; `audit.IndexNames(table)` answers both. An index already present under its name is trusted, whatever it covers. On PostgreSQL every statement of the call runs in one transaction behind an advisory lock, so replicas booting together build each table and index once; on MySQL an index another replica built in between is read as done. A build on a large existing trail holds the table while it runs, a SHARE lock on PostgreSQL: set `RegistryConfig.IndexesUnmanaged` and build the indexes in a migration, `CREATE INDEX CONCURRENTLY IF NOT EXISTS` on PostgreSQL, or under a role `EnsureSchema` does not hold.

A trail listed or purged by date asks for `RegistryConfig.TimeIndexed`, off by default: every audit table is indexed on `(created_at, id)`, read in either direction, and the transaction table on `created_at`, under the names `audit.TimeIndexName(table)` answers. Turning it on builds the indexes at the next `EnsureSchema`, which holds each table while it runs, so on a large trail build them first in a migration under those names. It is refused beside `IndexesUnmanaged`.

`EnsureSchema` is a schema door: call it once at
boot under the boot runtime, a failure failing the boot, or from a command under its run; an absent runtime is refused before any statement.

Group one unit of work's entries under a shared transaction row; `TransactionOptions.Actor` is who the row is recorded for and `Extras` are encoded as JSON into it, an empty actor and no extras when left out. `audit.BeginTransaction` writes to `melody_audit_transaction`; `registry.BeginTransaction` writes to the registry's `RegistryConfig.TransactionTable`, `melody_audit_transaction` when left out and refused when it is not a plain SQL identifier, a `DefaultTable` or an `EntityOptions.Table` equal to it, letter case aside, refused naming the field, named unquoted as the audit tables are, so PostgreSQL folds a mixed-case name to lower case for both, the table `EnsureSchema` creates:

```go
transaction, _ := audit.BeginTransaction(runtimeInstance, auditDb, audit.TransactionOptions{Actor: "user-42", Extras: map[string]any{"request": reqId}})
/* every entry recorded under transaction.Runtime now carries transaction_id = transaction.TransactionId */
```

`BeginTransaction` answers a `TransactionResult`: `Runtime` is the caller's runtime re-based through `runtime.WithContext` over a context carrying the id, the same scope and kind, and `TransactionId` the id of the transaction row it wrote; on a refusal `Runtime` is the caller's runtime untouched and `TransactionId` is 0.

### Deletes

A delete records the identifier, the actor and the time — not the fields of the model you passed. The caller usually holds only the primary key, so those fields are zero values the delete never read, and recording them would assert them as the deleted row's contents for a row that is gone.

When an entity's deleted contents must be recoverable from the trail, opt in for that entity:

```go
registry.Register("user", audit.EntityOptions{CaptureDeleteBeforeImage: true})
```

The delete then loads and locks the row before removing it, so the trail carries its real values. That costs one select and a row lock on every delete of that entity, and deleting a row that is already absent becomes an error. A delete that matched no row is never recorded.
