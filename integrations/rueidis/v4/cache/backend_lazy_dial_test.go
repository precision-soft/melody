package cache

import (
    "context"
    "errors"
    "net"
    "os"
    "strings"
    "testing"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/bound"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
)

func lazyConnection(t *testing.T, address string) *melodyrueidis.Connection {
    t.Helper()

    connection, openErr := melodyrueidis.NewProvider("melody", melodyrueidis.ProviderConfig{
        Client: melodyrueidis.ClientConfig{LazyDial: true, DialTimeout: bound.Of(100 * time.Millisecond)},
        Retry:  melodyrueidis.RetryConfig{MaxAttempts: bound.Of(1)},
    }).Open(testRuntime(), melodyrueidis.ConnectionParameters{Address: address})
    if nil != openErr {
        t.Fatalf("expected the lazy open to answer, got %v", openErr)
    }

    t.Cleanup(func() { _ = connection.CloseWithContext(context.Background()) })

    return connection
}

func TestBackend_EveryDoorOverALazyConnectionToAnUnreachableStoreAnswersTheDialError(t *testing.T) {
    backend, backendErr := NewBackend(lazyConnection(t, "127.0.0.1:1"), BackendConfig{})
    if nil != backendErr {
        t.Fatalf("backend: %v", backendErr)
    }

    for _, door := range []struct {
        name string
        call func() error
    }{
        {"Get", func() error { _, _, err := backend.Get(testRuntime(), "key"); return err }},
        {"Set", func() error { return backend.Set(testRuntime(), "key", []byte("x"), bound.Of(time.Second), cachecontract.SetOptions{}) }},
        {"Delete", func() error { return backend.Delete(testRuntime(), "key") }},
        {"Has", func() error { _, err := backend.Has(testRuntime(), "key"); return err }},
        {"Clear", func() error { return backend.Clear(testRuntime()) }},
        {"ClearByPrefix", func() error { return backend.ClearByPrefix(testRuntime(), "key") }},
        {"Many", func() error { _, err := backend.Many(testRuntime(), []string{"key"}); return err }},
        {"SetMultiple", func() error {
            return backend.SetMultiple(testRuntime(), map[string][]byte{"key": []byte("x")}, bound.Of(time.Second), cachecontract.SetOptions{})
        }},
        {"DeleteMultiple", func() error { return backend.DeleteMultiple(testRuntime(), []string{"key"}) }},
        {"Increment", func() error { _, err := backend.Increment(testRuntime(), "key", 1, cachecontract.CounterOptions{Ttl: bound.Of(time.Second)}); return err }},
        {"Decrement", func() error { _, err := backend.Decrement(testRuntime(), "key", 1, cachecontract.CounterOptions{Ttl: bound.Of(time.Second)}); return err }},
    } {
        t.Run(door.name, func(t *testing.T) {
            doorErr := door.call()
            if nil == doorErr || false == strings.Contains(doorErr.Error(), "redis client creation failed") {
                t.Fatalf("expected the dial's refusal, got %v", doorErr)
            }
        })
    }
}

func TestBackend_ALazyConnectionDialsAtTheFirstDoorAndServesTheNext(t *testing.T) {
    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    backend, backendErr := NewBackend(lazyConnection(t, address), BackendConfig{Prefix: "melody:test:" + t.Name() + ":"})
    if nil != backendErr {
        t.Fatalf("backend: %v", backendErr)
    }

    defer backend.Clear(testRuntime())

    if setErr := backend.Set(testRuntime(), "key", []byte("value"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("expected the first door to dial and write, got %v", setErr)
    }

    payload, found, getErr := backend.Get(testRuntime(), "key")
    if nil != getErr || false == found || "value" != string(payload) {
        t.Fatalf("expected the value back, got %q, %v, %v", payload, found, getErr)
    }
}

/* silentListener accepts and never answers, so a client's handshake over it waits for as long as it is allowed */
func silentListener(t *testing.T) string {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }

    accepted := make(chan net.Conn, 16)

    t.Cleanup(func() {
        _ = listener.Close()

        close(accepted)
        for conn := range accepted {
            _ = conn.Close()
        }
    })

    go func() {
        for {
            conn, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }

            select {
            case accepted <- conn:
            default:
                _ = conn.Close()
            }
        }
    }()

    return listener.Addr().String()
}

func TestBackend_ALazyDialSlowerThanTheCallTimeoutIsAnsweredAsTheCallTimeout(t *testing.T) {
    connection, openErr := melodyrueidis.NewProvider("melody", melodyrueidis.ProviderConfig{
        Client: melodyrueidis.ClientConfig{LazyDial: true, ConnectionWriteTimeout: bound.Of(2 * time.Second)},
        Retry:  melodyrueidis.RetryConfig{MaxAttempts: bound.Of(1)},
    }).Open(testRuntime(), melodyrueidis.ConnectionParameters{Address: silentListener(t)})
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    t.Cleanup(func() {
        closeContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
        defer cancel()

        _ = connection.CloseWithContext(closeContext)
    })

    backend, backendErr := NewBackend(connection, BackendConfig{CallTimeout: bound.Of(50 * time.Millisecond)})
    if nil != backendErr {
        t.Fatalf("backend: %v", backendErr)
    }

    started := time.Now()
    _, _, getErr := backend.Get(testRuntime(), "key")
    elapsed := time.Since(started)

    if false == errors.Is(getErr, ErrCallTimeout) {
        t.Fatalf("expected the dial's wait named as the call timeout, got %v", getErr)
    }

    if time.Second < elapsed {
        t.Fatalf("expected the door answered within its call timeout, it took %s", elapsed)
    }
}

func TestBackend_ADoorWithNoRoundTripOrARefusedKeyAsksTheLazyConnectionForNothing(t *testing.T) {
    backend, backendErr := NewBackend(lazyConnection(t, "127.0.0.1:1"), BackendConfig{})
    if nil != backendErr {
        t.Fatalf("backend: %v", backendErr)
    }

    if values, manyErr := backend.Many(testRuntime(), nil); nil != manyErr || 0 != len(values) {
        t.Fatalf("expected no keys answered without a dial, got %v, %v", values, manyErr)
    }

    if deleteErr := backend.DeleteMultiple(testRuntime(), nil); nil != deleteErr {
        t.Fatalf("expected no keys deleted without a dial, got %v", deleteErr)
    }

    if setErr := backend.SetMultiple(testRuntime(), nil, bound.Of(time.Second), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("expected no items written without a dial, got %v", setErr)
    }

    setErr := backend.SetMultiple(testRuntime(), map[string][]byte{"": []byte("x")}, bound.Of(time.Second), cachecontract.SetOptions{})
    if nil == setErr || true == strings.Contains(setErr.Error(), "redis client creation failed") {
        t.Fatalf("expected the key refused before any dial, got %v", setErr)
    }
}
