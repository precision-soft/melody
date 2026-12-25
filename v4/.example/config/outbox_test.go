package config

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "reflect"
    "slices"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    outbox "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

type countingConnector struct {
    connects atomic.Int32
}

func (instance *countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
    instance.connects.Add(1)

    return nil, errors.New("this handle is never dialed")
}

func (instance *countingConnector) Driver() driver.Driver {
    return nil
}

type endedRuntimeResolver struct {
    melodycontainercontract.Resolver
    runtimeInstance melodycontainercontract.Runtime
}

func (instance endedRuntimeResolver) Runtime() melodycontainercontract.Runtime {
    return instance.runtimeInstance
}

func TestOutboxStoreFactory_EnsuresTheSchemaUnderTheResolvingRuntime(t *testing.T) {
    connector := &countingConnector{}
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        return bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), nil
    }, melodycontainer.RegisterOptions{Closer: registryOwnedDatabaseCloser})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})

    if _, resolveErr := melodycontainer.FromResolver[*bun.DB](t.Context(), containerInstance, serviceDatabase); nil != resolveErr {
        t.Fatalf("resolve the database: %v", resolveErr)
    }
    dialledAtConstruction := connector.connects.Load()

    endedContext, cancel := context.WithCancel(context.Background())
    cancel()

    _, factoryErr := moduleInstance.outboxStoreFactory(endedRuntimeResolver{
        Resolver:        containerInstance,
        runtimeInstance: melodyruntime.NewRun(endedContext, containerInstance.NewScope()),
    })
    if false == errors.Is(factoryErr, context.Canceled) {
        t.Fatalf("expected the ended resolving runtime answered, got %v", factoryErr)
    }

    if dialled := connector.connects.Load() - dialledAtConstruction; 0 != dialled {
        t.Fatalf("expected no ddl sent once the resolving runtime ended, dialled %d times", dialled)
    }
}

func TestOutboxModuleConfig_TheStoreIsBuiltAtBootAndEnsuresTheSchemaThere(t *testing.T) {
    connector := &countingConnector{}
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        return bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), nil
    }, melodycontainer.RegisterOptions{Closer: registryOwnedDatabaseCloser})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    outbox.NewModule(moduleInstance.outboxModuleConfig()).RegisterServices(containerRegistrar{Container: containerInstance})

    names, modes := builtAtBootNames(containerInstance)
    if false == slices.Contains(names, outbox.ServiceStore) || melodycontainer.BootFailureWarns != modes[outbox.ServiceStore] {
        t.Fatalf("expected the outbox store built at boot with the warning mode, got %v %v", names, modes)
    }

    if true == slices.Contains(names, outbox.ServiceRelay) {
        t.Fatalf("expected the relay built at its first use, got %v", names)
    }

    bootRuntime, finish := melodyruntime.NewBoot(t.Context(), containerInstance)
    defer func() {
        _ = finish()
    }()

    if _, buildErr := bootRuntime.Scope().Get(bootRuntime.Context(), outbox.ServiceStore); nil == buildErr {
        t.Fatal("expected the schema's failure answered at the boot build")
    }

    if 0 == connector.connects.Load() {
        t.Fatal("expected the schema ensured at the boot build")
    }
}

