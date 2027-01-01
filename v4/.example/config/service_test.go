package config

import (
    "bytes"
    "context"
    "database/sql"
    "errors"
    "fmt"
    "os"
    "reflect"
    "slices"
    "strings"
    "sync"
    "testing"
    "time"

    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/generated"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/reporting"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

/* registerOutageJudgingRegistry registers the registry the storages take their outage judge from; it opens nothing */
func registerOutageJudgingRegistry(t *testing.T, containerInstance melodycontainercontract.Container) {
    t.Helper()

    registry, registryErr := melodybunorm.NewManagerRegistry(
        []melodybunorm.ProviderDefinition{
            {Name: databaseManagerName, Provider: melodymysql.NewProvider(melodymysql.ProviderConfig{}), Parameters: melodybunorm.ConnectionParameters{Host: "127.0.0.1", Port: "1", Database: "never", User: "nobody"}, IsDefault: true},
        },
        melodybunorm.ManagerRegistryConfig{Logger: melodylogging.NewNopLogger()},
    )
    if nil != registryErr {
        t.Fatalf("build the registry: %v", registryErr)
    }

    containerInstance.MustRegister(
        serviceDatabaseRegistry,
        func(resolver melodycontainercontract.Resolver) (*melodybunorm.ManagerRegistry, error) {
            return registry, nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func TestRegisterCatalogStorageService_ResolvesTheHandleRatherThanCapturingIt(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    resolutions := 0
    containerInstance.MustRegister(
        serviceDatabase,
        func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
            resolutions++

            return newUndialedDatabase(), nil
        },
        melodycontainer.RegisterOptions{Closer: registryOwnedDatabaseCloser},
    )

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.catalogueWired = true
    registerOutageJudgingRegistry(t, containerInstance)
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})

    storage, storageErr := melodycontainer.FromResolver[*persistence.CatalogStorage](t.Context(), containerInstance, persistence.ServiceCatalogStorage)
    if nil != storageErr {
        t.Fatalf("resolve catalog storage: %v", storageErr)
    }

    if 1 != resolutions {
        t.Fatalf("expected the storage provider to resolve the handle service exactly once, it resolved it %d times", resolutions)
    }

    if false == storage.IsPersistent() {
        t.Fatal("expected the resolved storage to carry a handle")
    }
}

func TestRegisterCatalogStorageService_PublishesAHandlelessStorageWithoutADatabase(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})

    storage, storageErr := melodycontainer.FromResolver[*persistence.CatalogStorage](t.Context(), containerInstance, persistence.ServiceCatalogStorage)
    if nil != storageErr {
        t.Fatalf("resolve catalog storage: %v", storageErr)
    }

    if true == storage.IsPersistent() {
        t.Fatal("expected a storage without a handle when no database is configured")
    }
}

func TestRegisterCatalogStorageService_SeedsTheAccountsInDevelopmentOnly(t *testing.T) {
    for _, environmentCase := range []struct {
        environment   string
        seedsAccounts bool
    }{
        {melodyconfig.EnvironmentDevelopment, true},
        {melodyconfig.EnvironmentProduction, false},
    } {
        for _, database := range []*bun.DB{nil, newUndialedDatabase()} {
            containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
            if nil != database {
                containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
                    return database, nil
                }, melodycontainer.RegisterOptions{Closer: registryOwnedDatabaseCloser})
                registerOutageJudgingRegistry(t, containerInstance)
            }

            moduleInstance := moduleWithEnvironment(t, map[string]string{melodyconfig.EnvironmentNameKey: environmentCase.environment})
            moduleInstance.catalogueWired = nil != database
            moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})

            storage, storageErr := melodycontainer.FromResolver[*persistence.CatalogStorage](t.Context(), containerInstance, persistence.ServiceCatalogStorage)
            if nil != storageErr {
                t.Fatalf("resolve catalog storage: %v", storageErr)
            }

            if environmentCase.seedsAccounts != storage.SeedsAccounts() {
                t.Fatalf("%s, database %v: expected SeedsAccounts %v, got %v", environmentCase.environment, nil != database, environmentCase.seedsAccounts, storage.SeedsAccounts())
            }
        }
    }
}

