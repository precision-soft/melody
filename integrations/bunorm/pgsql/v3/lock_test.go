package pgsql

import (
    "context"
    "database/sql"
    "errors"
    "net"
    "os"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v3/container"
    "github.com/precision-soft/melody/v3/exception"
    "github.com/precision-soft/melody/v3/runtime"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

func newLockRuntime() runtimecontract.Runtime {
    serviceContainer := container.NewContainer()

    return runtime.New(context.Background(), serviceContainer.NewScope(), serviceContainer)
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
    locker := NewLocker(pgLockDatabase(t))
    runtimeInstance := newLockRuntime()

    name := "melody_pg_lock_test"

    first := locker.CreateLock(name, 0)
    second := locker.CreateLock(name, 0)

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
    locker := NewLocker(pgLockDatabase(t))
    runtimeInstance := newLockRuntime()

    lock := locker.CreateLock("melody_pg_lock_refresh_test", 0)

    if refreshErr := lock.Refresh(runtimeInstance, 0); nil == refreshErr {
        t.Fatalf("expected refresh to fail before the lock is acquired")
    }

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    if refreshErr := lock.Refresh(runtimeInstance, 0); nil != refreshErr {
        t.Fatalf("expected refresh to succeed while held: %v", refreshErr)
    }

    if releaseErr := lock.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }

    if refreshErr := lock.Refresh(runtimeInstance, 0); nil == refreshErr {
        t.Fatalf("expected refresh to fail after release")
    }
}

/* a pinned session found dead by Refresh's probe is refused as a lost lock carrying the probe's failure as its cause, as the mysql twin carries its own. */
func TestPgsqlLock_RefreshCarriesTheProbeFailureOfALostLock(t *testing.T) {
    locker := NewLocker(pgLockDatabase(t))
    runtimeInstance := newLockRuntime()

    lock := locker.CreateLock("melody_pg_lock_lost_cause_test", 0)

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    pinned := lock.(*pgsqlLock)
    if closeErr := pinned.connection.Close(); nil != closeErr {
        t.Fatalf("close the pinned connection: %v", closeErr)
    }

    refreshErr := lock.Refresh(runtimeInstance, 0)
    if nil == refreshErr {
        t.Fatalf("expected refresh to report the lost lock")
    }

    if false == errors.Is(refreshErr, sql.ErrConnDone) {
        t.Fatalf("expected the probe's failure carried as the cause, got %v", exception.LogContext(refreshErr))
    }
}

