package rueidis

import (
    "context"
    "fmt"
    "sync"

    "github.com/redis/rueidis"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* NewConnection wraps a client in the closer shape the container's teardown recognises: rueidis.Client.Close returns nothing, so the raw client cannot join the ordered shutdown, and the cache backend and the rate limiter decline to close a client they borrow. Register the Connection as the service that owns the client and resolve the client through it, so the container closes the one owner, once, in dependency order. The namespace is the application's, every component built over the connection deriving its default key, channel and prefix from it: a nil client or a namespace outside config.ValidateNamespace panics naming the argument. */
func NewConnection(client rueidis.Client, namespace string) *Connection {
    if true == clientIsNil(client) {
        exception.Panic(exception.NewError("redis client is nil", exceptioncontract.Context{"argument": "client"}, nil))
    }

    refuseMalformedNamespace(namespace)

    return &Connection{client: client, namespace: namespace}
}

/* newLazyConnection answers a connection that dials at its first ClientWithRuntime, through dial, one attempt at a time; a failed attempt is answered to the commands that waited for it and the next command dials again. */
func newLazyConnection(dial func(dialContext context.Context) (rueidis.Client, error), namespace string) *Connection {
    refuseMalformedNamespace(namespace)

    lifetime, cancelLifetime := context.WithCancel(context.Background())

    return &Connection{namespace: namespace, dial: dial, lifetime: lifetime, cancelLifetime: cancelLifetime}
}

/* refuseMalformedNamespace panics with config.ValidateNamespace's refusal, naming the argument */
func refuseMalformedNamespace(namespace string) {
    if validateErr := melodyconfig.ValidateNamespace(namespace); nil != validateErr {
        refusal := exception.FromError(validateErr)
        refusal.SetContextValue("argument", "namespace")

        exception.Panic(refusal)
    }
}

/* refuseNilConnection panics on a component handed no connection; the argument is a pointer, so a typed nil is the same nil */
func refuseNilConnection(connection *Connection) {
    if nil == connection {
        exception.Panic(exception.NewError("redis connection is nil", exceptioncontract.Context{"argument": "connection"}, nil))
    }
}

/* namespacedName is the default name of a component over the connection: the namespace, a colon and the component's suffix */
func (instance *Connection) namespacedName(suffix string) string {
    return instance.namespace + ":" + suffix
}

type Connection struct {
    namespace string
    /* mutex guards client, attempt and closed */
    mutex   sync.Mutex
    client  rueidis.Client
    attempt *dialAttempt
    closed  bool
    /* dial is nil on a connection handed its client; lifetime ends the dial in flight when the connection closes */
    dial           func(dialContext context.Context) (rueidis.Client, error)
    lifetime       context.Context
    cancelLifetime context.CancelFunc
    closeOnce sync.Once
    closeDone chan struct{}
    /* closeErr is written before closeDone is closed, so a reader past closeDone reads it */
    closeErr error
}

/* dialAttempt is one dial shared by the commands that arrived while it ran; client and err are written before done is closed */
type dialAttempt struct {
    done   chan struct{}
    client rueidis.Client
    err    error
}

/* ClientWithRuntime answers the owned client for commands, safe while the owner keeps the lifecycle; closing it oneself loses the ordered teardown, the idempotent close and the deadline answer. A connection opened under ClientConfig.LazyDial dials here, at the first call: one dial runs at a time under the connection's own lifetime, each caller waits for it under its own context, and a failed dial is answered to its waiters while the next call dials again. A closed connection is refused. */
func (instance *Connection) ClientWithRuntime(runtimeInstance containercontract.Runtime) (rueidis.Client, error) {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.Connection.ClientWithRuntime"); nil != refusal {
        return nil, refusal
    }

    return instance.clientWithContext(runtimeInstance.Context())
}

