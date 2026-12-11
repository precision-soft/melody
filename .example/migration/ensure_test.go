package migration

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "net"
    "os"
    "strings"
    "sync"
    "testing"
    "time"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodyexception "github.com/precision-soft/melody/exception"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
    "github.com/uptrace/bun/migrate"
)

func TestEnsureMigratedRefusesANilDatabase(t *testing.T) {
    ensureErr := EnsureMigrated(context.Background(), nil)
    if nil == ensureErr {
        t.Fatal("expected a nil database to be refused")
    }
}

func TestEnsureMigratedRunsInitLockMigrateUnlockInOrder(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the migration run to succeed, got %v", ensureErr)
    }

    lockIndex := recorder.firstIndexMatching(isMigrationLockInsert)
    createIndex := recorder.firstIndexMatching(isExampleCreateTable)
    unlockIndex := recorder.firstIndexMatching(isMigrationLockDelete)

    if -1 == lockIndex || -1 == createIndex || -1 == unlockIndex {
        t.Fatalf("expected lock, create and unlock statements, got %v", recorder.recordedQueries())
    }
    if false == (lockIndex < createIndex && createIndex < unlockIndex) {
        t.Fatalf(
            "expected lock (%d) before create (%d) before unlock (%d)",
            lockIndex,
            createIndex,
            unlockIndex,
        )
    }

    if createCount := recorder.countMatching(isExampleCreateTable); 5 != createCount {
        t.Fatalf("expected all five catalog tables to be created, got %d", createCount)
    }
}

func TestEnsureMigratedRunsOncePerHandle(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the migration run to succeed, got %v", ensureErr)
    }

    /* the first resolution must have DONE the work: without this the test cannot tell once-then-skipped apart from never-at-all, and a guard inverted to skip the first run answers both calls with silence */
    if createCount := recorder.countMatching(isExampleCreateTable); 5 != createCount {
        t.Fatalf("expected the first resolution to apply the set, got %d creates", createCount)
    }

    recorder.reset()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the recorded success to answer, got %v", ensureErr)
    }
    if queries := recorder.recordedQueries(); 0 != len(queries) {
        t.Fatalf("expected no statement on the second resolution, got %v", queries)
    }
}

func TestEnsureMigratedSkipsWhenTheLockIsHeldAndNothingIsPending(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    lockHeld := lockRowExists()
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return lockHeld
        }

        return nil
    }
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == isMigrationStatusSelect(query) {
            columns, rows := appliedStatusRows()

            return columns, rows, nil
        }

        return []string{}, nil, nil
    }

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected a finished competitor to answer success, got %v", ensureErr)
    }

    if createCount := recorder.countMatching(isExampleCreateTable); 0 != createCount {
        t.Fatalf("expected no example table statement, got %d", createCount)
    }
    if unlockCount := recorder.countMatching(isMigrationLockDelete); 0 != unlockCount {
        t.Fatal("expected the never-held lock to never be released")
    }

    /* the observed competitor success is recorded like an own one: the next resolution asks nothing */
    recorder.reset()
    recorder.execHook = nil
    recorder.queryHook = nil

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the recorded success to answer, got %v", ensureErr)
    }
    if queries := recorder.recordedQueries(); 0 != len(queries) {
        t.Fatalf("expected no statement on the second resolution, got %v", queries)
    }
}

func TestEnsureMigratedRefusesAfterTheRetryWindowNamingTheRemedy(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    previousWindow := migrationLockRetryWindow
    migrationLockRetryWindow = 0
    defer func() {
        migrationLockRetryWindow = previousWindow
    }()

    lockHeld := lockRowExists()
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return lockHeld
        }

        return nil
    }

    ensureErr := EnsureMigrated(context.Background(), database)
    if nil == ensureErr {
        t.Fatal("expected the exhausted retry window to refuse")
    }

    var refusal *melodyexception.Error
    if false == errors.As(ensureErr, &refusal) {
        t.Fatalf("expected a melody exception, got %T", ensureErr)
    }
    if migrationLocksTable != refusal.Context()["locksTable"] {
        t.Fatalf("expected the refusal to name the locks table, got %v", refusal.Context())
    }
    if migrationUnlockCommand != refusal.Context()["unlockCommand"] {
        t.Fatalf("expected the refusal to name the unlock command, got %v", refusal.Context())
    }
    if false == errors.Is(ensureErr, lockHeld) {
        t.Fatal("expected the bun lock error to stay reachable as the cause")
    }

    /* a refusal is not a success: the next resolution tries again */
    recorder.reset()
    recorder.execHook = nil

    if retryErr := EnsureMigrated(context.Background(), database); nil != retryErr {
        t.Fatalf("expected the retried resolution to succeed, got %v", retryErr)
    }
    if createCount := recorder.countMatching(isExampleCreateTable); 5 != createCount {
        t.Fatalf("expected the retried resolution to migrate, got %d creates", createCount)
    }
}

