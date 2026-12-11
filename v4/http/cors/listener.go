package cors

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

const (
    ResponseListenerPriority = -100

    /* RequestListenerPriority places the preflight answer ahead of token resolution (50) and access control (20), since a preflight carries no credentials by specification. */
    RequestListenerPriority = 100
)

/* RegisterListeners wires the preflight request listener and the decorating response listener; see .documentation/package/HTTP.md. */
func RegisterListeners(eventDispatcher eventcontract.EventDispatcher, service *Service) {
    requireService(service, "cors.RegisterListeners")

    RegisterRequestListener(eventDispatcher, service)
    RegisterResponseListener(eventDispatcher, service)
}

/* RegisterRequestListener answers a well-formed preflight from an allowed origin before the security chain. */
func RegisterRequestListener(eventDispatcher eventcontract.EventDispatcher, service *Service) {
    requireService(service, "cors.RegisterRequestListener")

    eventDispatcher.AddListener(
        kernelcontract.EventKernelRequest,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requestEvent, ok := eventValue.Payload().(*http.KernelRequestEvent)
            if false == ok || nil == requestEvent || true == exception.IsNil(requestEvent.Request()) {
                return nil
            }

            origin := service.RequestOrigin(requestEvent.Request())
            if "" == origin || false == service.OriginAllowed(requestEvent.Request(), origin) {
                return nil
            }

            if false == service.IsPreflight(requestEvent.Request()) {
                return nil
            }

            response := http.EmptyResponse(nethttp.StatusNoContent)
            service.ApplyPreflightHeaders(origin, response.Headers())

            requestEvent.SetResponse(response)

            return nil
        },
        eventcontract.ListenerConfig{Priority: RequestListenerPriority, Failure: eventcontract.ListenerFailureConfig{MaySkipRequiredListeners: true}},
    )
}

/* RegisterResponseListener decorates the response the kernel is about to write, a preflight's with the preflight headers too. A handler that committed its own headers before returning, a stream or a long poll, is past its reach and needs the Middleware. */
func RegisterResponseListener(eventDispatcher eventcontract.EventDispatcher, service *Service) {
    requireService(service, "cors.RegisterResponseListener")

    eventDispatcher.AddListener(
        kernelcontract.EventKernelResponse,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            responseEvent, ok := eventValue.Payload().(*http.KernelResponseEvent)
            if false == ok || nil == responseEvent {
                return nil
            }

            response := responseEvent.Response()
            if nil == response {
                return nil
            }

            /* written back through SetHeaders, since a response of the application's own may answer a copy from Headers */
            headers := response.Headers()
            if nil == headers {
                headers = make(nethttp.Header)
            }
            defer response.SetHeaders(headers)

            /* emitted on every path so a shared cache cannot serve an origin-less body to an allowed origin */
            addVaryOrigin(headers)

            origin := service.RequestOrigin(responseEvent.Request())
            if "" == origin {
                return nil
            }

            if false == service.OriginAllowed(responseEvent.Request(), origin) {
                return nil
            }

            /* a preflight another listener answered still carries the preflight headers */
            if true == service.IsPreflight(responseEvent.Request()) {
                service.ApplyPreflightHeaders(origin, headers)
            }

            service.ApplyResponseHeaders(origin, headers)

            return nil
        },
        eventcontract.ListenerConfig{Priority: ResponseListenerPriority, Tags: []string{kernelcontract.ListenerTagKernelCors}},
    )
}
