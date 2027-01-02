package opentelemetry

import (
    "bufio"
    "context"
    "net"
    nethttp "net/http"
    "net/http/httptest"
    "testing"
    "time"

    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "go.opentelemetry.io/otel/sdk/trace/tracetest"
    "go.opentelemetry.io/otel/trace"

    "github.com/precision-soft/melody/v3/clock"
    "github.com/precision-soft/melody/v3/config"
    configcontract "github.com/precision-soft/melody/v3/config/contract"
    "github.com/precision-soft/melody/v3/container"
    containercontract "github.com/precision-soft/melody/v3/container/contract"
    "github.com/precision-soft/melody/v3/event"
    eventcontract "github.com/precision-soft/melody/v3/event/contract"
    melodyhttp "github.com/precision-soft/melody/v3/http"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    "github.com/precision-soft/melody/v3/logging"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
    "github.com/precision-soft/melody/v3/runtime"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    "github.com/precision-soft/melody/v3/session"
    sessioncontract "github.com/precision-soft/melody/v3/session/contract"
)

func testRequestAndRuntime() (httpcontract.Request, runtimecontract.Runtime) {
    serviceContainer := container.NewContainer()
    runtimeInstance := runtime.New(context.Background(), serviceContainer.NewScope(), serviceContainer)

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/orders/42", nil)
    request := melodyhttp.NewRequest(httpRequest, nil, runtimeInstance, nil)

    return request, runtimeInstance
}

func okHandler() httpcontract.Handler {
    return func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]any{"ok": true})
    }
}

/* streamingTestWriter is a writer that can take a write deadline and be hijacked, so a test can require the recording writer to leave both reachable to the handler behind it */
type streamingTestWriter struct {
    *httptest.ResponseRecorder
    deadlineSet bool
    hijacked    bool
}

func (instance *streamingTestWriter) SetWriteDeadline(deadline time.Time) error {
    instance.deadlineSet = true

    return nil
}

func (instance *streamingTestWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    instance.hijacked = true

    return nil, nil, nil
}

func newDecoratorTestTracer(t *testing.T) (trace.Tracer, *tracetest.SpanRecorder) {
    t.Helper()

    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

    return provider.Tracer("melody-test"), recorder
}

type mapEnvironmentSource struct {
    values map[string]string
}

func (instance *mapEnvironmentSource) Load() (map[string]string, error) {
    copied := make(map[string]string, len(instance.values))
    for key, value := range instance.values {
        copied[key] = value
    }

    return copied, nil
}

func newKernelTestContainer() containercontract.Container {
    serviceContainer := container.NewContainer()

    serviceContainer.MustRegister(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logging.NewNopLogger(), nil
    })

    serviceContainer.MustRegister(config.ServiceConfig, func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
        environment, environmentErr := config.NewEnvironment(&mapEnvironmentSource{values: map[string]string{config.EnvKey: config.EnvDevelopment}})
        if nil != environmentErr {
            return nil, environmentErr
        }

        return config.NewConfiguration(environment, "/tmp/melody")
    })

    serviceContainer.MustRegister(session.ServiceSessionManager, func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
        return session.NewManager(session.NewInMemoryStorage(), 30*time.Minute), nil
    })

    serviceContainer.MustRegister(event.ServiceEventDispatcher, func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
        return event.NewEventDispatcher(clock.NewSystemClock()), nil
    })

    return serviceContainer
}
