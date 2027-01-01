package security

import (
    "errors"
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/internal"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
)

/* newAnonymousRefusal challenges with the matched firewall's scheme, DefaultChallenge where no firewall covers the path */
func newAnonymousRefusal(firewall *CompiledFirewall, token securitycontract.Token, reason string) error {
    challenge := DefaultChallenge
    if nil != firewall {
        challenge = firewall.Challenge()
    }

    challenge = anonymousChallenge(challenge, token)

    refusal := exception.NewHttpError(
        nethttp.StatusUnauthorized,
        exception.HttpErrorConfig{
            Message:   "unauthorized",
            Challenge: challenge,
        },
    )
    refusal.SetContextValue("reason", reason)

    return refusal
}

/* unavailableCause puts a sentinel before the cause in one chain, so the refusal reads one line and its record names each link once */
type unavailableCause struct {
    sentinel error
    cause    error
}

func (instance *unavailableCause) Error() string {
    return instance.sentinel.Error()
}

func (instance *unavailableCause) Is(target error) bool {
    return instance.sentinel == target
}

func (instance *unavailableCause) Unwrap() error {
    return instance.cause
}

/* newUnavailableRefusal marks the refusal logged: its cause was filed where it was read */
func newUnavailableRefusal(firewall *CompiledFirewall, reason string, sentinel error, cause error) error {
    refusal := exception.NewHttpError(
        nethttp.StatusServiceUnavailable,
        exception.HttpErrorConfig{
            Message:    "service unavailable",
            Cause:      &unavailableCause{sentinel: sentinel, cause: cause},
            RetryAfter: firewall.UnavailableRetryAfter(),
        },
    )
    refusal.SetContextValue("reason", reason)
    refusal.SetContextValue("firewallName", firewall.Name())

    _ = exception.MarkLogged(refusal)

    return refusal
}

func newAuthenticationUnavailableRefusal(firewall *CompiledFirewall, cause error) error {
    return newUnavailableRefusal(firewall, "authentication_unavailable", ErrAuthenticationUnavailable, cause)
}

func newSessionUnavailableRefusal(firewall *CompiledFirewall, cause error) error {
    return newUnavailableRefusal(firewall, "session_unavailable", session.ErrSessionUnavailable, cause)
}

func newAuthorizationUnavailableRefusal(firewall *CompiledFirewall, cause error) error {
    return newUnavailableRefusal(firewall, "authorization_unavailable", ErrAuthorizationUnavailable, cause)
}

