package config

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/session"
)

func TestConfigurationHttpLimitsTakeTheirDefaultsWhenLeftOut(t *testing.T) {
    httpConfiguration := mustConfigurationFromValues(t, map[string]string{}).Http()

    if (bound.Resolved[int]{Value: 1 << 20}) != httpConfiguration.MaxRequestBodyBytes() {
        t.Fatalf("expected a 1 MiB body cap, got %+v", httpConfiguration.MaxRequestBodyBytes())
    }
    if (bound.Resolved[int]{Value: 3600}) != httpConfiguration.StaticCacheMaxAge() {
        t.Fatalf("expected a 3600s cache max age, got %+v", httpConfiguration.StaticCacheMaxAge())
    }
    if (bound.Resolved[time.Duration]{Value: 24 * time.Hour}) != httpConfiguration.SessionTtl() {
        t.Fatalf("expected a 24h session ttl, got %+v", httpConfiguration.SessionTtl())
    }
    if (bound.Resolved[time.Duration]{Value: 5 * time.Minute}) != httpConfiguration.SessionTombstoneRetention() {
        t.Fatalf("expected a 5m tombstone retention, got %+v", httpConfiguration.SessionTombstoneRetention())
    }
    if (bound.Resolved[time.Duration]{Value: 5 * time.Second}) != httpConfiguration.SessionStorageTimeout() {
        t.Fatalf("expected a 5s session storage timeout, got %+v", httpConfiguration.SessionStorageTimeout())
    }
    if (bound.Resolved[int]{Value: 100_000}) != httpConfiguration.SessionMaxSessions() {
        t.Fatalf("expected 100,000 sessions, got %+v", httpConfiguration.SessionMaxSessions())
    }
    if false == httpConfiguration.ShutdownTimeout().IsAbsent() {
        t.Fatalf("expected the shutdown timeout absent when no key sets it, got %v", httpConfiguration.ShutdownTimeout())
    }
}

func TestConfigurationHttpLimitsAreReadFromTheEnvironment(t *testing.T) {
    httpConfiguration := mustConfigurationFromValues(t, map[string]string{
        HttpMaxRequestBodyBytesKey:       "2048",
        StaticCacheMaxAgeKey:             "0",
        HttpSessionTtlKey:                "30m",
        HttpSessionTombstoneRetentionKey: "1s",
        HttpSessionStorageTimeoutKey:     "2s",
        HttpSessionMaxSessionsKey:        "1",
        HttpShutdownTimeoutKey:           "45s",
    }).Http()

    if (bound.Resolved[int]{Value: 1}) != httpConfiguration.SessionMaxSessions() {
        t.Fatalf("unexpected max sessions %+v", httpConfiguration.SessionMaxSessions())
    }

    if (bound.Resolved[int]{Value: 2048}) != httpConfiguration.MaxRequestBodyBytes() {
        t.Fatalf("unexpected body cap %+v", httpConfiguration.MaxRequestBodyBytes())
    }
    if (bound.Resolved[int]{Value: 0}) != httpConfiguration.StaticCacheMaxAge() {
        t.Fatalf("expected a zero cache max age kept as a value, got %+v", httpConfiguration.StaticCacheMaxAge())
    }
    if (bound.Resolved[time.Duration]{Value: 30 * time.Minute}) != httpConfiguration.SessionTtl() {
        t.Fatalf("unexpected session ttl %+v", httpConfiguration.SessionTtl())
    }
    if (bound.Resolved[time.Duration]{Value: time.Second}) != httpConfiguration.SessionTombstoneRetention() {
        t.Fatalf("unexpected tombstone retention %+v", httpConfiguration.SessionTombstoneRetention())
    }
    if (bound.Resolved[time.Duration]{Value: 2 * time.Second}) != httpConfiguration.SessionStorageTimeout() {
        t.Fatalf("unexpected session storage timeout %+v", httpConfiguration.SessionStorageTimeout())
    }
    if bound.Of(45*time.Second) != httpConfiguration.ShutdownTimeout() {
        t.Fatalf("unexpected shutdown timeout %v", httpConfiguration.ShutdownTimeout())
    }
}

func TestConfigurationHttpSessionMaxSessionsAdmitsUnlimitedAndRefusesZero(t *testing.T) {
    if maxSessions := mustConfigurationFromValues(t, map[string]string{HttpSessionMaxSessionsKey: "unlimited"}).Http().SessionMaxSessions(); false == maxSessions.Unlimited {
        t.Fatalf("expected unlimited sessions, got %+v", maxSessions)
    }

    _, err := newConfigurationFromValues(map[string]string{HttpSessionMaxSessionsKey: "0"})
    if refusal, isRefusal := err.(*exception.Error); false == isRefusal || HttpSessionMaxSessionsKey != refusal.Context()["environmentKey"] {
        t.Fatalf("expected zero sessions refused naming %s, got %v", HttpSessionMaxSessionsKey, err)
    }
}

func TestConfigurationHttpSessionStorageTimeoutLeftEmptyIsTheDefault(t *testing.T) {
    storageTimeout := mustConfigurationFromValues(t, map[string]string{HttpSessionStorageTimeoutKey: ""}).Http().SessionStorageTimeout()
    if (bound.Resolved[time.Duration]{Value: session.DefaultStorageTimeout}) != storageTimeout {
        t.Fatalf("expected an empty value to take the 5s default, got %+v", storageTimeout)
    }
}

