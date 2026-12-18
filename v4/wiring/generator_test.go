package wiring

import (
    "context"
    "errors"
    "go/ast"
    "go/format"
    "go/parser"
    "go/token"
    "io/fs"
    "os"
    "path/filepath"
    "reflect"
    "slices"
    "strings"
    "testing"
    "unicode"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

const (
    fixtureImportPath       = "github.com/precision-soft/melody/v4/wiring/internal/fixture/domain"
    fixtureDirectory        = "wiring/internal/fixture/domain"
    fixtureGoldenFile       = "internal/fixture/wiring/wiring_gen.go"
    fixtureProjectDirectory = ".."
)

func newFixtureBindSet() *BindSet {
    bindSet := NewBindSet()

    bindSet.Name("stageEnv", "fixture.stage_env")

    bindSet.Package(fixtureImportPath, fixtureDirectory).
        Name("sessionTtl", "fixture.session_ttl").
        Name("apiUrl", "fixture.api_url").
        Name("retryCount", "fixture.retry_count").
        Name("maxAttempts", "fixture.max_attempts").
        Name("refreshBudget", "fixture.refresh_budget")

    return bindSet
}

func generateFixture(t *testing.T, bindSet *BindSet) (string, *GenerateReport) {
    t.Helper()

    source, report, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          bindSet,
        Config:           GenerateConfig{PackageName: "wiring", FunctionName: "RegisterFixtureServices"},
    })
    if nil != generateErr {
        t.Fatalf("expected the fixture to generate, got %v", generateErr)
    }

    return source, report
}

func TestGenerate_MatchesTheCommittedFixtureOutput(t *testing.T) {
    source, _ := generateFixture(t, newFixtureBindSet())

    golden, readErr := os.ReadFile(fixtureGoldenFile)
    if nil != readErr {
        t.Fatalf("could not read the golden file: %v", readErr)
    }

    if string(golden) != source {
        t.Fatalf("the generated wiring drifted from the committed fixture; regenerate %s", fixtureGoldenFile)
    }
}

func TestGenerate_ProducesParsableSource(t *testing.T) {
    source, _ := generateFixture(t, newFixtureBindSet())

    _, parseErr := parser.ParseFile(token.NewFileSet(), "wiring_gen.go", source, parser.AllErrors)
    if nil != parseErr {
        t.Fatalf("the generated source does not parse: %v", parseErr)
    }
}

func TestGenerate_IsAFixedPointOfGofmt(t *testing.T) {
    fixtureSource, _ := generateFixture(t, newFixtureBindSet())

    scopedSource, _, scopedErr := generateScopedFixture(t, "RegisterScopedFixtureServices", "")
    if nil != scopedErr {
        t.Fatalf("expected the scoped fixture to generate, got %v", scopedErr)
    }

    for name, source := range map[string]string{"fixture": fixtureSource, "scoped fixture": scopedSource} {
        formatted, formatErr := format.Source([]byte(source))
        if nil != formatErr {
            t.Fatalf("the %s source does not format: %v", name, formatErr)
        }

        if string(formatted) != source {
            t.Fatalf("the %s source is not in gofmt's form; gofmt would rewrite it", name)
        }
    }
}

func TestGenerate_ReportsSkippedConstructorsWithAReason(t *testing.T) {
    _, report := generateFixture(t, newFixtureBindSet())

    reasonByName := make(map[string]string)
    for _, skipped := range report.Skipped {
        reasonByName[skipped.Name] = skipped.Reason
    }

    for _, name := range []string{"NewGenericHolder", "NewVariadicService", "NewMigrationRunner", "NewToken"} {
        reason, exists := reasonByName[name]
        if false == exists {
            t.Fatalf("expected %s to be reported as skipped", name)
        }

        if "" == reason {
            t.Fatalf("expected a reason for skipping %s", name)
        }
    }
}

func TestGenerate_HonoursDirectives(t *testing.T) {
    source, report := generateFixture(t, newFixtureBindSet())

    for _, name := range []string{"NewExcludedByDirective", "NewUserFixture"} {
        if true == strings.Contains(source, name) {
            t.Fatalf("expected %s to be absent from the generated wiring", name)
        }

        for _, skipped := range report.Skipped {
            if name == skipped.Name {
                t.Fatalf("expected %s to be excluded rather than reported as unwireable", name)
            }
        }
    }

    if false == strings.Contains(source, `configuration.Get("fixture.reporting_url")`) {
        t.Fatalf("expected the bind directive to supply the reporting url parameter")
    }
}

func TestGenerate_ReportsBindsThatMatchedNothing(t *testing.T) {
    bindSet := newFixtureBindSet()
    bindSet.Name("airbnbClientID", "fixture.airbnb_client_id")
    bindSet.Packages()[0].Name("sesionTtl", "fixture.session_ttl")

    _, report := generateFixture(t, bindSet)

    unused := strings.Join(report.UnusedBinds, " ")

    if false == strings.Contains(unused, "airbnbClientID") {
        t.Fatalf("expected the unmatched global bind to be reported, got %v", report.UnusedBinds)
    }

    if false == strings.Contains(unused, "sesionTtl") {
        t.Fatalf("expected the unmatched package bind to be reported, got %v", report.UnusedBinds)
    }
}

func TestGenerate_ReportsTheReachOfEveryGlobalBind(t *testing.T) {
    _, report := generateFixture(t, newFixtureBindSet())

    reached, exists := report.GlobalBindReach["stageEnv"]
    if false == exists {
        t.Fatalf("expected the global bind reach to be reported")
    }

    if 1 != len(reached) || fixtureImportPath+".NewUserService" != reached[0] {
        t.Fatalf("unexpected reach for the global bind: %v", reached)
    }
}

func TestGenerate_FailsWhenAScalarArgumentHasNoBind(t *testing.T) {
    bindSet := NewBindSet()
    bindSet.Package(fixtureImportPath, fixtureDirectory)

    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          bindSet,
        Config:           GenerateConfig{PackageName: "wiring"},
    })
    if nil == generateErr {
        t.Fatalf("expected generation to refuse an unbound scalar argument")
    }

    if false == strings.Contains(generateErr.Error(), "no bind covers a scalar constructor argument") {
        t.Fatalf("unexpected error: %v", generateErr)
    }
}

func TestGenerate_FailsWhenABindTargetsAnUndeclaredParameter(t *testing.T) {
    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          newFixtureBindSet(),
        DeclaredParameters: map[string]bool{
            "fixture.stage_env":   true,
            "fixture.session_ttl": true,
            "fixture.api_url":     true,
            "fixture.retry_count": true,
        },
        Config: GenerateConfig{PackageName: "wiring"},
    })
    if nil == generateErr {
        t.Fatalf("expected generation to refuse a bind targeting an undeclared parameter")
    }

    if false == strings.Contains(generateErr.Error(), "does not declare") {
        t.Fatalf("unexpected error: %v", generateErr)
    }
}

