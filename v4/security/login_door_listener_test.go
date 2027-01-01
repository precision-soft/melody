package security

import (
    "context"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    httpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

const (
    doorLoginPath  = "/login/check"
    doorLogoutPath = "/logout"
)

type doorFixture struct {
    kernel    *testKernel
    login     *doorLoginHandler
    logout    *doorLogoutHandler
    logger    *recordingLogger
    failures  *int
    successes *int
}

func (instance *doorFixture) serve(t *testing.T, method string, target string, headers map[string]string) *httptest.ResponseRecorder {
    t.Helper()

    serviceContainer := servedSecurityContainer(t, instance.kernel, instance.logger)

    request := httptest.NewRequest(method, target, strings.NewReader(""))
    request.Header.Set("Accept", "application/json")
    for name, value := range headers {
        request.Header.Set(name, value)
    }

    recorder := httptest.NewRecorder()
    instance.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    return recorder
}

func TestLoginDoor_APostOnThePathReachesTheHandlerAndServesItsResponse(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.login.response = http.TextResponse(nethttp.StatusAccepted, "signed in")

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusAccepted != recorder.Code || "signed in" != recorder.Body.String() {
        t.Fatalf("expected the handler's response, got %d %q", recorder.Code, recorder.Body.String())
    }

    if 1 != fixture.login.calls || 1 != *fixture.successes {
        t.Fatalf("expected one handler call and one success event, got %d and %d", fixture.login.calls, *fixture.successes)
    }
}

func TestLoginDoor_ATrailingSlashIsTheSameDoor(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.login.response = http.TextResponse(nethttp.StatusOK, "signed in")

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath+"/", nil); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the door, got %d", recorder.Code)
    }
}

func TestLoginDoor_AGetOnThePathIsNotServed(t *testing.T) {
    fixture := newDoorFixture(t, nil)

    if recorder := fixture.serve(t, nethttp.MethodGet, doorLoginPath, nil); nethttp.StatusNotFound != recorder.Code {
        t.Fatalf("expected 404, got %d", recorder.Code)
    }

    if 0 != fixture.login.calls {
        t.Fatalf("expected the handler untouched, got %d calls", fixture.login.calls)
    }
}

func TestLoginDoor_AnEncodedSeparatorDoesNotAliasThePath(t *testing.T) {
    fixture := newDoorFixture(t, nil)

    if recorder := fixture.serve(t, nethttp.MethodPost, "/login%2Fcheck", nil); nethttp.StatusNotFound != recorder.Code {
        t.Fatalf("expected 404, got %d", recorder.Code)
    }

    if 0 != fixture.login.calls {
        t.Fatalf("expected the handler untouched, got %d calls", fixture.login.calls)
    }
}

func TestLoginDoor_AnUndeclaredFirewallIsNotIntercepted(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginPath = ""
        config.LoginHandler = nil
    })

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil); nethttp.StatusNotFound != recorder.Code {
        t.Fatalf("expected 404, got %d", recorder.Code)
    }
}

func TestLoginDoor_AnotherFirewallsPathIsNotServed(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.Matcher = NewSegmentPrefixMatcher("/admin")
    })

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil); nethttp.StatusNotFound != recorder.Code {
        t.Fatalf("expected 404, got %d", recorder.Code)
    }
}

func TestLoginDoor_WithoutAnAuthenticatorTheHandlerGetsTheSourcesTokenAndNoRotation(t *testing.T) {
    sourceToken := NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)

    tokenSource := &doorTokenSource{token: sourceToken, recordsSession: true}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.TokenSource = tokenSource
    })

    fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if "u1" != fixture.login.input.Token.UserIdentifier() {
        t.Fatalf("expected the source's token, got %q", fixture.login.input.Token.UserIdentifier())
    }

    if "" == tokenSource.sessionIdAtResolve || tokenSource.sessionIdAtResolve != fixture.login.sessionWrittenTo {
        t.Fatalf("expected the handler to write to the session id at the door, at the door %q, written %q", tokenSource.sessionIdAtResolve, fixture.login.sessionWrittenTo)
    }
}

func TestLoginDoor_AnAuthenticatedRequestIsRotatedBeforeTheHandlerWrites(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
    }

    previousId := authenticator.sessionIdAtAuthentication
    if "" == previousId || previousId == fixture.login.sessionWrittenTo {
        t.Fatalf("expected the handler to write to a rotated id, previous %q, written %q", previousId, fixture.login.sessionWrittenTo)
    }

    cookie := doorSessionCookie(recorder)
    if nil == cookie || fixture.login.sessionWrittenTo != cookie.Value {
        t.Fatalf("expected the rotated id on the cookie %q, got %+v", fixture.login.sessionWrittenTo, cookie)
    }
}

func TestLoginDoor_ASuccessfulLoginPublishesTheTokenToTheRestOfTheChain(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })

    published := ""
    fixture.kernel.eventDispatcher.AddListener(
        "kernel.response",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            if securityContext, exists := SecurityContextFromRuntime(runtimeInstance); true == exists {
                published = securityContext.Token().UserIdentifier()
            }

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if "u1" != published {
        t.Fatalf("expected the signed-in token published, got %q", published)
    }
}

func TestLoginDoor_NoResponseRedirectsAnHtmlClientAndAnswersJsonToAnApiClient(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginTargetPath = "/catalogue"
    })

    html := fixture.serve(t, nethttp.MethodPost, doorLoginPath, map[string]string{"Accept": "text/html"})
    if nethttp.StatusFound != html.Code || "/catalogue" != html.Header().Get("Location") {
        t.Fatalf("expected a redirect to the target path, got %d %q", html.Code, html.Header().Get("Location"))
    }

    api := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)
    if nethttp.StatusOK != api.Code || false == strings.Contains(api.Body.String(), `"authenticated":true`) {
        t.Fatalf("expected the json answer, got %d %q", api.Code, api.Body.String())
    }
}

func TestLoginDoor_RefusedCredentialsAnswer401AndRaiseTheFailure(t *testing.T) {
    for name, authenticator := range map[string]*doorAuthenticator{
        "unsupported":     {unsupported: true, token: NewAuthenticatedToken("u1", nil, nil)},
        "anonymous":       {token: NewAnonymousToken()},
        "rejected factor": {token: NewTwoFactorRejectedToken(NewAuthenticatedToken("u1", nil, nil))},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.LoginAuthenticator = authenticator
            })

            recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

            if nethttp.StatusUnauthorized != recorder.Code {
                t.Fatalf("expected 401, got %d", recorder.Code)
            }

            /* a sign-in form answers its own refusal, it is no http authentication scheme to challenge with */
            if "" != recorder.Header().Get("WWW-Authenticate") {
                t.Fatalf("expected the login door's 401 without a challenge, got %q", recorder.Header().Get("WWW-Authenticate"))
            }

            if 1 != *fixture.failures || 0 != fixture.login.calls {
                t.Fatalf("expected one failure and no handler call, got %d and %d", *fixture.failures, fixture.login.calls)
            }
        })
    }
}

func TestLoginDoor_ASecondFactorNotPresentedIsAChallengeAnnouncedToNobody(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewTwoFactorPendingToken(NewAuthenticatedToken("u1", nil, nil))}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })

    var refusal error
    fixture.kernel.eventDispatcher.AddListener(
        "kernel.exception",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            if exceptionEvent, ok := eventValue.Payload().(*http.KernelExceptionEvent); true == ok {
                refusal = exceptionEvent.Err()
            }

            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusUnauthorized != recorder.Code || 0 != *fixture.failures || "" != recorder.Header().Get("WWW-Authenticate") {
        t.Fatalf("expected 401 without a challenge and no failure event, got %d, %q and %d", recorder.Code, recorder.Header().Get("WWW-Authenticate"), *fixture.failures)
    }

    if false == errors.Is(refusal, ErrSecondFactorRequired) {
        t.Fatalf("expected the challenge's cause reachable by a listener, got %v", refusal)
    }
}

func TestLoginDoor_AnAuthenticatorErrorIsNoFailedSignIn(t *testing.T) {
    authenticator := &doorAuthenticator{err: exception.ServiceUnavailable("store down")}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusServiceUnavailable != recorder.Code || 0 != *fixture.failures || 0 != fixture.login.calls {
        t.Fatalf("expected 503, no failure event and no handler call, got %d, %d and %d", recorder.Code, *fixture.failures, fixture.login.calls)
    }
}

func TestLoginDoor_AFailedFailureDispatchKeepsTheRefusalAndIsFiled(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAnonymousToken()}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })

    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginFailure, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("audit refused")
    }, eventcontract.ListenerConfig{Priority: 100})

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusUnauthorized != recorder.Code {
        t.Fatalf("expected the refusal kept, got %d", recorder.Code)
    }

    for _, record := range fixture.logger.recordsAtLevel(loggingcontract.LevelError) {
        if "security login failure event dispatch failed" == record.message {
            return
        }
    }

    t.Fatal("expected the failed dispatch filed at error")
}

func TestLoginDoor_AHandlerErrorRefusesAndRaisesTheFailureForARefusedCredentialOnly(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.login.err = exception.Conflict("taken")

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusConflict != recorder.Code || 0 != *fixture.failures {
        t.Fatalf("expected 409 and no failure event, got %d and %d", recorder.Code, *fixture.failures)
    }

    refused := newDoorFixture(t, nil)
    refused.login.err = exception.Forbidden("account locked")

    recorder = refused.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusForbidden != recorder.Code || 1 != *refused.failures {
        t.Fatalf("expected 403 and one failure event, got %d and %d", recorder.Code, *refused.failures)
    }
}

func TestLoginDoor_AnExhaustedLimiterAnswers429BeforeAuthenticating(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", nil, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
        config.LoginRateLimit = httpmiddleware.NewRateLimitGate(httpmiddleware.NewFixedWindowLimiter("test", 1, 60_000_000_000, httpmiddleware.LimiterConfig{}), httpmiddleware.RateLimitConfig{})
    })

    fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)
    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusTooManyRequests != recorder.Code || 1 != authenticator.calls {
        t.Fatalf("expected 429 with the authenticator run only once, got %d and %d", recorder.Code, authenticator.calls)
    }

    if "60" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected the window's remainder as Retry-After on the wire, got %q", recorder.Header().Get("Retry-After"))
    }
}

func TestDoors_ACrossSiteRequestIsRefusedUnlessTheCsrfCheckIsDisabled(t *testing.T) {
    for name, testCase := range map[string]struct {
        headers map[string]string
        status  int
    }{
        "cross-site":     {map[string]string{"Sec-Fetch-Site": "cross-site"}, nethttp.StatusForbidden},
        "sibling":        {map[string]string{"Sec-Fetch-Site": "same-site"}, nethttp.StatusForbidden},
        "same-origin":    {map[string]string{"Sec-Fetch-Site": "same-origin"}, nethttp.StatusOK},
        "user initiated": {map[string]string{"Sec-Fetch-Site": "none"}, nethttp.StatusOK},
        "foreign origin": {map[string]string{"Origin": "https://elsewhere.example"}, nethttp.StatusForbidden},
        "foreign host":   {map[string]string{"Origin": "http://elsewhere.example"}, nethttp.StatusForbidden},
        "other scheme":   {map[string]string{"Origin": "https://example.com"}, nethttp.StatusForbidden},
        "opaque origin":  {map[string]string{"Origin": "null"}, nethttp.StatusForbidden},
        "own origin":     {map[string]string{"Origin": "http://example.com"}, nethttp.StatusOK},
        "no metadata":    {nil, nethttp.StatusOK},
        "metadata first": {map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://elsewhere.example"}, nethttp.StatusOK},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newDoorFixture(t, nil)

            if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, testCase.headers); testCase.status != recorder.Code {
                t.Fatalf("expected %d on the login door, got %d", testCase.status, recorder.Code)
            }

            logoutStatus := testCase.status
            if nethttp.StatusOK == logoutStatus {
                logoutStatus = nethttp.StatusNoContent
            }

            if recorder := fixture.serve(t, nethttp.MethodPost, doorLogoutPath, testCase.headers); logoutStatus != recorder.Code {
                t.Fatalf("expected %d on the logout door, got %d", logoutStatus, recorder.Code)
            }
        })
    }

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginCsrfDisabled = true
        config.LogoutCsrfDisabled = true
    })

    crossSite := map[string]string{"Sec-Fetch-Site": "cross-site"}

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, crossSite); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the admitted login, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLogoutPath, crossSite); nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected the admitted logout, got %d", recorder.Code)
    }
}

