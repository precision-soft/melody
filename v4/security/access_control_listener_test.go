package security

import (
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "testing"
    "time"

    bagcontract "github.com/precision-soft/melody/v4/bag/contract"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpPkg "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type accessControlListenerTestAccessDecisionManager struct {
    decideAllErr     error
    decideAnyErr     error
    calledMethod     string
    calledAttributes []string
    calledRuntime    containercontract.Runtime
}

func (instance *accessControlListenerTestAccessDecisionManager) DecideAll(runtimeInstance containercontract.Runtime, token securitycontract.Token, attributes []string, subject any) error {
    instance.calledMethod = "DecideAll"
    instance.calledRuntime = runtimeInstance
    instance.calledAttributes = append([]string{}, attributes...)

    return instance.decideAllErr
}

func (instance *accessControlListenerTestAccessDecisionManager) DecideAny(runtimeInstance containercontract.Runtime, token securitycontract.Token, attributes []string, subject any) error {
    instance.calledMethod = "DecideAny"
    instance.calledAttributes = append([]string{}, attributes...)

    return instance.decideAnyErr
}

type accessControlListenerTestEntryPoint struct {
    response httpcontract.Response
    err      error
    calls    int
}

func (instance *accessControlListenerTestEntryPoint) Start(runtimeInstance containercontract.Runtime, request httpcontract.Request) (httpcontract.Response, error) {
    instance.calls++
    return instance.response, instance.err
}

type accessControlListenerTestAccessDeniedHandler struct {
    response httpcontract.Response
    err      error
    calls    int
}

func (instance *accessControlListenerTestAccessDeniedHandler) Handle(runtimeInstance containercontract.Runtime, request httpcontract.Request, decisionErr error) (httpcontract.Response, error) {
    instance.calls++
    return instance.response, instance.err
}

func TestMatchAccessControlRule_SetsMetadataCorrectly(t *testing.T) {
    control := NewAccessControl([]AccessControlRule{
        accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
        accesscontrol.NewRawPrefixRule("/admin/settings", accesscontrol.RuleConfig{Attributes: []string{"ROLE_SETTINGS"}}),
    })

    matchedRule, attributes, matched := matchAccessControlRule(control, "/admin/settings/users", SourceFirewall, "main")
    if false == matched {
        t.Fatalf("expected matched")
    }
    if nil == matchedRule {
        t.Fatalf("expected matched rule")
    }

    if "/admin/settings" != matchedRule.PathPrefix() {
        t.Fatalf("unexpected path prefix")
    }
    if SourceFirewall != matchedRule.Source() {
        t.Fatalf("unexpected source")
    }
    if "main" != matchedRule.Firewall() {
        t.Fatalf("unexpected firewall")
    }
    if 1 != matchedRule.RuleIndex() {
        t.Fatalf("unexpected rule index")
    }

    if 1 != len(attributes) {
        t.Fatalf("expected one attribute")
    }
    if "ROLE_SETTINGS" != attributes[0] {
        t.Fatalf("unexpected attribute")
    }
}

func TestMatchAccessControlRule_NormalizesEmptyPathToRoot(t *testing.T) {
    control := NewAccessControl([]AccessControlRule{
        accesscontrol.NewRawPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ROOT"}}),
    })

    matchedRule, attributes, matched := matchAccessControlRule(control, "", SourceGlobal, "")
    if false == matched {
        t.Fatalf("expected matched")
    }
    if nil == matchedRule {
        t.Fatalf("expected matched rule")
    }
    if "/" != matchedRule.PathPrefix() {
        t.Fatalf("unexpected path prefix")
    }
    if 0 != matchedRule.RuleIndex() {
        t.Fatalf("unexpected rule index")
    }
    if 1 != len(attributes) {
        t.Fatalf("expected one attribute")
    }
    if "ROLE_ROOT" != attributes[0] {
        t.Fatalf("unexpected attribute")
    }
}

func TestMatchAccessControlRule_FallbackRuleSelectedOnce(t *testing.T) {
    control := NewAccessControl([]AccessControlRule{
        accesscontrol.NewRawPrefixRule("", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ANY"}}),
        accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
    })

    matchedRule, attributes, matched := matchAccessControlRule(control, "/public", SourceGlobal, "")
    if false == matched {
        t.Fatalf("expected matched")
    }
    if nil == matchedRule {
        t.Fatalf("expected matched rule")
    }
    if "" != matchedRule.PathPrefix() {
        t.Fatalf("unexpected path prefix")
    }
    if 0 != matchedRule.RuleIndex() {
        t.Fatalf("unexpected rule index")
    }
    if 1 != len(attributes) {
        t.Fatalf("expected one attribute")
    }
    if "ROLE_ANY" != attributes[0] {
        t.Fatalf("unexpected attribute")
    }
}

func TestMatchAccessControlRule_RegexRuleIsHonoredAndNotShadowedByEarlierRegex(t *testing.T) {
    accessControl := NewAccessControl([]AccessControlRule{
        accesscontrol.NewRegexRule("^/health(/|$)", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
        accesscontrol.NewRegexRule("^/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
    })

    matchedRule, attributes, matched := matchAccessControlRule(accessControl, "/admin/secret", SourceFirewall, "main")
    if false == matched {
        t.Fatalf("expected a matched rule")
    }
    if 1 != len(attributes) || "ROLE_ADMIN" != attributes[0] {
        t.Fatalf("expected ROLE_ADMIN, got %v", attributes)
    }
    if 1 != matchedRule.RuleIndex() {
        t.Fatalf("expected the second regex rule (index 1), got %d", matchedRule.RuleIndex())
    }
}

func TestMatchAccessControlRule_TheRecordNamesARegexRuleApartFromARawFallback(t *testing.T) {
    accessControl := NewAccessControl([]AccessControlRule{
        accesscontrol.NewRegexRule("^/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
        accesscontrol.NewRawPrefixRule("", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ANY"}}),
    })

    regexRecord, regexAttributes, regexMatched := matchAccessControlRule(accessControl, "/admin/users", SourceFirewall, "main")
    if false == regexMatched {
        t.Fatalf("expected the regex rule to match")
    }
    if "^/admin" != regexRecord.Pattern() || accesscontrol.MatchingRegex != regexRecord.Matching() || "" != regexRecord.PathPrefix() {
        t.Fatalf("unexpected regex record: pattern %q, mode %s, prefix %q", regexRecord.Pattern(), regexRecord.Matching(), regexRecord.PathPrefix())
    }
    if 0 != regexRecord.RuleIndex() || SourceFirewall != regexRecord.Source() || "main" != regexRecord.Firewall() {
        t.Fatalf("unexpected regex record metadata: index %d, source %v, firewall %q", regexRecord.RuleIndex(), regexRecord.Source(), regexRecord.Firewall())
    }
    if 1 != len(regexAttributes) || "ROLE_ADMIN" != regexAttributes[0] {
        t.Fatalf("unexpected regex attributes: %v", regexAttributes)
    }

    fallbackRecord, _, fallbackMatched := matchAccessControlRule(accessControl, "/public", SourceGlobal, "")
    if false == fallbackMatched {
        t.Fatalf("expected the fallback rule to match")
    }
    if "" != fallbackRecord.Pattern() || accesscontrol.MatchingRawPrefix != fallbackRecord.Matching() || "" != fallbackRecord.PathPrefix() {
        t.Fatalf("unexpected fallback record: pattern %q, mode %s, prefix %q", fallbackRecord.Pattern(), fallbackRecord.Matching(), fallbackRecord.PathPrefix())
    }
    if 1 != fallbackRecord.RuleIndex() || SourceGlobal != fallbackRecord.Source() {
        t.Fatalf("unexpected fallback record metadata: index %d, source %v", fallbackRecord.RuleIndex(), fallbackRecord.Source())
    }
}

func TestMatchAccessControlRule_ExactRuleDoesNotMatchPrefixPaths(t *testing.T) {
    accessControl := NewAccessControl([]AccessControlRule{
        accesscontrol.NewExactRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
    })

    _, _, matchedPrefix := matchAccessControlRule(accessControl, "/admin-public", SourceFirewall, "main")
    if true == matchedPrefix {
        t.Fatalf("expected exact rule to not match /admin-public")
    }

    _, attributes, matchedExact := matchAccessControlRule(accessControl, "/admin", SourceFirewall, "main")
    if false == matchedExact || 1 != len(attributes) || "ROLE_ADMIN" != attributes[0] {
        t.Fatalf("expected exact /admin to match ROLE_ADMIN, got matched=%v attributes=%v", matchedExact, attributes)
    }
}

func TestMatchAccessControlRule_SegmentPrefixRespectsBoundary(t *testing.T) {
    accessControl := NewAccessControl([]AccessControlRule{
        accesscontrol.NewSegmentPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
    })

    _, _, matchedSibling := matchAccessControlRule(accessControl, "/administration", SourceFirewall, "main")
    if true == matchedSibling {
        t.Fatalf("expected segment-prefix /admin to not match /administration")
    }

    _, _, matchedChild := matchAccessControlRule(accessControl, "/admin/users", SourceFirewall, "main")
    if false == matchedChild {
        t.Fatalf("expected segment-prefix /admin to match /admin/users")
    }
}

func TestAccessControlListener_WhenNoSecurityContext_EmitsAuthorizationDeniedAndSets401(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    registry := NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}))

    deniedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(
        runtimeInstance,
        "kernel.request",
        requestEvent,
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != deniedCount {
        t.Fatalf("expected one authorization denied event")
    }

    if httpException := exception.AsHttpException(requestEvent.Refusal()); nil == httpException || 401 != httpException.StatusCode() {
        t.Fatalf("expected a 401 refusal, got %v", requestEvent.Refusal())
    }

    if nil != requestEvent.Response() {
        t.Fatalf("expected the refusal to leave the rendering to the kernel, got a response")
    }
}

func TestAccessControlListener_ReadsThePathTheRouterRoutes(t *testing.T) {
    for path, denied := range map[string]bool{
        "/public":         false,
        "/public/":        false,
        "/public%2F":      true,
        "/public%2Fx":     true,
        "/admin%2Fusers":  true,
        "/admin%2Fusers{": true,
        "/private":        true,
    } {
        kernel := newTestKernel()
        runtimeInstance := newTestRuntime()

        registry := NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{
            accesscontrol.NewExactRule("/public", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
            accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
        }))

        deniedCount := 0
        kernel.EventDispatcher().AddListener(
            securitycontract.EventSecurityAuthorizationDenied,
            func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                deniedCount++
                return nil
            },
            eventcontract.ListenerConfig{},
        )

        RegisterKernelAccessControlListener(kernel, registry)

        request := newSecurityTestRequest("GET", path, nil, runtimeInstance)
        requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

        _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
        if nil != err {
            t.Fatalf("unexpected error for %q: %v", path, err)
        }

        if denied != (1 == deniedCount) {
            t.Fatalf("expected %q to be denied: %v, got %d denials", path, denied, deniedCount)
        }

        if denied != (nil != requestEvent.Refusal()) {
            t.Fatalf("expected %q to carry a refusal: %v", path, denied)
        }
    }
}

func TestAccessControlListener_ReadsAnEncodedSeparatorTheEscapedPathWouldRespell(t *testing.T) {
    for path, denied := range map[string]bool{
        "/admin/users":     true,
        "/admin%2Fusers":   false,
        "/admin%2Fusers{":  false,
        "/admin%2Fusers|x": false,
    } {
        kernel := newTestKernel()
        runtimeInstance := newTestRuntime()

        registry := NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{
            accesscontrol.NewSegmentPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
        }))

        deniedCount := 0
        kernel.EventDispatcher().AddListener(
            securitycontract.EventSecurityAuthorizationDenied,
            func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                deniedCount++
                return nil
            },
            eventcontract.ListenerConfig{},
        )

        RegisterKernelAccessControlListener(kernel, registry)

        request := newSecurityTestRequest("GET", path, nil, runtimeInstance)
        requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

        _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
        if nil != err {
            t.Fatalf("unexpected error for %q: %v", path, err)
        }

        if denied != (1 == deniedCount) {
            t.Fatalf("expected %q to be denied: %v, got %d denials", path, denied, deniedCount)
        }
    }
}

