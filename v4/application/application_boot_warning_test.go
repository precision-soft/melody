package application

import (
    "context"
    "net"
    nethttp "net/http"
    "os"
    "os/exec"
    "path/filepath"
    "slices"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/lock"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type bootWarningDeclaration struct {
    name string
}

type bootWarningTestModule struct {
    name         string
    declarations []bootWarningDeclaration
    warnings     []applicationcontract.BootWarning
}

func (instance *bootWarningTestModule) Name() string {
    return instance.name
}

func (instance *bootWarningTestModule) Description() string {
    return "declares boot warnings"
}

func (instance *bootWarningTestModule) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    for _, declaration := range instance.declarations {
        registrar.DeclareBootWarning(declaration.name, applicationcontract.BootWarningConfig{})
    }

    for _, warning := range instance.warnings {
        registrar.AddBootWarning(warning)
    }
}

var _ applicationcontract.BootWarningModule = (*bootWarningTestModule)(nil)

const moduleHazardMessage = "the module's configuration admits a hazard"

func newModuleHazardModule(name string) *bootWarningTestModule {
    return &bootWarningTestModule{
        name:         name,
        declarations: []bootWarningDeclaration{{name: "test.module.hazard"}},
        warnings: []applicationcontract.BootWarning{{
            Name:    "test.module.hazard",
            Message: moduleHazardMessage,
            Context: loggingcontract.Context{"endpoint": "s3.example.com"},
        }},
    }
}

func TestBootModuleBootWarnings_AModuleCodeIsWrittenWithTheBootWarningsAndHonoursTheIgnoreKeyInBothProcesses(t *testing.T) {
    cases := []struct {
        name     string
        values   map[string]string
        expected int
    }{
        {"every code", map[string]string{}, 1},
        {"the module code ignored", map[string]string{config.BootWarningsIgnoredKey: "test.module.hazard"}, 0},
        {"another code ignored", map[string]string{config.BootWarningsIgnoredKey: internal.BootWarningNameFirewallDoorReachUnknown}, 1},
    }

    for _, testCase := range cases {
        httpLogger := &warningRecordingLogger{}
        httpApplication := newCacheWarningTestApplicationOver(t, config.ModeHttp, testCase.values, httpLogger)
        httpApplication.modules = []applicationcontract.Module{newModuleHazardModule("storage")}
        httpApplication.bootModuleBootWarnings()
        httpApplication.refuseUnknownBootWarningCodes()

        cancelledContext, cancel := context.WithCancel(context.Background())
        cancel()

        if runErr := httpApplication.runHttp(cancelledContext); nil != runErr {
            t.Fatalf("%s: unexpected run http error: %v", testCase.name, runErr)
        }

        if warnings := httpLogger.warningsContaining(moduleHazardMessage); testCase.expected != len(warnings) {
            t.Fatalf("%s: expected the module's warning written %d times on the http path, got %v", testCase.name, testCase.expected, warnings)
        }
    }

    originalArguments := os.Args
    os.Args = []string{"melody"}
    defer func() { os.Args = originalArguments }()

    for _, testCase := range cases {
        cliLogger := &warningRecordingLogger{}
        cliApplication := newCacheWarningTestApplicationOver(t, config.ModeCli, testCase.values, cliLogger)
        cliApplication.modules = []applicationcontract.Module{newModuleHazardModule("storage")}
        cliApplication.bootModuleBootWarnings()
        cliApplication.refuseUnknownBootWarningCodes()

        if runErr := cliApplication.runCli(); nil != runErr {
            t.Fatalf("%s: unexpected run cli error: %v", testCase.name, runErr)
        }

        if warnings := cliLogger.warningsContaining(moduleHazardMessage); testCase.expected != len(warnings) {
            t.Fatalf("%s: expected the module's warning written %d times on a cli run, got %v", testCase.name, testCase.expected, warnings)
        }
    }
}

func TestBootModuleBootWarnings_RefusesANameAnotherOwnerHoldsNamingBoth(t *testing.T) {
    for _, testCase := range []struct {
        name          string
        declaredName  string
        expectedOwner string
    }{
        {"another module", "test.module.hazard", "storage"},
        {"the framework", internal.BootWarningNameSessionUnboundedTtlOnBoundedDefaultStorage, "the framework"},
    } {
        applicationInstance := newCacheWarningTestApplication(t, config.ModeCli, &warningRecordingLogger{})
        secondModule := &bootWarningTestModule{name: "mailer", declarations: []bootWarningDeclaration{{name: testCase.declaredName}}}
        expectedModule := "mailer"

        applicationInstance.modules = []applicationcontract.Module{newModuleHazardModule("storage"), secondModule}

        refusal := refusalOf(t, applicationInstance.bootModuleBootWarnings)
        if nil == refusal || "a module declared a boot warning name another owner already holds" != refusal.Message() {
            t.Fatalf("%s: expected the second declaration refused, got %v", testCase.name, refusal)
        }

        if expectedModule != refusal.Context()["module"] || testCase.expectedOwner != refusal.Context()["owner"] || testCase.declaredName != refusal.Context()["name"] {
            t.Fatalf("%s: expected both owners and the name named, got %v", testCase.name, refusal.Context())
        }
    }
}

