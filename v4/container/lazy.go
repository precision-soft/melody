package container

import (
    "context"
    "reflect"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

/* LazyService defers resolving a container service until its first use and memoizes success only. */
type LazyService[T any] struct {
    resolve func(runtimeInstance containercontract.Runtime) (T, error)
    /* the captured resolver, kept so its liveness can be asked and dropped with the closure */
    source       any
    /* lookup names the service in a refusal of a runtime of another scope */
    lookup       string
    mutex        sync.Mutex
    resolved     bool
    value        T
    sourceClosed bool
    /* the sentinel the closed source is refused with, settled when it first reports closed */
    closedCause error
}

/* Lazy returns a handle that resolves serviceName on first use, the deferred form of FromResolver; see .documentation/package/CONTAINER.md. */
func Lazy[T any](resolver containercontract.Resolver, serviceName string) *LazyService[T] {
    recordLazyHandleOf(resolver, serviceName, nil, reflect.TypeOf((*T)(nil)).Elem())

    return &LazyService[T]{
        source: resolver,
        lookup: serviceName,
        resolve: func(runtimeInstance containercontract.Runtime) (T, error) {
            return fromResolverUnderRuntime[T](runtimeInstance, resolver, serviceName)
        },
    }
}

/* LazyByType returns a handle that resolves the service by its type on first use, the deferred form of FromResolverByType; the handle is used with the runtime of each call. */
func LazyByType[T any](resolver containercontract.Resolver) *LazyService[T] {
    recordLazyHandleOf(resolver, "", reflect.TypeOf((*T)(nil)).Elem(), reflect.TypeOf((*T)(nil)).Elem())

    return &LazyService[T]{
        source: resolver,
        lookup: reflect.TypeOf((*T)(nil)).Elem().String(),
        resolve: func(runtimeInstance containercontract.Runtime) (T, error) {
            return fromResolverByTypeUnderRuntime[T](runtimeInstance, resolver)
        },
    }
}

/* Get resolves under the caller's runtime and returns the memoized value, panicking if the resolution fails or yields nil; neither is memoized. */
func (instance *LazyService[T]) Get(runtimeInstance containercontract.Runtime) T {
    value, resolveErr := instance.Resolve(runtimeInstance)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    if true == exception.IsNil(value) {
        exception.Panic(exception.NewError("lazy service resolved to nil", nil, nil))
    }

    return value
}

/* Resolve returns the memoized value once a non-nil resolution succeeded, retrying a failure; see .documentation/package/CONTAINER.md. */
func (instance *LazyService[T]) Resolve(runtimeInstance containercontract.Runtime) (T, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "container.LazyService.Resolve"); nil != nilErr {
        var zero T

        return zero, nilErr
    }

    instance.mutex.Lock()
    if true == instance.sourceIsClosedLocked() {
        closedErr := instance.closedErrorLocked()
        instance.mutex.Unlock()

        var zero T

        return zero, closedErr
    }

    if true == instance.resolved {
        value := instance.value
        source := instance.source
        instance.mutex.Unlock()

        if scopeErr := refuseRuntimeOfAnotherScopeForSource(source, runtimeInstance, instance.lookup); nil != scopeErr {
            var zero T

            return zero, scopeErr
        }

        return value, nil
    }

    resolve := instance.resolve
    instance.mutex.Unlock()

    /* a creation is not started under a context already done: a boot runtime after Boot returned names the finished boot */
    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        var zero T

        return zero, exception.NewError("the runtime's context is done in lazy resolve", nil, context.Cause(runtimeInstance.Context()))
    }

    value, resolveErr := resolve(runtimeInstance)
    if nil != resolveErr {
        var zero T

        return zero, resolveErr
    }

    if true == exception.IsNil(value) {
        return value, nil
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* the scope may have closed while the resolver ran, so the fresh value is not stored */
    if true == instance.sourceIsClosedLocked() {
        var zero T

        return zero, instance.closedErrorLocked()
    }

    if false == instance.resolved {
        instance.value = value
        instance.resolved = true
    }

    return instance.value, nil
}

/* sourceIsClosedLocked answers the liveness question under the handle's lock; the first closed answer drops the value, the closure and the resolver, and the flag it sets is read ever after. */
func (instance *LazyService[T]) sourceIsClosedLocked() bool {
    if true == instance.sourceClosed {
        return true
    }

    if false == sourceReportsClosed(instance.source) {
        return false
    }

    instance.closedCause = closedSourceCause(instance.source)

    var zero T
    instance.value = zero
    instance.resolved = false
    instance.resolve = nil
    instance.source = nil
    instance.sourceClosed = true

    return true
}

/* closedErrorLocked is the refusal of a terminal handle, under the sentinel its source closed with. */
func (instance *LazyService[T]) closedErrorLocked() error {
    if ErrContainerClosed == instance.closedCause {
        return exception.NewError("lazy service container is closed", nil, ErrContainerClosed)
    }

    return exception.NewError("lazy service scope is closed", nil, instance.closedCause)
}

/* containerReadingSource is a resolver that can say it reads the container rather than a scope. */
type containerReadingSource interface {
    readsContainer() bool
}

/* closedSourceCause answers the sentinel a closed source is refused with: the container's for a resolver reading the container, the one its scope closed under for every other. */
func closedSourceCause(source any) error {
    if readingSource, isReading := source.(containerReadingSource); true == isReading && true == readingSource.readsContainer() {
        return ErrContainerClosed
    }

    return scopeClosedCause(source)
}

/* resolutionRefusingSource asks whether a resolution of this source would be refused now, which for the container is later than Closed or IsClosed turning true: it answers until the last service Close returned. The scope needs no such door, since it refuses from the moment it closes. */
type resolutionRefusingSource interface {
    resolutionsRefused() bool
}

/* sourceReportsClosed asks the resolver whether what it reads has ended, through Closed or IsClosed; a resolver carrying neither is read as open. */
func sourceReportsClosed(source any) bool {
    if refusingSource, isRefusing := source.(resolutionRefusingSource); true == isRefusing {
        return refusingSource.resolutionsRefused()
    }

    if closedChecker, isChecker := source.(interface{ Closed() bool }); true == isChecker {
        return closedChecker.Closed()
    }

    if isClosedChecker, isChecker := source.(interface{ IsClosed() bool }); true == isChecker {
        return isClosedChecker.IsClosed()
    }

    return false
}
