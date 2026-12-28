package rueidis

import (
    "bufio"
    "context"
    "crypto/tls"
    "io"
    "net"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    redisclient "github.com/redis/rueidis"

    "github.com/precision-soft/melody/v4/bound"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
)

/* a store of one key: the first script is the acquire, taken and never answered; the next is the give-back */
type giveBackStore struct {
    mutex sync.Mutex
    held  bool
    armed *atomic.Bool
}

func (instance *giveBackStore) serve(connection net.Conn) {
    defer connection.Close()
    reader := bufio.NewReader(connection)
    for {
        header, headerErr := reader.ReadString('\n')
        if nil != headerErr {
            return
        }
        count, _ := strconv.Atoi(strings.TrimSpace(header[1:]))
        words := make([]string, 0, count)
        for index := 0; index < count; index++ {
            lengthLine, _ := reader.ReadString('\n')
            length, _ := strconv.Atoi(strings.TrimSpace(lengthLine[1:]))
            word := make([]byte, length+2)
            if _, readErr := io.ReadFull(reader, word); nil != readErr {
                return
            }
            words = append(words, string(word[:length]))
        }
        switch strings.ToUpper(words[0]) {
        case "HELLO":
            _, _ = io.WriteString(connection, "%2\r\n$7\r\nversion\r\n$5\r\n7.2.0\r\n$5\r\nproto\r\n:3\r\n")
        case "EVALSHA", "EVAL":
            instance.mutex.Lock()
            if false == instance.held {
                instance.held = true
                instance.armed.Store(true)
                instance.mutex.Unlock()

                return
            }
            instance.held = false
            instance.mutex.Unlock()
            _, _ = io.WriteString(connection, ":1\r\n")
        case "PING":
            _, _ = io.WriteString(connection, "+PONG\r\n")
        default:
            _, _ = io.WriteString(connection, "+OK\r\n")
        }
    }
}

func TestLock_TheGiveBackOutlivesAnotherCallersCancelledDial(t *testing.T) {
    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatal(listenErr)
    }
    defer listener.Close()

    armed := &atomic.Bool{}
    failedDials := &atomic.Int64{}
    store := &giveBackStore{armed: armed}
    go func() {
        for {
            connection, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }
            go store.serve(connection)
        }
    }()

    client, clientErr := redisclient.NewClient(redisclient.ClientOption{
        InitAddress:       []string{listener.Addr().String()},
        DisableCache:      true,
        ForceSingleClient: true,
        DialCtxFn: func(ctx context.Context, address string, dialer *net.Dialer, _ *tls.Config) (net.Conn, error) {
            /* what every waiter of a shared dial is handed when the caller it was dialed under is cancelled */
            if true == armed.CompareAndSwap(true, false) {
                failedDials.Add(1)

                return nil, &net.OpError{Op: "dial", Net: "tcp", Err: context.Canceled}
            }

            return dialer.DialContext(ctx, "tcp", address)
        },
    })
    if nil != clientErr {
        t.Fatal(clientErr)
    }
    defer client.Close()

    lock := mustCreateLock(NewLocker(newTestConnection(client), LockerConfig{}).CreateLock("job", lockcontract.CreateLockOptions{Ttl: bound.Of(30 * time.Second)}))
    acquired, acquireErr := lock.Acquire(newLockRuntime())
    if true == acquired || nil == acquireErr {
        t.Fatalf("expected the ambiguous acquire to fail: %v %v", acquired, acquireErr)
    }

    deadline := time.Now().Add(3 * time.Second)
    for time.Now().Before(deadline) {
        store.mutex.Lock()
        held := store.held
        store.mutex.Unlock()
        if false == held {
            return
        }
        time.Sleep(20 * time.Millisecond)
    }

    t.Fatalf("the key is still held 3s after the failed acquire (acquire: %v; cancelled dials: %d); it stays until the 30s ttl", acquireErr, failedDials.Load())
}
