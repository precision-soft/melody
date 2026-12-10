package pipeline

import (
    "errors"
    "fmt"
    "strings"
    "testing"

    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

func TestOrderDefinitions_DuplicateNamesAreNotACycle(t *testing.T) {
    first := HttpMiddlewareDefinition{Name: "audit", AllowDuplicates: true}
    second := HttpMiddlewareDefinition{Name: "audit", AllowDuplicates: true}

    ordered, missingReferences, cycleDetected := orderDefinitions([]*HttpMiddlewareDefinition{&first, &second})

    if true == cycleDetected {
        t.Fatalf("two same-named definitions with no edges form no cycle")
    }
    if 0 != len(missingReferences) {
        t.Fatalf("expected no missing references, got %v", missingReferences)
    }
    if 2 != len(ordered) {
        t.Fatalf("expected both duplicates to survive ordering, got %d", len(ordered))
    }
}

func TestOrderDefinitions_RealCycleIsDetected(t *testing.T) {
    first := HttpMiddlewareDefinition{Name: "a", Before: []string{"b"}}
    second := HttpMiddlewareDefinition{Name: "b", Before: []string{"a"}}

    _, _, cycleDetected := orderDefinitions([]*HttpMiddlewareDefinition{&first, &second})

    if false == cycleDetected {
        t.Fatalf("a mutual before-dependency is a cycle")
    }
}

func TestOrderDefinitions_EqualPriorityKeepsRegistrationOrder(t *testing.T) {
    definitions := make([]*HttpMiddlewareDefinition, 0, 12)
    expected := make([]string, 0, 12)

    for index := 1; index <= 12; index++ {
        name := fmt.Sprintf("middleware.%d.0", index)
        definitions = append(definitions, &HttpMiddlewareDefinition{Name: name})
        expected = append(expected, name)
    }

    ordered, _, cycleDetected := orderDefinitions(definitions)

    if true == cycleDetected {
        t.Fatalf("independent definitions form no cycle")
    }
    if len(expected) != len(ordered) {
        t.Fatalf("expected %d definitions, got %d", len(expected), len(ordered))
    }

    for index, definition := range ordered {
        if expected[index] != definition.Name {
            t.Fatalf("position %d holds %q, expected %q; full order %v", index, definition.Name, expected[index], orderedNames(ordered))
        }
    }
}

func TestOrderDefinitions_TheHigherPriorityRunsFirst(t *testing.T) {
    inner := HttpMiddlewareDefinition{Name: "inner", Priority: -5}
    middle := HttpMiddlewareDefinition{Name: "middle"}
    outer := HttpMiddlewareDefinition{Name: "outer", Priority: 1000}

    ordered, _, cycleDetected := orderDefinitions([]*HttpMiddlewareDefinition{&inner, &middle, &outer})

    if true == cycleDetected {
        t.Fatalf("independent definitions form no cycle")
    }
    if names := strings.Join(orderedNames(ordered), ","); "outer,middle,inner" != names {
        t.Fatalf("expected the higher priority further out, got %s", names)
    }
}

func TestOrderDefinitions_ACycleFallsBackToTheHigherPriorityFirst(t *testing.T) {
    low := HttpMiddlewareDefinition{Name: "low", Priority: 1, Before: []string{"high"}}
    high := HttpMiddlewareDefinition{Name: "high", Priority: 2, Before: []string{"low"}}

    ordered, _, cycleDetected := orderDefinitions([]*HttpMiddlewareDefinition{&low, &high})

    if false == cycleDetected {
        t.Fatalf("a mutual before-dependency is a cycle")
    }
    if names := strings.Join(orderedNames(ordered), ","); "high,low" != names {
        t.Fatalf("expected the cycle fallback to put the higher priority first, got %s", names)
    }
}

func TestOrderDefinitions_EqualPriorityDoesNotFavourFactoriesOverMiddlewares(t *testing.T) {
    registered := HttpMiddlewareDefinition{Name: "middleware.1.0"}
    fromFactory := HttpMiddlewareDefinition{Name: "factory.2.0"}

    ordered, _, _ := orderDefinitions([]*HttpMiddlewareDefinition{&registered, &fromFactory})

    if 2 != len(ordered) {
        t.Fatalf("expected both definitions, got %d", len(ordered))
    }
    if "middleware.1.0" != ordered[0].Name {
        t.Fatalf("the first registered definition must stay outermost, got %v", orderedNames(ordered))
    }
}

func TestOrderDefinitions_EdgesStillOverrideRegistrationOrder(t *testing.T) {
    first := HttpMiddlewareDefinition{Name: "middleware.1.0", Before: []string{}, After: []string{"middleware.2.0"}}
    second := HttpMiddlewareDefinition{Name: "middleware.2.0"}

    ordered, missingReferences, cycleDetected := orderDefinitions([]*HttpMiddlewareDefinition{&first, &second})

    if true == cycleDetected {
        t.Fatalf("a single after-edge forms no cycle")
    }
    if 0 != len(missingReferences) {
        t.Fatalf("expected no missing references, got %v", missingReferences)
    }
    if "middleware.2.0" != ordered[0].Name {
        t.Fatalf("an explicit after-edge must beat registration order, got %v", orderedNames(ordered))
    }
}

func orderedNames(definitions []*HttpMiddlewareDefinition) []string {
    names := make([]string, 0, len(definitions))
    for _, definition := range definitions {
        names = append(names, definition.Name)
    }

    return names
}

type gatingTestKernel struct {
    environment string
}

func (instance *gatingTestKernel) Environment() string { return instance.environment }

func (instance *gatingTestKernel) DebugMode() bool { return false }

func (instance *gatingTestKernel) ServiceContainer() containercontract.Container { return nil }

func (instance *gatingTestKernel) EventDispatcher() eventcontract.EventDispatcher { return nil }

func (instance *gatingTestKernel) Config() configcontract.Configuration { return nil }

func (instance *gatingTestKernel) HttpRouter() httpcontract.Router { return nil }

func (instance *gatingTestKernel) BootRuntime() containercontract.Runtime { return nil }

func (instance *gatingTestKernel) Clock() clockcontract.Clock { return nil }

var _ kernelcontract.Kernel = (*gatingTestKernel)(nil)

func passthroughFactory() MiddlewareFactory {
    return func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
        return func(next httpcontract.Handler) httpcontract.Handler { return next }, nil
    }
}

