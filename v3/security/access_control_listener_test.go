package security

import (
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "strings"
    "testing"
    "testing/fstest"
    "time"

    bagcontract "github.com/precision-soft/melody/v3/bag/contract"
    "github.com/precision-soft/melody/v3/config"
    configcontract "github.com/precision-soft/melody/v3/config/contract"
    "github.com/precision-soft/melody/v3/container"
    containercontract "github.com/precision-soft/melody/v3/container/contract"
    "github.com/precision-soft/melody/v3/event"
    eventcontract "github.com/precision-soft/melody/v3/event/contract"
    "github.com/precision-soft/melody/v3/exception"
    httpPkg "github.com/precision-soft/melody/v3/http"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    "github.com/precision-soft/melody/v3/http/middleware"
    "github.com/precision-soft/melody/v3/http/static"
    "github.com/precision-soft/melody/v3/logging"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    securitycontract "github.com/precision-soft/melody/v3/security/contract"
    "github.com/precision-soft/melody/v3/session"
    sessioncontract "github.com/precision-soft/melody/v3/session/contract"
)

/* the two decisions answer separately and each records that it was the one asked: a stub that returns one field for both cannot tell the listener's DecideAll apart from a DecideAny, and every rule in this file carrying a single attribute means the two agree on the input as well. The recorded attributes are the other half — the listener has to hand the rule's whole set to the decision, not the first of them. */
type accessControlListenerTestAccessDecisionManager struct {
    decideAllErr     error
    decideAnyErr     error
    calledMethod     string
    calledAttributes []string
}

func (instance *accessControlListenerTestAccessDecisionManager) DecideAll(token securitycontract.Token, attributes []string, subject any) error {
    instance.calledMethod = "DecideAll"
    instance.calledAttributes = append([]string{}, attributes...)

    return instance.decideAllErr
}

func (instance *accessControlListenerTestAccessDecisionManager) DecideAny(token securitycontract.Token, attributes []string, subject any) error {
    instance.calledMethod = "DecideAny"
    instance.calledAttributes = append([]string{}, attributes...)

    return instance.decideAnyErr
}

type accessControlListenerTestEntryPoint struct {
    response httpcontract.Response
    err      error
    calls    int
}

func (instance *accessControlListenerTestEntryPoint) Start(runtimeInstance runtimecontract.Runtime, request httpcontract.Request) (httpcontract.Response, error) {
    instance.calls++
    return instance.response, instance.err
}

type accessControlListenerTestAccessDeniedHandler struct {
    response httpcontract.Response
    err      error
    calls    int
}

func (instance *accessControlListenerTestAccessDeniedHandler) Handle(runtimeInstance runtimecontract.Runtime, request httpcontract.Request, decisionErr error) (httpcontract.Response, error) {
    instance.calls++
    return instance.response, instance.err
}

