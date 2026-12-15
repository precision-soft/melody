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

/* SpecificationHandler builds the document on the first request that succeeds and serves those bytes after, since the router and the registry are frozen once the application serves */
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

            document, generateErr := Generate(GenerateOptions{Info: info, RouteDefinitions: router.RouteDefinitions(), Registry: registry})
            if nil != generateErr {
                return nil, generateErr
            }

            body, marshalErr := json.Marshal(document)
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
