package security

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* JsonEntryPointConfig is what a json entry point is built from; the zero value challenges with the matched firewall's Challenge. */
type JsonEntryPointConfig struct {
    /* Challenge is the WWW-Authenticate value of the 401: absent is the matched firewall's, DefaultChallenge where no firewall is matched; a control character or a line break is refused. */
    Challenge string
}

func NewJsonEntryPoint(config JsonEntryPointConfig) *JsonEntryPoint {
    challenge := config.Challenge

    /* a header value holding a line break would split the response */
    if challenge != internal.EscapeControlCharacters(challenge) {
        exception.Panic(
            exception.NewError(
                "json entry point challenge holds a control character or a line break",
                exceptioncontract.Context{"field": "JsonEntryPointConfig.Challenge"},
                nil,
            ),
        )
    }

    return &JsonEntryPoint{challenge: challenge}
}

type JsonEntryPoint struct {
    challenge string
}

func (instance *JsonEntryPoint) Start(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
) (httpcontract.Response, error) {
    securityContext, _ := SecurityContextFromRuntime(runtimeInstance)

    challenge := instance.challenge
    if "" == challenge {
        challenge = DefaultChallenge
        if nil != securityContext && nil != securityContext.Firewall() {
            challenge = securityContext.Firewall().Challenge()
        }
    }

    if nil != securityContext {
        challenge = anonymousChallenge(challenge, securityContext.Token())
    }

    response := http.JsonErrorResponseFor(request, nethttp.StatusUnauthorized, "unauthorized")
    response.Headers().Set("WWW-Authenticate", challenge)

    return response, nil
}

var _ securitycontract.EntryPoint = (*JsonEntryPoint)(nil)
