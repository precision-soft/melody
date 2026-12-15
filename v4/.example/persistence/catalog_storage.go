package persistence

import (
    "context"
    "errors"

    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    bun "github.com/uptrace/bun"
)

const (
    ServiceCatalogStorage = "service.example.catalog_storage"

    /* every catalogue repository takes it, so the first use after an outage prepares the catalogue */
    ServiceCatalogSchema = "service.example.catalog_schema"

    /* per major, so applications sharing one database keep separate histories */
    AuditTable = "melody_example_v4_audit"

    AuditEntityProduct  = "product"
    AuditEntityUser     = "user"
    AuditEntityCategory = "category"
    AuditEntityCurrency = "currency"

    /* AuditEntityTwoFactorEnrollment records who enrolled, replaced or removed an account's second factor and each redeemed recovery code, never the secret or a code: a delete carries no before image */
    AuditEntityTwoFactorEnrollment = "two_factor_enrollment"
)

/* a key of this package's own, so the service sets the actor without importing an ORM integration */
type actorContextKey struct{}

func WithActor(ctx context.Context, actor string) context.Context {
    return context.WithValue(ctx, actorContextKey{}, actor)
}

func ActorFromContext(ctx context.Context) string {
    actor, ok := ctx.Value(actorContextKey{}).(string)
    if false == ok {
        return ""
    }

    return actor
}

/* called before the delete's unit opens, so no resolution or schema statement runs while the unit holds the row */
type ProductDeletionNotice func(runtimeInstance melodycontainercontract.Runtime) (ProductDeletionNoticeWriter, error)

/* runs inside the delete's unit of work; an error rolls the delete back */
type ProductDeletionNoticeWriter func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, productId string, productName string) error

/* called before the account creation's unit opens, as the product deletion notice is */
type AccountWelcomeNotice func(runtimeInstance melodycontainercontract.Runtime) (AccountWelcomeNoticeWriter, error)

/* runs inside the account creation's unit of work, after the account's row; an error rolls the creation back */
type AccountWelcomeNoticeWriter func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, userId string) error

/* always registered, so one generated provider serves an application with and without a database */
type CatalogStorage struct {
    database                *bun.DB
    location                string
    auditRegistry           *melodyaudit.Registry
    tracker                 *melodyaudit.Tracker
    recorder                *melodyaudit.Recorder
    productDeletionNotice   ProductDeletionNotice
    accountWelcomeNotice    AccountWelcomeNotice
    outageMarking           func(error) error
    seedsAccounts           bool
    /* the zero value seeds, so a handle nobody marked starts from the example's nomenclature */
    withoutNomenclatureSeed bool
}

func NewCatalogStorage(database *bun.DB) *CatalogStorage {
    return NewCatalogStorageAt(database, "")
}

/* the location lets a destructive command name the database it reaches */
func NewCatalogStorageAt(database *bun.DB, location string) *CatalogStorage {
    if nil == database {
        return &CatalogStorage{}
    }

    /* updated_at is carried by the entry's own timestamp, so it is not recorded as a change */
    registry := melodyaudit.NewRegistry(melodyaudit.RegistryConfig{DefaultTable: AuditTable, GlobalIgnoredFields: []string{"updated_at"}}).
        /* the version moves on every write as the optimistic lock's counter, so it is not recorded as a change */
        Register(AuditEntityProduct, melodyaudit.EntityOptions{IgnoredFields: []string{"version"}}).
        /* a deleted account's roles stay answerable after the fact */
        Register(AuditEntityUser, melodyaudit.EntityOptions{CaptureDeleteBeforeImage: true}).
        Register(AuditEntityTwoFactorEnrollment, melodyaudit.EntityOptions{}).
        /* a deleted category's or currency's name stays answerable after the fact */
        Register(AuditEntityCategory, melodyaudit.EntityOptions{CaptureDeleteBeforeImage: true}).
        Register(AuditEntityCurrency, melodyaudit.EntityOptions{CaptureDeleteBeforeImage: true})

    recorder := melodyaudit.NewRecorder(melodyaudit.NewBunStorage(database), melodyaudit.RecorderConfig{Registry: registry})

    return &CatalogStorage{
        database:      database,
        location:      location,
        auditRegistry: registry,
        tracker:       melodyaudit.NewTracker(database, recorder),
        recorder:      recorder,
    }
}

/* development only: anywhere else the seeded accounts are a door anyone who read the README walks through */
func (instance *CatalogStorage) WithAccountSeed() *CatalogStorage {
    instance.seedsAccounts = true

    return instance
}