func TestConfigurationHttpSessionStorageTimeoutAdmitsUnlimited(t *testing.T) {
    storageTimeout := mustConfigurationFromValues(t, map[string]string{HttpSessionStorageTimeoutKey: "unlimited"}).Http().SessionStorageTimeout()
    if false == storageTimeout.Unlimited {
        t.Fatalf("expected unlimited, got %+v", storageTimeout)
    }
}

func TestConfigurationHttpSessionTtlReadsUnlimitedAsNoExpiry(t *testing.T) {
    sessionTtl := mustConfigurationFromValues(t, map[string]string{HttpSessionTtlKey: "unlimited"}).Http().SessionTtl()
    if false == sessionTtl.Unlimited {
        t.Fatalf("expected unlimited, got %+v", sessionTtl)
    }
}

func TestConfigurationHttpLimitsRefuseWhatTheirRuleDoesNotAdmit(t *testing.T) {
    cases := []struct {
        key   string
        value string
        field string
    }{
        {HttpMaxRequestBodyBytesKey, "0", "HttpConfiguration.MaxRequestBodyBytes"},
        {HttpMaxRequestBodyBytesKey, "unlimited", "HttpConfiguration.MaxRequestBodyBytes"},
        {StaticCacheMaxAgeKey, "-1", "HttpConfiguration.StaticCacheMaxAge"},
        {StaticCacheMaxAgeKey, "unlimited", "HttpConfiguration.StaticCacheMaxAge"},
        {HttpSessionTtlKey, "0", "HttpConfiguration.SessionTtl"},
        {HttpSessionTtlKey, "-1m", "HttpConfiguration.SessionTtl"},
        {HttpSessionTtlKey, "999ms", "HttpConfiguration.SessionTtl"},
        {HttpSessionTombstoneRetentionKey, "999ms", "HttpConfiguration.SessionTombstoneRetention"},
        {HttpSessionTombstoneRetentionKey, "unlimited", "HttpConfiguration.SessionTombstoneRetention"},
        {HttpSessionStorageTimeoutKey, "0", "HttpConfiguration.SessionStorageTimeout"},
        {HttpSessionStorageTimeoutKey, "-1s", "HttpConfiguration.SessionStorageTimeout"},
        {HttpSessionStorageTimeoutKey, "500us", "HttpConfiguration.SessionStorageTimeout"},
        {HttpShutdownTimeoutKey, "0", "ApplicationConfig.HttpServer.ShutdownTimeout"},
        {HttpShutdownTimeoutKey, "unlimited", "ApplicationConfig.HttpServer.ShutdownTimeout"},
        {HttpReadTimeoutKey, "0", "ApplicationConfig.HttpServer.ReadTimeout"},
        {HttpReadHeaderTimeoutKey, "unlimited", "ApplicationConfig.HttpServer.ReadHeaderTimeout"},
        {HttpWriteTimeoutKey, "-1s", "ApplicationConfig.HttpServer.WriteTimeout"},
        {HttpIdleTimeoutKey, "0s", "ApplicationConfig.HttpServer.IdleTimeout"},
        {HttpMaxHeaderBytesKey, "4095", "ApplicationConfig.HttpServer.MaxHeaderBytes"},
        {HttpReadTimeoutKey, "unlimited", "ApplicationConfig.HttpServer.ReadTimeout"},
        {HttpWriteTimeoutKey, "unlimited", "ApplicationConfig.HttpServer.WriteTimeout"},
        {HttpIdleTimeoutKey, "unlimited", "ApplicationConfig.HttpServer.IdleTimeout"},
        {HttpMaxHeaderBytesKey, "unlimited", "ApplicationConfig.HttpServer.MaxHeaderBytes"},
        {HttpReadHeaderTimeoutKey, "999us", "ApplicationConfig.HttpServer.ReadHeaderTimeout"},
        {TeardownTimeoutKey, "0", "ApplicationConfig.TeardownTimeout"},
        {HttpUnavailableRetryAfterKey, "500ms", "ApplicationConfig.HttpKernel.UnavailableRetryAfter"},
        {HttpUnavailableRetryAfterKey, "2h", "ApplicationConfig.HttpKernel.UnavailableRetryAfter"},
        {HttpUnavailableRetryAfterKey, "unlimited", "ApplicationConfig.HttpKernel.UnavailableRetryAfter"},
        {HttpUnavailableRetryAfterKey, "1500ms", "ApplicationConfig.HttpKernel.UnavailableRetryAfter"},
    }

    for _, testCase := range cases {
        _, err := newConfigurationFromValues(map[string]string{testCase.key: testCase.value})
        assertLimitRefusal(t, err, testCase.key, testCase.field)
    }
}

func TestConfigurationHttpLimitsRefuseAnUnparsableValueNamingTheKey(t *testing.T) {
    for _, key := range []string{HttpShutdownTimeoutKey, HttpMaxRequestBodyBytesKey, HttpReadTimeoutKey, TeardownTimeoutKey} {
        _, err := newConfigurationFromValues(map[string]string{key: "soon"})
        assertLimitRefusal(t, err, key, "")
    }
}

