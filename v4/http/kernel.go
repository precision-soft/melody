package http

import (
    "context"
    nethttp "net/http"
    "runtime/debug"
    "slices"
    "sort"
    "strings"
    "sync/atomic"
    "time"
    "unicode"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/httpkernelseam"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type MethodPolicy = httpcontract.MethodPolicy

/* KernelConfig is what the http kernel is built with, its one source; the zero value is the framework's. */
type KernelConfig struct {
    /* MethodPolicy decides whether HEAD falls back to GET and whether an unrouted OPTIONS is answered. */
    MethodPolicy MethodPolicy

    /* ForwardedHeadersPolicy decides whether the direct peer's forwarded headers are believed; an unparsable trusted-proxy entry is refused by name, and the list is copied. */
    ForwardedHeadersPolicy httpcontract.ForwardedHeadersPolicy

    /* SessionCookiePolicy is the session cookie's name, path, domain, SameSite and Secure; a name that is not a cookie token is refused, and SameSite=None with Secure never, since every current browser drops such a cookie. */
    SessionCookiePolicy httpcontract.SessionCookiePolicy

    /* SessionPolicy decides how a session its storage cannot answer is served. */
    SessionPolicy httpcontract.SessionPolicy

    /* Middlewares wrap the matched handler only, a response a listener produced being written without them; an application registers its own through RegisterHttpMiddlewares and refuses this field. */
    Middlewares []httpcontract.Middleware

    /* NotFoundHandler answers a path no route matches; nil is the framework's 404. */
    NotFoundHandler httpcontract.Handler

    /* JsonMediaTypeUnchecked lets every json body the kernel binds be read whatever its Content-Type. */
    JsonMediaTypeUnchecked bool

    /* UnavailableRetryAfter is the Retry-After of an infrastructure-failure 503: 5s when left out, 1s to 1h in whole seconds, since a hint over an hour sends a client away from an outage that lasts seconds, unlimited refused. */
    UnavailableRetryAfter bound.Duration
}

type kernelPolicies struct {
    methodPolicy           MethodPolicy
    forwardedHeadersPolicy httpcontract.ForwardedHeadersPolicy
    forwardedHeadersView   *forwardedHeadersPolicyView
    sessionCookiePolicy    httpcontract.SessionCookiePolicy
    sessionPolicy          httpcontract.SessionPolicy
    jsonMediaTypeUnchecked bool
}

/* NewKernel is the one way to configure a kernel: a field its rule refuses panics naming the field. */
func NewKernel(router httpcontract.Router, kernelConfig KernelConfig) *Kernel {
    kernel := &Kernel{
        router:      router,
        middlewares: make([]httpcontract.Middleware, 0),
    }

    kernel.applyKernelConfig(kernelConfig)

    return kernel
}

type Kernel struct {
    router                httpcontract.Router
    middlewares           []httpcontract.Middleware
    notFoundHandler       httpcontract.Handler
    policies              kernelPolicies
    unavailableRetryAfter time.Duration
    middlewaresInstalled  bool
    /* the shutdown's only measure of a hijacked connection, which net/http's Shutdown does not wait for */
    openRequestScopes atomic.Int64
    /* atomic, since an installation racing the first request is what it exists to catch */
    serving atomic.Bool
}

/* OpenRequestScopes reports how many request scopes are open, hijacked connections included. */
func (instance *Kernel) OpenRequestScopes() int64 {
    return instance.openRequestScopes.Load()
}

/* a browser drops a __Host- cookie that names a domain or a path under the root, and either prefixed one that is not Secure */
func refuseSessionCookiePolicyAgainstItsPrefix(policy httpcontract.SessionCookiePolicy) {
    field := ""
    switch {
    case true == hasCookiePrefix(policy.Name, cookiePrefixHost) && "" != policy.Domain:
        field = "SessionCookiePolicy.Domain"
    case true == hasCookiePrefix(policy.Name, cookiePrefixHost) && "/" != resolveSessionCookiePath(policy):
        field = "SessionCookiePolicy.Path"
    case true == isSecureCookieName(policy.Name) && httpcontract.SessionCookieSecureNever == policy.Secure:
        field = "SessionCookiePolicy.Secure"
    }

    if "" == field {
        return
    }

    exception.Panic(
        exception.NewError(
            "the session cookie's __Host- or __Secure- name asks for what the policy denies, so every current browser drops the cookie and no session sticks: both need Secure, and __Host- the path / and no domain",
            exceptioncontract.Context{"field": field},
            nil,
        ),
    )
}

func (instance *Kernel) applyKernelConfig(kernelConfig KernelConfig) {
    if validationErr := internal.ValidateTrustedProxyList(kernelConfig.ForwardedHeadersPolicy.TrustedProxies); nil != validationErr {
        exception.Panic(validationErr)
    }

    if nethttp.SameSiteNoneMode == resolveSessionCookieSameSite(kernelConfig.SessionCookiePolicy) && httpcontract.SessionCookieSecureNever == kernelConfig.SessionCookiePolicy.Secure {
        exception.Panic(
            exception.NewError(
                "the session cookie policy sets SameSite=None with Secure never, which every current browser drops, so no session sticks; write Secure always or auto, or another SameSite",
                exceptioncontract.Context{
                    "field":    "SessionCookiePolicy.Secure",
                    "sameSite": "None",
                },
                nil,
            ),
        )
    }

    refuseSessionCookiePolicyAgainstItsPrefix(kernelConfig.SessionCookiePolicy)

    if "" != kernelConfig.SessionCookiePolicy.Name {
        if nameErr := (&nethttp.Cookie{Name: kernelConfig.SessionCookiePolicy.Name}).Valid(); nil != nameErr {
            exception.Panic(
                exception.NewError(
                    "the session cookie policy names the cookie with a name that is not a cookie token",
                    exceptioncontract.Context{
                        "field": "SessionCookiePolicy.Name",
                        "name":  internal.BoundDiagnosticText(kernelConfig.SessionCookiePolicy.Name),
                    },
                    nameErr,
                ),
            )
        }
    }

    unavailableRetryAfter, resolveErr := config.ResolveUnavailableRetryAfter(kernelConfig.UnavailableRetryAfter, "KernelConfig.UnavailableRetryAfter")
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    forwardedHeadersPolicy := kernelConfig.ForwardedHeadersPolicy
    forwardedHeadersPolicy.TrustedProxies = copyStringList(forwardedHeadersPolicy.TrustedProxies)

    instance.policies = kernelPolicies{
        methodPolicy:           kernelConfig.MethodPolicy,
        forwardedHeadersPolicy: forwardedHeadersPolicy,
        forwardedHeadersView:   &forwardedHeadersPolicyView{policy: forwardedHeadersPolicy},
        sessionCookiePolicy:    kernelConfig.SessionCookiePolicy,
        sessionPolicy:          kernelConfig.SessionPolicy,
        jsonMediaTypeUnchecked: kernelConfig.JsonMediaTypeUnchecked,
    }
    instance.middlewares = append(instance.middlewares, kernelConfig.Middlewares...)
    instance.notFoundHandler = kernelConfig.NotFoundHandler
    instance.unavailableRetryAfter = unavailableRetryAfter
}

/* InstallMiddlewares appends the application's pipeline after KernelConfig.Middlewares, once and before the kernel serves; it is the framework's door, a token NewToken did not build refused. */
func (instance *Kernel) InstallMiddlewares(token httpkernelseam.Token, middlewares []httpcontract.Middleware) {
    if false == token.Valid() {
        exception.Panic(
            exception.NewError("http kernel InstallMiddlewares is called by the framework only", nil, nil),
        )
    }

    /* boot-only: request goroutines read the middlewares without synchronization */
    if true == instance.serving.Load() {
        exception.Panic(
            exception.NewError(
                "may not configure the http kernel after it started serving",
                exceptioncontract.Context{
                    "door": "InstallMiddlewares",
                },
                nil,
            ),
        )
    }

    if true == instance.middlewaresInstalled {
        exception.Panic(
            exception.NewError("the http kernel's middlewares are already installed", nil, nil),
        )
    }

    instance.middlewaresInstalled = true
    instance.middlewares = append(instance.middlewares, middlewares...)
}

/* a kernel built without NewKernel holds no delay, which reads as the default */
func (instance *Kernel) unavailableRetryAfterLimit() bound.Duration {
    if 0 == instance.unavailableRetryAfter {
        return bound.Duration{}
    }

    return bound.Of(instance.unavailableRetryAfter)
}

func copyStringList(values []string) []string {
    if nil == values {
        return nil
    }

    return append(make([]string, 0, len(values)), values...)
}

/* PublishForwardedHeadersPolicy wraps next so every request carries the kernel's forwarded headers policy and method. */
func (instance *Kernel) PublishForwardedHeadersPolicy(next nethttp.Handler) nethttp.Handler {
    return nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        request = withUpperCaseMethod(withForwardedHeadersPolicyView(request, instance.policies.forwardedHeadersView))
        defer removeSpooledMultipartFiles(request)

        next.ServeHTTP(writer, request)
    })
}