func (instance *CatalogStorage) SeedsAccounts() bool {
    return instance.seedsAccounts
}

/* unlike the accounts the nomenclature opens no door, so it seeds everywhere unless marked */
func (instance *CatalogStorage) WithoutNomenclatureSeed() *CatalogStorage {
    instance.withoutNomenclatureSeed = true

    return instance
}

func (instance *CatalogStorage) SeedsNomenclature() bool {
    return false == instance.withoutNomenclatureSeed
}

func (instance *CatalogStorage) WithProductDeletionNotice(notice ProductDeletionNotice) *CatalogStorage {
    instance.productDeletionNotice = notice

    return instance
}

func (instance *CatalogStorage) ProductDeletionNotice() ProductDeletionNotice {
    return instance.productDeletionNotice
}

/* WithOutageMarking takes the judge of the catalogue's failures, the bunorm registry's MarkOutage over the catalogue's connection */
func (instance *CatalogStorage) WithOutageMarking(mark func(error) error) *CatalogStorage {
    instance.outageMarking = mark

    return instance
}

/* MarkOutage answers the failure marked as an infrastructure failure when it says the catalogue does not answer, and as it was without a judge */
func (instance *CatalogStorage) MarkOutage(failure error) error {
    if nil == instance.outageMarking {
        return failure
    }

    return instance.outageMarking(failure)
}

func (instance *CatalogStorage) WithAccountWelcomeNotice(notice AccountWelcomeNotice) *CatalogStorage {
    instance.accountWelcomeNotice = notice

    return instance
}

func (instance *CatalogStorage) AccountWelcomeNotice() AccountWelcomeNotice {
    return instance.accountWelcomeNotice
}

func (instance *CatalogStorage) Database() *bun.DB {
    return instance.database
}

func (instance *CatalogStorage) IsPersistent() bool {
    return nil != instance.database
}

func (instance *CatalogStorage) Location() string {
    return instance.location
}

func (instance *CatalogStorage) Recorder() *melodyaudit.Recorder {
    return instance.recorder
}

/* RecordTwoFactorRemoval writes the audit entry of a removed second factor under the actor, in the transaction the runtime carries */
func (instance *CatalogStorage) RecordTwoFactorRemoval(runtimeInstance melodycontainercontract.Runtime, actor string, userId string) error {
    if nil == instance.recorder {
        return errors.New("the catalogue has no audit trail to record the removal of a second factor in")
    }

    return instance.recorder.RecordDelete(withAuditActor(runtimeInstance, actor), AuditEntityTwoFactorEnrollment, userId, nil, melodyaudit.RecordOptions{})
}

/* twoFactorChange is the audit image of a second-factor change: what happened, never a secret or a code */
type twoFactorChange struct {
    Change string `bun:"change"`
}

/* RecordTwoFactorChange writes the audit entry of a confirmed enrollment, an insert when the account had no factor, or of a replaced factor or a redeemed recovery code, an update, in the transaction the runtime carries */
func (instance *CatalogStorage) RecordTwoFactorChange(runtimeInstance melodycontainercontract.Runtime, actor string, userId string, change string, created bool) error {
    if nil == instance.recorder {
        return errors.New("the catalogue has no audit trail to record a second-factor change in")
    }

    actorRuntime := withAuditActor(runtimeInstance, actor)
    if true == created {
        return instance.recorder.RecordInsert(actorRuntime, AuditEntityTwoFactorEnrollment, userId, &twoFactorChange{Change: change}, melodyaudit.RecordOptions{})
    }

    return instance.recorder.RecordUpdate(actorRuntime, AuditEntityTwoFactorEnrollment, userId, &twoFactorChange{}, &twoFactorChange{Change: change}, melodyaudit.RecordOptions{})
}

func withAuditActor(runtimeInstance melodycontainercontract.Runtime, actor string) melodycontainercontract.Runtime {
    return melodyruntime.WithContext(runtimeInstance, melodyaudit.WithActor(runtimeInstance.Context(), actor))
}

func (instance *CatalogStorage) Tracker() *melodyaudit.Tracker {
    return instance.tracker
}

type CatalogSchema struct{}

/* the trail's tables sit outside the migration set: the audit registry opens its schema through its own module */
func (instance *CatalogStorage) EnsureAuditSchema(runtimeInstance melodycontainercontract.Runtime) error {
    if nil == instance.auditRegistry {
        return nil
    }

    return instance.auditRegistry.EnsureSchema(runtimeInstance, instance.database)
}
