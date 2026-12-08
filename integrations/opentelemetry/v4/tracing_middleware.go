package opentelemetry

import (
    "errors"
    nethttp "net/http"

    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/codes"
    "go.opentelemetry.io/otel/propagation"
    "go.opentelemetry.io/otel/trace"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* TracingMiddlewareConfig configures NewTracingMiddleware; Propagator extracts the caller's trace context, W3C TraceContext when left out, from a direct peer the serving kernel's ForwardedHeadersPolicy trusts only, melodyhttp.RequestFromTrustedProxy; any other request starts a new trace the sampler decides; the trusted edge strips or overwrites the client's traceparent, tracestate and baggage. */
type TracingMiddlewareConfig struct {
    Propagator propagation.TextMapPropagator

    /* InboundTraceContextTrusted extracts the trace context of every peer, so a client chooses its trace id and its sampled flag; Go only, for a mesh that keeps no trusted proxy list. */
    InboundTraceContextTrusted bool
}

/* NewTracingMiddleware builds the middleware that opens a server span per handled request; a nil tracer is refused. */
func NewTracingMiddleware(tracer trace.Tracer, config TracingMiddlewareConfig) (httpcontract.Middleware, error) {
    if nil == tracer {
        return nil, exception.NewError("tracing middleware tracer is nil", nil, nil)
    }

    propagator := config.Propagator
    if nil == propagator {
        propagator = propagation.TraceContext{}
    }

    return func(next httpcontract.Handler) httpcontract.Handler {
        return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            httpRequest := request.HttpRequest()

            /* a span already in the context, the lifecycle span of the handler decorator, is the parent; extracting the headers over it would put the remote span in its place and make the two siblings */
            parentContext := runtimeInstance.Context()
            if false == trace.SpanContextFromContext(parentContext).IsValid() && (true == config.InboundTraceContextTrusted || true == melodyhttp.RequestFromTrustedProxy(httpRequest)) {
                parentContext = propagator.Extract(parentContext, propagation.HeaderCarrier(httpRequest.Header))
            }

            spanContext, span := tracer.Start(
                parentContext,
                spanName(request),
                trace.WithSpanKind(trace.SpanKindServer),
                trace.WithAttributes(
                    attribute.String("http.request.method", normalizedMethod(httpRequest.Method)),
                    attribute.String("http.route", routeLabel(request)),
                ),
            )
            defer span.End()

            /* the writer is recorded, so a status the handler commits directly — the streaming, proxy and upgrade shapes return no response — is the one the span carries */
            recorder := &statusRecordingResponseWriter{ResponseWriter: writer, statusCode: nethttp.StatusOK}

            defer func() {
                recovered := recover()
                if nil == recovered {
                    return
                }

                /* an abort after the header was committed cut a response the client received under that status, as the decorator records it */
                if nethttp.ErrAbortHandler == recovered && true == recorder.wroteHeader {
                    span.SetAttributes(attribute.Int("http.response.status_code", recorder.observedStatusCode()))
                    span.SetStatus(codes.Error, "handler aborted the response")
                } else {
                    span.SetStatus(codes.Error, "handler panicked")
                }
                panic(recovered)
            }()

            tracedRuntime := runtime.WithContext(runtimeInstance, spanContext)

            response, handlerErr := next(tracedRuntime, recorder, request)

            statusKnown := true == recorder.wroteHeader || nil != handlerErr || false == exception.IsNil(response)
            statusCode := completedStatusCode(handlerErr, response, recorder)

            if true == statusKnown {
                span.SetAttributes(attribute.Int("http.response.status_code", statusCode))
            }

            message := ""
            if nil != handlerErr {
                /* the message is read through the exception package, under the recover its readers carry, because the error is the handler's own value and a typed nil of a pointer type answers Error() with a panic this middleware would then charge to itself */
                renderedMessage, isRendered := exception.LogContext(handlerErr, exception.LogContextOptions{})["error"].(string)
                message = renderedMessage
                if false == isRendered {
                    message = "the handler error could not be rendered"
                }

                recordSpanError(span, handlerErr, message)
            }

            /* a server span is in error for a failure of the server, read on the status the client receives: a deliberate sub-500 the handler answered — a 404, a 422 — is the client's, and a handler error after a committed success keeps the success while the error stays recorded as an event */
            if true == statusKnown && nethttp.StatusInternalServerError <= statusCode {
                description := nethttp.StatusText(statusCode)
                if nil != handlerErr {
                    description = message
                }

                span.SetStatus(codes.Error, description)
            }

            return response, handlerErr
        }
    }, nil
}

/* recordSpanError records the handler error as the span's exception event, and records its rendered message instead when the recording itself panics — the sdk asks the error for its text, which a typed nil cannot give */
func recordSpanError(span trace.Span, handlerErr error, message string) {
    defer func() {
        if nil != recover() {
            span.RecordError(errors.New(message))
        }
    }()

    span.RecordError(handlerErr)
}

func spanName(request httpcontract.Request) string {
    return normalizedMethod(request.HttpRequest().Method) + " " + routeLabel(request)
}
