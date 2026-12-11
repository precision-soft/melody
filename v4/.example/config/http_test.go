package config

import (
    "bytes"
    "context"
    "errors"
    "fmt"
    "mime/multipart"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "sort"
    "strings"
    "testing"
    "time"

    melodyawss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/.example/handler"
    handlercategory "github.com/precision-soft/melody/v4/.example/handler/category"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    handlerproduct "github.com/precision-soft/melody/v4/.example/handler/product"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/page"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/route"
    "github.com/precision-soft/melody/v4/.example/service"
    examplevalidation "github.com/precision-soft/melody/v4/.example/validation"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodyvalidation "github.com/precision-soft/melody/v4/validation"
)

func TestRegisterCurrencyApiRoutes_RegistersTheFullPatternsAndNamesThroughTheGroup(t *testing.T) {
    router := melodyhttp.NewRouter()

    (&Module{}).registerCurrencyApiRoutes(router)

    expected := map[string]string{
        route.CurrenciesApiReadAllName: route.CurrenciesApiReadAllPattern,
        route.CurrenciesApiCreateName:  route.CurrenciesApiCreatePattern,
        route.CurrenciesApiUpdateName:  route.CurrenciesApiUpdatePattern,
        route.CurrenciesApiDeleteName:  route.CurrenciesApiDeletePattern,
    }

    definitions := router.RouteDefinitions()
    if len(expected) != len(definitions) {
        t.Fatalf("expected %d currency doors, got %d", len(expected), len(definitions))
    }

    for _, definition := range definitions {
        pattern, known := expected[definition.Name()]
        if false == known {
            t.Fatalf("expected only the currency doors' names, got %q", definition.Name())
        }

        if strings.TrimSuffix(pattern, "/") != strings.TrimSuffix(definition.Pattern(), "/") {
            t.Fatalf("expected %s on %s, got %s", definition.Name(), pattern, definition.Pattern())
        }
    }
}

func TestRegisterCategoryApiRoutes_RegistersTheFourDoorsWithTheirMethodsAndBodies(t *testing.T) {
    router := melodyhttp.NewRouter()

    (&Module{}).registerCategoryApiRoutes(router)

    type expectedDoor struct {
        pattern     string
        method      string
        requestType reflect.Type
    }

    expected := map[string]expectedDoor{
        route.CategoriesApiReadAllName: {pattern: route.CategoriesApiReadAllPattern, method: nethttp.MethodGet},
        route.CategoriesApiCreateName:  {pattern: route.CategoriesApiCreatePattern, method: nethttp.MethodPost, requestType: reflect.TypeFor[handlercategory.CreateCategoryRequest]()},
        route.CategoriesApiUpdateName:  {pattern: route.CategoriesApiUpdatePattern, method: nethttp.MethodPut, requestType: reflect.TypeFor[handlercategory.UpdateCategoryRequest]()},
        route.CategoriesApiDeleteName:  {pattern: route.CategoriesApiDeletePattern, method: nethttp.MethodDelete},
    }

    definitions := router.RouteDefinitions()
    if len(expected) != len(definitions) {
        t.Fatalf("expected %d category doors, got %d", len(expected), len(definitions))
    }

    for _, definition := range definitions {
        door, known := expected[definition.Name()]
        if false == known {
            t.Fatalf("expected only the category doors' names, got %q", definition.Name())
        }

        if strings.TrimSuffix(door.pattern, "/") != strings.TrimSuffix(definition.Pattern(), "/") {
            t.Fatalf("expected %s on %s, got %s", definition.Name(), door.pattern, definition.Pattern())
        }

        if methods := definition.Methods(); 1 != len(methods) || door.method != methods[0] {
            t.Fatalf("expected %s answered on %s, got %v", definition.Name(), door.method, methods)
        }

        if door.requestType != definition.RequestType() {
            t.Fatalf("expected %s to declare %v, got %v", definition.Name(), door.requestType, definition.RequestType())
        }
    }
}