func TestProductDeletionNotice_ACommittedDeleteLeavesExactlyOneNoticeAndARolledBackOneNoneOnMySql(t *testing.T) {
    database := outboxSchemaTestDatabase(t)
    holdCatalogueLiveTestLock(t, database)

    const noticeTable = "product_deletion_notice_outbox"
    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS " + noticeTable).Exec(t.Context()); nil != dropErr {
        t.Fatalf("drop the notice table: %v", dropErr)
    }
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS " + noticeTable).Exec(context.Background()) })

    store := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{TableName: noticeTable})
    if schemaErr := store.EnsureSchema(outboxSchemaTestRuntime(t.Context())); nil != schemaErr {
        t.Fatalf("ensure the notice table: %v", schemaErr)
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        return database, nil
    }, melodycontainer.RegisterOptions{TypeRegistrationDisabled: true, Closer: registryOwnedDatabaseCloser})
    containerInstance.MustRegister(outbox.ServiceStore, func(resolver melodycontainercontract.Resolver) (*outbox.Store, error) {
        return store, nil
    }, melodycontainer.RegisterOptions{})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.catalogueWired = true
    registerOutageJudgingRegistry(t, containerInstance)
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})
    moduleInstance.registerCatalogSchemaService(containerRegistrar{Container: containerInstance})

    runtimeInstance := melodyruntime.NewRun(t.Context(), containerInstance.NewScope())
    storage := melodycontainer.MustFromResolver[*persistence.CatalogStorage](t.Context(), containerInstance, persistence.ServiceCatalogStorage)
    schema := melodycontainer.MustFromResolver[*persistence.CatalogSchema](t.Context(), containerInstance, persistence.ServiceCatalogSchema)
    productRepository, repositoryErr := repository.NewProductRepository(storage, schema)
    if nil != repositoryErr {
        t.Fatalf("build the product repository: %v", repositoryErr)
    }

    var categoryId, currencyId string
    if scanErr := database.NewRaw("SELECT (SELECT id FROM melody_example_v4_category ORDER BY id LIMIT 1), (SELECT id FROM melody_example_v4_currency ORDER BY id LIMIT 1)").Scan(t.Context(), &categoryId, &currencyId); nil != scanErr {
        t.Fatalf("read a category and a currency: %v", scanErr)
    }

    probeSuffix := time.Now().UnixNano()
    createProbe := func(id string) {
        t.Helper()

        now := time.Now().UTC().Truncate(time.Second)
        if createErr := productRepository.Create(runtimeInstance, entity.NewProduct(id, "Notice probe "+id, "Deleted by the notice test", categoryId, 1, currencyId, 1, now, now)); nil != createErr {
            t.Fatalf("create %s: %v", id, createErr)
        }
        t.Cleanup(func() { _, _ = database.NewRaw("DELETE FROM melody_example_v4_product WHERE id = ?", id).Exec(context.Background()) })
    }
    noticeCount := func(id string) int {
        t.Helper()

        count := 0
        if scanErr := database.NewRaw("SELECT COUNT(*) FROM "+noticeTable+" WHERE payload LIKE ?", "%\""+id+"\"%").Scan(t.Context(), &count); nil != scanErr {
            t.Fatalf("count the notices of %s: %v", id, scanErr)
        }

        return count
    }

    committedId := fmt.Sprintf("prod-notice-%d", probeSuffix)
    createProbe(committedId)

    requestId := fmt.Sprintf("notice-request-%d", probeSuffix)
    requestScope := containerInstance.NewScope()
    requestScope.MustOverrideProtectedInstance(melodyhttp.ServiceRequestContext, melodyhttp.NewRequestContext(requestId, time.Now()), melodycontainer.OverrideOptions{})
    requestRuntime := melodyruntime.NewRequest(t.Context(), requestScope)

    _, deleted, deleteErr := productRepository.DeleteById(requestRuntime, committedId)
    if nil != deleteErr || false == deleted {
        t.Fatalf("delete %s: deleted=%v err=%v", committedId, deleted, deleteErr)
    }
    if 1 != noticeCount(committedId) {
        t.Fatalf("expected exactly one notice of the committed delete, got %d", noticeCount(committedId))
    }

    headers := ""
    if scanErr := database.NewRaw("SELECT headers FROM "+noticeTable+" WHERE payload LIKE ?", "%\""+committedId+"\"%").Scan(t.Context(), &headers); nil != scanErr || false == strings.Contains(headers, `"`+outboxHeaderRequestId+`":"`+requestId+`"`) {
        t.Fatalf("expected the notice naming the request that deleted the product, got %q: %v", headers, scanErr)
    }

    rolledBackId := fmt.Sprintf("prod-notice-rollback-%d", probeSuffix)
    createProbe(rolledBackId)

    errRollBack := errors.New("the unit rolls back")
    unitErr := melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(unitRuntime melodycontainercontract.Runtime) error {
        if _, unitDeleted, unitDeleteErr := productRepository.DeleteById(unitRuntime, rolledBackId); nil != unitDeleteErr || false == unitDeleted {
            return fmt.Errorf("delete inside the unit: deleted=%v err=%v", unitDeleted, unitDeleteErr)
        }
        if 1 != noticeCountInside(t, unitRuntime, database, noticeTable, rolledBackId) {
            return errors.New("the unit does not read its own notice")
        }

        return errRollBack
    })
    if false == errors.Is(unitErr, errRollBack) {
        t.Fatalf("expected the unit rolled back by the test, got %v", unitErr)
    }

    if _, found, findErr := productRepository.FindById(runtimeInstance, rolledBackId); nil != findErr || false == found {
        t.Fatalf("expected the rolled back delete leaving %s, got found=%v err=%v", rolledBackId, found, findErr)
    }
    if 0 != noticeCount(rolledBackId) {
        t.Fatalf("expected no notice of the rolled back delete, got %d", noticeCount(rolledBackId))
    }
}

