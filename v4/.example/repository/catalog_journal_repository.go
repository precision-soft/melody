package repository

import (
    "context"
    "time"

    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

const (
    ServiceCatalogJournalRepository = "service.example.catalog_journal_repository"

    CatalogJournalActionCreated = "created"
    CatalogJournalActionUpdated = "updated"
    CatalogJournalActionDeleted = "deleted"

    CatalogJournalActorSystem = "system"
)

type CatalogJournalEntry struct {
    Id         int64
    RequestId  string
    Actor      string
    Action     string
    Subject    string
    SubjectId  string
    RecordedAt time.Time
}

type CatalogJournalRepository interface {
    Append(runtimeInstance melodycontainercontract.Runtime, entry *CatalogJournalEntry) (*CatalogJournalEntry, error)

    AppendBatch(runtimeInstance melodycontainercontract.Runtime, entryList []*CatalogJournalEntry) error

    Latest(runtimeInstance melodycontainercontract.Runtime, limit int) ([]*CatalogJournalEntry, error)

    Count(runtimeInstance melodycontainercontract.Runtime) (int, error)
}

func MustGetCatalogJournalRepository(ctx context.Context, resolver melodycontainercontract.Resolver) CatalogJournalRepository {
    return melodycontainer.MustFromResolver[CatalogJournalRepository](ctx, resolver, ServiceCatalogJournalRepository)
}

//melody:service ServiceCatalogJournalRepository
func NewCatalogJournalRepository(storage *persistence.CatalogStorage, catalogSchema *persistence.CatalogSchema) (CatalogJournalRepository, error) {
    if false == storage.IsPersistent() {
        return newInMemoryCatalogJournalRepository(), nil
    }

    return newBunCatalogJournalRepository(storage.Database(), storage.MarkOutage), nil
}
