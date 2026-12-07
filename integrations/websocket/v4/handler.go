package websocket

import (
    "context"
    "errors"
    "fmt"
    nethttp "net/http"
    "runtime/debug"
    "strings"
    "sync/atomic"
    "time"

    coderwebsocket "github.com/coder/websocket"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* DefaultTopic is the hub topic a connection subscribes to when the handler has no TopicResolver */
const DefaultTopic = "default"

/* StreamHandlerConfig declares one stream handler. A limit outside its rule is refused at NewStreamHandler naming the field, at boot through the module. */
type StreamHandlerConfig struct {
    /* TopicResolver names the hub topic a connection subscribes to, DefaultTopic when nil; an empty topic it answers refuses the connection. */
    TopicResolver func(request httpcontract.Request) string

    /* OnMessage receives every inbound frame with the connection it arrived on, nil to drop them. A nil error keeps the connection; a non-nil error is logged once at error and closes the connection with status 1011, as a panic does. */
    OnMessage func(runtimeInstance containercontract.Runtime, connection StreamConnection, message InboundMessage) error

    /* WriteTimeout bounds one write: 10s by default, at least 1ms, unlimited refused. It is the default of every connection, which StreamConnectionOptions.WriteTimeout overrides. */
    WriteTimeout bound.Duration

    /* ConnectionOptions declares what one connection overrides of the handler's configuration, called once per connection before the upgrade; nil overrides nothing. A value outside its rule refuses the connection before the upgrade, naming its StreamConnectionOptions field. */
    ConnectionOptions func(runtimeInstance containercontract.Runtime, request httpcontract.Request) StreamConnectionOptions

    /* OriginPatterns are the origins Accept admits, the library's same-origin check when empty. */
    OriginPatterns []string

    /* BinaryWrites writes binary frames in place of text ones. */
    BinaryWrites bool

    /* ReadLimit caps one inbound message: 32 KiB by default, at least 1, unlimited admitted for frames of any size. It is written to every connection, so the library's own default never governs a stream unasked. */
    ReadLimit bound.Count

    /* IdleTimeout is the interval at which the handler pings a silent peer and the window it allows for the pong; a timed-out ping closes the connection when nothing excuses it — a synchronous OnMessage callback within its grace, a data frame still being flushed — and the peer was silent for two intervals, so a first miss can be excused and an idle or half-open client cannot hold a descriptor, a hub subscription and three goroutines. 30s by default, which suits a browser client, at least 1s, since a sub-second ping against every connected peer is a storm and one slow pong would reap a healthy one, and unlimited refused, since the ping is the only thing that reaps a peer that vanished without a fin: coderwebsocket.Accept hijacks the connection so http.Server's timeouts stop applying, the read loop blocks in Read with no deadline, and a write into a half-open socket succeeds while the send buffer has room. A subscribed client that only receives stays connected, since RFC 6455 obliges it to answer the ping and browsers answer inside the protocol stack. */
    IdleTimeout bound.Duration

    /* CloseHandshakeGrace bounds the closing handshake on the teardown path: 1s by default, at least 1ms, unlimited refused. The handler returns within it even when the peer never echoes a 1011 close; the library then closes the transport itself within its own five seconds. */
    CloseHandshakeGrace bound.Duration
}

/* StreamConnectionOptions is what one connection declares beside the handler's configuration; the zero value takes the handler's. */
type StreamConnectionOptions struct {
    /* WriteTimeout bounds one write on this connection: the handler's WriteTimeout when left out, at least 1ms, unlimited refused. */
    WriteTimeout bound.Duration
}

/* InboundMessage is one data frame a client sent: a text frame when Binary is false. */
type InboundMessage struct {
    Binary  bool
    Payload []byte
}

/* OutboundMessage is one data frame Send writes: a text frame when Binary is false, whatever StreamHandlerConfig.BinaryWrites says of the broadcast frames. */
type OutboundMessage struct {
    Binary  bool
    Payload []byte
}

/* ErrStreamConnectionClosed is answered by Send once the connection is closing or closed. */
var ErrStreamConnectionClosed = errors.New("websocket stream connection is closed")

/* StreamConnection is the connection a frame arrived on; it may be kept and used from any goroutine while the connection lives. */
type StreamConnection interface {
    /* Send writes one frame, serialised with the broadcast writes and every other Send, bounded by the connection's write timeout (StreamConnectionOptions.WriteTimeout, the handler's WriteTimeout when left out) and by the runtime's context; a nil runtime is refused, a closing or closed connection answers ErrStreamConnectionClosed, joined with the library's error when the close meets the write. A runtime context that ends while the frame is being written makes the library close the whole connection; one that ends while Send waits for the writer lock costs nothing. */
    Send(runtimeInstance containercontract.Runtime, message OutboundMessage) error
}

var _ StreamConnection = (*streamConnection)(nil)

var writeTimeoutRule = bound.Rule[time.Duration]{
    Name:    "StreamHandlerConfig.WriteTimeout",
    Default: 10 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* the read limit's default is coder/websocket's own figure, made melody's so it is written on every connection */
var readLimitRule = bound.Rule[int]{
    Name:              "StreamHandlerConfig.ReadLimit",
    Default:           32768,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var idleTimeoutRule = bound.Rule[time.Duration]{
    Name:    "StreamHandlerConfig.IdleTimeout",
    Default: 30 * time.Second,
    Minimum: time.Second,
}

var closeHandshakeGraceRule = bound.Rule[time.Duration]{
    Name:    "StreamHandlerConfig.CloseHandshakeGrace",
    Default: time.Second,
    Minimum: bound.TimeoutMinimum,
}

type resolvedStreamHandlerConfig struct {
    config       StreamHandlerConfig
    writeTimeout time.Duration
    /* coder/websocket reads a negative limit as no limit */
    readLimit           int64
    idleTimeout         time.Duration
    closeHandshakeGrace time.Duration
}

func resolveStreamHandlerConfig(config StreamHandlerConfig) (resolvedStreamHandlerConfig, error) {
    writeTimeout, writeTimeoutErr := bound.Resolve(config.WriteTimeout, writeTimeoutRule)
    if nil != writeTimeoutErr {
        return resolvedStreamHandlerConfig{}, writeTimeoutErr
    }

    readLimit, readLimitErr := bound.Resolve(config.ReadLimit, readLimitRule)
    if nil != readLimitErr {
        return resolvedStreamHandlerConfig{}, readLimitErr
    }

    idleTimeout, idleTimeoutErr := bound.Resolve(config.IdleTimeout, idleTimeoutRule)
    if nil != idleTimeoutErr {
        return resolvedStreamHandlerConfig{}, idleTimeoutErr
    }

    closeHandshakeGrace, closeHandshakeGraceErr := bound.Resolve(config.CloseHandshakeGrace, closeHandshakeGraceRule)
    if nil != closeHandshakeGraceErr {
        return resolvedStreamHandlerConfig{}, closeHandshakeGraceErr
    }

    resolvedReadLimit := int64(readLimit.Value)
    if true == readLimit.Unlimited {
        resolvedReadLimit = -1
    }

    return resolvedStreamHandlerConfig{
        config:              config,
        writeTimeout:        writeTimeout.Value,
        readLimit:           resolvedReadLimit,
        idleTimeout:         idleTimeout.Value,
        closeHandshakeGrace: closeHandshakeGrace.Value,
    }, nil
}

func resolveStreamConnectionWriteTimeout(options StreamConnectionOptions, resolved resolvedStreamHandlerConfig) (time.Duration, error) {
    writeTimeout, writeTimeoutErr := bound.Resolve(
        options.WriteTimeout,
        bound.Rule[time.Duration]{
            Name:    "StreamConnectionOptions.WriteTimeout",
            Default: resolved.writeTimeout,
            Minimum: writeTimeoutRule.Minimum,
        },
    )
    if nil != writeTimeoutErr {
        return 0, writeTimeoutErr
    }

    return writeTimeout.Value, nil
}

/* NewStreamHandler bridges a websocket connection onto a server-sent-event hub topic. A nil hub and a limit outside its rule panic at construction, naming what they refuse. */
func NewStreamHandler(hub *melodyhttp.ServerSentEventHub, config StreamHandlerConfig) httpcontract.Handler {
    /* the hub is dereferenced on every accepted connection, so a nil one must fail the boot, not the first request */
    if nil == hub {
        exception.Panic(exception.NewError("websocket stream handler hub is nil", nil, nil))
    }

    resolved, resolveErr := resolveStreamHandlerConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return newStreamHandler(
        func(containercontract.Runtime) (*melodyhttp.ServerSentEventHub, error) {
            return hub, nil
        },
        resolved,
    )
}

func newStreamHandler(hubProvider func(runtimeInstance containercontract.Runtime) (*melodyhttp.ServerSentEventHub, error), resolved resolvedStreamHandlerConfig) httpcontract.Handler {
    config := resolved.config

    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        /* a request asking no upgrade is answered 426 before the hub is read or a slot taken, and unrecorded, so a scanner's plain GETs cost no slot and no journal line */
        if false == asksWebsocketUpgrade(request.HttpRequest()) {
            writer.Header().Set("Connection", "Upgrade")
            writer.Header().Set("Upgrade", "websocket")
            writer.WriteHeader(nethttp.StatusUpgradeRequired)

            return nil, nil
        }

        hub, hubErr := hubProvider(runtimeInstance)
        if nil != hubErr {
            return nil, hubErr
        }

        if nil == hub {
            return nil, exception.NewError("websocket stream hub provider answered no hub and no error", nil, nil)
        }

        /* a closed hub hands back a closed channel the loop would read as a normal end after the 101, so the request is refused with 503 before the upgrade */
        if true == hub.IsClosed() {
            return nil, exception.NewHttpException(
                nethttp.StatusServiceUnavailable,
                "websocket stream handler hub is shut down: refusing the connection rather than upgrading it to an instantly-closed stream",
            )
        }

        /* an empty topic is a failed extraction, and subscribing it would pool every mis-resolved client on one shared topic */
        topic := DefaultTopic
        if nil != config.TopicResolver {
            topic = config.TopicResolver(request)
            if "" == topic {
                return nil, exception.NewHttpException(
                    nethttp.StatusBadRequest,
                    "websocket topic resolver returned an empty topic: refusing the connection rather than subscribing it to a shared degenerate topic",
                )
            }
        }

        connectionWriteTimeout := resolved.writeTimeout
        if nil != config.ConnectionOptions {
            resolvedWriteTimeout, writeTimeoutErr := resolveStreamConnectionWriteTimeout(config.ConnectionOptions(runtimeInstance, request), resolved)
            if nil != writeTimeoutErr {
                return nil, writeTimeoutErr
            }

            connectionWriteTimeout = resolvedWriteTimeout
        }

        /* the read loop can outlive the request scope, so the logger is resolved while it is alive */
        logger := newConnectionLogger(runtimeInstance)

        /* subscribed before the upgrade, so the slot is held when the 101 goes out and a full hub is refused with no upgrade spent */
        subscriber, subscribeErr := hub.Subscribe(topic, melodyhttp.SubscribeOptions{})
        if true == errors.Is(subscribeErr, melodyhttp.ErrServerSentEventHubFull) {
            logger.warning("websocket subscribe refused at the hub's cap", subscribeErr)

            return nil, exception.NewHttpException(nethttp.StatusTooManyRequests, "websocket stream hub is full")
        }
        if nil != subscribeErr {
            return nil, subscribeErr
        }
        defer hub.Unsubscribe(subscriber)

        /* the hub may close between the check and Subscribe, handing back a closed channel */
        if true == hub.IsClosed() {
            return nil, exception.NewHttpException(nethttp.StatusServiceUnavailable, "websocket stream handler hub is shut down")
        }

        connection, acceptErr := coderwebsocket.Accept(writer, request.HttpRequest(), &coderwebsocket.AcceptOptions{
            OriginPatterns: config.OriginPatterns,
        })
        /* the library already answered the client; a refused upgrade is a client's request, not a fault of the process */
        if nil != acceptErr {
            logger.warning("websocket upgrade refused", acceptErr)
            return nil, nil
        }
        handshakePending := false
        defer func() {
            /* a failure close handshake still waiting for the peer's echo closes the transport itself within the library's own timers; a CloseNow here would wait for it on the handler goroutine */
            if false == handshakePending {
                _ = connection.CloseNow()
            }
        }()

        connection.SetReadLimit(resolved.readLimit)

        connectionContext, cancel := context.WithCancel(request.HttpRequest().Context())
        defer cancel()

        /* the read loop is the only place the library observes client frames — including pongs — so the ping loop reads these to tell "the peer is gone" from "the reader cannot answer right now" */
        liveness := newConnectionLiveness()
        liveness.recordActivity()

        stream := newStreamConnection(connection, connectionContext, connectionWriteTimeout, liveness)

        /* the handler waits on readLoopDone before returning so a still-running OnMessage callback cannot outlive the request scope the kernel closes on return */
        readLoopDone := make(chan struct{})
        go func() {
            defer close(readLoopDone)

            readLoop(connectionContext, cancel, stream, runtimeInstance, config, liveness, logger)
        }()

        /* unconditional: the idle timeout is resolved at construction, so every connection is reaped by the ping loop */
        go pingLoop(connectionContext, cancel, connection, resolved.idleTimeout, stream.pingWriteGrace(resolved.idleTimeout), liveness)

        closeReason := ""
        for {
            select {
            case <-connectionContext.Done():
            case <-readLoopDone:
            case event, open := <-subscriber.Events():
                if true == open {
                    writeErr := stream.write(connectionContext, writeMessageType(config.BinaryWrites), []byte(event.Data))
                    if nil == writeErr {
                        continue
                    }

                    logger.debug("websocket write failed, closing connection", writeErr)
                } else if true == subscriber.Overflowed() {
                    /* the client learns it missed events and reconnects, instead of reading a normal end */
                    stream.closeStatus.Store(int32(coderwebsocket.StatusPolicyViolation))
                    closeReason = StreamOverflowCloseReason
                }
            }

            handshakePending = closeConnection(stream, liveness, readLoopDone, resolved.closeHandshakeGrace, closeReason)

            return nil, nil
        }
    }
}

func readLoop(
    ctx context.Context,
    cancel context.CancelFunc,
    stream *streamConnection,
    runtimeInstance containercontract.Runtime,
    config StreamHandlerConfig,
    liveness *connectionLiveness,
    logger connectionLogger,
) {
    for {
        messageType, payload, readErr := stream.connection.Read(ctx)
        if nil != readErr {
            /* debug, not error: most read failures are ordinary disconnects, but a peer killed for exceeding the read limit or for a protocol violation still leaves a record */
            logger.debug("websocket read loop ended", readErr)
            cancel()
            return
        }

        liveness.recordActivity()

        if nil != config.OnMessage {
            message := InboundMessage{Binary: coderwebsocket.MessageBinary == messageType, Payload: payload}

            /* the reader cannot answer a pong for as long as the callback runs, so tell the ping loop not to read its timeouts as a death */
            liveness.enterCallback()
            failed := dispatchOnMessage(runtimeInstance, config, stream, message, logger)
            liveness.leaveCallback()

            /* cancelling would drop the transport under a frame being written, the peer reading 1006 instead of 1011 */
            if true == failed {
                stream.closeStatus.Store(int32(coderwebsocket.StatusInternalError))
                stream.closed.Store(true)
                return
            }
        }
    }
}

/* maximumCallbackGraceFactor bounds, in ping intervals, how long a running OnMessage callback may excuse a timed-out ping. A pong is processed only inside connection.Read, which the reader leaves while the callback runs, but a callback that never returns would otherwise excuse every ping forever and leak the hijacked connection's descriptor, hub subscription and three goroutines; past the grace the connection is closed and the callback is left to finish on its own. */
const maximumCallbackGraceFactor = 10

/* StreamOverflowCloseReason is the close reason, beside 1008 policy violation, of a stream the hub disconnected because its client fell behind. */
const StreamOverflowCloseReason = "the stream overflowed: events were missed"

/* connectionLiveness lets the ping loop tell a peer that is gone from a connection that cannot carry a ping or a pong right now: a pong is processed only inside connection.Read, which the read loop leaves while it runs a synchronous OnMessage callback, and a ping is written only once the data frame being flushed has left the socket. The activity, callback-start and write marks are nanoseconds since base, a monotonic reading taken at accept, so a wall-clock step can neither let a wedged callback excuse pings past the grace nor reap a healthy connection. */
type connectionLiveness struct {
    base                  time.Time
    lastActivityOffset    atomic.Int64
    callbackStartedOffset atomic.Int64
    callbacksRunning      atomic.Int64
    writeStartedOffset    atomic.Int64
    writesRunning         atomic.Int64
}

func newConnectionLiveness() *connectionLiveness {
    return &connectionLiveness{base: time.Now()}
}

func (instance *connectionLiveness) elapsed() time.Duration {
    return time.Since(instance.base)
}

func (instance *connectionLiveness) recordActivity() {
    instance.lastActivityOffset.Store(int64(instance.elapsed()))
}

func (instance *connectionLiveness) enterCallback() {
    instance.callbackStartedOffset.Store(int64(instance.elapsed()))
    instance.callbacksRunning.Add(1)
}

/* leaveCallback refreshes the activity mark before it decrements the running count, never the reverse: a ping loop that observes callbacksRunning drop to zero must already see a fresh activity mark, or it would read the pre-callback timestamp as staleness and reap a healthy connection at the very moment the callback returns. */
func (instance *connectionLiveness) leaveCallback() {
    instance.recordActivity()
    instance.callbacksRunning.Add(-1)
}

/* enterWrite marks the start before it increments the running count, never the reverse: a ping loop that observes writesRunning rise must already see the start mark, or a write with no mark yet would be read as one that outran its grace. */
func (instance *connectionLiveness) enterWrite() {
    instance.writeStartedOffset.Store(int64(instance.elapsed()))
    instance.writesRunning.Add(1)
}

func (instance *connectionLiveness) leaveWrite() {
    instance.writesRunning.Add(-1)
}

/* writeInFlight reports whether the handler is flushing a data frame right now; the ping loop samples it as it issues a ping, because that is the only moment at which a data frame can queue the ping behind itself. */
func (instance *connectionLiveness) writeInFlight() bool {
    return 0 < instance.writesRunning.Load()
}

/* cannotAnswer reports whether a pong could not have been processed even by a healthy peer. Either the ping was issued while a data frame was being flushed, and coder/websocket serialises control frames behind it, which excuses that one ping and a frame started after it only until writeGrace; a completed write is no evidence, since a write into a half-open connection succeeds while the send buffer has room. Or the reader is inside a callback still within its grace, or left one within the window; a callback past the grace excuses nothing, since holding the connection on its strength is what leaks it. */
func (instance *connectionLiveness) cannotAnswer(
    writeInFlightAtPing bool,
    window time.Duration,
    callbackGrace time.Duration,
    writeGrace time.Duration,
) bool {
    now := instance.elapsed()

    if true == writeInFlightAtPing {
        return true
    }

    if 0 < instance.writesRunning.Load() && now-time.Duration(instance.writeStartedOffset.Load()) < writeGrace {
        return true
    }

    if 0 < instance.callbacksRunning.Load() {
        return now-time.Duration(instance.callbackStartedOffset.Load()) < callbackGrace
    }

    return now-time.Duration(instance.lastActivityOffset.Load()) < window
}

/* pingLoop is the keepalive that detects a half-open or stalled client, which reads alone cannot on a broadcast stream that expects no client frames. Each tick sends a ping bounded by the interval; the read loop delivers the pong, and an unresponsive peer trips the timeout and cancels the connection context, unwinding the handler and the read loop. A ping issued during a synchronous OnMessage callback, or behind a data frame being flushed, times out however healthy the peer is, so a timed-out ping is death only when nothing excuses it and the peer was silent for two intervals; a write failure needs no grace. A successful ping records activity, the only liveness signal a receive-only client produces. */
func pingLoop(
    ctx context.Context,
    cancel context.CancelFunc,
    connection *coderwebsocket.Conn,
    interval time.Duration,
    writeGrace time.Duration,
    liveness *connectionLiveness,
) {
    ticker := time.NewTicker(interval)
    defer ticker.Stop()

    for {
        select {
        case <-ctx.Done():
            return
        case <-ticker.C:
            /* only at this instant can a data frame queue the ping behind itself */
            writeInFlight := liveness.writeInFlight()

            pingContext, pingCancel := context.WithTimeout(ctx, interval)
            pingErr := connection.Ping(pingContext)
            pingCancel()

            if nil == pingErr {
                liveness.recordActivity()

                continue
            }

            if nil != ctx.Err() {
                return
            }

            if true == errors.Is(pingErr, context.DeadlineExceeded) && true == liveness.cannotAnswer(writeInFlight, 2*interval, maximumCallbackGraceFactor*interval, writeGrace) {
                continue
            }

            cancel()

            return
        }
    }
}

/* the read goroutine runs outside the kernel's panic recovery, so a panic in the user OnMessage callback would crash the whole process; recover it, log it, and signal the connection to close. A returned error is logged and signals the same close. */
func dispatchOnMessage(
    runtimeInstance containercontract.Runtime,
    config StreamHandlerConfig,
    connection StreamConnection,
    message InboundMessage,
    logger connectionLogger,
) (failed bool) {
    defer func() {
        recovered := recover()
        if nil != recovered {
            /* PanicCause keeps an error panic value whole, cause chain and context included; a non-error value renders through the message; the stack is taken here, where the panicking frames are still on it */
            logger.error(
                "websocket OnMessage panicked",
                exception.NewError(fmt.Sprintf("websocket OnMessage panicked: %v", recovered), nil, exception.PanicCause(recovered)),
                exceptioncontract.Context{"panicStack": string(debug.Stack())},
            )
            failed = true
        }
    }()

    callbackErr := config.OnMessage(runtimeInstance, connection, message)
    if nil != callbackErr {
        logger.error("websocket OnMessage failed", callbackErr, nil)

        return true
    }

    return false
}

/* closeConnection marks the stream closed for Send, tears the socket down with the stream's close status and holds, bounded by StreamHandlerConfig.CloseHandshakeGrace, until the read loop has exited before the handler returns to the kernel, which keeps the request scope alive for a synchronous OnMessage callback resolving services against it. The bound is deliberately much shorter than the reaper's callback grace, because this wait is on the teardown path, where a long wait per wedged callback would stall hub shutdown and process exit; a callback that outruns it is abandoned, its next scope resolution panics, dispatchOnMessage recovers and logs it, and the message is lost by design. With a callback in flight the read loop is outside connection.Read, so a graceful Close cannot complete and would hold the transport for the library's five seconds while the deferred CloseNow loses the close CAS; CloseNow taken here wins it and frees the transport at once. With none in flight a graceful Close exchanges a close frame and the read loop's cancel frees the transport promptly. The grace is needed because connection.Close writes the close frame and waits for the peer's, which only the read loop reads; when that loop is wedged in a callback the handshake cannot complete, and coder/websocket would hold the handler goroutine and the hub subscription for five seconds. It reports whether a failure close handshake is still waiting for the peer's echo when the grace runs out, the handshake then owning the transport. */
func closeConnection(stream *streamConnection, liveness *connectionLiveness, readLoopDone <-chan struct{}, closeHandshakeGrace time.Duration, closeReason string) (handshakePending bool) {
    stream.closed.Store(true)

    closeStatus := coderwebsocket.StatusCode(stream.closeStatus.Load())
    closeHandshakeDone := make(chan struct{})

    if 0 < liveness.callbacksRunning.Load() {
        _ = stream.connection.CloseNow()
        close(closeHandshakeDone)
    } else {
        go func() {
            defer close(closeHandshakeDone)

            _ = stream.connection.Close(closeStatus, closeReason)
        }()
    }

    timer := time.NewTimer(closeHandshakeGrace)
    defer timer.Stop()

    select {
    case <-readLoopDone:
    case <-timer.C:
        return false
    }

    /* a failure status reaches the peer only if the deferred CloseNow does not cut the handshake that carries it */
    if coderwebsocket.StatusNormalClosure != closeStatus {
        select {
        case <-closeHandshakeDone:
        case <-timer.C:
            return true
        }
    }

    return false
}

func writeMessageType(binary bool) coderwebsocket.MessageType {
    if true == binary {
        return coderwebsocket.MessageBinary
    }

    return coderwebsocket.MessageText
}

/* streamConnection is the StreamConnection of one accepted connection. writeLock serialises every data frame, the broadcast ones and those of Send, so at most one write runs and the liveness write mark always belongs to it; it is a channel so a writer waiting behind a slow frame stays bounded by its own write context. */
type streamConnection struct {
    connection        *coderwebsocket.Conn
    connectionContext context.Context
    writeTimeout      time.Duration
    liveness          *connectionLiveness
    writeLock         chan struct{}
    closed            atomic.Bool
    closeStatus       atomic.Int32
}

func newStreamConnection(
    connection *coderwebsocket.Conn,
    connectionContext context.Context,
    writeTimeout time.Duration,
    liveness *connectionLiveness,
) *streamConnection {
    stream := &streamConnection{
        connection:        connection,
        connectionContext: connectionContext,
        writeTimeout:      writeTimeout,
        liveness:          liveness,
        writeLock:         make(chan struct{}, 1),
    }
    stream.closeStatus.Store(int32(coderwebsocket.StatusNormalClosure))

    return stream
}

func (instance *streamConnection) Send(runtimeInstance containercontract.Runtime, message OutboundMessage) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "websocket.streamConnection.Send"); nil != refuseErr {
        return refuseErr
    }

    return instance.write(runtimeInstance.Context(), writeMessageType(message.Binary), message.Payload)
}