func noticeCountInside(t *testing.T, unitRuntime melodycontainercontract.Runtime, database *bun.DB, noticeTable string, id string) int {
    t.Helper()

    count := 0
    if scanErr := melodybunorm.Executor(unitRuntime, database).NewRaw("SELECT COUNT(*) FROM "+noticeTable+" WHERE payload LIKE ?", "%\""+id+"\"%").Scan(unitRuntime.Context(), &count); nil != scanErr {
        t.Fatalf("count the notices of %s inside the unit: %v", id, scanErr)
    }

    return count
}

func TestAccountWelcomeNotice_ACommittedCreationLeavesExactlyOneNoticeAndAFailedOrRolledBackOneNeitherOnMySql(t *testing.T) {
    database := outboxSchemaTestDatabase(t)
    holdCatalogueLiveTestLock(t, database)

    const noticeTable = "account_welcome_notice_outbox"
    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS " + noticeTable).Exec(t.Context()); nil != dropErr {
        t.Fatalf("drop the notice table: %v", dropErr)
    }
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS " + noticeTable).Exec(context.Background()) })

    store := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{TableName: noticeTable})
    if schemaErr := store.EnsureSchema(outboxSchemaTestRuntime(t.Context())); nil != schemaErr {
        t.Fatalf("ensure the notice table: %v", schemaErr)
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        return database, nil
    }, melodycontainer.RegisterOptions{TypeRegistrationDisabled: true, Closer: registryOwnedDatabaseCloser})
    containerInstance.MustRegister(outbox.ServiceStore, func(resolver melodycontainercontract.Resolver) (*outbox.Store, error) {
        return store, nil
    }, melodycontainer.RegisterOptions{})

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.catalogueWired = true
    registerOutageJudgingRegistry(t, containerInstance)
    moduleInstance.registerCatalogStorageService(containerRegistrar{Container: containerInstance})
    moduleInstance.registerCatalogSchemaService(containerRegistrar{Container: containerInstance})

    runtimeInstance := melodyruntime.NewRun(t.Context(), containerInstance.NewScope())
    storage := melodycontainer.MustFromResolver[*persistence.CatalogStorage](t.Context(), containerInstance, persistence.ServiceCatalogStorage)
    schema := melodycontainer.MustFromResolver[*persistence.CatalogSchema](t.Context(), containerInstance, persistence.ServiceCatalogSchema)
    userRepository, repositoryErr := repository.NewUserRepository(storage, schema)
    if nil != repositoryErr {
        t.Fatalf("build the user repository: %v", repositoryErr)
    }

    probeSuffix := time.Now().UnixNano()
    t.Cleanup(func() {
        _, _ = database.NewRaw("DELETE FROM melody_example_v4_user WHERE username LIKE ?", fmt.Sprintf("welcome-probe-%%-%d", probeSuffix)).Exec(context.Background())
    })
    accountCount := func(username string) int {
        t.Helper()

        count := 0
        if scanErr := database.NewRaw("SELECT COUNT(*) FROM melody_example_v4_user WHERE username = ?", username).Scan(t.Context(), &count); nil != scanErr {
            t.Fatalf("count the accounts named %s: %v", username, scanErr)
        }

        return count
    }
    noticeCount := func(userId string) int {
        t.Helper()

        count := 0
        if scanErr := database.NewRaw("SELECT COUNT(*) FROM "+noticeTable+" WHERE type_name = ? AND payload LIKE ?", messageBusWelcomeType, "%\""+userId+"\"%").Scan(t.Context(), &count); nil != scanErr {
            t.Fatalf("count the notices of %s: %v", userId, scanErr)
        }

        return count
    }

    committedName := fmt.Sprintf("welcome-probe-committed-%d", probeSuffix)
    requestId := fmt.Sprintf("welcome-request-%d", probeSuffix)
    requestScope := containerInstance.NewScope()
    requestScope.MustOverrideProtectedInstance(melodyhttp.ServiceRequestContext, melodyhttp.NewRequestContext(requestId, time.Now()), melodycontainer.OverrideOptions{})

    committed := entity.NewUser("", committedName, strings.ToUpper(committedName)+"@Example.Test", "digest", []string{entity.RoleUser})
    if createErr := userRepository.Create(melodyruntime.NewRequest(t.Context(), requestScope), committed); nil != createErr {
        t.Fatalf("create %s: %v", committedName, createErr)
    }
    if 1 != accountCount(committedName) || 1 != noticeCount(committed.Id) {
        t.Fatalf("expected the account and exactly one notice naming it, got %d accounts and %d notices", accountCount(committedName), noticeCount(committed.Id))
    }

    var typeName, payload, headers string
    if scanErr := database.NewRaw("SELECT type_name, payload, headers FROM "+noticeTable+" WHERE payload LIKE ?", "%\""+committed.Id+"\"%").Scan(t.Context(), &typeName, &payload, &headers); nil != scanErr {
        t.Fatalf("read the notice: %v", scanErr)
    }
    decoded, decodeErr := (&outboxNoticeCodec{}).Decode(typeName, []byte(payload))
    if nil != decodeErr || false == reflect.DeepEqual(message.WelcomeEmail{UserId: committed.Id}, decoded) || true == strings.Contains(payload, "@") {
        t.Fatalf("expected the notice to decode to the welcome mail of %s, got %#v: %v", committed.Id, decoded, decodeErr)
    }
    if false == strings.Contains(headers, `"`+outboxHeaderRequestId+`":"`+requestId+`"`) {
        t.Fatalf("expected the notice naming the request that created the account, got %q", headers)
    }

    rolledBackName := fmt.Sprintf("welcome-probe-rolled-back-%d", probeSuffix)
    rolledBack := entity.NewUser("", rolledBackName, rolledBackName+"@example.test", "digest", []string{entity.RoleUser})
    errRollBack := errors.New("the unit rolls back")
    unitErr := melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(unitRuntime melodycontainercontract.Runtime) error {
        if createErr := userRepository.Create(unitRuntime, rolledBack); nil != createErr {
            return fmt.Errorf("create inside the unit: %w", createErr)
        }
        if 1 != noticeCountInside(t, unitRuntime, database, noticeTable, rolledBack.Id) {
            return errors.New("the unit does not read its own notice")
        }

        return errRollBack
    })
    if false == errors.Is(unitErr, errRollBack) {
        t.Fatalf("expected the unit rolled back by the test, got %v", unitErr)
    }
    if 0 != accountCount(rolledBackName) || 0 != noticeCount(rolledBack.Id) {
        t.Fatalf("expected neither the account nor its notice after the rollback, got %d accounts and %d notices", accountCount(rolledBackName), noticeCount(rolledBack.Id))
    }

    failedName := fmt.Sprintf("welcome-probe-failed-%d", probeSuffix)
    missingStore := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{TableName: "account_welcome_notice_missing"})
    failingRepository, failingErr := repository.NewUserRepository(persistence.NewCatalogStorage(database).WithAccountWelcomeNotice(accountWelcomeNotice(func(melodycontainercontract.Runtime) (*outbox.Store, error) {
        return missingStore, nil
    })), schema)
    if nil != failingErr {
        t.Fatalf("build the failing repository: %v", failingErr)
    }
    if createErr := failingRepository.Create(runtimeInstance, entity.NewUser("", failedName, failedName+"@example.test", "digest", []string{entity.RoleUser})); nil == createErr {
        t.Fatal("expected the creation refused when its notice cannot be written")
    }
    if 0 != accountCount(failedName) {
        t.Fatalf("expected a creation whose notice failed after the insert to leave no account, got %d", accountCount(failedName))
    }
}

