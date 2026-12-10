package pgsql

import (
    "context"
    "database/sql"
    "errors"
    "os"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

func newLockRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func pgLockDatabase(t *testing.T) *bun.DB {
    t.Helper()

    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN not set; skipping pgsql lock integration test")
    }

    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
    t.Cleanup(func() {
        sqldb.Close()
    })

    return bun.NewDB(sqldb, pgdialect.New())
}

func TestPgsqlLock_MutualExclusionAndRelease(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t), LockerConfig{})
    runtimeInstance := newLockRuntime()

    name := "melody_pg_lock_test"

    first := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))
    second := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))

    acquired, acquireErr := first.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected first acquire to succeed: %v %v", acquired, acquireErr)
    }

    contended, contendedErr := second.Acquire(runtimeInstance)
    if nil != contendedErr || true == contended {
        t.Fatalf("expected contention while held: %v %v", contended, contendedErr)
    }

    if releaseErr := first.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }

    afterRelease, afterReleaseErr := second.Acquire(runtimeInstance)
    if nil != afterReleaseErr || false == afterRelease {
        t.Fatalf("expected acquire after release: %v %v", afterRelease, afterReleaseErr)
    }

    if releaseErr := second.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("second release: %v", releaseErr)
    }
}

func TestPgsqlLock_RefreshReportsLostLock(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t), LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_pg_lock_refresh_test", lockcontract.CreateLockOptions{}))

    if refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{}); nil == refreshErr {
        t.Fatalf("expected refresh to fail before the lock is acquired")
    }

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    if refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{}); nil != refreshErr {
        t.Fatalf("expected refresh to succeed while held: %v", refreshErr)
    }

    if releaseErr := lock.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }

    if refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{}); nil == refreshErr {
        t.Fatalf("expected refresh to fail after release")
    }
}

func TestPgsqlLock_RefreshCarriesTheProbeFailureOfALostLock(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t), LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_pg_lock_lost_cause_test", lockcontract.CreateLockOptions{}))

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    pinned := lock.(*pgsqlLock)
    if closeErr := pinned.connection.Close(); nil != closeErr {
        t.Fatalf("close the pinned connection: %v", closeErr)
    }

    refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{})
    if nil == refreshErr {
        t.Fatalf("expected refresh to report the lost lock")
    }

    if false == errors.Is(refreshErr, sql.ErrConnDone) {
        t.Fatalf("expected the probe's failure carried as the cause, got %v", exception.LogContext(refreshErr, exception.LogContextOptions{}))
    }
}

func TestPgsqlLock_FailuresNameTheAdvisoryKeyBesideTheName(t *testing.T) {
    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://melody:melody@127.0.0.1:1/melody?sslmode=disable")))
    database := bun.NewDB(sqldb, pgdialect.New())
    if closeErr := database.Close(); nil != closeErr {
        t.Fatal(closeErr)
    }

    lock := mustCreateLock(NewLocker(database, LockerConfig{}).CreateLock("melody:very:long:lock:name", lockcontract.CreateLockOptions{}))

    _, acquireErr := lock.Acquire(newLockRuntime())
    if nil == acquireErr {
        t.Fatal("expected the acquire on a closed database to fail")
    }

    var typed *exception.Error
    if false == errors.As(acquireErr, &typed) {
        t.Fatalf("expected an exception.Error, got %T", acquireErr)
    }

    keyHigh, keyLow := advisoryLockKey("melody:very:long:lock:name")
    if "melody:very:long:lock:name" != typed.Context()["name"] || keyHigh != typed.Context()["keyHigh"] || keyLow != typed.Context()["keyLow"] {
        t.Fatalf("expected the context to carry the name and both key halves, got %v", typed.Context())
    }
}

func TestPgsqlLock_ReacquiringAHeldLockKeepsItsSession(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t), LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_pg_lock_reacquire_test", lockcontract.CreateLockOptions{}))
    defer func() {
        _ = lock.Release(runtimeInstance)
    }()

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected the first acquire to succeed: %v %v", acquired, acquireErr)
    }

    pinned := lock.(*pgsqlLock).connection

    reacquired, reacquireErr := lock.Acquire(runtimeInstance)
    if nil != reacquireErr || false == reacquired {
        t.Fatalf("expected a re-acquire of a held lock to succeed: %v %v", reacquired, reacquireErr)
    }

    if pinned != lock.(*pgsqlLock).connection {
        t.Fatalf("expected a re-acquire of a held lock to keep the session that holds it")
    }
}

