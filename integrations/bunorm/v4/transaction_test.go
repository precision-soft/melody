package bunorm

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "os"
    "reflect"
    "runtime"
    "strings"
    "testing"
    "time"

    _ "github.com/go-sql-driver/mysql"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    "github.com/precision-soft/melody/integrations/bunorm/v4/internal/transactioncontext"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func execThroughExecutor(t *testing.T, runtimeInstance containercontract.Runtime, database *bun.DB, statement string) {
    t.Helper()

    if _, execErr := Executor(runtimeInstance, database).ExecContext(runtimeInstance.Context(), statement); nil != execErr {
        t.Fatalf("exec %s: %v", statement, execErr)
    }
}

func expectJournal(t *testing.T, journal *recordingTransactionJournal, want []string) {
    t.Helper()

    if got := journal.recorded(); false == reflect.DeepEqual(want, got) {
        t.Fatalf("journal = %q, want %q", got, want)
    }
}

func TestRunInTransaction_CommitsOnNilAndRollsBackOnAnError(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    commitErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        execThroughExecutor(t, transactionRuntime, database, "INSERT committed")

        return nil
    })
    if nil != commitErr {
        t.Fatalf("expected the unit committed, got: %v", commitErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT committed", "commit"})

    rollbackDatabase, rollbackJournal := newRecordingTransactionDatabase()
    unitErr := errors.New("the unit refused")

    runErr := RunInTransaction(testRuntime(), rollbackDatabase, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        execThroughExecutor(t, transactionRuntime, rollbackDatabase, "INSERT rolled back")

        return unitErr
    })
    if unitErr != runErr {
        t.Fatalf("expected the unit's own error, got: %v", runErr)
    }

    expectJournal(t, rollbackJournal, []string{"begin", "exec INSERT rolled back", "rollback"})
}

type typedNilUnitError struct{}

func (instance *typedNilUnitError) Error() string {
    return "a typed nil carries no message"
}

func TestRunInTransaction_ATypedNilIsNoErrorAndCommits(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    typedNilUnit := func(transactionRuntime containercontract.Runtime) error {
        execThroughExecutor(t, transactionRuntime, database, "INSERT")
        var unitErr *typedNilUnitError

        return unitErr
    }

    if runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, typedNilUnit); nil != runErr {
        t.Fatalf("expected a plain nil, got %T", runErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT", "commit"})

    joinedErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(outerRuntime containercontract.Runtime) error {
        if innerErr := RunInTransaction(outerRuntime, database, TransactionOptions{}, typedNilUnit); nil != innerErr {
            t.Fatalf("expected the joined call to answer a plain nil, got %T", innerErr)
        }

        return nil
    })
    if nil != joinedErr {
        t.Fatalf("expected the outer unit committed, got %v", joinedErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT", "commit", "begin", "exec INSERT", "commit"})
}

func TestRunInTransaction_RollsBackAndReRaisesAPanic(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    type panicSignal struct {
        code int
    }

    recovered := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        _ = RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
            execThroughExecutor(t, transactionRuntime, database, "INSERT panicked")

            panic(panicSignal{code: 3})
        })

        return nil
    }()

    if (panicSignal{code: 3}) != recovered {
        t.Fatalf("expected the unit's own panic value raised again, got %#v", recovered)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT panicked", "rollback"})
}

func TestRunInTransaction_AFailedRollbackIsJoinedToTheUnitsError(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    journal.rollbackErr = errors.New("driver: connection lost on rollback")
    unitErr := errors.New("the unit refused")

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        return unitErr
    })

    if false == errors.Is(runErr, unitErr) || false == errors.Is(runErr, journal.rollbackErr) {
        t.Fatalf("expected the unit's error and the rollback's both reachable, got: %v", runErr)
    }
}

