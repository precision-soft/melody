package http

import (
    "context"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v2/container"
    containercontract "github.com/precision-soft/melody/v2/container/contract"
    "github.com/precision-soft/melody/v2/runtime"
    runtimecontract "github.com/precision-soft/melody/v2/runtime/contract"
    "github.com/precision-soft/melody/v2/serializer"
    serializercontract "github.com/precision-soft/melody/v2/serializer/contract"
)

func TestAddVary_MergesTheFieldWithTheValuesTheResponseHolds(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "body")
    response.Headers().Set("Vary", "Accept-Encoding")

    addVary(response, "Accept")
    addVary(response, "accept")

    if "Accept-Encoding,Accept" != strings.Join(response.Headers().Values("Vary"), ",") {
        t.Fatalf("expected Accept added once beside Accept-Encoding, got %q", response.Headers().Values("Vary"))
    }

    addVary(nil, "Accept")
}

func newVaryTestRuntime(t *testing.T) runtimecontract.Runtime {
    serviceContainer := container.NewContainer()

    registerErr := container.Register[*serializer.SerializerManager](
        serviceContainer,
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return serializer.NewSerializerManager(
                map[string]serializercontract.Serializer{
                    serializer.MimeApplicationJson: serializer.NewJsonSerializer(),
                },
            )
        },
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    return runtime.New(context.Background(), serviceContainer.NewScope(), serviceContainer)
}

func newVaryTestRequest(runtimeInstance runtimecontract.Runtime, accept string) *Request {
    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/value", nil)
    if "" != accept {
        httpRequest.Header.Set("Accept", accept)
    }

    return NewRequest(httpRequest, nil, runtimeInstance, NewRequestContext("test", time.Now()))
}

func TestNormalizeResultToResponse_ANegotiatedResultVariesOnAccept(t *testing.T) {
    runtimeInstance := newVaryTestRuntime(t)

    for _, accept := range []string{"application/json", "", "application/json;q=0"} {
        response, err := NormalizeResultToResponse(runtimeInstance, newVaryTestRequest(runtimeInstance, accept), map[string]any{"a": "b"})
        if nil != err || nil == response {
            t.Fatalf("accept %q: expected a response, got %v", accept, err)
        }

        if "Accept" != response.Headers().Get("Vary") {
            t.Fatalf("accept %q: expected Vary: Accept on status %d, got %q", accept, response.StatusCode(), response.Headers().Values("Vary"))
        }
    }
}

func TestNormalizeResultToResponse_AResultNotNegotiatedDoesNotVaryOnAccept(t *testing.T) {
    runtimeInstance := newVaryTestRuntime(t)

    response, err := NormalizeResultToResponse(runtimeInstance, newVaryTestRequest(runtimeInstance, "application/json"), "plain")
    if nil != err || nil == response {
        t.Fatalf("expected a response, got %v", err)
    }

    if 0 != len(response.Headers().Values("Vary")) {
        t.Fatalf("expected no Vary on a string result, got %q", response.Headers().Values("Vary"))
    }
}

func TestRenderErrorResponse_EveryBodyVariesOnAccept(t *testing.T) {
    runtimeInstance := newVaryTestRuntime(t)

    for _, accept := range []string{"text/html", "application/json", "", "application/json;q=0"} {
        response := renderErrorResponse(runtimeInstance, newVaryTestRequest(runtimeInstance, accept), nethttp.StatusForbidden, "forbidden", nil)

        if "Accept" != response.Headers().Get("Vary") {
            t.Fatalf("accept %q: expected Vary: Accept, got %q", accept, response.Headers().Values("Vary"))
        }
    }

    response := renderErrorResponse(nil, nil, nethttp.StatusInternalServerError, "failed", nil)
    if "Accept" != response.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Accept without a runtime, got %q", response.Headers().Values("Vary"))
    }
}
