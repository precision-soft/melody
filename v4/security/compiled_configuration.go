package security

import (
    "errors"
    nethttp "net/http"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    httpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* DefaultChallenge is the WWW-Authenticate value of a firewall's anonymous 401 when its configuration names none. */
const DefaultChallenge = "Bearer"

/* CompiledFirewallConfig is everything a firewall compiled by hand is built from; see .documentation/package/SECURITY.md. */
type CompiledFirewallConfig struct {
    Name               string
    Matcher            securitycontract.Matcher
    MatcherDescription string
    Rules              []securitycontract.Rule
    TokenSource        securitycontract.TokenSource

    AccessControl         *AccessControl
    AccessDecisionManager securitycontract.AccessDecisionManager
    RoleHierarchy         *RoleHierarchy
    EntryPoint            securitycontract.EntryPoint
    AccessDeniedHandler   securitycontract.AccessDeniedHandler

    LoginPath     string
    LogoutPath    string
    LoginHandler  securitycontract.LoginHandler
    LogoutHandler securitycontract.LogoutHandler

    LoginName          string
    LoginAttributes    map[string]any
    LoginAuthenticator securitycontract.Authenticator
    LoginMethods       []string
    LoginTargetPath    string
    LoginCsrfDisabled  bool
    LoginRateLimit     *httpmiddleware.RateLimitGate

    LogoutName         string
    LogoutAttributes   map[string]any
    LogoutMethods      []string
    LogoutTargetPath   string
    LogoutCsrfDisabled bool

    /* Csrf is how the firewall checks an unsafe request riding its session; the zero value checks in CsrfModeOrigin. A firewall whose token source answers Stateless checks none of its routes. */
    Csrf CsrfConfig

    /* CsrfTokenPath is the literal path the firewall answers its session's csrf token on, to GET, metered by LoginRateLimit when there is one; "" serves none, and a path on a firewall that checks nothing is refused. */
    CsrfTokenPath string
    CsrfTokenName string

    RoleHierarchySource         Source
    AccessDecisionManagerSource Source
    AccessControlSource         Source
    EntryPointSource            Source
    AccessDeniedHandlerSource   Source

    /* UnavailableRetryAfter is the Retry-After of the 503 an unavailable token earns on a protected route: absent is 5s, 1s to 1h in whole seconds, unlimited refused. */
    UnavailableRetryAfter bound.Duration

    /* Challenge is the WWW-Authenticate value of the firewall's anonymous 401: absent is DefaultChallenge, a control character or a line break is refused. */
    Challenge string
}

func NewCompiledFirewall(config CompiledFirewallConfig) *CompiledFirewall {
    if "" == config.Name {
        exception.Panic(exception.NewError("security firewall name may not be empty", exceptioncontract.Context{"field": "CompiledFirewallConfig.Name"}, nil))
    }

    if true == exception.IsNil(config.Matcher) {
        exception.Panic(
            exception.NewError(
                "security firewall matcher is nil",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                },
                nil,
            ),
        )
    }

    /* the firewall's name is in hand here, so the refusal names it beside the index, as the builder and Compile do; NewFirewall alone knows only the index */
    for ruleIndex, rule := range config.Rules {
        if true == exception.IsNil(rule) {
            exception.Panic(
                exception.NewError(
                    "security firewall rule is nil",
                    exceptioncontract.Context{
                        "firewallName": config.Name,
                        "ruleIndex":    ruleIndex,
                    },
                    nil,
                ),
            )
        }
    }

    tokenSource := config.TokenSource
    if true == exception.IsNil(tokenSource) {
        tokenSource = NewAnonymousTokenSource()
    }

    if "" != config.LoginPath && true == exception.IsNil(config.LoginHandler) {
        exception.Panic(
            exception.NewError(
                "a security firewall door declares a path without a handler",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                    "field":        "CompiledFirewallConfig.LoginHandler",
                    "path":         config.LoginPath,
                },
                nil,
            ),
        )
    }

    if "" != config.LogoutPath && true == exception.IsNil(config.LogoutHandler) {
        exception.Panic(
            exception.NewError(
                "a security firewall door declares a path without a handler",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                    "field":        "CompiledFirewallConfig.LogoutHandler",
                    "path":         config.LogoutPath,
                },
                nil,
            ),
        )
    }

    verifyCompiledDoorPath(config.Name, "CompiledFirewallConfig.LoginPath", config.LoginPath)
    verifyCompiledDoorPath(config.Name, "CompiledFirewallConfig.LogoutPath", config.LogoutPath)
    verifyCompiledDoorPath(config.Name, "CompiledFirewallConfig.CsrfTokenPath", config.CsrfTokenPath)

    /* only the login door reads the authenticator, and only the login and csrf token doors the rate limit, so without them neither would ever run */
    if "" == config.LoginPath && false == exception.IsNil(config.LoginAuthenticator) {
        exception.Panic(
            exception.NewError(
                "a security firewall door's collaborator is declared without its door",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                    "field":        "CompiledFirewallConfig.LoginAuthenticator",
                },
                nil,
            ),
        )
    }

    if "" == config.LoginPath && "" == config.CsrfTokenPath && nil != config.LoginRateLimit {
        exception.Panic(
            exception.NewError(
                "a security firewall door's collaborator is declared without its door",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                    "field":        "CompiledFirewallConfig.LoginRateLimit",
                },
                nil,
            ),
        )
    }

    loginMethods := compiledDoorMethods(config.Name, "CompiledFirewallConfig.LoginMethods", config.LoginMethods)
    logoutMethods := compiledDoorMethods(config.Name, "CompiledFirewallConfig.LogoutMethods", config.LogoutMethods)
    verifyCompiledDoorTargetPath(config.Name, "CompiledFirewallConfig.LoginTargetPath", config.LoginTargetPath)
    verifyCompiledDoorTargetPath(config.Name, "CompiledFirewallConfig.LogoutTargetPath", config.LogoutTargetPath)

    unavailableRetryAfter, retryAfterErr := melodyconfig.ResolveUnavailableRetryAfter(config.UnavailableRetryAfter, "CompiledFirewallConfig.UnavailableRetryAfter")
    if nil != retryAfterErr {
        refusal := exception.FromError(retryAfterErr)
        refusal.SetContextValue("firewallName", config.Name)

        exception.Panic(refusal)
    }

    challenge := config.Challenge
    if "" == challenge {
        challenge = DefaultChallenge
    }

    /* a header value holding a line break would split the response */
    if challenge != internal.EscapeControlCharacters(challenge) {
        exception.Panic(
            exception.NewError(
                "security firewall challenge holds a control character or a line break",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                    "field":        "CompiledFirewallConfig.Challenge",
                },
                nil,
            ),
        )
    }

    csrf, csrfErr := ResolveCsrfConfig(config.Csrf, "CompiledFirewallConfig.Csrf")
    if nil != csrfErr {
        refusal := exception.FromError(csrfErr)
        refusal.SetContextValue("firewallName", config.Name)

        exception.Panic(refusal)
    }

    stateless := tokenSource.Stateless()

    if "" != config.CsrfTokenPath && (CsrfModeDisabled == csrf.Mode || true == stateless) {
        cause := "stateless"
        if CsrfModeDisabled == csrf.Mode {
            cause = "mode"
        }

        exception.Panic(
            exception.NewError(
                "a security csrf token path is declared on a firewall that checks no request",
                exceptioncontract.Context{
                    "firewallName": config.Name,
                    "field":        "CompiledFirewallConfig.CsrfTokenPath",
                    "value":        config.CsrfTokenPath,
                    "cause":        cause,
                },
                nil,
            ),
        )
    }

    var firewall *Firewall
    if 0 != len(config.Rules) {
        firewall = NewFirewall(config.Rules)
    }

    return &CompiledFirewall{
        name:                  config.Name,
        matcher:               config.Matcher,
        matcherDescription:    config.MatcherDescription,
        rules:                 append([]securitycontract.Rule{}, config.Rules...),
        firewall:              firewall,
        tokenSource:           tokenSource,
        accessControl:         config.AccessControl,
        accessDecisionManager: config.AccessDecisionManager,
        roleHierarchy:         config.RoleHierarchy,
        entryPoint:            config.EntryPoint,
        accessDeniedHandler:   config.AccessDeniedHandler,
        loginPath:             config.LoginPath,
        logoutPath:            config.LogoutPath,
        loginHandler:          config.LoginHandler,
        logoutHandler:         config.LogoutHandler,
        loginDoor: firewallDoorSettings{
            name:         config.LoginName,
            attributes:   internal.CopyAnyMap(config.LoginAttributes),
            methods:      loginMethods,
            targetPath:   doorTargetPathOrDefault(config.LoginTargetPath),
            csrfDisabled: config.LoginCsrfDisabled,
        },
        logoutDoor: firewallDoorSettings{
            name:         config.LogoutName,
            attributes:   internal.CopyAnyMap(config.LogoutAttributes),
            methods:      logoutMethods,
            targetPath:   doorTargetPathOrDefault(config.LogoutTargetPath),
            csrfDisabled: config.LogoutCsrfDisabled,
        },
        csrfTokenDoor: firewallDoorSettings{
            name:    config.CsrfTokenName,
            methods: []string{nethttp.MethodGet},
        },
        csrf:                        csrf,
        csrfTokenPath:               config.CsrfTokenPath,
        stateless:                   stateless,
        loginAuthenticator:          config.LoginAuthenticator,
        loginRateLimit:              config.LoginRateLimit,
        roleHierarchySource:         sourceOrNone(config.RoleHierarchySource),
        accessDecisionManagerSource: sourceOrNone(config.AccessDecisionManagerSource),
        accessControlSource:         sourceOrNone(config.AccessControlSource),
        entryPointSource:            sourceOrNone(config.EntryPointSource),
        accessDeniedHandlerSource:   sourceOrNone(config.AccessDeniedHandlerSource),
        unavailableRetryAfter:       unavailableRetryAfter,
        challenge:                   challenge,
    }
}

