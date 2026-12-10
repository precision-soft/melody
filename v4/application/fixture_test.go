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
    "testing"
    "testing/fstest"
    "time"

    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/security"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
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

    manager := session.SessionMustFromResolver(t.Context(), kernelInstance.ServiceContainer())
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
