package report

import (
    "context"
    "database/sql"
    "encoding/json"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/reporting"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

func historyRequest(t *testing.T, target string) melodyhttpcontract.Request {
    t.Helper()

    return melodyhttp.NewRequest(
        httptest.NewRequest(nethttp.MethodGet, target, nil),
        nil,
        melodyhttp.RequestConfig{
            RouteParameters: map[string]string{},
            RequestContext:  melodyhttp.NewRequestContext("history-door-test", time.Unix(0, 0).UTC()),
        },
    )
}

func TestHistoryLimitOf_AnswersTheDefaultWhenTheCallerAskedForNoLimit(t *testing.T) {
    for _, target := range []string{
        "/reports/api/history/",
        "/reports/api/history/?limit=",
        "/reports/api/history/?other=5",
    } {
        limit, limitErr := historyLimitOf(historyRequest(t, target), 25)
        if nil != limitErr {
            t.Fatalf("%s: %v", target, limitErr)
        }

        if 25 != limit {
            t.Fatalf("%s: expected the page size 25, got %d", target, limit)
        }
    }
}

func TestHistoryLimitOf_ReadsTheCallersLimit(t *testing.T) {
    limit, limitErr := historyLimitOf(historyRequest(t, "/reports/api/history/?limit=3"), 25)
    if nil != limitErr {
        t.Fatalf("limit: %v", limitErr)
    }

    if 3 != limit {
        t.Fatalf("expected 3, got %d", limit)
    }
}

func TestHistoryLimitOf_RefusesALimitItCannotServe(t *testing.T) {
    for _, target := range []string{
        "/reports/api/history/?limit=abc",
        "/reports/api/history/?limit=0",
        "/reports/api/history/?limit=-3",
        "/reports/api/history/?limit=1.5",
    } {
        _, limitErr := historyLimitOf(historyRequest(t, target), 25)
        if nil == limitErr {
            t.Fatalf("%s: expected a refusal", target)
        }

        if errInvalidLimit != limitErr {
            t.Fatalf("%s: expected the door's one refusal, got %v", target, limitErr)
        }
    }
}

func TestHistoryLimitOf_CapsWhatACallerCanAskFor(t *testing.T) {
    limit, limitErr := historyLimitOf(historyRequest(t, "/reports/api/history/?limit=9999"), 500)
    if nil != limitErr {
        t.Fatalf("limit: %v", limitErr)
    }

    if historyMaximumLimit != limit {
        t.Fatalf("expected the ceiling %d, got %d", historyMaximumLimit, limit)
    }
}

func TestHistoryLimitOf_TakesTheFirstValueOfARepeatedKey(t *testing.T) {
    limit, limitErr := historyLimitOf(historyRequest(t, "/reports/api/history/?limit=2&limit=3"), 25)
    if nil != limitErr {
        t.Fatalf("limit: %v", limitErr)
    }

    if 2 != limit {
        t.Fatalf("expected the first value of the repeated key, got %d", limit)
    }
}

func TestApiHistoryHandler_RendersAnArchiveFailureThroughThePresenter(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    request := melodyhttp.NewRequest(
        httptest.NewRequest(nethttp.MethodGet, "/reports/api/history/", nil),
        runtimeInstance,
        melodyhttp.RequestConfig{
            RouteParameters: map[string]string{},
            RequestContext:  melodyhttp.NewRequestContext("history-door-test", time.Unix(0, 0).UTC()),
        },
    )

    response, handlerErr := ApiHistoryHandler()(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr {
        t.Fatalf("the archive's failure was returned for the kernel to render, not answered through the presenter: %v", handlerErr)
    }

    if nil == response || nethttp.StatusInternalServerError != response.StatusCode() {
        t.Fatalf("expected the presenter's 500, got %v", response)
    }

    body, _ := io.ReadAll(response.BodyReader())
    if false == strings.Contains(string(body), `"success":false`) || false == strings.Contains(string(body), "the reading archive is unavailable") {
        t.Fatalf("expected the application's envelope, got %s", body)
    }
}

func historyDoorOver(t *testing.T, cacheInstance melodycachecontract.Cache) map[string]any {
    t.Helper()

    response := historyDoorResponse(t, cacheInstance, persistence.NewArchiveStorage(nil))
    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the history answered, got %v", response)
    }

    body, _ := io.ReadAll(response.BodyReader())
    envelope := map[string]any{}
    if decodeErr := json.Unmarshal(body, &envelope); nil != decodeErr {
        t.Fatalf("decode %s: %v", body, decodeErr)
    }

    data, _ := envelope["payload"].(map[string]any)
    current, _ := data["current"].(map[string]any)
    if nil == current {
        t.Fatalf("expected the current reading beside the archive, got %s", body)
    }

    return current
}

func historyDoorResponse(t *testing.T, cacheInstance melodycachecontract.Cache, archiveStorage *persistence.ArchiveStorage) melodyhttpcontract.Response {
    t.Helper()

    clockInstance := melodyclock.NewFrozenClock(time.Date(2026, time.October, 6, 10, 30, 0, 0, time.UTC))
    catalogStorage := persistence.NewCatalogStorage(nil)

    productRepository, productRepositoryErr := repository.NewProductRepository(catalogStorage, &persistence.CatalogSchema{})
    if nil != productRepositoryErr {
        t.Fatalf("product repository: %v", productRepositoryErr)
    }

    journalRepository, journalRepositoryErr := repository.NewCatalogJournalRepository(catalogStorage, &persistence.CatalogSchema{})
    if nil != journalRepositoryErr {
        t.Fatalf("journal repository: %v", journalRepositoryErr)
    }

    reportService, buildErr := reporting.NewCatalogReportService(
        reporting.NewReportFormatter(),
        service.NewProductService(productRepository, nil, nil, cacheInstance, cacheInstance, nil, clockInstance, time.Hour),
        journalRepository,
        cacheInstance,
        clockInstance,
        "catalog",
        10,
        time.Minute,
    )
    if nil != buildErr {
        t.Fatalf("report service: %v", buildErr)
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegisterType(containerInstance, func(resolver melodycontainercontract.Resolver) (*reporting.CatalogReportService, error) {
        return reportService, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, repository.ServiceCatalogReadingRepository, func(resolver melodycontainercontract.Resolver) (repository.CatalogReadingRepository, error) {
        return repository.NewCatalogReadingRepository(archiveStorage)
    }, melodycontainer.RegisterOptions{})
    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodGet, "/reports/api/history/", nil), runtimeInstance, melodyhttp.RequestConfig{RouteParameters: map[string]string{}, RequestContext: melodyhttp.NewRequestContext("history-current-test", time.Unix(0, 0).UTC())})

    response, handlerErr := ApiHistoryHandler()(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr || nil == response {
        t.Fatalf("expected the door to answer, got %v (%v)", response, handlerErr)
    }

    return response
}

func TestApiHistoryHandler_AnswersAnArchiveThatDoesNotAnswer503WithRetryAfter(t *testing.T) {
    cacheInstance := melodycache.NewManager(melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{MaxItems: melodybound.Of(16), CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()}), examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = cacheInstance.CloseWithContext(context.Background()) })

    archiveDatabase := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithAddr("127.0.0.1:1"), pgdriver.WithInsecure(true), pgdriver.WithUser("example"), pgdriver.WithDatabase("archive"))), pgdialect.New())
    t.Cleanup(func() { _ = archiveDatabase.Close() })

    registry, registryErr := melodybunorm.NewManagerRegistry(
        []melodybunorm.ProviderDefinition{{Name: "archive", Provider: melodypgsql.NewProvider(melodypgsql.ProviderConfig{}), Parameters: melodybunorm.ConnectionParameters{Host: "127.0.0.1", Port: "1", Database: "archive", User: "example"}, IsDefault: true}},
        melodybunorm.ManagerRegistryConfig{Logger: melodylogging.NewNopLogger()},
    )
    if nil != registryErr {
        t.Fatalf("build the registry: %v", registryErr)
    }

    archiveStorage := persistence.NewArchiveStorage(archiveDatabase).WithOutageMarking(func(failure error) error {
        return registry.MarkOutage("archive", failure)
    })

    response := historyDoorResponse(t, cacheInstance, archiveStorage)
    if nethttp.StatusServiceUnavailable != response.StatusCode() || "" == response.Headers().Get("Retry-After") {
        t.Fatalf("expected 503 with Retry-After for an archive that refuses the dial, got %d %q", response.StatusCode(), response.Headers().Get("Retry-After"))
    }
}