func TestLogoutDoor_EndsTheSessionEvenWhenTheHandlerDidNot(t *testing.T) {
    fixture := newDoorFixture(t, nil)

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    sessionManager := session.SessionManagerMustFromResolver(t.Context(), serviceContainer)

    live := mustSession(sessionManager.NewSession(sessionRuntime()))
    live.Set("identity", "u1")
    if saveErr := sessionManager.SaveSession(sessionRuntime(), live); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    request := httptest.NewRequest(nethttp.MethodPost, doorLogoutPath, nil)
    request.Header.Set("Accept", "text/html")
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: live.Id()})
    /* the browser states its own origin, so the forgery check passes the request in its default mode */
    request.Header.Set("Sec-Fetch-Site", "same-origin")

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    if 1 != fixture.logout.calls || nethttp.StatusFound != recorder.Code || "/" != recorder.Header().Get("Location") {
        t.Fatalf("expected the handler and a redirect to /, got %d calls, %d %q", fixture.logout.calls, recorder.Code, recorder.Header().Get("Location"))
    }

    cookie := doorSessionCookie(recorder)
    if nil == cookie || 0 <= cookie.MaxAge {
        t.Fatalf("expected the cookie expired, got %+v", cookie)
    }

    if stored := mustSession(sessionManager.Session(sessionRuntime(), live.Id())); false == exception.IsNil(stored) {
        t.Fatalf("expected the session gone, got %+v", stored)
    }

}

func TestLogoutDoor_AGetOnThePathIsNotServed(t *testing.T) {
    fixture := newDoorFixture(t, nil)

    if recorder := fixture.serve(t, nethttp.MethodGet, doorLogoutPath, nil); nethttp.StatusNotFound != recorder.Code || 0 != fixture.logout.calls {
        t.Fatalf("expected 404 and no handler call, got %d and %d", recorder.Code, fixture.logout.calls)
    }
}

func TestLogoutDoor_AnAnonymousPostIsServed(t *testing.T) {
    fixture := newDoorFixture(t, nil)

    recorder := fixture.serve(t, nethttp.MethodPost, doorLogoutPath, nil)

    if nethttp.StatusNoContent != recorder.Code || 1 != fixture.logout.calls {
        t.Fatalf("expected 204 and the handler, got %d and %d", recorder.Code, fixture.logout.calls)
    }

    if nil == fixture.logout.input.Token || true == fixture.logout.input.Token.IsAuthenticated() {
        t.Fatalf("expected the anonymous token handed to the handler, got %+v", fixture.logout.input.Token)
    }
}

func TestLogoutDoor_AFailedSuccessListenerStillEndsTheSession(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLogoutSuccess, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("audit unavailable")
    }, eventcontract.ListenerConfig{})

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    sessionManager := session.SessionManagerMustFromResolver(t.Context(), serviceContainer)

    live := mustSession(sessionManager.NewSession(sessionRuntime()))
    live.Set("identity", "u1")
    if saveErr := sessionManager.SaveSession(sessionRuntime(), live); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    request := httptest.NewRequest(nethttp.MethodPost, doorLogoutPath, nil)
    request.Header.Set("Accept", "application/json")
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: live.Id()})
    /* the browser states its own origin, so the forgery check passes the request in its default mode */
    request.Header.Set("Sec-Fetch-Site", "same-origin")

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected the listener's error answered, got %d", recorder.Code)
    }

    if cookie := doorSessionCookie(recorder); nil == cookie || 0 <= cookie.MaxAge {
        t.Fatalf("expected the error answer to keep the expired cookie, got %+v", cookie)
    }

    if stored := mustSession(sessionManager.Session(sessionRuntime(), live.Id())); false == exception.IsNil(stored) {
        t.Fatalf("expected the session gone, got %+v", stored)
    }
}

func TestLoginDoor_ARefusedSignInEndsTheSessionTheDoorRotated(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })
    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginSuccess, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("audit unavailable")
    }, eventcontract.ListenerConfig{Priority: 100})

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected the refusal, got %d", recorder.Code)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && 0 <= cookie.MaxAge {
        t.Fatalf("expected no usable session cookie, got %+v", cookie)
    }
}

func TestLoginDoor_ARefusedSignInEndsTheSessionTheHandlerRotated(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.login.rotate = true
    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginSuccess, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("audit unavailable")
    }, eventcontract.ListenerConfig{Priority: 100})

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected the refusal, got %d", recorder.Code)
    }

    if 1 != fixture.login.calls {
        t.Fatalf("expected the handler to have run, got %d calls", fixture.login.calls)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && 0 <= cookie.MaxAge {
        t.Fatalf("expected no usable session cookie, got %+v", cookie)
    }
}

func TestLoginDoor_ARefusedSignInEndsTheSessionTheHandlerWroteWithoutRotating(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginSuccess, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("audit unavailable")
    }, eventcontract.ListenerConfig{Priority: 100})

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusInternalServerError != recorder.Code || 1 != fixture.login.calls || "" == fixture.login.sessionWrittenTo {
        t.Fatalf("expected the refusal after the handler wrote the session, got %d, %d calls, written to %q", recorder.Code, fixture.login.calls, fixture.login.sessionWrittenTo)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && "" != cookie.Value && 0 <= cookie.MaxAge {
        t.Fatalf("expected no usable session cookie, got %+v", cookie)
    }
}

func TestLogoutDoor_AHandlerErrorKeepsTheSession(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.logout.err = exception.Conflict("cannot")

    recorder := fixture.serve(t, nethttp.MethodPost, doorLogoutPath, nil)

    if nethttp.StatusConflict != recorder.Code {
        t.Fatalf("expected 409, got %d", recorder.Code)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && 0 > cookie.MaxAge {
        t.Fatalf("expected the session kept, got an expired cookie %+v", cookie)
    }
}

func TestDoor_AccessControlStandsAsideForAServedDoor(t *testing.T) {
    manager := &countingDecisionManager{}

    login := &doorLoginHandler{}
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        Name:                  "main",
        Matcher:               NewPathPrefixMatcher("/"),
        TokenSource:           &doorTokenSource{},
        LoginPath:             doorLoginPath,
        LoginHandler:          login,
        AccessControl:         newRefusalSiteAccessControl(),
        AccessDecisionManager: manager,
    })

    kernel := newTestKernel()
    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelSecurityResolutionListener(kernel, registry)
    RegisterKernelAccessControlListener(kernel, registry)

    fixture := &doorFixture{kernel: kernel, login: login, logger: &recordingLogger{}}

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the door served, got %d", recorder.Code)
    }

    if 0 != manager.calls {
        t.Fatalf("expected no decision on a served door, got %d", manager.calls)
    }
}

func TestDoor_AServedDoorIsNotJournaledAsNoRoute(t *testing.T) {
    fixture := newDoorFixture(t, nil)

    fixture.kernel.httpRouter.(*http.Router).DeclareRouteDefinition(doorLoginPath, httpcontract.RouteOptions{Name: "door.login", Methods: []string{nethttp.MethodPost}})

    var routeName string
    fixture.login.response = http.EmptyResponse(nethttp.StatusNoContent)
    fixture.kernel.eventDispatcher.AddListener(
        "kernel.request",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            if requestEvent, ok := eventValue.Payload().(*http.KernelRequestEvent); true == ok {
                routeName = requestEvent.Request().RouteName()
            }

            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )

    fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if "door.login" != routeName {
        t.Fatalf("expected the door's route name on the request, got %q", routeName)
    }

    for _, record := range fixture.logger.recordsAtLevel(loggingcontract.LevelWarning) {
        if "no route matched" == record.message {
            t.Fatalf("expected no no-route record, got %+v", record)
        }
    }

    unserved := newDoorFixture(t, nil)
    unserved.kernel.httpRouter.(*http.Router).DeclareRouteDefinition(doorLoginPath, httpcontract.RouteOptions{Name: "door.login", Methods: []string{nethttp.MethodPost}})
    unserved.serve(t, nethttp.MethodGet, doorLoginPath, nil)

    written := false
    for _, record := range unserved.logger.recordsAtLevel(loggingcontract.LevelWarning) {
        if "no route matched" == record.message {
            written = true
        }
    }

    if false == written {
        t.Fatal("expected a method the door does not serve journaled as no route")
    }
}

func doorSessionCookie(recorder *httptest.ResponseRecorder) *nethttp.Cookie {
    for _, cookie := range recorder.Result().Cookies() {
        if session.DefaultSessionCookieName == cookie.Name {
            return cookie
        }
    }

    return nil
}

type doorOwnUnavailableToken struct {
    AnonymousToken
}

func (instance *doorOwnUnavailableToken) AuthenticationUnavailableCause() error {
    return exception.MarkInfrastructureFailure(errors.New("redis is down"))
}

func TestLoginDoor_AnUnavailableTokenOnADoorWithoutAnAuthenticatorIsRefusedBeforeTheHandler(t *testing.T) {
    for name, token := range map[string]securitycontract.Token{
        "the framework's token":   NewUnavailableToken(exception.MarkInfrastructureFailure(errors.New("redis is down"))),
        "the application's token": &doorOwnUnavailableToken{},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.TokenSource = &doorTokenSource{token: token}
                config.UnavailableRetryAfter = bound.Of(7 * time.Second)
            })

            recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

            if nethttp.StatusServiceUnavailable != recorder.Code || "7" != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected 503 with Retry-After 7, got %d %q: %s", recorder.Code, recorder.Header().Get("Retry-After"), recorder.Body.String())
            }

            if 0 != fixture.login.calls || 0 != *fixture.failures || 0 != *fixture.successes {
                t.Fatalf("expected no handler call and no sign-in event, got %d calls, %d failures, %d successes", fixture.login.calls, *fixture.failures, *fixture.successes)
            }

            if 1 != len(fixture.logger.recordsAtLevel(loggingcontract.LevelError)) {
                t.Fatalf("expected the one Error record, got %v", fixture.logger.records)
            }
        })
    }
}

func TestLoginDoor_ADoorAuthenticatorDecidesOverAnUnavailableSourceToken(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.TokenSource = &doorTokenSource{token: NewUnavailableToken(exception.MarkInfrastructureFailure(errors.New("redis is down")))}
        config.LoginAuthenticator = authenticator
    })
    fixture.login.response = http.TextResponse(nethttp.StatusOK, "signed in")

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusOK != recorder.Code || 1 != authenticator.calls || 1 != fixture.login.calls {
        t.Fatalf("expected the authenticator's sign-in served, got %d, %d authenticator calls, %d handler calls", recorder.Code, authenticator.calls, fixture.login.calls)
    }
}

