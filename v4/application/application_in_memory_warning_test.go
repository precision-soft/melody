package application

import (
    "testing"

    "github.com/precision-soft/melody/v4/cache"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func inMemoryWarningNames(applicationInstance *Application) map[string]int {
    names := make(map[string]int)
    for _, bootWarning := range applicationInstance.bootWarnings {
        if internal.BootWarningNameSessionInMemoryStorage == bootWarning.Name || internal.BootWarningNameCacheInMemoryBackend == bootWarning.Name {
            names[bootWarning.Name]++
        }
    }

    return names
}

func TestBoot_WarnsOfTheDefaultInMemorySessionStorageAndCacheBackendTheFrameworkInstallsInHttpOnly(t *testing.T) {
    inMemoryBackend := func(resolver containercontract.Resolver) (cachecontract.Backend, error) {
        return cache.NewInMemoryBackend(cache.InMemoryBackendConfig{Clock: clock.NewSystemClock()}), nil
    }
    inMemoryStorage := func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
        return session.NewInMemoryStorage(session.InMemoryStorageConfig{Clock: clock.NewSystemClock()}), nil
    }

    for _, testCase := range []struct {
        name    string
        mode    string
        prepare func(applicationInstance *Application)
        session int
        cache   int
    }{
        {"the defaults in http", config.ModeHttp, nil, 1, 1},
        {"the defaults in cli", config.ModeCli, nil, 0, 0},
        {"a cache backend of the application's", config.ModeHttp, func(applicationInstance *Application) {
            applicationInstance.RegisterService(cache.ServiceCacheBackend, inMemoryBackend, containercontract.RegisterOptions{})
        }, 1, 0},
        {"a cache of the application's", config.ModeHttp, func(applicationInstance *Application) {
            applicationInstance.RegisterService(cache.ServiceCache, func(resolver containercontract.Resolver) (cachecontract.Cache, error) {
                backend, _ := inMemoryBackend(resolver)

                return cache.NewManager(backend, cache.NewJsonSerializer(), cache.ManagerConfig{}), nil
            }, containercontract.RegisterOptions{})
        }, 1, 1},
        {"a session manager of the application's", config.ModeHttp, func(applicationInstance *Application) {
            applicationInstance.RegisterService(session.ServiceSessionManager, func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
                storage, _ := inMemoryStorage(resolver)

                return session.NewManager(storage, session.ManagerConfig{}), nil
            }, containercontract.RegisterOptions{})
        }, 1, 1},
        {"a session storage of the application's", config.ModeHttp, func(applicationInstance *Application) {
            applicationInstance.RegisterService(session.ServiceSessionStorage, inMemoryStorage, containercontract.RegisterOptions{})
        }, 0, 1},
    } {
        applicationInstance := bootServingTestApplication(t, config.EnvironmentProduction, ApplicationConfig{RuntimeFlags: NewRuntimeFlags(RuntimeFlagsConfig{Mode: testCase.mode})}, testCase.prepare)

        names := inMemoryWarningNames(applicationInstance)
        if testCase.session != names[internal.BootWarningNameSessionInMemoryStorage] || testCase.cache != names[internal.BootWarningNameCacheInMemoryBackend] {
            t.Fatalf("%s: expected %d session and %d cache warnings, got %v", testCase.name, testCase.session, testCase.cache, names)
        }
    }
}