func (instance *streamConnection) isClosed() bool {
    return true == instance.closed.Load() || nil != instance.connectionContext.Err()
}

/* write waits for the write lock and writes one frame, both bounded by the write timeout over ctx */
func (instance *streamConnection) write(ctx context.Context, messageType coderwebsocket.MessageType, payload []byte) error {
    if true == instance.isClosed() {
        return ErrStreamConnectionClosed
    }

    writeContext, writeCancel := context.WithTimeout(ctx, instance.writeTimeout)
    defer writeCancel()

    select {
    case instance.writeLock <- struct{}{}:
    case <-writeContext.Done():
        return writeContext.Err()
    case <-instance.connectionContext.Done():
        return ErrStreamConnectionClosed
    }
    defer func() {
        <-instance.writeLock
    }()

    if true == instance.isClosed() {
        return ErrStreamConnectionClosed
    }

    instance.liveness.enterWrite()
    writeErr := instance.connection.Write(writeContext, messageType, payload)
    instance.liveness.leaveWrite()

    if nil != writeErr && true == instance.isClosed() {
        return errors.Join(ErrStreamConnectionClosed, writeErr)
    }

    return writeErr
}

/* pingWriteGrace bounds how long an in-flight write may go on excusing a timed-out ping: one ping interval past this connection's write timeout, by which point the write has failed and the handler has closed the connection. */
func (instance *streamConnection) pingWriteGrace(idleTimeout time.Duration) time.Duration {
    return instance.writeTimeout + idleTimeout
}

