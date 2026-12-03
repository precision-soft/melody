package main

import (
    pgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    "github.com/precision-soft/melody/v4/bound"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
)

/* runPgsqlLockCheck drives the v4 session advisory locker against a live postgres: two locks on one name each pin a backend session of their own, so the second is denied while the first holds and takes the lock once it is released. A session lock has no lease, so the unlimited ttl a lease locker refuses is admitted here */
func runPgsqlLockCheck(dsn string) {
    database := openPostgres(dsn)
    defer database.Close()

    locker := pgsql.NewLocker(database, pgsql.LockerConfig{})

    holder := mustCreateLock(locker, "melody:e2e:v4:advisory")
    contender := mustCreateLock(locker, "melody:e2e:v4:advisory")

    if acquired, acquireErr := holder.Acquire(newRuntime()); nil != acquireErr || false == acquired {
        fail("v4 pgsql lock: the holder did not acquire a free advisory lock (%v, %v)", acquired, acquireErr)
    }
    pass("v4 pgsql lock: the holder acquired the advisory lock")

    if acquired, acquireErr := contender.Acquire(newRuntime()); nil != acquireErr || true == acquired {
        fail("v4 pgsql lock: the contender answered %v (%v) while the lock is held, wanted a denial", acquired, acquireErr)
    }
    pass("v4 pgsql lock: the contender was denied while the lock is held (mutual exclusion)")

    if releaseErr := holder.Release(newRuntime()); nil != releaseErr {
        fail("v4 pgsql lock: holder release: %v", releaseErr)
    }
    if acquired, acquireErr := contender.Acquire(newRuntime()); nil != acquireErr || false == acquired {
        fail("v4 pgsql lock: the contender did not take the released lock (%v, %v)", acquired, acquireErr)
    }
    pass("v4 pgsql lock: the holder released and the contender acquired (hand-off)")

    if releaseErr := contender.Release(newRuntime()); nil != releaseErr {
        fail("v4 pgsql lock: contender release: %v", releaseErr)
    }
    pass("v4 pgsql lock: the contender released the lock")
}

func mustCreateLock(locker *pgsql.Locker, name string) lockcontract.Lock {
    lock, createErr := locker.CreateLock(name, lockcontract.CreateLockOptions{Ttl: bound.UnlimitedDuration()})
    if nil != createErr {
        fail("v4 pgsql lock: a session lock refused the unlimited ttl: %v", createErr)
    }

    return lock
}