func TestLoginDoor_AnAuthenticatorThatCouldNotCheckTheCredentialIsRefusedWith503AndRetryAfter(t *testing.T) {
    alreadyFiled := exception.NewError("redis is down", nil, nil)
    _ = exception.MarkLogged(alreadyFiled)

    for name, turn := range map[string]struct {
        authenticator *doorAuthenticator
        records       int
    }{
        "a marked error":                             {authenticator: &doorAuthenticator{err: exception.MarkInfrastructureFailure(errors.New("redis is down"))}, records: 1},
        "an unavailable token":                       {authenticator: &doorAuthenticator{token: NewUnavailableToken(exception.MarkInfrastructureFailure(errors.New("redis is down")))}, records: 1},
        "a marked error already filed":               {authenticator: &doorAuthenticator{err: exception.MarkInfrastructureFailure(alreadyFiled)}, records: 0},
        "the application's own token":                {authenticator: &doorAuthenticator{token: &doorOwnUnavailableToken{}}, records: 1},
        "a token both unavailable and authenticated": {authenticator: &doorAuthenticator{token: &unavailableAuthenticatedToken{}}, records: 1},
        "a store's status under the mark":            {authenticator: &doorAuthenticator{err: exception.MarkInfrastructureFailure(exception.NewHttpException(nethttp.StatusNotFound, "remote said no such user"))}, records: 1},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.LoginAuthenticator = turn.authenticator
                config.UnavailableRetryAfter = bound.Of(7 * time.Second)
            })

            recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

            if nethttp.StatusServiceUnavailable != recorder.Code || "7" != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected 503 with Retry-After 7, got %d %q: %s", recorder.Code, recorder.Header().Get("Retry-After"), recorder.Body.String())
            }

            if 0 != fixture.login.calls || 0 != *fixture.failures || 0 != *fixture.successes {
                t.Fatalf("expected no handler call and no sign-in event, got %d calls, %d failures, %d successes", fixture.login.calls, *fixture.failures, *fixture.successes)
            }

            if cookie := doorSessionCookie(recorder); nil != cookie {
                t.Fatalf("expected the session not rotated, got %+v", cookie)
            }

            records := fixture.logger.recordsAtLevel(loggingcontract.LevelError)
            if turn.records != len(records) {
                t.Fatalf("expected %d Error records, got %v", turn.records, fixture.logger.records)
            }

            if 1 == len(records) && ("main" != records[0].context["firewallName"] || doorLoginPath != records[0].context["path"] || nethttp.MethodPost != records[0].context["method"]) {
                t.Fatalf("expected the record to name the firewall, the method and the path, got %v", records[0].context)
            }
        })
    }
}

func TestLoginDoor_AnAuthenticatorErrorThatAnswersAStatusKeepsIt(t *testing.T) {
    for name, turn := range map[string]struct {
        err    error
        status int
    }{
        "a marked cause under a 400":  {err: exception.NewHttpError(nethttp.StatusBadRequest, exception.HttpErrorConfig{Message: "malformed", Cause: exception.MarkInfrastructureFailure(errors.New("redis is down"))}), status: nethttp.StatusBadRequest},
        "a 429 around a marked cause": {err: exception.NewHttpError(nethttp.StatusTooManyRequests, exception.HttpErrorConfig{Message: "too many", Cause: exception.MarkInfrastructureFailure(errors.New("redis is down"))}), status: nethttp.StatusTooManyRequests},
        "an unmarked error":           {err: errors.New("malformed json"), status: nethttp.StatusInternalServerError},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.LoginAuthenticator = &doorAuthenticator{err: turn.err}
            })

            recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

            if turn.status != recorder.Code || "" != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected %d without Retry-After, got %d %q", turn.status, recorder.Code, recorder.Header().Get("Retry-After"))
            }
        })
    }
}

func TestLoginDoor_TheUnavailableRefusalNamesTheDoorAndCarriesTheCause(t *testing.T) {
    storeErr := errors.New("redis is down")
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{err: exception.MarkInfrastructureFailure(storeErr)}
        config.LoginName = "security.main.login"
    })

    var observedErr error
    fixture.kernel.eventDispatcher.AddListener(kernelcontract.EventKernelException, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        observedErr = eventValue.Payload().(*http.KernelExceptionEvent).Err()

        return nil
    }, eventcontract.ListenerConfig{Priority: 10})

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusServiceUnavailable != recorder.Code || false == errors.Is(observedErr, storeErr) || false == errors.Is(observedErr, ErrAuthenticationUnavailable) {
        t.Fatalf("expected the 503 to carry the cause and the sentinel, got %d %v", recorder.Code, observedErr)
    }

    records := fixture.logger.recordsAtLevel(loggingcontract.LevelError)
    if 1 != len(records) {
        t.Fatalf("expected one Error record, got %v", fixture.logger.records)
    }

    record := records[0]
    if "security login door authenticator could not verify the credential: its platform is unavailable" != record.message || "security.main.login" != record.context["doorName"] || "redis is down" != record.context["error"] {
        t.Fatalf("expected the record to name the door and the cause, got %q %v", record.message, record.context)
    }
}

func TestLoginDoor_AHandlerThatCouldNotReachItsStoreIsRefusedWith503AndNoFailedSignIn(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
        config.UnavailableRetryAfter = bound.Of(7 * time.Second)
    })
    fixture.login.err = exception.MarkInfrastructureFailure(errors.New("session store is down"))

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusServiceUnavailable != recorder.Code || "7" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with Retry-After 7, got %d %q: %s", recorder.Code, recorder.Header().Get("Retry-After"), recorder.Body.String())
    }

    if 0 != *fixture.failures || 1 != len(fixture.logger.recordsAtLevel(loggingcontract.LevelError)) {
        t.Fatalf("expected no failure event and one Error record, got %d failures, %v", *fixture.failures, fixture.logger.records)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && 0 <= cookie.MaxAge {
        t.Fatalf("expected the rotated session ended, got %+v", cookie)
    }

    unmarked := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
    })
    unmarked.login.err = errors.New("handler bug")
    if refused := unmarked.serve(t, nethttp.MethodPost, doorLoginPath, nil); nethttp.StatusInternalServerError != refused.Code || 0 != *unmarked.failures {
        t.Fatalf("expected an unmarked handler error 500 with no failure event, got %d, %d failures", refused.Code, *unmarked.failures)
    }
}

type rotationFailingSessionManager struct {
    sessioncontract.Manager
}

func (instance *rotationFailingSessionManager) RegenerateSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (sessioncontract.Session, error) {
    return nil, exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))
}

type hangupDuringRotationSessionManager struct {
    sessioncontract.Manager
    hangup context.CancelFunc
}

func (instance *hangupDuringRotationSessionManager) RegenerateSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (sessioncontract.Session, error) {
    instance.hangup()

    return instance.Manager.RegenerateSession(runtimeInstance, sessionInstance)
}

const doorFirewallRetryAfter = 9 * time.Second

const doorSessionCookieValue = "0123456789abcdef0123456789abcdef"

func serveDoorOverSessionManager(t *testing.T, fixture *doorFixture, method string, target string, wrap func(sessioncontract.Manager) sessioncontract.Manager) *httptest.ResponseRecorder {
    t.Helper()

    return serveDoorWithCookie(t, fixture, method, target, doorSessionCookieValue, wrap)
}

func serveDoorWithCookie(t *testing.T, fixture *doorFixture, method string, target string, cookieValue string, wrap func(sessioncontract.Manager) sessioncontract.Manager) *httptest.ResponseRecorder {
    t.Helper()

    return serveDoorUnderRequestContext(t, context.Background(), fixture, method, target, cookieValue, wrap)
}

func serveDoorUnderRequestContext(t *testing.T, requestContext context.Context, fixture *doorFixture, method string, target string, cookieValue string, wrap func(sessioncontract.Manager) sessioncontract.Manager) *httptest.ResponseRecorder {
    t.Helper()

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    if nil != wrap {
        serviceContainer.MustOverrideProtectedInstance(
            session.ServiceSessionManager,
            wrap(session.SessionManagerMustFromResolver(t.Context(), serviceContainer)),
            container.OverrideOptions{},
        )
    }

    request := httptest.NewRequest(method, target, strings.NewReader("")).WithContext(requestContext)
    request.Header.Set("Accept", "application/json")
    if "" != cookieValue {
        request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: cookieValue})
    }

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    return recorder
}

func (instance *doorFixture) refusals() *[]error {
    recorded := []error{}

    instance.kernel.eventDispatcher.AddListener(kernelcontract.EventKernelException, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        if exceptionEvent, isExceptionEvent := eventValue.Payload().(*http.KernelExceptionEvent); true == isExceptionEvent {
            recorded = append(recorded, exceptionEvent.Err())
        }

        return nil
    }, eventcontract.ListenerConfig{Priority: 100})

    return &recorded
}

func requireSessionUnavailableRefusal(t *testing.T, recorded *[]error) {
    t.Helper()

    if 1 != len(*recorded) {
        t.Fatalf("expected one refusal, got %v", *recorded)
    }

    refusal := (*recorded)[0]

    var httpException *exception.HttpException
    if false == errors.Is(refusal, session.ErrSessionUnavailable) || false == exception.ChainAs(refusal, &httpException) || "session_unavailable" != httpException.Context()["reason"] {
        t.Fatalf("expected the refusal under reason session_unavailable with session.ErrSessionUnavailable in the chain, got %v", refusal)
    }
}

func (instance *doorFixture) recordsAt(level loggingcontract.Level, message string) int {
    instance.logger.mutex.Lock()
    defer instance.logger.mutex.Unlock()

    count := 0
    for _, record := range instance.logger.records {
        if level == record.level && ("" == message || message == record.message) {
            count++
        }
    }

    return count
}

func (instance *doorFixture) errorRecords() int {
    return instance.recordsAt(loggingcontract.LevelError, "")
}

func TestLoginDoor_ASessionOutageIsRefusedBeforeTheAuthenticator(t *testing.T) {
    for caseName, cookieValue := range map[string]string{"stored session": doorSessionCookieValue, "no session cookie": ""} {
        t.Run(caseName, func(t *testing.T) {
            authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.LoginAuthenticator = authenticator
                config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
            })

            recorded := fixture.refusals()

            recorder := serveDoorWithCookie(t, fixture, nethttp.MethodPost, doorLoginPath, cookieValue, func(manager sessioncontract.Manager) sessioncontract.Manager {
                return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
            })

            if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected 503 with the firewall's Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
            }

            requireSessionUnavailableRefusal(t, recorded)

            if 0 != authenticator.calls || 0 != fixture.login.calls || 0 != *fixture.failures || 0 != *fixture.successes {
                t.Fatalf("expected neither the authenticator, the handler nor a sign-in event, got %d authenticator calls, %d handler calls, %d failures, %d successes", authenticator.calls, fixture.login.calls, *fixture.failures, *fixture.successes)
            }

            if 1 != fixture.errorRecords() {
                t.Fatalf("expected one error record for the outage, got %d", fixture.errorRecords())
            }

            if "" != recorder.Header().Get("Set-Cookie") {
                t.Fatalf("expected no session cookie on the refused sign-in, got %q", recorder.Header().Get("Set-Cookie"))
            }
        })
    }
}

func TestLoginDoor_AnUnmarkedSessionErrorAnswers500(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
        config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
    })

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &loadFailingSessionManager{Manager: manager, err: exception.NewError("could not generate unique session id", nil, nil)}
    })

    if nethttp.StatusInternalServerError != recorder.Code || "" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 500 with no Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    if 0 != authenticator.calls || 0 != *fixture.failures {
        t.Fatalf("expected no authenticator call and no failed sign-in, got %d calls, %d failures", authenticator.calls, *fixture.failures)
    }
}

func TestLoginDoor_ARotationOutageAnswersTheFirewallDelay(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
        config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
    })

    recorded := fixture.refusals()

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &rotationFailingSessionManager{Manager: manager}
    })

    if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with the firewall's Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    requireSessionUnavailableRefusal(t, recorded)

    if 0 != fixture.login.calls || 0 != *fixture.failures || 0 != *fixture.successes {
        t.Fatalf("expected neither the handler nor a sign-in event, got %d calls, %d failures, %d successes", fixture.login.calls, *fixture.failures, *fixture.successes)
    }

    if 1 != fixture.errorRecords() {
        t.Fatalf("expected one error record for the outage, got %d", fixture.errorRecords())
    }

    if "" != recorder.Header().Get("Set-Cookie") {
        t.Fatalf("expected no session cookie on the refused sign-in, got %q", recorder.Header().Get("Set-Cookie"))
    }
}

