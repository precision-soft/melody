package mysql

import (
    "context"
    "database/sql"
    "errors"
    "os"
    "strconv"
    "strings"
    "testing"
    "time"
    "unicode/utf8"

    _ "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func newLockRuntime() containercontract.Runtime {
    return newLockRuntimeWithContext(context.Background())
}

func newLockRuntimeWithContext(ctx context.Context) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

func awaitKilledSessionRelease(t *testing.T, sqldb *sql.DB, name string) {
    t.Helper()

    deadline := time.Now().Add(10 * time.Second)
    for {
        var free sql.NullInt64
        if freeErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_FREE_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&free); nil != freeErr {
            t.Fatalf("read lock availability: %v", freeErr)
        }
        if true == free.Valid && 1 == free.Int64 {
            return
        }
        if true == time.Now().After(deadline) {
            t.Fatalf("the killed session never released the lock %q", name)
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func TestMysqlLock_MutualExclusionAndRelease(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    runtimeInstance := newLockRuntime()

    name := "melody_lock_test"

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

func TestMysqlLock_RefreshReportsLostLock(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_lock_refresh_test", lockcontract.CreateLockOptions{}))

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

func TestMysqlLock_ReacquiresAfterRefreshDetectsLostLock(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    runtimeInstance := newLockRuntime()

    name := "melody_lock_reacquire"

    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))
    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    var ownerId sql.NullInt64
    if ownerErr := sqldb.QueryRowContext(runtimeInstance.Context(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&ownerId); nil != ownerErr {
        t.Fatalf("read lock owner: %v", ownerErr)
    }
    if false == ownerId.Valid {
        t.Fatalf("expected the lock to be held by a session")
    }
    if _, killErr := sqldb.ExecContext(runtimeInstance.Context(), "KILL "+strconv.FormatInt(ownerId.Int64, 10)); nil != killErr {
        t.Logf("kill returned (tolerated): %v", killErr)
    }
    awaitKilledSessionRelease(t, sqldb, name)

    if refreshErr := lock.Refresh(runtimeInstance, lockcontract.RefreshOptions{}); nil == refreshErr {
        t.Fatalf("expected refresh to detect the lost lock")
    }

    reacquired, reacquireErr := lock.Acquire(runtimeInstance)
    if nil != reacquireErr || false == reacquired {
        t.Fatalf("expected re-acquire to succeed: %v %v", reacquired, reacquireErr)
    }

    var heldBy sql.NullInt64
    if heldErr := sqldb.QueryRowContext(runtimeInstance.Context(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&heldBy); nil != heldErr {
        t.Fatalf("read lock holder after re-acquire: %v", heldErr)
    }
    if false == heldBy.Valid {
        t.Fatalf("expected the lock to be genuinely held after re-acquire")
    }

    if releaseErr := lock.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }
}

func TestMysqlLock_AcquireAfterAKilledSessionTakesTheLockAfresh(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    name := "melody_lock_verify_error_release"

    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))

    acquired, acquireErr := lock.Acquire(newLockRuntime())
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    var ownerId sql.NullInt64
    if ownerErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&ownerId); nil != ownerErr {
        t.Fatalf("read lock owner: %v", ownerErr)
    }
    if false == ownerId.Valid {
        t.Fatalf("expected the lock to be held by a session")
    }
    if _, killErr := sqldb.ExecContext(context.Background(), "KILL "+strconv.FormatInt(ownerId.Int64, 10)); nil != killErr {
        t.Logf("kill returned (tolerated): %v", killErr)
    }

    var reacquired bool
    var reacquireErr error

    reacquireDeadline := time.Now().Add(10 * time.Second)
    for {
        reacquired, reacquireErr = lock.Acquire(newLockRuntime())
        if nil != reacquireErr || true == reacquired {
            break
        }
        if true == time.Now().After(reacquireDeadline) {
            break
        }

        time.Sleep(20 * time.Millisecond)
    }

    if nil != reacquireErr || false == reacquired {
        t.Fatalf("expected re-acquire after a genuine verify error: %v %v", reacquired, reacquireErr)
    }

    if releaseErr := lock.Release(newLockRuntime()); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }

    var holder sql.NullInt64
    if holderErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&holder); nil != holderErr {
        t.Fatalf("read lock holder: %v", holderErr)
    }
    if true == holder.Valid {
        t.Fatalf("lock was orphaned: still held by session %d after release", holder.Int64)
    }
}

