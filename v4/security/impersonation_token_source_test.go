package security

import (
    "errors"
    "fmt"
    "net/http/httptest"
    "slices"
    "strings"
    "sync"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type fixedTokenSource struct {
    token     securitycontract.Token
    stateless bool
}

func (instance *fixedTokenSource) Name() string {
    return "fixed"
}

func (instance *fixedTokenSource) Stateless() bool {
    return instance.stateless
}

func (instance *fixedTokenSource) Resolve(
    _ containercontract.Runtime,
    _ httpcontract.Request,
) (securitycontract.Token, error) {
    return instance.token, nil
}

type mapUserResolver struct {
    usersById map[string]securitycontract.Token
}

func (instance *mapUserResolver) ResolveImpersonatedUser(
    _ containercontract.Runtime,
    identifier string,
) (securitycontract.Token, error) {
    token, exists := instance.usersById[identifier]
    if false == exists {
        return nil, exception.NewError("user not found", map[string]any{"identifier": identifier}, nil)
    }

    return token, nil
}

func switchRequest(target string) httpcontract.Request {
    request := httptest.NewRequest("GET", "/admin/orders", nil)
    if "" != target {
        request.Header.Set(DefaultSwitchUserHeaderName, target)
    }

    return testhelper.NewHttpTestRequestFromHttpRequest(request)
}

func impersonationSource(adminToken securitycontract.Token) *ImpersonationTokenSource {
    return NewImpersonationTokenSource(&fixedTokenSource{token: adminToken}, &mapUserResolver{usersById: map[string]securitycontract.Token{
            "user-7": NewAuthenticatedToken("user-7", []string{"ROLE_BUYER"}, nil),
        }}, ImpersonationTokenSourceConfig{})
}

func TestImpersonation_AdminWithSwitchRoleImpersonates(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil)

    token, resolveErr := impersonationSource(admin).Resolve(testRuntime(), switchRequest("user-7"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if "user-7" != token.UserIdentifier() {
        t.Fatalf("expected the visible principal to be the impersonated user, got %q", token.UserIdentifier())
    }

    if 1 != len(token.Roles()) || "ROLE_BUYER" != token.Roles()[0] {
        t.Fatalf("expected impersonated user roles, got %v", token.Roles())
    }

    impersonator, present := ImpersonatorFromToken(token)
    if false == present || "admin-1" != impersonator.UserIdentifier() {
        t.Fatalf("expected the admin to stay readable as impersonator, present=%v", present)
    }
}

func TestImpersonation_WithoutSwitchRoleStaysAdmin(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN"}, nil)

    token, _ := impersonationSource(admin).Resolve(testRuntime(), switchRequest("user-7"))

    if "admin-1" != token.UserIdentifier() {
        t.Fatalf("expected the admin token to pass through unchanged, got %q", token.UserIdentifier())
    }

    if _, present := ImpersonatorFromToken(token); true == present {
        t.Fatal("expected no impersonation when the switch role is absent")
    }
}

func TestImpersonation_NoHeaderReturnsInnerToken(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)

    token, _ := impersonationSource(admin).Resolve(testRuntime(), switchRequest(""))

    if "admin-1" != token.UserIdentifier() {
        t.Fatalf("expected the inner token unchanged without a switch header, got %q", token.UserIdentifier())
    }
}

func TestImpersonation_UnknownTargetFailsClosedToAnonymous(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)

    token, _ := impersonationSource(admin).Resolve(testRuntime(), switchRequest("ghost"))

    if true == token.IsAuthenticated() {
        t.Fatalf("expected an unauthenticated token when the authorized switch target is unknown, got authenticated %q", token.UserIdentifier())
    }

    if "admin-1" == token.UserIdentifier() {
        t.Fatal("expected the admin's identity not to pass through on a failed switch")
    }
}

