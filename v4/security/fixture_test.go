package security

import (
    "bytes"
    "context"
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/hmac"
    "crypto/rand"
    "crypto/rsa"
    "crypto/sha256"
    "encoding/base64"
    "encoding/json"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/cache"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpPkg "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

var strictLeeway = bound.Of(time.Duration(0))

func expectPanicNamingTheArgument(t *testing.T, argument string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a refusal naming the %s argument, got no error panic", argument)
        }

        if context := exception.LogContext(recoveredErr, exception.LogContextOptions{}); argument != context["argument"] {
            t.Fatalf("expected a refusal naming the %s argument, got %v: %v", argument, context, recoveredErr)
        }
    }()

    callback()
}

func expectPanicNamingField(t *testing.T, field string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a refusal naming %s, got no error panic", field)
        }

        expectErrorNamingField(t, recoveredErr, field)
    }()

    callback()
}

func expectPanicNamingArgument(t *testing.T, door string, argument string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected %s to refuse %s, got no error panic", door, argument)
        }

        context := exception.LogContext(recoveredErr, exception.LogContextOptions{})
        if door != context["door"] || argument != context["argument"] {
            t.Fatalf("expected %s to refuse %s, got %v: %v", door, argument, context, recoveredErr)
        }
    }()

    callback()
}

func expectErrorNamingField(t *testing.T, err error, field string) {
    t.Helper()

    if nil == err {
        t.Fatalf("expected a refusal naming %s, got none", field)
    }

    if field != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name %s, got %v: %v", field, exception.LogContext(err, exception.LogContextOptions{}), err)
    }
}

type recordedLogRecord struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

type recordingLogger struct {
    mutex   sync.Mutex
    records []recordedLogRecord
}

func (instance *recordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, recordedLogRecord{level: level, message: message, context: context})
}

func (instance *recordingLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *recordingLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *recordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *recordingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *recordingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *recordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *recordingLogger) recordsAtLevel(level loggingcontract.Level) []recordedLogRecord {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    matched := []recordedLogRecord{}
    for _, record := range instance.records {
        if level == record.level {
            matched = append(matched, record)
        }
    }

    return matched
}

func runtimeWithRecordingLogger() (containercontract.Runtime, *recordingLogger) {
    logger := &recordingLogger{}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope), logger
}

type securityTestRequestContext struct {
    requestIdValue string
    startedAtValue time.Time
}

func (instance *securityTestRequestContext) RequestId() string {
    return instance.requestIdValue
}

func (instance *securityTestRequestContext) StartedAt() time.Time {
    return instance.startedAtValue
}

func newSecurityTestRequest(method string, path string, headers map[string]string, runtimeInstance containercontract.Runtime) httpcontract.Request {
    request := httptest.NewRequest(method, "http://example.com"+path, nil)

    for key, value := range headers {
        request.Header.Set(key, value)
    }

    return http.NewRequest(
        request,
        runtimeInstance,
        http.RequestConfig{
            RequestContext: &securityTestRequestContext{
            requestIdValue: "test",
            startedAtValue: time.Now(),
        },
        },
    )
}

type firewallTestRequestContext struct {
    requestIdValue string
    startedAtValue time.Time
}

func (instance *firewallTestRequestContext) RequestId() string    { return instance.requestIdValue }
func (instance *firewallTestRequestContext) StartedAt() time.Time { return instance.startedAtValue }

func newFirewallTestRequest(path string) httpcontract.Request {
    request := httptest.NewRequest(nethttp.MethodGet, "http://example.com"+path, nil)

    return http.NewRequest(
        request,
        nil,
        http.RequestConfig{
            RequestContext: &firewallTestRequestContext{
            requestIdValue: "test",
            startedAtValue: time.Now(),
        },
        },
    )
}

type testScope struct {
    mutex      sync.RWMutex
    valueByKey map[string]any
    closed     bool
}

func newTestScope() *testScope {
    return &testScope{
        valueByKey: make(map[string]any),
    }
}

func (instance *testScope) Get(ctx context.Context, serviceName string) (any, error) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if true == instance.closed {
        return nil, errors.New("scope is closed")
    }

    value, exists := instance.valueByKey[serviceName]
    if false == exists {
        return nil, errors.New("service not found")
    }

    return value, nil
}

func (instance *testScope) MustGet(ctx context.Context, serviceName string) any {
    value, err := instance.Get(ctx, serviceName)
    if nil != err {
        panic(err)
    }

    return value
}

func (instance *testScope) GetByType(ctx context.Context, targetType reflect.Type) (any, error) {
    return nil, errors.New("not implemented")
}

func (instance *testScope) MustGetByType(ctx context.Context, targetType reflect.Type) any {
    panic(errors.New("not implemented"))
}

func (instance *testScope) Has(serviceName string) bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if true == instance.closed {
        return false
    }

    _, exists := instance.valueByKey[serviceName]
    return true == exists
}

func (instance *testScope) HasType(targetType reflect.Type) bool {
    return false
}

func (instance *testScope) Runtime() containercontract.Runtime {
    return nil
}

func (instance *testScope) OverrideInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return errors.New("scope is closed")
    }

    instance.valueByKey[serviceName] = value
    return nil
}

func (instance *testScope) MustOverrideInstance(serviceName string, value any, options containercontract.OverrideOptions) {
    err := instance.OverrideInstance(serviceName, value, options)
    if nil != err {
        panic(err)
    }
}