func TestRunInTransaction_ANestedCallOnTheSameDatabaseJoinsAndTheOuterDecides(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    outerErr := errors.New("the outer unit refused")

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(outerRuntime containercontract.Runtime) error {
        innerErr := RunInTransaction(outerRuntime, database, TransactionOptions{}, func(innerRuntime containercontract.Runtime) error {
            if Executor(outerRuntime, database) != Executor(innerRuntime, database) {
                t.Fatalf("expected the inner unit to run on the outer transaction")
            }

            execThroughExecutor(t, innerRuntime, database, "INSERT inner")

            return nil
        })
        if nil != innerErr {
            t.Fatalf("inner: %v", innerErr)
        }

        return outerErr
    })
    if outerErr != runErr {
        t.Fatalf("expected the outer unit's error, got: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT inner", "rollback"})
}

func TestRunInTransaction_ANestedCallOnAnotherDatabaseBeginsItsOwn(t *testing.T) {
    first, firstJournal := newRecordingTransactionDatabase()
    second, secondJournal := newRecordingTransactionDatabase()

    runErr := RunInTransaction(testRuntime(), first, TransactionOptions{}, func(firstRuntime containercontract.Runtime) error {
        return RunInTransaction(firstRuntime, second, TransactionOptions{}, func(secondRuntime containercontract.Runtime) error {
            execThroughExecutor(t, secondRuntime, second, "INSERT second")

            if _, isTransaction := Executor(secondRuntime, first).(bun.Tx); false == isTransaction {
                t.Fatalf("expected the first database's transaction still carried inside the second's unit")
            }

            return nil
        })
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    expectJournal(t, firstJournal, []string{"begin", "commit"})
    expectJournal(t, secondJournal, []string{"begin", "exec INSERT second", "commit"})
}

func TestRunInTransaction_HandsItsOptionsToTheDriver(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    if runErr := RunInTransaction(testRuntime(), database, TransactionOptions{Isolation: sql.LevelSerializable, ReadOnly: true}, func(containercontract.Runtime) error {
        return nil
    }); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != len(journal.options) || driver.IsolationLevel(sql.LevelSerializable) != journal.options[0].Isolation || false == journal.options[0].ReadOnly {
        t.Fatalf("expected serializable and read-only handed to the driver, got %+v", journal.options)
    }
}

func TestRunInTransaction_RefusesAJoinedCallAskingAnotherIsolation(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{Isolation: sql.LevelReadCommitted}, func(outerRuntime containercontract.Runtime) error {
        unitRan := false
        joinedErr := RunInTransaction(outerRuntime, database, TransactionOptions{Isolation: sql.LevelSerializable}, func(containercontract.Runtime) error {
            unitRan = true

            return nil
        })
        if nil == joinedErr || true == unitRan || "TransactionOptions.Isolation" != exception.FromError(joinedErr).Context()["field"] {
            t.Fatalf("expected another isolation refused by name before the unit, got: %v (ran %v)", joinedErr, unitRan)
        }

        readOnlyErr := RunInTransaction(outerRuntime, database, TransactionOptions{ReadOnly: true}, func(containercontract.Runtime) error {
            return nil
        })
        if nil == readOnlyErr || "TransactionOptions.ReadOnly" != exception.FromError(readOnlyErr).Context()["field"] {
            t.Fatalf("expected read-only of a writable transaction refused, got: %v", readOnlyErr)
        }

        for _, admitted := range []TransactionOptions{{}, {Isolation: sql.LevelReadCommitted}} {
            if admittedErr := RunInTransaction(outerRuntime, database, admitted, func(containercontract.Runtime) error {
                return nil
            }); nil != admittedErr {
                t.Fatalf("expected %+v to join, got: %v", admitted, admittedErr)
            }
        }

        return nil
    })
    if nil != runErr {
        t.Fatalf("outer: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "commit"})
}

func TestRunInTransaction_RefusesANilArgumentByName(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    unit := func(containercontract.Runtime) error {
        return nil
    }

    if runErr := RunInTransaction(nil, database, TransactionOptions{}, unit); nil == runErr {
        t.Fatalf("expected a nil runtime refused")
    }

    if runErr := RunInTransaction(testRuntime(), nil, TransactionOptions{}, unit); nil == runErr || "database" != exception.FromError(runErr).Context()["argument"] {
        t.Fatalf("expected a nil database refused by name, got: %v", runErr)
    }

    if runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, nil); nil == runErr || "unitOfWork" != exception.FromError(runErr).Context()["argument"] {
        t.Fatalf("expected a nil unit refused by name, got: %v", runErr)
    }

    expectJournal(t, journal, nil)
}

func TestRunInTransaction_AFailedBeginRunsNoUnit(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    journal.beginErr = errors.New("driver: too many connections")

    unitRan := false
    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(containercontract.Runtime) error {
        unitRan = true

        return nil
    })
    if false == errors.Is(runErr, journal.beginErr) || true == unitRan {
        t.Fatalf("expected the begin failure and no unit, got: %v (ran %v)", runErr, unitRan)
    }
}

func TestExecutor_AnswersTheTransactionInsideAUnitAndTheDatabaseOutside(t *testing.T) {
    database, _ := newRecordingTransactionDatabase()
    other, _ := newRecordingTransactionDatabase()
    runtimeInstance := testRuntime()

    if database != Executor(runtimeInstance, database) {
        t.Fatalf("expected the database outside a unit")
    }

    runErr := RunInTransaction(runtimeInstance, database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if _, isTransaction := Executor(transactionRuntime, database).(bun.Tx); false == isTransaction {
            t.Fatalf("expected the transaction inside the unit")
        }

        if other != Executor(transactionRuntime, other) {
            t.Fatalf("expected another database answered as itself inside the unit")
        }

        if database != Executor(runtimeInstance, database) {
            t.Fatalf("expected the runtime outside the unit to carry no transaction")
        }

        return nil
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }
}

type liveTransactionRow struct {
    bun.BaseModel `bun:"table:melody_bunorm_unit_of_work"`

    Id   int64  `bun:"id,pk,autoincrement"`
    Name string `bun:"name"`
}

type liveTransactionRepository struct {
    database *bun.DB
}

func (instance *liveTransactionRepository) insertThroughExecutor(runtimeInstance containercontract.Runtime, name string) error {
    _, insertErr := Executor(runtimeInstance, instance.database).NewInsert().Model(&liveTransactionRow{Name: name}).Exec(runtimeInstance.Context())

    return insertErr
}

func (instance *liveTransactionRepository) countThroughTheDatabase(ctx context.Context, name string) (int, error) {
    return instance.database.NewSelect().Model((*liveTransactionRow)(nil)).Where("name = ?", name).Count(ctx)
}

func openLiveMysqlPoolOfOne(t *testing.T) *bun.DB {
    t.Helper()

    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the live unit of work")
    }

    sqlDatabase, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    sqlDatabase.SetMaxOpenConns(1)

    database := bun.NewDB(sqlDatabase, mysqldialect.New())
    t.Cleanup(func() {
        _, _ = database.NewDropTable().Model((*liveTransactionRow)(nil)).IfExists().Exec(context.Background())
        _ = database.Close()
    })

    if _, createErr := database.NewCreateTable().Model((*liveTransactionRow)(nil)).IfNotExists().Exec(context.Background()); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }

    return database
}

