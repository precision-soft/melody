package container

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "runtime"
    "runtime/debug"
    "strings"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
)

type creationState struct {
    waitChannel    chan struct{}
    ownerContextId uint64
    /* the goroutine running the provider, so a later resolution on that same goroutine is known to block the creation it waits on */
    ownerGoroutine  uint64
    lastCreationErr error
    /* the contexts blocked on waitChannel, so the owner drops their wait-graph edges under the lock that closes the channel; a stale edge would read as a cycle. A waiter that leaves early removes itself, so the count is the live waiters */
    waiterContextIds map[uint64]struct{}
    /* endedByOwnerContext marks a failed creation whose owner's own context had ended, read off the context and not the failure's class: a live waiter builds again rather than answer another caller's departure */
    endedByOwnerContext bool
}

type createWithGuardLookupFunc func() (any, bool)
type createWithGuardCreateFunc func(resolver containercontract.Resolver) (any, error, *providerDebugInfo)

/* an override that landed while the provider ran wins */
type instanceStore struct {
    keep func(value any) (keptValue any, overrideWins bool, err error)
    /* holds answers whether the store already files the value under another name, nil for the container's own, which answers through holdsValueLocked */
    holds func(value any) bool
    /* the registration declared LeftOpenByScope, so no value of its provider is closed or refused for its close door */
    leftOpenByScope bool
}

/* guardedCreation is one creation the guard runs: the lookup, the build, the store and the creation-state map that coalesces concurrent resolutions. */
type guardedCreation struct {
    /* the context of the door that reached this creation: it bounds this resolution's wait and is handed to the provider's view */
    waitContext  context.Context
    requestedKey string
    creatingKey  string
    /* ownerNodeKey is the node the provider builds; whatever it resolves later through a kept resolver is recorded as this node's dependency */
    ownerNodeKey       string
    getCreatingState   func() (*creationState, bool)
    setCreatingState   func(state *creationState)
    clearCreatingState func()
    lookup             createWithGuardLookupFunc
    create             createWithGuardCreateFunc
    store              instanceStore
    /* suspendsScope is true for a container-owned provider, which reads only what the container holds, and false for a scoped one, which reads both levels */
    suspendsScope bool
    /* scopeDoneChannel is the owning scope's done channel for a scoped creation and nil for a container-owned one, which no scope's CloseWithContext releases */
    scopeDoneChannel chan struct{}
}