func (instance *Kernel) ServeHttp(serviceContainer containercontract.Container) nethttp.Handler {
    /* in the kernel rather than at boot, so a bare kernel and Boot's kernel under another server answer alike */
    installBuiltInExceptionListener(event.EventDispatcherMustFromResolver(context.Background(), serviceContainer))

    /* the freeze is not a lock: an installation already past its check is not caught */
    instance.serving.Store(true)
    freezeRouterForServing(instance.router)

    return nethttp.HandlerFunc(func(rawWriter nethttp.ResponseWriter, request *nethttp.Request) {
        request = withForwardedHeadersPolicyView(request, instance.policies.forwardedHeadersView)
        request = withUpperCaseMethod(request)

        /* deferred first, so the files outlive the scope's close */
        defer removeSpooledMultipartFiles(request)

        writer := newRecordingResponseWriter(rawWriter)

        scope := serviceContainer.NewScope()

        instance.openRequestScopes.Add(1)

        /* closed before anything that can fail; the request logger is an override, which Close leaves alone */
        var requestLogger loggingcontract.Logger
        var requestId string
        defer func() {
            defer instance.openRequestScopes.Add(-1)

            scopeCloseErr := scope.CloseWithContext(context.Background())
            if nil == scopeCloseErr {
                return
            }

            if nil != requestLogger {
                requestLogger.Error("failed to close service container scope", exception.LogContext(scopeCloseErr, exception.LogContextOptions{}))

                return
            }

            logging.EmergencyLogger().Error("failed to close service container scope", exception.LogContext(scopeCloseErr, exception.LogContextOptions{}))
        }()

        /* the last guard, for the window between the scope opening and the main guard's installation, and for a panic inside the main guard */
        defer func() {
            recoveredValue := recover()
            if nil == recoveredValue {
                return
            }

            /* the sentinel travels by identity through every guard */
            if nethttp.ErrAbortHandler == recoveredValue {
                panic(recoveredValue)
            }

            recoveredErr := internal.RecoverToError(recoveredValue)
            if nil == recoveredErr {
                return
            }

            logger := requestLogger
            if nil == logger {
                logger = logging.EmergencyLogger()
            }

            if false == exception.IsAlreadyLogged(recoveredErr) {
                logger.Error(
                    "unhandled http error before the kernel recovery guard",
                    exception.LogContext(
                        recoveredErr,
                        exception.LogContextOptions{
                            Extra: exceptioncontract.Context{
                                /* named explicitly: the emergency logger does not inject it */
                                "requestId":  requestId,
                                "method":     internal.BoundDiagnosticText(request.Method),
                                "path":       internal.BoundDiagnosticText(request.URL.Path),
                                "panicStack": string(debug.Stack()),
                            },
                        },
                    ),
                )
            }

            if true == writer.HeadersWritten() {
                return
            }

            /* not writeResponse: the request never reached its session */
            _ = writeToHttpResponseWriter(nil, nil, writer, JsonErrorResponse(nethttp.StatusInternalServerError, "internal server error"))
        }()

        /* before the first resolution, so a singleton the request path builds first reads KindRequest */
        runtimeInstance := runtime.NewRequest(
            request.Context(),
            scope,
        )

        requestLogger, requestId, requestIdLoggerErr := instance.requestIdLogger(runtimeInstance)
        if nil != requestIdLoggerErr {
            exception.Panic(
                exception.NewError("failed to create request logger", nil, requestIdLoggerErr),
            )
        }

        requestContext := NewRequestContext(requestId, time.Now())
        serviceRequestContextErr := scope.OverrideProtectedInstance(ServiceRequestContext, requestContext, containercontract.OverrideOptions{})
        if nil != serviceRequestContextErr {
            exception.Panic(
                exception.NewError("failed to override request context", nil, serviceRequestContextErr),
            )
        }

        writer.Header().Set(HeaderRequestId, requestId)

        configuration := config.ConfigMustFromRuntime(runtimeInstance)
        defaultLocale := configuration.Http().DefaultLocale()
        debugMode := config.EnvironmentDevelopment == configuration.Kernel().Environment()

        scheme := detectSchemeWithForwardedHeadersPolicy(request, instance.policies.forwardedHeadersPolicy)

        /* matched on the path as the client spelled it, so an encoded separator stays inside its segment */
        matchPath := internal.RequestPathAsSent(request.URL)

        /* a stale RawPath is not matched: the canonical guard below refuses it */
        rawPathIsStale := internal.RequestRawPathIsStale(request.URL)

        /* decided here so a refused path leaves its one record and no no-route record beside it */
        pathRefused := false == requestPathIsCanonical(RequestPathAsRouted(internal.RequestPathAsSent(request.URL))) || ("" != request.URL.Path && strings.TrimLeftFunc(request.URL.Path, unicode.IsSpace) != request.URL.Path) || true == rawPathIsStale
        var matchResult *httpcontract.MatchResult
        if false == rawPathIsStale {
            matchResult, _ = instance.router.Match(
                request.Method,
                matchPath,
                request.Host,
                scheme,
            )
        }

        /* a nil result is a valid "no match" and, dereferenced above the recovery defer, would close the connection with no response */
        if nil == matchResult {
            matchResult = &httpcontract.MatchResult{}
        }

        handler := matchResult.Handler
        parameters := matchResult.Parameters
        routeAttributes := matchResult.RouteAttributes

        if false == instance.policies.methodPolicy.HeadFallbackDisabled && nethttp.MethodHead == request.Method && nil == handler {
            allowedMethodsValue, exists := routeAttributes[RouteAttributeMethods]
            if true == exists {
                allowedMethods, ok := allowedMethodsValue.([]string)
                if true == ok && 0 < len(allowedMethods) {
                    hasGet := false
                    for _, allowedMethod := range allowedMethods {
                        if nethttp.MethodGet == allowedMethod {
                            hasGet = true
                            break
                        }
                    }

                    if true == hasGet {
                        getMatchResult, _ := instance.router.Match(
                            nethttp.MethodGet,
                            matchPath,
                            request.Host,
                            scheme,
                        )

                        if nil != getMatchResult {
                            handler = getMatchResult.Handler
                            parameters = getMatchResult.Parameters
                            routeAttributes = getMatchResult.RouteAttributes
                        }

                        if nil == parameters {
                            parameters = map[string]string{}
                        }
                        if nil == routeAttributes {
                            routeAttributes = map[string]any{}
                        }
                    }
                }
            }
        }

        /* resolved after the match, so a route's own cap bounds its body and an unmatched path or a firewall door takes the application's */
        maxBodyBytes := routeMaxBodyBytes(routeAttributes, configuration.Http().MaxRequestBodyBytes().Value)
        if nil != request.Body {
            /* the raw writer: net/http detects its own writer through an unexported-method assertion, so a wrapper loses the connection-close signal */
            request.Body = nethttp.MaxBytesReader(rawWriter, request.Body, int64(maxBodyBytes))
        }

        melodyRequest := NewRequest(request, runtimeInstance, RequestConfig{RouteParameters: parameters, RequestContext: requestContext, MaxBodyBytes: bound.Of(maxBodyBytes)})

        for key, value := range routeAttributes {
            melodyRequest.Attributes().Set(key, value)
        }

        /* published after the route attributes, so a route cannot replace what the kernel owns */
        melodyRequest.Attributes().Set(RequestAttributeScheme, scheme)
        melodyRequest.Attributes().Set(RequestAttributeForwardedHeadersPolicy, instance.policies.forwardedHeadersView)

        /* published ahead of kernel.request, so a refusal's page reads it too */
        routeLocale := parameters[RouteAttributeLocale]
        if "" != routeLocale {
            melodyRequest.Attributes().Set(RouteAttributeLocale, routeLocale)
        } else if "" != defaultLocale {
            melodyRequest.Attributes().Set(RouteAttributeLocale, defaultLocale)
        }

        /* the kernel-wide door reads as every request's route protection, an unmatched path's and a firewall door's included */
        if true == instance.policies.jsonMediaTypeUnchecked {
            protection, _ := routeAttributes[RouteAttributeProtection].(httpcontract.RouteProtectionConfig)
            protection.JsonMediaTypeUnchecked = true
            melodyRequest.Attributes().Set(RouteAttributeProtection, protection)
        }

        /* a refused path is answered 400 even when a route matches its spelling, so it names no route */
        if false == pathRefused {
            recordMatchedRoutePattern(request.Context(), melodyRequest.RoutePattern())
        }

        routeName := melodyRequest.RouteName()

        /* recorded when the kernel answers its 404, so a path a middleware serves leaves no warning */
        noRouteMatched := false
        notFoundHandlerFailed := false

        if nil != handler {
            requestLogger.Info(
                "route matched",
                loggingcontract.Context{
                    "method":    internal.BoundDiagnosticText(request.Method),
                    "path":      internal.BoundDiagnosticText(request.URL.Path),
                    "routeName": routeName,
                },
            )
        } else if _, definitionOnly := routeAttributes[RouteAttributeDefinitionOnly]; false == pathRefused && false == definitionOnly {
            allowedMethodsValue, exists := routeAttributes[RouteAttributeMethods]
            if true == exists {
                allowedMethods, ok := allowedMethodsValue.([]string)
                if true == ok && 0 < len(allowedMethods) {
                    /* an OPTIONS the method policy answers is served 204, so it is not a refused method */
                    if nethttp.MethodOptions == request.Method && false == instance.policies.methodPolicy.AutomaticOptionsDisabled {
                        requestLogger.Debug(
                            "automatic options answered",
                            loggingcontract.Context{
                                "method":         internal.BoundDiagnosticText(request.Method),
                                "path":           internal.BoundDiagnosticText(request.URL.Path),
                                "query":          internal.BoundDiagnosticText(internal.RedactQueryValuesForDiagnostics(request.URL.RawQuery)),
                                "scheme":         scheme,
                                "host":           internal.BoundDiagnosticText(request.Host),
                                "allowedMethods": allowedMethods,
                            },
                        )
                    } else {
                        requestLogger.Warning(
                            "method not allowed",
                            loggingcontract.Context{
                                "method":         internal.BoundDiagnosticText(request.Method),
                                "path":           internal.BoundDiagnosticText(request.URL.Path),
                                "query":          internal.BoundDiagnosticText(internal.RedactQueryValuesForDiagnostics(request.URL.RawQuery)),
                                "scheme":         scheme,
                                "host":           internal.BoundDiagnosticText(request.Host),
                                "allowedMethods": allowedMethods,
                            },
                        )
                    }
                } else {
                    noRouteMatched = true
                }
            } else {
                noRouteMatched = true
            }
        }

        finalResponse := (httpcontract.Response)(nil)

        /* the recovery defer reads this before finalResponse is assigned */
        chainResponse := (httpcontract.Response)(nil)
        responsesClosed := false

        eventDispatcher := event.EventDispatcherMustFromRuntime(runtimeInstance)

        var sessionManager sessioncontract.Manager

        defer func() {
            _, eventKernelTerminateErr := eventDispatcher.DispatchName(
                runtimeInstance,
                kernelcontract.EventKernelTerminate,
                NewKernelTerminateEvent(runtimeInstance, melodyRequest, finalResponse),
            )
            instance.logEventDispatchError(requestLogger, "kernel terminate error", eventKernelTerminateErr)
        }()

        defer func() {
            recoveredValue := recover()
            if nil == recoveredValue {
                return
            }

            /* re-raised, matched by identity as net/http matches it; an error wrapping it is unaffected */
            if nethttp.ErrAbortHandler == recoveredValue {
                if true == responsesClosed {
                    panic(recoveredValue)
                }

                /* the abort suppresses the response, not its ownership, so both responses are closed first */
                closeDiscardedResponseBody(finalResponse, requestLogger)

                if chainResponse != finalResponse {
                    closeDiscardedResponseBody(chainResponse, requestLogger)
                }

                panic(recoveredValue)
            }

            recoveredErr := internal.RecoverToError(recoveredValue)
            if nil == recoveredErr {
                return
            }

            panickedResponse := finalResponse
            cutShort := true == committedSuccess(writer) && false == isClientCancellation(recoveredErr, request)

            /* a typed nil reads as unmarked */
            alreadyLogged := exception.IsAlreadyLogged(recoveredErr)

            /* marks a carrier of this occurrence: the recovered value may be shared by other requests */
            reportedErr := recoveredErr

            if false == alreadyLogged {
                routeName := ""
                routeNameValue, exists := melodyRequest.Attributes().Get(RouteAttributeName)
                if true == exists {
                    if routeNameString, ok := routeNameValue.(string); true == ok {
                        routeName = routeNameString
                    }
                }

                durationMs := time.Since(requestContext.StartedAt()).Milliseconds()

                extra := exceptioncontract.Context{
                    "method":     internal.BoundDiagnosticText(melodyRequest.HttpRequest().Method),
                    "path":       internal.BoundDiagnosticText(melodyRequest.HttpRequest().URL.Path),
                    "routeName":  routeName,
                    "durationMs": durationMs,
                }

                if true == isClientCancellation(recoveredErr, melodyRequest.HttpRequest()) {
                    requestLogger.Warning(clientCancellationMessage, exception.LogContext(recoveredErr, exception.LogContextOptions{Extra: extra}))
                } else {
                    /* captured inside the recovering defer, while the panic frames are live */
                    extra["panicStack"] = string(debug.Stack())

                    requestLogger.Error("unhandled http error", exception.LogContext(recoveredErr, exception.LogContextOptions{Extra: extra}))
                }

                reportedErr = newLoggedOccurrence(recoveredErr)
            }

            dropHeadersOfTheFailedAnswer(writer, reportedErr)
            exceptionResponse := instance.raiseException(runtimeInstance, melodyRequest, reportedErr, requestLogger, eventDispatcher, debugMode)

            /* handed to the write step, which closes it only once it knows what is written */

            /* a middleware that panicked after next() returned leaves the chain's response held only by the shim */
            if nil == panickedResponse && nil != chainResponse && chainResponse != exceptionResponse {
                closeDiscardedResponseBody(chainResponse, requestLogger)
            }

            finalResponse = exceptionResponse

            instance.dispatchResponseAndWrite(runtimeInstance, melodyRequest, writer, &finalResponse, panickedResponse, sessionManager, requestLogger, eventDispatcher, debugMode)

            if true == cutShort {
                panic(nethttp.ErrAbortHandler)
            }
        }()

        /* resolved below the recovery defer, since a replaceable container may panic */
        sessionManager = session.SessionManagerMustFromRuntime(runtimeInstance)

        sessionCookieName := resolveSessionCookieName(instance.policies.sessionCookiePolicy)

        cookieValue := ""
        cookie, _ := request.Cookie(sessionCookieName)
        if nil != cookie {
            cookieValue = cookie.Value
        }

        melodyRequest.Attributes().Set(requestAttributeSessionCookieName, sessionCookieName)

        melodyRequest.Attributes().Set(requestAttributeSession, newRequestSession(runtimeInstance, sessionManager, melodyRequest, requestLogger, cookieValue, nil != cookie, instance.policies.sessionPolicy))

        /* refused after the match and before authorization, so the router, the firewall and the access control read one resource */
        if true == pathRefused {
            requestLogger.Warning(
                "request path refused before the handler",
                loggingcontract.Context{
                    "method":  internal.BoundDiagnosticText(request.Method),
                    "path":    internal.BoundDiagnosticText(request.URL.Path),
                    "rawPath": internal.BoundDiagnosticText(request.URL.RawPath),
                },
            )

            finalResponse = renderErrorResponse(runtimeInstance, melodyRequest, nethttp.StatusBadRequest, "bad request", nil)

            instance.dispatchResponseAndWrite(runtimeInstance, melodyRequest, writer, &finalResponse, nil, sessionManager, requestLogger, eventDispatcher, debugMode)

            return
        }

        kernelRequestEvent := NewKernelRequestEvent(runtimeInstance, melodyRequest)
        eventKernelRequestErr := instance.dispatchGuarded(runtimeInstance, eventDispatcher, requestLogger, kernelcontract.EventKernelRequest, kernelRequestEvent, &kernelRequestEvent.afterFailureDoor, "kernel request error", func() httpcontract.Response {
            return kernelRequestEvent.Response()
        })

        /* a listener may choose the locale only where the route names none, and a blank one is no choice */
        if "" != routeLocale {
            melodyRequest.Attributes().Set(RouteAttributeLocale, routeLocale)
        } else if "" == melodyRequest.Locale() && "" != defaultLocale {
            melodyRequest.Attributes().Set(RouteAttributeLocale, defaultLocale)
        }

        /* fails closed: the listeners behind the failure, access control among them, did not run */
        _, requiredListenerSkipped := eventKernelRequestErr.(*event.RequiredListenerSkippedError)
        admittedDecision := true == kernelRequestEvent.hasAdmittedAfterFailureWrite() && true == kernelRequestEvent.hasDecision()

        requestVerdict := afterFailureVerdict{held: []httpcontract.Response{kernelRequestEvent.Response()}}
        switch {
        case true == kernelRequestEvent.decisionRefused:
            requestVerdict.refusedBy = afterFailureRefusedBySecondDecision
        case nil != eventKernelRequestErr && true == requiredListenerSkipped:
            requestVerdict.refusedBy = afterFailureRefusedByRequiredListenerSkipped
        case nil != eventKernelRequestErr && false == admittedDecision:
            requestVerdict.refusedBy = afterFailureRefusedByNoResponse
        }
        warnAfterFailureWrites(requestLogger, kernelRequestEvent.takeAfterFailureWrites(), requestVerdict)

        /* read on its own, since a listener that recovers its own panic leaves the dispatch clean */
        if true == kernelRequestEvent.decisionRefused || (nil != eventKernelRequestErr && (true == requiredListenerSkipped || (nil == kernelRequestEvent.Refusal() && false == admittedDecision))) {
            statusCode := nethttp.StatusInternalServerError
            message := "internal server error"
            if true == debugMode && nil != eventKernelRequestErr {
                message = debugKernelRequestFailureMessage(kernelRequestEvent.Refusal(), eventKernelRequestErr)
            }

            if nil == eventKernelRequestErr {
                requestLogger.Error("a kernel.request listener recovered the refusal of a second decision", nil)
            }

            /* replaced below and reaches no writer, so it is closed here */
            closeDiscardedResponseBody(kernelRequestEvent.Response(), requestLogger)

            kernelRequestEvent.failClosed(
                renderErrorResponse(runtimeInstance, melodyRequest, statusCode, message, nil),
            )
        }

        /* filed before the dispatch, so the record does not depend on which listener answers */
        if nil != kernelRequestEvent.Refusal() {
            reportedErr := recordExceptionOccurrence(requestLogger, melodyRequest, kernelRequestEvent.Refusal())

            finalResponse = instance.raiseException(runtimeInstance, melodyRequest, reportedErr, requestLogger, eventDispatcher, debugMode)

            instance.dispatchResponseAndWrite(runtimeInstance, melodyRequest, writer, &finalResponse, nil, sessionManager, requestLogger, eventDispatcher, debugMode)

            return
        }

        if nil != kernelRequestEvent.Response() {
            finalResponse = kernelRequestEvent.Response()

            instance.dispatchResponseAndWrite(runtimeInstance, melodyRequest, writer, &finalResponse, nil, sessionManager, requestLogger, eventDispatcher, debugMode)

            return
        }

        baseHandler := handler

        if nil == baseHandler {
            baseHandler = func(
                runtimeInstance containercontract.Runtime,
                writer nethttp.ResponseWriter,
                request httpcontract.Request,
            ) (httpcontract.Response, error) {
                allowedMethodsValue, exists := request.Attributes().Get(RouteAttributeMethods)
                if true == exists {
                    allowedMethods, ok := allowedMethodsValue.([]string)
                    if true == ok && 0 < len(allowedMethods) {
                        allowedMethodsSet := make(map[string]struct{}, len(allowedMethods)+2)

                        hasGet := false
                        hasHead := false

                        for _, allowedMethod := range allowedMethods {
                            allowedMethodsSet[allowedMethod] = struct{}{}

                            if nethttp.MethodGet == allowedMethod {
                                hasGet = true
                            }
                            if nethttp.MethodHead == allowedMethod {
                                hasHead = true
                            }
                        }

                        if false == instance.policies.methodPolicy.AutomaticOptionsDisabled {
                            allowedMethodsSet[nethttp.MethodOptions] = struct{}{}
                        }

                        if false == instance.policies.methodPolicy.HeadFallbackDisabled && true == hasGet && false == hasHead {
                            allowedMethodsSet[nethttp.MethodHead] = struct{}{}
                        }

                        normalizedAllowedMethods := make([]string, 0, len(allowedMethodsSet))
                        for allowedMethod := range allowedMethodsSet {
                            normalizedAllowedMethods = append(normalizedAllowedMethods, allowedMethod)
                        }
                        sort.Strings(normalizedAllowedMethods)

                        if nethttp.MethodOptions == request.HttpRequest().Method && false == instance.policies.methodPolicy.AutomaticOptionsDisabled {
                            response := EmptyResponse(nethttp.StatusNoContent)
                            response.headers.Set("Allow", strings.Join(normalizedAllowedMethods, ", "))
                            return response, nil
                        }

                        response := renderErrorResponse(runtimeInstance, request, nethttp.StatusMethodNotAllowed, "method not allowed", nil)
                        setResponseHeader(response, "Allow", strings.Join(normalizedAllowedMethods, ", "))
                        return response, nil
                    }
                }

                if true == noRouteMatched {
                    httpRequest := request.HttpRequest()
                    requestLogger.Warning(
                        "no route matched",
                        loggingcontract.Context{
                            "method": internal.BoundDiagnosticText(httpRequest.Method),
                            "path":   internal.BoundDiagnosticText(httpRequest.URL.Path),
                            "query":  internal.BoundDiagnosticText(internal.RedactQueryValuesForDiagnostics(httpRequest.URL.RawQuery)),
                            "scheme": scheme,
                            "host":   internal.BoundDiagnosticText(httpRequest.Host),
                        },
                    )
                }

                if nil != instance.notFoundHandler {
                    response, err := instance.notFoundHandler(runtimeInstance, writer, request)
                    if false == exception.IsNil(err) {
                        notFoundHandlerFailed = false == isClientCancellation(err, request.HttpRequest())

                        reportedErr := logHandlerError(requestLogger, "not found handler error", err, request.HttpRequest())

                        dropHeadersOfTheFailedAnswer(writer, reportedErr)
                        exceptionResponse := instance.raiseException(runtimeInstance, request, reportedErr, requestLogger, eventDispatcher, debugMode)

                        if nil != response && response != exceptionResponse {
                            closeDiscardedResponseBody(response, requestLogger)
                        }

                        return exceptionResponse, nil
                    }

                    return response, nil
                }

                return renderErrorResponse(runtimeInstance, request, nethttp.StatusNotFound, "not found", nil), nil
            }
        }

        kernelControllerEvent := NewKernelControllerEvent(runtimeInstance, melodyRequest)
        eventKernelControllerErr := instance.dispatchGuarded(runtimeInstance, eventDispatcher, requestLogger, kernelcontract.EventKernelController, kernelControllerEvent, &kernelControllerEvent.afterFailureDoor, "kernel controller error", func() httpcontract.Response {
            return kernelControllerEvent.Response()
        })

        /* fails closed on any failure: a response set beside one is half made; a response a door admitted after the failure stands unless a required listener did not run */
        _, controllerRequiredListenerSkipped := eventKernelControllerErr.(*event.RequiredListenerSkippedError)
        admittedControllerResponse := true == kernelControllerEvent.hasAdmittedAfterFailureWrite() && nil != kernelControllerEvent.Response()

        controllerVerdict := afterFailureVerdict{held: []httpcontract.Response{kernelControllerEvent.Response()}}
        switch {
        case nil != eventKernelControllerErr && true == controllerRequiredListenerSkipped:
            controllerVerdict.refusedBy = afterFailureRefusedByRequiredListenerSkipped
        case nil != eventKernelControllerErr && false == admittedControllerResponse:
            controllerVerdict.refusedBy = afterFailureRefusedByNoResponse
        }
        warnAfterFailureWrites(requestLogger, kernelControllerEvent.takeAfterFailureWrites(), controllerVerdict)

        if nil != eventKernelControllerErr && (true == controllerRequiredListenerSkipped || false == admittedControllerResponse) {
            statusCode := nethttp.StatusInternalServerError
            message := "internal server error"
            if true == debugMode {
                message = debugErrorMessage(eventKernelControllerErr)
            }

            closeDiscardedResponseBody(kernelControllerEvent.Response(), requestLogger)

            kernelControllerEvent.SetResponse(
                renderErrorResponse(runtimeInstance, melodyRequest, statusCode, message, nil),
            )
        }

        if nil != kernelControllerEvent.Response() {
            finalResponse = kernelControllerEvent.Response()

            instance.dispatchResponseAndWrite(runtimeInstance, melodyRequest, writer, &finalResponse, nil, sessionManager, requestLogger, eventDispatcher, debugMode)

            return
        }

        middlewaresSnapshot := append(
            []httpcontract.Middleware{},
            instance.middlewares...,
        )
        finalHandler := instance.buildHandler(baseHandler, middlewaresSnapshot, func(response httpcontract.Response) {
            chainResponse = response
        })

        response, finalHandlerErr := finalHandler(runtimeInstance, writer, melodyRequest)
        /* a typed nil is a request handled */
        if true == exception.IsNil(finalHandlerErr) {
            finalHandlerErr = nil
        }

        finalHandlerErr = normalizeBodyLimitError(finalHandlerErr, melodyRequest.MaxBodyBytes())

        /* the request keeps the failure, so a reader that dropped it is journaled; the response stands */
        if formErr := melodyRequest.failedForm(); nil == finalHandlerErr && nil != formErr && false == exception.IsNil(response) && 200 <= response.StatusCode() && 300 > response.StatusCode() {
            requestLogger.Warning(
                "a handler answered over a request form that failed to parse",
                exception.LogContext(
                    formErr,
                    exception.LogContextOptions{
                        Extra: exceptioncontract.Context{
                            "method": internal.BoundDiagnosticText(request.Method),
                            "path":   internal.BoundDiagnosticText(request.URL.Path),
                        },
                    },
                ),
            )
        }

        /* published to the recovery defer first: everything until the assignment below can panic */
        finalResponse = response

        handlerFailed := nil != finalHandlerErr && false == isClientCancellation(finalHandlerErr, request)
        cutShort := (true == handlerFailed || true == notFoundHandlerFailed) && true == committedSuccess(writer)

        if nil != finalHandlerErr {
            reportedErr := logHandlerError(requestLogger, "controller handler error", finalHandlerErr, request)

            dropHeadersOfTheFailedAnswer(writer, reportedErr)
            exceptionResponse := instance.raiseException(runtimeInstance, melodyRequest, reportedErr, requestLogger, eventDispatcher, debugMode)

            if nil != response && response != exceptionResponse {
                closeDiscardedResponseBody(response, requestLogger)
            }

            response = exceptionResponse
        }

        /* a nil response becomes an empty 204, so kernel.response listeners decorate it too */
        if true == exception.IsNil(response) {
            response = EmptyResponse(nethttp.StatusNoContent)
        }

        finalResponse = response
        instance.dispatchResponseAndWrite(runtimeInstance, melodyRequest, writer, &finalResponse, nil, sessionManager, requestLogger, eventDispatcher, debugMode)

        if true == cutShort {
            responsesClosed = true

            panic(nethttp.ErrAbortHandler)
        }
    })
}

