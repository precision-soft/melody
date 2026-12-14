package migration

import (
    "context"
    "database/sql/driver"
    "errors"
    "net"
    "sync"
    "time"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v3"
    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v3"
    "github.com/precision-soft/melody/v3/exception"
    exceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

const (
    migrationLocksTable           = "bun_migration_locks"
    migrationUnlockCommand        = "db:unlock"
    archiveMigrationUnlockCommand = "db:archive:unlock"
)

/* the unlock must not ride the caller's context: an interrupted resolution cancels it, the delete never reaches the database and the lock row survives, refusing every later migration until someone runs the unlock command */
const migrationUnlockTimeout = 5 * time.Second

/* the window bounds how long a resolution waits for another process's migration before refusing; both are variables so the tests can shorten the wait instead of holding a test binary for half a minute */
var (
    migrationLockRetryWindow   = 30 * time.Second
    migrationLockRetryInterval = 250 * time.Millisecond
)

/* the memoization is keyed by handle AND set together. This major carries two of them — the catalogue schema on mysql and the reading archive on postgres — so a key of the handle alone would let whichever set ran first answer for the other; and nothing in the funnel forbids one handle carrying both, so the pair is the honest key even where the two handles happen to differ. */
type migratedSetKey struct {
    database     *bun.DB
    migrationSet *migrate.Migrations
}

/* ensureMutex guards the two memos and is held only to read or write them; the protocol of a set runs under that set's own mutex from ensureKeyMutexes, so the archive's wait for its lock never holds the catalogue's resolution, nor one handle's another's */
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

/* refusedMigrationAttempt is what an attempt that waited out the whole window leaves behind, so the ones
   after it are told what it learned instead of waiting for it again. */
type refusedMigrationAttempt struct {
    refusal   error
    refusedAt time.Time
}

/* EnsureMigrated applies the Migrations set to the example's database, once per handle and per process; the repository constructors call it at first resolution and the two-factor store's provider at the first request that needs it, so a freshly recreated volume needs no operator step. A success is recorded for good, a refusal that spent the retry window waiting for another process is recorded for that window, and every other failure is retried at the next resolution. The mutex of the handle and the set serializes the callers of one process, so the archive's wait does not hold the catalogue, and the bun migration lock the processes sharing the database. */
func EnsureMigrated(ctx context.Context, database *bun.DB) error {
    return ensureMigratedSet(ctx, database, Migrations, catalogMigrationSetName, migrationUnlockCommand, melodymysql.IsDuplicateKey, expectedSchemaOf(schemaUpStatementList), catalogueSchemaSetRecord)
}

/* EnsureArchiveMigrated applies the ArchiveMigrations set to the archive database, through the same funnel EnsureMigrated runs — only the set and the unlock remedy differ, because the archive's lock lives in the archive's own database and is cleared by db:archive:unlock, not db:unlock. */
func EnsureArchiveMigrated(ctx context.Context, database *bun.DB) error {
    return ensureMigratedSet(ctx, database, ArchiveMigrations, archiveMigrationSetName, archiveMigrationUnlockCommand, melodypgsql.IsDuplicateKey, expectedSchemaOf(archiveUpStatementList), archiveSchemaSetRecord)
}

/* the two sets by the name a failure reports them under: a refusal of the second database has to say which database refused, because the console line an operator reads names neither the host nor the role */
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

    /* every failure of the set is handed back as this application's exception naming the set and the step, with bun's error as the cause: a raw driver error travelling up through a by-type resolution is wrapped by the container under its own title, "service resolution failed in resolver", a headline about the wiring for a database that refused. errors.Is still reaches the cause. */
    if initErr := initializeMigrationBookkeeping(ctx, migrator); nil != initErr {
        return migrationStepFailure(setName, "initialising the bookkeeping", unlockCommand, initErr)
    }

    lockStartedAt := time.Now()

    locked, lockErr := acquireMigrationLock(ctx, migrator, setName, unlockCommand, lockHeld)
    if nil != lockErr {
        /* only a refusal that COST the wait is remembered, and that is the whole of the harm: a refusal
           that came back at once — a failed init, a lock that could not be released after the set was
           applied — costs nothing to reach again, so the next resolution reaches it again and heals as soon
           as the database does. A caller that walked away is not evidence about the database either. */
        if migrationLockRetryWindow <= time.Since(lockStartedAt) && nil == ctx.Err() {
            ensureMutex.Lock()
            refusedDatabaseList[memoizationKey] = refusedMigrationAttempt{refusal: lockErr, refusedAt: time.Now()}
            ensureMutex.Unlock()
        }

        /* through the same door as every other step: a wait that ends with the context is wrapped with the set and the step rather than handed up bare, and the set's own refusal is left as it is */
        return migrationStepFailure(setName, "waiting for the migration lock", unlockCommand, lockErr)
    }

    if true == locked {
        if migrateErr := migrateWhileLocked(ctx, migrator, unlockCommand); nil != migrateErr {
            return migrationStepFailure(setName, "applying the set", unlockCommand, migrateErr)
        }
    }

    /* the set answers by NAME whether it has anything left to do, so a volume provisioned before a column was
       added passes it untouched; the volume itself is asked, and a volume in another shape is refused here — never
       remembered, so the resolution after the reset goes on */
    if driftErr := refuseSchemaDrift(ctx, database, setName, expectedSchema); nil != driftErr {
        return driftErr
    }

    /* the columns say which of them a volume lacks, and nothing of their types, collations, keys or constraints:
       the fingerprint the set recorded when it built the volume is what says the volume was built from these
       statements */
    if fingerprintErr := refuseSchemaFingerprint(ctx, database, setRecord); nil != fingerprintErr {
        return fingerprintErr
    }

    ensureMutex.Lock()
    migratedDatabaseList[memoizationKey] = struct{}{}
    ensureMutex.Unlock()

    return nil
}