func TestMysqlLock_AcquireCanceledRuntimeContextKeepsHeldLock(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    name := "melody_lock_acquire_canceled_ctx"

    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))

    acquired, acquireErr := lock.Acquire(newLockRuntime())
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    reacquired, reacquireErr := lock.Acquire(newLockRuntimeWithContext(cancelledContext))
    if nil != reacquireErr || false == reacquired {
        t.Fatalf("expected the re-acquire on a canceled context to report the lock as still held: %v %v", reacquired, reacquireErr)
    }

    var holder sql.NullInt64
    if holderErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&holder); nil != holderErr {
        t.Fatalf("read lock holder: %v", holderErr)
    }
    if false == holder.Valid {
        t.Fatal("a canceled request context released a lock this process still held")
    }

    if releaseErr := lock.Release(newLockRuntime()); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }
}

func TestMysqlLock_RefreshCanceledRuntimeContextKeepsHeldLock(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    name := "melody_lock_refresh_canceled_context_keeps_lock"

    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))

    acquired, acquireErr := lock.Acquire(newLockRuntime())
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if refreshErr := lock.Refresh(newLockRuntimeWithContext(cancelledContext), lockcontract.RefreshOptions{}); nil != refreshErr {
        t.Fatalf("expected refresh to succeed despite the canceled runtime context: %v", refreshErr)
    }

    var holder sql.NullInt64
    if holderErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&holder); nil != holderErr {
        t.Fatalf("read lock holder: %v", holderErr)
    }
    if false == holder.Valid {
        t.Fatalf("lock was released: a canceled runtime context must not release a still-held lock")
    }

    if releaseErr := lock.Release(newLockRuntime()); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }

    if holderErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&holder); nil != holderErr {
        t.Fatalf("read lock holder after release: %v", holderErr)
    }
    if true == holder.Valid {
        t.Fatalf("lock still held by session %d after release", holder.Int64)
    }
}

func TestMysqlLock_ReentrantAcquireDetectsLostLockWithoutRefresh(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    runtimeInstance := newLockRuntime()

    name := "melody_lock_reentrant_no_refresh"

    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))
    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    var ownerId sql.NullInt64
    if ownerErr := sqldb.QueryRowContext(runtimeInstance.Context(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&ownerId); nil != ownerErr {
        t.Fatalf("read lock owner: %v", ownerErr)
    }
    if false == ownerId.Valid {
        t.Fatalf("expected the lock to be held by a session")
    }
    if _, killErr := sqldb.ExecContext(runtimeInstance.Context(), "KILL "+strconv.FormatInt(ownerId.Int64, 10)); nil != killErr {
        t.Logf("kill returned (tolerated): %v", killErr)
    }

    /* Acquire probes with GET_LOCK(?, 0), which never waits, so the competitor below must not run before the kill has landed */
    awaitKilledSessionRelease(t, sqldb, name)

    competitor := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))
    competitorAcquired, competitorErr := competitor.Acquire(runtimeInstance)
    if nil != competitorErr || false == competitorAcquired {
        t.Fatalf("expected the competitor to acquire the freed lock: %v %v", competitorAcquired, competitorErr)
    }
    defer competitor.Release(runtimeInstance)

    stillHeld, reacquireErr := lock.Acquire(runtimeInstance)
    if true == stillHeld {
        lock.Release(runtimeInstance)
        t.Fatalf("reentrant Acquire returned true while the competitor holds the lock; mutual exclusion was violated (err=%v)", reacquireErr)
    }
}

