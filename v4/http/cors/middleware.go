package cors

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* Middleware decorates the handler path: it answers a preflight and applies the response headers inside the middleware chain. A response a listener produced never enters the chain, and a preflight to a protected path is refused before it is built; RegisterListeners covers both. A nil service is refused. */
func Middleware(service *Service) httpcontract.Middleware {
    requireService(service, "cors.Middleware")

    return func(next httpcontract.Handler) httpcontract.Handler {
        return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            origin := service.RequestOrigin(request)
            allowOrigin := "" != origin && true == service.OriginAllowed(request, origin)

            if true == allowOrigin && true == service.IsPreflight(request) {
                response := http.EmptyResponse(nethttp.StatusNoContent)
                service.ApplyPreflightHeaders(origin, response.Headers())

                return response, nil
            }

            /* applied before the handler, so a streaming handler that commits its own headers carries them */
            addVaryOrigin(writer.Header())
            if true == allowOrigin {
                service.ApplyResponseHeaders(origin, writer.Header())
            }

            response, nextMiddlewareErr := next(runtimeInstance, writer, request)
            /* a typed nil is handed on as nil, so the kernel answers its empty 204 */
            if true == exception.IsNil(response) {
                return nil, nextMiddlewareErr
            }

            /* written back through SetHeaders, since a response of the application's own may answer a copy from Headers */
            headers := response.Headers()
            if nil == headers {
                headers = make(nethttp.Header)
            }

            /* emitted on every path so a shared cache cannot serve an origin-less body to an allowed origin */
            addVaryOrigin(headers)

            if true == allowOrigin {
                service.ApplyResponseHeaders(origin, headers)
            }

            response.SetHeaders(headers)

            return response, nextMiddlewareErr
        }
    }
}
