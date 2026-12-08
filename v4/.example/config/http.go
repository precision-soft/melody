package config

import (
    "reflect"

    outboxintegration "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/handler"
    "github.com/precision-soft/melody/v4/.example/handler/accesstoken"
    handlercategory "github.com/precision-soft/melody/v4/.example/handler/category"
    handlercurrency "github.com/precision-soft/melody/v4/.example/handler/currency"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    handlerinternalauth "github.com/precision-soft/melody/v4/.example/handler/internalauth"
    handleroutbox "github.com/precision-soft/melody/v4/.example/handler/outbox"
    handlerproduct "github.com/precision-soft/melody/v4/.example/handler/product"
    handlerreport "github.com/precision-soft/melody/v4/.example/handler/report"
    handlersecure "github.com/precision-soft/melody/v4/.example/handler/secure"
    handlertwofactor "github.com/precision-soft/melody/v4/.example/handler/twofactor"
    handleruser "github.com/precision-soft/melody/v4/.example/handler/user"
    "github.com/precision-soft/melody/v4/.example/page"
    "github.com/precision-soft/melody/v4/.example/route"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
    bun "github.com/uptrace/bun"
)

/* ProductPictureMaxBodyBytes is the picture upload's own body cap, above the application's MELODY_HTTP_MAX_REQUEST_BODY_BYTES: the largest picture and the multipart envelope around it */
const ProductPictureMaxBodyBytes = service.ProductPictureMaximumBytes + 64<<10