func TestGenerate_RefusesABindToAKernelParameterHoldingItsKeyAsWritten(t *testing.T) {
    for parameterName := range keyAsWrittenKernelParameters {
        bindSet := NewBindSet()
        bindSet.Package(fixtureImportPath, fixtureDirectory).
            Name("sessionTtl", "fixture.session_ttl").
            Name("apiUrl", parameterName).
            Name("retryCount", "fixture.retry_count").
            Name("maxAttempts", "fixture.max_attempts").
            Name("refreshBudget", "fixture.refresh_budget")
        bindSet.Name("stageEnv", "fixture.stage_env")

        _, _, generateErr := Generate(&GenerateRequest{
            ProjectDirectory: fixtureProjectDirectory,
            BindSet:          bindSet,
            Config:           GenerateConfig{PackageName: "wiring"},
        })

        refusal, isRefusal := generateErr.(*exception.Error)
        if false == isRefusal || false == strings.Contains(refusal.Error(), "holds its key as written") || parameterName != refusal.Context()["parameter"] || "" == refusal.Context()["readThrough"] {
            t.Fatalf("%s: expected the bind refused naming the parameter and the door to its value, got %v", parameterName, generateErr)
        }
    }
}

func TestKeyAsWrittenKernelParameters_AreTheParametersTheConfigurationGuideDefaultsToAnEmptyValueResolvedElsewhere(t *testing.T) {
    guide, readErr := os.ReadFile(filepath.Join("..", ".documentation", "package", "CONFIG.md"))
    if nil != readErr {
        t.Fatalf("read the configuration guide: %v", readErr)
    }

    documented := map[string]bool{}
    for _, line := range strings.Split(string(guide), "\n") {
        cells := strings.Split(line, "|")
        if 5 > len(cells) || false == strings.Contains(cells[3], "`\"\"` (") {
            continue
        }

        documented[strings.Trim(strings.TrimSpace(cells[2]), "`")] = true
    }

    /* the guide gives the secret no default, yet a missing one is drawn per process and never written back to the parameter */
    documented[config.KernelSecret] = true

    if len(documented) != len(keyAsWrittenKernelParameters) {
        t.Fatalf("expected the %d parameters the guide defaults to an empty value resolved elsewhere, got %d listed", len(documented), len(keyAsWrittenKernelParameters))
    }

    for parameterName := range documented {
        if _, listed := keyAsWrittenKernelParameters[parameterName]; false == listed {
            t.Fatalf("expected %s refused as a bind target", parameterName)
        }
    }
}

func TestGenerate_AdmitsABindToAKernelParameterOfAFixedDefault(t *testing.T) {
    bindSet := NewBindSet()
    bindSet.Package(fixtureImportPath, fixtureDirectory).
        Name("sessionTtl", "fixture.session_ttl").
        Name("apiUrl", "kernel.cli_name").
        Name("retryCount", "fixture.retry_count").
        Name("maxAttempts", "fixture.max_attempts").
        Name("refreshBudget", "fixture.refresh_budget")
    bindSet.Name("stageEnv", "fixture.stage_env")

    if _, _, generateErr := Generate(&GenerateRequest{ProjectDirectory: fixtureProjectDirectory, BindSet: bindSet, Config: GenerateConfig{PackageName: "wiring"}}); nil != generateErr {
        t.Fatalf("expected a bind to kernel.cli_name admitted, got %v", generateErr)
    }
}

func TestGenerate_RequiresABindSet(t *testing.T) {
    _, _, generateErr := Generate(&GenerateRequest{ProjectDirectory: fixtureProjectDirectory})
    if nil == generateErr {
        t.Fatalf("expected generation to require a bind set")
    }
}

func TestGenerate_ReturnsADeclaredZeroValueForANonPointerConstructor(t *testing.T) {
    source, _ := generateFixture(t, newFixtureBindSet())

    if false == strings.Contains(source, "var zeroValue domain.AuditTrail") {
        t.Fatalf("expected the non-pointer provider to declare a zero value")
    }

    if false == strings.Contains(source, "return zeroValue, repositoryErr") {
        t.Fatalf("expected the error path to return the declared zero value")
    }
}

func TestGenerate_GuardsANarrowingScalarConversion(t *testing.T) {
    source, _ := generateFixture(t, newFixtureBindSet())

    if false == strings.Contains(source, "if maxAttemptsValue < 0 || math.MaxUint8 < maxAttemptsValue {") {
        t.Fatalf("expected the narrowing conversion to be range-guarded")
    }

    if false == strings.Contains(source, "a configuration parameter does not fit the constructor argument") {
        t.Fatalf("expected the guard to fail with a named error")
    }
}

func TestGenerate_RendersAFrameworkConfigDependencyThroughTheReservedAlias(t *testing.T) {
    source, _ := generateFixture(t, newFixtureBindSet())

    if false == strings.Contains(source, "FromResolverByType[*melodyconfig.Parameter]") {
        t.Fatalf("expected the framework config dependency to use the reserved alias")
    }
}

func TestGenerate_ExcludesAFileTheBuildExcludes(t *testing.T) {
    source, report := generateFixture(t, newFixtureBindSet())

    if true == strings.Contains(source, "NewBuildExcluded") {
        t.Fatalf("expected the build-excluded constructor to be absent from the wiring")
    }

    for _, skipped := range report.Skipped {
        if "NewBuildExcluded" == skipped.Name {
            t.Fatalf("expected the build-excluded file to be excluded rather than reported as unwireable")
        }
    }
}

func TestGenerate_EmptyScanEmitsACompilableFile(t *testing.T) {
    bindSet := NewBindSet()
    bindSet.Package(
        "github.com/precision-soft/melody/v4/wiring/internal/fixture/wiring",
        "wiring/internal/fixture/wiring",
    )

    source, report, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          bindSet,
        Config:           GenerateConfig{PackageName: "wiring", FunctionName: "RegisterNothing"},
    })
    if nil != generateErr {
        t.Fatalf("expected the empty scan to generate, got %v", generateErr)
    }

    if 0 != report.ConstructorCount {
        t.Fatalf("expected no constructors, got %d", report.ConstructorCount)
    }

    if true == strings.Contains(source, containerImportPath+"\"") {
        t.Fatalf("expected the unused container import to be absent")
    }

    if _, parseErr := parser.ParseFile(token.NewFileSet(), "wiring_gen.go", source, parser.AllErrors); nil != parseErr {
        t.Fatalf("the empty generated source does not parse: %v", parseErr)
    }
}

func TestResolveArguments_ReportsADirectiveBindThatMatchedNoArgument(t *testing.T) {
    bindSet := NewBindSet()
    packageBinding := bindSet.Package("example.com/domain", "domain")

    constructor := &scannedConstructor{
        Name:           "NewOrphanDirective",
        DirectiveBinds: map[string]string{"missing": "fixture.missing"},
        Arguments:      make([]*constructorArgument, 0),
    }

    _, unusedDirectiveBinds, resolveErr := resolveArguments(
        constructor,
        packageBinding,
        &GenerateRequest{BindSet: bindSet},
        make(map[string]bool),
        &GenerateReport{GlobalBindReach: make(map[string][]string)},
    )
    if nil != resolveErr {
        t.Fatalf("expected the resolution to succeed, got %v", resolveErr)
    }

    if 1 != len(unusedDirectiveBinds) || "NewOrphanDirective.missing" != unusedDirectiveBinds[0] {
        t.Fatalf("expected the orphan directive bind to be reported, got %v", unusedDirectiveBinds)
    }
}

