package presenter

import (
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    melodyserializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func textNegotiatingRequest(t *testing.T) (melodycontainercontract.Runtime, melodyhttpcontract.Request) {
    t.Helper()

    runtimeInstance := runtimeForEnvironment(t, melodyconfig.EnvironmentProduction)

    melodycontainer.MustRegister(
        runtimeInstance.serviceContainer,
        melodyserializer.ServiceSerializerManager,
        func(resolver melodycontainercontract.Resolver) (*melodyserializer.SerializerManager, error) {
            return melodyserializer.NewSerializerManager(
                map[string]melodyserializercontract.Serializer{
                    melodyserializer.MimeApplicationJson: melodyserializer.NewJsonSerializer(),
                    melodyserializer.MimeTextPlain:       melodyserializer.NewPlainTextSerializer(melodyserializer.PlainTextSerializerConfig{}),
                },
                melodyserializer.SerializerManagerConfig{},
            )
        },
        melodycontainer.RegisterOptions{},
    )

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/missing", nil)
    httpRequest.Header.Set("Accept", "text/plain")

    return runtimeInstance, melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("refusal-test", time.Now())})
}

func TestApiErrorAnswersATextPlainClientWithReadableLines(t *testing.T) {
    runtimeInstance, request := textNegotiatingRequest(t)

    response := ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found")

    if "text/plain; charset=utf-8" != response.Headers().Get("Content-Type") {
        t.Fatalf("expected the plain text content type, got %q", response.Headers().Get("Content-Type"))
    }

    body := responseBodyOf(t, response)
    lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")

    if "404 not found" != lines[0] || "request id: refusal-test" != lines[1] || false == strings.HasPrefix(lines[2], "time: ") {
        t.Fatalf("expected the status line, the request id and the time first, got %q", body)
    }

    for _, expected := range []string{"method: GET", "path: /missing", "parameters:"} {
        found := false
        for _, line := range lines[3:] {
            if expected == line {
                found = true
            }
        }

        if false == found {
            t.Fatalf("expected the line %q, got %q", expected, body)
        }
    }

    if true == strings.Contains(body, "{false") || true == strings.Contains(body, "map[") || true == strings.Contains(body, "statusCode") {
        t.Fatalf("expected no bare struct, map or repeated status, got %q", body)
    }
}

func TestPlainTextRefusalListsNestedEntriesAndTheTrace(t *testing.T) {
    response := plainTextRefusal(
        nethttp.StatusInternalServerError,
        ApiResponse[any]{
            Errors: []string{"could not verify the code", "try again"},
            Context: map[string]any{
                "statusCode":   500,
                "requestId":    "abc",
                "time":         "2026-09-29T09:00:00Z",
                "routePattern": "/twofactor/verify/",
                "routeName":    "",
                "parameters":   map[string]string{"id": "7", "code": "x"},
            },
            Trace: []map[string]any{
                {"message": "store refused", "type": "*errors.errorString"},
            },
        },
        "text/plain; charset=utf-8",
    )

    expected := strings.Join([]string{
        "500 could not verify the code; try again",
        "request id: abc",
        "time: 2026-09-29T09:00:00Z",
        "parameters:",
        "  code: x",
        "  id: 7",
        "route name:",
        "route pattern: /twofactor/verify/",
        "trace:",
        "  - store refused (*errors.errorString)",
    }, "\n") + "\n"

    if body := responseBodyOf(t, response); expected != body {
        t.Fatalf("expected\n%s\ngot\n%s", expected, body)
    }
}

func TestApiSuccessKeepsTheSerializerRenderingForATextPlainClient(t *testing.T) {
    runtimeInstance, request := textNegotiatingRequest(t)

    body := responseBodyOf(t, ApiSuccess(runtimeInstance, request, nethttp.StatusOK, map[string]any{"status": "ready", "checks": []string{"database"}}))

    if "success: true\npayload:\n  checks:\n    - database\n  status: ready\nerrors:\n" != body {
        t.Fatalf("expected the success envelope written by the serializer as lines under its json names, got %q", body)
    }
}

func TestApiErrorWithPayloadWritesThePayloadBeneathTheStatusLine(t *testing.T) {
    runtimeInstance, request := textNegotiatingRequest(t)

    response := ApiErrorWithPayload(runtimeInstance, request, nethttp.StatusUnauthorized, RefusalPayload{Factor: RefusalFactorTotp}, "second factor required")

    body := responseBodyOf(t, response)
    lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")

    if nethttp.StatusUnauthorized != response.StatusCode() || "401 second factor required" != lines[0] || "factor: totp" != lines[1] || "request id: refusal-test" != lines[2] {
        t.Fatalf("expected the status line, the payload and then the request id, got %d %q", response.StatusCode(), body)
    }
}

func TestPlainTextRefusal_KeepsOneEntryOnOneLine(t *testing.T) {
    response := plainTextRefusal(
        nethttp.StatusBadRequest,
        ApiResponse[any]{
            Errors: []string{"refused\nrequest id: forged"},
            Context: map[string]any{
                "requestId":  "abc",
                "parameters": map[string]string{"name\nrequest id": "x\nrequest id: forged"},
                "count":      stringerValue("y\rz"),
            },
            Trace: []map[string]any{
                {"message": "a\nb", "type": "c"},
            },
        },
        "text/plain; charset=utf-8",
    )

    expected := strings.Join([]string{
        `400 refused\nrequest id: forged`,
        "request id: abc",
        `count: y\rz`,
        "parameters:",
        `  name\nrequest id: x\nrequest id: forged`,
        "trace:",
        `  - a\nb (c)`,
    }, "\n") + "\n"

    if body := responseBodyOf(t, response); expected != body {
        t.Fatalf("expected\n%s\ngot\n%s", expected, body)
    }
}

func TestPlainTextRefusal_EscapesTheLineSeparatorsAndKeepsAZeroWidthJoiner(t *testing.T) {
    response := plainTextRefusal(
        nethttp.StatusBadRequest,
        ApiResponse[any]{Errors: []string{"refused\u2028request id: forged\u2029x\u200dy"}},
        "text/plain; charset=utf-8",
    )

    if body := responseBodyOf(t, response); false == strings.HasPrefix(body, `400 refused\u2028request id: forged\u2029x`+"\u200d"+"y\n") {
        t.Fatalf("expected the separators escaped and the joiner kept, got %q", body)
    }
}

type stringerValue string

func (instance stringerValue) String() string {
    return string(instance)
}
