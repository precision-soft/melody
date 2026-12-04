package security

import (
    "errors"
    nethttp "net/http"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

const (
    /* DefaultFirewallDoorTargetPath is where an html client is redirected when a door's handler answers no response. */
    DefaultFirewallDoorTargetPath = "/"
)

/* ErrSecondFactorRequired is the cause of the 401 a login door answers to accepted credentials whose second factor was not presented, so an application's kernel.exception listener can render the challenge. */
var ErrSecondFactorRequired = errors.New("second factor required")

/* ErrSecondFactorLocked is the cause of the 429 answered to a second factor presented for an account past its allowance of refused factors. */
var ErrSecondFactorLocked = errors.New("second factor locked")

/* ReasonSecondFactorLocked is the reason the 429 of a locked second factor carries in its context. */
const ReasonSecondFactorLocked = "second_factor_locked"

/* ErrConcurrentSignIn is the cause of the 409 a door answers when a concurrent sign-in rotated the session the request started from, a double submit's second request: the client reads the session the first one left. */
var ErrConcurrentSignIn = errors.New("a concurrent sign-in rotated the session this request started from")

/* ErrSessionEndedConcurrently is the cause of the 409 a door answers when a concurrent sign-out ended the session the request started from: the client is signed out and signs in again. */
var ErrSessionEndedConcurrently = errors.New("a concurrent sign-out ended the session this request started from")

const (
    /* ReasonConcurrentSignIn is the reason the 409 of ErrConcurrentSignIn carries in its context. */
    ReasonConcurrentSignIn = "concurrent_sign_in"
    /* ReasonSessionEndedConcurrently is the reason the 409 of ErrSessionEndedConcurrently carries in its context. */
    ReasonSessionEndedConcurrently = "session_ended_concurrently"
)

/* secondFactorLock answers the rejection of a locked second factor, nil for any other token */
func secondFactorLock(token securitycontract.Token) securitycontract.TwoFactorRejection {
    rejection, reportsRejection := token.(securitycontract.TwoFactorRejection)
    if false == reportsRejection || false == rejection.SecondFactorLocked() {
        return nil
    }

    return rejection
}

/* newSecondFactorLockedRefusal is the 429 of a locked second factor, carrying the lockout's remainder as Retry-After */
func newSecondFactorLockedRefusal(rejection securitycontract.TwoFactorRejection, contextKey string, contextValue string) *exception.HttpException {
    refusal := exception.NewHttpError(
        nethttp.StatusTooManyRequests,
        exception.HttpErrorConfig{
            Message:    "too many attempts",
            Cause:      ErrSecondFactorLocked,
            RetryAfter: rejection.SecondFactorRetryAfter(),
        },
    )
    refusal.SetContextValue("reason", ReasonSecondFactorLocked)
    refusal.SetContextValue(contextKey, contextValue)

    return refusal
}

/* DefaultFirewallDoorMethods answers the methods a door serves when it declares none. */
func DefaultFirewallDoorMethods() []string {
    return []string{nethttp.MethodPost}
}

/* FirewallDoor is a door's public declaration, what the application publishes as a route definition and checks the registered routes against. */
type FirewallDoor struct {
    Name       string
    Path       string
    Methods    []string
    Attributes map[string]any
}

type firewallDoorSettings struct {
    name       string
    attributes map[string]any
    methods    []string
    targetPath   string
    csrfDisabled bool
}

func doorMethodsOrDefault(methods []string) []string {
    if 0 == len(methods) {
        return DefaultFirewallDoorMethods()
    }

    return append([]string{}, methods...)
}

func doorTargetPathOrDefault(targetPath string) string {
    if "" == targetPath {
        return DefaultFirewallDoorTargetPath
    }

    return targetPath
}

/* Doors answers the login, the logout and the csrf token door the firewall declares. */
func (instance *CompiledFirewall) Doors() []FirewallDoor {
    doors := make([]FirewallDoor, 0, 3)

    if "" != instance.loginPath {
        doors = append(doors, instance.loginDoor.publicForm(instance.loginPath))
    }

    if "" != instance.logoutPath {
        doors = append(doors, instance.logoutDoor.publicForm(instance.logoutPath))
    }

    if "" != instance.csrfTokenPath {
        doors = append(doors, instance.csrfTokenDoor.publicForm(instance.csrfTokenPath))
    }

    return doors
}

func (instance firewallDoorSettings) publicForm(path string) FirewallDoor {
    return FirewallDoor{
        Name:       instance.name,
        Path:       path,
        Methods:    append([]string{}, instance.methods...),
        Attributes: internal.CopyAnyMap(instance.attributes),
    }
}

func (instance firewallDoorSettings) serves(method string) bool {
    for _, doorMethod := range instance.methods {
        if doorMethod == method {
            return true
        }
    }

    return false
}

/* FirewallDoorPathForm is a path as a door compares it: the router reads "/login/" and "/login" as one route. */
func FirewallDoorPathForm(path string) string {
    if 1 >= len(path) {
        return path
    }

    trimmedPath := strings.TrimRight(path, "/")
    if "" == trimmedPath {
        return "/"
    }

    return trimmedPath
}

/* serveFirewallDoor answers a request on one of the firewall's doors; any other request passes on to the rest of the chain. A door is served before access control, which stands aside on what it answered. */
func serveFirewallDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    token securitycontract.Token,
) {
    if "" == firewall.loginPath && "" == firewall.logoutPath && "" == firewall.csrfTokenPath {
        return
    }

    httpRequest := requestEvent.Request().HttpRequest()
    if nil == httpRequest || nil == httpRequest.URL {
        return
    }

    /* the spelling the router matched, not the decoded URL.Path, so "%2F" cannot alias a door */
    path := FirewallDoorPathForm(http.RequestPathAsRouted(internal.RequestPathAsSent(httpRequest.URL)))

    if "" != firewall.loginPath && FirewallDoorPathForm(firewall.loginPath) == path && true == firewall.loginDoor.serves(httpRequest.Method) {
        serveLoginDoor(runtimeInstance, requestEvent, firewall, token)

        return
    }

    if "" != firewall.logoutPath && FirewallDoorPathForm(firewall.logoutPath) == path && true == firewall.logoutDoor.serves(httpRequest.Method) {
        serveLogoutDoor(runtimeInstance, requestEvent, firewall, token)

        return
    }

    /* HEAD rides the GET the door publishes, as the router's HEAD fallback does */
    if "" != firewall.csrfTokenPath && FirewallDoorPathForm(firewall.csrfTokenPath) == path && (nethttp.MethodGet == httpRequest.Method || nethttp.MethodHead == httpRequest.Method) {
        serveCsrfTokenDoor(runtimeInstance, requestEvent, firewall)
    }
}