func TestEnsureMigratedReleasesTheLockOnACancelledContext(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    cancellableContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    /* the fake connection refuses a cancelled context before recording, so the unlock delete can appear below only by riding a context detached from the cancelled one */
    recorder.execHook = func(query string) error {
        if true == isExampleCreateTable(query) {
            cancel()
        }

        return nil
    }

    ensureErr := EnsureMigrated(cancellableContext, database)
    if nil == ensureErr {
        t.Fatal("expected the cancelled migration to fail")
    }

    if unlockCount := recorder.countMatching(isMigrationLockDelete); 1 != unlockCount {
        t.Fatalf("expected the unlock to reach the database despite the cancellation, got %d", unlockCount)
    }
}

func TestEnsureMigratedSerializesConcurrentResolutions(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    waitGroup := sync.WaitGroup{}
    failures := make(chan error, 8)

    for index := 0; index < 8; index++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
                failures <- ensureErr
            }
        }()
    }

    waitGroup.Wait()
    close(failures)

    for ensureErr := range failures {
        t.Fatalf("expected every concurrent resolution to succeed, got %v", ensureErr)
    }

    if lockCount := recorder.countMatching(isMigrationLockInsert); 1 != lockCount {
        t.Fatalf("expected exactly one lock acquisition across the resolutions, got %d", lockCount)
    }
    if createCount := recorder.countMatching(isExampleCreateTable); 5 != createCount {
        t.Fatalf("expected the set to be applied exactly once, got %d creates", createCount)
    }
}

func TestEnsureJournalMigratedAppliesTheJournalSet(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureJournalMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the journal migration run to succeed, got %v", ensureErr)
    }

    if journalCount := recorder.countMatching(isJournalCreateTable); 1 != journalCount {
        t.Fatalf("expected exactly the journal table to be created, got %d", journalCount)
    }
    if createCount := recorder.countMatching(isExampleCreateTable); 1 != createCount {
        t.Fatalf("expected no catalog table beside the journal one, got %d creates", createCount)
    }
}

func TestEnsureJournalMigratedRefusesNamingItsOwnRemedy(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    previousWindow := migrationLockRetryWindow
    migrationLockRetryWindow = 0
    defer func() {
        migrationLockRetryWindow = previousWindow
    }()

    lockHeld := error(postgresRefusal{sqlState: "23505"})
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return lockHeld
        }

        return nil
    }

    ensureErr := EnsureJournalMigrated(context.Background(), database)
    if nil == ensureErr {
        t.Fatal("expected the exhausted retry window to refuse")
    }

    var refusal *melodyexception.Error
    if false == errors.As(ensureErr, &refusal) {
        t.Fatalf("expected a melody exception, got %T", ensureErr)
    }
    if journalMigrationUnlockCommand != refusal.Context()["unlockCommand"] {
        t.Fatalf("expected the refusal to name the journal unlock command, got %v", refusal.Context())
    }
}

func TestEnsureMigratedSetsAreMemoizedIndependentlyOnOneHandle(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the catalog migration run to succeed, got %v", ensureErr)
    }

    /* a memoization keyed by handle alone would answer the journal set with the catalog set's recorded success and never apply it */
    recorder.reset()

    if ensureErr := EnsureJournalMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the journal migration run to succeed, got %v", ensureErr)
    }
    if journalCount := recorder.countMatching(isJournalCreateTable); 1 != journalCount {
        t.Fatalf("expected the journal set to be applied on the already-memoized handle, got %d", journalCount)
    }
}

func TestMigrateWhileLockedReportsTheUnlockFailureBesideTheMigrationFailure(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    createRefused := errors.New("create refused")
    unlockRefused := errors.New("unlock refused")
    recorder.execHook = func(query string) error {
        if true == strings.HasPrefix(query, "CREATE TABLE IF NOT EXISTS `melody_example_v1") {
            return createRefused
        }
        if true == isMigrationLockDelete(query) {
            return unlockRefused
        }

        return nil
    }

    ensureErr := EnsureMigrated(context.Background(), database)
    if false == errors.Is(ensureErr, createRefused) || false == errors.Is(ensureErr, unlockRefused) {
        t.Fatalf("expected both the migration's and the unlock's failure reported, got %v", ensureErr)
    }
}