func (instance *testScope) OverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    return instance.OverrideInstance(serviceName, value, options)
}

func (instance *testScope) MustOverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) {
    err := instance.OverrideProtectedInstance(serviceName, value, options)
    if nil != err {
        panic(err)
    }
}

func (instance *testScope) RegisterScoped(serviceName string, provider any, options containercontract.RegisterOptions) error {
    return errors.New("not implemented")
}

func (instance *testScope) MustRegisterScoped(serviceName string, provider any, options containercontract.RegisterOptions) {
    panic(errors.New("not implemented"))
}

func (instance *testScope) CloseWithContext(closeContext context.Context) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.closed = true
    return nil
}

var _ containercontract.Scope = (*testScope)(nil)

type testKernel struct {
    configuration    configcontract.Configuration
    serviceContainer containercontract.Container
    eventDispatcher  eventcontract.EventDispatcher
    httpKernel       *http.Kernel
    httpRouter       httpcontract.Router
    clock            clockcontract.Clock
}

func newTestKernel() *testKernel {
    httpRouter := http.NewRouter()

    return &testKernel{
        configuration:    nil,
        serviceContainer: container.NewContainer(container.ContainerConfig{}),
        eventDispatcher:  event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()}),
        httpKernel:       http.NewKernel(httpRouter, http.KernelConfig{}),
        httpRouter:       httpRouter,
        clock:            clock.NewSystemClock(),
    }
}

func (instance *testKernel) Environment() string {
    return "test"
}

func (instance *testKernel) DebugMode() bool { return true }

func (instance *testKernel) ServiceContainer() containercontract.Container {
    return nil
}

func (instance *testKernel) EventDispatcher() eventcontract.EventDispatcher {
    return instance.eventDispatcher
}

func (instance *testKernel) Config() configcontract.Configuration { return nil }

func (instance *testKernel) BootRuntime() containercontract.Runtime {
    return nil
}

func (instance *testKernel) HttpRouter() httpcontract.Router {
    return instance.httpRouter
}

func (instance *testKernel) Clock() clockcontract.Clock { return nil }

var _ kernelcontract.Kernel = (*testKernel)(nil)

func newTestRuntime() containercontract.Runtime {
    scope := newTestScope()

    overrideErr := scope.OverrideInstance(
        logging.ServiceLogger,
        logging.NewNopLogger(),
        container.OverrideOptions{},
    )
    if nil != overrideErr {
        panic(overrideErr)
    }

    return runtime.NewRequest(context.Background(), scope)
}

func testRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

func bearerRequest(tokenString string) httpcontract.Request {
    request := httptest.NewRequest("GET", "/api/resource", nil)
    if "" != tokenString {
        request.Header.Set("Authorization", "Bearer "+tokenString)
    }

    return testhelper.NewHttpTestRequestFromHttpRequest(request)
}

type unauthenticatedRoledToken struct {
    roles []string
}

func (instance *unauthenticatedRoledToken) UserIdentifier() string     { return "u1" }
func (instance *unauthenticatedRoledToken) Roles() []string            { return instance.roles }
func (instance *unauthenticatedRoledToken) IsAuthenticated() bool      { return false }
func (instance *unauthenticatedRoledToken) Scope() map[string]any      { return map[string]any{} }
func (instance *unauthenticatedRoledToken) Attributes() map[string]any { return map[string]any{} }

var _ securitycontract.Token = (*unauthenticatedRoledToken)(nil)

func newTestCompiledFirewallWithRoleHierarchy(name string, roleHierarchy *RoleHierarchy) *CompiledFirewall {
    return NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               name,
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "prefix /",
        RoleHierarchy:      roleHierarchy,
    })
}

type servedSecurityEnvironmentSource struct{}

func (instance *servedSecurityEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return map[string]string{config.EnvironmentNameKey: config.EnvironmentProduction, config.SecretKey: "0123456789abcdef0123456789abcdef"}, nil
}

func servedSecurityContainer(t *testing.T, kernelInstance *testKernel, logger loggingcontract.Logger) containercontract.Container {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )
    serviceContainer.MustRegister(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            environment, environmentErr := config.NewEnvironment(context.Background(), &servedSecurityEnvironmentSource{})
            if nil != environmentErr {
                return nil, environmentErr
            }

            return config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
        },
        container.RegisterOptions{},
    )
    serviceContainer.MustRegister(
        session.ServiceSessionManager,
        func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
            return session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{Ttl: bound.Of(30*time.Minute)}), nil
        },
        container.RegisterOptions{},
    )
    serviceContainer.MustRegister(
        event.ServiceEventDispatcher,
        func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
            return kernelInstance.eventDispatcher, nil
        },
        container.RegisterOptions{},
    )

    return serviceContainer
}

func serveSecurityRequest(t *testing.T, kernelInstance *testKernel, path string) *httptest.ResponseRecorder {
    t.Helper()

    return serveSecurityRequestThrough(
        t,
        kernelInstance,
        path,
        logging.NewNopLogger(),
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return http.TextResponse(nethttp.StatusOK, "served"), nil
        },
    )
}

