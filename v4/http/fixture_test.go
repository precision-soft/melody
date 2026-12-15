package http

import (
    "bufio"
    "context"
    "errors"
    "io"
    "net"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bag"
    bagcontract "github.com/precision-soft/melody/v4/bag/contract"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    "github.com/precision-soft/melody/v4/session/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/precision-soft/melody/v4/validation"
)

func newTestRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope)
}

func newDebugTestRuntime() containercontract.Runtime {
    serviceContainer := newHttpTestContainer()
    scope := serviceContainer.NewScope()

    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope)
}

type writeHeaderCountingResponseWriter struct {
    nethttp.ResponseWriter
    writeHeaderCount int
}

func (instance *writeHeaderCountingResponseWriter) WriteHeader(statusCode int) {
    instance.writeHeaderCount = instance.writeHeaderCount + 1
    instance.ResponseWriter.WriteHeader(statusCode)
}

func (instance *writeHeaderCountingResponseWriter) Flush() {
    flusher, isFlusher := instance.ResponseWriter.(nethttp.Flusher)
    if true == isFlusher {
        flusher.Flush()
    }
}

type hijackableResponseWriter struct {
    nethttp.ResponseWriter
    hijacked bool
}

func (instance *hijackableResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    instance.hijacked = true

    serverConnection, clientConnection := net.Pipe()
    _ = clientConnection.Close()

    return serverConnection, bufio.NewReadWriter(bufio.NewReader(serverConnection), bufio.NewWriter(serverConnection)), nil
}

type failingHijackResponseWriter struct {
    nethttp.ResponseWriter
    writeHeaderCount int
}

func (instance *failingHijackResponseWriter) WriteHeader(statusCode int) {
    instance.writeHeaderCount = instance.writeHeaderCount + 1
    instance.ResponseWriter.WriteHeader(statusCode)
}

func (instance *failingHijackResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    return nil, nil, nethttp.ErrHijacked
}

type nonFlushingResponseWriter struct {
    header     nethttp.Header
    statusCode int
}

func (instance *nonFlushingResponseWriter) Header() nethttp.Header {
    if nil == instance.header {
        instance.header = make(nethttp.Header)
    }

    return instance.header
}

func (instance *nonFlushingResponseWriter) Write(data []byte) (int, error) {
    return len(data), nil
}

func (instance *nonFlushingResponseWriter) WriteHeader(statusCode int) {
    instance.statusCode = statusCode
}

type closeRecordingReadCloser struct {
    closeCount int
}

func (instance *closeRecordingReadCloser) Read(buffer []byte) (int, error) {
    return 0, io.EOF
}

func (instance *closeRecordingReadCloser) Close() error {
    instance.closeCount = instance.closeCount + 1

    return nil
}

type closeRecordingScope struct {
    containercontract.Scope
    failOverride bool
    closed       bool
    onClose func()
}

func (instance *closeRecordingScope) OverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    if true == instance.failOverride {
        return exception.NewError("forced override failure", nil, nil)
    }

    return instance.Scope.OverrideProtectedInstance(serviceName, value, options)
}

func (instance *closeRecordingScope) CloseWithContext(closeContext context.Context) error {
    instance.closed = true

    if nil != instance.onClose {
        instance.onClose()
    }

    return instance.Scope.CloseWithContext(closeContext)
}

type scopeRecordingContainer struct {
    containercontract.Container
    failOverride bool
    onClose      func()
    scope        *closeRecordingScope
}

func (instance *scopeRecordingContainer) NewScope() containercontract.Scope {
    instance.scope = &closeRecordingScope{
        Scope:        instance.Container.NewScope(),
        failOverride: instance.failOverride,
        onClose:      instance.onClose,
    }

    return instance.scope
}

type writeFailingResponseWriter struct {
    header     nethttp.Header
    statusCode int
}

func (instance *writeFailingResponseWriter) Header() nethttp.Header {
    if nil == instance.header {
        instance.header = make(nethttp.Header)
    }

    return instance.header
}

func (instance *writeFailingResponseWriter) Write(data []byte) (int, error) {
    return 0, exception.NewError("forced write failure", nil, nil)
}

func (instance *writeFailingResponseWriter) WriteHeader(statusCode int) {
    instance.statusCode = statusCode
}

