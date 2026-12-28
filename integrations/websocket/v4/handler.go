package websocket

import (
    "context"
    "encoding/base64"
    "errors"
    "fmt"
    nethttp "net/http"
    "net/url"
    "path/filepath"
    "runtime/debug"
    "strconv"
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

    /* ConnectionOptions declares what one connection overrides of the handler's configuration; nil overrides nothing. */
    ConnectionOptions func(runtimeInstance containercontract.Runtime, request httpcontract.Request) StreamConnectionOptions

    /* OriginPatterns are the origins Accept admits, the library's same-origin check when empty. */
    OriginPatterns []string

    /* BinaryWrites writes binary frames in place of text ones. */
    BinaryWrites bool

    /* ReadLimit caps one inbound message: 32 KiB by default, at least 1, unlimited admitted for frames of any size. It is written to every connection, so the library's own default never governs a stream unasked. */
    ReadLimit bound.Count

    /* IdleTimeout is the keepalive ping interval and the pong window, 30s by default, at least 1s. */
    IdleTimeout bound.Duration

    /* CloseHandshakeGrace bounds the closing handshake on the teardown path. */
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
    /* Send writes one frame under the connection's writer lock, bounded by the write timeout and the runtime; see the README. */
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

    /* a malformed glob would let every cross-origin handshake through the library's Accept */
    for index, pattern := range config.OriginPatterns {
        if _, matchErr := filepath.Match(strings.ToLower(pattern), ""); nil != matchErr {
            return resolvedStreamHandlerConfig{}, exception.NewError(
                "the websocket origin pattern is malformed",
                exceptioncontract.Context{"field": "StreamHandlerConfig.OriginPatterns[" + strconv.Itoa(index) + "]", "pattern": pattern},
                matchErr,
            )
        }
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
        /* a request asking no upgrade is answered 426 before the hub is read or a slot taken, and unrecorded */
        if false == asksWebsocketUpgrade(request.HttpRequest()) {
            writer.Header().Set("Connection", "Upgrade")
            writer.Header().Set("Upgrade", "websocket")
            writer.WriteHeader(nethttp.StatusUpgradeRequired)

            return nil, nil
        }

        /* a handshake the library would refuse is answered as it would, before the hub is read, so a client repeating a foreign Origin or a bad key holds no slot and writes no journal line */
        if true == refuseHandshakeBeforeTheHub(writer, request.HttpRequest(), config.OriginPatterns) {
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

        /* the handler waits on readLoopDone before returning, up to the close handshake grace, after which a still-running OnMessage callback is abandoned as the README says */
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

/* maximumCallbackGraceFactor bounds, in ping intervals, how long a running OnMessage callback may excuse a timed-out ping. */
const maximumCallbackGraceFactor = 10

/* StreamOverflowCloseReason is the close reason, beside 1008 policy violation, of a stream the hub disconnected because its client fell behind. */
const StreamOverflowCloseReason = "the stream overflowed: events were missed"

/* a pong is processed only inside connection.Read, which the read loop leaves while a callback runs */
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

/* the activity mark is refreshed before the decrement, or the ping loop reads a stale mark and reaps a healthy connection */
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

/* cannotAnswer reports whether a pong could not have been processed even by a healthy peer. */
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

/* pingLoop detects a half-open client, which reads alone cannot on a stream that expects no client frames. */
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
    if false == exception.IsNil(callbackErr) {
        logger.error("websocket OnMessage failed", callbackErr, nil)

        return true
    }

    return false
}

/* closeConnection waits for the read loop, since a running OnMessage callback still resolves services against the request scope. */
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

/* writeLock is a channel so a writer waiting behind a slow frame stays bounded by its own write context */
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

/* connectionLogger sends an error record to the emergency logger when the scope's logger is gone. */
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

    defer containLoggerPanic()

    logger.Error(message, exception.LogContext(err, exception.LogContextOptions{Extra: context}))
}

/* refuseHandshakeBeforeTheHub mirrors the checks of coder/websocket's Accept, which stays the judge. */
func refuseHandshakeBeforeTheHub(writer nethttp.ResponseWriter, request *nethttp.Request, originPatterns []string) bool {
    if false == request.ProtoAtLeast(1, 1) {
        nethttp.Error(writer, fmt.Sprintf("WebSocket protocol violation: handshake request must be at least HTTP/1.1: %q", request.Proto), nethttp.StatusUpgradeRequired)

        return true
    }

    /* the kernel's HEAD fallback routes a HEAD upgrade to this GET handler */
    if nethttp.MethodGet != request.Method {
        nethttp.Error(writer, fmt.Sprintf("WebSocket protocol violation: handshake request method is not GET but %q", request.Method), nethttp.StatusMethodNotAllowed)

        return true
    }

    if "13" != request.Header.Get("Sec-WebSocket-Version") {
        writer.Header().Set("Sec-WebSocket-Version", "13")
        nethttp.Error(writer, "unsupported WebSocket protocol version (only 13 is supported)", nethttp.StatusBadRequest)

        return true
    }

    keys := request.Header.Values("Sec-WebSocket-Key")
    if 1 != len(keys) {
        nethttp.Error(writer, "WebSocket protocol violation: one Sec-WebSocket-Key is required", nethttp.StatusBadRequest)

        return true
    }

    if decoded, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(keys[0])); nil != decodeErr || 16 != len(decoded) {
        nethttp.Error(writer, "WebSocket protocol violation: invalid Sec-WebSocket-Key, must be a 16 byte base64 encoded string", nethttp.StatusBadRequest)

        return true
    }

    if false == originRefused(request, originPatterns) {
        return false
    }

    nethttp.Error(writer, "request Origin is not authorized", nethttp.StatusForbidden)

    return true
}

func originRefused(request *nethttp.Request, originPatterns []string) bool {
    origin := request.Header.Get("Origin")
    if "" == origin {
        return false
    }

    parsed, parseErr := url.Parse(origin)
    if nil != parseErr {
        return true
    }

    if true == strings.EqualFold(request.Host, parsed.Host) {
        return false
    }

    for _, pattern := range originPatterns {
        matched, matchErr := filepath.Match(strings.ToLower(pattern), strings.ToLower(parsed.Host))
        if nil != matchErr || true == matched {
            return false
        }
    }

    return true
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

/* containLoggerPanic keeps a logger that panics from ending the process: the read goroutine has no caller to contain it */
func containLoggerPanic() {
    if recovered := recover(); nil != recovered {
        logging.EmergencyLogger().Error("the logger of a websocket connection panicked", loggingcontract.Context{"panic": fmt.Sprint(recovered)})
    }
}

func (instance connectionLogger) warning(message string, err error) {
    logger := instance.logger
    if nil == logger {
        logger = logging.EmergencyLogger()
    }

    defer containLoggerPanic()

    logger.Warning(message, exception.LogContext(err, exception.LogContextOptions{}))
}

func (instance connectionLogger) debug(message string, err error) {
    if nil == instance.logger {
        return
    }

    defer containLoggerPanic()

    instance.logger.Debug(message, exception.LogContext(err, exception.LogContextOptions{}))
}
