package container

import (
    "reflect"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* scopePlan is the set of scoped registrations a scope is created against, built once and never written afterwards, so every scope holds a reference to it. A later registration rebuilds the plan for the scopes created next; running ones keep theirs. */
type scopePlan struct {
    providers                   map[string]providerAny
    typeProviders               map[reflect.Type]providerAny
    typeRegistrationNamesByType map[reflect.Type][]string
    collectionPriorityByName    map[string]int
}

func newEmptyScopePlan() *scopePlan {
    return &scopePlan{
        providers:                   make(map[string]providerAny),
        typeProviders:               make(map[reflect.Type]providerAny),
        typeRegistrationNamesByType: make(map[reflect.Type][]string),
        collectionPriorityByName:    make(map[string]int),
    }
}

func (instance *container) RegisterScoped(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) error {
    if "" == serviceName {
        return exception.NewError(
            "service name is required to register a scoped service",
            nil,
            nil,
        )
    }

    if nil == provider {
        return exception.NewError(
            "the provider is required to register a scoped service",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    /* a scoped registration may not substitute a protected name, which the override path refuses too */
    if true == strings.HasPrefix(serviceName, ProtectedServicePrefix) {
        return exception.NewError(
            "service is protected and cannot be registered as a scoped service",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    wrappedProvider, serviceType, reflectedProviderErr := reflectedProvider(serviceName, provider)
    if nil != reflectedProviderErr {
        return reflectedProviderErr
    }

    return instance.registerScoped(
        serviceName,
        serviceType,
        wrappedProvider,
        options,
    )
}

func (instance *container) MustRegisterScoped(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) {
    registerScopedErr := instance.RegisterScoped(serviceName, provider, options)
    if nil != registerScopedErr {
        exception.Panic(exception.FromError(registerScopedErr))
    }
}

/* registerScoped records a provider the scopes own. A name the container already holds is refused unless the caller declared ReplacesContainerService. A late registration invalidates the published plan for the scopes created next. */
func (instance *container) registerScoped(
    serviceName string,
    serviceType reflect.Type,
    provider providerAny,
    options containercontract.RegisterOptions,
) error {
    if true == options.BuiltAtBoot {
        return exception.NewError(
            "a scoped service is not built at boot",
            exceptioncontract.Context{"serviceName": serviceName},
            ErrScopedServiceAtBoot,
        )
    }

    if modeErr := bootFailureModeRefusal(serviceName, options); nil != modeErr {
        return modeErr
    }

    /* a scope keeps its own teardown graph from the resolutions it made, so a declaration at registration is refused in both forms */
    if 0 < len(options.TeardownDependencyNames) || 0 < len(options.TeardownDependencyTypes) || 0 < len(options.OptionalTeardownDependencyNames) || 0 < len(options.OptionalTeardownDependencyTypes) {
        return exception.NewError(
            "a scoped registration cannot declare a teardown dependency",
            map[string]any{
                "serviceName": serviceName,
            },
            ErrScopedTeardownDependencyUnsupported,
        )
    }

    /* a scope closes what it built through the doors the values carry, so a closer is refused */
    if true == closerIsDeclared(options.Closer) {
        return exception.NewError(
            "a scoped registration cannot declare a closer",
            map[string]any{
                "serviceName": serviceName,
            },
            ErrScopedCloserUnsupported,
        )
    }

    if true == typeCarriesOnlyPlainClose(serviceType) {
        return newCloseDoorRequiredError("the scoped service's type carries Close without CloseWithContext", serviceName, serviceType)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.isClosed {
        return newContainerClosedError(serviceName)
    }

    if _, exists := instance.scopedProviders[serviceName]; true == exists {
        return exception.NewError(
            "scoped service already registered",
            map[string]any{
                "serviceName": serviceName,
            },
            ErrScopedServiceIdAlreadyRegistered,
        )
    }

    if _, exists := instance.providers[serviceName]; true == exists {
        if false == options.ReplacesContainerService {
            return exception.NewError(
                "service name is already registered on the container",
                map[string]any{
                    "serviceName": serviceName,
                },
                ErrServiceIdAlreadyRegistered,
            )
        }
    }

    instance.scopedProviders[serviceName] = provider
    if nil != serviceType {
        instance.scopedProviderServiceTypeByName[serviceName] = serviceType
    }

    if true == options.ReplacesContainerService {
        instance.scopedReplacesContainerService[serviceName] = true
    }

    if 0 != options.CollectionPriority {
        instance.scopedCollectionPriorityByName[serviceName] = options.CollectionPriority
    }

    if false == options.TypeRegistrationDisabled {
        registerScopedTypeErr := instance.registerScopedType(
            serviceName,
            serviceType,
            provider,
            false == options.TypeRegistrationRelaxed,
            options.ReplacesContainerService,
        )
        if nil != registerScopedTypeErr {
            delete(instance.scopedProviders, serviceName)
            delete(instance.scopedProviderServiceTypeByName, serviceName)
            delete(instance.scopedReplacesContainerService, serviceName)
            delete(instance.scopedCollectionPriorityByName, serviceName)

            return registerScopedTypeErr
        }
    }

    instance.scopePlanPointer.Store(nil)

    return nil
}

func (instance *container) registerScopedType(
    serviceName string,
    targetType reflect.Type,
    provider providerAny,
    isStrict bool,
    replacesContainerService bool,
) error {
    canonicalType := canonicalServiceType(targetType)
    if nil == canonicalType {
        if true == isStrict {
            return exception.NewError(
                "could not register scoped service by type",
                map[string]any{
                    "serviceName": serviceName,
                    "reason":      "canonical type is nil",
                },
                nil,
            )
        }

        return nil
    }

    if reservedName, reserved := instance.phaseTypeReservedForAnotherName(canonicalType, serviceName); true == reserved {
        return newPhaseServiceTypeReservedError(serviceName, canonicalType, reservedName)
    }

    if identityCollisionErr := instance.recordTypeIdentityKeyLocked(serviceName, canonicalType); nil != identityCollisionErr {
        return identityCollisionErr
    }

    /* the cross-level check ignores strictness: a type answering with a singleton outside a scope and a per-request service inside one is the ambiguity itself */
    containerServiceNames, containerTypeExists := instance.typeRegistrationNamesByType[canonicalType]
    if true == containerTypeExists && 0 < len(containerServiceNames) && false == replacesContainerService {
        return exception.NewError(
            "service type is already registered on the container",
            map[string]any{
                "serviceName":         serviceName,
                "serviceType":         canonicalType.String(),
                "existingServiceName": containerServiceNames[0],
            },
            ErrServiceTypeAlreadyRegistered,
        )
    }

    existingServiceNames, exists := instance.scopedTypeRegistrationNamesByType[canonicalType]
    if true == exists && 0 < len(existingServiceNames) {
        if true == isStrict {
            return exception.NewError(
                "scoped service type already registered",
                map[string]any{
                    "serviceName":         serviceName,
                    "serviceType":         canonicalType.String(),
                    "existingServiceName": existingServiceNames[0],
                },
                ErrScopedServiceTypeAlreadyRegistered,
            )
        }

        instance.scopedTypeRegistrationNamesByType[canonicalType] = append(
            instance.scopedTypeRegistrationNamesByType[canonicalType],
            serviceName,
        )

        return nil
    }

    instance.scopedTypeProviders[canonicalType] = provider
    instance.scopedTypeRegistrationNamesByType[canonicalType] = []string{serviceName}

    return nil
}

/* scopedRegistrationBlocksLocked reports whether a scoped registration stands in the way of this name on the container, so the refusal does not depend on registration order. */
func (instance *container) scopedRegistrationBlocksLocked(serviceName string) bool {
    if _, exists := instance.scopedProviders[serviceName]; false == exists {
        return false
    }

    return false == instance.scopedReplacesContainerService[serviceName]
}

func (instance *container) scopedTypeRegistrationBlocksLocked(canonicalType reflect.Type) (string, bool) {
    existingServiceNames, exists := instance.scopedTypeRegistrationNamesByType[canonicalType]
    if false == exists || 0 == len(existingServiceNames) {
        return "", false
    }

    for _, existingServiceName := range existingServiceNames {
        if false == instance.scopedReplacesContainerService[existingServiceName] {
            return existingServiceName, true
        }
    }

    return "", false
}

/* scopePlanForNewScope yields the plan a new scope is bound to; after boot it is one atomic load, and the container mutex is never taken on the request path. */
func (instance *container) scopePlanForNewScope() *scopePlan {
    plan := instance.scopePlanPointer.Load()
    if nil != plan {
        return plan
    }

    return instance.rebuildScopePlan()
}

func (instance *container) rebuildScopePlan() *scopePlan {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    plan := instance.scopePlanPointer.Load()
    if nil != plan {
        return plan
    }

    plan = &scopePlan{
        providers:                   make(map[string]providerAny, len(instance.scopedProviders)),
        typeProviders:               make(map[reflect.Type]providerAny, len(instance.scopedTypeProviders)),
        typeRegistrationNamesByType: make(map[reflect.Type][]string, len(instance.scopedTypeRegistrationNamesByType)),
        collectionPriorityByName:    make(map[string]int, len(instance.scopedCollectionPriorityByName)),
    }

    for serviceName, provider := range instance.scopedProviders {
        plan.providers[serviceName] = provider
    }

    for canonicalType, provider := range instance.scopedTypeProviders {
        plan.typeProviders[canonicalType] = provider
    }

    for canonicalType, serviceNames := range instance.scopedTypeRegistrationNamesByType {
        copiedServiceNames := make([]string, len(serviceNames))
        copy(copiedServiceNames, serviceNames)

        plan.typeRegistrationNamesByType[canonicalType] = copiedServiceNames
    }

    for serviceName, priority := range instance.scopedCollectionPriorityByName {
        plan.collectionPriorityByName[serviceName] = priority
    }

    instance.scopePlanPointer.Store(plan)

    return plan
}

var _ containercontract.ScopedRegistrar = (*container)(nil)