type countingSessionStorage struct {
    sessioncontract.Storage
    saveCount int
}

func (instance *countingSessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options contract.SaveOptions) error {
    instance.saveCount = instance.saveCount + 1

    return instance.Storage.Save(runtimeInstance, sessionId, data, ttl, options)
}

type exceptionListenerCaptureLogger struct {
    errorCalls         int
    warningCalls       int
    lastMessage        string
    lastContext        map[string]any
    lastErrorContext   map[string]any
    lastWarningContext map[string]any
}

func (instance *exceptionListenerCaptureLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    if loggingcontract.LevelError == level {
        instance.errorCalls++
        instance.lastErrorContext = context
    }
    if loggingcontract.LevelWarning == level {
        instance.warningCalls++
        instance.lastWarningContext = context
    }
    instance.lastMessage = message
    instance.lastContext = context
}

func (instance *exceptionListenerCaptureLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *exceptionListenerCaptureLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *exceptionListenerCaptureLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *exceptionListenerCaptureLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *exceptionListenerCaptureLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *exceptionListenerCaptureLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *exceptionListenerCaptureLogger) CauseChainDepth() int {
    return 8
}

var _ loggingcontract.Logger = (*exceptionListenerCaptureLogger)(nil)

func newExceptionListenerTestRuntimeWithLogger(logger loggingcontract.Logger) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope)
}

type errorContextRecordingLogger struct {
    mutex         sync.Mutex
    errorMessages []string
    errorContexts []loggingcontract.Context
}

func (instance *errorContextRecordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *errorContextRecordingLogger) Debug(message string, context loggingcontract.Context) {}

func (instance *errorContextRecordingLogger) Info(message string, context loggingcontract.Context) {}

func (instance *errorContextRecordingLogger) Warning(message string, context loggingcontract.Context) {
}

func (instance *errorContextRecordingLogger) Error(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.errorMessages = append(instance.errorMessages, message)
    instance.errorContexts = append(instance.errorContexts, context)
}

func (instance *errorContextRecordingLogger) Emergency(message string, context loggingcontract.Context) {
}

func (instance *errorContextRecordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *errorContextRecordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *errorContextRecordingLogger) errorContextFor(message string) (loggingcontract.Context, bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for index, loggedMessage := range instance.errorMessages {
        if message == loggedMessage {
            return instance.errorContexts[index], true
        }
    }

    return nil, false
}

var _ loggingcontract.Logger = (*errorContextRecordingLogger)(nil)

func newHttpTestContainer() containercontract.Container {
    return newHttpTestContainerWithSessionStorage(session.NewInMemoryStorage(session.InMemoryStorageConfig{}))
}

func newHttpTestContainerInEnvironment(environment string) containercontract.Container {
    return newHttpTestContainerWithSessionStorageAndEnvironmentValues(
        session.NewInMemoryStorage(session.InMemoryStorageConfig{}),
        map[string]string{config.EnvironmentNameKey: environment},
    )
}

func newHttpTestContainerWithSessionStorage(storage sessioncontract.Storage) containercontract.Container {
    return newHttpTestContainerWithSessionStorageAndEnvironmentValues(storage, nil)
}

func newHttpTestContainerWithSessionManager(
    sessionManager sessioncontract.Manager,
) containercontract.Container {
    return newHttpTestContainerWithSessionManagerAndEnvironmentValues(sessionManager, nil)
}

func newHttpTestContainerWithSessionStorageAndEnvironmentValues(
    storage sessioncontract.Storage,
    environmentValues map[string]string,
) containercontract.Container {
    return newHttpTestContainerWithSessionManagerAndEnvironmentValues(
        session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)}),
        environmentValues,
    )
}

const httpTestFrameworkSecret = "http-test-framework-secret-0123456789"