func TestConfigurationApplicationLimitsAreAbsentUnlessSet(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{})
    if false == configuration.Http().ReadTimeout().IsAbsent() || false == configuration.Http().MaxHeaderBytes().IsAbsent() || false == configuration.Kernel().TeardownTimeout().IsAbsent() {
        t.Fatalf("expected the application limits absent when no key sets them")
    }

    configuration = mustConfigurationFromValues(t, map[string]string{
        HttpReadTimeoutKey:       "20s",
        HttpReadHeaderTimeoutKey: "2s",
        HttpWriteTimeoutKey:      "40s",
        HttpIdleTimeoutKey:       "90s",
        HttpMaxHeaderBytesKey:    "4096",
        TeardownTimeoutKey:       "unlimited",
    })
    if bound.Of(20*time.Second) != configuration.Http().ReadTimeout() ||
        bound.Of(2*time.Second) != configuration.Http().ReadHeaderTimeout() ||
        bound.Of(40*time.Second) != configuration.Http().WriteTimeout() ||
        bound.Of(90*time.Second) != configuration.Http().IdleTimeout() ||
        bound.Of(4096) != configuration.Http().MaxHeaderBytes() ||
        false == configuration.Kernel().TeardownTimeout().IsUnlimited() {
        t.Fatalf("expected the application limits as set, got %v %v %v %v %v %v", configuration.Http().ReadTimeout(), configuration.Http().ReadHeaderTimeout(), configuration.Http().WriteTimeout(), configuration.Http().IdleTimeout(), configuration.Http().MaxHeaderBytes(), configuration.Kernel().TeardownTimeout())
    }

    if false == configuration.Http().UnavailableRetryAfter().IsAbsent() {
        t.Fatalf("expected the unavailable retry after absent when no key sets it")
    }

    if bound.Of(7*time.Second) != mustConfigurationFromValues(t, map[string]string{HttpUnavailableRetryAfterKey: "7s"}).Http().UnavailableRetryAfter() {
        t.Fatalf("expected the unavailable retry after as set")
    }

    if "3s" != mustConfigurationFromValues(t, map[string]string{HttpReadTimeoutKey: "3s"}).MustGet(KernelHttpReadTimeout).MustString() {
        t.Fatalf("expected the kernel alias to carry the read timeout")
    }
}

func TestConfigurationHttpStaticExcludedPathsDefaultsToEmpty(t *testing.T) {
    source := &testEnvironmentSource{values: map[string]string{}}

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    excludedPaths := configuration.Http().StaticExcludedPaths()
    if nil == excludedPaths {
        t.Fatalf("expected an empty list rather than nil")
    }

    if 0 != len(excludedPaths) {
        t.Fatalf("expected the default to exclude nothing, got %v", excludedPaths)
    }
}

func TestConfigurationHttpStaticExcludedPathsAreReadAsACommaSeparatedList(t *testing.T) {
    source := &testEnvironmentSource{
        values: map[string]string{
            StaticExcludedPathsKey: "/admin, /api/internal ,/downloads",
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

    excludedPaths := configuration.Http().StaticExcludedPaths()

    expected := []string{"/admin", "/api/internal", "/downloads"}
    if len(expected) != len(excludedPaths) {
        t.Fatalf("expected %d entries, got %v", len(expected), excludedPaths)
    }

    for index, value := range expected {
        if value != excludedPaths[index] {
            t.Fatalf("expected entry %d to be %q, got %q", index, value, excludedPaths[index])
        }
    }
}

func TestConfigurationHttpStaticExcludedPathsAreReadThroughTheKernelAlias(t *testing.T) {
    source := &testEnvironmentSource{
        values: map[string]string{
            StaticExcludedPathsKey: "/admin",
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

    if "/admin" != configuration.MustGet(KernelStaticExcludedPaths).MustString() {
        t.Fatalf("expected the kernel alias to carry the value, got %q", configuration.MustGet(KernelStaticExcludedPaths).MustString())
    }
}

func TestConfigurationHttpStaticExcludedPathsAreCopiedOnRead(t *testing.T) {
    source := &testEnvironmentSource{
        values: map[string]string{
            StaticExcludedPathsKey: "/admin",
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

    excludedPaths := configuration.Http().StaticExcludedPaths()
    if 1 != len(excludedPaths) {
        t.Fatalf("expected one entry, got %v", excludedPaths)
    }

    excludedPaths[0] = "/"

    if "/admin" != configuration.Http().StaticExcludedPaths()[0] {
        t.Fatalf("writing into the returned list reached the configuration, got %q", configuration.Http().StaticExcludedPaths()[0])
    }
}

func TestConfigurationHttpStaticExcludedPathsRefuseAnEntryThatIsNotAPath(t *testing.T) {
    for _, value := range []string{"admin", "/admin,", ",", "/admin, ,/api"} {
        source := &testEnvironmentSource{
            values: map[string]string{
                StaticExcludedPathsKey: value,
            },
        }

        environment, err := NewEnvironment(context.Background(), source)
        if nil != err {
            t.Fatalf("new environment error: %v", err)
        }

        _, err = NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
        if nil == err {
            t.Fatalf("expected the excluded path list %q to fail the boot", value)
        }
    }
}

func TestConfigurationHttpStaticExcludedPathsRefuseAnEntryHoldingAPercentEscapeOtherThanTheSeparator(t *testing.T) {
    for mode, value := range map[string]string{ModeHttp: "/api,/a%20b", ModeCli: "/api,/a%20b"} {
        environment, err := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{DefaultModeKey: mode, StaticExcludedPathsKey: value}})
        if nil != err {
            t.Fatalf("new environment error: %v", err)
        }

        _, err = NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})

        var refusal *exception.Error
        for current := err; nil != current; current = errors.Unwrap(current) {
            if candidate, isRefusal := current.(*exception.Error); true == isRefusal && true == strings.HasPrefix(candidate.Message(), "static excluded path carries a percent escape") {
                refusal = candidate
            }
        }

        if nil == refusal {
            t.Fatalf("%s: expected the percent-escape refusal, got %v", mode, err)
        }

        if StaticExcludedPathsKey != refusal.Context()["environmentKey"] || 1 != refusal.Context()["index"] || "/a%20b" != refusal.Context()["excludedPath"] {
            t.Fatalf("%s: expected the key, the index and the entry named, got %v", mode, refusal.Context())
        }
    }

    environment, err := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{StaticExcludedPathsKey: "/café,/files/a%2Fb,/100%"}})
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    if _, err = NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{}); nil != err {
        t.Fatalf("expected a decoded entry, %%2F and a stray percent sign admitted, got %v", err)
    }
}

