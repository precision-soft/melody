package amqp

import (
    "context"
    "errors"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

/* SharedConnectionConfig is what a shared connection declares beside its dialer. */
type SharedConnectionConfig struct {
    /* DialTimeout bounds one dial and its handshake: 30s when left out, at least 1ms, unlimited refused. */
    DialTimeout bound.Duration
    /* CloseTimeout bounds each stretch of the close that cannot observe its signal: the provider's when left out, at least 1ms, unlimited refused. */
    CloseTimeout bound.Duration
}

var sharedConnectionDialTimeoutRule = bound.Rule[time.Duration]{
    Name:    "SharedConnectionConfig.DialTimeout",
    Default: 30 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var sharedConnectionCloseTimeoutRule = bound.Rule[time.Duration]{
    Name:    "SharedConnectionConfig.CloseTimeout",
    Default: closeJoinTimeout,
    Minimum: bound.TimeoutMinimum,
}

/* SharedConnection is one broker connection several transports and backplanes ride through FromShared: dialled on first use, dialled again once for all of them after a loss, and closed by its owner alone. Close it after the components that ride it; see the README. */
type SharedConnection struct {
    dialer       Dialer
    dialTimeout  time.Duration
    closeTimeout time.Duration
    closeSignal  chan struct{}

    mutex      sync.Mutex
    connection *Connection
    pending    *sharedDial
    closing    bool
}

/* sharedDial is one dial in flight: done closes once connection or err holds its outcome */
type sharedDial struct {
    done       chan struct{}
    connection *Connection
    err        error
}

/* NewSharedConnection dials nothing: the first component that needs the connection does. A nil dialer panics naming the argument. */
func (instance *Provider) NewSharedConnection(dialer Dialer, config SharedConnectionConfig) *SharedConnection {
    if nil == dialer {
        exception.Panic(exception.NewError("amqp shared connection is handed a nil dialer", exceptioncontract.Context{"argument": "dialer"}, nil))
    }

    dialTimeout, dialTimeoutErr := bound.Resolve(config.DialTimeout, sharedConnectionDialTimeoutRule)
    if nil != dialTimeoutErr {
        exception.Panic(exception.FromError(dialTimeoutErr))
    }

    closeTimeout, closeTimeoutErr := resolveInheritedDuration(config.CloseTimeout, instance.parent.closeTimeout, sharedConnectionCloseTimeoutRule)
    if nil != closeTimeoutErr {
        exception.Panic(exception.FromError(closeTimeoutErr))
    }

    return &SharedConnection{
        dialer:       dialer,
        dialTimeout:  dialTimeout.Value,
        closeTimeout: closeTimeout,
        closeSignal:  make(chan struct{}),
    }
}

/* CloseWithContext refuses every later use and closes the connection once, under a deadline on the socket; a dial in flight is cancelled and the connection it answers late is closed. */
func (instance *SharedConnection) CloseWithContext(closeContext context.Context) error {
    instance.mutex.Lock()
    if false == instance.closing {
        instance.closing = true
        close(instance.closeSignal)
    }
    connection := instance.connection
    instance.mutex.Unlock()

    return connection.CloseWithContext(closeContext)
}

func (instance *SharedConnection) isClosed() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.closing
}

/* carries answers whether connection may still be ridden. The client reports a cut connection closed only once its shutdown ran, so the component that cut it lets go of it here and its neighbours stop riding it at once. A nil instance judges a connection no neighbour can cut. */
func (instance *SharedConnection) carries(connection *amqp091.Connection) bool {
    if nil == connection || true == connection.IsClosed() {
        return false
    }

    if nil == instance {
        return true
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return connection == instance.connection.Raw()
}

func (instance *SharedConnection) letGo(connection *amqp091.Connection) {
    if nil == instance {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if connection == instance.connection.Raw() && false == instance.closing {
        instance.connection = nil
    }
}

/* cutBehindWedgedWrite ends, for every component, the connection a closing one leaves a blocked write on: behind it a neighbour's ack would wait without a bound. A connection already let go of was cut by whoever let go. */
func (instance *SharedConnection) cutBehindWedgedWrite(closeContext context.Context, joinBound time.Duration, connection *amqp091.Connection) error {
    if true == instance.carries(connection) {
        instance.letGo(connection)
        _, _ = closeConnectionWithin(closeContext, 0, joinBound, connection)
    }

    return exception.NewError(
        "amqp close left a publish write blocked on the shared connection, which was cut; the components still riding it dial again",
        nil,
        nil,
    )
}

func sharedConnectionClosedError() error {
    return exception.NewError("amqp shared connection is closed", nil, melodymessagebus.ErrTransportClosing)
}

/* acquire is the Dialer the components run: the live connection, or the outcome of the one dial in flight */
func (instance *SharedConnection) acquire(ctx context.Context) (*Connection, error) {
    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()

        return nil, sharedConnectionClosedError()
    }

    if nil != instance.connection && false == instance.connection.Raw().IsClosed() {
        connection := instance.connection
        instance.mutex.Unlock()

        return connection, nil
    }

    dial := instance.pending
    if nil == dial {
        dial = &sharedDial{done: make(chan struct{})}
        instance.pending = dial

        /* the caller's values and not its cancellation: the others wait for this dial too */
        go instance.run(context.WithoutCancel(ctx), dial)
    }
    instance.mutex.Unlock()

    select {
    case <-dial.done:
        return dial.connection, dial.err
    case <-instance.closeSignal:
        return nil, sharedConnectionClosedError()
    case <-ctx.Done():
        return nil, exception.NewError("amqp shared connection dial left by the caller's context", map[string]any{"dialContinues": true}, ctx.Err())
    }
}

func (instance *SharedConnection) run(detachedContext context.Context, dial *sharedDial) {
    result := instance.dialWithin(detachedContext)

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    defer close(dial.done)
    instance.pending = nil

    /* judged first: a dial the close cancelled answers its own error, which would hide from the caller that the connection is closed */
    if true == instance.closing {
        if nil == result.err {
            closeAbandonedConnection(result.connection, time.Now().Add(instance.closeTimeout))
        }
        dial.err = sharedConnectionClosedError()

        return
    }

    if nil != result.err {
        dial.err = result.err

        return
    }

    instance.connection = newOwnedConnection(result.connection, instance.closeTimeout)
    dial.connection = instance.connection
}

func (instance *SharedConnection) dialWithin(detachedContext context.Context) dialOutcome {
    dialContext, cancelDial := context.WithTimeout(detachedContext, instance.dialTimeout)

    outcome := make(chan dialOutcome, 1)
    go func() {
        defer cancelDial()

        outcome <- runDialer(dialContext, instance.dialer, "amqp shared connection dialer panicked", nil)
    }()

    select {
    case result := <-outcome:
        return result
    case <-instance.closeSignal:
        cancelDial()
    case <-dialContext.Done():
    }

    /* a dialer that observes its context answers now, with its own cause; one that does not is left to the drain, so the next use dials again */
    grace := time.NewTimer(closeGrace)
    defer grace.Stop()

    select {
    case result := <-outcome:
        return result
    case <-grace.C:
        drainAbandonedDial(outcome, instance.closeTimeout)

        return dialOutcome{err: exception.NewError("amqp shared connection dial timed out", map[string]any{"bound": sharedConnectionDialTimeoutRule.Name, "dialTimeout": instance.dialTimeout.String()}, errors.Join(context.DeadlineExceeded, context.Cause(dialContext)))}
    }
}