func TestAccessTokenRevokeDeviceHandler_SpendsTheWriteBudget(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.buildInProcessCatalogWriteThrottle(melodyclock.NewFrozenClock(time.Unix(1700000000, 0)))
    revokeDevice := moduleInstance.accessTokenRevokeDeviceHandler()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister(containerInstance, melodyconfig.ServiceConfig, func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
        return moduleInstance.configuration, nil
    }, melodycontainer.RegisterOptions{})
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    statusFrom := func() int {
        httpRequest := httptest.NewRequest(nethttp.MethodPost, "/access-token/revoke/device/", strings.NewReader(`not json`))
        httpRequest.Header.Set("Content-Type", "application/json")
        httpRequest.RemoteAddr = "10.1.1.9:41234"
        request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("revoke-device-test", time.Now())})

        response, handlerErr := revokeDevice(runtimeInstance, httptest.NewRecorder(), request)
        if nil != handlerErr {
            var httpException *melodyexception.HttpException
            if false == errors.As(handlerErr, &httpException) {
                t.Fatalf("expected a response or an http exception, got %v", handlerErr)
            }

            return httpException.StatusCode()
        }

        return response.StatusCode()
    }

    for write := 1; write <= catalogWriteAllowance; write++ {
        if status := statusFrom(); nethttp.StatusTooManyRequests == status {
            t.Fatalf("expected call %d of the allowance through the throttle, got 429", write)
        }
    }

    if status := statusFrom(); nethttp.StatusTooManyRequests != status {
        t.Fatalf("expected the device revocation past the write allowance refused 429, got %d", status)
    }
}

func TestPlatformCheckAndAccessTokenDoors_SpendTheWriteBudget(t *testing.T) {
    doors := map[string]func(moduleInstance *Module) melodyhttpcontract.Handler{
        "platform check":    func(moduleInstance *Module) melodyhttpcontract.Handler { return moduleInstance.platformCheckHandler() },
        "access token issue": func(moduleInstance *Module) melodyhttpcontract.Handler { return moduleInstance.accessTokenIssueHandler(64) },
        "access token revoke user": func(moduleInstance *Module) melodyhttpcontract.Handler { return moduleInstance.accessTokenRevokeUserHandler() },
    }

    for name, door := range doors {
        t.Run(name, func(t *testing.T) {
            moduleInstance := &Module{trustedProxyResolver: newTrustedProxyResolver("", time.Now)}
            moduleInstance.buildInProcessCatalogWriteThrottle(melodyclock.NewFrozenClock(time.Unix(1700000000, 0)))

            spend := moduleInstance.throttledWrite(func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
                return melodyhttp.EmptyResponse(nethttp.StatusNoContent), nil
            })
            guarded := door(moduleInstance)

            containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
            runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

            statusFrom := func(handler melodyhttpcontract.Handler) int {
                httpRequest := httptest.NewRequest(nethttp.MethodPost, "/door/", strings.NewReader(`{}`))
                httpRequest.Header.Set("Content-Type", "application/json")
                httpRequest.RemoteAddr = "10.1.1.7:41234"
                request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("door-budget-test", time.Now())})

                response, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request)
                if nil != handlerErr {
                    var httpException *melodyexception.HttpException
                    if false == errors.As(handlerErr, &httpException) {
                        t.Fatalf("expected a response or an http exception, got %v", handlerErr)
                    }

                    return httpException.StatusCode()
                }

                return response.StatusCode()
            }

            for write := 1; write <= catalogWriteAllowance; write++ {
                if status := statusFrom(spend); nethttp.StatusNoContent != status {
                    t.Fatalf("expected write %d of the allowance through, got %d", write, status)
                }
            }

            /* the door's own handler is never reached once the address spent its budget */
            if status := statusFrom(guarded); nethttp.StatusTooManyRequests != status {
                t.Fatalf("expected the %s past the write allowance refused 429, got %d", name, status)
            }
        })
    }
}