func TestAccessControlListener_WhenSecurityContextHasNilToken_EmitsAuthorizationDeniedAndSets401(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        EntryPointSource:            SourceFirewall,
    })

    registry := NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}))

    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, nil))

    deniedCount := 0
    deniedReason := ""
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++

            deniedEvent, isDeniedEvent := eventValue.Payload().(*AuthorizationDeniedEvent)
            if false == isDeniedEvent {
                t.Fatalf("expected an authorization denied event, got %T", eventValue.Payload())
            }

            melodyErr, isMelodyErr := deniedEvent.Err().(*exception.Error)
            if false == isMelodyErr {
                t.Fatalf("expected the refusal to carry its reason, got %T", deniedEvent.Err())
            }

            deniedReason, _ = melodyErr.Context()["reason"].(string)

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(
        runtimeInstance,
        "kernel.request",
        requestEvent,
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != deniedCount {
        t.Fatalf("expected one authorization denied event")
    }

    if "missing_token" != deniedReason {
        t.Fatalf("expected the nil-token branch to answer, got reason %q", deniedReason)
    }

    if httpException := exception.AsHttpException(requestEvent.Refusal()); nil == httpException || 401 != httpException.StatusCode() {
        t.Fatalf("expected a 401 refusal, got %v", requestEvent.Refusal())
    }

    if nil != requestEvent.Response() {
        t.Fatalf("expected the refusal to leave the rendering to the kernel, got a response")
    }
}

func TestAccessControlListener_WhenTokenNotAuthenticated_UsesEntryPointResponse(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    entryPoint := &accessControlListenerTestEntryPoint{
        response: httpPkg.JsonErrorResponse(401, "unauthorized"),
        err:      nil,
    }

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        EntryPoint:                  entryPoint,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        EntryPointSource:            SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)

    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(
        runtimeInstance,
        "kernel.request",
        requestEvent,
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != entryPoint.calls {
        t.Fatalf("expected entry point to be called once")
    }
    if nil == requestEvent.Response() {
        t.Fatalf("expected response to be set")
    }
}

func TestAccessControlListener_WhenDecisionGranted_EmitsAuthorizationGranted(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}, nil))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)

    grantedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationGranted,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            grantedCount++
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(
        runtimeInstance,
        "kernel.request",
        requestEvent,
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != grantedCount {
        t.Fatalf("expected one authorization granted event")
    }
}

func TestAccessControlListener_KeepsTheRegexRuleThatDecidedOnTheSecurityContext(t *testing.T) {
    for compiledSource, expectedSource := range map[Source]Source{SourceFirewall: SourceFirewall, SourceMerged: SourceMerged, "": SourceFirewall} {
        kernel := newTestKernel()
        runtimeInstance := newTestRuntime()

        firewall := NewCompiledFirewall(CompiledFirewallConfig{
            TokenSource:                 &doorTokenSource{},
            Name:                        "main",
            Matcher:                     NewPathPrefixMatcher("/"),
            MatcherDescription:          "m",
            AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRegexRule("^/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
            AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
            LoginPath:                   "/admin/login",
            LoginHandler:                &doorLoginHandler{},
            LogoutPath:                  "/admin/logout",
            LogoutHandler:               &doorLogoutHandler{},
            RoleHierarchySource:         SourceFirewall,
            AccessDecisionManagerSource: SourceFirewall,
            AccessControlSource:         compiledSource,
        })

        securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}, nil))
        SecurityContextSetOnRuntime(runtimeInstance, securityContext)

        registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)

        RegisterKernelAccessControlListener(kernel, registry)

        request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
        requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

        _, err := kernel.EventDispatcher().DispatchName(
            runtimeInstance,
            "kernel.request",
            requestEvent,
        )
        if nil != err {
            t.Fatalf("unexpected error: %v", err)
        }

        matchedRule := securityContext.MatchedRule()
        if nil == matchedRule {
            t.Fatalf("expected the rule that decided to be kept on the security context")
        }
        if "^/admin" != matchedRule.Pattern() || accesscontrol.MatchingRegex != matchedRule.Matching() {
            t.Fatalf("unexpected record: pattern %q, mode %s", matchedRule.Pattern(), matchedRule.Matching())
        }
        if expectedSource != matchedRule.Source() || "main" != matchedRule.Firewall() || 0 != matchedRule.RuleIndex() {
            t.Fatalf("unexpected record metadata: source %v, firewall %q, index %d", matchedRule.Source(), matchedRule.Firewall(), matchedRule.RuleIndex())
        }
    }
}

