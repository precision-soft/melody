package rueidis

import (
    "context"
    "crypto/tls"
    "errors"
    "net"
    "os"
    "sync"
    "testing"

    "github.com/redis/rueidis"
)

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

/* canceledOnceClient answers its first command as a dial another, cancelled caller was running: a command with no key goes over the connection the client opens at its creation, which only a reconnect dials again */
type canceledOnceClient struct {
    rueidis.Client
    calls int
}

func (instance *canceledOnceClient) Do(ctx context.Context, command rueidis.Completed) rueidis.RedisResult {
    instance.calls++
    if 1 == instance.calls {
        canceled, cancel := context.WithCancel(ctx)
        cancel()

        return instance.Client.Do(canceled, command)
    }

    return instance.Client.Do(ctx, command)
}