func TestPgsqlLock_ReacquiringAfterTheSessionEndedTakesTheLockAfresh(t *testing.T) {
    database := pgLockDatabase(t)
    locker := NewLocker(database, LockerConfig{})
    runtimeInstance := newLockRuntime()

    name := "melody_pg_lock_reacquire_after_end_test"
    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))
    defer func() {
        _ = lock.Release(runtimeInstance)
    }()

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected the first acquire to succeed: %v %v", acquired, acquireErr)
    }

    pinned := lock.(*pgsqlLock).connection

    var backendPid int
    if pidErr := pinned.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&backendPid); nil != pidErr {
        t.Fatalf("read the pinned session's pid: %v", pidErr)
    }

    var terminated bool
    if terminateErr := database.DB.QueryRowContext(context.Background(), "SELECT pg_terminate_backend($1)", backendPid).Scan(&terminated); nil != terminateErr || false == terminated {
        t.Fatalf("end the pinned session: %v %v", terminated, terminateErr)
    }

    reacquired, reacquireErr := lock.Acquire(runtimeInstance)
    if nil != reacquireErr || false == reacquired {
        t.Fatalf("expected the lock to be taken afresh after its session ended: %v %v", reacquired, reacquireErr)
    }

    if pinned == lock.(*pgsqlLock).connection {
        t.Fatalf("expected the dead session's pin to be replaced")
    }

    contended, contendedErr := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{})).Acquire(runtimeInstance)
    if nil != contendedErr || true == contended {
        t.Fatalf("expected the new session to hold the lock against another: %v %v", contended, contendedErr)
    }
}

func TestNewLocker_TheReleaseTimeoutReachesEveryLockAndAnAbsentOneTakesTheDefault(t *testing.T) {
    database := bun.NewDB(sql.OpenDB(pgdriver.NewConnector()), pgdialect.New())
    t.Cleanup(func() {
        _ = database.Close()
    })

    configured := mustCreateLock(NewLocker(database, LockerConfig{ReleaseTimeout: bound.Of(750 * time.Millisecond)}).CreateLock("melody_pg_lock_timeout_test", lockcontract.CreateLockOptions{})).(*pgsqlLock)
    if 750*time.Millisecond != configured.releaseTimeout {
        t.Fatalf("expected the configured release timeout on the lock, got %s", configured.releaseTimeout)
    }

    defaulted := mustCreateLock(NewLocker(database, LockerConfig{}).CreateLock("melody_pg_lock_timeout_test", lockcontract.CreateLockOptions{})).(*pgsqlLock)
    if 5*time.Second != defaulted.releaseTimeout {
        t.Fatalf("expected the default release timeout 5s, got %s", defaulted.releaseTimeout)
    }
}

func TestPgsqlLock_AnUnlimitedTtlAcquiresAndRefreshes(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t), LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_pg_lock_unlimited", lockcontract.CreateLockOptions{Ttl: bound.UnlimitedDuration()}))
    if acquired, acquireErr := lock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
        t.Fatalf("expected an unlimited ttl to acquire: %v %v", acquired, acquireErr)
    }
    defer lock.Release(runtimeInstance)

    if refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{Ttl: bound.UnlimitedDuration()}); nil != refreshErr {
        t.Fatalf("expected an unlimited refresh to probe the held lock: %v", refreshErr)
    }
}

func newReleaseRuntime(ctx context.Context) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

func acquireOnTheRecordingDouble(t *testing.T, connector *releaseRecordingConnector, config LockerConfig) (*pgsqlLock, int) {
    t.Helper()

    lock := mustCreateLock(NewLocker(newReleaseRecordingDatabase(t, connector), config).CreateLock("melody_release_budget", lockcontract.CreateLockOptions{})).(*pgsqlLock)

    acquired, acquireErr := lock.Acquire(newReleaseRuntime(context.Background()))
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected the double to grant the lock: %v %v", acquired, acquireErr)
    }

    connects, _, _ := connector.counts()

    return lock, connects
}

