package rueidis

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

    melodyhttp "github.com/precision-soft/melody/v3/http"
    securitycontract "github.com/precision-soft/melody/v3/security/contract"
    "github.com/redis/rueidis"
)

/* outcomeOf answers the panic of a door that has no error to answer */
func outcomeOf(call func()) (outcome error) {
    defer func() {
        if recovered := recover(); nil != recovered {
            recoveredErr, isError := recovered.(error)
            if false == isError {
                recoveredErr = fmt.Errorf("panic: %v", recovered)
            }

            outcome = recoveredErr
        }
    }()

    call()

    return nil
}

func TestServices_AWriteIsNotFailedByTheCancelledDialOfAnother(t *testing.T) {
    run := fmt.Sprintf("melody:test:%s:%d:", t.Name(), time.Now().UnixNano())
    plain, _ := refusedDialsClient(t)

    storeOver := func(client rueidis.Client) *RedisTokenStore {
        return NewTokenStore(client, WithTokenStorePrefix(run+"token"))
    }

    for name, write := range map[string]func(client rueidis.Client, key string) error{
        "lock acquire": func(client rueidis.Client, key string) error {
            acquired, acquireErr := NewLocker(client).CreateLock(run+"acquire"+key, time.Minute).Acquire(newLockRuntime())
            if nil == acquireErr && false == acquired {
                return errors.New("the lock was not acquired")
            }

            return acquireErr
        },
        "lock refresh and release": func(client rueidis.Client, key string) error {
            lock := NewLocker(plain).CreateLock(run+"release"+key, time.Minute)
            if acquired, acquireErr := lock.Acquire(newLockRuntime()); nil != acquireErr || false == acquired {
                return fmt.Errorf("acquire: %v %w", acquired, acquireErr)
            }

            lock.(*redisLock).client = client
            if refreshErr := lock.Refresh(newLockRuntime(), time.Minute); nil != refreshErr {
                return refreshErr
            }

            return lock.Release(newLockRuntime())
        },
        "rate limiter": func(client rueidis.Client, key string) error {
            _, allowErr := NewRateLimiter(client, 100, time.Minute, WithRateLimiterKeyPrefix(run+"limit")).AllowWithRuntime(rateLimiterTestRuntime(), key)

            return allowErr
        },
        "nonce guard": func(client rueidis.Client, key string) error {
            seen, rememberErr := NewNonceGuardWithPrefix(client, run+"nonce").Remember(newLockRuntime(), key, time.Minute)
            if nil == rememberErr && true == seen {
                return errors.New("a fresh nonce was reported seen")
            }

            return rememberErr
        },
        "token put": func(client rueidis.Client, key string) error {
            return outcomeOf(func() {
                storeOver(client).PutWithTtl("put"+key, securitycontract.Claims{UserIdentifier: "user" + key}, time.Minute)
            })
        },
        "token lookup": func(client rueidis.Client, key string) error {
            storeOver(plain).PutWithTtl("lookup"+key, securitycontract.Claims{UserIdentifier: "user" + key}, time.Minute)
            _, exists, lookupErr := storeOver(client).Lookup(newTokenStoreRuntime(), "lookup"+key)
            if nil == lookupErr && false == exists {
                return errors.New("the token was not found")
            }

            return lookupErr
        },
        "token delete": func(client rueidis.Client, key string) error {
            return outcomeOf(func() { storeOver(client).Delete("delete" + key) })
        },
        "token revoke": func(client rueidis.Client, key string) error {
            return outcomeOf(func() { storeOver(client).RevokeBefore("revoked"+key, "", time.Now()) })
        },
    } {
        t.Run(name, func(t *testing.T) {
            writesOverRefusedDials(t, func(client rueidis.Client, index int) error {
                return write(client, fmt.Sprintf("%d", index))
            })
        })
    }
}

/* canceledOnceClient answers its first command as a dial another, cancelled caller was running: a publish goes over the connection the client opens at its creation, which only a reconnect dials again */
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

func TestServerSentEventBackplane_APublishIsNotFailedByTheCancelledDialOfAnother(t *testing.T) {
    plain, _ := refusedDialsClient(t)
    client := &canceledOnceClient{Client: plain}

    backplane := NewServerSentEventBackplane(
        client,
        melodyhttp.NewServerSentEventHub(),
        WithServerSentEventBackplaneChannel(fmt.Sprintf("melody:test:%s:%d", t.Name(), time.Now().UnixNano())),
    )
    defer func() { _ = backplane.Close() }()

    if publishErr := backplane.Publish("topic", melodyhttp.ServerSentEvent{Data: "event"}); nil != publishErr {
        t.Fatalf("live publish failed: %v: %v", publishErr, errors.Unwrap(publishErr))
    }

    if 2 != client.calls {
        t.Fatalf("expected the publish to be run twice, got %d", client.calls)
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
