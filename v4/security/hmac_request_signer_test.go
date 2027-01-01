package security

import (
    "errors"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpclientcontract "github.com/precision-soft/melody/v4/httpclient/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestHmacRequestSigner_PropagatesTheConfiguredActor(t *testing.T) {
    actor := NewActor("user-7", securitycontract.ActorTypeUser, ActorConfig{Roles: []string{"ROLE_BUYER"}})
    signer := NewHmacRequestSigner(
        NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{}),
        HmacRequestSignerConfig{
            Actor: func(runtimeInstance containercontract.Runtime) (securitycontract.Actor, error) {
                return actor, nil
            },
        },
    )

    body := []byte(`{"sku":"X-1"}`)
    signed, signErr := signer.SignRequest(newTestRuntime(), httpclientcontract.SignableRequest{Method: "POST", Path: "/internal/orders?page=2", Body: body})
    if nil != signErr || 1 != len(signed.Headers) || "" == signed.Headers.Get(DefaultHmacHeaderName) {
        t.Fatalf("expected the envelope under the signer's header, got %+v %v", signed, signErr)
    }

    token, resolveErr := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})).Resolve(testRuntime(), hmacRequest("POST", "/internal/orders?page=2", body, DefaultHmacHeaderName, signed.Headers.Get(DefaultHmacHeaderName)))
    if nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the callee to accept the envelope, got %v", resolveErr)
    }

    propagated, propagatedExists := ActorFromToken(token)
    if false == propagatedExists || "user-7" != propagated.Identifier() {
        t.Fatalf("expected the configured actor propagated, got %v", propagated)
    }
}

func TestHmacRequestSigner_SignsThePathAsTheCalleesRouterSpellsIt(t *testing.T) {
    signer := NewHmacRequestSigner(NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{}), HmacRequestSignerConfig{})

    signed, signErr := signer.SignRequest(newTestRuntime(), httpclientcontract.SignableRequest{Method: "GET", Path: "/internal/caf%c3%a9/a%2fb"})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    token, resolveErr := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})).Resolve(testRuntime(), hmacRequest("GET", "/internal/caf%c3%a9/a%2fb", nil, DefaultHmacHeaderName, signed.Headers.Get(DefaultHmacHeaderName)))
    if nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the callee to accept the envelope over the escaped path, got %v", resolveErr)
    }
}

func TestHmacRequestSigner_RefusesAPathNoEnvelopeCanName(t *testing.T) {
    signer := NewHmacRequestSigner(NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{}), HmacRequestSignerConfig{})

    for path, expected := range map[string]string{
        "/internal/what%3Fnow/orders": "hmac request signer path carries a segment decoding to a question mark the signed path cannot name",
        "/internal/what%3fnow":        "hmac request signer path carries a segment decoding to a question mark the signed path cannot name",
        "/internal/a%252Fb?page=2":    "hmac request signer path carries a literal encoded separator the signed path cannot name",
    } {
        signed, signErr := signer.SignRequest(newTestRuntime(), httpclientcontract.SignableRequest{Method: "GET", Path: path})
        if nil == signErr || expected != exception.FromError(signErr).Message() || 0 != len(signed.Headers) {
            t.Fatalf("%s: expected %q and no envelope, got %+v %v", path, expected, signed, signErr)
        }
    }

    if _, signErr := signer.SignRequest(newTestRuntime(), httpclientcontract.SignableRequest{Method: "GET", Path: "/internal/orders?q=%3F%252F"}); nil != signErr {
        t.Fatalf("expected a query holding the same escapes signed, got %v", signErr)
    }
}

func TestHmacRequestSigner_AnActorErrorFailsTheSignature(t *testing.T) {
    actorErr := errors.New("no request actor")
    signer := NewHmacRequestSigner(
        NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{}),
        HmacRequestSignerConfig{
            Actor: func(runtimeInstance containercontract.Runtime) (securitycontract.Actor, error) {
                return nil, actorErr
            },
        },
    )

    if _, signErr := signer.SignRequest(newTestRuntime(), httpclientcontract.SignableRequest{Method: "GET", Path: "/internal/orders"}); false == errors.Is(signErr, actorErr) {
        t.Fatalf("expected the actor's error, got %v", signErr)
    }
}

func TestNewHmacRequestSigner_RefusesANilSigner(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewHmacRequestSigner(nil, HmacRequestSignerConfig{})
    }, "hmac request signer envelope signer is nil")
}

func TestHmacRequestSigner_ATypedNilActorPropagatesNone(t *testing.T) {
    signer := NewHmacRequestSigner(
        NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{}),
        HmacRequestSignerConfig{
            Actor: func(runtimeInstance containercontract.Runtime) (securitycontract.Actor, error) {
                var typedNil *Actor

                return typedNil, nil
            },
        },
    )

    signed, signErr := signer.SignRequest(newTestRuntime(), httpclientcontract.SignableRequest{Method: "GET", Path: "/internal/orders"})
    if nil != signErr {
        t.Fatalf("expected the typed nil actor read as none, got %v", signErr)
    }

    token, resolveErr := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})).Resolve(testRuntime(), hmacRequest("GET", "/internal/orders", nil, DefaultHmacHeaderName, signed.Headers.Get(DefaultHmacHeaderName)))
    if nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the callee to accept the envelope, got %v", resolveErr)
    }

    if _, propagatedExists := ActorFromToken(token); true == propagatedExists {
        t.Fatalf("expected no actor propagated")
    }
}

func TestHmacRequestSigner_RefusesANilRuntimeBeforeTheActorIsAsked(t *testing.T) {
    actorAsked := false
    signer := NewHmacRequestSigner(
        NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{}),
        HmacRequestSignerConfig{
            Actor: func(runtimeInstance containercontract.Runtime) (securitycontract.Actor, error) {
                actorAsked = true

                return nil, nil
            },
        },
    )

    if _, signErr := signer.SignRequest(nil, httpclientcontract.SignableRequest{Method: "GET", Path: "/internal/orders"}); nil == signErr || true == actorAsked {
        t.Fatalf("expected a nil runtime refused before the actor is asked, got %v, actor asked %t", signErr, actorAsked)
    }
}