func TestMysqlLock_ReleaseOnCanceledContextStillReleases(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())

    locker := NewLocker(database, LockerConfig{})
    name := "melody_lock_release_canceled_context"

    lock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{}))

    acquired, acquireErr := lock.Acquire(newLockRuntime())
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if releaseErr := lock.Release(newLockRuntimeWithContext(cancelledContext)); nil != releaseErr {
        t.Fatalf("expected release to succeed even with a canceled context: %v", releaseErr)
    }

    var holder sql.NullInt64
    if holderErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&holder); nil != holderErr {
        t.Fatalf("read lock holder: %v", holderErr)
    }
    if true == holder.Valid {
        t.Fatalf("lock was orphaned: still held by session %d after release on a canceled context", holder.Int64)
    }
}

func newOfflineLockDatabase(t *testing.T) *bun.DB {
    t.Helper()

    sqldb, openErr := sql.Open("mysql", "user:pass@tcp(127.0.0.1:3306)/db")
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    t.Cleanup(func() {
        sqldb.Close()
    })

    return bun.NewDB(sqldb, mysqldialect.New())
}

func TestNewLocker_DefaultReleaseTimeout(t *testing.T) {
    locker := NewLocker(newOfflineLockDatabase(t), LockerConfig{})

    if 5*time.Second != locker.releaseTimeout {
        t.Fatalf("expected the default release timeout 5s, got %s", locker.releaseTimeout)
    }
}

func TestBoundedLockName_ShortNamePassesThrough(t *testing.T) {
    name := "melody:command:something"

    if bounded := boundedLockName(name); bounded != name {
        t.Fatalf("expected a name within the MySQL limit to pass through unchanged, got %q", bounded)
    }
}

/* longer than MySQL's 64-character user-level-lock limit, which boundedLockName must fold */
func TestBoundedLockName_LongNameFitsMysqlLimit(t *testing.T) {
    name := "melody:command:" + strings.Repeat("a", 80)

    if mysqlLockNameMaxLength >= utf8.RuneCountInString(name) {
        t.Fatalf("test precondition: the name must exceed the MySQL limit")
    }

    bounded := boundedLockName(name)

    if got := utf8.RuneCountInString(bounded); got > mysqlLockNameMaxLength {
        t.Fatalf("bounded lock name has %d characters, exceeding the MySQL limit of %d", got, mysqlLockNameMaxLength)
    }
    if bounded == name {
        t.Fatalf("expected a name over the limit to be reduced, got the raw name")
    }
}

func TestBoundedLockName_DeterministicAndDistinct(t *testing.T) {
    first := "melody:command:" + strings.Repeat("a", 80)
    second := "melody:command:" + strings.Repeat("b", 80)

    if boundedLockName(first) != boundedLockName(first) {
        t.Fatalf("expected boundedLockName to be deterministic")
    }
    if boundedLockName(first) == boundedLockName(second) {
        t.Fatalf("expected different long names to map to different bounded lock names")
    }
}

func TestCreateLock_LongNameYieldsMysqlCompatibleLockName(t *testing.T) {
    locker := NewLocker(newOfflineLockDatabase(t), LockerConfig{Namespace: "melody_example"})

    name := "melody:command:" + strings.Repeat("a", 80)

    lock, isMysqlLock := mustCreateLock(locker.CreateLock(name, lockcontract.CreateLockOptions{})).(*mysqlLock)
    if false == isMysqlLock {
        t.Fatalf("expected a *mysqlLock")
    }

    if lock.name != name {
        t.Fatalf("expected the raw name to be retained for diagnostics, got %q", lock.name)
    }
    if got := utf8.RuneCountInString(lock.lockName); got > mysqlLockNameMaxLength {
        t.Fatalf("GET_LOCK would receive a %d-character name, which MySQL rejects", got)
    }
}

func TestNamespacedLockName_PutsTheNamespaceBeforeTheNameAndLeavesANameOnNoSchemaAlone(t *testing.T) {
    if "melody_example:job" != namespacedLockName("melody_example", "job") {
        t.Fatalf("expected the namespace before the name, got %q", namespacedLockName("melody_example", "job"))
    }

    if "job" != namespacedLockName("", "job") {
        t.Fatalf("expected a name on no schema left alone, got %q", namespacedLockName("", "job"))
    }

    if namespacedLockName("schema_a", "job") == namespacedLockName("schema_b", "job") {
        t.Fatal("expected two namespaces to ask the server for two names")
    }

    if got := utf8.RuneCountInString(namespacedLockName(strings.Repeat("s", 64), "job")); got > mysqlLockNameMaxLength {
        t.Fatalf("expected a long namespace folded within the server's limit, got %d characters", got)
    }
}