/* serveCsrfTokenDoor answers the session's masked token, issuing its secret, to a client that renders no page to carry it */
func serveCsrfTokenDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
) {
    request := requestEvent.Request()

    /* judged before the limiter, as at the login door, so a cross-site page cannot spend the visitor's sign-in budget */
    if forgeryErr := refuseForgedDoorRequest(runtimeInstance, requestEvent, firewall, firewall.csrfTokenDoor); nil != forgeryErr {
        requestEvent.Refuse(forgeryErr)

        return
    }

    /* metered from the sign-in budget before the door reads the session, since it mints one for a cookie-less client */
    if nil != firewall.loginRateLimit && true == firewall.loginRateLimit.Apply(runtimeInstance, requestEvent) {
        return
    }

    if _, sessionErr := requestSessionAtFirewallDoor(request); nil != sessionErr {
        requestEvent.Refuse(refuseSessionErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.csrfTokenDoor.name, sessionErr))

        return
    }

    csrfToken, tokenErr := http.CsrfToken(request)
    if nil != tokenErr {
        requestEvent.Refuse(refuseSessionErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.csrfTokenDoor.name, tokenErr))

        return
    }

    response, responseErr := http.JsonResponse(nethttp.StatusOK, map[string]any{"token": csrfToken})
    if nil != responseErr {
        requestEvent.Refuse(responseErr)

        return
    }

    response.Headers().Set("Cache-Control", "no-store")

    requestEvent.SetResponse(response)
}

func serveLoginDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    token securitycontract.Token,
) {
    request := requestEvent.Request()

    /* judged before the limiter, so a forged sign-in spends none of the client's budget */
    if forgeryErr := refuseForgedDoorRequest(runtimeInstance, requestEvent, firewall, firewall.loginDoor); nil != forgeryErr {
        requestEvent.Refuse(forgeryErr)

        return
    }

    if nil != firewall.loginRateLimit && true == firewall.loginRateLimit.Apply(runtimeInstance, requestEvent) {
        return
    }

    /* without an authenticator the handler reads the source's token, and would answer "invalid credentials" for a credential nobody could check */
    if true == internal.IsNilInterface(firewall.loginAuthenticator) {
        if cause, unavailable := AuthenticationUnavailableCause(token); true == unavailable {
            if true == exception.ChainIs(cause, session.ErrSessionUnavailable) {
                requestEvent.Refuse(newSessionUnavailableRefusal(firewall, cause))

                return
            }

            requestEvent.Refuse(newAuthenticationUnavailableRefusal(firewall, cause))

            return
        }
    }

    previousSessionId := ""
    sessionIdAtDoor := ""

    /* a stateless firewall's identity rides the credential, so its doors neither read nor rotate a session nothing reads */
    if false == firewall.stateless {
        /* read before the authenticator and the handler, so a sign-in the session storage cannot complete checks no credential, spends no second factor and writes no identity to a session nothing stores */
        sessionInstance, sessionErr := requestSessionAtFirewallDoor(request)
        if nil != sessionErr {
            requestEvent.Refuse(refuseSessionErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, sessionErr))

            return
        }

        sessionIdAtDoor = sessionInstance.Id()
    }

    if false == internal.IsNilInterface(firewall.loginAuthenticator) {
        authenticatedToken, refusal := authenticateAtLoginDoor(runtimeInstance, requestEvent, firewall)
        if nil != refusal {
            requestEvent.Refuse(refusal)

            return
        }

        token = authenticatedToken

        if false == firewall.stateless {
            /* rotated before the handler writes the identity: an id the client held before signing in must not carry it */
            previousSessionId = sessionIdAtDoor

            if _, regenerateErr := http.RegenerateRequestSession(request); nil != regenerateErr {
                if refusal := refuseConcurrentSessionChange(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, regenerateErr); nil != refusal {
                    requestEvent.Refuse(refusal)

                    return
                }

                requestEvent.Refuse(refuseSessionErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, regenerateErr))

                return
            }
        }
    }

    result, loginErr := firewall.runLoginHandler(runtimeInstance, request, securitycontract.LoginInput{Token: token, PreviousSessionId: previousSessionId})
    if nil != loginErr {
        requestEvent.Refuse(refuseFailedSignIn(runtimeInstance, requestEvent, firewall, sessionIdAtDoor, loginErr))

        return
    }

    /* admitted before security.login.success, so a refused admission never ran its listeners; a pending second factor never reaches here */
    if false == firewall.stateless {
        if admitErr := http.AdmitRequestSession(request, SessionAccount(firewall.Name(), result.Token.UserIdentifier())); nil != admitErr {
            http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

            /* the handler wrote the identity whether or not the id changed */
            if currentSession, currentSessionErr := http.RequestSession(request); nil == currentSessionErr {
                currentSession.Clear()
            }

            if refusal := refuseConcurrentSessionChange(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, admitErr); nil != refusal {
                requestEvent.Refuse(refusal)

                return
            }

            requestEvent.Refuse(refuseSessionOperationErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, "admit", admitErr))

            return
        }
    }

    if dispatchErr := firewall.announceLoginSuccess(runtimeInstance, request, result); nil != dispatchErr {
        requestEvent.Refuse(refuseFailedSignIn(runtimeInstance, requestEvent, firewall, sessionIdAtDoor, dispatchErr))

        return
    }

    setSecurityContextOnRuntime(runtimeInstance, firewall, result.Token)

    answerFirewallDoor(
        requestEvent,
        result.Response,
        firewall.loginDoor.targetPath,
        func() (httpcontract.Response, error) {
            return http.JsonResponse(nethttp.StatusOK, map[string]any{"authenticated": true})
        },
    )
}

/* SessionAccount is the account the login door admits a session under: the firewall's name and the user identifier, so two firewalls never share a cap. */
func SessionAccount(firewallName string, userIdentifier string) string {
    return firewallName + "\x00" + userIdentifier
}

