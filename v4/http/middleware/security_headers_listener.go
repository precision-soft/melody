package middleware

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/internal/bootseam"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* SecurityHeadersResponseListenerPriority runs the listener after the cors response listener (-100) and every listener at the default priority. */
const SecurityHeadersResponseListenerPriority = -200

/* RegisterSecurityHeadersResponseListener adds the security headers to every response published through kernel.response. */
func RegisterSecurityHeadersResponseListener(token bootseam.Token, eventDispatcher eventcontract.EventDispatcher, securityHeaders *SecurityHeaders) {
    token.MustBeValid("middleware.RegisterSecurityHeadersResponseListener")

    if nil == securityHeaders {
        exception.Panic(
            exception.NewError(
                "the security headers are nil",
                exceptioncontract.Context{
                    "argument": "securityHeaders",
                    "door":     "RegisterSecurityHeadersResponseListener",
                },
                nil,
            ),
        )
    }

    eventDispatcher.AddListener(
        kernelcontract.EventKernelResponse,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            responseEvent, ok := eventValue.Payload().(*http.KernelResponseEvent)
            if false == ok || nil == responseEvent {
                return nil
            }

            response := responseEvent.Response()
            if true == exception.IsNil(response) {
                return nil
            }

            /* written through SetHeaders, as http.SetRetryAfter writes, so a response whose Headers answers a copy keeps them */
            headers := response.Headers().Clone()
            if nil == headers {
                headers = make(nethttp.Header)
            }

            securityHeaders.Apply(headers, responseEvent.Request())
            response.SetHeaders(headers)

            return nil
        },
        eventcontract.ListenerConfig{Priority: SecurityHeadersResponseListenerPriority, Tags: []string{kernelcontract.ListenerTagKernelSecurityHeaders}},
    )
}