func TestBootModuleBootWarnings_AdmitsTheSameModuleRegisteredTwice(t *testing.T) {
    applicationInstance := newCacheWarningTestApplication(t, config.ModeCli, &warningRecordingLogger{})
    applicationInstance.modules = []applicationcontract.Module{newModuleHazardModule("storage"), newModuleHazardModule("storage")}

    if refusal := refusalOf(t, applicationInstance.bootModuleBootWarnings); nil != refusal {
        t.Fatalf("expected a second instance of one module admitted, got %v", refusal)
    }

    frameworkCodes := len(internal.NewBootWarningRegistry().Names())
    if names := applicationInstance.bootWarningRegistryOf().Names(); frameworkCodes+1 != len(names) || "test.module.hazard" != names[frameworkCodes] {
        t.Fatalf("expected the code declared once, got %v", names)
    }
}

func TestBootModuleBootWarnings_RefusesAnEmptyNameAWarningUnderANameTheModuleDidNotDeclareAndAnEmptyMessage(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        modules  []applicationcontract.Module
        expected string
    }{
        {
            "an empty name",
            []applicationcontract.Module{&bootWarningTestModule{name: "mailer", declarations: []bootWarningDeclaration{{name: ""}}}},
            "a module declared a boot warning with an empty name",
        },
        {
            "an undeclared name",
            []applicationcontract.Module{&bootWarningTestModule{name: "mailer", warnings: []applicationcontract.BootWarning{{Name: "test.undeclared", Message: "x"}}}},
            "a module added a boot warning under a name it did not declare",
        },
        {
            "a framework name",
            []applicationcontract.Module{&bootWarningTestModule{name: "mailer", warnings: []applicationcontract.BootWarning{{Name: internal.BootWarningNameFirewallDoorReachUnknown, Message: "x"}}}},
            "a module added a boot warning under a name it did not declare",
        },
        {
            "another module's name",
            []applicationcontract.Module{
                &bootWarningTestModule{name: "storage", declarations: []bootWarningDeclaration{{name: "test.module.hazard"}}},
                &bootWarningTestModule{name: "mailer", warnings: []applicationcontract.BootWarning{{Name: "test.module.hazard", Message: "x"}}},
            },
            "a module added a boot warning under a name it did not declare",
        },
        {
            "an undeclared name from a module with no name",
            []applicationcontract.Module{&bootWarningTestModule{name: "", warnings: []applicationcontract.BootWarning{{Name: internal.BootWarningNameFirewallDoorReachUnknown, Message: "x"}}}},
            "a module added a boot warning under a name it did not declare",
        },
        {
            "an empty message",
            []applicationcontract.Module{&bootWarningTestModule{
                name:         "mailer",
                declarations: []bootWarningDeclaration{{name: "test.module.hazard"}},
                warnings:     []applicationcontract.BootWarning{{Name: "test.module.hazard"}},
            }},
            "a module added a boot warning with an empty message",
        },
    } {
        applicationInstance := newCacheWarningTestApplication(t, config.ModeCli, &warningRecordingLogger{})
        applicationInstance.modules = testCase.modules

        refusal := refusalOf(t, applicationInstance.bootModuleBootWarnings)
        expectedModule := "mailer"
        if "an undeclared name from a module with no name" == testCase.name {
            expectedModule = ""
        }

        if nil == refusal || testCase.expected != refusal.Message() || expectedModule != refusal.Context()["module"] {
            t.Fatalf("%s: expected %q naming the module, got %v", testCase.name, testCase.expected, refusal)
        }

        if 0 != len(applicationInstance.bootWarnings) {
            t.Fatalf("%s: expected nothing collected, got %v", testCase.name, applicationInstance.bootWarnings)
        }
    }
}

func TestRefuseUnknownBootWarningCodes_JudgesEachCodeAgainstTheFrameworkAndTheModulesInBothProcesses(t *testing.T) {
    unknownMessage := "boot warning code names no boot warning the framework or a module writes"

    for _, mode := range []string{config.ModeCli, config.ModeHttp} {
        for _, testCase := range []struct {
            name     string
            code     string
            modules  []applicationcontract.Module
            expected string
        }{
            {"an unknown code", "security.firewallShadowed", nil, unknownMessage},
            {"a module code with no module", "test.module.hazard", nil, unknownMessage},
            {"the retired defaulted environment code", "application.environment.defaulted", nil, unknownMessage},
            {"a framework code only an http process writes", internal.BootWarningNameSessionUnboundedTtlOnBoundedDefaultStorage, nil, ""},
            {"a framework code both processes write", internal.BootWarningNameFirewallDoorReachUnknown, nil, ""},
            {"the ignored process variable code", internal.BootWarningNameProcessEnvironmentVariableIgnored, nil, ""},
            {"the unmatched secret mark code, now a refusal", "application.secretMark.unmatched", nil, unknownMessage},
            {"the undeclared environment key code, now a refusal", "application.environment.undeclaredKey", nil, unknownMessage},
            {"a module code", "test.module.hazard", []applicationcontract.Module{newModuleHazardModule("storage")}, ""},
        } {
            applicationInstance := newCacheWarningTestApplicationOver(t, mode, map[string]string{config.BootWarningsIgnoredKey: "  " + testCase.code}, &warningRecordingLogger{})
            applicationInstance.modules = testCase.modules
            applicationInstance.bootModuleBootWarnings()

            refusal := refusalOf(t, applicationInstance.refuseUnknownBootWarningCodes)
            if "" == testCase.expected {
                if nil != refusal {
                    t.Fatalf("%s %s: expected the code admitted, got %v", mode, testCase.name, refusal)
                }

                continue
            }

            if nil == refusal || testCase.expected != refusal.Message() {
                t.Fatalf("%s %s: expected %q, got %v", mode, testCase.name, testCase.expected, refusal)
            }

            codes, isList := refusal.Context()["codes"].([]string)
            if false == isList || false == slices.Equal(internal.NewBootWarningRegistry().Names(), codes) {
                t.Fatalf("%s %s: expected the codes the list may name, got %v", mode, testCase.name, refusal.Context()["codes"])
            }

            if config.BootWarningsIgnoredKey != refusal.Context()["environmentKey"] || 0 != refusal.Context()["index"] || testCase.code != refusal.Context()["code"] {
                t.Fatalf("%s %s: expected the key, the index and the code named, got %v", mode, testCase.name, refusal.Context())
            }
        }
    }
}

