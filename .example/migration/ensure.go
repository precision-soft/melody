package migration

import (
    "context"
    "database/sql/driver"
    "errors"
    "net"
    "sync"
    "time"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodyexception "github.com/precision-soft/melody/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/exception/contract"
    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql"
    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

const (
    migrationLocksTable           = "bun_migration_locks"
    migrationUnlockCommand        = "db:unlock"
    journalMigrationUnlockCommand = "db:journal:unlock"
)

/* the unlock must not ride the caller's context: an interrupted resolution cancels it, the delete never reaches the database and the lock row survives, refusing every later migration until someone runs the unlock command */
const migrationUnlockTimeout = 5 * time.Second

/* the window bounds how long a resolution waits for another process's migration before refusing; both are variables so the tests can shorten the wait instead of holding a test binary for half a minute */
var (
    migrationLockRetryWindow   = 30 * time.Second
    migrationLockRetryInterval = 250 * time.Millisecond
)

/* the memoization is keyed by handle AND set: the catalog and the journal database are distinct handles, but nothing in the funnel forbids one handle carrying both sets, and a key of the handle alone would let the first set answer for the second */
type migratedSetKey struct {
    database     *bun.DB
    migrationSet *migrate.Migrations
}

/* ensureMutex guards the memo and is held only to read or write it; the protocol of a set runs under that set's own mutex from ensureKeyMutexes, so the journal's wait for its lock never holds the catalogue's resolution, nor one handle's another's */
var (
    ensureMutex          sync.Mutex
    migratedDatabaseList = map[migratedSetKey]struct{}{}
    ensureKeyMutexes     sync.Map
)

/* ensureKeyMutexFor answers the one mutex of a handle and a set, made on its first use and kept for the process, as the memo of the pair is */
func ensureKeyMutexFor(memoizationKey migratedSetKey) *sync.Mutex {
    keyMutex, _ := ensureKeyMutexes.LoadOrStore(memoizationKey, &sync.Mutex{})

    return keyMutex.(*sync.Mutex)
}

/* EnsureMigrated applies the Migrations set to the catalog database, once per handle and per process; the catalog repository providers call it at first resolution, so a freshly recreated volume needs no operator step. Only a success is recorded. The mutex of the handle and the set serializes the providers of one process, so the journal's wait does not hold the catalogue, and the bun migration lock serializes processes sharing the database. */
func EnsureMigrated(ctx context.Context, database *bun.DB) error {
    return ensureMigratedSet(ctx, database, Migrations, migrationUnlockCommand, melodymysql.IsDuplicateKey)
}

/* EnsureJournalMigrated applies the JournalMigrations set to the journal database, through the same funnel EnsureMigrated runs — only the set and the unlock remedy differ, because the journal's lock lives in the journal's own database and is cleared by db:journal:unlock, not db:unlock. */
func EnsureJournalMigrated(ctx context.Context, database *bun.DB) error {
    return ensureMigratedSet(ctx, database, JournalMigrations, journalMigrationUnlockCommand, melodypgsql.IsDuplicateKey)
}

func ensureMigratedSet(ctx context.Context, database *bun.DB, migrationSet *migrate.Migrations, unlockCommand string, lockHeld func(error) bool) error {
    if nil == database {
        return melodyexception.NewError("migration: bun database is nil", nil, nil)
    }

    memoizationKey := migratedSetKey{database: database, migrationSet: migrationSet}

    keyMutex := ensureKeyMutexFor(memoizationKey)
    keyMutex.Lock()
    defer keyMutex.Unlock()

    ensureMutex.Lock()
    _, alreadyMigrated := migratedDatabaseList[memoizationKey]
    ensureMutex.Unlock()

    if true == alreadyMigrated {
        return nil
    }

    migrator := migrate.NewMigrator(
        database,
        migrationSet,
        migrate.WithMarkAppliedOnSuccess(true),
    )

    if initErr := initializeMigrationBookkeeping(ctx, migrator); nil != initErr {
        return initErr
    }

    locked, lockErr := acquireMigrationLock(ctx, migrator, unlockCommand, lockHeld)
    if nil != lockErr {
        return lockErr
    }

    if true == locked {
        if migrateErr := migrateWhileLocked(ctx, migrator, unlockCommand); nil != migrateErr {
            return migrateErr
        }
    }

    ensureMutex.Lock()
    migratedDatabaseList[memoizationKey] = struct{}{}
    ensureMutex.Unlock()

    return nil
}

/* acquireMigrationLock answers whether the lock was taken. A false with a nil error means another process applied the whole set while this one waited, so there is nothing left to run and the lock was never held here. A refusal is read in four classes: once the caller's context has ended the answer is the context's, whatever shape the driver gave the refusal; the lock row's duplicate key, which lockHeld reads through bun's wrapping, is another process holding the lock and is waited on; a refusal a retry can outlive, which isTransientLockRefusal reads, is retried over the same window; and any other refusal — a missing grant, a missing table — is the database refusing this process, answered at once with the driver's error as the cause. */
func acquireMigrationLock(ctx context.Context, migrator *migrate.Migrator, unlockCommand string, lockHeld func(error) bool) (bool, error) {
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
            return false, melodyexception.NewError(
                "migration: taking the migration lock was refused by the database",
                nil,
                lockErr,
            )
        }

        /* the status read can fail while the lock holder is mid-migration; an unreadable status keeps the wait going instead of concluding anything from it */
        pending, statusErr := hasUnappliedMigration(ctx, migrator)
        if nil == statusErr && false == pending {
            return false, nil
        }

        if migrationLockRetryWindow <= time.Since(startedAt) {
            if false == held {
                return false, melodyexception.NewError(
                    "migration: taking the migration lock kept failing through the retry window",
                    nil,
                    lockErr,
                )
            }

            /* the refusal names the resource and the remedy, the unlock command that clears a lock a crashed process left, which bun's error does not; the bun error stays the cause, so errors.Is still reaches it */
            return false, melodyexception.NewError(
                "migration: the migration lock is held; another migration is running, or a crashed one left it behind",
                melodyexceptioncontract.Context{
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
            migrateErr = errors.Join(migrateErr, melodyexception.NewError(
                "migration: the migration lock could not be released",
                melodyexceptioncontract.Context{
                    "locksTable":    migrationLocksTable,
                    "unlockCommand": unlockCommand,
                },
                unlockErr,
            ))
        }
    }()

    _, migrateErr = migrator.Migrate(ctx)

    return migrateErr
}

/* Reset brings a database back to the schema this application declares, whatever shape it was left in: the tables the set owns are dropped, the bookkeeping is dropped and recreated with them, the single migration is applied again, and this package's memo for the handle is cleared before the first of them, so a reset that fails half way leaves the handle to be migrated again rather than answered as migrated. It is how a volume in an older shape reaches the present one, the bookkeeping drop removing the rows of steps this schema does not have. No migration lock is taken: the reset drops the very table the lock lives in, so it is an operator command over a development volume, serialized by its caller. */
func Reset(ctx context.Context, database *bun.DB) error {
    return resetSet(ctx, database, Migrations)
}

/* ResetJournal is Reset for the journal database, which is a set and a database of its own. */
func ResetJournal(ctx context.Context, database *bun.DB) error {
    return resetSet(ctx, database, JournalMigrations)
}

func resetSet(ctx context.Context, database *bun.DB, migrationSet *migrate.Migrations) error {
    if nil == database {
        return melodyexception.NewError("migration: bun database is nil", nil, nil)
    }

    memoizationKey := migratedSetKey{database: database, migrationSet: migrationSet}

    keyMutex := ensureKeyMutexFor(memoizationKey)
    keyMutex.Lock()
    defer keyMutex.Unlock()

    ensureMutex.Lock()
    delete(migratedDatabaseList, memoizationKey)
    ensureMutex.Unlock()

    migrator := migrate.NewMigrator(database, migrationSet, migrate.WithMarkAppliedOnSuccess(true))

    if initErr := initializeMigrationBookkeeping(ctx, migrator); nil != initErr {
        return initErr
    }

    /* the down of the set is run before the bookkeeping goes, rather than through the migrator's rollback: a rollback reverts the last group, so a volume whose rows name steps this schema does not have would keep its tables. The set is one migration, so its down is the whole schema. */
    for _, migrationInstance := range migrationSet.Sorted() {
        if nil == migrationInstance.Down {
            continue
        }

        if downErr := migrationInstance.Down(ctx, migrator, &migrationInstance); nil != downErr {
            return downErr
        }
    }

    if resetErr := migrator.Reset(ctx); nil != resetErr {
        return resetErr
    }

    if _, migrateErr := migrator.Migrate(ctx); nil != migrateErr {
        return migrateErr
    }

    return nil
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