func TestRunInTransaction_ARepositoryThroughExecutorCompletesOnAPoolOfOne(t *testing.T) {
    database := openLiveMysqlPoolOfOne(t)
    repository := &liveTransactionRepository{database: database}
    name := fmt.Sprintf("unit-%d", time.Now().UnixNano())

    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer cancel()

    runErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if insertErr := repository.insertThroughExecutor(transactionRuntime, name); nil != insertErr {
            return insertErr
        }

        return RunInTransaction(transactionRuntime, database, TransactionOptions{}, func(nestedRuntime containercontract.Runtime) error {
            return repository.insertThroughExecutor(nestedRuntime, name)
        })
    })
    if nil != runErr {
        t.Fatalf("expected the unit to complete on one connection, got: %v", runErr)
    }

    if count, countErr := repository.countThroughTheDatabase(ctx, name); nil != countErr || 2 != count {
        t.Fatalf("expected both rows committed, got %d (%v)", count, countErr)
    }

    failedName := name + "-failed"
    unitErr := errors.New("the unit refused")
    failedErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if insertErr := repository.insertThroughExecutor(transactionRuntime, failedName); nil != insertErr {
            return insertErr
        }

        return unitErr
    })
    if unitErr != failedErr {
        t.Fatalf("expected the unit's error, got: %v", failedErr)
    }

    if count, countErr := repository.countThroughTheDatabase(ctx, failedName); nil != countErr || 0 != count {
        t.Fatalf("expected a failed unit to leave no row, got %d (%v)", count, countErr)
    }
}