/* answerFromMemo answers a pair already migrated, and a refusal that spent the wait for as long as that wait: the protocol of a pair runs under its mutex, so without the memo one lock nobody releases would be paid per resolution, serially. The refusal is the same value, so only how long a caller waits changes. */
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

/* migrationStepFailure is the exception every refusal of a set is handed back as. An exception of this application's own is left as it is, so the lock refusal keeps the remedy it names and a failed unlock keeps its verdict; anything else — bun's, the driver's — is wrapped with the set and the step. */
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

/* acquireMigrationLock answers whether the lock was taken. A false with a nil error means another process applied the whole set while this one waited, so there is nothing left to run and the lock was never held here. A refusal is read in four classes: once the caller's context has ended the answer is the context's, whatever shape the driver gave the refusal; the lock row's duplicate key, which lockHeld reads through bun's wrapping, is another process holding the lock and is waited on; a refusal a retry can outlive, which isTransientLockRefusal reads, is retried over the same window; and any other refusal — a missing grant, a missing table — is the database refusing this process, answered at once with the driver's error as the cause. */
func acquireMigrationLock(ctx context.Context, migrator *migrate.Migrator, setName string, unlockCommand string, lockHeld func(error) bool) (bool, error) {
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

        /* the status read can fail while the lock holder is mid-migration; an unreadable status keeps the wait going instead of concluding anything from it */
        pending, statusErr := hasUnappliedMigration(ctx, migrator)
        if nil == statusErr && false == pending {
            return false, nil
        }

        if migrationLockRetryWindow <= time.Since(startedAt) {
            if false == held {
                return false, migrationStepFailure(setName, "taking the migration lock through the retry window", unlockCommand, lockErr)
            }
            /* the refusal names the resource and the remedy: on its own bun's error states that a lock exists and nothing else — not that an unlock command exists to clear a lock a crashed process left behind. The remedy is the one for THIS set: each set's lock lives in its own database, so an operator told to run db:unlock over a held archive lock would clear the wrong one and find the refusal unchanged. The bun error stays the cause, so errors.Is still reaches it. */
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

/* isTransientLockRefusal reads a refusal of the lock INSERT that a retry can outlive: a connection the pool has to replace, a failure of the network under it, and the server's lock wait timeout, deadlock and serialization refusals, which an INSERT of the lock row another process has not yet committed can answer. bunorm exports no classifier beyond the duplicate key, so the shapes are read here, off the driver errors bun wraps. */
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

/* migrateWhileLocked releases the lock whatever the migration answered: a lock row that survives refuses every later migration on every process. An unlock failure is reported beside a failed migration too, so the next boot's wait is not the first to name the lock left behind. */
func migrateWhileLocked(ctx context.Context, migrator *migrate.Migrator, unlockCommand string) (migrateErr error) {
    defer func() {
        unlockContext, cancelUnlock := context.WithTimeout(
            context.WithoutCancel(ctx),
            migrationUnlockTimeout,
        )
        defer cancelUnlock()

        if unlockErr := migrator.Unlock(unlockContext); nil != unlockErr {
            migrateErr = errors.Join(migrateErr, migrationUnlockFailure(unlockCommand, unlockErr))
        }
    }()

    _, migrateErr = migrator.Migrate(ctx)

    return migrateErr
}

func migrationUnlockFailure(unlockCommand string, unlockErr error) error {
    return exception.NewError(
        "migration: the migration lock could not be released",
        exceptioncontract.Context{
            "locksTable":    migrationLocksTable,
            "unlockCommand": unlockCommand,
        },
        unlockErr,
    )
}

/* Reset brings the database back to the schema this application declares, whatever shape it is in: under the migration lock a boot migration takes, the tables the set owns are dropped, the bookkeeping is emptied, the single migration is applied again, and this package's memo for the handle is cleared before the first of them, so a reset that fails half way leaves the handle to be migrated again rather than answered as migrated. Emptying the bookkeeping is what brings a volume migrated by an older set to the present one, since its rows name steps this schema does not have. A lock held past the retry window refuses the reset, naming the unlock command that clears a lock a crashed process left behind. */
func Reset(ctx context.Context, database *bun.DB) error {
    return resetSet(ctx, database, Migrations, catalogMigrationSetName, migrationUnlockCommand, melodymysql.IsDuplicateKey)
}

/* ResetArchive is the same door for the archive set on its own database: the reset command drives both, and a set whose database this environment never wired is left alone rather than failing over a connection nobody asked for. */
func ResetArchive(ctx context.Context, database *bun.DB) error {
    return resetSet(ctx, database, ArchiveMigrations, archiveMigrationSetName, archiveMigrationUnlockCommand, melodypgsql.IsDuplicateKey)
}

func resetSet(ctx context.Context, database *bun.DB, migrationSet *migrate.Migrations, setName string, unlockCommand string, lockHeld func(error) bool) error {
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

    if lockErr := acquireResetLock(ctx, migrator, setName, unlockCommand, lockHeld); nil != lockErr {
        return lockErr
    }

    return resetWhileLocked(ctx, migrator, migrationSet, unlockCommand)
}

/* acquireResetLock waits for the migration lock over the window a boot migration waits; unlike that wait, a set with nothing left to apply does not end it, because the reset is about to take the schema away */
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

/* resetWhileLocked empties the bookkeeping rather than running bun's Reset, which would drop the lock table and the lock with it */
func resetWhileLocked(ctx context.Context, migrator *migrate.Migrator, migrationSet *migrate.Migrations, unlockCommand string) (resetErr error) {
    defer func() {
        unlockContext, cancelUnlock := context.WithTimeout(context.WithoutCancel(ctx), migrationUnlockTimeout)
        defer cancelUnlock()

        if unlockErr := migrator.Unlock(unlockContext); nil != unlockErr {
            resetErr = errors.Join(resetErr, migrationUnlockFailure(unlockCommand, unlockErr))
        }
    }()

    /* the down of the set is run before the bookkeeping goes, rather than through the migrator's rollback: a rollback reverts the last group, so a volume whose rows name steps this schema does not have would keep its tables. The set is one migration, so its down is the whole schema. */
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

    return migrateErr
}

/* migrationBookkeepingInitAttempts bounds the retries of a bookkeeping init that lost a race to another process creating the same tables */
const migrationBookkeepingInitAttempts = 4

/* initializeMigrationBookkeeping runs bun's Init, retrying it when postgres answers that a concurrent creator of the same bookkeeping table won the race. CREATE TABLE IF NOT EXISTS is not atomic there: two replicas booting at once can both find the table absent, and the second fails on the catalog's unique index (23505 on pg_class_relname_nsp_index or pg_type_typname_nsp_index), with 42P07 for the table or with 42710 for its row type. The table exists afterwards, so the retry succeeds; every other failure is answered at once. MySQL's IF NOT EXISTS runs under its metadata lock and answers none of these codes. */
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
