package config

import (
    "bytes"
    "context"
    "errors"
    "fmt"
    "io"
    "log"
    "os"
    "path/filepath"
    "reflect"
    "slices"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/configseam"
    "github.com/precision-soft/melody/v4/logging"
)

func TestConfigurationDefaultsAndTemplateResolution(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    projectDirectory := filepath.Join("/tmp", "melody")
    configuration, err := NewConfiguration(environment, projectDirectory, ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    if projectDirectory != configuration.Kernel().ProjectDirectory() {
        t.Fatalf("expected project dir to be resolved")
    }

    expectedLogsDirectory := filepath.Join(projectDirectory, "var", "log")
    if expectedLogsDirectory != configuration.MustGet(KernelLogsDirectory).MustString() {
        t.Fatalf("expected logs dir template to be resolved")
    }

    expectedLogPath := filepath.Join(expectedLogsDirectory, EnvironmentDevelopment+".log")
    if expectedLogPath != configuration.MustGet(KernelLogPath).MustString() {
        t.Fatalf("expected log path template to be resolved")
    }

    if ModeHttp != configuration.Kernel().DefaultMode() {
        t.Fatalf("expected default mode http")
    }
}

func TestConfigurationEnvironmentOverridesDefaultsWhenNonEmpty(t *testing.T) {
    source := &testEnvironmentSource{
        values: map[string]string{
            EnvironmentNameKey: EnvironmentProduction,
            HttpAddressKey:     ":9090",
            SecretKey:          "0123456789abcdef0123456789abcdef",
        },
    }

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    if EnvironmentProduction != configuration.Kernel().Environment() {
        t.Fatalf("expected environment to be overridden")
    }

    if ":9090" != configuration.MustGet(KernelHttpAddress).MustString() {
        t.Fatalf("expected http address to be overridden")
    }
}

func TestConfigurationMustGetMissingPanics(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    defer func() {
        if nil == recover() {
            t.Fatalf("expected panic")
        }
    }()

    _ = configuration.MustGet("missing.parameter")
}

func TestConfigurationRegisterRuntimeValidationPanics(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected panic for empty name")
            }
        }()

        configuration.RegisterRuntime("", "x")
    }()

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected panic for reserved prefix")
            }
        }()

        configuration.RegisterRuntime("kernel.forbidden", "x")
    }()

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected panic for duplicate name")
            }
        }()

        configuration.RegisterRuntime("runtime.value", "1")
        configuration.RegisterRuntime("runtime.value", "2")
    }()
}

func TestConfigurationRegisterRuntime_SuccessfullyRegisters(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    configuration.RegisterRuntime("app.custom_value", "hello")

    parameter := configuration.Get("app.custom_value")
    if nil == parameter {
        t.Fatalf("expected parameter to exist after RegisterRuntime")
    }

    if "hello" != parameter.MustString() {
        t.Fatalf("expected parameter value 'hello', got: %s", parameter.MustString())
    }
}

func TestConfigurationRegisterRuntime_PreBootTemplateIsDeferredThenResolves(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{"APP_URL": "https://example.test"}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    configuration.RegisterRuntime("app.callback", "%env(APP_URL)%/callback")

    parameter := configuration.Get("app.callback")
    if nil == parameter {
        t.Fatalf("expected parameter to exist after RegisterRuntime")
    }

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected a pre-boot read of a templated runtime parameter to refuse, not serve the raw template")
            }
        }()

        _ = parameter.MustString()
    }()

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if "https://example.test/callback" != parameter.MustString() {
        t.Fatalf("expected the resolved value after boot, got: %s", parameter.MustString())
    }
}

func TestConfigurationRegisterRuntime_PreBootLiteralPercentIsReadable(t *testing.T) {
    for _, literal := range []string{"Coverage 95%", "a%2Fb", "50% off"} {
        environment, err := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{}})
        if nil != err {
            t.Fatalf("new environment error: %v", err)
        }

        configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
        if nil != err {
            t.Fatalf("new configuration error: %v", err)
        }

        configuration.RegisterRuntime("app.literal", literal)

        if literal != configuration.MustGet("app.literal").MustString() {
            t.Fatalf("%q: expected the literal readable before boot, got %q", literal, configuration.MustGet("app.literal").MustString())
        }

        if resolveErr := configuration.Resolve(); nil != resolveErr {
            t.Fatalf("%q: unexpected resolve error: %v", literal, resolveErr)
        }

        if literal != configuration.MustGet("app.literal").MustString() {
            t.Fatalf("%q: expected the literal unchanged after boot, got %q", literal, configuration.MustGet("app.literal").MustString())
        }
    }
}

func TestConfigurationRegisterRuntime_PreBootDoubledPercentIsDeferredThenResolves(t *testing.T) {
    environment, err := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{}})
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    configuration.RegisterRuntime("app.password", "pa%%ss")

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected a pre-boot read of a doubled-percent value to refuse, not serve the escaped form")
            }
        }()

        _ = configuration.MustGet("app.password").MustString()
    }()

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if "pa%ss" != configuration.MustGet("app.password").MustString() {
        t.Fatalf("expected the folded percent after boot, got %q", configuration.MustGet("app.password").MustString())
    }
}

func TestConfigurationRegisterRuntime_PreBootParameterReferenceIsDeferredThenResolves(t *testing.T) {
    environment, err := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{}})
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    configuration.RegisterRuntime("app.banner", "service-%app.name%")

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected a pre-boot read of a forward reference to refuse, not serve the raw template")
            }
        }()

        _ = configuration.MustGet("app.banner").MustString()
    }()

    configuration.RegisterRuntime("app.name", "melody")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if "service-melody" != configuration.MustGet("app.banner").MustString() {
        t.Fatalf("expected the reference settled after boot, got %q", configuration.MustGet("app.banner").MustString())
    }
}