func serveSecurityRequestThrough(
    t *testing.T,
    kernelInstance *testKernel,
    path string,
    logger loggingcontract.Logger,
    handler func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error),
) *httptest.ResponseRecorder {
    t.Helper()

    serviceContainer := servedSecurityContainer(t, kernelInstance, logger)

    kernelInstance.httpRouter.Handle(path, handler, http.RouteOptions{Methods: []string{nethttp.MethodGet}})

    request := httptest.NewRequest(nethttp.MethodGet, path, nil)
    request.Header.Set("Accept", "application/json")

    recorder := httptest.NewRecorder()
    kernelInstance.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    return recorder
}

func expectUnavailableToken(t *testing.T, token securitycontract.Token) error {
    t.Helper()

    cause, unavailable := AuthenticationUnavailableCause(token)
    if false == unavailable {
        t.Fatalf("expected an unavailable token, got %T", token)
    }

    if true == token.IsAuthenticated() {
        t.Fatal("expected an unavailable token not authenticated")
    }

    if false == exception.IsInfrastructureFailure(cause) {
        t.Fatalf("expected the cause to carry the infrastructure mark, got %v", cause)
    }

    return cause
}

func expectAnonymousToken(t *testing.T, token securitycontract.Token) {
    t.Helper()

    if _, unavailable := AuthenticationUnavailableCause(token); true == unavailable {
        t.Fatalf("expected an anonymous token, got an unavailable one")
    }

    if _, anonymous := token.(*AnonymousToken); false == anonymous {
        t.Fatalf("expected *AnonymousToken, got %T", token)
    }
}

func expectRefusedCredentialToken(t *testing.T, token securitycontract.Token) {
    t.Helper()

    if _, unavailable := AuthenticationUnavailableCause(token); true == unavailable {
        t.Fatalf("expected a refused credential, got an unavailable one")
    }

    if false == IsCredentialRefused(token) || true == token.IsAuthenticated() {
        t.Fatalf("expected an unauthenticated refused credential, got %T", token)
    }
}

func mustSession(sessionInstance sessioncontract.Session, sessionErr error) sessioncontract.Session {
    if nil != sessionErr {
        panic(sessionErr)
    }

    return sessionInstance
}

type fallibleTestVoter struct {
    attribute string
    result    securitycontract.VoteResult
    err       error
    runtimes  []containercontract.Runtime
}

func (instance *fallibleTestVoter) Supports(attribute string, subject any) bool {
    return instance.attribute == attribute
}

func (instance *fallibleTestVoter) Vote(runtimeInstance containercontract.Runtime, token securitycontract.Token, attribute string, subject any) (securitycontract.VoteResult, error) {
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    return instance.result, instance.err
}

var _ securitycontract.Voter = (*fallibleTestVoter)(nil)

func withItsRuntime(request httpcontract.Request) (containercontract.Runtime, httpcontract.Request) {
    return request.RuntimeInstance(), request
}

func sessionRuntime() containercontract.Runtime {
    return sessionRuntimeUnder(context.Background())
}

func sessionRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type contextlessRuntime struct {
    containercontract.Runtime
}

func (instance *contextlessRuntime) Context() context.Context {
    return nil
}

func refusedRuntimes() map[string]containercontract.Runtime {
    var typedNil *contextlessRuntime

    return map[string]containercontract.Runtime{
        "nil":        nil,
        "typed nil":  typedNil,
        "no context": &contextlessRuntime{},
    }
}

func assertRefusedAsNilRuntime(t *testing.T, err error) {
    t.Helper()

    if nil == err || "the runtime is nil or carries no context" != err.Error() {
        t.Fatalf("expected the nil runtime refusal, got %v", err)
    }
}

const (
    csrfAccountPath = "/account"
    csrfUploadPath  = "/upload"
    csrfCappedPath  = "/capped"
    csrfTokenPath   = "/csrf-token"
)

type csrfStatelessTokenSource struct{}

func (instance *csrfStatelessTokenSource) Name() string { return "stateless" }

func (instance *csrfStatelessTokenSource) Stateless() bool { return true }

func (instance *csrfStatelessTokenSource) Resolve(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    return NewAnonymousToken(), nil
}

type csrfFixture struct {
    registry  *FirewallRegistry
    kernel    *testKernel
    container containercontract.Container
    manager   sessioncontract.Manager
    logger    *recordingLogger
    served    *int
}

type csrfProbe struct {
    method      string
    path        string
    sessionId   string
    headers     map[string]string
    body        string
    contentType string
    bodyReads   *atomic.Int64
    emptyHost   bool
}

const csrfCappedMaxBodyBytes = 128

type csrfCountingBody struct {
    reader io.Reader
    reads  *atomic.Int64
}

func (instance *csrfCountingBody) Read(buffer []byte) (int, error) {
    instance.reads.Add(1)

    return instance.reader.Read(buffer)
}