func TestCatalogStorageSeeding_ProductionSeedsTheNomenclatureAlone(t *testing.T) {
    for _, value := range []string{"", "true"} {
        storage := resolvedCatalogStorage(t, map[string]string{melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentProduction, environmentKeyCatalogueSeed: value})

        if false == storage.SeedsNomenclature() || true == storage.SeedsAccounts() {
            t.Fatalf("%s=%q: expected the nomenclature seeded alone, got nomenclature %v accounts %v", environmentKeyCatalogueSeed, value, storage.SeedsNomenclature(), storage.SeedsAccounts())
        }
    }
}

func TestCatalogStorageSeeding_TheSeedSwitchLeavesItOut(t *testing.T) {
    for _, environmentCase := range []struct {
        environment   string
        seedsAccounts bool
    }{
        {melodyconfig.EnvironmentDevelopment, true},
        {melodyconfig.EnvironmentProduction, false},
    } {
        storage := resolvedCatalogStorage(t, map[string]string{melodyconfig.EnvironmentNameKey: environmentCase.environment, environmentKeyCatalogueSeed: "false"})

        if true == storage.SeedsNomenclature() || environmentCase.seedsAccounts != storage.SeedsAccounts() {
            t.Fatalf("%s: expected no nomenclature seed and accounts %v, got nomenclature %v accounts %v", environmentCase.environment, environmentCase.seedsAccounts, storage.SeedsNomenclature(), storage.SeedsAccounts())
        }
    }
}

func resolvedCatalogStorage(t *testing.T, values map[string]string) *persistence.CatalogStorage {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })

    moduleInstance := moduleWithEnvironment(t, values)
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})

    storage, storageErr := melodycontainer.FromResolver[*persistence.CatalogStorage](t.Context(), containerInstance, persistence.ServiceCatalogStorage)
    if nil != storageErr {
        t.Fatalf("resolve catalog storage: %v", storageErr)
    }

    return storage
}

func TestRegisterCatalogSchemaService_IsBuiltAtBootWarnsAndAnswersACatalogueItCannotPrepare(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        return newUndialedDatabase(), nil
    }, melodycontainer.RegisterOptions{Closer: registryOwnedDatabaseCloser})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.catalogueWired = true
    registerOutageJudgingRegistry(t, containerInstance)
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})
    moduleInstance.registerCatalogSchemaService(containerRegistrar{Container: containerInstance})

    builtAtBoot, modes := builtAtBootNames(containerInstance)
    if false == slices.Contains(builtAtBoot, persistence.ServiceCatalogSchema) || melodycontainer.BootFailureWarns != modes[persistence.ServiceCatalogSchema] {
        t.Fatalf("expected the catalogue schema built at boot with the warning mode, got %v %v", builtAtBoot, modes)
    }

    if _, schemaErr := melodycontainer.FromResolver[*persistence.CatalogSchema](t.Context(), containerInstance, persistence.ServiceCatalogSchema); nil == schemaErr {
        t.Fatal("expected the schema's failure answered")
    }
}

type callerContextMarker struct{}

type seedContextHook struct {
    mutex   sync.Mutex
    foreign []string
}

func (instance *seedContextHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
    if true == strings.HasPrefix(event.Query, "INSERT INTO `melody_example_v4_") && nil == ctx.Value(callerContextMarker{}) {
        instance.mutex.Lock()
        instance.foreign = append(instance.foreign, event.Query)
        instance.mutex.Unlock()
    }

    return ctx
}