func TestConfigurationRegisterRuntime_ConcurrentCallsDoNotPanic(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    done := make(chan any, 10)

    for i := 0; i < 10; i++ {
        go func(index int) {
            defer func() {
                done <- recover()
            }()

            configuration.RegisterRuntime(fmt.Sprintf("app.concurrent_%d", index), index)
        }(i)
    }

    for i := 0; i < 10; i++ {
        if recovered := <-done; nil != recovered {
            t.Fatalf("expected no concurrent registration to panic, got %v", recovered)
        }
    }

    for i := 0; i < 10; i++ {
        if registered := configuration.MustGet(fmt.Sprintf("app.concurrent_%d", i)).Value(); i != registered {
            t.Fatalf("expected app.concurrent_%d to hold %d, got %v", i, i, registered)
        }
    }
}

func TestConfiguration_ConcurrentRegisterAndReadIsRaceFree(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    var waitGroup sync.WaitGroup

    for writerIndex := 0; writerIndex < 8; writerIndex++ {
        waitGroup.Add(1)
        go func(index int) {
            defer waitGroup.Done()
            for iteration := 0; iteration < 50; iteration++ {
                func() {
                    defer func() { _ = recover() }()
                    configuration.RegisterRuntime(fmt.Sprintf("app.runtime_%d_%d", index, iteration), index)
                }()
            }
        }(writerIndex)
    }

    for readerIndex := 0; readerIndex < 8; readerIndex++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            for iteration := 0; iteration < 200; iteration++ {
                _ = configuration.Get("app.runtime_0_0")
                _ = configuration.Names()
                _ = configuration.Parameters()
            }
        }()
    }

    waitGroup.Wait()
}

func TestRegisterRuntimeAddsValue(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    configuration.RegisterRuntime("runtime.test", "x")

    if "x" != configuration.MustGet("runtime.test").MustString() {
        t.Fatalf("expected runtime value to be visible")
    }
}

func TestEnvPlaceholderPattern_RejectsIdentifiersStartingWithDigit(t *testing.T) {
    if true == envPlaceholderPattern.MatchString("%env(1INVALID)%") {
        t.Fatalf("expected pattern to reject identifier starting with digit")
    }
}

func TestEnvPlaceholderPattern_AcceptsIdentifiersStartingWithLetterOrUnderscore(t *testing.T) {
    if false == envPlaceholderPattern.MatchString("%env(VALID_KEY)%") {
        t.Fatalf("expected pattern to accept identifier starting with letter")
    }

    if false == envPlaceholderPattern.MatchString("%env(_VALID)%") {
        t.Fatalf("expected pattern to accept identifier starting with underscore")
    }
}

func TestTemplateReferences_RejectsIdentifiersStartingWithDigit(t *testing.T) {
    if _, names := templateReferences("%1invalid%"); 0 != len(names) {
        t.Fatalf("expected pattern to reject identifier starting with digit")
    }
}

func TestTemplateReferences_AcceptsDottedAndSingleCharacterIdentifiers(t *testing.T) {
    if _, names := templateReferences("%kernel.project_directory%%a%"); false == slices.Equal([]string{"kernel.project_directory", "a"}, names) {
        t.Fatalf("expected pattern to accept dotted identifier")
    }
}

func TestTemplateReferences_SeparatesKeysFromParameters(t *testing.T) {
    keys, names := templateReferences("%env(APP_X)%-%app.x%")
    if false == slices.Equal([]string{"APP_X"}, keys) || false == slices.Equal([]string{"app.x"}, names) {
        t.Fatalf("expected one key and one parameter, got %v %v", keys, names)
    }
}

func TestConfiguration_EscapedPercentLiteralDoesNotFailValidation(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{
        CliDescriptionKey: "%%APP_NAME%% stays literal",
    }}

    environment, environmentErr := NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    configuration, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("a correctly escaped percent literal must not fail configuration validation: %v", configurationErr)
    }

    resolved := configuration.MustGet(KernelCliDescription).MustString()
    if "%APP_NAME% stays literal" != resolved {
        t.Fatalf("expected the escaped percents to unescape, got %q", resolved)
    }
}

func TestRegisterRuntime_AfterResolveResolvesTheTemplate(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{"MAIL_HOST": "smtp.example.com"}}

    environment, environmentErr := NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := NewConfiguration(environment, t.TempDir(), ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    configuration.RegisterRuntime("mail.host", "%env(MAIL_HOST)%")

    if "smtp.example.com" != configuration.MustGet("mail.host").MustString() {
        t.Fatalf("expected the post-boot template to resolve, got %q", configuration.MustGet("mail.host").MustString())
    }
}

