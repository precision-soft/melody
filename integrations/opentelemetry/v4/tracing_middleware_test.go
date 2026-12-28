package opentelemetry

import (
    "context"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "go.opentelemetry.io/otel/sdk/trace/tracetest"
    "go.opentelemetry.io/otel/trace"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "go.opentelemetry.io/otel/codes"
)

func TestTracingMiddleware_ANilTracerIsAnErrorAndNoPanic(t *testing.T) {
    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected no panic for a nil tracer, got %v", recovered)
        }
    }()

    if middleware, middlewareErr := NewTracingMiddleware(nil, TracingMiddlewareConfig{}); nil == middlewareErr || nil != middleware {
        t.Fatalf("expected a nil tracer refused with an error, got %v", middlewareErr)
    }
}

func TestTracingMiddleware_RecordsServerSpan(t *testing.T) {
    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
    tracer := provider.Tracer("melody-test")

    middleware := mustTracingMiddleware(tracer)

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(okHandler())

    if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one span, got %d", len(spans))
    }

    if false == strings.Contains(spans[0].Name(), nethttp.MethodGet) {
        t.Fatalf("unexpected span name: %s", spans[0].Name())
    }

    methodFound := false
    statusFound := false
    for _, attribute := range spans[0].Attributes() {
        if "http.request.method" == string(attribute.Key) && nethttp.MethodGet == attribute.Value.AsString() {
            methodFound = true
        }
        if "http.response.status_code" == string(attribute.Key) && 200 == int(attribute.Value.AsInt64()) {
            statusFound = true
        }
    }

    if false == methodFound || false == statusFound {
        t.Fatalf("expected method and status attributes on the span")
    }
}

func TestTracingMiddleware_ATypedNilResponseIsReadAsAbsentInsteadOfPanicking(t *testing.T) {
    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

    middleware := mustTracingMiddleware(provider.Tracer("melody-typed-nil-test"))

    typedNilHandler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        var response *typedNilProneResponse

        return response, nil
    }

    request, runtimeInstance := testRequestAndRuntime()

    if _, handlerErr := middleware(typedNilHandler)(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected the span to end cleanly over a typed-nil response, got %d spans", len(spans))
    }
}

func TestTracingMiddleware_RecordsTheClientStatusWhenTheHandlerReturnsAnHttpExceptionError(t *testing.T) {
    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
    tracer := provider.Tracer("melody-error-test")

    middleware := mustTracingMiddleware(tracer)

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, exception.NewHttpException(nethttp.StatusNotFound, "not found")
    })

    if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil == handlerErr {
        t.Fatalf("expected the error to propagate")
    }

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one span, got %d", len(spans))
    }

    statusCode := int64(-1)
    for _, attribute := range spans[0].Attributes() {
        if "http.response.status_code" == string(attribute.Key) {
            statusCode = attribute.Value.AsInt64()
        }
    }

    if 404 != statusCode {
        t.Fatalf("expected the span to carry the client-facing 404 rather than omitting the status on error, got %d", statusCode)
    }
}

func tracedHandlerSpan(t *testing.T, handlerErr error) sdktrace.ReadOnlySpan {
    t.Helper()

    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
    middleware := mustTracingMiddleware(provider.Tracer("melody-status-test"))

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, handlerErr
    })

    _, _ = handler(runtimeInstance, httptest.NewRecorder(), request)

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one span, got %d", len(spans))
    }

    return spans[0]
}

func TestTracingMiddleware_AHandledSubFiveHundredLeavesTheSpanStatusUnset(t *testing.T) {
    span := tracedHandlerSpan(t, exception.NewHttpException(nethttp.StatusNotFound, "not found"))

    if codes.Unset != span.Status().Code || 1 != len(span.Events()) {
        t.Fatalf("expected an unset status and the error recorded as one event, got %v with %d events", span.Status(), len(span.Events()))
    }
}

func TestTracingMiddleware_AServerErrorSetsTheSpanStatusToError(t *testing.T) {
    span := tracedHandlerSpan(t, errors.New("database is gone"))

    if codes.Error != span.Status().Code || "database is gone" != span.Status().Description {
        t.Fatalf("expected the error status carrying the message, got %v", span.Status())
    }
}

type tracingTypedNilError struct {
    message *string
}

func (instance *tracingTypedNilError) Error() string {
    return *instance.message
}

