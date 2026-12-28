package migrate

import (
    "context"
    "database/sql/driver"
    "encoding/json"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun/migrate"
)

func TestRollbackCommand_RollsBackLastGroupUnderLock(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")

    runtimeInstance := newRuntimeWithDatabase(t, database)

    downCalls := 0
    migrations := newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls)

    command := NewRollbackCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if 1 != downCalls {
        t.Fatalf("expected the down migration to run once, ran %d times", downCalls)
    }

    if false == strings.Contains(rendered, "migrations rolled back successfully") {
        t.Fatalf("missing success message in %q", rendered)
    }

    lockIndex := recorder.firstIndexMatching(isLockInsert)
    markUnappliedIndex := recorder.firstIndexMatching(func(query string) bool {
        return strings.HasPrefix(query, "DELETE") &&
            mentionsMigrationsTable(query) &&
            false == strings.Contains(query, "bun_migration_locks")
    })
    unlockIndex := recorder.firstIndexMatching(isUnlockDelete)

    if 0 > lockIndex || 0 > markUnappliedIndex || 0 > unlockIndex {
        t.Fatalf("missing expected statements: %v", recorder.recordedQueries())
    }

    if false == (lockIndex < markUnappliedIndex && markUnappliedIndex < unlockIndex) {
        t.Fatalf("rollback did not run inside the migration lock: %v", recorder.recordedQueries())
    }
}

func TestRollbackCommand_AFailedRollbackNamesTheGroupItWasWalking(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")

    runtimeInstance := newRuntimeWithDatabase(t, database)

    migrations := migrate.NewMigrations()
    migrations.Add(migrate.Migration{
        Name:    "20240101000000",
        Comment: "create_users",
        Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return nil
        },
        Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return errors.New("down refused")
        },
    })

    command := NewRollbackCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil == runErr {
        t.Fatalf("expected the failing down to fail the command")
    }

    if false == strings.Contains(rendered, "ROLLBACK GROUP MIGRATIONS") {
        t.Fatalf("expected the report to name the group the failed rollback was walking, got %q", rendered)
    }

    if false == strings.Contains(rendered, "20240101000000") {
        t.Fatalf("expected the group's migration named, got %q", rendered)
    }
}