const bootCliCodeProbeMarker = "MELODY_TEST_BOOT_CLI_CODE_PROBE"

func TestBoot_JudgesTheCliCodesAfterTheModulesDeclaredTheirs(t *testing.T) {
    if probe := os.Getenv(bootCliCodeProbeMarker); "" != probe {
        values := map[string]string{
            config.EnvironmentNameKey:     config.EnvironmentDevelopment,
            config.HttpAddressKey:         freeLoopbackAddress(t),
            config.BootWarningsIgnoredKey: map[string]string{"moduleCode": "test.module.hazard", "unknownCode": "test.nobody.writes"}[probe],
        }

        environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: values})
        if nil != environmentErr {
            os.Exit(91)
        }

        configuration, configurationErr := config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
        if nil != configurationErr {
            os.Exit(92)
        }

        applicationInstance := &Application{
            ctx:                  context.Background(),
            configuration:        configuration,
            runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeCli}),
            kernel:               newTestKernel(),
            httpMiddlewares:      newHttpMiddlewareRegistry(newStaticFileServerConfig(testhelper.NewEmbeddedStaticFs(), configuration)),
            cliCommands:          make([]clicontract.Command, 0),
            moduleConfigurations: make(map[string]any),
            modules:              []applicationcontract.Module{newModuleHazardModule("storage")},
        }

        applicationInstance.Boot()

        os.Exit(93)
    }

    for probe, expected := range map[string]struct {
        exitCode int
        output   string
    }{
        "moduleCode":  {93, ""},
        "unknownCode": {1, "boot warning code names no boot warning the framework or a module writes"},
    } {
        child := exec.Command(os.Args[0], "-test.run=^TestBoot_JudgesTheCliCodesAfterTheModulesDeclaredTheirs$")
        child.Env = append(os.Environ(), bootCliCodeProbeMarker+"="+probe)

        output, runErr := child.CombinedOutput()

        exitError, isExitError := runErr.(*exec.ExitError)
        if false == isExitError || expected.exitCode != exitError.ExitCode() {
            t.Fatalf("%s: expected the boot to exit %d, got err %v with output: %s", probe, expected.exitCode, runErr, string(output))
        }

        if false == strings.Contains(string(output), expected.output) {
            t.Fatalf("%s: expected the refusal %q, got: %s", probe, expected.output, string(output))
        }
    }
}

const ignoredProcessVariableFragment = "process environment variable is ignored"

func TestRunCli_WritesTheIgnoredProcessVariableUnderTheIgnoreKey(t *testing.T) {
    originalArguments := os.Args
    os.Args = []string{"melody"}
    defer func() { os.Args = originalArguments }()

    for _, testCase := range []struct {
        name             string
        values           map[string]string
        expectedVariable int
    }{
        {"every code", map[string]string{}, 1},
        {"the variable code ignored", map[string]string{config.BootWarningsIgnoredKey: internal.BootWarningNameProcessEnvironmentVariableIgnored}, 0},
    } {
        cliLogger := &warningRecordingLogger{}
        cliApplication := newCacheWarningTestApplicationOver(t, config.ModeCli, testCase.values, cliLogger)
        cliApplication.refuseUnknownBootWarningCodes()

        cliApplication.bootWarnings = append(cliApplication.bootWarnings, ignoredProcessEnvironmentBootWarnings(cliApplication.configuration, []string{"MELODY_PROCESS_ROLE=worker"})...)

        if runErr := cliApplication.runCli(); nil != runErr {
            t.Fatalf("%s: unexpected run cli error: %v", testCase.name, runErr)
        }

        if warnings := cliLogger.warningsContaining(ignoredProcessVariableFragment); testCase.expectedVariable != len(warnings) {
            t.Fatalf("%s: expected the ignored variable written %d times, got %v", testCase.name, testCase.expectedVariable, warnings)
        }
    }
}

func TestBoot_CollectsTheIgnoredProcessVariable(t *testing.T) {
    t.Setenv(config.HttpAddressKey, "127.0.0.1:1")

    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})
    applicationInstance.MarkParameterSecretOptional("app.misspelled")

    applicationInstance.Boot()

    collected := make(map[string]loggingcontract.Context)
    for _, bootWarning := range applicationInstance.bootWarnings {
        collected[bootWarning.Name] = bootWarning.Context
    }

    if config.HttpAddressKey != collected[internal.BootWarningNameProcessEnvironmentVariableIgnored]["environmentVariable"] {
        t.Fatalf("expected the boot to collect the ignored process variable, got %+v", applicationInstance.bootWarnings)
    }

    /* the test binary boots as a console process, which derives nothing from the generated secret */
    if _, warned := collected[internal.BootWarningNameKernelSecretGenerated]; true == warned {
        t.Fatalf("expected the console process not to warn of the generated secret, got %+v", applicationInstance.bootWarnings)
    }
    if 1 != len(collected) {
        t.Fatalf("expected an optional mark that matched nothing to write no warning, got %+v", applicationInstance.bootWarnings)
    }
}

const bootWarningsBeforeExitProbeMarker = "MELODY_TEST_BOOT_WARNINGS_BEFORE_EXIT_PROBE"

