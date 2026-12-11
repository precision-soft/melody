package middleware

import (
    "context"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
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
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type rateLimitKernelEnvironmentSource struct{}

func (instance *rateLimitKernelEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return map[string]string{config.EnvironmentNameKey: config.EnvironmentProduction, config.SecretKey: "0123456789abcdef0123456789abcdef"}, nil
}

func servedRateLimitKernel(t *testing.T, configure func(router *http.Router, dispatcher eventcontract.EventDispatcher)) nethttp.Handler {
    t.Helper()

    return servedRateLimitKernelWith(t, http.KernelConfig{}, configure)
}

func servedRateLimitKernelWith(t *testing.T, kernelConfig http.KernelConfig, configure func(router *http.Router, dispatcher eventcontract.EventDispatcher)) nethttp.Handler {
    t.Helper()

    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    router := http.NewRouter()
    configure(router, dispatcher)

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
            environment, environmentErr := config.NewEnvironment(context.Background(), &rateLimitKernelEnvironmentSource{})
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
            return session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{}), nil
        },
        container.RegisterOptions{},
    )
    serviceContainer.MustRegister(
        event.ServiceEventDispatcher,
        func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
            return dispatcher, nil
        },
        container.RegisterOptions{},
    )

    return http.NewKernel(router, kernelConfig).ServeHttp(serviceContainer)
}

func rateLimitTestRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

func allowedBy(limiter httpcontract.RateLimiter, key string) bool {
    decision, _ := limiter.Allow(rateLimitTestRuntime(), key, httpcontract.AllowOptions{})

    return decision.Allowed
}

func windowOf(limiter httpcontract.RateLimiter, key string) httpcontract.RefundOptions {
    decision, _ := limiter.Allow(rateLimitTestRuntime(), key, httpcontract.AllowOptions{})

    return httpcontract.RefundOptions{Window: decision.Window}
}

func resetBy(limiter httpcontract.RateLimiter, key string) {
    _ = limiter.Reset(rateLimitTestRuntime(), key)
}

func assertPanicsNamingField(t *testing.T, callback func(), expectedMessage string, field string) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic with the refusal %q", expectedMessage)
        }

        var refusal *exception.Error
        if false == errors.As(recoveredErr, &refusal) {
            t.Fatalf("expected the refusal %q, got %v", expectedMessage, recoveredErr)
        }

        if expectedMessage != refusal.Message() {
            t.Fatalf("expected the message %q, got %q", expectedMessage, refusal.Message())
        }

        if field != refusal.Context()["field"] {
            t.Fatalf("expected the refusal to name %q, got %v", field, refusal.Context()["field"])
        }
    }()

    callback()
}

func assertPanicsNamingArgument(t *testing.T, callback func(), expectedMessage string, argument string, door string) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic with the refusal %q", expectedMessage)
        }

        var refusal *exception.Error
        if false == errors.As(recoveredErr, &refusal) {
            t.Fatalf("expected the refusal %q, got %v", expectedMessage, recoveredErr)
        }

        if expectedMessage != refusal.Message() {
            t.Fatalf("expected the message %q, got %q", expectedMessage, refusal.Message())
        }

        if argument != refusal.Context()["argument"] || door != refusal.Context()["door"] {
            t.Fatalf("expected the refusal to name the argument %q on %q, got %v", argument, door, refusal.Context())
        }
    }()

    callback()
}

func assertPanicsNamingContextKey(t *testing.T, callback func(), expectedMessage string, key string, value string) {
    t.Helper()

    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatalf("expected a panic %q naming %s %q", expectedMessage, key, value)
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected an error panic, got %T", recovered)
        }

        var melodyErr *exception.Error
        if false == errors.As(recoveredErr, &melodyErr) {
            t.Fatalf("expected a melody error, got %T", recoveredErr)
        }

        if expectedMessage != melodyErr.Message() || value != melodyErr.Context()[key] {
            t.Fatalf("expected %q naming %s %q, got %q %v", expectedMessage, key, value, melodyErr.Message(), melodyErr.Context())
        }
    }()

    callback()
}