func TestConfigurationHttpStaticExcludedPathsAcceptAWhitespaceOnlyValueAsNoList(t *testing.T) {
    source := &testEnvironmentSource{
        values: map[string]string{
            StaticExcludedPathsKey: "   ",
        },
    }

    environment, err := NewEnvironment(context.Background(), source)
    if nil != err {
        t.Fatalf("new environment error: %v", err)
    }

    configuration, err := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
    if nil != err {
        t.Fatalf("expected a blank value to read as no list, got %v", err)
    }

    if 0 != len(configuration.Http().StaticExcludedPaths()) {
        t.Fatalf("expected a blank value to exclude nothing, got %v", configuration.Http().StaticExcludedPaths())
    }
}

func TestNewHttpConfiguration_RefusesEveryValueItCannotAct(t *testing.T) {
    cases := []struct {
        name                string
        address             string
        defaultLocale       string
        publicDirectory     string
        staticIndexFile     string
        staticExcludedPaths []string
        expectedMessage     string
    }{
        {
            name:            "an address with no port at all",
            address:         ":",
            expectedMessage: "http port is invalid",
        },
        {
            name:            "an address whose port is not a number",
            address:         "localhost:http",
            expectedMessage: "http port is invalid",
        },
        {
            name:            "a port above the range",
            address:         ":65536",
            expectedMessage: "http port is out of range",
        },
        {
            name:            "a port below the range",
            address:         ":0",
            expectedMessage: "http port is out of range",
        },
        {
            name:            "an address that is not host and port",
            address:         "localhost:8080:9090",
            expectedMessage: "http address is invalid",
        },
        {
            name:            "an empty locale",
            address:         ":8080",
            defaultLocale:   "",
            expectedMessage: "default locale may not be empty",
        },
        {
            name:            "a locale that is not a language tag",
            address:         ":8080",
            defaultLocale:   "english",
            expectedMessage: "default locale is invalid",
        },
        {
            name:            "an empty public directory",
            address:         ":8080",
            defaultLocale:   "en",
            publicDirectory: "",
            expectedMessage: "public directory may not be empty",
        },
        {
            name:            "a public directory that climbs out of the project",
            address:         ":8080",
            defaultLocale:   "en",
            publicDirectory: "public/../..",
            expectedMessage: "public directory is invalid",
        },
        {
            name:            "an empty index file",
            address:         ":8080",
            defaultLocale:   "en",
            publicDirectory: "public",
            staticIndexFile: "",
            expectedMessage: "static index file may not be empty",
        },
        {
            name:            "an index file that carries a path",
            address:         ":8080",
            defaultLocale:   "en",
            publicDirectory: "public",
            staticIndexFile: "html/index.html",
            expectedMessage: "static index file is invalid",
        },
        {
            name:            "a host without a port",
            address:         "localhost",
            defaultLocale:   "en",
            publicDirectory: "public",
            staticIndexFile: "index.html",
            expectedMessage: "http address is invalid",
        },
        {
            name:            "a blank address",
            address:         "   ",
            defaultLocale:   "en",
            publicDirectory: "public",
            staticIndexFile: "index.html",
            expectedMessage: "http address may not be empty",
        },
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            httpConfigurationInstance, httpErr := newHttpConfiguration(
                testCase.address,
                "",
                testCase.defaultLocale,
                testCase.publicDirectory,
                testCase.staticIndexFile,
                bound.Resolved[int]{Value: 1024},
                false,
                bound.Resolved[int]{Value: 3600},
                testCase.staticExcludedPaths,
                bound.Resolved[time.Duration]{Value: DefaultSessionTtl},
                bound.Resolved[time.Duration]{Value: DefaultSessionTombstoneRetention},
                bound.Resolved[time.Duration]{Value: session.DefaultStorageTimeout},
                bound.Resolved[int]{Value: session.DefaultMaxSessions},
                bound.Duration{},
                httpServerLimits{},
            )

            if nil == httpErr {
                t.Fatalf("expected the value to be refused")
            }

            if nil != httpConfigurationInstance {
                t.Fatalf("expected no configuration over a refused value")
            }

            if testCase.expectedMessage != httpErr.Error() {
                t.Fatalf("expected %q, got %q", testCase.expectedMessage, httpErr.Error())
            }

            refusalContext := exception.FromError(httpErr).Context()
            environmentKey, _ := refusalContext["environmentKey"].(string)
            parameterName, _ := refusalContext["parameterName"].(string)
            if false == strings.HasPrefix(environmentKey, "MELODY_") || false == strings.HasPrefix(parameterName, "kernel.") {
                t.Fatalf("expected the refusal to name its key and parameter, got %v", refusalContext)
            }
        })
    }
}