/* Reset is the door an operator reaches for when a volume was provisioned by an older build, so what it
   has to do is more than re-run the set: it drops the schema, drops the BOOKKEEPING with it — which is
   where an older set's rows live — and applies the schema again. The order is the assertion, because a
   reset that dropped the bookkeeping before the schema would leave the tables standing with no record of
   them. */
func TestResetDropsTheSchemaAndTheBookkeepingThenAppliesTheSchemaAgain(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if resetErr := Reset(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the reset to succeed, got %v", resetErr)
    }

    queries := recorder.recordedQueries()

    schemaDropIndex := indexOfQueryContaining(queries, "DROP TABLE IF EXISTS `melody_example_v1_category`")
    bookkeepingDropIndex := indexOfQueryContaining(queries, "DROP TABLE IF EXISTS bun_migrations")
    schemaCreateIndex := indexOfQueryContaining(queries, "CREATE TABLE IF NOT EXISTS `melody_example_v1_category`")

    if 0 > schemaDropIndex || 0 > bookkeepingDropIndex || 0 > schemaCreateIndex {
        t.Fatalf(
            "expected the reset to drop the schema (%d), drop the bookkeeping (%d) and create the schema again (%d), recorded: %v",
            schemaDropIndex,
            bookkeepingDropIndex,
            schemaCreateIndex,
            queries,
        )
    }

    if schemaDropIndex > bookkeepingDropIndex {
        t.Fatalf("expected the schema to be dropped before the bookkeeping, recorded: %v", queries)
    }

    if bookkeepingDropIndex > schemaCreateIndex {
        t.Fatalf("expected the schema to be created after the bookkeeping went, recorded: %v", queries)
    }
}

/* the memo is what would otherwise answer for a state the reset has just taken away: a resolution later in
   the same process reads "already migrated" and finds no tables. */
func TestResetClearsTheMemoForTheHandle(t *testing.T) {
    database, _ := newFakeBunDatabase()

    ensureMutex.Lock()
    migratedDatabaseList[migratedSetKey{database: database, migrationSet: Migrations}] = struct{}{}
    ensureMutex.Unlock()

    if resetErr := Reset(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the reset to succeed, got %v", resetErr)
    }

    ensureMutex.Lock()
    _, stillMigrated := migratedDatabaseList[migratedSetKey{database: database, migrationSet: Migrations}]
    ensureMutex.Unlock()

    if true == stillMigrated {
        t.Fatalf("expected the reset to clear the migrated memo for the handle")
    }
}

/* the journal is a set and a database of its own, so its reset is a door of its own; the memo is keyed by
   handle AND set, which is what keeps one from answering for the other. */
func TestResetJournalDropsAndReappliesTheJournalSchemaAlone(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    ensureMutex.Lock()
    migratedDatabaseList[migratedSetKey{database: database, migrationSet: JournalMigrations}] = struct{}{}
    ensureMutex.Unlock()

    if resetErr := ResetJournal(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the journal reset to succeed, got %v", resetErr)
    }

    queries := recorder.recordedQueries()

    dropIndex := indexOfQueryContaining(queries, "DROP TABLE IF EXISTS melody_example_v1_catalog_journal")
    createIndex := indexOfQueryContaining(queries, "CREATE TABLE IF NOT EXISTS melody_example_v1_catalog_journal")

    if 0 > dropIndex || 0 > createIndex || dropIndex > createIndex {
        t.Fatalf("expected the journal table to be dropped and created again, recorded: %v", queries)
    }

    if 0 <= indexOfQueryContaining(queries, "melody_example_v1_category") {
        t.Fatalf("expected the journal reset to leave the catalog set alone, recorded: %v", queries)
    }

    ensureMutex.Lock()
    _, stillMigrated := migratedDatabaseList[migratedSetKey{database: database, migrationSet: JournalMigrations}]
    ensureMutex.Unlock()

    if true == stillMigrated {
        t.Fatalf("expected the journal reset to clear the memo for its own set")
    }
}