func TestAccessControlListener_WhenDecisionDenied_EmitsAuthorizationDeniedAndRefuses(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: exception.Forbidden("denied")},
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)

    deniedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(
        runtimeInstance,
        "kernel.request",
        requestEvent,
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != deniedCount {
        t.Fatalf("expected one authorization denied event")
    }
    if nil == requestEvent.Refusal() {
        t.Fatalf("expected the denial raised as a refusal")
    }
}

func runDeniedByTheJsonAccessDeniedHandler(t *testing.T, deniedListenerErr error) (*httpPkg.KernelRequestEvent, error, int, bool) {
    t.Helper()

    return runDeniedBy(t, NewJsonAccessDeniedHandler(), deniedListenerErr)
}

type typedNilErrorDeniedHandler struct{}

func (instance *typedNilErrorDeniedHandler) Handle(runtimeInstance containercontract.Runtime, request httpcontract.Request, decisionErr error) (httpcontract.Response, error) {
    var failure *exception.Error

    return httpPkg.TextResponse(nethttp.StatusForbidden, "denied by the handler"), failure
}

func TestAccessControlListener_ATypedNilErrorOfTheDeniedHandlerIsNoError(t *testing.T) {
    requestEvent, err, deniedCount, _ := runDeniedBy(t, &typedNilErrorDeniedHandler{}, nil)
    if nil != err || 1 != deniedCount || nil == requestEvent.Response() || nethttp.StatusForbidden != requestEvent.Response().StatusCode() {
        t.Fatalf("expected the handler's 403 served, got %v and %v", requestEvent.Response(), err)
    }
}

func runDeniedBy(t *testing.T, deniedHandler securitycontract.AccessDeniedHandler, deniedListenerErr error) (*httpPkg.KernelRequestEvent, error, int, bool) {
    t.Helper()

    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, []securitycontract.Voter{NewRoleVoter(RoleVoterConfig{})}, AccessDecisionManagerConfig{}),
        AccessDeniedHandler:         deniedHandler,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        AccessDeniedHandlerSource:   SourceFirewall,
    })

    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil)))

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    deniedCount := 0
    respondedBeforeTheDenial := false
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++
            respondedBeforeTheDenial = nil != requestEvent.Response()

            return deniedListenerErr
        },
        eventcontract.ListenerConfig{},
    )

    RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)

    return requestEvent, err, deniedCount, respondedBeforeTheDenial
}

func TestAccessControlListener_ARoleDenialTheAccessDeniedHandlerAnswersIsStillDispatched(t *testing.T) {
    requestEvent, err, deniedCount, respondedBeforeTheDenial := runDeniedByTheJsonAccessDeniedHandler(t, nil)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != deniedCount || true == respondedBeforeTheDenial {
        t.Fatalf("expected one authorization denied event ahead of the handler's response, got %d, responded before: %v", deniedCount, respondedBeforeTheDenial)
    }

    if nil == requestEvent.Response() || nethttp.StatusForbidden != requestEvent.Response().StatusCode() {
        t.Fatalf("expected the handler's 403 served, got %v", requestEvent.Response())
    }
}

func TestAccessControlListener_AFailedDeniedDispatchDropsTheHandlersResponse(t *testing.T) {
    listenerErr := errors.New("audit listener failed")

    requestEvent, err, deniedCount, _ := runDeniedByTheJsonAccessDeniedHandler(t, listenerErr)
    if false == errors.Is(err, listenerErr) || 1 != deniedCount {
        t.Fatalf("expected the denied listener's error after one dispatch, got %v after %d", err, deniedCount)
    }

    if nil != requestEvent.Response() {
        t.Fatalf("expected the handler's response not served, got %v", requestEvent.Response())
    }
}

func TestAccessControlListener_WhenEntryPointReturnsNoResponse_FailsClosed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    entryPoint := &accessControlListenerTestEntryPoint{
        response: nil,
        err:      nil,
    }

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        EntryPoint:                  entryPoint,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        EntryPointSource:            SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if httpException := exception.AsHttpException(requestEvent.Refusal()); nil == httpException || 401 != httpException.StatusCode() || "entry_point_answered_nothing" != httpException.Context()["reason"] {
        t.Fatalf("expected a 401 refusal when the entry point answered none, got %v (the request would reach its handler unauthorized)", requestEvent.Refusal())
    }
}

func TestAccessControlListener_WhenTheEntryPointAnswersATypedNilResponse_FailsClosed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    entryPoint := &accessControlListenerTestEntryPoint{
        response: (*httpPkg.Response)(nil),
        err:      nil,
    }

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        EntryPoint:                  entryPoint,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        EntryPointSource:            SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if httpException := exception.AsHttpException(requestEvent.Refusal()); nil == httpException || 401 != httpException.StatusCode() {
        t.Fatalf("expected the typed-nil entry point response to fail closed with a 401 refusal, got %v", requestEvent.Refusal())
    }
}

func TestAccessControlListener_ATypedNilErrorOfTheEntryPointIsNoError(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    entryPoint := &accessControlListenerTestEntryPoint{
        response: httpPkg.TextResponse(nethttp.StatusTeapot, "sign in"),
        err:      (*exception.Error)(nil),
    }

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        EntryPoint:                  entryPoint,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        EntryPointSource:            SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Response() || nethttp.StatusTeapot != requestEvent.Response().StatusCode() {
        t.Fatalf("expected the entry point's answer served, got %v and %v", requestEvent.Response(), requestEvent.Refusal())
    }
}

func TestAccessControlListener_ADeniedHandlerAnsweringATypedNilIsRefusedNotServed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: exception.Forbidden("denied")},
        AccessDeniedHandler:         &accessControlListenerTestAccessDeniedHandler{response: (*httpPkg.Response)(nil), err: nil},
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        AccessDeniedHandlerSource:   SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Refusal() {
        t.Fatalf("expected the typed-nil handler answer to be refused, got no decision (the denied request would be served)")
    }
}

func TestAccessControlListener_AMissingDecisionManagerIsRefused(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: exception.Forbidden("denied")},
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Refusal() {
        t.Fatalf("expected a refusal for the missing decision manager, got no decision")
    }
}

func TestAccessControlListener_ATypedNilRequestIsLeftAlone(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    registry := NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}))

    RegisterKernelAccessControlListener(kernel, registry)

    var unassignedRequest *httpPkg.Request

    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, unassignedRequest)

    _, err := kernel.EventDispatcher().DispatchName(
        runtimeInstance,
        "kernel.request",
        requestEvent,
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil != requestEvent.Response() {
        t.Fatalf("expected no response for a request the listener cannot read")
    }
}

func TestAccessControlListener_TheDecisionIsDecideAllOverTheWholeAttributeSet(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    decisionManager := &accessControlListenerTestAccessDecisionManager{
        decideAllErr: exception.Forbidden("access denied"),
        decideAnyErr: nil,
    }

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN", "ROLE_AUDITOR"}})}),
        AccessDecisionManager:       decisionManager,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
    })

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}, nil))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)

    grantedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationGranted,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            grantedCount++
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    if _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "DecideAll" != decisionManager.calledMethod {
        t.Fatalf("expected the listener to ask for every attribute, got %q", decisionManager.calledMethod)
    }

    if 2 != len(decisionManager.calledAttributes) {
        t.Fatalf("expected the rule's whole attribute set to reach the decision, got %v", decisionManager.calledAttributes)
    }

    if 0 != grantedCount {
        t.Fatalf("expected the refusal of the all-decision to stand, not the acceptance of the any-decision")
    }
}

func TestRegisterKernelAccessControlListener_RegistersTheListenerRequiredInOneCall(t *testing.T) {
    kernel := newTestKernel()

    RegisterKernelAccessControlListener(
        kernel,
        NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})})),
    )

    for _, registeredEvent := range kernel.EventDispatcher().RegisteredEvents() {
        if kernelcontract.EventKernelRequest != registeredEvent.EventName {
            continue
        }

        if 1 != len(registeredEvent.Listeners) || false == registeredEvent.Listeners[0].Config.Failure.Required || KernelAccessControlListenerPriority != registeredEvent.Listeners[0].Config.Priority {
            t.Fatalf("expected one required listener at the access control priority, got %+v", registeredEvent.Listeners)
        }

        return
    }

    t.Fatalf("expected the access control listener on kernel.request")
}