func buildIn(environment string, definitions ...HttpMiddlewareDefinition) ([]httpcontract.Middleware, *MiddlewareBuildReport, error) {
    return NewBuilder(definitions).Build(&gatingTestKernel{environment: environment}, "http")
}

func TestBuild_RefusesAlwaysOnMiddlewareReferencingEnvironmentGatedOne(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}

    _, _, buildErr := buildIn("dev", audit, profiler)
    if nil == buildErr {
        t.Fatalf("an always-on middleware may not reference a dev-only one; the pipeline would refuse to boot in prod")
    }

    message := buildErr.Error()
    if false == strings.Contains(message, "audit") || false == strings.Contains(message, "profiler") {
        t.Fatalf("the error must name both definitions, got: %s", message)
    }
    if false == strings.Contains(message, "dev") {
        t.Fatalf("the error must name the gating that makes the reference unsatisfiable, got: %s", message)
    }
}

func TestBuild_RefusesTheSameReferenceInEveryEnvironment(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}

    _, _, devErr := buildIn("dev", audit, profiler)
    _, _, prodErr := buildIn("prod", audit, profiler)

    if nil == devErr || nil == prodErr {
        t.Fatalf("the reference must be refused in both environments, got dev=%v prod=%v", devErr, prodErr)
    }
    if devErr.Error() != prodErr.Error() {
        t.Fatalf("the refusal must not depend on the environment being booted:\n dev: %s\nprod: %s", devErr.Error(), prodErr.Error())
    }
}

func TestBuild_AllowsReferenceWithinTheSameEnvironmentSet(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}

    for _, environment := range []string{"dev", "prod"} {
        middlewares, _, buildErr := buildIn(environment, audit, profiler)
        if nil != buildErr {
            t.Fatalf("a dev-only reference to a dev-only middleware is satisfiable, got in %s: %v", environment, buildErr)
        }

        expected := 2
        if "dev" != environment {
            expected = 0
        }
        if expected != len(middlewares) {
            t.Fatalf("expected %d middlewares in %s, got %d", expected, environment, len(middlewares))
        }
    }
}

func TestBuild_AllowsReferenceToBroaderEnvironmentSet(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev", "prod"}, Factory: passthroughFactory()}

    if _, _, buildErr := buildIn("dev", audit, profiler); nil != buildErr {
        t.Fatalf("a dev-only reference to a dev-and-prod middleware is satisfiable, got: %v", buildErr)
    }
    if _, _, buildErr := buildIn("prod", audit, profiler); nil != buildErr {
        t.Fatalf("the same declarations must build in prod, got: %v", buildErr)
    }
}