func TestLoginDoor_ARotationTheClientsHangupCutIsRecordedAtWarning(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
        config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
    })

    recorded := fixture.refusals()

    requestContext, hangup := context.WithCancel(context.Background())
    defer hangup()

    serveDoorUnderRequestContext(t, requestContext, fixture, nethttp.MethodPost, doorLoginPath, doorSessionCookieValue, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &hangupDuringRotationSessionManager{Manager: manager, hangup: hangup}
    })

    requireSessionUnavailableRefusal(t, recorded)

    if 0 != fixture.errorRecords() || 0 == fixture.recordsAt(loggingcontract.LevelWarning, "security firewall door could not read or rotate the session: the client hung up") {
        t.Fatalf("expected the hangup recorded at warning and no error, got %d errors", fixture.errorRecords())
    }
}

func TestLogoutDoor_ASessionOutageIsRefusedBeforeTheHandler(t *testing.T) {
    for caseName, cookieValue := range map[string]string{"stored session": doorSessionCookieValue, "no session cookie": ""} {
        t.Run(caseName, func(t *testing.T) {
            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
            })

            recorded := fixture.refusals()

            recorder := serveDoorWithCookie(t, fixture, nethttp.MethodPost, doorLogoutPath, cookieValue, func(manager sessioncontract.Manager) sessioncontract.Manager {
                return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
            })

            if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected 503 with the firewall's Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
            }

            requireSessionUnavailableRefusal(t, recorded)

            if 0 != fixture.logout.calls {
                t.Fatalf("expected the sign-out handler not to run, got %d calls", fixture.logout.calls)
            }

            if 1 != fixture.errorRecords() {
                t.Fatalf("expected one error record for the outage, got %d", fixture.errorRecords())
            }

            if "" != recorder.Header().Get("Set-Cookie") {
                t.Fatalf("expected no expiring cookie for a session that could not be ended, got %q", recorder.Header().Get("Set-Cookie"))
            }
        })
    }
}

func TestLoginDoor_WithoutAnAuthenticatorAHandlerRotationOutageIsASessionRefusal(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
    })
    fixture.login.rotate = true

    recorded := fixture.refusals()

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &rotationFailingSessionManager{Manager: manager}
    })

    if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with the firewall's Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    requireSessionUnavailableRefusal(t, recorded)

    if 1 != fixture.errorRecords() || 0 != *fixture.failures {
        t.Fatalf("expected one error record and no failed sign-in, got %d records, %d failures", fixture.errorRecords(), *fixture.failures)
    }
}

type sessionUnavailableTokenSource struct{}

func (instance *sessionUnavailableTokenSource) Name() string { return "session" }

func (instance *sessionUnavailableTokenSource) Stateless() bool { return false }

func (instance *sessionUnavailableTokenSource) Resolve(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    if _, sessionErr := http.RequestSession(request); nil != sessionErr {
        return NewUnavailableToken(sessionErr), nil
    }

    return NewAnonymousToken(), nil
}

func TestLoginDoor_WithoutAnAuthenticatorASessionUnavailableTokenIsASessionRefusal(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.TokenSource = &sessionUnavailableTokenSource{}
        config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
    })

    recorded := fixture.refusals()

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
    })

    if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") || 0 != fixture.login.calls {
        t.Fatalf("expected 503 with the firewall's Retry-After before the handler, got %d %q, %d calls", recorder.Code, recorder.Header().Get("Retry-After"), fixture.login.calls)
    }

    requireSessionUnavailableRefusal(t, recorded)
}

func TestLogoutDoor_EndsTheSessionItsHandlerRotated(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    fixture.logout.rotate = true

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    manager := session.SessionManagerMustFromResolver(t.Context(), serviceContainer)

    stored, mintErr := manager.NewSession(sessionRuntime())
    if nil != mintErr {
        t.Fatalf("unexpected error: %v", mintErr)
    }
    stored.Set("identity", "u1")
    if saveErr := manager.SaveSession(sessionRuntime(), stored); nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    request := httptest.NewRequest(nethttp.MethodPost, doorLogoutPath, strings.NewReader(""))
    request.Header.Set("Accept", "application/json")
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: stored.Id()})
    /* the browser states its own origin, so the forgery check passes the request in its default mode */
    request.Header.Set("Sec-Fetch-Site", "same-origin")

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    if 1 != fixture.logout.calls {
        t.Fatalf("expected the handler to run once, got %d", fixture.logout.calls)
    }

    for _, cookie := range recorder.Result().Cookies() {
        if session.DefaultSessionCookieName == cookie.Name && -1 != cookie.MaxAge {
            t.Fatalf("expected no live session cookie after the sign-out, got %v", cookie)
        }

        if session.DefaultSessionCookieName == cookie.Name && "" != cookie.Value {
            if rotated, loadErr := manager.Session(sessionRuntime(), cookie.Value); nil == loadErr && nil != rotated && true == rotated.Has("identity") {
                t.Fatalf("expected the rotated session ended, it still carries the identity")
            }
        }
    }
}

func TestDoors_AnUnmarkedSessionErrorAnswers500(t *testing.T) {
    for name, serve := range map[string]func(*doorFixture) *httptest.ResponseRecorder{
        "the sign-out door": func(fixture *doorFixture) *httptest.ResponseRecorder {
            return serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLogoutPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
                return &loadFailingSessionManager{Manager: manager, err: exception.NewError("could not generate unique session id", nil, nil)}
            })
        },
        "the sign-in rotation": func(fixture *doorFixture) *httptest.ResponseRecorder {
            return serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
                return &unmarkedRotationFailingSessionManager{Manager: manager}
            })
        },
    } {
        fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
            config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
            config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
        })

        recorder := serve(fixture)

        if nethttp.StatusInternalServerError != recorder.Code || "" != recorder.Header().Get("Retry-After") || 0 != fixture.login.calls || 0 != fixture.logout.calls {
            t.Fatalf("%s: expected 500 with no Retry-After before the handler, got %d %q", name, recorder.Code, recorder.Header().Get("Retry-After"))
        }
    }
}

type unmarkedRotationFailingSessionManager struct {
    sessioncontract.Manager
}

func (instance *unmarkedRotationFailingSessionManager) RegenerateSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (sessioncontract.Session, error) {
    return nil, exception.NewError("could not generate unique session id", nil, nil)
}

func TestNewSessionUnavailableRefusal_CarriesItsReasonAndTheCause(t *testing.T) {
    cause := exception.MarkInfrastructureFailure(errors.New("session store is down"))
    firewall := NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "main", Matcher: NewPathPrefixMatcher("/"), UnavailableRetryAfter: bound.Of(doorFirewallRetryAfter)})

    refusal := newSessionUnavailableRefusal(firewall, cause)

    if false == errors.Is(refusal, session.ErrSessionUnavailable) || false == errors.Is(refusal, cause) || true == errors.Is(refusal, ErrAuthenticationUnavailable) {
        t.Fatalf("expected session.ErrSessionUnavailable and the cause in the chain, got %v", refusal)
    }

    var httpException *exception.HttpException
    if false == exception.ChainAs(refusal, &httpException) || "session_unavailable" != httpException.Context()["reason"] || doorFirewallRetryAfter != httpException.RetryAfter() {
        t.Fatalf("expected reason session_unavailable and the firewall's delay, got %v", refusal)
    }

    if false == exception.IsAlreadyLogged(refusal) {
        t.Fatalf("expected the refusal marked logged")
    }
}

func TestLoginDoor_EmptyOnOutageRefusesTheSignInBeforeTheAuthenticator(t *testing.T) {
    for name, withAuthenticator := range map[string]bool{"with an authenticator": true, "without an authenticator": false} {
        authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

        fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
            if true == withAuthenticator {
                config.LoginAuthenticator = authenticator
            }
            config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
        })
        fixture.kernel.httpKernel = http.NewKernel(fixture.kernel.httpRouter, http.KernelConfig{SessionPolicy: httpcontract.SessionPolicy{EmptyOnOutage: true}})

        recorded := fixture.refusals()

        recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
            return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
        })

        if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") {
            t.Fatalf("%s: expected 503 with the firewall's Retry-After, got %d %q", name, recorder.Code, recorder.Header().Get("Retry-After"))
        }

        requireSessionUnavailableRefusal(t, recorded)

        if 0 != authenticator.calls || 0 != fixture.login.calls || 0 != *fixture.failures || 0 != *fixture.successes {
            t.Fatalf("%s: expected neither the authenticator, the handler nor a sign-in event, got %d authenticator calls, %d handler calls, %d failures, %d successes", name, authenticator.calls, fixture.login.calls, *fixture.failures, *fixture.successes)
        }

        outageWarnings := fixture.recordsAt(loggingcontract.LevelWarning, "session storage could not answer; readers of the session get an empty session that is not saved")
        if 0 != fixture.errorRecords() || 1 != outageWarnings {
            t.Fatalf("%s: expected the outage's one warning and no error record, got %d errors and %d warnings", name, fixture.errorRecords(), outageWarnings)
        }

        if "" != recorder.Header().Get("Set-Cookie") {
            t.Fatalf("%s: expected no session cookie on the refused sign-in, got %q", name, recorder.Header().Get("Set-Cookie"))
        }
    }
}

func TestLogoutDoor_EmptyOnOutageRefusesTheSignOutBeforeTheHandler(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
    })
    fixture.kernel.httpKernel = http.NewKernel(fixture.kernel.httpRouter, http.KernelConfig{SessionPolicy: httpcontract.SessionPolicy{EmptyOnOutage: true}})

    recorded := fixture.refusals()

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLogoutPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
    })

    if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with the firewall's Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    requireSessionUnavailableRefusal(t, recorded)

    if 0 != fixture.logout.calls || "" != recorder.Header().Get("Set-Cookie") {
        t.Fatalf("expected the sign-out handler not to run and no expiring cookie, got %d calls, cookie %q", fixture.logout.calls, recorder.Header().Get("Set-Cookie"))
    }

    outageWarnings := fixture.recordsAt(loggingcontract.LevelWarning, "session storage could not answer; readers of the session get an empty session that is not saved")
    if 0 != fixture.errorRecords() || 1 != outageWarnings {
        t.Fatalf("expected the outage's one warning and no error record, got %d errors and %d warnings", fixture.errorRecords(), outageWarnings)
    }
}

func TestLoginDoor_WithoutAnAuthenticatorASessionOutageIsRefusedBeforeTheHandler(t *testing.T) {
    for caseName, cookieValue := range map[string]string{"stored session": doorSessionCookieValue, "no session cookie": ""} {
        t.Run(caseName, func(t *testing.T) {
            fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                config.UnavailableRetryAfter = bound.Of(doorFirewallRetryAfter)
            })

            recorded := fixture.refusals()

            recorder := serveDoorWithCookie(t, fixture, nethttp.MethodPost, doorLoginPath, cookieValue, func(manager sessioncontract.Manager) sessioncontract.Manager {
                return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
            })

            if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") || 0 != fixture.login.calls {
                t.Fatalf("expected 503 with the firewall's Retry-After before the handler, got %d %q, %d calls", recorder.Code, recorder.Header().Get("Retry-After"), fixture.login.calls)
            }

            requireSessionUnavailableRefusal(t, recorded)

            if 1 != fixture.errorRecords() {
                t.Fatalf("expected one error record for the outage, got %d", fixture.errorRecords())
            }
        })
    }
}

func TestRequestSessionAtFirewallDoor_AnApplicationsUnavailableSessionOverAnUnmarkedCauseIsAnOutage(t *testing.T) {
    request := http.NewRequest(httptest.NewRequest(nethttp.MethodPost, doorLoginPath, nil), nil, http.RequestConfig{})
    cause := errors.New("the application's store is down")

    if publishErr := http.SetRequestSession(request, session.NewUnavailableSession(cause)); nil != publishErr {
        t.Fatalf("unexpected publish error: %v", publishErr)
    }

    sessionInstance, sessionErr := requestSessionAtFirewallDoor(request)
    if nil != sessionInstance || false == errors.Is(sessionErr, cause) || false == exception.AnswersUnavailable(sessionErr) {
        t.Fatalf("expected the cause answered as an outage, got %v %v", sessionInstance, sessionErr)
    }
}