func newHttpTestContainerWithSessionManagerAndEnvironmentValues(
    sessionManager sessioncontract.Manager,
    environmentValues map[string]string,
) containercontract.Container {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logging.NewNopLogger(), nil
        },
        container.RegisterOptions{},
    )

    serviceContainer.MustRegister(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            values := map[string]string{
                config.EnvironmentNameKey: config.EnvironmentDevelopment,
                config.SecretKey:          httpTestFrameworkSecret,
            }
            for key, value := range environmentValues {
                values[key] = value
            }

            environment, err := config.NewEnvironment(
                context.Background(),
                &testEnvironmentSource{
                    values: values,
                },
            )
            if nil != err {
                return nil, err
            }

            return config.NewConfiguration(environment, "/tmp/melody", config.ConfigurationConfig{})
        },
        container.RegisterOptions{},
    )

    serviceContainer.MustRegister(
        session.ServiceSessionManager,
        func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
            return sessionManager, nil
        },
        container.RegisterOptions{},
    )

    serviceContainer.MustRegister(
        event.ServiceEventDispatcher,
        func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
            return event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()}), nil
        },
        container.RegisterOptions{},
    )

    return serviceContainer
}

func routeRegistryTestHandler() httpcontract.Handler {
    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return TextResponse(200, "ok"), nil
    }
}

type capturedRecord struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

type recordsCaptureLogger struct {
    mutex   sync.Mutex
    records []capturedRecord
}

func (instance *recordsCaptureLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, capturedRecord{level: level, message: message, context: context})
}

func (instance *recordsCaptureLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *recordsCaptureLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *recordsCaptureLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *recordsCaptureLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *recordsCaptureLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *recordsCaptureLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordsCaptureLogger) CauseChainDepth() int {
    return 8
}

func (instance *recordsCaptureLogger) failureRecords() []capturedRecord {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    selected := make([]capturedRecord, 0, len(instance.records))
    for _, record := range instance.records {
        if loggingcontract.LevelWarning == record.level || loggingcontract.LevelError == record.level || loggingcontract.LevelEmergency == record.level {
            selected = append(selected, record)
        }
    }

    return selected
}

var _ loggingcontract.Logger = (*recordsCaptureLogger)(nil)

func requireRefusalNamingField(t *testing.T, refusalErr error, expectedMessage string, field string) {
    t.Helper()

    var refusal *exception.Error
    if false == errors.As(refusalErr, &refusal) {
        t.Fatalf("expected the refusal %q, got %v", expectedMessage, refusalErr)
    }

    if expectedMessage != refusal.Message() {
        t.Fatalf("expected the message %q, got %q", expectedMessage, refusal.Message())
    }

    if field != refusal.Context()["field"] {
        t.Fatalf("expected the refusal to name %q, got %v", field, refusal.Context()["field"])
    }
}

func assertPanicsNamingField(t *testing.T, callback func(), expectedMessage string, field string) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic with the refusal %q", expectedMessage)
        }

        requireRefusalNamingField(t, recoveredErr, expectedMessage, field)
    }()

    callback()
}

func requireRefusalNamingDoor(t *testing.T, refusalErr error, expectedMessage string, door string) {
    t.Helper()

    var refusal *exception.Error
    if false == errors.As(refusalErr, &refusal) {
        t.Fatalf("expected the refusal %q, got %v", expectedMessage, refusalErr)
    }

    if expectedMessage != refusal.Message() {
        t.Fatalf("expected the message %q, got %q", expectedMessage, refusal.Message())
    }

    if door != refusal.Context()["door"] {
        t.Fatalf("expected the refusal to name the door %q, got %v", door, refusal.Context()["door"])
    }
}

func assertPanicsNamingDoor(t *testing.T, callback func(), expectedMessage string, door string) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic with the refusal %q", expectedMessage)
        }

        requireRefusalNamingDoor(t, recoveredErr, expectedMessage, door)
    }()

    callback()
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

type cyclicBodyReader struct{}

func (instance *cyclicBodyReader) Read(buffer []byte) (int, error) {
    return 0, newCyclicChainError()
}

func mustSession(sessionInstance sessioncontract.Session, sessionErr error) sessioncontract.Session {
    if nil != sessionErr {
        panic(sessionErr)
    }

    return sessionInstance
}

type contextBlockingSessionStorage struct {
    inner       *session.InMemoryStorage
    blockLoad   atomic.Bool
    blockSave   atomic.Bool
    blockDelete atomic.Bool
    entered     chan string
    saves       atomic.Int32
    deletes     atomic.Int32
}

func newContextBlockingSessionStorage() *contextBlockingSessionStorage {
    return &contextBlockingSessionStorage{
        inner:   session.NewInMemoryStorage(session.InMemoryStorageConfig{}),
        entered: make(chan string, 16),
    }
}