func TestBoot_ARefusedBootWritesTheCollectedBootWarningsBeforeItsExitRecord(t *testing.T) {
    if probe := os.Getenv(bootWarningsBeforeExitProbeMarker); "" != probe {
        projectDirectory, ignored, _ := strings.Cut(probe, "|")
        values := map[string]string{config.EnvironmentNameKey: config.EnvironmentDevelopment, config.HttpAddressKey: freeLoopbackAddress(t)}
        if "ignored" == ignored {
            values[config.BootWarningsIgnoredKey] = internal.BootWarningNameProcessEnvironmentVariableIgnored
        }

        environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: values})
        if nil != environmentErr {
            os.Exit(91)
        }

        configuration, configurationErr := config.NewConfiguration(environment, projectDirectory, config.ConfigurationConfig{})
        if nil != configurationErr {
            os.Exit(92)
        }

        applicationInstance := &Application{
            ctx:                  context.Background(),
            configuration:        configuration,
            runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeCli}),
            kernel:               newTestKernel(),
            cliCommands:          make([]clicontract.Command, 0),
            moduleConfigurations: make(map[string]any),
        }

        lock.NewLazyLocker(applicationInstance.kernel.ServiceContainer())

        applicationInstance.Boot()

        os.Exit(93)
    }

    for _, testCase := range []struct {
        name     string
        ignored  string
        expected bool
    }{
        {"every code", "", true},
        {"the code ignored", "ignored", false},
    } {
        childProjectDirectory := t.TempDir()
        child := exec.Command(os.Args[0], "-test.run=^TestBoot_ARefusedBootWritesTheCollectedBootWarningsBeforeItsExitRecord$")
        child.Env = append(os.Environ(), bootWarningsBeforeExitProbeMarker+"="+childProjectDirectory+"|"+testCase.ignored, config.HttpAddressKey+"=127.0.0.1:1")

        output, runErr := child.CombinedOutput()

        exitError, isExitError := runErr.(*exec.ExitError)
        if false == isExitError || 1 != exitError.ExitCode() {
            t.Fatalf("%s: expected the boot to exit 1, got err %v with output: %s", testCase.name, runErr, string(output))
        }

        journal, readErr := os.ReadFile(filepath.Join(childProjectDirectory, "var", "log", "dev.log"))
        if nil != readErr {
            t.Fatalf("%s: expected the child's journal: %v", testCase.name, readErr)
        }

        refusalAt := strings.Index(string(journal), "a container.Lazy handle names no container service")
        if -1 == refusalAt {
            t.Fatalf("%s: expected the journal to carry the refusal, got: %s", testCase.name, string(journal))
        }

        for _, code := range []string{internal.BootWarningNameProcessEnvironmentVariableIgnored} {
            writtenAt := strings.Index(string(journal), `"bootWarning":"`+code+`"`)
            if testCase.expected != (-1 != writtenAt) {
                t.Fatalf("%s: expected the boot warning %q written %v, got: %s", testCase.name, code, testCase.expected, string(journal))
            }

            if true == testCase.expected && writtenAt > refusalAt {
                t.Fatalf("%s: expected the boot warning %q before the exit record, got: %s", testCase.name, code, string(journal))
            }
        }
    }
}

func TestWriteBootWarnings_WritesOnceAndAnHttpProcessHonoursTheIgnoreKey(t *testing.T) {
    bootWarning := internal.BootWarning{Name: internal.BootWarningNameFirewallDoorReachUnknown, Message: "a firewall door's reach is not known at boot"}

    for values, expected := range map[string]int{"": 1, internal.BootWarningNameFirewallDoorReachUnknown: 0} {
        httpLogger := &warningRecordingLogger{}
        httpApplication := newCacheWarningTestApplicationOver(t, config.ModeHttp, map[string]string{config.BootWarningsIgnoredKey: values}, httpLogger)
        httpApplication.bootWarnings = []internal.BootWarning{bootWarning}

        httpApplication.writeBootWarnings(httpLogger)
        httpApplication.writeBootWarningsBeforeExit(httpLogger)

        if warnings := httpLogger.warningsContaining(bootWarning.Message); expected != len(warnings) {
            t.Fatalf("ignored %q: expected the boot warning written %d times, got %v", values, expected, warnings)
        }
    }
}

const runRefusalBootWarningsProbeMarker = "MELODY_TEST_RUN_REFUSAL_BOOT_WARNINGS_PROBE"

func TestRun_AnHttpRunRefusedBeforeItsWriterWritesTheBootWarningsBeforeItsExitRecord(t *testing.T) {
    if projectDirectory := os.Getenv(runRefusalBootWarningsProbeMarker); "" != projectDirectory {
        environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: map[string]string{
            config.EnvironmentNameKey: config.EnvironmentDevelopment,
            config.HttpAddressKey:     freeLoopbackAddress(t),
        }})
        if nil != environmentErr {
            os.Exit(91)
        }

        configuration, configurationErr := config.NewConfiguration(environment, projectDirectory, config.ConfigurationConfig{})
        if nil != configurationErr {
            os.Exit(92)
        }

        applicationInstance := &Application{
            ctx:                  context.Background(),
            configuration:        configuration,
            runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp}),
            kernel:               newTestKernel(),
            httpMiddlewares:      newHttpMiddlewareRegistry(newStaticFileServerConfig(testhelper.NewEmbeddedStaticFs(), configuration)),
            cliCommands:          make([]clicontract.Command, 0),
            moduleConfigurations: make(map[string]any),
        }

        applicationInstance.RegisterHttpHandlerDecorator(func(next nethttp.Handler) nethttp.Handler {
            return nil
        })

        applicationInstance.Run()

        os.Exit(93)
    }

    childProjectDirectory := t.TempDir()
    child := exec.Command(os.Args[0], "-test.run=^TestRun_AnHttpRunRefusedBeforeItsWriterWritesTheBootWarningsBeforeItsExitRecord$")
    child.Env = append(os.Environ(), runRefusalBootWarningsProbeMarker+"="+childProjectDirectory, config.HttpAddressKey+"=127.0.0.1:1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() {
        t.Fatalf("expected the run to exit 1, got err %v with output: %s", runErr, string(output))
    }

    journal, readErr := os.ReadFile(filepath.Join(childProjectDirectory, "var", "log", "dev.log"))
    if nil != readErr {
        t.Fatalf("expected the child's journal: %v; output: %s", readErr, string(output))
    }

    refusalAt := strings.Index(string(journal), "http handler decorator answered nil")
    writtenAt := strings.Index(string(journal), `"bootWarning":"`+internal.BootWarningNameProcessEnvironmentVariableIgnored+`"`)
    if -1 == refusalAt || -1 == writtenAt || writtenAt > refusalAt {
        t.Fatalf("expected the boot warning before the exit record, got: %s", string(journal))
    }
}