func newCsrfFixture(t *testing.T, mutate func(*CompiledFirewallConfig)) *csrfFixture {
    t.Helper()

    served := 0
    handler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        served++

        return http.TextResponse(nethttp.StatusOK, "served"), nil
    }

    kernel := newTestKernel()
    kernel.httpRouter.Handle(csrfAccountPath, handler, http.RouteOptions{})
    kernel.httpRouter.Handle(csrfUploadPath, handler, http.RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: http.RouteProtectionConfig{CsrfDisabled: true}})
    kernel.httpRouter.Handle(csrfCappedPath, handler, http.RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: http.RouteProtectionConfig{MaxBodyBytes: bound.Of(csrfCappedMaxBodyBytes)}})

    config := CompiledFirewallConfig{
        Name:          "main",
        Matcher:       NewPathPrefixMatcher("/"),
        TokenSource:   &doorTokenSource{},
        LoginPath:     doorLoginPath,
        LoginHandler:  &doorLoginHandler{},
        LogoutPath:    doorLogoutPath,
        LogoutHandler: &doorLogoutHandler{},
    }

    if nil != mutate {
        mutate(&config)
    }

    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{NewCompiledFirewall(config)}, nil))
    RegisterKernelSecurityResolutionListener(kernel, registry)

    logger := &recordingLogger{}
    serviceContainer := servedSecurityContainer(t, kernel, logger)

    return &csrfFixture{
        registry:  registry,
        kernel:    kernel,
        container: serviceContainer,
        manager:   session.SessionMustFromResolver(t.Context(), serviceContainer),
        logger:    logger,
        served:    &served,
    }
}

func (instance *csrfFixture) storedSession(t *testing.T, values map[string]any) (string, string) {
    t.Helper()

    sessionInstance := mustSession(instance.manager.NewSession(sessionRuntime()))
    for key, value := range values {
        sessionInstance.Set(key, value)
    }

    issuer := http.NewRequest(httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil), runtime.NewRequest(context.Background(), instance.container.NewScope()), http.RequestConfig{})
    if setErr := http.SetRequestSession(issuer, sessionInstance); nil != setErr {
        t.Fatalf("unexpected error: %v", setErr)
    }

    token, tokenErr := http.CsrfToken(issuer)
    if nil != tokenErr {
        t.Fatalf("unexpected error: %v", tokenErr)
    }

    if saveErr := instance.manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    return sessionInstance.Id(), token
}

func (instance *csrfFixture) serve(t *testing.T, probe csrfProbe) *httptest.ResponseRecorder {
    t.Helper()

    method := probe.method
    if "" == method {
        method = nethttp.MethodPost
    }

    path := probe.path
    if "" == path {
        path = csrfAccountPath
    }

    var body io.Reader = strings.NewReader(probe.body)
    if nil != probe.bodyReads {
        body = &csrfCountingBody{reader: body, reads: probe.bodyReads}
    }

    request := httptest.NewRequest(method, path, body)
    request.Header.Set("Accept", "application/json")
    if "" != probe.contentType {
        request.Header.Set("Content-Type", probe.contentType)
    }

    for name, value := range probe.headers {
        request.Header.Set(name, value)
    }

    if true == probe.emptyHost {
        request.Host = ""
    }

    if "" != probe.sessionId {
        request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: probe.sessionId})
    }

    recorder := httptest.NewRecorder()
    instance.kernel.httpKernel.ServeHttp(instance.container).ServeHTTP(recorder, request)

    return recorder
}

func (instance *csrfFixture) refusals() *[]error {
    recorded := make([]error, 0)

    instance.kernel.eventDispatcher.AddListener(
        kernelcontract.EventKernelException,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            if exceptionEvent, isExceptionEvent := eventValue.Payload().(*http.KernelExceptionEvent); true == isExceptionEvent {
                recorded = append(recorded, exceptionEvent.Err())
            }

            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )

    return &recorded
}

type recordingFailedAttemptStore struct {
    mutex           sync.Mutex
    countByKey      map[string]int
    windowRemaining time.Duration
    increments      []string
    resets          []string
    windows         []bound.Duration
    runtimes        []containercontract.Runtime
    resetErr        error
}

func newRecordingFailedAttemptStore() *recordingFailedAttemptStore {
    return &recordingFailedAttemptStore{countByKey: map[string]int{}}
}

func (instance *recordingFailedAttemptStore) Increment(runtimeInstance containercontract.Runtime, key string, window bound.Duration) (securitycontract.FailedAttemptCount, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.increments = append(instance.increments, key)
    instance.windows = append(instance.windows, window)
    instance.runtimes = append(instance.runtimes, runtimeInstance)
    instance.countByKey[key]++

    return securitycontract.FailedAttemptCount{Count: instance.countByKey[key], WindowRemaining: instance.windowRemaining}, nil
}

func (instance *recordingFailedAttemptStore) Reset(runtimeInstance containercontract.Runtime, key string) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.resets = append(instance.resets, key)
    instance.runtimes = append(instance.runtimes, runtimeInstance)
    if nil != instance.resetErr {
        return instance.resetErr
    }

    delete(instance.countByKey, key)

    return nil
}

func (instance *recordingFailedAttemptStore) incrementCount() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return len(instance.increments)
}

type failingFailedAttemptStore struct {
    failure error
}

func (instance *failingFailedAttemptStore) Increment(_ containercontract.Runtime, _ string, _ bound.Duration) (securitycontract.FailedAttemptCount, error) {
    return securitycontract.FailedAttemptCount{}, instance.failure
}

func (instance *failingFailedAttemptStore) Reset(_ containercontract.Runtime, _ string) error {
    return instance.failure
}

func newTestCache(t *testing.T, clockInstance clockcontract.Clock) cachecontract.Cache {
    t.Helper()

    manager := cache.NewManager(
        cache.NewInMemoryBackend(cache.InMemoryBackendConfig{Clock: clockInstance}),
        cache.NewJsonSerializer(),
        cache.ManagerConfig{OwnsBackend: true},
    )
    t.Cleanup(func() {
        _ = manager.CloseWithContext(context.Background())
    })

    return manager
}