type deleteFailingSessionManager struct {
    sessioncontract.Manager
    failures int
    err      error
    hang     bool
}

func (instance *deleteFailingSessionManager) DeleteSession(runtimeInstance containercontract.Runtime, sessionId string) error {
    ctx := runtimeInstance.Context()
    if 0 < instance.failures {
        instance.failures--

        if true == instance.hang {
            <-ctx.Done()

            return ctx.Err()
        }

        return instance.err
    }

    return instance.Manager.DeleteSession(runtimeInstance, sessionId)
}

type logoutEventRecord struct {
    successes      int
    failures       []error
    storedAtSignal []bool
}

func recordLogoutEvents(fixture *doorFixture, sessionManager sessioncontract.Manager, sessionId string) *logoutEventRecord {
    record := &logoutEventRecord{}

    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLogoutSuccess, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        record.successes++

        stored, _ := sessionManager.Session(sessionRuntime(), sessionId)
        record.storedAtSignal = append(record.storedAtSignal, false == exception.IsNil(stored))

        return nil
    }, eventcontract.ListenerConfig{})

    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLogoutFailure, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        if failureEvent, isFailureEvent := eventValue.Payload().(*LogoutFailureEvent); true == isFailureEvent {
            record.failures = append(record.failures, failureEvent.Err())
        }

        return nil
    }, eventcontract.ListenerConfig{})

    return record
}

type storedLogoutSession struct {
    container containercontract.Container
    manager   *deleteFailingSessionManager
    sessionId string
}

func newStoredLogoutSession(t *testing.T, fixture *doorFixture, failures int) *storedLogoutSession {
    t.Helper()

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    manager := &deleteFailingSessionManager{
        Manager:  session.SessionManagerMustFromResolver(t.Context(), serviceContainer),
        failures: failures,
        err:      exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil)),
    }
    serviceContainer.MustOverrideProtectedInstance(session.ServiceSessionManager, manager, container.OverrideOptions{})

    live := mustSession(manager.NewSession(sessionRuntime()))
    live.Set("identity", "u1")
    if saveErr := manager.SaveSession(sessionRuntime(), live); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return &storedLogoutSession{container: serviceContainer, manager: manager, sessionId: live.Id()}
}

func (instance *storedLogoutSession) serve(fixture *doorFixture) *httptest.ResponseRecorder {
    request := httptest.NewRequest(nethttp.MethodPost, doorLogoutPath, nil)
    request.Header.Set("Accept", "application/json")
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: instance.sessionId})
    /* the browser states its own origin, so the forgery check passes the request in its default mode */
    request.Header.Set("Sec-Fetch-Site", "same-origin")

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(instance.container).ServeHTTP(recorder, request)

    return recorder
}

func TestLogoutDoor_RaisesTheSuccessOnceTheDeleteLanded(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    stored := newStoredLogoutSession(t, fixture, 0)
    record := recordLogoutEvents(fixture, stored.manager, stored.sessionId)

    recorder := stored.serve(fixture)

    if nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected 204, got %d", recorder.Code)
    }

    if 1 != record.successes || 0 != len(record.failures) {
        t.Fatalf("expected one success and no failure, got %d and %v", record.successes, record.failures)
    }

    if true == record.storedAtSignal[0] {
        t.Fatalf("expected the entry deleted before the success was raised")
    }
}

func TestLogoutDoor_ADeleteTheStorageCouldNotAnswerRaisesTheFailure(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    stored := newStoredLogoutSession(t, fixture, 1)
    record := recordLogoutEvents(fixture, stored.manager, stored.sessionId)

    recorder := stored.serve(fixture)

    if nethttp.StatusServiceUnavailable != recorder.Code || "" == recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    if 0 != record.successes || 1 != len(record.failures) {
        t.Fatalf("expected no success and one failure, got %d and %v", record.successes, record.failures)
    }

    if false == exception.AnswersUnavailable(record.failures[0]) {
        t.Fatalf("expected the failure to carry the delete's outage, got %v", record.failures[0])
    }

    if cookie := doorSessionCookie(recorder); nil != cookie {
        t.Fatalf("expected the cookie kept, got %+v", cookie)
    }
}

type shortBoundSessionManager struct {
    *deleteFailingSessionManager
}

func (instance *shortBoundSessionManager) StorageTimeout() bound.Duration {
    return bound.Of(20 * time.Millisecond)
}

func TestLogoutDoor_ADeleteTheBoundCutRaisesTheFailure(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    stored := newStoredLogoutSession(t, fixture, 1)
    stored.manager.hang = true
    stored.container.MustOverrideProtectedInstance(session.ServiceSessionManager, &shortBoundSessionManager{deleteFailingSessionManager: stored.manager}, container.OverrideOptions{})
    record := recordLogoutEvents(fixture, stored.manager, stored.sessionId)

    recorder := stored.serve(fixture)

    if nethttp.StatusServiceUnavailable != recorder.Code {
        t.Fatalf("expected the cut delete answered 503, got %d", recorder.Code)
    }

    if 0 != record.successes || 1 != len(record.failures) || false == exception.AnswersUnavailable(record.failures[0]) {
        t.Fatalf("expected no success and one failure carrying the cut, got %d and %v", record.successes, record.failures)
    }
}

func TestLogoutDoor_A503ThenARetryRaisesOneSuccess(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    stored := newStoredLogoutSession(t, fixture, 1)
    record := recordLogoutEvents(fixture, stored.manager, stored.sessionId)

    if recorder := stored.serve(fixture); nethttp.StatusServiceUnavailable != recorder.Code {
        t.Fatalf("expected the first logout answered 503, got %d", recorder.Code)
    }

    if recorder := stored.serve(fixture); nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected the retry answered 204, got %d", recorder.Code)
    }

    if 1 != record.successes || 1 != len(record.failures) {
        t.Fatalf("expected one success over the 503 and its retry, got %d successes and %d failures", record.successes, len(record.failures))
    }

    if remaining := mustSession(stored.manager.Session(sessionRuntime(), stored.sessionId)); false == exception.IsNil(remaining) {
        t.Fatalf("expected the retry to remove the session, got %+v", remaining)
    }
}

func TestLogoutDoor_AFailedFailureListenerKeepsTheStoragesAnswer(t *testing.T) {
    fixture := newDoorFixture(t, nil)
    stored := newStoredLogoutSession(t, fixture, 1)
    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLogoutFailure, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("audit unavailable")
    }, eventcontract.ListenerConfig{})

    recorder := stored.serve(fixture)

    if nethttp.StatusServiceUnavailable != recorder.Code || "" == recorder.Header().Get("Retry-After") {
        t.Fatalf("expected the storage's 503 with Retry-After kept, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    if 1 != fixture.recordsAt(loggingcontract.LevelError, "security logout failure event dispatch failed") {
        t.Fatalf("expected the listener's failure logged once")
    }
}

func TestLoginDoor_HandsItsRuntimeToTheAuthenticator(t *testing.T) {
    authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = authenticator
    })

    if recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected 200, got %d", recorder.Code)
    }

    if 1 != len(authenticator.runtimes) || nil == authenticator.runtimes[0] {
        t.Fatalf("expected the authenticator handed the door's runtime, got %v", authenticator.runtimes)
    }
}

func TestLoginDoor_StatedCrossSiteWithoutACookie_StillRefused(t *testing.T) {
    fixture := newCsrfFixture(t, nil)

    for _, path := range []string{doorLoginPath, doorLogoutPath} {
        if recorder := fixture.serve(t, csrfProbe{path: path, headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}); nethttp.StatusForbidden != recorder.Code {
            t.Fatalf("expected the door at %s to refuse a stated other origin without a cookie, got %d", path, recorder.Code)
        }
    }
}

func TestLoginDoor_StatedCrossSiteOnAStatelessFirewall_StillRefused(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.TokenSource = &csrfStatelessTokenSource{}
    })

    for _, path := range []string{doorLoginPath, doorLogoutPath} {
        if recorder := fixture.serve(t, csrfProbe{path: path, headers: map[string]string{"Origin": "https://evil.example"}}); nethttp.StatusForbidden != recorder.Code {
            t.Fatalf("expected the door at %s of a stateless firewall to refuse a stated other origin, got %d", path, recorder.Code)
        }
    }

    sessionId, _ := fixture.storedSession(t, csrfSignedIn)
    if recorder := fixture.serve(t, csrfProbe{path: doorLogoutPath, sessionId: sessionId}); nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected a stateless firewall's door to ask no token of a request stating nothing, got %d", recorder.Code)
    }
}

func TestLoginDoor_TheForgeryCheckRunsBeforeTheLimiter(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginRateLimit = httpmiddleware.NewRateLimitGate(httpmiddleware.NewFixedWindowLimiter("test", 1, 60_000_000_000, httpmiddleware.LimiterConfig{}), httpmiddleware.RateLimitConfig{})
    })
    crossSite := csrfProbe{path: doorLoginPath, headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}

    for attempt := 1; attempt <= 3; attempt++ {
        if recorder := fixture.serve(t, crossSite); nethttp.StatusForbidden != recorder.Code {
            t.Fatalf("expected forged sign-in %d refused 403 without spending the budget, got %d", attempt, recorder.Code)
        }
    }

    if recorder := fixture.serve(t, csrfProbe{path: doorLoginPath}); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the genuine sign-in admitted by the limiter after the forged ones, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, csrfProbe{path: doorLoginPath}); nethttp.StatusTooManyRequests != recorder.Code {
        t.Fatalf("expected the limiter to meter the genuine sign-ins, got %d", recorder.Code)
    }
}

func TestLoginDoor_NothingStatedOverANonEmptySession_RequiresTheToken(t *testing.T) {
    fixture := newCsrfFixture(t, nil)

    for _, testCase := range []struct {
        path   string
        served int
    }{
        {doorLoginPath, nethttp.StatusOK},
        {doorLogoutPath, nethttp.StatusNoContent},
    } {
        sessionId, token := fixture.storedSession(t, csrfSignedIn)

        if recorder := fixture.serve(t, csrfProbe{path: testCase.path, sessionId: sessionId}); nethttp.StatusForbidden != recorder.Code {
            t.Fatalf("expected %s to ask the token, got %d", testCase.path, recorder.Code)
        }

        if recorder := fixture.serve(t, csrfProbe{path: testCase.path, sessionId: sessionId, body: http.DefaultCsrfFieldName + "=" + token, contentType: "application/x-www-form-urlencoded"}); testCase.served != recorder.Code {
            t.Fatalf("expected %s served with the token in the field, got %d", testCase.path, recorder.Code)
        }
    }
}

func TestLoginDoor_NothingStatedOverAStaleCookie_Served(t *testing.T) {
    fixture := newCsrfFixture(t, nil)

    if recorder := fixture.serve(t, csrfProbe{path: doorLoginPath, sessionId: "stale-cookie"}); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected a sign-in over a stale cookie served, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, csrfProbe{path: doorLogoutPath, sessionId: "stale-cookie"}); nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected a sign-out over a stale cookie served, got %d", recorder.Code)
    }
}

func TestLoginDoor_TrustedOrigin_Served(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.Csrf = CsrfConfig{TrustedOrigins: []string{"https://app.example.com"}}
    })
    trusted := map[string]string{"Origin": "https://app.example.com", "Sec-Fetch-Site": "same-site"}

    if recorder := fixture.serve(t, csrfProbe{path: doorLoginPath, headers: trusted}); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected a sign-in from a trusted origin served, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, csrfProbe{path: doorLogoutPath, headers: trusted}); nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected a sign-out from a trusted origin served, got %d", recorder.Code)
    }
}