func TestImpersonation_AResolverAnsweringNoUserOrAnUnauthenticatedOneFailsClosedToAnonymous(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)

    var typedNil *AuthenticatedToken

    source := NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &mapUserResolver{usersById: map[string]securitycontract.Token{
        "nobody":    nil,
        "typed-nil": typedNil,
        "anonymous": NewAnonymousToken(),
    }}, ImpersonationTokenSourceConfig{})

    for _, target := range []string{"nobody", "typed-nil", "anonymous"} {
        token, resolveErr := source.Resolve(testRuntime(), switchRequest(target))
        if nil != resolveErr {
            t.Fatalf("%s: unexpected resolve error: %v", target, resolveErr)
        }

        if _, isAnonymous := token.(*AnonymousToken); false == isAnonymous {
            t.Fatalf("%s: expected the anonymous token, got %T %q", target, token, token.UserIdentifier())
        }

        if _, present := ImpersonatorFromToken(token); true == present {
            t.Fatalf("%s: expected no impersonation", target)
        }
    }
}

func TestImpersonation_RoleModeImpersonatorKeepsAdminRoles(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil)

    source := NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &mapUserResolver{usersById: map[string]securitycontract.Token{
            "user-7": NewAuthenticatedToken("user-7", []string{"ROLE_BUYER"}, nil),
        }}, ImpersonationTokenSourceConfig{
        RoleMode: RoleModeImpersonator,
    })

    token, resolveErr := source.Resolve(testRuntime(), switchRequest("user-7"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if "user-7" != token.UserIdentifier() {
        t.Fatalf("expected to act in the target's context, got %q", token.UserIdentifier())
    }

    roles := token.Roles()
    if false == hasRole(roles, "ROLE_ADMIN") || true == hasRole(roles, "ROLE_BUYER") {
        t.Fatalf("expected the admin's own roles (not the target's) under RoleModeImpersonator, got %v", roles)
    }
}

func TestImpersonation_OnBehalfOfPropagatesImpersonator(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil)

    token, _ := impersonationSource(admin).Resolve(testRuntime(), switchRequest("user-7"))

    actor, present := ActorFromToken(token)
    if false == present || "user-7" != actor.Identifier() {
        t.Fatalf("expected the originating actor to be the impersonated user, present=%v", present)
    }

    impersonating, isImpersonating := actor.(securitycontract.ActorImpersonating)
    if false == isImpersonating {
        t.Fatal("expected the originating actor to expose its impersonator")
    }

    impersonator, hasImpersonator := impersonating.Impersonator()
    if false == hasImpersonator || "admin-1" != impersonator.Identifier() {
        t.Fatalf("expected the admin to propagate as the impersonator, present=%v", hasImpersonator)
    }

    if false == hasRole(impersonator.Roles(), "ROLE_ADMIN") {
        t.Fatalf("expected the impersonator's roles to propagate, got %v", impersonator.Roles())
    }
}

func TestImpersonation_PropagatesImpersonatorBetweenServicesOverHmac(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil)
    upstream, _ := impersonationSource(admin).Resolve(testRuntime(), switchRequest("user-7"))

    actor, present := ActorFromToken(upstream)
    if false == present {
        t.Fatal("expected the impersonation token to carry an originating actor")
    }

    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "POST", "/internal/orders", nil, SignOptions{Actor: actor})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    downstream, _ := hmacTestSource(NewMemoryNonceGuard(MemoryNonceGuardConfig{})).Resolve(
        testRuntime(),
        hmacRequest("POST", "/internal/orders", nil, signer.HeaderName(), headerValue),
    )
    if false == downstream.IsAuthenticated() {
        t.Fatal("expected the downstream service to authenticate")
    }

    propagated, hasActor := ActorFromToken(downstream)
    if false == hasActor || "user-7" != propagated.Identifier() {
        t.Fatalf("expected the impersonated user to propagate as the actor, present=%v", hasActor)
    }

    impersonating, isImpersonating := propagated.(securitycontract.ActorImpersonating)
    if false == isImpersonating {
        t.Fatal("expected the propagated actor to expose its impersonator across the boundary")
    }

    impersonator, hasImpersonator := impersonating.Impersonator()
    if false == hasImpersonator || "admin-1" != impersonator.Identifier() || false == hasRole(impersonator.Roles(), "ROLE_ADMIN") {
        t.Fatalf("expected the admin impersonator and roles to survive the HMAC round-trip, present=%v", hasImpersonator)
    }
}

