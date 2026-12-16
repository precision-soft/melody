package http

import (
    "fmt"
    nethttp "net/http"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v3/exception"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    "github.com/precision-soft/melody/v3/internal"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
)

func newDiagnosticUrlGenerator(pattern string, requirements map[string]string) *UrlGenerator {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)

    router.HandleWithOptions(
        pattern,
        func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return EmptyResponse(200), nil
        },
        NewRouteOptions("diagnostic", []string{nethttp.MethodGet}, "", nil, requirements, nil, nil, 0, nil),
    )

    return NewUrlGenerator(routeRegistry)
}

func TestGeneratePath_AMissingParameterNamesTheSuppliedParametersWithoutTheirValues(t *testing.T) {
    for _, pattern := range []string{"/reset/:token/:step", "/reset/*step/:token"} {
        _, err := newDiagnosticUrlGenerator(pattern, nil).GeneratePath("diagnostic", map[string]string{"token": "secret-reset-token"})
        if nil == err {
            t.Fatalf("%s: expected the missing parameter refused", pattern)
        }

        context := exception.LogContext(err)
        if true == strings.Contains(fmt.Sprint(context), "secret-reset-token") {
            t.Fatalf("%s: expected no parameter value in the refusal, got %v", pattern, context)
        }

        if "[token]" != fmt.Sprint(context["availableParameters"]) {
            t.Fatalf("%s: expected the parameter names, got %v", pattern, context["availableParameters"])
        }
    }
}

func TestGeneratePath_ARefusedValueIsBounded(t *testing.T) {
    value := strings.Repeat("x", 100000)

    for _, testCase := range []struct {
        pattern      string
        requirements map[string]string
        value        string
    }{
        {"/article/:id", map[string]string{"id": "\\d+"}, value},
        {"/article/:id", nil, value + "/"},
        {"/article/*id/edit", map[string]string{"id": "\\d+"}, value},
        {"/article/*id/edit", nil, value + "/"},
        {"/article/*id...", map[string]string{"id": "\\d+"}, value},
    } {
        _, err := newDiagnosticUrlGenerator(testCase.pattern, testCase.requirements).GeneratePath("diagnostic", map[string]string{"id": testCase.value})
        if nil == err {
            t.Fatalf("%s: expected the value refused", testCase.pattern)
        }

        if recorded, _ := exception.LogContext(err)["value"].(string); internal.BoundDiagnosticText(testCase.value) != recorded {
            t.Fatalf("%s: expected the value bounded, got %d bytes", testCase.pattern, len(recorded))
        }
    }
}