func TestBuildInProcessCatalogWriteThrottle_RefusesTheThirtyFirstWriteOfAnAddressInAMinute(t *testing.T) {
    moduleInstance := &Module{trustedProxyResolver: newTrustedProxyResolver("", time.Now)}
    moduleInstance.buildInProcessCatalogWriteThrottle(melodyclock.NewFrozenClock(time.Unix(1700000000, 0)))

    throttled := moduleInstance.throttledWrite(func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return melodyhttp.EmptyResponse(nethttp.StatusNoContent), nil
    })

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    statusFrom := func(peer string) int {
        httpRequest := httptest.NewRequest(nethttp.MethodPost, "/products/api/create/", nil)
        httpRequest.RemoteAddr = peer + ":41234"
        request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("budget-test", time.Now())})

        response, handlerErr := throttled(runtimeInstance, httptest.NewRecorder(), request)
        if nil != handlerErr {
            var httpException *melodyexception.HttpException
            if false == errors.As(handlerErr, &httpException) {
                t.Fatalf("expected a response or an http exception, got %v", handlerErr)
            }

            return httpException.StatusCode()
        }

        return response.StatusCode()
    }

    for write := 1; write <= catalogWriteAllowance; write++ {
        if status := statusFrom("10.1.1.1"); nethttp.StatusNoContent != status {
            t.Fatalf("expected write %d of the allowance through, got %d", write, status)
        }
    }

    if status := statusFrom("10.1.1.1"); nethttp.StatusTooManyRequests != status {
        t.Fatalf("expected the write past the allowance refused 429, got %d", status)
    }

    if status := statusFrom("10.1.1.2"); nethttp.StatusNoContent != status {
        t.Fatalf("expected another address to keep its own budget, got %d", status)
    }
}

func TestBuildInProcessCatalogWriteThrottle_GivesTheSlotOfTheAddressSeenLongestAgoPastItsCeiling(t *testing.T) {
    moduleInstance := &Module{trustedProxyResolver: newTrustedProxyResolver("", time.Now)}
    moduleInstance.buildInProcessCatalogWriteThrottle(melodyclock.NewFrozenClock(time.Unix(1700000000, 0)))

    throttled := moduleInstance.throttledWrite(func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return melodyhttp.EmptyResponse(nethttp.StatusNoContent), nil
    })

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    writeFrom := func(peer string) error {
        httpRequest := httptest.NewRequest(nethttp.MethodPost, "/products/api/create/", nil)
        httpRequest.RemoteAddr = peer + ":41234"
        request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("ceiling-test", time.Now())})

        _, handlerErr := throttled(runtimeInstance, httptest.NewRecorder(), request)

        return handlerErr
    }

    for address := 0; address < inProcessWriteThrottleMaxAddresses; address++ {
        if writeErr := writeFrom(fmt.Sprintf("10.%d.%d.1", address/256, address%256)); nil != writeErr {
            t.Fatalf("expected address %d admitted below the ceiling, got %v", address, writeErr)
        }
    }

    if writeErr := writeFrom("192.0.2.1"); nil != writeErr {
        t.Fatalf("expected an unseen address admitted once %d addresses are tracked, got %v", inProcessWriteThrottleMaxAddresses, writeErr)
    }

    for attempt := 1; attempt < catalogWriteAllowance; attempt++ {
        if writeErr := writeFrom("192.0.2.1"); nil != writeErr {
            t.Fatalf("expected attempt %d of the admitted address inside its budget, got %v", attempt, writeErr)
        }
    }

    var httpException *melodyexception.HttpException
    if writeErr := writeFrom("192.0.2.1"); false == errors.As(writeErr, &httpException) || nethttp.StatusTooManyRequests != httpException.StatusCode() {
        t.Fatalf("expected the admitted address refused 429 past its budget, got %v", writeErr)
    }

    if writeErr := writeFrom("10.0.0.1"); nil != writeErr {
        t.Fatalf("expected the address seen longest ago evicted and back with a full budget, got %v", writeErr)
    }
}

type routeKernel struct {
    melodykernelcontract.Kernel
    router    *melodyhttp.Router
    container melodycontainercontract.Container
}

func (instance *routeKernel) BootRuntime() melodycontainercontract.Runtime {
    return nil
}

func (instance *routeKernel) HttpRouter() melodyhttpcontract.Router {
    return instance.router
}

func (instance *routeKernel) ServiceContainer() melodycontainercontract.Container {
    return instance.container
}

func (instance *routeKernel) Clock() melodyclockcontract.Clock {
    return melodyclock.NewFrozenClock(time.Unix(1700000000, 0))
}