/* committedSuccess answers whether a status below 400 is already on the connection: a failure after it leaves a body cut short that reads as whole, and only a broken connection tells the client. */
func committedSuccess(writer nethttp.ResponseWriter) bool {
    recorder, isRecorder := writer.(committedStatusRecorder)
    if false == isRecorder {
        return false
    }

    statusCode := recorder.CommittedStatusCode()

    return nethttp.StatusOK <= statusCode && nethttp.StatusBadRequest > statusCode
}

/* the response is written back through the pointer at every step, since the recovery reads the caller's variable when the write panics */
func (instance *Kernel) dispatchResponseAndWrite(
    runtimeInstance containercontract.Runtime,
    melodyRequest httpcontract.Request,
    writer nethttp.ResponseWriter,
    finalResponse *httpcontract.Response,
    discardCandidate httpcontract.Response,
    sessionManager sessioncontract.Manager,
    requestLogger loggingcontract.Logger,
    eventDispatcher eventcontract.EventDispatcher,
    debugMode bool,
) {
    kernelResponseEvent := NewKernelResponseEvent(runtimeInstance, melodyRequest, *finalResponse)

    /* the dispatcher re-raises a listener's exit error, so the defer closes the candidate on that path */
    defer func() {
        if nil == discardCandidate {
            return
        }

        closeDiscardedResponseBody(discardCandidate, requestLogger)
    }()

    /* an exit raised by a listener unwinds past the warnings below, so what the payload recorded is warned about and closed here too */
    replacementsWarned := false
    defer func() {
        if true == replacementsWarned {
            return
        }

        warnAfterFailureWrites(requestLogger, kernelResponseEvent.takeAfterFailureWrites(), afterFailureVerdict{nilResponseStatus: nethttp.StatusNoContent, standingServed: true, held: []httpcontract.Response{kernelResponseEvent.Response(), *finalResponse}})
    }()

    _, eventKernelResponseErr := eventDispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelResponse, kernelResponseEvent)
    instance.logEventDispatchError(requestLogger, "kernel response error", eventKernelResponseErr)

    responseWrites := kernelResponseEvent.takeAfterFailureWrites()
    responseVerdict := afterFailureVerdict{nilResponseStatus: nethttp.StatusNoContent, standingServed: true}

    /* a replacement a door admitted does not waive a required listener that did not run: the response the failure left is served */
    if _, responseRequiredListenerSkipped := eventKernelResponseErr.(*event.RequiredListenerSkippedError); true == responseRequiredListenerSkipped {
        if firstAdmitted := firstAdmittedAfterFailureWrite(responseWrites); nil != firstAdmitted {
            kernelResponseEvent.response = firstAdmitted.standing
            responseVerdict.refusedBy = afterFailureRefusedByRequiredListenerSkipped
        }
    }

    publishedResponse := kernelResponseEvent.Response()

    replacementsWarned = true
    responseVerdict.held = []httpcontract.Response{publishedResponse, *finalResponse}
    warnAfterFailureWrites(requestLogger, responseWrites, responseVerdict)

    if nil != *finalResponse && *finalResponse != publishedResponse {
        closeDiscardedResponseBody(*finalResponse, requestLogger)
    }

    if nil != discardCandidate && discardCandidate != publishedResponse && discardCandidate != *finalResponse {
        closeDiscardedResponseBody(discardCandidate, requestLogger)
    }
    discardCandidate = nil

    *finalResponse = publishedResponse
    *finalResponse = writeResponse(
        runtimeInstance,
        melodyRequest,
        writer,
        *finalResponse,
        sessionManager,
        instance.policies.forwardedHeadersPolicy,
        instance.policies.sessionCookiePolicy,
        instance.unavailableRetryAfter,
        func(callbackErr error) httpcontract.Response {
            reportedErr := logHandlerError(requestLogger, "session persisted callback error", callbackErr, melodyRequest.HttpRequest())

            dropHeadersOfTheFailedAnswer(writer, reportedErr)

            return instance.raiseException(runtimeInstance, melodyRequest, reportedErr, requestLogger, eventDispatcher, debugMode)
        },
    )
}

