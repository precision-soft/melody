package service

import (
    "context"
    "strings"

    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    melodyapplication "github.com/precision-soft/melody/v4/application"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

const (
    ServiceCatalogJournalService = "service.example.catalog_journal_service"

    CatalogJournalSubjectProduct  = "product"
    CatalogJournalSubjectCategory = "category"
    CatalogJournalSubjectCurrency = "currency"
    CatalogJournalSubjectUser     = "user"
)

type CatalogJournalService struct {
    journalRepository repository.CatalogJournalRepository
    clock             melodyclockcontract.Clock
}

//melody:service ServiceCatalogJournalService
func NewCatalogJournalService(
    journalRepository repository.CatalogJournalRepository,
    clockInstance melodyclockcontract.Clock,
) *CatalogJournalService {
    return &CatalogJournalService{
        journalRepository: journalRepository,
        clock:             clockInstance,
    }
}

func (instance *CatalogJournalService) Record(
    runtimeInstance melodycontainercontract.Runtime,
    action string,
    subject string,
    subjectId string,
) error {
    _, appendErr := instance.journalRepository.Append(
        runtimeInstance,
        &repository.CatalogJournalEntry{
            Actor:      ActorFromRuntime(runtimeInstance),
            Action:     action,
            Subject:    subject,
            SubjectId:  subjectId,
            RecordedAt: instance.clock.Now().UTC(),
        },
    )

    return appendErr
}

const CatalogJournalActorProcessPrefix = "process:"

func ActorFromRuntime(runtimeInstance melodycontainercontract.Runtime) string {
    token, found := examplesecurity.TokenFromRuntime(runtimeInstance)
    if true == found && true == token.IsAuthenticated() {
        identifier := strings.TrimSpace(token.UserIdentifier())
        if "" != identifier {
            return identifier
        }
    }

    if processContext, processContextErr := melodyapplication.ProcessContextFromRuntime(runtimeInstance); nil == processContextErr && nil != processContext {
        return CatalogJournalActorProcessPrefix + processContext.ProcessId()
    }

    return repository.CatalogJournalActorSystem
}

func MustGetCatalogJournalService(ctx context.Context, resolver melodycontainercontract.Resolver) *CatalogJournalService {
    return melodycontainer.MustFromResolver[*CatalogJournalService](ctx, resolver, ServiceCatalogJournalService)
}

func WriteContext(runtimeInstance melodycontainercontract.Runtime) context.Context {
    return persistence.WithActor(runtimeInstance.Context(), ActorFromRuntime(runtimeInstance))
}

func WriteRuntime(runtimeInstance melodycontainercontract.Runtime) melodycontainercontract.Runtime {
    return melodyruntime.WithContext(runtimeInstance, WriteContext(runtimeInstance))
}