/* every lock failure names both spellings: the caller's name and the advisory key halves the server was actually asked for, without which the operator has nothing to match against pg_locks */
func TestPgsqlLock_FailuresNameTheAdvisoryKeyBesideTheName(t *testing.T) {
    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://melody:melody@127.0.0.1:1/melody?sslmode=disable")))
    database := bun.NewDB(sqldb, pgdialect.New())
    if closeErr := database.Close(); nil != closeErr {
        t.Fatal(closeErr)
    }

    lock := NewLocker(database).CreateLock("melody:very:long:lock:name", 0)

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
    locker := NewLocker(pgLockDatabase(t))
    runtimeInstance := newLockRuntime()

    lock := locker.CreateLock("melody_pg_lock_reacquire_test", 0)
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

/* a session the server ended took the advisory lock with it, so the next acquire discards the dead pin and takes the lock afresh on a new session, which then holds it against every other session */
func TestPgsqlLock_ReacquiringAfterTheSessionEndedTakesTheLockAfresh(t *testing.T) {
    database := pgLockDatabase(t)
    locker := NewLocker(database)
    runtimeInstance := newLockRuntime()

    name := "melody_pg_lock_reacquire_after_end_test"
    lock := locker.CreateLock(name, 0)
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

    contended, contendedErr := locker.CreateLock(name, 0).Acquire(runtimeInstance)
    if nil != contendedErr || true == contended {
        t.Fatalf("expected the new session to hold the lock against another: %v %v", contended, contendedErr)
    }
}

func TestNewLocker_TheReleaseTimeoutOptionReachesEveryLockAndANonPositiveOneTakesTheDefault(t *testing.T) {
    database := bun.NewDB(sql.OpenDB(pgdriver.NewConnector()), pgdialect.New())
    t.Cleanup(func() {
        _ = database.Close()
    })

    configured := NewLocker(database, WithLockReleaseTimeout(750*time.Millisecond)).CreateLock("melody_pg_lock_timeout_test", 0).(*pgsqlLock)
    if 750*time.Millisecond != configured.releaseTimeout {
        t.Fatalf("expected the configured release timeout on the lock, got %s", configured.releaseTimeout)
    }

    for _, releaseTimeout := range []time.Duration{0, -time.Second} {
        defaulted := NewLocker(database, WithLockReleaseTimeout(releaseTimeout)).CreateLock("melody_pg_lock_timeout_test", 0).(*pgsqlLock)
        if defaultLockReleaseTimeout != defaulted.releaseTimeout {
            t.Fatalf("expected %s to take the default release timeout, got %s", releaseTimeout, defaulted.releaseTimeout)
        }
    }
}

func TestPgsqlLock_AFailedAcquireUnlocksOnlyWhatTheSessionHoldsAndEndsOnlyASessionThatCannotAnswer(t *testing.T) {
    for _, unlockFails := range []bool{false, true} {
        connector := &orphanRecordingConnector{unlockFails: unlockFails}
        lock := NewLocker(newOrphanRecordingDatabase(t, connector)).CreateLock("melody_orphan", 0)

        if acquired, acquireErr := lock.Acquire(newLockRuntime()); nil == acquireErr || true == acquired {
            t.Fatalf("unlockFails %v: expected the acquire to fail, got %v %v", unlockFails, acquired, acquireErr)
        }

        closes, unlockStatements := connector.recorded()
        if 1 != len(unlockStatements) || false == strings.Contains(unlockStatements[0], "pg_locks") {
            t.Fatalf("unlockFails %v: expected one unlock guarded by the session's own pg_locks row, got %q", unlockFails, unlockStatements)
        }

        expectedCloses := 0
        if true == unlockFails {
            expectedCloses = 1
        }

        if expectedCloses != closes {
            t.Fatalf("unlockFails %v: expected %d sessions ended, got %d", unlockFails, expectedCloses, closes)
        }
    }
}

/* noticeSniffingConnection counts the server's "you don't own a lock" warnings on the wire, which pgdriver reads and drops */
type noticeSniffingConnection struct {
    net.Conn
    sniffer *noticeSniffer
}

func (instance *noticeSniffingConnection) Read(buffer []byte) (int, error) {
    read, readErr := instance.Conn.Read(buffer)
    instance.sniffer.observe(buffer[:read])

    return read, readErr
}

type noticeSniffer struct {
    mutex    sync.Mutex
    tail     string
    warnings int
}

const notOwnedLockWarning = "you don't own a lock"

func (instance *noticeSniffer) observe(chunk []byte) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* the tail carried over keeps a warning split across two reads countable, and is shorter than the warning so none is counted twice */
    window := instance.tail + string(chunk)
    instance.warnings += strings.Count(window, notOwnedLockWarning)

    keep := len(notOwnedLockWarning) - 1
    if len(window) < keep {
        keep = len(window)
    }
    instance.tail = window[len(window)-keep:]
}

func (instance *noticeSniffer) count() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.warnings
}

func pgLockSniffedDatabase(t *testing.T) (*bun.DB, *noticeSniffer) {
    t.Helper()

    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN not set; skipping pgsql lock integration test")
    }

    sniffer := &noticeSniffer{}
    sniffing := func(config *pgdriver.Config) {
        dial := config.Dialer
        config.Dialer = func(ctx context.Context, network string, address string) (net.Conn, error) {
            connection, dialErr := dial(ctx, network, address)
            if nil != dialErr {
                return nil, dialErr
            }

            return &noticeSniffingConnection{Conn: connection, sniffer: sniffer}, nil
        }
    }

    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn), sniffing))
    t.Cleanup(func() {
        sqldb.Close()
    })

    return bun.NewDB(sqldb, pgdialect.New()), sniffer
}

func backendPidOf(t *testing.T, connection *sql.Conn) int {
    t.Helper()

    pid := 0
    if queryErr := connection.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&pid); nil != queryErr {
        t.Fatalf("backend pid: %v", queryErr)
    }

    return pid
}