func TestResolveArguments_ReportsADirectiveBindOnAServiceArgument(t *testing.T) {
    bindSet := NewBindSet()
    packageBinding := bindSet.Package("example.com/domain", "domain")

    constructor := &scannedConstructor{
        Name:           "NewServiceBound",
        DirectiveBinds: map[string]string{"repository": "fixture.repository"},
        Arguments: []*constructorArgument{
            {
                Name:     "repository",
                Type:     &referencedType{Expression: "*domain.UserRepository", Qualifier: "domain", IsPointer: true},
                IsScalar: false,
            },
        },
    }

    _, unusedDirectiveBinds, resolveErr := resolveArguments(
        constructor,
        packageBinding,
        &GenerateRequest{BindSet: bindSet},
        make(map[string]bool),
        &GenerateReport{GlobalBindReach: make(map[string][]string)},
    )
    if nil != resolveErr {
        t.Fatalf("expected the resolution to succeed, got %v", resolveErr)
    }

    if 1 != len(unusedDirectiveBinds) || "NewServiceBound.repository" != unusedDirectiveBinds[0] {
        t.Fatalf("expected the service-argument directive bind to be reported, got %v", unusedDirectiveBinds)
    }
}

func TestGenerate_RejectsAFunctionNameTheGeneratedFileCannotCarry(t *testing.T) {
    for _, functionName := range []string{"melodycontainer", "error", "func", "foo bar", "3services", "a.b", "Register(", "Register//", "_", "init"} {
        _, _, generateErr := Generate(&GenerateRequest{
            ProjectDirectory: fixtureProjectDirectory,
            BindSet:          newFixtureBindSet(),
            Config:           GenerateConfig{PackageName: "wiring", FunctionName: functionName},
        })
        if nil == generateErr {
            t.Fatalf("expected the function name %q to be rejected", functionName)
        }
    }
}

func TestGenerate_EmptyFunctionNameFallsBackToTheDefault(t *testing.T) {
    source, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          newFixtureBindSet(),
        Config:           GenerateConfig{PackageName: "wiring", FunctionName: ""},
    })
    if nil != generateErr {
        t.Fatalf("expected the empty function name to fall back to the default, got %v", generateErr)
    }

    if false == strings.Contains(source, "func RegisterGeneratedServices(") {
        t.Fatalf("expected the default function name in the generated source")
    }
}

func TestGenerate_RejectsAPackageNameTheGeneratedFileCannotCarry(t *testing.T) {
    for _, packageName := range []string{"foo bar", "3pkg", "a.b", "func", "_"} {
        _, _, generateErr := Generate(&GenerateRequest{
            ProjectDirectory: fixtureProjectDirectory,
            BindSet:          newFixtureBindSet(),
            Config:           GenerateConfig{PackageName: packageName, FunctionName: "RegisterFixtureServices"},
        })
        if nil == generateErr {
            t.Fatalf("expected the package name %q to be rejected", packageName)
        }
    }
}

const (
    scopedFixtureImportPath = "github.com/precision-soft/melody/v4/wiring/internal/fixture/scoped"
    scopedFixtureDirectory  = "wiring/internal/fixture/scoped"
    scopedFixtureGoldenFile = "internal/fixture/wiringscoped/wiring_gen.go"
)

func generateScopedFixture(t *testing.T, functionName string, scopedFunctionName string) (string, *GenerateReport, error) {
    t.Helper()

    bindSet := NewBindSet()
    bindSet.Package(scopedFixtureImportPath, scopedFixtureDirectory)

    return Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          bindSet,
        Config:           GenerateConfig{PackageName: "wiringscoped", FunctionName: functionName, ScopedFunctionName: scopedFunctionName},
    })
}

func TestGenerate_MatchesTheCommittedScopedFixtureOutput(t *testing.T) {
    source, report, generateErr := generateScopedFixture(t, "RegisterScopedFixtureServices", "")
    if nil != generateErr {
        t.Fatalf("expected the scoped fixture to generate, got %v", generateErr)
    }

    if 1 != report.ConstructorCount {
        t.Fatalf("expected one container constructor, got %d", report.ConstructorCount)
    }

    if 2 != report.ScopedConstructorCount {
        t.Fatalf("expected two scoped constructors, got %d", report.ScopedConstructorCount)
    }

    golden, readErr := os.ReadFile(scopedFixtureGoldenFile)
    if nil != readErr {
        t.Fatalf("could not read the scoped golden file: %v", readErr)
    }

    if string(golden) != source {
        t.Fatalf("the generated scoped wiring drifted from the committed fixture; regenerate %s", scopedFixtureGoldenFile)
    }
}

func TestGenerate_EmitsScopedRegistrationsInTheirOwnFunction(t *testing.T) {
    source, _, generateErr := generateScopedFixture(t, "RegisterScopedFixtureServices", "")
    if nil != generateErr {
        t.Fatalf("expected the scoped fixture to generate, got %v", generateErr)
    }

    containerFunctionIndex := strings.Index(source, "func RegisterScopedFixtureServices(registrar containercontract.Registrar) {")
    scopedFunctionIndex := strings.Index(source, "func RegisterScopedFixtureServicesScoped(registrar containercontract.ScopedRegistrar) {")

    if 0 > containerFunctionIndex || 0 > scopedFunctionIndex {
        t.Fatalf("expected both registration functions to be emitted, got:\n%s", source)
    }

    trailIndex := strings.Index(source, "scoped.ServiceRequestTrail")
    if trailIndex < scopedFunctionIndex {
        t.Fatalf("expected the scoped constructor to be emitted inside the scoped function, got:\n%s", source)
    }

    writerIndex := strings.Index(source, "scoped.NewProcessWriter")
    if writerIndex > scopedFunctionIndex {
        t.Fatalf("expected the container constructor to stay in the container function, got:\n%s", source)
    }

    if false == strings.Contains(source, ".MustRegisterScoped(") {
        t.Fatalf("expected a named scoped registration to use MustRegisterScoped, got:\n%s", source)
    }

    if false == strings.Contains(source, ".MustRegisterScopedType(") {
        t.Fatalf("expected a type-only scoped registration to use MustRegisterScopedType, got:\n%s", source)
    }
}

func TestGenerate_OmitsTheScopedFunctionWhenNothingIsScoped(t *testing.T) {
    source, _ := generateFixture(t, newFixtureBindSet())

    if true == strings.Contains(source, "ScopedRegistrar") {
        t.Fatalf("expected no scoped function for a fixture that declares nothing scoped, got:\n%s", source)
    }
}

func TestGenerate_RefusesAScopedFunctionNameEqualToTheFunctionName(t *testing.T) {
    _, _, generateErr := generateScopedFixture(t, "RegisterScopedFixtureServices", "RegisterScopedFixtureServices")
    if nil == generateErr {
        t.Fatalf("expected the duplicate function name to be refused")
    }

    if "the generated function names must differ, or the file declares the same function twice" != generateErr.Error() {
        t.Fatalf("unexpected refusal message: %q", generateErr.Error())
    }
}

