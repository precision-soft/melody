package container

import (
    "reflect"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* RegisterScoped adds a service to this one scope, layered over the plan: built on the first Get through the scope and closed with it. A name the scope itself already registered is refused; one the plan or the container holds is refused unless ReplacesContainerService was declared. */
func (instance *scope) RegisterScoped(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) error {
    if true == options.BuiltAtBoot {
        return exception.NewError(
            "a scoped service is not built at boot",
            exceptioncontract.Context{"serviceName": serviceName},
            ErrScopedServiceAtBoot,
        )
    }

    if true == instance.boot {
        return exception.NewError(
            "the boot scope builds no scoped service",
            exceptioncontract.Context{"serviceName": serviceName},
            ErrScopedServiceAtBoot,
        )
    }

    if modeErr := bootFailureModeRefusal(serviceName, options); nil != modeErr {
        return modeErr
    }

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

    return instance.registerOnScope(
        serviceName,
        serviceType,
        wrappedProvider,
        options,
    )
}

func (instance *scope) MustRegisterScoped(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) {
    registerScopedErr := instance.RegisterScoped(serviceName, provider, options)
    if nil != registerScopedErr {
        exception.Panic(exception.FromError(registerScopedErr))
    }
}

func (instance *scope) registerOnScope(
    serviceName string,
    serviceType reflect.Type,
    provider providerAny,
    options containercontract.RegisterOptions,
) error {
    /* a scope keeps its own teardown graph, so a declaration at registration is refused in both forms */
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

    if false == options.LeftOpenByScope && true == typeCloseDoorRefused(serviceType) {
        return newCloseDoorRequiredError("the scoped service's type", serviceName, serviceType)
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return exception.NewError(
            "scope is closed",
            map[string]any{
                "refusedAt":   "entry",
                "serviceName": serviceName,
            },
            instance.closedCause(),
        )
    }

    canonicalType := canonicalServiceType(serviceType)

    /* the container is asked, and its lock released, before the scope's is taken */
    containerInstance.mutex.RLock()
    containerIsClosed := containerInstance.isClosed
    _, containerHasName := containerInstance.providers[serviceName]
    containerTypeServiceNames := []string(nil)
    containerIdentityType := reflect.Type(nil)
    if nil != canonicalType {
        containerTypeServiceNames = containerInstance.typeRegistrationNamesByType[canonicalType]
        containerIdentityType = containerInstance.typeIdentityKeyToType[typeIdentityKey(canonicalType)]
    }
    containerInstance.mutex.RUnlock()

    /* a closed container is refused, as at the other registration doors */
    if true == containerIsClosed {
        return newContainerClosedError(serviceName)
    }

    if nil != canonicalType && false == options.TypeRegistrationDisabled {
        if reservedName, reserved := containerInstance.phaseTypeReservedForAnotherName(canonicalType, serviceName); true == reserved {
            return newPhaseServiceTypeReservedError(serviceName, canonicalType, reservedName)
        }
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil == instance.container.Load() {
        return exception.NewError(
            "scope is closed",
            map[string]any{
                "refusedAt":   "lockHandOff",
                "serviceName": serviceName,
            },
            instance.closedCause(),
        )
    }

    if _, exists := instance.ownProviders[serviceName]; true == exists {
        return exception.NewError(
            "scoped service already registered on the scope",
            map[string]any{
                "serviceName": serviceName,
            },
            ErrScopedServiceIdAlreadyRegistered,
        )
    }

    /* what the scope already holds answers before any provider, so a registration made after it would never be used */
    _, heldInstance := instance.instances[serviceName]
    _, heldCreated := instance.createdInstances[serviceName]
    if true == heldInstance || true == heldCreated {
        return exception.NewError(
            "the scope already holds the service, so a scoped registration of it would never be used",
            map[string]any{
                "serviceName": serviceName,
            },
            ErrScopedServiceIdAlreadyRegistered,
        )
    }

    _, heldTypeInstance := instance.typeInstances[canonicalType]
    _, heldCreatedType := instance.createdTypeInstances[canonicalType]
    if (true == heldTypeInstance || true == heldCreatedType) && nil != canonicalType && false == options.TypeRegistrationDisabled {
        return exception.NewError(
            "the scope already holds the service type, so a scoped registration of it would never be used",
            map[string]any{
                "serviceName": serviceName,
                "serviceType": canonicalType.String(),
            },
            ErrScopedServiceTypeAlreadyRegistered,
        )
    }

    if false == options.ReplacesContainerService {
        if _, exists := instance.plan.providers[serviceName]; true == exists {
            return exception.NewError(
                "service name is already registered in the container's scope plan",
                map[string]any{
                    "serviceName": serviceName,
                },
                ErrScopedServiceIdAlreadyRegistered,
            )
        }

        if true == containerHasName {
            return exception.NewError(
                "service name is already registered on the container",
                map[string]any{
                    "serviceName": serviceName,
                },
                ErrServiceIdAlreadyRegistered,
            )
        }
    }

    instance.ownProviders[serviceName] = provider

    if true == options.LeftOpenByScope {
        instance.ownLeftOpenByName[serviceName] = true
    }

    if 0 != options.CollectionPriority {
        instance.ownCollectionPriorityByName[serviceName] = options.CollectionPriority
    }

    if true == options.ReplacesContainerService {
        instance.ownReplacesContainerService[serviceName] = true
    }

    if false == options.TypeRegistrationDisabled {
        registerTypeErr := instance.registerTypeOnScopeLocked(
            canonicalType,
            containerTypeServiceNames,
            containerIdentityType,
            serviceName,
            false == options.TypeRegistrationRelaxed,
            options.ReplacesContainerService,
        )
        if nil != registerTypeErr {
            delete(instance.ownProviders, serviceName)
            delete(instance.ownReplacesContainerService, serviceName)
            delete(instance.ownCollectionPriorityByName, serviceName)
            delete(instance.ownLeftOpenByName, serviceName)

            return registerTypeErr
        }
    }

    return nil
}

func (instance *scope) registerTypeOnScopeLocked(
    canonicalType reflect.Type,
    containerTypeServiceNames []string,
    containerIdentityType reflect.Type,
    serviceName string,
    isStrict bool,
    replacesContainerService bool,
) error {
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

    /* a type whose identity key another type claimed, on this scope, in the plan or on the container, is refused, as the container refuses it */
    if collidingType, collides := instance.scopedTypeIdentityCollision(canonicalType, containerIdentityType); true == collides {
        return exception.NewError(
            "scoped service type identity key collides with a different registered scoped type",
            map[string]any{
                "serviceName":  serviceName,
                "serviceType":  canonicalType.String(),
                "existingType": collidingType.String(),
                "identityKey":  typeIdentityKey(canonicalType),
            },
            nil,
        )
    }

    if false == replacesContainerService {
        if planServiceNames, exists := instance.plan.typeRegistrationNamesByType[canonicalType]; true == exists && 0 < len(planServiceNames) {
            return exception.NewError(
                "service type is already registered in the container's scope plan",
                map[string]any{
                    "serviceName":         serviceName,
                    "serviceType":         canonicalType.String(),
                    "existingServiceName": planServiceNames[0],
                },
                ErrScopedServiceTypeAlreadyRegistered,
            )
        }

        if 0 < len(containerTypeServiceNames) {
            return exception.NewError(
                "service type is already registered on the container",
                map[string]any{
                    "serviceName":         serviceName,
                    "serviceType":         canonicalType.String(),
                    "existingServiceName": containerTypeServiceNames[0],
                },
                ErrServiceTypeAlreadyRegistered,
            )
        }
    }

    existingServiceNames, exists := instance.ownTypeRegistrationNamesByType[canonicalType]
    if true == exists && 0 < len(existingServiceNames) {
        if true == isStrict {
            return exception.NewError(
                "scoped service type already registered on the scope",
                map[string]any{
                    "serviceName":         serviceName,
                    "serviceType":         canonicalType.String(),
                    "existingServiceName": existingServiceNames[0],
                },
                ErrScopedServiceTypeAlreadyRegistered,
            )
        }

        instance.ownTypeRegistrationNamesByType[canonicalType] = append(
            instance.ownTypeRegistrationNamesByType[canonicalType],
            serviceName,
        )

        return nil
    }

    instance.ownTypeRegistrationNamesByType[canonicalType] = []string{serviceName}

    return nil
}

/* scopedTypeIdentityCollision reports a different type registered under the same identity key, on this scope or, through containerIdentityType, in the plan or on the container; the same type is not a collision. */
func (instance *scope) scopedTypeIdentityCollision(canonicalType reflect.Type, containerIdentityType reflect.Type) (reflect.Type, bool) {
    if nil != containerIdentityType && containerIdentityType != canonicalType {
        return containerIdentityType, true
    }

    identityKey := typeIdentityKey(canonicalType)

    for registeredType := range instance.ownTypeRegistrationNamesByType {
        if registeredType == canonicalType {
            continue
        }

        if typeIdentityKey(registeredType) == identityKey {
            return registeredType, true
        }
    }

    return nil, false
}

/* scopedProvider is a scoped registration as a resolution reads it: its provider and its LeftOpenByScope declaration, read together */
type scopedProvider struct {
    provider        providerAny
    leftOpenByScope bool
}

/* scopedProviderByName yields the registration of a name: this scope's own first, then the immutable plan. */
func (instance *scope) scopedProviderByName(serviceName string) (scopedProvider, bool) {
    instance.mutex.RLock()
    provider, exists := instance.ownProviders[serviceName]
    leftOpenByScope := instance.ownLeftOpenByName[serviceName]
    instance.mutex.RUnlock()

    if true == exists {
        return scopedProvider{provider: provider, leftOpenByScope: leftOpenByScope}, true
    }

    provider, exists = instance.plan.providers[serviceName]

    return scopedProvider{provider: provider, leftOpenByScope: instance.plan.leftOpenByName[serviceName]}, exists
}

/* scopedTypeRegistrationNames yields the scoped services registered under a type, the scope's own first; a name found here resolves through the named path, so type and name reach one instance. */
func (instance *scope) scopedTypeRegistrationNames(canonicalType reflect.Type) ([]string, bool) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    serviceNames, exists := instance.ownTypeRegistrationNamesByType[canonicalType]
    if true == exists && 0 < len(serviceNames) {
        return serviceNames, true
    }

    /* the plan's slice is answered as it is, read only, when the scope registered nothing that could shadow it */
    if 0 == len(instance.ownProviders) {
        planServiceNames := instance.plan.typeRegistrationNamesByType[canonicalType]

        return planServiceNames, 0 < len(planServiceNames)
    }

    /* a plan name the scope registered again answers the scope's own provider, and does not stand for the plan's type, as the collections read it */
    plannedServiceNames := make([]string, 0, len(instance.plan.typeRegistrationNamesByType[canonicalType]))
    for _, serviceName := range instance.plan.typeRegistrationNamesByType[canonicalType] {
        if _, shadowed := instance.ownProviders[serviceName]; true == shadowed {
            continue
        }

        plannedServiceNames = append(plannedServiceNames, serviceName)
    }

    return plannedServiceNames, 0 < len(plannedServiceNames)
}

var _ containercontract.ScopedRegistrar = (*scope)(nil)