type panickingWarningLogger struct {
    warningRecordingLogger
    entered atomic.Int32
}

func (instance *panickingWarningLogger) Warning(message string, context loggingcontract.Context) {
    instance.entered.Add(1)

    panic("the journal is gone")
}

func TestWriteBootWarningsBeforeExit_AFailingWriteGivesWayToTheExitRecord(t *testing.T) {
    applicationInstance := newCacheWarningTestApplicationOver(t, config.ModeCli, map[string]string{}, &warningRecordingLogger{})
    applicationInstance.bootWarnings = []internal.BootWarning{{Name: internal.BootWarningNameProcessEnvironmentVariableIgnored, Message: "a process environment variable is ignored"}}

    panickingLogger := &panickingWarningLogger{}
    applicationInstance.writeBootWarningsBeforeExit(panickingLogger)

    if 1 != panickingLogger.entered.Load() {
        t.Fatalf("expected the failing write entered once and given way to, entered %d times", panickingLogger.entered.Load())
    }
}

type bootWarningKeepingModule struct {
    bootWarningTestModule
    kept applicationcontract.BootWarningRegistrar
}

func (instance *bootWarningKeepingModule) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    instance.bootWarningTestModule.RegisterBootWarnings(registrar)
    instance.kept = registrar
}

func TestBootModuleBootWarnings_ARegistrarKeptPastItsPhaseIsRefused(t *testing.T) {
    applicationInstance := newCacheWarningTestApplication(t, config.ModeCli, &warningRecordingLogger{})
    module := &bootWarningKeepingModule{bootWarningTestModule: bootWarningTestModule{name: "storage", declarations: []bootWarningDeclaration{{name: "test.module.hazard"}}}}
    applicationInstance.modules = []applicationcontract.Module{module}

    if refusal := refusalOf(t, applicationInstance.bootModuleBootWarnings); nil != refusal {
        t.Fatalf("unexpected refusal: %v", refusal)
    }

    for door, call := range map[string]func(){
        "DeclareBootWarning": func() {
            module.kept.DeclareBootWarning("test.module.late", applicationcontract.BootWarningConfig{})
        },
        "AddBootWarning": func() {
            module.kept.AddBootWarning(applicationcontract.BootWarning{Name: "test.module.hazard", Message: "late"})
        },
    } {
        refusal := refusalOf(t, call)
        if nil == refusal || "a module used its boot warning registrar after RegisterBootWarnings returned" != refusal.Message() || door != refusal.Context()["door"] || "storage" != refusal.Context()["module"] {
            t.Fatalf("%s: expected the sealed registrar refused naming the module and the door, got %v", door, refusal)
        }
    }

    if 0 != len(applicationInstance.bootWarnings) || true == applicationInstance.bootWarningRegistryOf().Known("test.module.late") {
        t.Fatalf("expected nothing collected or declared late, got %v", applicationInstance.bootWarnings)
    }
}

func TestBoot_WarnsOfAMailerLogTransportOutsideDevelopmentInEveryMode(t *testing.T) {
    countLogTransportWarnings := func(applicationInstance *Application) int {
        count := 0
        for _, bootWarning := range applicationInstance.bootWarnings {
            if internal.BootWarningNameMailerLogTransportOutsideDevelopment == bootWarning.Name {
                count = count + 1
            }
        }

        return count
    }

    for _, testCase := range []struct {
        name        string
        environment string
        mode        string
        built       bool
        expected    int
    }{
        {"none built in production", config.EnvironmentProduction, config.ModeHttp, false, 0},
        {"one built in production, http", config.EnvironmentProduction, config.ModeHttp, true, 1},
        {"one built in production, cli", config.EnvironmentProduction, config.ModeCli, true, 1},
        {"one built in development", config.EnvironmentDevelopment, config.ModeHttp, true, 0},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            if true == testCase.built {
                internal.RecordLogTransportBuilt()
                t.Cleanup(internal.ForgetLogTransportBuilt)
            }

            applicationInstance := bootServingTestApplication(t, testCase.environment, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: testCase.mode})}, nil)
            applicationInstance.writeBootWarnings(&warningRecordingLogger{})
            t.Cleanup(func() { _ = applicationInstance.CloseWithContext(context.Background()) })

            if testCase.expected != countLogTransportWarnings(applicationInstance) {
                t.Fatalf("expected %d log transport warnings, got %d", testCase.expected, countLogTransportWarnings(applicationInstance))
            }
        })
    }
}

