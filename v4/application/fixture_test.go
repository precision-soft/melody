package application

import (
    "context"
    "io"
    "net"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "os/exec"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "testing/fstest"
    "time"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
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
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/kernelseam"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    "github.com/precision-soft/melody/v4/security"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securityconfig "github.com/precision-soft/melody/v4/security/config"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func sessionRuntime() containercontract.Runtime {
    return sessionRuntimeUnder(context.Background())
}

func sessionRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

const servingTestStaticFile = "app.css"

func bootServingTestApplication(t *testing.T, environmentName string, applicationConfig ApplicationConfig, prepare func(applicationInstance *Application)) *Application {
    t.Helper()

    return bootServingTestApplicationWithEnvironment(t, environmentName, "", applicationConfig, prepare)
}

func bootServingTestApplicationWithEnvironment(t *testing.T, environmentName string, environmentLines string, applicationConfig ApplicationConfig, prepare func(applicationInstance *Application)) *Application {
    t.Helper()

    applicationInstance := newServingTestApplicationWithEnvironment(t, environmentName, environmentLines, applicationConfig, prepare)

    applicationInstance.Boot()

    return applicationInstance
}

const applicationTestFrameworkSecret = "application-test-framework-secret-0123"

func newServingTestApplicationWithEnvironment(t *testing.T, environmentName string, environmentLines string, applicationConfig ApplicationConfig, prepare func(applicationInstance *Application)) *Application {
    t.Helper()

    directory := t.TempDir()
    secretLine := config.SecretKey + "=" + applicationTestFrameworkSecret + "\n"
    if true == strings.Contains(environmentLines, config.SecretKey+"=") {
        secretLine = ""
    }
    environment := []byte(config.EnvironmentNameKey + "=" + environmentName + "\n" + secretLine + environmentLines)
    staticFile := []byte("body{}")

    if writeErr := os.WriteFile(filepath.Join(directory, ".env"), environment, 0o600); nil != writeErr {
        t.Fatalf("write .env: %v", writeErr)
    }

    if mkdirErr := os.MkdirAll(filepath.Join(directory, "public"), 0o700); nil != mkdirErr {
        t.Fatalf("mkdir public: %v", mkdirErr)
    }

    if writeErr := os.WriteFile(filepath.Join(directory, "public", servingTestStaticFile), staticFile, 0o600); nil != writeErr {
        t.Fatalf("write the public file: %v", writeErr)
    }

    previousDirectory, getwdErr := os.Getwd()
    if nil != getwdErr {
        t.Fatalf("getwd: %v", getwdErr)
    }

    if chdirErr := os.Chdir(directory); nil != chdirErr {
        t.Fatalf("chdir: %v", chdirErr)
    }
    t.Cleanup(func() { _ = os.Chdir(previousDirectory) })

    applicationConfig.EnvironmentFiles = fstest.MapFS{".env": &fstest.MapFile{Data: environment}}
    applicationConfig.PublicFiles = fstest.MapFS{"public/" + servingTestStaticFile: &fstest.MapFile{Data: staticFile}}

    applicationInstance := NewApplication(context.Background(), applicationConfig)
    if nil == applicationConfig.RuntimeFlags {
        applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})
    }

    if nil != prepare {
        prepare(applicationInstance)
    }

    return applicationInstance
}

func serveTestRequest(t *testing.T, applicationInstance *Application, request *nethttp.Request) *httptest.ResponseRecorder {
    t.Helper()

    handler, handlerErr := applicationInstance.HttpHandler()
    if nil != handlerErr {
        t.Fatalf("unexpected http handler error: %v", handlerErr)
    }

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, request)

    return recorder
}

func sessionCookieOfAnIdentity(t *testing.T, kernelInstance kernelcontract.Kernel) *nethttp.Cookie {
    t.Helper()

    manager := session.SessionManagerMustFromResolver(t.Context(), kernelInstance.ServiceContainer())
    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("identity", "u1")
    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return &nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: sessionInstance.Id()}
}