func TestImpersonation_AnonymousCanNotSwitch(t *testing.T) {
    token, _ := impersonationSource(NewAnonymousToken()).Resolve(testRuntime(), switchRequest("user-7"))

    if true == token.IsAuthenticated() {
        t.Fatal("expected an anonymous principal to remain anonymous")
    }

    if _, present := ImpersonatorFromToken(token); true == present {
        t.Fatal("expected no impersonation for an anonymous principal")
    }
}

func TestImpersonation_ResolverErrorCarriesItsCauseIntoTheJournal(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)
    source := NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &mapUserResolver{usersById: map[string]securitycontract.Token{}}, ImpersonationTokenSourceConfig{})

    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(runtimeInstance, switchRequest("ghost"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if true == token.IsAuthenticated() {
        t.Fatal("a failed target resolution must fail closed to anonymous")
    }

    infoRecords := logger.recordsAtLevel(loggingcontract.LevelInfo)
    if 1 != len(infoRecords) {
        t.Fatalf("a resolver error is a denial by contract and must be filed once at Info, got %d records", len(infoRecords))
    }

    rendered := fmt.Sprintf("%v", infoRecords[0].context)
    if false == strings.Contains(rendered, "user not found") {
        t.Fatalf("the resolver's own error must travel with the record, got: %s", rendered)
    }
}

type failingUserResolver struct{}

func (instance *failingUserResolver) ResolveImpersonatedUser(
    _ containercontract.Runtime,
    _ string,
) (securitycontract.Token, error) {
    return nil, exception.NewError("user store query failed", nil, exception.MarkInfrastructureFailure(exception.NewError("store is down", nil, nil)))
}

func TestImpersonation_AMarkedResolverFailureIsUnavailable(t *testing.T) {
    admin := NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)
    source := NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &failingUserResolver{}, ImpersonationTokenSourceConfig{})

    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(runtimeInstance, switchRequest("anyone"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    cause := expectUnavailableToken(t, token)
    if "anyone" != exception.LogContext(cause, exception.LogContextOptions{})["target"] {
        t.Fatalf("expected the cause to name the target, got %v", exception.LogContext(cause, exception.LogContextOptions{}))
    }

    if "" != token.UserIdentifier() || 0 != len(token.Roles()) {
        t.Fatalf("expected none of the admin's identity or roles, got %q %v", token.UserIdentifier(), token.Roles())
    }

    if 0 != len(logger.records) {
        t.Fatalf("expected no record from the source, got %v", logger.records)
    }
}

func TestImpersonation_AResolverAnsweringTheUnavailableTokenIsUnavailable(t *testing.T) {
    storeErr := exception.MarkInfrastructureFailure(errors.New("the directory is down"))
    admin := NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)
    source := NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &mapUserResolver{usersById: map[string]securitycontract.Token{"user-7": NewUnavailableToken(storeErr)}}, ImpersonationTokenSourceConfig{})

    token, resolveErr := source.Resolve(testRuntime(), switchRequest("user-7"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    cause := expectUnavailableToken(t, token)
    if false == errors.Is(cause, storeErr) || "user-7" != exception.LogContext(cause, exception.LogContextOptions{})["target"] {
        t.Fatalf("expected the resolver's outage naming the target, got %v", cause)
    }
}

func TestImpersonation_AnUnavailableInnerTokenPassesThroughUntouched(t *testing.T) {
    inner := NewUnavailableToken(exception.MarkInfrastructureFailure(errors.New("redis is down")))
    source := NewImpersonationTokenSource(&fixedTokenSource{token: inner}, &failingUserResolver{}, ImpersonationTokenSourceConfig{})

    for _, request := range []httpcontract.Request{switchRequest("anyone"), switchRequest("")} {
        token, resolveErr := source.Resolve(testRuntime(), request)
        if nil != resolveErr {
            t.Fatalf("resolve: %v", resolveErr)
        }

        if securitycontract.Token(inner) != token {
            t.Fatalf("expected the inner unavailable token returned as it is, got %T", token)
        }
    }
}

func TestImpersonation_TheDeniedTargetIsBoundedInTheRecord(t *testing.T) {
    runtimeInstance, logger := runtimeWithRecordingLogger()

    source := impersonationSource(NewAnonymousToken())
    if _, resolveErr := source.Resolve(runtimeInstance, switchRequest(strings.Repeat("u", 200*1024))); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if 0 == len(logger.records) {
        t.Fatal("expected the denied switch recorded")
    }

    for _, record := range logger.records {
        target, _ := record.context["target"].(string)
        if 1024 < len(target) {
            t.Fatalf("expected the target bounded in the record, got %d bytes", len(target))
        }
    }
}

func hierarchyGrantingSwitch() *RoleHierarchy {
    return NewRoleHierarchy(map[string][]string{"ROLE_MANAGER": {securitycontract.RoleAllowedToSwitch}})
}

func managerSwitchesThrough(t *testing.T, source *ImpersonationTokenSource) bool {
    t.Helper()

    token, resolveErr := source.Resolve(testRuntime(), switchRequest("user-7"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    return "user-7" == token.UserIdentifier()
}

func managerSource(hierarchy *RoleHierarchy) *ImpersonationTokenSource {
    return NewImpersonationTokenSource(&fixedTokenSource{token: NewAuthenticatedToken("manager-1", []string{"ROLE_MANAGER"}, nil)}, &mapUserResolver{usersById: map[string]securitycontract.Token{
            "user-7": NewAuthenticatedToken("user-7", []string{"ROLE_BUYER"}, nil),
        }}, ImpersonationTokenSourceConfig{
        RoleHierarchy: hierarchy,
    })
}

func TestImpersonation_NothingBoundReadsTheRawRoles(t *testing.T) {
    if true == managerSwitchesThrough(t, managerSource(nil)) {
        t.Fatalf("expected the raw roles to refuse a switch role held only through a hierarchy")
    }
}

func TestImpersonation_TheBoundHierarchyGrantsTheSwitch(t *testing.T) {
    source := managerSource(nil)

    if bindErr := source.BindRoleHierarchy("api", hierarchyGrantingSwitch()); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if false == managerSwitchesThrough(t, source) {
        t.Fatalf("expected the bound hierarchy to grant the switch role")
    }
}

func TestImpersonation_TheExplicitHierarchyWinsOverTheBind(t *testing.T) {
    source := managerSource(NewRoleHierarchy(map[string][]string{"ROLE_OTHER": {"ROLE_ELSE"}}))

    if bindErr := source.BindRoleHierarchy("api", hierarchyGrantingSwitch()); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if true == managerSwitchesThrough(t, source) {
        t.Fatalf("expected the explicit hierarchy to decide over the bound one")
    }

    if bindErr := source.BindRoleHierarchy("admin", NewRoleHierarchy(nil)); nil != bindErr {
        t.Fatalf("expected an explicit source to record no bind, got %v", bindErr)
    }
}

func TestImpersonation_TheSameHierarchyBindsTwice(t *testing.T) {
    source := managerSource(nil)
    hierarchy := hierarchyGrantingSwitch()

    for _, firewallName := range []string{"api", "admin"} {
        if bindErr := source.BindRoleHierarchy(firewallName, hierarchy); nil != bindErr {
            t.Fatalf("bind %s: %v", firewallName, bindErr)
        }
    }

    withoutHierarchy := managerSource(nil)
    for _, firewallName := range []string{"api", "admin"} {
        if bindErr := withoutHierarchy.BindRoleHierarchy(firewallName, nil); nil != bindErr {
            t.Fatalf("bind nil %s: %v", firewallName, bindErr)
        }
    }
}

func TestImpersonation_ADifferentHierarchyIsRefusedNamingBothFirewalls(t *testing.T) {
    first := hierarchyGrantingSwitch()
    second := hierarchyGrantingSwitch()

    for _, testCase := range []struct {
        name   string
        bound  securitycontract.RoleHierarchy
        second securitycontract.RoleHierarchy
    }{
        {name: "two hierarchies", bound: first, second: second},
        {name: "nil, then a hierarchy", bound: nil, second: second},
        {name: "a hierarchy, then nil", bound: first, second: nil},
    } {
        source := managerSource(nil)

        if bindErr := source.BindRoleHierarchy("api", testCase.bound); nil != bindErr {
            t.Fatalf("%s: first bind: %v", testCase.name, bindErr)
        }

        bindErr := source.BindRoleHierarchy("admin", testCase.second)
        expectErrorNamingField(t, bindErr, "ImpersonationTokenSourceConfig.RoleHierarchy")

        logContext := exception.LogContext(bindErr, exception.LogContextOptions{})
        if "admin" != logContext["firewallName"] || "api" != logContext["boundFirewallName"] {
            t.Fatalf("%s: expected both firewalls named, got %v", testCase.name, logContext)
        }
    }
}

func TestImpersonation_ARefusedBindKeepsTheFirstHierarchy(t *testing.T) {
    source := managerSource(nil)

    if bindErr := source.BindRoleHierarchy("api", hierarchyGrantingSwitch()); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if bindErr := source.BindRoleHierarchy("admin", nil); nil == bindErr {
        t.Fatalf("expected the second bind refused")
    }

    if false == managerSwitchesThrough(t, source) {
        t.Fatalf("expected the first hierarchy to keep deciding")
    }
}

func TestImpersonation_ATypedNilHierarchyBindsAsNil(t *testing.T) {
    var typedNil *RoleHierarchy

    source := managerSource(nil)

    if bindErr := source.BindRoleHierarchy("api", typedNil); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if true == managerSwitchesThrough(t, source) {
        t.Fatalf("expected a typed nil to read the raw roles")
    }

    if bindErr := source.BindRoleHierarchy("admin", nil); nil != bindErr {
        t.Fatalf("expected a typed nil and a nil to be the same hierarchy, got %v", bindErr)
    }
}

type uncomparableRoleHierarchy struct {
    inherited []string
}

func (instance uncomparableRoleHierarchy) ExpandRoles(roles []string) []string {
    if false == slices.Contains(roles, "ROLE_MANAGER") {
        return roles
    }

    return append(append([]string{}, roles...), instance.inherited...)
}

func TestImpersonation_AnUncomparableHierarchyIsDifferentAndNeverPanics(t *testing.T) {
    source := managerSource(nil)
    hierarchy := uncomparableRoleHierarchy{inherited: []string{securitycontract.RoleAllowedToSwitch}}

    if bindErr := source.BindRoleHierarchy("api", hierarchy); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if false == managerSwitchesThrough(t, source) {
        t.Fatalf("expected the custom hierarchy to grant the switch role")
    }

    expectErrorNamingField(t, source.BindRoleHierarchy("admin", hierarchy), "ImpersonationTokenSourceConfig.RoleHierarchy")
}

type bindingTokenSource struct {
    fixedTokenSource
    verified      []securitycontract.RoleHierarchyBinding
    firewallName  string
    hierarchy     securitycontract.RoleHierarchy
    verifyFailure error
    failure       error
}

func (instance *bindingTokenSource) VerifyRoleHierarchies(bindings []securitycontract.RoleHierarchyBinding) error {
    instance.verified = bindings

    return instance.verifyFailure
}

func (instance *bindingTokenSource) BindRoleHierarchy(firewallName string, hierarchy securitycontract.RoleHierarchy) error {
    instance.firewallName = firewallName
    instance.hierarchy = hierarchy

    return instance.failure
}

func TestImpersonation_TheBindReachesABinderInner(t *testing.T) {
    inner := &bindingTokenSource{}
    hierarchy := hierarchyGrantingSwitch()

    explicit := NewImpersonationTokenSource(inner, &mapUserResolver{}, ImpersonationTokenSourceConfig{
        RoleHierarchy: NewRoleHierarchy(nil),
    })

    if bindErr := explicit.BindRoleHierarchy("api", hierarchy); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if "api" != inner.firewallName || securitycontract.RoleHierarchy(hierarchy) != inner.hierarchy {
        t.Fatalf("expected the bind forwarded to the inner source, got %q", inner.firewallName)
    }

    inner.failure = errors.New("the inner source refuses")

    if bindErr := explicit.BindRoleHierarchy("api", hierarchy); false == errors.Is(bindErr, inner.failure) {
        t.Fatalf("expected the inner refusal answered, got %v", bindErr)
    }
}

func TestImpersonation_VerifyRefusesDifferentHierarchiesAndBindsNothing(t *testing.T) {
    hierarchy := hierarchyGrantingSwitch()

    for _, testCase := range []struct {
        name     string
        bindings []securitycontract.RoleHierarchyBinding
        refused  bool
    }{
        {name: "one hierarchy", bindings: []securitycontract.RoleHierarchyBinding{{FirewallName: "api", Hierarchy: hierarchy}, {FirewallName: "admin", Hierarchy: hierarchy}}},
        {name: "no hierarchy", bindings: []securitycontract.RoleHierarchyBinding{{FirewallName: "api"}, {FirewallName: "admin", Hierarchy: (*RoleHierarchy)(nil)}}},
        {name: "two hierarchies", bindings: []securitycontract.RoleHierarchyBinding{{FirewallName: "api", Hierarchy: hierarchy}, {FirewallName: "admin", Hierarchy: NewRoleHierarchy(nil)}}, refused: true},
        {name: "one, then none", bindings: []securitycontract.RoleHierarchyBinding{{FirewallName: "api", Hierarchy: hierarchy}, {FirewallName: "admin"}}, refused: true},
    } {
        source := managerSource(nil)

        verifyErr := source.VerifyRoleHierarchies(testCase.bindings)
        if true == testCase.refused {
            expectErrorNamingField(t, verifyErr, "ImpersonationTokenSourceConfig.RoleHierarchy")
        }

        if false == testCase.refused && nil != verifyErr {
            t.Fatalf("%s: unexpected refusal %v", testCase.name, verifyErr)
        }

        if nil != source.boundHierarchy.Load() {
            t.Fatalf("%s: expected nothing bound by the verify", testCase.name)
        }
    }
}

func TestImpersonation_VerifyJudgesTheHierarchyAlreadyBound(t *testing.T) {
    source := managerSource(nil)
    hierarchy := hierarchyGrantingSwitch()

    if bindErr := source.BindRoleHierarchy("api", hierarchy); nil != bindErr {
        t.Fatalf("bind: %v", bindErr)
    }

    if verifyErr := source.VerifyRoleHierarchies([]securitycontract.RoleHierarchyBinding{{FirewallName: "api", Hierarchy: hierarchy}}); nil != verifyErr {
        t.Fatalf("expected the bound hierarchy admitted, got %v", verifyErr)
    }

    expectErrorNamingField(t, source.VerifyRoleHierarchies([]securitycontract.RoleHierarchyBinding{{FirewallName: "admin", Hierarchy: NewRoleHierarchy(nil)}}), "ImpersonationTokenSourceConfig.RoleHierarchy")
}

func TestImpersonation_VerifyAdmitsAnySetUnderADeclaredHierarchyAndReachesABinderInner(t *testing.T) {
    inner := &bindingTokenSource{}
    explicit := NewImpersonationTokenSource(inner, &mapUserResolver{}, ImpersonationTokenSourceConfig{
        RoleHierarchy: NewRoleHierarchy(nil),
    })
    bindings := []securitycontract.RoleHierarchyBinding{{FirewallName: "api", Hierarchy: NewRoleHierarchy(nil)}, {FirewallName: "admin", Hierarchy: NewRoleHierarchy(nil)}}

    if verifyErr := explicit.VerifyRoleHierarchies(bindings); nil != verifyErr {
        t.Fatalf("expected a declared hierarchy to admit any set, got %v", verifyErr)
    }

    if 2 != len(inner.verified) {
        t.Fatalf("expected the verify forwarded to the inner source, got %v", inner.verified)
    }

    inner.verifyFailure = errors.New("the inner source refuses")

    if verifyErr := explicit.VerifyRoleHierarchies(bindings); false == errors.Is(verifyErr, inner.verifyFailure) {
        t.Fatalf("expected the inner refusal answered, got %v", verifyErr)
    }
}

func TestImpersonation_ConcurrentBindsAgreeOnOneWinner(t *testing.T) {
    source := managerSource(nil)

    results := make([]error, 16)
    var waitGroup sync.WaitGroup
    for index := range results {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            results[index] = source.BindRoleHierarchy(fmt.Sprintf("firewall-%d", index), hierarchyGrantingSwitch())
        }()
    }
    waitGroup.Wait()

    admitted := 0
    for _, result := range results {
        if nil == result {
            admitted++
        }
    }

    if 1 != admitted {
        t.Fatalf("expected exactly one of the different hierarchies bound, got %d", admitted)
    }
}

func TestNewImpersonationTokenSource_RefusesAnUnknownRoleMode(t *testing.T) {
    expectPanicNamingField(t, "ImpersonationTokenSourceConfig.RoleMode", func() {
        NewImpersonationTokenSource(&fixedTokenSource{token: NewAnonymousToken()}, &mapUserResolver{}, ImpersonationTokenSourceConfig{
            RoleMode: ImpersonationRoleMode(7),
        })
    })
}

func TestImpersonationTokenSource_AnswersItsInnersStatelessness(t *testing.T) {
    for _, stateless := range []bool{true, false} {
        source := NewImpersonationTokenSource(&fixedTokenSource{stateless: stateless}, &mapUserResolver{usersById: map[string]securitycontract.Token{}}, ImpersonationTokenSourceConfig{})

        if stateless != source.Stateless() {
            t.Fatalf("expected the impersonation source to answer its inner's %v", stateless)
        }
    }
}

func TestNewImpersonationTokenSource_RefusesANilRequiredArgumentByName(t *testing.T) {
    cases := []struct {
        name     string
        inner    securitycontract.TokenSource
        users    securitycontract.ImpersonatedUserResolver
        argument string
    }{
        {"a nil inner source", nil, &mapUserResolver{}, "inner"},
        {"a nil user resolver", &fixedTokenSource{token: NewAnonymousToken()}, nil, "users"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            expectPanicNamingTheArgument(t, testCase.argument, func() {
                NewImpersonationTokenSource(testCase.inner, testCase.users, ImpersonationTokenSourceConfig{})
            })
        })
    }
}

func TestImpersonation_AGrantedSwitchIsRecordedNamingBothPrincipals(t *testing.T) {
    runtimeInstance, logger := runtimeWithRecordingLogger()

    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil)
    if _, resolveErr := impersonationSource(admin).Resolve(runtimeInstance, switchRequest("user-7")); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    for _, record := range logger.records {
        if loggingcontract.LevelInfo == record.level && "switch-user granted" == record.message && "admin-1" == record.context["impersonator"] && "user-7" == record.context["target"] {
            return
        }
    }

    t.Fatalf("expected the granted switch recorded at info naming the impersonator and the target, got %v", logger.records)
}