func TestBuild_AllowsReferenceToUngatedMiddleware(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, Factory: passthroughFactory()}

    if _, _, buildErr := buildIn("dev", audit, profiler); nil != buildErr {
        t.Fatalf("a reference to an always-on middleware is satisfiable, got: %v", buildErr)
    }
}

func TestBuild_RefusesGatedReferenceExpressedAsAfter(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", After: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}

    if _, _, buildErr := buildIn("dev", audit, profiler); nil == buildErr {
        t.Fatalf("an after reference to a dev-only middleware is unsatisfiable just as a before one is")
    }
}

func TestBuild_AllowsReferenceAcrossGroupsTheBuildDoesNotAskFor(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http", "admin"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, Factory: passthroughFactory()}

    middlewares, _, buildErr := buildIn("dev", audit, profiler)
    if nil != buildErr {
        t.Fatalf("both definitions are selected for the group being built, so the reference resolves, got: %v", buildErr)
    }

    if 2 != len(middlewares) {
        t.Fatalf("expected both middlewares in the built chain, got %d", len(middlewares))
    }
}

func TestBuild_AllowsReferenceToBroaderGroupSet(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http", "admin"}, Factory: passthroughFactory()}

    if _, _, buildErr := buildIn("dev", audit, profiler); nil != buildErr {
        t.Fatalf("a reference to a middleware registered in more groups is satisfiable, got: %v", buildErr)
    }
}

func TestBuild_KeepsMissingReferenceErrorForUnknownName(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"nowhere"}, Groups: []string{"http"}, Factory: passthroughFactory()}

    _, report, buildErr := buildIn("dev", audit)
    if nil == buildErr {
        t.Fatalf("a reference to a name no definition carries is still an error")
    }
    if false == strings.Contains(buildErr.Error(), "missing references") {
        t.Fatalf("expected the missing-reference diagnosis, got: %s", buildErr.Error())
    }
    if 1 != len(report.MissingReference()) || "nowhere" != report.MissingReference()[0] {
        t.Fatalf("expected the unknown name in the report, got: %v", report.MissingReference())
    }
}

func TestBuild_AllowsReferenceWhenOneDuplicateCoversTheReferrer(t *testing.T) {
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    devProfiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory(), AllowDuplicates: true}
    alwaysProfiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, Factory: passthroughFactory(), AllowDuplicates: true}

    if _, _, buildErr := buildIn("prod", audit, devProfiler, alwaysProfiler); nil != buildErr {
        t.Fatalf("one always-on definition of the referenced name makes the reference satisfiable, got: %v", buildErr)
    }
}

func TestBuild_LeavesUngatedPipelinesAlone(t *testing.T) {
    first := HttpMiddlewareDefinition{Name: "middleware.1.0", Before: []string{}, After: []string{"middleware.2.0"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    second := HttpMiddlewareDefinition{Name: "middleware.2.0", Groups: []string{"http"}, Factory: passthroughFactory()}

    middlewares, _, buildErr := buildIn("prod", first, second)
    if nil != buildErr {
        t.Fatalf("unexpected error: %v", buildErr)
    }
    if 2 != len(middlewares) {
        t.Fatalf("expected both middlewares, got %d", len(middlewares))
    }
}

func TestBuild_AcceptsAReferenceCoveredByTheUnionOfSameNamedDefinitions(t *testing.T) {
    developmentAuth := HttpMiddlewareDefinition{Name: "auth", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory(), AllowDuplicates: true}
    productionAuth := HttpMiddlewareDefinition{Name: "auth", Groups: []string{"http"}, EnabledEnvironments: []string{"prod"}, Factory: passthroughFactory(), AllowDuplicates: true}
    audit := HttpMiddlewareDefinition{Name: "audit", After: []string{"auth"}, Groups: []string{"http"}, Factory: passthroughFactory()}

    for _, environment := range []string{"dev", "prod"} {
        if _, _, buildErr := buildIn(environment, developmentAuth, productionAuth, audit); nil != buildErr {
            t.Fatalf("environment %q: the two auth registrations cover every environment between them, so the reference is satisfiable: %v", environment, buildErr)
        }
    }
}

func TestBuild_StillRefusesAReferenceTheUnionDoesNotCover(t *testing.T) {
    developmentAuth := HttpMiddlewareDefinition{Name: "auth", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory(), AllowDuplicates: true}
    secondDevelopmentAuth := HttpMiddlewareDefinition{Name: "auth", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory(), AllowDuplicates: true}
    audit := HttpMiddlewareDefinition{Name: "audit", After: []string{"auth"}, Groups: []string{"http"}, Factory: passthroughFactory()}

    _, _, buildErr := buildIn("dev", developmentAuth, secondDevelopmentAuth, audit)
    if nil == buildErr {
        t.Fatal("an always-on referrer is not covered by registrations confined to dev; production carries none of them")
    }
}

func TestBuild_GatingOfAnotherGroupDoesNotRefuseThisOne(t *testing.T) {
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"api"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}
    audit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"api"}, Factory: passthroughFactory()}
    page := HttpMiddlewareDefinition{Name: "page", Groups: []string{"web"}, Factory: passthroughFactory()}

    if _, _, buildErr := NewBuilder([]HttpMiddlewareDefinition{profiler, audit, page}).Build(&gatingTestKernel{environment: "dev"}, "web"); nil != buildErr {
        t.Fatalf("the web group assembles neither definition of the api pair, so their gating cannot make it unbuildable: %v", buildErr)
    }

    if _, _, buildErr := NewBuilder([]HttpMiddlewareDefinition{profiler, audit, page}).Build(&gatingTestKernel{environment: "dev"}, "api"); nil == buildErr {
        t.Fatal("the api group does carry the pair, so the unsatisfiable reference must still be refused there")
    }
}