func (instance *contextBlockingSessionStorage) block(ctx context.Context, door string) error {
    instance.entered <- door
    <-ctx.Done()

    return ctx.Err()
}

func (instance *contextBlockingSessionStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options contract.LoadOptions) (contract.LoadResult, error) {
    ctx := runtimeInstance.Context()
    if true == instance.blockLoad.Load() {
        return contract.LoadResult{}, instance.block(ctx, "Load")
    }

    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *contextBlockingSessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options contract.SaveOptions) error {
    ctx := runtimeInstance.Context()
    instance.saves.Add(1)

    if true == instance.blockSave.Load() {
        return instance.block(ctx, "Save")
    }

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *contextBlockingSessionStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    ctx := runtimeInstance.Context()
    instance.deletes.Add(1)

    if true == instance.blockDelete.Load() {
        return instance.block(ctx, "Delete")
    }

    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *contextBlockingSessionStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(closeContext)
}

var _ sessioncontract.Storage = (*contextBlockingSessionStorage)(nil)

func awaitStorageDoor(t *testing.T, entered <-chan string, door string) {
    t.Helper()

    select {
    case reached := <-entered:
        if door != reached {
            t.Fatalf("expected the storage entered at %s, got %s", door, reached)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("timed out waiting for the storage's %s", door)
    }
}

func awaitClosed(t *testing.T, done <-chan struct{}, what string) {
    t.Helper()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatalf("timed out waiting for %s", what)
    }
}

func seedStoredSession(t *testing.T, manager sessioncontract.Manager) (string, sessioncontract.Session) {
    t.Helper()

    seeded, newErr := manager.NewSession(sessionRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    seeded.Set("userId", "u-1")
    if saveErr := manager.SaveSession(sessionRuntime(), seeded); nil != saveErr {
        t.Fatalf("unexpected seed error: %v", saveErr)
    }

    copyLoaded, loadErr := manager.Session(sessionRuntime(), seeded.Id())
    if nil != loadErr || nil == copyLoaded {
        t.Fatalf("expected the seeded session to load, got %v", loadErr)
    }

    return seeded.Id(), copyLoaded
}

func sessionRuntime() containercontract.Runtime {
    return sessionRuntimeUnder(context.Background())
}

func sessionRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

func formTestRequestConfig() RequestConfig {
    return RequestConfig{MaxBodyBytes: bound.Of(config.DefaultHttpMaxRequestBodyBytes)}
}

type countingBody struct {
    reader io.Reader
    reads  atomic.Int64
}

func newCountingBody(content string) *countingBody {
    return &countingBody{reader: strings.NewReader(content)}
}

func (instance *countingBody) Read(buffer []byte) (int, error) {
    instance.reads.Add(1)

    return instance.reader.Read(buffer)
}

func (instance *countingBody) Close() error {
    return nil
}

func newFormRoutedKernel(t *testing.T, applicationMaxBodyBytes int, options RouteOptions, environment string) (nethttp.Handler, *recordsCaptureLogger) {
    t.Helper()

    formHandler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        postBag, formErr := request.Post()
        if nil != formErr {
            return nil, formErr
        }

        value, _, _ := bag.StringAt(postBag, "value", 0)

        return TextResponse(nethttp.StatusOK, strconv.Itoa(len(value))), nil
    }

    router := NewRouter()
    options.Methods = []string{nethttp.MethodPost}
    router.Handle("/form", formHandler, options)
    router.Handle("/other", formHandler, RouteOptions{Methods: []string{nethttp.MethodPost}})

    capture := &recordsCaptureLogger{}
    serviceContainer := newHttpTestContainerWithSessionStorageAndEnvironmentValues(
        session.NewInMemoryStorage(session.InMemoryStorageConfig{}),
        map[string]string{
            config.HttpMaxRequestBodyBytesKey: strconv.Itoa(applicationMaxBodyBytes),
            config.EnvironmentNameKey:         environment,
        },
    )
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, capture, container.OverrideOptions{})

    return NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer), capture
}

func serveUrlEncodedForm(handler nethttp.Handler, path string, valueBytes int) *httptest.ResponseRecorder {
    request := httptest.NewRequest(nethttp.MethodPost, path, strings.NewReader("value="+strings.Repeat("a", valueBytes)))
    request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    return recorder
}