/* compiledDoorMethods upper-cases a door's methods as the router compares them and refuses a safe or empty one, since a state change on one is forgeable by a link */
func compiledDoorMethods(firewallName string, field string, methods []string) []string {
    if 0 == len(methods) {
        return DefaultFirewallDoorMethods()
    }

    normalized := make([]string, 0, len(methods))
    for _, method := range methods {
        normalizedMethod := strings.ToUpper(strings.TrimSpace(method))
        if "" == normalizedMethod || true == http.IsSafeMethod(normalizedMethod) {
            exception.Panic(
                exception.NewError(
                    "a security firewall door may not serve a safe or empty method: a state change on one is forgeable by a link",
                    exceptioncontract.Context{
                        "firewallName": firewallName,
                        "field":        field,
                        "value":        method,
                    },
                    nil,
                ),
            )
        }

        if false == internal.IsMethodToken(normalizedMethod) {
            exception.Panic(
                exception.NewError(
                    "a security firewall door method must be one http method token",
                    exceptioncontract.Context{
                        "firewallName": firewallName,
                        "field":        field,
                        "value":        method,
                    },
                    nil,
                ),
            )
        }

        normalized = append(normalized, normalizedMethod)
    }

    return normalized
}

/* a path the router would not serve as written leaves its door silently unanswered */
func verifyCompiledDoorPath(firewallName string, field string, path string) {
    if "" == path || true == internal.DoorPathIsLiteral(path) {
        return
    }

    exception.Panic(
        exception.NewError(
            "a security firewall door path must be a literal canonical path",
            exceptioncontract.Context{
                "firewallName": firewallName,
                "field":        field,
                "value":        path,
            },
            nil,
        ),
    )
}