func TestRegisterHttpRoutes_PutsTheBackendSpendingDoorsBehindTheWriteBudget(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.catalogueWired = true
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    client, clientErr := melodyawss3.NewClient("127.0.0.1:9", melodyawss3.Config{AccessKey: "test", SecretKey: "test", Region: "us-east-1", Insecure: true})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }
    moduleInstance.storageClient = client
    moduleInstance.storageBucket = "melody-test"

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
    noContent := func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return melodyhttp.EmptyResponse(nethttp.StatusNoContent), nil
    }

    requestFrom := func(path string) melodyhttpcontract.Request {
        httpRequest := httptest.NewRequest(nethttp.MethodPost, path, nil)
        httpRequest.RemoteAddr = "203.0.113.7:41234"

        return melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("budget-test", time.Now())})
    }

    for attempt := 0; attempt < 30; attempt++ {
        if _, spendErr := moduleInstance.throttledWrite(noContent)(runtimeInstance, httptest.NewRecorder(), requestFrom("/products/api/create/")); nil != spendErr {
            t.Fatalf("attempt %d: expected the budget spent without a refusal, got %v", attempt, spendErr)
        }
    }

    for _, path := range []string{"/outbox/relay", "/products/api/picture/prod-1/", route.EventsPublishPattern} {
        matched, found := router.Match(nethttp.MethodPost, path, "", "http")
        if false == found {
            t.Fatalf("expected a POST route on %s", path)
        }

        _, handlerErr := matched.Handler(runtimeInstance, httptest.NewRecorder(), requestFrom(path))

        var httpException *melodyexception.HttpException
        if false == errors.As(handlerErr, &httpException) || nethttp.StatusTooManyRequests != httpException.StatusCode() {
            t.Fatalf("%s: expected the spent budget refused 429, got %v", path, handlerErr)
        }
    }

    if _, found := router.Match(nethttp.MethodPost, "/messagebus/dispatch", "", "http"); true == found {
        t.Fatalf("expected no route on /messagebus/dispatch: the welcome mail is written by the account creation")
    }

    for _, door := range []struct{ method, path string }{{"POST", "/storage/object"}, {"GET", "/storage/object"}, {"GET", "/storage/object/link"}} {
        if _, found := router.Match(door.method, door.path, "", "http"); true == found {
            t.Fatalf("expected no route on %s %s: an object is stored and read only as a product's picture", door.method, door.path)
        }
    }
}

func TestRegisterHttpRoutes_PutsEveryCatalogueWriteDoorBehindTheWriteBudget(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
    noContent := func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return melodyhttp.EmptyResponse(nethttp.StatusNoContent), nil
    }

    requestFrom := func(method string, path string) melodyhttpcontract.Request {
        httpRequest := httptest.NewRequest(method, path, nil)
        httpRequest.RemoteAddr = "203.0.113.9:41234"

        return melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("budget-test", time.Now())})
    }

    for attempt := 0; attempt < catalogWriteAllowance; attempt++ {
        if _, spendErr := moduleInstance.throttledWrite(noContent)(runtimeInstance, httptest.NewRecorder(), requestFrom(nethttp.MethodPost, route.ProductsApiCreatePattern)); nil != spendErr {
            t.Fatalf("attempt %d: expected the budget spent without a refusal, got %v", attempt, spendErr)
        }
    }

    writeDoors := 0
    for _, definition := range router.RouteDefinitions() {
        pattern := definition.Pattern()
        if false == strings.HasPrefix(pattern, route.CategoriesApiGroupPrefix+"/") &&
            false == strings.HasPrefix(pattern, route.CurrenciesApiGroupPrefix+"/") &&
            false == strings.HasPrefix(pattern, route.ProductsPrefix+"/api/") &&
            false == strings.HasPrefix(pattern, route.UsersPrefix+"/api/") {
            continue
        }

        for _, method := range definition.Methods() {
            if nethttp.MethodPost != method && nethttp.MethodPut != method && nethttp.MethodDelete != method {
                continue
            }

            writeDoors = writeDoors + 1
            path := strings.ReplaceAll(pattern, ":id", "budget-1")
            matched, found := router.Match(method, path, "", "http")
            if false == found {
                t.Fatalf("expected %s %s to match %s", method, path, definition.Name())
            }

            _, handlerErr := matched.Handler(runtimeInstance, httptest.NewRecorder(), requestFrom(method, path))

            var httpException *melodyexception.HttpException
            if false == errors.As(handlerErr, &httpException) || nethttp.StatusTooManyRequests != httpException.StatusCode() {
                t.Fatalf("%s %s: expected the spent budget refused 429, got %v", method, definition.Name(), handlerErr)
            }
        }
    }

    if 13 != writeDoors {
        t.Fatalf("expected the thirteen write doors of categories, currencies, products with the picture upload and users, found %d", writeDoors)
    }
}

