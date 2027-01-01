package security

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpPkg "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    httpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type compiledFirewallTestRule struct{}

func (instance *compiledFirewallTestRule) Applies(request httpcontract.Request) bool { return true }
func (instance *compiledFirewallTestRule) Check(runtimeInstance containercontract.Runtime, request httpcontract.Request) error {
    return nil
}

var _ securitycontract.Rule = (*compiledFirewallTestRule)(nil)

func TestCompiledFirewall_Rules_ReturnsCopy(t *testing.T) {
    ruleA := &compiledFirewallTestRule{}
    ruleB := &compiledFirewallTestRule{}

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "matcher",
        Rules:              []securitycontract.Rule{ruleA, ruleB},
        LoginPath:          "/admin/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &doorLogoutHandler{},
    })

    rulesCopy := firewall.Rules()
    if 2 != len(rulesCopy) {
        t.Fatalf("expected two rules")
    }

    rulesCopy[0] = nil

    rulesCopyAgain := firewall.Rules()
    if nil == rulesCopyAgain[0] {
        t.Fatalf("expected internal rules to be immutable from returned slice")
    }
}

type compiledFirewallNilResultLoginHandler struct{}

func (instance *compiledFirewallNilResultLoginHandler) Login(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    return nil, nil
}

var _ securitycontract.LoginHandler = (*compiledFirewallNilResultLoginHandler)(nil)

func TestCompiledFirewall_Login_NilResultWithoutErrorFailsClosed(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "matcher",
        LoginPath:          "/admin/login",
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &doorLogoutHandler{},
        LoginHandler:       &compiledFirewallNilResultLoginHandler{},
    })

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

    result, loginErr := firewall.Login(runtimeInstance, nil, securitycontract.LoginInput{})
    if nil == loginErr {
        t.Fatalf("expected error when login handler returns nil result without error")
    }
    if nil != result {
        t.Fatalf("expected nil result, got %v", result)
    }
}

type compiledFirewallTokenlessLoginHandler struct {
    token securitycontract.Token
    body  *closeCountingBody
}

func (instance *compiledFirewallTokenlessLoginHandler) Login(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    response := httpPkg.EmptyResponse(200)
    response.SetBodyReader(instance.body)

    return &securitycontract.LoginResult{Token: instance.token, Response: response}, nil
}

func TestCompiledFirewall_Login_AResultWithoutATokenFailsClosed(t *testing.T) {
    var typedNilToken *AuthenticatedToken

    for name, token := range map[string]securitycontract.Token{"nil": nil, "typed nil": typedNilToken} {
        loginHandler := &compiledFirewallTokenlessLoginHandler{token: token, body: &closeCountingBody{}}

        firewall := NewCompiledFirewall(CompiledFirewallConfig{
            TokenSource:        &doorTokenSource{},
            Name:               "main",
            Matcher:            NewPathPrefixMatcher("/"),
            MatcherDescription: "matcher",
            LoginPath:          "/admin/login",
            LogoutPath:         "/admin/logout",
            LogoutHandler:      &doorLogoutHandler{},
            LoginHandler:       loginHandler,
        })

        serviceContainer := container.NewContainer(container.ContainerConfig{})
        runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

        result, loginErr := firewall.Login(runtimeInstance, nil, securitycontract.LoginInput{})
        if nil == loginErr || "firewall login handler returned nil token" != loginErr.Error() {
            t.Fatalf("%s: expected the tokenless result refused, got %v", name, loginErr)
        }

        if nil != result || 1 != loginHandler.body.closed {
            t.Fatalf("%s: expected no result and the discarded response's body closed, got %v, %d closes", name, result, loginHandler.body.closed)
        }
    }
}

func TestCompiledConfiguration_Firewalls_ReturnsCopy(t *testing.T) {
    firewallA := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "a",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "m",
        LoginPath:          "/admin/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &doorLogoutHandler{},
    })

    firewallB := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "b",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "m",
        LoginPath:          "/admin/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &doorLogoutHandler{},
    })

    configuration := NewCompiledConfiguration([]*CompiledFirewall{firewallA, firewallB}, nil)

    copyA := configuration.Firewalls()
    if 2 != len(copyA) {
        t.Fatalf("expected two firewalls")
    }

    copyA[0] = nil

    copyB := configuration.Firewalls()
    if nil == copyB[0] {
        t.Fatalf("expected internal firewalls list to be immutable from returned slice")
    }
}