func TestTracingMiddleware_ATypedNilHandlerErrorIsASuccess(t *testing.T) {
    var typedNil *tracingTypedNilError

    span := tracedHandlerSpan(t, typedNil)

    if codes.Error == span.Status().Code || 0 != len(span.Events()) {
        t.Fatalf("expected the typed nil recorded as no error, got %v with %d events", span.Status(), len(span.Events()))
    }
}

func TestTracingMiddleware_RecordsTheStatusAHandlerCommitsDirectly(t *testing.T) {
    for name, scenario := range map[string]struct {
        handle   func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error)
        expected int64
    }{
        "a server error written directly": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                writer.WriteHeader(nethttp.StatusServiceUnavailable)

                return nil, nil
            },
            expected: nethttp.StatusServiceUnavailable,
        },
        "an implicit status on the first write": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                _, _ = writer.Write([]byte("payload"))

                return nil, nil
            },
            expected: nethttp.StatusOK,
        },
        "a flush": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                if flushErr := nethttp.NewResponseController(writer).Flush(); nil != flushErr {
                    t.Fatalf("flush: %v", flushErr)
                }

                return nil, nil
            },
            expected: nethttp.StatusOK,
        },
        "an early hint before the final status": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                writer.WriteHeader(nethttp.StatusEarlyHints)
                writer.WriteHeader(nethttp.StatusServiceUnavailable)

                return nil, nil
            },
            expected: nethttp.StatusServiceUnavailable,
        },
        "a response returned after a committed status": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                writer.WriteHeader(nethttp.StatusAccepted)

                return melodyhttp.TextResponse(nethttp.StatusInternalServerError, "unused"), nil
            },
            expected: nethttp.StatusAccepted,
        },
        "an error returned after a committed status": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                writer.WriteHeader(nethttp.StatusAccepted)

                return nil, errors.New("failed after the commit")
            },
            expected: nethttp.StatusAccepted,
        },
        "a copy through ReadFrom": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                if _, copyErr := writer.(io.ReaderFrom).ReadFrom(strings.NewReader("payload")); nil != copyErr {
                    t.Fatalf("read from: %v", copyErr)
                }

                return nil, nil
            },
            expected: nethttp.StatusOK,
        },
        "an upgrade": {
            handle: func(t *testing.T, writer nethttp.ResponseWriter) (httpcontract.Response, error) {
                if _, _, hijackErr := writer.(nethttp.Hijacker).Hijack(); nil != hijackErr {
                    t.Fatalf("hijack: %v", hijackErr)
                }

                return nil, nil
            },
            expected: nethttp.StatusSwitchingProtocols,
        },
    } {
        t.Run(name, func(t *testing.T) {
            spanRecorder := tracetest.NewSpanRecorder()
            provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
            request, runtimeInstance := testRequestAndRuntime()
            underlying := &streamingTestWriter{ResponseRecorder: httptest.NewRecorder()}

            handler := mustTracingMiddleware(provider.Tracer("direct-write"))(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                if deadlineErr := nethttp.NewResponseController(writer).SetWriteDeadline(time.Now().Add(time.Minute)); nil != deadlineErr {
                    t.Fatalf("set write deadline: %v", deadlineErr)
                }

                return scenario.handle(t, writer)
            })

            _, _ = handler(runtimeInstance, underlying, request)

            if false == underlying.deadlineSet {
                t.Fatal("the write deadline did not reach the writer behind the recorder")
            }

            spans := spanRecorder.Ended()
            if 1 != len(spans) {
                t.Fatalf("expected one span, got %d", len(spans))
            }

            recorded := int64(-1)
            for _, spanAttribute := range spans[0].Attributes() {
                if "http.response.status_code" == string(spanAttribute.Key) {
                    recorded = spanAttribute.Value.AsInt64()
                }
            }

            if scenario.expected != recorded {
                t.Fatalf("expected the span to carry %d, got %d", scenario.expected, recorded)
            }

            expectsError := nethttp.StatusInternalServerError <= scenario.expected || "an error returned after a committed status" == name
            if expectsError != (codes.Error == spans[0].Status().Code) {
                t.Fatalf("expected the span in error only for a server status or an answer cut short, got %v for %d", spans[0].Status().Code, scenario.expected)
            }
        })
    }
}

func TestTracingMiddleware_ASpanAlreadyInTheContextStaysTheParentOverATraceparentHeader(t *testing.T) {
    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
    tracer := provider.Tracer("melody-test")

    lifecycleContext, lifecycleSpan := tracer.Start(context.Background(), "lifecycle")

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRequest(lifecycleContext, serviceContainer.NewScope())

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/orders/42", nil)
    httpRequest.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
    request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{})

    if _, handlerErr := mustTracingMiddleware(tracer)(okHandler())(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    lifecycleSpan.End()

    spans := recorder.Ended()
    if 2 != len(spans) {
        t.Fatalf("expected the middleware span and the lifecycle span, got %d", len(spans))
    }

    if lifecycleSpan.SpanContext().SpanID() != spans[0].Parent().SpanID() {
        t.Fatalf("expected the middleware span to be the child of the span in the context, got parent %s", spans[0].Parent().SpanID())
    }
}