func subscribeTestTopic(t *testing.T, hub *ServerSentEventHub, topic string) *ServerSentEventSubscriber {
    t.Helper()

    subscriber, subscribeErr := hub.Subscribe(topic, SubscribeOptions{})
    if nil != subscribeErr {
        t.Fatalf("unexpected subscribe error: %v", subscribeErr)
    }

    return subscriber
}

/* the emergency logger binds os.Stderr when it is created, so it is recreated over the pipe and closed again after */
func captureEmergencyLogger(t *testing.T, action func()) string {
    t.Helper()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    savedStandardError := os.Stderr
    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = writeEnd
    _ = logging.EmergencyLogger()
    os.Stderr = savedStandardError

    action()

    logging.CloseEmergencyLogger(context.Background())
    _ = writeEnd.Close()

    written, readErr := io.ReadAll(readEnd)
    _ = readEnd.Close()
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    return string(written)
}

func (instance *contextBlockingSessionStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *contextBlockingSessionStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *contextBlockingSessionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

type afterFailureRecordingLogger struct {
    errorContextRecordingLogger

    warningMutex    sync.Mutex
    warningMessages []string
    warningContexts []loggingcontract.Context
    infoMessages    []string
}

func (instance *afterFailureRecordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.warningMutex.Lock()
    defer instance.warningMutex.Unlock()

    instance.warningMessages = append(instance.warningMessages, message)
    instance.warningContexts = append(instance.warningContexts, context)
}

func (instance *afterFailureRecordingLogger) Info(message string, context loggingcontract.Context) {
    instance.warningMutex.Lock()
    defer instance.warningMutex.Unlock()

    instance.infoMessages = append(instance.infoMessages, message)
}

func (instance *afterFailureRecordingLogger) warnings() ([]string, []loggingcontract.Context) {
    instance.warningMutex.Lock()
    defer instance.warningMutex.Unlock()

    return append([]string(nil), instance.warningMessages...), append([]loggingcontract.Context(nil), instance.warningContexts...)
}

func assertPanicWithExceptionMessage(t *testing.T, callback func(), expectedMessage string) {
    t.Helper()

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected panic")
        }

        panicErr, ok := recoveredValue.(*exception.Error)
        if false == ok {
            t.Fatalf("expected panic to be *exception.Error, got %T", recoveredValue)
        }

        if panicErr.Message() != expectedMessage {
            t.Fatalf("expected panic message %q, got %q", expectedMessage, panicErr.Message())
        }
    }()

    callback()
}

/* the wait gives up after two seconds, so a mutant that drops the bound fails instead of hanging the run */
func awaitStorageContext(ctx context.Context) error {
    select {
    case <-ctx.Done():
        return ctx.Err()
    case <-time.After(2 * time.Second):
        return errors.New("the storage call outlived the test's budget")
    }
}

type closeTrackingReader struct {
    closed atomic.Bool
}

func (instance *closeTrackingReader) Read(buffer []byte) (int, error) {
    return 0, io.EOF
}

func (instance *closeTrackingReader) Close() error {
    instance.closed.Store(true)
    return nil
}

type countingSessionManager struct {
    sessioncontract.Manager
    sessionCalls    int64
    newSessionCalls int64
    sessionErr      error
    newSessionErr   error
    typedNil        bool
}

func (instance *countingSessionManager) Session(runtimeInstance containercontract.Runtime, sessionId string) (sessioncontract.Session, error) {
    atomic.AddInt64(&instance.sessionCalls, 1)

    if nil != instance.sessionErr {
        return nil, instance.sessionErr
    }

    if true == instance.typedNil {
        var typedNil *session.Session

        return typedNil, nil
    }

    return instance.Manager.Session(runtimeInstance, sessionId)
}

func (instance *countingSessionManager) NewSession(runtimeInstance containercontract.Runtime) (sessioncontract.Session, error) {
    atomic.AddInt64(&instance.newSessionCalls, 1)

    if nil != instance.newSessionErr {
        return nil, instance.newSessionErr
    }

    return instance.Manager.NewSession(runtimeInstance)
}