func TestRegisterRuntime_BeforeBootLeavesAForwardReferenceForTheBootPass(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, environmentErr := NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := NewConfiguration(environment, t.TempDir(), ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    configuration.RegisterRuntime("app.url", "%app.host%/api")
    configuration.RegisterRuntime("app.host", "https://acme.test")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if "https://acme.test/api" != configuration.MustGet("app.url").MustString() {
        t.Fatalf("expected the forward reference to resolve at boot, got %q", configuration.MustGet("app.url").MustString())
    }
}

/* names no secret name pattern matches, so only the declaration can mark */
func TestRegisterRuntimeSecret_MarksOnlyTheDeclaredParameter(t *testing.T) {
    configuration := newResolvedConfiguration(
        t,
        map[string]string{
            "CLIENT_ID":     "public-identifier",
            "CLIENT_CIPHER": "P4ssPhrase",
        },
        func(configuration *Configuration) {
            configuration.RegisterRuntime("app.client_id", "%env(CLIENT_ID)%")
            configuration.RegisterRuntimeSecret("app.client_cipher", "%env(CLIENT_CIPHER)%")
        },
    )

    expectations := map[string]bool{
        "app.client_id":     false,
        "app.client_cipher": true,
    }

    for name, expectedSecret := range expectations {
        parameter := configuration.Get(name)
        if nil == parameter {
            t.Fatalf("expected parameter %q to exist", name)
        }

        if expectedSecret != parameter.IsSecret() {
            t.Fatalf("expected %q secret marking to be %t", name, expectedSecret)
        }
    }
}

func TestRegisterRuntimeSecret_LeavesTheValueIntact(t *testing.T) {
    configuration := newResolvedConfiguration(
        t,
        map[string]string{"CLIENT_SECRET": "P4ssPhrase"},
        func(configuration *Configuration) {
            configuration.RegisterRuntimeSecret("app.client_secret", "%env(CLIENT_SECRET)%")
        },
    )

    if "P4ssPhrase" != configuration.Get("app.client_secret").MustString() {
        t.Fatalf("expected the secret value to resolve in full for its consumers")
    }
}

/* names no secret name pattern matches, so only the declaration and its travel can mark */
func TestRegisterRuntimeSecret_PropagatesToParametersThatReadIt(t *testing.T) {
    configuration := newResolvedConfiguration(
        t,
        map[string]string{"DATABASE_CIPHER": "P4ssPhrase"},
        func(configuration *Configuration) {
            configuration.RegisterRuntimeSecret("database.cipher", "%env(DATABASE_CIPHER)%")
            configuration.RegisterRuntime("database.address", "postgres://app:%database.cipher%@db:5432/app")
        },
    )

    dsnParameter := configuration.Get("database.address")
    if nil == dsnParameter {
        t.Fatalf("expected the dsn parameter to exist")
    }

    if "postgres://app:P4ssPhrase@db:5432/app" != dsnParameter.MustString() {
        t.Fatalf("expected the dsn to resolve in full, got %q", dsnParameter.MustString())
    }

    if false == dsnParameter.IsSecret() {
        t.Fatalf("expected the dsn to inherit the secret marking of the password it reads")
    }
}

func TestRegisterRuntime_LeavesAnOrdinaryParameterUnmarked(t *testing.T) {
    configuration := newResolvedConfiguration(
        t,
        map[string]string{"API_URL": "https://api.example.test"},
        func(configuration *Configuration) {
            configuration.RegisterRuntime("app.api_url", "%env(API_URL)%")
        },
    )

    if true == configuration.Get("app.api_url").IsSecret() {
        t.Fatalf("expected an ordinary parameter to stay unmarked")
    }
}

func TestMarkSecret_PropagatesRetroactivelyToDirectReaders(t *testing.T) {
    configuration, err := newConfigurationWithApplicationKeys(
        map[string]string{"DB_PASSWORD": "hunter2"},
        []configcontract.EnvironmentKey{applicationKey("DB_PASSWORD", "database.password", "")},
    )
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    configuration.RegisterRuntime("database.dsn", "postgres://app:%env(DB_PASSWORD)%@db/app")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    if true == configuration.MustGet("database.dsn").IsSecret() {
        t.Fatalf("expected the dsn to start unmarked")
    }

    if false == configuration.MarkSecret("database.password") {
        t.Fatalf("expected the marking to land")
    }

    if false == configuration.MustGet("database.password").IsSecret() {
        t.Fatalf("expected the parameter itself to be marked")
    }

    if false == configuration.MustGet("database.dsn").IsSecret() {
        t.Fatalf("expected the late marking to travel to the parameter assembled from the key")
    }
}

func TestMarkSecret_ReadsAReferenceBehindAnEscapedPercent(t *testing.T) {
    configuration, err := NewConfiguration(&Environment{values: map[string]string{}}, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    configuration.RegisterRuntime("db.pass", "hunter2")
    configuration.RegisterRuntime("app.reader", "a%%%db.pass%")
    configuration.RegisterRuntime("app.literal", "a%%db.pass%%")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    if false == configuration.MarkSecret("db.pass") {
        t.Fatalf("expected the marking to land")
    }

    if false == configuration.MustGet("app.reader").IsSecret() {
        t.Fatalf("expected the reader behind an escaped percent marked")
    }

    if true == configuration.MustGet("app.literal").IsSecret() {
        t.Fatalf("expected a doubled percent around the name read as a literal, not a reference")
    }
}

func TestMarkSecret_PropagatesRetroactivelyThroughDerivationChains(t *testing.T) {
    configuration, err := newConfigurationWithApplicationKeys(
        map[string]string{
            "G6_SECRET": "hunter2",
            "G6_MIDDLE": "x-%env(G6_SECRET)%",
            "G6_OUTER":  "y-%env(G6_MIDDLE)%",
        },
        []configcontract.EnvironmentKey{applicationKey("G6_SECRET", "g6.secret", "")},
    )
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    configuration.RegisterRuntime("g6.middle", "%env(G6_MIDDLE)%")
    configuration.RegisterRuntime("g6.outer", "%env(G6_OUTER)%")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    if true == configuration.MustGet("g6.outer").IsSecret() {
        t.Fatalf("expected the two-hop derivation to start unmarked")
    }

    if false == configuration.MarkSecret("g6.secret") {
        t.Fatalf("expected the marking to land")
    }

    if false == configuration.MustGet("g6.middle").IsSecret() {
        t.Fatalf("expected the direct reader to be marked")
    }

    if false == configuration.MustGet("g6.outer").IsSecret() {
        t.Fatalf("expected the mark to follow the chain to the two-hop derivation")
    }
}

func TestMarkSecret_AKernelParameterMarksTheReadersOfItsKey(t *testing.T) {
    configuration, err := NewConfiguration(&Environment{values: map[string]string{LogPathKey: "/var/log/app.log"}}, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    configuration.RegisterRuntime("observability.sink", "file://%kernel.log_path%")
    configuration.RegisterRuntime("observability.copy", "file://%env("+LogPathKey+")%")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    if false == configuration.MarkSecret(KernelLogPath) {
        t.Fatalf("expected the marking to land")
    }

    if false == configuration.MustGet("observability.sink").IsSecret() || false == configuration.MustGet("observability.copy").IsSecret() {
        t.Fatalf("expected the late marking to reach both readers")
    }
}

func TestRegisterRuntime_FailedResolutionLeavesNoHalfMadeParameter(t *testing.T) {
    environment := &Environment{values: map[string]string{}}

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    func() {
        defer func() {
            if recoveredValue := recover(); nil == recoveredValue {
                t.Fatalf("expected the unresolvable registration to panic")
            }
        }()

        configuration.RegisterRuntime("mail.dsn", "%env(UNDEFINED_MAIL_DSN)%")
    }()

    if nil != configuration.Get("mail.dsn") {
        t.Fatalf("expected the failed registration to leave no parameter behind")
    }

    configuration.RegisterRuntime("mail.dsn", "smtp://mail.internal")
    if "smtp://mail.internal" != configuration.MustGet("mail.dsn").MustString() {
        t.Fatalf("expected the corrected retry to register cleanly")
    }
}

func TestRegisterRuntime_RefusesWhitespaceNames(t *testing.T) {
    environment := &Environment{values: map[string]string{}}

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    func() {
        defer func() {
            recoveredValue := recover()
            if nil == recoveredValue {
                t.Fatalf("expected the whitespace-only name to be refused")
            }

            recoveredErr, isError := recoveredValue.(error)
            if false == isError || false == strings.Contains(recoveredErr.Error(), "empty names") {
                t.Fatalf("expected the empty-name refusal for a whitespace-only name, got: %v", recoveredValue)
            }
        }()

        configuration.RegisterRuntime("   ", "value")
    }()

    func() {
        defer func() {
            if recoveredValue := recover(); nil == recoveredValue {
                t.Fatalf("expected the padded name to be refused")
            }
        }()

        configuration.RegisterRuntime(" mail.dsn ", "value")
    }()
}

func TestRuntimeParameter_ConversionErrorNamesTheParameter(t *testing.T) {
    environment := &Environment{values: map[string]string{}}

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    configuration.RegisterRuntime("app.pool_size", "not-a-number")

    _, intErr := configuration.MustGet("app.pool_size").Int()
    if nil == intErr {
        t.Fatalf("expected the conversion to fail")
    }

    var exceptionErr *exception.Error
    if false == errors.As(intErr, &exceptionErr) {
        t.Fatalf("expected an exception error, got: %v", intErr)
    }
    if "app.pool_size" != exceptionErr.Context()["parameterName"] {
        t.Fatalf("expected the parameter name in the error context, got: %v", exceptionErr.Context())
    }
}

/* silences the standard logger: the configuration reports through it on several paths */
func TestMain(mainInstance *testing.M) {
    log.SetOutput(io.Discard)
    os.Exit(mainInstance.Run())
}

func TestRegisterRuntime_ALateParameterInheritsTheSecretMarkOfTheEnvironmentKeyItReads(t *testing.T) {
    configuration := newLateRegistrationConfiguration(t)

    configuration.RegisterRuntime("app.dsn.late", "postgres://user:%env(DB_PASSWORD)%@db/app")

    if false == configuration.MustGet("app.dsn.late").IsSecret() {
        t.Fatalf("expected the late parameter to inherit the marking of the credential it reads")
    }
}

func TestRegisterRuntime_ALateParameterInheritsTheSecretMarkOfTheParameterItReads(t *testing.T) {
    configuration := newLateRegistrationConfiguration(t)

    configuration.RegisterRuntime("app.dsn.viaParameter", "postgres://user:%database.password%@db/app")

    if false == configuration.MustGet("app.dsn.viaParameter").IsSecret() {
        t.Fatalf("expected the marking to travel through a parameter reference too")
    }
}

func TestRegisterRuntime_ALateParameterReadingNoCredentialStaysUnmarked(t *testing.T) {
    configuration := newLateRegistrationConfiguration(t)

    configuration.RegisterRuntime("app.endpoint.late", "https://api.internal/v1")

    if true == configuration.MustGet("app.endpoint.late").IsSecret() {
        t.Fatalf("expected an ordinary late parameter to stay unmarked")
    }
}

func newLateRegistrationConfiguration(t *testing.T) *Configuration {
    t.Helper()

    configuration, newConfigurationErr := NewConfiguration(
        &Environment{values: map[string]string{"DB_PASSWORD": "s3cr3t"}},
        "/srv/app",
        ConfigurationConfig{EnvironmentKeys: []configcontract.EnvironmentKey{applicationKey("DB_PASSWORD", "database.password", "")}},
    )
    if nil != newConfigurationErr {
        t.Fatalf("could not build the configuration: %v", newConfigurationErr)
    }

    if false == configuration.MarkSecret("database.password") {
        t.Fatalf("expected the key's parameter to be registered")
    }

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("could not resolve: %v", resolveErr)
    }

    return configuration
}

func TestMarkSecret_PropagatesThroughAParameterReference(t *testing.T) {
    configuration, err := NewConfiguration(&Environment{values: map[string]string{}}, "/tmp/melody", ConfigurationConfig{SecretNamePatterns: []string{}})
    if nil != err {
        t.Fatalf("configuration error: %v", err)
    }

    configuration.RegisterRuntime("db.password", "hunter2")
    configuration.RegisterRuntime("app.host", "api.internal")
    configuration.RegisterRuntime("app.endpoint", "https://%app.host%/v1")
    configuration.RegisterRuntime("database.dsn", "postgres://app:%db.password%@db/app")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    if true == configuration.MustGet("database.dsn").IsSecret() {
        t.Fatalf("expected the dsn to start unmarked")
    }

    if false == configuration.MarkSecret("db.password") {
        t.Fatalf("expected the marking to land")
    }

    if false == configuration.MustGet("database.dsn").IsSecret() {
        t.Fatalf("expected the late marking to travel through the parameter reference")
    }

    if true == configuration.MustGet("app.endpoint").IsSecret() {
        t.Fatalf("expected the reader of an unrelated parameter to stay unmarked")
    }
}

func TestConfigurationTeardownTimeoutIsAbsentWhenLeftOut(t *testing.T) {
    configuration := newTeardownTimeoutConfiguration(t, map[string]string{})

    if false == configuration.Kernel().TeardownTimeout().IsAbsent() {
        t.Fatalf("expected the teardown timeout absent, got %v", configuration.Kernel().TeardownTimeout())
    }

    resolved, resolveErr := bound.Resolve(configuration.Kernel().TeardownTimeout(), TeardownTimeoutRule())
    if nil != resolveErr || DefaultTeardownTimeout != resolved.Value {
        t.Fatalf("expected the rule to default it to %v, got %+v (%v)", DefaultTeardownTimeout, resolved, resolveErr)
    }
}

func TestConfigurationTeardownTimeoutIsReadFromTheEnvironment(t *testing.T) {
    configuration := newTeardownTimeoutConfiguration(t, map[string]string{TeardownTimeoutKey: "45s"})

    if bound.Of(45*time.Second) != configuration.Kernel().TeardownTimeout() {
        t.Fatalf("expected the configured teardown timeout, got %v", configuration.Kernel().TeardownTimeout())
    }

    if "45s" != configuration.MustGet(KernelTeardownTimeout).MustString() {
        t.Fatalf("expected the kernel alias to carry the value")
    }
}

func TestConfigurationTeardownTimeoutRejectsAValueBelowTheMinimum(t *testing.T) {
    for _, value := range []string{"-1s", "0", "999us"} {
        source := &testEnvironmentSource{values: map[string]string{TeardownTimeoutKey: value}}

        environment, environmentErr := NewEnvironment(context.Background(), source)
        if nil != environmentErr {
            t.Fatalf("new environment error: %v", environmentErr)
        }

        _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
        if nil == configurationErr {
            t.Fatalf("expected the teardown timeout %q to fail the boot", value)
        }
    }
}

func TestConfigurationTeardownTimeoutReadsUnlimitedAsNoDeadline(t *testing.T) {
    configuration := newTeardownTimeoutConfiguration(t, map[string]string{TeardownTimeoutKey: "unlimited"})

    if false == configuration.Kernel().TeardownTimeout().IsUnlimited() {
        t.Fatalf("expected unlimited, got %v", configuration.Kernel().TeardownTimeout())
    }
}

func TestConfigurationTeardownTimeoutRejectsAnUnparsableValue(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{TeardownTimeoutKey: "soon"}}

    environment, environmentErr := NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil == configurationErr {
        t.Fatalf("expected an unparsable teardown timeout to fail the boot")
    }
}

func newTeardownTimeoutConfiguration(t *testing.T, values map[string]string) *Configuration {
    t.Helper()

    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: values})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    configuration, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("new configuration error: %v", configurationErr)
    }

    return configuration
}