func (instance *container) serviceWithCreationGuardLocked(
    creation guardedCreation,
    resolver *resolverContext,
) (any, error) {
    requestedKey := creation.requestedKey
    creatingKey := creation.creatingKey
    lookup := creation.lookup
    create := creation.create

    /* refused before the lookup once the teardown finished; during the teardown the lookup still answers, so a service's own Close can resolve what it depends on */
    if true == instance.teardownFinished {
        return nil, newContainerClosedError(creatingKey)
    }

    value, exists := lookup()
    if true == exists {
        return value, nil
    }

    currentState, isBeingCreated := creation.getCreatingState()
    if true == isBeingCreated {
        if nil == currentState || nil == currentState.waitChannel {
            return nil, exception.NewError(
                "service has invalid creation state",
                map[string]any{
                    "creatingKey": creatingKey,
                },
                nil,
            )
        }

        /* a ring is answered as one before the waiter cap, which would otherwise hide it */
        if refusal := instance.resolverWaitRefusalLocked(resolver.contextId, currentState.ownerContextId, creatingKey, resolver.stackStringWithRepeat(creatingKey)); nil != refusal {
            return nil, refusal
        }

        if false == instance.creationWaiters.Unlimited && instance.creationWaiters.Value <= len(currentState.waiterContextIds) {
            return nil, exception.NewError(
                "too many resolutions are waiting on the service's creation",
                map[string]any{
                    "creatingKey":     creatingKey,
                    "ownerContextId":  currentState.ownerContextId,
                    "creationWaiters": instance.creationWaiters.Value,
                },
                ErrCreationWaitersExceeded,
            )
        }

        registerResolverWaitLockedErr := instance.registerResolverWaitLocked(
            resolver.contextId,
            currentState.ownerContextId,
            creatingKey,
            resolver.stackStringWithRepeat(creatingKey),
        )
        if nil != registerResolverWaitLockedErr {
            return nil, registerResolverWaitLockedErr
        }

        currentState.waiterContextIds[resolver.contextId] = struct{}{}

        instance.mutex.Unlock()

        /* closed on every exit, panics included, so a waiter is never left behind a provider that never returns */
        var releaseErr error
        select {
        case <-currentState.waitChannel:
        case <-instance.closedChannel:
            releaseErr = newContainerClosedError(creatingKey)
        case <-creation.waitContext.Done():
            releaseErr = newCreationWaitCancelledError(creation.waitContext, creatingKey, currentState.ownerContextId, resolver)
        case <-creation.scopeDoneChannel:
            releaseErr = exception.NewError(
                "scope is closed",
                map[string]any{
                    "creatingKey": creatingKey,
                },
                ErrScopeClosed,
            )
        }

        if nil != releaseErr && nil != instance.afterCreationWaitReleased {
            instance.afterCreationWaitReleased()
        }

        instance.mutex.Lock()

        /* a creation that finished in the same instant is answered, the release is not */
        if nil != releaseErr {
            select {
            case <-currentState.waitChannel:
                releaseErr = nil
            default:
            }
        }

        /* the container's close wins over the scope's, so a waiter both released answers one cause whichever the select drew */
        if nil != releaseErr {
            select {
            case <-instance.closedChannel:
                releaseErr = newContainerClosedError(creatingKey)
            default:
            }
        }

        instance.clearResolverWaitLocked(
            resolver.contextId,
            currentState.ownerContextId,
        )

        if nil != releaseErr {
            delete(currentState.waiterContextIds, resolver.contextId)

            return nil, releaseErr
        }

        /* the owner left with its own context, so its failure is not this waiter's */
        if true == currentState.endedByOwnerContext {
            if nil != creation.waitContext.Err() {
                return nil, newCreationWaitCancelledError(creation.waitContext, creatingKey, currentState.ownerContextId, resolver)
            }

            if false == creation.suspendsScope && true == resolver.isScopeClosed() {
                return nil, exception.NewError(
                    "scope is closed",
                    map[string]any{
                        "creatingKey": creatingKey,
                    },
                    ErrScopeClosed,
                )
            }

            return instance.serviceWithCreationGuardLocked(creation, resolver)
        }

        if nil != currentState.lastCreationErr {
            creationErr := exception.NewError(
                "service creation failed",
                map[string]any{
                    "creatingKey":       creatingKey,
                    "ownerContextId":    currentState.ownerContextId,
                    "resolverContextId": resolver.contextId,
                },
                currentState.lastCreationErr,
            )

            /* the wrapper inherits the already-logged mark, so a coalesced waiter does not file the owner's failure again */
            if true == exception.IsAlreadyLogged(currentState.lastCreationErr) {
                _ = exception.MarkLogged(creationErr)
            }

            return nil, creationErr
        }

        value, exists = lookup()
        if true == exists {
            return value, nil
        }

        /* a scoped creation that finished while the scope closed stored a value the closed scope does not answer, so the waiter is refused as the scope refuses */
        if false == creation.suspendsScope && true == resolver.isScopeClosed() {
            return nil, exception.NewError(
                "scope is closed",
                map[string]any{
                    "creatingKey": creatingKey,
                },
                ErrScopeClosed,
            )
        }

        return nil, exception.NewError(
            "service was not available after creation finished",
            map[string]any{
                "creatingKey": creatingKey,
            },
            nil,
        )
    }

    if true == instance.isClosed {
        return nil, newContainerClosedError(creatingKey)
    }

    newState := &creationState{
        waitChannel:      make(chan struct{}),
        ownerContextId:   resolver.contextId,
        ownerGoroutine:   currentGoroutineIdentifier(),
        lastCreationErr:  nil,
        waiterContextIds: make(map[uint64]struct{}),
    }

    creation.setCreatingState(newState)

    instance.mutex.Unlock()

    /* a container-owned provider resolves from the container alone, so a process singleton never holds one request's values */
    providerResolver := resolver.childOwnedBy(creation.waitContext, creation.ownerNodeKey, creation.suspendsScope)

    /* runtime.Goexit and a panic after the provider returned skip the settling below, so the creation settles here and the waiters are released */
    providerLeft := false
    creationSettled := false
    mutexHeld := false
    defer func() {
        if true == creationSettled {
            return
        }

        if false == mutexHeld {
            instance.mutex.Lock()
        }

        leftMessage := "service provider left through runtime.Goexit"
        if true == providerLeft {
            leftMessage = "service creation left before it settled"
        }

        newState.lastCreationErr = exception.NewError(
            leftMessage,
            exceptioncontract.Context{
                "requestedKey": requestedKey,
                "creatingKey":  creatingKey,
            },
            nil,
        )

        for waiterContextId := range newState.waiterContextIds {
            instance.clearResolverWaitLocked(waiterContextId, newState.ownerContextId)
        }

        creation.clearCreatingState()
        close(newState.waitChannel)
    }()

    createdValue, err := func() (createdValue any, err error) {
        defer func() {
            recoveredValue := recover()
            if nil == recoveredValue {
                return
            }

            recoveredTypeString := fmt.Sprintf("%T", recoveredValue)
            recoveredValueString := internal.DescribeRecoveredValue(recoveredValue)

            var recoveredErr error
            recoveredErr, _ = recoveredValue.(error)

            /* runs unlocked, where a second panic would unwind through the caller's deferred Unlock */
            if true == exception.IsNil(recoveredErr) {
                recoveredErr = nil
            }

            failureContext := exceptioncontract.Context{
                "requestedKey":   requestedKey,
                "creatingKey":    creatingKey,
                "recoveredType":  recoveredTypeString,
                "recoveredValue": boundedCloseFailureDetail(recoveredValueString, instance.closeFailureStackBytes),
                "stack":          resolver.stackStringWithRepeat(creatingKey),
                "panicStack":     boundedCloseFailureDetail(string(debug.Stack()), instance.closeFailureStackBytes),
            }

            if nil != recoveredErr {
                func() {
                    defer func() {
                        _ = recover()
                    }()

                    failureContext["recoveredContext"] = exception.LogContext(recoveredErr, exception.LogContextOptions{})
                }()
            }

            err = exception.NewError(
                "service provider panicked",
                failureContext,
                recoveredErr,
            )
        }()

        /* the view is marked the moment the provider leaves, however it leaves, so a view it retained never pushes onto the live chain after it */
        var debugInfo *providerDebugInfo

        createdValue, err, debugInfo = func() (any, error, *providerDebugInfo) {
            defer providerResolver.markProviderReturned()

            return create(providerResolver)
        }()

        if true == exception.IsNil(createdValue) {
            /* a nil value with an error is the provider's reason, and is kept; the generic report is for a silent (nil, nil) */
            if nil != err {
                return nil, err
            }

            return nil, exception.NewError(
                "service provider returned nil",
                exceptioncontract.Context{
                    "requestedKey": requestedKey,
                    "creatingKey":  creatingKey,
                    "stack":        resolver.stackStringWithRepeat(creatingKey),
                    "providerType": func() string {
                        if nil != debugInfo && "" != debugInfo.providerTypeString {
                            return debugInfo.providerTypeString
                        }
                        return reflect.TypeOf(create).String()
                    }(),
                    "providerFunc": func() string {
                        if nil != debugInfo && "" != debugInfo.providerFunctionString {
                            return debugInfo.providerFunctionString
                        }

                        createPointer := reflect.ValueOf(create).Pointer()
                        if 0 == createPointer {
                            return ""
                        }

                        createFunction := runtime.FuncForPC(createPointer)
                        if nil == createFunction {
                            return ""
                        }

                        return createFunction.Name()
                    }(),
                },
                ErrProviderReturnedNil,
            )
        }

        return createdValue, err
    }()
    providerLeft = true

    lockCreation := func() {
        instance.mutex.Lock()
        mutexHeld = true
    }
    unlockCreation := func() {
        mutexHeld = false
        instance.mutex.Unlock()
    }

    lockCreation()

    /* the closer the registration declared, read under the lock for the best-effort closes below */
    createdCloser := instance.closerByNodeKey[creation.ownerNodeKey]

    /* a refused or discarded value the container or the store holds under another name is that service's, closed by its own teardown */
    heldElsewhere := func() bool {
        return true == creation.store.leftOpenByScope || true == instance.holdsValueLocked(createdValue) || (nil != creation.store.holds && true == creation.store.holds(createdValue))
    }

    /* behind a provider declaring an interface the type was unknown at the registration, so a value carrying Close alone is refused here, closed once */
    if nil == err && false == creation.store.leftOpenByScope && true == closeOnlyValueRefused(createdValue, createdCloser) {
        refusedName := strings.TrimPrefix(creatingKey, scopedNameNodeKey(""))

        if true == heldElsewhere() {
            err = newCloseDoorRequiredError("the service's value", refusedName, reflect.TypeOf(createdValue))
        } else {
            unlockCreation()
            refusal := refuseCloseOnlyValue(refusedName, createdValue, instance.closeFailureStackBytes)
            lockCreation()

            err = refusal
        }
    }

    closeDiscardedValue := func() error {
        if true == heldElsewhere() {
            return nil
        }

        unlockCreation()
        defer lockCreation()

        return closeValueAfterContainerClose(creation.waitContext, createdValue, createdCloser, instance.closeFailureStackBytes)
    }

    /* a value created while Close ran would never be closed, so it is closed best-effort and the resolution fails, carrying the failure of that close */
    if nil == err && true == instance.isClosed {
        err = refusalWithCloseFailure(newContainerClosedError(creatingKey), closeDiscardedValue())
    }

    if nil == err {
        keptValue, overrideWins, keepErr := creation.store.keep(createdValue)

        if nil != instance.afterCreationStored {
            instance.afterCreationStored()
        }

        if nil != keepErr {
            /* the scope this value was built for closed while the provider ran, so it is closed best-effort and the resolution fails, carrying the failure of that close */
            err = refusalWithCloseFailure(keepErr, closeDiscardedValue())
        } else if true == overrideWins {
            /* the resolution answers the override, so a failure closing the discarded value has no carrier */
            _ = closeDiscardedValue()

            createdValue = keptValue
        }
    }

    newState.lastCreationErr = err
    /* written under the mutex a released waiter re-takes before it reads the flag */
    newState.endedByOwnerContext = nil != err && nil != creation.waitContext.Err()

    /* the waiters' edges are dropped under the lock that closes the channel */
    for waiterContextId := range newState.waiterContextIds {
        instance.clearResolverWaitLocked(waiterContextId, newState.ownerContextId)
    }

    creation.clearCreatingState()
    close(newState.waitChannel)
    creationSettled = true

    if nil != err {
        return nil, err
    }

    return createdValue, nil
}