func SecurityHeaders() melodyhttpmiddleware.SecurityHeadersConfig {
    return melodyhttpmiddleware.SecurityHeadersConfig{ContentSecurityPolicy: page.ContentSecurityPolicy}
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    router := kernelInstance.HttpRouter()

    /* exposed and zoned public as working proof of melody:routes:manifest */
    router.Handle(
        route.HealthPattern,
        handler.HealthHandler(instance.applicationVersion),
        melodyhttp.RouteOptions{Name: route.HealthName, Methods: []string{"GET"}, Attributes: melodyhttp.ExposedRouteAttributes(melodyhttp.RouteZonePublic)},
    )

    /* zoned internal, not public: the document lists every path and is ROLE_ADMIN's alone */
    router.Handle(
        route.OpenApiPattern,
        melodyopenapi.SpecificationHandler(),
        melodyhttp.RouteOptions{Name: route.OpenApiName, Methods: []string{"GET"}, Attributes: melodyhttp.ExposedRouteAttributes(melodyhttp.RouteZoneInternal)},
    )

    /* the write budget is built before the first door it guards */
    if true == instance.redisConfigured() {
        instance.buildCatalogWriteThrottle()
    } else {
        instance.buildInProcessCatalogWriteThrottle(kernelInstance.Clock())
    }

    router.Handle(route.PlatformCheckPattern, instance.platformCheckHandler(), melodyhttp.RouteOptions{Name: route.PlatformCheckName, Methods: []string{"GET"}})

    /* the example.metrics route is contributed by the opentelemetry module */

    /* the /ws route is contributed by the websocket module */

    deviceIdentifierMaximumBytes := instance.deviceIdentifierMaximumBytes()
    router.Handle(route.AccessTokenIssuePattern, instance.accessTokenIssueHandler(deviceIdentifierMaximumBytes), melodyhttp.RouteOptions{Name: route.AccessTokenIssueName, Methods: []string{"POST"}, RequestType: reflect.TypeFor[accesstoken.IssueRequest]()})
    router.Handle(route.AccessTokenRevokeDevicePattern, instance.accessTokenRevokeDeviceHandler(), melodyhttp.RouteOptions{Name: route.AccessTokenRevokeDeviceName, Methods: []string{"POST"}, RequestType: reflect.TypeFor[accesstoken.RevokeDeviceRequest]()})
    router.Handle(route.AccessTokenRevokeUserPattern, instance.accessTokenRevokeUserHandler(), melodyhttp.RouteOptions{Name: route.AccessTokenRevokeUserName, Methods: []string{"POST"}, RequestType: reflect.TypeFor[accesstoken.RevokeUserRequest]()})
    router.Handle(route.DeviceIdentityPattern, handlersecure.MeHandler(), melodyhttp.RouteOptions{Name: route.DeviceIdentityName, Methods: []string{"GET"}})

    router.Handle(route.LoginPagePattern, handler.LoginPageHandler(instance.loginSeededCredentialsHint()), melodyhttp.RouteOptions{Name: route.LoginPageName, Methods: []string{"GET"}})

    secondFactorReplayGuard := instance.buildSecondFactorReplayGuard(kernelInstance.Clock())

    /* the sign-in door is declared in RegisterSecurity, before the kernel-built parts of its chain exist, so they are handed over here */
    loginAuthentication := instance.buildLoginAuthentication(kernelInstance.Clock(), secondFactorReplayGuard)
    instance.loginDoorAuthenticator.Bind(loginAuthentication)

    /* no typed nil behind a sign-in without a budget */
    var secondFactorBudget handlertwofactor.FactorBudget
    if budget := loginAuthentication.Budget(); nil != budget {
        secondFactorBudget = budget
    }

    router.Handle(route.RoutesPattern, handler.RoutesHandler(), frontendRoute(route.RoutesName, "GET"))
    router.Handle(route.CataloguePagePattern, handler.CataloguePageHandler(catalogueProductCount), frontendRoute(route.CataloguePageName, "GET"))
    router.Handle(route.CatalogueLocalizedPagePattern, handler.CataloguePageHandler(catalogueProductCount), localizedFrontendRoute(route.CatalogueLocalizedPageName, "GET", route.CatalogueLocaleList()))

    router.Handle(route.SecureMePattern, handlersecure.MeHandler(), melodyhttp.RouteOptions{Name: route.SecureMeName, Methods: []string{"GET"}})

    router.Handle(route.InternalWhoamiPattern, handlerinternalauth.WhoamiHandler(), melodyhttp.RouteOptions{Name: route.InternalWhoamiName, Methods: []string{"POST"}})

    /* resolved at each request, so a store its migration refused answers 503 until it heals */
    /* the enroll, confirm and verify doors share the sign-in's replay memory and budget, so a code is spent once across them */
    if true == instance.catalogueWired {
        router.Handle(route.TwoFactorPagePattern, handlertwofactor.PageHandler(), frontendRoute(route.TwoFactorPageName, "GET"))
        router.Handle(route.TwoFactorEnrollPattern, handlertwofactor.EnrollHandler(twofactor.StoreFromRuntime, secondFactorReplayGuard, secondFactorBudget, checkEnrollmentPassword), frontendRoute(route.TwoFactorEnrollName, "POST"))
        router.Handle(route.TwoFactorConfirmPattern, handlertwofactor.ConfirmHandler(twofactor.StoreFromRuntime, secondFactorReplayGuard, secondFactorBudget), frontendRoute(route.TwoFactorConfirmName, "POST"))
        router.Handle(route.TwoFactorStatusPattern, handlertwofactor.StatusHandler(twofactor.StoreFromRuntime), frontendRoute(route.TwoFactorStatusName, "GET"))
        router.Handle(route.TwoFactorVerifyPattern, handlertwofactor.VerifyHandler(twofactor.StoreFromRuntime, secondFactorReplayGuard, secondFactorBudget), melodyhttp.RouteOptions{Name: route.TwoFactorVerifyName, Methods: []string{"POST"}})
    }

    /* the lazy handles resolve at the first request, so registering the routes touches neither the outbox schema nor the transport */
    if true == instance.catalogueWired {
        outboxStore := melodycontainer.Lazy[*outboxintegration.Store](kernelInstance.ServiceContainer(), outboxintegration.ServiceStore)
        outboxRelay := melodycontainer.Lazy[*outboxintegration.Relay](kernelInstance.ServiceContainer(), outboxintegration.ServiceRelay)

        catalogueDatabase := melodycontainer.Lazy[*bun.DB](kernelInstance.ServiceContainer(), serviceDatabase)

        router.Handle(route.OutboxRelayPattern, instance.throttledWrite(handleroutbox.RelayHandler(outboxRelay)), melodyhttp.RouteOptions{Name: route.OutboxRelayName, Methods: []string{"POST"}})
        router.Handle(route.OutboxStatusPattern, handleroutbox.StatusHandler(catalogueDatabase, outboxStore), melodyhttp.RouteOptions{Name: route.OutboxStatusName, Methods: []string{"GET"}})
    }

    router.Handle(route.EventsStreamPattern, handlerevent.StreamHandler(instance.eventStreamSlots, instance.eventStreamRevision()), melodyhttp.RouteOptions{Name: route.EventsStreamName, Methods: []string{"GET"}})
    router.Handle(route.EventsPublishPattern, instance.throttledWrite(handlerevent.PublishHandler(instance.messageBusDispatch)), melodyhttp.RouteOptions{Name: route.EventsPublishName, Methods: []string{"POST"}})

    /* exposed: the admin SPA generates every one of their URLs by name */
    router.Handle(route.ReportsApiHistoryPattern, handlerreport.ApiHistoryHandler(), frontendRoute(route.ReportsApiHistoryName, "GET"))
    router.Handle(route.ReportsApiExportPattern, handlerreport.ApiExportHandler(), frontendRoute(route.ReportsApiExportName, "GET"))

    instance.registerCategoryApiRoutes(router)
    instance.registerCurrencyApiRoutes(router)

    router.Handle(route.ProductsListPagePattern, handlerproduct.ListPageHandler(), frontendRoute(route.ProductsListPageName, "GET"))
    router.Handle(route.ProductsCreatePagePattern, handlerproduct.CreatePageHandler(), frontendRoute(route.ProductsCreatePageName, "GET"))
    router.Handle(route.ProductsUpdatePagePattern, handlerproduct.UpdatePageHandler(), frontendRoute(route.ProductsUpdatePageName, "GET"))
    router.Handle(route.ProductsApiCreatePattern, instance.throttledWrite(handlerproduct.ApiCreateHandler()), frontendJsonRoute(route.ProductsApiCreateName, "POST", reflect.TypeFor[handlerproduct.CreateProductRequest]()))
    router.Handle(route.ProductsApiReadAllPattern, handlerproduct.ApiReadAllHandler(), frontendRoute(route.ProductsApiReadAllName, "GET"))
    router.Handle(route.ProductsApiReadPattern, handlerproduct.ApiReadHandler(), frontendRoute(route.ProductsApiReadName, "GET"))
    router.Handle(route.ProductsApiUpdatePattern, instance.throttledWrite(handlerproduct.ApiUpdateHandler()), frontendJsonRoute(route.ProductsApiUpdateName, "PUT", reflect.TypeFor[handlerproduct.UpdateProductRequest]()))
    /* the S3 storage with S3_ENDPOINT, the local disk otherwise, resolved at each request, so the first upload after an outage checks the bucket again */
    pictureStorage := melodycontainer.Lazy[melodystoragecontract.Storage](kernelInstance.ServiceContainer(), melodystorage.ServiceStorage)

    router.Handle(route.ProductsApiDeletePattern, instance.throttledWrite(handlerproduct.ApiDeleteHandler(pictureStorage)), frontendRoute(route.ProductsApiDeleteName, "DELETE"))

    /* the one route whose body may outgrow the application's cap carries its own, so no other door is raised with it */
    pictureUploadOptions := frontendRoute(route.ProductsApiPictureUploadName, "POST")
    pictureUploadOptions.Protection = melodyhttp.RouteProtectionConfig{MaxBodyBytes: melodybound.Of(ProductPictureMaxBodyBytes)}
    router.Handle(route.ProductsApiPicturePattern, instance.throttledWrite(handlerproduct.ApiPictureUploadHandler(pictureStorage)), pictureUploadOptions)
    router.Handle(route.ProductsApiPicturePattern, handlerproduct.ApiPictureReadHandler(pictureStorage), frontendRoute(route.ProductsApiPictureReadName, "GET"))

    router.Handle(route.UsersListPagePattern, handleruser.ListPageHandler(), frontendRoute(route.UsersListPageName, "GET"))
    router.Handle(route.UsersCreatePagePattern, handleruser.CreatePageHandler(), frontendRoute(route.UsersCreatePageName, "GET"))
    router.Handle(route.UsersUpdatePagePattern, handleruser.UpdatePageHandler(), frontendRoute(route.UsersUpdatePageName, "GET"))
    router.Handle(route.UsersApiCreatePattern, instance.throttledWrite(handleruser.ApiCreateHandler()), frontendJsonRoute(route.UsersApiCreateName, "POST", reflect.TypeFor[handleruser.CreateUserRequest]()))
    router.Handle(route.UsersApiReadAllPattern, handleruser.ApiReadAllHandler(), frontendRoute(route.UsersApiReadAllName, "GET"))
    router.Handle(route.UsersApiReadPattern, handleruser.ApiReadHandler(), frontendRoute(route.UsersApiReadName, "GET"))
    router.Handle(route.UsersApiUpdatePattern, instance.throttledWrite(handleruser.ApiUpdateHandler()), frontendJsonRoute(route.UsersApiUpdateName, "PUT", reflect.TypeFor[handleruser.UpdateUserRequest]()))
    router.Handle(route.UsersApiDeletePattern, instance.throttledWrite(handleruser.ApiDeleteHandler()), frontendRoute(route.UsersApiDeleteName, "DELETE"))
}