func (instance *seedContextHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {}

var seededCatalogueTables = []string{"melody_example_v4_category", "melody_example_v4_currency", "melody_example_v4_product"}

func TestRegisterCatalogSchemaService_TheNextResolutionAfterTheDatabaseAnswersPreparesTheCatalogue(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the catalogue schema heal on MySQL")
    }

    sqlDatabase, openErr := sql.Open("mysql", dsn+"?parseTime=true")
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = sqlDatabase.Close() })

    database := bun.NewDB(sqlDatabase, mysqldialect.New())
    holdCatalogueLiveTestLock(t, database)

    hook := &seedContextHook{}
    database.AddQueryHook(hook)

    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS " + persistence.AuditTable).Exec(t.Context()); nil != dropErr {
        t.Fatalf("drop the trail table: %v", dropErr)
    }

    for index := len(seededCatalogueTables) - 1; 0 <= index; index-- {
        table := seededCatalogueTables[index]
        if _, deleteErr := database.NewRaw("DELETE FROM " + table).Exec(t.Context()); nil != deleteErr && false == strings.Contains(deleteErr.Error(), "doesn't exist") {
            t.Fatalf("empty %s: %v", table, deleteErr)
        }
    }

    answers := false
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        if false == answers {
            return nil, errors.New("the database did not answer")
        }

        return database, nil
    }, melodycontainer.RegisterOptions{Closer: registryOwnedDatabaseCloser})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.catalogueWired = true
    registerOutageJudgingRegistry(t, containerInstance)
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})
    moduleInstance.registerCatalogSchemaService(containerRegistrar{Container: containerInstance})

    if _, schemaErr := melodycontainer.FromResolver[*persistence.CatalogSchema](t.Context(), containerInstance, persistence.ServiceCatalogSchema); nil == schemaErr {
        t.Fatal("expected the schema refused while the database does not answer")
    }

    answers = true

    callerContext := context.WithValue(t.Context(), callerContextMarker{}, true)
    if _, schemaErr := melodycontainer.FromResolver[*persistence.CatalogSchema](callerContext, containerInstance, persistence.ServiceCatalogSchema); nil != schemaErr {
        t.Fatalf("expected the next resolution to prepare the catalogue, got %v", schemaErr)
    }

    if 0 != len(hook.foreign) {
        t.Fatalf("expected every seed written on the resolving caller's context, got %v", hook.foreign)
    }

    for _, table := range seededCatalogueTables {
        rowCount, countErr := database.NewSelect().Table(table).Count(t.Context())
        if nil != countErr || 0 == rowCount {
            t.Fatalf("expected %s seeded, got %d rows: %v", table, rowCount, countErr)
        }
    }

    trailTables := 0
    if scanErr := database.NewRaw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", persistence.AuditTable).Scan(t.Context(), &trailTables); nil != scanErr || 1 != trailTables {
        t.Fatalf("expected the trail table created again, got %d: %v", trailTables, scanErr)
    }
}

func TestModuleRegisterServices_BuildsTheCatalogueSchemaAtBootAndWarns(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.messageBusTransport = melodymessagebus.NewInMemoryTransport(melodymessagebus.InMemoryTransportConfig{})
    moduleInstance.RegisterServices(containerRegistrar{Container: containerInstance})

    builtAtBoot, modes := builtAtBootNames(containerInstance)
    if false == slices.Contains(builtAtBoot, persistence.ServiceCatalogSchema) || melodycontainer.BootFailureWarns != modes[persistence.ServiceCatalogSchema] {
        t.Fatalf("expected the catalogue schema built at boot with the warning mode, got %v %v", builtAtBoot, modes)
    }
}

func TestRegisterCatalogSchemaService_PublishesTheSchemaWithoutADatabase(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})
    moduleInstance.registerCatalogSchemaService(containerRegistrar{Container: containerInstance})

    schema, schemaErr := melodycontainer.FromResolver[*persistence.CatalogSchema](t.Context(), containerInstance, persistence.ServiceCatalogSchema)
    if nil != schemaErr || nil == schema {
        t.Fatalf("expected the schema published without a database, got %v", schemaErr)
    }
}

type refusingBackplane struct{}

func (instance refusingBackplane) Publish(runtimeInstance melodycontainercontract.Runtime, topic string, event melodyhttp.ServerSentEvent) error {
    return errors.New("the backplane is down")
}