func refusalWithCloseFailure(refusal error, closeErr error) error {
    if nil == closeErr {
        return refusal
    }

    melodyErr, isMelodyErr := refusal.(*exception.Error)
    if false == isMelodyErr || nil == melodyErr {
        return errors.Join(refusal, closeErr)
    }

    return exception.NewError(melodyErr.Message(), melodyErr.Context(), errors.Join(melodyErr.CauseErr(), closeErr))
}

func newCreationWaitCancelledError(ctx context.Context, creatingKey string, ownerContextId uint64, resolver *resolverContext) error {
    return exception.NewError(
        "service creation wait was cancelled by the caller context",
        map[string]any{
            "creatingKey":       creatingKey,
            "ownerContextId":    ownerContextId,
            "resolverContextId": resolver.contextId,
            "resolverStack":     resolver.stackStringWithRepeat(creatingKey),
        },
        context.Cause(ctx),
    )
}

func newContainerClosedError(creatingKey string) error {
    return exception.NewError(
        "container is closed",
        map[string]any{
            "creatingKey": creatingKey,
        },
        ErrContainerClosed,
    )
}

/* under the context of the call that built it, so the caller's own budget bounds the close */
func closeValueAfterContainerClose(closeContext context.Context, value any, closer *declaredCloser, stackLimit bound.Resolved[int]) error {
    contextCloseable, carriesTheDoor := closeDoorWithCloser(value, closer)
    if false == carriesTheDoor {
        return nil
    }

    return closeServiceValueWithin(closeContext, contextCloseable, stackLimit)
}