func TestResetThatFailsHalfWayLeavesTheHandleToBeMigratedAgain(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    memoizationKey := migratedSetKey{database: database, migrationSet: Migrations}

    ensureMutex.Lock()
    migratedDatabaseList[memoizationKey] = struct{}{}
    ensureMutex.Unlock()
    defer func() {
        ensureMutex.Lock()
        delete(migratedDatabaseList, memoizationKey)
        ensureMutex.Unlock()
    }()

    dropRefused := errors.New("drop refused")
    recorder.execHook = func(query string) error {
        if "DROP TABLE" == query[:min(len(query), len("DROP TABLE"))] {
            return dropRefused
        }

        return nil
    }

    if resetErr := Reset(context.Background(), database); false == errors.Is(resetErr, dropRefused) {
        t.Fatalf("expected the reset to fail on the refused drop, got %v", resetErr)
    }

    ensureMutex.Lock()
    _, stillMigrated := migratedDatabaseList[memoizationKey]
    ensureMutex.Unlock()

    if true == stillMigrated {
        t.Fatalf("expected a reset that failed half way to clear the migrated memo for the handle")
    }
}

/* postgresFieldError answers Field the way pgdriver.Error does, so the classification is exercised without a server */
type postgresFieldError struct {
    fields map[byte]string
}

func (instance postgresFieldError) Error() string {
    return "ERROR: " + instance.fields['C']
}

func (instance postgresFieldError) Field(field byte) string {
    return instance.fields[field]
}

func TestInitializeMigrationBookkeepingRetriesALostCreationRace(t *testing.T) {
    for _, raceError := range []postgresFieldError{
        {fields: map[byte]string{'C': "23505", 'n': "pg_class_relname_nsp_index"}},
        {fields: map[byte]string{'C': "23505", 'n': "pg_type_typname_nsp_index"}},
        {fields: map[byte]string{'C': "42P07"}},
        {fields: map[byte]string{'C': "42710"}},
    } {
        database, recorder := newFakeBunDatabase()
        creations := 0
        recorder.execHook = func(query string) error {
            if false == strings.HasPrefix(query, "CREATE TABLE") {
                return nil
            }

            creations++
            if 1 == creations {
                return raceError
            }

            return nil
        }

        if initErr := initializeMigrationBookkeeping(context.Background(), migrate.NewMigrator(database, migrate.NewMigrations())); nil != initErr {
            t.Fatalf("expected the lost race %v to be retried, got %v", raceError.fields, initErr)
        }
        if 2 > creations {
            t.Fatalf("expected the creation to run again after the lost race %v, got %d", raceError.fields, creations)
        }
    }
}

func TestInitializeMigrationBookkeepingAnswersAnyOtherFailureAtOnce(t *testing.T) {
    for _, otherError := range []error{
        postgresFieldError{fields: map[byte]string{'C': "42501"}},
        postgresFieldError{fields: map[byte]string{'C': "23505", 'n': "an_application_index"}},
        errors.New("connection refused"),
    } {
        database, recorder := newFakeBunDatabase()
        creations := 0
        recorder.execHook = func(query string) error {
            if true == strings.HasPrefix(query, "CREATE TABLE") {
                creations++

                return otherError
            }

            return nil
        }

        initErr := initializeMigrationBookkeeping(context.Background(), migrate.NewMigrator(database, migrate.NewMigrations()))
        if nil == initErr || otherError.Error() != initErr.Error() || 1 != creations {
            t.Fatalf("expected %v answered at once, got %v after %d creations", otherError, initErr, creations)
        }
    }
}

func TestEnsureMigratedAndResetRetryABookkeepingCreationRaceTheyLost(t *testing.T) {
    for name, run := range map[string]func(ctx context.Context, database *bun.DB) error{
        "ensure": EnsureMigrated,
        "reset":  Reset,
    } {
        database, recorder := newFakeBunDatabase()
        creations := 0
        recorder.execHook = func(query string) error {
            if false == strings.HasPrefix(query, "CREATE TABLE") {
                return nil
            }

            creations++
            if 1 == creations {
                return postgresFieldError{fields: map[byte]string{'C': "42P07"}}
            }

            return nil
        }

        if runErr := run(context.Background(), database); nil != runErr {
            t.Fatalf("expected %s to retry the lost bookkeeping creation, got %v", name, runErr)
        }
    }
}