type logTransportBuiltAtBootProbe struct{}

func TestWriteBootWarnings_WarnsOfAMailerLogTransportAProviderBuiltAtBootOrAfter(t *testing.T) {
    for _, testCase := range []struct {
        name        string
        environment string
        expected    int
    }{
        {"production", config.EnvironmentProduction, 1},
        {"development", config.EnvironmentDevelopment, 0},
    } {
        t.Run(testCase.name+", built at boot", func(t *testing.T) {
            applicationInstance := bootServingTestApplication(t, testCase.environment, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})}, func(applicationInstance *Application) {
                applicationInstance.RegisterService("test.logTransportAtBoot", func(resolver containercontract.Resolver) (*logTransportBuiltAtBootProbe, error) {
                    internal.RecordLogTransportBuilt()
                    t.Cleanup(internal.ForgetLogTransportBuilt)

                    return &logTransportBuiltAtBootProbe{}, nil
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            })
            t.Cleanup(func() { _ = applicationInstance.CloseWithContext(context.Background()) })

            logger := &warningRecordingLogger{}
            applicationInstance.writeBootWarnings(logger)

            if warnings := logger.warningsContaining("a mailer log transport was built outside the development environment"); testCase.expected != len(warnings) {
                t.Fatalf("expected %d warnings, got %v", testCase.expected, warnings)
            }
        })

        t.Run(testCase.name+", built after the application closed", func(t *testing.T) {
            applicationInstance := bootServingTestApplication(t, testCase.environment, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})}, nil)

            logger := &warningRecordingLogger{}
            applicationInstance.writeBootWarnings(logger)
            _ = applicationInstance.CloseWithContext(context.Background())

            internal.RecordLogTransportBuilt()
            t.Cleanup(internal.ForgetLogTransportBuilt)

            if warnings := logger.warningsContaining("a mailer log transport was built outside the development environment"); 0 != len(warnings) {
                t.Fatalf("expected a closed application to write nothing, got %v", warnings)
            }
        })

        t.Run(testCase.name+", built after the warnings were written", func(t *testing.T) {
            applicationInstance := bootServingTestApplication(t, testCase.environment, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})}, nil)

            logger := &warningRecordingLogger{}
            applicationInstance.writeBootWarnings(logger)

            internal.RecordLogTransportBuilt()
            internal.RecordLogTransportBuilt()
            t.Cleanup(internal.ForgetLogTransportBuilt)
            t.Cleanup(internal.ForgetLogTransportBuilt)

            if warnings := logger.warningsContaining("a mailer log transport was built outside the development environment"); testCase.expected != len(warnings) {
                t.Fatalf("expected %d warnings, got %v", testCase.expected, warnings)
            }

            _ = applicationInstance.CloseWithContext(context.Background())

            internal.RecordLogTransportBuilt()
            t.Cleanup(internal.ForgetLogTransportBuilt)

            if warnings := logger.warningsContaining("a mailer log transport was built outside the development environment"); testCase.expected != len(warnings) {
                t.Fatalf("expected the closed application to write nothing more, got %v", warnings)
            }
        })
    }
}

type inMemoryGuardBuiltAtBootProbe struct{}

func TestWriteBootWarnings_WarnsOfAnInMemoryGuardBuiltBeforeAtOrAfterTheBootInAnHttpProcessOutsideDevelopment(t *testing.T) {
    for _, guard := range []struct {
        name    string
        message string
        record  func()
        forget  func()
    }{
        {internal.BootWarningNameTotpInMemoryReplayGuard, "a totp second factor authenticator was built on its default in-process replay guard", internal.RecordInMemoryTotpReplayGuardBuilt, internal.ForgetInMemoryTotpReplayGuardBuilt},
        {internal.BootWarningNameHmacInMemoryNonceGuard, "an hmac token source was built on its default in-process nonce guard", internal.RecordInMemoryHmacNonceGuardBuilt, internal.ForgetInMemoryHmacNonceGuardBuilt},
    } {
        for _, testCase := range []struct {
            name        string
            environment string
            mode        string
            builtAt     string
            expected    int
        }{
            {"none built in production", config.EnvironmentProduction, config.ModeHttp, "", 0},
            {"built before the boot in production", config.EnvironmentProduction, config.ModeHttp, "before", 1},
            {"built at boot in production", config.EnvironmentProduction, config.ModeHttp, "boot", 1},
            {"built after the warnings in production", config.EnvironmentProduction, config.ModeHttp, "after", 1},
            {"built before the boot in production, cli", config.EnvironmentProduction, config.ModeCli, "before", 0},
            {"built after the warnings in production, cli", config.EnvironmentProduction, config.ModeCli, "after", 0},
            {"built before the boot in development", config.EnvironmentDevelopment, config.ModeHttp, "before", 0},
            {"built after the warnings in development", config.EnvironmentDevelopment, config.ModeHttp, "after", 0},
        } {
            t.Run(guard.name+", "+testCase.name, func(t *testing.T) {
                if "before" == testCase.builtAt {
                    guard.record()
                    t.Cleanup(guard.forget)
                }

                applicationInstance := bootServingTestApplication(t, testCase.environment, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: testCase.mode})}, func(applicationInstance *Application) {
                    if "boot" != testCase.builtAt {
                        return
                    }

                    applicationInstance.RegisterService("test.inMemoryGuardAtBoot", func(resolver containercontract.Resolver) (*inMemoryGuardBuiltAtBootProbe, error) {
                        guard.record()
                        t.Cleanup(guard.forget)

                        return &inMemoryGuardBuiltAtBootProbe{}, nil
                    }, containercontract.RegisterOptions{BuiltAtBoot: true})
                })

                logger := &warningRecordingLogger{}
                applicationInstance.writeBootWarnings(logger)

                if "after" == testCase.builtAt {
                    guard.record()
                    guard.record()
                    t.Cleanup(guard.forget)
                    t.Cleanup(guard.forget)
                }

                if warnings := logger.warningsContaining(guard.message); testCase.expected != len(warnings) {
                    t.Fatalf("expected %d warnings, got %v", testCase.expected, warnings)
                }

                _ = applicationInstance.CloseWithContext(context.Background())

                guard.record()
                t.Cleanup(guard.forget)

                if warnings := logger.warningsContaining(guard.message); testCase.expected != len(warnings) {
                    t.Fatalf("expected the closed application to write nothing more, got %v", warnings)
                }
            })
        }
    }
}

