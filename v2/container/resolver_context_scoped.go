package container

import (
    "reflect"
    "runtime"
    "strings"

    containercontract "github.com/precision-soft/melody/v2/container/contract"
)

/* the scoped node keys carry their own prefix so the two levels never share one. The resolution stack detects a cycle by node key, and a scoped service that resolves the container service it replaces must be reported as repeating the scoped node rather than the container one; the container's teardown walks its own dependency graph by the same keys and must never find a node standing for a value it does not hold. */
func scopedNameNodeKey(serviceName string) string {
    return "scope:service:" + serviceName
}

func scopedTypeNodeKey(typeKey string) string {
    return "scope:type:" + typeKey
}

/* scopedProviderCreateFunc runs a scoped provider and names it for the failure reports, exactly as the container path names its own. */
func scopedProviderCreateFunc(provider providerAny) createWithGuardCreateFunc {
    return func(resolver containercontract.Resolver) (any, error, *providerDebugInfo) {
        providerTypeString := reflect.TypeOf(provider).String()

        providerFunctionString := ""
        providerPointer := reflect.ValueOf(provider).Pointer()
        if 0 != providerPointer {
            providerFunction := runtime.FuncForPC(providerPointer)
            if nil != providerFunction {
                providerFunctionString = providerFunction.Name()
            }
        }

        createdValue, createErr := provider(resolver)

        return createdValue, createErr, &providerDebugInfo{
            providerTypeString:     providerTypeString,
            providerFunctionString: providerFunctionString,
        }
    }
}

/* scopedServiceByName builds or hands back a service this scope owns: the provider, the creation guard and the target map are the scope's own, so two scopes never contend on each other while two goroutines of the same request share one instance. It runs under the container mutex like every creation, container-then-scope being the only lock order, and leaves the scope visible, since a scoped service may read both levels. */
func (instance *resolverContext) scopedServiceByName(
    scopeInstance *scope,
    serviceName string,
    provider providerAny,
    canonicalType reflect.Type,
) (any, error) {
    return instance.containerInstance.serviceWithCreationGuardLocked(
        guardedCreation{
            requestedKey: instance.rootRequestedKey,
            creatingKey:  scopedNameNodeKey(serviceName),
            ownerNodeKey: scopedNameNodeKey(serviceName),
            getCreatingState: func() (*creationState, bool) {
                state, exists := scopeInstance.creatingByName[serviceName]

                return state, exists
            },
            setCreatingState: func(state *creationState) {
                scopeInstance.creatingByName[serviceName] = state
            },
            clearCreatingState: func() {
                delete(scopeInstance.creatingByName, serviceName)
                scopeInstance.releaseFilingAtCloseLocked()
            },
            lookup: func() (any, bool) {
                value, exists, lookupErr := scopeInstance.lookupInstanceByName(serviceName)
                if nil != lookupErr {
                    return nil, false
                }

                return value, exists
            },
            create: scopedProviderCreateFunc(provider),
            store: instanceStore{
                keep: func(value any) (any, bool, error) {
                    return scopeInstance.storeCreatedInstance(serviceName, canonicalType, value, instance.containerInstance.holdsValueLocked(value))
                },
                holds: scopeInstance.holdsValue,
            },
            suspendsScope: false,
        },
        instance,
    )
}

/* scopedServiceByType is scopedServiceByName's counterpart for a scoped registration reached only by its type, with no name to file it under. */
func (instance *resolverContext) scopedServiceByType(
    scopeInstance *scope,
    typeKey string,
    canonicalType reflect.Type,
    provider providerAny,
) (any, error) {
    return instance.containerInstance.serviceWithCreationGuardLocked(
        guardedCreation{
            requestedKey: instance.rootRequestedKey,
            creatingKey:  scopedTypeNodeKey(typeKey),
            ownerNodeKey: scopedTypeNodeKey(typeKey),
            getCreatingState: func() (*creationState, bool) {
                state, exists := scopeInstance.creatingByType[typeKey]

                return state, exists
            },
            setCreatingState: func(state *creationState) {
                scopeInstance.creatingByType[typeKey] = state
            },
            clearCreatingState: func() {
                delete(scopeInstance.creatingByType, typeKey)
                scopeInstance.releaseFilingAtCloseLocked()
            },
            lookup: func() (any, bool) {
                value, exists, lookupErr := scopeInstance.lookupInstanceByType(canonicalType)
                if nil != lookupErr {
                    return nil, false
                }

                return value, exists
            },
            create: scopedProviderCreateFunc(provider),
            store: instanceStore{
                keep: func(value any) (any, bool, error) {
                    return scopeInstance.storeCreatedInstance("", canonicalType, value, instance.containerInstance.holdsValueLocked(value))
                },
                holds: scopeInstance.holdsValue,
            },
            suspendsScope: false,
        },
        instance,
    )
}

/* registerScopedDependencyLocked records that one service the scope built depends on another, so the scope's teardown can close dependents before their dependencies. Only edges between two scoped nodes are kept: a container singleton reached from a scoped service is not the scope's to close, and the reverse edge cannot occur at all, since a container provider runs with the scope suspended. */
func registerScopedDependencyLocked(scopeInstance *scope, dependentKey string, dependencyKey string) {
    if "" == dependentKey || "" == dependencyKey {
        return
    }

    addDependencyEdge(scopeInstance.dependencyGraph, dependentKey, dependencyKey)
    removeDependencyEdge(scopeInstance.weakDependencyEdges, dependentKey, dependencyKey)
}

/* registerScopedWeakDependencyLocked records the scoped edge a retained resolver writes after its provider returned, as registerWeakDependencyLocked does for the container. */
func registerScopedWeakDependencyLocked(scopeInstance *scope, dependentKey string, dependencyKey string) {
    if "" == dependentKey || "" == dependencyKey {
        return
    }

    if true == hasDependencyEdge(scopeInstance.dependencyGraph, dependentKey, dependencyKey) && false == hasDependencyEdge(scopeInstance.weakDependencyEdges, dependentKey, dependencyKey) {
        return
    }

    addDependencyEdge(scopeInstance.dependencyGraph, dependentKey, dependencyKey)
    addDependencyEdge(scopeInstance.weakDependencyEdges, dependentKey, dependencyKey)
}

func isScopedNodeKey(nodeKey string) bool {
    return strings.HasPrefix(nodeKey, "scope:")
}