func TestBuilderDescribe_MirrorsTheNilFactoryRefusalOfBuild(t *testing.T) {
    builder := NewBuilder([]HttpMiddlewareDefinition{{Name: "broken"}})

    _, _, describeErr := builder.Describe("dev", "")
    if nil == describeErr || false == strings.Contains(describeErr.Error(), "middleware factory is nil") {
        t.Fatalf("expected the description to refuse the definition the build refuses, got %v", describeErr)
    }
}

func TestBuilder_KeepsTheReportWhenAFactoryFails(t *testing.T) {
    builder := NewBuilder([]HttpMiddlewareDefinition{
        HttpMiddlewareDefinition{
            Name:     "failing",
            Priority: 10,
            Factory: func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
                return nil, fmt.Errorf("factory exploded")
            },
        },
    })

    _, report, buildErr := builder.Build(&gatingTestKernel{environment: "dev"}, "")
    if nil == buildErr {
        t.Fatalf("expected the factory failure to surface")
    }

    if nil == report {
        t.Fatalf("expected the report to travel with the refusal")
    }
}

func TestBuilder_RecordsAMiddlewareItsFactoryDeclinedToBuildAsInactive(t *testing.T) {
    builder := NewBuilder([]HttpMiddlewareDefinition{
        HttpMiddlewareDefinition{
            Name:     "declined",
            Priority: 10,
            Factory: func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
                return nil, nil
            },
        },
    })

    middlewares, report, buildErr := builder.Build(&gatingTestKernel{environment: "dev"}, "")
    if nil != buildErr {
        t.Fatalf("build: %v", buildErr)
    }

    if 0 != len(middlewares) {
        t.Fatalf("expected no middleware in the chain, got %d", len(middlewares))
    }

    found := false
    for _, inactive := range report.Inactive() {
        if "declined" == inactive.Name() {
            found = true
        }
    }

    if false == found {
        t.Fatalf("expected the declined middleware to be reported inactive, got %+v", report.Inactive())
    }

    for _, selectedName := range report.SelectedNames() {
        if "declined" == selectedName {
            t.Fatalf("a middleware that was never built must not be reported as selected")
        }
    }
}

func TestBuilder_AddAppendsToWhatTheBuilderAlreadyHolds(t *testing.T) {
    first := HttpMiddlewareDefinition{Name: "security", Priority: 10, Factory: passthroughFactory()}
    second := HttpMiddlewareDefinition{Name: "rate_limit", Priority: 20, Factory: passthroughFactory()}

    builder := NewBuilder([]HttpMiddlewareDefinition{first})

    builder.Add([]HttpMiddlewareDefinition{second})

    if 2 != len(builder.definitions) {
        t.Fatalf("expected both definitions to be held, got: %d", len(builder.definitions))
    }

    if "security" != builder.definitions[0].Name || "rate_limit" != builder.definitions[1].Name {
        t.Fatalf("expected Add to append after what the builder already held")
    }
}

func TestBuilder_AddOfNothingLeavesTheBuilderUntouched(t *testing.T) {
    first := HttpMiddlewareDefinition{Name: "security", Priority: 10, Factory: passthroughFactory()}

    builder := NewBuilder([]HttpMiddlewareDefinition{first})

    builder.Add(nil)

    if 1 != len(builder.definitions) {
        t.Fatalf("expected an empty Add to change nothing, got: %d", len(builder.definitions))
    }

    builder.Add([]HttpMiddlewareDefinition{})

    if 1 != len(builder.definitions) {
        t.Fatalf("expected an empty slice to change nothing, got: %d", len(builder.definitions))
    }
}

