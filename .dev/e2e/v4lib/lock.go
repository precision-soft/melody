package main

import (
    "context"
    "errors"
    "fmt"
    "sync"
    "sync/atomic"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
)

/* runRunExclusiveCheck drives lock.RunExclusive over the live redis lease locker: a contender is turned away while the holder runs, the lock is released when the callback returns, a failing callback's error reaches the caller with the lock still released, and an unreachable store fails closed */
func runRunExclusiveCheck(address string) {
    runtimeInstance := newRuntime()

    connection := openRedisConnection(runtimeInstance, address, "run exclusive")
    defer connection.CloseWithContext(runtimeInstance.Context())

    locker := melodyrueidis.NewLocker(connection, melodyrueidis.LockerConfig{})
    name := fmt.Sprintf("e2e.exclusive.%d", time.Now().UnixNano())
    options := lock.ExclusiveOptions{Ttl: bound.Of(30 * time.Second)}

    var contenderRan atomic.Bool
    holderInside := make(chan struct{})
    holderMayFinish := make(chan struct{})

    var waitGroup sync.WaitGroup
    var holderRan bool
    var holderErr error

    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()

        holderRan, holderErr = lock.RunExclusive(newRuntime(), locker, name, options, func(containercontract.Runtime) error {
            close(holderInside)
            <-holderMayFinish

            return nil
        })
    }()

    <-holderInside

    contenderReported, contenderErr := lock.RunExclusive(newRuntime(), locker, name, options, func(containercontract.Runtime) error {
        contenderRan.Store(true)

        return nil
    })
    if nil != contenderErr || true == contenderReported || true == contenderRan.Load() {
        fail("v4 run exclusive: the contender answered ran=%v (%v), callback ran=%v, while the lock was held", contenderReported, contenderErr, contenderRan.Load())
    }
    pass("v4 run exclusive turned the contender away while the lock was held")

    close(holderMayFinish)
    waitGroup.Wait()
    if nil != holderErr || false == holderRan {
        fail("v4 run exclusive: the holder answered ran=%v (%v)", holderRan, holderErr)
    }
    pass("v4 run exclusive ran the holder's callback to completion")

    if nextRan, nextErr := lock.RunExclusive(newRuntime(), locker, name, options, func(containercontract.Runtime) error { return nil }); nil != nextErr || false == nextRan {
        fail("v4 run exclusive: the next tick answered ran=%v (%v): the lock outlived the callback", nextRan, nextErr)
    }
    pass("v4 run exclusive released the lock when the callback returned (next tick ran)")

    sentinel := errors.New("work failed")
    failedRan, failedErr := lock.RunExclusive(newRuntime(), locker, name, options, func(containercontract.Runtime) error { return sentinel })
    if false == failedRan || false == errors.Is(failedErr, sentinel) {
        fail("v4 run exclusive: a failing callback answered ran=%v (%v), wanted ran with its own error", failedRan, failedErr)
    }
    if afterRan, afterErr := lock.RunExclusive(newRuntime(), locker, name, options, func(containercontract.Runtime) error { return nil }); nil != afterErr || false == afterRan {
        fail("v4 run exclusive: a failing callback left the lock held (next tick ran=%v, %v)", afterRan, afterErr)
    }
    pass("v4 run exclusive surfaced the callback's error and still released the lock")

    brokenConnection := openRedisConnection(runtimeInstance, address, "run exclusive")
    _ = brokenConnection.CloseWithContext(runtimeInstance.Context())

    var brokenCallbackRan atomic.Bool
    brokenRan, brokenErr := lock.RunExclusive(newRuntime(), melodyrueidis.NewLocker(brokenConnection, melodyrueidis.LockerConfig{}), name, options, func(containercontract.Runtime) error {
        brokenCallbackRan.Store(true)

        return nil
    })
    if nil == brokenErr || true == brokenRan || true == brokenCallbackRan.Load() {
        fail("v4 run exclusive: an unreachable store answered ran=%v (%v), callback ran=%v, wanted a refusal with the error", brokenRan, brokenErr, brokenCallbackRan.Load())
    }
    pass("v4 run exclusive failed closed on an unreachable store")
}

/* runLeaderGateCheck drives lock.LeaderGate over the live redis lease locker: one of two gates is elected, the follower keeps campaigning and is promoted when the leader stops, and a stopped gate drops its leadership */
func runLeaderGateCheck(address string) {
    runtimeInstance := newRuntime()

    connection := openRedisConnection(runtimeInstance, address, "leader gate")
    defer connection.CloseWithContext(runtimeInstance.Context())

    locker := melodyrueidis.NewLocker(connection, melodyrueidis.LockerConfig{})
    name := fmt.Sprintf("e2e.leader.%d", time.Now().UnixNano())

    firstGate, firstCancel, firstElected := startLeaderGate(locker, name)
    secondGate, secondCancel, secondElected := startLeaderGate(locker, name)

    var leader, follower *lock.LeaderGate
    var leaderCancel, followerCancel context.CancelFunc
    var followerElected <-chan struct{}

    select {
    case <-firstElected:
        leader, follower, leaderCancel, followerCancel, followerElected = firstGate, secondGate, firstCancel, secondCancel, secondElected
    case <-secondElected:
        leader, follower, leaderCancel, followerCancel, followerElected = secondGate, firstGate, secondCancel, firstCancel, firstElected
    case <-time.After(10 * time.Second):
        firstCancel()
        secondCancel()
        fail("v4 leader gate: neither gate was elected within 10s")
    }
    defer followerCancel()

    time.Sleep(500 * time.Millisecond)
    if false == leader.IsLeader() || true == follower.IsLeader() {
        fail("v4 leader gate: leader=%v follower=%v, wanted exactly one leader", leader.IsLeader(), follower.IsLeader())
    }
    pass("v4 leader gate elected exactly one leader of two contenders")

    leaderCancel()
    select {
    case <-followerElected:
    case <-time.After(10 * time.Second):
        fail("v4 leader gate: the follower was not promoted within 10s of the leader's stop")
    }
    if false == follower.IsLeader() {
        fail("v4 leader gate: the promoted follower does not report itself as leader")
    }
    pass("v4 leader gate promoted the follower after the leader stopped")

    followerCancel()
    time.Sleep(500 * time.Millisecond)
    if true == follower.IsLeader() {
        fail("v4 leader gate: a gate still claims leadership after its runtime was cancelled")
    }
    pass("v4 leader gate dropped leadership on shutdown")
}

/* startLeaderGate runs a gate on a cancellable runtime of its own and reports its election through a channel OnElected closes */
func startLeaderGate(locker lockcontract.Locker, name string) (*lock.LeaderGate, context.CancelFunc, <-chan struct{}) {
    elected := make(chan struct{})
    var electedOnce sync.Once

    gate := lock.NewLeaderGate(locker, name, lock.LeaderGateConfig{
        Ttl:             bound.Of(4 * time.Second),
        RetryInterval:   bound.Of(200 * time.Millisecond),
        RefreshInterval: bound.Of(time.Second),
        OnElected: func(containercontract.Runtime) {
            electedOnce.Do(func() { close(elected) })
        },
    })

    gateContext, cancel := context.WithCancel(context.Background())
    gateRuntime := runtime.NewRun(gateContext, container.NewContainer(container.ContainerConfig{}).NewScope())

    go func() {
        if runErr := gate.Run(gateRuntime); nil != runErr {
            fail("v4 leader gate: Run returned an error: %v", runErr)
        }
    }()

    return gate, cancel, elected
}