func TestMatchAccessControlRule_SetsMetadataCorrectly(t *testing.T) {
    control := NewAccessControl(
        NewAccessControlRule("/admin", "ROLE_ADMIN"),
        NewAccessControlRule("/admin/settings", "ROLE_SETTINGS"),
    )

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
    control := NewAccessControl(
        NewAccessControlRule("/", "ROLE_ROOT"),
    )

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
    control := NewAccessControl(
        NewAccessControlRule("", "ROLE_ANY"),
        NewAccessControlRule("/admin", "ROLE_ADMIN"),
    )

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
    accessControl := NewAccessControl(
        NewAccessControlRegexRule("^/health(/|$)", securitycontract.AttributePublicAccess),
        NewAccessControlRegexRule("^/admin", "ROLE_ADMIN"),
    )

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

func TestMatchAccessControlRule_ExactRuleDoesNotMatchPrefixPaths(t *testing.T) {
    accessControl := NewAccessControl(
        NewAccessControlExactRule("/admin", "ROLE_ADMIN"),
    )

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
    accessControl := NewAccessControl(
        NewAccessControlRuleWithSegmentPrefix("/admin", "ROLE_ADMIN"),
    )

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

    registry := NewFirewallRegistry(
        NewCompiledConfiguration(nil, NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN"))),
    )

    deniedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++
            return nil
        },
        0,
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

    if nil == requestEvent.Response() {
        t.Fatalf("expected response to be set")
    }
}

/* the listener reads the spelling the router routes: "/public%2F" is the one-segment resource the protected catch-all serves, so the closed rule claims and refuses it */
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

        registry := NewFirewallRegistry(
            NewCompiledConfiguration(nil, NewAccessControl(
                NewAccessControlExactRule("/public", securitycontract.AttributePublicAccess),
                NewAccessControlRuleWithSegmentPrefix("/", "ROLE_ADMIN"),
            )),
        )

        deniedCount := 0
        kernel.EventDispatcher().AddListener(
            securitycontract.EventSecurityAuthorizationDenied,
            func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
                deniedCount++
                return nil
            },
            0,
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

        if denied != (nil != requestEvent.Response()) {
            t.Fatalf("expected %q to carry a refusal response: %v", path, denied)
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

        registry := NewFirewallRegistry(
            NewCompiledConfiguration(nil, NewAccessControl(
                NewAccessControlRuleWithSegmentPrefix("/admin", "ROLE_ADMIN"),
            )),
        )

        deniedCount := 0
        kernel.EventDispatcher().AddListener(
            securitycontract.EventSecurityAuthorizationDenied,
            func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
                deniedCount++
                return nil
            },
            0,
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

/* the security context is PUT on the runtime here, carrying a nil token. Without that the listener never reaches the token check at all — it answers from the missing-context branch above, which is a different refusal for a different reason, and the whole nil-token block could be deleted with this test still green. The reason is what tells the two apart, so it is what this asserts. */
func TestAccessControlListener_WhenSecurityContextHasNilToken_EmitsAuthorizationDeniedAndSets401(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(
        "main",
        nil,
        "m",
        nil,
        nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        nil,
        nil,
        nil,
        "/admin/login",
        "/admin/logout",
        nil,
        nil,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceNone,
    )

    registry := NewFirewallRegistry(
        NewCompiledConfiguration(nil, NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN"))),
    )

    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, nil))

    deniedCount := 0
    deniedReason := ""
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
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
        0,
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

    if nil == requestEvent.Response() {
        t.Fatalf("expected response to be set")
    }
}

func TestAccessControlListener_WhenTokenNotAuthenticated_UsesEntryPointResponse(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    entryPoint := &accessControlListenerTestEntryPoint{
        response: httpPkg.JsonErrorResponse(401, "unauthorized"),
        err:      nil,
    }

    firewall := NewCompiledFirewall(
        "main",
        nil,
        "m",
        nil,
        nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        nil,
        entryPoint,
        nil,
        "/admin/login",
        "/admin/logout",
        nil,
        nil,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(
        NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil),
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

    firewall := NewCompiledFirewall(
        "main",
        nil,
        "m",
        nil,
        nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        nil,
        nil,
        nil,
        "/admin/login",
        "/admin/logout",
        nil,
        nil,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceNone,
        SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(
        NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil),
    )

    grantedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationGranted,
        func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
            grantedCount++
            return nil
        },
        0,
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

func TestAccessControlListener_WhenDecisionDenied_EmitsAuthorizationDeniedAndSetsExceptionResponse(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(
        "main",
        nil,
        "m",
        nil,
        nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: errors.New("denied")},
        nil,
        nil,
        nil,
        "/admin/login",
        "/admin/logout",
        nil,
        nil,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceNone,
        SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(
        NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil),
    )

    deniedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationDenied,
        func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
            deniedCount++
            return nil
        },
        0,
    )

    registerTestKernelExceptionListener(kernel)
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
    if nil == requestEvent.Response() {
        t.Fatalf("expected response to be set")
    }
}