func TestBuilder_AddedDefinitionReachesTheBuiltPipeline(t *testing.T) {
    builder := NewBuilder([]HttpMiddlewareDefinition{
        HttpMiddlewareDefinition{Name: "security", Priority: 10, Factory: passthroughFactory()},
    })

    builder.Add([]HttpMiddlewareDefinition{
        HttpMiddlewareDefinition{Name: "rate_limit", Priority: 20, Factory: passthroughFactory()},
    })

    middlewares, report, err := builder.Build(&gatingTestKernel{environment: "dev"}, "")
    if nil != err {
        t.Fatalf("unexpected build error: %v", err)
    }

    if 2 != len(middlewares) {
        t.Fatalf("expected both middlewares in the pipeline, got: %d", len(middlewares))
    }

    if 2 != len(report.SelectedNames()) {
        t.Fatalf("expected both names in the report, got: %v", report.SelectedNames())
    }
}

func TestBuilder_CopiesTheListsWhenItTakesADefinition(t *testing.T) {
    before := []string{"cors"}
    after := []string{"session"}
    groups := []string{"http"}
    enabledEnvironments := []string{"dev"}

    builder := NewBuilder([]HttpMiddlewareDefinition{{Name: "candidate", Before: before}})
    builder.Add([]HttpMiddlewareDefinition{{Name: "second", After: after, Groups: groups, EnabledEnvironments: enabledEnvironments}})

    before[0] = "x"
    after[0] = "x"
    groups[0] = "x"
    enabledEnvironments[0] = "x"

    if "cors" != builder.definitions[0].Before[0] {
        t.Fatalf("expected the registered before list untouched, got %q", builder.definitions[0].Before[0])
    }

    taken := builder.definitions[1]
    if "session" != taken.After[0] || "http" != taken.Groups[0] || "dev" != taken.EnabledEnvironments[0] {
        t.Fatalf("expected the registered lists untouched, got %v %v %v", taken.After, taken.Groups, taken.EnabledEnvironments)
    }
}

func TestNewBuilder_NilTakesNone(t *testing.T) {
    middlewares, _, buildErr := NewBuilder(nil).Build(&gatingTestKernel{environment: "dev"}, "")
    if nil != buildErr || 0 != len(middlewares) {
        t.Fatalf("expected an empty pipeline, got %d middlewares and %v", len(middlewares), buildErr)
    }
}

func definitionNamed(name string, functionName string) HttpMiddlewareDefinition {
    return HttpMiddlewareDefinition{Name: name, Groups: []string{"http"}, Factory: passthroughFactory(), FunctionName: functionName}
}

func assertSelectionRefused(t *testing.T, refusal error, expectedMessage string, expectedContext map[string]any) {
    t.Helper()

    refusalError, ok := refusal.(*exception.Error)
    if false == ok || nil == refusalError {
        t.Fatalf("expected an *exception.Error, got %v", refusal)
    }

    if expectedMessage != refusalError.Message() {
        t.Fatalf("expected message %q, got %q", expectedMessage, refusalError.Message())
    }

    for key, expected := range expectedContext {
        if expected != refusalError.Context()[key] {
            t.Fatalf("expected context %s = %v, got %v", key, expected, refusalError.Context())
        }
    }
}

func describedFunctionNames(t *testing.T, environment string, definitions ...HttpMiddlewareDefinition) []string {
    t.Helper()

    descriptions, _, describeErr := NewBuilder(definitions).Describe(environment, "http")
    if nil != describeErr {
        t.Fatalf("unexpected error: %v", describeErr)
    }

    functionNames := make([]string, 0, len(descriptions))
    for _, description := range descriptions {
        functionNames = append(functionNames, description.FunctionName)
    }

    return functionNames
}

