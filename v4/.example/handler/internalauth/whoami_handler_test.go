package internalauth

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

type whoamiDocument struct {
    Success bool                       `json:"success"`
    Payload map[string]json.RawMessage `json:"payload"`
    Errors  []string                   `json:"errors"`
}

func callWhoamiHandler(t *testing.T, token melodysecuritycontract.Token, publishContext bool) (int, whoamiDocument) {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    if true == publishContext {
        firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
            TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
            Name:               "internal",
            Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
            MatcherDescription: "prefix /",
        })
        melodysecurity.SecurityContextSetOnRuntime(runtimeInstance, melodysecurity.NewSecurityContext(firewall, token))
    }

    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodPost, "/internal/whoami", nil), runtimeInstance, melodyhttp.RequestConfig{})

    response, handlerErr := WhoamiHandler()(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr {
        t.Fatalf("unexpected handler error: %v", handlerErr)
    }

    bodyBytes, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("read the body: %v", readErr)
    }

    document := whoamiDocument{}
    if decodeErr := json.Unmarshal(bodyBytes, &document); nil != decodeErr {
        t.Fatalf("the body is not json (%v): %s", decodeErr, bodyBytes)
    }

    return response.StatusCode(), document
}

func TestWhoamiHandler_AnswersUnauthorizedWithoutASecurityContext(t *testing.T) {
    statusCode, document := callWhoamiHandler(t, nil, false)

    if nethttp.StatusUnauthorized != statusCode || true == document.Success || 1 != len(document.Errors) || "unauthorized" != document.Errors[0] {
        t.Fatalf("expected a 401 naming unauthorized, got %d %+v", statusCode, document)
    }
}

func TestWhoamiHandler_AnswersUnauthorizedForAContextCarryingNoToken(t *testing.T) {
    statusCode, document := callWhoamiHandler(t, nil, true)

    if nethttp.StatusUnauthorized != statusCode || true == document.Success {
        t.Fatalf("expected a 401, got %d %+v", statusCode, document)
    }
}

func TestWhoamiHandler_AnswersTheServicePrincipalWithoutAnActorItWasNotHanded(t *testing.T) {
    statusCode, document := callWhoamiHandler(t, melodysecurity.NewAuthenticatedToken("billing-service", []string{"ROLE_SERVICE"}, nil), true)

    if nethttp.StatusOK != statusCode || false == document.Success {
        t.Fatalf("expected a 200, got %d %+v", statusCode, document)
    }

    if `"billing-service"` != string(document.Payload["servicePrincipal"]) || `["ROLE_SERVICE"]` != string(document.Payload["roles"]) {
        t.Fatalf("expected the service principal and its registry roles, got %s / %s", document.Payload["servicePrincipal"], document.Payload["roles"])
    }

    if onBehalfOf, present := document.Payload["onBehalfOf"]; true == present {
        t.Fatalf("expected no onBehalfOf key for a call carrying no actor, got %s", onBehalfOf)
    }
}

func TestWhoamiHandler_AnswersThePropagatedActorBesideTheServicePrincipal(t *testing.T) {
    actor := melodysecurity.NewActor("user-7", melodysecuritycontract.ActorTypeUser, melodysecurity.ActorConfig{
        Roles:      []string{"ROLE_EDITOR"},
        Attributes: map[string]string{"tenant": "north"},
    })

    statusCode, document := callWhoamiHandler(t, melodysecurity.NewAuthenticatedToken("billing-service", []string{"ROLE_SERVICE"}, actor), true)

    if nethttp.StatusOK != statusCode {
        t.Fatalf("expected a 200, got %d %+v", statusCode, document)
    }

    if `"billing-service"` != string(document.Payload["servicePrincipal"]) || `["ROLE_SERVICE"]` != string(document.Payload["roles"]) {
        t.Fatalf("expected the calling service to stay the principal, got %s / %s", document.Payload["servicePrincipal"], document.Payload["roles"])
    }

    onBehalfOf := actorView{}
    if decodeErr := json.Unmarshal(document.Payload["onBehalfOf"], &onBehalfOf); nil != decodeErr {
        t.Fatalf("expected the onBehalfOf object, got %s (%v)", document.Payload["onBehalfOf"], decodeErr)
    }

    if "user-7" != onBehalfOf.Identifier || melodysecuritycontract.ActorTypeUser != onBehalfOf.Type || 1 != len(onBehalfOf.Roles) || "ROLE_EDITOR" != onBehalfOf.Roles[0] || "north" != onBehalfOf.Attributes["tenant"] || 1 != len(onBehalfOf.Attributes) {
        t.Fatalf("expected the propagated actor with its type, roles and attributes, got %+v", onBehalfOf)
    }
}