func TestNewHttpConfiguration_CompletesABarePortAndKeepsEveryAcceptedValue(t *testing.T) {
    httpConfigurationInstance, httpErr := newHttpConfiguration(
        "8080",
        "",
        "en-GB",
        "public",
        "index.html",
        bound.Resolved[int]{Value: 2048},
        false,
        bound.Resolved[int]{Value: 3600},
        []string{"/internal"},
        bound.Resolved[time.Duration]{Value: time.Minute},
        bound.Resolved[time.Duration]{Value: 11 * time.Minute},
        bound.Resolved[time.Duration]{Value: session.DefaultStorageTimeout},
        bound.Resolved[int]{Value: 13},
        bound.Of(7*time.Second),
        httpServerLimits{readTimeout: bound.Of(time.Second)},
    )
    if nil != httpErr {
        t.Fatalf("unexpected error: %v", httpErr)
    }

    if ":8080" != httpConfigurationInstance.Address() {
        t.Fatalf("expected a bare port to be completed, got %q", httpConfigurationInstance.Address())
    }
    if "en-GB" != httpConfigurationInstance.DefaultLocale() {
        t.Fatalf("unexpected locale: %q", httpConfigurationInstance.DefaultLocale())
    }
    if "public" != httpConfigurationInstance.PublicDirectory() {
        t.Fatalf("unexpected public directory: %q", httpConfigurationInstance.PublicDirectory())
    }
    if "index.html" != httpConfigurationInstance.StaticIndexFile() {
        t.Fatalf("unexpected index file: %q", httpConfigurationInstance.StaticIndexFile())
    }
    if 2048 != httpConfigurationInstance.MaxRequestBodyBytes().Value {
        t.Fatalf("unexpected body limit: %+v", httpConfigurationInstance.MaxRequestBodyBytes())
    }
    if true == httpConfigurationInstance.StaticCacheDisabled() {
        t.Fatalf("expected the static cache to be enabled")
    }
    if 3600 != httpConfigurationInstance.StaticCacheMaxAge().Value {
        t.Fatalf("unexpected cache max age: %+v", httpConfigurationInstance.StaticCacheMaxAge())
    }
    if time.Minute != httpConfigurationInstance.SessionTtl().Value {
        t.Fatalf("unexpected session ttl: %+v", httpConfigurationInstance.SessionTtl())
    }
    if 11*time.Minute != httpConfigurationInstance.SessionTombstoneRetention().Value {
        t.Fatalf("unexpected session tombstone retention: %+v", httpConfigurationInstance.SessionTombstoneRetention())
    }
    if 13 != httpConfigurationInstance.SessionMaxSessions().Value {
        t.Fatalf("unexpected session max sessions: %+v", httpConfigurationInstance.SessionMaxSessions())
    }
    if bound.Of(7*time.Second) != httpConfigurationInstance.ShutdownTimeout() {
        t.Fatalf("unexpected shutdown timeout: %+v", httpConfigurationInstance.ShutdownTimeout())
    }
    if bound.Of(time.Second) != httpConfigurationInstance.ReadTimeout() {
        t.Fatalf("unexpected read timeout: %v", httpConfigurationInstance.ReadTimeout())
    }
}

func TestHttpConfiguration_AnInvalidPublicDirectoryIsNamedUnderPublicDirectory(t *testing.T) {
    err := (&httpConfiguration{publicDirectory: "public/../.."}).validatePublicDirectory()

    refusal, isRefusal := err.(*exception.Error)
    if false == isRefusal || "public/../.." != refusal.Context()["publicDirectory"] {
        t.Fatalf("expected the refusal to name the directory under publicDirectory, got %v", err)
    }
}

func TestHttpConfiguration_RefusesAPublicUrlThatIsNoCleanBase(t *testing.T) {
    for _, value := range []string{"ftp://x", "//x", "https://", "https://u:p@x", "https://x?a=1", "https://x/app?a=1", "https://x#f", "https://x?", "x.example.com", "mailto:x@example.com", "https://:8443", "http://:80/app", "https://x//app", "https://x/a/../b", "https://x/./app", "https://x/%2E%2E/app"} {
        _, err := newConfigurationFromValues(map[string]string{HttpPublicUrlKey: value})
        refusal, isRefusal := err.(*exception.Error)
        if false == isRefusal {
            t.Fatalf("expected %q refused, got %v", value, err)
        }

        context := exception.FromError(refusal).Context()
        for nil == context["environmentKey"] && nil != refusal.Unwrap() {
            refusal, isRefusal = refusal.Unwrap().(*exception.Error)
            if false == isRefusal {
                break
            }
            context = refusal.Context()
        }

        if HttpPublicUrlKey != context["environmentKey"] || internal.RedactUrlUserInfoForDiagnostics(value) != context["value"] {
            t.Fatalf("expected %q refused naming %s, got %v", value, HttpPublicUrlKey, err)
        }
    }
}