func TestMysqlLock_TwoNamespacesOnOneServerDoNotExcludeEachOtherAndTheDefaultIsTheSchema(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = sqldb.Close() })

    database := bun.NewDB(sqldb, mysqldialect.New())
    runtimeInstance := newLockRuntime()
    name := "melody-lock-namespace-" + strconv.FormatInt(time.Now().UnixNano(), 36)

    first := mustCreateLock(NewLocker(database, LockerConfig{Namespace: "tenant_a"}).CreateLock(name, lockcontract.CreateLockOptions{}))
    second := mustCreateLock(NewLocker(database, LockerConfig{Namespace: "tenant_b"}).CreateLock(name, lockcontract.CreateLockOptions{}))
    sameNamespace := mustCreateLock(NewLocker(database, LockerConfig{Namespace: "tenant_a"}).CreateLock(name, lockcontract.CreateLockOptions{}))
    schemaDefault := mustCreateLock(NewLocker(database, LockerConfig{}).CreateLock(name, lockcontract.CreateLockOptions{}))
    t.Cleanup(func() {
        for _, lock := range []lockcontract.Lock{first, second, sameNamespace, schemaDefault} {
            _ = lock.Release(newLockRuntime())
        }
    })

    for label, lock := range map[string]lockcontract.Lock{"tenant_a": first, "tenant_b": second, "the schema": schemaDefault} {
        if acquired, acquireErr := lock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
            t.Fatalf("%s: expected the lock taken under its own namespace, got %v, %v", label, acquired, acquireErr)
        }
    }

    if acquired, acquireErr := sameNamespace.Acquire(runtimeInstance); nil != acquireErr || true == acquired {
        t.Fatalf("expected the same namespace excluded, got %v, %v", acquired, acquireErr)
    }

    var holder sql.NullInt64
    if holderErr := sqldb.QueryRowContext(context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name).Scan(&holder); nil != holderErr || false == holder.Valid {
        t.Fatalf("expected the default namespace to be the connection's schema, got %v, %v", holder, holderErr)
    }
}

func TestNewLocker_ReleaseTimeoutOverridePropagatesToLock(t *testing.T) {
    locker := NewLocker(newOfflineLockDatabase(t), LockerConfig{ReleaseTimeout: bound.Of(2 * time.Second)})

    if 2*time.Second != locker.releaseTimeout {
        t.Fatalf("expected overridden release timeout 2s, got %s", locker.releaseTimeout)
    }

    lock, isMysqlLock := mustCreateLock(locker.CreateLock("name", lockcontract.CreateLockOptions{})).(*mysqlLock)
    if false == isMysqlLock {
        t.Fatalf("expected a *mysqlLock")
    }

    if 2*time.Second != lock.releaseTimeout {
        t.Fatalf("expected the lock to inherit the release timeout 2s, got %s", lock.releaseTimeout)
    }
}

func poisonProbeSelect(t *testing.T, lock *mysqlLock) {
    t.Helper()

    if _, poisonErr := lock.connection.ExecContext(
        context.Background(), "SET SESSION sql_select_limit = 0",
    ); nil != poisonErr {
        t.Fatalf("poison the pinned session: %v", poisonErr)
    }
}

func observeLockHolder(t *testing.T, database *sql.DB, name string) int64 {
    t.Helper()

    var holder sql.NullInt64
    if scanErr := database.QueryRowContext(
        context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name,
    ).Scan(&holder); nil != scanErr {
        t.Fatalf("observe the lock holder: %v", scanErr)
    }

    if false == holder.Valid {
        return 0
    }

    return holder.Int64
}

