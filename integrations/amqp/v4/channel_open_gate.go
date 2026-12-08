package amqp

import (
    "context"
    "sync"
    "time"

    amqp091 "github.com/rabbitmq/amqp091-go"
)

/* channelOpenGate runs one channel open at a time per connection and refuses every further one while an abandoned open is pending there, so a broker that stopped answering holds one goroutine and one channel number per connection, not one per caller. */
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

func (instance *channelOpenGate) pendingOn(connection *amqp091.Connection) int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    slot := instance.connections[connection]
    if nil == slot {
        return 0
    }

    return slot.pending
}

/* a replaced connection's slot goes once its last open settled, so the map holds no connection past its use */
func (instance *channelOpenGate) forgetIdle(connection *amqp091.Connection, slot *channelOpenSlot) {
    if nil == slot.turn && 0 == slot.pending {
        delete(instance.connections, connection)
    }
}

/* openWithin opens through the gate: one open per connection runs at a time, an abandoned one is closed within closeBound when it settles, and the gate refuses while it is pending */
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

    abandoned := false
    channel, timedOut, openErr := callWithinContextSettling(ctx, budget, open, func() {
        abandoned = true
        instance.leave(connection, true)
    }, func(late *amqp091.Channel, lateErr error) {
        if nil == lateErr && nil != late {
            _ = closeChannelsWithin(budget, late)
        }

        instance.settle(connection)
    })
    if false == abandoned {
        instance.leave(connection, false)
    }

    if true == timedOut {
        return nil, channelOpenTimedOut, nil
    }

    return channel, channelOpenAnswered, openErr
}

type channelOpenVerdict int

const (
    channelOpenAnswered channelOpenVerdict = iota
    channelOpenTimedOut
    channelOpenRefused
    channelOpenLeft
)