func TestHttpConfiguration_AdmitsAPublicUrlAndTrimsItsTrailingSlash(t *testing.T) {
    cases := map[string]string{
        "":                           "",
        "https://x":                  "https://x",
        "https://x/":                 "https://x",
        "http://x.example.com:8080":  "http://x.example.com:8080",
        "https://x/app":              "https://x/app",
        "https://x/app/":             "https://x/app",
        "https://x/my%20app//":       "https://x/my%20app",
        "https://x/a%2Fb":            "https://x/a%2Fb",
        "http://[fe80::1%25eth0]/a/": "http://[fe80::1%25eth0]/a",
    }

    for value, expected := range cases {
        if publicUrl := mustConfigurationFromValues(t, map[string]string{HttpPublicUrlKey: value}).Http().PublicUrl(); expected != publicUrl {
            t.Fatalf("expected %q read as %q, got %q", value, expected, publicUrl)
        }
    }
}

func TestConfigurationHttp_SessionCookieSecure_AnswersTheKeyAsSet(t *testing.T) {
    if "" != mustConfigurationFromValues(t, map[string]string{}).Http().SessionCookieSecure() {
        t.Fatalf("expected no value when the key is unset")
    }

    if HttpSessionCookieSecureAlways != mustConfigurationFromValues(t, map[string]string{HttpSessionCookieSecureKey: HttpSessionCookieSecureAlways}).Http().SessionCookieSecure() {
        t.Fatalf("expected %q answered as set", HttpSessionCookieSecureAlways)
    }

    if "" != mustConfigurationFromValues(t, map[string]string{HttpSessionCookieSecureKey: "  "}).Http().SessionCookieSecure() {
        t.Fatalf("expected a blank value read as unset")
    }
}

func TestConfigurationHttp_SessionCookieSecure_RefusesAnyOtherValueNamingTheKey(t *testing.T) {
    for _, value := range []string{"never", "from-scheme", "Always", " always", "true", "from_scheme"} {
        _, err := newConfigurationFromValues(map[string]string{HttpSessionCookieSecureKey: value})
        assertLimitRefusal(t, err, HttpSessionCookieSecureKey, "")
    }
}

func TestConfigurationHttp_SessionCookieDomain_AdmitsWhatACookieCarriesAndRefusesTheRestNamingTheKey(t *testing.T) {
    for _, value := range []string{"", "example.com", ".example.com", "shop.example.com"} {
        if _, err := newConfigurationFromValues(map[string]string{HttpSessionCookieDomainKey: value}); nil != err {
            t.Fatalf("%q: expected the domain admitted, got %v", value, err)
        }
    }

    for _, value := range []string{" ", "https://example.com", "example.com:8080", "example.com; Secure", "a b"} {
        _, err := newConfigurationFromValues(map[string]string{HttpSessionCookieDomainKey: value})
        assertLimitRefusal(t, err, HttpSessionCookieDomainKey, "")
    }
}

func TestConfigurationHttp_TrustedProxies_AdmitsPrefixesAddressesAndBlankEntries(t *testing.T) {
    for _, value := range []string{"", "  ", "10.0.0.0/8", "10.0.0.0/8, 192.0.2.1", "fd00::/8,, ::1 ,", ", 10.0.0.1"} {
        if _, err := newConfigurationFromValues(map[string]string{HttpTrustedProxiesKey: value}); nil != err {
            t.Fatalf("%q: expected the list admitted, got %v", value, err)
        }
    }
}

func TestConfigurationHttp_TrustedProxies_RefusesAnEntryThatIsNeitherAPrefixNorAnAddressNamingTheKey(t *testing.T) {
    for _, value := range []string{"10.0.0.0/33", "proxy.internal", "10.0.0.0/8,10.0.0", "192.0.2.1;10.0.0.1"} {
        _, err := newConfigurationFromValues(map[string]string{HttpTrustedProxiesKey: value})
        assertLimitRefusal(t, err, HttpTrustedProxiesKey, "")
    }
}

func TestConfigurationHttp_TrustedProxies_RefusesASetValueOfSeparatorsThatNamesNoProxyNamingTheKey(t *testing.T) {
    for _, value := range []string{",", " , ,", ",,"} {
        _, err := newConfigurationFromValues(map[string]string{HttpTrustedProxiesKey: value})
        assertLimitRefusal(t, err, HttpTrustedProxiesKey, "")
    }
}

func TestCheckedTrustedProxies_RefusesAValueThatIsNeitherTextNorAListNamingTheKey(t *testing.T) {
    assertLimitRefusal(t, checkedTrustedProxies(newParameter(HttpTrustedProxiesKey, "", 42, false)), HttpTrustedProxiesKey, "")

    if checkErr := checkedTrustedProxies(newParameter(HttpTrustedProxiesKey, "", []string{"10.0.0.0/8"}, false)); nil != checkErr {
        t.Fatalf("expected a list of prefixes admitted, got %v", checkErr)
    }
}

