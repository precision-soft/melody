package opentelemetry

import (
    "bufio"
    "io"
    "net"
    nethttp "net/http"
    "time"

    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/codes"
    "go.opentelemetry.io/otel/metric"
    "go.opentelemetry.io/otel/propagation"
    "go.opentelemetry.io/otel/trace"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
)

/* LifecycleDurationMetricName is the histogram a handler decorator built with HandlerDecoratorConfig.Meter records each request on, short-circuited ones included. */
const LifecycleDurationMetricName = "melody.http.server.lifecycle.duration"

/* HandlerDecoratorConfig configures NewHandlerDecorator; Propagator is W3C TraceContext when left out. */
type HandlerDecoratorConfig struct {
    /* Propagator extracts the caller's trace context, from a direct peer the serving kernel's ForwardedHeadersPolicy trusts only, melodyhttp.RequestFromTrustedProxy; any other request starts a new trace the sampler decides. The trusted edge strips or overwrites the client's traceparent, tracestate and baggage. */
    Propagator propagation.TextMapPropagator

    /* InboundTraceContextTrusted extracts the trace context of every peer, so a client chooses its trace id and its sampled flag; Go only, for a mesh that keeps no trusted proxy list. */
    InboundTraceContextTrusted bool

    /* Meter is optional: when set, every request, short-circuited ones included, is timed on the melody.http.server.lifecycle.duration histogram, in seconds, distinct from the middleware's handled-request histogram so routed requests are not double-counted. */
    Meter metric.Meter

    /* DurationBoundaries are the lifecycle histogram's bucket boundaries in seconds, DefaultDurationBoundaries() when nil; an empty list, or a list set without Meter, is refused. */
    DurationBoundaries []float64

    /* RawPathRecorded puts the request's raw url.path on the lifecycle span next to the route pattern; off by default, because a path segment can be a secret (a password reset token, a signed link) the tracing backend would then store. */
    RawPathRecorded bool
}

/* NewHandlerDecorator wraps the whole handler the http kernel produces, so security denials, listener-written responses and the panic path still produce a span; a nil tracer is refused. */
func NewHandlerDecorator(tracer trace.Tracer, config HandlerDecoratorConfig) (applicationcontract.HttpHandlerDecorator, error) {
    if nil == tracer {
        return nil, exception.NewError("handler decorator tracer is nil", nil, nil)
    }

    if nil == config.Meter && nil != config.DurationBoundaries {
        return nil, exception.NewError("HandlerDecoratorConfig.DurationBoundaries is set without HandlerDecoratorConfig.Meter: the lifecycle histogram is built only with a meter", nil, nil)
    }

    if nil != config.DurationBoundaries && 0 == len(config.DurationBoundaries) {
        return nil, exception.NewError("HandlerDecoratorConfig.DurationBoundaries is empty: leave it nil for DefaultDurationBoundaries()", nil, nil)
    }

    propagator := config.Propagator
    if nil == propagator {
        propagator = propagation.TraceContext{}
    }

    var requestDuration metric.Float64Histogram

    if nil != config.Meter {
        histogram, histogramErr := newDurationHistogram(config.Meter, LifecycleDurationMetricName, "duration of http requests observed at the lifecycle seam, including short-circuited ones", config.DurationBoundaries)
        if nil != histogramErr {
            return nil, exception.NewError("could not create the lifecycle duration histogram", nil, histogramErr)
        }

        requestDuration = histogram
    }

    return func(next nethttp.Handler) nethttp.Handler {
        return nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
            parentContext := request.Context()
            if true == config.InboundTraceContextTrusted || true == melodyhttp.RequestFromTrustedProxy(request) {
                parentContext = propagator.Extract(parentContext, propagation.HeaderCarrier(request.Header))
            }

            startAttributes := []attribute.KeyValue{attribute.String("http.request.method", normalizedMethod(request.Method))}
            if true == config.RawPathRecorded {
                startAttributes = append(startAttributes, attribute.String("url.path", request.URL.Path))
            }

            /* the route is not resolved yet at this seam, so the span starts named by the method alone, the OTel convention for an unmatched route, and takes the pattern the kernel records once it matched one */
            spanContext, span := tracer.Start(
                parentContext,
                normalizedMethod(request.Method),
                trace.WithSpanKind(trace.SpanKindServer),
                trace.WithAttributes(startAttributes...),
            )
            defer span.End()

            spanContext, routeRecorder := melodyhttp.WithMatchedRouteRecorder(spanContext)

            recorder := &statusRecordingResponseWriter{ResponseWriter: writer, statusCode: nethttp.StatusOK}
            startedAt := time.Now()

            defer func() {
                recoveredValue := recover()

                statusCode := recorder.observedStatusCode()

                if routePattern := routeRecorder.Pattern(); "" != routePattern {
                    span.SetName(normalizedMethod(request.Method) + " " + routePattern)
                    span.SetAttributes(attribute.String("http.route", routePattern))
                }

                /* an abort after the header was committed cuts a response the client already received under its status, so that status is the one recorded */
                abortedCommitted := nethttp.ErrAbortHandler == recoveredValue && true == recorder.wroteHeader
                if true == abortedCommitted {
                    span.SetStatus(codes.Error, "handler aborted the response")
                } else if nil != recoveredValue {
                    statusCode = nethttp.StatusInternalServerError
                    span.SetStatus(codes.Error, "handler panicked")
                }

                span.SetAttributes(attribute.Int("http.response.status_code", statusCode))
                if nil == recoveredValue && nethttp.StatusInternalServerError <= statusCode {
                    span.SetStatus(codes.Error, nethttp.StatusText(statusCode))
                }

                if nil != requestDuration {
                    attributes := metric.WithAttributes(
                        attribute.String("http.request.method", normalizedMethod(request.Method)),
                        attribute.String("url.scheme", urlScheme(request)),
                        attribute.Int("http.response.status_code", statusCode),
                    )

                    requestDuration.Record(spanContext, time.Since(startedAt).Seconds(), attributes)
                }

                if nil != recoveredValue {
                    panic(recoveredValue)
                }
            }()

            next.ServeHTTP(recorder, request.WithContext(spanContext))
        })
    }, nil
}