type copyingHeadersResponse struct {
    headers nethttp.Header
    body    io.Reader
}

func (instance *copyingHeadersResponse) StatusCode() int { return nethttp.StatusOK }

func (instance *copyingHeadersResponse) SetStatusCode(statusCode int) {}

func (instance *copyingHeadersResponse) Headers() nethttp.Header { return instance.headers.Clone() }

func (instance *copyingHeadersResponse) SetHeaders(headers nethttp.Header) { instance.headers = headers }

func (instance *copyingHeadersResponse) BodyReader() io.Reader { return instance.body }

func (instance *copyingHeadersResponse) SetBodyReader(reader io.Reader) { instance.body = reader }

type cancellingRuntimeLimiter struct{}

func (instance *cancellingRuntimeLimiter) Allow(runtimeInstance containercontract.Runtime, key string, _ httpcontract.AllowOptions) (httpcontract.RateLimitDecision, error) {
    return httpcontract.RateLimitDecision{Allowed: true}, context.Canceled
}

func (instance *cancellingRuntimeLimiter) Reset(runtimeInstance containercontract.Runtime, key string) error {
    return nil
}

func (instance *cancellingRuntimeLimiter) Refund(runtimeInstance containercontract.Runtime, key string, units int, options httpcontract.RefundOptions) error {
    return nil
}

type fakeRuntimeRateLimiter struct {
    allowCalls   int
    allowed      bool
    retryAfter   time.Duration
    err          error
    seenRuntime  containercontract.Runtime
}

func (instance *fakeRuntimeRateLimiter) Allow(runtimeInstance containercontract.Runtime, key string, _ httpcontract.AllowOptions) (httpcontract.RateLimitDecision, error) {
    instance.allowCalls++
    instance.seenRuntime = runtimeInstance

    return httpcontract.RateLimitDecision{Allowed: instance.allowed, RetryAfter: instance.retryAfter, Limit: 1}, instance.err
}

func (instance *fakeRuntimeRateLimiter) Reset(runtimeInstance containercontract.Runtime, key string) error {
    return nil
}

func (instance *fakeRuntimeRateLimiter) Refund(runtimeInstance containercontract.Runtime, key string, units int, options httpcontract.RefundOptions) error {
    return nil
}

func forwardedRequest(remoteAddr string, forwardedFor string) httpcontract.Request {
    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.RemoteAddr = remoteAddr
    if "" != forwardedFor {
        request.Header.Set("X-Forwarded-For", forwardedFor)
    }

    return testhelper.NewHttpTestRequestFromHttpRequest(request)
}

func newRateLimitListenerTestRequestEvent(runtimeInstance containercontract.Runtime) *http.KernelRequestEvent {
    request := httptest.NewRequest(nethttp.MethodPost, "/api/item", nil)
    request.RemoteAddr = "203.0.113.7:4711"

    return http.NewKernelRequestEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request))
}

func newRateLimitListenerTestRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope)
}

func newStaticTestRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope)
}

type rateLimitCaptureLogger struct {
    loggingcontract.Logger
    warningCalls int
    errorCalls   int
    lastContext  loggingcontract.Context
}

func (instance *rateLimitCaptureLogger) Warning(message string, context loggingcontract.Context) {
    instance.warningCalls++
    instance.lastContext = context
}

func (instance *rateLimitCaptureLogger) Error(message string, context loggingcontract.Context) {
    instance.errorCalls++
}

func securityHeadersRequest(scheme string, protection *httpcontract.RouteProtectionConfig) httpcontract.Request {
    request := testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/page", nil))

    if "" != scheme {
        request.Attributes().Set(http.RequestAttributeScheme, scheme)
    }

    if nil != protection {
        request.Attributes().Set(http.RouteAttributeProtection, *protection)
    }

    return request
}

func trustingPolicy(trustedProxies ...string) httpcontract.ForwardedHeadersPolicy {
    return httpcontract.ForwardedHeadersPolicy{
        TrustForwardedHeaders: true,
        TrustedProxyList:      trustedProxies,
    }
}