func TestBuildOutboxTransport_RefusesWithoutAmqpDsnNamingTheKey(t *testing.T) {
    _, transportErr := moduleWithEnvironment(t, map[string]string{}).buildOutboxTransport()
    if false == errors.Is(transportErr, message.ErrTransportNotConfigured) {
        t.Fatalf("expected the transport refused by name without AMQP_DSN, got %v", transportErr)
    }

    transport, transportErr := moduleWithEnvironment(t, map[string]string{environmentKeyAmqpDsn: "amqp://guest:guest@rabbitmq:5672/"}).buildOutboxTransport()
    if nil != transportErr || nil == transport {
        t.Fatalf("expected the amqp transport with a dsn, got %v (%v)", transport, transportErr)
    }
    _ = transport.CloseWithContext(t.Context())
}

func TestRegisterHttpRoutes_RegistersEachNamedDoorUnderItsPatternAndMethod(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.catalogueWired = true
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    client, clientErr := melodyawss3.NewClient("127.0.0.1:9", melodyawss3.Config{AccessKey: "test", SecretKey: "test", Region: "us-east-1", Insecure: true})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }
    moduleInstance.storageClient = client
    moduleInstance.storageBucket = "melody-test"

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    doors := []struct {
        name    string
        method  string
        pattern string
    }{
        {name: "example.platform.check", method: "GET", pattern: "/platform/check"},
        {name: route.AccessTokenIssueName, method: "POST", pattern: route.AccessTokenIssuePattern},
        {name: route.AccessTokenRevokeDeviceName, method: "POST", pattern: route.AccessTokenRevokeDevicePattern},
        {name: route.AccessTokenRevokeUserName, method: "POST", pattern: route.AccessTokenRevokeUserPattern},
        {name: route.DeviceIdentityName, method: "GET", pattern: route.DeviceIdentityPattern},
        {name: route.LoginPageName, method: "GET", pattern: route.LoginPagePattern},
        {name: route.SecureMeName, method: "GET", pattern: route.SecureMePattern},
        {name: route.InternalWhoamiName, method: "POST", pattern: route.InternalWhoamiPattern},
        {name: "example.twofactor.enroll", method: "POST", pattern: "/twofactor/enroll"},
        {name: "example.twofactor.confirm", method: "POST", pattern: "/twofactor/enroll/confirm"},
        {name: "example.twofactor.status", method: "GET", pattern: "/twofactor/status"},
        {name: "example.twofactor.page", method: "GET", pattern: "/twofactor/"},
        {name: "example.twofactor.verify", method: "POST", pattern: "/twofactor/verify"},
        {name: "example.outbox.relay", method: "POST", pattern: "/outbox/relay"},
        {name: "example.outbox.status", method: "GET", pattern: "/outbox/status"},
        {name: route.ProductsApiPictureUploadName, method: "POST", pattern: route.ProductsApiPicturePattern},
        {name: route.ProductsApiPictureReadName, method: "GET", pattern: route.ProductsApiPicturePattern},
        {name: route.EventsStreamName, method: "GET", pattern: route.EventsStreamPattern},
        {name: route.EventsPublishName, method: "POST", pattern: route.EventsPublishPattern},
    }

    for _, door := range doors {
        definition, found := router.RouteDefinition(door.name)
        if false == found {
            t.Fatalf("expected a route named %s", door.name)
        }

        if strings.TrimSuffix(door.pattern, "/") != strings.TrimSuffix(definition.Pattern(), "/") {
            t.Fatalf("%s: expected the pattern %s, got %s", door.name, door.pattern, definition.Pattern())
        }

        if 1 != len(definition.Methods()) || door.method != definition.Methods()[0] {
            t.Fatalf("%s: expected the one method %s, got %v", door.name, door.method, definition.Methods())
        }

        protection, _ := definition.Attributes()[melodyhttp.RouteAttributeProtection].(melodyhttp.RouteProtectionConfig)
        routeCap, capSet := protection.MaxBodyBytes.Value()
        if expectsOwnCap := route.ProductsApiPictureUploadName == door.name; expectsOwnCap != capSet || (true == capSet && ProductPictureMaxBodyBytes != routeCap) {
            t.Fatalf("%s: expected an own body cap only on the picture upload, got %v", door.name, protection.MaxBodyBytes)
        }
    }
}