func tracedThroughMiddleware(t *testing.T, tracer trace.Tracer, config TracingMiddlewareConfig, httpRequest *nethttp.Request) {
    t.Helper()

    middleware, middlewareErr := NewTracingMiddleware(tracer, config)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    runtimeInstance := runtime.NewRequest(httpRequest.Context(), container.NewContainer(container.ContainerConfig{}).NewScope())
    request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{})

    if _, handlerErr := middleware(okHandler())(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }
}

func TestTracingMiddleware_AnUntrustedPeerStartsANewTraceTheSamplerDecides(t *testing.T) {
    for name, trustedProxyList := range map[string][]string{"no kernel": nil, "a kernel trusting another range": {"10.0.0.0/8"}} {
        neverTracer, neverRecorder := samplerTracer(sdktrace.ParentBased(sdktrace.NeverSample()))
        tracedThroughMiddleware(t, neverTracer, TracingMiddlewareConfig{}, clientTraceRequest(trustedProxyList))

        if 0 != len(neverRecorder.Ended()) {
            t.Fatalf("%s: expected the sampler to decide over the client's sampled flag, got %d spans", name, len(neverRecorder.Ended()))
        }

        alwaysTracer, alwaysRecorder := samplerTracer(sdktrace.AlwaysSample())
        tracedThroughMiddleware(t, alwaysTracer, TracingMiddlewareConfig{}, clientTraceRequest(trustedProxyList))

        spans := alwaysRecorder.Ended()
        if 1 != len(spans) || clientTraceId == spans[0].SpanContext().TraceID().String() || true == spans[0].Parent().IsValid() {
            t.Fatalf("%s: expected a new root span under a trace id of its own, got %v", name, spans)
        }
    }
}

func TestTracingMiddleware_ATrustedPeerKeepsTheClientsTrace(t *testing.T) {
    tracer, recorder := samplerTracer(sdktrace.ParentBased(sdktrace.NeverSample()))
    tracedThroughMiddleware(t, tracer, TracingMiddlewareConfig{}, clientTraceRequest([]string{httptestPeerRange}))

    spans := recorder.Ended()
    if 1 != len(spans) || clientTraceId != spans[0].SpanContext().TraceID().String() || "00f067aa0ba902b7" != spans[0].Parent().SpanID().String() {
        t.Fatalf("expected the remote span as the parent of a sampled span, got %v", spans)
    }
}

func TestTracingMiddleware_TheDoorBelievesEveryPeer(t *testing.T) {
    tracer, recorder := samplerTracer(sdktrace.ParentBased(sdktrace.NeverSample()))
    tracedThroughMiddleware(t, tracer, TracingMiddlewareConfig{InboundTraceContextTrusted: true}, clientTraceRequest(nil))

    spans := recorder.Ended()
    if 1 != len(spans) || clientTraceId != spans[0].SpanContext().TraceID().String() {
        t.Fatalf("expected the door to keep the client's trace, got %v", spans)
    }
}

func mustTracingMiddleware(tracer trace.Tracer) httpcontract.Middleware {
    middleware, middlewareErr := NewTracingMiddleware(tracer, TracingMiddlewareConfig{})
    if nil != middlewareErr {
        panic(middlewareErr)
    }

    return middleware
}

func TestTracingMiddleware_BehindADecoratorTheDoorGoesOnBoth(t *testing.T) {
    for _, currentCase := range []struct {
        name      string
        decorator bool
        expected  bool
    }{
        {"the middleware's door alone", false, false},
        {"the door on both", true, true},
    } {
        tracer, recorder := samplerTracer(sdktrace.AlwaysSample())

        decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{InboundTraceContextTrusted: currentCase.decorator})
        if nil != decoratorErr {
            t.Fatalf("decorator: %v", decoratorErr)
        }

        decorator(nethttp.HandlerFunc(func(_ nethttp.ResponseWriter, httpRequest *nethttp.Request) {
            tracedThroughMiddleware(t, tracer, TracingMiddlewareConfig{InboundTraceContextTrusted: true}, httpRequest)
        })).ServeHTTP(httptest.NewRecorder(), clientTraceRequest(nil))

        for _, span := range recorder.Ended() {
            if currentCase.expected != (clientTraceId == span.SpanContext().TraceID().String()) {
                t.Fatalf("%s: expected the client's trace kept %v, got %s", currentCase.name, currentCase.expected, span.SpanContext().TraceID())
            }
        }

        if 2 != len(recorder.Ended()) {
            t.Fatalf("%s: expected the decorator's span and the middleware's, got %d", currentCase.name, len(recorder.Ended()))
        }
    }
}