/* dispatchGuarded dispatches a payload guarding its writes after a failure and files the dispatch's failure; on a listener's exit, which no caller answers with the payload's response, the writes recorded so far are warned about as refused and every response they touched is closed once, the payload's abandoned one included, before the exit passes */
func (instance *Kernel) dispatchGuarded(
    runtimeInstance containercontract.Runtime,
    eventDispatcher eventcontract.EventDispatcher,
    requestLogger loggingcontract.Logger,
    eventName string,
    payload any,
    door *afterFailureDoor,
    failureMessage string,
    exitAbandoned func() httpcontract.Response,
) error {
    completed := false
    defer func() {
        if true == completed {
            return
        }

        closedResponses := warnAfterFailureWrites(requestLogger, door.takeAfterFailureWrites(), afterFailureVerdict{refusedBy: afterFailureRefusedByExit})

        abandoned := exitAbandoned()
        if false == exception.IsNil(abandoned) && false == slices.Contains(closedResponses, abandoned) {
            closeDiscardedResponseBody(abandoned, requestLogger)
        }
    }()

    _, dispatchErr := eventDispatcher.DispatchName(runtimeInstance, eventName, payload)
    instance.logEventDispatchError(requestLogger, failureMessage, dispatchErr)

    completed = true

    return dispatchErr
}

