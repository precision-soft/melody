package security

import (
    nethttp "net/http"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpclientcontract "github.com/precision-soft/melody/v4/httpclient/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* HmacRequestSignerConfig is what an HmacRequestSigner adds to every envelope beside what it signs. */
type HmacRequestSignerConfig struct {
    /* Actor answers the originating actor the envelope propagates, read under the request's runtime; nil, or a nil actor answered, propagates none, and an error fails the request before it is sent. */
    Actor func(runtimeInstance containercontract.Runtime) (securitycontract.Actor, error)
}

/* NewHmacRequestSigner signs an http client's requests with an HmacEnvelopeSigner, the envelope a callee's HmacTokenSource verifies; a nil signer is refused by panic naming the argument. */
func NewHmacRequestSigner(signer *HmacEnvelopeSigner, config HmacRequestSignerConfig) *HmacRequestSigner {
    if nil == signer {
        exception.Panic(exception.NewError("hmac request signer envelope signer is nil", map[string]any{"argument": "signer"}, nil))
    }

    return &HmacRequestSigner{
        signer: signer,
        actor:  config.Actor,
    }
}

type HmacRequestSigner struct {
    signer *HmacEnvelopeSigner
    actor  func(runtimeInstance containercontract.Runtime) (securitycontract.Actor, error)
}

/* SignRequest signs the request's escaped path as the callee's router matches it, its raw query and its body, under the envelope signer's header name; a path whose segment decodes to a name carrying "?" or a literal "%2F" is refused before anything is signed, since no envelope can name it. */
func (instance *HmacRequestSigner) SignRequest(
    runtimeInstance containercontract.Runtime,
    request httpclientcontract.SignableRequest,
) (httpclientcontract.SignedRequest, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.HmacRequestSigner.SignRequest"); nil != runtimeErr {
        return httpclientcontract.SignedRequest{}, runtimeErr
    }

    signedPath, unsignableErr := signedHmacPath(request.Path)
    if nil != unsignableErr {
        return httpclientcontract.SignedRequest{}, unsignableErr
    }

    var actor securitycontract.Actor
    if nil != instance.actor {
        resolvedActor, actorErr := instance.actor(runtimeInstance)
        if nil != actorErr {
            return httpclientcontract.SignedRequest{}, actorErr
        }

        if false == exception.IsNil(resolvedActor) {
            actor = resolvedActor
        }
    }

    value, signErr := instance.signer.Sign(runtimeInstance, request.Method, signedPath, request.Body, SignOptions{Actor: actor})
    if nil != signErr {
        return httpclientcontract.SignedRequest{}, signErr
    }

    return httpclientcontract.SignedRequest{Headers: nethttp.Header{nethttp.CanonicalHeaderKey(instance.signer.HeaderName()): {value}}}, nil
}

var _ httpclientcontract.RequestSigner = (*HmacRequestSigner)(nil)

/* the callee's HmacTokenSource compares the router's spelling of the path */
func signedHmacPath(pathAsSent string) (string, error) {
    escapedPath, rawQuery, hasQuery := strings.Cut(pathAsSent, "?")

    if true == internal.EscapedPathCarriesLiteralEncodedSeparator(escapedPath) {
        return "", exception.NewError(
            "hmac request signer path carries a literal encoded separator the signed path cannot name",
            map[string]any{"path": internal.BoundDiagnosticText(escapedPath)},
            nil,
        )
    }

    routedPath := http.RequestPathAsRouted(escapedPath)

    /* Sign cuts its path at the first "?", so a segment decoding to one would sign the path before it */
    if true == strings.Contains(routedPath, "?") {
        return "", exception.NewError(
            "hmac request signer path carries a segment decoding to a question mark the signed path cannot name",
            map[string]any{"path": internal.BoundDiagnosticText(escapedPath)},
            nil,
        )
    }

    if false == hasQuery {
        return routedPath, nil
    }

    return routedPath + "?" + rawQuery, nil
}
