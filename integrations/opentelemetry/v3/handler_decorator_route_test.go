package opentelemetry

import (
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "sync"
    "testing"
    "time"

    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/sdk/trace/tracetest"

    "github.com/precision-soft/melody/v3/clock"
    "github.com/precision-soft/melody/v3/config"
    configcontract "github.com/precision-soft/melody/v3/config/contract"
    "github.com/precision-soft/melody/v3/container"
    containercontract "github.com/precision-soft/melody/v3/container/contract"
    "github.com/precision-soft/melody/v3/event"
    eventcontract "github.com/precision-soft/melody/v3/event/contract"
    melodyhttp "github.com/precision-soft/melody/v3/http"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    kernelcontract "github.com/precision-soft/melody/v3/kernel/contract"
    "github.com/precision-soft/melody/v3/logging"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    "github.com/precision-soft/melody/v3/session"
    sessioncontract "github.com/precision-soft/melody/v3/session/contract"
)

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

func newRouteTestRouter() *melodyhttp.Router {
    router := melodyhttp.NewRouter()
    router.Handle(
        nethttp.MethodGet,
        "/reset/:token",
        func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return melodyhttp.TextResponse(nethttp.StatusOK, "handler"), nil
        },
    )

    return router
}

type routeSpanCase struct {
    method                string
    target                string
    rawPathRecorded       bool
    answerInKernelRequest bool
    panicAfterKernel      bool
}

func serveThroughDecoratedKernel(t *testing.T, testCase routeSpanCase) tracetest.SpanStubs {
    t.Helper()

    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(HandlerDecoratorConfig{Tracer: tracer, RawPathRecorded: testCase.rawPathRecorded})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    serviceContainer := newKernelTestContainer()

    if true == testCase.answerInKernelRequest {
        dispatcher := event.EventDispatcherMustFromContainer(serviceContainer)
        dispatcher.AddListener(
            kernelcontract.EventKernelRequest,
            func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
                eventValue.Payload().(*melodyhttp.KernelRequestEvent).SetResponse(melodyhttp.JsonErrorResponse(nethttp.StatusForbidden, "refused"))

                return nil
            },
            50,
        )
    }

    var inner nethttp.Handler = melodyhttp.NewKernel(newRouteTestRouter()).ServeHttp(serviceContainer)
    if true == testCase.panicAfterKernel {
        kernelHandler := inner
        inner = nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
            kernelHandler.ServeHTTP(writer, request)
            panic("after the kernel")
        })
    }

    func() {
        defer func() {
            recoveredValue := recover()
            if true == testCase.panicAfterKernel && nil == recoveredValue {
                t.Fatalf("expected the decorator to re-raise the panic")
            }
        }()

        decorator(inner).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(testCase.method, testCase.target, nil))
    }()

    spans := tracetest.SpanStubsFromReadOnlySpans(recorder.Ended())
    if 1 != len(spans) {
        t.Fatalf("expected one lifecycle span, got %d", len(spans))
    }

    return spans
}

func spanAttributeValue(attributes []attribute.KeyValue, key string) (string, bool) {
    for _, spanAttribute := range attributes {
        if key == string(spanAttribute.Key) {
            return spanAttribute.Value.Emit(), true
        }
    }

    return "", false
}

func assertRouteSpan(t *testing.T, name string, span tracetest.SpanStub, expectedName string, expectedRoute string, expectedPath string) {
    t.Helper()

    if expectedName != span.Name {
        t.Fatalf("%s: expected the span name %q, got %q", name, expectedName, span.Name)
    }

    route, hasRoute := spanAttributeValue(span.Attributes, "http.route")
    if ("" != expectedRoute) != hasRoute || expectedRoute != route {
        t.Fatalf("%s: expected http.route %q, got %q (present %v)", name, expectedRoute, route, hasRoute)
    }

    path, hasPath := spanAttributeValue(span.Attributes, "url.path")
    if ("" != expectedPath) != hasPath || expectedPath != path {
        t.Fatalf("%s: expected url.path %q, got %q (present %v)", name, expectedPath, path, hasPath)
    }

    if "" != expectedPath {
        return
    }

    if true == strings.Contains(span.Name, "SECRET-TOKEN") {
        t.Fatalf("%s: the span name %q carries the secret segment", name, span.Name)
    }

    for _, spanAttribute := range span.Attributes {
        if true == strings.Contains(spanAttribute.Value.Emit(), "SECRET-TOKEN") {
            t.Fatalf("%s: the attribute %s carries the secret segment", name, spanAttribute.Key)
        }
    }
}

