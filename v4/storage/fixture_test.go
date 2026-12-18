package storage

import (
    "context"
    "io"
    "sync"
    "syscall"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func recoveredPanicContext(callback func()) (context exceptioncontract.Context) {
    defer func() {
        if exceptionErr, isExceptionError := recover().(*exception.Error); true == isExceptionError && nil != exceptionErr {
            context = exceptionErr.Context()
        }
    }()

    callback()

    return nil
}

/* the umask is process-wide: no storage test runs in parallel, so a test asserting a created mode sets it to zero and restores it */
func withZeroUmask(t *testing.T) {
    t.Helper()

    previousUmask := syscall.Umask(0)
    t.Cleanup(func() { syscall.Umask(previousUmask) })
}

type recordedLogEntry struct {
    level   string
    message string
    context loggingcontract.Context
}

type recordingLogger struct {
    mutex   sync.Mutex
    records []recordedLogEntry
}

func (instance *recordingLogger) record(level string, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, recordedLogEntry{level: level, message: message, context: context})
}

func (instance *recordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.record(string(level), message, context)
}

func (instance *recordingLogger) Debug(message string, context loggingcontract.Context) {
    instance.record("debug", message, context)
}

func (instance *recordingLogger) Info(message string, context loggingcontract.Context) {
    instance.record("info", message, context)
}

func (instance *recordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.record("warning", message, context)
}

func (instance *recordingLogger) Error(message string, context loggingcontract.Context) {
    instance.record("error", message, context)
}

func (instance *recordingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.record("emergency", message, context)
}

func (instance *recordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *recordingLogger) entries() []recordedLogEntry {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]recordedLogEntry(nil), instance.records...)
}

func runtimeWithRecordingLogger() (containercontract.Runtime, *recordingLogger) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    logger := &recordingLogger{}
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRun(context.Background(), scope), logger
}

type boundRecordingStorage struct {
    callList []boundStorageRecordedCall
    body     io.ReadCloser
}

func (instance *boundRecordingStorage) record(door string, runtimeInstance containercontract.Runtime, arguments ...any) {
    instance.callList = append(instance.callList, boundStorageRecordedCall{door: door, runtimeInstance: runtimeInstance, arguments: arguments})
}

func (instance *boundRecordingStorage) Put(runtimeInstance containercontract.Runtime, key string, reader io.Reader, size int64, options storagecontract.PutOptions) error {
    instance.record("Put", runtimeInstance, key, reader, size, options)

    return boundStorageRecordedErr
}

func (instance *boundRecordingStorage) Get(runtimeInstance containercontract.Runtime, key string, options storagecontract.GetOptions) (storagecontract.Object, error) {
    instance.record("Get", runtimeInstance, key, options)

    return storagecontract.Object{Body: instance.body, Info: boundStorageObjectInfo("got")}, boundStorageRecordedErr
}

func (instance *boundRecordingStorage) Stat(runtimeInstance containercontract.Runtime, key string, _ storagecontract.StatOptions) (storagecontract.ObjectInfo, error) {
    instance.record("Stat", runtimeInstance, key)

    return boundStorageObjectInfo("stated"), boundStorageRecordedErr
}

func (instance *boundRecordingStorage) Delete(runtimeInstance containercontract.Runtime, key string, _ storagecontract.DeleteOptions) error {
    instance.record("Delete", runtimeInstance, key)

    return boundStorageRecordedErr
}

func (instance *boundRecordingStorage) PresignedUrl(runtimeInstance containercontract.Runtime, key string, options storagecontract.PresignOptions) (string, error) {
    instance.record("PresignedUrl", runtimeInstance, key, options)

    return "https://signed.example/" + key, boundStorageRecordedErr
}

func testRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}
