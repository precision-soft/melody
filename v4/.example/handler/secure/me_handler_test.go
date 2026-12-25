package secure

import (
    "context"
    "encoding/json"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "testing"

    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

type meDocument struct {
    Success bool                       `json:"success"`
    Payload map[string]json.RawMessage `json:"payload"`
    Errors  []string                   `json:"errors"`
}

func callMeHandler(t *testing.T, token melodysecuritycontract.Token, publishContext bool) (int, meDocument) {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    if true == publishContext {
        firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
            TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
            Name:               "api",
            Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
            MatcherDescription: "prefix /",
        })
        melodysecurity.SecurityContextSetOnRuntime(runtimeInstance, melodysecurity.NewSecurityContext(firewall, token))
    }

    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodGet, "/api/me", nil), runtimeInstance, melodyhttp.RequestConfig{})

    response, handlerErr := MeHandler()(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr {
        t.Fatalf("unexpected handler error: %v", handlerErr)
    }

    bodyBytes, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("read the body: %v", readErr)
    }

    document := meDocument{}
    if decodeErr := json.Unmarshal(bodyBytes, &document); nil != decodeErr {
        t.Fatalf("the body is not json (%v): %s", decodeErr, bodyBytes)
    }

    return response.StatusCode(), document
}

func TestMeHandler_AnswersUnauthorizedWithoutASecurityContext(t *testing.T) {
    statusCode, document := callMeHandler(t, nil, false)

    if nethttp.StatusUnauthorized != statusCode || true == document.Success || 1 != len(document.Errors) || "unauthorized" != document.Errors[0] {
        t.Fatalf("expected a 401 naming unauthorized, got %d %+v", statusCode, document)
    }
}

func TestMeHandler_AnswersUnauthorizedForAContextCarryingNoToken(t *testing.T) {
    statusCode, document := callMeHandler(t, nil, true)

    if nethttp.StatusUnauthorized != statusCode || true == document.Success {
        t.Fatalf("expected a 401, got %d %+v", statusCode, document)
    }
}

func TestMeHandler_AnswersThePrincipalAndItsRolesWithoutAnImpersonator(t *testing.T) {
    statusCode, document := callMeHandler(t, melodysecurity.NewAuthenticatedToken("ada", []string{"ROLE_USER", "ROLE_EDITOR"}, nil), true)

    if nethttp.StatusOK != statusCode || false == document.Success {
        t.Fatalf("expected a 200, got %d %+v", statusCode, document)
    }

    if `"ada"` != string(document.Payload["userIdentifier"]) || `["ROLE_USER","ROLE_EDITOR"]` != string(document.Payload["roles"]) {
        t.Fatalf("expected the principal and its roles, got %s / %s", document.Payload["userIdentifier"], document.Payload["roles"])
    }

    if impersonator, present := document.Payload["impersonator"]; true == present {
        t.Fatalf("expected no impersonator key outside an impersonation, got %s", impersonator)
    }
}

func TestMeHandler_UnderImpersonationAnswersTheImpersonatedPrincipalBesideTheAccountableAdmin(t *testing.T) {
    impersonated := melodysecurity.NewAuthenticatedToken("bob", []string{"ROLE_USER"}, nil)
    impersonator := melodysecurity.NewAuthenticatedToken("admin", []string{"ROLE_ADMIN"}, nil)

    statusCode, document := callMeHandler(t, melodysecurity.NewImpersonationToken(impersonated, impersonator, melodysecurity.RoleModeImpersonated), true)

    if nethttp.StatusOK != statusCode {
        t.Fatalf("expected a 200, got %d %+v", statusCode, document)
    }

    if `"bob"` != string(document.Payload["userIdentifier"]) || `["ROLE_USER"]` != string(document.Payload["roles"]) {
        t.Fatalf("expected the impersonated principal with its roles, got %s / %s", document.Payload["userIdentifier"], document.Payload["roles"])
    }

    accountable := principalView{}
    if decodeErr := json.Unmarshal(document.Payload["impersonator"], &accountable); nil != decodeErr {
        t.Fatalf("expected the impersonator object, got %s (%v)", document.Payload["impersonator"], decodeErr)
    }

    if "admin" != accountable.UserIdentifier || 1 != len(accountable.Roles) || "ROLE_ADMIN" != accountable.Roles[0] {
        t.Fatalf("expected the accountable admin with its own roles, got %+v", accountable)
    }
}