func TestCollectGeneratedSecretWarning_WarnsOnlyTheHttpProcess(t *testing.T) {
    for mode, expected := range map[string]int{config.ModeHttp: 1, config.ModeCli: 0} {
        applicationInstance := newCacheWarningTestApplicationOver(t, mode, map[string]string{}, &warningRecordingLogger{})
        if false == applicationInstance.configuration.Kernel().SecretGenerated() {
            t.Fatalf("%s: expected the unset secret drawn at random", mode)
        }

        applicationInstance.collectGeneratedSecretWarning()

        warned := 0
        for _, bootWarning := range applicationInstance.bootWarnings {
            if internal.BootWarningNameKernelSecretGenerated == bootWarning.Name {
                warned++
            }
        }

        if expected != warned {
            t.Fatalf("%s: expected %d generated secret warnings, got %+v", mode, expected, applicationInstance.bootWarnings)
        }
    }
}

func TestBoot_WeakSecretAdmittedBootsOutsideDevelopmentOnAGeneratedSecretAndWarns(t *testing.T) {
    applicationInstance := bootServingTestApplicationWithEnvironment(t, config.EnvironmentProduction, config.SecretKey+"=\n", ApplicationConfig{WeakSecretAdmitted: true}, nil)
    t.Cleanup(func() { _ = applicationInstance.CloseWithContext(context.Background()) })

    if false == applicationInstance.configuration.Kernel().SecretGenerated() || config.SecretMinimumBytes != len(applicationInstance.configuration.Kernel().Secret()) {
        t.Fatal("expected the admitted missing secret drawn at random")
    }

    warned := false
    for _, bootWarning := range applicationInstance.bootWarnings {
        warned = warned || internal.BootWarningNameKernelSecretGenerated == bootWarning.Name
    }

    if false == warned {
        t.Fatalf("expected the generated secret warned of, got %+v", applicationInstance.bootWarnings)
    }
}

type lateTeardownCollaboratorProbe struct {
    label string
}

type lateTeardownHolderProbe struct {
    collaborator *lateTeardownCollaboratorProbe
}

/* the teardown closes it, so it may close after what it holds */
func (instance *lateTeardownHolderProbe) CloseWithContext(closeContext context.Context) error {
    return nil
}

const lateTeardownCollaboratorWarningFragment = "holds a service filed only after it"

func waitForWarnings(logger *warningRecordingLogger, fragment string, expected int) []string {
    deadline := time.Now().Add(2 * time.Second)

    for len(logger.warningsContaining(fragment)) < expected && true == time.Now().Before(deadline) {
        time.Sleep(time.Millisecond)
    }

    return logger.warningsContaining(fragment)
}

func TestBoot_WarnsOfAServiceBuiltAtBootHoldingAServiceFiledAfterTheBoot(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        values   map[string]string
        expected int
    }{
        {"written", nil, 1},
        {"ignored", map[string]string{config.BootWarningsIgnoredKey: internal.BootWarningNameTeardownCollaboratorFiledAfterBoot}, 0},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            applicationInstance := newEnvironmentKeyBootApplication(t, testCase.values)
            t.Cleanup(func() { _ = applicationInstance.CloseWithContext(context.Background()) })

            collaborator := &lateTeardownCollaboratorProbe{label: "late"}

            applicationInstance.RegisterService("app.late.collaborator", func(_ containercontract.Resolver) (*lateTeardownCollaboratorProbe, error) {
                return collaborator, nil
            }, containercontract.RegisterOptions{})
            applicationInstance.RegisterService("app.late.holder", func(_ containercontract.Resolver) (*lateTeardownHolderProbe, error) {
                return &lateTeardownHolderProbe{collaborator: collaborator}, nil
            }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

            applicationInstance.Boot()

            if _, getErr := applicationInstance.kernel.ServiceContainer().Get(context.Background(), "app.late.collaborator"); nil != getErr {
                t.Fatalf("unexpected get error: %v", getErr)
            }

            logger := &warningRecordingLogger{}
            applicationInstance.writeBootWarnings(logger)

            waitForWarnings(logger, lateTeardownCollaboratorWarningFragment, testCase.expected)

            if _, getErr := applicationInstance.kernel.ServiceContainer().Get(context.Background(), "app.late.collaborator"); nil != getErr {
                t.Fatalf("unexpected get error: %v", getErr)
            }

            time.Sleep(50 * time.Millisecond)

            if warnings := logger.warningsContaining(lateTeardownCollaboratorWarningFragment); testCase.expected != len(warnings) {
                t.Fatalf("expected the pair written %d times, got %v", testCase.expected, warnings)
            }
        })
    }
}