/* a failed dispatch answers nothing: a response set by a listener that then panicked is half made */
func (instance *Kernel) raiseException(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    err error,
    requestLogger loggingcontract.Logger,
    eventDispatcher eventcontract.EventDispatcher,
    debugMode bool,
) httpcontract.Response {
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, request, err, KernelExceptionEventConfig{UnavailableRetryAfter: instance.unavailableRetryAfterLimit()})

    dispatchErr := instance.dispatchGuarded(runtimeInstance, eventDispatcher, requestLogger, kernelcontract.EventKernelException, exceptionEvent, &exceptionEvent.afterFailureDoor, "kernel exception error", func() httpcontract.Response {
        return exceptionEvent.Response()
    })

    answered := exceptionEvent.Response()

    /* a response a door admitted after the failure stands unless a required listener did not run */
    _, exceptionRequiredListenerSkipped := dispatchErr.(*event.RequiredListenerSkippedError)
    admittedAnswer := nil != dispatchErr && false == exceptionRequiredListenerSkipped && true == exceptionEvent.hasAdmittedAfterFailureWrite() && nil != answered

    exceptionVerdict := afterFailureVerdict{held: []httpcontract.Response{answered}}
    switch {
    case nil != dispatchErr && true == exceptionRequiredListenerSkipped:
        exceptionVerdict.refusedBy = afterFailureRefusedByRequiredListenerSkipped
    case nil != dispatchErr && false == admittedAnswer:
        exceptionVerdict.refusedBy = afterFailureRefusedByNoResponse
    }
    warnAfterFailureWrites(requestLogger, exceptionEvent.takeAfterFailureWrites(), exceptionVerdict)

    if nil != answered && (nil == dispatchErr || true == admittedAnswer) {
        return answered
    }

    if nil != answered {
        requestLogger.Error(
            "the kernel.exception dispatch failed with a response set, which is dropped",
            loggingcontract.Context{
                "droppedResponseStatus":      answered.StatusCode(),
                "droppedResponseContentType": internal.BoundDiagnosticText(answered.Headers().Get("Content-Type")),
            },
        )

        closeDiscardedResponseBody(answered, requestLogger)
    }

    return renderExceptionSafely(runtimeInstance, request, exceptionEvent.Err(), requestLogger, ExceptionRenderOptions{DebugMode: debugMode, UnavailableRetryAfter: bound.Of(exceptionEvent.UnavailableRetryAfter())})
}