/* carries its own Flush and Hijack: a flush reaching the connection through Unwrap alone would leave the commit unrecorded */
type statusRecordingResponseWriter struct {
    nethttp.ResponseWriter
    statusCode  int
    wroteHeader bool
    hijacked    bool
}

/* WriteHeader records the first final status: an informational 1xx header other than 101 (103 Early Hints) is forwarded without being recorded, since net/http sends it ahead of the final header the handler still writes. */
func (instance *statusRecordingResponseWriter) WriteHeader(statusCode int) {
    if false == instance.wroteHeader && (nethttp.StatusOK <= statusCode || nethttp.StatusSwitchingProtocols == statusCode) {
        instance.statusCode = statusCode
        instance.wroteHeader = true
    }

    instance.ResponseWriter.WriteHeader(statusCode)
}

func (instance *statusRecordingResponseWriter) Write(payload []byte) (int, error) {
    instance.wroteHeader = true

    return instance.ResponseWriter.Write(payload)
}

/* a flush that reached a flusher commits the header even when it fails */
func (instance *statusRecordingResponseWriter) Flush() {
    _ = instance.FlushError()
}

/* FlushError answers the connection's flush error, which a ResponseController reads ahead of Flush, so a caller above the decorator still learns a frame never left. */
func (instance *statusRecordingResponseWriter) FlushError() error {
    flushErr := nethttp.NewResponseController(instance.ResponseWriter).Flush()
    if false == exception.ChainIs(flushErr, nethttp.ErrNotSupported) {
        instance.wroteHeader = true
    }

    return flushErr
}

func (instance *statusRecordingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    /* through http.ResponseController for the reason Flush gives: a wrapper between this one and the connection that forwards Unwrap alone still reaches the hijacker behind it */
    connection, readWriter, hijackErr := nethttp.NewResponseController(instance.ResponseWriter).Hijack()
    if true == exception.ChainIs(hijackErr, nethttp.ErrNotSupported) {
        return nil, nil, exception.NewError("the underlying response writer does not support hijacking", nil, nil)
    }
    if nil == hijackErr {
        instance.hijacked = true
        instance.wroteHeader = true
    }

    return connection, readWriter, hijackErr
}

/* ReadFrom is forwarded so the wrapper keeps satisfying io.ReaderFrom, preserving the underlying writer's sendfile fast path for file responses. */
func (instance *statusRecordingResponseWriter) ReadFrom(reader io.Reader) (int64, error) {
    instance.wroteHeader = true

    return io.Copy(instance.ResponseWriter, reader)
}

/* a hijacked connection is not recorded as the default 200, which would put an hours-long connection in the request duration series */
func (instance *statusRecordingResponseWriter) observedStatusCode() int {
    if true == instance.hijacked {
        return nethttp.StatusSwitchingProtocols
    }

    return instance.statusCode
}

/* Unwrap exposes the underlying writer so http.ResponseController can reach its flush/hijack/deadline support through the wrapper, mirroring the http kernel's recording writer. */
func (instance *statusRecordingResponseWriter) Unwrap() nethttp.ResponseWriter {
    return instance.ResponseWriter
}

var _ nethttp.Flusher = (*statusRecordingResponseWriter)(nil)
var _ nethttp.Hijacker = (*statusRecordingResponseWriter)(nil)
var _ io.ReaderFrom = (*statusRecordingResponseWriter)(nil)