func TestLoginDoor_SignIn_RotatesTheCsrfToken(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", nil, nil)}
    })
    sessionId, token := fixture.storedSession(t, nil)

    signIn := fixture.serve(t, csrfProbe{path: doorLoginPath, sessionId: sessionId, headers: map[string]string{http.DefaultCsrfHeaderName: token}})
    cookie := doorSessionCookie(signIn)
    if nethttp.StatusOK != signIn.Code || nil == cookie || sessionId == cookie.Value {
        t.Fatalf("expected the sign-in to rotate the session, got %d %+v", signIn.Code, cookie)
    }

    if stored := mustSession(fixture.manager.Session(sessionRuntime(), cookie.Value)); nil == stored || true == stored.Has(http.SessionKeyCsrf) {
        t.Fatalf("expected the signed-in session to hold no csrf secret, got %+v", stored)
    }

    if recorder := fixture.serve(t, csrfProbe{sessionId: cookie.Value, headers: map[string]string{http.DefaultCsrfHeaderName: token}}); nethttp.StatusForbidden != recorder.Code {
        t.Fatalf("expected the token rendered before the sign-in refused after it, got %d", recorder.Code)
    }
}

func TestCsrfTokenDoor_AnswersAVerifyingTokenNoStore(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.CsrfTokenPath = csrfTokenPath
        config.CsrfTokenName = "security.main.csrfToken"
    })
    sessionId, _ := fixture.storedSession(t, csrfSignedIn)

    recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath, sessionId: sessionId})
    if nethttp.StatusOK != recorder.Code || "no-store" != recorder.Header().Get("Cache-Control") || false == strings.HasPrefix(recorder.Header().Get("Content-Type"), "application/json") {
        t.Fatalf("expected a json answer not stored, got %d %v", recorder.Code, recorder.Header())
    }

    token := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(recorder.Body.String()), `{"token":"`), `"}`)
    if write := fixture.serve(t, csrfProbe{sessionId: sessionId, headers: map[string]string{http.DefaultCsrfHeaderName: token}}); nethttp.StatusOK != write.Code {
        t.Fatalf("expected the answered token to verify, got %d over %q", write.Code, recorder.Body.String())
    }

    doors := fixture.registry.Firewalls()[0].Doors()
    if 3 != len(doors) || csrfTokenPath != doors[2].Path || nethttp.MethodGet != doors[2].Methods[0] || "security.main.csrfToken" != doors[2].Name {
        t.Fatalf("expected the token door published among the doors, got %+v", doors)
    }
}

func TestCsrfTokenDoor_PostOnTheTokenPath_NotServedByTheDoor(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.CsrfTokenPath = csrfTokenPath
    })

    if recorder := fixture.serve(t, csrfProbe{path: csrfTokenPath}); nethttp.StatusNotFound != recorder.Code {
        t.Fatalf("expected a POST on the token path left to the router, got %d", recorder.Code)
    }
}

func TestCsrfTokenDoor_SessionUnavailable_503(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.CsrfTokenPath = csrfTokenPath
    })
    fixture.container.MustOverrideProtectedInstance(session.ServiceSessionManager, &loadFailingSessionManager{Manager: fixture.manager, err: exception.MarkInfrastructureFailure(errors.New("session store is down"))}, container.OverrideOptions{})

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusServiceUnavailable != recorder.Code || "" == recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with Retry-After, got %d", recorder.Code)
    }
}

func meteredCsrfTokenFixture(t *testing.T, limit int) *csrfFixture {
    t.Helper()

    return meteredCsrfTokenFixtureKeyedBy(t, limit, nil)
}

func meteredCsrfTokenFixtureKeyedBy(t *testing.T, limit int, clientIpResolver httpmiddleware.ClientIpResolver) *csrfFixture {
    t.Helper()

    return newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.CsrfTokenPath = csrfTokenPath
        config.LoginRateLimit = httpmiddleware.NewRateLimitGate(httpmiddleware.NewFixedWindowLimiter("test", limit, 60_000_000_000, httpmiddleware.LimiterConfig{}), httpmiddleware.RateLimitConfig{ClientIpResolver: clientIpResolver})
    })
}

func TestCsrfTokenDoor_MeteredByTheLoginLimiter_TheRefusedRequestMintsNoSession(t *testing.T) {
    fixture := meteredCsrfTokenFixture(t, 2)

    for attempt := 1; attempt <= 2; attempt++ {
        if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusOK != recorder.Code || nil == doorSessionCookie(recorder) {
            t.Fatalf("expected attempt %d served with a session, got %d", attempt, recorder.Code)
        }
    }

    recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath})
    if nethttp.StatusTooManyRequests != recorder.Code || "" == recorder.Header().Get("Retry-After") {
        t.Fatalf("expected the third cookie-less token request refused 429 with Retry-After, got %d", recorder.Code)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie {
        t.Fatalf("expected the refused token request to mint no session, got %+v", cookie)
    }
}

func TestCsrfTokenDoor_SpendsTheLoginDoorsBudget(t *testing.T) {
    fixture := meteredCsrfTokenFixture(t, 1)

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the token request served, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, csrfProbe{path: doorLoginPath}); nethttp.StatusTooManyRequests != recorder.Code {
        t.Fatalf("expected the sign-in refused 429 after the token request spent the budget, got %d", recorder.Code)
    }
}

func TestCsrfTokenDoor_OverBudget_RefusedBeforeTheSessionIsRead(t *testing.T) {
    fixture := meteredCsrfTokenFixture(t, 1)
    fixture.container.MustOverrideProtectedInstance(session.ServiceSessionManager, &loadFailingSessionManager{Manager: fixture.manager, err: exception.MarkInfrastructureFailure(errors.New("session store is down"))}, container.OverrideOptions{})

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusServiceUnavailable != recorder.Code {
        t.Fatalf("expected the request within budget to reach the store and answer 503, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusTooManyRequests != recorder.Code {
        t.Fatalf("expected the request over budget refused 429 without reading the session, got %d", recorder.Code)
    }
}

func TestCsrfTokenDoor_CrossSite_RefusedWithoutSpendingTheBudget(t *testing.T) {
    fixture := meteredCsrfTokenFixture(t, 1)

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath, headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}); nethttp.StatusForbidden != recorder.Code || nil != doorSessionCookie(recorder) {
        t.Fatalf("expected a cross-site token request refused 403 minting no session, got %d", recorder.Code)
    }

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the budget untouched by the cross-site request, got %d", recorder.Code)
    }
}

func TestCsrfTokenDoor_HeadOverBudget_Refused(t *testing.T) {
    fixture := meteredCsrfTokenFixture(t, 1)

    fixture.serve(t, csrfProbe{method: nethttp.MethodHead, path: csrfTokenPath})

    if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodHead, path: csrfTokenPath}); nethttp.StatusTooManyRequests != recorder.Code {
        t.Fatalf("expected a HEAD over budget refused 429, got %d", recorder.Code)
    }
}

func TestCsrfTokenDoor_WithoutALimiter_StaysOpen(t *testing.T) {
    fixture := newCsrfFixture(t, func(config *CompiledFirewallConfig) {
        config.CsrfTokenPath = csrfTokenPath
    })

    for attempt := 1; attempt <= 3; attempt++ {
        if recorder := fixture.serve(t, csrfProbe{method: nethttp.MethodGet, path: csrfTokenPath}); nethttp.StatusOK != recorder.Code {
            t.Fatalf("expected attempt %d served without a limiter, got %d", attempt, recorder.Code)
        }
    }
}

func lockedDoorFixture(t *testing.T) (*doorFixture, *[]error) {
    t.Helper()

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewTwoFactorLockedToken(NewAuthenticatedToken("u1", nil, nil), 7*time.Second)}
    })

    failureErrors := []error{}
    fixture.kernel.eventDispatcher.AddListener(securitycontract.EventSecurityLoginFailure, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        if failureEvent, isFailureEvent := eventValue.Payload().(*LoginFailureEvent); true == isFailureEvent {
            failureErrors = append(failureErrors, failureEvent.Err())
        }

        return nil
    }, eventcontract.ListenerConfig{})

    return fixture, &failureErrors
}

func TestLoginDoor_LockedSecondFactor_429WithRetryAfter(t *testing.T) {
    fixture, _ := lockedDoorFixture(t)

    var refusal error
    fixture.kernel.eventDispatcher.AddListener(
        "kernel.exception",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            if exceptionEvent, ok := eventValue.Payload().(*http.KernelExceptionEvent); true == ok {
                refusal = exceptionEvent.Err()
            }

            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusTooManyRequests != recorder.Code || "7" != recorder.Header().Get("Retry-After") || 0 != fixture.login.calls {
        t.Fatalf("expected 429 with Retry-After 7 and no handler call, got %d %q and %d", recorder.Code, recorder.Header().Get("Retry-After"), fixture.login.calls)
    }

    context := exception.LogContext(refusal, exception.LogContextOptions{})
    if false == errors.Is(refusal, ErrSecondFactorLocked) || ReasonSecondFactorLocked != context["reason"] || "main" != context["firewallName"] {
        t.Fatalf("expected the locked refusal naming its reason and firewall, got %v: %v", context, refusal)
    }
}

func TestLoginDoor_LockedSecondFactor_DispatchesLoginFailure(t *testing.T) {
    fixture, failureErrors := lockedDoorFixture(t)

    fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if 1 != *fixture.failures || 1 != len(*failureErrors) || false == errors.Is((*failureErrors)[0], ErrSecondFactorLocked) {
        t.Fatalf("expected one failure event carrying the lockout, got %d %v", *fixture.failures, *failureErrors)
    }
}

func TestLoginDoor_RejectedSecondFactor_Still401(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewTwoFactorRejectedToken(NewAuthenticatedToken("u1", nil, nil))}
    })

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)
    if nethttp.StatusUnauthorized != recorder.Code || "" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected a plain 401 for a rejected, unlocked factor, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }
}

type statelessDoorLoginHandler struct {
    calls int
    token securitycontract.Token
}

func (instance *statelessDoorLoginHandler) Login(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    instance.calls++

    token := input.Token
    if nil != instance.token {
        token = instance.token
    }

    return &securitycontract.LoginResult{Token: token}, nil
}

func TestLoginDoor_AStatelessFirewallSignsInWithoutTouchingTheSession(t *testing.T) {
    handler := &statelessDoorLoginHandler{}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.TokenSource = &csrfStatelessTokenSource{}
        config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
        config.LoginHandler = handler
    })

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLoginPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
    })

    if nethttp.StatusOK != recorder.Code || 1 != handler.calls || 1 != *fixture.successes {
        t.Fatalf("expected a stateless sign-in served without the session storage, got %d, %d calls, %d successes", recorder.Code, handler.calls, *fixture.successes)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie {
        t.Fatalf("expected no session cookie on a stateless sign-in, got %+v", cookie)
    }
}

func TestLogoutDoor_AStatelessFirewallSignsOutWithoutTouchingTheSession(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.TokenSource = &csrfStatelessTokenSource{}
    })

    recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, doorLogoutPath, func(manager sessioncontract.Manager) sessioncontract.Manager {
        return &loadFailingSessionManager{Manager: manager, err: exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil))}
    })

    if nethttp.StatusNoContent != recorder.Code || 1 != fixture.logout.calls {
        t.Fatalf("expected a stateless sign-out served without the session storage, got %d, %d calls", recorder.Code, fixture.logout.calls)
    }

    if cookie := doorSessionCookie(recorder); nil != cookie {
        t.Fatalf("expected no session cookie on a stateless sign-out, got %+v", cookie)
    }
}