func verifyCompiledDoorTargetPath(firewallName string, field string, targetPath string) {
    if "" == targetPath || (true == strings.HasPrefix(targetPath, "/") && false == internal.IsExternalRedirectLocation(targetPath)) {
        return
    }

    exception.Panic(
        exception.NewError(
            "a security firewall door target path must be a path within the application",
            exceptioncontract.Context{
                "firewallName": firewallName,
                "field":        field,
                "value":        targetPath,
            },
            nil,
        ),
    )
}

func sourceOrNone(source Source) Source {
    if "" == source {
        return SourceNone
    }

    return source
}

type CompiledFirewall struct {
    name               string
    matcherDescription string
    loginPath          string
    logoutPath         string

    matcher               securitycontract.Matcher
    accessDecisionManager securitycontract.AccessDecisionManager
    tokenSource           securitycontract.TokenSource
    entryPoint            securitycontract.EntryPoint
    accessDeniedHandler   securitycontract.AccessDeniedHandler
    loginHandler          securitycontract.LoginHandler
    logoutHandler         securitycontract.LogoutHandler
    loginAuthenticator    securitycontract.Authenticator
    loginRateLimit        *httpmiddleware.RateLimitGate
    loginDoor             firewallDoorSettings
    logoutDoor            firewallDoorSettings
    csrfTokenDoor         firewallDoorSettings
    csrf                  CsrfConfig
    csrfTokenPath         string
    stateless             bool

    rules                       []securitycontract.Rule
    firewall                    *Firewall
    accessControl               *AccessControl
    roleHierarchy               *RoleHierarchy
    roleHierarchySource         Source
    accessDecisionManagerSource Source
    accessControlSource         Source
    entryPointSource            Source
    accessDeniedHandlerSource   Source
    unavailableRetryAfter       time.Duration
    challenge                   string
}

