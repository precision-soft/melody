package repository

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "sync"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/precision-soft/melody/v4/.example/migration"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    bun "github.com/uptrace/bun"
)

/* affectedAtLeastOneRow answers whether a statement changed anything. A driver that does not report the count is read as "nothing was changed": the caller tells a write that landed from one that found no row, and a change nobody can confirm is not claimed. */
func affectedAtLeastOneRow(result sql.Result) bool {
    if nil == result {
        return false
    }

    affected, affectedErr := result.RowsAffected()
    if nil != affectedErr {
        return false
    }

    return 0 < affected
}

/* seedIfEmptyRows fills an empty table the catalogue's migration set has already created, from the rows the caller builds, in one unit of work that joins a transaction the runtime carries: the sequence raise, the count and the insert ride its connection. The table is read through the row type itself, so a caller cannot count one table and insert into another, and the insert ignores duplicate keys because several applications may reach an empty table at once. */
func seedIfEmptyRows[Row any](runtimeInstance melodycontainercontract.Runtime, database *bun.DB, prefix string, identifierList []string, buildRows func() []*Row) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.seedIfEmptyRows"); nil != refuseErr {
        return refuseErr
    }

    return melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        executor := melodybunorm.Executor(transactionRuntime, database)

        if raiseErr := raiseSequenceOverSeeds(ctx, executor, prefix, identifierList); nil != raiseErr {
            return raiseErr
        }

        count, countErr := executor.
            NewSelect().
            Model((*Row)(nil)).
            Count(ctx)
        if nil != countErr {
            return countErr
        }

        if 0 < count {
            return nil
        }

        rowList := buildRows()

        _, insertErr := executor.
            NewInsert().
            Model(&rowList).
            Ignore().
            Exec(ctx)

        return insertErr
    })
}

/* several processes may reach an empty table at once: the one whose insert the primary key refuses lost to another seed, so a unit it began rolls back whole and reads the count again, while under a unit it joined the refusal is answered and the caller's unit decides */
func seedIfEmptyAudited[Row any](runtimeInstance melodycontainercontract.Runtime, database *bun.DB, recorder *melodyaudit.Recorder, auditEntity string, prefix string, identifierList []string, buildRows func() []*Row, idOf func(row *Row) string) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.seedIfEmptyAudited"); nil != refuseErr {
        return refuseErr
    }

    joinsAUnit := bun.IDB(database) != melodybunorm.Executor(runtimeInstance, database)

    for attempt := 0; ; attempt++ {
        seedErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
            ctx := transactionRuntime.Context()
            executor := melodybunorm.Executor(transactionRuntime, database)

            if raiseErr := raiseSequenceOverSeeds(ctx, executor, prefix, identifierList); nil != raiseErr {
                return raiseErr
            }

            count, countErr := executor.
                NewSelect().
                Model((*Row)(nil)).
                Count(ctx)
            if nil != countErr {
                return countErr
            }

            if 0 < count {
                return nil
            }

            for _, row := range buildRows() {
                if _, insertErr := executor.NewInsert().Model(row).Exec(ctx); nil != insertErr {
                    return insertErr
                }

                if recordErr := recorder.RecordInsert(transactionRuntime, auditEntity, idOf(row), row, melodyaudit.RecordOptions{}); nil != recordErr {
                    return recordErr
                }
            }

            return nil
        })

        if false == joinsAUnit && 0 == attempt && true == errors.Is(asIdAlreadyExists(seedErr), ErrIdAlreadyExists) {
            continue
        }

        return seedErr
    }
}

/* ErrIdAlreadyExists is the refusal a create answers for a supplied identifier another row holds, whether the read before the insert or the primary key caught it, so the http doors answer 409 rather than 500. */
var ErrIdAlreadyExists = errors.New("id already exists")

/* asIdAlreadyExists maps the primary key's refusal of a supplied identifier onto ErrIdAlreadyExists: the read before the insert cannot stop a concurrent create of the same identifier, and the key is what holds it. The refusal is read from its key clause down the whole chain of causes; any other failure is answered untouched. */
func asIdAlreadyExists(insertErr error) error {
    if nil == insertErr {
        return nil
    }

    if false == errorChainNamesKey(insertErr, "PRIMARY") {
        return insertErr
    }

    return ErrIdAlreadyExists
}

/* ErrIdentifierMintNeedsASecondConnection refuses a create inside a unit of work on a pool capped at one connection when it would mint an identifier or raise the sequence: those statements run on a pool connection beside the one the unit holds. */
var ErrIdentifierMintNeedsASecondConnection = errors.New("the identifier mint inside a unit of work needs a second pool connection, and the pool holds one")

/* identifierMintLockWait bounds how long a create waits, on the server, for another create of the same table to finish minting and inserting */
const identifierMintLockWait = 10 * time.Second

/* identifierMintLockReleaseTimeout bounds the release, issued on a fresh context so a request that ended cannot leave the lock held on a pooled connection */
const identifierMintLockReleaseTimeout = 5 * time.Second