func (instance refusingBackplane) CloseWithContext(closeContext context.Context) error {
    return nil
}

func TestHub_IsBuiltInItsProviderWithTheApplicationsLogger(t *testing.T) {
    journal := &bytes.Buffer{}

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug}), nil
        },
        melodycontainer.RegisterOptions{},
    )

    moduleInstance := &Module{}
    moduleInstance.registerServerSentEventHubService(containerRegistrar{Container: containerInstance})

    if nil != moduleInstance.builtServerSentEventHub.Load() {
        t.Fatal("expected no hub before its provider ran")
    }

    hub, hubErr := melodycontainer.FromResolver[*melodyhttp.ServerSentEventHub](t.Context(), containerInstance, subscriber.ServiceCatalogNotificationHub)
    if nil != hubErr || nil == hub || moduleInstance.builtServerSentEventHub.Load() != hub {
        t.Fatalf("expected the provider's hub published and handed to the shutdown hook, got %v, %v", hub, hubErr)
    }

    hub.SetBackplane(refusingBackplane{})
    hub.Broadcast(configTestRuntime(), "catalog", melodyhttp.ServerSentEvent{Event: "notification", Data: "changed"})
    _ = hub.CloseWithContext(t.Context())

    if false == strings.Contains(journal.String(), "server sent event backplane publish failed") {
        t.Fatalf("expected the refused publish in the container's journal, got %q", journal.String())
    }
}

func TestRegisterArchiveStorageService_PublishesAHandlelessStorageWithoutAnArchive(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    moduleInstance := &Module{}
    moduleInstance.registerArchiveStorageService(containerRegistrar{Container: containerInstance})

    storage, storageErr := melodycontainer.FromResolver[*persistence.ArchiveStorage](t.Context(), containerInstance, persistence.ServiceArchiveStorage)
    if nil != storageErr {
        t.Fatalf("resolve the archive storage: %v", storageErr)
    }

    if true == storage.IsPersistent() {
        t.Fatal("expected an archive storage without a handle when no archive is wired")
    }
}