func runtimeWithCache(t *testing.T, cacheInstance cachecontract.Cache) (containercontract.Runtime, *recordingLogger) {
    t.Helper()

    logger := &recordingLogger{}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        cache.ServiceCache,
        func(resolver containercontract.Resolver) (cachecontract.Cache, error) {
            return cacheInstance, nil
        },
        container.RegisterOptions{},
    )

    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope), logger
}

func newTestJwtValidator(secret []byte, config JwtConfig) *JwtTokenValidator {
    return NewJwtTokenValidator(NewJwtSecretKeySet(secret, JwtSecretKeySetConfig{}), config)
}

type stubJwtKeySet struct {
    keys     []securitycontract.JwtKey
    err      error
    mutex    sync.Mutex
    queries  []securitycontract.JwtKeyQuery
    runtimes []containercontract.Runtime
}

func (instance *stubJwtKeySet) VerificationKeys(
    runtimeInstance containercontract.Runtime,
    query securitycontract.JwtKeyQuery,
) ([]securitycontract.JwtKey, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.queries = append(instance.queries, query)
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    return instance.keys, instance.err
}

func (instance *stubJwtKeySet) queriesSeen() []securitycontract.JwtKeyQuery {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]securitycontract.JwtKeyQuery{}, instance.queries...)
}

const testApiKey = "melody-test-api-key-0123456789abcdef"

var (
    jwtTestRsaKeyOnce sync.Once
    jwtTestRsaKeys    [2]*rsa.PrivateKey
    jwtTestRsaKeyErr  error
)

/* 2048-bit keys are slow to generate, so two are generated once per test binary */
func jwtTestRsaKey(t *testing.T, index int) *rsa.PrivateKey {
    t.Helper()

    jwtTestRsaKeyOnce.Do(func() {
        for keyIndex := range jwtTestRsaKeys {
            jwtTestRsaKeys[keyIndex], jwtTestRsaKeyErr = rsa.GenerateKey(rand.Reader, 2048)
            if nil != jwtTestRsaKeyErr {
                return
            }
        }
    })

    if nil != jwtTestRsaKeyErr {
        t.Fatalf("generate: %v", jwtTestRsaKeyErr)
    }

    return jwtTestRsaKeys[index]
}

func jwtTestEcdsaKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
    t.Helper()

    key, generateErr := ecdsa.GenerateKey(curve, rand.Reader)
    if nil != generateErr {
        t.Fatalf("generate: %v", generateErr)
    }

    return key
}

type alwaysApplyingMatcher struct{}

func (instance *alwaysApplyingMatcher) Matches(request httpcontract.Request) bool {
    return true
}

type closeCountingBody struct {
    closed int
}

func (instance *closeCountingBody) Read(buffer []byte) (int, error) { return 0, io.EOF }

func (instance *closeCountingBody) Close() error {
    instance.closed++

    return nil
}

type countingDecisionManager struct {
    calls int
}

func (instance *countingDecisionManager) DecideAll(runtimeInstance containercontract.Runtime, token securitycontract.Token, attributes []string, subject any) error {
    instance.calls++

    return nil
}

func (instance *countingDecisionManager) DecideAny(runtimeInstance containercontract.Runtime, token securitycontract.Token, attributes []string, subject any) error {
    instance.calls++

    return nil
}

type customHmacSecretProvider struct {
    secret          []byte
    keyId           string
    application     string
    currentKeyIdErr error
    secretErr       error
    applicationErr  error
    mutex           sync.Mutex
    seenRuntimes    []containercontract.Runtime
}

func (instance *customHmacSecretProvider) record(runtimeInstance containercontract.Runtime) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.seenRuntimes = append(instance.seenRuntimes, runtimeInstance)
}

func (instance *customHmacSecretProvider) runtimesSeen() []containercontract.Runtime {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]containercontract.Runtime{}, instance.seenRuntimes...)
}

func (instance *customHmacSecretProvider) currentKeyIdValue() string {
    if "" == instance.keyId {
        return "key-custom"
    }

    return instance.keyId
}

func (instance *customHmacSecretProvider) CurrentKeyId(runtimeInstance containercontract.Runtime) (string, error) {
    instance.record(runtimeInstance)

    if nil != instance.currentKeyIdErr {
        return "", instance.currentKeyIdErr
    }

    return instance.currentKeyIdValue(), nil
}

func (instance *customHmacSecretProvider) Secret(runtimeInstance containercontract.Runtime, keyId string) ([]byte, bool, error) {
    instance.record(runtimeInstance)

    if nil != instance.secretErr {
        return nil, false, instance.secretErr
    }

    if instance.currentKeyIdValue() != keyId {
        return nil, false, nil
    }

    return append([]byte{}, instance.secret...), true, nil
}

func (instance *customHmacSecretProvider) ApplicationForKeyId(runtimeInstance containercontract.Runtime, keyId string) (string, bool, error) {
    instance.record(runtimeInstance)

    if nil != instance.applicationErr {
        return "", false, instance.applicationErr
    }

    if instance.currentKeyIdValue() != keyId {
        return "", false, nil
    }

    if "" != instance.application {
        return instance.application, true, nil
    }

    return "wms-service", true, nil
}