func registerLevelCapturingLogger(applicationInstance *Application) *levelCapturingLogger {
    logger := &levelCapturingLogger{}

    applicationInstance.RegisterService(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        containercontract.RegisterOptions{},
    )

    return logger
}

type levelCapturingLogger struct {
    mutex  sync.Mutex
    levels []loggingcontract.Level
}

func (instance *levelCapturingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.levels = append(instance.levels, level)
}

func (instance *levelCapturingLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *levelCapturingLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *levelCapturingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *levelCapturingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *levelCapturingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *levelCapturingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *levelCapturingLogger) CauseChainDepth() int {
    return 8
}

func (instance *levelCapturingLogger) countSince(from int, level loggingcontract.Level) int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    count := 0
    for _, recordedLevel := range instance.levels[from:] {
        if level == recordedLevel {
            count = count + 1
        }
    }

    return count
}

func (instance *levelCapturingLogger) recorded() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return len(instance.levels)
}

const newApplicationRefusalProbeMarker = "MELODY_TEST_NEW_APPLICATION_REFUSAL_PROBE"

func expectNewApplicationRefused(t *testing.T, testName string, applicationConfig ApplicationConfig, expectedTexts ...string) {
    t.Helper()

    if "" != os.Getenv(newApplicationRefusalProbeMarker) {
        applicationConfig.EnvironmentFiles = testhelper.NewEmbeddedEnvironmentFs()
        applicationConfig.PublicFiles = testhelper.NewEmbeddedStaticFs()
        NewApplication(context.Background(), applicationConfig)

        os.Exit(93)
    }

    child := exec.Command(os.Args[0], "-test.run=^"+testName+"$")
    child.Env = append(os.Environ(), newApplicationRefusalProbeMarker+"=1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() {
        t.Fatalf("expected the application refused, got err %v with output: %s", runErr, string(output))
    }

    for _, expectedText := range expectedTexts {
        if false == strings.Contains(string(output), expectedText) {
            t.Fatalf("expected the refusal to carry %q, got: %s", expectedText, string(output))
        }
    }
}

func freeLoopbackAddress(t *testing.T) string {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("unexpected listen error: %v", listenErr)
    }

    address := listener.Addr().String()

    if closeErr := listener.Close(); nil != closeErr {
        t.Fatalf("unexpected listener close error: %v", closeErr)
    }

    return address
}

const servingProbePath = "/serving-probe"

func listenLoopback(t *testing.T) (net.Listener, string) {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("unexpected listen error: %v", listenErr)
    }

    t.Cleanup(func() { _ = listener.Close() })

    return listener, listener.Addr().String()
}

func servingProbeToken(t *testing.T) string {
    return t.Name() + "-" + strconv.Itoa(os.Getpid())
}

func registerServingProbe(t *testing.T, applicationInstance *Application) {
    t.Helper()

    token := servingProbeToken(t)

    applicationInstance.RegisterHttpHandlerDecorator(func(next nethttp.Handler) nethttp.Handler {
        return nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
            if servingProbePath != request.URL.Path {
                next.ServeHTTP(writer, request)

                return
            }

            _, _ = io.WriteString(writer, token)
        })
    })
}

func awaitServing(t *testing.T, address string) {
    t.Helper()

    token := servingProbeToken(t)

    client := &nethttp.Client{
        Timeout:   500 * time.Millisecond,
        Transport: &nethttp.Transport{DisableKeepAlives: true},
    }

    answered := "no answer"
    for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
        response, requestErr := client.Get("http://" + address + servingProbePath)
        if nil == requestErr {
            body, _ := io.ReadAll(response.Body)
            _ = response.Body.Close()

            if nethttp.StatusOK == response.StatusCode && token == string(body) {
                return
            }

            answered = strconv.Itoa(response.StatusCode) + " " + string(body)
        } else {
            answered = requestErr.Error()
        }

        time.Sleep(10 * time.Millisecond)
    }

    t.Fatalf("the test's own server never answered on %s: %s", address, answered)
}

type teardownWalkHolder struct {
    first  *teardownWalkHolder
    second *teardownWalkHolder
}