func TestLoginDoor_AHandlerAnsweringAnUnauthenticatedTokenIsRefused(t *testing.T) {
    handler := &statelessDoorLoginHandler{token: NewAnonymousToken()}

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginHandler = handler
    })

    recorder := fixture.serve(t, nethttp.MethodPost, doorLoginPath, nil)

    if nethttp.StatusOK == recorder.Code || 1 != handler.calls || 0 != *fixture.successes {
        t.Fatalf("expected an unauthenticated token from the handler refused with no success raised, got %d, %d calls, %d successes", recorder.Code, handler.calls, *fixture.successes)
    }
}

type concurrentRotationSessionManager struct {
    sessioncontract.Manager
    seeded       bool
    firstDeletes bool
}

func (instance *concurrentRotationSessionManager) Session(runtimeInstance containercontract.Runtime, sessionId string) (sessioncontract.Session, error) {
    sessionInstance, sessionErr := instance.Manager.Session(runtimeInstance, sessionId)
    if nil != sessionErr || true == instance.seeded {
        return sessionInstance, sessionErr
    }

    instance.seeded = true
    if nil == sessionInstance {
        sessionInstance, sessionErr = instance.Manager.NewSession(runtimeInstance)
        if nil != sessionErr {
            return nil, sessionErr
        }
    }

    sessionInstance.Set("visited", true)
    if saveErr := instance.Manager.SaveSession(runtimeInstance, sessionInstance); nil != saveErr {
        return nil, saveErr
    }

    return instance.Manager.Session(runtimeInstance, sessionInstance.Id())
}

func (instance *concurrentRotationSessionManager) RegenerateSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (sessioncontract.Session, error) {
    if true == instance.firstDeletes {
        if deleteErr := instance.Manager.DeleteSession(runtimeInstance, sessionInstance.Id()); nil != deleteErr {
            return nil, deleteErr
        }

        return instance.Manager.RegenerateSession(runtimeInstance, sessionInstance)
    }

    firstRequestCopy, loadErr := instance.Manager.Session(runtimeInstance, sessionInstance.Id())
    if nil != loadErr {
        return nil, loadErr
    }

    if _, firstErr := instance.Manager.RegenerateSession(runtimeInstance, firstRequestCopy); nil != firstErr {
        return nil, firstErr
    }

    return instance.Manager.RegenerateSession(runtimeInstance, sessionInstance)
}

func TestDoors_AConcurrentSessionChangeAnswers409UnderItsReasonAndWritesNothing(t *testing.T) {
    for _, variant := range []struct {
        name         string
        path         string
        authenticate bool
        rotate       bool
        firstDeletes bool
        sentinel     error
        reason       string
        logMessage   string
    }{
        {"a double submit at the door", doorLoginPath, true, false, false, ErrConcurrentSignIn, ReasonConcurrentSignIn, "security firewall door refused a request: a concurrent sign-in rotated the session it started from"},
        {"a double submit through the handler", doorLoginPath, false, true, false, ErrConcurrentSignIn, ReasonConcurrentSignIn, "security firewall door refused a request: a concurrent sign-in rotated the session it started from"},
        {"a sign-in during a sign-out at the door", doorLoginPath, true, false, true, ErrSessionEndedConcurrently, ReasonSessionEndedConcurrently, "security firewall door refused a request: a concurrent sign-out ended the session it started from"},
        {"a sign-in during a sign-out through the handler", doorLoginPath, false, true, true, ErrSessionEndedConcurrently, ReasonSessionEndedConcurrently, "security firewall door refused a request: a concurrent sign-out ended the session it started from"},
        {"a sign-out during a sign-in", doorLogoutPath, false, true, false, ErrConcurrentSignIn, ReasonConcurrentSignIn, "security firewall door refused a request: a concurrent sign-in rotated the session it started from"},
        {"a double sign-out", doorLogoutPath, false, true, true, ErrSessionEndedConcurrently, ReasonSessionEndedConcurrently, "security firewall door refused a request: a concurrent sign-out ended the session it started from"},
    } {
        authenticator := &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}

        fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
            config.Csrf = CsrfConfig{Mode: CsrfModeDisabled}
            if true == variant.authenticate {
                config.LoginAuthenticator = authenticator
            }
        })
        fixture.login.rotate = variant.rotate
        fixture.logout.rotate = variant.rotate

        recorded := fixture.refusals()

        recorder := serveDoorOverSessionManager(t, fixture, nethttp.MethodPost, variant.path, func(manager sessioncontract.Manager) sessioncontract.Manager {
            return &concurrentRotationSessionManager{Manager: manager, firstDeletes: variant.firstDeletes}
        })

        if nethttp.StatusConflict != recorder.Code {
            t.Fatalf("%s: expected 409, got %d %s", variant.name, recorder.Code, recorder.Body.String())
        }

        var httpException *exception.HttpException
        if 1 != len(*recorded) || false == errors.Is((*recorded)[0], variant.sentinel) || false == exception.ChainAs((*recorded)[0], &httpException) || variant.reason != httpException.Context()["reason"] || "main" != httpException.Context()["firewallName"] {
            t.Fatalf("%s: expected one refusal carrying %v under reason %s naming the firewall, got %v", variant.name, variant.sentinel, variant.reason, *recorded)
        }

        if true == variant.authenticate && (1 != authenticator.calls || 0 != fixture.login.calls) {
            t.Fatalf("%s: expected the credentials checked once and the handler never reached, got %d checks, %d calls", variant.name, authenticator.calls, fixture.login.calls)
        }

        if 0 != *fixture.failures || 0 != *fixture.successes || 0 != fixture.errorRecords() || 1 != fixture.recordsAt(loggingcontract.LevelWarning, "") || 1 != fixture.recordsAt(loggingcontract.LevelWarning, variant.logMessage) {
            t.Fatalf("%s: expected no sign-in event, no error and the one warning, got %d failures, %d successes, %d errors, %d warnings", variant.name, *fixture.failures, *fixture.successes, fixture.errorRecords(), fixture.recordsAt(loggingcontract.LevelWarning, ""))
        }

        if "" != recorder.Header().Get("Set-Cookie") {
            t.Fatalf("%s: expected no session cookie, got %q", variant.name, recorder.Header().Get("Set-Cookie"))
        }
    }
}

func (instance *shortBoundSessionManager) TouchSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (bool, error) {
    return false, nil
}

func (instance *shortBoundSessionManager) SetSessionTtl(sessionInstance sessioncontract.Session, ttl bound.Duration) error {
    return nil
}

func (instance *shortBoundSessionManager) SlidingExpiry() bool {
    return false
}

func (instance *shortBoundSessionManager) AdmitSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session, account string) error {
    return nil
}

type admissionRecordingSessionManager struct {
    sessioncontract.Manager
    account   string
    sessionId string
    err       error
}

func (instance *admissionRecordingSessionManager) AdmitSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session, account string) error {
    instance.account = account
    instance.sessionId = sessionInstance.Id()

    if nil != instance.err {
        return instance.err
    }

    return instance.Manager.AdmitSession(runtimeInstance, sessionInstance, account)
}

func serveLoginOverAdmissionRecorder(t *testing.T, admitErr error) (*admissionRecordingSessionManager, *httptest.ResponseRecorder, *doorFixture) {
    t.Helper()

    return serveLoginDoorOverAdmissionRecorder(t, admitErr, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
    })
}

func serveLoginDoorOverAdmissionRecorder(t *testing.T, admitErr error, mutate func(*CompiledFirewallConfig)) (*admissionRecordingSessionManager, *httptest.ResponseRecorder, *doorFixture) {
    t.Helper()

    fixture := newDoorFixture(t, mutate)

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    manager := &admissionRecordingSessionManager{Manager: session.SessionManagerMustFromResolver(t.Context(), serviceContainer), err: admitErr}
    serviceContainer.MustOverrideProtectedInstance(session.ServiceSessionManager, manager, container.OverrideOptions{})

    request := httptest.NewRequest(nethttp.MethodPost, doorLoginPath, nil)
    request.Header.Set("Accept", "application/json")

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    return manager, recorder, fixture
}

func TestSignIn_AdmitsTheRotatedSessionUnderTheTokensUserIdentifier(t *testing.T) {
    manager, recorder, fixture := serveLoginOverAdmissionRecorder(t, nil)

    if nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
    }

    cookie := doorSessionCookie(recorder)
    if SessionAccount("main", "u1") != manager.account || nil == cookie || cookie.Value != manager.sessionId || fixture.login.sessionWrittenTo != manager.sessionId {
        t.Fatalf("expected the rotated session admitted under u1, got %q on %q (cookie %+v)", manager.account, manager.sessionId, cookie)
    }
}

func TestSignIn_ARefusedAdmissionIsAnsweredAsASessionOutage(t *testing.T) {
    _, recorder, _ := serveLoginOverAdmissionRecorder(t, exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil)))

    if nethttp.StatusServiceUnavailable != recorder.Code || "" == recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with Retry-After, got %d: %s", recorder.Code, recorder.Body.String())
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && "" != cookie.Value && 0 <= cookie.MaxAge {
        t.Fatalf("expected no signed-in cookie, got %+v", cookie)
    }
}

func TestSignIn_APendingSecondFactorAdmitsNothing(t *testing.T) {
    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewTwoFactorPendingToken(NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil))}
    })

    serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
    manager := &admissionRecordingSessionManager{Manager: session.SessionManagerMustFromResolver(t.Context(), serviceContainer)}
    serviceContainer.MustOverrideProtectedInstance(session.ServiceSessionManager, manager, container.OverrideOptions{})

    request := httptest.NewRequest(nethttp.MethodPost, doorLoginPath, nil)
    request.Header.Set("Accept", "application/json")

    recorder := httptest.NewRecorder()
    fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    if nethttp.StatusUnauthorized != recorder.Code || "" != manager.account {
        t.Fatalf("expected 401 and no admission, got %d and %q", recorder.Code, manager.account)
    }
}

func TestSignIn_ARefusedAdmissionRunsNoLoginSuccessListenerAndNamesTheAdmission(t *testing.T) {
    _, recorder, fixture := serveLoginOverAdmissionRecorder(t, exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil)))

    if nethttp.StatusServiceUnavailable != recorder.Code || 0 != *fixture.successes {
        t.Fatalf("expected 503 and no login success listener run, got %d and %d", recorder.Code, *fixture.successes)
    }

    named := false
    for _, record := range fixture.logger.records {
        if "security firewall door could not admit the session: its storage is unavailable" == record.message {
            named = true
        }
    }

    if false == named {
        t.Fatalf("expected the refusal recorded as an admission, got %+v", fixture.logger.records)
    }
}

func TestSignIn_AnAdmittedSignInRunsTheLoginSuccessListenerOnce(t *testing.T) {
    _, recorder, fixture := serveLoginOverAdmissionRecorder(t, nil)

    if nethttp.StatusOK != recorder.Code || 1 != *fixture.successes {
        t.Fatalf("expected 200 and one login success, got %d and %d", recorder.Code, *fixture.successes)
    }
}

