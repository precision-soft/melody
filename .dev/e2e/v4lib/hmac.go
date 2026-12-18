package main

import (
    "bytes"
    "io"
    "net/http/httptest"
    "strconv"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* runHmacCheck drives the v4 cross-application envelope against a live redis nonce guard, the replay story an in-process guard cannot tell: the calling service signs an actor-carrying envelope for its audience, the callee authenticates the service and carries the actor, and the same envelope is refused on replay, by another audience and over a tampered body */
func runHmacCheck(address string) {
    runtimeInstance := newRuntime()

    connection := openRedisConnection(runtimeInstance, address, "hmac")
    defer connection.CloseWithContext(runtimeInstance.Context())

    /* a per-run prefix, so a nonce an earlier run recorded never masks this run's first use */
    noncePrefix := "melody-e2e-v4:nonce:" + strconv.FormatInt(time.Now().UnixNano(), 10)

    secrets := security.NewStaticHmacSecretProvider(security.HmacKeyRing{
        CurrentKeyId: "wms-key-1",
        Keys: map[string]security.HmacKey{
            "wms-key-1": {Application: "wms-service", Secret: []byte("wms-shared-secret-value-000000001")},
            "erp-key-1": {Application: "erp-service", Secret: []byte("erp-shared-secret-value-000000001")},
        },
    })
    applications := security.NewStaticHmacApplicationRegistry(map[string][]string{
        "wms-service": {"ROLE_SERVICE", "ROLE_WMS"},
        "erp-service": {"ROLE_SERVICE", "ROLE_ERP"},
    })

    erpSource := security.NewHmacTokenSource(secrets, applications, security.HmacTokenSourceConfig{
        NonceGuard:      melodyrueidis.NewNonceGuard(connection, melodyrueidis.NonceGuardConfig{KeyPrefix: noncePrefix}),
        ServiceIdentity: "erp-service",
    })
    signer := security.NewHmacEnvelopeSigner(runtimeInstance, secrets, "wms-service", security.HmacEnvelopeSignerConfig{Audience: "erp-service"})

    actor := security.NewActor("user-42", securitycontract.ActorTypeUser, security.ActorConfig{Roles: []string{"ROLE_BUYER"}, Attributes: map[string]string{"tenant": "acme"}})
    body := []byte(`{"order":"SO-1001","sku":"WIDGET-9"}`)
    header := mustSign(signer, body, actor)

    token := resolveHmac(erpSource, body, signer.HeaderName(), header)
    if false == token.IsAuthenticated() || "wms-service" != token.UserIdentifier() {
        fail("v4 hmac: (1) the envelope did not authenticate as wms-service (authenticated=%v, %q)", token.IsAuthenticated(), token.UserIdentifier())
    }
    actorAware, isAware := token.(securitycontract.ActorAware)
    if false == isAware {
        fail("v4 hmac: (1) the token carries no actor")
    }
    onBehalf, present := actorAware.OnBehalfOf()
    if false == present || "user-42" != onBehalf.Identifier() || "acme" != onBehalf.Attributes()["tenant"] {
        fail("v4 hmac: (1) the originating actor did not travel (present=%v)", present)
    }
    pass("v4 hmac: (1) authenticated as %q roles=%v on behalf of %q tenant %q", token.UserIdentifier(), token.Roles(), onBehalf.Identifier(), onBehalf.Attributes()["tenant"])

    if replay := resolveHmac(erpSource, body, signer.HeaderName(), header); true == replay.IsAuthenticated() {
        fail("v4 hmac: (2) the replayed envelope authenticated past the live redis nonce guard")
    }
    pass("v4 hmac: (2) the replayed envelope was refused, its nonce consumed in redis")

    billingSource := security.NewHmacTokenSource(secrets, applications, security.HmacTokenSourceConfig{
        NonceGuard:      melodyrueidis.NewNonceGuard(connection, melodyrueidis.NonceGuardConfig{KeyPrefix: noncePrefix + ":billing"}),
        ServiceIdentity: "billing-service",
    })
    if audience := resolveHmac(billingSource, body, signer.HeaderName(), mustSign(signer, body, actor)); true == audience.IsAuthenticated() {
        fail("v4 hmac: (3) an envelope signed for erp authenticated at billing")
    }
    pass("v4 hmac: (3) the erp-audience envelope was refused by billing-service")

    if tampered := resolveHmac(erpSource, []byte(`{"order":"SO-9999","sku":"HACKED"}`), signer.HeaderName(), mustSign(signer, body, actor)); true == tampered.IsAuthenticated() {
        fail("v4 hmac: (4) a tampered body authenticated")
    }
    pass("v4 hmac: (4) the tampered body was refused")
}

func mustSign(signer *security.HmacEnvelopeSigner, body []byte, actor securitycontract.Actor) string {
    header, signErr := signer.Sign(newRuntime(), "POST", "/internal/orders", body, security.SignOptions{Actor: actor})
    if nil != signErr {
        fail("v4 hmac: sign: %v", signErr)
    }

    return header
}

func resolveHmac(source *security.HmacTokenSource, body []byte, headerName string, headerValue string) securitycontract.Token {
    runtimeInstance := newRuntime()

    token, resolveErr := source.Resolve(runtimeInstance, buildRequest(runtimeInstance, body, headerName, headerValue))
    if nil != resolveErr {
        fail("v4 hmac: resolve: %v", resolveErr)
    }

    return token
}

/* buildRequest is the request the kernel would hand the token source, its body capped as a configured application caps it */
func buildRequest(runtimeInstance containercontract.Runtime, body []byte, headerName string, headerValue string) httpcontract.Request {
    var reader io.Reader
    if 0 < len(body) {
        reader = bytes.NewReader(body)
    }

    httpRequest := httptest.NewRequest("POST", "/internal/orders", reader)
    if "" != headerValue {
        httpRequest.Header.Set(headerName, headerValue)
    }

    return melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{
        RequestContext: melodyhttp.NewRequestContext("e2e-v4", time.Now()),
        MaxBodyBytes:   bound.Of(1 << 20),
    })
}