func TestTracingMiddleware_AnAbortAfterACommittedHeaderKeepsTheCommittedStatus(t *testing.T) {
    spanRecorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
    request, runtimeInstance := testRequestAndRuntime()

    handler := mustTracingMiddleware(provider.Tracer("committed-abort"))(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        writer.WriteHeader(nethttp.StatusOK)
        panic(nethttp.ErrAbortHandler)
    })

    func() {
        defer func() {
            if nethttp.ErrAbortHandler != recover() {
                t.Fatalf("expected the abort to travel on")
            }
        }()

        _, _ = handler(runtimeInstance, httptest.NewRecorder(), request)
    }()

    spans := spanRecorder.Ended()
    if 1 != len(spans) || "handler aborted the response" != spans[0].Status().Description {
        t.Fatalf("expected one span marked as an aborted response, got %d %v", len(spans), spans)
    }

    recordedStatus := int64(0)
    for _, attributeValue := range spans[0].Attributes() {
        if "http.response.status_code" == string(attributeValue.Key) {
            recordedStatus = attributeValue.Value.AsInt64()
        }
    }
    if int64(nethttp.StatusOK) != recordedStatus {
        t.Fatalf("expected the committed 200 recorded, got %d", recordedStatus)
    }
}

func TestTracingMiddleware_NamesTheRouteByItsMatchedPatternOrUnmatched(t *testing.T) {
    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
    middleware := mustTracingMiddleware(provider.Tracer("melody-test-route"))

    matchedRequest, runtimeInstance := testRequestAndRuntime()
    matchedRequest.Attributes().Set(melodyhttp.RouteAttributePattern, "/orders/:id")
    unmatchedRequest, _ := testRequestAndRuntime()

    for _, request := range []httpcontract.Request{matchedRequest, unmatchedRequest} {
        if _, handlerErr := middleware(okHandler())(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
            t.Fatalf("handler: %v", handlerErr)
        }
    }

    var routes []string
    for _, span := range recorder.Ended() {
        for _, spanAttribute := range span.Attributes() {
            if "http.route" == string(spanAttribute.Key) {
                routes = append(routes, spanAttribute.Value.AsString())
            }
        }
    }

    if 2 != len(routes) || "/orders/:id" != routes[0] || "unmatched" != routes[1] {
        t.Fatalf("expected the spans to carry the matched pattern then unmatched, never the raw path, got %v", routes)
    }
}

func TestTracingMiddleware_AClientThatLeftTheStreamLeavesTheStatusUnset(t *testing.T) {
    spanRecorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
    request, runtimeInstance := testRequestAndRuntime()
    requestContext, leave := context.WithCancel(context.Background())
    *request.HttpRequest() = *request.HttpRequest().WithContext(requestContext)

    handler := mustTracingMiddleware(provider.Tracer("client-left"))(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        writer.WriteHeader(nethttp.StatusOK)
        leave()

        return nil, requestContext.Err()
    })

    _, _ = handler(runtimeInstance, httptest.NewRecorder(), request)

    if status := spanRecorder.Ended()[0].Status(); codes.Unset != status.Code {
        t.Fatalf("expected the status unset, got %+v", status)
    }
}

func TestTracingMiddleware_AHandlerThatAnswersNothingCarriesTheNoContentItsClientReceives(t *testing.T) {
    recorder := tracetest.NewSpanRecorder()
    tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("melody-empty-test")

    request, runtimeInstance := testRequestAndRuntime()
    handler := mustTracingMiddleware(tracer)(func(containercontract.Runtime, nethttp.ResponseWriter, httpcontract.Request) (httpcontract.Response, error) {
        return nil, nil
    })
    if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    statusCode := int64(-1)
    for _, attribute := range recorder.Ended()[0].Attributes() {
        if "http.response.status_code" == string(attribute.Key) {
            statusCode = attribute.Value.AsInt64()
        }
    }

    if nethttp.StatusNoContent != statusCode {
        t.Fatalf("expected the span to carry 204, got %d", statusCode)
    }
}