func csrfProtectionTestHandler(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
    return TextResponse(nethttp.StatusOK, "ok"), nil
}

type errorCountingLogger struct {
    errorCount   int64
    warningCount int64
}

func (instance *errorCountingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *errorCountingLogger) Debug(message string, context loggingcontract.Context) {}

func (instance *errorCountingLogger) Info(message string, context loggingcontract.Context) {}

func (instance *errorCountingLogger) Warning(message string, context loggingcontract.Context) {
    atomic.AddInt64(&instance.warningCount, 1)
}

func (instance *errorCountingLogger) Error(message string, context loggingcontract.Context) {
    atomic.AddInt64(&instance.errorCount, 1)
}

func (instance *errorCountingLogger) Emergency(message string, context loggingcontract.Context) {}

func (instance *errorCountingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *errorCountingLogger) CauseChainDepth() int {
    return 8
}

type failingCloser struct {
    io.Reader
}

func (instance *failingCloser) Close() error {
    return errors.New("close failed")
}

func firstResponderRequest() *KernelRequestEvent {
    return NewKernelRequestEvent(newTestRuntime(), testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/x", nil)))
}

type flushCountingResponseRecorder struct {
    *httptest.ResponseRecorder
    flushes int
}

func (instance *flushCountingResponseRecorder) Flush() {
    instance.flushes++
    instance.ResponseRecorder.Flush()
}

func handleJsonTestHandle(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
    return TextResponse(nethttp.StatusOK, body.Name), nil
}

type hangingSessionManager struct {
    stubSessionManager
}

func (instance *hangingSessionManager) SaveSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session) error {
    ctx := runtimeInstance.Context()
    instance.saveCalled++
    return awaitStorageContext(ctx)
}

func (instance *hangingSessionManager) DeleteSession(runtimeInstance containercontract.Runtime, sessionId string) error {
    ctx := runtimeInstance.Context()
    instance.deleteCalled++
    return awaitStorageContext(ctx)
}

type hijackedHeadersWriter struct {
    *httptest.ResponseRecorder
}

func (instance *hijackedHeadersWriter) HeadersWritten() bool {
    return true
}

type intermediateResponseWriterWrapper struct {
    nethttp.ResponseWriter
}

func (instance *intermediateResponseWriterWrapper) Unwrap() nethttp.ResponseWriter {
    return instance.ResponseWriter
}

func newBoundedSessionManager(storageTimeout bound.Duration) *boundedSessionManager {
    return &boundedSessionManager{
        Manager:        session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)}),
        storageTimeout: storageTimeout,
    }
}

func newCountingSessionManager() *countingSessionManager {
    return &countingSessionManager{
        Manager: session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)}),
    }
}

func newErrorRendererTextAndJsonRuntime() containercontract.Runtime {
    return newErrorRendererTestRuntime(
        logging.NewNopLogger(),
        map[string]serializercontract.Serializer{
            "application/json": serializer.NewJsonSerializer(),
            "text/plain":       serializer.NewPlainTextSerializer(serializer.PlainTextSerializerConfig{}),
        },
    )
}

func newHttpTestContainerWithValidator() containercontract.Container {
    serviceContainer := newHttpTestContainer()

    serviceContainer.MustRegister(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            return validation.NewValidator(validation.ValidatorConfig{}), nil
        },
        containercontract.RegisterOptions{},
    )

    return serviceContainer
}

func newJsonHandlerRuntime() containercontract.Runtime {
    serviceContainer := newHttpTestContainer()

    serviceContainer.MustRegister(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            return validation.NewValidator(validation.ValidatorConfig{}), nil
        },
        containercontract.RegisterOptions{},
    )

    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

func newJsonPostRequest(target string, body io.Reader) *nethttp.Request {
    httpRequest := httptest.NewRequest(nethttp.MethodPost, target, body)
    httpRequest.Header.Set("Content-Type", "application/json")

    return httpRequest
}

func newTouchCountingSessionManager(t *testing.T, touchErr error) (sessioncontract.Manager, *touchCountingSessionStorage) {
    t.Helper()

    storage := &touchCountingSessionStorage{Storage: session.NewInMemoryStorage(session.InMemoryStorageConfig{}), touchErr: touchErr}
    if saveErr := storage.Storage.Save(sessionRuntime(), sessionOutageTestCookieValue, map[string]any{"userId": "u-1"}, bound.Of(time.Minute), contract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected error seeding the session: %v", saveErr)
    }

    return session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(30 * time.Minute), SlidingExpiry: true, TouchInterval: bound.Of(time.Second)}), storage
}