/* identifierSequence is what a table's creates keep in the identifier sequence: the prefix its minted identifiers carry, and the identifier a create ended with. */
type identifierSequence struct {
    prefix     string
    identifier func() string
}

/* insertWithMintedIdentifier mints and inserts under the table's MySQL advisory lock, taken by one create of this process at a time, so two creates never read the same highest identifier: unserialized, every create read the list before any committed, minted the same one, and the primary key refused all but one. GET_LOCK waits on the server and belongs to the session that took it, so the lock, the floor read and the sequence raise run on one connection pinned for the call and released after it; outside a unit of work the identifier list and the insert ride that connection too, so a mint needs one connection there, and inside a unit they run on the unit's, so a mint needs one beside it. A release that cannot be issued ends the session, which releases the lock. A caller-supplied identifier is inserted without the lock, its sequence raise on the pool.

   The mint is handed the floor the sequence keeps, the highest identifier ever stored under the prefix, and every identifier raises it before it is stored, the seeded ones included: the highest identifier present is not enough, since deleting the newest entity would hand its identifier, and the history and references that still name it, to the next one. */
func insertWithMintedIdentifier(runtimeInstance melodycontainercontract.Runtime, database *bun.DB, lockName string, sequence identifierSequence, mintsIdentifier bool, mint func(executor bun.IDB, floor string) error, insert func(executor bun.IDB) error) error {
    ctx := runtimeInstance.Context()
    executor := melodybunorm.Executor(runtimeInstance, database)
    joinsAUnit := bun.IDB(database) != executor

    usesThePool := true == mintsIdentifier || 0 != highestIdSuffix([]string{sequence.identifier()}, sequence.prefix)
    if true == usesThePool && true == joinsAUnit && 1 == database.DB.Stats().MaxOpenConnections {
        return fmt.Errorf("%w: %s", ErrIdentifierMintNeedsASecondConnection, lockName)
    }

    /* raised before the insert and committed alone, so a failed insert costs one number and never an error over a stored row */
    if false == mintsIdentifier {
        if recordErr := recordStoredIdentifier(ctx, database, sequence.prefix, sequence.identifier()); nil != recordErr {
            return recordErr
        }

        return asIdAlreadyExists(insert(executor))
    }

    /* waiting in GET_LOCK holds a pooled connection, so the creates queue here without one */
    gate := identifierMintGate(lockName)
    select {
    case gate <- struct{}{}:
    case <-ctx.Done():
        return ctx.Err()
    }
    defer func() {
        <-gate
    }()

    connection, connectionErr := database.Conn(ctx)
    if nil != connectionErr {
        return connectionErr
    }

    var acquired sql.NullInt64
    lockErr := connection.QueryRowContext(ctx, "SELECT GET_LOCK(?, ?)", lockName, int64(identifierMintLockWait/time.Second)).Scan(&acquired)
    if nil != lockErr {
        /* GET_LOCK may have taken the lock on the server before the answer was lost */
        releaseIdentifierMintLock(connection.Conn, lockName)

        return lockErr
    }

    if false == acquired.Valid || 1 != acquired.Int64 {
        _ = connection.Close()

        return fmt.Errorf("the identifier mint lock %s was not taken within %s", lockName, identifierMintLockWait)
    }

    defer releaseIdentifierMintLock(connection.Conn, lockName)

    if false == joinsAUnit {
        executor = connection
    }

    /* a supplied identifier is inserted without the lock, so it can take the one the mint chose between the read and the insert; the mint is made again past the floor that create raised */
    for attempt := 0; attempt < identifierMintAttempts; attempt++ {
        floor, floorErr := mintFloor(ctx, connection, sequence.prefix)
        if nil != floorErr {
            return floorErr
        }

        if mintErr := mint(executor, floor); nil != mintErr {
            return mintErr
        }

        if recordErr := recordStoredIdentifier(ctx, connection, sequence.prefix, sequence.identifier()); nil != recordErr {
            return recordErr
        }

        insertErr := insert(executor)
        if false == errors.Is(asIdAlreadyExists(insertErr), ErrIdAlreadyExists) {
            return insertErr
        }
    }

    return fmt.Errorf("the identifier mint under %s lost to a supplied identifier %d times", lockName, identifierMintAttempts)
}

/* identifierListOf answers every identifier the row type's table holds, read through the executor the mint hands it */
func identifierListOf[Row any](ctx context.Context, executor bun.IDB) ([]string, error) {
    identifierList := make([]string, 0)

    selectErr := executor.
        NewSelect().
        Model((*Row)(nil)).
        Column("id").
        Scan(ctx, &identifierList)
    if nil != selectErr {
        return nil, selectErr
    }

    return identifierList, nil
}

