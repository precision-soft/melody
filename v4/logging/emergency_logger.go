package logging

import (
    "context"
    "os"
    "sync"

    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

var (
    emergencyLoggerMutex    sync.Mutex
    emergencyLoggerInstance loggingcontract.Logger
)

func EmergencyLogger() loggingcontract.Logger {
    emergencyLoggerMutex.Lock()
    defer emergencyLoggerMutex.Unlock()

    if nil == emergencyLoggerInstance {
        emergencyLoggerInstance = NewJsonLogger(os.Stderr, JsonLoggerConfig{})
    }

    return emergencyLoggerInstance
}

/* CloseEmergencyLogger waits for a write still in flight at most as long as closeContext (a nil one waits unbounded); the logger is let go first, so EmergencyLogger is never queued behind the wait. */
func CloseEmergencyLogger(closeContext context.Context) error {
    emergencyLoggerMutex.Lock()
    closingLogger := emergencyLoggerInstance
    emergencyLoggerInstance = nil
    emergencyLoggerMutex.Unlock()

    if nil == closingLogger {
        return nil
    }

    if true == exception.IsNil(closeContext) {
        closeContext = context.Background()
    }

    if closer, isCloser := closingLogger.(interface {
        CloseWithContext(closeContext context.Context) error
    }); true == isCloser {
        return closer.CloseWithContext(closeContext)
    }

    return nil
}