/* openAccessControl keeps every path open on purpose: the fallback a compiled access control must hold */
func openAccessControl() *security.AccessControl {
    return security.NewAccessControl([]security.AccessControlRule{accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}})})
}

func bootCollisionTestHandler() httpcontract.Handler {
    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, nil
    }
}

func captureEmergencyLogger(t *testing.T, action func()) string {
    t.Helper()

    logging.CloseEmergencyLogger(context.Background())

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
    }()

    action()

    logging.CloseEmergencyLogger(context.Background())

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    return string(output)
}

type contextClosingApplicationProbe struct {
    close func(closeContext context.Context) error
}

func (instance *contextClosingApplicationProbe) CloseWithContext(closeContext context.Context) error {
    return instance.close(closeContext)
}

type csrfApplicationTestModule struct {
    fakeModule
    csrf security.CsrfConfig
}

func (instance *csrfApplicationTestModule) RegisterSecurity(builder *securityconfig.Builder) {
    builder.SetGlobal(securityconfig.GlobalConfig{AccessControl: openAccessControl(), Csrf: instance.csrf})
    builder.AddFirewall(
        "main",
        security.NewPathPrefixMatcher("/"),
        security.NewResolverTokenSource(func(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
            return security.NewAnonymousToken(), nil
        }, security.ResolverTokenSourceConfig{}),
        securityconfig.FirewallConfig{},
    )
}

func (instance *csrfApplicationTestModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    kernelInstance.HttpRouter().Handle("/account", bootCollisionTestHandler(), http.RouteOptions{Name: "account", Methods: []string{nethttp.MethodPost}})
}

type decoratorContributingModule struct {
    fakeModule
    decorators []applicationcontract.HttpHandlerDecorator
}

func (instance decoratorContributingModule) RegisterHttpHandlerDecorators(kernelInstance kernelcontract.Kernel, registrar applicationcontract.HttpHandlerDecoratorRegistrar) {
    for _, decorator := range instance.decorators {
        registrar.AddHttpHandlerDecorator(applicationcontract.HttpHandlerDecoratorRegistration{Decorator: decorator})
    }
}

type environmentKeyTestModule struct {
    name string
    keys []configcontract.EnvironmentKey
    read func(registrar applicationcontract.ServiceRegistrar)
}

func (instance *environmentKeyTestModule) Name() string {
    return instance.name
}

func (instance *environmentKeyTestModule) Description() string {
    return "declares environment keys"
}

func (instance *environmentKeyTestModule) RegisterEnvironmentKeys(registrar applicationcontract.EnvironmentKeyRegistrar) {
    for _, key := range instance.keys {
        registrar.DeclareEnvironmentKey(key)
    }
}

func (instance *environmentKeyTestModule) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    if nil != instance.read {
        instance.read(registrar)
    }
}

func environmentKeyText() configcontract.EnvironmentKey {
    return configcontract.EnvironmentKey{
        Key:       "MELODY_X_TEXT",
        Parameter: "melody.x.text",
        Field:     "x.ModuleConfig.Text",
        Default:   "declared",
    }
}

type failingCloseProbe struct{}

func (instance *failingCloseProbe) CloseWithContext(closeContext context.Context) error {
    return errFailingCloseProbe
}

type failingCloser struct{}

func (instance *failingCloser) CloseWithContext(closeContext context.Context) error {
    return exception.NewError("the probe service refuses to close", nil, nil)
}

type fakeModule struct {
    name string
}

func (instance fakeModule) Name() string {
    return instance.name
}

func (instance fakeModule) Description() string {
    return instance.name
}

type firewallDoorTestModule struct {
    fakeModule
    pattern string
}

func (instance *firewallDoorTestModule) RegisterSecurity(builder *securityconfig.Builder) {
    builder.SetGlobal(securityconfig.GlobalConfig{AccessControl: openAccessControl()})
    builder.AddFirewall(
        "main",
        security.NewPathPrefixMatcher("/"),
        security.NewResolverTokenSource(func(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
            return security.NewAnonymousToken(), nil
        }, security.ResolverTokenSourceConfig{}),
        securityconfig.FirewallConfig{Login: securityconfig.LoginConfig{Path: "/login/check", Name: "door.login", Handler: &firewallDoorTestLoginHandler{}, LimiterDisabled: true}},
    )
}