func decodeJwtSegment(t *testing.T, tokenString string, index int) map[string]any {
    t.Helper()

    segment, decodeErr := base64.RawURLEncoding.DecodeString(strings.Split(tokenString, ".")[index])
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    decoded := map[string]any{}
    if unmarshalErr := json.Unmarshal(segment, &decoded); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }

    return decoded
}

type doorAuthenticator struct {
    calls                     int
    unsupported               bool
    token                     securitycontract.Token
    err                       error
    runtimes                  []containercontract.Runtime
    sessionIdAtAuthentication string
}

func (instance *doorAuthenticator) Supports(request httpcontract.Request) bool {
    return false == instance.unsupported
}

func (instance *doorAuthenticator) Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    instance.calls++
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    if sessionInstance, sessionErr := http.RequestSession(request); nil == sessionErr {
        instance.sessionIdAtAuthentication = sessionInstance.Id()
    }

    return instance.token, instance.err
}

type doorLoginHandler struct {
    rotate           bool
    calls            int
    input            securitycontract.LoginInput
    sessionWrittenTo string
    response         httpcontract.Response
    err              error
}

func (instance *doorLoginHandler) Login(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    instance.calls++
    instance.input = input

    if nil != instance.err {
        return nil, instance.err
    }

    if true == instance.rotate {
        if _, rotateErr := http.RegenerateRequestSession(request); nil != rotateErr {
            return nil, rotateErr
        }
    }

    token := input.Token
    if false == token.IsAuthenticated() {
        token = NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)
    }

    if sessionInstance, sessionErr := http.RequestSession(request); nil == sessionErr {
        instance.sessionWrittenTo = sessionInstance.Id()
        sessionInstance.Set("identity", token.UserIdentifier())
    }

    return &securitycontract.LoginResult{Token: token, Response: instance.response}, nil
}

type doorLogoutHandler struct {
    rotate   bool
    calls    int
    input    securitycontract.LogoutInput
    response httpcontract.Response
    err      error
}

func (instance *doorLogoutHandler) Logout(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    instance.calls++
    instance.input = input

    if nil != instance.err {
        return nil, instance.err
    }

    if true == instance.rotate {
        if _, rotateErr := http.RegenerateRequestSession(request); nil != rotateErr {
            return nil, rotateErr
        }
    }

    return &securitycontract.LogoutResult{Response: instance.response}, nil
}

type doorTokenSource struct {
    token              securitycontract.Token
    recordsSession     bool
    sessionIdAtResolve string
}

func (instance *doorTokenSource) Name() string { return "door" }

func (instance *doorTokenSource) Stateless() bool { return false }

func (instance *doorTokenSource) Resolve(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    if true == instance.recordsSession {
        if sessionInstance, sessionErr := http.RequestSession(request); nil == sessionErr {
            instance.sessionIdAtResolve = sessionInstance.Id()
        }
    }

    if nil != instance.token {
        return instance.token, nil
    }

    return NewAnonymousToken(), nil
}

func expectShortSecretRefusal(t *testing.T, key string, field string, secretLength int, minimumLength int, keyId string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        refusal, isRefusal := recover().(*exception.Error)
        if false == isRefusal {
            t.Fatalf("expected a refusal naming %s", field)
        }

        context := refusal.Context()
        if field != context[key] || secretLength != context["secretLength"] || minimumLength != context["minimumLength"] {
            t.Fatalf("expected %s refused at %d under %d, got %q %v", field, secretLength, minimumLength, refusal.Message(), context)
        }

        if "" != keyId && keyId != context["keyId"] {
            t.Fatalf("expected the key id %q named, got %v", keyId, context)
        }

        for _, value := range context {
            if rendered, isString := value.(string); true == isString && true == strings.Contains(rendered, "short") {
                t.Fatalf("expected the secret never named, got %v", context)
            }
        }
    }()

    callback()
}

type failingNonceGuard struct {
    failure error
}

func (instance *failingNonceGuard) Remember(_ containercontract.Runtime, _ string, _ bound.Duration) (bool, error) {
    return false, instance.failure
}

type failingTokenStore struct {
    failure error
}

func (instance *failingTokenStore) Lookup(
    _ containercontract.Runtime,
    _ string,
) (securitycontract.Claims, bool, error) {
    return securitycontract.Claims{}, false, instance.failure
}

func hmacRequest(method string, path string, body []byte, headerName string, headerValue string) httpcontract.Request {
    var reader io.Reader
    if 0 < len(body) {
        reader = bytes.NewReader(body)
    }

    request := httptest.NewRequest(method, path, reader)
    if "" != headerValue {
        request.Header.Set(headerName, headerValue)
    }

    return testhelper.NewHttpTestRequestFromHttpRequest(request)
}

func hmacTestApplications() *StaticHmacApplicationRegistry {
    return NewStaticHmacApplicationRegistry(map[string][]string{
        "wms-service": {"ROLE_SERVICE", "ROLE_WMS"},
    })
}

func hmacTestRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

func hmacTestSecrets() *StaticHmacSecretProvider {
    return NewStaticHmacSecretProvider(HmacKeyRing{
        CurrentKeyId: "key-current",
        Keys: map[string]HmacKey{
            "key-current":  {Application: "wms-service", Secret: []byte("current-shared-secret-value-0001")},
            "key-previous": {Application: "wms-service", Secret: []byte("previous-shared-secret-value-002")},
        },
    })
}

func hmacTestSource(guard securitycontract.NonceGuard) *HmacTokenSource {
    return NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: guard,
    })
}