func TestLateTeardownCollaborators_HoldsThePairsUntilArmedAndWritesNoneWhenIgnored(t *testing.T) {
    for _, ignored := range []bool{false, true} {
        collaborators := &lateTeardownCollaborators{}
        logger := &warningRecordingLogger{}

        collaborators.record("app.holder", "app.holder", "app.collaborator")

        if 0 != len(logger.warningsContaining(lateTeardownCollaboratorWarningFragment)) {
            t.Fatalf("expected nothing written before the boot warnings' logger is known")
        }

        collaborators.arm(logger, ignored)
        collaborators.record("app.holder", "app.holder", "app.other")

        expected := 2
        if true == ignored {
            expected = 0
        }

        if warnings := logger.warningsContaining(lateTeardownCollaboratorWarningFragment); expected != len(warnings) {
            t.Fatalf("ignored %v: expected %d warnings, got %v", ignored, expected, warnings)
        }
    }
}

type firstWarningPanickingLogger struct {
    warningRecordingLogger
    panicked atomic.Bool
}

func (instance *firstWarningPanickingLogger) Warning(message string, context loggingcontract.Context) {
    if true == instance.panicked.CompareAndSwap(false, true) {
        panic("the logger failed")
    }

    instance.warningRecordingLogger.Warning(message, context)
}

func TestWriteBootWarnings_ArmsTheLateCollaboratorsWhenAWarningWritePanics(t *testing.T) {
    applicationInstance := &Application{bootWarnings: []internal.BootWarning{{Name: internal.BootWarningNameServiceBuiltAtBootFailed, Message: "a warning"}}}
    logger := &firstWarningPanickingLogger{}

    func() {
        defer func() { _ = recover() }()

        applicationInstance.writeBootWarnings(logger)
    }()

    applicationInstance.lateTeardownCollaborators.record("app.holder", "app.holder", "app.collaborator")

    if warnings := logger.warningsContaining(lateTeardownCollaboratorWarningFragment); 1 != len(warnings) {
        t.Fatalf("expected the pair written once the panicking write left, got %v", warnings)
    }
}

func TestWriteBootWarnings_AMailerLogTransportIsWarnedOfOnlyByTheApplicationWhoseProviderBuiltIt(t *testing.T) {
    const logTransportWarningFragment = "a mailer log transport was built outside the development environment"

    registerLogTransportProbe := func(serviceName string, builtAtBoot bool) func(applicationInstance *Application) {
        return func(applicationInstance *Application) {
            applicationInstance.RegisterService(serviceName, func(resolver containercontract.Resolver) (*logTransportBuiltAtBootProbe, error) {
                internal.RecordLogTransportBuilt()
                t.Cleanup(internal.ForgetLogTransportBuilt)

                return &logTransportBuiltAtBootProbe{}, nil
            }, containercontract.RegisterOptions{BuiltAtBoot: builtAtBoot})
        }
    }

    first := bootServingTestApplication(t, config.EnvironmentProduction, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})}, registerLogTransportProbe("test.firstLogTransport", false))
    t.Cleanup(func() { _ = first.CloseWithContext(context.Background()) })
    second := bootServingTestApplication(t, config.EnvironmentProduction, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})}, registerLogTransportProbe("test.secondLogTransport", true))
    t.Cleanup(func() { _ = second.CloseWithContext(context.Background()) })

    firstLogger := &warningRecordingLogger{}
    first.writeBootWarnings(firstLogger)
    secondLogger := &warningRecordingLogger{}
    second.writeBootWarnings(secondLogger)

    if 0 != len(firstLogger.warningsContaining(logTransportWarningFragment)) || 1 != len(secondLogger.warningsContaining(logTransportWarningFragment)) {
        t.Fatalf("expected the boot warning written by the application that built the transport only, got %v and %v", firstLogger.warningsContaining(logTransportWarningFragment), secondLogger.warningsContaining(logTransportWarningFragment))
    }

    if _, getErr := first.kernel.ServiceContainer().Get(context.Background(), "test.firstLogTransport"); nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    if 1 != len(firstLogger.warningsContaining(logTransportWarningFragment)) || 1 != len(secondLogger.warningsContaining(logTransportWarningFragment)) {
        t.Fatalf("expected a transport built later announced through its own application's logger only, got %v and %v", firstLogger.warningsContaining(logTransportWarningFragment), secondLogger.warningsContaining(logTransportWarningFragment))
    }
}

func TestRunHttp_WarnsOfAContextNothingCancels(t *testing.T) {
    cancellable, cancel := context.WithCancel(context.Background())
    defer cancel()

    for _, testCase := range []struct {
        name     string
        ctx      context.Context
        values   map[string]string
        expected int
    }{
        {"the background context", context.Background(), nil, 1},
        {"a context cut from its cancel", context.WithoutCancel(cancellable), nil, 1},
        {"a cancellable context", cancellable, nil, 0},
        {"the code ignored", context.Background(), map[string]string{config.BootWarningsIgnoredKey: internal.BootWarningNameHttpContextNeverCancelled}, 0},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            logger := &warningRecordingLogger{}
            applicationInstance := newCacheWarningTestApplicationOver(t, config.ModeHttp, testCase.values, logger)

            /* a closed listener ends the server at once, since nothing can cancel its context */
            listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
            if nil != listenErr {
                t.Fatalf("unexpected listen error: %v", listenErr)
            }
            _ = listener.Close()
            applicationInstance.httpListener = listener

            if runErr := applicationInstance.runHttp(testCase.ctx); nil == runErr {
                t.Fatalf("expected the closed listener to end the server")
            }

            if warnings := logger.warningsContaining("under a context nothing cancels"); testCase.expected != len(warnings) {
                t.Fatalf("expected the warning written %d times, got %v", testCase.expected, warnings)
            }
        })
    }
}