type compiledFirewallNilResultLogoutHandler struct{}

func (instance *compiledFirewallNilResultLogoutHandler) Logout(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    return nil, nil
}

var _ securitycontract.LogoutHandler = (*compiledFirewallNilResultLogoutHandler)(nil)

func TestCompiledFirewall_Logout_NilResultWithoutErrorFailsClosed(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "matcher",
        LoginPath:          "/admin/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &compiledFirewallNilResultLogoutHandler{},
    })

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

    result, logoutErr := firewall.Logout(runtimeInstance, nil, securitycontract.LogoutInput{})
    if nil == logoutErr {
        t.Fatalf("expected error when logout handler returns nil result without error")
    }
    if nil != result {
        t.Fatalf("expected nil result, got %v", result)
    }
}

type compiledFirewallFailingLoginHandler struct{}

func (instance *compiledFirewallFailingLoginHandler) Login(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    return nil, exception.Unauthorized("the credentials were refused")
}

var _ securitycontract.LoginHandler = (*compiledFirewallFailingLoginHandler)(nil)

func TestCompiledFirewall_Login_ADispatchFailureNamesTheBrokenListener(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "matcher",
        LoginPath:          "/admin/login",
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &doorLogoutHandler{},
        LoginHandler:       &compiledFirewallFailingLoginHandler{},
    })

    logger := &recordingLogger{}
    runtimeInstance, dispatcher := newTokenSourceTestRuntimeLogging(t, logger)

    listenerFailure := errors.New("the audit sink refused the record")
    dispatcher.AddListener(
        securitycontract.EventSecurityLoginFailure,
        func(listenerRuntime containercontract.Runtime, eventValue eventcontract.Event) error {
            return listenerFailure
        },
        eventcontract.ListenerConfig{},
    )

    _, loginErr := firewall.Login(runtimeInstance, nil, securitycontract.LoginInput{})
    if answer := exception.AsHttpException(loginErr); nil == answer || 401 != answer.StatusCode() || true == errors.Is(loginErr, listenerFailure) {
        t.Fatalf("expected the handler's 401 handed back as it is, got: %v", loginErr)
    }

    records := logger.recordsAtLevel(loggingcontract.LevelError)
    if 1 != len(records) || "main" != records[0].context["firewallName"] {
        t.Fatalf("expected one Error record of the failed dispatch naming the firewall, got %v", logger.records)
    }

    if false == strings.Contains(fmt.Sprintf("%v", records[0].context), "the audit sink refused the record") {
        t.Fatalf("expected the broken listener's own cause in the record, got %v", records[0].context)
    }
}

type compiledFirewallFailingLogoutHandler struct{}

func (instance *compiledFirewallFailingLogoutHandler) Logout(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    return nil, errors.New("the session store refused the logout")
}

var _ securitycontract.LogoutHandler = (*compiledFirewallFailingLogoutHandler)(nil)

func TestCompiledFirewall_Logout_ADispatchFailureNamesTheBrokenListener(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "matcher",
        LoginPath:          "/admin/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &compiledFirewallFailingLogoutHandler{},
    })

    runtimeInstance, dispatcher := newTokenSourceTestRuntime(t)

    listenerFailure := errors.New("the audit sink refused the record")
    dispatcher.AddListener(
        securitycontract.EventSecurityLogoutFailure,
        func(listenerRuntime containercontract.Runtime, eventValue eventcontract.Event) error {
            return listenerFailure
        },
        eventcontract.ListenerConfig{},
    )

    _, logoutErr := firewall.Logout(runtimeInstance, nil, securitycontract.LogoutInput{})
    if nil == logoutErr {
        t.Fatalf("expected the dispatch failure to be reported")
    }

    if false == errors.Is(logoutErr, listenerFailure) {
        t.Fatalf("expected the listener's own failure to be reachable, got: %v", logoutErr)
    }

    rendered := fmt.Sprintf("%v", exception.LogContext(logoutErr, exception.LogContextOptions{}))

    if false == strings.Contains(rendered, "the session store refused the logout") {
        t.Fatalf("expected the logout failure to stay in the record, got %s", rendered)
    }

    if false == strings.Contains(rendered, "the audit sink refused the record") {
        t.Fatalf("expected the broken listener's own cause in the record, got %s", rendered)
    }
}