func TestOutboxNoticeCodec_TheWelcomeNoticeDecodesToTheWelcomeMessageTheHandlerAccepts(t *testing.T) {
    codec := &outboxNoticeCodec{}
    welcome := message.WelcomeEmail{UserId: "user-7"}

    typeName, payload, encodeErr := codec.Encode(welcome)
    if nil != encodeErr || messageBusWelcomeType != typeName {
        t.Fatalf("expected the welcome notice stored as %q, got %q: %v", messageBusWelcomeType, typeName, encodeErr)
    }

    decoded, decodeErr := codec.Decode(typeName, payload)
    if nil != decodeErr || false == reflect.DeepEqual(welcome, decoded) {
        t.Fatalf("expected the stored notice read back as the welcome message, got %#v: %v", decoded, decodeErr)
    }

    if noticeTypeName, _, noticeErr := codec.Encode(message.OutboxNotice{Reference: "prod-1", Text: "deleted"}); nil != noticeErr || outboxNoticeType != noticeTypeName {
        t.Fatalf("expected the product notice kept under %q, got %q: %v", outboxNoticeType, noticeTypeName, noticeErr)
    }

    if _, unknownErr := codec.Decode("welcome_email_v0", payload); nil == unknownErr {
        t.Fatal("expected an unknown type refused")
    }
}

