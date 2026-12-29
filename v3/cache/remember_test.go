package cache

import (
    "context"
    "errors"
    "math"
    "reflect"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    cachecontract "github.com/precision-soft/melody/v3/cache/contract"
    "github.com/precision-soft/melody/v3/clock"
    "github.com/precision-soft/melody/v3/exception"
)

func TestRemember_ReturnsCachedValueWithoutCallingCallback(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        10,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheInstance := NewManager(backend, NewJsonSerializer())

    setErr := cacheInstance.Set("k", "v", 0)
    if nil != setErr {
        t.Fatalf("set error: %v", setErr)
    }

    called := false
    value, rememberErr := Remember(
        cacheInstance,
        "k",
        time.Second,
        func(ctx context.Context) (any, error) {
            called = true
            return "new", nil
        },
        nil,
    )
    if nil != rememberErr {
        t.Fatalf("remember error: %v", rememberErr)
    }
    if true == called {
        t.Fatalf("expected callback not to be called on cache hit")
    }
    if "v" != value.(string) {
        t.Fatalf("expected cached value")
    }
}

func TestRemember_CallsCallbackAndStoresValue(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        10,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheInstance := NewManager(backend, NewJsonSerializer())

    called := false
    value, rememberErr := Remember(
        cacheInstance,
        "k",
        time.Second,
        func(ctx context.Context) (any, error) {
            called = true
            return "computed", nil
        },
        nil,
    )
    if nil != rememberErr {
        t.Fatalf("remember error: %v", rememberErr)
    }
    if false == called {
        t.Fatalf("expected callback to be called on cache miss")
    }
    if "computed" != value.(string) {
        t.Fatalf("unexpected value")
    }

    storedValue, exists, getErr := cacheInstance.Get("k")
    if nil != getErr {
        t.Fatalf("get error: %v", getErr)
    }
    if false == exists {
        t.Fatalf("expected value to be stored")
    }
    if "computed" != storedValue.(string) {
        t.Fatalf("expected stored value")
    }
}

func TestRemember_PropagatesCallbackErrorAndDoesNotStore(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        10,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheInstance := NewManager(backend, NewJsonSerializer())

    expectedErr := errors.New("callback error")

    _, rememberErr := Remember(
        cacheInstance,
        "k",
        time.Second,
        func(ctx context.Context) (any, error) {
            return nil, expectedErr
        },
        nil,
    )
    if nil == rememberErr {
        t.Fatalf("expected error")
    }
    if expectedErr.Error() != rememberErr.Error() {
        t.Fatalf("expected callback error to propagate")
    }

    _, exists, getErr := cacheInstance.Get("k")
    if nil != getErr {
        t.Fatalf("get error: %v", getErr)
    }
    if true == exists {
        t.Fatalf("expected value not to be stored")
    }
}

func TestRemember_ZeroTtlActsAsForever(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        10,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheInstance := NewManager(backend, NewJsonSerializer())

    _, rememberErr := Remember(
        cacheInstance,
        "k",
        0,
        func(ctx context.Context) (any, error) {
            return "v", nil
        },
        nil,
    )
    if nil != rememberErr {
        t.Fatalf("remember error: %v", rememberErr)
    }

    clockInstance.now = time.Unix(10+3600, 0)

    value, exists, getErr := cacheInstance.Get("k")
    if nil != getErr {
        t.Fatalf("get error: %v", getErr)
    }
    if false == exists {
        t.Fatalf("expected value to still exist with ttl=0")
    }
    if "v" != value.(string) {
        t.Fatalf("unexpected value")
    }
}

func TestRemember_ProtectAgainstStampede_ExecutesCallbackOnce(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        100,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(
        backend,
        NewJsonSerializer(),
    )

    releaseCallbackChannel := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        atomic.AddInt64(&callbackCalls, 1)
        <-releaseCallbackChannel
        return "value", nil
    }

    concurrency := 50

    var waitGroup sync.WaitGroup
    waitGroup.Add(concurrency)

    errorChannel := make(chan error, concurrency)

    for index := 0; index < concurrency; index++ {
        go func() {
            defer waitGroup.Done()

            value, err := Remember(
                cacheManager,
                "product.1",
                time.Minute,
                callback,
                nil,
            )
            if nil != err {
                errorChannel <- err
                return
            }
            if "value" != value {
                errorChannel <- errors.New("unexpected value")
                return
            }
        }()
    }

    deadline := time.NewTimer(2 * time.Second)
    defer deadline.Stop()

    for {
        if 1 == atomic.LoadInt64(&callbackCalls) {
            break
        }

        select {
        case <-time.After(5 * time.Millisecond):
            continue
        case <-deadline.C:
            t.Fatalf("expected callback to be called once before release, got %d", atomic.LoadInt64(&callbackCalls))
        }
    }

    close(releaseCallbackChannel)
    waitGroup.Wait()
    close(errorChannel)

    for err := range errorChannel {
        if nil != err {
            t.Fatalf("unexpected error: %v", err)
        }
    }

    if 1 != atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected callback to be called once, got %d", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRemember_StampedeProtectionDisabled_AllowsParallelCallbackCalls(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        100,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(
        backend,
        NewJsonSerializer(),
    )

    releaseCallbackChannel := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        atomic.AddInt64(&callbackCalls, 1)
        <-releaseCallbackChannel
        return "value", nil
    }

    concurrency := 50

    var waitGroup sync.WaitGroup
    waitGroup.Add(concurrency)

    option := NewDefaultRememberOption().
        WithStampedeProtectionEnabled(false).
        WithWaitTimeout(-1).
        WithCancelable(false)

    for index := 0; index < concurrency; index++ {
        go func() {
            defer waitGroup.Done()

            _, _ = Remember(
                cacheManager,
                "product.2",
                time.Minute,
                callback,
                option,
            )
        }()
    }

    deadline := time.NewTimer(2 * time.Second)
    defer deadline.Stop()

    for {
        if 2 <= atomic.LoadInt64(&callbackCalls) {
            break
        }

        select {
        case <-time.After(5 * time.Millisecond):
            continue
        case <-deadline.C:
            t.Fatalf("expected callback to be called at least twice before release, got %d", atomic.LoadInt64(&callbackCalls))
        }
    }

    close(releaseCallbackChannel)
    waitGroup.Wait()

    if 2 > atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected callback to be called at least twice, got %d", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRemember_WaitTimeoutIsPerCaller_DoesNotPoisonInFlightCall(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        100,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(
        backend,
        NewJsonSerializer(),
    )

    releaseCallbackChannel := make(chan struct{})
    callbackEnteredChannel := make(chan struct{}, 1)

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        if 1 == atomic.AddInt64(&callbackCalls, 1) {
            callbackEnteredChannel <- struct{}{}
        }
        <-releaseCallbackChannel
        return "value", nil
    }

    resultChannelA := make(chan error, 1)
    go func() {
        _, err := Remember(
            cacheManager,
            "product.3",
            time.Minute,
            callback,
            NewDefaultRememberOption().
                WithWaitTimeout(-1).
                WithCancelable(false),
        )
        resultChannelA <- err
    }()

    select {
    case <-callbackEnteredChannel:
    case <-time.After(10 * time.Second):
        close(releaseCallbackChannel)
        t.Fatalf("expected caller A to enter the callback")
    }

    resultChannelB := make(chan error, 1)
    go func() {
        _, err := Remember(
            cacheManager,
            "product.3",
            time.Minute,
            callback,
            NewDefaultRememberOption().
                WithWaitTimeout(100*time.Millisecond).
                WithCancelable(false),
        )
        resultChannelB <- err
    }()

    var errB error
    select {
    case errB = <-resultChannelB:
    case <-time.After(10 * time.Second):
        close(releaseCallbackChannel)
        t.Fatalf("expected caller B to time out while the callback is held")
    }

    if nil == errB || false == strings.Contains(errB.Error(), "timed out") {
        close(releaseCallbackChannel)
        t.Fatalf("expected timeout error for caller B, got %v", errB)
    }

    resultChannelC := make(chan any, 1)
    resultChannelCErr := make(chan error, 1)
    go func() {
        value, err := Remember(
            cacheManager,
            "product.3",
            time.Minute,
            callback,
            NewDefaultRememberOption().
                WithWaitTimeout(10*time.Second).
                WithCancelable(false),
        )
        resultChannelC <- value
        resultChannelCErr <- err
    }()

    /* C must join the flight B left, not read the value stored after the release */
    flightKey, _ := rememberSingleFlightKey(cacheManager, "product.3", false)
    shard := getRememberInFlightShard(flightKey)
    waiters := func() int64 {
        shard.mutex.Lock()
        defer shard.mutex.Unlock()

        call, exists := shard.inFlightByKey[flightKey]
        if false == exists {
            return 0
        }

        return call.waitersCount.Load()
    }

    deadline := time.Now().Add(5 * time.Second)
    for 2 != waiters() {
        if true == time.Now().After(deadline) {
            close(releaseCallbackChannel)
            t.Fatalf("expected callers A and C parked on one flight, got %d", waiters())
        }
        time.Sleep(time.Millisecond)
    }

    close(releaseCallbackChannel)

    errA := <-resultChannelA
    if nil != errA {
        t.Fatalf("unexpected error for caller A: %v", errA)
    }

    errC := <-resultChannelCErr
    if nil != errC {
        t.Fatalf("unexpected error for caller C: %v", errC)
    }

    valueC := <-resultChannelC
    if "value" != valueC {
        t.Fatalf("unexpected value for caller C")
    }

    if 1 != atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected callback to be called once, got %d", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRemember_CancelableLateJoinerIsNotPoisonedByCanceledCall(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        100,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(
        backend,
        NewJsonSerializer(),
    )

    callbackStarted := make(chan struct{})
    callbackCanceled := make(chan struct{})
    holdLeader := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        call := atomic.AddInt64(&callbackCalls, 1)
        if 1 == call {
            close(callbackStarted)
            <-ctx.Done()
            close(callbackCanceled)
            <-holdLeader

            return nil, ctx.Err()
        }

        return "fresh", nil
    }

    timedOutChannel := make(chan error, 1)
    go func() {
        _, err := Remember(
            cacheManager,
            "product.late-joiner",
            time.Minute,
            callback,
            NewDefaultRememberOption().
                WithWaitTimeout(30*time.Millisecond).
                WithCancelable(true),
        )
        timedOutChannel <- err
    }()

    <-callbackStarted

    timedOutErr := <-timedOutChannel
    if nil == timedOutErr {
        t.Fatalf("expected the only waiter to time out")
    }

    <-callbackCanceled

    joinerValueChannel := make(chan any, 1)
    joinerErrChannel := make(chan error, 1)
    go func() {
        value, err := Remember(
            cacheManager,
            "product.late-joiner",
            time.Minute,
            callback,
            NewDefaultRememberOption().
                WithWaitTimeout(2*time.Second).
                WithCancelable(true),
        )
        joinerValueChannel <- value
        joinerErrChannel <- err
    }()

    time.Sleep(20 * time.Millisecond)
    close(holdLeader)

    joinerValue := <-joinerValueChannel
    joinerErr := <-joinerErrChannel

    if nil != joinerErr {
        t.Fatalf("late joiner inherited the canceled call's poison: %v", joinerErr)
    }

    if "fresh" != joinerValue {
        t.Fatalf("unexpected late joiner value: %v", joinerValue)
    }

    if 2 != atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected the late joiner to lead a fresh computation, callback calls: %d", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRemember_CancelableGroupIsSeparatedFromNonCancelableGroup(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        100,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(
        backend,
        NewJsonSerializer(),
    )

    releaseCallbackNonCancelableChannel := make(chan struct{})
    releaseCallbackCancelableChannel := make(chan struct{})

    var nonCancelableCalls int64
    var cancelableCalls int64

    nonCancelableCallback := func(ctx context.Context) (any, error) {
        atomic.AddInt64(&nonCancelableCalls, 1)
        <-releaseCallbackNonCancelableChannel
        return "nonCancelable", nil
    }

    cancelableCallback := func(ctx context.Context) (any, error) {
        atomic.AddInt64(&cancelableCalls, 1)
        <-releaseCallbackCancelableChannel
        return "cancelable", nil
    }

    resultChannelNonCancelable := make(chan any, 1)
    resultChannelCancelable := make(chan any, 1)

    go func() {
        value, _ := Remember(
            cacheManager,
            "product.4",
            time.Minute,
            nonCancelableCallback,
            NewDefaultRememberOption().
                WithWaitTimeout(-1).
                WithCancelable(false),
        )
        resultChannelNonCancelable <- value
    }()

    go func() {
        value, _ := Remember(
            cacheManager,
            "product.4",
            time.Minute,
            cancelableCallback,
            NewDefaultRememberOption().
                WithWaitTimeout(-1).
                WithCancelable(true),
        )
        resultChannelCancelable <- value
    }()

    deadline := time.NewTimer(2 * time.Second)
    defer deadline.Stop()

    for {
        if 1 == atomic.LoadInt64(&nonCancelableCalls) && 1 == atomic.LoadInt64(&cancelableCalls) {
            break
        }

        select {
        case <-time.After(5 * time.Millisecond):
            continue
        case <-deadline.C:
            t.Fatalf("expected both callbacks to be called once, got nonCancelable=%d cancelable=%d", atomic.LoadInt64(&nonCancelableCalls), atomic.LoadInt64(&cancelableCalls))
        }
    }

    close(releaseCallbackNonCancelableChannel)
    close(releaseCallbackCancelableChannel)

    valueNonCancelable := <-resultChannelNonCancelable
    valueCancelable := <-resultChannelCancelable

    if "nonCancelable" != valueNonCancelable {
        t.Fatalf("unexpected nonCancelable value")
    }
    if "cancelable" != valueCancelable {
        t.Fatalf("unexpected cancelable value")
    }
}