func (instance *container) registerResolverWaitLocked(
    fromContextId uint64,
    toContextId uint64,
    creatingKey string,
    stack string,
) error {
    if refusal := instance.resolverWaitRefusalLocked(fromContextId, toContextId, creatingKey, stack); nil != refusal {
        return refusal
    }

    instance.recordResolverWaitEdgeLocked(fromContextId, toContextId)

    return nil
}

/* resolverWaitRefusalLocked answers why a wait of fromContextId on toContextId is refused, an invalid id or a ring, without recording it, so the creation guard reads a ring before its waiter cap */
func (instance *container) resolverWaitRefusalLocked(
    fromContextId uint64,
    toContextId uint64,
    creatingKey string,
    stack string,
) error {
    if 0 == fromContextId || 0 == toContextId {
        return exception.NewError(
            "resolver context id is invalid",
            exceptioncontract.Context{
                "creatingKey":   creatingKey,
                "fromContextId": fromContextId,
                "toContextId":   toContextId,
                "resolverStack": stack,
            },
            nil,
        )
    }

    if fromContextId == toContextId {
        return exception.NewError(
            "circular service dependency detected",
            exceptioncontract.Context{
                "creatingKey":   creatingKey,
                "fromContextId": fromContextId,
                "toContextId":   toContextId,
                "resolverStack": stack,
            },
            ErrCircularDependency,
        )
    }

    if true == instance.hasResolverPathLocked(toContextId, fromContextId) {
        return exception.NewError(
            "circular service dependency detected across concurrent resolutions",
            exceptioncontract.Context{
                "creatingKey":   creatingKey,
                "fromContextId": fromContextId,
                "toContextId":   toContextId,
                "resolverStack": stack,
            },
            ErrCircularDependency,
        )
    }

    return nil
}