type accessControlListenerTestPanickingMatcher struct{}

func (instance *accessControlListenerTestPanickingMatcher) Matches(request httpcontract.Request) bool {
    panic("the matcher broke")
}

func TestRegisterKernelSecurityResolutionListener_ItsFailureEndsTheDispatch(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               "main",
        Matcher:            &accessControlListenerTestPanickingMatcher{},
        MatcherDescription: "matcher:panicking",
        LoginPath:          "/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/logout",
        LogoutHandler:      &doorLogoutHandler{},
    })
    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)

    RegisterKernelSecurityResolutionListener(kernel, registry)
    RegisterKernelAccessControlListener(kernel, registry)

    behindRan := false
    kernel.EventDispatcher().AddListener(
        kernelcontract.EventKernelRequest,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            behindRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 30},
    )

    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, kernelcontract.EventKernelRequest, requestEvent)

    if true == behindRan {
        t.Fatalf("expected no listener behind the failing security resolution to run")
    }

    if _, isRefusal := err.(*event.RequiredListenerSkippedError); false == isRefusal {
        t.Fatalf("expected the access control listener's refusal, got %T (%v)", err, err)
    }
}

func TestAccessControlListener_AFailedDeniedHandlerKeepsItsErrorBesideTheDecision(t *testing.T) {
    runtimeInstance := newTestRuntime()

    handlerErr := errors.New("denied page renderer down")

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, []securitycontract.Voter{NewRoleVoter(RoleVoterConfig{})}, AccessDecisionManagerConfig{}),
        AccessDeniedHandler:         &accessControlListenerTestAccessDeniedHandler{response: nil, err: handlerErr},
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
        AccessDeniedHandlerSource:   SourceFirewall,
    })

    kernel := newTestKernel()

    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil)))
    RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))

    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))
    if _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil != dispatchErr {
        t.Fatalf("unexpected error: %v", dispatchErr)
    }

    if false == errors.Is(requestEvent.Refusal(), handlerErr) {
        t.Fatalf("expected the handler's own error kept beside the decision, got %v", requestEvent.Refusal())
    }

    if httpException := exception.AsHttpException(requestEvent.Refusal()); nil == httpException || 403 != httpException.StatusCode() {
        t.Fatalf("expected the denial still a 403, got %v", requestEvent.Refusal())
    }
}

func newRefusalSiteFirewall(config CompiledFirewallConfig) *CompiledFirewall {
    config.Name = "main"
    config.Matcher = NewPathPrefixMatcher("/")
    config.MatcherDescription = "m"
    config.RoleHierarchySource = SourceFirewall
    config.AccessDecisionManagerSource = SourceFirewall
    config.AccessControlSource = SourceFirewall
    if nil == config.TokenSource {
        config.TokenSource = &doorTokenSource{}
    }

    return NewCompiledFirewall(config)
}

func TestSecurityRefusals_ReachAnApplicationListenerAndKeepTheirStatus(t *testing.T) {
    failure := exception.Conflict("the site's own failure")
    authenticated := &resolutionListenerTestTokenSource{resolveToken: NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil)}
    anonymous := &resolutionListenerTestTokenSource{resolveToken: NewAnonymousToken()}

    for name, testCase := range map[string]struct {
        firewall       *CompiledFirewall
        expectedErr    error
        expectedStatus int
    }{
        "firewall check": {
            firewall:       newRefusalSiteFirewall(CompiledFirewallConfig{Rules: []securitycontract.Rule{&resolutionListenerTestRule{err: failure}}, TokenSource: anonymous}),
            expectedErr:    failure,
            expectedStatus: nethttp.StatusConflict,
        },
        "token source": {
            firewall:       newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: &resolutionListenerTestTokenSource{resolveErr: failure}}),
            expectedErr:    failure,
            expectedStatus: nethttp.StatusConflict,
        },
        "entry point start": {
            firewall:       newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: anonymous, AccessControl: newRefusalSiteAccessControl(), EntryPoint: &accessControlListenerTestEntryPoint{err: failure}}),
            expectedErr:    failure,
            expectedStatus: nethttp.StatusConflict,
        },
        "entry point silent": {
            firewall:       newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: anonymous, AccessControl: newRefusalSiteAccessControl()}),
            expectedStatus: nethttp.StatusUnauthorized,
        },
        "missing decision manager": {
            firewall:       newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: authenticated, AccessControl: newRefusalSiteAccessControl()}),
            expectedStatus: nethttp.StatusInternalServerError,
        },
        "decision": {
            firewall:       newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: authenticated, AccessControl: newRefusalSiteAccessControl(), AccessDecisionManager: &accessControlListenerTestAccessDecisionManager{decideAllErr: failure}}),
            expectedErr:    failure,
            expectedStatus: nethttp.StatusConflict,
        },
    } {
        t.Run(name, func(t *testing.T) {
            newRegisteredKernel := func() *testKernel {
                kernel := newTestKernel()
                registry := NewCompiledConfiguration([]*CompiledFirewall{testCase.firewall}, nil)
                RegisterKernelSecurityResolutionListener(kernel, registry)
                RegisterKernelAccessControlListener(kernel, registry)

                return kernel
            }

            unanswered := serveSecurityRequest(t, newRegisteredKernel(), "/admin")
            if testCase.expectedStatus != unanswered.Code {
                t.Fatalf("expected %d with no application listener, got %d: %s", testCase.expectedStatus, unanswered.Code, unanswered.Body.String())
            }

            kernel := newRegisteredKernel()

            var observedErr error
            kernel.EventDispatcher().AddListener(
                kernelcontract.EventKernelException,
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    exceptionEvent := eventValue.Payload().(*httpPkg.KernelExceptionEvent)
                    observedErr = exceptionEvent.Err()
                    exceptionEvent.SetResponse(httpPkg.TextResponse(nethttp.StatusTeapot, "application body"))

                    return nil
                },
                eventcontract.ListenerConfig{},
            )

            answered := serveSecurityRequest(t, kernel, "/admin")
            if nethttp.StatusTeapot != answered.Code || "application body" != answered.Body.String() {
                t.Fatalf("expected the application's answer, got %d: %s", answered.Code, answered.Body.String())
            }

            if nil == observedErr {
                t.Fatalf("expected the listener to see the refusal")
            }

            if nil != testCase.expectedErr && false == errors.Is(observedErr, testCase.expectedErr) {
                t.Fatalf("expected the site's own failure, got %v", observedErr)
            }
        })
    }
}

func TestAccessControlListener_AnAnonymousRefusalReachesAnApplicationListener(t *testing.T) {
    kernel := newTestKernel()
    RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration(nil, newRefusalSiteAccessControl()))

    var observedErr error
    kernel.EventDispatcher().AddListener(
        kernelcontract.EventKernelException,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            observedErr = eventValue.Payload().(*httpPkg.KernelExceptionEvent).Err()

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    recorder := serveSecurityRequest(t, kernel, "/admin")

    if nethttp.StatusUnauthorized != recorder.Code {
        t.Fatalf("expected the 401, got %d", recorder.Code)
    }

    if httpException := exception.AsHttpException(observedErr); nil == httpException || "missing_security_context" != httpException.Context()["reason"] {
        t.Fatalf("expected the listener to see the refusal with its reason, got %v", observedErr)
    }
}

func TestAccessControlListener_StandsAsideAfterAResolutionRefusal(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    decisionManager := &accessControlListenerTestAccessDecisionManager{}

    registry := NewCompiledConfiguration([]*CompiledFirewall{
        newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: &resolutionListenerTestTokenSource{resolveErr: errors.New("token backend down")}, AccessControl: newRefusalSiteAccessControl(), AccessDecisionManager: decisionManager}),
    }, nil)
    RegisterKernelSecurityResolutionListener(kernel, registry)
    RegisterKernelAccessControlListener(kernel, registry)

    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))
    if _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, kernelcontract.EventKernelRequest, requestEvent); nil != dispatchErr {
        t.Fatalf("expected no required-listener refusal, got %v", dispatchErr)
    }

    if "" != decisionManager.calledMethod {
        t.Fatalf("expected the decision manager not consulted on a refused request, got %q", decisionManager.calledMethod)
    }

    if nil == requestEvent.Refusal() {
        t.Fatalf("expected the resolution refusal to stand")
    }
}