/* the guard reads through the interface: a typed-nil Cache is a non-nil interface that passed the plain comparison and panicked on the first method call, on the request path, in place of the error the refusal promises */
func TestRemember_RefusesATypedNilCache(t *testing.T) {
    var typedNilManager *Manager

    _, rememberErr := Remember(
        typedNilManager,
        "k",
        time.Second,
        func(ctx context.Context) (any, error) {
            return "v", nil
        },
        nil,
    )
    if nil == rememberErr {
        t.Fatalf("expected the typed-nil cache to be refused")
    }
    if "cache instance is nil" != rememberErr.Error() {
        t.Fatalf("expected the nil-cache refusal, got: %v", rememberErr)
    }
}

/* the zero-value option is constructible from outside the package and silently disarmed the stampede protection it never asked to configure; it reads as the constructor defaults instead, so the leader is joined rather than raced */
func TestRemember_ZeroValueOptionKeepsStampedeProtection(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    releaseCallbackChannel := make(chan struct{})
    leaderStartedChannel := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        if 1 == atomic.AddInt64(&callbackCalls, 1) {
            close(leaderStartedChannel)
        }
        <-releaseCallbackChannel
        return "value", nil
    }

    leaderResultChannel := make(chan error, 1)
    go func() {
        _, err := Remember(cacheManager, "zero.value.option", time.Minute, callback, nil)
        leaderResultChannel <- err
    }()

    <-leaderStartedChannel

    joinerResultChannel := make(chan error, 1)
    joinerValueChannel := make(chan any, 1)
    go func() {
        value, err := Remember(cacheManager, "zero.value.option", time.Minute, callback, &RememberOption{})
        joinerValueChannel <- value
        joinerResultChannel <- err
    }()

    time.Sleep(20 * time.Millisecond)

    close(releaseCallbackChannel)

    if leaderErr := <-leaderResultChannel; nil != leaderErr {
        t.Fatalf("leader error: %v", leaderErr)
    }
    if joinerErr := <-joinerResultChannel; nil != joinerErr {
        t.Fatalf("joiner error: %v", joinerErr)
    }
    if "value" != <-joinerValueChannel {
        t.Fatalf("unexpected joiner value")
    }

    if 1 != atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected the zero-value option to join the in-flight leader, callback calls: %d", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRememberOption_ASetterOnTheZeroValueStartsFromTheDefaults(t *testing.T) {
    protectionOn := (&RememberOption{}).WithStampedeProtectionEnabled(true)
    if -1 != protectionOn.WaitTimeout() {
        t.Fatalf("expected the zero receiver to read as the defaults before the setter, got waitTimeout %v", protectionOn.WaitTimeout())
    }

    cancelable := (&RememberOption{}).WithCancelable(true)
    if false == cancelable.EnableStampedeProtection() || -1 != cancelable.WaitTimeout() {
        t.Fatalf("expected cancelability alone to leave the protection and the wait at their defaults, got %v/%v", cancelable.EnableStampedeProtection(), cancelable.WaitTimeout())
    }

    explicitNoWait := NewDefaultRememberOption().WithWaitTimeout(0)
    if 0 != explicitNoWait.WaitTimeout() {
        t.Fatalf("expected the constructor-built option to keep its explicit zero wait, got %v", explicitNoWait.WaitTimeout())
    }

    protectionOff := (&RememberOption{}).WithStampedeProtectionEnabled(false)
    if true == protectionOff.EnableStampedeProtection() {
        t.Fatalf("expected the deliberate protection-off setter to stay what it says")
    }
}

