package security

import (
    "errors"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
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
    if nil != signErr || DefaultHmacHeaderName != signed.Name {
        t.Fatalf("expected the envelope under the signer's header, got %+v %v", signed, signErr)
    }

    token, resolveErr := hmacTestSource(NewMemoryNonceGuard(MemoryNonceGuardConfig{})).Resolve(testRuntime(), hmacRequest("POST", "/internal/orders?page=2", body, signed.Name, signed.Value))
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

    token, resolveErr := hmacTestSource(NewMemoryNonceGuard(MemoryNonceGuardConfig{})).Resolve(testRuntime(), hmacRequest("GET", "/internal/caf%c3%a9/a%2fb", nil, signed.Name, signed.Value))
    if nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the callee to accept the envelope over the escaped path, got %v", resolveErr)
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

    token, resolveErr := hmacTestSource(NewMemoryNonceGuard(MemoryNonceGuardConfig{})).Resolve(testRuntime(), hmacRequest("GET", "/internal/orders", nil, signed.Name, signed.Value))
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