func TestRunInTransaction_ARepositoryHoldingThePlainDatabaseWaitsOnAPoolOfOne(t *testing.T) {
    database := openLiveMysqlPoolOfOne(t)
    repository := &liveTransactionRepository{database: database}

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        waitCtx, cancel := context.WithTimeout(transactionRuntime.Context(), 300*time.Millisecond)
        defer cancel()

        _, countErr := repository.countThroughTheDatabase(waitCtx, "anyone")

        return countErr
    })
    if false == errors.Is(runErr, context.DeadlineExceeded) && (nil == runErr || false == strings.Contains(runErr.Error(), "deadline")) {
        t.Fatalf("expected the second connection to wait past its deadline, got: %v", runErr)
    }
}

func TestRunInTransaction_ARuntimeKeptPastItsUnitRefusesANewUnitAndItsExecutorFailsLoud(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    var kept containercontract.Runtime
    if runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        kept = transactionRuntime

        return nil
    }); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    unitRan := false
    staleErr := RunInTransaction(kept, database, TransactionOptions{}, func(containercontract.Runtime) error {
        unitRan = true

        return nil
    })
    if false == errors.Is(staleErr, ErrUnitOfWorkEnded) || true == unitRan {
        t.Fatalf("expected the ended unit refused before the new one ran, got: %v (ran %v)", staleErr, unitRan)
    }

    if _, execErr := Executor(kept, database).ExecContext(kept.Context(), "INSERT stale"); false == errors.Is(execErr, sql.ErrTxDone) {
        t.Fatalf("expected a statement through the ended transaction to fail with sql.ErrTxDone, got: %v", execErr)
    }

    expectJournal(t, journal, []string{"begin", "commit"})
}

func TestRunInTransaction_AFailedCommitIsAnsweredAndNotRolledBack(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    journal.commitErr = errors.New("driver: connection lost on commit")

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(containercontract.Runtime) error {
        return nil
    })
    if false == errors.Is(runErr, journal.commitErr) || false == strings.Contains(runErr.Error(), "could not commit") {
        t.Fatalf("expected the commit failure answered, got: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "commit refused"})
}

func TestRunInTransaction_AGoexitRollsBack(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    done := make(chan struct{})
    go func() {
        defer close(done)

        _ = RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
            execThroughExecutor(t, transactionRuntime, database, "INSERT goexit")
            runtime.Goexit()

            return nil
        })
    }()
    <-done

    expectJournal(t, journal, []string{"begin", "exec INSERT goexit", "rollback"})
}

func TestRunInTransaction_AContextCancelledBeforeTheCommitCommitsNothing(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    runErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(containercontract.Runtime) error {
        cancel()

        return nil
    })
    if nil == runErr || false == strings.Contains(runErr.Error(), "could not commit") {
        t.Fatalf("expected the commit refused under a cancelled context, got: %v", runErr)
    }

    waitForJournal(t, journal, []string{"begin", "rollback"})
}