func switchHolderSource(config ImpersonationTokenSourceConfig) *ImpersonationTokenSource {
    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil)

    return NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &mapUserResolver{usersById: map[string]securitycontract.Token{
        "admin-2":  NewAuthenticatedToken("admin-2", []string{"ROLE_ADMIN", securitycontract.RoleAllowedToSwitch}, nil),
        "manager":  NewAuthenticatedToken("manager", []string{"ROLE_MANAGER"}, nil),
        "operator": NewAuthenticatedToken("operator", []string{"ROLE_OPERATOR", "ROLE_CUSTOM_SWITCH"}, nil),
        "user-7":   NewAuthenticatedToken("user-7", []string{"ROLE_BUYER"}, nil),
    }}, config)
}

func TestImpersonation_ATargetHoldingTheSwitchRoleIsRefusedUnderEitherRoleMode(t *testing.T) {
    for _, roleMode := range []ImpersonationRoleMode{RoleModeImpersonated, RoleModeImpersonator} {
        runtimeInstance, logger := runtimeWithRecordingLogger()

        token, resolveErr := switchHolderSource(ImpersonationTokenSourceConfig{RoleMode: roleMode}).Resolve(runtimeInstance, switchRequest("admin-2"))
        if nil != resolveErr {
            t.Fatalf("role mode %d: resolve: %v", roleMode, resolveErr)
        }

        if true == token.IsAuthenticated() {
            t.Fatalf("role mode %d: expected the switch into another holder refused as anonymous, got %q", roleMode, token.UserIdentifier())
        }

        if records := logger.recordsAtLevel(loggingcontract.LevelInfo); 1 != len(records) || "switch-user denied" != records[0].message || false == strings.Contains(fmt.Sprint(records[0].context), "impersonated user holds the switch role") {
            t.Fatalf("role mode %d: expected the refusal journaled as a denied switch, got %v", roleMode, records)
        }
    }
}