func TestBuilder_RefusesDefinitionsThatDisagreeOnDuplicates(t *testing.T) {
    single := definitionNamed("audit", "single")
    duplicated := definitionNamed("audit", "duplicated")
    duplicated.AllowDuplicates = true

    for _, order := range []struct {
        name        string
        definitions []HttpMiddlewareDefinition
        earlier     bool
        later       bool
    }{
        {"single first", []HttpMiddlewareDefinition{single, duplicated}, false, true},
        {"duplicated first", []HttpMiddlewareDefinition{duplicated, single}, true, false},
    } {
        expectedContext := map[string]any{
            "middlewareName":         "audit",
            "earlierPosition":        0,
            "earlierAllowDuplicates": order.earlier,
            "laterPosition":          1,
            "laterAllowDuplicates":   order.later,
        }

        _, _, buildErr := NewBuilder(order.definitions).Build(&gatingTestKernel{environment: "dev"}, "http")
        assertSelectionRefused(t, buildErr, "middleware definitions of one name disagree on AllowDuplicates", expectedContext)

        _, _, describeErr := NewBuilder(order.definitions).Describe("dev", "http")
        assertSelectionRefused(t, describeErr, "middleware definitions of one name disagree on AllowDuplicates", expectedContext)
    }
}

func TestBuilder_ADisagreementInAnotherEnvironmentIsNotRefused(t *testing.T) {
    developmentSingle := definitionNamed("audit", "development single")
    developmentSingle.EnabledEnvironments = []string{"dev"}
    duplicated := definitionNamed("audit", "duplicated")
    duplicated.AllowDuplicates = true

    functionNames := describedFunctionNames(t, "prod", developmentSingle, duplicated)
    if 1 != len(functionNames) || "duplicated" != functionNames[0] {
        t.Fatalf("expected only the definition production admits, got %v", functionNames)
    }

    _, _, buildErr := NewBuilder([]HttpMiddlewareDefinition{developmentSingle, duplicated}).Build(&gatingTestKernel{environment: "dev"}, "http")
    assertSelectionRefused(t, buildErr, "middleware definitions of one name disagree on AllowDuplicates", map[string]any{"middlewareName": "audit"})
}

func TestBuilder_ADisagreementInAnotherGroupIsNotRefused(t *testing.T) {
    otherGroupSingle := definitionNamed("audit", "other group single")
    otherGroupSingle.Groups = []string{"api"}
    duplicated := definitionNamed("audit", "duplicated")
    duplicated.AllowDuplicates = true

    functionNames := describedFunctionNames(t, "dev", otherGroupSingle, duplicated)
    if 1 != len(functionNames) || "duplicated" != functionNames[0] {
        t.Fatalf("expected only the definition the group admits, got %v", functionNames)
    }
}

func TestBuilder_TwoSingleDefinitionsKeepTheEarlierAndReportTheLater(t *testing.T) {
    earlier := definitionNamed("audit", "earlier")
    later := definitionNamed("audit", "later")

    descriptions, report, describeErr := NewBuilder([]HttpMiddlewareDefinition{earlier, later}).Describe("dev", "http")
    if nil != describeErr {
        t.Fatalf("unexpected error: %v", describeErr)
    }

    if 1 != len(descriptions) || "earlier" != descriptions[0].FunctionName {
        t.Fatalf("expected the earlier definition alone, got %v", descriptions)
    }

    inactive := report.Inactive()
    if 1 != len(inactive) || "audit" != inactive[0].Name() || "skipped: duplicate definition" != inactive[0].Reason() {
        t.Fatalf("expected the later definition reported as a skipped duplicate, got %v", inactive)
    }
}

func TestBuilder_TwoDuplicatedDefinitionsBothRun(t *testing.T) {
    earlier := definitionNamed("audit", "earlier")
    earlier.AllowDuplicates = true
    later := definitionNamed("audit", "later")
    later.AllowDuplicates = true

    functionNames := describedFunctionNames(t, "dev", earlier, later)
    if 2 != len(functionNames) || "earlier" != functionNames[0] || "later" != functionNames[1] {
        t.Fatalf("expected both definitions in order, got %v", functionNames)
    }
}

func TestBuilder_AReplacementTakesTheSlotOfTheEarlierDefinition(t *testing.T) {
    replaced := definitionNamed("audit", "replaced")
    neighbour := definitionNamed("tracing", "neighbour")
    replacement := definitionNamed("audit", "replacement")
    replacement.ReplaceExisting = true

    functionNames := describedFunctionNames(t, "dev", replaced, neighbour, replacement)
    if 2 != len(functionNames) || "replacement" != functionNames[0] || "neighbour" != functionNames[1] {
        t.Fatalf("expected the replacement in the replaced definition's slot, got %v", functionNames)
    }
}

