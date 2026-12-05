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

/* CatalogJournalService records what happened to the nomenclature and who did it. Its repository always records, in rows with a database and inside the process without one, so no caller asks whether recording worked. */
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

/* Record writes one entry, stamped by the injected clock and attributed to whoever the request was authenticated as. */
func (instance *CatalogJournalService) Record(
    runtimeInstance melodycontainercontract.Runtime,
    action string,
    subject string,
    subjectId string,
) error {
    _, appendErr := instance.journalRepository.Append(
        runtimeInstance.Context(),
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

/* CatalogJournalActorProcessPrefix prefixes the process id of a console run named as the actor of a change */
const CatalogJournalActorProcessPrefix = "process:"

/* ActorFromRuntime names whoever is behind the change: the signed-in user; a console run, as process:<id>, the identifier its journal records carry, so the audit trail says which run granted a role; and an unauthenticated request or a run with no process context, as the system rather than an empty actor. */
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

/* WriteContext is the context a change to the nomenclature is made under, carrying who makes it, so a repository that receives a context rather than a runtime can still name a person in the audit trail. The actor travels as a plain string under a key the persistence package owns, which keeps the ORM's actor helper out of the service layer. */
func WriteContext(runtimeInstance melodycontainercontract.Runtime) context.Context {
    return persistence.WithActor(runtimeInstance.Context(), ActorFromRuntime(runtimeInstance))
}

/* WriteRuntime is the runtime a transactional write to the nomenclature runs under, its context the WriteContext */
func WriteRuntime(runtimeInstance melodycontainercontract.Runtime) melodycontainercontract.Runtime {
    return melodyruntime.WithContext(runtimeInstance, WriteContext(runtimeInstance))
}