func refuseFailedSignIn(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    sessionIdAtDoor string,
    loginErr error,
) error {
    request := requestEvent.Request()

    /* a session rotated since the door read it, by the door or by the handler, may carry the identity, and a refused sign-in must not leave it usable */
    if false == firewall.stateless {
        if currentSession, currentSessionErr := http.RequestSession(request); nil == currentSessionErr && sessionIdAtDoor != currentSession.Id() {
            currentSession.Clear()
        }
    }

    if refusal := refuseConcurrentSessionChange(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, loginErr); nil != refusal {
        return refusal
    }

    /* a handler that rotated the session itself, the door without an authenticator, meets a session outage under its own reason */
    if true == exception.ChainIs(loginErr, session.ErrSessionUnavailable) {
        return refuseSessionErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.loginDoor.name, loginErr)
    }

    if true == exception.AnswersUnavailable(loginErr) {
        return refuseUnavailableAtLoginDoor(runtimeInstance, requestEvent, firewall, loginErr)
    }

    return loginErr
}

/* authenticateAtLoginDoor reads the credentials through the door's authenticator, on the token source's terms: refused credentials and a refused second factor raise security.login.failure, a second factor not yet presented is a challenge announced to nobody, and an authenticator's error is a failed sign-in only when it answers 401 or 403, a refused credential, an outage or a malformed request being none. An outage, a marked error with no http status around the mark or a token carrying securitycontract.AuthenticationUnavailable, is refused 503 with the firewall's Retry-After. */
func authenticateAtLoginDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
) (securitycontract.Token, error) {
    request := requestEvent.Request()

    var token securitycontract.Token = NewAnonymousToken()

    if true == firewall.loginAuthenticator.Supports(request) {
        authenticatedToken, authenticateErr := firewall.loginAuthenticator.Authenticate(runtimeInstance, request)
        if nil != authenticateErr {
            if true == exception.AnswersUnavailable(authenticateErr) {
                return nil, refuseUnavailableAtLoginDoor(runtimeInstance, requestEvent, firewall, authenticateErr)
            }

            if true == raisesLoginFailure(authenticateErr) {
                fileLoginFailureDispatchError(
                    runtimeInstance,
                    firewall.dispatchLoginFailure(runtimeInstance, request, authenticateErr),
                    exception.AsHttpException(authenticateErr).StatusCode(),
                    exceptioncontract.Context{"firewallName": firewall.Name()},
                )
            }

            return nil, authenticateErr
        }

        /* a typed nil token is how "no user" is written by hand */
        if false == internal.IsNilInterface(authenticatedToken) {
            token = authenticatedToken
        }
    }

    if cause, unavailable := AuthenticationUnavailableCause(token); true == unavailable {
        return nil, refuseUnavailableAtLoginDoor(runtimeInstance, requestEvent, firewall, cause)
    }

    if true == token.IsAuthenticated() {
        return token, nil
    }

    if _, isPending := token.(securitycontract.TwoFactorPending); true == isPending {
        rejection, reportsRejection := token.(securitycontract.TwoFactorRejection)
        if false == reportsRejection || false == rejection.SecondFactorRejected() {
            return nil, exception.NewHttpError(
                nethttp.StatusUnauthorized,
                exception.HttpErrorConfig{Message: ErrSecondFactorRequired.Error(), Cause: ErrSecondFactorRequired},
            )
        }
    }

    if rejection := secondFactorLock(token); nil != rejection {
        refusal := newSecondFactorLockedRefusal(rejection, "firewallName", firewall.Name())

        fileLoginFailureDispatchError(
            runtimeInstance,
            firewall.dispatchLoginFailure(runtimeInstance, request, refusal),
            nethttp.StatusTooManyRequests,
            exceptioncontract.Context{"firewallName": firewall.Name()},
        )

        return nil, refusal
    }

    failureErr := errors.New("invalid credentials")

    fileLoginFailureDispatchError(
        runtimeInstance,
        firewall.dispatchLoginFailure(runtimeInstance, request, failureErr),
        nethttp.StatusUnauthorized,
        exceptioncontract.Context{"firewallName": firewall.Name()},
    )

    return nil, exception.Unauthorized(failureErr.Error())
}

