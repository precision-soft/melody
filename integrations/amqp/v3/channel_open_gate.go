package amqp

import (
    "context"
    "errors"
    "sync"
    "time"

    amqp091 "github.com/rabbitmq/amqp091-go"
)

/* a channel open the broker does not answer within its owner's bound; the open is abandoned, not retried */
var errChannelOpenTimedOut = errors.New("amqp channel open was not answered within its bound")

/* a channel open refused at once while an abandoned open on the same connection is still unanswered */
var errChannelOpenPending = errors.New("amqp channel open refused: an earlier open on this connection is still unanswered")

/* channelOpenGate runs one channel open at a time per connection and refuses the rest while an abandoned open is pending. */
type channelOpenGate struct {
    mutex       sync.Mutex
    connections map[*amqp091.Connection]*channelOpenSlot
}

type channelOpenSlot struct {
    /* turn is closed when the open in flight returns or is abandoned; nil while none runs */
    turn    chan struct{}
    pending int
}

/* enter waits under ctx for the open in flight on connection and answers false while an abandoned open is pending on it; a closed connection fails every pending call, so it admits again */
func (instance *channelOpenGate) enter(ctx context.Context, connection *amqp091.Connection) (bool, error) {
    for {
        instance.mutex.Lock()

        if nil == instance.connections {
            instance.connections = map[*amqp091.Connection]*channelOpenSlot{}
        }

        slot := instance.connections[connection]
        if nil == slot {
            slot = &channelOpenSlot{}
            instance.connections[connection] = slot
        }

        if 0 < slot.pending && false == connection.IsClosed() {
            instance.mutex.Unlock()

            return false, nil
        }

        if nil == slot.turn {
            slot.turn = make(chan struct{})
            instance.mutex.Unlock()

            return true, nil
        }

        turn := slot.turn
        instance.mutex.Unlock()

        select {
        case <-turn:
        case <-ctx.Done():
            return false, context.Cause(ctx)
        }
    }
}

/* leave ends the admitted open's turn; an abandoned one stays pending until settle */
func (instance *channelOpenGate) leave(connection *amqp091.Connection, abandoned bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    slot := instance.connections[connection]
    if nil == slot {
        return
    }

    if nil != slot.turn {
        close(slot.turn)
        slot.turn = nil
    }

    if true == abandoned {
        slot.pending++
    }

    instance.forgetIdle(connection, slot)
}

/* settle is called once the abandoned open returned and its late channel was closed */
func (instance *channelOpenGate) settle(connection *amqp091.Connection) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    slot := instance.connections[connection]
    if nil == slot {
        return
    }

    if 0 < slot.pending {
        slot.pending--
    }

    instance.forgetIdle(connection, slot)
}

/* a replaced connection's slot goes once its last open settled, so the map holds no connection past its use */
func (instance *channelOpenGate) forgetIdle(connection *amqp091.Connection, slot *channelOpenSlot) {
    if nil == slot.turn && 0 == slot.pending {
        delete(instance.connections, connection)
    }
}

/* openWithin opens through the gate: one open per connection runs at a time, an abandoned one is closed within its budget when it settles, and the gate refuses while it is pending */
func (instance *channelOpenGate) openWithin(
    ctx context.Context,
    budget time.Duration,
    connection *amqp091.Connection,
    open func() (*amqp091.Channel, error),
) (*amqp091.Channel, channelOpenVerdict, error) {
    admitted, waitErr := instance.enter(ctx, connection)
    if nil != waitErr {
        return nil, channelOpenLeft, waitErr
    }

    if false == admitted {
        return nil, channelOpenRefused, nil
    }

    deadline := time.Now().Add(budget)
    answered := make(chan channelOpenResult, 1)
    go func() {
        channel, openErr := open()
        answered <- channelOpenResult{channel: channel, err: openErr}
    }()

    timer := time.NewTimer(budget)
    defer timer.Stop()

    select {
    case result := <-answered:
        instance.leave(connection, false)

        return result.channel, channelOpenAnswered, result.err
    case <-timer.C:
        instance.abandon(connection, budget, answered)

        return nil, channelOpenTimedOut, nil
    case <-ctx.Done():
        /* the caller left, the open did not: it keeps its turn until it answers or its budget ends, so a healthy open a cancelled caller left is not counted abandoned */
        go instance.finishLeftOpen(connection, budget, deadline, answered)

        return nil, channelOpenLeft, context.Cause(ctx)
    }
}

type channelOpenResult struct {
    channel *amqp091.Channel
    err     error
}

/* finishLeftOpen waits out an open whose caller left: answered within its budget, it ends its turn as any open and its channel is closed; past the budget it is abandoned */
func (instance *channelOpenGate) finishLeftOpen(connection *amqp091.Connection, budget time.Duration, deadline time.Time, answered chan channelOpenResult) {
    remaining := time.NewTimer(time.Until(deadline))
    defer remaining.Stop()

    select {
    case result := <-answered:
        instance.leave(connection, false)
        closeLateChannel(budget, result)
    case <-remaining.C:
        instance.abandon(connection, budget, answered)
    }
}

/* abandon ends the open's turn and keeps it pending until it returns, its late channel closed within budget */
func (instance *channelOpenGate) abandon(connection *amqp091.Connection, budget time.Duration, answered chan channelOpenResult) {
    instance.leave(connection, true)

    go func() {
        closeLateChannel(budget, <-answered)
        instance.settle(connection)
    }()
}

func closeLateChannel(budget time.Duration, result channelOpenResult) {
    if nil == result.err && nil != result.channel {
        _ = closeChannelsWithin(budget, result.channel)
    }
}

type channelOpenVerdict int

const (
    channelOpenAnswered channelOpenVerdict = iota
    channelOpenTimedOut
    channelOpenRefused
    channelOpenLeft
)

/* the channel is closed when its setup refuses, so a half-readied channel is never handed out */
func openReadiedChannel(connection *amqp091.Connection, setup func(*amqp091.Channel) error, channelOpenFailed func(error) error) (*amqp091.Channel, error) {
    channel, channelErr := connection.Channel()
    if nil != channelErr {
        return nil, channelOpenFailed(channelErr)
    }

    if setupErr := setup(channel); nil != setupErr {
        _ = channel.Close()

        return nil, setupErr
    }

    return channel, nil
}