func TestRegisterHttpRoutes_HoldsTheIssueDoorToTheConfiguredBoundAndTheRevokeDoorToTheCeiling(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{environmentKeyDeviceIdentifierMaxBytes: "8"})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.catalogueWired = true
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    client, clientErr := melodyawss3.NewClient("127.0.0.1:9", melodyawss3.Config{AccessKey: "test", SecretKey: "test", Region: "us-east-1", Insecure: true})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }
    moduleInstance.storageClient = client
    moduleInstance.storageBucket = "melody-test"

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(containerInstance, melodyrueidis.ServiceTokenStore, func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.GenerationRevocableTokenStore, error) {
        return melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyclock.ServiceClock, func(resolver melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
        return melodyclock.NewSystemClock(), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodylogging.ServiceLogger, func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
        return melodylogging.NewNopLogger(), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyconfig.ServiceConfig, func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
        return moduleInstance.configuration, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyvalidation.ServiceValidator, func(resolver melodycontainercontract.Resolver) (*melodyvalidation.Validator, error) {
        return melodyvalidation.NewValidator(melodyvalidation.ValidatorConfig{}), nil
    }, melodycontainer.RegisterOptions{})
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    callDoor := func(pattern string, deviceIdentifier string) int {
        runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
        firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
            TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
            Name:               "main",
            Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
            MatcherDescription: "prefix /",
        })
        melodysecurity.SecurityContextSetOnRuntime(runtimeInstance, melodysecurity.NewSecurityContext(firewall, melodysecurity.NewAuthenticatedToken("user-2", []string{"ROLE_EDITOR"}, nil)))

        matched, found := router.Match(nethttp.MethodPost, pattern, "", "http")
        if false == found {
            t.Fatalf("expected a POST route on %s", pattern)
        }

        httpRequest := httptest.NewRequest(nethttp.MethodPost, pattern, strings.NewReader(fmt.Sprintf(`{"deviceIdentifier":%q}`, deviceIdentifier)))
        httpRequest.Header.Set("Content-Type", "application/json")

        response, handlerErr := matched.Handler(runtimeInstance, httptest.NewRecorder(), melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("device-bound-test", time.Now())}))
        if nil != handlerErr || nil == response {
            t.Fatalf("%s: expected the door to answer, got %v", pattern, handlerErr)
        }

        return response.StatusCode()
    }

    if status := callDoor(route.AccessTokenIssuePattern, "phone-123"); nethttp.StatusBadRequest != status {
        t.Fatalf("expected the issue door to refuse nine bytes under a bound of eight with 400, got %d", status)
    }

    if status := callDoor(route.AccessTokenRevokeDevicePattern, "phone-123"); nethttp.StatusOK != status {
        t.Fatalf("expected the revoke-device door to admit nine bytes under a bound of eight with 200, got %d", status)
    }
}

func TestSecurityHeaders_CarriesThePagesContentSecurityPolicyOverTheDefaults(t *testing.T) {
    securityHeaders := SecurityHeaders()

    if page.ContentSecurityPolicy != securityHeaders.ContentSecurityPolicy || (melodyhttpmiddleware.SecurityHeadersConfig{ContentSecurityPolicy: page.ContentSecurityPolicy}) != securityHeaders {
        t.Fatalf("expected the default set with the pages' policy, got %+v", securityHeaders)
    }
}

func TestRegisterHttpRoutes_EveryJsonDoorDeclaresARequestTypeTheValidatorAdmits(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.catalogueWired = true
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    client, clientErr := melodyawss3.NewClient("127.0.0.1:9", melodyawss3.Config{AccessKey: "test", SecretKey: "test", Region: "us-east-1", Insecure: true})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }
    moduleInstance.storageClient = client
    moduleInstance.storageBucket = "melody-test"

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    validator := examplevalidation.NewValidator()

    var declared []string
    for _, definition := range router.RouteDefinitions() {
        if nil == definition.RequestType() {
            continue
        }

        declared = append(declared, definition.Name())

        if verifyErr := validator.VerifyType(definition.RequestType()); nil != verifyErr {
            t.Fatalf("%s: expected the request type admitted, got %v", definition.Name(), verifyErr)
        }
    }

    expected := []string{
        route.AccessTokenIssueName,
        route.AccessTokenRevokeDeviceName,
        route.AccessTokenRevokeUserName,
        route.CategoriesApiCreateName,
        route.CategoriesApiUpdateName,
        route.CurrenciesApiCreateName,
        route.CurrenciesApiUpdateName,
        route.ProductsApiCreateName,
        route.ProductsApiUpdateName,
        route.UsersApiCreateName,
        route.UsersApiUpdateName,
    }

    sort.Strings(declared)
    sort.Strings(expected)
    if strings.Join(expected, ",") != strings.Join(declared, ",") {
        t.Fatalf("expected the eleven json doors to declare their type, got %v", declared)
    }
}