func TestInitializeMigrationBookkeepingSurvivesConcurrentCreatorsOnPostgres(t *testing.T) {
    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN is not set")
    }

    ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
    defer cancel()

    root := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
    defer root.Close()

    schemaName := fmt.Sprintf("melody_init_%d", time.Now().UnixNano())
    if _, createErr := root.ExecContext(ctx, "CREATE SCHEMA "+schemaName); nil != createErr {
        t.Fatalf("create schema: %v", createErr)
    }
    defer func() {
        cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), 5*time.Second)
        defer cancelCleanup()

        if _, dropErr := root.ExecContext(cleanupContext, "DROP SCHEMA "+schemaName+" CASCADE"); nil != dropErr {
            t.Errorf("drop schema: %v", dropErr)
        }
    }()

    const workers = 12
    databases := make([]*bun.DB, workers)
    for index := range databases {
        sqlDatabase := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
        sqlDatabase.SetMaxOpenConns(1)
        sqlDatabase.SetMaxIdleConns(1)
        if _, searchPathErr := sqlDatabase.ExecContext(ctx, "SET search_path TO "+schemaName); nil != searchPathErr {
            _ = sqlDatabase.Close()
            t.Fatalf("search path: %v", searchPathErr)
        }

        databases[index] = bun.NewDB(sqlDatabase, pgdialect.New())
        defer databases[index].Close()
    }

    start := make(chan struct{})
    results := make(chan error, workers)
    for _, database := range databases {
        go func() {
            <-start
            results <- initializeMigrationBookkeeping(ctx, migrate.NewMigrator(database, migrate.NewMigrations()))
        }()
    }
    close(start)

    for range workers {
        if initErr := <-results; nil != initErr {
            t.Errorf("expected every concurrent init to succeed, got %v", initErr)
        }
    }
}

/* only the primary key's duplicate entry means another process holds the lock; any other refusal of the lock INSERT — a missing grant here — is the database refusing this process, which no wait heals and which the unlock command would not clear */
func TestEnsureMigratedRefusesALockInsertTheDatabaseDeniesAtOnce(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    denied := error(&mysqldriver.MySQLError{Number: 1142, Message: "INSERT command denied to user 'app'@'%' for table 'bun_migration_locks'"})
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return denied
        }

        return nil
    }

    startedAt := time.Now()
    ensureErr := EnsureMigrated(context.Background(), database)
    cost := time.Since(startedAt)

    if nil == ensureErr {
        t.Fatal("expected the denied lock INSERT to refuse the resolution")
    }
    if 50*time.Millisecond < cost {
        t.Fatalf("expected the refusal at once, not after a wait, got %v", cost)
    }
    if false == strings.Contains(ensureErr.Error(), "taking the migration lock was refused by the database") {
        t.Fatalf("expected the refusal to name the lock step, got %q", ensureErr.Error())
    }
    if false == errors.Is(ensureErr, denied) {
        t.Fatalf("expected the driver's refusal to stay the cause, got %v", ensureErr)
    }
}

/* the journal twin: only the primary key's duplicate entry means another process holds the lock; any other refusal of the lock INSERT — a missing grant here — is the database refusing this process, which no wait heals and which the unlock command would not clear */
func TestEnsureJournalMigratedRefusesALockInsertTheDatabaseDeniesAtOnce(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    denied := error(postgresRefusal{sqlState: "42501"})
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return denied
        }

        return nil
    }

    startedAt := time.Now()
    ensureErr := EnsureJournalMigrated(context.Background(), database)
    cost := time.Since(startedAt)

    if nil == ensureErr {
        t.Fatal("expected the denied lock INSERT to refuse the resolution")
    }
    if 50*time.Millisecond < cost {
        t.Fatalf("expected the refusal at once, not after a wait, got %v", cost)
    }
    if false == strings.Contains(ensureErr.Error(), "taking the migration lock was refused by the database") {
        t.Fatalf("expected the refusal to name the lock step, got %q", ensureErr.Error())
    }
    if false == errors.Is(ensureErr, denied) {
        t.Fatalf("expected the driver's refusal to stay the cause, got %v", ensureErr)
    }
}