func TestRememberOption_ADeliberateProtectionOffWithZeroWaitStaysWhatItSays(t *testing.T) {
    option := NewDefaultRememberOption().
        WithStampedeProtectionEnabled(false).
        WithWaitTimeout(0)

    if true == option.EnableStampedeProtection() {
        t.Fatalf("expected protection to stay off when both fields land on their zero value, got it armed")
    }

    if 0 != option.WaitTimeout() {
        t.Fatalf("expected the explicit zero wait to survive, got %v", option.WaitTimeout())
    }
}

func TestRememberOption_AnUnspokenWaitReadsTheDefaultAndAnExplicitZeroReadsZero(t *testing.T) {
    unspoken := NewDefaultRememberOption().WithStampedeProtectionEnabled(false)
    if -1 != unspoken.WaitTimeout() {
        t.Fatalf("expected an unspoken wait to read the default -1, got %v", unspoken.WaitTimeout())
    }

    explicitZero := NewDefaultRememberOption().WithWaitTimeout(0)
    if 0 != explicitZero.WaitTimeout() {
        t.Fatalf("expected an explicit zero wait to read zero, got %v", explicitZero.WaitTimeout())
    }

    rawZero := &RememberOption{}
    if -1 != rawZero.WaitTimeout() {
        t.Fatalf("expected a value built outside the constructor to read the default -1, got %v", rawZero.WaitTimeout())
    }
}

func TestRemember_ADeliberateProtectionOffWithZeroWaitIsNotCoalesced(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    option := NewDefaultRememberOption().
        WithStampedeProtectionEnabled(false).
        WithWaitTimeout(0)

    releaseCallbackChannel := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        atomic.AddInt64(&callbackCalls, 1)
        <-releaseCallbackChannel
        return "value", nil
    }

    var waitGroup sync.WaitGroup
    waitGroup.Add(2)
    for index := 0; index < 2; index++ {
        go func() {
            defer waitGroup.Done()
            _, _ = Remember(cacheManager, "protection.off.zero.wait", time.Minute, callback, option)
        }()
    }

    time.Sleep(50 * time.Millisecond)
    close(releaseCallbackChannel)
    waitGroup.Wait()

    if 2 != atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected the protection-off option to run both callbacks, got %d — the two-off option collapsed to the defaults", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRemember_AZeroOptionPlusASetterAnswersTheMissWithTheValue(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    value, err := Remember(
        cacheManager,
        "zero.option.plus.setter",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return "computed", nil
        },
        (&RememberOption{}).WithStampedeProtectionEnabled(true),
    )
    if nil != err {
        t.Fatalf("expected the miss to answer the computed value, got error: %v", err)
    }

    if "computed" != value {
        t.Fatalf("unexpected value: %#v", value)
    }
}

/* a payload the serializer cannot decode is a miss, not a failure: the callback recomputes and its Set overwrites the corrupt payload, so the key heals instead of staying poisoned until an expiry a ttl of zero postpones forever */
func TestRemember_RecomputesOverACorruptPayload(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    if setErr := backend.Set("poisoned", []byte("{not json"), 0); nil != setErr {
        t.Fatalf("set error: %v", setErr)
    }

    value, rememberErr := Remember(
        cacheManager,
        "poisoned",
        0,
        func(ctx context.Context) (any, error) {
            return "healed", nil
        },
        nil,
    )
    if nil != rememberErr {
        t.Fatalf("expected the corrupt payload to be recomputed, got: %v", rememberErr)
    }
    if "healed" != value.(string) {
        t.Fatalf("unexpected value: %v", value)
    }

    storedValue, exists, getErr := cacheManager.Get("poisoned")
    if nil != getErr {
        t.Fatalf("expected the corrupt payload to have been overwritten, got: %v", getErr)
    }
    if false == exists || "healed" != storedValue.(string) {
        t.Fatalf("expected the healed value in the cache, got exists=%v value=%v", exists, storedValue)
    }
}

/* a typed-nil error from the callback reads as the success it means: boxed into a non-nil interface it would be memoized as the flight's failure and handed to every waiter */
func TestRemember_CallbackTypedNilErrorIsSuccess(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    value, rememberErr := Remember(
        cacheManager,
        "typed.nil.callback",
        time.Minute,
        func(ctx context.Context) (any, error) {
            var typedNil *testRememberError
            return "computed", typedNil
        },
        nil,
    )
    if nil != rememberErr {
        t.Fatalf("expected the typed-nil callback error to read as success, got: %v", rememberErr)
    }
    if "computed" != value.(string) {
        t.Fatalf("unexpected value: %v", value)
    }

    storedValue, exists, getErr := cacheManager.Get("typed.nil.callback")
    if nil != getErr || false == exists || "computed" != storedValue.(string) {
        t.Fatalf("expected the computed value to have been stored, got exists=%v value=%v err=%v", exists, storedValue, getErr)
    }
}

type testRememberError struct{}

func (instance *testRememberError) Error() string {
    return "test remember error"
}

type testValueKindCache struct {
    inner *Manager
}

func (instance testValueKindCache) Get(key string) (any, bool, error) {
    return instance.inner.Get(key)
}

func (instance testValueKindCache) Set(key string, value any, ttl time.Duration) error {
    return instance.inner.Set(key, value, ttl)
}

func (instance testValueKindCache) Delete(key string) error {
    return instance.inner.Delete(key)
}

func (instance testValueKindCache) Has(key string) (bool, error) {
    return instance.inner.Has(key)
}

func (instance testValueKindCache) Clear() error {
    return instance.inner.Clear()
}

func (instance testValueKindCache) Many(keys []string) (map[string]any, error) {
    return instance.inner.Many(keys)
}

func (instance testValueKindCache) SetMultiple(items map[string]any, ttl time.Duration) error {
    return instance.inner.SetMultiple(items, ttl)
}

func (instance testValueKindCache) DeleteMultiple(keys []string) error {
    return instance.inner.DeleteMultiple(keys)
}

func (instance testValueKindCache) Increment(key string, delta int64) (int64, error) {
    return instance.inner.Increment(key, delta)
}

func (instance testValueKindCache) Decrement(key string, delta int64) (int64, error) {
    return instance.inner.Decrement(key, delta)
}

func (instance testValueKindCache) Close() error {
    return instance.inner.Close()
}

/* a value-kind Cache has no address to tell two instances apart, so it gets no coalescing at all: one shared flight would hand a caller the value computed for somebody else's cache, and losing the stampede optimization is the price of never losing the answer */
func TestRemember_ValueKindCacheDoesNotCoalesce(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    valueKindCache := testValueKindCache{inner: NewManager(backend, NewJsonSerializer())}

    releaseCallbackChannel := make(chan struct{})
    firstStartedChannel := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        if 1 == atomic.AddInt64(&callbackCalls, 1) {
            close(firstStartedChannel)
        }
        <-releaseCallbackChannel
        return "value", nil
    }

    firstResultChannel := make(chan error, 1)
    go func() {
        _, err := Remember(valueKindCache, "value.kind", time.Minute, callback, nil)
        firstResultChannel <- err
    }()

    <-firstStartedChannel

    secondResultChannel := make(chan error, 1)
    go func() {
        _, err := Remember(valueKindCache, "value.kind", time.Minute, callback, nil)
        secondResultChannel <- err
    }()

    deadline := time.NewTimer(2 * time.Second)
    defer deadline.Stop()

    for {
        if 2 <= atomic.LoadInt64(&callbackCalls) {
            break
        }

        select {
        case <-time.After(5 * time.Millisecond):
            continue
        case <-deadline.C:
            close(releaseCallbackChannel)
            <-firstResultChannel
            <-secondResultChannel
            t.Fatalf("expected the second caller to run its own callback instead of coalescing, callback calls: %d", atomic.LoadInt64(&callbackCalls))
        }
    }

    close(releaseCallbackChannel)

    if firstErr := <-firstResultChannel; nil != firstErr {
        t.Fatalf("first caller error: %v", firstErr)
    }
    if secondErr := <-secondResultChannel; nil != secondErr {
        t.Fatalf("second caller error: %v", secondErr)
    }
}

type testPanickingSetCache struct {
    inner *Manager
}

func (instance *testPanickingSetCache) Get(key string) (any, bool, error) {
    return instance.inner.Get(key)
}

func (instance *testPanickingSetCache) Set(key string, value any, ttl time.Duration) error {
    panic("backend exploded")
}

func (instance *testPanickingSetCache) Delete(key string) error {
    return instance.inner.Delete(key)
}

func (instance *testPanickingSetCache) Has(key string) (bool, error) {
    return instance.inner.Has(key)
}

func (instance *testPanickingSetCache) Clear() error {
    return instance.inner.Clear()
}

func (instance *testPanickingSetCache) Many(keys []string) (map[string]any, error) {
    return instance.inner.Many(keys)
}

func (instance *testPanickingSetCache) SetMultiple(items map[string]any, ttl time.Duration) error {
    return instance.inner.SetMultiple(items, ttl)
}