func TestHttpConfiguration_APublicUrlWithUserInformationIsRefusedNamingTheHostAndNeverThePassword(t *testing.T) {
    _, keyErr := newConfigurationFromValues(map[string]string{HttpPublicUrlKey: "https://operator:s3cr3t@example.com/app"})
    if nil == keyErr {
        t.Fatal("expected the public url refused")
    }

    if true == strings.Contains(fmt.Sprintf("%v %v", keyErr, refusalContexts(keyErr)), "s3cr3t") {
        t.Fatalf("expected the refusal never to carry the password, got %v", refusalContexts(keyErr))
    }

    if false == strings.Contains(fmt.Sprintf("%v", refusalContexts(keyErr)), "https://example.com/app") {
        t.Fatalf("expected the refusal to name the host, got %v", refusalContexts(keyErr))
    }

    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{}})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    _, fieldErr := NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{HttpPublicUrl: "https://operator:s3cr3t@example.com/app"})
    if nil == fieldErr || true == strings.Contains(fmt.Sprintf("%v %v", fieldErr, refusalContexts(fieldErr)), "s3cr3t") {
        t.Fatalf("expected the field refused without the password, got %v", refusalContexts(fieldErr))
    }
}

func refusalContexts(err error) []exceptioncontract.Context {
    contexts := []exceptioncontract.Context{}
    for current := err; nil != current; current = errors.Unwrap(current) {
        if refusal, isRefusal := current.(*exception.Error); true == isRefusal {
            contexts = append(contexts, refusal.Context())
        }
    }

    return contexts
}

func TestHttpConfiguration_AdmitsTheLocalesTranslationCanonicalises(t *testing.T) {
    for _, locale := range []string{"en", "ro-RO", "ro_RO", "zh-Hant", "zh-Hant-TW", "fil", "en-us", "es-419"} {
        if validateErr := (&httpConfiguration{defaultLocale: locale}).validateDefaultLocale(); nil != validateErr {
            t.Fatalf("expected %q admitted, got %v", locale, validateErr)
        }
    }

    for _, locale := range []string{"english", "e", "en-", "en--US", "-en", "en US", "en-abcdefghi"} {
        if nil == (&httpConfiguration{defaultLocale: locale}).validateDefaultLocale() {
            t.Fatalf("expected %q refused", locale)
        }
    }
}

func TestHttpConfiguration_TheTouchIntervalWithoutSlidingRefusesTheBootNamingBothKeys(t *testing.T) {
    _, err := newConfigurationFromValues(map[string]string{HttpSessionTouchIntervalKey: "1m"})

    refusal, isRefusal := err.(*exception.Error)
    if false == isRefusal || HttpSessionTouchIntervalKey != refusal.Context()["environmentKey"] || HttpSessionSlidingExpiryKey != refusal.Context()["requires"] {
        t.Fatalf("expected the interval refused naming %s and %s, got %v", HttpSessionTouchIntervalKey, HttpSessionSlidingExpiryKey, err)
    }
}

func TestHttpConfiguration_SlidingRefusesAnUnlimitedTtlAndAnIntervalNotBelowTheTtl(t *testing.T) {
    cases := []map[string]string{
        {HttpSessionSlidingExpiryKey: "true", HttpSessionTtlKey: "unlimited"},
        {HttpSessionSlidingExpiryKey: "true", HttpSessionTtlKey: "1h", HttpSessionTouchIntervalKey: "2h"},
        {HttpSessionSlidingExpiryKey: "true", HttpSessionTtlKey: "1h", HttpSessionTouchIntervalKey: "1h"},
    }

    for _, values := range cases {
        _, err := newConfigurationFromValues(values)

        refusal, isRefusal := err.(*exception.Error)
        if false == isRefusal || HttpSessionTtlKey != refusal.Context()["ttlKey"] {
            t.Fatalf("expected %v refused naming %s, got %v", values, HttpSessionTtlKey, err)
        }
    }
}

func TestHttpConfiguration_SlidingAndTheTouchIntervalAreReadFromTheirKeys(t *testing.T) {
    httpConfiguration := mustConfigurationFromValues(t, map[string]string{HttpSessionSlidingExpiryKey: "true", HttpSessionTouchIntervalKey: "5m"}).Http()

    if false == httpConfiguration.SessionSlidingExpiry() || bound.Of(5*time.Minute) != httpConfiguration.SessionTouchInterval() {
        t.Fatalf("expected sliding on every 5m, got %t %v", httpConfiguration.SessionSlidingExpiry(), httpConfiguration.SessionTouchInterval())
    }

    defaults := mustConfigurationFromValues(t, map[string]string{}).Http()
    if true == defaults.SessionSlidingExpiry() || false == defaults.SessionTouchInterval().IsAbsent() {
        t.Fatalf("expected sliding off and no interval by default, got %t %v", defaults.SessionSlidingExpiry(), defaults.SessionTouchInterval())
    }
}

