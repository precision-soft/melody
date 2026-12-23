package cache

import (
    "context"
    "crypto/tls"
    "errors"
    "fmt"
    "net"
    "os"
    "sync"
    "testing"
    "time"

    "github.com/redis/rueidis"
)

func TestBackend_AWriteIsNotFailedByTheCancelledDialOfAnother(t *testing.T) {
    prefix := fmt.Sprintf("melody:test:%s:%d:", t.Name(), time.Now().UnixNano())
    backendOver := func(client rueidis.Client) *Backend {
        backend, backendErr := NewBackend(client, context.Background(), prefix, 0, 0)
        if nil != backendErr {
            t.Fatalf("could not build the backend: %v", backendErr)
        }

        return backend
    }

    for name, write := range map[string]func(backend *Backend, key string) error{
        "set": func(backend *Backend, key string) error {
            return backend.SetCtx(context.Background(), key, []byte("value"), time.Minute)
        },
        "set multiple": func(backend *Backend, key string) error {
            return backend.SetMultipleCtx(context.Background(), map[string][]byte{key: []byte("value"), key + "b": []byte("value")}, time.Minute)
        },
        "delete": func(backend *Backend, key string) error {
            return backend.DeleteCtx(context.Background(), key)
        },
        "delete multiple": func(backend *Backend, key string) error {
            return backend.DeleteMultipleCtx(context.Background(), []string{key, key + "b"})
        },
        "increment": func(backend *Backend, key string) error {
            value, incrementErr := backend.IncrementCtx(context.Background(), "counter"+key, 1)
            if nil == incrementErr && 1 != value {
                return fmt.Errorf("incremented %d times", value)
            }

            return incrementErr
        },
        "decrement": func(backend *Backend, key string) error {
            value, decrementErr := backend.DecrementCtx(context.Background(), "down"+key, 1)
            if nil == decrementErr && -1 != value {
                return fmt.Errorf("decremented %d times", -value)
            }

            return decrementErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            plain, _ := refusedDialsClient(t)
            t.Cleanup(func() { _ = backendOver(plain).Clear() })

            writesOverRefusedDials(t, func(client rueidis.Client, index int) error {
                return write(backendOver(client), fmt.Sprintf("%d", index))
            })
        })
    }
}

/* refusedDials answers context.Canceled to every other dial once armed, as the client answers a caller that waited for a dial another, cancelled caller was running */
type refusedDials struct {
    mutex   sync.Mutex
    armed   bool
    refuse  bool
    refused int
}

func (instance *refusedDials) take() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if false == instance.armed {
        return false
    }

    instance.refuse = false == instance.refuse
    if true == instance.refuse {
        instance.refused++
    }

    return instance.refuse
}

func refusedDialsClient(t *testing.T) (rueidis.Client, *refusedDials) {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    dials := &refusedDials{}
    client, clientErr := rueidis.NewClient(rueidis.ClientOption{
        InitAddress:       []string{address},
        DisableCache:      true,
        PipelineMultiplex: 2,
        DialCtxFn: func(ctx context.Context, addr string, dialer *net.Dialer, _ *tls.Config) (net.Conn, error) {
            if true == dials.take() {
                return nil, context.Canceled
            }

            return dialer.DialContext(ctx, "tcp", addr)
        },
    })
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }

    t.Cleanup(client.Close)

    return client, dials
}

/* writesOverRefusedDials requires 64 writes, enough to dial the client's four pipeline connections, to succeed, and at least one dial to be refused */
func writesOverRefusedDials(t *testing.T, write func(client rueidis.Client, index int) error) {
    t.Helper()

    client, dials := refusedDialsClient(t)

    dials.mutex.Lock()
    dials.armed = true
    dials.mutex.Unlock()

    for index := 0; index < 64; index++ {
        if writeErr := write(client, index); nil != writeErr {
            t.Fatalf("live write %d failed: %v: %v", index, writeErr, errors.Unwrap(writeErr))
        }
    }

    dials.mutex.Lock()
    defer dials.mutex.Unlock()

    if 0 == dials.refused {
        t.Fatalf("no pipeline dial was refused")
    }
}