func TestNewCompiledFirewall_NamesTheFirewallOfANilRule(t *testing.T) {
    defer func() {
        refusal, isRefusal := recover().(*exception.Error)
        if false == isRefusal {
            t.Fatalf("expected an exception error refusing the nil rule")
        }

        if "api" != refusal.Context()["firewallName"] || 1 != refusal.Context()["ruleIndex"] {
            t.Fatalf("expected the refusal to name firewall api and rule 1, got %v", refusal.Context())
        }
    }()

    _ = NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "api", Matcher: NewPathPrefixMatcher("/api"), Rules: []securitycontract.Rule{NewApiKeyHeaderRule(NewPathPrefixMatcher("/api"), testApiKey, ApiKeyHeaderRuleConfig{HeaderName: "X-Api-Key"}), nil}})
}

func TestNewCompiledFirewall_RefusesANilRule(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "api", Matcher: NewPathPrefixMatcher("/api"), Rules: []securitycontract.Rule{nil}})
    }, "security firewall rule is nil")
}

func TestNewCompiledFirewall_RefusesAnEmptyName(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Matcher: NewPathPrefixMatcher("/")})
    }, "security firewall name may not be empty")
}

func TestNewCompiledFirewall_RefusesANilMatcherNamingTheFirewall(t *testing.T) {
    defer func() {
        refusal, isRefusal := recover().(*exception.Error)
        if false == isRefusal || "security firewall matcher is nil" != refusal.Message() {
            t.Fatalf("expected the nil matcher refused, got %v", refusal)
        }

        if "api" != refusal.Context()["firewallName"] {
            t.Fatalf("expected the refusal to name firewall api, got %v", refusal.Context())
        }
    }()

    _ = NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "api"})
}

func TestNewCompiledFirewall_RefusesATypedNilMatcher(t *testing.T) {
    var typedNilMatcher *PathPrefixMatcher

    testhelper.AssertPanicsWithError(t, func() {
        _ = NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "main", Matcher: typedNilMatcher})
    }, "security firewall matcher is nil")
}

func TestNewCompiledFirewall_AnEmptySourceReadsAsNone(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "api", Matcher: NewPathPrefixMatcher("/"), AccessControlSource: SourceMerged})

    securityContext := NewSecurityContext(firewall, nil)
    for name, source := range map[string]Source{
        "role hierarchy":          securityContext.RoleHierarchySource(),
        "access decision manager": securityContext.AccessDecisionManagerSource(),
        "entry point":             securityContext.EntryPointSource(),
        "access denied handler":   securityContext.AccessDeniedHandlerSource(),
    } {
        if SourceNone != source {
            t.Fatalf("expected the %s source left empty to read as none, got %q", name, source)
        }
    }

    if accessControlSource := securityContext.AccessControlSource(); SourceMerged != accessControlSource {
        t.Fatalf("expected the access control source set to stay merged, got %q", accessControlSource)
    }
}

func TestNewCompiledFirewall_RefusesAnUnavailableRetryAfterOutsideItsRule(t *testing.T) {
    for name, value := range map[string]bound.Duration{
        "0s":        bound.Of(time.Duration(0)),
        "500ms":     bound.Of(500 * time.Millisecond),
        "1500ms":    bound.Of(1500 * time.Millisecond),
        "61m":       bound.Of(61 * time.Minute),
        "2h":        bound.Of(2 * time.Hour),
        "unlimited": bound.UnlimitedDuration(),
    } {
        t.Run(name, func(t *testing.T) {
            expectPanicNamingField(t, "CompiledFirewallConfig.UnavailableRetryAfter", func() {
                NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "main", Matcher: NewPathPrefixMatcher("/"), UnavailableRetryAfter: value})
            })

            func() {
                defer func() {
                    recoveredErr, _ := recover().(error)
                    if "main" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["firewallName"] {
                        t.Fatalf("expected the refusal to name the firewall, got %v", recoveredErr)
                    }
                }()

                NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "main", Matcher: NewPathPrefixMatcher("/"), UnavailableRetryAfter: value})
            }()
        })
    }

    for _, admitted := range []time.Duration{time.Second, time.Hour} {
        firewall := NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "main", Matcher: NewPathPrefixMatcher("/"), UnavailableRetryAfter: bound.Of(admitted)})
        if admitted != firewall.UnavailableRetryAfter() {
            t.Fatalf("expected %s admitted, got %s", admitted, firewall.UnavailableRetryAfter())
        }
    }

    if defaulted := NewCompiledFirewall(CompiledFirewallConfig{TokenSource: &doorTokenSource{}, Name: "main", Matcher: NewPathPrefixMatcher("/")}); 5*time.Second != defaulted.UnavailableRetryAfter() {
        t.Fatalf("expected the 5s default, got %s", defaulted.UnavailableRetryAfter())
    }
}