func TestSecurityListeners_DoNotRunOnAnEarlierRefusal(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    registry := NewCompiledConfiguration([]*CompiledFirewall{
        newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: &resolutionListenerTestTokenSource{resolveErr: errors.New("token backend down")}}),
    }, newRefusalSiteAccessControl())
    RegisterKernelSecurityResolutionListener(kernel, registry)
    RegisterKernelAccessControlListener(kernel, registry)

    deniedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    earlier := exception.Forbidden("refused earlier")

    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))
    requestEvent.Refuse(earlier)

    _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, kernelcontract.EventKernelRequest, requestEvent)

    var skipped *event.RequiredListenerSkippedError
    if false == errors.As(dispatchErr, &skipped) {
        t.Fatalf("expected access control reported skipped, got %v", dispatchErr)
    }

    if _, exists := SecurityContextFromRuntime(runtimeInstance); true == exists {
        t.Fatalf("expected the resolution listener not to run, it published a security context")
    }

    if 0 != deniedCount {
        t.Fatalf("expected access control not to run, it denied %d times", deniedCount)
    }

    if earlier != requestEvent.Refusal() {
        t.Fatalf("expected the earlier refusal to stand, got %v", requestEvent.Refusal())
    }
}

func TestAccessControlListener_AResponseBesideAFirewallAnswerersErrorIsClosed(t *testing.T) {
    newResponse := func(body *closeCountingBody) httpcontract.Response {
        response := httpPkg.EmptyResponse(nethttp.StatusTeapot)
        response.SetBodyReader(body)

        return response
    }

    entryPointBody := &closeCountingBody{}
    deniedHandlerBody := &closeCountingBody{}

    for name, testCase := range map[string]struct {
        firewall *CompiledFirewall
        token    securitycontract.Token
        body     *closeCountingBody
    }{
        "entry point": {
            firewall: newRefusalSiteFirewall(CompiledFirewallConfig{AccessControl: newRefusalSiteAccessControl(), EntryPoint: &accessControlListenerTestEntryPoint{response: newResponse(entryPointBody), err: errors.New("start failed")}}),
            token:    NewAnonymousToken(),
            body:     entryPointBody,
        },
        "denied handler": {
            firewall: newRefusalSiteFirewall(CompiledFirewallConfig{AccessControl: newRefusalSiteAccessControl(), AccessDecisionManager: &accessControlListenerTestAccessDecisionManager{decideAllErr: exception.Forbidden("denied")}, AccessDeniedHandler: &accessControlListenerTestAccessDeniedHandler{response: newResponse(deniedHandlerBody), err: errors.New("handler failed")}, AccessDeniedHandlerSource: SourceFirewall}),
            token:    NewAuthenticatedToken("user", []string{"ROLE_USER"}, nil),
            body:     deniedHandlerBody,
        },
    } {
        kernel := newTestKernel()
        runtimeInstance := newTestRuntime()

        SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(testCase.firewall, testCase.token))
        RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration([]*CompiledFirewall{testCase.firewall}, nil))

        requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))
        if _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, kernelcontract.EventKernelRequest, requestEvent); nil != dispatchErr {
            t.Fatalf("%s: unexpected dispatch error: %v", name, dispatchErr)
        }

        if 1 != testCase.body.closed {
            t.Fatalf("%s: expected the discarded body closed once, got %d", name, testCase.body.closed)
        }

        if nil == requestEvent.Refusal() {
            t.Fatalf("%s: expected the refusal to stand", name)
        }
    }
}

type unavailableRouteFixture struct {
    kernel          *testKernel
    entryPoint      *accessControlListenerTestEntryPoint
    decisionManager *accessControlListenerTestAccessDecisionManager
    logger          *recordingLogger
    deniedReasons   []string
    deniedCauses    []error
    grantedCount    int
    observedErr     error
}

func newUnavailableRouteFixture(token securitycontract.Token, retryAfter bound.Duration) *unavailableRouteFixture {
    return newUnavailableRouteFixtureOver(&resolutionListenerTestTokenSource{resolveToken: token}, retryAfter)
}

func (instance *unavailableRouteFixture) serve(t *testing.T, path string) (*httptest.ResponseRecorder, bool, bool) {
    t.Helper()

    handled := false
    handlerSawUnavailable := false
    recorder := serveSecurityRequestThrough(
        t,
        instance.kernel,
        path,
        instance.logger,
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            handled = true
            if securityContext, exists := SecurityContextFromRuntime(runtimeInstance); true == exists {
                _, handlerSawUnavailable = AuthenticationUnavailableCause(securityContext.Token())
            }

            return httpPkg.TextResponse(nethttp.StatusOK, "served"), nil
        },
    )

    return recorder, handled, handlerSawUnavailable
}

var unavailableRouteStoreErr = errors.New("redis is down")

func newMarkedUnavailableToken() *UnavailableToken {
    return NewUnavailableToken(exception.MarkInfrastructureFailure(unavailableRouteStoreErr))
}

func TestAccessControlListener_TheFirewallRefusalKeepsTheFirewallDelayOverTheKernels(t *testing.T) {
    for name, testCase := range map[string]struct {
        retryAfter bound.Duration
        expected   string
    }{
        "the firewall's default": {retryAfter: bound.Duration{}, expected: "5"},
        "the firewall's own":     {retryAfter: bound.Of(9 * time.Second), expected: "9"},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newUnavailableRouteFixture(newMarkedUnavailableToken(), testCase.retryAfter)
            fixture.kernel.httpKernel = httpPkg.NewKernel(fixture.kernel.httpRouter, httpPkg.KernelConfig{UnavailableRetryAfter: bound.Of(13 * time.Second)})

            recorder, _, _ := fixture.serve(t, "/admin")

            if nethttp.StatusServiceUnavailable != recorder.Code || testCase.expected != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected 503 with the firewall's Retry-After %s, not the kernel's 13, got %d %q", testCase.expected, recorder.Code, recorder.Header().Get("Retry-After"))
            }
        })
    }
}

func TestAccessControlListener_AnUnavailableTokenOnAProtectedRouteIsRefusedWith503AndRetryAfter(t *testing.T) {
    for name, testCase := range map[string]struct {
        retryAfter bound.Duration
        expected   string
    }{
        "the default":  {retryAfter: bound.Duration{}, expected: "5"},
        "the firewall": {retryAfter: bound.Of(9 * time.Second), expected: "9"},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newUnavailableRouteFixture(newMarkedUnavailableToken(), testCase.retryAfter)

            recorder, handled, _ := fixture.serve(t, "/admin")

            if nethttp.StatusServiceUnavailable != recorder.Code || testCase.expected != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected 503 with Retry-After %s, got %d %q: %s", testCase.expected, recorder.Code, recorder.Header().Get("Retry-After"), recorder.Body.String())
            }

            if true == handled || 0 != fixture.entryPoint.calls || "" != fixture.decisionManager.calledMethod {
                t.Fatalf("expected neither the handler, the entry point nor the decision manager, got handled=%v entry=%d decision=%q", handled, fixture.entryPoint.calls, fixture.decisionManager.calledMethod)
            }

            if 1 != len(fixture.deniedReasons) || "authentication_unavailable" != fixture.deniedReasons[0] {
                t.Fatalf("expected one denial with reason authentication_unavailable, got %v", fixture.deniedReasons)
            }

            if false == errors.Is(fixture.observedErr, ErrAuthenticationUnavailable) || false == errors.Is(fixture.observedErr, unavailableRouteStoreErr) {
                t.Fatalf("expected the refusal to carry ErrAuthenticationUnavailable and the cause, got %v", fixture.observedErr)
            }

            refusal := exception.AsHttpException(fixture.observedErr)
            if nil == refusal || "service unavailable" != refusal.Message() || "authentication_unavailable" != refusal.Context()["reason"] || "main" != refusal.Context()["firewallName"] {
                t.Fatalf("expected the refusal's message, reason and firewall, got %v", refusal)
            }

            if 1 != len(fixture.deniedCauses) || false == errors.Is(fixture.deniedCauses[0], unavailableRouteStoreErr) || false == errors.Is(fixture.deniedCauses[0], ErrAuthenticationUnavailable) {
                t.Fatalf("expected the denial to carry ErrAuthenticationUnavailable and the cause, got %v", fixture.deniedCauses)
            }

            errorRecords := fixture.logger.recordsAtLevel(loggingcontract.LevelError)
            if 1 != len(errorRecords) || 0 != len(fixture.logger.recordsAtLevel(loggingcontract.LevelWarning)) {
                t.Fatalf("expected exactly one Error record and no Warning for the request, got %v", fixture.logger.records)
            }

            if "main" != errorRecords[0].context["firewallName"] || "test" != errorRecords[0].context["tokenSourceName"] || "GET" != errorRecords[0].context["method"] || "/admin" != errorRecords[0].context["path"] {
                t.Fatalf("expected the record to name the firewall, the source, the method and the path, got %v", errorRecords[0].context)
            }
        })
    }
}