func TestImpersonation_ATargetWithoutTheSwitchRoleIsAdmitted(t *testing.T) {
    token, _ := switchHolderSource(ImpersonationTokenSourceConfig{}).Resolve(testRuntime(), switchRequest("user-7"))

    if "user-7" != token.UserIdentifier() {
        t.Fatalf("expected the switch into a plain user admitted, got %q", token.UserIdentifier())
    }
}

func TestImpersonation_TheCeilingReadsTheTargetThroughTheHierarchyAndTheConfiguredRole(t *testing.T) {
    hierarchy := NewRoleHierarchy(map[string][]string{"ROLE_MANAGER": {securitycontract.RoleAllowedToSwitch}})

    token, _ := switchHolderSource(ImpersonationTokenSourceConfig{RoleHierarchy: hierarchy}).Resolve(testRuntime(), switchRequest("manager"))
    if true == token.IsAuthenticated() {
        t.Fatalf("expected a target the hierarchy grants the switch role refused, got %q", token.UserIdentifier())
    }

    admin := NewAuthenticatedToken("admin-1", []string{"ROLE_CUSTOM_SWITCH"}, nil)
    custom := NewImpersonationTokenSource(&fixedTokenSource{token: admin}, &mapUserResolver{usersById: map[string]securitycontract.Token{
        "operator": NewAuthenticatedToken("operator", []string{"ROLE_CUSTOM_SWITCH"}, nil),
        "admin-2":  NewAuthenticatedToken("admin-2", []string{securitycontract.RoleAllowedToSwitch}, nil),
    }}, ImpersonationTokenSourceConfig{SwitchRole: "ROLE_CUSTOM_SWITCH"})

    if refused, _ := custom.Resolve(testRuntime(), switchRequest("operator")); true == refused.IsAuthenticated() {
        t.Fatalf("expected a target holding the configured switch role refused, got %q", refused.UserIdentifier())
    }

    if admitted, _ := custom.Resolve(testRuntime(), switchRequest("admin-2")); "admin-2" != admitted.UserIdentifier() {
        t.Fatalf("expected the default switch role read as a plain role under a configured one, got %q", admitted.UserIdentifier())
    }
}

