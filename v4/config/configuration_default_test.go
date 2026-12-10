package config

import (
    "path/filepath"
    "testing"

    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestRegisterDefaultParameters_DeclaresTheDefaultsAnApplicationInheritsByDeclaringNothing(t *testing.T) {
    configuration := newResolvedConfiguration(t, map[string]string{}, func(configuration *Configuration) {})

    for key, expected := range map[string]any{
        KernelProjectDirectory:       "/srv/app",
        DefaultModeKey:               ModeHttp,
        ProcessRoleKey:               RoleAll,
        EnvironmentNameKey:           EnvironmentDevelopment,
        HttpAddressKey:               ":8080",
        HttpMaxRequestBodyBytesKey:   "1048576",
        HttpSessionTtlKey:            DefaultSessionTtl.String(),
        HttpShutdownTimeoutKey:       "",
        TeardownTimeoutKey:           "",
        HttpReadTimeoutKey:           "",
        HttpReadHeaderTimeoutKey:     "",
        HttpWriteTimeoutKey:          "",
        HttpIdleTimeoutKey:           "",
        HttpMaxHeaderBytesKey:        "",
        HttpUnavailableRetryAfterKey: "",
        CliNameKey:                   "melody",
        CliDescriptionKey:            "",
        LogLevelKey:                  string(loggingcontract.LevelDebug),
        LogFileModeKey:               "0640",
        LogDirectoryModeKey:          "0750",
        CacheDirectoryModeKey:        "0750",
        LogRotateMaxBytesKey:         "104857600",
        LogRotateMaxAgeKey:           "unlimited",
        LogRotateMaxGenerationsKey:   "5",
        LogRotateCompressKey:         "false",
        DefaultLocaleKey:             "en",
        PublicDirectoryKey:           "public",
        StaticIndexFileKey:           "index.html",
        StaticCacheDisabledKey:       "false",
        StaticCacheMaxAgeKey:         "3600",
    } {
        parameter := configuration.Get(frameworkParameter(key))
        if nil == parameter {
            t.Fatalf("expected the default %q to be declared", key)
        }

        if expected != parameter.Value() {
            t.Fatalf("expected %q to default to %#v, got %#v", key, expected, parameter.Value())
        }

        if false == parameter.IsDefault() {
            t.Fatalf("expected %q to report itself as a default", key)
        }
    }
}

func TestRegisterDefaultParameters_TheDirectoryDefaultsHangUnderTheProjectDirectory(t *testing.T) {
    configuration := newResolvedConfiguration(t, map[string]string{}, func(configuration *Configuration) {})

    logsDirectory := configuration.Get(KernelLogsDirectory)
    if nil == logsDirectory {
        t.Fatalf("expected the logs directory to be declared")
    }

    if filepath.Join("/srv/app", "var", "log") != logsDirectory.MustString() {
        t.Fatalf("expected the logs directory to hang under the project directory, got %q", logsDirectory.MustString())
    }

    cacheDirectory := configuration.Get(KernelCacheDirectory)
    if nil == cacheDirectory {
        t.Fatalf("expected the cache directory to be declared")
    }

    if filepath.Join("/srv/app", "var", "cache") != cacheDirectory.MustString() {
        t.Fatalf("expected the cache directory to hang under the project directory, got %q", cacheDirectory.MustString())
    }
}

func TestRegisterDefaultParameters_AnEnvironmentValueWinsOverTheDefault(t *testing.T) {
    configuration := newResolvedConfiguration(
        t,
        map[string]string{
            LogLevelKey:    string(loggingcontract.LevelError),
            HttpAddressKey: ":9090",
        },
        func(configuration *Configuration) {},
    )

    logLevel := configuration.Get(frameworkParameter(LogLevelKey))
    if string(loggingcontract.LevelError) != logLevel.MustString() {
        t.Fatalf("expected the declared log level to win, got %q", logLevel.MustString())
    }

    if true == logLevel.IsDefault() {
        t.Fatalf("expected a parameter the environment declared to stop reporting itself as a default")
    }

    httpAddress := configuration.Get(frameworkParameter(HttpAddressKey))
    if ":9090" != httpAddress.MustString() {
        t.Fatalf("expected the declared address to win, got %q", httpAddress.MustString())
    }

    if "melody" != configuration.Get(frameworkParameter(CliNameKey)).MustString() {
        t.Fatalf("expected the untouched default to survive, got %q", configuration.Get(frameworkParameter(CliNameKey)).MustString())
    }
}

func TestFrameworkDefault_IsTextAndReadsLikeASetKey(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{})

    for name, expected := range map[string]int{
        KernelHttpMaxRequestBodyBytes: 1048576,
        KernelHttpSessionMaxSessions:  100000,
        KernelStaticCacheMaxAge:       3600,
    } {
        parameter := configuration.Get(name)
        if _, isText := parameter.Value().(string); false == isText {
            t.Fatalf("%s: expected the default as text, got %T", name, parameter.Value())
        }

        intValue, intErr := parameter.Int()
        if nil != intErr || expected != intValue {
            t.Fatalf("%s: expected %d, got %d (%v)", name, expected, intValue, intErr)
        }
    }

    cacheDisabled := configuration.Get(KernelStaticCacheDisabled)
    if _, isText := cacheDisabled.Value().(string); false == isText {
        t.Fatalf("expected the static cache switch default as text, got %T", cacheDisabled.Value())
    }

    if boolValue, boolErr := cacheDisabled.Bool(); nil != boolErr || false != boolValue {
        t.Fatalf("expected false, got %v (%v)", boolValue, boolErr)
    }
}

func TestRegisterDefaultParameters_AKeylessKernelParameterNamesNoEnvironmentKey(t *testing.T) {
    configuration, configurationErr := newOverriddenConfiguration(map[string]string{}, nil, map[string]string{})
    if nil != configurationErr {
        t.Fatalf("unexpected error: %v", configurationErr)
    }

    for _, name := range []string{KernelProjectDirectory, KernelLogsDirectory, KernelCacheDirectory} {
        parameter := configuration.getInternalParameter(name)
        if "" != parameter.EnvironmentKey() || "" != parameter.diagnosticContext()["environmentKey"] || name != parameter.diagnosticContext()["parameterName"] || name != parameter.conversionName() {
            t.Fatalf("expected %s named by its name and no key, got %q %v", name, parameter.EnvironmentKey(), parameter.diagnosticContext())
        }
    }
}
