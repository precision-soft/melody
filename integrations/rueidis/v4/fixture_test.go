package rueidis

import (
    "bufio"
    "bytes"
    "context"
    "crypto/tls"
    "errors"
    "fmt"
    "io"
    "net"
    "os"
    "reflect"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/redis/rueidis"
    redisclient "github.com/redis/rueidis"
)

type stubClient struct {
    redisclient.Client
}

func expectErrorNamingField(t *testing.T, err error, field string) {
    t.Helper()

    if nil == err {
        t.Fatalf("expected a refusal naming %s, got none", field)
    }

    if field != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name %s, got %v: %v", field, exception.LogContext(err, exception.LogContextOptions{}), err)
    }
}

func expectPanicNamingField(t *testing.T, field string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a refusal naming %s, got no error panic", field)
        }

        expectErrorNamingField(t, recoveredErr, field)
    }()

    callback()
}

func exceptionContextOf(err error) map[string]any {
    return exception.LogContext(err, exception.LogContextOptions{})
}

func newTokenStoreRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func newTokenStoreClient(t *testing.T) redisclient.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping redis token store integration test")
    }

    provider := NewProvider("melody", ProviderConfig{})
    connection, openErr := provider.Open(openRuntime(t), ConnectionParameters{Address: address})
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    t.Cleanup(func() {
        connection.CloseWithContext(context.Background())
    })

    return connection.client
}

func openRuntime(t *testing.T) containercontract.Runtime {
    return &contextOnlyRuntime{ctx: t.Context()}
}

func connectionOver(client redisclient.Client) func(resolver containercontract.Resolver) (*Connection, error) {
    connection := NewConnection(client, "melody", ConnectionConfig{})

    return func(resolver containercontract.Resolver) (*Connection, error) {
        return connection, nil
    }
}

func runtimeOver(ctx context.Context) containercontract.Runtime {
    return &contextOnlyRuntime{ctx: ctx}
}

type gatedConn struct {
    net.Conn

    gate            *gate
    mutex           sync.Mutex
    deadline        time.Time
    deadlineChanged chan struct{}
    closed          chan struct{}
    closeOnce       sync.Once
}

type gate struct {
    mutex       sync.Mutex
    wedged      bool
    replyType   byte
    passReplies int
    nextDial    func(dialContext context.Context)
}

/* HoldNextDial runs hold on the next connection the client dials, after its connect returned and before the library's handshake */
func (instance *gate) HoldNextDial(hold func(dialContext context.Context)) {
    instance.mutex.Lock()
    instance.nextDial = hold
    instance.mutex.Unlock()
}

func (instance *gate) dialed(dialContext context.Context) {
    instance.mutex.Lock()
    hold := instance.nextDial
    instance.nextDial = nil
    instance.mutex.Unlock()

    if nil != hold {
        hold(dialContext)
    }
}

func (instance *gate) Wedge() {
    instance.mutex.Lock()
    instance.wedged = true
    instance.replyType = 0
    instance.mutex.Unlock()
}

func (instance *gate) WedgeIntegerReplies() {
    instance.mutex.Lock()
    instance.wedged = true
    instance.replyType = ':'
    instance.mutex.Unlock()
}

func (instance *gate) WedgeIntegerRepliesAfter(passed int) {
    instance.mutex.Lock()
    instance.wedged = true
    instance.replyType = ':'
    instance.passReplies = passed
    instance.mutex.Unlock()
}

func (instance *gate) WedgeArrayRepliesAfter(passed int) {
    instance.mutex.Lock()
    instance.wedged = true
    instance.replyType = '*'
    instance.passReplies = passed
    instance.mutex.Unlock()
}

func (instance *gate) swallows(first byte) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if false == instance.wedged {
        return false
    }

    if 0 == instance.replyType {
        return true
    }

    if first != instance.replyType {
        return false
    }

    if 0 < instance.passReplies {
        instance.passReplies--

        return false
    }

    return true
}

func (instance *gatedConn) Read(buffer []byte) (int, error) {
    n, err := instance.Conn.Read(buffer)
    if nil != err {
        return n, err
    }

    if 0 == n || false == instance.gate.swallows(buffer[0]) {
        return n, nil
    }

    for {
        instance.mutex.Lock()
        deadline := instance.deadline
        instance.mutex.Unlock()

        var timerChannel <-chan time.Time
        if false == deadline.IsZero() {
            remaining := time.Until(deadline)
            if 0 >= remaining {
                return 0, os.ErrDeadlineExceeded
            }

            timer := time.NewTimer(remaining)
            timerChannel = timer.C
            defer timer.Stop()
        }

        select {
        case <-instance.closed:
            return 0, net.ErrClosed
        case <-timerChannel:
            return 0, os.ErrDeadlineExceeded
        case <-instance.deadlineChanged:
        }
    }
}