func TestRollbackCommand_TheFailedGroupCountRendersOnBothRenderings(t *testing.T) {
    newFailingRollback := func(t *testing.T) (containercontract.Runtime, *migrate.Migrations) {
        t.Helper()

        database, recorder := newFakeBunDatabase()
        recorder.queryHook = appliedMigrationRowsHook("20240101000000")

        migrations := migrate.NewMigrations()
        migrations.Add(migrate.Migration{
            Name:    "20240101000000",
            Comment: "create_users",
            Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
                return nil
            },
            Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
                return errors.New("down refused")
            },
        })

        return newRuntimeWithDatabase(t, database), migrations
    }

    textRuntime, textMigrations := newFailingRollback(t)
    rendered, textErr := runMigrationCommand(t, textRuntime, NewRollbackCommand(textMigrations, resolvedDefaultOptions), "--no-color", "--verbose")
    if nil == textErr {
        t.Fatal("expected the failing down to fail the command")
    }

    if false == strings.Contains(rendered, "1 migration in the group") {
        t.Fatalf("expected the group's count in the text block, got %q", rendered)
    }

    jsonRuntime, jsonMigrations := newFailingRollback(t)
    document, jsonErr := runMigrationCommand(t, jsonRuntime, NewRollbackCommand(jsonMigrations, resolvedDefaultOptions), "--format=json")
    if nil == jsonErr {
        t.Fatal("expected the failing down to fail the command")
    }

    decoded := struct {
        Data struct {
            Details map[string]string `json:"details"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(document), &decoded); nil != decodeErr {
        t.Fatalf("failed to decode the document: %v; rendered %q", decodeErr, document)
    }

    if "1 migration in the group" != decoded.Data.Details["status"] {
        t.Fatalf("expected the same count in the machine document, got %#v", decoded.Data.Details)
    }
}

func TestRollbackCommand_NoMigrationsWarns(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    downCalls := 0
    migrations := newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls)

    command := NewRollbackCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if 0 != downCalls {
        t.Fatalf("a never-applied migration was rolled back (%d times)", downCalls)
    }

    if false == strings.Contains(rendered, "WARNING: no migrations to rollback") {
        t.Fatalf("missing warning in %q", rendered)
    }
}

func TestRollbackCommand_FailedUnlockFailsTheCommand(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")
    recorder.execHook = func(query string) error {
        if true == isUnlockDelete(query) {
            return context.DeadlineExceeded
        }

        return nil
    }

    runtimeInstance := newRuntimeWithDatabase(t, database)

    downCalls := 0
    migrations := newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls)

    command := NewRollbackCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil == runErr {
        t.Fatal("expected the failed unlock to fail the command")
    }

    if 1 != downCalls {
        t.Fatalf("expected the rollback itself to have run once, ran %d times", downCalls)
    }

    if false == strings.Contains(rendered, "ERROR:") {
        t.Fatalf("unlock failure was not printed beside the exit code: %q", rendered)
    }
}

func TestRollbackCommand_LockFailureNamesTheRemedy(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = lockCountHook(1)
    recorder.execHook = func(query string) error {
        if true == isLockInsert(query) {
            return context.DeadlineExceeded
        }

        return nil
    }

    runtimeInstance := newRuntimeWithDatabase(t, database)

    downCalls := 0
    migrations := newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls)

    command := NewRollbackCommand(migrations, resolvedDefaultOptions)

    _, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil == runErr {
        t.Fatal("expected an error when the rollback lock cannot be taken")
    }

    if false == errors.Is(runErr, context.DeadlineExceeded) {
        t.Fatalf("the bun lock failure must survive as the cause, got %q", runErr.Error())
    }

    contextual, isContextual := runErr.(interface {
        Context() exceptioncontract.Context
    })
    if false == isContextual {
        t.Fatalf("the lock refusal carries no context at all: %q", runErr.Error())
    }

    lockContext := contextual.Context()
    for key, expected := range map[string]string{
        "locksTable":    DefaultLocksTable,
        "unlockCommand": DefaultCommandPrefix + ":unlock",
    } {
        actual, present := lockContext[key]
        if false == present {
            t.Fatalf("the lock refusal does not name %s: %v", key, lockContext)
        }

        if expected != actual {
            t.Fatalf("%s = %v, want %q", key, actual, expected)
        }
    }

    if 0 != downCalls {
        t.Fatalf("rollback ran despite the lock failure (%d times)", downCalls)
    }
}

func TestRollbackCommand_HandsItsPostureToTheMigrationsThroughTheContext(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")
    runtimeInstance := newRuntimeWithDatabase(t, database)

    carriedByTheContext := false
    migrations := migrate.NewMigrations()
    migrations.Add(migrate.Migration{
        Name:    "20240101000000",
        Comment: "create_users",
        Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return nil
        },
        Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            _, carriedByTheContext = runnerOptionsFromContext(ctx)

            return RunQueries(ctx, database, "down", "20240101000000", []Query{{Name: "drop-users", Sql: "DROP TABLE users"}}, RunnerOptions{})
        },
    })

    rendered, runErr := runMigrationCommand(t, runtimeInstance, NewRollbackCommand(migrations, resolvedDefaultOptions), "--no-color")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if false == strings.Contains(rendered, "[migration:down] 20240101000000 [1/1] executing: drop-users") {
        t.Fatalf("the per-query line did not reach the command's writer through the context: %q", rendered)
    }

    if false == carriedByTheContext {
        t.Fatal("the migration was not handed the context carrying the command's posture")
    }
}

func TestRollbackCommand_ALockRefusedByAMissingLocksTableDoesNotNameTheUnlockCommand(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    missingTable := errors.New("Error 1146 (42S02): Table 'melody.bun_migration_locks' doesn't exist")
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "bun_migration_locks") {
            return nil, nil, missingTable
        }

        return []string{}, nil, nil
    }
    recorder.execHook = func(query string) error {
        if true == isLockInsert(query) {
            return missingTable
        }

        return nil
    }

    _, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(newSingleMigrationSet("20240101000000", "create_users", nil, new(int)), resolvedDefaultOptions), "--no-color")
    if nil == runErr || false == strings.Contains(runErr.Error(), "missing or unreachable") {
        t.Fatalf("expected the missing-table refusal, got %v", runErr)
    }

    if _, namesUnlock := lockRefusalContextOf(t, runErr)["unlockCommand"]; true == namesUnlock {
        t.Fatal("expected no unlock command named for a missing locks table")
    }
}

func TestRollbackCommand_ReleasesTheLockUnderItsUnlockTimeout(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")
    remaining := unlockDeadlineRecorder(recorder)
    runtimeInstance := newRuntimeWithDatabase(t, database)

    downCalls := 0
    migrations := newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls)

    options := resolvedDefaultOptions
    options.UnlockTimeout = bound.Of(2 * time.Second)

    if _, runErr := runMigrationCommand(t, runtimeInstance, NewRollbackCommand(migrations, options), "--no-color"); nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if *remaining <= time.Second || *remaining > 2*time.Second {
        t.Fatalf("expected the unlock to run under the 2s unlock timeout, got %s left", *remaining)
    }
}

func standingMarkerHook(markers ...string) func(query string) ([]string, [][]driver.Value, error) {
    applied := appliedMigrationRowsHook("20240101000000")

    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.HasPrefix(query, "SELECT") && true == strings.Contains(query, "ranNotRecorded:") {
            rows := make([][]driver.Value, 0, len(markers))
            for _, marker := range markers {
                rows = append(rows, []driver.Value{marker})
            }

            return []string{"table_name"}, rows, nil
        }

        return applied(query)
    }
}

func TestRollbackCommand_AStandingMarkerRefusesTheRollbackUntilForce(t *testing.T) {
    for _, force := range []bool{false, true} {
        database, recorder := newFakeBunDatabase()
        recorder.queryHook = standingMarkerHook("ranNotRecorded:bun_migrations:20240102000000")

        downCalls := 0
        arguments := []string{"--no-color"}
        if true == force {
            arguments = append(arguments, "--"+MigrateForceFlagName)
        }

        _, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls), resolvedDefaultOptions), arguments...)

        if false == force {
            var exceptionErr *exception.Error
            if nil == runErr || 0 != downCalls || false == errors.As(runErr, &exceptionErr) || MigrateForceFlagName != exceptionErr.Context()["flag"] || "[20240102000000]" != fmt.Sprint(exceptionErr.Context()["migrations"]) {
                t.Fatalf("expected the rollback refused before any Down naming the migration and the flag, got %v, %d Downs", runErr, downCalls)
            }

            if 0 > recorder.firstIndexMatching(isUnlockDelete) {
                t.Fatalf("expected the lock released after the refusal: %v", recorder.recordedQueries())
            }

            continue
        }

        if nil != runErr || 1 != downCalls {
            t.Fatalf("expected --force to clear the marker and roll back, got %v, %d Downs", runErr, downCalls)
        }
    }
}

func TestRollbackCommand_ADownWhoseUnmarkFailedLeavesItsMarker(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")
    recorder.execHook = func(query string) error {
        if true == strings.HasPrefix(query, "DELETE") && true == mentionsMigrationsTable(query) {
            return errors.New("Error 1205 (HY000): Lock wait timeout exceeded")
        }

        return nil
    }

    downCalls := 0
    rendered, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls), resolvedDefaultOptions), "--no-color")
    if nil == runErr || 1 != downCalls {
        t.Fatalf("expected the rollback to fail after its Down, got %v and %d Downs", runErr, downCalls)
    }

    if false == strings.Contains(rendered, "20240101000000 was rolled back but its row stayed in bun_migrations") {
        t.Fatalf("expected the warning naming the migration, got %q", rendered)
    }

    if 0 > recorder.firstIndexMatching(func(query string) bool {
        return true == isLockInsert(query) && true == strings.Contains(query, "rolledBackStillRecorded:bun_migrations:20240101000000")
    }) {
        t.Fatalf("expected the marker written, got %v", recorder.recordedQueries())
    }
}

func TestRollbackCommand_AnUnmarkFailureWhoseStatusReadFailsStillWarns(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    unmarkFailed := false
    appliedRows := appliedMigrationRowsHook("20240101000000")
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == unmarkFailed && true == strings.HasPrefix(query, "SELECT") && true == mentionsMigrationsTable(query) {
            return nil, nil, errors.New("driver: bad connection")
        }

        return appliedRows(query)
    }
    recorder.execHook = func(query string) error {
        if true == strings.HasPrefix(query, "DELETE") && true == mentionsMigrationsTable(query) {
            unmarkFailed = true

            return errors.New("driver: bad connection")
        }

        return nil
    }

    downCalls := 0
    rendered, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls), resolvedDefaultOptions), "--no-color")
    if nil == runErr || 1 != downCalls {
        t.Fatalf("expected the rollback to fail after its Down, got %v and %d Downs", runErr, downCalls)
    }

    if false == strings.Contains(rendered, "ROLLED BACK BUT POSSIBLY STILL RECORDED") || false == strings.Contains(rendered, "do not roll back again before checking bun_migrations") {
        t.Fatalf("expected the warning naming the group, got %q", rendered)
    }
}

func TestRollbackCommand_AFailedDownWritesNoMarker(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")

    migrations := migrate.NewMigrations()
    migrations.Add(migrate.Migration{
        Name: "20240101000000",
        Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return nil
        },
        Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return errors.New("the down failed")
        },
    })

    if _, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(migrations, resolvedDefaultOptions), "--no-color"); nil == runErr {
        t.Fatal("expected the failed Down to fail the rollback")
    }

    if 0 <= recorder.firstIndexMatching(func(query string) bool { return true == strings.Contains(query, "rolledBackStillRecorded:") && true == isLockInsert(query) }) {
        t.Fatalf("expected no marker for a Down that failed, got %v", recorder.recordedQueries())
    }
}

/* the DELETE of the last migration's row lands and only its answer is lost */
func TestRollbackCommand_AnUnmarkThatLandedDoesNotBlameTheMigrationBelowIt(t *testing.T) {
    const first = "20240101000000"
    const second = "20240202000000"

    database, recorder := newFakeBunDatabase()
    unmarkLanded := false
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == unmarkLanded {
            return appliedMigrationRowsHook(first)(query)
        }

        return appliedMigrationRowsHook(first, second)(query)
    }
    recorder.execHook = func(query string) error {
        if true == strings.HasPrefix(query, "DELETE") && true == mentionsMigrationsTable(query) {
            unmarkLanded = true

            return errors.New("invalid connection")
        }

        return nil
    }

    downCalls := map[string]int{}
    migrations := migrate.NewMigrations()
    for _, name := range []string{first, second} {
        migrations.Add(migrate.Migration{
            Name: name,
            Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
                return nil
            },
            Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
                downCalls[migration.Name]++

                return nil
            },
        })
    }

    rendered, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(migrations, resolvedDefaultOptions), "--no-color")
    if nil == runErr {
        t.Fatal("expected the lost answer to fail the rollback")
    }

    if 1 != downCalls[second] || 0 != downCalls[first] {
        t.Fatalf("expected the second migration's Down alone, got %v", downCalls)
    }

    if true == strings.Contains(rendered, first+" was rolled back but its row stayed") {
        t.Fatalf("the command names %s, whose Down never ran, as rolled back:\n%s", first, rendered)
    }
}

func unregisteredLaterGroupHook(query string) ([]string, [][]driver.Value, error) {
    if true == strings.HasPrefix(query, "SELECT") && true == mentionsMigrationsTable(query) {
        return []string{"id", "name", "group_id", "migrated_at"}, [][]driver.Value{
            {int64(1), "20240101000000", int64(1), time.Now().UTC()},
            {int64(2), "20250101000000", int64(2), time.Now().UTC()},
        }, nil
    }

    return []string{}, nil, nil
}

func TestRollbackCommand_RefusesALastGroupTheBinaryDoesNotRegister(t *testing.T) {
    for _, scenario := range []struct {
        name      string
        arguments []string
        downCalls int
    }{
        {"without the force flag", []string{"--no-color"}, 0},
        {"under the force flag", []string{"--no-color", "--force"}, 1},
    } {
        t.Run(scenario.name, func(t *testing.T) {
            database, recorder := newFakeBunDatabase()
            recorder.queryHook = unregisteredLaterGroupHook
            downCalls := 0
            migrations := newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls)

            rendered, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(migrations, resolvedDefaultOptions), scenario.arguments...)
            if scenario.downCalls != downCalls || (0 == scenario.downCalls) != (nil != runErr) {
                t.Fatalf("expected %d Down, got %d, %v, %s", scenario.downCalls, downCalls, runErr, rendered)
            }

            if 1 == scenario.downCalls && false == strings.Contains(rendered, "20250101000000") {
                t.Fatalf("expected the migration left applied named, got %s", rendered)
            }
        })
    }
}

func TestStatusCommand_NamesAnAppliedMigrationTheBinaryDoesNotRegister(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = unregisteredLaterGroupHook
    downCalls := 0

    rendered, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewStatusCommand(newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls), resolvedDefaultOptions), "--no-color")
    if nil != runErr || false == strings.Contains(rendered, "20250101000000") {
        t.Fatalf("expected the migration named, got %v, %s", runErr, rendered)
    }
}

func TestRollbackCommand_OneRefusalNamesTheLaterGroupAndTheStandingMarker(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    markerHook := standingMarkerHook("ranNotRecorded:bun_migrations:20250101000001")
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.HasPrefix(query, "SELECT") && true == strings.Contains(query, "LIKE") {
            return markerHook(query)
        }

        return unregisteredLaterGroupHook(query)
    }

    downCalls := 0
    _, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewRollbackCommand(newSingleMigrationSet("20240101000000", "create_users", nil, &downCalls), resolvedDefaultOptions), "--no-color")
    if nil == runErr || 0 != downCalls || false == strings.Contains(runErr.Error(), "does not register") || false == strings.Contains(runErr.Error(), "20250101000001") {
        t.Fatalf("expected one refusal naming both, got %v", runErr)
    }
}