type nilAttributesRequest struct {
    requestContext httpcontract.RequestContext
}

func (instance *nilAttributesRequest) HttpRequest() *nethttp.Request { return nil }

func (instance *nilAttributesRequest) Parameter(name string) (string, bool) { return "", false }

func (instance *nilAttributesRequest) Parameters() map[string]string { return nil }

func (instance *nilAttributesRequest) Query() bagcontract.ParameterBag { return nil }

func (instance *nilAttributesRequest) Post() (bagcontract.ParameterBag, error) { return nil, nil }

func (instance *nilAttributesRequest) MaxBodyBytes() int { return 0 }

func (instance *nilAttributesRequest) Attributes() bagcontract.ParameterBag { return nil }

func (instance *nilAttributesRequest) Header(name string) string { return "" }

func (instance *nilAttributesRequest) RouteName() string { return "" }

func (instance *nilAttributesRequest) RoutePattern() string { return "" }

func (instance *nilAttributesRequest) Runtime() containercontract.Runtime { return nil }

func (instance *nilAttributesRequest) RequestContext() httpcontract.RequestContext {
    return instance.requestContext
}

type nullBodyProbe struct {
    Name string `json:"name"`
}

func readResponseBody(t *testing.T, response httpcontract.Response) string {
    t.Helper()

    bodyReader := response.BodyReader()
    if nil == bodyReader {
        return ""
    }

    data, err := io.ReadAll(bodyReader)
    if nil != err {
        t.Fatalf("failed to read response body: %v", err)
    }

    return string(data)
}

func responseWithClosingBody(status int, text string) (httpcontract.Response, *closeRecordingBody) {
    body := &closeRecordingBody{Reader: strings.NewReader(text)}
    response := TextResponse(status, text)
    response.SetBodyReader(body)

    return response, body
}

func serveOverSessionManager(t *testing.T, sessionManager sessioncontract.Manager, path string, withCookie bool) sessionOutageServed {
    t.Helper()

    served := sessionOutageServed{}

    router := NewRouter()
    router.Handle(
        "/page",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            served.handlerCalls = served.handlerCalls + 1

            publishedSession, sessionReadErr := RequestSession(request)
            if nil != sessionReadErr {
                return nil, sessionReadErr
            }

            served.handlerSawSession = false == exception.IsNil(publishedSession)

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )
    router.Handle(
        "/quiet",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            served.handlerCalls = served.handlerCalls + 1

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    countingLogger := &errorCountingLogger{}

    serviceContainer := newHttpTestContainerWithSessionManager(sessionManager)
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, countingLogger, container.OverrideOptions{})

    event.EventDispatcherMustFromResolver(t.Context(), serviceContainer).AddListener(
        kernelcontract.EventKernelTerminate,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            served.terminateCalls = served.terminateCalls + 1

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    handler := NewKernel(router, KernelConfig{UnavailableRetryAfter: bound.Of(7 * time.Second)}).ServeHttp(serviceContainer)

    request := httptest.NewRequest(nethttp.MethodGet, path, nil)
    if true == withCookie {
        request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: sessionOutageTestCookieValue})
    }

    served.recorder = httptest.NewRecorder()

    handler.ServeHTTP(served.recorder, request)

    served.errorRecords = atomic.LoadInt64(&countingLogger.errorCount)

    return served
}

type stubSession struct {
    id         string
    isModified bool
    isCleared  bool
}

func (instance *stubSession) Id() string { return instance.id }

func (instance *stubSession) Get(key string) any { return nil }

func (instance *stubSession) String(key string) string { return "" }

func (instance *stubSession) Set(key string, value any) {}

func (instance *stubSession) Has(key string) bool { return false }

func (instance *stubSession) Delete(key string) {}

func (instance *stubSession) Clear() {}

func (instance *stubSession) All() map[string]any { return map[string]any{} }

func (instance *stubSession) IsModified() bool { return instance.isModified }

func (instance *stubSession) IsCleared() bool { return instance.isCleared }