func (instance *testPanickingSetCache) DeleteMultiple(keys []string) error {
    return instance.inner.DeleteMultiple(keys)
}

func (instance *testPanickingSetCache) Increment(key string, delta int64) (int64, error) {
    return instance.inner.Increment(key, delta)
}

func (instance *testPanickingSetCache) Decrement(key string, delta int64) (int64, error) {
    return instance.inner.Decrement(key, delta)
}

func (instance *testPanickingSetCache) Close() error {
    return instance.inner.Close()
}

/* the callback's own panics are recovered inside the safe wrapper, so what the leader's recover catches is the cache side, and the fabricated error says so instead of blaming a callback that never misbehaved */
func TestRemember_CacheSidePanicIsNotBlamedOnTheCallback(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    panickingCache := &testPanickingSetCache{inner: NewManager(backend, NewJsonSerializer())}

    _, rememberErr := Remember(
        panickingCache,
        "panicking.set",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return "computed", nil
        },
        nil,
    )
    if nil == rememberErr {
        t.Fatalf("expected the cache-side panic to surface as an error")
    }
    if "cache remember cache access panicked" != rememberErr.Error() {
        t.Fatalf("expected the cache-side panic message, got: %v", rememberErr)
    }
}

/* the scripted cache answers each Get from a queue and can be told to fail its Set, which is how the leader's own re-read — the one that runs after the caller already missed — is driven to each of its three outcomes deterministically rather than by racing two goroutines. */
type testScriptedCache struct {
    stateMutex   sync.Mutex
    getResults   []testScriptedGetResult
    getCallCount int
    setErr       error
    setCallCount int
}

type testScriptedGetResult struct {
    value  any
    exists bool
    err    error
}

func (instance *testScriptedCache) Get(key string) (any, bool, error) {
    instance.stateMutex.Lock()
    defer instance.stateMutex.Unlock()

    index := instance.getCallCount
    instance.getCallCount = instance.getCallCount + 1

    if index >= len(instance.getResults) {
        return nil, false, nil
    }

    result := instance.getResults[index]

    return result.value, result.exists, result.err
}

func (instance *testScriptedCache) Set(key string, value any, ttl time.Duration) error {
    instance.stateMutex.Lock()
    defer instance.stateMutex.Unlock()

    instance.setCallCount = instance.setCallCount + 1

    return instance.setErr
}

func (instance *testScriptedCache) setCalls() int {
    instance.stateMutex.Lock()
    defer instance.stateMutex.Unlock()

    return instance.setCallCount
}

func (instance *testScriptedCache) Delete(key string) error { return nil }

func (instance *testScriptedCache) Has(key string) (bool, error) { return false, nil }

func (instance *testScriptedCache) Clear() error { return nil }

func (instance *testScriptedCache) Many(keys []string) (map[string]any, error) {
    return map[string]any{}, nil
}

func (instance *testScriptedCache) SetMultiple(items map[string]any, ttl time.Duration) error {
    return nil
}

func (instance *testScriptedCache) DeleteMultiple(keys []string) error { return nil }

func (instance *testScriptedCache) Increment(key string, delta int64) (int64, error) {
    return 0, nil
}

func (instance *testScriptedCache) Decrement(key string, delta int64) (int64, error) {
    return 0, nil
}

func (instance *testScriptedCache) Close() error { return nil }

/* a cache failure that is NOT a corrupt payload ends Remember there. The healing branch beside it — a payload the serializer cannot decode is a miss and the callback recomputes over it — was pinned; this one, the ordinary "the cache is down" answer, was not, so a Remember that swallowed a dead backend and recomputed on every single request would have looked exactly like a cache that never hits. */
func TestRemember_ACacheFailureThatIsNotACorruptPayloadEndsThere(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(10, time.Hour, clockInstance)
    manager := NewManager(backend, NewJsonSerializer())

    if closeErr := backend.Close(); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    callbackCalled := false

    value, rememberErr := Remember(
        manager,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            callbackCalled = true
            return "computed", nil
        },
        nil,
    )

    if nil == rememberErr {
        t.Fatalf("expected the closed backend to end Remember, got %v", value)
    }

    if "cache backend is closed" != rememberErr.Error() {
        t.Fatalf("unexpected error: %v", rememberErr)
    }

    if true == callbackCalled {
        t.Fatalf("expected the callback not to run over a failed cache read")
    }

    /* with stampede protection on, the leader carries the same refusal one level down, so disarming this one changes nothing observable. Without protection there is no leader at all: this half is what proves the guard on its own position rather than on its sibling's. */
    callbackCalled = false

    value, rememberErr = Remember(
        manager,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            callbackCalled = true
            return "computed", nil
        },
        NewDefaultRememberOption().WithStampedeProtectionEnabled(false),
    )

    if nil == rememberErr {
        t.Fatalf("expected the closed backend to end Remember without stampede protection too, got %v", value)
    }

    if "cache backend is closed" != rememberErr.Error() {
        t.Fatalf("unexpected error without stampede protection: %v", rememberErr)
    }

    if true == callbackCalled {
        t.Fatalf("expected the callback not to run over a failed cache read without stampede protection")
    }
}

/* the leader re-reads the key before computing, and a value that appears meanwhile is served instead of recomputed — that re-read is the whole point of the single flight. The scripted cache makes the caller miss and the leader hit, which is the real interleaving: another process writes the key between the two reads. */
func TestRemember_TheLeaderServesAValueThatAppearedBetweenTheTwoReads(t *testing.T) {
    scriptedCache := &testScriptedCache{
        getResults: []testScriptedGetResult{
            {value: nil, exists: false, err: nil},
            {value: "written by somebody else", exists: true, err: nil},
        },
    }

    callbackCalled := false

    value, rememberErr := Remember(
        scriptedCache,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            callbackCalled = true
            return "computed", nil
        },
        nil,
    )

    if nil != rememberErr {
        t.Fatalf("unexpected error: %v", rememberErr)
    }

    if "written by somebody else" != value {
        t.Fatalf("expected the value found on the re-read, got %v", value)
    }

    if true == callbackCalled {
        t.Fatalf("expected the callback not to run once the re-read found a value")
    }

    if 0 != scriptedCache.setCalls() {
        t.Fatalf("expected nothing to be written over the value that was already there")
    }
}

/* a cache failure on the leader's re-read reaches every waiter as that failure, not as a recomputation: the leader completes the flight with the error, so the caller learns the cache is down instead of silently paying the callback on every request while believing it is cached. */
func TestRemember_ACacheFailureOnTheLeaderReReadCompletesTheFlightWithIt(t *testing.T) {
    scriptedCache := &testScriptedCache{
        getResults: []testScriptedGetResult{
            {value: nil, exists: false, err: nil},
            {value: nil, exists: false, err: errors.New("backend unreachable")},
        },
    }

    callbackCalled := false

    _, rememberErr := Remember(
        scriptedCache,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            callbackCalled = true
            return "computed", nil
        },
        nil,
    )

    if nil == rememberErr {
        t.Fatalf("expected the re-read failure to end the flight")
    }

    if "backend unreachable" != rememberErr.Error() {
        t.Fatalf("unexpected error: %v", rememberErr)
    }

    if true == callbackCalled {
        t.Fatalf("expected the callback not to run over a failed re-read")
    }
}

/* a write that fails after a successful computation is reported rather than swallowed. The value IS correct — the callback produced it — so a leader that answered it anyway would look right on this request and recompute on every following one, with the cache silently never filling; the caller has to learn the write failed. */
func TestRemember_AFailedWriteIsReportedRatherThanSwallowed(t *testing.T) {
    scriptedCache := &testScriptedCache{
        getResults: []testScriptedGetResult{
            {value: nil, exists: false, err: nil},
            {value: nil, exists: false, err: nil},
        },
        setErr: errors.New("disk full"),
    }

    _, rememberErr := Remember(
        scriptedCache,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return "computed", nil
        },
        nil,
    )

    if nil == rememberErr {
        t.Fatalf("expected the failed write to be reported")
    }

    if "disk full" != rememberErr.Error() {
        t.Fatalf("unexpected error: %v", rememberErr)
    }
}