func TestSignIn_ARefusedAdmissionClearsTheIdentityAHandlerWroteWithoutRotating(t *testing.T) {
    manager, recorder, _ := serveLoginDoorOverAdmissionRecorder(t, exception.MarkInfrastructureFailure(exception.NewError("session store is down", nil, nil)), nil)

    if nethttp.StatusServiceUnavailable != recorder.Code || "" == manager.sessionId {
        t.Fatalf("expected 503 after an admission was asked, got %d: %s", recorder.Code, recorder.Body.String())
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && "" != cookie.Value && 0 <= cookie.MaxAge {
        t.Fatalf("expected the session carrying the identity not kept, got %+v", cookie)
    }
}

func TestSignIn_AnAdmissionOfASessionEndedConcurrentlyIsAnsweredAsAConflict(t *testing.T) {
    _, recorder, _ := serveLoginOverAdmissionRecorder(t, exception.NewError("session was deleted and cannot be saved again", nil, session.ErrSessionDeleted))

    if nethttp.StatusConflict != recorder.Code {
        t.Fatalf("expected 409, got %d: %s", recorder.Code, recorder.Body.String())
    }
}

func TestSignIn_AnUnmarkedAdmissionRefusalIsAnsweredAs500(t *testing.T) {
    _, recorder, fixture := serveLoginOverAdmissionRecorder(t, exception.NewError("the storage refuses the value", nil, nil))

    if nethttp.StatusInternalServerError != recorder.Code || "" != recorder.Header().Get("Retry-After") || 0 != *fixture.successes {
        t.Fatalf("expected 500 without Retry-After and no login success, got %d %q: %s", recorder.Code, recorder.Header().Get("Retry-After"), recorder.Body.String())
    }

    if cookie := doorSessionCookie(recorder); nil != cookie && "" != cookie.Value && 0 <= cookie.MaxAge {
        t.Fatalf("expected no signed-in cookie, got %+v", cookie)
    }
}

func TestSessionAccount_TwoFirewallsNeverShareAnAccount(t *testing.T) {
    if SessionAccount("admin", "7") == SessionAccount("shop", "7") || "shop\x007" != SessionAccount("shop", "7") {
        t.Fatal("expected the firewall name to separate the accounts")
    }
}

func TestLoginDoor_ASignInStartsTheAbsoluteLifetimeAndASecondOneRestartsIt(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
    storage := session.NewInMemoryStorage(session.InMemoryStorageConfig{Clock: frozenClock})
    manager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, AbsoluteLifetime: bound.Of(8 * time.Hour)})

    fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
        config.LoginAuthenticator = &doorAuthenticator{token: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}
        config.LoginCsrfDisabled = true
    })

    signIn := func(cookie string) time.Time {
        t.Helper()

        serviceContainer := servedSecurityContainer(t, fixture.kernel, fixture.logger)
        serviceContainer.MustOverrideProtectedInstance(session.ServiceSessionManager, manager, container.OverrideOptions{})

        request := httptest.NewRequest(nethttp.MethodPost, doorLoginPath, strings.NewReader(""))
        request.Header.Set("Accept", "application/json")
        if "" != cookie {
            request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: cookie})
        }

        recorder := httptest.NewRecorder()
        fixture.kernel.httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

        if nethttp.StatusOK != recorder.Code {
            t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
        }

        signedIn, loadErr := manager.Session(newTestRuntime(), fixture.login.sessionWrittenTo)
        if nil != loadErr || nil == signedIn {
            t.Fatalf("expected the signed-in session stored, got %v, %v", signedIn, loadErr)
        }

        signedInAt, hasSignedInAt := signedIn.(*session.Session).SignedInAt()
        if false == hasSignedInAt {
            t.Fatal("expected the sign-in instant stored")
        }

        return signedInAt
    }

    if first := signIn(""); false == first.Equal(frozenClock.Now()) {
        t.Fatalf("expected the first sign-in to start the lifetime, got %v", first)
    }

    firstId := fixture.login.sessionWrittenTo
    frozenClock.Advance(time.Hour)

    if second := signIn(firstId); false == second.Equal(frozenClock.Now()) || firstId == fixture.login.sessionWrittenTo {
        t.Fatalf("expected the second sign-in to restart the lifetime on a rotated id, got %v", second)
    }
}

func TestLoginDoor_TheLimiterKeysTheClientTheKernelsTrustedProxyAttests(t *testing.T) {
    trusting := httpcontract.ForwardedHeadersPolicy{TrustForwardedHeaders: true, TrustedProxies: []string{"10.0.0.0/8"}}

    for _, testCase := range []struct {
        name             string
        policy           httpcontract.ForwardedHeadersPolicy
        clientIpResolver httpmiddleware.ClientIpResolver
        secondRefused    bool
    }{
        {"the login door's resolver behind the trusted proxy: each client spends its own budget", trusting, httpmiddleware.KernelAttestedClientIp, false},
        {"the login door's resolver without the policy: every client spends the proxy's budget", httpcontract.ForwardedHeadersPolicy{}, httpmiddleware.KernelAttestedClientIp, true},
        {"an application limiter behind the trusted proxy keys on the peer", trusting, nil, true},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            fixture := meteredCsrfTokenFixtureKeyedBy(t, 1, testCase.clientIpResolver)
            fixture.kernel.httpKernel = http.NewKernel(fixture.kernel.httpRouter, http.KernelConfig{ForwardedHeadersPolicy: testCase.policy})

            serveFrom := func(client string) int {
                request := httptest.NewRequest(nethttp.MethodGet, csrfTokenPath, nil)
                request.RemoteAddr = "10.0.0.1:4000"
                request.Header.Set("Accept", "application/json")
                request.Header.Set("X-Forwarded-For", client)

                recorder := httptest.NewRecorder()
                fixture.kernel.httpKernel.ServeHttp(fixture.container).ServeHTTP(recorder, request)

                return recorder.Code
            }

            if code := serveFrom("203.0.113.7"); nethttp.StatusOK != code {
                t.Fatalf("expected the first client served, got %d", code)
            }

            if refused := nethttp.StatusTooManyRequests == serveFrom("203.0.113.8"); testCase.secondRefused != refused {
                t.Fatalf("expected the second client refused %v, got refused %v", testCase.secondRefused, refused)
            }
        })
    }
}

func TestAnswerFirewallDoor_BothAnswersVaryOnAccept(t *testing.T) {
    for name, accept := range map[string]string{"html": "text/html", "api": "application/json"} {
        httpRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/login", nil)
        httpRequest.Header.Set("Accept", accept)
        request := http.NewRequest(httpRequest, nil, http.RequestConfig{})
        requestEvent := http.NewKernelRequestEvent(testRuntime(), request)

        answerFirewallDoor(requestEvent, nil, "/", func() (httpcontract.Response, error) {
            return http.EmptyResponse(nethttp.StatusNoContent), nil
        })

        if nil == requestEvent.Response() || "Accept" != requestEvent.Response().Headers().Get("Vary") {
            t.Fatalf("%s: expected the door's answer to carry Vary: Accept, got %v", name, requestEvent.Response())
        }
    }
}

type endingTokenSource struct {
    securitycontract.TokenSource
    end func()
}

func (instance *endingTokenSource) Resolve(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    instance.end()

    return instance.TokenSource.Resolve(runtimeInstance, request)
}

type endingAuthenticator struct {
    *doorAuthenticator
    end func()
}

func (instance *endingAuthenticator) Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    instance.end()

    return instance.doorAuthenticator.Authenticate(runtimeInstance, request)
}

func TestSecurityListeners_AFailureTheClientsHangupCutIsRecordedAtWarning(t *testing.T) {
    /* built anew for each row: a door marks the error it filed, and a marked one is not filed again */
    cut := func() error { return exception.NewError("the store read was cut", nil, context.Canceled) }
    markedCut := func() error { return exception.MarkInfrastructureFailure(cut()) }

    clientLeaves := func() (context.Context, func()) {
        requestContext, hangup := context.WithCancel(context.Background())

        /* the wait gives the record a time to carry */
        return requestContext, func() {
            time.Sleep(5 * time.Millisecond)
            hangup()
        }
    }
    clientStays := func() (context.Context, func()) {
        return context.Background(), func() {}
    }
    applicationCancels := func() (context.Context, func()) {
        requestContext, cancel := context.WithCancelCause(context.Background())

        return requestContext, func() { cancel(errors.New("draining")) }
    }

    for name, turn := range map[string]struct {
        method  string
        target  string
        mutate  func(*CompiledFirewallConfig, func())
        hangup  string
        failure string
    }{
        "a source's error": {
            method: nethttp.MethodGet, target: "/admin",
            mutate: func(config *CompiledFirewallConfig, end func()) {
                config.TokenSource = &endingTokenSource{TokenSource: &resolutionListenerTestTokenSource{resolveErr: cut()}, end: end}
            },
            hangup:  "security token source resolution failed",
            failure: "security token source resolution failed",
        },
        "an unverifiable credential": {
            method: nethttp.MethodGet, target: "/admin",
            mutate: func(config *CompiledFirewallConfig, end func()) {
                config.TokenSource = &endingTokenSource{TokenSource: &resolutionListenerTestTokenSource{resolveErr: markedCut()}, end: end}
            },
            hangup:  "security token source could not verify the credential: the client hung up",
            failure: "security token source could not verify the credential: its platform is unavailable",
        },
        "a login door's authenticator": {
            method: nethttp.MethodPost, target: doorLoginPath,
            mutate: func(config *CompiledFirewallConfig, end func()) {
                config.LoginAuthenticator = &endingAuthenticator{doorAuthenticator: &doorAuthenticator{err: markedCut()}, end: end}
            },
            hangup:  "security login door authenticator could not verify the credential: the client hung up",
            failure: "security login door authenticator could not verify the credential: its platform is unavailable",
        },
        "a login door's authenticator, unmarked": {
            method: nethttp.MethodPost, target: doorLoginPath,
            mutate: func(config *CompiledFirewallConfig, end func()) {
                config.LoginAuthenticator = &endingAuthenticator{doorAuthenticator: &doorAuthenticator{err: cut()}, end: end}
            },
            hangup:  "request cancelled by client",
            failure: "unhandled exception",
        },
        "an access decision, unmarked": {
            method: nethttp.MethodGet, target: "/admin",
            mutate: func(config *CompiledFirewallConfig, end func()) {
                config.TokenSource = &endingTokenSource{TokenSource: &resolutionListenerTestTokenSource{resolveToken: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}, end: end}
                config.AccessControl = newRefusalSiteAccessControl()
                config.AccessDecisionManager = &accessControlListenerTestAccessDecisionManager{decideAllErr: cut()}
            },
            hangup:  "request cancelled by client",
            failure: "unhandled exception",
        },
        "an access decision": {
            method: nethttp.MethodGet, target: "/admin",
            mutate: func(config *CompiledFirewallConfig, end func()) {
                config.TokenSource = &endingTokenSource{TokenSource: &resolutionListenerTestTokenSource{resolveToken: NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)}, end: end}
                config.AccessControl = newRefusalSiteAccessControl()
                config.AccessDecisionManager = &accessControlListenerTestAccessDecisionManager{decideAllErr: markedCut()}
            },
            hangup:  "security access decision could not be made: the client hung up",
            failure: "security access decision could not be made: its store is unavailable",
        },
    } {
        for ending, situation := range map[string]struct {
            open   func() (context.Context, func())
            hangup bool
        }{
            "the client leaves":       {open: clientLeaves, hangup: true},
            "the client stays":        {open: clientStays},
            "the application cancels": {open: applicationCancels},
        } {
            t.Run(name+", "+ending, func(t *testing.T) {
                requestContext, end := situation.open()
                defer end()

                compiled := CompiledFirewallConfig{}
                fixture := newDoorFixture(t, func(config *CompiledFirewallConfig) {
                    turn.mutate(config, end)
                    compiled = *config
                })
                RegisterKernelAccessControlListener(fixture.kernel, NewCompiledConfiguration([]*CompiledFirewall{NewCompiledFirewall(compiled)}, nil))

                serveDoorUnderRequestContext(t, requestContext, fixture, turn.method, turn.target, "", nil)

                level, message, errorRecords := loggingcontract.LevelError, turn.failure, 1
                if true == situation.hangup {
                    level, message, errorRecords = loggingcontract.LevelWarning, turn.hangup, 0
                }

                for _, record := range fixture.logger.recordsAtLevel(loggingcontract.LevelWarning) {
                    if durationMs, _ := record.context["durationMs"].(int64); message == record.message && 5 > durationMs {
                        t.Fatalf("expected the hangup's record to carry the time the request took, got %v", record.context)
                    }
                }

                if 1 != fixture.recordsAt(level, message) || errorRecords != fixture.errorRecords() {
                    t.Fatalf("expected one %v record %q and %d errors, got %v", level, message, errorRecords, fixture.logger.records)
                }
            })
        }
    }
}