func TestImpersonation_TheDoorAdmitsASwitchIntoAnotherHolder(t *testing.T) {
    for _, roleMode := range []ImpersonationRoleMode{RoleModeImpersonated, RoleModeImpersonator} {
        token, _ := switchHolderSource(ImpersonationTokenSourceConfig{RoleMode: roleMode, SwitchHolderTargetAdmitted: true}).Resolve(testRuntime(), switchRequest("admin-2"))

        if "admin-2" != token.UserIdentifier() {
            t.Fatalf("role mode %d: expected the door to admit the switch into another holder, got %q", roleMode, token.UserIdentifier())
        }
    }
}

type authenticatedUnavailableToken struct {
    *AuthenticatedToken
}

func (instance *authenticatedUnavailableToken) AuthenticationUnavailableCause() error {
    return errors.New("store down")
}

func TestImpersonation_AnInnerTokenSayingUnavailableAndAuthenticatedIsNotSwitched(t *testing.T) {
    inner := &authenticatedUnavailableToken{AuthenticatedToken: NewAuthenticatedToken("admin-1", []string{securitycontract.RoleAllowedToSwitch}, nil)}

    token, resolveErr := impersonationSource(inner).Resolve(testRuntime(), switchRequest("user-7"))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if securitycontract.Token(inner) != token {
        t.Fatalf("expected the unavailable inner token answered, got %T for %q", token, token.UserIdentifier())
    }
}