func TestConfigurationContainerCreationWaitersIsAbsentWhenLeftOut(t *testing.T) {
    configuration := newTeardownTimeoutConfiguration(t, map[string]string{})

    if false == configuration.Kernel().ContainerCreationWaiters().IsAbsent() {
        t.Fatalf("expected the creation waiters absent, got %v", configuration.Kernel().ContainerCreationWaiters())
    }
}

func TestConfigurationContainerCreationWaitersIsReadFromTheEnvironment(t *testing.T) {
    configuration := newTeardownTimeoutConfiguration(t, map[string]string{ContainerCreationWaitersKey: "64"})

    if bound.Of(64) != configuration.Kernel().ContainerCreationWaiters() {
        t.Fatalf("expected the configured creation waiters, got %v", configuration.Kernel().ContainerCreationWaiters())
    }

    if "64" != configuration.MustGet(KernelContainerCreationWaiters).MustString() {
        t.Fatalf("expected the kernel alias to carry the value")
    }

    unlimited := newTeardownTimeoutConfiguration(t, map[string]string{ContainerCreationWaitersKey: "unlimited"})
    if false == unlimited.Kernel().ContainerCreationWaiters().IsUnlimited() {
        t.Fatalf("expected unlimited, got %v", unlimited.Kernel().ContainerCreationWaiters())
    }
}