/* connectionLogger is the logger of one connection, resolved while the request scope is alive. An error record whose logger is gone — none registered, or the scope closed before it was resolved — goes to the emergency logger rather than vanishing; a debug record is dropped. */
type connectionLogger struct {
    logger loggingcontract.Logger
}

func newConnectionLogger(runtimeInstance containercontract.Runtime) connectionLogger {
    return connectionLogger{logger: logging.LoggerFromRuntime(runtimeInstance)}
}

func (instance connectionLogger) error(message string, err error, context exceptioncontract.Context) {
    logger := instance.logger
    if nil == logger {
        logger = logging.EmergencyLogger()
    }

    logger.Error(message, exception.LogContext(err, exception.LogContextOptions{Extra: context}))
}

func asksWebsocketUpgrade(request *nethttp.Request) bool {
    return true == headerCarriesToken(request.Header, "Connection", "upgrade") && true == headerCarriesToken(request.Header, "Upgrade", "websocket")
}

func headerCarriesToken(header nethttp.Header, name string, token string) bool {
    for _, value := range header.Values(name) {
        for _, part := range strings.Split(value, ",") {
            if true == strings.EqualFold(token, strings.TrimSpace(part)) {
                return true
            }
        }
    }

    return false
}

func (instance connectionLogger) warning(message string, err error) {
    logger := instance.logger
    if nil == logger {
        logger = logging.EmergencyLogger()
    }

    logger.Warning(message, exception.LogContext(err, exception.LogContextOptions{}))
}

func (instance connectionLogger) debug(message string, err error) {
    if nil == instance.logger {
        return
    }

    instance.logger.Debug(message, exception.LogContext(err, exception.LogContextOptions{}))
}
