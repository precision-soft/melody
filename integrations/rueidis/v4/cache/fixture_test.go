package cache

import (
    "context"
    "crypto/tls"
    "net"
    "os"
    "reflect"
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

    prefix := "melody:test:" + t.Name() + ":"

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
    mutex  sync.Mutex
    wedged bool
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

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    shared := &gate{}
    client, clientErr := rueidis.NewClient(rueidis.ClientOption{
        InitAddress:      []string{address},
        DisableCache:     true,
        ConnWriteTimeout: 5 * time.Second,
        DialCtxFn: func(ctx context.Context, addr string, dialer *net.Dialer, tlsConfig *tls.Config) (net.Conn, error) {
            raw, dialErr := dialer.DialContext(ctx, "tcp", addr)
            if nil != dialErr {
                return nil, dialErr
            }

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