func jwtIssuerTestRing(t *testing.T) *JwtKeyRing {
    t.Helper()

    return NewJwtKeyRing(JwtKeyRingConfig{
        Keys: []securitycontract.JwtKey{
            {KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)},
            {KeyId: "rsa-1", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 0)},
            {KeyId: "ec-1", Algorithm: JwtAlgorithmEs256, PrivateKey: jwtTestEcdsaKey(t, elliptic.P256())},
        },
        CurrentKeyId: "hmac-1",
    })
}

func jwtTestSigningInput(header map[string]any, claims map[string]any) string {
    headerJson, _ := json.Marshal(header)
    payloadJson, _ := json.Marshal(claims)

    return base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)
}

func keySetTestClaims() map[string]any {
    return map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()}
}

type loadFailingSessionManager struct {
    sessioncontract.Manager
    err error
}

func (instance *loadFailingSessionManager) Session(runtimeInstance containercontract.Runtime, sessionId string) (sessioncontract.Session, error) {
    return nil, instance.err
}

func (instance *loadFailingSessionManager) NewSession(runtimeInstance containercontract.Runtime) (sessioncontract.Session, error) {
    return nil, instance.err
}

type mapUserResolver struct {
    usersById map[string]securitycontract.Token
}

func (instance *mapUserResolver) ResolveImpersonatedUser(
    _ containercontract.Runtime,
    identifier string,
) (securitycontract.Token, error) {
    token, exists := instance.usersById[identifier]
    if false == exists {
        return nil, exception.NewError("user not found", map[string]any{"identifier": identifier}, nil)
    }

    return token, nil
}

func newDoorFixture(t *testing.T, mutate func(*CompiledFirewallConfig)) *doorFixture {
    t.Helper()

    login := &doorLoginHandler{}
    logout := &doorLogoutHandler{}

    config := CompiledFirewallConfig{
        Name:          "main",
        Matcher:       NewPathPrefixMatcher("/"),
        TokenSource:   &doorTokenSource{},
        LoginPath:     doorLoginPath,
        LoginHandler:  login,
        LogoutPath:    doorLogoutPath,
        LogoutHandler: logout,
    }

    if nil != mutate {
        mutate(&config)
    }

    kernel := newTestKernel()
    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{NewCompiledFirewall(config)}, nil))
    RegisterKernelSecurityResolutionListener(kernel, registry)

    failures := 0
    successes := 0
    kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginFailure, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        failures++

        return nil
    }, eventcontract.ListenerConfig{})
    kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginSuccess, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        successes++

        return nil
    }, eventcontract.ListenerConfig{})

    return &doorFixture{kernel: kernel, login: login, logout: logout, logger: &recordingLogger{}, failures: &failures, successes: &successes}
}

func newRefusalSiteAccessControl() *AccessControl {
    return NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})})
}

func newTokenSourceTestRuntime(t *testing.T) (containercontract.Runtime, eventcontract.EventDispatcher) {
    t.Helper()

    return newTokenSourceTestRuntimeLogging(t, logging.NewNopLogger())
}

func newTokenSourceTestRuntimeLogging(t *testing.T, logger loggingcontract.Logger) (containercontract.Runtime, eventcontract.EventDispatcher) {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})

    registerErr := serviceContainer.Register(
        event.ServiceEventDispatcher,
        func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
            return dispatcher, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected error: %v", registerErr)
    }

    loggerRegisterErr := serviceContainer.Register(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )
    if nil != loggerRegisterErr {
        t.Fatalf("unexpected error: %v", loggerRegisterErr)
    }

    return runtime.NewRequest(context.Background(), serviceContainer.NewScope()), dispatcher
}

func newUnavailableRouteFixtureOver(tokenSource securitycontract.TokenSource, retryAfter bound.Duration) *unavailableRouteFixture {
    fixture := &unavailableRouteFixture{
        kernel:          newTestKernel(),
        entryPoint:      &accessControlListenerTestEntryPoint{response: httpPkg.TextResponse(nethttp.StatusUnauthorized, "sign in")},
        decisionManager: &accessControlListenerTestAccessDecisionManager{},
        logger:          &recordingLogger{},
    }

    firewall := newRefusalSiteFirewall(CompiledFirewallConfig{
        TokenSource: tokenSource,
        AccessControl: NewAccessControl([]AccessControlRule{
            accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
            accesscontrol.NewExactRule("/public", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
        }),
        AccessDecisionManager: fixture.decisionManager,
        EntryPoint:            fixture.entryPoint,
        EntryPointSource:      SourceFirewall,
        UnavailableRetryAfter: retryAfter,
    })

    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))
    RegisterKernelSecurityResolutionListener(fixture.kernel, registry)
    RegisterKernelAccessControlListener(fixture.kernel, registry)

    dispatcher := fixture.kernel.EventDispatcher()
    dispatcher.AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            reason := ""
            if deniedErr := eventValue.Payload().(*AuthorizationDeniedEvent).Err(); nil != deniedErr {
                reason, _ = exception.LogContext(deniedErr, exception.LogContextOptions{})["reason"].(string)
            }
            fixture.deniedReasons = append(fixture.deniedReasons, reason)
            fixture.deniedCauses = append(fixture.deniedCauses, eventValue.Payload().(*AuthorizationDeniedEvent).Err())

            return nil
        },
        eventcontract.ListenerConfig{},
    )
    dispatcher.AddListener(
        securitycontract.EventSecurityAuthorizationGranted,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            fixture.grantedCount++

            return nil
        },
        eventcontract.ListenerConfig{},
    )
    dispatcher.AddListener(
        kernelcontract.EventKernelException,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            fixture.observedErr = eventValue.Payload().(*httpPkg.KernelExceptionEvent).Err()

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )

    return fixture
}

