package application

import (
    "context"
    "errors"
    "os"
    "reflect"
    "strings"
    "testing"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/security"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securityconfig "github.com/precision-soft/melody/v4/security/config"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

const (
    routeCoverageWarningName    = "test.route.uncovered"
    routeCoverageWarningMessage = "the test route is covered by no rule"
)

type routeCoverageTestModule struct {
    fakeModule
    firewallMatcher      securitycontract.Matcher
    undeclared           bool
    routesRegistered     bool
    routesSeenAtLateHook bool
    cliCommandsRegistered     bool
    cliCommandsSeenAtLateHook bool
    coverage             securitycontract.PathCoverage
    keptRegistrar        applicationcontract.HttpRouteBootWarningRegistrar
}

func (instance *routeCoverageTestModule) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    if false == instance.undeclared {
        registrar.DeclareBootWarning(routeCoverageWarningName, applicationcontract.BootWarningConfig{})
    }
}

func (instance *routeCoverageTestModule) RegisterSecurity(builder *securityconfig.Builder) {
    if nil == instance.firewallMatcher {
        return
    }

    anonymous := security.NewResolverTokenSource(func(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
        return security.NewAnonymousToken(), nil
    }, security.ResolverTokenSourceConfig{})

    builder.AddFirewall("ops", instance.firewallMatcher, anonymous, securityconfig.FirewallConfig{Override: securityconfig.FirewallOverride{AccessControl: security.NewAccessControl([]security.AccessControlRule{
        accesscontrol.NewExactRule("/metrics", accesscontrol.RuleConfig{Attributes: []string{"ROLE_SCRAPER"}}),
        accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
    }), AccessDecisionManager: security.NewAccessDecisionManager(
        securitycontract.DecisionStrategyAffirmative,
        []securitycontract.Voter{security.NewRoleVoter(security.RoleVoterConfig{})}, security.AccessDecisionManagerConfig{}),
    }})
}

func (instance *routeCoverageTestModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    instance.routesRegistered = true
}

func (instance *routeCoverageTestModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel) []clicontract.Command {
    instance.cliCommandsRegistered = true

    return nil
}

func (instance *routeCoverageTestModule) RegisterHttpRouteBootWarnings(registrar applicationcontract.HttpRouteBootWarningRegistrar) {
    instance.routesSeenAtLateHook = instance.routesRegistered
    instance.cliCommandsSeenAtLateHook = instance.cliCommandsRegistered
    instance.coverage = registrar.PathCoverage("/metrics")
    instance.keptRegistrar = registrar

    if securitycontract.PathCovered != instance.coverage.Verdict {
        registrar.AddBootWarning(applicationcontract.BootWarning{Name: routeCoverageWarningName, Message: routeCoverageWarningMessage, Context: map[string]any{"path": "/metrics"}})
    }
}

var _ applicationcontract.HttpRouteBootWarningModule = (*routeCoverageTestModule)(nil)
var _ applicationcontract.HttpModule = (*routeCoverageTestModule)(nil)

func bootRouteCoverageModule(t *testing.T, moduleInstance *routeCoverageTestModule) *Application {
    t.Helper()

    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.RegisterModule(moduleInstance)

    applicationInstance.bootModuleBootWarnings()
    applicationInstance.bootModulesPostConfigurationResolve()

    return applicationInstance
}

func countBootWarnings(applicationInstance *Application, name string) int {
    count := 0
    for _, bootWarning := range applicationInstance.bootWarnings {
        if name == bootWarning.Name {
            count++
        }
    }

    return count
}

func TestBootModuleHttpRouteBootWarnings_RunsAfterTheRoutesOverTheCompiledSecurity(t *testing.T) {
    cases := []struct {
        name     string
        matcher  securitycontract.Matcher
        expected securitycontract.PathCoverage
        warnings int
    }{
        {"no security declared", nil, securitycontract.PathCoverage{}, 1},
        {"a firewall whose own rule names the path", security.NewSegmentPrefixMatcher("/metrics"), securitycontract.PathCoverage{Verdict: securitycontract.PathCovered, Firewall: "ops", RuleMatched: true}, 0},
        {"a firewall over another tree", security.NewSegmentPrefixMatcher("/api"), securitycontract.PathCoverage{}, 1},
        {"a firewall whose reach is unknown", unclaimedDoorMatcher{}, securitycontract.PathCoverage{Verdict: securitycontract.PathCoverageUnknown, Firewall: "ops"}, 1},
    }

    for _, testCase := range cases {
        moduleInstance := &routeCoverageTestModule{fakeModule: fakeModule{name: "metrics"}, firewallMatcher: testCase.matcher}
        applicationInstance := bootRouteCoverageModule(t, moduleInstance)

        if false == moduleInstance.routesSeenAtLateHook || true == moduleInstance.cliCommandsSeenAtLateHook {
            t.Fatalf("%s: expected the late hook after RegisterHttpRoutes and before RegisterCliCommands", testCase.name)
        }

        if testCase.expected != moduleInstance.coverage {
            t.Fatalf("%s: expected coverage %+v, got %+v", testCase.name, testCase.expected, moduleInstance.coverage)
        }

        if count := countBootWarnings(applicationInstance, routeCoverageWarningName); testCase.warnings != count {
            t.Fatalf("%s: expected %d warnings, got %d in %v", testCase.name, testCase.warnings, count, applicationInstance.bootWarnings)
        }
    }
}