func TestAccessControlListener_AnUnavailableTokenOnAPublicRouteIsServed(t *testing.T) {
    for _, path := range []string{"/public", "/elsewhere"} {
        t.Run(path, func(t *testing.T) {
            fixture := newUnavailableRouteFixture(newMarkedUnavailableToken(), bound.Duration{})

            recorder, handled, handlerSawUnavailable := fixture.serve(t, path)

            if nethttp.StatusOK != recorder.Code || false == handled || "" != recorder.Header().Get("Retry-After") {
                t.Fatalf("expected the route served, got %d handled=%v: %s", recorder.Code, handled, recorder.Body.String())
            }

            if false == handlerSawUnavailable {
                t.Fatal("expected the handler to read the unavailable token")
            }

            if 0 != len(fixture.deniedReasons) {
                t.Fatalf("expected no denial, got %v", fixture.deniedReasons)
            }

            if "/public" == path && 1 != fixture.grantedCount {
                t.Fatalf("expected the public rule granted once, got %d", fixture.grantedCount)
            }
        })
    }
}

type unavailableButAuthenticatedToken struct {
    *AuthenticatedToken
}

func (instance *unavailableButAuthenticatedToken) AuthenticationUnavailableCause() error {
    return exception.MarkInfrastructureFailure(errors.New("redis is down"))
}

func TestAccessControlListener_ATokenBothUnavailableAndAuthenticatedIsRefused(t *testing.T) {
    fixture := newUnavailableRouteFixture(&unavailableButAuthenticatedToken{AuthenticatedToken: NewAuthenticatedToken("admin", []string{"ROLE_ADMIN"}, nil)}, bound.Duration{})

    recorder, handled, _ := fixture.serve(t, "/admin")

    if nethttp.StatusServiceUnavailable != recorder.Code || "5" != recorder.Header().Get("Retry-After") || true == handled || "" != fixture.decisionManager.calledMethod {
        t.Fatalf("expected 503 with Retry-After 5 before the decision, got %d %q handled=%v decision=%q", recorder.Code, recorder.Header().Get("Retry-After"), handled, fixture.decisionManager.calledMethod)
    }

    if 1 != len(fixture.logger.recordsAtLevel(loggingcontract.LevelError)) {
        t.Fatalf("expected the one Error record for a token of the application's own type, got %v", fixture.logger.records)
    }
}

func TestAccessControlListener_AnAnonymousTokenKeepsItsEntryPoint(t *testing.T) {
    fixture := newUnavailableRouteFixture(NewAnonymousToken(), bound.Duration{})

    recorder, _, _ := fixture.serve(t, "/admin")

    if nethttp.StatusUnauthorized != recorder.Code || "sign in" != recorder.Body.String() || 1 != fixture.entryPoint.calls || "" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected the entry point's 401 without Retry-After, got %d %q entry=%d: %s", recorder.Code, recorder.Header().Get("Retry-After"), fixture.entryPoint.calls, recorder.Body.String())
    }

    if 1 != len(fixture.deniedReasons) || "token_not_authenticated" != fixture.deniedReasons[0] {
        t.Fatalf("expected the not-authenticated denial, got %v", fixture.deniedReasons)
    }
}

type decisionOutageFixture struct {
    *unavailableRouteFixture
    deniedHandler *accessControlListenerTestAccessDeniedHandler
}

func newDecisionOutageFixture(decisionManager securitycontract.AccessDecisionManager, retryAfter bound.Duration) *decisionOutageFixture {
    fixture := &decisionOutageFixture{
        unavailableRouteFixture: &unavailableRouteFixture{
            kernel: newTestKernel(),
            logger: &recordingLogger{},
        },
        deniedHandler: &accessControlListenerTestAccessDeniedHandler{response: httpPkg.TextResponse(nethttp.StatusForbidden, "denied by the handler")},
    }

    firewall := newRefusalSiteFirewall(CompiledFirewallConfig{
        TokenSource:               &resolutionListenerTestTokenSource{resolveToken: NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}, nil)},
        AccessControl:             newRefusalSiteAccessControl(),
        AccessDecisionManager:     decisionManager,
        AccessDeniedHandler:       fixture.deniedHandler,
        AccessDeniedHandlerSource: SourceFirewall,
        UnavailableRetryAfter:     retryAfter,
    })

    registry := NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
    RegisterKernelSecurityResolutionListener(fixture.kernel, registry)
    RegisterKernelAccessControlListener(fixture.kernel, registry)

    dispatcher := fixture.kernel.EventDispatcher()
    dispatcher.AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            deniedErr := eventValue.Payload().(*AuthorizationDeniedEvent).Err()
            reason, _ := exception.LogContext(deniedErr, exception.LogContextOptions{})["reason"].(string)
            fixture.deniedReasons = append(fixture.deniedReasons, reason)
            fixture.deniedCauses = append(fixture.deniedCauses, deniedErr)

            return nil
        },
        eventcontract.ListenerConfig{},
    )
    dispatcher.AddListener(
        kernelcontract.EventKernelException,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            fixture.observedErr = eventValue.Payload().(*httpPkg.KernelExceptionEvent).Err()

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )

    return fixture
}

func TestAccessControlListener_AVotersOutageIsRefusedWith503AndTheFirewallDelay(t *testing.T) {
    decisionManager := NewAccessDecisionManager(
        securitycontract.DecisionStrategyAffirmative,
        []securitycontract.Voter{
            NewRoleVoter(RoleVoterConfig{}),
            &fallibleTestVoter{attribute: "ROLE_ADMIN", err: decisionStoreErr},
        },
        AccessDecisionManagerConfig{},
    )
    fixture := newDecisionOutageFixture(decisionManager, bound.Of(9*time.Second))

    recorder, handled, _ := fixture.serve(t, "/admin")

    if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") || true == handled {
        t.Fatalf("expected 503 with Retry-After 9 and the route not served, got %d %q handled=%v: %s", recorder.Code, recorder.Header().Get("Retry-After"), handled, recorder.Body.String())
    }

    if 0 != fixture.deniedHandler.calls {
        t.Fatalf("expected the access denied handler not consulted, got %d calls", fixture.deniedHandler.calls)
    }

    if 1 != len(fixture.deniedReasons) || "authorization_unavailable" != fixture.deniedReasons[0] {
        t.Fatalf("expected one denial with reason authorization_unavailable, got %v", fixture.deniedReasons)
    }

    if false == errors.Is(fixture.deniedCauses[0], ErrAuthorizationUnavailable) || false == errors.Is(fixture.deniedCauses[0], decisionStoreErr) {
        t.Fatalf("expected the denial to carry ErrAuthorizationUnavailable and the cause, got %v", fixture.deniedCauses[0])
    }

    if false == errors.Is(fixture.observedErr, ErrAuthorizationUnavailable) || false == errors.Is(fixture.observedErr, decisionStoreErr) || true == errors.Is(fixture.observedErr, ErrAuthenticationUnavailable) {
        t.Fatalf("expected the refusal to carry ErrAuthorizationUnavailable and the cause only, got %v", fixture.observedErr)
    }

    refusal := exception.AsHttpException(fixture.observedErr)
    if nil == refusal || "authorization_unavailable" != refusal.Context()["reason"] || "main" != refusal.Context()["firewallName"] {
        t.Fatalf("expected the refusal's reason and firewall, got %v", refusal)
    }

    errorRecords := fixture.logger.recordsAtLevel(loggingcontract.LevelError)
    if 1 != len(errorRecords) {
        t.Fatalf("expected exactly one Error record, got %v", fixture.logger.records)
    }

    if "main" != errorRecords[0].context["firewallName"] || "GET" != errorRecords[0].context["method"] || "/admin" != errorRecords[0].context["path"] {
        t.Fatalf("expected the record to name the firewall, the method and the path, got %v", errorRecords[0].context)
    }
}