func (instance *Module) registerCategoryApiRoutes(router melodyhttpcontract.Router) {
    categoryApi := router.Group(
        melodyhttpcontract.GroupConfig{
            PathPrefix: route.CategoriesApiGroupPrefix,
            NamePrefix: route.CategoriesApiGroupNamePrefix,
        },
    )
    categoryApi.Handle(route.CategoriesApiReadAllRelativePattern, handlercategory.ApiReadAllHandler(), frontendRoute(route.CategoriesApiReadAllRelativeName, "GET"))
    categoryApi.Handle(route.CategoriesApiCreateRelativePattern, instance.throttledWrite(handlercategory.ApiCreateHandler()), frontendJsonRoute(route.CategoriesApiCreateRelativeName, "POST", reflect.TypeFor[handlercategory.CreateCategoryRequest]()))
    categoryApi.Handle(route.CategoriesApiUpdateRelativePattern, instance.throttledWrite(handlercategory.ApiUpdateHandler()), frontendJsonRoute(route.CategoriesApiUpdateRelativeName, "PUT", reflect.TypeFor[handlercategory.UpdateCategoryRequest]()))
    categoryApi.Handle(route.CategoriesApiDeleteRelativePattern, instance.throttledWrite(handlercategory.ApiDeleteHandler()), frontendRoute(route.CategoriesApiDeleteRelativeName, "DELETE"))
}