/* with stampede protection deliberately off there is no leader and no flight, so both of its error exits belong to the direct path and neither was entered: a callback that failed and a write that failed both have to reach the caller, or the protection-off setting would silently become "always recompute, never report". */
func TestRemember_WithoutStampedeProtectionBothFailuresReachTheCaller(t *testing.T) {
    option := NewDefaultRememberOption().WithStampedeProtectionEnabled(false)

    scriptedCache := &testScriptedCache{}

    _, callbackFailureErr := Remember(
        scriptedCache,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return nil, errors.New("computation refused")
        },
        option,
    )

    if nil == callbackFailureErr || "computation refused" != callbackFailureErr.Error() {
        t.Fatalf("expected the callback failure to reach the caller, got %v", callbackFailureErr)
    }

    if 0 != scriptedCache.setCalls() {
        t.Fatalf("expected nothing to be written after a failed computation")
    }

    failingWriteCache := &testScriptedCache{setErr: errors.New("disk full")}

    _, writeFailureErr := Remember(
        failingWriteCache,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return "computed", nil
        },
        option,
    )

    if nil == writeFailureErr || "disk full" != writeFailureErr.Error() {
        t.Fatalf("expected the write failure to reach the caller, got %v", writeFailureErr)
    }
}

/* a callback that panics is turned into an error naming the callback, on BOTH paths — the flight's and the direct one — and the two messages differ on purpose: the leader's own recover blames the cache side, so a callback panic that fell through to it would send the reader looking at the backend. Without stampede protection there is no leader to catch it at all, and the panic would leave the caller's own goroutine. */
func TestRemember_ACallbackPanicIsReportedAsTheCallbacksOnBothPaths(t *testing.T) {
    for _, testCase := range []struct {
        name   string
        option *RememberOption
    }{
        {name: "with stampede protection", option: nil},
        {name: "without stampede protection", option: NewDefaultRememberOption().WithStampedeProtectionEnabled(false)},
    } {
        scriptedCache := &testScriptedCache{}

        value, rememberErr := Remember(
            scriptedCache,
            "key",
            time.Minute,
            func(ctx context.Context) (any, error) {
                panic("callback exploded")
            },
            testCase.option,
        )

        if nil == rememberErr {
            t.Fatalf("%s: expected the callback panic to surface as an error", testCase.name)
        }

        if "cache remember callback panicked" != rememberErr.Error() {
            t.Fatalf("%s: expected the callback to be blamed, got %v", testCase.name, rememberErr)
        }

        if nil != value {
            t.Fatalf("%s: expected no value from a panicking callback, got %v", testCase.name, value)
        }

        if 0 != scriptedCache.setCalls() {
            t.Fatalf("%s: expected nothing to be written after a panicking callback", testCase.name)
        }
    }
}

/* the last waiter of a cancelable flight cancels it, and the guard above that decision covers a call declared cancelable whose cancel function is absent. It is unreachable through Remember — the constructor builds the pair together — and stays as defense for a call assembled by hand: without it the last waiter leaving would dereference a nil function, inside a deferred call on the request path where the panic has no owner. */
func TestRememberInFlightCall_RemoveWaiterToleratesAnAbsentCancelFunction(t *testing.T) {
    shard := getRememberInFlightShard("absent.cancel.function")

    call := newRememberInFlightCall(true)
    call.cancelFunc = nil
    call.AddWaiter()

    call.RemoveWaiter(shard)

    if true == call.IsCanceled() {
        t.Fatalf("expected a call with no cancel function to stay uncanceled")
    }
}

func TestRemember_AnswersOneShapeOnMissAndHit(t *testing.T) {
    backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
    defer func() { _ = backend.Close() }()

    manager := NewManager(backend, NewJsonSerializer())

    callback := func(ctx context.Context) (any, error) {
        return 5, nil
    }

    missValue, missErr := Remember(manager, "remember:shape", time.Minute, callback, nil)
    if nil != missErr {
        t.Fatalf("miss failed: %v", missErr)
    }

    hitValue, hitErr := Remember(manager, "remember:shape", time.Minute, callback, nil)
    if nil != hitErr {
        t.Fatalf("hit failed: %v", hitErr)
    }

    if reflect.TypeOf(missValue) != reflect.TypeOf(hitValue) {
        t.Fatalf("expected one shape for one key, got %v on the miss and %v on the hit", reflect.TypeOf(missValue), reflect.TypeOf(hitValue))
    }

    if float64(5) != missValue.(float64) {
        t.Fatalf("expected the computing call to answer the stored shape, got %#v", missValue)
    }
}

func TestRemember_StampedeProtectedMissAnswersTheStoredShape(t *testing.T) {
    backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
    defer func() { _ = backend.Close() }()

    manager := NewManager(backend, NewJsonSerializer())

    value, rememberErr := Remember(
        manager,
        "remember:stampede-shape",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return map[string]int{"a": 1}, nil
        },
        NewDefaultRememberOption(),
    )
    if nil != rememberErr {
        t.Fatalf("remember failed: %v", rememberErr)
    }

    if _, isGenericMap := value.(map[string]any); false == isGenericMap {
        t.Fatalf("expected the protected miss to answer the stored generic shape, got %T", value)
    }
}

/* the recovery boundary keeps what the operator needs to act: the panic value travels as the cause so errors.Is still reaches the connection that refused, and the stack is captured on the goroutine that raised it. Stringified into the context alone, the framework's own idiom — a MustGet on a mistyped parameter — reached the record as a message and a cache key, with no file and no line anywhere. */
func TestExecuteRememberCallbackSafely_APanickingCallbackKeepsItsCauseAndItsStack(t *testing.T) {
    rootCause := errors.New("dial tcp 10.0.0.7:5432: connect: connection refused")

    panicValue := exception.NewError(
        "config parameter is not defined",
        map[string]any{"parameterName": "app.report.recipient"},
        rootCause,
    )

    _, callbackErr := executeRememberCallbackSafely(
        context.Background(),
        func(ctx context.Context) (any, error) {
            panic(panicValue)
        },
        "report:daily",
    )

    if nil == callbackErr {
        t.Fatal("expected the panic to surface as an error")
    }

    if false == errors.Is(callbackErr, rootCause) {
        t.Fatalf("expected the cause chain of the panicking error to survive, got %v", callbackErr)
    }

    typedErr, isTyped := callbackErr.(*exception.Error)
    if false == isTyped {
        t.Fatalf("expected a melody error, got %T", callbackErr)
    }

    stack, hasStack := typedErr.Context()["panicStack"]
    if false == hasStack {
        t.Fatalf("expected the recovery boundary to capture a stack, got context %v", typedErr.Context())
    }

    stackText, isString := stack.(string)
    if false == isString || false == strings.Contains(stackText, "executeRememberCallbackSafely") {
        t.Fatalf("expected the stack of the goroutine that raised the panic, got %v", stack)
    }
}

/* a typed-nil panic value must not reach the cause slot: its Error() dereferences a nil receiver, and the first render of the record would detonate inside the boundary that exists to write it. */
func TestExecuteRememberCallbackSafely_ATypedNilPanicValueIsNotHandedOnAsACause(t *testing.T) {
    var typedNil *exception.Error

    _, callbackErr := executeRememberCallbackSafely(
        context.Background(),
        func(ctx context.Context) (any, error) {
            panic(typedNil)
        },
        "report:daily",
    )

    if nil == callbackErr {
        t.Fatal("expected the panic to surface as an error")
    }

    typedErr, isTyped := callbackErr.(*exception.Error)
    if false == isTyped {
        t.Fatalf("expected a melody error, got %T", callbackErr)
    }

    if nil != typedErr.CauseErr() {
        t.Fatalf("expected a typed nil to answer no cause, got %v", typedErr.CauseErr())
    }

    /* the message renders, which is what a cause holding the typed nil would have taken away */
    if false == strings.Contains(callbackErr.Error(), "cache remember callback panicked") {
        t.Fatalf("unexpected message: %q", callbackErr.Error())
    }
}

/* the cache-side boundary carries the same discipline as its callback twin: a Get or Set that panicked hands its cause and its stack on rather than a flattened message. */
func TestExecuteRememberInFlightLeader_APanickingCacheAccessKeepsItsCauseAndItsStack(t *testing.T) {
    rootCause := errors.New("redis: client is closed")

    shard := getRememberInFlightShard("panicking-key")
    call := newRememberInFlightCall(false)
    call.AddWaiter()

    shard.mutex.Lock()
    shard.inFlightByKey["panicking-key"] = call
    shard.mutex.Unlock()

    go executeRememberInFlightLeader(
        &panickingRememberCache{panicValue: exception.NewError("cache get exploded", nil, rootCause)},
        shard,
        "panicking-key",
        "report:daily",
        time.Minute,
        call,
        func(ctx context.Context) (any, error) {
            return "value", nil
        },
    )

    _, waitErr := call.Wait(context.Background(), 5*time.Second, "report:daily")
    if nil == waitErr {
        t.Fatal("expected the cache-side panic to surface as an error")
    }

    if false == errors.Is(waitErr, rootCause) {
        t.Fatalf("expected the cause chain of the panicking cache to survive, got %v", waitErr)
    }

    typedErr, isTyped := waitErr.(*exception.Error)
    if false == isTyped {
        t.Fatalf("expected a melody error, got %T", waitErr)
    }

    stack, hasStack := typedErr.Context()["panicStack"]
    if false == hasStack {
        t.Fatalf("expected the cache-side boundary to capture a stack, got context %v", typedErr.Context())
    }

    /* the key alone proves nothing — an empty string under it is the same blindness with a heading */
    stackText, isString := stack.(string)
    if false == isString || false == strings.Contains(stackText, "executeRememberInFlightLeader") {
        t.Fatalf("expected the stack of the goroutine that raised the panic, got %v", stack)
    }
}

