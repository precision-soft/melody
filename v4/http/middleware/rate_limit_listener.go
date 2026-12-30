package middleware

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
)

/* RateLimitRequestListenerPriority places the limiter ahead of token resolution (50) and access control (20), so a request over budget is answered before it pays an authenticator round. */
const RateLimitRequestListenerPriority = 200

/* RegisterRateLimitRequestListener meters every request still unanswered on kernel.request; see .documentation/package/HTTP.md. */
func RegisterRateLimitRequestListener(
    eventDispatcher eventcontract.EventDispatcher,
    limiter httpcontract.RateLimiter,
    config RateLimitConfig,
) {
    /* a typed-nil limiter is refused, as the middleware door refuses it */
    gate := newRateLimitGate(limiter, config, "limiter is required for rate limit request listener", "RegisterRateLimitRequestListener")

    eventDispatcher.AddListener(
        kernelcontract.EventKernelRequest,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requestEvent, ok := eventValue.Payload().(*http.KernelRequestEvent)
            if false == ok || nil == requestEvent || true == exception.IsNil(requestEvent.Request()) {
                return nil
            }

            gate.Apply(runtimeInstance, requestEvent)

            return nil
        },
        eventcontract.ListenerConfig{Priority: RateLimitRequestListenerPriority, Failure: eventcontract.ListenerFailureConfig{MaySkipRequiredListeners: true}},
    )
}

/* NewRateLimitGate is the request listener's decision for a door that meters only its own requests. */
func NewRateLimitGate(limiter httpcontract.RateLimiter, config RateLimitConfig) *RateLimitGate {
    return newRateLimitGate(limiter, config, "limiter is required for rate limit gate", "NewRateLimitGate")
}

func newRateLimitGate(limiter httpcontract.RateLimiter, config RateLimitConfig, refusalMessage string, door string) *RateLimitGate {
    return &RateLimitGate{settings: resolveRateLimitConfig(limiter, config, refusalMessage, door)}
}

type RateLimitGate struct {
    settings rateLimitSettings
}

/* Apply charges the request and reports whether it stops it, over budget or because a store could not answer, in which case the event already carries the answer or the refusal. */
func (instance *RateLimitGate) Apply(runtimeInstance containercontract.Runtime, requestEvent *http.KernelRequestEvent) bool {
    request := requestEvent.Request()

    decision, unavailableErr := allowRequestUnderLimit(instance.settings, runtimeInstance, request)

    /* a denial from a store that could not answer is refused with the marked error, 503 with Retry-After, and the limit handler is not called */
    if nil != unavailableErr {
        requestEvent.Refuse(unavailableErr)

        return true
    }

    if true == decision.Allowed {
        return false
    }

    response, limitErr := instance.settings.onLimitExceeded(request, decision)

    if false == exception.IsNil(limitErr) {
        http.CloseDiscardedResponseBody(response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

        requestEvent.Refuse(withDecisionRetryAfterError(limitErr, decision))

        return true
    }

    /* IsNil, since the application's handler may answer a typed-nil response, which would leave the refused request served */
    if false == exception.IsNil(response) {
        requestEvent.SetResponse(withDecisionRetryAfter(response, decision))

        return true
    }

    /* a limit handler that answered neither response nor error still refused the request */
    requestEvent.SetResponse(withDecisionRetryAfter(http.JsonErrorResponseFor(request, nethttp.StatusTooManyRequests, "too many requests"), decision))

    return true
}
