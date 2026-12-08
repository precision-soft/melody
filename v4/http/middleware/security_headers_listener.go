package middleware

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* SecurityHeadersResponseListenerPriority runs the listener after the cors response listener (-100) and every listener at the default priority. */
const SecurityHeadersResponseListenerPriority = -200

/* RegisterSecurityHeadersResponseListener decorates every response the kernel publishes through kernel.response, the ones a kernel.request listener produced and the error pages included, adding headers only. It carries the melody.security_headers tag, which the application declares on kernel.response, so it still runs after a listener ahead of it failed; the 500 the write step substitutes after that publish goes out undecorated. A nil security headers value is refused. */
func RegisterSecurityHeadersResponseListener(eventDispatcher eventcontract.EventDispatcher, securityHeaders *SecurityHeaders) {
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