func (instance *container) recordResolverWaitEdgeLocked(
    fromContextId uint64,
    toContextId uint64,
) {
    children, exists := instance.resolverWaitGraph[fromContextId]
    if false == exists || nil == children {
        children = make(map[uint64]struct{})
        instance.resolverWaitGraph[fromContextId] = children
    }

    children[toContextId] = struct{}{}
}

/* ownsCreationInFlightLocked reports whether the resolution contextId is still building a service of the container or of scopeInstance. */
func (instance *container) ownsCreationInFlightLocked(
    contextId uint64,
    scopeInstance *scope,
) bool {
    creationMaps := []map[string]*creationState{instance.creatingByName}
    if nil != scopeInstance {
        creationMaps = append(creationMaps, scopeInstance.creatingByName)
    }

    for _, creations := range creationMaps {
        for _, state := range creations {
            if nil != state && contextId == state.ownerContextId {
                return true
            }
        }
    }

    return false
}

/* ownsCreationOnGoroutineLocked answers whether the context owns a creation whose provider runs on the given goroutine, which a resolution on that goroutine blocks until it returns */
func (instance *container) ownsCreationOnGoroutineLocked(
    contextId uint64,
    scopeInstance *scope,
    goroutine uint64,
) bool {
    creationMaps := []map[string]*creationState{instance.creatingByName}
    if nil != scopeInstance {
        creationMaps = append(creationMaps, scopeInstance.creatingByName)
    }

    for _, creations := range creationMaps {
        for _, state := range creations {
            if nil != state && contextId == state.ownerContextId && goroutine == state.ownerGoroutine {
                return true
            }
        }
    }

    return false
}

func (instance *container) clearResolverWaitLocked(
    fromContextId uint64,
    toContextId uint64,
) {
    children, exists := instance.resolverWaitGraph[fromContextId]
    if false == exists || nil == children {
        return
    }

    delete(children, toContextId)
    if 0 == len(children) {
        delete(instance.resolverWaitGraph, fromContextId)
    }
}

func (instance *container) hasResolverPathLocked(
    startContextId uint64,
    targetContextId uint64,
) bool {
    if startContextId == targetContextId {
        return true
    }

    visited := make(map[uint64]struct{}, 8)
    work := make([]uint64, 0, 8)
    work = append(work, startContextId)

    for 0 < len(work) {
        current := work[len(work)-1]
        work = work[:len(work)-1]

        if _, exists := visited[current]; true == exists {
            continue
        }

        visited[current] = struct{}{}

        children, exists := instance.resolverWaitGraph[current]
        if false == exists || nil == children {
            continue
        }

        for child := range children {
            if child == targetContextId {
                return true
            }

            if _, alreadyVisited := visited[child]; false == alreadyVisited {
                work = append(work, child)
            }
        }
    }

    return false
}

/* OwnsCreationOnCurrentGoroutine answers whether one of the container's providers runs on the calling goroutine, so a value recorded there is its application's; the stack is read before the lock */
func (instance *container) OwnsCreationOnCurrentGoroutine() bool {
    goroutine := currentGoroutineIdentifier()
    if 0 == goroutine {
        return false
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    for _, state := range instance.creatingByName {
        if nil != state && goroutine == state.ownerGoroutine {
            return true
        }
    }

    return false
}