func TestPgsqlLock_ReleaseEndsAtTheCallersEarlierDeadlineAndEndsTheSession(t *testing.T) {
    connector := &releaseRecordingConnector{stallRelease: true}
    lock, connectsAfterAcquire := acquireOnTheRecordingDouble(t, connector, LockerConfig{ReleaseTimeout: bound.Of(5 * time.Second)})

    callerContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
    defer cancel()

    startedAt := time.Now()
    releaseErr := lock.Release(newReleaseRuntime(callerContext))
    elapsed := time.Since(startedAt)

    if false == errors.Is(releaseErr, context.DeadlineExceeded) {
        t.Fatalf("expected the release cut by the caller's deadline, got %v", releaseErr)
    }

    if time.Second <= elapsed {
        t.Fatalf("expected the release to end at the caller's 20ms deadline, it took %s", elapsed)
    }

    if "5s" != exception.LogContext(releaseErr, exception.LogContextOptions{})["releaseTimeout"] {
        t.Fatalf("expected the failure to name the locker's budget beside the deadline, got %v", exception.LogContext(releaseErr, exception.LogContextOptions{}))
    }

    if _, closes, _ := connector.counts(); 1 != closes {
        t.Fatalf("expected the session the release was cut on to be ended, got %d closes", closes)
    }

    connector.mutex.Lock()
    connector.stallRelease = false
    connector.mutex.Unlock()

    if _, acquireErr := lock.Acquire(newReleaseRuntime(context.Background())); nil != acquireErr {
        t.Fatalf("expected a second acquire: %v", acquireErr)
    }

    if connects, _, _ := connector.counts(); connectsAfterAcquire+1 != connects {
        t.Fatalf("expected the second acquire to dial a new session, got %d dials after %d", connects, connectsAfterAcquire)
    }
}

func TestPgsqlLock_ReleaseEndsAtTheLockersEarlierBudget(t *testing.T) {
    connector := &releaseRecordingConnector{stallRelease: true}
    lock, _ := acquireOnTheRecordingDouble(t, connector, LockerConfig{ReleaseTimeout: bound.Of(20 * time.Millisecond)})

    callerContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    startedAt := time.Now()
    releaseErr := lock.Release(newReleaseRuntime(callerContext))
    elapsed := time.Since(startedAt)

    if false == errors.Is(releaseErr, context.DeadlineExceeded) || time.Second <= elapsed {
        t.Fatalf("expected the release cut by the locker's 20ms budget, got %v after %s", releaseErr, elapsed)
    }

    if _, closes, _ := connector.counts(); 1 != closes {
        t.Fatalf("expected the session the release was cut on to be ended, got %d closes", closes)
    }
}

func TestPgsqlLock_ACancelledCallerStillReleases(t *testing.T) {
    connector := &releaseRecordingConnector{}
    lock, _ := acquireOnTheRecordingDouble(t, connector, LockerConfig{})

    callerContext, cancel := context.WithCancel(context.Background())
    cancel()

    if releaseErr := lock.Release(newReleaseRuntime(callerContext)); nil != releaseErr {
        t.Fatalf("expected the release to run past the caller's cancellation, got %v", releaseErr)
    }

    connector.mutex.Lock()
    releases, releaseContextErr := connector.releases, connector.releaseContextErr
    connector.mutex.Unlock()

    if 1 != releases || nil != releaseContextErr {
        t.Fatalf("expected one release on a live context, got %d releases over %v", releases, releaseContextErr)
    }
}

func TestPgsqlLock_ASuccessfulReleaseReturnsTheSessionToThePool(t *testing.T) {
    connector := &releaseRecordingConnector{}
    lock, connectsAfterAcquire := acquireOnTheRecordingDouble(t, connector, LockerConfig{})

    if releaseErr := lock.Release(newReleaseRuntime(context.Background())); nil != releaseErr {
        t.Fatalf("expected the release to succeed, got %v", releaseErr)
    }

    if _, acquireErr := lock.Acquire(newReleaseRuntime(context.Background())); nil != acquireErr {
        t.Fatalf("expected a second acquire: %v", acquireErr)
    }

    if connects, closes, _ := connector.counts(); connectsAfterAcquire != connects || 0 != closes {
        t.Fatalf("expected the released session reused, got %d dials after %d and %d closes", connects, connectsAfterAcquire, closes)
    }
}