func (instance *Module) registerCurrencyApiRoutes(router melodyhttpcontract.Router) {
    currencyApi := router.Group(
        melodyhttpcontract.GroupConfig{
            PathPrefix: route.CurrenciesApiGroupPrefix,
            NamePrefix: route.CurrenciesApiGroupNamePrefix,
        },
    )
    currencyApi.Handle(route.CurrenciesApiReadAllRelativePattern, handlercurrency.ApiReadAllHandler(), frontendRoute(route.CurrenciesApiReadAllRelativeName, "GET"))
    currencyApi.Handle(route.CurrenciesApiCreateRelativePattern, instance.throttledWrite(handlercurrency.ApiCreateHandler()), frontendJsonRoute(route.CurrenciesApiCreateRelativeName, "POST", reflect.TypeFor[handlercurrency.CreateCurrencyRequest]()))
    currencyApi.Handle(route.CurrenciesApiUpdateRelativePattern, instance.throttledWrite(handlercurrency.ApiUpdateHandler()), frontendJsonRoute(route.CurrenciesApiUpdateRelativeName, "PUT", reflect.TypeFor[handlercurrency.UpdateCurrencyRequest]()))
    currencyApi.Handle(route.CurrenciesApiDeleteRelativePattern, instance.throttledWrite(handlercurrency.ApiDeleteHandler()), frontendRoute(route.CurrenciesApiDeleteRelativeName, "DELETE"))
}

func frontendRoute(name string, method string) melodyhttpcontract.RouteOptions {
    return melodyhttp.RouteOptions{Name: name, Methods: []string{method}, Attributes: melodyhttp.ExposedRouteAttributes(melodyhttp.RouteZoneFrontend)}
}

func catalogueProductCount(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    productService, resolveErr := melodyruntime.FromRuntime[*service.ProductService](runtimeInstance, service.ServiceProductService)
    if nil != resolveErr {
        return 0, resolveErr
    }

    return productService.Count(runtimeInstance)
}

func localizedFrontendRoute(name string, method string, localeList []string) melodyhttpcontract.RouteOptions {
    options := frontendRoute(name, method)
    options.Locales = localeList

    return options
}

/* declares the bound body type so the boot verifies its validate tags */
func frontendJsonRoute(name string, method string, requestType reflect.Type) melodyhttpcontract.RouteOptions {
    options := frontendRoute(name, method)
    options.RequestType = requestType

    return options
}