func renderExceptionSafely(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    err error,
    requestLogger loggingcontract.Logger,
    renderOptions ExceptionRenderOptions,
) (rendered httpcontract.Response) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        requestLogger.Error(
            "the exception renderer panicked",
            exception.LogContext(
                internal.RecoverToError(recoveredValue),
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "panicStack": string(debug.Stack()),
                    },
                },
            ),
        )

        /* built without the negotiation, which is what may have panicked */
        rendered = JsonErrorResponse(nethttp.StatusInternalServerError, "internal server error")
    }()

    return RenderExceptionResponse(runtimeInstance, request, err, renderOptions)
}

/* resolved before the request logger is installed over it, so the scope still answers the container's */
func (instance *Kernel) requestIdLogger(
    runtimeInstance containercontract.Runtime,
) (loggingcontract.Logger, string, error) {
    requestId := logging.GenerateProcessId()
    scope := runtimeInstance.Scope()

    baseLogger := logging.LoggerMustFromRuntime(runtimeInstance)
    if nil == baseLogger {
        return nil, requestId, exception.NewError("failed to get base logger", nil, nil)
    }

    requestLogger := logging.NewRequestLogger(baseLogger, requestId, "requestId")

    err := scope.OverrideProtectedInstance(logging.ServiceLogger, requestLogger, containercontract.OverrideOptions{})
    if nil != err {
        return nil, requestId, exception.NewError("failed to override request logger", nil, err)
    }

    return requestLogger, requestId, nil
}