func TestPgsqlLock_TheOrphanReleaseOfAFailedAcquireRunsOnTheServerWithoutAWarningAndKeepsTheSession(t *testing.T) {
    database, sniffer := pgLockSniffedDatabase(t)
    database.DB.SetMaxOpenConns(1)

    /* a negative half is written inline by the driver, where an unparenthesised cast would read as a minus on an oid */
    keyHigh, keyLow := advisoryLockKey("melody_pg_lock_orphan_live")
    if 0 <= keyHigh && 0 <= keyLow {
        t.Fatalf("the fixture name must hash to a negative half")
    }

    probe, probeErr := database.DB.Conn(context.Background())
    if nil != probeErr {
        t.Fatalf("connection: %v", probeErr)
    }
    if _, unlockErr := probe.ExecContext(context.Background(), "SELECT pg_advisory_unlock(1, 2)"); nil != unlockErr {
        t.Fatalf("sniffer probe: %v", unlockErr)
    }
    _ = probe.Close()
    if 1 != sniffer.count() {
        t.Fatalf("expected the sniffer to see the warning of an unlock the session does not hold, got %d", sniffer.count())
    }

    /* another session holding the lock must not make the guard unlock on this one */
    otherSession, otherSessionErr := pgLockDatabase(t).DB.Conn(context.Background())
    if nil != otherSessionErr {
        t.Fatalf("other session: %v", otherSessionErr)
    }
    defer otherSession.Close()

    otherAcquired := false
    if lockErr := otherSession.QueryRowContext(context.Background(), "SELECT pg_try_advisory_lock($1, $2)", keyHigh, keyLow).Scan(&otherAcquired); nil != lockErr || false == otherAcquired {
        t.Fatalf("expected the other session to take the lock: %v %v", otherAcquired, lockErr)
    }

    heldElsewhere, heldElsewhereErr := database.DB.Conn(context.Background())
    if nil != heldElsewhereErr {
        t.Fatalf("connection: %v", heldElsewhereErr)
    }
    releaseOrphanedConnection(heldElsewhere, keyHigh, keyLow, defaultLockReleaseTimeout)

    stillHeld := 0
    if countErr := otherSession.QueryRowContext(context.Background(), "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND pid = pg_backend_pid() AND classid = ($1)::int4::oid AND objid = ($2)::int4::oid AND objsubid = 2", keyHigh, keyLow).Scan(&stillHeld); nil != countErr || 1 != stillHeld {
        t.Fatalf("expected the other session to keep its lock, got %d (%v)", stillHeld, countErr)
    }

    if _, unlockErr := otherSession.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1, $2)", keyHigh, keyLow); nil != unlockErr {
        t.Fatalf("other session unlock: %v", unlockErr)
    }

    /* a one-key lock over the same halves sits in pg_locks with objsubid 1 and must not make the guard unlock the two-key one */
    oneKey, oneKeyErr := database.DB.Conn(context.Background())
    if nil != oneKeyErr {
        t.Fatalf("connection: %v", oneKeyErr)
    }
    oneKeyValue := int64(keyHigh)<<32 | int64(uint32(keyLow))
    if _, lockErr := oneKey.ExecContext(context.Background(), "SELECT pg_advisory_lock(($1)::int8)", oneKeyValue); nil != lockErr {
        t.Fatalf("one-key lock: %v", lockErr)
    }
    _ = oneKey.Close()

    oneKeyHeld, oneKeyHeldErr := database.DB.Conn(context.Background())
    if nil != oneKeyHeldErr {
        t.Fatalf("connection: %v", oneKeyHeldErr)
    }
    releaseOrphanedConnection(oneKeyHeld, keyHigh, keyLow, defaultLockReleaseTimeout)

    oneKeyRelease, oneKeyReleaseErr := database.DB.Conn(context.Background())
    if nil != oneKeyReleaseErr {
        t.Fatalf("connection: %v", oneKeyReleaseErr)
    }
    oneKeyReleased := false
    if unlockErr := oneKeyRelease.QueryRowContext(context.Background(), "SELECT pg_advisory_unlock(($1)::int8)", oneKeyValue).Scan(&oneKeyReleased); nil != unlockErr || false == oneKeyReleased {
        t.Fatalf("expected the session to still hold the one-key lock: %v %v", oneKeyReleased, unlockErr)
    }
    _ = oneKeyRelease.Close()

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

        releaseOrphanedConnection(connection, keyHigh, keyLow, defaultLockReleaseTimeout)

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

    if 1 != sniffer.count() {
        t.Fatalf("expected no warning from the orphan release, got %d beyond the probe's", sniffer.count()-1)
    }
}