func TestRunInTransaction_AUnitWhoseContextEndedAnswersItsOwnErrorAlone(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()
    unitErr := errors.New("the unit refused after its context ended")

    runErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(containercontract.Runtime) error {
        cancel()
        waitForJournal(t, journal, []string{"begin", "rollback"})

        return unitErr
    })
    if unitErr != runErr {
        t.Fatalf("expected the unit's own error with no rollback failure joined, got: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "rollback"})
}

func TestRunInTransaction_AWritableByDefaultCallJoinsAReadOnlyUnit(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{Isolation: sql.LevelSerializable, ReadOnly: true}, func(outerRuntime containercontract.Runtime) error {
        return RunInTransaction(outerRuntime, database, TransactionOptions{}, func(innerRuntime containercontract.Runtime) error {
            if Executor(outerRuntime, database) != Executor(innerRuntime, database) {
                t.Fatalf("expected the zero options to join the read-only unit")
            }

            execThroughExecutor(t, innerRuntime, database, "INSERT inner")

            return nil
        })
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT inner", "commit"})
}

func TestRunInTransaction_ACloneAndASecondDatabaseOverThePoolJoinTheUnitOnAPoolOfOne(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    database.DB.SetMaxOpenConns(1)

    clone := database.WithNamedArg("tenant", 7)
    twin := bun.NewDB(database.DB, mysqldialect.New())

    ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
    defer cancel()

    runErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if _, execErr := Executor(transactionRuntime, clone).NewRaw("INSERT ?tenant").Exec(transactionRuntime.Context()); nil != execErr {
            return execErr
        }

        return RunInTransaction(transactionRuntime, twin, TransactionOptions{}, func(twinRuntime containercontract.Runtime) error {
            execThroughExecutor(t, twinRuntime, twin, "INSERT twin")

            return nil
        })
    })
    if nil != runErr {
        t.Fatalf("expected the clone and the twin to join the unit, got: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT 7", "exec INSERT twin", "commit"})
}

func waitForJournal(t *testing.T, journal *recordingTransactionJournal, want []string) {
    t.Helper()

    deadline := time.Now().Add(2 * time.Second)
    for false == reflect.DeepEqual(want, journal.recorded()) {
        if time.Now().After(deadline) {
            t.Fatalf("journal = %q, want %q", journal.recorded(), want)
        }

        time.Sleep(5 * time.Millisecond)
    }
}

func TestExecutor_AJoinedDatabaseRefusesBeginTxAndRunInTxAndKeepsItsNamedArgumentsAndHooks(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    originHook := &countingQueryHook{}
    database.AddQueryHook(originHook)

    twin := bun.NewDB(database.DB, mysqldialect.New())
    cloneHook := &countingQueryHook{}
    twin.AddQueryHook(cloneHook)
    clone := twin.WithNamedArg("tenant", 7)

    runErr := RunInTransaction(testRuntime(), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        executor := Executor(transactionRuntime, clone)

        callbackRan := false
        runInTxErr := executor.RunInTx(transactionRuntime.Context(), nil, func(ctx context.Context, transaction bun.Tx) error {
            callbackRan = true

            _, execErr := transaction.NewRaw("INTX ?tenant").Exec(ctx)

            return execErr
        })
        if nil == runInTxErr || true == callbackRan {
            t.Fatalf("expected RunInTx refused with its callback not run, got %v (ran %v)", runInTxErr, callbackRan)
        }

        if _, beginErr := executor.BeginTx(transactionRuntime.Context(), nil); nil == beginErr {
            t.Fatalf("expected BeginTx refused")
        }

        _, execErr := executor.NewRaw("INSERT ?tenant").Exec(transactionRuntime.Context())

        return execErr
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT 7", "commit"})

    if want := []string{"INSERT 7"}; false == reflect.DeepEqual(want, cloneHook.seen()) {
        t.Fatalf("clone hook saw %q, want %q", cloneHook.seen(), want)
    }

    if want := []string{"BEGIN", "COMMIT"}; false == reflect.DeepEqual(want, originHook.seen()) {
        t.Fatalf("origin hook saw %q, want %q", originHook.seen(), want)
    }
}

func TestExecutor_WrapsAHandBoundPointerTransactionForAnotherDatabaseOfItsPool(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()
    clone := database.WithNamedArg("tenant", 7)

    transaction, beginErr := database.BeginTx(context.Background(), nil)
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }

    ctx := transactioncontext.With(context.Background(), &transactioncontext.Binding{Handle: &transaction, Pool: transactioncontext.PoolOf(&transaction)})

    executor := Executor(testRuntimeUnder(ctx), clone)
    if _, isPointer := executor.(*bun.Tx); true == isPointer {
        t.Fatalf("expected the hand-bound *bun.Tx wrapped for the clone")
    }

    if _, execErr := executor.NewRaw("INSERT ?tenant").Exec(ctx); nil != execErr {
        t.Fatalf("exec: %v", execErr)
    }

    if &transaction != Executor(testRuntimeUnder(ctx), database) {
        t.Fatalf("expected the hand-bound *bun.Tx answered as is for its own database")
    }

    if commitErr := transaction.Commit(); nil != commitErr {
        t.Fatalf("commit: %v", commitErr)
    }

    expectJournal(t, journal, []string{"begin", "exec INSERT 7", "commit"})
}