func (instance *firewallDoorTestModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    if "" != instance.pattern {
        kernelInstance.HttpRouter().Handle(instance.pattern, bootCollisionTestHandler(), http.RouteOptions{Name: "colliding", Methods: []string{nethttp.MethodGet}})
    }
}

type mapEnvironmentSource struct {
    values map[string]string
}

func (instance *mapEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return instance.values, nil
}

func mustSession(sessionInstance sessioncontract.Session, sessionErr error) sessioncontract.Session {
    if nil != sessionErr {
        panic(sessionErr)
    }

    return sessionInstance
}

type namedTestCommand struct {
    name string
}

func (instance *namedTestCommand) Name() string {
    return instance.name
}

func (instance *namedTestCommand) Description() string {
    return "test command"
}

func (instance *namedTestCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *namedTestCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    return nil
}

func newCacheWarningTestApplication(t *testing.T, mode string, logger loggingcontract.Logger) *Application {
    t.Helper()

    return newCacheWarningTestApplicationOver(t, mode, map[string]string{}, logger)
}

func newCacheWarningTestApplicationOver(t *testing.T, mode string, extraValues map[string]string, logger loggingcontract.Logger) *Application {
    t.Helper()

    values := map[string]string{
        config.HttpAddressKey: freeLoopbackAddress(t),
    }
    for key, value := range extraValues {
        values[key] = value
    }

    environment, environmentErr := config.NewEnvironment(
        context.Background(),
        &mapEnvironmentSource{
            values: values,
        },
    )
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    applicationInstance := &Application{
        ctx:                  context.Background(),
        configuration:        configuration,
        runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: mode}),
        kernel:               newTestKernel(),
        httpMiddlewares:      newHttpMiddlewareRegistry(newStaticFileServerConfig(testhelper.NewEmbeddedStaticFs(), configuration)),
        moduleConfigurations: make(map[string]any),
    }

    applicationInstance.RegisterService(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        containercontract.RegisterOptions{},
    )

    registerTestEventDispatcher(applicationInstance)

    applicationInstance.registerCache()

    return applicationInstance
}

func newCollisionTestApplication(t *testing.T) *Application {
    t.Helper()

    return &Application{
        ctx:                  context.Background(),
        configuration:        newCollisionTestConfiguration(t),
        kernel:               newTestKernel(),
        cliCommands:          make([]clicontract.Command, 0),
        moduleConfigurations: make(map[string]any),
    }
}

func newCollisionTestConfiguration(t *testing.T) *config.Configuration {
    t.Helper()

    environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: map[string]string{}})
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    return configuration
}

func newEnvironmentKeyBootApplication(t *testing.T, values map[string]string) *Application {
    t.Helper()

    return newEnvironmentKeyBootApplicationIn(t, values, t.TempDir())
}

func newEnvironmentKeyBootApplicationIn(t *testing.T, values map[string]string, projectDirectory string) *Application {
    t.Helper()

    return newEnvironmentKeyBootApplicationWithKeysIn(t, values, nil, projectDirectory)
}

func newEnvironmentKeyBootApplicationWithOverridesIn(t *testing.T, values map[string]string, applicationKeys []configcontract.EnvironmentKey, overrides map[string]string, projectDirectory string) *Application {
    t.Helper()

    bootValues := map[string]string{config.EnvironmentNameKey: config.EnvironmentDevelopment}
    for key, value := range values {
        bootValues[key] = value
    }

    environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: bootValues})
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, projectDirectory, config.ConfigurationConfig{EnvironmentKeys: applicationKeys, ParameterOverrides: overrides})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    return &Application{
        ctx:                  context.Background(),
        configuration:        configuration,
        runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeCli}),
        kernel:               newTestKernel(),
        cliCommands:          make([]clicontract.Command, 0),
        moduleConfigurations: make(map[string]any),
    }
}