func (instance *gatedConn) recordDeadline(t time.Time) {
    instance.mutex.Lock()
    instance.deadline = t
    instance.mutex.Unlock()

    select {
    case instance.deadlineChanged <- struct{}{}:
    default:
    }
}

func (instance *gatedConn) SetDeadline(t time.Time) error {
    instance.recordDeadline(t)

    return instance.Conn.SetDeadline(t)
}

func (instance *gatedConn) SetReadDeadline(t time.Time) error {
    instance.recordDeadline(t)

    return instance.Conn.SetReadDeadline(t)
}

func (instance *gatedConn) Close() error {
    instance.closeOnce.Do(func() {
        close(instance.closed)
    })

    return instance.Conn.Close()
}

func dialGated(t *testing.T) (redisclient.Client, *gate) {
    t.Helper()

    return dialGatedOver(t, 0)
}

/* dialGatedOnOneWire builds the client on one pipeline connection, so the connection a command lands on is known */
func dialGatedOnOneWire(t *testing.T) (redisclient.Client, *gate) {
    t.Helper()

    return dialGatedOver(t, -1)
}

func dialGatedOver(t *testing.T, pipelineMultiplex int) (redisclient.Client, *gate) {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    shared := &gate{}
    client, clientErr := redisclient.NewClient(redisclient.ClientOption{
        InitAddress:       []string{address},
        DisableCache:      true,
        ConnWriteTimeout:  clientConnectionWriteTimeoutRule.Default,
        PipelineMultiplex: pipelineMultiplex,
        DialCtxFn: func(ctx context.Context, addr string, dialer *net.Dialer, tlsConfig *tls.Config) (net.Conn, error) {
            raw, dialErr := dialer.DialContext(ctx, "tcp", addr)
            if nil != dialErr {
                return nil, dialErr
            }

            shared.dialed(ctx)

            return &gatedConn{Conn: raw, gate: shared, deadlineChanged: make(chan struct{}, 1), closed: make(chan struct{})}, nil
        },
    })
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }

    t.Cleanup(client.Close)

    return client, shared
}

func pingSwallowingProxy(t *testing.T) string {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }

    t.Cleanup(func() {
        listener.Close()
    })

    go func() {
        for {
            downstream, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }

            upstream, dialErr := net.Dial("tcp", address)
            if nil != dialErr {
                downstream.Close()
                continue
            }

            swallowing := &sync.Once{}
            swallowed := make(chan struct{})

            go func() {
                buffer := make([]byte, 4096)
                for {
                    read, readErr := downstream.Read(buffer)
                    if 0 < read {
                        if true == strings.Contains(string(buffer[:read]), "PING") {
                            swallowing.Do(func() {
                                close(swallowed)
                            })
                        }

                        if _, writeErr := upstream.Write(buffer[:read]); nil != writeErr {
                            break
                        }
                    }

                    if nil != readErr {
                        break
                    }
                }

                upstream.Close()
                downstream.Close()
            }()

            go func() {
                buffer := make([]byte, 4096)
                for {
                    read, readErr := upstream.Read(buffer)
                    if 0 < read {
                        select {
                        case <-swallowed:
                            continue
                        default:
                        }

                        if _, writeErr := downstream.Write(buffer[:read]); nil != writeErr {
                            break
                        }
                    }

                    if nil != readErr {
                        break
                    }
                }

                downstream.Close()
            }()
        }
    }()

    return listener.Addr().String()
}

/* far below the client's five-second connection timeout, so an unbounded round trip fails on the timer */
const boundProbeBudget = 2 * time.Second

func awaitOutcome(t *testing.T, budget time.Duration, call func() error) error {
    t.Helper()

    outcome := make(chan error, 1)

    go func() {
        defer func() {
            if recovered := recover(); nil != recovered {
                if recoveredErr, ok := recovered.(error); ok {
                    outcome <- recoveredErr

                    return
                }

                outcome <- fmt.Errorf("panic: %v", recovered)
            }
        }()

        outcome <- call()
    }()

    select {
    case result := <-outcome:
        return result
    case <-time.After(budget):
        t.Fatalf("the call did not return within %s", budget)

        return nil
    }
}