/* clientWithContext is ClientWithRuntime's body, shared with the backplane's listener, which runs under no runtime */
func (instance *Connection) clientWithContext(callerContext context.Context) (rueidis.Client, error) {
    instance.mutex.Lock()

    if true == instance.closed {
        instance.mutex.Unlock()

        return nil, exception.NewError("redis connection is closed", nil, nil)
    }

    if nil != instance.client {
        client := instance.client
        instance.mutex.Unlock()

        return client, nil
    }

    if nil == instance.dial {
        instance.mutex.Unlock()

        return nil, exception.NewError("redis connection holds no client", nil, nil)
    }

    if nil != callerContext.Err() {
        instance.mutex.Unlock()

        return nil, exception.NewError("redis connection dial refused: the caller's context is done", nil, context.Cause(callerContext))
    }

    attempt := instance.attempt
    if nil == attempt {
        attempt = &dialAttempt{done: make(chan struct{})}
        instance.attempt = attempt

        /* the first caller's values reach the dial, its cancellation does not: a caller that stops waiting leaves the dial to the others and to the next command */
        dialContext, cancelDial := context.WithCancel(context.WithoutCancel(callerContext))
        stopCancelOnClose := context.AfterFunc(instance.lifetime, cancelDial)

        go instance.runDial(attempt, dialContext, cancelDial, stopCancelOnClose)
    }

    instance.mutex.Unlock()

    select {
    case <-attempt.done:
        return attempt.client, attempt.err
    case <-callerContext.Done():
    }

    /* a dial that ended in the same instant as the caller's context is answered as itself, since a select between two ready channels picks at random */
    select {
    case <-attempt.done:
        return attempt.client, attempt.err
    default:
    }

    return nil, exception.NewError("redis connection dial not waited for: the caller's context is done", nil, context.Cause(callerContext))
}

/* runDial runs one attempt and publishes its outcome. A dial the close overtook is answered as the close, whatever it answered, and a client it dialled is left to the close, which waits for this attempt and closes what it finds. */
func (instance *Connection) runDial(attempt *dialAttempt, dialContext context.Context, cancelDial context.CancelFunc, stopCancelOnClose func() bool) {
    defer cancelDial()
    defer stopCancelOnClose()

    client, dialErr := instance.dialRecovered(dialContext)

    instance.mutex.Lock()

    if nil == dialErr {
        instance.client = client
    }

    if true == instance.closed {
        client = nil
        dialErr = exception.NewError("redis connection closed while it dialled", nil, nil)
    }

    instance.attempt = nil
    attempt.client = client
    attempt.err = dialErr

    instance.mutex.Unlock()

    close(attempt.done)
}

/* dialRecovered runs the dial on the attempt's own goroutine, past any caller's containment, so a panicking dial is answered as the attempt's error */
func (instance *Connection) dialRecovered(dialContext context.Context) (client rueidis.Client, dialErr error) {
    defer func() {
        if recoveredValue := recover(); nil != recoveredValue {
            client = nil
            dialErr = exception.NewError(
                "redis connection dial panicked",
                map[string]any{"panicValue": fmt.Sprintf("%v", recoveredValue)},
                exception.PanicCause(recoveredValue),
            )
        }
    }()

    return instance.dial(dialContext)
}

func (instance *Connection) isClosed() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.closed
}

/* Namespace answers the application namespace handed to NewConnection, the stem of every default name of a component built over it. */
func (instance *Connection) Namespace() string {
    return instance.namespace
}

/* CloseWithContext closes the wrapped client exactly once. The client's close takes no context, so it runs on a goroutine of its own and the wait for it ends at the deadline, answering the deadline's error while the close finishes on its own; every later call waits on that same close, the idempotency the container's teardown and a defer-happy caller both lean on. A lazy connection never dialled dials nothing here; a dial in flight is ended, its retry wait included, and waited for under the same deadline. */
func (instance *Connection) CloseWithContext(closeContext context.Context) error {
    instance.closeOnce.Do(func() {
        instance.mutex.Lock()
        instance.closed = true
        attempt := instance.attempt
        instance.mutex.Unlock()

        if nil != instance.cancelLifetime {
            instance.cancelLifetime()
        }

        instance.closeDone = make(chan struct{})

        go func() {
            defer close(instance.closeDone)

            /* the close runs past the teardown's own containment, so a panicking client is recovered here and answered as the close's error */
            defer func() {
                if recoveredValue := recover(); nil != recoveredValue {
                    instance.closeErr = exception.NewError(
                        "redis client close panicked",
                        map[string]any{"panicValue": fmt.Sprintf("%v", recoveredValue)},
                        exception.PanicCause(recoveredValue),
                    )
                }
            }()

            if nil != attempt {
                <-attempt.done
            }

            instance.mutex.Lock()
            client := instance.client
            instance.mutex.Unlock()

            if nil != client {
                client.Close()
            }
        }()
    })

    select {
    case <-instance.closeDone:
        return instance.closeErr
    case <-closeContext.Done():
    }

    /* a close that ended in the same instant as the deadline is answered as itself, since a select between two ready channels picks at random */
    select {
    case <-instance.closeDone:
        return instance.closeErr
    default:
    }

    return exception.NewError("redis client did not close before the close deadline; its close goes on in the background", nil, closeContext.Err())
}