func recordSecurityLoginEvents(dispatcher eventcontract.EventDispatcher) *[]string {
    dispatchedNameList := make([]string, 0)

    eventNameList := []string{
        securitycontract.EventSecurityLoginSuccess,
        securitycontract.EventSecurityLoginFailure,
    }

    for _, eventName := range eventNameList {
        recordedName := eventName

        dispatcher.AddListener(
            eventName,
            func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                dispatchedNameList = append(dispatchedNameList, recordedName)

                return nil
            },
            eventcontract.ListenerConfig{},
        )
    }

    return &dispatchedNameList
}

type registryTestMatcher struct {
    matches bool
}

func (instance *registryTestMatcher) Matches(request httpcontract.Request) bool {
    return instance.matches
}

type resolutionListenerTestMatcher struct {
    matches bool
}

func (instance *resolutionListenerTestMatcher) Matches(request httpcontract.Request) bool {
    return instance.matches
}

type resolutionListenerTestRule struct {
    err      error
    runtimes []containercontract.Runtime
}

func (instance *resolutionListenerTestRule) Applies(request httpcontract.Request) bool { return true }

func (instance *resolutionListenerTestRule) Check(runtimeInstance containercontract.Runtime, request httpcontract.Request) error {
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    return instance.err
}

type resolutionListenerTestTokenSource struct {
    resolveToken securitycontract.Token
    resolveErr   error
}

func (instance *resolutionListenerTestTokenSource) Name() string { return "test" }

func (instance *resolutionListenerTestTokenSource) Stateless() bool { return false }

func (instance *resolutionListenerTestTokenSource) Resolve(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    return instance.resolveToken, instance.resolveErr
}

type revocationGenerationStoreStub struct {
    mutex       sync.Mutex
    generations map[string]uint64
    failure     error
    askedUser   string
    askedDevice string
}

func (instance *revocationGenerationStoreStub) RevokeAll(
    _ containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    instance.mutex.Lock()
    if nil == instance.generations {
        instance.generations = map[string]uint64{}
    }

    instance.generations[userIdentifier+"|"+options.DeviceIdentifier] += 1
    instance.mutex.Unlock()

    return instance.RevocationGeneration(nil, userIdentifier, options)
}

func (instance *revocationGenerationStoreStub) RevocationGeneration(
    _ containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.askedUser = userIdentifier
    instance.askedDevice = options.DeviceIdentifier

    if nil != instance.failure {
        return securitycontract.RevocationGeneration{}, instance.failure
    }

    generation := securitycontract.RevocationGeneration{User: instance.generations[userIdentifier+"|"], Incarnation: "stub-incarnation"}
    if "" != options.DeviceIdentifier {
        generation.Device = instance.generations[userIdentifier+"|"+options.DeviceIdentifier]
    }

    return generation, nil
}

type runtimeRecordingAuthenticator struct {
    runtimes []containercontract.Runtime
}

func (instance *runtimeRecordingAuthenticator) Supports(request httpcontract.Request) bool {
    return true
}

func (instance *runtimeRecordingAuthenticator) Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    return NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil), nil
}

type securityTestToken struct {
    roles []string
}

func (instance *securityTestToken) UserIdentifier() string     { return "u" }
func (instance *securityTestToken) Roles() []string            { return instance.roles }
func (instance *securityTestToken) IsAuthenticated() bool      { return true }
func (instance *securityTestToken) Scope() map[string]any      { return map[string]any{} }
func (instance *securityTestToken) Attributes() map[string]any { return map[string]any{} }

type securityTestVoter struct {
    attribute string
    result    securitycontract.VoteResult
}

func signJwtHs256(secret []byte, claims map[string]any) string {
    headerJson, _ := json.Marshal(map[string]any{"alg": "HS256", "typ": "JWT"})
    payloadJson, _ := json.Marshal(claims)

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signJwtWithHeader(secret []byte, header map[string]any, claims map[string]any) string {
    headerJson, _ := json.Marshal(header)
    payloadJson, _ := json.Marshal(claims)

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

type staticJwtSigningKeySource struct {
    key securitycontract.JwtKey
}

func (instance *staticJwtSigningKeySource) SigningKey(runtimeInstance containercontract.Runtime) (securitycontract.JwtKey, error) {
    return instance.key, nil
}

type testAuthenticator struct {
    supportsCallback     func(request httpcontract.Request) bool
    authenticateCallback func(request httpcontract.Request) (securitycontract.Token, error)
}

func (instance *testAuthenticator) Supports(request httpcontract.Request) bool {
    return instance.supportsCallback(request)
}

func (instance *testAuthenticator) Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    return instance.authenticateCallback(request)
}

type unavailableAuthenticatedToken struct {
    AuthenticatedToken
}

func (instance *unavailableAuthenticatedToken) IsAuthenticated() bool { return true }

func (instance *unavailableAuthenticatedToken) AuthenticationUnavailableCause() error {
    return exception.MarkInfrastructureFailure(errors.New("redis is down"))
}