type compiledFirewallSucceedingLogoutHandler struct{}

func (instance *compiledFirewallSucceedingLogoutHandler) Logout(runtimeInstance containercontract.Runtime, request httpcontract.Request, input securitycontract.LogoutInput) (*securitycontract.LogoutResult, error) {
    return &securitycontract.LogoutResult{}, nil
}

func TestCompiledFirewall_Logout_DispatchesTheSuccessItself(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            NewPathPrefixMatcher("/"),
        MatcherDescription: "matcher",
        LoginPath:          "/admin/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/admin/logout",
        LogoutHandler:      &compiledFirewallSucceedingLogoutHandler{},
    })

    runtimeInstance, dispatcher := newTokenSourceTestRuntime(t)

    listenerFailure := errors.New("the audit sink refused the record")
    successes := 0
    dispatcher.AddListener(
        securitycontract.EventSecurityLogoutSuccess,
        func(listenerRuntime containercontract.Runtime, eventValue eventcontract.Event) error {
            successes++

            return listenerFailure
        },
        eventcontract.ListenerConfig{},
    )

    result, logoutErr := firewall.Logout(runtimeInstance, nil, securitycontract.LogoutInput{})
    if nil == result || false == errors.Is(logoutErr, listenerFailure) || 1 != successes {
        t.Fatalf("expected the result beside the success listener's failure, got %v, %v and %d successes", result, logoutErr, successes)
    }
}

func TestNewCompiledFirewall_ANilTokenSourceAnswersTheAnonymousToken(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{Name: "api", Matcher: NewPathPrefixMatcher("/api")})

    tokenSource := firewall.TokenSource()
    if nil == tokenSource {
        t.Fatalf("expected a default token source")
    }

    if true == tokenSource.Stateless() {
        t.Fatalf("expected the default token source to keep the forgery check")
    }

    if true == firewall.CsrfExempt() {
        t.Fatalf("expected the firewall to check its routes for forgery")
    }

    token, resolveErr := tokenSource.Resolve(nil, nil)
    if nil != resolveErr {
        t.Fatalf("unexpected error: %v", resolveErr)
    }

    if nil == token || true == token.IsAuthenticated() {
        t.Fatalf("expected the anonymous token, got %#v", token)
    }
}

func TestNewCompiledFirewall_RefusesADoorPathWithoutAHandler(t *testing.T) {
    for field, config := range map[string]CompiledFirewallConfig{
        "CompiledFirewallConfig.LoginHandler":  {Name: "api", Matcher: NewPathPrefixMatcher("/api"), TokenSource: &csrfStatelessTokenSource{}, LoginPath: "/api/login"},
        "CompiledFirewallConfig.LogoutHandler": {Name: "api", Matcher: NewPathPrefixMatcher("/api"), TokenSource: &csrfStatelessTokenSource{}, LogoutPath: "/api/logout"},
    } {
        expectPanicNamingField(t, field, func() {
            _ = NewCompiledFirewall(config)
        })
    }
}

func TestNewCompiledFirewall_RefusesADoorServingASafeOrEmptyMethod(t *testing.T) {
    for _, methods := range [][]string{{"GET"}, {"post", "head"}, {" "}, {"Options"}, {"POST,PUT"}} {
        for field, config := range map[string]CompiledFirewallConfig{
            "CompiledFirewallConfig.LoginMethods":  {Name: "main", Matcher: NewPathPrefixMatcher("/"), LoginPath: "/login", LoginHandler: &doorLoginHandler{}, LoginMethods: methods},
            "CompiledFirewallConfig.LogoutMethods": {Name: "main", Matcher: NewPathPrefixMatcher("/"), LogoutPath: "/logout", LogoutHandler: &doorLogoutHandler{}, LogoutMethods: methods},
        } {
            expectPanicNamingField(t, field, func() {
                _ = NewCompiledFirewall(config)
            })
        }
    }
}