func TestConfigurationContainerCreationWaitersRejectsAValueBelowTheMinimumNamingTheKey(t *testing.T) {
    for _, value := range []string{"-1", "0", "soon"} {
        environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{ContainerCreationWaitersKey: value}})
        if nil != environmentErr {
            t.Fatalf("new environment error: %v", environmentErr)
        }

        _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
        if nil == configurationErr {
            t.Fatalf("expected the creation waiters %q to fail the boot", value)
        }

        if ContainerCreationWaitersKey != exception.LogContext(configurationErr, exception.LogContextOptions{})["environmentKey"] {
            t.Fatalf("expected the refusal of %q to name the key, got %v", value, exception.LogContext(configurationErr, exception.LogContextOptions{}))
        }
    }
}

func TestConfigurationContainerTeardownSequentialIsUnsetWhenLeftOutAndReadFromTheEnvironment(t *testing.T) {
    if (configcontract.Switch{}) != newTeardownTimeoutConfiguration(t, map[string]string{}).Kernel().ContainerTeardownSequential() {
        t.Fatalf("expected the key unset when left out")
    }

    for value, expected := range map[string]configcontract.Switch{
        "true":  {Value: true, IsSet: true},
        "false": {Value: false, IsSet: true},
        "1":     {Value: true, IsSet: true},
    } {
        configuration := newTeardownTimeoutConfiguration(t, map[string]string{ContainerTeardownSequentialKey: value})
        if expected != configuration.Kernel().ContainerTeardownSequential() {
            t.Fatalf("expected %q read as %v, got %v", value, expected, configuration.Kernel().ContainerTeardownSequential())
        }
    }

    if "true" != newTeardownTimeoutConfiguration(t, map[string]string{ContainerTeardownSequentialKey: "true"}).MustGet(KernelContainerTeardownSequential).MustString() {
        t.Fatalf("expected the kernel alias to carry the value")
    }
}

func TestConfigurationContainerTeardownSequentialRejectsAValueThatIsNoBooleanNamingTheKey(t *testing.T) {
    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{ContainerTeardownSequentialKey: "sometimes"}})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil == configurationErr {
        t.Fatalf("expected the value to fail the configuration")
    }

    if ContainerTeardownSequentialKey != exception.LogContext(configurationErr, exception.LogContextOptions{})["environmentKey"] {
        t.Fatalf("expected the refusal to name the key, got %v", exception.LogContext(configurationErr, exception.LogContextOptions{}))
    }
}