func TestAccessControlListener_WhenEntryPointReturnsNoResponse_FailsClosed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    /* an entry point that answers no response must not let the request through: the listener falls through to a fail-closed 401 rather than leaving the response nil, which the kernel reads as "no decision" and proceeds to the handler */
    entryPoint := &accessControlListenerTestEntryPoint{
        response: nil,
        err:      nil,
    }

    firewall := NewCompiledFirewall(
        "main", nil, "m", nil, nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        nil, entryPoint, nil,
        "/admin/login", "/admin/logout", nil, nil,
        SourceFirewall, SourceFirewall, SourceFirewall, SourceFirewall, SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Response() {
        t.Fatalf("expected a fail-closed response when the entry point answered none, got nil (the request would reach its handler unauthorized)")
    }
}

/* the entry point is the application's, so a typed nil of a concrete response type is the shape a hand-written "no response" takes; carried through a bare nil check it is normalized back to nil by SetResponse and the unauthenticated request is served — the guard must read it through IsNilInterface and fall through to the fail-closed 401 */
func TestAccessControlListener_WhenTheEntryPointAnswersATypedNilResponse_FailsClosed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    entryPoint := &accessControlListenerTestEntryPoint{
        response: (*httpPkg.Response)(nil),
        err:      nil,
    }

    firewall := NewCompiledFirewall(
        "main", nil, "m", nil, nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        nil, entryPoint, nil,
        "/admin/login", "/admin/logout", nil, nil,
        SourceFirewall, SourceFirewall, SourceFirewall, SourceFirewall, SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAnonymousToken())
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Response() || 401 != requestEvent.Response().StatusCode() {
        t.Fatalf("expected the typed-nil entry point response to fail closed with 401, got %#v", requestEvent.Response())
    }
}

/* the handler is the application's, so a typed nil of a concrete response type is the shape a hand-written "no response" takes; through a bare nil check it reads as a live response, SetResponse normalizes it to nil, and the DENIED request is served as granted — the guard must read it through IsNilInterface and answer through the fail-closed denial path instead */
func TestAccessControlListener_ADeniedHandlerAnsweringATypedNilIsRefusedNotServed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(
        "main", nil, "m", nil, nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: errors.New("denied")},
        nil, nil,
        &accessControlListenerTestAccessDeniedHandler{response: (*httpPkg.Response)(nil), err: nil},
        "/admin/login", "/admin/logout", nil, nil,
        SourceFirewall, SourceFirewall, SourceFirewall, SourceNone, SourceFirewall,
    )

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))
    RegisterKernelAccessControlListener(kernel, registry)

    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Response() {
        t.Fatalf("expected the typed-nil handler answer to be refused with a fail-closed response, got nil (the denied request would be served)")
    }
}

func TestAccessControlListener_WhenExceptionProducesNoResponse_FailsClosed(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    firewall := NewCompiledFirewall(
        "main", nil, "m", nil, nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: errors.New("denied")},
        nil, nil, nil,
        "/admin/login", "/admin/logout", nil, nil,
        SourceFirewall, SourceFirewall, SourceFirewall, SourceNone, SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"}))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil))
    RegisterKernelAccessControlListener(kernel, registry)

    /* no kernel.exception listener produces a response, so exceptionEvent.Response() is nil: the listener must write a fail-closed response rather than the nil the kernel reads as "no decision" */
    request := newSecurityTestRequest("GET", "/admin", nil, runtimeInstance)
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == requestEvent.Response() {
        t.Fatalf("expected a fail-closed response when the exception dispatch produced none, got nil")
    }
}