/* refuseUnavailableAtLoginDoor files the one record of a credential the door could not check, since no resolution listener saw it, unless the cause was already filed */
func refuseUnavailableAtLoginDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    cause error,
) error {
    if false == exception.IsAlreadyLogged(cause) {
        if logger := logging.LoggerFromRuntime(runtimeInstance); nil != logger {
            logger.Error(
                "security login door authenticator could not verify the credential: its platform is unavailable",
                resolutionLogContext(
                    cause,
                    requestEvent,
                    exceptioncontract.Context{
                        "firewallName": firewall.Name(),
                        "doorName":     firewall.loginDoor.name,
                    },
                ),
            )
        }
    }

    return newAuthenticationUnavailableRefusal(firewall, cause)
}

/* requestSessionAtFirewallDoor reads the request's session for a door and answers an unavailable session as the outage it stands for, since a sign-in has nowhere to put the identity and a sign-out cannot end what the storage cannot reach */
func requestSessionAtFirewallDoor(request httpcontract.Request) (sessioncontract.Session, error) {
    sessionInstance, sessionErr := http.RequestSession(request)
    if nil != sessionErr {
        return nil, sessionErr
    }

    if cause, isUnavailable := session.SessionUnavailableCause(sessionInstance); true == isUnavailable {
        /* an unavailable session an application built over an unmarked cause is still an outage at the door */
        if false == exception.AnswersUnavailable(cause) {
            cause = exception.MarkInfrastructureFailure(cause)
        }

        return nil, cause
    }

    return sessionInstance, nil
}

/* refuseConcurrentSessionChange answers nil unless a concurrent request rotated or ended the session this one started from. The credentials were checked and a second factor may be spent by then, so the refusal is recorded once, at warning. */
func refuseConcurrentSessionChange(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    doorName string,
    cause error,
) error {
    sentinel, reason, message, logMessage := ErrConcurrentSignIn, ReasonConcurrentSignIn, "sign-in already in progress", "security firewall door refused a request: a concurrent sign-in rotated the session it started from"

    /* a rotation refusal carries both causes, so the rotation is read first */
    if false == exception.ChainIs(cause, session.ErrSessionRotated) {
        if false == exception.ChainIs(cause, session.ErrSessionDeleted) {
            return nil
        }

        sentinel, reason, message, logMessage = ErrSessionEndedConcurrently, ReasonSessionEndedConcurrently, "the session was ended by a concurrent sign-out", "security firewall door refused a request: a concurrent sign-out ended the session it started from"
    }

    logContext := exceptioncontract.Context{"firewallName": firewall.Name(), "reason": reason}
    if "" != doorName {
        logContext["doorName"] = doorName
    }

    if logger := logging.LoggerFromRuntime(runtimeInstance); nil != logger {
        logger.Warning(logMessage, resolutionLogContext(cause, requestEvent, logContext))
    }

    refusal := exception.NewHttpError(
        nethttp.StatusConflict,
        exception.HttpErrorConfig{Message: message, Cause: sentinel},
    )
    refusal.SetContextValue("reason", reason)
    refusal.SetContextValue("firewallName", firewall.Name())

    exception.MarkLogged(refusal)

    return refusal
}

/* refuseSessionErrorAtFirewallDoor answers a session a door could not load or rotate: a storage that could not answer is refused 503 with the firewall's Retry-After and reason session_unavailable, its cause filed once, and any other error is refused as it is */
func refuseSessionErrorAtFirewallDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    doorName string,
    sessionErr error,
) error {
    return refuseSessionOperationErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, doorName, "read or rotate", sessionErr)
}

func refuseSessionOperationErrorAtFirewallDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    doorName string,
    operation string,
    sessionErr error,
) error {
    if false == exception.AnswersUnavailable(sessionErr) {
        return sessionErr
    }

    if false == exception.IsAlreadyLogged(sessionErr) {
        if logger := logging.LoggerFromRuntime(runtimeInstance); nil != logger {
            logContext := resolutionLogContext(
                sessionErr,
                requestEvent,
                exceptioncontract.Context{
                    "firewallName": firewall.Name(),
                    "doorName":     doorName,
                },
            )

            if false == internal.IsNilInterface(runtimeInstance) && true == internal.IsClientHangup(runtimeInstance.Context(), sessionErr) {
                logger.Warning("security firewall door could not "+operation+" the session: the client hung up", logContext)
            } else {
                logger.Error("security firewall door could not "+operation+" the session: its storage is unavailable", logContext)
            }
        }
    }

    return newSessionUnavailableRefusal(firewall, sessionErr)
}