type recordingMessageTransport struct {
    sent   []melodymessagebuscontract.Envelope
    closed int
}

func (instance *recordingMessageTransport) Send(runtimeInstance melodycontainercontract.Runtime, envelope melodymessagebuscontract.Envelope) error {
    instance.sent = append(instance.sent, envelope)

    return nil
}

func (instance *recordingMessageTransport) Receive(runtimeInstance melodycontainercontract.Runtime) (melodymessagebuscontract.Subscription, error) {
    return nil, nil
}

func (instance *recordingMessageTransport) Ack(runtimeInstance melodycontainercontract.Runtime, envelope melodymessagebuscontract.Envelope) error {
    return nil
}

func (instance *recordingMessageTransport) Nack(runtimeInstance melodycontainercontract.Runtime, envelope melodymessagebuscontract.Envelope, options melodymessagebuscontract.NackOptions) error {
    return nil
}

func (instance *recordingMessageTransport) CloseWithContext(closeContext context.Context) error {
    instance.closed++

    return nil
}

func TestOutboxRoutingTransport_PublishesTheWelcomeMailToTheBusQueueAndEveryOtherNoticeToItsOwn(t *testing.T) {
    notice := &recordingMessageTransport{}
    welcome := &recordingMessageTransport{}
    transport := &outboxRoutingTransport{notice: notice, welcome: welcome}
    runtimeInstance := melodyruntime.NewRun(t.Context(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(message.WelcomeEmail{UserId: "user-7"}, nil)); nil != sendErr {
        t.Fatalf("send the welcome mail: %v", sendErr)
    }
    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(message.OutboxNotice{Reference: "prod-1"}, nil)); nil != sendErr {
        t.Fatalf("send the product notice: %v", sendErr)
    }

    if 1 != len(welcome.sent) || 1 != len(notice.sent) {
        t.Fatalf("expected one message on each queue, got %d welcome and %d notices", len(welcome.sent), len(notice.sent))
    }
    if _, isWelcome := welcome.sent[0].Message().(message.WelcomeEmail); false == isWelcome {
        t.Fatalf("expected the welcome mail on the bus queue, got %#v", welcome.sent[0].Message())
    }

    if _, receiveErr := transport.Receive(runtimeInstance); nil == receiveErr {
        t.Fatal("expected the publishing transport to refuse a subscription")
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr || 1 != notice.closed || 1 != welcome.closed {
        t.Fatalf("expected both transports closed once, got %d and %d: %v", notice.closed, welcome.closed, closeErr)
    }
}