func TestConfigurationScopeTeardownTimeoutIsAbsentWhenLeftOutAndReadFromTheEnvironment(t *testing.T) {
    if false == newTeardownTimeoutConfiguration(t, map[string]string{}).Kernel().ScopeTeardownTimeout().IsAbsent() {
        t.Fatalf("expected the scope teardown timeout absent when left out")
    }

    configuration := newTeardownTimeoutConfiguration(t, map[string]string{ScopeTeardownTimeoutKey: "7s"})
    if bound.Of(7*time.Second) != configuration.Kernel().ScopeTeardownTimeout() {
        t.Fatalf("expected the configured timeout, got %v", configuration.Kernel().ScopeTeardownTimeout())
    }

    if "7s" != configuration.MustGet(KernelScopeTeardownTimeout).MustString() {
        t.Fatalf("expected the parameter to carry the key's value")
    }

    if false == newTeardownTimeoutConfiguration(t, map[string]string{ScopeTeardownTimeoutKey: "unlimited"}).Kernel().ScopeTeardownTimeout().IsUnlimited() {
        t.Fatalf("expected unlimited")
    }
}

func TestConfigurationScopeTeardownTimeoutRejectsAValueOutsideItsRuleNamingTheKey(t *testing.T) {
    for _, value := range []string{"-1s", "0s", "soon"} {
        environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{ScopeTeardownTimeoutKey: value}})
        if nil != environmentErr {
            t.Fatalf("new environment error: %v", environmentErr)
        }

        _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
        if nil == configurationErr {
            t.Fatalf("expected the scope teardown timeout %q to fail the boot", value)
        }

        if "soon" != value && false == strings.Contains(fmt.Sprint(exception.LogContext(configurationErr, exception.LogContextOptions{})), "ContainerConfig.ScopeTeardownTimeout") {
            t.Fatalf("expected the refusal of %q to name its rule, got %v", value, exception.LogContext(configurationErr, exception.LogContextOptions{}))
        }

        if ScopeTeardownTimeoutKey != exception.LogContext(configurationErr, exception.LogContextOptions{})["environmentKey"] {
            t.Fatalf("expected the refusal of %q to name the key, got %v", value, exception.LogContext(configurationErr, exception.LogContextOptions{}))
        }
    }
}

func TestConfigurationSessionEmptyOnOutageIsASwitch(t *testing.T) {
    if (configcontract.Switch{}) != newTeardownTimeoutConfiguration(t, map[string]string{}).Http().SessionEmptyOnOutage() {
        t.Fatalf("expected the key unset when left out")
    }

    for value, expected := range map[string]configcontract.Switch{
        "false": {Value: false, IsSet: true},
        "0":     {Value: false, IsSet: true},
    } {
        configuration := newTeardownTimeoutConfiguration(t, map[string]string{HttpSessionEmptyOnOutageKey: value})
        if expected != configuration.Http().SessionEmptyOnOutage() {
            t.Fatalf("expected %q read as %v, got %v", value, expected, configuration.Http().SessionEmptyOnOutage())
        }
    }

    if "false" != newTeardownTimeoutConfiguration(t, map[string]string{HttpSessionEmptyOnOutageKey: "false"}).MustGet(KernelHttpSessionEmptyOnOutage).MustString() {
        t.Fatalf("expected the kernel alias to carry the value")
    }

    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{HttpSessionEmptyOnOutageKey: "maybe"}})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil == configurationErr || HttpSessionEmptyOnOutageKey != exception.LogContext(configurationErr, exception.LogContextOptions{})["environmentKey"] {
        t.Fatalf("expected the value refused naming the key, got %v", configurationErr)
    }
}

func TestConfigurationSessionEmptyOnOutage_RefusesTrueNamingTheKey(t *testing.T) {
    for _, value := range []string{"true", "1", "yes", "on"} {
        environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{HttpSessionEmptyOnOutageKey: value}})
        if nil != environmentErr {
            t.Fatalf("new environment error: %v", environmentErr)
        }

        _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
        if nil == configurationErr || HttpSessionEmptyOnOutageKey != exception.LogContext(configurationErr, exception.LogContextOptions{})["environmentKey"] {
            t.Fatalf("%s: expected the value refused naming the key, got %v", value, configurationErr)
        }
    }
}

func TestConfigurationStaticCacheDisabledReadsAnEmptyLineAsUnset(t *testing.T) {
    for value, expected := range map[string]bool{
        "":      false,
        "  ":    false,
        "true":  true,
        "false": false,
    } {
        configuration := newTeardownTimeoutConfiguration(t, map[string]string{StaticCacheDisabledKey: value})
        if expected != configuration.Http().StaticCacheDisabled() {
            t.Fatalf("expected %q read as %v, got %v", value, expected, configuration.Http().StaticCacheDisabled())
        }
    }

    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{StaticCacheDisabledKey: "maybe"}})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil == configurationErr || StaticCacheDisabledKey != exception.LogContext(configurationErr, exception.LogContextOptions{})["environmentKey"] {
        t.Fatalf("expected the value refused naming the key, got %v", configurationErr)
    }
}

func TestSecretKey_MarksReaderOfEnvPlaceholder(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{"MELODY_X_PASSWORD": "hunter2"})
    configuration.RegisterRuntime("app.dsn", "amqp://user:%env(MELODY_X_PASSWORD)%@host")
    mustDeclare(t, configuration, "x", secretKey())
    mustResolve(t, configuration)

    if false == configuration.Get("app.dsn").IsSecret() {
        t.Fatalf("expected the reader of the secret key marked")
    }
}

func TestSecretKey_MarksAReaderRegisteredAfterTheResolve(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{"MELODY_X_PASSWORD": "hunter2"})
    mustDeclare(t, configuration, "x", secretKey())
    mustResolve(t, configuration)

    configuration.RegisterRuntime("app.late_dsn", "amqp://user:%env(MELODY_X_PASSWORD)%@host")

    if false == configuration.Get("app.late_dsn").IsSecret() {
        t.Fatalf("expected a reader registered after the resolve marked by the key it reads")
    }
}