func newEnvironmentRefusalApplication(t *testing.T, mode string, environmentValues map[string]string) *Application {
    t.Helper()

    environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: environmentValues})
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{WeakSecretAdmitted: true})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    return &Application{
        ctx:                  context.Background(),
        configuration:        configuration,
        runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: mode}),
        kernel:               newTestKernel(),
        moduleConfigurations: make(map[string]any),
    }
}

func newScopedServiceApplication(kernelInstance *testKernel) *Application {
    return &Application{
        ctx:                 context.Background(),
        configuration:       nil,
        runtimeFlags:        NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp}),
        kernel:              kernelInstance,
        embeddedPublicFiles: nil,
        modules:             nil,
        cliCommands:         nil,
        httpRouteRegistrars: nil,
        httpMiddlewares:     nil,
    }
}

func newTestKernel() *testKernel {
    httpRouter := http.NewRouter()

    return &testKernel{
        configuration:    nil,
        serviceContainer: container.NewContainer(container.ContainerConfig{}),
        eventDispatcher:  event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()}),
        httpRouter:       httpRouter,
        clock:            clock.NewSystemClock(),
    }
}

func openBootRuntime(t *testing.T, applicationInstance *Application) {
    t.Helper()

    bootRuntime, finish := runtime.NewBoot(t.Context(), applicationInstance.kernel.ServiceContainer())
    applicationInstance.kernel.(kernelseam.BootRuntimeInstaller).InstallBootRuntime(kernelseam.NewToken(), bootRuntime)
    t.Cleanup(func() {
        _ = finish()
    })
}

type overrunSleeper struct {
    sleep time.Duration
}

func (instance *overrunSleeper) CloseWithContext(closeContext context.Context) error {
    time.Sleep(instance.sleep)

    return nil
}

type panickingProbeApplicationCommand struct{}

func (instance *panickingProbeApplicationCommand) Name() string {
    return "probe:panic"
}

func (instance *panickingProbeApplicationCommand) Description() string {
    return "panics to drive the process-boundary handler"
}

func (instance *panickingProbeApplicationCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{}
}

func (instance *panickingProbeApplicationCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    exception.Panic(exception.NewError("the probe command exploded", nil, nil))

    return nil
}

func prepareSessionReaderOverAnOutage(serviceContainer containercontract.Container, httpRouter httpcontract.Router) {

    serviceContainer.MustOverrideProtectedInstance(
        session.ServiceSessionManager,
        session.NewManager(&loadFailingApplicationSessionStorage{}, session.ManagerConfig{Ttl: bound.Of(time.Hour)}),
        container.OverrideOptions{},
    )

    httpRouter.Handle(
        "/reads-the-session",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            if _, sessionErr := http.RequestSession(request); nil != sessionErr {
                return nil, sessionErr
            }

            return http.TextResponse(nethttp.StatusOK, "ok"), nil
        },
        http.RouteOptions{Methods: []string{nethttp.MethodGet}},
    )
}

type recordingCloseTransport struct {
    closed atomic.Bool
}

func (instance *recordingCloseTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *recordingCloseTransport) Receive(runtimeInstance containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return nil, nil
}

func (instance *recordingCloseTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *recordingCloseTransport) Nack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    return nil
}

func (instance *recordingCloseTransport) CloseWithContext(closeContext context.Context) error {
    instance.closed.Store(true)

    return nil
}

func refusalOf(t *testing.T, call func()) *exception.Error {
    t.Helper()

    var refusal *exception.Error
    func() {
        defer func() {
            refusal, _ = recover().(*exception.Error)
        }()

        call()
    }()

    return refusal
}

func registerSessionCollaborators(applicationInstance *Application) {
    applicationInstance.RegisterService(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return applicationInstance.configuration, nil
        },
        container.RegisterOptions{},
    )

    applicationInstance.RegisterService(
        clock.ServiceClock,
        func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return applicationInstance.kernel.Clock(), nil
        },
        container.RegisterOptions{},
    )
}

type scopedRequestProbe struct {
    value string
}