func TestNewLocker_RefusesAReleaseTimeoutOutsideItsRuleNamingIt(t *testing.T) {
    for _, releaseTimeout := range []bound.Duration{bound.Of(time.Duration(0)), bound.Of(-time.Second), bound.UnlimitedDuration()} {
        expectPanicNamingField(t, "LockerConfig.ReleaseTimeout", func() {
            NewLocker(newReleaseRecordingDatabase(t, &releaseRecordingConnector{}), LockerConfig{ReleaseTimeout: releaseTimeout})
        })
    }
}

func TestPgsqlLock_ACallerDeadlineAlreadyPassedReleasesOnTheLockersBudget(t *testing.T) {
    connector := &releaseRecordingConnector{}
    lock, _ := acquireOnTheRecordingDouble(t, connector, LockerConfig{})

    callerContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    if releaseErr := lock.Release(newReleaseRuntime(callerContext)); nil != releaseErr {
        t.Fatalf("expected the release to run on the locker's budget, got %v", releaseErr)
    }

    if _, closes, releases := connector.counts(); 1 != releases || 0 != closes {
        t.Fatalf("expected one release and the session returned to the pool, got %d releases and %d closes", releases, closes)
    }
}

type typedNilRuntime struct {
    containercontract.Runtime
}

func TestPgsqlLock_ANilOrTypedNilRuntimeReleasesOnTheLockersBudget(t *testing.T) {
    var typedNil *typedNilRuntime

    for _, runtimeInstance := range []containercontract.Runtime{nil, typedNil} {
        connector := &releaseRecordingConnector{}
        lock, _ := acquireOnTheRecordingDouble(t, connector, LockerConfig{})

        if releaseErr := lock.Release(runtimeInstance); nil != releaseErr {
            t.Fatalf("expected the release to run on the locker's budget, got %v", releaseErr)
        }

        if _, closes, releases := connector.counts(); 1 != releases || 0 != closes {
            t.Fatalf("expected one release and the session returned to the pool, got %d releases and %d closes", releases, closes)
        }
    }
}

func TestLocker_CreateLockAdmitsAnUnlimitedTtlSoASessionGateIsAdmitted(t *testing.T) {
    lock, createErr := (&Locker{}).CreateLock("session", lockcontract.CreateLockOptions{Ttl: bound.UnlimitedDuration()})
    if nil != createErr || nil == lock {
        t.Fatalf("expected a session lock for an unlimited ttl, got %v %v", lock, createErr)
    }
}

func TestPgsqlLock_AnUnlockTheServerAnswersFalseIsAnErrorAndEndsTheSession(t *testing.T) {
    connector := &releaseRecordingConnector{unlockAnswersFalse: true}
    lock, _ := acquireOnTheRecordingDouble(t, connector, LockerConfig{})

    releaseErr := lock.Release(newReleaseRuntime(context.Background()))
    if nil == releaseErr || nil == errors.Unwrap(releaseErr) || false == strings.Contains(errors.Unwrap(releaseErr).Error(), "does not hold the lock") {
        t.Fatalf("expected the release refused as a lock this session does not hold, got %v", releaseErr)
    }

    if _, closes, releases := connector.counts(); 1 != releases || 1 != closes {
        t.Fatalf("expected one unlock and the session ended, got %d unlocks and %d closes", releases, closes)
    }
}

func TestPgsqlLock_AFailedAcquireOnASessionHoldingNoLockReturnsItToThePool(t *testing.T) {
    connector := &releaseRecordingConnector{acquireFails: true, unlockAnswersFalse: true}
    lock := mustCreateLock(NewLocker(newReleaseRecordingDatabase(t, connector), LockerConfig{}).CreateLock("melody_orphan", lockcontract.CreateLockOptions{})).(*pgsqlLock)

    if acquired, acquireErr := lock.Acquire(newReleaseRuntime(context.Background())); nil == acquireErr || true == acquired {
        t.Fatalf("expected the acquire to fail, got %v %v", acquired, acquireErr)
    }

    if _, closes, releases := connector.counts(); 1 != releases || 0 != closes {
        t.Fatalf("expected one guarded unlock and the session kept for the pool, got %d unlocks and %d closes", releases, closes)
    }
}

func backendPidOf(t *testing.T, connection *sql.Conn) int {
    t.Helper()

    pid := 0
    if queryErr := connection.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&pid); nil != queryErr {
        t.Fatalf("backend pid: %v", queryErr)
    }

    return pid
}

