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
    "github.com/precision-soft/melody/v4/exception"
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

    if createCount := recorder.countMatching(isExampleCreateTable); 10 != createCount {
        t.Fatalf("expected the eight tables and the fingerprint table to be created, got %d", createCount)
    }
}

func TestEnsureMigratedRunsOncePerHandle(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the migration run to succeed, got %v", ensureErr)
    }

    if createCount := recorder.countMatching(isExampleCreateTable); 10 != createCount {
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

    var refusal *exception.Error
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

    recorder.reset()
    recorder.execHook = nil

    if retryErr := EnsureMigrated(context.Background(), database); nil != retryErr {
        t.Fatalf("expected the retried resolution to succeed, got %v", retryErr)
    }
    if createCount := recorder.countMatching(isExampleCreateTable); 10 != createCount {
        t.Fatalf("expected the retried resolution to migrate, got %d creates", createCount)
    }
}

func TestEnsureMigratedReleasesTheLockOnACancelledContext(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    cancellableContext, cancel := context.WithCancel(context.Background())
    defer cancel()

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
    if createCount := recorder.countMatching(isExampleCreateTable); 10 != createCount {
        t.Fatalf("expected the set to be applied exactly once, got %d creates", createCount)
    }
}

func TestEnsureMigratedCreatesTheJournalTableWithTheCatalogue(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the migration run to succeed, got %v", ensureErr)
    }

    if journalCount := recorder.countMatching(isJournalCreateTable); 1 != journalCount {
        t.Fatalf("expected the journal table to be created by the single set, got %d", journalCount)
    }
}

func TestEnsureMigratedReportsAFailedUnlockAsTheVerdict(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    unlockRefused := errors.New("the delete could not run")
    recorder.execHook = func(query string) error {
        if true == isMigrationLockDelete(query) {
            return unlockRefused
        }

        return nil
    }

    ensureErr := EnsureMigrated(context.Background(), database)
    if nil == ensureErr {
        t.Fatal("expected the failed release to become the verdict")
    }

    var refusal *exception.Error
    if false == errors.As(ensureErr, &refusal) {
        t.Fatalf("expected a melody exception, got %T", ensureErr)
    }
    if migrationLocksTable != refusal.Context()["locksTable"] {
        t.Fatalf("expected the refusal to name the locks table, got %v", refusal.Context())
    }
    if migrationUnlockCommand != refusal.Context()["unlockCommand"] {
        t.Fatalf("expected the refusal to name the unlock command, got %v", refusal.Context())
    }
    if false == errors.Is(ensureErr, unlockRefused) {
        t.Fatal("expected the release failure to stay reachable as the cause")
    }

    if createCount := recorder.countMatching(isExampleCreateTable); 10 != createCount {
        t.Fatalf("expected the set to have been applied before the release failed, got %d creates", createCount)
    }

    recorder.reset()
    recorder.execHook = nil

    if retryErr := EnsureMigrated(context.Background(), database); nil != retryErr {
        t.Fatalf("expected the retried resolution to succeed, got %v", retryErr)
    }
}

func TestEnsureMigratedCreatesTheTwoFactorTableWithTheCatalogue(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the migration run to succeed, got %v", ensureErr)
    }

    if twoFactorCount := recorder.countMatching(isTwoFactorCreateTable); 1 != twoFactorCount {
        t.Fatalf("expected the two-factor table to be created by the single set, got %d", twoFactorCount)
    }
}

func TestEnsureMigratedAnswersARememberedRefusalWithoutWaitingAgain(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    previousWindow := migrationLockRetryWindow
    migrationLockRetryWindow = 150 * time.Millisecond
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

    startedAt := time.Now()
    firstErr := EnsureMigrated(context.Background(), database)
    firstCost := time.Since(startedAt)

    if nil == firstErr {
        t.Fatal("expected the held lock to refuse the first resolution")
    }
    if migrationLockRetryWindow > firstCost {
        t.Fatalf("expected the first resolution to wait out the window, got %v", firstCost)
    }

    startedAt = time.Now()
    secondErr := EnsureMigrated(context.Background(), database)
    secondCost := time.Since(startedAt)

    if secondErr != firstErr {
        t.Fatalf("expected the remembered refusal itself, got %v", secondErr)
    }
    if migrationLockRetryWindow <= secondCost {
        t.Fatalf("expected the second resolution to be answered without waiting again, got %v", secondCost)
    }
}

