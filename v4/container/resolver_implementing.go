package container

import (
    "context"
    "reflect"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

/* referenceResolutionChecker is implemented by the resolver a provider receives, which knows what it is creating. */
type referenceResolutionChecker interface {
    isResolvingReference(reference containercontract.ServiceReference) bool
}

/* scopedMembersChecker is implemented by the boot scope and the views over it, so a collection the boot scope would answer without its scoped members is refused */
type scopedMembersChecker interface {
    scopedMembersRefusal(interfaceType reflect.Type) error
}

/* closedScopeChecker is implemented by the request scope, so a collection refuses a closed scope as its Get does instead of answering an empty set. */
type closedScopeChecker interface {
    isScopeClosed() bool
}

type closedCauseSource interface {
    closedScopeCause() error
}

func scopeClosedCause(source any) error {
    if causeSource, isCauseSource := source.(closedCauseSource); true == isCauseSource {
        return causeSource.closedScopeCause()
    }

    return ErrScopeClosed
}

/* AllImplementing resolves every registered service satisfying T in a stable order; see .documentation/package/CONTAINER.md. */
func AllImplementing[T any](ctx context.Context, resolver containercontract.Resolver) ([]T, error) {
    if true == exception.IsNil(ctx) {
        return nil, exception.NewError("context is required in all implementing", nil, nil)
    }

    interfaceType := reflect.TypeOf((*T)(nil)).Elem()

    if reflect.Interface != interfaceType.Kind() {
        return nil, exception.NewError(
            "collecting services requires an interface type",
            map[string]any{
                "type": interfaceType.String(),
            },
            nil,
        )
    }

    if true == exception.IsNil(resolver) {
        return nil, exception.NewError("resolver is nil", nil, nil)
    }

    typeLister, isTypeLister := resolver.(containercontract.TypeLister)
    if false == isTypeLister {
        return nil, exception.NewError(
            "the resolver cannot enumerate the registered service types",
            map[string]any{
                "type": interfaceType.String(),
            },
            nil,
        )
    }

    if bootChecker, checksBoot := resolver.(scopedMembersChecker); true == checksBoot {
        if bootErr := bootChecker.scopedMembersRefusal(interfaceType); nil != bootErr {
            return nil, bootErr
        }
    }

    references := typeLister.ReferencesImplementing(interfaceType)

    /* the closed check runs after the gather, so a scope closing in between is refused rather than answered empty */
    if closedChecker, isClosedChecker := resolver.(closedScopeChecker); true == isClosedChecker && true == closedChecker.isScopeClosed() {
        return nil, exception.NewError(
            "scope is closed",
            map[string]any{
                "interface": interfaceType.String(),
            },
            scopeClosedCause(resolver),
        )
    }

    resolutionChecker, hasResolutionChecker := resolver.(referenceResolutionChecker)

    services := make([]T, 0, len(references))

    for _, reference := range references {
        if true == hasResolutionChecker && true == resolutionChecker.isResolvingReference(reference) {
            continue
        }

        value, getErr := resolver.Get(ctx, reference.ServiceName)
        if nil != getErr {
            return nil, exception.NewError(
                "could not resolve a service while collecting an interface",
                map[string]any{
                    "interface":   interfaceType.String(),
                    "serviceName": reference.ServiceName,
                    "serviceType": reference.ServiceType.String(),
                },
                getErr,
            )
        }

        service, isMatch := value.(T)
        if false == isMatch {
            failureContext := map[string]any{
                "interface":   interfaceType.String(),
                "serviceName": reference.ServiceName,
                "serviceType": reference.ServiceType.String(),
            }

            /* the canonical pointer type carries the matched method set while the stored instance is a value, so the cause is named */
            if nil != reference.ServiceType && reflect.Pointer == reference.ServiceType.Kind() && reflect.Pointer != reflect.ValueOf(value).Kind() {
                failureContext["hint"] = "the service was registered from a value provider, so the stored instance does not carry the pointer method set that satisfies the interface"
            }

            return nil, exception.NewError(
                "a collected service does not satisfy the interface",
                failureContext,
                nil,
            )
        }

        services = append(services, service)
    }

    return services, nil
}

func MustAllImplementing[T any](ctx context.Context, resolver containercontract.Resolver) []T {
    services, allImplementingErr := AllImplementing[T](ctx, resolver)
    if nil != allImplementingErr {
        exception.Panic(exception.FromError(allImplementingErr))
    }

    return services
}
