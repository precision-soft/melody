package security

import (
    "encoding/json"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func TestJsonAccessDeniedHandler_AnswersForbiddenWithoutTheDecisionReason(t *testing.T) {
    handler := NewJsonAccessDeniedHandler()

    response, handleErr := handler.Handle(nil, nil, &accessDeniedProbeError{})
    if nil != handleErr {
        t.Fatalf("unexpected error: %v", handleErr)
    }

    if nethttp.StatusForbidden != response.StatusCode() {
        t.Fatalf("expected 403, got %d", response.StatusCode())
    }

    bodyBytes, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    body := string(bodyBytes)
    if false == strings.Contains(body, "forbidden") {
        t.Fatalf("expected the forbidden message, got %q", body)
    }

    if true == strings.Contains(body, "secret reason") {
        t.Fatalf("expected the decision reason to stay out of the response, got %q", body)
    }
}

func TestJsonRefusals_CarryTheIdOfTheRequest(t *testing.T) {
    request := http.NewRequest(httptest.NewRequest(nethttp.MethodGet, "/", nil), nil, http.RequestConfig{RequestContext: http.NewRequestContext("request-7", time.Now())})

    denied, deniedErr := NewJsonAccessDeniedHandler().Handle(nil, request, nil)
    challenged, challengedErr := NewJsonEntryPoint(JsonEntryPointConfig{}).Start(nil, request)
    if nil != deniedErr || nil != challengedErr {
        t.Fatalf("unexpected errors: %v, %v", deniedErr, challengedErr)
    }

    for _, response := range []httpcontract.Response{denied, challenged} {
        payload := http.ErrorResponsePayload{}
        if decodeErr := json.NewDecoder(response.BodyReader()).Decode(&payload); nil != decodeErr || "request-7" != payload.RequestId || response.StatusCode() != payload.Status {
            t.Fatalf("expected the id of the request in the body, got %+v and %v", payload, decodeErr)
        }
    }
}

type accessDeniedProbeError struct{}

func (instance *accessDeniedProbeError) Error() string {
    return "secret reason"
}
