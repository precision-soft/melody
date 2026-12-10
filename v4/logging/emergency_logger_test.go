package logging

import (
    "context"
    "errors"
    "os"
    "sync"
    "testing"
    "time"
)

func TestEmergencyLogger_ReturnsNonNil(t *testing.T) {
    defer CloseEmergencyLogger(context.Background())

    logger := EmergencyLogger()
    if nil == logger {
        t.Fatalf("expected logger")
    }
}

func TestEmergencyLogger_ReturnsSameSingletonBetweenCalls(t *testing.T) {
    defer CloseEmergencyLogger(context.Background())

    first := EmergencyLogger()
    second := EmergencyLogger()

    if first != second {
        t.Fatalf("expected singleton instance")
    }
}

func TestEmergencyLogger_CloseResetsSingletonAndRecreatesOnNextCall(t *testing.T) {
    first := EmergencyLogger()

    CloseEmergencyLogger(context.Background())

    second := EmergencyLogger()
    defer CloseEmergencyLogger(context.Background())

    if first == second {
        t.Fatalf("expected fresh instance after close")
    }
}

func TestEmergencyLogger_CloseWhenNotInitializedIsNoop(t *testing.T) {
    CloseEmergencyLogger(context.Background())
    CloseEmergencyLogger(context.Background())
}

func TestEmergencyLogger_ConcurrentAccessIsSafe(t *testing.T) {
    defer CloseEmergencyLogger(context.Background())

    var waitGroup sync.WaitGroup
    iterations := 50

    for workerIndex := 0; workerIndex < 4; workerIndex++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            for index := 0; index < iterations; index++ {
                _ = EmergencyLogger()
            }
        }()
    }

    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()
        for index := 0; index < iterations/5; index++ {
            CloseEmergencyLogger(context.Background())
        }
    }()

    waitGroup.Wait()
}

func TestEmergencyLogger_CloseWaitsForAStalledWriteOnlyAsLongAsItsContext(t *testing.T) {
    stalledLogger := &jsonLogger{writeSlot: make(chan struct{}, 1), output: os.Stderr}
    stalledLogger.writeSlot <- struct{}{}

    emergencyLoggerMutex.Lock()
    emergencyLoggerInstance = stalledLogger
    emergencyLoggerMutex.Unlock()
    defer CloseEmergencyLogger(context.Background())

    closeContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
    defer cancel()

    answered := make(chan error, 1)
    go func() {
        answered <- CloseEmergencyLogger(closeContext)
    }()

    select {
    case closeErr := <-answered:
        if false == errors.Is(closeErr, ErrJsonLoggerCloseWaitExpired) {
            t.Fatalf("expected the close wait refusal, got %v", closeErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the close to end with its context")
    }

    if stalledLogger == EmergencyLogger() {
        t.Fatalf("expected the closed emergency logger to be let go")
    }
}