func TestBuilder_AReplacedDefinitionIsReportedInactive(t *testing.T) {
    replaced := definitionNamed("audit", "replaced")
    replacement := definitionNamed("audit", "replacement")
    replacement.ReplaceExisting = true

    _, report, describeErr := NewBuilder([]HttpMiddlewareDefinition{replaced, replacement}).Describe("dev", "http")
    if nil != describeErr {
        t.Fatalf("unexpected error: %v", describeErr)
    }

    inactive := report.Inactive()
    if 1 != len(inactive) || "audit" != inactive[0].Name() || "replaced: by a later definition" != inactive[0].Reason() {
        t.Fatalf("expected the replaced definition reported with its reason, got %v", inactive)
    }
}

func TestBuilder_AReplacementOfADuplicatedDefinitionAdmittedOnceIsAccepted(t *testing.T) {
    replaced := definitionNamed("audit", "replaced")
    replaced.AllowDuplicates = true
    replacement := definitionNamed("audit", "replacement")
    replacement.ReplaceExisting = true

    functionNames := describedFunctionNames(t, "dev", replaced, replacement)
    if 1 != len(functionNames) || "replacement" != functionNames[0] {
        t.Fatalf("expected the replacement alone, got %v", functionNames)
    }
}

func TestBuilder_RefusesAReplacementOfADuplicatedName(t *testing.T) {
    first := definitionNamed("audit", "first")
    first.AllowDuplicates = true
    second := definitionNamed("audit", "second")
    second.AllowDuplicates = true
    replacement := definitionNamed("audit", "replacement")
    replacement.ReplaceExisting = true

    _, _, describeErr := NewBuilder([]HttpMiddlewareDefinition{first, second, replacement}).Describe("dev", "http")
    assertSelectionRefused(t, describeErr, "middleware definition replaces a name admitted more than once", map[string]any{"middlewareName": "audit", "position": 2, "admittedCount": 2})
}

func TestBuilder_ADuplicatedDefinitionAfterAReplacementDisagreesWithIt(t *testing.T) {
    replaced := definitionNamed("audit", "replaced")
    replaced.AllowDuplicates = true
    replacement := definitionNamed("audit", "replacement")
    replacement.ReplaceExisting = true
    duplicated := definitionNamed("audit", "duplicated")
    duplicated.AllowDuplicates = true

    _, _, describeErr := NewBuilder([]HttpMiddlewareDefinition{replaced, replacement, duplicated}).Describe("dev", "http")
    assertSelectionRefused(t, describeErr, "middleware definitions of one name disagree on AllowDuplicates", map[string]any{"middlewareName": "audit", "earlierPosition": 1, "earlierAllowDuplicates": false, "laterPosition": 2})
}

func TestBuilder_RefusesADefinitionThatBothReplacesAndAllowsDuplicates(t *testing.T) {
    contradictory := definitionNamed("audit", "contradictory")
    contradictory.ReplaceExisting = true
    contradictory.AllowDuplicates = true

    _, _, buildErr := NewBuilder([]HttpMiddlewareDefinition{contradictory}).Build(&gatingTestKernel{environment: "dev"}, "http")
    assertSelectionRefused(t, buildErr, "middleware definition both replaces an existing one and allows duplicates", map[string]any{"middlewareName": "audit", "position": 0})

    contradictory.EnabledEnvironments = []string{"prod"}
    _, _, describeErr := NewBuilder([]HttpMiddlewareDefinition{contradictory}).Describe("dev", "http")
    assertSelectionRefused(t, describeErr, "middleware definition both replaces an existing one and allows duplicates", map[string]any{"middlewareName": "audit"})
}

func TestBuilder_AFactoryRefusalNamesTheModuleOnlyWhenTheDefinitionCarriesOne(t *testing.T) {
    factoryErr := errors.New("the factory failed")
    failingFactory := func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
        return nil, factoryErr
    }

    for _, testCase := range []struct {
        definition         HttpMiddlewareDefinition
        expectedModuleName any
        expectedPresent    bool
    }{
        {definition: HttpMiddlewareDefinition{Name: "audit", Factory: failingFactory, Module: "billing"}, expectedModuleName: "billing", expectedPresent: true},
        {definition: HttpMiddlewareDefinition{Name: "audit", Factory: failingFactory}, expectedPresent: false},
        {definition: HttpMiddlewareDefinition{Name: "audit", Module: "billing"}, expectedModuleName: "billing", expectedPresent: true},
    } {
        _, _, buildErr := NewBuilder([]HttpMiddlewareDefinition{testCase.definition}).Build(&gatingTestKernel{environment: "dev"}, "http")

        var exceptionErr *exception.Error
        if false == errors.As(buildErr, &exceptionErr) || "audit" != exceptionErr.Context()["middlewareName"] {
            t.Fatalf("expected the refusal to name the middleware, got %v", buildErr)
        }

        moduleName, present := exceptionErr.Context()["moduleName"]
        if testCase.expectedPresent != present || (true == present && testCase.expectedModuleName != moduleName) {
            t.Fatalf("expected moduleName %v present %v, got %v present %v", testCase.expectedModuleName, testCase.expectedPresent, moduleName, present)
        }

        if nil != testCase.definition.Factory && false == errors.Is(buildErr, factoryErr) {
            t.Fatalf("expected the factory's error reachable, got %v", buildErr)
        }
    }
}