func requireDeadlineExceeded(t *testing.T, err error) {
    t.Helper()

    if nil == err {
        t.Fatalf("expected the bounded call to be refused, got nil")
    }

    if false == errors.Is(err, context.DeadlineExceeded) {
        t.Fatalf("expected context.DeadlineExceeded in the chain, got %v", err)
    }
}

/* far below the client's fixed one-second wait on a connection it closes, so a call held for it fails on the elapsed time */
const overrunProbeBudget = 500 * time.Millisecond

func scopedRuntimeOver(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

/* breakTheOneWire wedges the store and lets one ping time out on the client's only pipeline connection, which the client puts back to be dialed by the next command before the ping returns */
func breakTheOneWire(t *testing.T, client redisclient.Client, storeGate *gate) {
    t.Helper()

    storeGate.Wedge()

    breakContext, cancelBreak := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancelBreak()

    if nil == awaitOutcome(t, 10*time.Second, func() error { return client.Do(breakContext, client.B().Ping().Build()).Error() }) {
        t.Fatalf("expected the ping against the wedged store to fail")
    }
}

func requireAnsweredAtTheDeadlineAsTheRedialConnects(t *testing.T, client redisclient.Client, storeGate *gate, call func(runtimeInstance containercontract.Runtime) error) error {
    t.Helper()

    breakTheOneWire(t, client, storeGate)

    storeGate.HoldNextDial(func(dialContext context.Context) {
        <-dialContext.Done()
    })

    callContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    started := time.Now()
    callErr := awaitOutcome(t, 10*time.Second, func() error { return call(scopedRuntimeOver(callContext)) })
    elapsed := time.Since(started)

    if false == errors.Is(callErr, context.DeadlineExceeded) {
        t.Fatalf("expected the call cut as its redial connects to fail on its deadline, got %v", callErr)
    }

    if overrunProbeBudget < elapsed {
        t.Fatalf("expected the call to be answered at its 50ms deadline, it took %s", elapsed)
    }

    return callErr
}

func requireNotHeldBehindAnotherCallersDial(t *testing.T, client redisclient.Client, storeGate *gate, call func(runtimeInstance containercontract.Runtime) error) error {
    t.Helper()

    breakTheOneWire(t, client, storeGate)

    dialStarted := make(chan struct{})
    storeGate.HoldNextDial(func(dialContext context.Context) {
        close(dialStarted)
        <-dialContext.Done()
    })

    firstContext, cancelFirst := context.WithCancel(context.Background())
    firstDone := make(chan struct{})

    go func() {
        defer close(firstDone)

        _ = call(scopedRuntimeOver(firstContext))
    }()

    defer func() {
        cancelFirst()
        <-firstDone
    }()

    select {
    case <-dialStarted:
    case <-time.After(5 * time.Second):
        t.Fatalf("the first call never dialed")
    }

    callContext, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
    defer cancel()

    started := time.Now()
    callErr := awaitOutcome(t, 10*time.Second, func() error { return call(scopedRuntimeOver(callContext)) })
    elapsed := time.Since(started)

    if false == errors.Is(callErr, context.DeadlineExceeded) {
        t.Fatalf("expected the call waiting on another caller's dial to fail on its deadline, got %v", callErr)
    }

    if overrunProbeBudget < elapsed {
        t.Fatalf("expected the call to be answered at its 10ms deadline, it took %s", elapsed)
    }

    return callErr
}

type capturingLogger struct {
    records []capturedRecord
}

type capturedRecord struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

func (instance *capturingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.records = append(instance.records, capturedRecord{level: level, message: message, context: context})
}

func (instance *capturingLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *capturingLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *capturingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *capturingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *capturingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *capturingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *capturingLogger) CauseChainDepth() int {
    return 8
}

type scriptCountingConn struct {
    net.Conn
    frames *atomic.Int64
}

func (instance *scriptCountingConn) Write(payload []byte) (int, error) {
    instance.frames.Add(int64(bytes.Count(bytes.ToUpper(payload), []byte("\r\nEVAL"))))

    return instance.Conn.Write(payload)
}

type contextOnlyRuntime struct {
    ctx context.Context
}

func (instance *contextOnlyRuntime) Context() context.Context {
    return instance.ctx
}

func (instance *contextOnlyRuntime) Scope() containercontract.Scope {
    return nil
}

func (instance *contextOnlyRuntime) Kind() containercontract.Kind {
    return containercontract.KindRun
}

type commandCountingConn struct {
    net.Conn
    commands *atomic.Int64
}

func (instance *commandCountingConn) Write(payload []byte) (int, error) {
    upper := bytes.ToUpper(payload)
    for _, command := range [][]byte{[]byte("\r\nEVAL"), []byte("\r\nSSCAN\r\n"), []byte("\r\nSCAN\r\n"), []byte("\r\nHMGET\r\n"), []byte("\r\nDEL\r\n")} {
        instance.commands.Add(int64(bytes.Count(upper, command)))
    }

    return instance.Conn.Write(payload)
}

func newCommandCountingClient(t *testing.T) (redisclient.Client, *atomic.Int64) {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS is not set")
    }

    commands := &atomic.Int64{}
    client, clientErr := redisclient.NewClient(redisclient.ClientOption{
        InitAddress:  []string{address},
        DisableCache: true,
        DialCtxFn: func(ctx context.Context, addr string, dialer *net.Dialer, tlsConfig *tls.Config) (net.Conn, error) {
            raw, dialErr := dialer.DialContext(ctx, "tcp", addr)
            if nil != dialErr {
                return nil, dialErr
            }

            return &commandCountingConn{Conn: raw, commands: commands}, nil
        },
    })
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }

    t.Cleanup(client.Close)

    return client, commands
}