func TestConfiguration_GetByKeyNameAnswersNil(t *testing.T) {
    configuration, configurationErr := newConfigurationWithApplicationKeys(
        map[string]string{HttpAddressKey: ":9090", "MELODY_X_TEXT": "m", "APP_X": "a", "APP_LOOSE": "l"},
        []configcontract.EnvironmentKey{applicationKey("APP_X", "app.x", "")},
    )
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    mustDeclare(t, configuration, "x", textKey(""))
    mustResolve(t, configuration)

    for _, key := range []string{HttpAddressKey, "MELODY_X_TEXT", "APP_X", "APP_LOOSE"} {
        if nil != configuration.Get(key) {
            t.Fatalf("expected no parameter named %s", key)
        }
    }

    if ":9090" != configuration.Get(KernelHttpAddress).MustString() || "m" != configuration.Get("melody.x.text").MustString() || "a" != configuration.Get("app.x").MustString() {
        t.Fatalf("expected each key read through its parameter")
    }
}

func TestMarkSecret_AKeyNameMatchesNothing(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{"MELODY_X": "x"})
    configuration.RegisterRuntime("app.reader", "%env(MELODY_X)%")

    if true == configuration.MarkSecret("MELODY_X") {
        t.Fatalf("expected a key name to match no parameter")
    }

    if true == configuration.Get("app.reader").IsSecret() {
        t.Fatalf("expected nothing marked")
    }
}

func TestResolve_UndeclaredMelodyKeyIsSecretToItsReaders(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{"MELODY_UNKNOWN": "credential", "APP_LOOSE": "plain"})
    configuration.RegisterRuntime("app.reader", "%env(MELODY_UNKNOWN)%")
    configuration.RegisterRuntime("app.loose", "%env(APP_LOOSE)%")
    mustResolve(t, configuration)

    if false == configuration.Get("app.reader").IsSecret() {
        t.Fatalf("expected the reader of an undeclared MELODY_ key secret")
    }

    if true == configuration.Get("app.loose").IsSecret() {
        t.Fatalf("expected a reader of a key outside the namespace left alone")
    }
}

func TestMarkSecret_AKeysParameterMarksTheOtherReadersOfTheKey(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{"MELODY_X_TEXT": "x"})
    mustDeclare(t, configuration, "x", textKey(""))
    configuration.RegisterRuntime("app.reader", "%env(MELODY_X_TEXT)%")

    if false == configuration.MarkSecret("melody.x.text") {
        t.Fatalf("expected the parameter marked")
    }

    if false == configuration.Get("app.reader").IsSecret() {
        t.Fatalf("expected a reader of the key the marked parameter reads secret")
    }
}

func TestMarkSecret_ReachesAKeyWhoseLineReadsTheMarkedParameter(t *testing.T) {
    configuration, configurationErr := newConfigurationWithApplicationKeys(
        map[string]string{"APP_URL": "https://%app.token%@h"},
        []configcontract.EnvironmentKey{applicationKey("APP_URL", "app.url", "")},
    )
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    configuration.RegisterRuntime("app.token", "t0k3n")
    configuration.RegisterRuntime("app.copy", "%env(APP_URL)%")
    mustResolve(t, configuration)

    if false == configuration.MarkSecret("app.token") {
        t.Fatalf("expected the marking to land")
    }

    if false == configuration.MustGet("app.url").IsSecret() || false == configuration.MustGet("app.copy").IsSecret() {
        t.Fatalf("expected the parameters reading the line that reads the marked parameter marked")
    }
}

func TestConfiguration_StaticCacheDisabledBesideAMaxAgeIsAdmitted(t *testing.T) {
    for _, maxAge := range []string{"60", "3600", ""} {
        configuration := mustConfigurationFromValues(t, map[string]string{StaticCacheDisabledKey: "true", StaticCacheMaxAgeKey: maxAge})
        if false == configuration.Http().StaticCacheDisabled() {
            t.Fatalf("max age %q: expected the cache disabled", maxAge)
        }
    }

    configuration := mustConfigurationFromValues(t, map[string]string{StaticCacheDisabledKey: "false", StaticCacheMaxAgeKey: "60"})
    if true == configuration.Http().StaticCacheDisabled() || 60 != configuration.Http().StaticCacheMaxAge().Value {
        t.Fatalf("expected the max age beside the enabled cache read, got %v", configuration.Http().StaticCacheMaxAge())
    }
}

func TestConfiguration_StaticCacheDisabledBesideAnOverriddenMaxAgeIsAdmitted(t *testing.T) {
    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{StaticCacheDisabledKey: "true"}})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    if _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{ParameterOverrides: map[string]string{KernelStaticCacheMaxAge: "120"}}); nil != configurationErr {
        t.Fatalf("expected the overridden max age beside the disabled cache admitted, got %v", configurationErr)
    }
}

func TestConfiguration_TheRetiredStaticCacheKeyNamesItsSuccessorAndTheInversion(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{"MELODY_STATIC_ENABLE_CACHE": "false"})

    retiredKeys := configuration.RetiredEnvironmentKeys()
    if 1 != len(retiredKeys) || "MELODY_STATIC_ENABLE_CACHE" != retiredKeys[0].Key || StaticCacheDisabledKey != retiredKeys[0].Successor {
        t.Fatalf("expected the retired key with its successor, got %+v", retiredKeys)
    }

    if "the value inverts: MELODY_STATIC_ENABLE_CACHE=false is MELODY_STATIC_CACHE_DISABLED=true" != retiredKeys[0].Note {
        t.Fatalf("expected the inversion noted, got %q", retiredKeys[0].Note)
    }

    if successor, isRetired := configuration.RetiredEnvironmentKeySuccessor("MELODY_STATIC_ENABLE_CACHE"); false == isRetired || StaticCacheDisabledKey != successor {
        t.Fatalf("expected the successor answered, got %q %v", successor, isRetired)
    }
}