/* A nil pointer of a request type is a non-nil interface, so a bare comparison would carry it past
the gate and into the path read below, which dereferences it — inside a kernel listener, where no
recover covers it. The listener must leave such an event alone, not crash the request. */
func TestAccessControlListener_ATypedNilRequestIsLeftAlone(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    registry := NewFirewallRegistry(
        NewCompiledConfiguration(nil, NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN"))),
    )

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

/* the listener asks for ALL of a rule's attributes, and a stub answering one field for both decisions, over rules carrying a single attribute, cannot tell that apart from ANY. Here the two decisions disagree — all refuses, any accepts — and the rule carries two attributes of which the token holds one, which is exactly the input on which the semantics differ. */
func TestAccessControlListener_TheDecisionIsDecideAllOverTheWholeAttributeSet(t *testing.T) {
    kernel := newTestKernel()
    runtimeInstance := newTestRuntime()

    decisionManager := &accessControlListenerTestAccessDecisionManager{
        decideAllErr: errors.New("access denied"),
        decideAnyErr: nil,
    }

    firewall := NewCompiledFirewall(
        "main",
        nil,
        "m",
        nil,
        nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN", "ROLE_AUDITOR")),
        decisionManager,
        nil,
        nil,
        nil,
        "/admin/login",
        "/admin/logout",
        nil,
        nil,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceNone,
        SourceNone,
    )

    securityContext := NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"}))
    SecurityContextSetOnRuntime(runtimeInstance, securityContext)

    registry := NewFirewallRegistry(
        NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil),
    )

    grantedCount := 0
    kernel.EventDispatcher().AddListener(
        securitycontract.EventSecurityAuthorizationGranted,
        func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
            grantedCount++
            return nil
        },
        0,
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

/* a dispatcher that cannot take the required-listener mark disarms the fail-closed guarantee for the whole process, so it is named on the emergency channel */
func TestRegisterKernelAccessControlListener_ADispatcherWithoutTheCapabilityIsNamed(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    logging.CloseEmergencyLogger()

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
        logging.CloseEmergencyLogger()
    }()

    kernel := newTestKernel()
    kernel.eventDispatcher = &capabilitylessDispatcher{EventDispatcher: kernel.eventDispatcher}

    RegisterKernelAccessControlListener(
        kernel,
        NewFirewallRegistry(NewCompiledConfiguration(nil, NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")))),
    )

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    if false == strings.Contains(string(output), "cannot mark the access control listener required") {
        t.Fatalf("expected the degradation to be reported, got %q", string(output))
    }

    if false == strings.Contains(string(output), "capabilitylessDispatcher") {
        t.Fatalf("expected the dispatcher to be named, got %q", string(output))
    }
}

/* capabilitylessDispatcher is a dispatcher of the application's own: it forwards every dispatch through the published contract and carries no MarkListenerRequired, which is exactly what an implementation written against the contract looks like */
type capabilitylessDispatcher struct {
    eventcontract.EventDispatcher
}

func TestAccessControlListener_AFailedDeniedHandlerKeepsItsErrorBesideTheDecision(t *testing.T) {
    runtimeInstance := newTestRuntime()

    handlerErr := errors.New("denied page renderer down")

    firewall := NewCompiledFirewall(
        "main", nil, "m", nil, nil,
        NewAccessControl(NewAccessControlRule("/admin", "ROLE_ADMIN")),
        NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, NewRoleVoter()),
        nil, nil,
        &accessControlListenerTestAccessDeniedHandler{response: nil, err: handlerErr},
        "/admin/login", "/admin/logout", nil, nil,
        SourceFirewall, SourceFirewall, SourceFirewall, SourceNone, SourceFirewall,
    )

    kernel := newTestKernel()

    var exceptionErr error
    kernel.EventDispatcher().AddListener(
        "kernel.exception",
        func(runtimeInstance runtimecontract.Runtime, eventValue eventcontract.Event) error {
            if exceptionEvent, ok := eventValue.Payload().(*httpPkg.KernelExceptionEvent); true == ok {
                exceptionErr = exceptionEvent.Err()
            }

            return nil
        },
        100,
    )
    httpPkg.RegisterKernelExceptionListener(kernel.EventDispatcher(), false)

    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_USER"})))
    RegisterKernelAccessControlListener(kernel, NewFirewallRegistry(NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)))

    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, newSecurityTestRequest("GET", "/admin", nil, runtimeInstance))
    if _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil != dispatchErr {
        t.Fatalf("unexpected error: %v", dispatchErr)
    }

    if false == errors.Is(exceptionErr, handlerErr) {
        t.Fatalf("expected the handler's own error kept beside the decision, got %v", exceptionErr)
    }

    if nil == requestEvent.Response() || 403 != requestEvent.Response().StatusCode() {
        t.Fatalf("expected the denial still answered 403")
    }
}