/* auditedInsert writes the row and its audit entry in one transaction: begun on the connection the mint lock pinned when it is handed one, since the tracker would begin its own on a second pool connection, else through the tracker, which joins a unit the runtime carries */
func auditedInsert(runtimeInstance melodycontainercontract.Runtime, executor bun.IDB, tracker *melodyaudit.Tracker, recorder *melodyaudit.Recorder, auditEntity string, entityId string, row any) error {
    connection, isPinned := executor.(bun.Conn)
    if false == isPinned {
        return tracker.Insert(runtimeInstance, auditEntity, entityId, row, melodyaudit.TrackOptions{})
    }

    var unitErr error

    transactionErr := connection.RunInTx(runtimeInstance.Context(), nil, func(ctx context.Context, transaction bun.Tx) error {
        if _, insertErr := transaction.NewInsert().Model(row).Exec(ctx); nil != insertErr {
            unitErr = exception.NewError("audited insert failed", map[string]any{"entity": auditEntity}, insertErr)

            return unitErr
        }

        unitErr = recorder.RecordInsert(melodyruntime.WithContext(runtimeInstance, melodyaudit.WithDatabase(ctx, transaction)), auditEntity, entityId, row, melodyaudit.RecordOptions{})

        return unitErr
    })

    if nil == transactionErr {
        return nil
    }

    /* answered as the tracker answers the same create with a supplied identifier */
    if nil != unitErr && true == exception.ChainIs(transactionErr, unitErr) {
        return transactionErr
    }

    return exception.NewError("audited write transaction failed", map[string]any{"entity": auditEntity, "operation": melodyaudit.OperationInsert}, transactionErr)
}

/* identifierMintAttempts bounds how many times a create mints again after a supplied identifier took the one it minted */
const identifierMintAttempts = 3

/* mintFloor answers the identifier the sequence names as the highest ever stored under the prefix, or "" before the first */
func mintFloor(ctx context.Context, database bun.IDB, prefix string) (string, error) {
    highest := make([]int64, 0, 1)

    selectErr := database.NewSelect().
        Table(migration.IdentifierSequenceTableName).
        Column("highest_suffix").
        Where("entity = ?", prefix).
        Scan(ctx, &highest)
    if nil != selectErr {
        return "", selectErr
    }

    if 0 == len(highest) {
        return "", nil
    }

    return fmt.Sprintf("%s%d", prefix, highest[0]), nil
}

/* recordStoredIdentifier raises the prefix's sequence to the identifier's numeric tail, never lowers it; an identifier without one, a seeded cur-eur, leaves it as it is */
func recordStoredIdentifier(ctx context.Context, database bun.IDB, prefix string, identifier string) error {
    suffix := highestIdSuffix([]string{identifier}, prefix)
    if 0 == suffix {
        return nil
    }

    _, execErr := database.NewRaw(
        "INSERT INTO ? (entity, highest_suffix) VALUES (?, ?) ON DUPLICATE KEY UPDATE highest_suffix = GREATEST(highest_suffix, VALUES(highest_suffix))",
        bun.Ident(migration.IdentifierSequenceTableName),
        prefix,
        suffix,
    ).Exec(ctx)

    return execErr
}

/* raiseSequenceOverSeeds raises the sequence to the highest identifier of the seed under the prefix, on every resolution and ahead of the seed itself, so deleting a seeded entity never hands its identifier to the next create; a volume seeded before the sequence held its floor receives it the same way, and GREATEST makes the raise a no-op once it holds. */
func raiseSequenceOverSeeds(ctx context.Context, database bun.IDB, prefix string, identifierList []string) error {
    floor := seededFloor(identifierList, prefix)
    if "" == floor {
        return nil
    }

    return recordStoredIdentifier(ctx, database, prefix, floor)
}

/* identifierMintGates holds one single-slot gate per lock name, so the creates of one process take the advisory lock one at a time */
var identifierMintGates sync.Map

func identifierMintGate(lockName string) chan struct{} {
    gate, _ := identifierMintGates.LoadOrStore(lockName, make(chan struct{}, 1))

    return gate.(chan struct{})
}

func releaseIdentifierMintLock(connection *sql.Conn, lockName string) {
    releaseCtx, cancel := context.WithTimeout(context.Background(), identifierMintLockReleaseTimeout)
    defer cancel()

    if _, releaseErr := connection.ExecContext(releaseCtx, "DO RELEASE_LOCK(?)", lockName); nil != releaseErr {
        _ = connection.Raw(func(_ any) error {
            return driver.ErrBadConn
        })
    }

    _ = connection.Close()
}

/* recordUpdateWhenChanged files an update's audit entry only when a column changed: a save that rewrote the same values leaves no empty entry in the trail */
func recordUpdateWhenChanged(runtimeInstance melodycontainercontract.Runtime, recorder *melodyaudit.Recorder, entity string, entityId string, before any, after any) error {
    if 0 == len(melodyaudit.ChangeSet(before, after)) {
        return nil
    }

    return recorder.RecordUpdate(runtimeInstance, entity, entityId, before, after, melodyaudit.RecordOptions{})
}