func TestMysqlLock_RefreshOnAnUnansweredProbeKeepsHeldLock(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    holderDb, holderErr := sql.Open("mysql", dsn)
    if nil != holderErr {
        t.Fatalf("open holder: %v", holderErr)
    }
    defer holderDb.Close()

    competitorDb, competitorErr := sql.Open("mysql", dsn)
    if nil != competitorErr {
        t.Fatalf("open competitor: %v", competitorErr)
    }
    defer competitorDb.Close()

    name := "melody_lock_refresh_unanswered_probe"

    lock, isMysqlLock := mustCreateLock(NewLocker(bun.NewDB(holderDb, mysqldialect.New()), LockerConfig{}).CreateLock(name, lockcontract.CreateLockOptions{})).(*mysqlLock)
    if false == isMysqlLock {
        t.Fatalf("expected a *mysqlLock")
    }

    competitor := mustCreateLock(NewLocker(bun.NewDB(competitorDb, mysqldialect.New()), LockerConfig{}).CreateLock(name, lockcontract.CreateLockOptions{}))

    if acquired, acquireErr := lock.Acquire(newLockRuntime()); nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }
    defer func() { _ = lock.Release(newLockRuntime()) }()

    holderBefore := observeLockHolder(t, competitorDb, name)
    if 0 == holderBefore {
        t.Fatalf("expected the lock to be held before the probe is poisoned")
    }

    poisonProbeSelect(t, lock)

    if refreshErr := lock.Refresh(newLockRuntime(), lockcontract.RefreshOptions{}); nil != refreshErr {
        t.Fatalf("expected the refresh to answer held over an unanswered probe on a live session, got: %v", refreshErr)
    }

    if nil == lock.connection {
        t.Fatalf("the pinned connection was dropped for a session that is still alive")
    }

    holderAfter := observeLockHolder(t, competitorDb, name)
    if holderBefore != holderAfter {
        t.Fatalf(
            "the lock changed hands over an unanswered probe: session %d held it, session %d holds it now",
            holderBefore, holderAfter,
        )
    }

    contended, contendedErr := competitor.Acquire(newLockRuntime())
    if nil != contendedErr {
        t.Fatalf("competitor acquire: %v", contendedErr)
    }
    if true == contended {
        _ = competitor.Release(newLockRuntime())
        t.Fatalf("a second holder entered the exclusive section after one unanswered probe")
    }
}

func TestMysqlLock_AcquireOnAnUnansweredVerifyKeepsHeldLock(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    holderDb, holderErr := sql.Open("mysql", dsn)
    if nil != holderErr {
        t.Fatalf("open holder: %v", holderErr)
    }
    defer holderDb.Close()

    competitorDb, competitorErr := sql.Open("mysql", dsn)
    if nil != competitorErr {
        t.Fatalf("open competitor: %v", competitorErr)
    }
    defer competitorDb.Close()

    name := "melody_lock_acquire_unanswered_verify"

    lock, isMysqlLock := mustCreateLock(NewLocker(bun.NewDB(holderDb, mysqldialect.New()), LockerConfig{}).CreateLock(name, lockcontract.CreateLockOptions{})).(*mysqlLock)
    if false == isMysqlLock {
        t.Fatalf("expected a *mysqlLock")
    }

    competitor := mustCreateLock(NewLocker(bun.NewDB(competitorDb, mysqldialect.New()), LockerConfig{}).CreateLock(name, lockcontract.CreateLockOptions{}))

    if acquired, acquireErr := lock.Acquire(newLockRuntime()); nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }
    defer func() { _ = lock.Release(newLockRuntime()) }()

    holderBefore := observeLockHolder(t, competitorDb, name)
    if 0 == holderBefore {
        t.Fatalf("expected the lock to be held before the verify is poisoned")
    }

    poisonProbeSelect(t, lock)

    reacquired, reacquireErr := lock.Acquire(newLockRuntime())
    if nil != reacquireErr {
        t.Fatalf("re-acquire over an unanswered verify: %v", reacquireErr)
    }
    if false == reacquired {
        t.Fatalf("the holder was told it does not hold a lock it is holding")
    }

    holderAfter := observeLockHolder(t, competitorDb, name)
    if holderBefore != holderAfter {
        t.Fatalf(
            "the lock was released and retaken over an unanswered verify: session %d held it, session %d holds it now",
            holderBefore, holderAfter,
        )
    }

    contended, _ := competitor.Acquire(newLockRuntime())
    if true == contended {
        _ = competitor.Release(newLockRuntime())
        t.Fatalf("a second holder entered the exclusive section after one unanswered verify")
    }
}