func serveLogoutDoor(
    runtimeInstance containercontract.Runtime,
    requestEvent *http.KernelRequestEvent,
    firewall *CompiledFirewall,
    token securitycontract.Token,
) {
    request := requestEvent.Request()

    if forgeryErr := refuseForgedDoorRequest(runtimeInstance, requestEvent, firewall, firewall.logoutDoor); nil != forgeryErr {
        requestEvent.Refuse(forgeryErr)

        return
    }

    var sessionInstance sessioncontract.Session

    if false == firewall.stateless {
        /* read before the handler: a session the storage cannot answer cannot be ended, so nothing is cleared and the client is told to come back */
        var sessionErr error
        sessionInstance, sessionErr = requestSessionAtFirewallDoor(request)
        if nil != sessionErr {
            requestEvent.Refuse(refuseSessionErrorAtFirewallDoor(runtimeInstance, requestEvent, firewall, firewall.logoutDoor.name, sessionErr))

            return
        }
    }

    result, logoutErr := firewall.runLogoutHandler(runtimeInstance, request, securitycontract.LogoutInput{Token: token})
    if nil != logoutErr {
        if refusal := refuseConcurrentSessionChange(runtimeInstance, requestEvent, firewall, firewall.logoutDoor.name, logoutErr); nil != refusal {
            requestEvent.Refuse(refusal)

            return
        }

        requestEvent.Refuse(logoutErr)

        return
    }

    if false == firewall.stateless {
        /* the session ends, the one a handler rotated or published included: Clear routes the response path to deleting the entry and expiring the cookie */
        sessionInstance.Clear()

        if publishedSession, publishedErr := http.RequestSession(request); nil == publishedErr && publishedSession != sessionInstance {
            publishedSession.Clear()
        }
    }

    setSecurityContextOnRuntime(runtimeInstance, firewall, NewAnonymousToken())

    registerErr := http.OnSessionPersisted(request, logoutOutcomeDispatcher(runtimeInstance, request, firewall))
    if nil != registerErr {
        http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

        requestEvent.Refuse(registerErr)

        return
    }

    answerFirewallDoor(
        requestEvent,
        result.Response,
        firewall.logoutDoor.targetPath,
        func() (httpcontract.Response, error) {
            return http.EmptyResponse(nethttp.StatusNoContent), nil
        },
    )
}

/* a failure listener's error is logged, not returned, so the storage's 503 and its Retry-After reach the client's retry */
func logoutOutcomeDispatcher(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    firewall *CompiledFirewall,
) http.SessionPersistedCallback {
    return func(persistErr error) error {
        if nil == persistErr {
            return firewall.dispatchLogoutSuccess(runtimeInstance, request)
        }

        dispatchErr := firewall.dispatchLogoutFailure(runtimeInstance, request, persistErr)
        if nil != dispatchErr {
            if logger := logging.LoggerFromRuntime(runtimeInstance); nil != logger {
                logger.Error(
                    "security logout failure event dispatch failed",
                    exception.LogContext(
                        dispatchErr,
                        exception.LogContextOptions{
                            Extra: exceptioncontract.Context{
                                "firewallName": firewall.Name(),
                            },
                        },
                    ),
                )
            }
        }

        return nil
    }
}

/* answerFirewallDoor serves the handler's response; a handler that answered none redirects an html client and gives any other its own answer. */
func answerFirewallDoor(
    requestEvent *http.KernelRequestEvent,
    response httpcontract.Response,
    targetPath string,
    apiAnswer func() (httpcontract.Response, error),
) {
    if false == internal.IsNilInterface(response) {
        requestEvent.SetResponse(response)

        return
    }

    if true == http.PrefersHtml(requestEvent.Request()) {
        requestEvent.SetResponse(http.RedirectFound(targetPath))

        return
    }

    answer, answerErr := apiAnswer()
    if nil != answerErr {
        requestEvent.Refuse(answerErr)

        return
    }

    requestEvent.SetResponse(answer)
}
