package rueidis

import (
    "context"
    "errors"
    "testing"
    "time"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
    "github.com/redis/rueidis"
)

func TestStoreCouldNotAnswer_TellsAnOutageFromTheCallersOwnEndAndAClosedConnection(t *testing.T) {
    transportErr := errors.New("dial tcp: connection refused")

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    passedContext, cancelPassed := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancelPassed()

    closedConnection := newTestConnection(&closeCountingClient{})
    if closeErr := closedConnection.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    for _, testCase := range []struct {
        name       string
        ctx        context.Context
        connection *Connection
        cause      error
        outage     bool
    }{
        {"a transport failure", context.Background(), newTestConnection(&stubClient{}), transportErr, true},
        {"the caller's cancellation", cancelledContext, newTestConnection(&stubClient{}), transportErr, false},
        {"the caller's passed deadline", passedContext, newTestConnection(&stubClient{}), transportErr, false},
        {"this process's closed connection", context.Background(), closedConnection, transportErr, false},
    } {
        if answered := storeCouldNotAnswer(testCase.ctx, testCase.connection, testCase.cause); testCase.outage != answered {
            t.Fatalf("%s: expected outage %v, got %v", testCase.name, testCase.outage, answered)
        }
    }
}

func TestStoreCouldNotAnswer_AReplyTheStoreGaveIsNoOutage(t *testing.T) {
    client := rateLimiterTestClient(t)
    connection := newTestConnection(client)
    key := "melody:test:store_failure:" + t.Name()

    _ = client.Do(context.Background(), client.B().Del().Key(key).Build()).Error()
    t.Cleanup(func() { _ = client.Do(context.Background(), client.B().Del().Key(key).Build()).Error() })

    _, nilErr := client.Do(context.Background(), client.B().Get().Key(key).Build()).ToString()
    if nil == nilErr || true == storeCouldNotAnswer(context.Background(), connection, nilErr) {
        t.Fatalf("expected a nil reply to be no outage, got %v", nilErr)
    }

    if setErr := client.Do(context.Background(), client.B().Hset().Key(key).FieldValue().FieldValue("field", "value").Build()).Error(); nil != setErr {
        t.Fatalf("hset: %v", setErr)
    }

    wrongTypeErr := client.Do(context.Background(), client.B().Incr().Key(key).Build()).Error()
    if nil == wrongTypeErr || true == storeCouldNotAnswer(context.Background(), connection, wrongTypeErr) {
        t.Fatalf("expected a refusal the store answered to be no outage, got %v", wrongTypeErr)
    }
}

func TestStoreCouldNotAnswer_TheParseSentinelIsTheLibrarysAndACyclicChainReturns(t *testing.T) {
    if nil == storefailure.ParseError || false == rueidis.IsParseErr(storefailure.ParseError) {
        t.Fatalf("expected the library's parse sentinel, got %v", storefailure.ParseError)
    }

    first := &rateLimiterCyclicError{}
    first.next = &rateLimiterCyclicError{next: first}

    done := make(chan bool)
    go func() {
        done <- storeCouldNotAnswer(context.Background(), nil, first)
    }()

    select {
    case outage := <-done:
        if false == outage {
            t.Fatalf("expected an unknown chain read as an outage")
        }
    case <-time.After(5 * time.Second):
        t.Fatal("expected the classifier to return on an error chain that reaches itself")
    }
}