func TestRunInTransaction_AJoinOfATransactionBoundByHandIsNotJudgedOnOptionsItsBindingCannotState(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    transaction, beginErr := database.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }

    ctx := transactioncontext.With(context.Background(), &transactioncontext.Binding{Handle: transaction, Pool: transactioncontext.PoolOf(transaction)})

    for _, asked := range []TransactionOptions{{Isolation: sql.LevelSerializable}, {ReadOnly: true}} {
        unitRan := false
        if joinErr := RunInTransaction(testRuntimeUnder(ctx), database, asked, func(containercontract.Runtime) error {
            unitRan = true

            return nil
        }); nil != joinErr || false == unitRan {
            t.Fatalf("%+v: expected the hand-bound transaction joined, got %v (ran %v)", asked, joinErr, unitRan)
        }
    }

    if commitErr := transaction.Commit(); nil != commitErr {
        t.Fatalf("commit: %v", commitErr)
    }

    expectJournal(t, journal, []string{"begin", "commit"})
}

func TestRunInTransaction_JoinsATransactionBoundByHandAndAlreadyCommittedWhoseStatementsFailClosed(t *testing.T) {
    database, journal := newRecordingTransactionDatabase()

    transaction, beginErr := database.BeginTx(context.Background(), nil)
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }

    if commitErr := transaction.Commit(); nil != commitErr {
        t.Fatalf("commit: %v", commitErr)
    }

    ctx := transactioncontext.With(context.Background(), &transactioncontext.Binding{Handle: transaction, Pool: transactioncontext.PoolOf(transaction)})

    runErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        _, execErr := Executor(transactionRuntime, database).ExecContext(transactionRuntime.Context(), "INSERT late")

        return execErr
    })
    if false == errors.Is(runErr, sql.ErrTxDone) {
        t.Fatalf("expected the statement to fail with sql.ErrTxDone, got %v", runErr)
    }

    expectJournal(t, journal, []string{"begin", "commit"})
}

func TestRunInTransaction_ACloneAndATwinJoinTheUnitLiveOnAPoolOfOne(t *testing.T) {
    database := openLiveMysqlPoolOfOne(t)
    clone := database.WithNamedArg("tenant", 7)
    twin := bun.NewDB(database.DB, mysqldialect.New())

    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    runErr := RunInTransaction(testRuntimeUnder(ctx), database, TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        var unitConnection, cloneConnection, twinConnection, tenant int64

        if scanErr := database.NewRaw("SELECT CONNECTION_ID()").Conn(Executor(transactionRuntime, database)).Scan(transactionRuntime.Context(), &unitConnection); nil != scanErr {
            return scanErr
        }

        if scanErr := Executor(transactionRuntime, clone).NewRaw("SELECT CONNECTION_ID(), ?tenant").Scan(transactionRuntime.Context(), &cloneConnection, &tenant); nil != scanErr {
            return scanErr
        }

        if scanErr := Executor(transactionRuntime, twin).NewRaw("SELECT CONNECTION_ID()").Scan(transactionRuntime.Context(), &twinConnection); nil != scanErr {
            return scanErr
        }

        if unitConnection != cloneConnection || unitConnection != twinConnection || 7 != tenant {
            t.Fatalf("expected one connection and tenant 7, got unit %d clone %d twin %d tenant %d", unitConnection, cloneConnection, twinConnection, tenant)
        }

        if runInTxErr := Executor(transactionRuntime, clone).RunInTx(transactionRuntime.Context(), nil, func(context.Context, bun.Tx) error {
            return nil
        }); nil == runInTxErr {
            t.Fatalf("expected RunInTx refused on the clone inside the unit")
        }

        return nil
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }
}