func (instance *stubSession) Snapshot() (map[string]any, bool, bool) {
    return instance.All(), instance.isModified, instance.isCleared
}

type stubSessionManager struct {
    saveCalled         int
    deleteCalled       int
    saveErr            error
    deleteErr          error
    storageTimeout     bound.Duration
    saveContext        context.Context
    saveRuntime        containercontract.Runtime
    deleteContext      context.Context
    saveDeadline       time.Duration
    savePanic          any
    deletePanic        any
    timeoutAsked       int
}

func (instance *stubSessionManager) Session(runtimeInstance containercontract.Runtime, sessionId string) (contract.Session, error) {
    return nil, nil
}

func (instance *stubSessionManager) NewSession(runtimeInstance containercontract.Runtime) (contract.Session, error) {
    return nil, nil
}

func (instance *stubSessionManager) RegenerateSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session) (contract.Session, error) {
    return nil, nil
}

func (instance *stubSessionManager) SaveSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session) error {
    ctx := runtimeInstance.Context()
    instance.saveCalled++
    instance.saveContext = ctx
    instance.saveRuntime = runtimeInstance

    if deadline, hasDeadline := ctx.Deadline(); true == hasDeadline {
        instance.saveDeadline = time.Until(deadline)
    }

    if nil != instance.savePanic {
        panic(instance.savePanic)
    }

    return instance.saveErr
}

func (instance *stubSessionManager) DeleteSession(runtimeInstance containercontract.Runtime, sessionId string) error {
    ctx := runtimeInstance.Context()
    instance.deleteCalled++
    instance.deleteContext = ctx

    if nil != instance.deletePanic {
        panic(instance.deletePanic)
    }

    return instance.deleteErr
}

func (instance *stubSessionManager) StorageTimeout() bound.Duration {
    instance.timeoutAsked++

    return instance.storageTimeout
}

func (instance *stubSessionManager) CloseWithContext(closeContext context.Context) error { return nil }

func TestIsRequestFromTrustedProxy_MatchesIpAndCidr(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "10.1.2.3:4567"

    if false == isRequestFromTrustedProxy(netRequest, []string{"10.0.0.0/8"}) {
        t.Fatalf("expected cidr match")
    }

    if false == isRequestFromTrustedProxy(netRequest, []string{"10.1.2.3"}) {
        t.Fatalf("expected ip match")
    }

    if true == isRequestFromTrustedProxy(netRequest, []string{"192.168.0.0/16"}) {
        t.Fatalf("expected no match")
    }
}

func (instance *stubSessionManager) TouchSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session) (bool, error) {
    return false, nil
}

func (instance *stubSessionManager) SetSessionTtl(sessionInstance contract.Session, ttl bound.Duration) error {
    return nil
}

func (instance *stubSessionManager) SlidingExpiry() bool {
    return false
}

func (instance *stubSessionManager) AdmitSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session, account string) error {
    return nil
}

type testEnvironmentSource struct {
    values map[string]string
}

func (instance *testEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    copied := make(map[string]string, len(instance.values))
    for key, value := range instance.values {
        copied[key] = value
    }

    return copied, nil
}

type warningRecordingLogger struct {
    mutex           sync.Mutex
    warningMessages []string
    warningContexts []loggingcontract.Context
}

func (instance *warningRecordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *warningRecordingLogger) Debug(message string, context loggingcontract.Context) {}

func (instance *warningRecordingLogger) Info(message string, context loggingcontract.Context) {}

func (instance *warningRecordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.warningMessages = append(instance.warningMessages, message)
    instance.warningContexts = append(instance.warningContexts, context)
}

func (instance *warningRecordingLogger) Error(message string, context loggingcontract.Context) {}

func (instance *warningRecordingLogger) Emergency(message string, context loggingcontract.Context) {
}

func (instance *warningRecordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *warningRecordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *warningRecordingLogger) hasWarning(message string) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, loggedMessage := range instance.warningMessages {
        if message == loggedMessage {
            return true
        }
    }

    return false
}

func (instance *warningRecordingLogger) warningContextFor(message string) (loggingcontract.Context, bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for index, loggedMessage := range instance.warningMessages {
        if message == loggedMessage {
            return instance.warningContexts[index], true
        }
    }

    return nil, false
}
