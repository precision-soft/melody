package cache

import (
    "bufio"
    "context"
    "crypto/rand"
    "crypto/tls"
    "errors"
    "io"
    "net"
    "os"
    "reflect"
    "strconv"
    "strings"
    "sync"
    "testing"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/redis/rueidis"
)

/* one per process, so two runs against one store never clear each other's keys */
var testRunPrefix = "melody:test:" + rand.Text() + ":"

func testRuntime() containercontract.Runtime {
    return testRuntimeUnder(context.Background())
}

func testRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type contextlessTestRuntime struct {
    containercontract.Runtime
}

func (instance *contextlessTestRuntime) Context() context.Context {
    return nil
}

func liveBackend(t *testing.T) (*Backend, rueidis.Client) {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{
        InitAddress:  []string{address},
        DisableCache: true,
    })
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }

    t.Cleanup(client.Close)

    prefix := testRunPrefix + t.Name() + ":"

    backend, backendErr := NewBackend(newTestConnection(client), BackendConfig{KeyPrefix: prefix})
    if nil != backendErr {
        t.Fatalf("could not build the backend: %v", backendErr)
    }

    t.Cleanup(func() {
        /* cleared through its own backend: the test may have closed the one under test, and a closed backend refuses */
        cleaner, cleanerErr := NewBackend(newTestConnection(client), BackendConfig{KeyPrefix: prefix})
        if nil != cleanerErr {
            t.Logf("could not build the cleanup backend: %v", cleanerErr)

            return
        }

        if clearErr := cleaner.Clear(testRuntime()); nil != clearErr {
            t.Logf("could not clear the test prefix: %v", clearErr)
        }
    })

    return backend, client
}

func rawTtl(t *testing.T, client rueidis.Client, fullKey string) int64 {
    t.Helper()

    response := client.Do(context.Background(), client.B().Pttl().Key(fullKey).Build())
    remaining, remainingErr := response.AsInt64()
    if nil != remainingErr {
        t.Fatalf("could not read the expiry of %s: %v", fullKey, remainingErr)
    }

    return remaining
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
    mutex    sync.Mutex
    wedged   bool
    nextDial func(dialContext context.Context)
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
    instance.mutex.Unlock()
}

func (instance *gate) IsWedged() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.wedged
}

func (instance *gatedConn) Read(buffer []byte) (int, error) {
    n, err := instance.Conn.Read(buffer)
    if false == instance.gate.IsWedged() {
        return n, err
    }

    if nil != err {
        return 0, err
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

func dialGated(t *testing.T) (rueidis.Client, *gate) {
    t.Helper()

    return dialGatedOver(t, 0)
}

/* dialGatedOnOneWire builds the client on one pipeline connection, so the connection a command lands on is known */
func dialGatedOnOneWire(t *testing.T) (rueidis.Client, *gate) {
    t.Helper()

    return dialGatedOver(t, -1)
}

func dialGatedOver(t *testing.T, pipelineMultiplex int) (rueidis.Client, *gate) {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    shared := &gate{}
    client, clientErr := rueidis.NewClient(rueidis.ClientOption{
        InitAddress:       []string{address},
        DisableCache:      true,
        ConnWriteTimeout:  5 * time.Second,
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

func awaitOutcome(t *testing.T, budget time.Duration, call func() error) error {
    t.Helper()

    outcome := make(chan error, 1)

    go func() {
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

func newTestConnection(client rueidis.Client) *melodyrueidis.Connection {
    return melodyrueidis.NewConnection(client, "melody", melodyrueidis.ConnectionConfig{})
}

/* backendClient answers the client the backend's connection holds, dialling a lazy one under a test runtime */
func backendClient(t *testing.T, backend *Backend) rueidis.Client {
    t.Helper()

    client, clientErr := backend.connection.ClientWithRuntime(testRuntime())
    if nil != clientErr {
        t.Fatalf("backend client: %v", clientErr)
    }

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

func registerConnectionOver(serviceContainer containercontract.Container, client rueidis.Client) {
    serviceContainer.MustRegister(
        melodyrueidis.ServiceConnection,
        func(resolver containercontract.Resolver) (*melodyrueidis.Connection, error) {
            return melodyrueidis.NewConnection(client, "melody", melodyrueidis.ConnectionConfig{}), nil
        },
        containercontract.RegisterOptions{},
    )
}

type teardownSpyClient struct {
    rueidis.Client
    closed bool
}

func (instance *teardownSpyClient) Close() {
    instance.closed = true
}

/* the ping returns only after the client put its only pipeline connection back to be dialed, so the call that follows dials it */
func requireAnsweredAtTheDeadlineAsTheRedialConnects(t *testing.T, client rueidis.Client, storeGate *gate, call func(runtimeInstance containercontract.Runtime) error) error {
    t.Helper()

    storeGate.Wedge()

    breakContext, cancelBreak := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancelBreak()

    if nil == awaitOutcome(t, 10*time.Second, func() error { return client.Do(breakContext, client.B().Ping().Build()).Error() }) {
        t.Fatalf("expected the ping against the wedged store to fail")
    }

    storeGate.HoldNextDial(func(dialContext context.Context) {
        <-dialContext.Done()
    })

    callContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    started := time.Now()
    callErr := awaitOutcome(t, 10*time.Second, func() error { return call(testRuntimeUnder(callContext)) })
    elapsed := time.Since(started)

    if false == errors.Is(callErr, context.DeadlineExceeded) {
        t.Fatalf("expected the call cut as its redial connects to fail on its deadline, got %v", callErr)
    }

    if 500*time.Millisecond < elapsed {
        t.Fatalf("expected the call to be answered at its 50ms deadline, it took %s", elapsed)
    }

    return callErr
}

/* a store that answers each command by its name, so a door's second attempt is judged without a live redis */
func newAnsweringClient(t *testing.T, answers map[string]string) rueidis.Client {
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

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{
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

type canceledOnceClient struct {
    rueidis.Client
    calls int
}

func (instance *canceledOnceClient) callContext(ctx context.Context) context.Context {
    instance.calls++
    if 1 != instance.calls {
        return ctx
    }

    canceled, cancel := context.WithCancel(ctx)
    cancel()

    return canceled
}

func (instance *canceledOnceClient) Do(ctx context.Context, command rueidis.Completed) rueidis.RedisResult {
    return instance.Client.Do(instance.callContext(ctx), command)
}

func (instance *canceledOnceClient) DoMulti(ctx context.Context, commands ...rueidis.Completed) []rueidis.RedisResult {
    return instance.Client.DoMulti(instance.callContext(ctx), commands...)
}
