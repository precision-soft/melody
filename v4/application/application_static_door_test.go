package application

import (
    "context"
    "path/filepath"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/http/static"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestNewApplication_HandsTheStaticRangeAndPrecompressedDoorsToTheBuiltInFileServer(t *testing.T) {
    encodingList := []static.Encoding{static.EncodingGzip}

    applicationInstance := NewApplication(context.Background(), ApplicationConfig{
        EnvironmentFiles:      testhelper.NewEmbeddedEnvironmentFs(),
        PublicFiles:           testhelper.NewEmbeddedStaticFs(),
        StaticRange:           static.RangeConfig{Disabled: true, MaxRanges: bound.Of(8)},
        StaticPrecompressed:   static.PrecompressedConfig{EncodingList: encodingList},
        StaticCompressedCache: static.CompressedCacheConfig{Enabled: true, Directory: "var/static-cache"},
    })
    defer func() {
        _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background())
    }()

    staticConfig := applicationInstance.httpMiddlewares.staticConfig
    encodingList[0] = static.EncodingBrotli

    if false == staticConfig.Range.Disabled || bound.Of(8) != staticConfig.Range.MaxRanges {
        t.Fatalf("expected the range door handed on, got %+v", staticConfig.Range)
    }

    if 1 != len(staticConfig.Precompressed.EncodingList) || static.EncodingGzip != staticConfig.Precompressed.EncodingList[0] {
        t.Fatalf("expected the encoding list handed on as a copy, got %v", staticConfig.Precompressed.EncodingList)
    }

    expectedDirectory := filepath.Join(applicationInstance.configuration.Kernel().ProjectDirectory(), "var/static-cache")
    if false == staticConfig.CompressedCache.Enabled || expectedDirectory != staticConfig.CompressedCache.Directory {
        t.Fatalf("expected the cache handed on anchored at the project directory, got %+v", staticConfig.CompressedCache)
    }
}

func TestNewApplication_TheStaticDoorsLeftOutKeepTheFileServerDefaults(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{
        EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(),
        PublicFiles:      testhelper.NewEmbeddedStaticFs(),
    })
    defer func() {
        _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background())
    }()

    staticConfig := applicationInstance.httpMiddlewares.staticConfig
    if true == staticConfig.Range.Disabled || true == staticConfig.Precompressed.Disabled || nil != staticConfig.Precompressed.EncodingList || true == staticConfig.CompressedCache.Enabled {
        t.Fatalf("expected the zero doors, got %+v", staticConfig)
    }
}

func unavailableCompressedCacheWarningsOf(t *testing.T, mode string, directory string) []internal.BootWarning {
    t.Helper()

    applicationInstance := newEnvironmentKeyBootApplicationWithOverridesIn(t, nil, nil, nil, t.TempDir())
    applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: mode})
    applicationInstance.httpMiddlewares = newHttpMiddlewareRegistry(static.Config{
        CompressedCache: static.CompressedCacheConfig{Enabled: true, Directory: directory},
    })
    applicationInstance.collectUnavailableStaticCompressedCache()

    warnings := make([]internal.BootWarning, 0)
    for _, bootWarning := range applicationInstance.bootWarnings {
        if internal.BootWarningNameStaticCompressedCacheUnavailable == bootWarning.Name {
            warnings = append(warnings, bootWarning)
        }
    }

    return warnings
}

func TestBoot_AMissingCompressedCacheDirectoryWritesABootWarning(t *testing.T) {
    missing := filepath.Join(t.TempDir(), "missing")

    warnings := unavailableCompressedCacheWarningsOf(t, config.ModeHttp, missing)
    if 1 != len(warnings) || missing != warnings[0].Context["directory"] || "ApplicationConfig.StaticCompressedCache.Directory" != warnings[0].Context["field"] {
        t.Fatalf("expected one warning naming the directory and the field, got %+v", warnings)
    }

    if 0 != len(unavailableCompressedCacheWarningsOf(t, config.ModeHttp, t.TempDir())) || 0 != len(unavailableCompressedCacheWarningsOf(t, config.ModeCli, missing)) {
        t.Fatalf("expected no warning for a usable directory or a command")
    }
}

func TestBoot_ACompressedCacheInTheKernelCacheDirectoryIsJudgedAfterTheBootCreatedIt(t *testing.T) {
    applicationInstance := bootServingTestApplication(t, config.EnvironmentProduction, ApplicationConfig{
        RuntimeFlags:          NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp}),
        StaticCompressedCache: static.CompressedCacheConfig{Enabled: true, Directory: "var/cache"},
    }, nil)

    for _, bootWarning := range applicationInstance.bootWarnings {
        if internal.BootWarningNameStaticCompressedCacheUnavailable == bootWarning.Name {
            t.Fatalf("expected no warning for the cache directory the boot creates, got %+v", bootWarning)
        }
    }
}

func TestBoot_AStaticDoorTheFileServerWouldRefuseIsRefusedAtBoot(t *testing.T) {
    for name, applicationConfig := range map[string]ApplicationConfig{
        "a zero MaxRanges":                  {StaticRange: static.RangeConfig{MaxRanges: bound.Of(0)}},
        "an unknown precompressed encoding": {StaticPrecompressed: static.PrecompressedConfig{EncodingList: []static.Encoding{"zip"}}},
    } {
        applicationConfig.RuntimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})
        applicationInstance := newServingTestApplicationWithEnvironment(t, config.EnvironmentProduction, "", applicationConfig, nil)

        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("%s: expected the boot refused", name)
                }
            }()

            applicationInstance.refuseHttpServingLimitsAtBoot()
        }()
    }
}