func TestGenerate_RefusesAScopedFunctionNameTheGeneratedFileCannotCarry(t *testing.T) {
    _, _, generateErr := generateScopedFixture(t, "RegisterScopedFixtureServices", "func")
    if nil == generateErr {
        t.Fatalf("expected the unusable scoped function name to be refused")
    }

    if "the generated scoped function name cannot be declared and referenced in the generated file" != generateErr.Error() {
        t.Fatalf("unexpected refusal message: %q", generateErr.Error())
    }
}

func TestGenerate_RefusesTwoConstructorsRegisteringOneType(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

func NewUserRepository() *UserRepository {
    return &UserRepository{}
}

func NewCachedUserRepository() *UserRepository {
    return &UserRepository{}
}

type UserRepository struct {
}
`)

    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: projectDirectory,
        BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
        Config:           GenerateConfig{PackageName: "config"},
    })
    if nil == generateErr {
        t.Fatalf("expected the colliding registrations to be refused")
    }

    message := generateErr.Error()
    if false == strings.Contains(message, "two constructors register the same service") {
        t.Fatalf("unexpected error: %v", generateErr)
    }
}

func TestGenerate_RefusesTwoConstructorsNamingOneServiceConstant(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

const ServiceMailer = "app.mailer"

//melody:service ServiceMailer
func NewMailer() *Mailer {
    return &Mailer{}
}

//melody:service ServiceMailer
func NewBackupMailer() *BackupMailer {
    return &BackupMailer{}
}

type Mailer struct {
}

type BackupMailer struct {
}
`)

    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: projectDirectory,
        BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
        Config:           GenerateConfig{PackageName: "config"},
    })
    if nil == generateErr {
        t.Fatalf("expected the colliding named registrations to be refused")
    }

    if false == strings.Contains(generateErr.Error(), "two constructors register the same service") {
        t.Fatalf("unexpected error: %v", generateErr)
    }
}

func TestGenerate_AllowsOneTypeAcrossTheTwoLifetimes(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

func NewClock() *Clock {
    return &Clock{}
}

//melody:scoped
func NewRequestClock() *Clock {
    return &Clock{}
}

type Clock struct {
}
`)

    _, report, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: projectDirectory,
        BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
        Config:           GenerateConfig{PackageName: "config"},
    })
    if nil != generateErr {
        t.Fatalf("expected the two lifetimes to coexist, got %v", generateErr)
    }

    if 1 != report.ConstructorCount || 1 != report.ScopedConstructorCount {
        t.Fatalf("expected one constructor per lifetime, got %d and %d", report.ConstructorCount, report.ScopedConstructorCount)
    }
}

func TestGenerate_ScopedShadowOfAContainerTypeCarriesTheReplacesOption(t *testing.T) {
    shadowDirectory := t.TempDir()

    writeFixtureFile(t, shadowDirectory, "domain/service.go", `package domain

func NewClock() *Clock {
    return &Clock{}
}

//melody:scoped
func NewRequestClock() *Clock {
    return &Clock{}
}

type Clock struct {
}
`)

    shadowSource, _, shadowErr := Generate(&GenerateRequest{
        ProjectDirectory: shadowDirectory,
        BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
        Config:           GenerateConfig{PackageName: "config"},
    })
    if nil != shadowErr {
        t.Fatalf("expected the scoped shadow to generate, got %v", shadowErr)
    }

    if false == strings.Contains(shadowSource, ".RegisterOptions{ReplacesContainerService: true}") {
        t.Fatalf("expected the scoped shadow registration to carry the replaces option, got:\n%s", shadowSource)
    }

    plainDirectory := t.TempDir()

    writeFixtureFile(t, plainDirectory, "domain/service.go", `package domain

//melody:scoped
func NewRequestClock() *Clock {
    return &Clock{}
}

type Clock struct {
}
`)

    plainSource, _, plainErr := Generate(&GenerateRequest{
        ProjectDirectory: plainDirectory,
        BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
        Config:           GenerateConfig{PackageName: "config"},
    })
    if nil != plainErr {
        t.Fatalf("expected the unshadowed scoped registration to generate, got %v", plainErr)
    }

    if true == strings.Contains(plainSource, "ReplacesContainerService") {
        t.Fatalf("expected the unshadowed scoped registration to render without the replaces option, got:\n%s", plainSource)
    }
}

func TestGenerate_RefusesAPackageBindingWithAnEmptyHalf(t *testing.T) {
    for _, testCase := range []struct {
        importPath string
        directory  string
    }{
        {"", "domain"},
        {"github.com/acme/app/domain", ""},
    } {
        _, _, generateErr := Generate(&GenerateRequest{
            ProjectDirectory: t.TempDir(),
            BindSet:          bindSetWithPackage(testCase.importPath, testCase.directory),
            Config:           GenerateConfig{PackageName: "config"},
        })
        if nil == generateErr {
            t.Fatalf("expected the binding %q/%q to be refused", testCase.importPath, testCase.directory)
        }

        if false == strings.Contains(generateErr.Error(), "a package binding must declare both an import path and a directory") {
            t.Fatalf("unexpected error: %v", generateErr)
        }
    }
}

func TestGenerate_ReportsUncheckedBindTargets(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

func NewRepository(dsn string) *Repository {
    return &Repository{}
}

type Repository struct {
}
`)

    bindSet := NewBindSet().Name("dsn", "app.dsn")
    bindSet.Package("github.com/acme/app/domain", "domain")

    request := &GenerateRequest{
        ProjectDirectory: projectDirectory,
        BindSet:          bindSet,
        Config:           GenerateConfig{PackageName: "config"},
    }

    _, report, generateErr := Generate(request)
    if nil != generateErr {
        t.Fatalf("generate: %v", generateErr)
    }

    if false == report.BindTargetsUnchecked {
        t.Fatalf("expected the unchecked bind targets to be reported")
    }

    request.DeclaredParameters = map[string]bool{"app.dsn": true}

    _, report, generateErr = Generate(request)
    if nil != generateErr {
        t.Fatalf("generate with declared parameters: %v", generateErr)
    }

    if true == report.BindTargetsUnchecked {
        t.Fatalf("expected a checked bind not to raise the flag")
    }
}

func TestServiceTypeIdentityKey_ValueTypeAndItsPointerShareOneKey(t *testing.T) {
    valueConstructor := &scannedConstructor{
        ImportPath: "example.com/app/domain",
        ReturnType: &referencedType{
            Expression: "domain.Foo",
            ImportPath: "example.com/app/domain",
            IsPointer:  false,
        },
    }
    pointerConstructor := &scannedConstructor{
        ImportPath: "example.com/app/domain",
        ReturnType: &referencedType{
            Expression: "*domain.Foo",
            ImportPath: "example.com/app/domain",
            IsPointer:  true,
        },
    }

    if serviceTypeIdentityKey(valueConstructor) != serviceTypeIdentityKey(pointerConstructor) {
        t.Fatalf(
            "expected a value type and its pointer to share one identity key; got %q and %q",
            serviceTypeIdentityKey(valueConstructor),
            serviceTypeIdentityKey(pointerConstructor),
        )
    }
}

