package config

import (
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/route"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpcors "github.com/precision-soft/melody/v4/http/cors"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const apiPathSegment = "/api/"

/* AttributeRequestContextReady is the request attribute the required request context listener sets */
const AttributeRequestContextReady = "example.requestContextReady"

func (instance *Module) RegisterEventSubscribers(kernelInstance melodykernelcontract.Kernel) {
    instance.registerSubscribers(kernelInstance.EventDispatcher())
}

/* registerSubscribers installs the application's subscribers on the dispatcher */
func (instance *Module) registerSubscribers(eventDispatcher melodyeventcontract.EventDispatcher) {
    /* the deletion's owner declares which of its listeners still run after a failure, ahead of the subscribers carrying the tags */
    eventDispatcher.DeclareEvent(event.EventUserDeleted, event.UserDeletedEventConfig())

    instance.registerRequiredRequestContextListener(eventDispatcher)
    instance.registerApiExceptionListener(eventDispatcher)

    /* these subscribers live for the process, so the registrations AddSubscriber answers are not kept */
    eventDispatcher.AddSubscriber(
        subscriber.NewProductEventSubscriber(),
    )

    eventDispatcher.AddSubscriber(
        subscriber.NewCategoryEventSubscriber(),
    )

    eventDispatcher.AddSubscriber(
        subscriber.NewCurrencyEventSubscriber(),
    )

    eventDispatcher.AddSubscriber(
        subscriber.NewUserEventSubscriber(),
    )

    eventDispatcher.AddSubscriber(
        subscriber.NewSecurityAuthenticationEventSubscriber(func(request melodyhttpcontract.Request) string {
            return instance.trustedProxyResolver.Resolve(request)
        }),
    )

    /* the tokens go with the account, from the store the token firewalls read: redis when wired, the process's own otherwise */
    eventDispatcher.AddSubscriber(
        subscriber.NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
            return examplesecurity.TokenStoreMustFromRuntime(runtimeInstance).TokenStore()
        }),
    )

    /* without a database there is no enrollment to release */
    if true == instance.catalogueWired {
        eventDispatcher.AddSubscriber(
            subscriber.NewTwoFactorEnrollmentSubscriber(twofactor.StoreFromRuntime),
        )
    }

    instance.registerCorsListeners(eventDispatcher)
    instance.registerRateLimitRequestListener(eventDispatcher)
}

/* corsAllowedHeaderList is what a cross-origin client of the api sends: a json body, the bearer token, an Accept naming the representation */
var corsAllowedHeaderList = []string{"Accept", "Authorization", "Content-Type"}

/* registerCorsListeners wires cors as listeners rather than as the middleware */
func (instance *Module) registerCorsListeners(eventDispatcher melodyeventcontract.EventDispatcher) {
    originList := make([]string, 0)

    for _, origin := range strings.Split(instance.parameterValue(parameterCorsAllowOrigins), ",") {
        trimmed := strings.TrimSpace(origin)
        if "" == trimmed {
            continue
        }

        originList = append(originList, trimmed)
    }

    if 0 == len(originList) {
        return
    }

    corsService := melodyhttpcors.NewService(melodyhttpcors.Config{
        AllowOrigins: originList,
        AllowHeaders: corsAllowedHeaderList,
        MaxAge:       melodybound.Of(600),
    })

    melodyhttpcors.RegisterListeners(eventDispatcher, corsService)
}

/* registerRateLimitRequestListener meters every request on kernel.request, ahead of authentication and access control, so a burst the security chain refuses is charged too */
func (instance *Module) registerRateLimitRequestListener(eventDispatcher melodyeventcontract.EventDispatcher) {
    resolved, resolveErr := melodyconfig.ResolveLimitParameter(
        instance.configuration.MustGet(parameterRequestBudgetPerHour),
        environmentKeyRequestBudgetPerHour,
        requestBudgetPerHourRule,
    )
    if nil != resolveErr {
        melodyexception.Panic(melodyexception.FromError(resolveErr))
    }

    /* the rule's default, zero, is the unset budget: the door stays unwired */
    if 0 == resolved.Value {
        return
    }

    melodyhttpmiddleware.RegisterRateLimitRequestListener(eventDispatcher, requestBudgetLimiter(resolved.Value), requestBudgetConfig(instance.trustedProxyResolver))
}

var requestBudgetPerHourRule = melodybound.Rule[int]{Minimum: 1}

/* requestBudgetWindow is the window the request budget is counted over: the switch names a budget per hour */
const requestBudgetWindow = time.Hour

/* requestBudgetLimiter is the hourly budget, held in this process with redis wired too, so each replica counts its own, and tracking at most 10,000 addresses, the ceiling of the example's other in-process tables */
func requestBudgetLimiter(budget int) *melodyhttpmiddleware.FixedWindowLimiter {
    return melodyhttpmiddleware.NewFixedWindowLimiter("request_budget", budget, requestBudgetWindow, melodyhttpmiddleware.LimiterConfig{
        MaxKeys: melodybound.Of(inProcessWriteThrottleMaxAddresses),
    })
}

/* requestBudgetConfig keys the budget through the trusted-proxy resolver the write throttle uses */
func requestBudgetConfig(trustedProxyResolver *trustedProxyResolver) melodyhttpmiddleware.RateLimitConfig {
    return melodyhttpmiddleware.RateLimitConfig{
        ClientIpResolver: trustedProxyResolver.Resolve,
    }
}

/* registerRequiredRequestContextListener registers a required kernel.request listener that prepares a per-request attribute later stages depend on */
func (instance *Module) registerRequiredRequestContextListener(eventDispatcher melodyeventcontract.EventDispatcher) {
    eventDispatcher.AddListener(
        melodykernelcontract.EventKernelRequest,
        func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
            requestEvent, ok := eventValue.Payload().(*melodyhttp.KernelRequestEvent)
            if false == ok || nil == requestEvent || nil == requestEvent.Request() {
                return nil
            }

            requestEvent.Request().Attributes().Set(AttributeRequestContextReady, true)

            return nil
        },
        melodyeventcontract.ListenerConfig{Priority: 10, Failure: melodyeventcontract.ListenerFailureConfig{Required: true}},
    )
}

/* registerApiExceptionListener answers an error under the api paths and on the sign-in door, which the page reads as json, with the example's json envelope, the refusals of the security chain included */
func (instance *Module) registerApiExceptionListener(eventDispatcher melodyeventcontract.EventDispatcher) {
    eventDispatcher.AddListener(
        melodykernelcontract.EventKernelException,
        func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
            exceptionEvent, ok := eventValue.Payload().(*melodyhttp.KernelExceptionEvent)
            if false == ok || nil == exceptionEvent || nil == exceptionEvent.Request() {
                return nil
            }

            requestUrl := exceptionEvent.Request().HttpRequest().URL
            if false == strings.Contains(requestUrl.Path, apiPathSegment) && melodysecurity.FirewallDoorPathForm(route.LoginDoorPattern) != melodysecurity.FirewallDoorPathForm(melodyhttp.RequestPathAsRouted(requestUrl.EscapedPath())) {
                return nil
            }

            exceptionEvent.SetResponse(presenter.ApiRefusalOfError(runtimeInstance, exceptionEvent.Request(), exceptionEvent.Err(), exceptionEvent.UnavailableRetryAfter()))

            return nil
        },
        melodyeventcontract.ListenerConfig{},
    )
}

var _ melodyapplicationcontract.EventModule = (*Module)(nil)