func serveSessionReader(t *testing.T, applicationInstance *Application) int {
    t.Helper()

    request := httptest.NewRequest(nethttp.MethodGet, "/reads-the-session", nil)
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})

    return serveTestRequest(t, applicationInstance, request).Code
}

type servingProbeApplicationCommand struct {
    ran        bool
    resolveErr error
}

func (instance *servingProbeApplicationCommand) Name() string {
    return "probe:serving"
}

func (instance *servingProbeApplicationCommand) Description() string {
    return "reports whether the configuration refuses a resolve while the command runs"
}

func (instance *servingProbeApplicationCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{}
}

func (instance *servingProbeApplicationCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    instance.ran = true

    configuration := config.ConfigMustFromResolver(runtimeInstance.Context(), runtimeInstance.Scope())
    instance.resolveErr = configuration.Resolve()

    return nil
}

func stringProvider(value string) func(resolver containercontract.Resolver) (string, error) {
    return func(resolver containercontract.Resolver) (string, error) {
        return value, nil
    }
}

type teardownOrderProbeBus struct{}

func (instance *teardownOrderProbeBus) Dispatch(runtimeInstance containercontract.Runtime, message any, options messagebuscontract.DispatchOptions) (messagebuscontract.Envelope, error) {
    return nil, nil
}

type testKernel struct {
    bootRuntime      containercontract.Runtime
    configuration    configcontract.Configuration
    serviceContainer containercontract.Container
    eventDispatcher  eventcontract.EventDispatcher
    httpRouter       httpcontract.Router
    clock            clockcontract.Clock
}

func (instance *testKernel) Environment() string {
    return config.EnvironmentDevelopment
}

func (instance *testKernel) DebugMode() bool {
    return true
}

func (instance *testKernel) ServiceContainer() containercontract.Container {
    return instance.serviceContainer
}

func (instance *testKernel) EventDispatcher() eventcontract.EventDispatcher {
    return instance.eventDispatcher
}

func (instance *testKernel) Config() configcontract.Configuration {
    return instance.configuration
}

func (instance *testKernel) BootRuntime() containercontract.Runtime {
    return instance.bootRuntime
}

func (instance *testKernel) InstallBootRuntime(token kernelseam.Token, bootRuntime containercontract.Runtime) {
    instance.bootRuntime = bootRuntime
}

func (instance *testKernel) HttpRouter() httpcontract.Router {
    return instance.httpRouter
}

func (instance *testKernel) Clock() clockcontract.Clock {
    return instance.clock
}

type unclaimedDoorMatcher struct{}

func (instance unclaimedDoorMatcher) Matches(request httpcontract.Request) bool { return true }

type answeringLoginHandler struct{}

func (instance answeringLoginHandler) Login(runtimeInstance containercontract.Runtime, request httpcontract.Request, input securitycontract.LoginInput) (*securitycontract.LoginResult, error) {
    return &securitycontract.LoginResult{Token: input.Token}, nil
}

type warningRecordingLogger struct {
    mutex    sync.Mutex
    warnings []string
}

func (instance *warningRecordingLogger) record(level loggingcontract.Level, message string) {
    if loggingcontract.LevelWarning != level {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.warnings = append(instance.warnings, message)
}

func (instance *warningRecordingLogger) warningsContaining(fragment string) []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    matches := make([]string, 0, len(instance.warnings))

    for _, warning := range instance.warnings {
        if true == strings.Contains(warning, fragment) {
            matches = append(matches, warning)
        }
    }

    return matches
}

func (instance *warningRecordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.record(level, message)
}

func (instance *warningRecordingLogger) Debug(message string, context loggingcontract.Context) {
}

func (instance *warningRecordingLogger) Info(message string, context loggingcontract.Context) {
}

func (instance *warningRecordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.record(loggingcontract.LevelWarning, message)
}

func (instance *warningRecordingLogger) Error(message string, context loggingcontract.Context) {
}

func (instance *warningRecordingLogger) Emergency(message string, context loggingcontract.Context) {
}

func (instance *warningRecordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *warningRecordingLogger) CauseChainDepth() int {
    return 8
}
