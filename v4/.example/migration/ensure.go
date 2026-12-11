package migration

import (
    "context"
    "database/sql/driver"
    "errors"
    "net"
    "sync"
    "time"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

const (
    migrationLocksTable           = "bun_migration_locks"
    migrationUnlockCommand        = "db:unlock"
    archiveMigrationUnlockCommand = "db:archive:unlock"
    resetCommand                  = "example:db:reset --force"
)

/* resetMarkerName keys the row a reset holds in the locks table, beside the migration lock's, from before its first drop until its schema is back: bookkeeping read while it stands may be half truncated */
const resetMarkerName = "bun_migrations_reset"

/* the unlock must not ride the caller's context */
const migrationUnlockTimeout = 5 * time.Second

/* the window bounds how long a resolution waits for another process's migration before refusing */
var (
    migrationLockRetryWindow   = 30 * time.Second
    migrationLockRetryInterval = 250 * time.Millisecond
)

/* the memoization is keyed by handle AND set together */
type migratedSetKey struct {
    database     *bun.DB
    migrationSet *migrate.Migrations
}

/* ensureMutex guards the two memos and is held only to read or write them */
var (
    ensureMutex          sync.Mutex
    migratedDatabaseList = map[migratedSetKey]struct{}{}
    refusedDatabaseList  = map[migratedSetKey]refusedMigrationAttempt{}
    ensureKeyMutexes     sync.Map
)

/* ensureKeyMutexFor answers the one mutex of a handle and a set, made on its first use and kept for the process, as the memo of the pair is */
func ensureKeyMutexFor(memoizationKey migratedSetKey) *sync.Mutex {
    keyMutex, _ := ensureKeyMutexes.LoadOrStore(memoizationKey, &sync.Mutex{})

    return keyMutex.(*sync.Mutex)
}

/* the attempts after it are told what it learned instead of waiting for it again */
type refusedMigrationAttempt struct {
    refusal   error
    refusedAt time.Time
}

/* EnsureMigrated applies the Migrations set to the example's database, once per handle and per process */
func EnsureMigrated(ctx context.Context, database *bun.DB) error {
    return ensureMigratedSet(ctx, database, Migrations, catalogMigrationSetName, migrationUnlockCommand, melodymysql.IsDuplicateKey, expectedSchemaOf(schemaUpStatementList), catalogueSchemaSetRecord)
}

/* EnsureArchiveMigrated applies ArchiveMigrations to the archive database, whose lock db:archive:unlock clears. */
func EnsureArchiveMigrated(ctx context.Context, database *bun.DB) error {
    return ensureMigratedSet(ctx, database, ArchiveMigrations, archiveMigrationSetName, archiveMigrationUnlockCommand, melodypgsql.IsDuplicateKey, expectedSchemaOf(archiveUpStatementList), archiveSchemaSetRecord)
}

/* the two sets by the name a failure reports them under */
const (
    catalogMigrationSetName = "catalogue"
    archiveMigrationSetName = "archive"
)

func ensureMigratedSet(ctx context.Context, database *bun.DB, migrationSet *migrate.Migrations, setName string, unlockCommand string, lockHeld func(error) bool, expectedSchema []expectedTable, setRecord schemaSetRecord) error {
    if nil == database {
        return exception.NewError("migration: bun database is nil", nil, nil)
    }

    memoizationKey := migratedSetKey{database: database, migrationSet: migrationSet}

    keyMutex := ensureKeyMutexFor(memoizationKey)
    keyMutex.Lock()
    defer keyMutex.Unlock()

    if answered, memoErr := answerFromMemo(memoizationKey); true == answered {
        return memoErr
    }

    migrator := migrate.NewMigrator(
        database,
        migrationSet,
        migrate.WithMarkAppliedOnSuccess(true),
    )

    /* every failure of the set is handed back as this application's exception naming the set and the step, with bun's error as the cause */
    if initErr := initializeMigrationBookkeeping(ctx, migrator); nil != initErr {
        return migrationStepFailure(setName, "initialising the bookkeeping", unlockCommand, initErr)
    }

    lockStartedAt := time.Now()

    locked, lockErr := acquireMigrationLock(ctx, database, migrator, setName, unlockCommand, lockHeld)
    if nil != lockErr {
        /* only a refusal that COST the wait is remembered, and that is the whole of the harm */
        if migrationLockRetryWindow <= time.Since(lockStartedAt) && nil == ctx.Err() {
            ensureMutex.Lock()
            refusedDatabaseList[memoizationKey] = refusedMigrationAttempt{refusal: lockErr, refusedAt: time.Now()}
            ensureMutex.Unlock()
        }

        return migrationStepFailure(setName, "waiting for the migration lock", unlockCommand, lockErr)
    }

    if true == locked {
        if migrateErr := migrateWhileLocked(ctx, database, migrator, setName, unlockCommand); nil != migrateErr {
            return migrationStepFailure(setName, "applying the set", unlockCommand, migrateErr)
        }
    }

    /* the set answers by NAME whether it has anything left to do, so a volume provisioned before a column was added passes it untouched */
    if driftErr := refuseSchemaDrift(ctx, database, setName, expectedSchema); nil != driftErr {
        return driftErr
    }

    /* the columns say which of them a volume lacks, and nothing of their types, collations, keys or constraints */
    if fingerprintErr := refuseSchemaFingerprint(ctx, database, setRecord); nil != fingerprintErr {
        return fingerprintErr
    }

    ensureMutex.Lock()
    migratedDatabaseList[memoizationKey] = struct{}{}
    ensureMutex.Unlock()

    return nil
}

/* answerFromMemo answers a pair already migrated, and a refusal that spent the wait for as long as that wait */
func answerFromMemo(memoizationKey migratedSetKey) (bool, error) {
    ensureMutex.Lock()
    defer ensureMutex.Unlock()

    if _, alreadyMigrated := migratedDatabaseList[memoizationKey]; true == alreadyMigrated {
        return true, nil
    }

    if refused, wasRefused := refusedDatabaseList[memoizationKey]; true == wasRefused {
        if migrationLockRetryWindow > time.Since(refused.refusedAt) {
            return true, refused.refusal
        }

        delete(refusedDatabaseList, memoizationKey)
    }

    return false, nil
}

/* migrationStepFailure is the exception every refusal of a set is handed back as */
func migrationStepFailure(setName string, step string, unlockCommand string, cause error) error {
    var ownException *exception.Error
    if true == errors.As(cause, &ownException) {
        return cause
    }

    return exception.NewError(
        "migration: "+step+" did not complete on the "+setName+" set",
        exceptioncontract.Context{
            "set":           setName,
            "step":          step,
            "unlockCommand": unlockCommand,
        },
        cause,
    )
}

/* acquireMigrationLock answers whether the lock was taken */
func acquireMigrationLock(ctx context.Context, database *bun.DB, migrator *migrate.Migrator, setName string, unlockCommand string, lockHeld func(error) bool) (bool, error) {
    startedAt := time.Now()

    for {
        lockErr := migrator.Lock(ctx)
        if nil == lockErr {
            return true, nil
        }

        if contextErr := ctx.Err(); nil != contextErr {
            return false, contextErr
        }

        held := lockHeld(lockErr)
        if false == held && false == isTransientLockRefusal(lockErr) {
            return false, migrationStepFailure(setName, "taking the migration lock", unlockCommand, lockErr)
        }

        /* a reset in progress, or an unreadable marker or status, keeps the wait going instead of concluding anything from the bookkeeping */
        resetting, markerErr := resetMarkerStands(ctx, database)
        if nil == markerErr && false == resetting {
            pending, statusErr := hasUnappliedMigration(ctx, migrator)
            if nil == statusErr && false == pending {
                return false, nil
            }
        }

        if migrationLockRetryWindow <= time.Since(startedAt) {
            if false == held {
                return false, migrationStepFailure(setName, "taking the migration lock through the retry window", unlockCommand, lockErr)
            }
            if true == resetting {
                return false, exception.NewError(
                    "migration: a database reset holds the migration lock; it is still running, or a crashed one left it behind and the unlock command then the reset command recover it",
                    exceptioncontract.Context{
                        "set":           setName,
                        "locksTable":    migrationLocksTable,
                        "unlockCommand": unlockCommand,
                        "resetCommand":  resetCommand,
                    },
                    lockErr,
                )
            }
            return false, exception.NewError(
                "migration: the migration lock is held; another migration is running, or a crashed one left it behind",
                exceptioncontract.Context{
                    "locksTable":    migrationLocksTable,
                    "unlockCommand": unlockCommand,
                },
                lockErr,
            )
        }

        select {
        case <-ctx.Done():
            return false, ctx.Err()
        case <-time.After(migrationLockRetryInterval):
        }
    }
}

/* isTransientLockRefusal reads a refusal of the lock INSERT that a retry can outlive */
func isTransientLockRefusal(err error) bool {
    if true == errors.Is(err, driver.ErrBadConn) || true == errors.Is(err, mysqldriver.ErrInvalidConn) {
        return true
    }

    var networkErr net.Error
    if true == errors.As(err, &networkErr) {
        return true
    }

    var mysqlErr *mysqldriver.MySQLError
    if true == errors.As(err, &mysqlErr) {
        return 1205 == mysqlErr.Number || 1213 == mysqlErr.Number
    }

    var postgresErr interface{ Field(field byte) string }
    if true == errors.As(err, &postgresErr) {
        switch postgresErr.Field('C') {
        case "40001", "40P01", "55P03":
            return true
        }
    }

    return false
}

func hasUnappliedMigration(ctx context.Context, migrator *migrate.Migrator) (bool, error) {
    status, statusErr := migrator.MigrationsWithStatus(ctx)
    if nil != statusErr {
        return true, statusErr
    }

    return 0 < len(status.Unapplied()), nil
}

/* resetMarkerStands answers whether a reset's marker row is in the locks table */
func resetMarkerStands(ctx context.Context, database *bun.DB) (bool, error) {
    count, countErr := database.NewSelect().
        TableExpr("?", bun.Ident(migrationLocksTable)).
        Where("? = ?", bun.Ident("table_name"), resetMarkerName).
        Count(ctx)
    if nil != countErr {
        return false, countErr
    }

    return 0 < count, nil
}

/* newResetMarker is a migrator whose lock row is the reset's marker, so the marker is written and removed as bun writes and removes the lock */
func newResetMarker(database *bun.DB, migrationSet *migrate.Migrations) *migrate.Migrator {
    return migrate.NewMigrator(database, migrationSet, migrate.WithTableName(resetMarkerName), migrate.WithLocksTableName(migrationLocksTable))
}

/* migrateWhileLocked releases the lock whatever the migration answered: a lock row that survives refuses every later migration on every process */
func migrateWhileLocked(ctx context.Context, database *bun.DB, migrator *migrate.Migrator, setName string, unlockCommand string) (migrateErr error) {
    defer func() {
        unlockContext, cancelUnlock := context.WithTimeout(
            context.WithoutCancel(ctx),
            migrationUnlockTimeout,
        )
        defer cancelUnlock()

        unlockErr := migrator.Unlock(unlockContext)
        if nil != unlockErr {
            /* reported beside a failed migration too, so the next boot's wait is not the first to name the lock left behind */
            migrateErr = errors.Join(migrateErr, exception.NewError(
                "migration: the migration lock could not be released",
                exceptioncontract.Context{
                    "locksTable":    migrationLocksTable,
                    "unlockCommand": unlockCommand,
                },
                unlockErr,
            ))
        }
    }()

    /* a marker under a free lock is a reset that did not finish: its bookkeeping says nothing of what the tables hold */
    resetting, markerErr := resetMarkerStands(ctx, database)
    if nil != markerErr {
        return markerErr
    }
    if true == resetting {
        return exception.NewError(
            "migration: a database reset did not finish; the reset command finishes it",
            exceptioncontract.Context{
                "set":          setName,
                "locksTable":   migrationLocksTable,
                "resetMarker":  resetMarkerName,
                "resetCommand": resetCommand,
            },
            nil,
        )
    }

    _, migrateErr = migrator.Migrate(ctx)

    return migrateErr
}

/* Reset brings the database back to the schema this application declares, whatever shape it is in */
func Reset(ctx context.Context, database *bun.DB) error {
    return ResetWith(ctx, database, nil)
}

/* ResetWith is Reset running beforeDrop once it holds the migration lock and before it writes the marker, so a reset refused at the lock has done nothing and a beforeDrop failure drops nothing */
func ResetWith(ctx context.Context, database *bun.DB, beforeDrop func() error) error {
    return resetSet(ctx, database, Migrations, catalogMigrationSetName, migrationUnlockCommand, melodymysql.IsDuplicateKey, beforeDrop)
}

/* ResetArchive is the same door for the archive set on its own database */
func ResetArchive(ctx context.Context, database *bun.DB) error {
    return resetSet(ctx, database, ArchiveMigrations, archiveMigrationSetName, archiveMigrationUnlockCommand, melodypgsql.IsDuplicateKey, nil)
}

func resetSet(ctx context.Context, database *bun.DB, migrationSet *migrate.Migrations, setName string, unlockCommand string, lockHeld func(error) bool, beforeDrop func() error) error {
    if nil == database {
        return exception.NewError("migration: bun database is nil", nil, nil)
    }

    memoizationKey := migratedSetKey{database: database, migrationSet: migrationSet}

    keyMutex := ensureKeyMutexFor(memoizationKey)
    keyMutex.Lock()
    defer keyMutex.Unlock()

    ensureMutex.Lock()
    delete(migratedDatabaseList, memoizationKey)
    delete(refusedDatabaseList, memoizationKey)
    ensureMutex.Unlock()

    migrator := migrate.NewMigrator(database, migrationSet, migrate.WithMarkAppliedOnSuccess(true))

    if initErr := initializeMigrationBookkeeping(ctx, migrator); nil != initErr {
        return initErr
    }

    /* holds the lock a boot migration takes, so neither runs beside the other */
    if lockErr := acquireResetLock(ctx, migrator, setName, unlockCommand, lockHeld); nil != lockErr {
        return lockErr
    }

    return resetWhileLocked(ctx, migrator, newResetMarker(database, migrationSet), migrationSet, unlockCommand, lockHeld, beforeDrop)
}

func acquireResetLock(ctx context.Context, migrator *migrate.Migrator, setName string, unlockCommand string, lockHeld func(error) bool) error {
    startedAt := time.Now()

    for {
        lockErr := migrator.Lock(ctx)
        if nil == lockErr {
            return nil
        }

        if contextErr := ctx.Err(); nil != contextErr {
            return contextErr
        }

        if false == lockHeld(lockErr) && false == isTransientLockRefusal(lockErr) {
            return migrationStepFailure(setName, "taking the migration lock for the reset", unlockCommand, lockErr)
        }

        if migrationLockRetryWindow <= time.Since(startedAt) {
            return migrationStepFailure(setName, "taking the migration lock for the reset through the retry window", unlockCommand, lockErr)
        }

        select {
        case <-ctx.Done():
            return ctx.Err()
        case <-time.After(migrationLockRetryInterval):
        }
    }
}

/* bun's Reset would drop the lock table and the lock with it */
func resetWhileLocked(ctx context.Context, migrator *migrate.Migrator, resetMarker *migrate.Migrator, migrationSet *migrate.Migrations, unlockCommand string, lockHeld func(error) bool, beforeDrop func() error) (resetErr error) {
    markerWritten := false
    schemaBack := false

    defer func() {
        unlockContext, cancelUnlock := context.WithTimeout(context.WithoutCancel(ctx), migrationUnlockTimeout)
        defer cancelUnlock()

        /* the marker goes first, so a lock released while it stands is read as the unfinished reset it would be; a reset that failed keeps it, its schema half gone */
        if true == markerWritten && true == schemaBack {
            if markerErr := resetMarker.Unlock(unlockContext); nil != markerErr {
                resetErr = errors.Join(resetErr, exception.NewError(
                    "migration: the reset marker could not be removed; every boot refuses until the reset command runs again",
                    exceptioncontract.Context{
                        "locksTable":   migrationLocksTable,
                        "resetMarker":  resetMarkerName,
                        "resetCommand": resetCommand,
                    },
                    markerErr,
                ))
            }
        }

        if unlockErr := migrator.Unlock(unlockContext); nil != unlockErr {
            resetErr = errors.Join(resetErr, exception.NewError(
                "migration: the migration lock could not be released",
                exceptioncontract.Context{
                    "locksTable":    migrationLocksTable,
                    "unlockCommand": unlockCommand,
                },
                unlockErr,
            ))
        }
    }()

    if nil != beforeDrop {
        if beforeDropErr := beforeDrop(); nil != beforeDropErr {
            return beforeDropErr
        }
    }

    /* a marker a crashed reset left is this reset's own from here on */
    if markerErr := resetMarker.Lock(ctx); nil != markerErr && false == lockHeld(markerErr) {
        return markerErr
    }
    markerWritten = true

    /* the down of the set is run before the bookkeeping goes, rather than through the migrator's rollback */
    for _, migrationInstance := range migrationSet.Sorted() {
        if nil == migrationInstance.Down {
            continue
        }

        if downErr := migrationInstance.Down(ctx, migrator, &migrationInstance); nil != downErr {
            return downErr
        }
    }

    if truncateErr := migrator.TruncateTable(ctx); nil != truncateErr {
        return truncateErr
    }

    _, migrateErr := migrator.Migrate(ctx)
    schemaBack = nil == migrateErr

    return migrateErr
}

/* migrationBookkeepingInitAttempts bounds the retries of a bookkeeping init that lost a race to another process creating the same tables */
const migrationBookkeepingInitAttempts = 4

/* initializeMigrationBookkeeping runs bun's Init, retrying it when postgres answers that a concurrent creator of the same bookkeeping table won the race */
func initializeMigrationBookkeeping(ctx context.Context, migrator *migrate.Migrator) error {
    for attempt := 1; ; attempt++ {
        initErr := migrator.Init(ctx)
        if nil == initErr || migrationBookkeepingInitAttempts <= attempt || false == isConcurrentBookkeepingCreation(initErr) {
            return initErr
        }

        if nil != ctx.Err() {
            return ctx.Err()
        }
    }
}

/* isConcurrentBookkeepingCreation reads the SQLSTATE and the constraint off a postgres error through the Field method pgdriver.Error carries, so the package takes no driver import for it */
func isConcurrentBookkeepingCreation(initErr error) bool {
    var postgresErr interface{ Field(field byte) string }
    if false == errors.As(initErr, &postgresErr) {
        return false
    }

    switch postgresErr.Field('C') {
    case "42P07", "42710":
        return true
    case "23505":
        constraint := postgresErr.Field('n')

        return "pg_class_relname_nsp_index" == constraint || "pg_type_typname_nsp_index" == constraint
    }

    return false
}