func TestAccessControlListener_AMarkedDecisionErrorAlreadyFiledIsNotFiledAgain(t *testing.T) {
    alreadyFiled := exception.NewError("the policy store is down", nil, nil)
    _ = exception.MarkLogged(alreadyFiled)

    fixture := newDecisionOutageFixture(&accessControlListenerTestAccessDecisionManager{decideAllErr: exception.MarkInfrastructureFailure(alreadyFiled)}, bound.Duration{})

    recorder, _, _ := fixture.serve(t, "/admin")

    if nethttp.StatusServiceUnavailable != recorder.Code || "5" != recorder.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with the default Retry-After, got %d %q", recorder.Code, recorder.Header().Get("Retry-After"))
    }

    if 0 != len(fixture.logger.recordsAtLevel(loggingcontract.LevelError)) {
        t.Fatalf("expected no second record of a filed cause, got %v", fixture.logger.records)
    }
}

func TestAccessControlListener_AnUnmarkedDecisionErrorIsRefusedAsBefore(t *testing.T) {
    for name, decisionErr := range map[string]error{
        "a refusal":                   exception.Forbidden("forbidden"),
        "a store's status under mark": exception.NewHttpError(nethttp.StatusConflict, exception.HttpErrorConfig{Message: "conflict", Cause: exception.MarkInfrastructureFailure(errors.New("down"))}),
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newDecisionOutageFixture(&accessControlListenerTestAccessDecisionManager{decideAllErr: decisionErr}, bound.Duration{})

            recorder, handled, _ := fixture.serve(t, "/admin")

            if nethttp.StatusForbidden != recorder.Code || "denied by the handler" != recorder.Body.String() || true == handled {
                t.Fatalf("expected the access denied handler's 403, got %d %q handled=%v", recorder.Code, recorder.Body.String(), handled)
            }

            if 1 != fixture.deniedHandler.calls || 1 != len(fixture.deniedReasons) || false == errors.Is(fixture.deniedCauses[0], decisionErr) {
                t.Fatalf("expected the handler consulted once and one denial event carrying the decision, got %d calls, %v", fixture.deniedHandler.calls, fixture.deniedCauses)
            }
        })
    }
}

func TestAccessControlListener_AVotersDefectIsNotServedAsTheHandlersDenial(t *testing.T) {
    defectErr := errors.New("voter returned vote result 7")
    fixture := newDecisionOutageFixture(&accessControlListenerTestAccessDecisionManager{decideAllErr: defectErr}, bound.Duration{})

    recorder, _, _ := fixture.serve(t, "/admin")

    if nethttp.StatusInternalServerError != recorder.Code || 0 != fixture.deniedHandler.calls {
        t.Fatalf("expected a 500 without consulting the access denied handler, got %d %q, %d calls", recorder.Code, recorder.Body.String(), fixture.deniedHandler.calls)
    }

    if 1 != len(fixture.deniedCauses) || false == errors.Is(fixture.deniedCauses[0], defectErr) {
        t.Fatalf("expected one denial event carrying the defect, got %v", fixture.deniedCauses)
    }
}

func TestAccessControlListener_AVotersHandMade503IsTheFirewalls503(t *testing.T) {
    decisionManager := NewAccessDecisionManager(
        securitycontract.DecisionStrategyAffirmative,
        []securitycontract.Voter{&fallibleTestVoter{attribute: "ROLE_ADMIN", err: exception.NewHttpException(nethttp.StatusServiceUnavailable, "policy store down")}},
        AccessDecisionManagerConfig{},
    )
    fixture := newDecisionOutageFixture(decisionManager, bound.Of(9*time.Second))

    recorder, _, _ := fixture.serve(t, "/admin")

    if nethttp.StatusServiceUnavailable != recorder.Code || "9" != recorder.Header().Get("Retry-After") || 0 != fixture.deniedHandler.calls {
        t.Fatalf("expected the firewall's 503 with Retry-After 9 and no handler call, got %d %q, %d calls", recorder.Code, recorder.Header().Get("Retry-After"), fixture.deniedHandler.calls)
    }
}

func TestAccessControlListener_AFailedDeniedDispatchForAnOutageIsTheListenersError(t *testing.T) {
    fixture := newDecisionOutageFixture(&accessControlListenerTestAccessDecisionManager{decideAllErr: exception.MarkInfrastructureFailure(decisionStoreErr)}, bound.Duration{})
    listenerErr := errors.New("the audit sink refused the record")
    fixture.kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return listenerErr
        },
        eventcontract.ListenerConfig{Priority: 1},
    )

    recorder, handled, _ := fixture.serve(t, "/admin")

    if nethttp.StatusInternalServerError != recorder.Code || "" != recorder.Header().Get("Retry-After") || true == handled || 0 != fixture.deniedHandler.calls {
        t.Fatalf("expected the failed dispatch answered 500, as every denial dispatch failure is, with no handler call, got %d %q handled=%v calls=%d", recorder.Code, recorder.Header().Get("Retry-After"), handled, fixture.deniedHandler.calls)
    }
}

func TestAccessControlListener_AFailedDeniedDispatchIsTheListenersErrorOnEveryDenial(t *testing.T) {
    for name, securityContextOf := range map[string]func(firewall *CompiledFirewall) *SecurityContext{
        "no security context":      func(firewall *CompiledFirewall) *SecurityContext { return nil },
        "nil token":                func(firewall *CompiledFirewall) *SecurityContext { return NewSecurityContext(firewall, nil) },
        "unavailable token":        func(firewall *CompiledFirewall) *SecurityContext { return NewSecurityContext(firewall, NewUnavailableToken(decisionStoreErr)) },
        "token not authenticated":  func(firewall *CompiledFirewall) *SecurityContext { return NewSecurityContext(firewall, NewAnonymousToken()) },
        "decision without handler": func(firewall *CompiledFirewall) *SecurityContext { return NewSecurityContext(firewall, NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil)) },
    } {
        t.Run(name, func(t *testing.T) {
            kernel := newTestKernel()
            runtimeInstance := newTestRuntime()

            firewall := NewCompiledFirewall(CompiledFirewallConfig{
                TokenSource:                 &doorTokenSource{},
                Name:                        "main",
                Matcher:                     NewPathPrefixMatcher("/"),
                MatcherDescription:          "m",
                AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
                AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: exception.Forbidden("forbidden")},
                LoginPath:                   "/admin/login",
                LoginHandler:                &doorLoginHandler{},
                LogoutPath:                  "/admin/logout",
                LogoutHandler:               &doorLogoutHandler{},
                RoleHierarchySource:         SourceFirewall,
                AccessDecisionManagerSource: SourceFirewall,
                AccessControlSource:         SourceFirewall,
                EntryPointSource:            SourceFirewall,
            })

            registry := NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}))

            if securityContext := securityContextOf(firewall); nil != securityContext {
                SecurityContextSetOnRuntime(runtimeInstance, securityContext)
            }

            listenerErr := errors.New("the audit sink refused the record")
            kernel.EventDispatcher().AddListener(
                securitycontract.EventSecurityAuthorizationDenied,
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return listenerErr
                },
                eventcontract.ListenerConfig{},
            )

            RegisterKernelAccessControlListener(kernel, registry)

            requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))

            _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
            if false == errors.Is(dispatchErr, listenerErr) {
                t.Fatalf("expected the denied listener's error, got %v", dispatchErr)
            }

            if nil != requestEvent.Refusal() || nil != requestEvent.Response() {
                t.Fatalf("expected neither a refusal nor a response beside the listener's error, got %v %v", requestEvent.Refusal(), requestEvent.Response())
            }
        })
    }
}

func TestAccessControlListener_HandsItsRuntimeToTheDecisionManager(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    decisionManager := &accessControlListenerTestAccessDecisionManager{}

    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:                 &doorTokenSource{},
        Name:                        "main",
        Matcher:                     NewPathPrefixMatcher("/"),
        MatcherDescription:          "m",
        AccessControl:               NewAccessControl([]AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}})}),
        AccessDecisionManager:       decisionManager,
        LoginPath:                   "/admin/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/admin/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
    })

    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}, nil)))

    RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))

    request := newSecurityTestRequest("GET", "/admin", nil, newTestRuntime())
    if _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", httpPkg.NewKernelRequestEvent(runtimeInstance, request)); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if runtimeInstance != decisionManager.calledRuntime {
        t.Fatalf("expected the decision manager handed the listener's runtime, not the request's")
    }
}