func TestMysqlLock_RefreshOnADeadSessionReportsTheLockLost(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    holderDb, holderErr := sql.Open("mysql", dsn)
    if nil != holderErr {
        t.Fatalf("open holder: %v", holderErr)
    }
    defer holderDb.Close()

    observerDb, observerErr := sql.Open("mysql", dsn)
    if nil != observerErr {
        t.Fatalf("open observer: %v", observerErr)
    }
    defer observerDb.Close()

    name := "melody_lock_refresh_dead_session"

    lock, isMysqlLock := mustCreateLock(NewLocker(bun.NewDB(holderDb, mysqldialect.New()), LockerConfig{}).CreateLock(name, lockcontract.CreateLockOptions{})).(*mysqlLock)
    if false == isMysqlLock {
        t.Fatalf("expected a *mysqlLock")
    }

    if acquired, acquireErr := lock.Acquire(newLockRuntime()); nil != acquireErr || false == acquired {
        t.Fatalf("expected acquire to succeed: %v %v", acquired, acquireErr)
    }

    var ownerId sql.NullInt64
    if ownerErr := observerDb.QueryRowContext(
        context.Background(), "SELECT IS_USED_LOCK(CONCAT(DATABASE(), ':', ?))", name,
    ).Scan(&ownerId); nil != ownerErr {
        t.Fatalf("read lock owner: %v", ownerErr)
    }
    if false == ownerId.Valid {
        t.Fatalf("expected the lock to be held by a session")
    }

    if _, killErr := observerDb.ExecContext(
        context.Background(), "KILL "+strconv.FormatInt(ownerId.Int64, 10),
    ); nil != killErr {
        t.Logf("kill returned (tolerated): %v", killErr)
    }

    /* KILL is asynchronous: the server flags the thread and the session goes only once it notices */
    deadline := time.Now().Add(10 * time.Second)
    var refreshErr error
    for {
        refreshErr = lock.Refresh(newLockRuntime(), lockcontract.RefreshOptions{})
        if nil != refreshErr || true == time.Now().After(deadline) {
            break
        }

        time.Sleep(20 * time.Millisecond)
    }

    if nil == refreshErr {
        t.Fatalf("expected the refresh to report the lock lost once its session was killed")
    }
    if nil != lock.connection {
        t.Fatalf("the pin survived a session that is gone")
    }
}

func TestMysqlLock_FailuresNameTheFoldedLockNameBesideTheName(t *testing.T) {
    sqldb, openErr := sql.Open("mysql", "melody:melody@tcp(127.0.0.1:1)/melody")
    if nil != openErr {
        t.Fatal(openErr)
    }
    database := bun.NewDB(sqldb, mysqldialect.New())
    if closeErr := database.Close(); nil != closeErr {
        t.Fatal(closeErr)
    }

    name := strings.Repeat("melody:lock:", 8)
    lock := mustCreateLock(NewLocker(database, LockerConfig{Namespace: "melody"}).CreateLock(name, lockcontract.CreateLockOptions{}))

    _, acquireErr := lock.Acquire(newLockRuntime())
    if nil == acquireErr {
        t.Fatal("expected the acquire on a closed database to fail")
    }

    var typed *exception.Error
    if false == errors.As(acquireErr, &typed) {
        t.Fatalf("expected an exception.Error, got %T", acquireErr)
    }

    if name != typed.Context()["name"] || namespacedLockName("melody", name) != typed.Context()["lockName"] {
        t.Fatalf("expected the context to carry the name and its folded form, got %v", typed.Context())
    }

    if name == namespacedLockName("melody", name) {
        t.Fatal("control: the probe name must be long enough to be folded")
    }

    refreshErr := lock.Refresh(newLockRuntime(), lockcontract.RefreshOptions{Ttl: bound.Of(time.Second)})
    if false == errors.As(refreshErr, &typed) || name != typed.Context()["name"] || namespacedLockName("melody", name) != typed.Context()["lockName"] {
        t.Fatalf("expected the refresh refusal to carry the name and its folded form, got %v", refreshErr)
    }
}