func TestHttpConfiguration_TheSessionsPerAccountDefaultToTenAdmitUnlimitedAndRefuseZero(t *testing.T) {
    if maxPerAccount := mustConfigurationFromValues(t, map[string]string{}).Http().SessionMaxPerAccount(); (bound.Resolved[int]{Value: session.DefaultMaxSessionsPerAccount}) != maxPerAccount {
        t.Fatalf("expected the default of %d, got %+v", session.DefaultMaxSessionsPerAccount, maxPerAccount)
    }

    if maxPerAccount := mustConfigurationFromValues(t, map[string]string{HttpSessionMaxPerAccountKey: "unlimited"}).Http().SessionMaxPerAccount(); false == maxPerAccount.Unlimited {
        t.Fatalf("expected no cap, got %+v", maxPerAccount)
    }

    _, err := newConfigurationFromValues(map[string]string{HttpSessionMaxPerAccountKey: "0"})
    if refusal, isRefusal := err.(*exception.Error); false == isRefusal || HttpSessionMaxPerAccountKey != refusal.Context()["environmentKey"] {
        t.Fatalf("expected zero refused naming %s, got %v", HttpSessionMaxPerAccountKey, err)
    }
}

func TestHttpConfiguration_TheSessionMaxTtlIsReadFromItsKeyAndAbsentByDefault(t *testing.T) {
    if maxTtl := mustConfigurationFromValues(t, map[string]string{}).Http().SessionMaxTtl(); false == maxTtl.IsAbsent() {
        t.Fatalf("expected no maximum by default, got %v", maxTtl)
    }

    if maxTtl := mustConfigurationFromValues(t, map[string]string{HttpSessionMaxTtlKey: "720h"}).Http().SessionMaxTtl(); bound.Of(720*time.Hour) != maxTtl {
        t.Fatalf("expected 720h, got %v", maxTtl)
    }

    if maxTtl := mustConfigurationFromValues(t, map[string]string{HttpSessionMaxTtlKey: "unlimited"}).Http().SessionMaxTtl(); false == maxTtl.IsUnlimited() {
        t.Fatalf("expected unlimited, got %v", maxTtl)
    }
}

func TestHttpConfiguration_ASessionMaxTtlBelowTheTtlIsRefusedNamingBothKeys(t *testing.T) {
    for _, values := range []map[string]string{
        {HttpSessionTtlKey: "24h", HttpSessionMaxTtlKey: "1h"},
        {HttpSessionTtlKey: "unlimited", HttpSessionMaxTtlKey: "720h"},
    } {
        _, err := newConfigurationFromValues(values)

        refusal, isRefusal := err.(*exception.Error)
        if false == isRefusal || HttpSessionMaxTtlKey != refusal.Context()["environmentKey"] || HttpSessionTtlKey != refusal.Context()["ttlKey"] {
            t.Fatalf("expected %v refused naming %s and %s, got %v", values, HttpSessionMaxTtlKey, HttpSessionTtlKey, err)
        }
    }
}

func TestHttpConfiguration_TheSessionAbsoluteLifetimeIsReadFromItsKeyAndUnlimitedByDefault(t *testing.T) {
    if lifetime := mustConfigurationFromValues(t, map[string]string{}).Http().SessionAbsoluteLifetime(); false == lifetime.Unlimited {
        t.Fatalf("expected no lifetime by default, got %+v", lifetime)
    }

    if lifetime := mustConfigurationFromValues(t, map[string]string{HttpSessionAbsoluteLifetimeKey: "8h"}).Http().SessionAbsoluteLifetime(); (bound.Resolved[time.Duration]{Value: 8 * time.Hour}) != lifetime {
        t.Fatalf("expected 8h, got %+v", lifetime)
    }

    _, err := newConfigurationFromValues(map[string]string{HttpSessionAbsoluteLifetimeKey: "500ms"})
    if refusal, isRefusal := err.(*exception.Error); false == isRefusal || HttpSessionAbsoluteLifetimeKey != refusal.Context()["environmentKey"] {
        t.Fatalf("expected a lifetime below a second refused naming %s, got %v", HttpSessionAbsoluteLifetimeKey, err)
    }
}

func TestHttpConfiguration_ASessionMaxTtlAboveTheAbsoluteLifetimeIsRefusedNamingBothKeys(t *testing.T) {
    for _, values := range []map[string]string{
        {HttpSessionMaxTtlKey: "720h", HttpSessionAbsoluteLifetimeKey: "8h"},
        {HttpSessionMaxTtlKey: "unlimited", HttpSessionAbsoluteLifetimeKey: "8h"},
    } {
        _, err := newConfigurationFromValues(values)

        refusal, isRefusal := err.(*exception.Error)
        if false == isRefusal || HttpSessionMaxTtlKey != refusal.Context()["environmentKey"] || HttpSessionAbsoluteLifetimeKey != refusal.Context()["lifetimeKey"] {
            t.Fatalf("expected %v refused naming %s and %s, got %v", values, HttpSessionMaxTtlKey, HttpSessionAbsoluteLifetimeKey, err)
        }
    }

    for _, values := range []map[string]string{
        {HttpSessionMaxTtlKey: "720h", HttpSessionAbsoluteLifetimeKey: "720h"},
        {HttpSessionTtlKey: "24h", HttpSessionAbsoluteLifetimeKey: "8h"},
    } {
        mustConfigurationFromValues(t, values)
    }
}