func TestHandlerDecorator_TheLifecycleSpanCarriesTheRoutePatternAndNotTheRawPath(t *testing.T) {
    for _, testCase := range []struct {
        name          string
        routeSpanCase routeSpanCase
        expectedName  string
        expectedRoute string
        expectedPath  string
    }{
        {"a matched route", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN"}, "GET /reset/:token", "/reset/:token", ""},
        {"a head served by the get route", routeSpanCase{method: nethttp.MethodHead, target: "/reset/SECRET-TOKEN"}, "HEAD /reset/:token", "/reset/:token", ""},
        {"a request a kernel.request listener answers", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN", answerInKernelRequest: true}, "GET /reset/:token", "/reset/:token", ""},
        {"a path no route claims", routeSpanCase{method: nethttp.MethodGet, target: "/elsewhere/SECRET-TOKEN"}, "GET", "", ""},
        {"a panic after the kernel returned", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN", panicAfterKernel: true}, "GET /reset/:token", "/reset/:token", ""},
        {"a method the route does not answer", routeSpanCase{method: nethttp.MethodPost, target: "/reset/SECRET-TOKEN"}, "POST", "", ""},
        {"an automatically answered options", routeSpanCase{method: nethttp.MethodOptions, target: "/reset/SECRET-TOKEN"}, "OPTIONS", "", ""},
        {"a query stays out", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN?signature=SECRET-TOKEN"}, "GET /reset/:token", "/reset/:token", ""},
        {"the raw path door on a path no route claims", routeSpanCase{method: nethttp.MethodGet, target: "/elsewhere/SECRET-TOKEN", rawPathRecorded: true}, "GET", "", "/elsewhere/SECRET-TOKEN"},
        {"the raw path door", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN", rawPathRecorded: true}, "GET /reset/:token", "/reset/:token", "/reset/SECRET-TOKEN"},
    } {
        spans := serveThroughDecoratedKernel(t, testCase.routeSpanCase)

        assertRouteSpan(t, testCase.name, spans[0], testCase.expectedName, testCase.expectedRoute, testCase.expectedPath)
    }
}

func TestHandlerDecorator_NestedDecoratorsBothNameTheirSpanByTheRoute(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(HandlerDecoratorConfig{Tracer: tracer})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    kernelHandler := melodyhttp.NewKernel(newRouteTestRouter()).ServeHttp(newKernelTestContainer())

    decorator(decorator(kernelHandler)).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/reset/SECRET-TOKEN", nil))

    spans := tracetest.SpanStubsFromReadOnlySpans(recorder.Ended())
    if 2 != len(spans) {
        t.Fatalf("expected two lifecycle spans, got %d", len(spans))
    }

    for _, span := range spans {
        assertRouteSpan(t, "nested", span, "GET /reset/:token", "/reset/:token", "")
    }
}

func TestHandlerDecorator_AKernelServedOnAnotherGoroutineIsReadWithoutARace(t *testing.T) {
    tracer, _ := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(HandlerDecoratorConfig{Tracer: tracer})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    kernelHandler := melodyhttp.NewKernel(newRouteTestRouter()).ServeHttp(newKernelTestContainer())
    handler := decorator(nethttp.TimeoutHandler(kernelHandler, time.Nanosecond, "timeout"))

    var waitGroup sync.WaitGroup
    for range 50 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/reset/SECRET-TOKEN", nil))
        }()
    }
    waitGroup.Wait()
}