func newScriptCountingClient(t *testing.T) (redisclient.Client, *atomic.Int64) {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS is not set")
    }

    frames := &atomic.Int64{}
    client, clientErr := redisclient.NewClient(redisclient.ClientOption{
        InitAddress:  []string{address},
        DisableCache: true,
        DialCtxFn: func(ctx context.Context, addr string, dialer *net.Dialer, tlsConfig *tls.Config) (net.Conn, error) {
            raw, dialErr := dialer.DialContext(ctx, "tcp", addr)
            if nil != dialErr {
                return nil, dialErr
            }

            return &scriptCountingConn{Conn: raw, frames: frames}, nil
        },
    })
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }

    t.Cleanup(client.Close)

    return client, frames
}

func mustCreateLock(lock lockcontract.Lock, createErr error) lockcontract.Lock {
    if nil != createErr {
        panic(createErr)
    }

    return lock
}

func newTestConnection(client redisclient.Client) *Connection {
    return NewConnection(client, "melody", ConnectionConfig{})
}

func expectPanicNamingTheArgument(t *testing.T, argument string, callback func()) {
    t.Helper()

    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatalf("expected a panic naming the argument %s", argument)
        }

        recoveredErr, isError := recovered.(error)
        if false == isError || argument != exceptionContextOf(recoveredErr)["argument"] {
            t.Fatalf("expected a panic naming the argument %s, got %v", argument, recovered)
        }
    }()

    callback()
}

func subscribeTestTopic(t *testing.T, hub *melodyhttp.ServerSentEventHub, topic string) *melodyhttp.ServerSentEventSubscriber {
    t.Helper()

    subscriber, subscribeErr := hub.Subscribe(topic, melodyhttp.SubscribeOptions{})
    if nil != subscribeErr {
        t.Fatalf("unexpected subscribe error: %v", subscribeErr)
    }

    return subscriber
}

func captureStandardError(t *testing.T, action func()) string {
    t.Helper()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    savedStandardError := os.Stderr
    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = writeEnd
    _ = logging.EmergencyLogger()
    os.Stderr = savedStandardError

    action()

    logging.CloseEmergencyLogger(context.Background())
    _ = writeEnd.Close()

    written, readErr := io.ReadAll(readEnd)
    _ = readEnd.Close()
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    return string(written)
}

func expectRefusalNamingDoor(t *testing.T, refusal error, door string) {
    t.Helper()

    if nil == refusal || door != exception.LogContext(refusal, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected a nil-runtime refusal naming %s, got %v", door, refusal)
    }
}

type closeCountingClient struct {
    rueidis.Client
    closed atomic.Int64
}

func (instance *closeCountingClient) Close() {
    instance.closed.Add(1)
}

func closedTestClient(t *testing.T) rueidis.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping redis rate limiter integration test")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}})
    if nil != clientErr {
        t.Fatalf("could not connect to redis: %v", clientErr)
    }

    client.Close()

    return client
}

type containerRegistrar struct {
    target containercontract.Container
}

func (instance *containerRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *containerRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.target.MustRegister(serviceName, provider, options)
}

func (instance *containerRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    return instance.target.Register(serviceName, provider, options)
}

func (instance *containerRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.target.MustRegister(serviceName, provider, options)
}

func (instance *containerRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return nil
}

