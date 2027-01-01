package config

import (
    "context"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodyrueidiscache "github.com/precision-soft/melody/integrations/rueidis/v4/cache"
    "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/generated"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/reporting"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    examplevalidation "github.com/precision-soft/melody/v4/.example/validation"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodymailer "github.com/precision-soft/melody/v4/mailer"
    melodymailercontract "github.com/precision-soft/melody/v4/mailer/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodysession "github.com/precision-soft/melody/v4/session"
    melodysessioncontract "github.com/precision-soft/melody/v4/session/contract"
    melodytranslation "github.com/precision-soft/melody/v4/translation"
    melodytranslationcontract "github.com/precision-soft/melody/v4/translation/contract"
    melodyvalidation "github.com/precision-soft/melody/v4/validation"
    bun "github.com/uptrace/bun"
)

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    if true == instance.catalogueWired {
        instance.registerOutboxTransportService(registrar)
    }

    registrar.RegisterService(
        melodyvalidation.ServiceValidator,
        func(resolver melodycontainercontract.Resolver) (*melodyvalidation.Validator, error) {
            return examplevalidation.NewValidator(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    instance.registerCatalogStorageService(registrar)
    instance.registerCatalogSchemaService(registrar)
    instance.registerArchiveStorageService(registrar)
    registerCatalogJournalSourceService(registrar)
    repository.RegisterSeeders(registrar)

    instance.registerRatesHttpClientService(registrar)
    instance.registerReportExportHttpClientService(registrar)

    instance.registerServerSentEventHubService(registrar)

    instance.registerInternalAuthSignerService(registrar)

    instance.registerSessionStorage(registrar)

    instance.registerRedisServices(registrar)

    if false == instance.redisConfigured() {
        opaqueTokenStore := instance.opaqueTokenStore

        registrar.RegisterService(
            melodyrueidis.ServiceTokenStore,
            func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.RevocableTokenStore, error) {
                return opaqueTokenStore, nil
            },
            melodycontainer.RegisterOptions{},
        )
    }

    registrar.RegisterService(
        melodycache.ServiceCacheSerializer,
        func(resolver melodycontainercontract.Resolver) (melodycachecontract.Serializer, error) {
            return cache.NewGobSerializer(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    registerNamespacedCaches(registrar)
    instance.registerStoreCaches(registrar)

    instance.registerMessageBusServices(registrar)

    melodymessagebus.RegisterTransports(
        registrar,
        map[string]melodymessagebuscontract.Transport{
            messageBusTransportAsync: instance.messageBusTransport,
        },
    )

    registrar.RegisterService(
        melodytranslation.ServiceTranslator,
        func(resolver melodycontainercontract.Resolver) (melodytranslationcontract.Translator, error) {
            return instance.translator, nil
        },
        melodycontainer.RegisterOptions{},
    )

    registrar.RegisterService(
        melodymailer.ServiceMailer,
        func(resolver melodycontainercontract.Resolver) (melodymailercontract.Mailer, error) {
            return instance.mailer, nil
        },
        melodycontainer.RegisterOptions{},
    )

    registrar.RegisterService(
        melodyopenapi.ServiceOpenApiRegistry,
        func(resolver melodycontainercontract.Resolver) (*melodyopenapi.Registry, error) {
            return instance.openApiRegistry, nil
        },
        melodycontainer.RegisterOptions{},
    )

    registrar.RegisterService(
        melodyopenapi.ServiceOpenApiInfo,
        func(resolver melodycontainercontract.Resolver) (melodyopenapi.Info, error) {
            return instance.openApiDocumentInfo(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    instance.registerStorageServices(registrar)
    instance.registerLockerService(registrar)
    instance.registerArchiveLockerService(registrar)
    instance.registerDatabaseServices(registrar)
    instance.registerTwoFactorStoreService(registrar)

    generated.RegisterGeneratedServices(registrar)
}

var _ melodyapplicationcontract.ServiceModule = (*Module)(nil)

func (instance *Module) registerServerSentEventHubService(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        subscriber.ServiceCatalogNotificationHub,
        instance.newServerSentEventHub,
        melodycontainer.RegisterOptions{BuiltAtBoot: true, BootFailure: melodycontainer.BootFailureFailsBoot},
    )
}

func (instance *Module) registerMessageBusServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        melodymessagebus.ServiceBus,
        func(resolver melodycontainercontract.Resolver) (melodymessagebuscontract.Bus, error) {
            return instance.messageBusDispatch, nil
        },
        melodycontainer.RegisterOptions{},
    )

    registrar.RegisterService(
        melodymessagebus.ServiceConsumeBus,
        func(resolver melodycontainercontract.Resolver) (melodymessagebuscontract.Bus, error) {
            return instance.messageBusConsume, nil
        },
        /* the dispatch bus already claims the contract.Bus type, so the consume bus is registered by name only */
        melodycontainer.RegisterOptions{TypeRegistrationDisabled: true},
    )
}

const (
    sessionStorageMemory = "memory"
    sessionStorageFile   = "file"
    sessionStorageRedis  = "redis"
)

func (instance *Module) sessionStorageKind() string {
    kind := instance.parameterValue(parameterSessionStorage)

    requires := ""
    switch kind {
    case sessionStorageFile:
        if "" == instance.parameterValue(parameterSessionFile) {
            requires = environmentKeySessionFile
        }
    case sessionStorageRedis:
        if false == instance.redisConfigured() {
            requires = environmentKeyRedisAddress
        }
    }

    if "" != requires {
        melodyexception.Panic(melodyexception.NewError(
            "the session storage has nothing to run on",
            map[string]any{"key": environmentKeySessionStorage, "value": kind, "requires": requires},
            nil,
        ))
    }

    return kind
}

func (instance *Module) redisSessionStorageConfig() *melodyrueidis.SessionStorageConfig {
    if sessionStorageRedis != instance.sessionStorageKind() {
        return nil
    }

    return &melodyrueidis.SessionStorageConfig{SupportedFormatVersions: instance.configuration.Kernel().SupportedFormatVersions()}
}

/* the redis storage is registered by the rueidis module's session role, not here */
func (instance *Module) registerSessionStorage(registrar melodyapplicationcontract.ServiceRegistrar) {
    if sessionStorageFile != instance.sessionStorageKind() {
        return
    }

    sessionFilePath := melodyconfig.AnchorPath(instance.parameterValue(parameterSessionFile), instance.configuration.Kernel().ProjectDirectory())

    registrar.RegisterService(
        melodysession.ServiceSessionStorage,
        func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Storage, error) {
            logger, loggerErr := melodylogging.LoggerFromResolver(resolver.Runtime().Context(), resolver)
            if nil != loggerErr {
                return nil, loggerErr
            }

            return melodysession.NewFileStorage(sessionFilePath, melodysession.FileStorageConfig{Logger: logger, SupportedFormatVersions: instance.configuration.Kernel().SupportedFormatVersions()})
        },
        melodycontainer.RegisterOptions{},
    )
}

/* resolved rather than captured, so the container records the edge teardown reads */
func (instance *Module) registerCatalogStorageService(registrar melodyapplicationcontract.ServiceRegistrar) {
    hasDatabase := instance.catalogueWired
    seedsAccounts := instance.isDevelopment()
    seedsNomenclature := instance.booleanSwitch(environmentKeyCatalogueSeed, parameterCatalogueSeed)

    registrar.RegisterService(
        persistence.ServiceCatalogStorage,
        func(resolver melodycontainercontract.Resolver) (*persistence.CatalogStorage, error) {
            if false == hasDatabase {
                return catalogStorageSeeding(persistence.NewCatalogStorage(nil), seedsAccounts, seedsNomenclature), nil
            }

            registry, registryErr := melodycontainer.FromResolver[*melodybunorm.ManagerRegistry](resolver.Runtime().Context(), resolver, serviceDatabaseRegistry)
            if nil != registryErr {
                return nil, registryErr
            }

            markOutage := func(failure error) error {
                return registry.MarkOutage(databaseManagerName, failure)
            }

            database, resolveErr := melodycontainer.FromResolver[*bun.DB](resolver.Runtime().Context(), resolver, serviceDatabase)
            if nil != resolveErr {
                return nil, markOutage(resolveErr)
            }

            return catalogStorageSeeding(persistence.NewCatalogStorageAt(database, instance.catalogLocation).WithOutageMarking(markOutage).WithProductDeletionNotice(productDeletionNotice(outboxStoreFromRuntime)).WithAccountWelcomeNotice(accountWelcomeNotice(outboxStoreFromRuntime)), seedsAccounts, seedsNomenclature), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) registerCatalogSchemaService(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        persistence.ServiceCatalogSchema,
        func(resolver melodycontainercontract.Resolver) (*persistence.CatalogSchema, error) {
            storage, storageErr := melodycontainer.FromResolver[*persistence.CatalogStorage](resolver.Runtime().Context(), resolver, persistence.ServiceCatalogStorage)
            if nil != storageErr {
                return nil, storageErr
            }

            if prepareErr := repository.PrepareCatalog(resolver.Runtime(), storage); nil != prepareErr {
                return nil, prepareErr
            }

            return &persistence.CatalogSchema{}, nil
        },
        melodycontainer.RegisterOptions{BuiltAtBoot: true, BootFailure: melodycontainer.BootFailureWarns},
    )
}

func catalogStorageSeeding(storage *persistence.CatalogStorage, seedsAccounts bool, seedsNomenclature bool) *persistence.CatalogStorage {
    if true == seedsAccounts {
        storage = storage.WithAccountSeed()
    }

    if false == seedsNomenclature {
        storage = storage.WithoutNomenclatureSeed()
    }

    return storage
}

func (instance *Module) registerArchiveStorageService(registrar melodyapplicationcontract.ServiceRegistrar) {
    hasArchive := instance.archiveWired

    registrar.RegisterService(
        persistence.ServiceArchiveStorage,
        func(resolver melodycontainercontract.Resolver) (*persistence.ArchiveStorage, error) {
            if false == hasArchive {
                return persistence.NewArchiveStorage(nil), nil
            }

            registry, registryErr := melodycontainer.FromResolver[*melodybunorm.ManagerRegistry](resolver.Runtime().Context(), resolver, serviceDatabaseRegistry)
            if nil != registryErr {
                return nil, registryErr
            }

            markOutage := func(failure error) error {
                return registry.MarkOutage(databaseArchiveManagerName, failure)
            }

            database, resolveErr := melodycontainer.FromResolver[*bun.DB](resolver.Runtime().Context(), resolver, serviceArchiveDatabase)
            if nil != resolveErr {
                return nil, markOutage(resolveErr)
            }

            return persistence.NewArchiveStorageAt(database, instance.archiveLocation).WithContext(instance.processContext).WithOutageMarking(markOutage), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) RegisterScopedServices(registrar melodyapplicationcontract.ScopedServiceRegistrar) {
    generated.RegisterGeneratedServicesScoped(registrar)
}

var _ melodyapplicationcontract.ScopedServiceModule = (*Module)(nil)

func registerCatalogJournalSourceService(registrar melodycontainercontract.Registrar) {
    melodycontainer.MustRegister(
        registrar,
        reporting.ServiceCatalogJournalSource,
        func(resolver melodycontainercontract.Resolver) (reporting.CatalogJournalSource, error) {
            journal := melodycontainer.Lazy[repository.CatalogJournalRepository](resolver, repository.ServiceCatalogJournalRepository)

            return func(ctx context.Context) (repository.CatalogJournalRepository, melodycontainercontract.Runtime, error) {
                sourceRuntime := melodyruntime.WithContext(resolver.Runtime(), ctx)
                journalRepository, resolveErr := journal.Resolve(sourceRuntime)

                return journalRepository, sourceRuntime, resolveErr
            }, nil
        },
        melodycontainer.RegisterOptions{},
    )
}

/* the backend is resolved through the container so it is closed after both namespaces */
func registerNamespacedCaches(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        cache.ServiceCatalogueCache,
        func(resolver melodycontainercontract.Resolver) (cache.CatalogueCache, error) {
            cacheInstance, cacheErr := namespacedCacheFromResolver(resolver, cache.NamespaceCatalogue)
            if nil != cacheErr {
                return nil, cacheErr
            }

            return cacheInstance, nil
        },
        melodycontainer.RegisterOptions{},
    )

    registrar.RegisterService(
        cache.ServiceCurrencyCache,
        func(resolver melodycontainercontract.Resolver) (cache.CurrencyCache, error) {
            cacheInstance, cacheErr := namespacedCacheFromResolver(resolver, cache.NamespaceCurrency)
            if nil != cacheErr {
                return nil, cacheErr
            }

            return cacheInstance, nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) registerStoreCaches(registrar melodyapplicationcontract.ServiceRegistrar) {
    redisConfigured := instance.redisConfigured()
    namespace := instance.namespace()

    storeCache := func(resolver melodycontainercontract.Resolver, store string) (*melodycache.Manager, error) {
        if false == redisConfigured {
            return namespacedCacheFromResolver(resolver, store)
        }

        connection, connectionErr := redisConnectionFromResolver(resolver)
        if nil != connectionErr {
            return nil, connectionErr
        }

        serializer, serializerErr := melodycontainer.FromResolver[melodycachecontract.Serializer](resolver.Runtime().Context(), resolver, melodycache.ServiceCacheSerializer)
        if nil != serializerErr {
            return nil, serializerErr
        }

        backend, backendErr := melodyrueidiscache.NewBackend(connection, melodyrueidiscache.BackendConfig{
            KeyPrefix:   cache.StoreKeyPrefix(namespace, store),
            CallTimeout: bound.Of(time.Second),
        })
        if nil != backendErr {
            return nil, backendErr
        }

        return melodycache.NewManager(backend, serializer, melodycache.ManagerConfig{OwnsBackend: true}), nil
    }

    registrar.RegisterService(
        cache.ServiceWelcomeEmailCache,
        func(resolver melodycontainercontract.Resolver) (cache.WelcomeEmailCache, error) {
            cacheInstance, cacheErr := storeCache(resolver, cache.StoreWelcomeEmail)
            if nil != cacheErr {
                return nil, cacheErr
            }

            return cacheInstance, nil
        },
        melodycontainer.RegisterOptions{},
    )

    registrar.RegisterService(
        cache.ServiceProductViewCache,
        func(resolver melodycontainercontract.Resolver) (cache.ProductViewCache, error) {
            cacheInstance, cacheErr := storeCache(resolver, cache.StoreProductView)
            if nil != cacheErr {
                return nil, cacheErr
            }

            return cacheInstance, nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func namespacedCacheFromResolver(resolver melodycontainercontract.Resolver, namespace string) (*melodycache.Manager, error) {
    backend, backendErr := melodycontainer.FromResolver[melodycachecontract.Backend](resolver.Runtime().Context(), resolver, melodycache.ServiceCacheBackend)
    if nil != backendErr {
        return nil, backendErr
    }

    serializer, serializerErr := melodycontainer.FromResolver[melodycachecontract.Serializer](resolver.Runtime().Context(), resolver, melodycache.ServiceCacheSerializer)
    if nil != serializerErr {
        return nil, serializerErr
    }

    return cache.NewNamespacedCache(backend, serializer, namespace)
}