/* only Get is reached before the boundary under test, so the rest of the contract is embedded rather than written out */
type panickingRememberCache struct {
    cachecontract.Cache
    panicValue error
}

func (instance *panickingRememberCache) Get(key string) (any, bool, error) {
    panic(instance.panicValue)
}

func TestRemember_ACanceledCallerContextEndsThatWaitAndLeavesTheFlightForTheOthers(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        100,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    releaseCallbackChannel := make(chan struct{})
    callbackEnteredChannel := make(chan struct{})

    var callbackCalls int64
    callback := func(ctx context.Context) (any, error) {
        atomic.AddInt64(&callbackCalls, 1)
        close(callbackEnteredChannel)
        <-releaseCallbackChannel
        return "value", nil
    }

    leaderErrorChannel := make(chan error, 1)
    go func() {
        _, err := Remember(
            cacheManager,
            "report.daily",
            time.Minute,
            callback,
            NewDefaultRememberOption(),
        )
        leaderErrorChannel <- err
    }()

    <-callbackEnteredChannel

    abandonedContext, cancelAbandoned := context.WithCancel(context.Background())

    abandonedErrorChannel := make(chan error, 1)
    go func() {
        _, err := Remember(
            cacheManager,
            "report.daily",
            time.Minute,
            callback,
            NewDefaultRememberOption().WithContext(abandonedContext),
        )
        abandonedErrorChannel <- err
    }()

    /* the abandoned caller has to be parked on the flight before its context goes, or the cancellation would prove nothing about the wait */
    time.Sleep(50 * time.Millisecond)

    cancelAbandoned()

    select {
    case abandonedErr := <-abandonedErrorChannel:
        if nil == abandonedErr {
            t.Fatal("expected the abandoned caller to end with an error")
        }
        if false == errors.Is(abandonedErr, context.Canceled) {
            t.Fatalf("expected context.Canceled as the cause, got %v", abandonedErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the abandoned caller stayed parked after its context was canceled")
    }

    select {
    case leaderErr := <-leaderErrorChannel:
        t.Fatalf("the leader answered while its callback was still running: %v", leaderErr)
    default:
    }

    close(releaseCallbackChannel)

    select {
    case leaderErr := <-leaderErrorChannel:
        if nil != leaderErr {
            t.Fatalf("the leader was poisoned by the caller that left: %v", leaderErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the leader never answered")
    }

    if 1 != atomic.LoadInt64(&callbackCalls) {
        t.Fatalf("expected the callback to run once for the whole flight, ran %d times", atomic.LoadInt64(&callbackCalls))
    }
}

func TestRememberOption_ContextAnswersBackgroundUntilOneIsGiven(t *testing.T) {
    if context.Background() != NewDefaultRememberOption().Context() {
        t.Fatal("expected the constructor default to answer the background context")
    }

    if context.Background() != (&RememberOption{}).Context() {
        t.Fatal("expected the zero value to answer the background context")
    }

    callerContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    option := (&RememberOption{}).WithContext(callerContext)

    if callerContext != option.Context() {
        t.Fatal("expected the option to answer the context it was given")
    }

    if false == option.EnableStampedeProtection() {
        t.Fatal("expected a setter on the zero value to start from the constructor defaults")
    }

    if -1 != option.WaitTimeout() {
        t.Fatalf("expected the default wait to survive the context setter, got %s", option.WaitTimeout())
    }
}

func TestRemember_WithoutStampedeProtectionTheCallbackRunsUnderTheCallerContext(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(
        10,
        time.Hour,
        clockInstance,
    )
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    callerContext, cancelCaller := context.WithCancel(context.Background())

    var observedContextError error

    _, rememberErr := Remember(
        cacheManager,
        "report.uncoalesced",
        time.Minute,
        func(ctx context.Context) (any, error) {
            cancelCaller()
            observedContextError = ctx.Err()
            return "value", nil
        },
        NewDefaultRememberOption().
            WithStampedeProtectionEnabled(false).
            WithContext(callerContext),
    )
    if nil != rememberErr {
        t.Fatalf("remember error: %v", rememberErr)
    }

    if false == errors.Is(observedContextError, context.Canceled) {
        t.Fatalf("expected the uncoalesced callback to run under the caller context, saw %v", observedContextError)
    }
}

/* the constructor ships the released detached flight, so a waiter that leaves never cancels the computation; the cancelable flight is the opt-in WithCancelable(true), its mechanism proven by the cancelable-flight tests above */
func TestNewDefaultRememberOption_ArmsADetachedFlight(t *testing.T) {
    if true == NewDefaultRememberOption().IsCancelable() {
        t.Fatalf("expected the default remember option to arm a detached flight")
    }

    if true == (&RememberOption{}).WithWaitTimeout(time.Minute).IsCancelable() {
        t.Fatalf("expected the zero-value option to read the constructor's detached default")
    }
}

func deeplyNestedValue(depth int) any {
    var value any = "leaf"

    for level := 0; level < depth; level = level + 1 {
        value = map[string]any{"nested": value}
    }

    return value
}

/* the round-trip that makes one shape is also where a value the serializer encodes but cannot decode is found out — the JSON serializer has no depth ceiling on the way in and one on the way out; stored first, such a value was read back as a miss on every later call, recomputed, rewritten and refused again, so the refusal has to come before the store on both paths */
func TestRemember_AValueTheSerializerCannotReadBackIsNotStored(t *testing.T) {
    for _, option := range []*RememberOption{
        NewDefaultRememberOption(),
        NewDefaultRememberOption().WithStampedeProtectionEnabled(false),
    } {
        backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
        manager := NewManager(backend, NewJsonSerializer())

        calls := 0
        callback := func(ctx context.Context) (any, error) {
            calls = calls + 1

            return deeplyNestedValue(20000), nil
        }

        _, rememberErr := Remember(manager, "remember:unreadable", time.Minute, callback, option)
        if nil == rememberErr {
            t.Fatalf("expected the value the serializer cannot read back to be refused (protection %v)", option.EnableStampedeProtection())
        }

        if _, exists, _ := backend.Get("remember:unreadable"); true == exists {
            t.Fatalf("expected the refused value to stay out of the backend (protection %v)", option.EnableStampedeProtection())
        }

        if 1 != calls {
            t.Fatalf("expected the callback to run once, ran %d times (protection %v)", calls, option.EnableStampedeProtection())
        }

        _ = backend.Close()
    }
}

type forwardingNormalizerCache struct {
    cachecontract.Cache
    manager *Manager
}

func (instance *forwardingNormalizerCache) NormalizeStoredValue(value any) (any, error) {
    return instance.manager.NormalizeStoredValue(value)
}

/* the normalizer door is asked of the Cache handed to Remember, so a decorator over the manager reaches it only by implementing the door itself */
func TestRemember_ADecoratorThatForwardsTheNormalizerAnswersOneShape(t *testing.T) {
    backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
    defer func() { _ = backend.Close() }()

    manager := NewManager(backend, NewJsonSerializer())
    decorated := &forwardingNormalizerCache{Cache: manager, manager: manager}

    callback := func(ctx context.Context) (any, error) {
        return 5, nil
    }

    missValue, missErr := Remember(decorated, "remember:decorated", time.Minute, callback, NewDefaultRememberOption())
    if nil != missErr {
        t.Fatalf("miss failed: %v", missErr)
    }

    hitValue, hitErr := Remember(decorated, "remember:decorated", time.Minute, callback, NewDefaultRememberOption())
    if nil != hitErr {
        t.Fatalf("hit failed: %v", hitErr)
    }

    if reflect.TypeOf(missValue) != reflect.TypeOf(hitValue) {
        t.Fatalf("expected one shape through the decorator, got %v on the miss and %v on the hit", reflect.TypeOf(missValue), reflect.TypeOf(hitValue))
    }

    if float64(5) != missValue.(float64) {
        t.Fatalf("expected the decorated miss to answer the stored shape, got %#v", missValue)
    }
}

func TestRememberOption_WithContextLeavesTheSharedOptionUntouched(t *testing.T) {
    shared := NewDefaultRememberOption().WithWaitTimeout(time.Second)

    callerContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    derived := shared.WithContext(callerContext)

    if derived == shared {
        t.Fatalf("expected WithContext to answer a copy, got the receiver")
    }

    if callerContext != derived.Context() {
        t.Fatalf("expected the derived option to carry the context it was given")
    }

    if time.Second != derived.WaitTimeout() {
        t.Fatalf("expected the derived option to keep the shared configuration, got %v", derived.WaitTimeout())
    }

    if context.Background() != shared.Context() {
        t.Fatalf("expected the shared option to stay without a context")
    }
}

/* the uncoalesced path runs the callback under the caller's context, which is what makes the leak deterministic: a request that derived its option and was abandoned must not leave its cancellation in the shared option a later caller hands over as it is */
func TestRemember_ARequestDerivingFromASharedOptionLeavesNoContextBehind(t *testing.T) {
    backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
    defer func() { _ = backend.Close() }()

    manager := NewManager(backend, NewJsonSerializer())
    shared := NewDefaultRememberOption().WithStampedeProtectionEnabled(false)

    abandonedContext, abandon := context.WithCancel(context.Background())
    _ = shared.WithContext(abandonedContext)
    abandon()

    value, rememberErr := Remember(
        manager,
        "remember:shared-option",
        time.Minute,
        func(ctx context.Context) (any, error) {
            if nil != ctx.Err() {
                return nil, ctx.Err()
            }

            return "value", nil
        },
        shared,
    )
    if nil != rememberErr {
        t.Fatalf("expected the shared option to carry no context of the abandoned request, got %v", rememberErr)
    }

    if "value" != value {
        t.Fatalf("expected the value, got %#v", value)
    }
}

/* rememberWithABoundedWaitOnASlowCallback runs three calls under the option buildOption answers; cancelable only narrows the window the absence is read over, so the default variant reaches the flight through the constructor alone */
func rememberWithABoundedWaitOnASlowCallback(t *testing.T, buildOption func() *RememberOption, cancelable bool) (bool, int) {
    t.Helper()

    backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
    defer func() { _ = backend.Close() }()

    manager := NewManager(backend, NewJsonSerializer())

    /* the callback ends on the release, not on a clock, so no caller's timeout can lose a race with the flight's end */
    release := make(chan struct{})

    var calls atomic.Int64
    callback := func(ctx context.Context) (any, error) {
        calls.Add(1)

        select {
        case <-ctx.Done():
            return nil, ctx.Err()
        case <-release:
            return "value", nil
        }
    }

    for call := 0; call < 3; call = call + 1 {
        option := buildOption()

        if _, rememberErr := Remember(manager, "remember:bounded-wait", time.Minute, callback, option); nil == rememberErr {
            t.Fatalf("expected call %d to time out on the slow callback", call+1)
        }

        time.Sleep(20 * time.Millisecond)
    }

    close(release)

    /* a detached flight stores once released; a cancelled one never does, and an uncancelled one would store at once, so the absence is read over a shorter window */
    waitFor := 2 * time.Second
    if true == cancelable {
        waitFor = 250 * time.Millisecond
    }

    deadline := time.Now().Add(waitFor)
    for {
        _, exists, _ := backend.Get("remember:bounded-wait")
        if true == exists || false == time.Now().Before(deadline) {
            return exists, int(calls.Load())
        }

        time.Sleep(5 * time.Millisecond)
    }
}

/* pins the consequence of the opt-in rather than a repair: under WithCancelable(true) the lone waiter's timeout cancels the flight before it can store, and every call leads a fresh flight to the same end — the key is never populated; the sibling below pins the default the documentation names */
func TestRemember_AWaitTimeoutShorterThanTheCallbackWithCancelableOnNeverStores(t *testing.T) {
    stored, calls := rememberWithABoundedWaitOnASlowCallback(
        t,
        func() *RememberOption {
            return NewDefaultRememberOption().WithWaitTimeout(30 * time.Millisecond).WithCancelable(true)
        },
        true,
    )

    if true == stored {
        t.Fatalf("expected the cancelable flight to store nothing when every wait times out first")
    }

    if 3 != calls {
        t.Fatalf("expected a fresh flight per call, the callback ran %d times", calls)
    }
}

func TestRemember_AWaitTimeoutShorterThanTheCallbackUnderTheDetachedDefaultStoresForTheCallersAfter(t *testing.T) {
    stored, calls := rememberWithABoundedWaitOnASlowCallback(
        t,
        func() *RememberOption {
            return NewDefaultRememberOption().WithWaitTimeout(30 * time.Millisecond)
        },
        false,
    )

    if false == stored {
        t.Fatalf("expected the detached flight to store the value after the waiters left")
    }

    if 1 != calls {
        t.Fatalf("expected the later calls to coalesce on the one flight, the callback ran %d times", calls)
    }
}

func TestRemember_AWaitTimeoutShorterThanTheCallbackWithCancelableOffStoresForTheCallersAfter(t *testing.T) {
    stored, calls := rememberWithABoundedWaitOnASlowCallback(
        t,
        func() *RememberOption {
            return NewDefaultRememberOption().WithWaitTimeout(30 * time.Millisecond).WithCancelable(false)
        },
        false,
    )

    if false == stored {
        t.Fatalf("expected the detached flight to store the value after the waiters left")
    }

    if 1 != calls {
        t.Fatalf("expected the later calls to coalesce on the one flight, the callback ran %d times", calls)
    }
}

/* the zero value is the one shared option the package documents as constructible outside the constructor, and normalising it on the receiver wrote the shared option on every first derivation — the race WithContext exists to close, in a narrower shape; the copy is normalised instead */
func TestRememberOption_WithContextLeavesAZeroValueSharedOptionUntouched(t *testing.T) {
    shared := &RememberOption{}

    callerContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    derived := shared.WithContext(callerContext)

    if (RememberOption{}) != *shared {
        t.Fatalf("expected the zero-value shared option to stay the zero value, got %+v", *shared)
    }

    if false == derived.EnableStampedeProtection() || callerContext != derived.Context() {
        t.Fatalf("expected the derived option to carry the constructor defaults and the context, got protection %v", derived.EnableStampedeProtection())
    }
}

/* the round-trip runs before the store, so a value the serializer cannot ENCODE is refused by the normalizer rather than by the store: the refusal keeps naming the key and the operation, as the store's own serialization refusal did, instead of answering the bare serializer error */
func TestRemember_AValueTheSerializerCannotEncodeIsRefusedNamingTheKey(t *testing.T) {
    for _, option := range []*RememberOption{
        NewDefaultRememberOption(),
        NewDefaultRememberOption().WithStampedeProtectionEnabled(false),
    } {
        backend := NewInMemoryBackend(0, time.Minute, clock.NewSystemClock())
        manager := NewManager(backend, NewJsonSerializer())

        _, rememberErr := Remember(manager, "remember:unencodable", time.Minute, func(ctx context.Context) (any, error) {
            return math.NaN(), nil
        }, option)
        if nil == rememberErr || "cache value serialization failed" != rememberErr.Error() {
            t.Fatalf("expected the unencodable value to be refused under the framework's message, got %v (protection %v)", rememberErr, option.EnableStampedeProtection())
        }

        if "remember:unencodable" != exception.LogContext(rememberErr)["key"] {
            t.Fatalf("expected the refusal to name the key, got %v (protection %v)", exception.LogContext(rememberErr), option.EnableStampedeProtection())
        }

        if _, exists, _ := backend.Get("remember:unencodable"); true == exists {
            t.Fatalf("expected the refused value to stay out of the backend (protection %v)", option.EnableStampedeProtection())
        }

        _ = backend.Close()
    }
}

/* zzTypedNilContext dereferences its receiver in every method, which is what an application's own context wrapper does: without that a typed nil would answer happily and the guard it breaks could not be seen (§the double must be handed the failure the guard prevents). */
type zzTypedNilContext struct {
    parent context.Context
}

func (instance *zzTypedNilContext) Deadline() (time.Time, bool) { return instance.parent.Deadline() }
func (instance *zzTypedNilContext) Done() <-chan struct{}       { return instance.parent.Done() }
func (instance *zzTypedNilContext) Err() error                  { return instance.parent.Err() }
func (instance *zzTypedNilContext) Value(key any) any           { return instance.parent.Value(key) }

/* a typed-nil caller context is a context.Context that is not nil, so Context answers context.Background for it, as its GoDoc promises */
func TestRememberOption_ATypedNilCallerContextAnswersBackground(t *testing.T) {
    var absentContext *zzTypedNilContext

    option := (&RememberOption{}).WithContext(absentContext)

    if context.Background() != option.Context() {
        t.Fatalf("expected the background context for a typed-nil caller context, got %#v", option.Context())
    }

    select {
    case <-option.Context().Done():
        t.Fatalf("expected the background context never to be done")
    default:
    }
}

func TestRemember_EveryCallerOfOneFlightOwnsItsAnswer(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    releaseCallbackChannel := make(chan struct{})
    callback := func(ctx context.Context) (any, error) {
        <-releaseCallbackChannel
        return map[string]any{"owner": "none"}, nil
    }

    flightKey, _ := rememberSingleFlightKey(cacheManager, "report.shared", NewDefaultRememberOption().IsCancelable())
    shard := getRememberInFlightShard(flightKey)
    waiters := func() int64 {
        shard.mutex.Lock()
        defer shard.mutex.Unlock()

        call, exists := shard.inFlightByKey[flightKey]
        if false == exists {
            return 0
        }

        return call.waitersCount.Load()
    }

    callers := 3
    answers := make(chan map[string]any, callers)
    for index := 0; index < callers; index++ {
        go func() {
            value, _ := Remember(cacheManager, "report.shared", time.Minute, callback, NewDefaultRememberOption())
            answer, _ := value.(map[string]any)
            answers <- answer
        }()
    }

    deadline := time.Now().Add(2 * time.Second)
    for int64(callers) != waiters() {
        if true == time.Now().After(deadline) {
            t.Fatalf("expected %d callers parked on one flight, got %d", callers, waiters())
        }
        time.Sleep(time.Millisecond)
    }

    close(releaseCallbackChannel)

    received := make([]map[string]any, 0, callers)
    for index := 0; index < callers; index++ {
        answer := <-answers
        if nil == answer {
            t.Fatalf("expected every caller answered the map")
        }
        received = append(received, answer)
    }

    for index, answer := range received {
        answer["owner"] = index
    }

    for index, answer := range received {
        if index != answer["owner"] {
            t.Fatalf("expected caller %d to own its answer, another caller's write reached it: %v", index, answer["owner"])
        }
    }
}

/* the callback keeps the map it returned and writes it once the flight has answered its first caller, which is what a callback memoizing its own result does; every other caller answers the value as it was computed, whatever the callback writes after. Run under the race detector, a waiter copying the callback's own map is also a data race. */
func TestRemember_AWaiterNeverReadsTheValueTheCallbackKept(t *testing.T) {
    clockInstance := &cacheTestClock{now: time.Unix(10, 0)}

    backend := NewInMemoryBackend(100, time.Hour, clockInstance)
    defer backend.Close()

    cacheManager := NewManager(backend, NewJsonSerializer())

    var kept map[string]any
    releaseCallbackChannel := make(chan struct{})
    callback := func(ctx context.Context) (any, error) {
        <-releaseCallbackChannel
        kept = map[string]any{"owner": "none"}
        return kept, nil
    }

    flightKey, _ := rememberSingleFlightKey(cacheManager, "report.kept", NewDefaultRememberOption().IsCancelable())
    shard := getRememberInFlightShard(flightKey)
    waiters := func() int64 {
        shard.mutex.Lock()
        defer shard.mutex.Unlock()

        call, exists := shard.inFlightByKey[flightKey]
        if false == exists {
            return 0
        }

        return call.waitersCount.Load()
    }

    callers := 32
    answers := make(chan map[string]any, callers)
    for index := 0; index < callers; index++ {
        go func() {
            value, _ := Remember(cacheManager, "report.kept", time.Minute, callback, NewDefaultRememberOption())
            answer, _ := value.(map[string]any)
            answers <- answer
        }()
    }

    deadline := time.Now().Add(2 * time.Second)
    for int64(callers) != waiters() {
        if true == time.Now().After(deadline) {
            t.Fatalf("expected %d callers parked on one flight, got %d", callers, waiters())
        }
        time.Sleep(time.Millisecond)
    }

    close(releaseCallbackChannel)

    received := []map[string]any{<-answers}

    for index := 0; index < 1000; index++ {
        kept["owner"] = "callback"
        kept["write"] = index
    }

    for index := 1; index < callers; index++ {
        received = append(received, <-answers)
    }

    for index, answer := range received {
        if nil == answer {
            t.Fatalf("expected caller %d answered the map", index)
        }

        if "none" != answer["owner"] || 1 != len(answer) {
            t.Fatalf("expected caller %d to answer the value as computed, the callback's later write reached it: %v", index, answer)
        }
    }
}

type refusingNormalizerScriptedCache struct {
    *testScriptedCache
}

func (instance *refusingNormalizerScriptedCache) NormalizeStoredValue(value any) (any, error) {
    return nil, errors.New("the stored shape cannot be read back")
}

/* a value the leader finds stored but cannot copy is answered as a hit outside a flight answers it: the first caller takes the value read, and every other caller reads its own, so no two callers share it and the stored bytes do not answer differently because callers coalesced */
func TestRemember_AStoredValueTheLeaderCannotCopyIsAnsweredAsAPlainHit(t *testing.T) {
    scriptedCache := &refusingNormalizerScriptedCache{
        testScriptedCache: &testScriptedCache{
            getResults: []testScriptedGetResult{
                {value: nil, exists: false, err: nil},
                {value: map[string]any{"owner": "none"}, exists: true, err: nil},
            },
        },
    }

    value, rememberErr := Remember(
        scriptedCache,
        "key",
        time.Minute,
        func(ctx context.Context) (any, error) {
            return "computed", nil
        },
        nil,
    )

    stored, isMap := value.(map[string]any)
    if nil != rememberErr || false == isMap || "none" != stored["owner"] {
        t.Fatalf("expected the stored value answered as a hit answers it, got %v (%v)", value, rememberErr)
    }
}

/* the callers after the first each read their own stored value through the cache, so a value the leader could not copy reaches no two of them as one map */
func TestRemember_EveryWaiterReadsItsOwnValueTheLeaderCannotCopy(t *testing.T) {
    first := map[string]any{"owner": "first"}
    second := map[string]any{"owner": "second"}
    scriptedCache := &refusingNormalizerScriptedCache{
        testScriptedCache: &testScriptedCache{
            getResults: []testScriptedGetResult{
                {value: first, exists: true, err: nil},
                {value: second, exists: true, err: nil},
                {value: nil, exists: false, err: nil},
            },
        },
    }

    computations := 0
    call := newRememberInFlightCall(false)
    executeRememberInFlightLeader(scriptedCache, &rememberInFlightShard{inFlightByKey: map[string]*rememberInFlightCall{}}, "key", "key", time.Minute, call, func(ctx context.Context) (any, error) {
        computations++

        return "computed", nil
    })

    firstAnswer, firstErr := call.answer()
    secondAnswer, secondErr := call.answer()
    if nil != firstErr || nil != secondErr {
        t.Fatalf("expected both callers answered, got %v and %v", firstErr, secondErr)
    }

    if "first" != firstAnswer.(map[string]any)["owner"] || "second" != secondAnswer.(map[string]any)["owner"] {
        t.Fatalf("expected the first caller the leader's read and the second its own, got %v and %v", firstAnswer, secondAnswer)
    }

    /* the entry gone before the third caller read it is a miss: the caller computes as a lone miss would, and this cache refuses to store any value, the computed one included */
    if _, goneErr := call.answer(); nil == goneErr || 1 != computations || false == strings.Contains(goneErr.Error(), "cache value serialization failed") {
        t.Fatalf("expected the waiter to compute over the vanished entry and the store's refusal answered, got %v after %d computations", goneErr, computations)
    }
}

/* mapRefusingScriptedCache cannot copy a stored map and copies anything else unchanged */
type mapRefusingScriptedCache struct {
    *testScriptedCache
}

func (instance *mapRefusingScriptedCache) NormalizeStoredValue(value any) (any, error) {
    if _, isMap := value.(map[string]any); true == isMap {
        return nil, errors.New("the stored shape cannot be read back")
    }

    return value, nil
}

func TestRemember_AWaiterComputesWhenTheUncopyableEntryVanishedBeforeItsRead(t *testing.T) {
    scriptedCache := &mapRefusingScriptedCache{
        testScriptedCache: &testScriptedCache{
            getResults: []testScriptedGetResult{
                {value: map[string]any{"owner": "leader"}, exists: true, err: nil},
                {value: nil, exists: false, err: nil},
            },
        },
    }

    computations := 0
    call := newRememberInFlightCall(false)
    executeRememberInFlightLeader(scriptedCache, &rememberInFlightShard{inFlightByKey: map[string]*rememberInFlightCall{}}, "key", "key", time.Minute, call, func(ctx context.Context) (any, error) {
        computations++

        return "computed", nil
    })

    if _, firstErr := call.answer(); nil != firstErr {
        t.Fatalf("expected the first caller answered the leader's read, got %v", firstErr)
    }

    secondAnswer, secondErr := call.answer()
    if nil != secondErr || "computed" != secondAnswer || 1 != computations || 1 != scriptedCache.setCallCount {
        t.Fatalf("expected the waiter to compute and store over the vanished entry, got %v (%v) after %d computations and %d stores", secondAnswer, secondErr, computations, scriptedCache.setCallCount)
    }
}