func (instance *Kernel) logEventDispatchError(
    logger loggingcontract.Logger,
    message string,
    dispatchErr error,
) {
    if nil == dispatchErr {
        return
    }

    if true == exception.IsAlreadyLogged(dispatchErr) {
        return
    }

    logger.Error(
        message,
        exception.LogContext(dispatchErr, exception.LogContextOptions{}),
    )

    _ = exception.MarkLogged(dispatchErr)
}

const clientCancellationMessage = "request cancelled by client"

/* a cancellation the application gave a cause of its own is the application's, not the client's */
func isClientCancellation(err error, httpRequest *nethttp.Request) bool {
    return true == exception.ChainIs(err, context.Canceled) &&
        nil != httpRequest && context.Canceled == context.Cause(httpRequest.Context())
}

/* marks a carrier of this occurrence, so the next request returning the same value files its own record */
func logHandlerError(requestLogger loggingcontract.Logger, message string, handlerErr error, httpRequest *nethttp.Request) error {
    if true == exception.IsAlreadyLogged(handlerErr) {
        return handlerErr
    }

    path := ""
    method := ""
    if nil != httpRequest {
        method = httpRequest.Method

        if nil != httpRequest.URL {
            path = httpRequest.URL.Path
        }
    }

    logContext := exception.LogContext(
        handlerErr,
        exception.LogContextOptions{
            Extra: exceptioncontract.Context{
                "method": internal.BoundDiagnosticText(method),
                "path":   internal.BoundDiagnosticText(path),
            },
        },
    )

    if true == isClientCancellation(handlerErr, httpRequest) {
        requestLogger.Warning(clientCancellationMessage, logContext)
    } else if true == isDeliberateClientFault(handlerErr) {
        requestLogger.Warning(message, logContext)
    } else {
        requestLogger.Error(message, logContext)
    }

    return newLoggedOccurrence(handlerErr)
}