func RegisterKernelAccessControlListener(kernelInstance kernelcontract.Kernel, compiledConfiguration *CompiledConfiguration) {
    if nil == compiledConfiguration {
        exception.Panic(
            exception.NewError("the compiled security configuration is nil for access control listener", nil, nil),
        )
    }

    registry := newFirewallRegistry(compiledConfiguration)

    eventDispatcher := kernelInstance.EventDispatcher()

    eventDispatcher.AddListener(
        kernelcontract.EventKernelRequest,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requestEvent, ok := eventValue.Payload().(*http.KernelRequestEvent)
            if false == ok {
                return nil
            }

            /* IsNil and not `nil ==`: a nil pointer of a request type is a non-nil interface, and the path read below dereferences it */
            if nil == requestEvent || true == exception.IsNil(requestEvent.Request()) {
                return nil
            }

            path := ""
            if nil != requestEvent.Request().HttpRequest() && nil != requestEvent.Request().HttpRequest().URL {
                /* the spelling the router matched, not the decoded URL.Path, so a rule cannot claim "/public%2F" as "/public/" while the router serves it through another route */
                path = http.RequestPathAsRouted(internal.RequestPathAsSent(requestEvent.Request().HttpRequest().URL))
            }

            securityContext, exists := SecurityContextFromRuntime(runtimeInstance)

            var accessControl *AccessControl
            var accessDecisionManager securitycontract.AccessDecisionManager
            var entryPoint securitycontract.EntryPoint
            var accessDeniedHandler securitycontract.AccessDeniedHandler
            firewallName := ""
            accessControlSource := SourceNone

            if true == exists && nil != securityContext {
                firewall := securityContext.Firewall()

                firewallName = securityContext.Firewall().Name()

                accessControl = firewall.AccessControl()
                accessDecisionManager = firewall.AccessDecisionManager()
                entryPoint = firewall.EntryPoint()
                accessDeniedHandler = firewall.AccessDeniedHandler()
                /* the compiled source, so a global access control merged into the firewall is not reported as the firewall's own */
                accessControlSource = securityContext.AccessControlSource()
                if SourceNone == accessControlSource {
                    accessControlSource = SourceFirewall
                }
            }

            if nil == accessControl {
                accessControl = registry.GlobalAccessControl()
                accessControlSource = SourceGlobal
            }

            /* a firewall covering the path with no rule claiming it admits whoever it resolved, so the answer stays the admitted client's */
            firewallCovers := true == exists && nil != securityContext

            if nil == accessControl {
                if true == firewallCovers {
                    return http.MarkResponsePrivate(requestEvent.Request())
                }

                return nil
            }

            matchedRule, attributes, matched := matchAccessControlRule(accessControl, path, accessControlSource, firewallName)
            if false == matched {
                if true == firewallCovers {
                    return http.MarkResponsePrivate(requestEvent.Request())
                }

                return nil
            }

            /* marked before the decision: a refusal serves no file, and a granted answer, a 304 included, must carry it */
            /* a mark that cannot be written fails the request closed rather than serving a protected file public */
            if false == containsPublicAccessAttribute(attributes) {
                if markErr := http.MarkResponsePrivate(requestEvent.Request()); nil != markErr {
                    return markErr
                }
            }

            if true == exists && nil != securityContext {
                securityContext.setMatchedRule(matchedRule)
            }

            if true == containsPublicAccessAttribute(attributes) {
                _, eventSecurityAuthorizationGrantedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationGranted,
                    NewAuthorizationGrantedEvent(
                        requestEvent.Request(),
                        attributes,
                    ),
                )

                return eventSecurityAuthorizationGrantedErr
            }

            if false == exists || nil == securityContext {
                _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationDenied,
                    NewAuthorizationDeniedEvent(
                        requestEvent.Request(),
                        attributes,
                        exception.NewError(
                            "unauthorized",
                            exceptioncontract.Context{
                                "reason": "missing_security_context",
                            },
                            nil,
                        ),
                    ),
                )
                if nil != eventSecurityAuthorizationDeniedErr {
                    return eventSecurityAuthorizationDeniedErr
                }

                requestEvent.Refuse(newAnonymousRefusal(nil, nil, "missing_security_context"))

                return nil
            }

            token := securityContext.Token()

            /* IsNil: a typed nil token of the application's own type would read as an authenticated caller */
            if true == exception.IsNil(token) {
                _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationDenied,
                    NewAuthorizationDeniedEvent(
                        requestEvent.Request(),
                        attributes,
                        exception.NewError(
                            "unauthorized",
                            exceptioncontract.Context{
                                "reason": "missing_token",
                            },
                            nil,
                        ),
                    ),
                )
                if nil != eventSecurityAuthorizationDeniedErr {
                    return eventSecurityAuthorizationDeniedErr
                }

                requestEvent.Refuse(newAnonymousRefusal(securityContext.Firewall(), nil, "missing_token"))

                return nil
            }

            /* read before IsAuthenticated, so a token that says both is refused rather than served; the entry point is not consulted, there is no sign-in to start */
            if cause, unavailable := AuthenticationUnavailableCause(token); true == unavailable {
                _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationDenied,
                    NewAuthorizationDeniedEvent(
                        requestEvent.Request(),
                        attributes,
                        exception.NewError(
                            "service unavailable",
                            exceptioncontract.Context{
                                "reason": "authentication_unavailable",
                            },
                            &unavailableCause{sentinel: ErrAuthenticationUnavailable, cause: cause},
                        ),
                    ),
                )
                if nil != eventSecurityAuthorizationDeniedErr {
                    return eventSecurityAuthorizationDeniedErr
                }

                requestEvent.Refuse(newAuthenticationUnavailableRefusal(securityContext.Firewall(), cause))

                return nil
            }

            if false == token.IsAuthenticated() {
                _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationDenied,
                    NewAuthorizationDeniedEvent(
                        requestEvent.Request(),
                        attributes,
                        exception.NewError(
                            "unauthorized",
                            exceptioncontract.Context{
                                "reason": "token_not_authenticated",
                            },
                            nil,
                        ),
                    ),
                )
                if nil != eventSecurityAuthorizationDeniedErr {
                    return eventSecurityAuthorizationDeniedErr
                }

                /* IsNil: the entry point comes through NewCompiledFirewall unvalidated, and Start below dereferences it */
                if false == exception.IsNil(entryPoint) {
                    response, startErr := entryPoint.Start(runtimeInstance, requestEvent.Request())
                    if false == exception.IsNil(startErr) {
                        http.CloseDiscardedResponseBody(response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

                        requestEvent.Refuse(startErr)

                        return nil
                    }

                    /* an entry point that produced no response falls through to the refusal below, since the kernel reads a nil response as "no decision"; IsNil catches the typed nil SetResponse would normalize to nil */
                    if false == exception.IsNil(response) {
                        requestEvent.SetResponse(response)
                        return nil
                    }
                }

                requestEvent.Refuse(newAnonymousRefusal(securityContext.Firewall(), token, "entry_point_answered_nothing"))

                return nil
            }

            if true == exception.IsNil(accessDecisionManager) {
                requestEvent.Refuse(exception.NewError("security access decision manager is missing", nil, nil))

                return nil
            }

            decisionErr := accessDecisionManager.DecideAll(runtimeInstance, token, attributes, requestEvent.Request())
            if nil == decisionErr {
                _, eventSecurityAuthorizationGrantedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationGranted,
                    NewAuthorizationGrantedEvent(
                        requestEvent.Request(),
                        attributes,
                    ),
                )

                return eventSecurityAuthorizationGrantedErr
            }

            /* not the caller's refusal: the access denied handler is not consulted */
            if true == exception.AnswersUnavailable(decisionErr) {
                firewall := securityContext.Firewall()

                if false == exception.IsAlreadyLogged(decisionErr) {
                    fileUnavailable(
                        runtimeInstance,
                        decisionErr,
                        "security access decision could not be made",
                        "its store is unavailable",
                        resolutionLogContext(
                            decisionErr,
                            requestEvent,
                            exceptioncontract.Context{
                                "firewallName": firewall.Name(),
                            },
                        ),
                    )
                }

                _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationDenied,
                    NewAuthorizationDeniedEvent(
                        requestEvent.Request(),
                        attributes,
                        exception.NewError(
                            "service unavailable",
                            exceptioncontract.Context{
                                "reason": "authorization_unavailable",
                            },
                            &unavailableCause{sentinel: ErrAuthorizationUnavailable, cause: decisionErr},
                        ),
                    ),
                )
                if nil != eventSecurityAuthorizationDeniedErr {
                    return eventSecurityAuthorizationDeniedErr
                }

                requestEvent.Refuse(newAuthorizationUnavailableRefusal(firewall, decisionErr))

                return nil
            }

            /* an error answering no status is a voter's defect, which the access denied handler's 403 would serve as an ordinary denial */
            if nil == exception.AsHttpException(decisionErr) {
                _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                    runtimeInstance,
                    securitycontract.EventSecurityAuthorizationDenied,
                    NewAuthorizationDeniedEvent(
                        requestEvent.Request(),
                        attributes,
                        decisionErr,
                    ),
                )
                if nil != eventSecurityAuthorizationDeniedErr {
                    return eventSecurityAuthorizationDeniedErr
                }

                requestEvent.Refuse(decisionErr)

                return nil
            }

            /* IsNil: the handler comes through NewCompiledFirewall unvalidated, and Handle dereferences it on the refusal path */
            if false == exception.IsNil(accessDeniedHandler) {
                response, handlerErr := accessDeniedHandler.Handle(runtimeInstance, requestEvent.Request(), decisionErr)
                if true == exception.IsNil(handlerErr) {
                    handlerErr = nil
                }

                /* IsNil: SetResponse would normalize a typed nil response to nil and serve the denial as a grant; the nil-response branch below catches the same typed nil */
                if nil == handlerErr && false == exception.IsNil(response) {
                    _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                        runtimeInstance,
                        securitycontract.EventSecurityAuthorizationDenied,
                        NewAuthorizationDeniedEvent(
                            requestEvent.Request(),
                            attributes,
                            decisionErr,
                        ),
                    )
                    if nil != eventSecurityAuthorizationDeniedErr {
                        http.CloseDiscardedResponseBody(response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

                        return eventSecurityAuthorizationDeniedErr
                    }

                    requestEvent.SetResponse(response)

                    return nil
                }

                if nil == handlerErr && true == exception.IsNil(response) {
                    decisionErr = exception.NewError(
                        "access denied handler returned nil response",
                        exceptioncontract.Context{
                            "reason": "access_denied_handler_nil_response",
                        },
                        decisionErr,
                    )
                }

                if nil != handlerErr {
                    http.CloseDiscardedResponseBody(response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

                    /* both errors are the cause, the authorization decision first, so the renderer resolves the denial status through the chain and the handler's own error stays reachable; the handler error alone would turn a 403 into a 500 */
                    decisionErr = exception.NewError(
                        "access denied handler failed",
                        exceptioncontract.Context{
                            "reason":       "access_denied_handler_failed",
                            "handlerError": handlerErr.Error(),
                        },
                        errors.Join(decisionErr, handlerErr),
                    )
                }
            }

            _, eventSecurityAuthorizationDeniedErr := eventDispatcher.DispatchName(
                runtimeInstance,
                securitycontract.EventSecurityAuthorizationDenied,
                NewAuthorizationDeniedEvent(
                    requestEvent.Request(),
                    attributes,
                    decisionErr,
                ),
            )
            if nil != eventSecurityAuthorizationDeniedErr {
                return eventSecurityAuthorizationDeniedErr
            }

            requestEvent.Refuse(decisionErr)

            return nil
        },
        eventcontract.ListenerConfig{Priority: KernelAccessControlListenerPriority, Failure: eventcontract.ListenerFailureConfig{Required: true, MaySkipRequiredListeners: true}},
    )
}

func matchAccessControlRule(accessControl *AccessControl, path string, source Source, firewallName string) (*MatchedAccessControlRule, []string, bool) {
    if nil == accessControl {
        return nil, nil, false
    }

    matchedRuleValue, matchedIndex, matched := accessControl.MatchRule(path)
    if false == matched {
        return nil, nil, false
    }

    matchedRule := newMatchedAccessControlRule(
        matchedRuleValue,
        source,
        matchedIndex,
        firewallName,
    )

    return matchedRule, matchedRule.Attributes(), true
}

func containsPublicAccessAttribute(attributes []string) bool {
    for _, attribute := range attributes {
        if securitycontract.AttributePublicAccess == attribute {
            return true
        }
    }

    return false
}