func TestNewConfiguration_ThePublicUrlKeyWinsOverTheFieldAndTheFieldIsJudged(t *testing.T) {
    newConfiguration := func(values map[string]string, httpPublicUrl string) (*Configuration, error) {
        environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: values})
        if nil != environmentErr {
            t.Fatalf("new environment error: %v", environmentErr)
        }

        return NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{HttpPublicUrl: httpPublicUrl})
    }

    configuration, configurationErr := newConfiguration(map[string]string{}, "https://field.example.com/app/")
    if nil != configurationErr || "https://field.example.com/app" != configuration.Http().PublicUrl() {
        t.Fatalf("expected the field normalised, got %v", configurationErr)
    }

    configuration, configurationErr = newConfiguration(map[string]string{HttpPublicUrlKey: "https://key.example.com"}, "https://field.example.com")
    if nil != configurationErr || "https://key.example.com" != configuration.Http().PublicUrl() {
        t.Fatalf("expected the key to win, got %v", configurationErr)
    }

    configuration, configurationErr = newConfiguration(map[string]string{}, "")
    if nil != configurationErr || "" != configuration.Http().PublicUrl() {
        t.Fatalf("expected no base, got %v", configurationErr)
    }

    _, configurationErr = newConfiguration(map[string]string{}, "https://x?a=1")
    if nil == configurationErr || "ApplicationConfig.HttpPublicUrl" != exception.FromError(configurationErr).Context()["field"] {
        t.Fatalf("expected the field refused naming it, got %v", configurationErr)
    }
}

func TestMarkServing_IsNotCallableWithoutTheSeamToken(t *testing.T) {
    ownerType := reflect.TypeOf(&Configuration{})

    method, hasMethod := ownerType.MethodByName("MarkServing")
    if false == hasMethod {
        t.Fatal("expected Configuration.MarkServing")
    }

    if 2 != method.Type.NumIn() || reflect.TypeOf(configseam.Token{}) != method.Type.In(1) {
        t.Fatalf("expected MarkServing to take the seam token and nothing else, got %s", method.Type)
    }

    for index := 0; index < ownerType.NumMethod(); index++ {
        candidate := ownerType.Method(index)
        if false == strings.Contains(candidate.Name, "Serving") || 0 != candidate.Type.NumOut() {
            continue
        }

        if 2 > candidate.Type.NumIn() || reflect.TypeOf(configseam.Token{}) != candidate.Type.In(1) {
            t.Errorf("Configuration.%s reaches the serving state without the seam token", candidate.Name)
        }
    }
}

func TestNewConfiguration_CleanStartWritesNothingToTheEmergencyLogger(t *testing.T) {
    reader, writer, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = writer
    defer func() {
        os.Stderr = originalStderr
        logging.CloseEmergencyLogger(context.Background())
    }()

    captured := make(chan string, 1)
    go func() {
        content, _ := io.ReadAll(reader)
        captured <- string(content)
    }()

    source := &testEnvironmentSource{values: map[string]string{EnvironmentNameKey: EnvironmentDevelopment}}
    environment, environmentErr := NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    _, configurationErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})

    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = originalStderr
    _ = writer.Close()
    output := <-captured

    if nil != configurationErr {
        t.Fatalf("new configuration error: %v", configurationErr)
    }

    if "" != output {
        t.Fatalf("expected no emergency logger record on a clean start, got %q", output)
    }
}

func newWarningRecordedConfiguration(t *testing.T, values map[string]string, keys []configcontract.EnvironmentKey) (*Configuration, *bytes.Buffer) {
    t.Helper()

    configuration, configurationErr := newOverriddenConfiguration(values, keys, nil)
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    journal := &bytes.Buffer{}
    configuration.logger = logging.NewJsonLogger(journal, logging.JsonLoggerConfig{})

    return configuration, journal
}

func TestConfiguration_Get_WarnsOnceForALoadedKeyNobodyDeclared(t *testing.T) {
    configuration, journal := newWarningRecordedConfiguration(t, map[string]string{"APP_BROKER_DSN": "amqp://user:s3cr3t@broker"}, nil)

    for range 3 {
        if nil != configuration.Get("APP_BROKER_DSN") {
            t.Fatalf("expected the name of a key to answer nil")
        }
    }

    recorded := journal.String()
    if 1 != strings.Count(recorded, "was asked for by the name of an environment key") {
        t.Fatalf("expected exactly one warning, got: %s", recorded)
    }

    if false == strings.Contains(recorded, "APP_BROKER_DSN") || false == strings.Contains(recorded, "ApplicationConfig.EnvironmentKeys") {
        t.Fatalf("expected the warning to name the key and the remedy, got: %s", recorded)
    }

    if true == strings.Contains(recorded, "s3cr3t") {
        t.Fatalf("expected the warning to leave the value out, got: %s", recorded)
    }
}

func TestConfiguration_Get_WarnsWithTheParameterADeclaredKeyFeeds(t *testing.T) {
    configuration, journal := newWarningRecordedConfiguration(
        t,
        map[string]string{"APP_X": "one", HttpAddressKey: ":8080"},
        []configcontract.EnvironmentKey{{Key: "APP_X", Parameter: "app.x", Field: "config.EnvironmentKeys APP_X"}},
    )

    for key, parameterName := range map[string]string{"APP_X": "app.x", HttpAddressKey: KernelHttpAddress} {
        journal.Reset()

        if nil != configuration.Get(key) {
            t.Fatalf("expected the name of the key %s to answer nil", key)
        }

        recorded := journal.String()
        if false == strings.Contains(recorded, "read the parameter the key feeds") || false == strings.Contains(recorded, `"`+parameterName+`"`) {
            t.Fatalf("expected the warning to name the parameter %s, got: %s", parameterName, recorded)
        }
    }
}

func TestConfiguration_Get_StaysSilentForANameThatIsNoLoadedKeyOrIsAParameter(t *testing.T) {
    configuration, journal := newWarningRecordedConfiguration(t, map[string]string{"APP_X": "one"}, nil)

    configuration.RegisterRuntime("APP_X", "%env(APP_X)%")

    if nil == configuration.Get("APP_X") {
        t.Fatalf("expected the parameter named as its key to be answered")
    }

    if nil != configuration.Get("app.absent") || nil != configuration.Get("APP_ABSENT") {
        t.Fatalf("expected an absent name to answer nil")
    }

    if true == strings.Contains(journal.String(), "environment key") {
        t.Fatalf("expected no warning, got: %s", journal.String())
    }
}