func TestAccessControlListener_MarksTheResponsePrivateWhereAFirewallOrANonPublicRuleCoversThePath(t *testing.T) {
    newRules := func() *AccessControl {
        return NewAccessControl(
            NewAccessControlRuleWithSegmentPrefix("/assets", securitycontract.AttributePublicAccess),
            NewAccessControlRuleWithSegmentPrefix("/admin", "ROLE_ADMIN"),
        )
    }

    newFirewall := func(accessControl *AccessControl) *CompiledFirewall {
        return NewCompiledFirewall(
            "main",
            NewPathPrefixMatcher("/"),
            "m",
            nil,
            nil,
            accessControl,
            &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
            nil,
            nil,
            nil,
            "",
            "",
            nil,
            nil,
            SourceFirewall,
            SourceFirewall,
            SourceFirewall,
            SourceNone,
            SourceNone,
        )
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
                SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(firewall, NewAuthenticatedToken("user", []string{"ROLE_ADMIN"})))
            }

            RegisterKernelAccessControlListener(kernel, NewFirewallRegistry(NewCompiledConfiguration(firewalls, testCase.globalRules)))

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

    RegisterKernelAccessControlListener(kernel, NewFirewallRegistry(NewCompiledConfiguration(nil, NewAccessControl(
        NewAccessControlRuleWithSegmentPrefix("/", "ROLE_USER"),
    ))))

    request := &nilAttributesAccessControlRequest{Request: newSecurityTestRequest("GET", "/report.pdf", nil, runtimeInstance)}
    requestEvent := httpPkg.NewKernelRequestEvent(runtimeInstance, request)

    if _, err := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", requestEvent); nil == err {
        t.Fatalf("expected the unwritable mark to fail the request")
    }
}

type privateStaticTestEnvironmentSource struct{}

func (instance *privateStaticTestEnvironmentSource) Load() (map[string]string, error) {
    return map[string]string{config.EnvKey: config.EnvDevelopment}, nil
}

func servePrivateStaticTestFile(t *testing.T, firewalls []*CompiledFirewall, globalRules *AccessControl, request *nethttp.Request) *httptest.ResponseRecorder {
    t.Helper()

    kernel := newTestKernel()
    registry := NewFirewallRegistry(NewCompiledConfiguration(firewalls, globalRules))
    RegisterKernelSecurityResolutionListener(kernel, registry)
    RegisterKernelAccessControlListener(kernel, registry)

    serviceContainer := container.NewContainer()
    serviceContainer.MustRegister(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logging.NewNopLogger(), nil
    })
    serviceContainer.MustRegister(config.ServiceConfig, func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
        environment, environmentErr := config.NewEnvironment(&privateStaticTestEnvironmentSource{})
        if nil != environmentErr {
            return nil, environmentErr
        }

        return config.NewConfiguration(environment, "/tmp/melody")
    })
    serviceContainer.MustRegister(session.ServiceSessionManager, func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
        return session.NewManager(session.NewInMemoryStorage(), 30*time.Minute), nil
    })
    serviceContainer.MustRegister(event.ServiceEventDispatcher, func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
        return kernel.eventDispatcher, nil
    })

    fileSystem := fstest.MapFS{
        "assets/app.css": &fstest.MapFile{Data: []byte("body{}"), ModTime: time.Unix(1700000000, 0)},
        "report.pdf":     &fstest.MapFile{Data: []byte("report"), ModTime: time.Unix(1700000000, 0)},
    }

    httpKernel := httpPkg.NewKernel(httpPkg.NewRouter())
    httpKernel.Use(middleware.StaticMiddleware(static.NewOptions(static.NewFileServerConfig(static.ModeEmbedded, "", "", "", true, 3600, false), "", fileSystem)))

    recorder := httptest.NewRecorder()
    httpKernel.ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    return recorder
}

