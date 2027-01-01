package amqp

import (
    "context"
    "errors"
    "testing"
    "time"

    amqp091 "github.com/rabbitmq/amqp091-go"
)

func TestChannelOpenGate_AnAbandonedOpenRefusesItsConnectionUntilItSettles(t *testing.T) {
    gate := &channelOpenGate{}
    connection := &amqp091.Connection{}

    admitted, enterErr := gate.enter(context.Background(), connection)
    if false == admitted || nil != enterErr {
        t.Fatalf("expected the first open admitted, got %v %v", admitted, enterErr)
    }

    gate.leave(connection, true)

    if admitted, _ := gate.enter(context.Background(), connection); true == admitted {
        t.Fatal("expected an open refused while the abandoned one is pending")
    }

    if 1 != gate.pendingOn(connection) {
        t.Fatalf("expected one pending open, got %d", gate.pendingOn(connection))
    }

    gate.settle(connection)

    admitted, enterErr = gate.enter(context.Background(), connection)
    if false == admitted || nil != enterErr {
        t.Fatalf("expected an open admitted once the abandoned one settled, got %v %v", admitted, enterErr)
    }

    gate.leave(connection, false)

    if 0 != len(gate.connections) {
        t.Fatalf("expected no slot kept for an idle connection, got %d", len(gate.connections))
    }
}

func TestChannelOpenGate_AReplacingConnectionStartsClean(t *testing.T) {
    gate := &channelOpenGate{}
    replaced := &amqp091.Connection{}
    replacing := &amqp091.Connection{}

    _, _ = gate.enter(context.Background(), replaced)
    gate.leave(replaced, true)

    admitted, enterErr := gate.enter(context.Background(), replacing)
    if false == admitted || nil != enterErr {
        t.Fatalf("expected the replacing connection's open admitted, got %v %v", admitted, enterErr)
    }

    gate.leave(replacing, false)
    gate.settle(replaced)

    if 0 != len(gate.connections) {
        t.Fatalf("expected the replaced connection's slot gone once its open settled, got %d", len(gate.connections))
    }
}

func TestChannelOpenGate_ASecondOpenWaitsForTheOneInFlightAndIsRefusedWhenItIsAbandoned(t *testing.T) {
    gate := &channelOpenGate{}
    connection := &amqp091.Connection{}

    _, _ = gate.enter(context.Background(), connection)

    entered := make(chan bool, 1)
    go func() {
        admitted, _ := gate.enter(context.Background(), connection)
        entered <- admitted
    }()

    select {
    case <-entered:
        t.Fatal("expected the second open to wait for the one in flight")
    case <-time.After(50 * time.Millisecond):
    }

    gate.leave(connection, true)

    select {
    case admitted := <-entered:
        if true == admitted {
            t.Fatal("expected the waiting open refused once the one in flight was abandoned")
        }
    case <-time.After(2 * time.Second):
        t.Fatal("expected the waiting open answered once the one in flight was abandoned")
    }
}

func TestChannelOpenGate_AWaitingOpenEndsWithItsContext(t *testing.T) {
    gate := &channelOpenGate{}
    connection := &amqp091.Connection{}

    _, _ = gate.enter(context.Background(), connection)
    defer gate.leave(connection, false)

    waitContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    admitted, enterErr := gate.enter(waitContext, connection)
    if true == admitted || false == errors.Is(enterErr, context.DeadlineExceeded) {
        t.Fatalf("expected the wait left with its context, got %v %v", admitted, enterErr)
    }
}

