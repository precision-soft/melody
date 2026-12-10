package opentelemetry

import (
    "context"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"

    sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

func TestNewPrometheusMetrics_TheMeterRecordsIntoWhatTheHandlerServes(t *testing.T) {
    prometheusMetrics, metricsErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "example"})
    if nil != metricsErr {
        t.Fatalf("unexpected error: %v", metricsErr)
    }

    counter, counterErr := prometheusMetrics.Meter().Int64Counter("example_requests")
    if nil != counterErr {
        t.Fatalf("unexpected error: %v", counterErr)
    }

    counter.Add(context.Background(), 1)

    recorder := httptest.NewRecorder()
    prometheusMetrics.Handler().ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/metrics", nil))

    if false == strings.Contains(recorder.Body.String(), "example_requests") {
        t.Fatalf("expected the handler to serve the recorded counter, got %q", recorder.Body.String())
    }
}

func TestPrometheusMetrics_CloseShutsTheProviderDownAndASecondCloseAnswersNil(t *testing.T) {
    prometheusMetrics, metricsErr := NewPrometheusMetrics(PrometheusConfig{})
    if nil != metricsErr {
        t.Fatalf("unexpected error: %v", metricsErr)
    }

    if closeErr := prometheusMetrics.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if shutdownErr := prometheusMetrics.provider.Shutdown(context.Background()); nil == shutdownErr {
        t.Fatal("expected the provider already shut down")
    }

    if closeErr := prometheusMetrics.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected a second close to answer nil, got %v", closeErr)
    }
}

func TestPrometheusMetrics_ADoneCloseContextIsAnsweredItsErrorAndLeavesTheProviderOpen(t *testing.T) {
    prometheusMetrics, metricsErr := NewPrometheusMetrics(PrometheusConfig{})
    if nil != metricsErr {
        t.Fatalf("unexpected error: %v", metricsErr)
    }

    doneContext, cancel := context.WithCancel(context.Background())
    cancel()

    if closeErr := prometheusMetrics.CloseWithContext(doneContext); nil == closeErr || false == strings.Contains(closeErr.Error(), "already done") {
        t.Fatalf("expected the done context's refusal, got %v", closeErr)
    }

    counter, counterErr := prometheusMetrics.Meter().Int64Counter("left_open_probe")
    if nil != counterErr {
        t.Fatalf("counter: %v", counterErr)
    }
    counter.Add(context.Background(), 1)

    families, gatherErr := prometheusMetrics.registry.Gather()
    exported := false
    for _, family := range families {
        exported = exported || strings.HasPrefix(family.GetName(), "left_open_probe")
    }

    if nil != gatherErr || false == exported {
        t.Fatalf("expected the refused close to leave the provider recording, got %v exported=%v", gatherErr, exported)
    }

    if closeErr := prometheusMetrics.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected the provider still closable, got %v", closeErr)
    }

    if shutdownErr := prometheusMetrics.provider.Shutdown(context.Background()); nil == shutdownErr {
        t.Fatal("expected the second close to have shut the provider down")
    }
}

type failingShutdownReader struct {
    *sdkmetric.ManualReader
}

func (instance *failingShutdownReader) Shutdown(context.Context) error {
    return errors.New("the reader could not shut down")
}

func TestPrometheusMetrics_ACloseAfterAFailedShutdownAnswersNil(t *testing.T) {
    prometheusMetrics := &PrometheusMetrics{
        provider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(&failingShutdownReader{ManualReader: sdkmetric.NewManualReader()})),
    }

    firstErr := prometheusMetrics.CloseWithContext(context.Background())
    if nil == firstErr || false == strings.Contains(firstErr.Error(), "could not shut the prometheus meter provider down") {
        t.Fatalf("expected the failed shutdown answered, got %v", firstErr)
    }

    if secondErr := prometheusMetrics.CloseWithContext(context.Background()); nil != secondErr {
        t.Fatalf("expected a close after a failed shutdown to answer nil, got %v", secondErr)
    }
}

func TestPrometheusMetrics_ANilCloseContextClosesWithoutADeadline(t *testing.T) {
    prometheusMetrics, metricsErr := NewPrometheusMetrics(PrometheusConfig{})
    if nil != metricsErr {
        t.Fatalf("unexpected error: %v", metricsErr)
    }

    if closeErr := prometheusMetrics.CloseWithContext(nil); nil != closeErr {
        t.Fatalf("expected a nil close context read as one without a deadline, got %v", closeErr)
    }
}