func (instance *Module) loginSeededCredentialsHint() string {
    if false == instance.isDevelopment() {
        return ""
    }

    return handler.LoginSeededCredentialsHint
}

var _ melodyapplicationcontract.HttpModule = (*Module)(nil)

/* the counter lives in redis so replicas share one limit; with redis unreachable it fails closed */
func (instance *Module) buildCatalogWriteThrottle() {
    limiter := &runtimeResolvedRateLimiter{serviceName: serviceCatalogWriteLimiter}

    instance.loginDoorLimiter.bind(limiter)

    instance.catalogWriteThrottle = melodyhttpmiddleware.RateLimitMiddleware(limiter, melodyhttpmiddleware.RateLimitConfig{
        ClientIpResolver: instance.trustedProxyResolver.Resolve,
    })
}

/* limits this process only; past 10,000 addresses the longest-unseen one whose budget is not spent is evicted, and a newcomer waits while every one is spent */
func (instance *Module) buildInProcessCatalogWriteThrottle(clockInstance melodyclockcontract.Clock) {
    limiter := melodyhttpmiddleware.NewSlidingWindowLimiter(catalogWriteLimiterName, catalogWriteAllowance, catalogWriteWindow, melodyhttpmiddleware.LimiterConfig{
        MaxKeys: melodybound.Of(inProcessWriteThrottleMaxAddresses),
        Clock:   clockInstance,
    })

    instance.loginDoorLimiter.bind(limiter)

    instance.catalogWriteThrottle = melodyhttpmiddleware.RateLimitMiddleware(limiter, melodyhttpmiddleware.RateLimitConfig{
        ClientIpResolver: instance.trustedProxyResolver.Resolve,
    })
}

/* every call raises a device counter the store keeps, so the device revocation spends the write budget as the other writes do */
func (instance *Module) accessTokenRevokeDeviceHandler() melodyhttpcontract.Handler {
    return instance.throttledWrite(melodyhttp.JsonHandler(accesstoken.RevokeDevice, melodyhttp.JsonHandlerConfig{}))
}

/* every call stores a token for an hour, so the issue spends the write budget as the device revocation does */
func (instance *Module) accessTokenIssueHandler(deviceIdentifierMaximumBytes int) melodyhttpcontract.Handler {
    return instance.throttledWrite(melodyhttp.JsonHandler(accesstoken.Issue(deviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}))
}

func (instance *Module) accessTokenRevokeUserHandler() melodyhttpcontract.Handler {
    return instance.throttledWrite(melodyhttp.JsonHandler(accesstoken.RevokeUser, melodyhttp.JsonHandlerConfig{}))
}

/* every call takes the distributed lock and writes, reads and removes an object in storage */
func (instance *Module) platformCheckHandler() melodyhttpcontract.Handler {
    return instance.throttledWrite(handler.PlatformCheckHandler())
}

/* reads are left unthrottled on purpose: a catalogue is meant to be browsed */
func (instance *Module) throttledWrite(next melodyhttpcontract.Handler) melodyhttpcontract.Handler {
    if nil == instance.catalogWriteThrottle {
        return next
    }

    return instance.catalogWriteThrottle(next)
}

/* the sign-in door is declared before the budget is built */
type lateBoundRateLimiter struct {
    limiter melodyhttpcontract.RateLimiter
}

func (instance *lateBoundRateLimiter) bind(limiter melodyhttpcontract.RateLimiter) {
    instance.limiter = limiter
}

func (instance *lateBoundRateLimiter) Allow(runtimeInstance melodycontainercontract.Runtime, key string, options melodyhttpcontract.AllowOptions) (melodyhttpcontract.RateLimitDecision, error) {
    return instance.limiter.Allow(runtimeInstance, key, options)
}

func (instance *lateBoundRateLimiter) Reset(runtimeInstance melodycontainercontract.Runtime, key string) error {
    return instance.limiter.Reset(runtimeInstance, key)
}

func (instance *lateBoundRateLimiter) Refund(runtimeInstance melodycontainercontract.Runtime, key string, units int, options melodyhttpcontract.RefundOptions) error {
    return instance.limiter.Refund(runtimeInstance, key, units, options)
}

var _ melodyhttpcontract.RateLimiter = (*lateBoundRateLimiter)(nil)