func TestPgsqlLock_TheGuardedUnlockOfAFailedAcquireRunsOnTheServerAndKeepsTheSession(t *testing.T) {
    database := pgLockDatabase(t)
    database.DB.SetMaxOpenConns(1)
    keyHigh, keyLow := advisoryLockKey("melody_pg_lock_orphan_live")
    if 0 <= keyHigh && 0 <= keyLow {
        t.Fatalf("the fixture name must hash to a negative half, which the driver writes inline")
    }

    for _, holding := range []bool{false, true} {
        connection, connectionErr := database.DB.Conn(context.Background())
        if nil != connectionErr {
            t.Fatalf("connection: %v", connectionErr)
        }
        pid := backendPidOf(t, connection)

        if true == holding {
            acquired := false
            if lockErr := connection.QueryRowContext(context.Background(), "SELECT pg_try_advisory_lock($1, $2)", keyHigh, keyLow).Scan(&acquired); nil != lockErr || false == acquired {
                t.Fatalf("expected the session to take the lock: %v %v", acquired, lockErr)
            }
        }

        releaseOrphanedConnection(context.Background(), connection, keyHigh, keyLow)

        reused, reusedErr := database.DB.Conn(context.Background())
        if nil != reusedErr {
            t.Fatalf("connection after the release: %v", reusedErr)
        }

        if reusedPid := backendPidOf(t, reused); pid != reusedPid {
            t.Fatalf("holding %v: expected the session returned to the pool, got backend %d after %d", holding, reusedPid, pid)
        }

        held := 0
        if countErr := reused.QueryRowContext(context.Background(), "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND classid = ($1)::int4::oid AND objid = ($2)::int4::oid AND objsubid = 2", keyHigh, keyLow).Scan(&held); nil != countErr || 0 != held {
            t.Fatalf("holding %v: expected the advisory lock freed, got %d (%v)", holding, held, countErr)
        }

        _ = reused.Close()
    }
}

func TestLocker_DoesNotAnswerTheSharedLeaseMark(t *testing.T) {
    if _, isSharedLease := any((*Locker)(nil)).(lockcontract.SharedLeaseLocker); true == isSharedLease {
        t.Fatalf("expected a session locker not to answer a lease shared by the replicas")
    }
}

func TestLock_AcquireRefusesANilRuntimeNamingTheDoor(t *testing.T) {
    lock := mustCreateLock(NewLocker(newUndialedDatabase(), LockerConfig{}).CreateLock("session", lockcontract.CreateLockOptions{}))

    var typedNil *scopelessRuntime
    for _, runtimeInstance := range []containercontract.Runtime{nil, typedNil} {
        acquired, acquireErr := lock.Acquire(runtimeInstance)
        if true == acquired || nil == acquireErr || "pgsql.pgsqlLock.Acquire" != exception.LogContext(acquireErr, exception.LogContextOptions{})["door"] {
            t.Fatalf("expected a refusal naming the door, got %v %v", acquired, acquireErr)
        }
    }
}

func TestPgsqlLock_ASessionThatLostTheLockWhileAliveIsTakenAfreshAndRefreshReportsIt(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t), LockerConfig{})
    runtimeInstance := newLockRuntime()

    name := "melody_pg_lock_unlock_all_test"
    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))
    other := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))

    if acquired, acquireErr := lock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
        t.Fatalf("acquire: %v %v", acquired, acquireErr)
    }

    pinned := lock.(*pgsqlLock)
    unlockAll := func() {
        if _, execErr := pinned.connection.ExecContext(context.Background(), "SELECT pg_advisory_unlock_all()"); nil != execErr {
            t.Fatalf("unlock all: %v", execErr)
        }
    }

    unlockAll()
    if refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{}); nil == refreshErr {
        t.Fatalf("expected refresh to report a lock its live session no longer holds")
    }

    if acquired, acquireErr := lock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
        t.Fatalf("acquire again: %v %v", acquired, acquireErr)
    }

    unlockAll()
    if acquired, acquireErr := lock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
        t.Fatalf("expected the lost lock taken afresh: %v %v", acquired, acquireErr)
    }

    if contended, contendedErr := other.Acquire(runtimeInstance); nil != contendedErr || true == contended {
        t.Fatalf("expected the lock held again after Acquire, another holder got it: %v %v", contended, contendedErr)
    }

    if releaseErr := lock.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }
}