func TestEnsureMigratedForgetsTheRefusalOnceItsWindowHasPassed(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    previousWindow := migrationLockRetryWindow
    migrationLockRetryWindow = 50 * time.Millisecond
    defer func() {
        migrationLockRetryWindow = previousWindow
    }()

    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return lockRowExists()
        }

        return nil
    }

    if firstErr := EnsureMigrated(context.Background(), database); nil == firstErr {
        t.Fatal("expected the held lock to refuse the first resolution")
    }

    time.Sleep(2 * migrationLockRetryWindow)

    recorder.reset()
    recorder.execHook = nil

    if healedErr := EnsureMigrated(context.Background(), database); nil != healedErr {
        t.Fatalf("expected the resolution after the window to try the database again, got %v", healedErr)
    }
    if createCount := recorder.countMatching(isExampleCreateTable); 10 != createCount {
        t.Fatalf("expected the healed resolution to migrate, got %d creates", createCount)
    }
}

func TestResetDropsTheSchemaAndTheBookkeepingThenAppliesTheSchemaAgain(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if resetErr := Reset(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the reset to succeed, got %v", resetErr)
    }

    queries := recorder.recordedQueries()

    schemaDropIndex := indexOfQueryContaining(queries, "DROP TABLE IF EXISTS `melody_example_v4_category`")
    bookkeepingDropIndex := max(indexOfQueryContaining(queries, "TRUNCATE TABLE bun_migrations"), indexOfQueryContaining(queries, "DELETE FROM bun_migrations"))
    schemaCreateIndex := indexOfQueryContaining(queries, "CREATE TABLE IF NOT EXISTS `melody_example_v4_category`")

    lockIndex, unlockIndex := -1, -1
    for position, query := range queries {
        if -1 == lockIndex && true == isMigrationLockInsert(query) {
            lockIndex = position
        }
        if true == isMigrationLockDelete(query) {
            unlockIndex = position
        }
    }
    if 0 > lockIndex || lockIndex > schemaDropIndex || unlockIndex < schemaCreateIndex {
        t.Fatalf("expected the reset to hold the migration lock from before the drop to after the create (%d, %d), recorded: %v", lockIndex, unlockIndex, queries)
    }
    if 0 <= indexOfQueryContaining(queries, "DROP TABLE IF EXISTS bun_migration_locks") {
        t.Fatalf("expected the reset to keep the lock table and the lock it holds, recorded: %v", queries)
    }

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

func TestResetRefusesWhileAnotherProcessHoldsTheMigrationLockAndDropsNothing(t *testing.T) {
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

    resetErr := Reset(context.Background(), database)
    if false == errors.Is(resetErr, lockHeld) {
        t.Fatalf("expected the held lock to refuse the reset, got %v", resetErr)
    }

    var refusal *exception.Error
    if false == errors.As(resetErr, &refusal) || migrationUnlockCommand != refusal.Context()["unlockCommand"] {
        t.Fatalf("expected the refusal to name the unlock command, got %v", resetErr)
    }

    if 0 <= indexOfQueryContaining(recorder.recordedQueries(), "DROP TABLE") {
        t.Fatalf("expected nothing dropped beside the lock holder, recorded: %v", recorder.recordedQueries())
    }
}

func TestMigrateWhileLockedReportsTheUnlockFailureBesideTheMigrationFailure(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    createRefused := errors.New("create refused")
    unlockRefused := errors.New("unlock refused")
    recorder.execHook = func(query string) error {
        if true == strings.HasPrefix(query, "CREATE TABLE IF NOT EXISTS `melody_example_v4") {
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

func TestResetClearsTheMemoForTheHandle(t *testing.T) {
    database, _ := newFakeBunDatabase()
    memoizationKey := migratedSetKey{database: database, migrationSet: Migrations}

    ensureMutex.Lock()
    migratedDatabaseList[memoizationKey] = struct{}{}
    refusedDatabaseList[memoizationKey] = refusedMigrationAttempt{refusal: context.Canceled, refusedAt: time.Now()}
    ensureMutex.Unlock()

    if resetErr := Reset(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the reset to succeed, got %v", resetErr)
    }

    ensureMutex.Lock()
    _, stillMigrated := migratedDatabaseList[memoizationKey]
    _, stillRefused := refusedDatabaseList[memoizationKey]
    ensureMutex.Unlock()

    if true == stillMigrated {
        t.Fatalf("expected the reset to clear the migrated memo for the handle")
    }
    if true == stillRefused {
        t.Fatalf("expected the reset to clear the refusal memo for the handle")
    }
}

func TestTheMemoDoesNotLetOneSetAnswerForTheOther(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    defer func() {
        ensureMutex.Lock()
        delete(migratedDatabaseList, migratedSetKey{database: database, migrationSet: Migrations})
        delete(migratedDatabaseList, migratedSetKey{database: database, migrationSet: ArchiveMigrations})
        ensureMutex.Unlock()
    }()

    if catalogErr := EnsureMigrated(context.Background(), database); nil != catalogErr {
        t.Fatalf("catalogue set: %v", catalogErr)
    }

    recorder.reset()

    if archiveErr := EnsureArchiveMigrated(context.Background(), database); nil != archiveErr {
        t.Fatalf("archive set: %v", archiveErr)
    }

    sawArchiveTable := 0 < recorder.countMatching(func(query string) bool {
        return strings.Contains(query, CatalogReadingTableName)
    })

    if false == sawArchiveTable {
        t.Fatalf("the archive set did not run over a handle the catalogue set had already migrated: the memo let one set answer for the other")
    }
}

func TestEnsureArchiveMigratedNamesTheArchiveSetAndTheStepOverADatabaseThatRefuses(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    refusal := errors.New("ERROR: permission denied for schema public (SQLSTATE 42501)")
    recorder.execHook = func(query string) error {
        if true == strings.Contains(query, "CREATE TABLE") && true == strings.Contains(query, "bun_migrations") {
            return refusal
        }

        return nil
    }

    ensureErr := EnsureArchiveMigrated(context.Background(), database)
    if nil == ensureErr {
        t.Fatal("expected the refused init to fail the resolution")
    }

    if false == strings.Contains(ensureErr.Error(), "initialising the bookkeeping did not complete on the archive set") {
        t.Fatalf("expected the failure to name the archive set and the step, got %q", ensureErr.Error())
    }

    if false == errors.Is(ensureErr, refusal) {
        t.Fatalf("expected the driver's refusal to stay the cause, got %v", ensureErr)
    }

    if "archive" != exception.LogContext(ensureErr, exception.LogContextOptions{})["set"] || "db:archive:unlock" != exception.LogContext(ensureErr, exception.LogContextOptions{})["unlockCommand"] {
        t.Fatalf("expected the context to carry the set and its unlock command, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
    }
}

func TestMigrationStepFailureLeavesAnOwnExceptionUntouched(t *testing.T) {
    own := exception.NewError("migration: the migration lock is held", nil, nil)

    if own != migrationStepFailure("archive", "applying the set", "db:archive:unlock", own) {
        t.Fatal("expected the application's own exception to be handed back unwrapped")
    }
}

func TestEnsureMigratedNamesTheSetWhenTheLockWaitIsCancelled(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return lockRowExists()
        }

        return nil
    }
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == isMigrationStatusSelect(query) {
            columns, rows := pendingStatusRows()

            return columns, rows, nil
        }

        return []string{}, nil, nil
    }

    ctx, cancel := context.WithCancel(context.Background())
    go func() {
        time.Sleep(50 * time.Millisecond)
        cancel()
    }()

    ensureErr := EnsureMigrated(ctx, database)
    if nil == ensureErr {
        t.Fatal("expected the cancelled wait to refuse")
    }

    if false == errors.Is(ensureErr, context.Canceled) {
        t.Fatalf("expected the cancellation to stay the cause, got %v", ensureErr)
    }

    var ownException *exception.Error
    if false == errors.As(ensureErr, &ownException) {
        t.Fatalf("expected the application's own exception around the cancellation, got %T: %v", ensureErr, ensureErr)
    }

    if "waiting for the migration lock" != exception.LogContext(ensureErr, exception.LogContextOptions{})["step"] {
        t.Fatalf("expected the step named, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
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

func TestEnsureMigratedRefusesALockInsertTheDatabaseDeniesAtOnce(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    denied := &mysqldriver.MySQLError{Number: 1142, Message: "INSERT command denied to user 'app'@'%' for table 'bun_migration_locks'"}
    lockInsertCount := 0
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            lockInsertCount++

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
    /* counted rather than timed: a retry of the denied INSERT is the defect, and the clock only bounds a wait for the whole window */
    if 1 != lockInsertCount {
        t.Fatalf("expected the denied lock INSERT tried once, got %d", lockInsertCount)
    }
    if migrationLockRetryWindow/2 < cost {
        t.Fatalf("expected the refusal at once, not after the retry window, got %v", cost)
    }
    if "taking the migration lock" != exception.LogContext(ensureErr, exception.LogContextOptions{})["step"] {
        t.Fatalf("expected the step named, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
    }
    if _, namesTheLocksTable := exception.LogContext(ensureErr, exception.LogContextOptions{})["locksTable"]; true == namesTheLocksTable {
        t.Fatalf("expected no held-lock refusal, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
    }
    if false == errors.Is(ensureErr, denied) {
        t.Fatalf("expected the driver's refusal to stay the cause, got %v", ensureErr)
    }
}

func TestEnsureArchiveMigratedRefusesALockInsertTheDatabaseDeniesAtOnce(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    denied := postgresRefusal{sqlState: "42501"}
    lockInsertCount := 0
    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            lockInsertCount++

            return denied
        }

        return nil
    }

    startedAt := time.Now()
    ensureErr := EnsureArchiveMigrated(context.Background(), database)
    cost := time.Since(startedAt)

    if nil == ensureErr {
        t.Fatal("expected the denied lock INSERT to refuse the resolution")
    }
    /* counted rather than timed: a retry of the denied INSERT is the defect, and the clock only bounds a wait for the whole window */
    if 1 != lockInsertCount {
        t.Fatalf("expected the denied lock INSERT tried once, got %d", lockInsertCount)
    }
    if migrationLockRetryWindow/2 < cost {
        t.Fatalf("expected the refusal at once, not after the retry window, got %v", cost)
    }
    if "taking the migration lock" != exception.LogContext(ensureErr, exception.LogContextOptions{})["step"] || "archive" != exception.LogContext(ensureErr, exception.LogContextOptions{})["set"] {
        t.Fatalf("expected the archive set and the step named, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
    }
}

func TestEnsureArchiveMigratedWaitsForALockRowThatExists(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    previousWindow := migrationLockRetryWindow
    migrationLockRetryWindow = 0
    defer func() {
        migrationLockRetryWindow = previousWindow
    }()

    recorder.execHook = func(query string) error {
        if true == isMigrationLockInsert(query) {
            return postgresRefusal{sqlState: "23505"}
        }

        return nil
    }

    ensureErr := EnsureArchiveMigrated(context.Background(), database)
    if nil == ensureErr {
        t.Fatal("expected the held lock to refuse once the window is spent")
    }
    if migrationLocksTable != exception.LogContext(ensureErr, exception.LogContextOptions{})["locksTable"] {
        t.Fatalf("expected the held-lock refusal naming the locks table, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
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
    if nil == ensureErr || "taking the migration lock through the retry window" != exception.LogContext(ensureErr, exception.LogContextOptions{})["step"] {
        t.Fatalf("expected the transient refusal to be reported once the window passed, got %v", ensureErr)
    }
    if _, namesTheLocksTable := exception.LogContext(ensureErr, exception.LogContextOptions{})["locksTable"]; true == namesTheLocksTable {
        t.Fatalf("expected no held-lock refusal, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
    }
    if false == errors.Is(ensureErr, refusal) {
        t.Fatalf("expected the driver's refusal to stay the cause, got %v", ensureErr)
    }
}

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
    if "waiting for the migration lock" != exception.LogContext(ensureErr, exception.LogContextOptions{})["step"] {
        t.Fatalf("expected the ended context wrapped as the wait, not refused as the lock step, got %v", exception.LogContext(ensureErr, exception.LogContextOptions{}))
    }
}

func TestEnsureArchiveMigratedRetriesATransientLockRefusalAndTakesTheLock(t *testing.T) {
    for _, sqlState := range []string{"40001", "40P01", "55P03"} {
        t.Run(sqlState, func(t *testing.T) {
            shortenMigrationLockRetryInterval(t)

            database, recorder := newFakeBunDatabase()
            attempts := refuseLockInsertTimes(recorder, postgresRefusal{sqlState: sqlState}, 2)

            if ensureErr := EnsureArchiveMigrated(context.Background(), database); nil != ensureErr {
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
    waitingRecorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == isMigrationStatusSelect(query) {
            columns, rows := pendingStatusRows()

            return columns, rows, nil
        }

        return []string{}, nil, nil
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

func TestEnsureMigratedWaitsForAResetInProgressInsteadOfReadingItsBookkeeping(t *testing.T) {
    shortenMigrationLockRetryInterval(t)

    database, recorder := newFakeBunDatabase()

    attempts := refuseLockInsertTimes(recorder, lockRowExists(), 3)
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == isResetMarkerSelect(query) {
            if 3 >= attempts() {
                columns, rows := resetMarkerRows(1)

                return columns, rows, nil
            }

            columns, rows := resetMarkerRows(0)

            return columns, rows, nil
        }

        if true == isMigrationStatusSelect(query) {
            columns, rows := appliedStatusRows()

            return columns, rows, nil
        }

        return []string{}, nil, nil
    }

    if ensureErr := EnsureMigrated(context.Background(), database); nil != ensureErr {
        t.Fatalf("expected the resolution to wait out the reset and pass, got %v", ensureErr)
    }

    if 4 != attempts() {
        t.Fatalf("expected the half-truncated bookkeeping never read as current while the reset stood, the lock asked %d times", attempts())
    }

    if 1 != recorder.countMatching(isMigrationLockDelete) {
        t.Fatal("expected the lock the resolution finally took to be released")
    }
}

func TestEnsureMigratedRefusesAResetThatOutlivesTheWindowNamingTheUnlockAndTheResetCommands(t *testing.T) {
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
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == isResetMarkerSelect(query) {
            columns, rows := resetMarkerRows(1)

            return columns, rows, nil
        }

        if true == isMigrationStatusSelect(query) {
            columns, rows := appliedStatusRows()

            return columns, rows, nil
        }

        return []string{}, nil, nil
    }

    ensureErr := EnsureMigrated(context.Background(), database)

    var refusal *exception.Error
    if false == errors.As(ensureErr, &refusal) {
        t.Fatalf("expected a crashed reset's lock refused once the window passed, got %v", ensureErr)
    }
    if migrationUnlockCommand != refusal.Context()["unlockCommand"] || resetCommand != refusal.Context()["resetCommand"] {
        t.Fatalf("expected the refusal to name the unlock and the reset commands, got %v", refusal.Context())
    }
    if false == errors.Is(ensureErr, lockHeld) {
        t.Fatal("expected the bun lock error to stay reachable as the cause")
    }
}

func TestEnsureMigratedRefusesAMarkerUnderAFreeLockNamingTheResetCommand(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == isResetMarkerSelect(query) {
            columns, rows := resetMarkerRows(1)

            return columns, rows, nil
        }

        if true == isMigrationStatusSelect(query) {
            columns, rows := pendingStatusRows()

            return columns, rows, nil
        }

        return []string{}, nil, nil
    }

    ensureErr := EnsureMigrated(context.Background(), database)

    var refusal *exception.Error
    if false == errors.As(ensureErr, &refusal) || resetCommand != refusal.Context()["resetCommand"] {
        t.Fatalf("expected an unfinished reset refused naming the reset command, got %v", ensureErr)
    }

    if createCount := recorder.countMatching(isExampleCreateTable); 0 != createCount {
        t.Fatalf("expected nothing migrated over an unfinished reset, got %d creates", createCount)
    }

    if 1 != recorder.countMatching(isMigrationLockDelete) {
        t.Fatal("expected the lock released")
    }
}

func TestResetHoldsItsMarkerFromBeforeTheFirstDropUntilTheSchemaIsBackAndRemovesItBeforeTheLock(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    if resetErr := Reset(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the reset to succeed, got %v", resetErr)
    }

    queries := recorder.recordedQueries()

    lockIndex, markerIndex, markerRemovedIndex, unlockIndex := -1, -1, -1, -1
    for position, query := range queries {
        switch {
        case true == isResetMarkerInsert(query):
            markerIndex = position
        case true == isMigrationLockInsert(query) && -1 == lockIndex:
            lockIndex = position
        case true == isResetMarkerDelete(query):
            markerRemovedIndex = position
        case true == isMigrationLockDelete(query):
            unlockIndex = position
        }
    }

    schemaDropIndex := indexOfQueryContaining(queries, "DROP TABLE IF EXISTS `melody_example_v4_category`")
    schemaCreateIndex := indexOfQueryContaining(queries, "CREATE TABLE IF NOT EXISTS `melody_example_v4_category`")

    if false == (0 <= lockIndex && lockIndex < markerIndex && markerIndex < schemaDropIndex && schemaCreateIndex < markerRemovedIndex && markerRemovedIndex < unlockIndex) {
        t.Fatalf("expected lock < marker < drop and create < marker removed < unlock, got %d %d %d %d %d %d: %v", lockIndex, markerIndex, schemaDropIndex, schemaCreateIndex, markerRemovedIndex, unlockIndex, queries)
    }
}

func TestResetThatFailsKeepsItsMarkerAndReleasesTheLock(t *testing.T) {
    for _, failingPrefix := range []string{"DROP TABLE", "TRUNCATE TABLE bun_migrations", "DELETE FROM bun_migrations", "CREATE TABLE IF NOT EXISTS `melody_example_v4_category`"} {
        database, recorder := newFakeBunDatabase()

        stepRefused := errors.New("step refused")
        recorder.execHook = func(query string) error {
            if true == strings.HasPrefix(query, failingPrefix) {
                return stepRefused
            }

            return nil
        }

        resetErr := Reset(context.Background(), database)
        if nil == resetErr && 0 == indexOfQueryContaining(recorder.recordedQueries(), failingPrefix)+1 {
            continue
        }
        if false == errors.Is(resetErr, stepRefused) {
            t.Fatalf("%s: expected the reset to fail on the refused step, got %v", failingPrefix, resetErr)
        }

        if 0 != recorder.countMatching(isResetMarkerDelete) {
            t.Fatalf("%s: expected the marker kept by a reset that failed half way", failingPrefix)
        }

        if 1 != recorder.countMatching(isMigrationLockDelete) {
            t.Fatalf("%s: expected the migration lock released", failingPrefix)
        }
    }
}

func TestResetTakesOverTheMarkerACrashedResetLeftAndRemovesIt(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    recorder.execHook = func(query string) error {
        if true == isResetMarkerInsert(query) {
            return lockRowExists()
        }

        return nil
    }

    if resetErr := Reset(context.Background(), database); nil != resetErr {
        t.Fatalf("expected the reset to finish over a marker a crashed one left, got %v", resetErr)
    }

    if 1 != recorder.countMatching(isResetMarkerDelete) {
        t.Fatal("expected the marker removed once the schema is back")
    }
}

func TestResetWithRunsItsAfterMigrateStepOnceTheSchemaIsBackAndBeforeTheMarkerAndTheLockGo(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    stepQuery := "DELETE FROM `melody_example_v4_after_migrate_probe`"
    resetErr := ResetWith(context.Background(), database, ResetSteps{
        AfterMigrate: func() error {
            _, execErr := database.ExecContext(context.Background(), stepQuery)

            return execErr
        },
    })
    if nil != resetErr {
        t.Fatalf("expected the reset to succeed, got %v", resetErr)
    }

    queries := recorder.recordedQueries()

    markerRemovedIndex, unlockIndex := -1, -1
    for position, query := range queries {
        switch {
        case true == isResetMarkerDelete(query):
            markerRemovedIndex = position
        case true == isMigrationLockDelete(query):
            unlockIndex = position
        }
    }

    schemaCreateIndex := indexOfQueryContaining(queries, "CREATE TABLE IF NOT EXISTS `melody_example_v4_category`")
    stepIndex := indexOfQueryContaining(queries, stepQuery)

    if false == (0 <= schemaCreateIndex && schemaCreateIndex < stepIndex && stepIndex < markerRemovedIndex && markerRemovedIndex < unlockIndex) {
        t.Fatalf("expected create < after-migrate step < marker removed < unlock, got %d %d %d %d: %v", schemaCreateIndex, stepIndex, markerRemovedIndex, unlockIndex, queries)
    }
}

func TestResetWithWhoseAfterMigrateStepFailsKeepsItsMarkerAndReleasesTheLock(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    stepRefused := errors.New("the reseed was refused")
    resetErr := ResetWith(context.Background(), database, ResetSteps{
        AfterMigrate: func() error {
            return stepRefused
        },
    })
    if false == errors.Is(resetErr, stepRefused) {
        t.Fatalf("expected the step's failure, got %v", resetErr)
    }

    if 0 != recorder.countMatching(isResetMarkerDelete) {
        t.Fatal("expected the marker kept by a reset whose rows were not written")
    }

    if 1 != recorder.countMatching(isMigrationLockDelete) {
        t.Fatal("expected the migration lock released")
    }
}
