package openapi

import (
    "encoding/json"
    nethttp "net/http"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* SpecificationHandler serves the document of the running router, resolving the Registry and the Info from the first request's scope as the generate command does: a container with no registry panics on the resolution as the command does, and one with no info service serves an empty info block. The router and the registry are frozen once the application serves, so the document is built on the first request that succeeds and every later request is served those bytes. */
func SpecificationHandler() httpcontract.Handler {
    var mutex sync.Mutex
    var payload []byte

    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        mutex.Lock()
        defer mutex.Unlock()

        if nil == payload {
            router := melodyhttp.RouterMustFromRuntime(runtimeInstance)

            info := Info{}
            if true == runtimeInstance.Scope().Has(ServiceOpenApiInfo) {
                info = runtime.MustFromRuntime[Info](runtimeInstance, ServiceOpenApiInfo)
            }

            registry := runtime.MustFromRuntime[*Registry](runtimeInstance, ServiceOpenApiRegistry)

            body, marshalErr := json.Marshal(Generate(info, router.RouteDefinitions(), registry))
            if nil != marshalErr {
                return nil, marshalErr
            }

            payload = body
        }

        response := melodyhttp.NewResponse(nethttp.StatusOK, payload)
        response.Headers().Set("Content-Type", melodyhttp.ContentTypeJson)

        return response, nil
    }
}