func TestNewCompiledFirewall_UpperCasesTheDoorMethods(t *testing.T) {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        Name:          "main",
        Matcher:       NewPathPrefixMatcher("/"),
        LoginPath:     "/login",
        LoginHandler:  &doorLoginHandler{},
        LoginMethods:  []string{" post", "put"},
        LogoutPath:    "/logout",
        LogoutHandler: &doorLogoutHandler{},
        LogoutMethods: []string{"delete"},
    })

    doors := firewall.Doors()
    if 2 != len(doors) || "POST,PUT" != strings.Join(doors[0].Methods, ",") || "DELETE" != strings.Join(doors[1].Methods, ",") {
        t.Fatalf("expected the door methods upper-cased, got %#v", doors)
    }

    if false == firewall.loginDoor.serves("POST") || false == firewall.logoutDoor.serves("DELETE") {
        t.Fatal("expected the upper-cased methods served")
    }
}

func TestNewCompiledFirewall_RefusesADoorTargetPathOutsideTheApplication(t *testing.T) {
    for _, targetPath := range []string{"https://evil.example/", "//evil.example", "account"} {
        for field, config := range map[string]CompiledFirewallConfig{
            "CompiledFirewallConfig.LoginTargetPath":  {Name: "main", Matcher: NewPathPrefixMatcher("/"), LoginPath: "/login", LoginHandler: &doorLoginHandler{}, LoginTargetPath: targetPath},
            "CompiledFirewallConfig.LogoutTargetPath": {Name: "main", Matcher: NewPathPrefixMatcher("/"), LogoutPath: "/logout", LogoutHandler: &doorLogoutHandler{}, LogoutTargetPath: targetPath},
        } {
            expectPanicNamingField(t, field, func() {
                _ = NewCompiledFirewall(config)
            })
        }
    }
}

func TestNewCompiledFirewall_RefusesADoorPathTheRouterWouldNotServe(t *testing.T) {
    for _, path := range []string{"login", "/login/../admin", "/login?next=1", "/users/:id", "/%6Cogin"} {
        for field, config := range map[string]CompiledFirewallConfig{
            "CompiledFirewallConfig.LoginPath":  {Name: "main", Matcher: NewPathPrefixMatcher("/"), LoginPath: path, LoginHandler: &doorLoginHandler{}},
            "CompiledFirewallConfig.LogoutPath": {Name: "main", Matcher: NewPathPrefixMatcher("/"), LogoutPath: path, LogoutHandler: &doorLogoutHandler{}},
        } {
            expectPanicNamingField(t, field, func() {
                _ = NewCompiledFirewall(config)
            })
        }
    }
}

func TestNewCompiledFirewall_RefusesALoginAuthenticatorWithoutTheLoginDoor(t *testing.T) {
    expectPanicNamingField(t, "CompiledFirewallConfig.LoginAuthenticator", func() {
        _ = NewCompiledFirewall(CompiledFirewallConfig{Name: "main", Matcher: NewPathPrefixMatcher("/"), LoginAuthenticator: &testAuthenticator{}})
    })
}

func TestNewCompiledFirewall_RefusesALoginRateLimitWithoutADoorItMeters(t *testing.T) {
    gate := httpmiddleware.NewRateLimitGate(httpmiddleware.NewFixedWindowLimiter("test", 1, time.Minute, httpmiddleware.LimiterConfig{}), httpmiddleware.RateLimitConfig{})

    expectPanicNamingField(t, "CompiledFirewallConfig.LoginRateLimit", func() {
        _ = NewCompiledFirewall(CompiledFirewallConfig{Name: "main", Matcher: NewPathPrefixMatcher("/"), LoginRateLimit: gate})
    })
}

func TestNewCompiledFirewall_RefusesAChallengeHoldingALineBreak(t *testing.T) {
    for _, challenge := range []string{"Bearer\r\nSet-Cookie: forged=1", "Bearer\x00", "Bearer "} {
        expectPanicNamingField(t, "CompiledFirewallConfig.Challenge", func() {
            _ = NewCompiledFirewall(CompiledFirewallConfig{Name: "api", Matcher: NewPathPrefixMatcher("/"), Challenge: challenge})
        })
    }
}

func challengeRefused(callback func()) (refused bool) {
    defer func() {
        if nil != recover() {
            refused = true
        }
    }()

    callback()

    return false
}