func TestBootModuleHttpRouteBootWarnings_ALateWarningIsJournaledAndHonoursTheIgnoreKeyInBothProcesses(t *testing.T) {
    cases := []struct {
        name     string
        values   map[string]string
        expected int
    }{
        {"every code", map[string]string{}, 1},
        {"the late code ignored", map[string]string{config.BootWarningsIgnoredKey: routeCoverageWarningName}, 0},
    }

    originalArguments := os.Args
    os.Args = []string{"melody"}
    defer func() { os.Args = originalArguments }()

    for _, mode := range []string{config.ModeHttp, config.ModeCli} {
        for _, testCase := range cases {
            logger := &warningRecordingLogger{}
            applicationInstance := newCacheWarningTestApplicationOver(t, mode, testCase.values, logger)
            applicationInstance.modules = []applicationcontract.Module{&routeCoverageTestModule{fakeModule: fakeModule{name: "metrics"}}}
            applicationInstance.bootModuleBootWarnings()
            applicationInstance.refuseUnknownBootWarningCodes()
            applicationInstance.bootModulesPostConfigurationResolve()

            var runErr error
            if config.ModeHttp == mode {
                cancelledContext, cancel := context.WithCancel(context.Background())
                cancel()
                runErr = applicationInstance.runHttp(cancelledContext)
            } else {
                runErr = applicationInstance.runCli()
            }

            if nil != runErr {
                t.Fatalf("%s %s: unexpected run error: %v", mode, testCase.name, runErr)
            }

            if warnings := logger.warningsContaining(routeCoverageWarningMessage); testCase.expected != len(warnings) {
                t.Fatalf("%s %s: expected the late warning journaled %d times, got %v", mode, testCase.name, testCase.expected, warnings)
            }
        }
    }
}

func TestBootModuleHttpRouteBootWarnings_RefusesAModuleThatDeclaresNoCode(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.modules = []applicationcontract.Module{&undeclaringRouteWarningModule{fakeModule: fakeModule{name: "silent"}}}

    refusal := refusalOf(t, func() { applicationInstance.bootModuleHttpRouteBootWarnings() })
    if nil == refusal || "silent" != refusal.Context()["module"] || false == strings.Contains(refusal.Message(), "declares no boot warning code") {
        t.Fatalf("expected the module refused naming it, got %v", refusal)
    }
}

type undeclaringRouteWarningModule struct {
    fakeModule
}

func (instance *undeclaringRouteWarningModule) RegisterHttpRouteBootWarnings(registrar applicationcontract.HttpRouteBootWarningRegistrar) {
}

func TestBootModuleHttpRouteBootWarnings_RefusesAnUndeclaredCodeNamingTheModule(t *testing.T) {
    refusal := refusalOf(t, func() {
        bootRouteCoverageModule(t, &routeCoverageTestModule{fakeModule: fakeModule{name: "metrics"}, undeclared: true})
    })

    if nil == refusal || false == strings.Contains(refusal.Message(), "a module added a boot warning under a name it did not declare") || "metrics" != refusal.Context()["module"] {
        t.Fatalf("expected the undeclared code refused naming the module, got %v", refusal)
    }
}

func TestBootModuleHttpRouteBootWarnings_RefusesARegistrarKeptPastTheHook(t *testing.T) {
    moduleInstance := &routeCoverageTestModule{fakeModule: fakeModule{name: "metrics"}}
    bootRouteCoverageModule(t, moduleInstance)

    for door, call := range map[string]func(){
        "AddBootWarning": func() {
            moduleInstance.keptRegistrar.AddBootWarning(applicationcontract.BootWarning{Name: routeCoverageWarningName, Message: "late"})
        },
        "PathCoverage": func() { moduleInstance.keptRegistrar.PathCoverage("/metrics") },
    } {
        refusal := refusalOf(t, call)
        if nil == refusal || "metrics" != refusal.Context()["module"] || door != refusal.Context()["door"] {
            t.Fatalf("%s: expected the kept registrar refused naming the module and the door, got %v", door, refusal)
        }
    }
}