func TestEnsureMigratedRetriesATransientLockRefusalAndTakesTheLock(t *testing.T) {
    testCaseList := []struct {
        name    string
        refusal error
        times   int
    }{
        {name: "lock wait timeout", refusal: &mysqldriver.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded; try restarting transaction"}, times: 2},
        {name: "deadlock", refusal: &mysqldriver.MySQLError{Number: 1213, Message: "Deadlock found when trying to get lock; try restarting transaction"}, times: 2},
        {name: "network", refusal: &net.OpError{Op: "write", Net: "tcp", Err: errors.New("broken pipe")}, times: 2},
        /* database/sql retries a bad connection itself before answering it, so the refusal has to outlast those attempts to reach the lock wait */
        {name: "bad connection", refusal: driver.ErrBadConn, times: 4},
    }

    for _, testCase := range testCaseList {
        t.Run(testCase.name, func(t *testing.T) {
            shortenMigrationLockRetryInterval(t)

            database, recorder := newFakeBunDatabase()
            attempts := refuseLockInsertTimes(recorder, testCase.refusal, testCase.times)

            if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
                t.Fatalf("expected the lock to be taken once the refusal passed, got %v", ensureErr)
            }
            if testCase.times+1 != attempts() {
                t.Fatalf("expected %d lock attempts, got %d", testCase.times+1, attempts())
            }
            if createCount := recorder.countMatching(isExampleCreateTable); 0 == createCount {
                t.Fatal("expected the set to be applied under the lock taken on the retry")
            }
        })
    }
}

func TestEnsureMigratedRefusesATransientLockRefusalThatOutlivesTheWindow(t *testing.T) {
    previousWindow := migrationLockRetryWindow
    migrationLockRetryWindow = 0
    defer func() {
        migrationLockRetryWindow = previousWindow
    }()

    database, recorder := newFakeBunDatabase()

    refusal := error(&mysqldriver.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded; try restarting transaction"})
    refuseLockInsertTimes(recorder, refusal, 1<<30)

    ensureErr := EnsureMigrated(context.Background(), database)
    if nil == ensureErr || false == strings.Contains(ensureErr.Error(), "taking the migration lock kept failing through the retry window") {
        t.Fatalf("expected the transient refusal to be reported once the window passed, got %v", ensureErr)
    }
    if false == errors.Is(ensureErr, refusal) {
        t.Fatalf("expected the driver's refusal to stay the cause, got %v", ensureErr)
    }
}

/* the refusal is a plain error, which the fourth class refuses as the database's, so only the context class answers the context */
func TestEnsureMigratedAnswersTheContextThatEndedDuringTheLockInsert(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            cancel()

            return errors.New("the driver gave up on the statement")
        }

        return nil
    }

    ensureErr := EnsureMigrated(ctx, database)
    if false == errors.Is(ensureErr, context.Canceled) {
        t.Fatalf("expected the context's error, got %v", ensureErr)
    }
    if true == strings.Contains(ensureErr.Error(), "refused by the database") {
        t.Fatalf("expected no database refusal for an ended context, got %q", ensureErr.Error())
    }
}

func TestEnsureJournalMigratedRetriesATransientLockRefusalAndTakesTheLock(t *testing.T) {
    for _, sqlState := range []string{"40001", "40P01", "55P03"} {
        t.Run(sqlState, func(t *testing.T) {
            shortenMigrationLockRetryInterval(t)

            database, recorder := newFakeBunDatabase()
            attempts := refuseLockInsertTimes(recorder, postgresRefusal{sqlState: sqlState}, 2)

            if ensureErr := EnsureJournalMigrated(context.Background(), database); nil != ensureErr {
                t.Fatalf("expected the lock to be taken once the refusal passed, got %v", ensureErr)
            }
            if 3 != attempts() {
                t.Fatalf("expected 3 lock attempts, got %d", attempts())
            }
        })
    }
}

func TestEnsureMigrated_AHandleWaitingForItsLockDoesNotHoldAnother(t *testing.T) {
    waitingDatabase, waitingRecorder := newFakeBunDatabase()

    var waitingOnce sync.Once
    waiting := make(chan struct{})
    waitingRecorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            waitingOnce.Do(func() { close(waiting) })

            return lockRowExists()
        }

        return nil
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    waited := make(chan error, 1)
    go func() {
        waited <- EnsureMigrated(ctx, waitingDatabase)
    }()

    select {
    case <-waiting:
    case <-time.After(5 * time.Second):
        t.Fatal("the first handle never reached its lock")
    }

    otherDatabase, _ := newFakeBunDatabase()

    migrated := make(chan error, 1)
    go func() {
        migrated <- EnsureMigrated(context.Background(), otherDatabase)
    }()

    select {
    case migrateErr := <-migrated:
        if nil != migrateErr {
            t.Fatalf("expected the other handle migrated, got %v", migrateErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the other handle waited behind the first one's lock")
    }

    cancel()
    if waitErr := <-waited; false == errors.Is(waitErr, context.Canceled) {
        t.Fatalf("expected the waiting handle to end with its context, got %v", waitErr)
    }
}