func TestServiceIdentityKeys_ANamedRegistrationClaimsItsNameAndItsType(t *testing.T) {
    namedConstructor := &scannedConstructor{
        ImportPath:            "example.com/app/domain",
        ServiceNameIdentifier: "ServiceMailer",
        ReturnType: &referencedType{
            Expression: "*domain.Mailer",
            ImportPath: "example.com/app/domain",
            IsPointer:  true,
        },
    }

    keys := serviceIdentityKeys(namedConstructor)
    if 2 != len(keys) {
        t.Fatalf("expected a named registration to claim two identities, got %v", keys)
    }

    if "name example.com/app/domain.ServiceMailer" != keys[0] {
        t.Fatalf("expected the constant to be claimed, got %q", keys[0])
    }

    if serviceTypeIdentityKey(namedConstructor) != keys[1] {
        t.Fatalf("expected the returned type to be claimed, got %q", keys[1])
    }
}

func TestGenerate_RefusesTwoNamedConstructorsReturningOneType(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

const (
    ServiceMailer       = "app.mailer"
    ServiceBackupMailer = "app.mailer.backup"
)

//melody:service ServiceMailer
func NewMailer() *Mailer {
    return &Mailer{}
}

//melody:service ServiceBackupMailer
func NewBackupMailer() *Mailer {
    return &Mailer{}
}

type Mailer struct {
}
`)

    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: projectDirectory,
        BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
        Config:           GenerateConfig{PackageName: "config"},
    })
    if nil == generateErr {
        t.Fatalf("expected two named constructors returning one type to be refused")
    }

    if false == strings.Contains(generateErr.Error(), "two constructors register the same service") {
        t.Fatalf("unexpected error: %v", generateErr)
    }

    var typedErr *exception.Error
    if false == errors.As(generateErr, &typedErr) {
        t.Fatalf("expected the refusal to carry a context, got %v", generateErr)
    }

    context := typedErr.Context()
    first, _ := context["first"].(string)
    second, _ := context["second"].(string)

    named := first + " " + second
    if false == strings.Contains(named, "NewMailer (") || false == strings.Contains(named, "NewBackupMailer (") {
        t.Fatalf("expected the refusal to name both sites, got %q and %q", first, second)
    }
}

func TestGenerate_ScopedShadowOfANamedContainerServiceCarriesTheReplacesOption(t *testing.T) {
    for _, testCase := range []struct {
        name   string
        source string
    }{
        {
            name: "container constructor first",
            source: `package domain

const ServiceClock = "app.clock"

//melody:service ServiceClock
func NewClock() *Clock {
    return &Clock{}
}

//melody:scoped
func NewRequestClock() *Clock {
    return &Clock{}
}

type Clock struct {
}
`,
        },
        {
            name: "scoped constructor first",
            source: `package domain

const ServiceClock = "app.clock"

//melody:scoped
func NewRequestClock() *Clock {
    return &Clock{}
}

//melody:service ServiceClock
func NewClock() *Clock {
    return &Clock{}
}

type Clock struct {
}
`,
        },
        {
            name: "the named side is the scoped one",
            source: `package domain

const ServiceRequestClock = "app.clock.request"

func NewClock() *Clock {
    return &Clock{}
}

//melody:scoped
//melody:service ServiceRequestClock
func NewRequestClock() *Clock {
    return &Clock{}
}

type Clock struct {
}
`,
        },
    } {
        t.Run(testCase.name, func(t *testing.T) {
            projectDirectory := t.TempDir()

            writeFixtureFile(t, projectDirectory, "domain/service.go", testCase.source)

            source, report, generateErr := Generate(&GenerateRequest{
                ProjectDirectory: projectDirectory,
                BindSet:          bindSetWithPackage("github.com/acme/app/domain", "domain"),
                Config:           GenerateConfig{PackageName: "config"},
            })
            if nil != generateErr {
                t.Fatalf("expected the scoped shadow to generate, got %v", generateErr)
            }

            if 1 != report.ConstructorCount || 1 != report.ScopedConstructorCount {
                t.Fatalf("expected one constructor per lifetime, got %d and %d", report.ConstructorCount, report.ScopedConstructorCount)
            }

            if false == strings.Contains(source, ".RegisterOptions{ReplacesContainerService: true}") {
                t.Fatalf("expected the scoped shadow registration to carry the replaces option, got:\n%s", source)
            }
        })
    }
}

type replayClock struct {
}

func TestGenerate_ScopedShadowOfANamedContainerServiceBootsOnlyWithTheReplacesOption(t *testing.T) {
    registerContainerService := func(target containercontract.Container) error {
        return container.Register[*replayClock](
            target,
            "app.clock",
            func(resolver containercontract.Resolver) (*replayClock, error) {
                return &replayClock{}, nil
            },
            container.RegisterOptions{},
        )
    }

    registerScopedService := func(target containercontract.Container, options containercontract.RegisterOptions) error {
        return container.RegisterScopedType[*replayClock](
            target,
            func(resolver containercontract.Resolver) (*replayClock, error) {
                return &replayClock{}, nil
            },
            options,
        )
    }

    for _, testCase := range []struct {
        name             string
        containerIsFirst bool
    }{
        {name: "container registration first", containerIsFirst: true},
        {name: "scoped registration first", containerIsFirst: false},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            bare := container.NewContainer(container.ContainerConfig{})
            defer bare.CloseWithContext(context.Background())

            var bareErr error
            if true == testCase.containerIsFirst {
                if registerErr := registerContainerService(bare); nil != registerErr {
                    t.Fatalf("the first registration must succeed, got %v", registerErr)
                }

                bareErr = registerScopedService(bare, container.RegisterOptions{})
            } else {
                if registerErr := registerScopedService(bare, container.RegisterOptions{}); nil != registerErr {
                    t.Fatalf("the first registration must succeed, got %v", registerErr)
                }

                bareErr = registerContainerService(bare)
            }

            if nil == bareErr {
                t.Fatalf("expected the container to refuse the unmarked shadow")
            }

            replacing := container.NewContainer(container.ContainerConfig{})
            defer replacing.CloseWithContext(context.Background())

            var replacingErr error
            if true == testCase.containerIsFirst {
                if registerErr := registerContainerService(replacing); nil != registerErr {
                    t.Fatalf("the first registration must succeed, got %v", registerErr)
                }

                replacingErr = registerScopedService(replacing, container.RegisterOptions{ReplacesContainerService: true})
            } else {
                if registerErr := registerScopedService(replacing, container.RegisterOptions{ReplacesContainerService: true}); nil != registerErr {
                    t.Fatalf("the first registration must succeed, got %v", registerErr)
                }

                replacingErr = registerContainerService(replacing)
            }

            if nil != replacingErr {
                t.Fatalf("expected the marked shadow to be admitted, got %v", replacingErr)
            }
        })
    }
}

func TestResolveArguments_RefusesARuntimeBoundView(t *testing.T) {
    bindSet := NewBindSet()
    packageBinding := bindSet.Package("example.com/domain", "domain")

    for _, viewReference := range []*referencedType{
        {Expression: "melodycache.Bound", Qualifier: "melodycache", ImportPath: "github.com/precision-soft/melody/v4/cache"},
        {Expression: "*melodycache.Bound", Qualifier: "melodycache", ImportPath: "github.com/precision-soft/melody/v4/cache", IsPointer: true},
        {Expression: "melodysecurity.BoundTokenStore", Qualifier: "melodysecurity", ImportPath: "github.com/precision-soft/melody/v4/security"},
        {Expression: "*melodysecurity.BoundTokenStore", Qualifier: "melodysecurity", ImportPath: "github.com/precision-soft/melody/v4/security", IsPointer: true},
        {Expression: "melodystorage.Bound", Qualifier: "melodystorage", ImportPath: "github.com/precision-soft/melody/v4/storage"},
        {Expression: "*melodystorage.Bound", Qualifier: "melodystorage", ImportPath: "github.com/precision-soft/melody/v4/storage", IsPointer: true},
        {Expression: "melodybunorm.Bound", Qualifier: "melodybunorm", ImportPath: "github.com/precision-soft/melody/integrations/bunorm/v4"},
        {Expression: "*melodybunorm.Bound", Qualifier: "melodybunorm", ImportPath: "github.com/precision-soft/melody/integrations/bunorm/v4", IsPointer: true},
    } {
        constructor := &scannedConstructor{
            Name:      "NewViewHolder",
            File:      "view_holder.go",
            Line:      12,
            Arguments: []*constructorArgument{{Name: "products", Type: viewReference}},
        }

        _, _, resolveErr := resolveArguments(constructor, packageBinding, &GenerateRequest{BindSet: bindSet}, make(map[string]bool), &GenerateReport{GlobalBindReach: make(map[string][]string)})
        if nil == resolveErr || false == strings.Contains(resolveErr.Error(), "a runtime-bound view is not a service") {
            t.Fatalf("%s: expected the view refused, got %v", viewReference.Expression, resolveErr)
        }

        if "products" != exception.FromError(resolveErr).Context()["argument"] {
            t.Fatalf("expected the refusal to name the argument, got %v", exception.FromError(resolveErr).Context())
        }
    }

    constructor := &scannedConstructor{
        Name:      "NewOwnBoundHolder",
        Arguments: []*constructorArgument{{Name: "own", Type: &referencedType{Expression: "*domain.Bound", Qualifier: "domain", ImportPath: "example.com/domain", IsPointer: true}}},
    }

    if _, _, resolveErr := resolveArguments(constructor, packageBinding, &GenerateRequest{BindSet: bindSet}, make(map[string]bool), &GenerateReport{GlobalBindReach: make(map[string][]string)}); nil != resolveErr {
        t.Fatalf("expected an application's own Bound type resolved, got %v", resolveErr)
    }
}

func TestViewTypes_ListsEveryBoundViewOfTheFourthMajor(t *testing.T) {
    repositoryRoot := filepath.Join("..", "..")
    roots := []string{filepath.Join(repositoryRoot, "v4")}
    integrationRoots, _ := filepath.Glob(filepath.Join(repositoryRoot, "integrations", "*", "v4"))
    nestedRoots, _ := filepath.Glob(filepath.Join(repositoryRoot, "integrations", "*", "*", "v4"))
    roots = append(append(roots, integrationRoots...), nestedRoots...)

    declared := map[string]bool{}
    for _, root := range roots {
        modulePath := readModulePath(t, filepath.Join(root, "go.mod"))
        walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
            if nil != err {
                return err
            }

            if true == entry.IsDir() && path != root && (strings.HasPrefix(entry.Name(), ".") || "testdata" == entry.Name()) {
                return filepath.SkipDir
            }

            if true == entry.IsDir() || false == strings.HasSuffix(path, ".go") || true == strings.HasSuffix(path, "_test.go") {
                return nil
            }

            parsed, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
            if nil != parseErr {
                return parseErr
            }

            for _, declaration := range parsed.Decls {
                general, isGeneral := declaration.(*ast.GenDecl)
                if false == isGeneral || token.TYPE != general.Tok {
                    continue
                }

                for _, specification := range general.Specs {
                    typeSpecification := specification.(*ast.TypeSpec)
                    if _, isStruct := typeSpecification.Type.(*ast.StructType); true == isStruct && true == isViewTypeName(typeSpecification.Name.Name) {
                        relative, _ := filepath.Rel(root, filepath.Dir(path))
                        declared[filepath.ToSlash(filepath.Join(modulePath, relative))+"."+typeSpecification.Name.Name] = true
                    }
                }
            }

            return nil
        })
        if nil != walkErr {
            t.Fatalf("walking %s: %v", root, walkErr)
        }
    }

    if false == declared["github.com/precision-soft/melody/v4/cache.Bound"] {
        t.Fatalf("expected the walk to find the cache view, found %v", declared)
    }

    if false == declared["github.com/precision-soft/melody/v4/security.BoundTokenStore"] {
        t.Fatalf("expected the walk to find the token store view, found %v", declared)
    }

    if false == declared["github.com/precision-soft/melody/v4/storage.Bound"] {
        t.Fatalf("expected the walk to find the storage view, found %v", declared)
    }

    if false == declared["github.com/precision-soft/melody/integrations/bunorm/v4.Bound"] {
        t.Fatalf("expected the walk to find the bunorm registry view, found %v", declared)
    }

    if false == reflect.DeepEqual(declared, viewTypes) {
        t.Fatalf("expected viewTypes to list exactly the declared views %v, got %v", declared, viewTypes)
    }
}

func isViewTypeName(name string) bool {
    if false == strings.HasPrefix(name, "Bound") {
        return false
    }

    rest := name[len("Bound"):]

    first, _ := utf8.DecodeRuneInString(rest)

    return "" == rest || true == unicode.IsUpper(first)
}

func TestIsViewTypeName_TakesBoundAndBoundFollowedByANameOnly(t *testing.T) {
    for name, expected := range map[string]bool{
        "Bound":           true,
        "BoundTokenStore": true,
        "BoundStorage":    true,
        "BoundÉtat":       true,
        "Bound2":          false,
        "Bounded":         false,
        "Boundary":        false,
        "MyBound":         false,
        "UnboundStore":    false,
        "bound":           false,
    } {
        if expected != isViewTypeName(name) {
            t.Fatalf("%s: expected %v", name, expected)
        }
    }
}

func readModulePath(t *testing.T, goModPath string) string {
    t.Helper()

    content, readErr := os.ReadFile(goModPath)
    if nil != readErr {
        t.Fatalf("reading %s: %v", goModPath, readErr)
    }

    for _, line := range strings.Split(string(content), "\n") {
        if true == strings.HasPrefix(line, "module ") {
            return strings.TrimSpace(strings.TrimPrefix(line, "module "))
        }
    }

    t.Fatalf("no module line in %s", goModPath)

    return ""
}

func TestGenerate_AnEmptyPackageNameGeneratesTheDefaultPackage(t *testing.T) {
    source, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          newFixtureBindSet(),
        Config:           GenerateConfig{FunctionName: "RegisterFixtureServices"},
    })
    if nil != generateErr {
        t.Fatalf("unexpected error: %v", generateErr)
    }

    if false == strings.Contains(source, "\npackage "+DefaultGeneratePackageName+"\n") {
        t.Fatalf("expected the default package clause, got:\n%s", source)
    }
}

func TestGenerate_RefusesAConstraintExpressionAmongTheBuildTags(t *testing.T) {
    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: fixtureProjectDirectory,
        BindSet:          newFixtureBindSet(),
        Config:           GenerateConfig{PackageName: "wiring", BuildTags: []string{"!with_postgres"}},
    })
    if nil == generateErr || false == strings.Contains(generateErr.Error(), "plain tag identifier") {
        t.Fatalf("expected the constraint expression refused, got %v", generateErr)
    }
}

func TestNormalizeBuildTags_RejectsAConstraintExpression(t *testing.T) {
    for _, tags := range [][]string{{"!postgres"}, {"postgres", "!mysql"}, {"postgres mysql"}, {"post-gres"}, {"(postgres)"}, {"postgres,mysql"}} {
        buildTags, normalizeErr := normalizeBuildTags(tags)

        if nil == normalizeErr {
            t.Fatalf("expected %q to be rejected, got tags %v", tags, buildTags)
        }

        if nil != buildTags {
            t.Fatalf("expected %q to yield no tags, got %v", tags, buildTags)
        }
    }
}

func TestNormalizeBuildTags_TrimsPlainIdentifiersAndDropsEmptyOnes(t *testing.T) {
    buildTags, normalizeErr := normalizeBuildTags([]string{" with_postgres ", "go1.22", "", " ", "Integration2"})
    if nil != normalizeErr {
        t.Fatalf("expected plain identifiers to be accepted: %v", normalizeErr)
    }

    if false == slices.Equal([]string{"with_postgres", "go1.22", "Integration2"}, buildTags) {
        t.Fatalf("unexpected tags %v", buildTags)
    }
}

func TestNormalizeBuildTags_NoTagsYieldNone(t *testing.T) {
    buildTags, normalizeErr := normalizeBuildTags(nil)
    if nil != normalizeErr || 0 != len(buildTags) {
        t.Fatalf("expected no tags, got %v %v", buildTags, normalizeErr)
    }
}

func TestResolveArguments_RefusesAPointerToAContext(t *testing.T) {
    resolveErr := resolveLifetime(t, &scannedConstructor{
        Name:      "NewHolder",
        File:      "holder.go",
        Line:      3,
        Arguments: []*constructorArgument{{Name: "ctx", Type: &referencedType{Expression: "*context.Context", Qualifier: "context", ImportPath: "context", IsPointer: true}}},
    })

    if nil == resolveErr || "a pointer to a context cannot be resolved: take context.Context" != exception.FromError(resolveErr).Message() || "ctx" != exception.FromError(resolveErr).Context()["argument"] || nil != exception.FromError(resolveErr).Context()["door"] {
        t.Fatalf("expected the pointer refused naming the argument, got %v", resolveErr)
    }
}

var contextArgument = &constructorArgument{Name: "ctx", Type: &referencedType{Expression: "context.Context", Qualifier: "context", ImportPath: "context"}, IsContext: true}

func keptField(expression string, importPath string) []*fieldReference {
    return []*fieldReference{{Name: "name", Type: &referencedType{Expression: "string"}}, {Name: "kept", Type: &referencedType{Expression: expression, ImportPath: importPath}}}
}

func TestGenerate_RefusesAProcessConstructorKeepingTheResolutionContext(t *testing.T) {
    runtimeArgument := &constructorArgument{Name: "runtimeInstance", Type: &referencedType{Expression: "containercontract.Runtime", ImportPath: containerContractImportPath}, IsRuntime: true}

    for _, testCase := range []struct {
        argument *constructorArgument
        fields   []*fieldReference
    }{
        {contextArgument, keptField("context.Context", "context")},
        {contextArgument, keptField("*context.CancelFunc", "context")},
        {contextArgument, keptField("containercontract.Runtime", containerContractImportPath)},
        {runtimeArgument, keptField("context.Context", "context")},
    } {
        resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewWorker", File: "worker.go", Line: 7, Arguments: []*constructorArgument{testCase.argument}, ReturnFields: testCase.fields})

        refusal := exception.FromError(resolveErr)
        if nil == resolveErr || false == strings.HasPrefix(refusal.Message(), "a process service that takes its resolution cannot keep a context") || "kept" != refusal.Context()["field"] || "NewWorker" != refusal.Context()["constructor"] || "worker.go" != refusal.Context()["file"] || 7 != refusal.Context()["line"] || "//melody:keeps-context" != refusal.Context()["door"] {
            t.Fatalf("%s: expected the kept resolution refused naming the constructor, the field and the door, got %v", testCase.fields[1].Type.Expression, resolveErr)
        }
    }
}

func TestGenerate_AdmitsAScopedConstructorKeepingTheResolutionContext(t *testing.T) {
    if resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewWorker", IsScoped: true, Arguments: []*constructorArgument{contextArgument}, ReturnFields: keptField("context.Context", "context")}); nil != resolveErr {
        t.Fatalf("expected a scoped constructor admitted, got %v", resolveErr)
    }
}

func TestGenerate_AdmitsAProcessConstructorUsingTheContextWithoutKeepingIt(t *testing.T) {
    if resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewWarm", Arguments: []*constructorArgument{contextArgument}, ReturnFields: keptField("string", "")}); nil != resolveErr {
        t.Fatalf("expected a context read while building admitted, got %v", resolveErr)
    }

    if resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewOwner", ReturnFields: keptField("context.Context", "context")}); nil != resolveErr {
        t.Fatalf("expected a struct keeping a context it was not handed admitted, got %v", resolveErr)
    }
}

var requestLifetimeArguments = []*referencedType{
    {Expression: "application.ProcessContext", ImportPath: "github.com/precision-soft/melody/v4/application", IsPointer: true},
    {Expression: "applicationcontract.ProcessContext", ImportPath: "github.com/precision-soft/melody/v4/application/contract"},
    {Expression: "http.RequestContext", ImportPath: "github.com/precision-soft/melody/v4/http", IsPointer: true},
    {Expression: "security.SecurityContext", ImportPath: "github.com/precision-soft/melody/v4/security", IsPointer: true},
    {Expression: "containercontract.Scope", ImportPath: "github.com/precision-soft/melody/v4/container/contract"},
    {Expression: "httpcontract.Request", ImportPath: "github.com/precision-soft/melody/v4/http/contract"},
    {Expression: "httpcontract.RequestContext", ImportPath: "github.com/precision-soft/melody/v4/http/contract"},
    {Expression: "httpcontract.Response", ImportPath: "github.com/precision-soft/melody/v4/http/contract"},
    {Expression: "securitycontract.Token", ImportPath: "github.com/precision-soft/melody/v4/security/contract"},
    {Expression: "sessioncontract.Session", ImportPath: "github.com/precision-soft/melody/v4/session/contract"},
}

func TestGenerate_RefusesAProcessConstructorTakingARequestLifetimeValue(t *testing.T) {
    for _, argumentType := range requestLifetimeArguments {
        resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewHolder", Arguments: []*constructorArgument{{Name: "value", Type: argumentType}}})

        if nil == resolveErr || false == strings.HasPrefix(exception.FromError(resolveErr).Message(), "a process service cannot be built from a value of one request") || "value" != exception.FromError(resolveErr).Context()["argument"] || "//melody:scoped" != exception.FromError(resolveErr).Context()["door"] {
            t.Fatalf("%s: expected the request value refused naming the argument and the scoped door, got %v", argumentType.Expression, resolveErr)
        }
    }
}

func TestGenerate_AdmitsAScopedConstructorTakingARequestLifetimeValue(t *testing.T) {
    for _, argumentType := range requestLifetimeArguments {
        if resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewHolder", IsScoped: true, Arguments: []*constructorArgument{{Name: "value", Type: argumentType}}}); nil != resolveErr {
            t.Fatalf("%s: expected a scoped constructor admitted, got %v", argumentType.Expression, resolveErr)
        }
    }
}

func TestRequestLifetimeTypes_ListsEveryRequestValueOfTheFourthMajor(t *testing.T) {
    if len(requestLifetimeArguments) != len(requestLifetimeTypes) {
        t.Fatalf("expected the table of the refusal pin to cover every listed type, got %d of %d", len(requestLifetimeArguments), len(requestLifetimeTypes))
    }

    for key := range requestLifetimeTypes {
        separatorIndex := strings.LastIndex(key, ".")
        importPath, name := key[:separatorIndex], key[separatorIndex+1:]

        directory := filepath.Join("..", strings.TrimPrefix(importPath, "github.com/precision-soft/melody/v4/"))
        entries, readErr := os.ReadDir(directory)
        if nil != readErr {
            t.Fatalf("%s: the package of a listed type does not exist: %v", key, readErr)
        }

        declared := false
        for _, entry := range entries {
            if true == entry.IsDir() || false == strings.HasSuffix(entry.Name(), ".go") {
                continue
            }

            content, _ := os.ReadFile(filepath.Join(directory, entry.Name()))
            if true == strings.Contains(string(content), "\ntype "+name+" interface") || true == strings.Contains(string(content), "\ntype "+name+" struct") {
                declared = true
            }
        }

        if false == declared {
            t.Fatalf("%s: the listed type is not declared, so a rename orphaned the row", key)
        }
    }
}

func TestGenerate_TheOffDoorAdmitsAKeptContext(t *testing.T) {
    if resolveErr := resolveLifetime(t, &scannedConstructor{Name: "NewWorker", KeepsContext: true, Arguments: []*constructorArgument{contextArgument}, ReturnFields: keptField("context.Context", "context")}); nil != resolveErr {
        t.Fatalf("expected the door to admit a kept context, got %v", resolveErr)
    }

    for name, constructor := range map[string]*scannedConstructor{
        "nothing kept": {Name: "NewWarm", KeepsContext: true, Arguments: []*constructorArgument{contextArgument}, ReturnFields: keptField("string", "")},
        "scoped":       {Name: "NewWorker", KeepsContext: true, IsScoped: true, Arguments: []*constructorArgument{contextArgument}, ReturnFields: keptField("context.Context", "context")},
    } {
        resolveErr := resolveLifetime(t, constructor)
        if nil == resolveErr || false == strings.Contains(exception.FromError(resolveErr).Message(), "admits nothing: remove it") || nil != exception.FromError(resolveErr).Context()["door"] {
            t.Fatalf("%s: expected a door that admits nothing refused naming no door, got %v", name, resolveErr)
        }
    }
}

func TestResolveArguments_NamesTwoConstructorsOfOneNameByTheirPackage(t *testing.T) {
    bindSet := NewBindSet()
    bindSet.Name("stageEnv", "fixture.stage_env")
    report := &GenerateReport{GlobalBindReach: make(map[string][]string)}

    reported := make([]string, 0)
    for _, importPath := range []string{"example.com/user", "example.com/order"} {
        constructor := &scannedConstructor{
            Name:           "NewRepository",
            ImportPath:     importPath,
            DirectiveBinds: map[string]string{"missing": "fixture.missing"},
            Arguments: []*constructorArgument{
                {Name: "stageEnv", Type: &referencedType{Expression: "string"}, IsScalar: true},
            },
        }

        _, unusedDirectiveBinds, resolveErr := resolveArguments(constructor, bindSet.Package(importPath, "domain"), &GenerateRequest{BindSet: bindSet}, make(map[string]bool), report)
        if nil != resolveErr {
            t.Fatalf("unexpected resolution error: %v", resolveErr)
        }

        reported = append(reported, unusedDirectiveBinds...)
    }

    reached := report.GlobalBindReach["stageEnv"]
    if 2 != len(reached) || "example.com/user.NewRepository" != reached[0] || "example.com/order.NewRepository" != reached[1] {
        t.Fatalf("expected the reach to name both constructors by their package, got %v", reached)
    }

    if 2 != len(reported) || "example.com/user.NewRepository.missing" != reported[0] || "example.com/order.NewRepository.missing" != reported[1] {
        t.Fatalf("expected the unused directive binds named by their package, got %v", reported)
    }
}

func TestGenerate_RefusesAKeptContextInAStructAnotherBindingDeclares(t *testing.T) {
    projectDirectory := t.TempDir()
    for relativePath, content := range map[string]string{
        "models/worker.go":   "package models\n\nimport \"context\"\n\ntype Worker struct {\n    Kept context.Context\n}\n",
        "services/worker.go": "package services\n\nimport (\n    \"context\"\n\n    \"example.com/app/models\"\n)\n\nfunc NewWorker(ctx context.Context) *models.Worker {\n    return &models.Worker{Kept: ctx}\n}\n",
    } {
        path := filepath.Join(projectDirectory, relativePath)
        if makeErr := os.MkdirAll(filepath.Dir(path), 0o755); nil != makeErr {
            t.Fatalf("could not create the fixture directory: %v", makeErr)
        }

        if writeErr := os.WriteFile(path, []byte(content), 0o600); nil != writeErr {
            t.Fatalf("could not write the fixture: %v", writeErr)
        }
    }

    bindSet := NewBindSet()
    bindSet.Package("example.com/app/services", "services")
    bindSet.Package("example.com/app/models", "models")

    _, _, generateErr := Generate(&GenerateRequest{
        ProjectDirectory: projectDirectory,
        BindSet:          bindSet,
        Config:           GenerateConfig{PackageName: "wiring", FunctionName: "RegisterServices"},
    })

    refusal := exception.FromError(generateErr)
    if nil == generateErr || false == strings.HasPrefix(refusal.Message(), "a process service that takes its resolution cannot keep a context") || "Kept" != refusal.Context()["field"] {
        t.Fatalf("expected the kept context refused across the two bindings, got %v", generateErr)
    }
}