func TestNewBuilder_ADefinitionWithAnEmptyNameIsRefused(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected the empty name refused")
        }

        var refusal *exception.Error
        if false == errors.As(recoveredErr, &refusal) || 1 != refusal.Context()["position"] {
            t.Fatalf("expected the refusal to name the position, got %v", recoveredErr)
        }
    }()

    NewBuilder([]HttpMiddlewareDefinition{{Name: "first"}, {Name: ""}})
}

func TestBuilder_DuplicatesOfOneNameWithAnotherPriority_Refused(t *testing.T) {
    first := definitionNamed("audit", "first")
    first.AllowDuplicates = true
    first.Priority = 10
    second := definitionNamed("audit", "second")
    second.AllowDuplicates = true
    second.Priority = 20

    _, _, buildErr := NewBuilder([]HttpMiddlewareDefinition{first, second}).Build(&gatingTestKernel{environment: "prod"}, "http")
    assertSelectionRefused(t, buildErr, "middleware definitions of one name disagree on Priority", map[string]any{"middlewareName": "audit", "earlierPriority": 10, "laterPriority": 20})

    second.Priority = 10
    functionNames := describedFunctionNames(t, "prod", first, second)
    if 2 != len(functionNames) {
        t.Fatalf("expected both duplicates of one priority admitted, got %v", functionNames)
    }
}

func TestBuilder_Add_RefusesAnEnvironmentNoConfigurationAdmits(t *testing.T) {
    for _, environment := range []string{"production", "Prod", ""} {
        var recovered any
        func() {
            defer func() {
                recovered = recover()
            }()

            NewBuilder([]HttpMiddlewareDefinition{{Name: "audit", EnabledEnvironments: []string{"dev", environment}}})
        }()

        refusal, isRefusal := recovered.(*exception.Error)
        if false == isRefusal || "HttpMiddlewareDefinition.EnabledEnvironments" != refusal.Context()["field"] || environment != refusal.Context()["environment"] {
            t.Fatalf("expected %q refused naming the field, got %v", environment, recovered)
        }
    }

    NewBuilder([]HttpMiddlewareDefinition{{Name: "audit", EnabledEnvironments: []string{"dev", "prod"}}})
}

func TestBuild_ADefinitionAReplacementOrADuplicateDropsRefersNothing(t *testing.T) {
    profiler := HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"http"}, EnabledEnvironments: []string{"dev"}, Factory: passthroughFactory()}
    replacedAudit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    replacingAudit := HttpMiddlewareDefinition{Name: "audit", Groups: []string{"http"}, Factory: passthroughFactory(), ReplaceExisting: true}
    skippedAudit := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory()}
    keptAudit := HttpMiddlewareDefinition{Name: "audit", Groups: []string{"http"}, Factory: passthroughFactory()}

    for _, environment := range []string{"dev", "prod"} {
        _, report, buildErr := buildIn(environment, replacedAudit, profiler, replacingAudit)
        if nil != buildErr {
            t.Fatalf("%s: expected the replaced definition's reference ignored, got %v", environment, buildErr)
        }

        if "http" != report.RequestedGroup() || environment != report.KernelEnvironment() {
            t.Fatalf("%s: expected the report to name the group and the environment, got %q %q", environment, report.RequestedGroup(), report.KernelEnvironment())
        }

        if _, _, buildErr := buildIn(environment, keptAudit, profiler, skippedAudit); nil != buildErr {
            t.Fatalf("%s: expected the skipped duplicate's reference ignored, got %v", environment, buildErr)
        }
    }

    referringReplacement := HttpMiddlewareDefinition{Name: "audit", Before: []string{"profiler"}, Groups: []string{"http"}, Factory: passthroughFactory(), ReplaceExisting: true}
    if _, _, buildErr := buildIn("dev", keptAudit, profiler, referringReplacement); nil == buildErr {
        t.Fatalf("expected the selected definition's reference still judged in every environment")
    }
}