func TestMysqlLock_AnUnlimitedTtlAcquiresAndRefreshes(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    locker := NewLocker(bun.NewDB(sqldb, mysqldialect.New()), LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_lock_unlimited", lockcontract.CreateLockOptions{Ttl: bound.UnlimitedDuration()}))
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

func acquireOnTheRecordingDouble(t *testing.T, connector *releaseRecordingConnector, config LockerConfig) (*mysqlLock, int) {
    t.Helper()

    lock := mustCreateLock(NewLocker(newReleaseRecordingDatabase(t, connector), config).CreateLock("melody_release_budget", lockcontract.CreateLockOptions{})).(*mysqlLock)

    acquired, acquireErr := lock.Acquire(newReleaseRuntime(context.Background()))
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected the double to grant the lock: %v %v", acquired, acquireErr)
    }

    connects, _, _ := connector.counts()

    return lock, connects
}

func TestMysqlLock_ReleaseEndsAtTheCallersEarlierDeadlineAndEndsTheSession(t *testing.T) {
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

func TestMysqlLock_ReleaseEndsAtTheLockersEarlierBudget(t *testing.T) {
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

func TestMysqlLock_ACancelledCallerStillReleases(t *testing.T) {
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

func TestMysqlLock_ASuccessfulReleaseReturnsTheSessionToThePool(t *testing.T) {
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

func TestMysqlLock_ACallerDeadlineAlreadyPassedReleasesOnTheLockersBudget(t *testing.T) {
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

func TestMysqlLock_ANilOrTypedNilRuntimeReleasesOnTheLockersBudget(t *testing.T) {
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

func TestLocker_DoesNotAnswerTheSharedLeaseMark(t *testing.T) {
    if _, isSharedLease := any((*Locker)(nil)).(lockcontract.SharedLeaseLocker); true == isSharedLease {
        t.Fatalf("expected a session locker not to answer a lease shared by the replicas")
    }
}

func TestLock_AcquireRefusesANilRuntimeNamingTheDoor(t *testing.T) {
    lock := mustCreateLock(NewLocker(newMysqlDatabase(), LockerConfig{}).CreateLock("session", lockcontract.CreateLockOptions{}))

    var typedNil *scopelessRuntime
    for _, runtimeInstance := range []containercontract.Runtime{nil, typedNil} {
        acquired, acquireErr := lock.Acquire(runtimeInstance)
        if true == acquired || nil == acquireErr || "mysql.mysqlLock.Acquire" != exception.LogContext(acquireErr, exception.LogContextOptions{})["door"] {
            t.Fatalf("expected a refusal naming the door, got %v %v", acquired, acquireErr)
        }
    }
}

func TestMysqlLock_AReleaseOnASessionThatNoLongerHoldsTheLockIsAnError(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping mysql lock integration test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    locker := NewLocker(bun.NewDB(sqldb, mysqldialect.New()), LockerConfig{})
    runtimeInstance := newLockRuntime()

    lock := mustCreateLock(locker.CreateLock("melody_lock_release_not_held_test", lockcontract.CreateLockOptions{}))
    if acquired, acquireErr := lock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
        t.Fatalf("acquire: %v %v", acquired, acquireErr)
    }

    pinned := lock.(*mysqlLock)
    if _, execErr := pinned.connection.ExecContext(context.Background(), "DO RELEASE_ALL_LOCKS()"); nil != execErr {
        t.Fatalf("release all: %v", execErr)
    }

    if releaseErr := lock.Release(runtimeInstance); nil == releaseErr || false == strings.Contains(releaseErr.Error(), "does not hold the lock") {
        t.Fatalf("expected the release refused for a session that holds nothing, got %v", releaseErr)
    }

    if releaseErr := lock.Release(runtimeInstance); nil != releaseErr {
        t.Fatalf("expected a second release a no-op, got %v", releaseErr)
    }
}