func (instance *containerRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

func countingListener(t *testing.T) (string, *atomic.Int64) {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }

    t.Cleanup(func() {
        listener.Close()
    })

    accepted := &atomic.Int64{}

    go func() {
        for {
            connection, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }

            accepted.Add(1)
            connection.Close()
        }
    }()

    return listener.Addr().String(), accepted
}

type fakeClient struct {
    rueidis.Client
}

type lapsedDeadlineContext struct {
    context.Context
}

func (instance lapsedDeadlineContext) Deadline() (time.Time, bool) {
    return time.Now().Add(-time.Second), true
}

func newLockRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

type plaintextAddressEnvironmentSource struct {
    values map[string]string
}

func (instance *plaintextAddressEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return instance.values, nil
}

type rateLimiterCyclicError struct {
    next error
}

func (instance *rateLimiterCyclicError) Error() string {
    return "cyclic link"
}

func (instance *rateLimiterCyclicError) Unwrap() error {
    return instance.next
}

func rateLimiterTestClient(t *testing.T) rueidis.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping redis rate limiter integration test")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}})
    if nil != clientErr {
        t.Fatalf("could not connect to redis: %v", clientErr)
    }

    t.Cleanup(client.Close)

    return client
}

func resolveSessionRoleStorage(t *testing.T, values map[string]string, sessionConfig SessionStorageConfig) (*SessionStorage, *capturingLogger) {
    t.Helper()

    logger := &capturingLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[loggingcontract.Logger](serviceContainer, logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logger, nil
    }, container.RegisterOptions{})

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), &plaintextAddressEnvironmentSource{values: values})
    if nil != environmentErr {
        t.Fatalf("environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, t.TempDir(), melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("configuration: %v", configurationErr)
    }

    container.MustRegister[configcontract.Configuration](serviceContainer, melodyconfig.ServiceConfig, func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
        return configuration, nil
    }, container.RegisterOptions{})

    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Session: &sessionConfig}).RegisterServices(&containerRegistrar{target: serviceContainer})

    return container.MustFromResolver[sessioncontract.Storage](t.Context(), serviceContainer, session.ServiceSessionStorage).(*SessionStorage), logger
}

/* a store that answers each command by its name, so a door's second attempt is judged without a live redis */
func newAnsweringClient(t *testing.T, answers map[string]string) redisclient.Client {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }
    t.Cleanup(func() { _ = listener.Close() })

    go func() {
        for {
            connection, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }

            go answerCommands(connection, answers)
        }
    }()

    client, clientErr := redisclient.NewClient(redisclient.ClientOption{
        InitAddress:       []string{listener.Addr().String()},
        DisableCache:      true,
        ForceSingleClient: true,
    })
    if nil != clientErr {
        t.Fatalf("could not reach the answering store: %v", clientErr)
    }
    t.Cleanup(client.Close)

    return client
}

func answerCommands(connection net.Conn, answers map[string]string) {
    defer connection.Close()

    reader := bufio.NewReader(connection)
    for {
        header, headerErr := reader.ReadString('\n')
        if nil != headerErr {
            return
        }

        count, _ := strconv.Atoi(strings.TrimSpace(header[1:]))
        name := ""
        for index := 0; index < count; index++ {
            lengthLine, lengthErr := reader.ReadString('\n')
            if nil != lengthErr {
                return
            }

            length, _ := strconv.Atoi(strings.TrimSpace(lengthLine[1:]))
            word := make([]byte, length+2)
            if _, readErr := io.ReadFull(reader, word); nil != readErr {
                return
            }

            if 0 == index {
                name = strings.ToUpper(string(word[:length]))
            }
        }

        answer, known := answers[name]
        if "HELLO" == name {
            answer = "%2\r\n$7\r\nversion\r\n$5\r\n7.2.0\r\n$5\r\nproto\r\n:3\r\n"
        } else if false == known {
            answer = "+OK\r\n"
        }

        if _, writeErr := io.WriteString(connection, answer); nil != writeErr {
            return
        }
    }
}

func requireRunAgainPastACancelledDial(t *testing.T, answers map[string]string, call func(client redisclient.Client) error) {
    t.Helper()

    client := &canceledOnceClient{Client: newAnsweringClient(t, answers)}
    if callErr := call(client); nil != callErr {
        t.Fatalf("expected the call to outlive another caller's cancelled dial, got %v: %v", callErr, errors.Unwrap(callErr))
    }

    if 2 != client.calls {
        t.Fatalf("expected the call to be run twice, got %d", client.calls)
    }
}