func TestApiHistoryHandler_ServesTheCachedReadingAsTheCurrentOne(t *testing.T) {
    cacheInstance := melodycache.NewManager(melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{MaxItems: melodybound.Of(16), CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()}), examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = cacheInstance.CloseWithContext(context.Background()) })

    if setErr := cacheInstance.Set(exampleTestRuntime(), "catalog.reading", "products=7 journal=3 recorded_at=2026-10-06T10:00:00Z", melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("prime the reading: %v", setErr)
    }

    current := historyDoorOver(t, cacheInstance)
    if true != current["fromCache"] || "2026-10-06T10:00:00Z" != current["takenAt"] || false == strings.Contains(current["payload"].(string), "products=7") {
        t.Fatalf("expected the schedule's cached reading served, got %v", current)
    }
}

func TestApiHistoryHandler_TakesTheCurrentReadingOnAColdCache(t *testing.T) {
    cacheInstance := melodycache.NewManager(melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{MaxItems: melodybound.Of(16), CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()}), examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = cacheInstance.CloseWithContext(context.Background()) })

    current := historyDoorOver(t, cacheInstance)
    if false != current["fromCache"] || "2026-10-06T10:30:00Z" != current["takenAt"] {
        t.Fatalf("expected a reading taken now on the cold cache, got %v", current)
    }

    if held, _ := cacheInstance.Has(exampleTestRuntime(), "catalog.reading"); false == held {
        t.Fatalf("expected the reading taken on the cold cache left there for the next caller")
    }
}

func TestHistoryLimitOf_ThePageSizeIsBoundedByTheDoorsCap(t *testing.T) {
    if limit, _ := historyLimitOf(historyRequest(t, "/reports/api/history/"), 500); historyMaximumLimit != limit {
        t.Fatalf("expected a page size above the cap answered as the cap, got %d", limit)
    }
}

func TestHistoryLimitOf_ThePageSizeCapsWhatACallerAsksFor(t *testing.T) {
    if limit, _ := historyLimitOf(historyRequest(t, "/reports/api/history/?limit=40"), 25); 25 != limit {
        t.Fatalf("expected a request above the page size capped at it, got %d", limit)
    }

    if limit, _ := historyLimitOf(historyRequest(t, "/reports/api/history/?limit=7"), 25); 7 != limit {
        t.Fatalf("expected a request under the page size kept, got %d", limit)
    }
}