func TestSecurityListeners_MaySkipTheRequiredListeners(t *testing.T) {
    kernel := newTestKernel()

    registry := NewCompiledConfiguration([]*CompiledFirewall{
        newRefusalSiteFirewall(CompiledFirewallConfig{TokenSource: &resolutionListenerTestTokenSource{}}),
    }, newRefusalSiteAccessControl())
    RegisterKernelSecurityResolutionListener(kernel, registry)
    RegisterKernelAccessControlListener(kernel, registry)

    found := 0
    for _, registeredEvent := range kernel.EventDispatcher().RegisteredEvents() {
        if kernelcontract.EventKernelRequest != registeredEvent.EventName {
            continue
        }

        for _, listener := range registeredEvent.Listeners {
            switch listener.Config.Priority {
            case KernelFirewallListenerPriority:
                found++
                if false == listener.Config.Failure.MaySkipRequiredListeners || true == listener.Config.Failure.Required {
                    t.Fatalf("expected the firewall listener to may skip and not be required, got %+v", listener.Config.Failure)
                }
            case KernelAccessControlListenerPriority:
                found++
                if false == listener.Config.Failure.MaySkipRequiredListeners || false == listener.Config.Failure.Required {
                    t.Fatalf("expected access control required and allowed to skip, got %+v", listener.Config.Failure)
                }
            }
        }
    }

    if 2 != found {
        t.Fatalf("expected both security listeners on kernel.request, found %d", found)
    }
}

func TestAccessControlListener_MarksTheResponsePrivateWhereAFirewallOrANonPublicRuleCoversThePath(t *testing.T) {
    newRules := func() *AccessControl {
        return NewAccessControl([]AccessControlRule{
            accesscontrol.NewSegmentPrefixRule("/assets", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
            accesscontrol.NewSegmentPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
        })
    }

    newFirewall := func(accessControl *AccessControl) *CompiledFirewall {
        return NewCompiledFirewall(CompiledFirewallConfig{
            TokenSource:                 &doorTokenSource{},
            Name:                        "main",
            Matcher:                     NewPathPrefixMatcher("/"),
            MatcherDescription:          "m",
            AccessControl:               accessControl,
            AccessDecisionManager:       &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
            RoleHierarchySource:         SourceFirewall,
            AccessDecisionManagerSource: SourceFirewall,
            AccessControlSource:         SourceFirewall,
        })
    }

    for _, testCase := range []struct {
        name          string
        firewall      bool
        firewallRules *AccessControl
        globalRules   *AccessControl
        path          string
        marked        bool
    }{
        {name: "firewall and a role rule", firewall: true, firewallRules: newRules(), path: "/admin/a.txt", marked: true},
        {name: "firewall and a public rule", firewall: true, firewallRules: newRules(), path: "/assets/a.css", marked: false},
        {name: "firewall and no rule matching", firewall: true, firewallRules: newRules(), path: "/other/a.txt", marked: true},
        {name: "firewall and no access control at all", firewall: true, path: "/other/a.txt", marked: true},
        {name: "no firewall and a global role rule", globalRules: newRules(), path: "/admin/a.txt", marked: true},
        {name: "no firewall and a global public rule", globalRules: newRules(), path: "/assets/a.css", marked: false},
        {name: "no firewall and no global rule matching", globalRules: newRules(), path: "/other/a.txt", marked: false},
        {name: "no firewall and no access control", path: "/other/a.txt", marked: false},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            kernel := newTestKernel()
            runtimeInstance := newTestRuntime()

            firewalls := []*CompiledFirewall{}
            if true == testCase.firewall {
                firewall := newFirewall(testCase.firewallRules)
                firewalls = append(firewalls, firewall)
                SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}, nil)))
            }

            RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration(firewalls, testCase.globalRules))

            request := newSecurityTestRequest("GET", testCase.path, nil, runtimeInstance)
            requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

            if _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil != err {
                t.Fatalf("unexpected error: %v", err)
            }

            if testCase.marked != httpPkg.ResponseMarkedPrivate(request) {
                t.Fatalf("expected %q marked private: %v", testCase.path, testCase.marked)
            }
        })
    }
}

type nilAttributesAccessControlRequest struct {
    httpcontract.Request
}

func (instance *nilAttributesAccessControlRequest) Attributes() bagcontract.ParameterBag { return nil }

func TestAccessControlListener_AMarkThatCannotBeWrittenFailsTheRequestClosed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration(nil, NewAccessControl([]AccessControlRule{
        accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{"ROLE_USER"}}),
    })))

    request := &nilAttributesAccessControlRequest{Request: newSecurityTestRequest("GET", "/report.pdf", nil, runtimeInstance)}
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    if _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil == err {
        t.Fatalf("expected the unwritable mark to fail the request")
    }
}

func TestAccessControl_TheAnonymousRefusalCarriesTheFirewallsChallenge(t *testing.T) {
    firewallConfig := func(entryPoint securitycontract.EntryPoint) CompiledFirewallConfig {
        return CompiledFirewallConfig{
            AccessControl:         newRefusalSiteAccessControl(),
            AccessDecisionManager: &accessControlListenerTestAccessDecisionManager{},
            EntryPoint:            entryPoint,
            EntryPointSource:      SourceFirewall,
            Challenge:             `Basic realm="admin"`,
        }
    }

    for name, testCase := range map[string]struct {
        firewall          *CompiledFirewall
        token             securitycontract.Token
        expectedReason    string
        expectedChallenge string
    }{
        "missing_security_context": {
            expectedReason:    "missing_security_context",
            expectedChallenge: DefaultChallenge,
        },
        "missing_token": {
            firewall:          newRefusalSiteFirewall(firewallConfig(nil)),
            expectedReason:    "missing_token",
            expectedChallenge: `Basic realm="admin"`,
        },
        "entry_point_answered_nothing": {
            firewall:          newRefusalSiteFirewall(firewallConfig(&accessControlListenerTestEntryPoint{})),
            token:             NewAnonymousToken(),
            expectedReason:    "entry_point_answered_nothing",
            expectedChallenge: `Basic realm="admin"`,
        },
        "a refused credential under a non-bearer challenge": {
            firewall:          newRefusalSiteFirewall(firewallConfig(&accessControlListenerTestEntryPoint{})),
            token:             NewRefusedCredentialToken(),
            expectedReason:    "entry_point_answered_nothing",
            expectedChallenge: `Basic realm="admin"`,
        },
        "a refused credential under a bearer challenge": {
            firewall: func() *CompiledFirewall {
                config := firewallConfig(&accessControlListenerTestEntryPoint{})
                config.Challenge = `Bearer realm="api"`

                return newRefusalSiteFirewall(config)
            }(),
            token:             NewRefusedCredentialToken(),
            expectedReason:    "entry_point_answered_nothing",
            expectedChallenge: `Bearer realm="api", error="invalid_token"`,
        },
    } {
        t.Run(name, func(t *testing.T) {
            kernel := newTestKernel()
            runtimeInstance := newTestRuntime()

            firewalls := []*CompiledFirewall{}
            if nil != testCase.firewall {
                firewalls = append(firewalls, testCase.firewall)
                SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(testCase.firewall, testCase.token))
            }

            RegisterKernelAccessControlListener(kernel, NewCompiledConfiguration(firewalls, newRefusalSiteAccessControl()))

            requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))
            if _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil != dispatchErr {
                t.Fatalf("unexpected error: %v", dispatchErr)
            }

            httpException := exception.AsHttpException(requestEvent.Refusal())
            if nil == httpException || 401 != httpException.StatusCode() || testCase.expectedReason != httpException.Context()["reason"] {
                t.Fatalf("expected the %s 401, got %v", testCase.expectedReason, requestEvent.Refusal())
            }

            if testCase.expectedChallenge != httpException.Challenge() {
                t.Fatalf("expected the challenge %q, got %q", testCase.expectedChallenge, httpException.Challenge())
            }
        })
    }
}