func TestChannelOpenGate_OpenWithinKeepsTheTimedOutOpenPendingUntilItReturns(t *testing.T) {
    gate := &channelOpenGate{}
    connection := &amqp091.Connection{}
    release := make(chan struct{})
    opens := 0

    open := func() (*amqp091.Channel, error) {
        opens++
        <-release

        return nil, errors.New("refused late")
    }

    _, verdict, _ := gate.openWithin(context.Background(), 20*time.Millisecond, connection, open)
    if channelOpenTimedOut != verdict {
        t.Fatalf("expected the open timed out, got %d", verdict)
    }

    /* a refusal that waited out the 10s open timeout fails the 1s budget */
    started := time.Now()
    _, verdict, _ = gate.openWithin(context.Background(), 10*time.Second, connection, open)
    if channelOpenRefused != verdict || time.Second < time.Since(started) {
        t.Fatalf("expected the next open refused at once, got %d after %s", verdict, time.Since(started))
    }

    close(release)

    deadline := time.Now().Add(2 * time.Second)
    for 0 != gate.pendingOn(connection) {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the pending open settled once it returned")
        }

        time.Sleep(5 * time.Millisecond)
    }

    if 1 != opens {
        t.Fatalf("expected one open started, got %d", opens)
    }
}

func TestChannelOpenGate_AHealthyOpenACancelledCallerLeftKeepsItsTurnAndRefusesNobody(t *testing.T) {
    gate := &channelOpenGate{}
    connection := &amqp091.Connection{}
    release := make(chan struct{})
    started := make(chan struct{})

    callerContext, cancelCaller := context.WithCancel(context.Background())
    leftDone := make(chan error, 1)
    leftVerdict := make(chan channelOpenVerdict, 1)
    go func() {
        _, verdict, leftErr := gate.openWithin(callerContext, time.Minute, connection, func() (*amqp091.Channel, error) {
            close(started)
            <-release

            return nil, errors.New("answered after its caller left")
        })
        leftVerdict <- verdict
        leftDone <- leftErr
    }()

    <-started
    cancelCaller()

    if verdict := <-leftVerdict; channelOpenLeft != verdict {
        t.Fatalf("expected the cancelled caller to leave with the left verdict, which its owner maps without comparing errors, got %v", verdict)
    }

    if leftErr := <-leftDone; false == errors.Is(leftErr, context.Canceled) {
        t.Fatalf("expected the cancelled caller to leave with its context's cause, got %v", leftErr)
    }

    if 0 != gate.pendingOn(connection) {
        t.Fatalf("expected the open its caller left within its budget not counted abandoned, got %d pending", gate.pendingOn(connection))
    }

    nextDone := make(chan channelOpenVerdict, 1)
    go func() {
        _, verdict, _ := gate.openWithin(context.Background(), time.Minute, connection, func() (*amqp091.Channel, error) {
            return nil, nil
        })
        nextDone <- verdict
    }()

    select {
    case verdict := <-nextDone:
        t.Fatalf("expected the next open to wait for the one in flight, got the verdict %v", verdict)
    case <-time.After(20 * time.Millisecond):
    }

    close(release)

    if verdict := <-nextDone; channelOpenAnswered != verdict {
        t.Fatalf("expected the next open admitted once the left one answered, got the verdict %v", verdict)
    }
}

func TestChannelOpenGate_AnOpenACancelledCallerLeftIsAbandonedAtItsBudget(t *testing.T) {
    gate := &channelOpenGate{}
    connection := &amqp091.Connection{}
    release := make(chan struct{})
    defer close(release)

    callerContext, cancelCaller := context.WithCancel(context.Background())
    cancelCaller()

    _, _, _ = gate.openWithin(callerContext, 30*time.Millisecond, connection, func() (*amqp091.Channel, error) {
        <-release

        return nil, nil
    })

    deadline := time.Now().Add(2 * time.Second)
    for 1 != gate.pendingOn(connection) && time.Now().Before(deadline) {
        time.Sleep(time.Millisecond)
    }

    if 1 != gate.pendingOn(connection) {
        t.Fatalf("expected the open past its budget counted abandoned, got %d pending", gate.pendingOn(connection))
    }

    if admitted, _ := gate.enter(context.Background(), connection); true == admitted {
        t.Fatal("expected a further open refused while the abandoned one is pending")
    }
}