func TestCatalogueProductCount_AnswersTheProductServicesCountAndARefusedResolution(t *testing.T) {
    productRepository, buildErr := repository.NewProductRepository(persistence.NewCatalogStorage(nil), nil)
    if nil != buildErr {
        t.Fatalf("build the product repository: %v", buildErr)
    }

    products, allErr := productRepository.All(exampleTestRuntime())
    if nil != allErr || 0 == len(products) {
        t.Fatalf("expected the seeded products, got %d and %v", len(products), allErr)
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister(containerInstance, service.ServiceProductService, func(resolver melodycontainercontract.Resolver) (*service.ProductService, error) {
        return service.NewProductService(productRepository, nil, nil, nil, nil, nil, nil, time.Hour), nil
    }, melodycontainer.RegisterOptions{})

    count, countErr := catalogueProductCount(melodyruntime.NewRun(context.Background(), containerInstance.NewScope()))
    if nil != countErr || len(products) != count {
        t.Fatalf("expected %d products counted, got %d and %v", len(products), count, countErr)
    }

    if _, refusedErr := catalogueProductCount(exampleTestRuntime()); nil == refusedErr {
        t.Fatalf("expected a runtime without the product service refused")
    }
}

func TestRegisterHttpRoutes_TheLocalizedCatalogueMatchesEachServedLocaleAndNoOther(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    for _, locale := range route.CatalogueLocaleList() {
        matched, found := router.Match(nethttp.MethodGet, "/"+locale+"/catalogue/", "", "http")
        if false == found || route.CatalogueLocalizedPageName != matched.RouteAttributes[melodyhttp.RouteAttributeName] {
            t.Fatalf("expected /%s/catalogue/ served by the localized page", locale)
        }
    }

    for _, path := range []string{"/de/catalogue/", "/RO/catalogue/", "/ro-ro/catalogue/"} {
        if _, found := router.Match(nethttp.MethodGet, path, "", "http"); true == found {
            t.Fatalf("expected %s matched by no route", path)
        }
    }
}

func TestProductPictureMaxBodyBytes_HoldsTheLargestPictureInItsEnvelopeAboveTheApplicationsCap(t *testing.T) {
    body := &bytes.Buffer{}
    writer := multipart.NewWriter(body)

    part, partErr := writer.CreateFormFile(handlerproduct.PictureFormField, strings.Repeat("p", 255)+".png")
    if nil != partErr {
        t.Fatalf("part: %v", partErr)
    }
    _, _ = part.Write(bytes.Repeat([]byte{7}, service.ProductPictureMaximumBytes))
    _ = writer.Close()

    if ProductPictureMaxBodyBytes < int64(body.Len()) || 65536 >= ProductPictureMaxBodyBytes {
        t.Fatalf("expected the route's cap %d to hold a %d-byte envelope of the largest picture and to sit above the application's 64 KiB", ProductPictureMaxBodyBytes, body.Len())
    }
}

func TestLoginPage_NamesTheSeededAccountsInDevelopmentOnly(t *testing.T) {
    if hint := moduleWithEnvironment(t, map[string]string{melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentDevelopment}).loginSeededCredentialsHint(); handler.LoginSeededCredentialsHint != hint {
        t.Fatalf("expected development to name the seeded accounts, got %q", hint)
    }

    if hint := moduleWithEnvironment(t, map[string]string{melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentProduction, melodyconfig.SecretKey: "example-test-framework-secret-0123456789"}).loginSeededCredentialsHint(); "" != hint {
        t.Fatalf("expected production, which seeds no account, to name none, got %q", hint)
    }
}