func newPrivateStaticTestFirewall() *CompiledFirewall {
    return NewCompiledFirewall(
        "main",
        NewPathPrefixMatcher("/"),
        "m",
        nil,
        NewResolverTokenSource(func(request httpcontract.Request) securitycontract.Token {
            return NewAuthenticatedToken("user", []string{"ROLE_USER"})
        }),
        NewAccessControl(
            NewAccessControlRuleWithSegmentPrefix("/assets", securitycontract.AttributePublicAccess),
            NewAccessControlRuleWithSegmentPrefix("/", "ROLE_USER"),
        ),
        &accessControlListenerTestAccessDecisionManager{decideAllErr: nil},
        nil,
        nil,
        nil,
        "",
        "",
        nil,
        nil,
        SourceFirewall,
        SourceFirewall,
        SourceFirewall,
        SourceNone,
        SourceNone,
    )
}

func TestAccessControlListener_AStaticFileARoleRuleCoversIsAnsweredPrivateAndRevalidatedPrivate(t *testing.T) {
    firewalls := []*CompiledFirewall{newPrivateStaticTestFirewall()}

    recorder := servePrivateStaticTestFile(t, firewalls, nil, httptest.NewRequest(nethttp.MethodGet, "/report.pdf", nil))
    if nethttp.StatusOK != recorder.Code || "report" != recorder.Body.String() {
        t.Fatalf("expected the static file served to the admitted client, got %d %q", recorder.Code, recorder.Body.String())
    }

    if "private, max-age=3600" != recorder.Result().Header.Get("Cache-Control") {
        t.Fatalf("expected the covered static file answered private, got %q", recorder.Result().Header.Get("Cache-Control"))
    }

    conditional := httptest.NewRequest(nethttp.MethodGet, "/report.pdf", nil)
    conditional.Header.Set("If-None-Match", recorder.Result().Header.Get("ETag"))

    revalidated := servePrivateStaticTestFile(t, firewalls, nil, conditional)
    if nethttp.StatusNotModified != revalidated.Code {
        t.Fatalf("expected 304, got %d", revalidated.Code)
    }

    if "private, max-age=3600" != revalidated.Result().Header.Get("Cache-Control") {
        t.Fatalf("expected the revalidated covered file answered private, got %q", revalidated.Result().Header.Get("Cache-Control"))
    }
}

func TestAccessControlListener_AStaticFileAPublicRuleCoversStaysPublic(t *testing.T) {
    for name, firewalls := range map[string][]*CompiledFirewall{
        "under a firewall": {newPrivateStaticTestFirewall()},
        "outside every firewall": nil,
    } {
        globalRules := NewAccessControl(NewAccessControlRuleWithSegmentPrefix("/assets", securitycontract.AttributePublicAccess))

        recorder := servePrivateStaticTestFile(t, firewalls, globalRules, httptest.NewRequest(nethttp.MethodGet, "/assets/app.css", nil))
        if nethttp.StatusOK != recorder.Code {
            t.Fatalf("%s: expected the static file served, got %d", name, recorder.Code)
        }

        if "public, max-age=3600" != recorder.Result().Header.Get("Cache-Control") {
            t.Fatalf("%s: expected the static file a public rule covers answered public, got %q", name, recorder.Result().Header.Get("Cache-Control"))
        }
    }
}