func TestReservePhaseServices_TheFrameworkPhaseTypesAreRefusedByTypeAtBoot(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.reservePhaseServices()

    serviceContainer := applicationInstance.kernel.ServiceContainer()
    bootScope := serviceContainer.NewBootScope()
    defer func() { _ = bootScope.CloseWithContext(context.Background()) }()

    for serviceType, serviceName := range map[reflect.Type]string{
        reflect.TypeOf((*http.RequestContext)(nil)):                       http.ServiceRequestContext,
        reflect.TypeOf((*httpcontract.RequestContext)(nil)).Elem():        http.ServiceRequestContext,
        reflect.TypeOf((*security.SecurityContext)(nil)):                  securitycontract.ServiceSecurityContext,
        reflect.TypeOf((*ProcessContext)(nil)):                            ServiceProcessContext,
        reflect.TypeOf((*applicationcontract.ProcessContext)(nil)).Elem(): ServiceProcessContext,
    } {
        _, lookupErr := bootScope.GetByType(context.Background(), serviceType)

        var refusal *exception.Error
        if false == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) || false == errors.As(lookupErr, &refusal) || serviceName != refusal.Context()["serviceName"] {
            t.Fatalf("%s: expected the boot scope to refuse it naming %s, got %v", serviceType, serviceName, lookupErr)
        }
    }
}

func TestReservePhaseServices_TheSecurityContextIsAPhaseValueOfARequestAndOfARun(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.reservePhaseServices()

    serviceContainer := applicationInstance.kernel.ServiceContainer()
    securityContextType := reflect.TypeOf((*security.SecurityContext)(nil))

    for _, kind := range []containercontract.Kind{containercontract.KindRequest, containercontract.KindRun} {
        scopeInstance := serviceContainer.NewScope()
        if containercontract.KindRequest == kind {
            runtime.NewRequest(context.Background(), scopeInstance)
        } else {
            runtime.NewRun(context.Background(), scopeInstance)
        }

        _, lookupErr := scopeInstance.GetByType(context.Background(), securityContextType)
        if false == errors.Is(lookupErr, container.ErrPhaseServiceNotInstalled) || true == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) {
            t.Fatalf("%s: expected the security context answered not installed, got %v", kind, lookupErr)
        }

        _ = scopeInstance.CloseWithContext(context.Background())
    }
}

func TestReservePhaseServices_ARequestContextInstalledResolvesUnderItsContractType(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.reservePhaseServices()

    requestScope := applicationInstance.kernel.ServiceContainer().NewScope()
    runtime.NewRequest(context.Background(), requestScope)
    defer func() { _ = requestScope.CloseWithContext(context.Background()) }()

    installed := &http.RequestContext{}
    if overrideErr := requestScope.OverrideProtectedInstance(http.ServiceRequestContext, installed, containercontract.OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    resolved, lookupErr := requestScope.GetByType(context.Background(), reflect.TypeOf((*httpcontract.RequestContext)(nil)).Elem())
    if nil != lookupErr || any(installed) != resolved {
        t.Fatalf("expected the installed request context under its contract type, got %v %v", resolved, lookupErr)
    }
}

func TestReservePhaseServices_AnOwnRegistrationUnderAFrameworkPhaseContractIsRefusedNamingBoth(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.reservePhaseServices()

    registerErr := applicationInstance.kernel.ServiceContainer().Register(
        "app.own.request_context",
        func(resolver containercontract.Resolver) (httpcontract.RequestContext, error) {
            return &http.RequestContext{}, nil
        },
        containercontract.RegisterOptions{},
    )

    var refusal *exception.Error
    if false == errors.Is(registerErr, container.ErrPhaseServiceTypeReserved) || false == errors.As(registerErr, &refusal) || "app.own.request_context" != refusal.Context()["serviceName"] || http.ServiceRequestContext != refusal.Context()["reservedName"] {
        t.Fatalf("expected the registration refused naming both names, got %v", registerErr)
    }
}

func TestApplicationReservePhaseServiceType_RefusesTheFrameworkNamesAndBindsAnOwnName(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)

    for _, serviceName := range []string{http.ServiceRequestContext, securitycontract.ServiceSecurityContext, ServiceProcessContext} {
        if bindErr := applicationInstance.ReservePhaseServiceType(serviceName, reflect.TypeOf(struct{}{})); nil == bindErr {
            t.Fatalf("expected %s refused", serviceName)
        }
    }

    type ownPhaseValue struct{}
    if reserveErr := applicationInstance.ReservePhaseService("app.phase.own", containercontract.KindRequest); nil != reserveErr {
        t.Fatalf("unexpected reserve error: %v", reserveErr)
    }

    if bindErr := applicationInstance.ReservePhaseServiceType("app.phase.own", reflect.TypeOf(ownPhaseValue{})); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }

    bootScope := applicationInstance.kernel.ServiceContainer().NewBootScope()
    defer func() { _ = bootScope.CloseWithContext(context.Background()) }()

    if _, lookupErr := bootScope.GetByType(context.Background(), reflect.TypeOf(&ownPhaseValue{})); false == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) {
        t.Fatalf("expected the own type refused at boot, got %v", lookupErr)
    }

    applicationInstance.registrationsSealed = true
    if refusal := refusalOf(t, func() { _ = applicationInstance.ReservePhaseServiceType("app.phase.own", reflect.TypeOf(ownPhaseValue{})) }); nil == refusal {
        t.Fatalf("expected a bind after the registrations are sealed refused by panic")
    }
}