/* Csrf answers the firewall's resolved csrf configuration. */
func (instance *CompiledFirewall) Csrf() CsrfConfig {
    csrf := instance.csrf
    csrf.TrustedOrigins = append([]string{}, instance.csrf.TrustedOrigins...)

    return csrf
}

/* CsrfExempt answers whether the firewall checks none of its routes for forgery: its mode is CsrfModeDisabled or its token source answers Stateless. Its doors still refuse a stated other origin unless the mode is disabled. */
func (instance *CompiledFirewall) CsrfExempt() bool {
    return CsrfModeDisabled == instance.csrf.Mode || true == instance.stateless
}

func (instance *CompiledFirewall) Name() string {
    return instance.name
}

func (instance *CompiledFirewall) Matcher() securitycontract.Matcher {
    return instance.matcher
}

func (instance *CompiledFirewall) MatcherDescription() string {
    return instance.matcherDescription
}

func (instance *CompiledFirewall) Rules() []securitycontract.Rule {
    return append([]securitycontract.Rule{}, instance.rules...)
}

func (instance *CompiledFirewall) UnavailableRetryAfter() time.Duration {
    return instance.unavailableRetryAfter
}

/* Challenge answers the WWW-Authenticate value of the firewall's anonymous 401. */
func (instance *CompiledFirewall) Challenge() string {
    return instance.challenge
}

func (instance *CompiledFirewall) TokenSource() securitycontract.TokenSource {
    return instance.tokenSource
}

func (instance *CompiledFirewall) AccessControl() *AccessControl {
    return instance.accessControl
}

func (instance *CompiledFirewall) AccessDecisionManager() securitycontract.AccessDecisionManager {
    return instance.accessDecisionManager
}

func (instance *CompiledFirewall) RoleHierarchy() *RoleHierarchy {
    return instance.roleHierarchy
}

func (instance *CompiledFirewall) EntryPoint() securitycontract.EntryPoint {
    return instance.entryPoint
}

func (instance *CompiledFirewall) AccessDeniedHandler() securitycontract.AccessDeniedHandler {
    return instance.accessDeniedHandler
}

func (instance *CompiledFirewall) LoginPath() string {
    return instance.loginPath
}

func (instance *CompiledFirewall) LogoutPath() string {
    return instance.logoutPath
}

/* Login runs the firewall's login handler and leaves the session id as it was. */
func (instance *CompiledFirewall) Login(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    result, err := instance.runLoginHandler(runtimeInstance, request, input)
    if nil != err {
        return nil, err
    }

    if dispatchErr := instance.announceLoginSuccess(runtimeInstance, request, result); nil != dispatchErr {
        return nil, dispatchErr
    }

    return result, nil
}

/* announceLoginSuccess dispatches security.login.success and closes the result's response body when the dispatch fails. */
func (instance *CompiledFirewall) announceLoginSuccess(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    result *securitycontract.LoginResult,
) error {
    dispatchErr := instance.dispatchLoginSuccess(runtimeInstance, request, result.Token)
    if nil != dispatchErr {
        http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

        return dispatchErr
    }

    return nil
}

/* runLoginHandler is Login without security.login.success, so the login door admits the session before the event. */
func (instance *CompiledFirewall) runLoginHandler(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    /* a firewall with no login path holds no handler, and Login is exported, so a typed nil must not reach the call below */
    if true == exception.IsNil(instance.loginHandler) {
        return nil, exception.NewError(
            "firewall login handler is nil",
            exceptioncontract.Context{
                "firewallName": instance.name,
            },
            nil,
        )
    }

    result, err := instance.loginHandler.Login(runtimeInstance, request, input)
    if nil != err {
        if nil != result {
            http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})
        }

        if false == raisesLoginFailure(err) {
            return nil, err
        }

        fileLoginFailureDispatchError(
            runtimeInstance,
            instance.dispatchLoginFailure(runtimeInstance, request, err),
            exception.AsHttpException(err).StatusCode(),
            exceptioncontract.Context{"firewallName": instance.name},
        )

        return nil, err
    }

    if nil == result {
        return nil, exception.NewError(
            "firewall login handler returned nil result",
            exceptioncontract.Context{
                "firewallName": instance.name,
            },
            nil,
        )
    }

    /* refused as the nil result is, so security.login.success never carries a token its listeners cannot read */
    if true == exception.IsNil(result.Token) {
        http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

        return nil, exception.NewError(
            "firewall login handler returned nil token",
            exceptioncontract.Context{
                "firewallName": instance.name,
            },
            nil,
        )
    }

    if false == result.Token.IsAuthenticated() {
        http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})

        return nil, exception.NewError(
            "firewall login handler returned an unauthenticated token",
            exceptioncontract.Context{
                "firewallName": instance.name,
            },
            nil,
        )
    }

    return result, nil
}