/* loggedOccurrence marks one request's failure beside the error, since one error value is returned from many requests. */
type loggedOccurrence struct {
    err         error
    coordinates map[string]string
}

func newLoggedOccurrence(err error) error {
    if true == exception.IsNil(err) {
        return err
    }

    return &loggedOccurrence{err: err, coordinates: make(map[string]string)}
}

func (instance *loggedOccurrence) Error() string {
    return instance.err.Error()
}

func (instance *loggedOccurrence) Unwrap() error {
    return instance.err
}

func (instance *loggedOccurrence) AlreadyLogged() bool {
    return true
}

/* the carrier exists only as the mark */
func (instance *loggedOccurrence) MarkAsLogged() {}

var _ exceptioncontract.AlreadyLogged = (*loggedOccurrence)(nil)

/* normalizeBodyLimitError answers the 413 for a handler that returned the MaxBytesError of its own read; a 413 the framework built is kept */
func normalizeBodyLimitError(handlerErr error, maxBodyBytes int) error {
    if nil == handlerErr || true == exception.ChainIs(handlerErr, ErrRequestBodyTooLarge) {
        return handlerErr
    }

    var maxBytesError *nethttp.MaxBytesError
    if true == exception.ChainAs(handlerErr, &maxBytesError) {
        return newRequestBodyTooLargeError(maxBodyBytes, handlerErr)
    }

    return handlerErr
}

/* routeMaxBodyBytes answers the matched route's cap, else the application's */
func routeMaxBodyBytes(routeAttributes map[string]any, applicationMaxBodyBytes int) int {
    protection, _ := routeAttributes[RouteAttributeProtection].(httpcontract.RouteProtectionConfig)

    if routeCap, isSet := protection.MaxBodyBytes.Value(); true == isSet {
        return routeCap
    }

    return applicationMaxBodyBytes
}

func (instance *Kernel) buildHandler(
    handler httpcontract.Handler,
    middlewares []httpcontract.Middleware,
    recordChainResponse func(httpcontract.Response),
) httpcontract.Handler {
    return wrapWithMiddlewaresRecording(handler, middlewares, recordChainResponse)
}