func TestChallengeValidators_TheFirewallTheJsonEntryPointAndTheHttpErrorShareOneRule(t *testing.T) {
    cases := []struct {
        name    string
        refused bool
        value   string
    }{
        {name: "plain", refused: false, value: `Bearer realm="api"`},
        {name: "zero width joiner", refused: false, value: "Bearer realm=\"a\u200db\""},
        {name: "right-to-left override", refused: false, value: "Bearer realm=\"a\u202eb\""},
        {name: "isolate", refused: false, value: "Bearer realm=\"a\u2066b\""},
        {name: "tab", refused: true, value: "Bearer\trealm"},
        {name: "carriage return", refused: true, value: "Bearer\rrealm"},
        {name: "delete", refused: true, value: "Bearer\x7f"},
        {name: "c1 next line", refused: true, value: "Bearer\u0085"},
        {name: "line separator", refused: true, value: "Bearer\u2028"},
        {name: "paragraph separator", refused: true, value: "Bearer\u2029"},
        {name: "invalid utf-8", refused: true, value: "Bearer\xff"},
    }

    for _, currentCase := range cases {
        firewallRefused := challengeRefused(func() {
            _ = NewCompiledFirewall(CompiledFirewallConfig{Name: "api", Matcher: NewPathPrefixMatcher("/"), Challenge: currentCase.value})
        })
        entryPointRefused := challengeRefused(func() {
            _ = NewJsonEntryPoint(JsonEntryPointConfig{Challenge: currentCase.value})
        })
        httpErrorRefused := challengeRefused(func() {
            _ = exception.NewHttpError(401, exception.HttpErrorConfig{Challenge: currentCase.value})
        })

        if currentCase.refused != firewallRefused || currentCase.refused != entryPointRefused || currentCase.refused != httpErrorRefused {
            t.Fatalf("%s: expected refused %t from all three, got firewall %t, json entry point %t, http error %t", currentCase.name, currentCase.refused, firewallRefused, entryPointRefused, httpErrorRefused)
        }
    }
}

func TestNewCompiledFirewall_ACsrfTokenPathOnAFirewallCheckingNoRequestNamesItsOwnField(t *testing.T) {
    expectPanicNamingField(t, "CompiledFirewallConfig.CsrfTokenPath", func() {
        NewCompiledFirewall(CompiledFirewallConfig{
            TokenSource:        &doorTokenSource{},
            Name:               "main",
            Matcher:            NewPathPrefixMatcher("/"),
            MatcherDescription: "matcher",
            Csrf:               CsrfConfig{Mode: CsrfModeDisabled},
            CsrfTokenPath:      "/csrf-token",
        })
    })
}

type failingWithResponseHandler struct {
    body *closeCountingBody
}

func (instance *failingWithResponseHandler) response() httpcontract.Response {
    response := httpPkg.EmptyResponse(200)
    response.SetBodyReader(instance.body)

    return response
}

func (instance *failingWithResponseHandler) Login(containercontract.Runtime, httpcontract.Request, securitycontract.LoginInput) (*securitycontract.LoginResult, error) {
    return &securitycontract.LoginResult{Response: instance.response()}, errors.New("the session was not saved")
}

func (instance *failingWithResponseHandler) Logout(containercontract.Runtime, httpcontract.Request, securitycontract.LogoutInput) (*securitycontract.LogoutResult, error) {
    return &securitycontract.LogoutResult{Response: instance.response()}, errors.New("the token was not revoked")
}

func TestCompiledFirewall_TheResponseBesideAHandlersFailureIsClosed(t *testing.T) {
    runtimeInstance, _ := newTokenSourceTestRuntime(t)

    loginBody := &closeCountingBody{}
    loginFirewall := &CompiledFirewall{name: "main", loginHandler: &failingWithResponseHandler{body: loginBody}}
    if _, loginErr := loginFirewall.Login(runtimeInstance, nil, securitycontract.LoginInput{}); nil == loginErr || 1 != loginBody.closed {
        t.Fatalf("expected the login's response closed once, got %d and %v", loginBody.closed, loginErr)
    }

    logoutBody := &closeCountingBody{}
    logoutFirewall := &CompiledFirewall{name: "main", logoutHandler: &failingWithResponseHandler{body: logoutBody}}
    if _, logoutErr := logoutFirewall.Logout(runtimeInstance, nil, securitycontract.LogoutInput{}); nil == logoutErr || 1 != logoutBody.closed {
        t.Fatalf("expected the logout's response closed once, got %d and %v", logoutBody.closed, logoutErr)
    }
}