func TestGeneratedServices_ConcurrentScopesKeepRequestStateSeparate(t *testing.T) {
    serviceContainer := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    defer func() {
        if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
            t.Errorf("close: %v", closeErr)
        }
    }()

    generated.RegisterGeneratedServices(serviceContainer)
    generated.RegisterGeneratedServicesScoped(serviceContainer)
    registerCatalogJournalSourceService(serviceContainer)
    melodycontainer.MustRegisterType(serviceContainer, func(melodycontainercontract.Resolver) (*persistence.CatalogStorage, error) {
        return persistence.NewCatalogStorage(nil), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegisterType(serviceContainer, func(melodycontainercontract.Resolver) (*persistence.CatalogSchema, error) {
        return &persistence.CatalogSchema{}, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegisterType(serviceContainer, func(melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
        return melodyclock.NewSystemClock(), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(serviceContainer, "request.context", func(melodycontainercontract.Resolver) (*melodyhttp.RequestContext, error) {
        return melodyhttp.NewRequestContext("outside-request", time.Now()), nil
    }, melodycontainer.RegisterOptions{})

    journal := repository.MustGetCatalogJournalRepository(t.Context(), serviceContainer)
    formatter := melodycontainer.MustFromResolverByType[*reporting.ReportFormatter](t.Context(), serviceContainer)

    start := make(chan struct{})
    var workers sync.WaitGroup
    for _, requestId := range []string{"request-alpha", "request-beta"} {
        requestScope := serviceContainer.NewScope()
        requestScope.MustOverrideProtectedInstance("request.context", melodyhttp.NewRequestContext(requestId, time.Now()), melodycontainer.OverrideOptions{})

        workers.Add(1)
        go func(requestId string, requestScope melodycontainercontract.Scope) {
            defer workers.Done()
            defer func() {
                if closeErr := requestScope.CloseWithContext(context.Background()); nil != closeErr {
                    t.Errorf("close the %s scope: %v", requestId, closeErr)
                }
            }()

            <-start

            trail, resolveErr := melodycontainer.FromResolver[*reporting.RequestReportTrail](t.Context(), requestScope, reporting.ServiceRequestReportTrail)
            if nil != resolveErr {
                t.Errorf("resolve the %s trail: %v", requestId, resolveErr)

                return
            }
            if requestId != trail.RequestId() {
                t.Errorf("expected the trail of %s, got %s", requestId, trail.RequestId())
            }
            if formatter != melodycontainer.MustFromResolverByType[*reporting.ReportFormatter](t.Context(), requestScope) {
                t.Errorf("expected the stateless formatter shared by %s", requestId)
            }
            if journal != repository.MustGetCatalogJournalRepository(t.Context(), requestScope) {
                t.Errorf("expected the process journal shared by %s", requestId)
            }

            for entryIndex := 0; entryIndex < 20; entryIndex++ {
                trail.Record(requestId, repository.CatalogJournalActionCreated, "product", fmt.Sprintf("%s-%d", requestId, entryIndex))
            }
        }(requestId, requestScope)
    }
    close(start)
    workers.Wait()

    entries, latestErr := journal.Latest(exampleTestRuntime(), 100)
    if nil != latestErr {
        t.Fatalf("read the journal: %v", latestErr)
    }

    counts := map[string]int{}
    for _, entry := range entries {
        if entry.Actor != entry.RequestId {
            t.Errorf("expected the entry of %s filed under its own request, got %s", entry.Actor, entry.RequestId)
        }
        counts[entry.RequestId]++
    }

    if 20 != counts["request-alpha"] || 20 != counts["request-beta"] || 40 != len(entries) {
        t.Fatalf("expected twenty entries per request and forty in all, got %v and %d", counts, len(entries))
    }
}

func TestRegisterSeeders_CollectsTheSeedersInTheOrderTheirReferencesNeed(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    repository.RegisterSeeders(containerInstance)

    typeLister, isTypeLister := any(containerInstance).(melodycontainercontract.TypeLister)
    if false == isTypeLister {
        t.Fatal("expected the container to enumerate its registered types")
    }

    references := typeLister.ReferencesImplementing(reflect.TypeOf((*repository.Seeder)(nil)).Elem())

    collected := make([]string, 0, len(references))
    for _, reference := range references {
        collected = append(collected, reference.ServiceName)
    }

    expected := []string{
        repository.ServiceCategorySeeder,
        repository.ServiceCurrencySeeder,
        repository.ServiceProductSeeder,
        repository.ServiceUserSeeder,
    }

    if strings.Join(expected, ",") != strings.Join(collected, ",") {
        t.Fatalf("expected the seeders collected as %v, got %v", expected, collected)
    }
}

func hubTeardownDependencies(t *testing.T, redisWired bool) []string {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })

    moduleInstance := &Module{}

    if true == redisWired {
        client := redisTestClient(t)
        moduleInstance.redisProvider = melodyrueidis.NewProvider("melody-example-v4", melodyrueidis.ProviderConfig{})
        containerInstance.MustRegister(
            melodyrueidis.ServiceConnection,
            func(resolver melodycontainercontract.Resolver) (*melodyrueidis.Connection, error) {
                return melodyrueidis.NewConnection(client, "melody-example-v4", melodyrueidis.ConnectionConfig{}), nil
            },
            melodycontainer.RegisterOptions{},
        )
    }

    moduleInstance.registerServerSentEventHubService(containerRegistrar{Container: containerInstance})
    _ = melodycontainer.MustFromResolver[*melodyhttp.ServerSentEventHub](t.Context(), containerInstance, subscriber.ServiceCatalogNotificationHub)

    planner, isPlanner := any(containerInstance).(interface {
        TeardownPlan() []melodycontainercontract.TeardownPlanEntry
    })
    if false == isPlanner {
        t.Fatal("expected the container to answer its teardown plan")
    }

    for _, entry := range planner.TeardownPlan() {
        if "service:"+subscriber.ServiceCatalogNotificationHub == entry.NodeKey {
            return entry.Dependencies
        }
    }

    t.Fatal("expected the hub in the teardown plan")

    return nil
}

func TestRegisterServerSentEventHubService_ClosesTheHubBeforeTheRedisConnectionItsBackplaneCaptured(t *testing.T) {
    dependencies := hubTeardownDependencies(t, true)

    for _, dependency := range dependencies {
        if "service:"+melodyrueidis.ServiceConnection == dependency {
            return
        }
    }

    t.Fatalf("expected the hub closed before the redis connection, got the dependencies %v", dependencies)
}

func TestRegisterServerSentEventHubService_DeclaresNoRedisEdgeWithoutRedis(t *testing.T) {
    for _, dependency := range hubTeardownDependencies(t, false) {
        if "service:"+melodyrueidis.ServiceConnection == dependency {
            t.Fatalf("expected no edge to a redis connection that is not wired, got %v", dependency)
        }
    }
}

func TestSessionStorageKind_IsMemoryWhenLeftOut(t *testing.T) {
    if sessionStorageMemory != moduleWithEnvironment(t, map[string]string{}).sessionStorageKind() {
        t.Fatal("expected the in-memory storage when APP_SESSION_STORAGE is left out")
    }
}

func TestSessionStorageKind_RefusesAStorageWithNothingToRunOn(t *testing.T) {
    for _, testCase := range []struct {
        kind     string
        requires string
    }{
        {kind: sessionStorageFile, requires: environmentKeySessionFile},
        {kind: sessionStorageRedis, requires: environmentKeyRedisAddress},
    } {
        module := moduleWithEnvironment(t, map[string]string{environmentKeySessionStorage: testCase.kind})

        refusal := recoveredRefusal(t, func() { module.sessionStorageKind() })
        if nil == refusal || testCase.requires != melodyexception.LogContext(refusal, melodyexception.LogContextOptions{})["requires"] {
            t.Fatalf("expected %s refused naming %s, got %v", testCase.kind, testCase.requires, refusal)
        }
    }
}

func TestRedisSessionStorageConfig_IsTheModulesRoleOnlyWhenRedisIsNamed(t *testing.T) {
    fileModule := moduleWithEnvironment(t, map[string]string{environmentKeySessionStorage: sessionStorageFile, environmentKeySessionFile: "var/session/session.json"})
    fileModule.redisProvider = melodyrueidis.NewProvider("melody-example-v4", melodyrueidis.ProviderConfig{})

    if nil != fileModule.redisSessionStorageConfig() {
        t.Fatal("expected no redis session role when the file storage is named")
    }

    redisModule := moduleWithEnvironment(t, map[string]string{environmentKeySessionStorage: sessionStorageRedis})
    redisModule.redisProvider = melodyrueidis.NewProvider("melody-example-v4", melodyrueidis.ProviderConfig{})

    if nil == redisModule.redisSessionStorageConfig() {
        t.Fatal("expected the redis session role when redis is named")
    }
}

func TestRegisterNamespacedCaches_EachServiceWritesUnderItsOwnNamespaceOfTheSharedBackend(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{Clock: melodyclock.NewSystemClock()})
    t.Cleanup(func() {
        _ = backend.CloseWithContext(context.Background())
    })

    containerInstance.MustRegister(
        melodycache.ServiceCacheBackend,
        func(resolver melodycontainercontract.Resolver) (melodycachecontract.Backend, error) {
            return backend, nil
        },
        melodycontainer.RegisterOptions{},
    )
    containerInstance.MustRegister(
        melodycache.ServiceCacheSerializer,
        func(resolver melodycontainercontract.Resolver) (melodycachecontract.Serializer, error) {
            return melodycache.NewJsonSerializer(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    registerNamespacedCaches(containerRegistrar{Container: containerInstance})

    runtimeInstance := configTestRuntime()
    catalogue := melodycontainer.MustFromResolver[examplecache.CatalogueCache](t.Context(), containerInstance, examplecache.ServiceCatalogueCache)
    currency := melodycontainer.MustFromResolver[examplecache.CurrencyCache](t.Context(), containerInstance, examplecache.ServiceCurrencyCache)

    for storedKey, cacheInstance := range map[string]melodycachecontract.Cache{"catalogue:catalogue-entry": catalogue, "currency:currency-entry": currency} {
        key := strings.TrimPrefix(strings.TrimPrefix(storedKey, "catalogue:"), "currency:")
        if setErr := cacheInstance.Set(runtimeInstance, key, "value", melodybound.Of(time.Minute), melodycachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("%s: set: %v", storedKey, setErr)
        }

        if exists, hasErr := backend.Has(runtimeInstance, storedKey); nil != hasErr || false == exists {
            t.Fatalf("expected the entry stored as %s, got %v, %v", storedKey, exists, hasErr)
        }
    }
}

func TestGeneratedServices_TheTrailsCloseWritesItsEntriesToTheDatabaseJournalOnMySql(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the trail's close on the database journal")
    }

    sqlDatabase, openErr := sql.Open("mysql", dsn+"?parseTime=true")
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = sqlDatabase.Close() })

    database := bun.NewDB(sqlDatabase, mysqldialect.New())
    if migrateErr := migration.EnsureMigrated(t.Context(), database); nil != migrateErr {
        t.Fatalf("migrate: %v", migrateErr)
    }

    requestId := fmt.Sprintf("trail-close-probe-%d", time.Now().UnixNano())
    journalRows := func() int {
        count, countErr := database.NewSelect().Table("melody_example_v4_catalog_journal").Where("request_id = ?", requestId).Count(context.Background())
        if nil != countErr {
            t.Fatalf("count the journal: %v", countErr)
        }

        return count
    }
    t.Cleanup(func() {
        _, _ = database.NewDelete().Table("melody_example_v4_catalog_journal").Where("request_id = ?", requestId).Exec(context.Background())
    })

    serviceContainer := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    defer func() {
        if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
            t.Errorf("close: %v", closeErr)
        }
    }()

    generated.RegisterGeneratedServices(serviceContainer)
    generated.RegisterGeneratedServicesScoped(serviceContainer)
    registerCatalogJournalSourceService(serviceContainer)
    melodycontainer.MustRegisterType(serviceContainer, func(melodycontainercontract.Resolver) (*persistence.CatalogStorage, error) {
        return persistence.NewCatalogStorage(database), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegisterType(serviceContainer, func(melodycontainercontract.Resolver) (*persistence.CatalogSchema, error) {
        return &persistence.CatalogSchema{}, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegisterType(serviceContainer, func(melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
        return melodyclock.NewSystemClock(), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(serviceContainer, "request.context", func(melodycontainercontract.Resolver) (*melodyhttp.RequestContext, error) {
        return melodyhttp.NewRequestContext("outside-request", time.Now()), nil
    }, melodycontainer.RegisterOptions{})

    requestScope := serviceContainer.NewScope()
    requestScope.MustOverrideProtectedInstance("request.context", melodyhttp.NewRequestContext(requestId, time.Now()), melodycontainer.OverrideOptions{})

    trail, resolveErr := melodycontainer.FromResolver[*reporting.RequestReportTrail](t.Context(), requestScope, reporting.ServiceRequestReportTrail)
    if nil != resolveErr {
        t.Fatalf("resolve the trail: %v", resolveErr)
    }

    trail.Record("probe", repository.CatalogJournalActionCreated, "product", "prod-1")
    trail.Record("probe", repository.CatalogJournalActionDeleted, "product", "prod-2")

    if 0 != journalRows() {
        t.Fatalf("expected nothing journalled before the scope's close")
    }

    if closeErr := requestScope.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close the scope: %v", closeErr)
    }

    if 2 != journalRows() {
        t.Fatalf("expected the scope's close to journal the trail's two entries, got %d", journalRows())
    }
}