/* Logout runs the firewall's logout handler; a result beside an error means the sign-out stands. */
func (instance *CompiledFirewall) Logout(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    result, err := instance.runLogoutHandler(runtimeInstance, request, input)
    if nil != err {
        return nil, err
    }

    dispatchErr := instance.dispatchLogoutSuccess(runtimeInstance, request)
    if nil != dispatchErr {
        return result, dispatchErr
    }

    return result, nil
}

func (instance *CompiledFirewall) runLogoutHandler(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    /* IsNil, as for the login handler */
    if true == exception.IsNil(instance.logoutHandler) {
        return nil, exception.NewError(
            "firewall logout handler is nil",
            exceptioncontract.Context{
                "firewallName": instance.name,
            },
            nil,
        )
    }

    result, err := instance.logoutHandler.Logout(runtimeInstance, request, input)
    if nil != err {
        if nil != result {
            http.CloseDiscardedResponseBody(result.Response, http.DiscardedBodyOptions{Logger: logging.LoggerFromRuntime(runtimeInstance)})
        }

        dispatchErr := instance.dispatchLogoutFailure(runtimeInstance, request, err)
        if nil != dispatchErr {
            /* both failures travel as causes: the logout error first, so the client sees its reason, and the dispatch error beside it, so its context survives the render boundary */
            return nil, exception.NewError(
                "security logout failure event dispatch failed",
                exceptioncontract.Context{
                    "firewallName": instance.name,
                },
                errors.Join(err, dispatchErr),
            )
        }

        return nil, err
    }

    if nil == result {
        /* a nil result fails closed as in Login, since the door dereferences result.Response */
        return nil, exception.NewError(
            "firewall logout handler returned nil result",
            exceptioncontract.Context{
                "firewallName": instance.name,
            },
            nil,
        )
    }

    return result, nil
}

func (instance *CompiledFirewall) dispatchLoginSuccess(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    token securitycontract.Token,
) error {
    eventDispatcher := event.EventDispatcherMustFromRuntime(runtimeInstance)

    _, err := eventDispatcher.DispatchName(
        runtimeInstance,
        securitycontract.EventSecurityLoginSuccess,
        NewLoginSuccessEvent(request, token),
    )

    return err
}

func (instance *CompiledFirewall) dispatchLoginFailure(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    failureErr error,
) error {
    eventDispatcher := event.EventDispatcherMustFromRuntime(runtimeInstance)

    _, err := eventDispatcher.DispatchName(
        runtimeInstance,
        securitycontract.EventSecurityLoginFailure,
        NewLoginFailureEvent(request, failureErr),
    )

    return err
}

func (instance *CompiledFirewall) dispatchLogoutSuccess(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
) error {
    eventDispatcher := event.EventDispatcherMustFromRuntime(runtimeInstance)

    _, err := eventDispatcher.DispatchName(
        runtimeInstance,
        securitycontract.EventSecurityLogoutSuccess,
        NewLogoutSuccessEvent(request),
    )

    return err
}

func (instance *CompiledFirewall) dispatchLogoutFailure(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    failureErr error,
) error {
    eventDispatcher := event.EventDispatcherMustFromRuntime(runtimeInstance)

    _, err := eventDispatcher.DispatchName(
        runtimeInstance,
        securitycontract.EventSecurityLogoutFailure,
        NewLogoutFailureEvent(request, failureErr),
    )

    return err
}

var _ securitycontract.Firewall = (*CompiledFirewall)(nil)

type CompiledConfiguration struct {
    firewalls []*CompiledFirewall

    globalAccessControl *AccessControl
}

func NewCompiledConfiguration(firewalls []*CompiledFirewall, globalAccessControl *AccessControl) *CompiledConfiguration {
    return &CompiledConfiguration{
        firewalls:           append([]*CompiledFirewall{}, firewalls...),
        globalAccessControl: globalAccessControl,
    }
}

func (instance *CompiledConfiguration) Firewalls() []*CompiledFirewall {
    return append([]*CompiledFirewall{}, instance.firewalls...)
}

func (instance *CompiledConfiguration) GlobalAccessControl() *AccessControl {
    return instance.globalAccessControl
}

/* FirewallManager answers the firewalls of this configuration by name, the service the application publishes as ServiceFirewallManager. */
func (instance *CompiledConfiguration) FirewallManager() *FirewallManager {
    return newFirewallManager(instance)
}
