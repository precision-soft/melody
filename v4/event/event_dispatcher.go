package event

import (
    "errors"
    "fmt"
    nethttp "net/http"
    "reflect"
    "runtime"
    "runtime/debug"
    "sort"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/eventseam"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* EventDispatcherConfig is what NewEventDispatcher builds over; the zero value stamps DispatchName with the system clock. */
type EventDispatcherConfig struct {
    /* Clock stamps the events DispatchName builds; nil takes the system clock, a typed nil is refused. */
    Clock clockcontract.Clock
}

func NewEventDispatcher(config EventDispatcherConfig) *EventDispatcher {
    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "event dispatcher", "EventDispatcherConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    return &EventDispatcher{
        listeners:      make(map[string][]listenerWithPriority),
        subscribers:    newSubscriberBookkeeping[subscriberRegistration](),
        clock:          clockInstance,
        priorityFloors: make(map[string]priorityFloor),
        eventConfigs:   make(map[string]eventConfigEntry),
    }
}

type priorityFloor struct {
    priority   int
    listenerId uint64
}

/* lock order: the bookkeeping's subscriberMutex, then mutex, which its installer and remover take while it is held, then the bookkeeping's mutex */
type EventDispatcher struct {
    mutex          sync.RWMutex
    listeners      map[string][]listenerWithPriority
    subscribers    *subscriberBookkeeping[subscriberRegistration]
    clock          clockcontract.Clock
    nextListenerId uint64
    /* eventName -> the priority InstallFloorListener reserved and the listener holding it; read and written under mutex */
    priorityFloors map[string]priorityFloor
    /* eventName -> what DeclareEvent recorded; read and written under mutex */
    eventConfigs map[string]eventConfigEntry
}

func (instance *EventDispatcher) AddListener(
    eventName string,
    listener eventcontract.EventListener,
    config eventcontract.ListenerConfig,
) eventcontract.ListenerRegistration {
    priority := config.Priority

    if "" == eventName {
        exception.Panic(
            exception.NewError("event name is required to add a listener", nil, nil),
        )
    }

    if nil == listener {
        exception.Panic(
            exception.NewError(
                "event listener is required to add a listener",
                exceptioncontract.Context{
                    "eventName": eventName,
                },
                nil,
            ),
        )
    }

    requireTags("ListenerConfig.Tags", eventName, config.Tags)

    instance.mutex.Lock()

    if floor, reserved := instance.priorityFloors[eventName]; true == reserved && priority <= floor.priority {
        reservedPriority := floor.priority
        instance.mutex.Unlock()

        exception.Panic(
            exception.NewError(
                "an event listener at or below the event's reserved priority can never run, so it is refused; register it above that priority",
                exceptioncontract.Context{
                    "eventName":        eventName,
                    "priority":         priority,
                    "reservedPriority": reservedPriority,
                },
                nil,
            ),
        )
    }

    registration := instance.appendListenerLocked(eventName, listener, config)

    instance.mutex.Unlock()

    return registration
}

func (instance *EventDispatcher) appendListenerLocked(
    eventName string,
    listener eventcontract.EventListener,
    config eventcontract.ListenerConfig,
) eventcontract.ListenerRegistration {
    instance.nextListenerId++
    listenerId := instance.nextListenerId

    instance.listeners[eventName] = append(
        instance.listeners[eventName],
        listenerWithPriority{
            listener:                     listener,
            listenerId:                   listenerId,
            priority:                     config.Priority,
            name:                         config.Name,
            required:                     config.Failure.Required,
            maySkipRequiredListeners:     config.Failure.MaySkipRequiredListeners,
            tags:                         copyTags(config.Tags),
            replacesResponseAfterFailure: config.Failure.ReplacesResponseAfterFailure,
        },
    )

    sort.SliceStable(
        instance.listeners[eventName],
        func(leftIndex int, rightIndex int) bool {
            if instance.listeners[eventName][leftIndex].priority == instance.listeners[eventName][rightIndex].priority {
                return instance.listeners[eventName][leftIndex].listenerId < instance.listeners[eventName][rightIndex].listenerId
            }

            return instance.listeners[eventName][leftIndex].priority > instance.listeners[eventName][rightIndex].priority
        },
    )

    return eventcontract.ListenerRegistration{
        EventName:  eventName,
        ListenerId: listenerId,
    }
}

/* InstallFloorListener registers the listener and refuses every later registration on the event at or below config.Priority, under one lock, so nothing registers between the two. An event already holding a floor keeps it, and the listener is not added. */
func (instance *EventDispatcher) InstallFloorListener(
    eventName string,
    listener eventcontract.EventListener,
    config eventcontract.ListenerConfig,
) (eventcontract.ListenerRegistration, bool) {
    if "" == eventName {
        exception.Panic(
            exception.NewError("event name is required to install a floor listener", nil, nil),
        )
    }

    if nil == listener {
        exception.Panic(
            exception.NewError(
                "event listener is required to install a floor listener",
                exceptioncontract.Context{
                    "eventName": eventName,
                },
                nil,
            ),
        )
    }

    requireTags("ListenerConfig.Tags", eventName, config.Tags)

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if _, reserved := instance.priorityFloors[eventName]; true == reserved {
        return eventcontract.ListenerRegistration{}, false
    }

    registration := instance.appendListenerLocked(eventName, listener, config)

    instance.priorityFloors[eventName] = priorityFloor{priority: config.Priority, listenerId: registration.ListenerId}

    return registration, true
}

/* DeclareEvent records the owner's declaration of the event name, once: a second declaration is refused whatever it carries, an identical one included. The tags are copied. */
func (instance *EventDispatcher) DeclareEvent(eventName string, config eventcontract.EventConfig) {
    if "" == eventName {
        exception.Panic(
            exception.NewError("event name is required to declare an event", nil, nil),
        )
    }

    requireTags("EventConfig.TagsToRunAfterFailure", eventName, config.TagsToRunAfterFailure)

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if _, declared := instance.eventConfigs[eventName]; true == declared {
        exception.Panic(
            exception.NewError(
                "the event is already declared; an event's config has one owner",
                exceptioncontract.Context{
                    "eventName": eventName,
                },
                nil,
            ),
        )
    }

    instance.eventConfigs[eventName] = eventConfigEntry{
        tagsToRunAfterFailure: copyTags(config.TagsToRunAfterFailure),
    }
}

func (instance *EventDispatcher) RemoveListener(registration eventcontract.ListenerRegistration) bool {
    eventName := registration.EventName
    if "" == eventName {
        exception.Panic(
            exception.NewError("event name is required to remove a listener", nil, nil),
        )
    }

    listenerId := registration.ListenerId
    if 0 == listenerId {
        exception.Panic(
            exception.NewError(
                "event listener id is required to remove a listener",
                exceptioncontract.Context{
                    "eventName": eventName,
                },
                nil,
            ),
        )
    }

    removedCount := instance.removeListenerById(
        eventName,
        listenerId,
    )
    if 0 == removedCount {
        return false
    }

    instance.subscribers.dropListener(func(registrationEntry subscriberRegistration) bool {
        return eventName == registrationEntry.eventName && listenerId == registrationEntry.listenerId
    })

    return true
}

/* AddSubscriber installs every listener the subscriber declares and answers the owning registration. */
func (instance *EventDispatcher) AddSubscriber(subscriber eventcontract.EventSubscriber) eventcontract.SubscriberRegistration {
    return instance.subscribers.addSubscriber(subscriber, instance.installSubscriberListener, instance.removeSubscriberListener)
}

/* RemoveSubscriber removes the listeners one AddSubscriber call installed and answers how many. An unknown registration, one already removed or the zero value, removes nothing and answers zero. */
func (instance *EventDispatcher) RemoveSubscriber(registration eventcontract.SubscriberRegistration) int {
    return instance.subscribers.removeSubscriber(registration, instance.removeSubscriberListener)
}

/* installSubscriberListener installs one planned listener of a subscriber through AddListener and answers the record the bookkeeping keeps for it. */
func (instance *EventDispatcher) installSubscriberListener(planned plannedSubscriberRegistration, subscriberType string) subscriberRegistration {
    registration := instance.AddListener(
        planned.eventName,
        planned.listener,
        planned.config,
    )

    return subscriberRegistration{
        eventName:      planned.eventName,
        listenerId:     registration.ListenerId,
        subscriberType: subscriberType,
    }
}

func (instance *EventDispatcher) removeSubscriberListener(entry subscriberRegistration) int {
    return instance.removeListenerById(entry.eventName, entry.listenerId)
}

/* Dispatch runs the event's listeners in priority order until a stop or a failure, then only the listeners tagged to run after a failure; the answer is the first failure, joined in run order with the tagged listeners' failures, or the refusal of a required listener that did not run. */
func (instance *EventDispatcher) Dispatch(runtimeInstance containercontract.Runtime, event eventcontract.Event) (eventcontract.Event, error) {
    return instance.dispatchSafely(
        runtimeInstance,
        event,
    )
}

func (instance *EventDispatcher) DispatchName(runtimeInstance containercontract.Runtime, eventName string, payload any) (eventcontract.Event, error) {
    event := NewEvent(
        eventName,
        payload,
        instance.clock.Now(),
    )

    return instance.Dispatch(
        runtimeInstance,
        event,
    )
}

/* RegisteredEvents reports a point-in-time view: a listener of an installation still running answers with no owner until it finishes. Dispatch never depends on it. */
func (instance *EventDispatcher) RegisteredEvents() []eventcontract.RegisteredEvent {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    ownerByEventNameAndId := make(map[string]map[uint64]string)

    instance.subscribers.eachRecord(func(registration subscriberRegistration) {
        byId, exists := ownerByEventNameAndId[registration.eventName]
        if false == exists {
            byId = make(map[uint64]string)
            ownerByEventNameAndId[registration.eventName] = byId
        }

        byId[registration.listenerId] = registration.subscriberType
    })

    eventNameList := make([]string, 0, len(instance.listeners)+len(instance.eventConfigs))
    for eventName := range instance.listeners {
        eventNameList = append(eventNameList, eventName)
    }

    /* a declared event with no listener is listed too, so a declaration is never invisible */
    for eventName := range instance.eventConfigs {
        if _, hasListeners := instance.listeners[eventName]; false == hasListeners {
            eventNameList = append(eventNameList, eventName)
        }
    }

    sort.Strings(eventNameList)

    registeredEvents := make([]eventcontract.RegisteredEvent, 0, len(eventNameList))

    for _, eventName := range eventNameList {
        listenerList := instance.listeners[eventName]
        eventConfig, declared := instance.eventConfigs[eventName]

        registeredListenerList := make([]eventcontract.RegisteredListener, 0, len(listenerList))

        for _, entry := range listenerList {
            source := eventcontract.RegisteredListenerSourceListener
            owner := "-"

            byId, exists := ownerByEventNameAndId[eventName]
            if true == exists {
                ownerValue, exists := byId[entry.listenerId]
                if true == exists {
                    source = eventcontract.RegisteredListenerSourceSubscriber
                    owner = ownerValue
                }
            }

            listenerId := fmt.Sprintf("%d", entry.listenerId)

            listenerName := entryNameOf(entry)

            registeredListenerList = append(
                registeredListenerList,
                eventcontract.RegisteredListener{
                    Source:        source,
                    Owner:         owner,
                    ListenerLabel: listenerId,
                    ListenerName:  listenerName,
                    Config: eventcontract.ListenerConfig{
                        Priority: entry.priority,
                        Name:     entry.name,
                        Tags:     copyTags(entry.tags),
                        Failure: eventcontract.ListenerFailureConfig{
                            Required:                     entry.required,
                            MaySkipRequiredListeners:     entry.maySkipRequiredListeners,
                            ReplacesResponseAfterFailure: entry.replacesResponseAfterFailure,
                        },
                    },
                    RunsAfterFailure: runsAfterFailure(entry.tags, eventConfig.tagsToRunAfterFailure),
                },
            )
        }

        registeredEvents = append(
            registeredEvents,
            eventcontract.RegisteredEvent{
                EventName: eventName,
                Declared:  declared,
                Config:    eventcontract.EventConfig{TagsToRunAfterFailure: copyTags(eventConfig.tagsToRunAfterFailure)},
                Listeners: registeredListenerList,
            },
        )
    }

    return registeredEvents
}

func (instance *EventDispatcher) dispatchSafely(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) (eventcontract.Event, error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        /* an exit carries its code on the wrapper, so it passes through unwrapped, as logging.LogOnRecover passes it */
        if exitValue, isExit := internal.RecoveredExitError(recoveredValue); true == isExit {
            exception.Exit(exitValue)
        }

        /* the abort sentinel travels by identity to the http kernel, which aborts the connection silently */
        if nethttp.ErrAbortHandler == recoveredValue {
            panic(recoveredValue)
        }

        exceptionValue, ok := recoveredValue.(*exception.Error)
        if true == ok && nil != exceptionValue {
            exception.Panic(exceptionValue)
        }

        eventName := "-"
        eventType := "-"

        /* the test reads through the interface, since a typed nil would dereference on Name() below, a second panic inside the recovery */
        if false == exception.IsNil(eventValue) {
            eventName = eventValue.Name()

            eventTypeValue := reflect.TypeOf(eventValue)
            if nil != eventTypeValue {
                eventType = eventTypeValue.String()
            }
        }

        exception.Panic(
            exception.NewError(
                "event dispatch panicked",
                exceptioncontract.Context{
                    "eventName":      eventName,
                    "eventType":      eventType,
                    "recoveredValue": recoveredValue,
                    "panicStack":     string(debug.Stack()),
                },
                /* the recovered value is the cause too, so an error-shaped panic keeps its context and cause chain in the record, which a context slot alone flattens to the bare message */
                exception.PanicCause(recoveredValue),
            ),
        )
    }()

    return instance.dispatch(
        runtimeInstance,
        eventValue,
    )
}

func (instance *EventDispatcher) dispatch(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) (eventcontract.Event, error) {
    if true == exception.IsNil(eventValue) {
        exception.Panic(
            exception.NewError("event may not be nil", nil, nil),
        )
    }

    eventName := eventValue.Name()
    if "" == eventName {
        exception.Panic(
            exception.NewError("event name may not be empty", exceptioncontract.Context{"eventType": reflect.TypeOf(eventValue).String()}, nil),
        )
    }

    /* the declaration is read beside the listeners under one lock, so a dispatch sees one consistent view; its tags are never written after DeclareEvent, so the slice is shared */
    instance.mutex.RLock()
    listenerList := instance.listeners[eventName]
    listenerListSnapshot := append([]listenerWithPriority(nil), listenerList...)
    tagsToRunAfterFailure := instance.eventConfigs[eventName].tagsToRunAfterFailure
    instance.mutex.RUnlock()

    listenerList = listenerListSnapshot

    /* a failure belongs to the dispatch that selected its listener: a dispatch started from inside one reads none */
    if nil != PriorFailureOf(runtimeInstance) {
        runtimeInstance = runtimeWithPriorFailure(runtimeInstance, nil)
    }

    logger := logging.LoggerMustFromRuntime(runtimeInstance)

    /* asked once per dispatch: the debug records below assemble a context map a journal above debug discards, and the listener name is resolved through listenerNameOf only where used */
    debugEnabled := logger.Enabled(loggingcontract.LevelDebug)

    dispatchStartedAt := time.Now()

    if true == debugEnabled {
        logger.Debug(
            "event dispatch started",
            loggingcontract.Context{
                "eventName":      eventName,
                "listenersCount": len(listenerList),
            },
        )
    }

    listenerIndex := 0
    /* the entry travels rather than its name, which only a refusal reads */
    lastRanEntry := listenerWithPriority{}
    stoppedByListenerMaySkip := false
    failedIndex := -1
    failedEntry := listenerWithPriority{}
    failureErrs := make([]error, 0)

    for listenerIndex = 0; listenerIndex < len(listenerList); listenerIndex++ {
        /* propagation is tested before each listener runs, so an event that arrives already stopped runs none of them */
        if true == isEventPropagationStopped(eventValue) {
            break
        }

        entry := listenerList[listenerIndex]

        listenerStartedAt := time.Now()

        if true == debugEnabled {
            logger.Debug(
                "event listener started",
                loggingcontract.Context{
                    "eventName":        eventName,
                    "listenerName":     entryNameOf(entry),
                    "listenerPriority": entry.priority,
                },
            )
        }

        err := instance.callListenerSafely(
            runtimeInstance,
            eventName,
            eventValue,
            entry,
            listenerStartedAt,
            logger,
        )

        lastRanEntry = entry
        /* the opt-out licenses a chosen short-circuit; a listener that failed and stopped made no such choice */
        stoppedByListenerMaySkip = nil == err && true == entry.maySkipRequiredListeners

        if nil == err {
            continue
        }

        failureErrs = append(failureErrs, err)
        failedIndex = listenerIndex
        failedEntry = entry

        break
    }

    if -1 != failedIndex {
        skippedListenerList := make([]listenerWithPriority, 0)
        ranAfterFailureCount := 0

        func() {
            defer func() {
                recoveredValue := recover()
                if nil == recoveredValue {
                    return
                }

                /* an exit or an abort leaves the cleanup pass and the dispatch at once, so the failures collected so far reach no caller: they are filed here, their only record */
                if _, isExit := internal.RecoveredExitError(recoveredValue); true == isExit || nethttp.ErrAbortHandler == recoveredValue {
                    logging.LogError(logger, joinListenerErrors(failureErrs))
                }

                panic(recoveredValue)
            }()

            /* a payload that guards a write made after a failure is told which listener runs, and with which door */
            afterFailureGuard, guards := eventValue.Payload().(eventseam.AfterFailureGuard)

            /* a failure is no deliberate stop, so the stop flag is not read here */
            for _, entry := range listenerList[failedIndex+1:] {
                if false == runsAfterFailure(entry.tags, tagsToRunAfterFailure) {
                    skippedListenerList = append(skippedListenerList, entry)

                    continue
                }

                ranAfterFailureCount++

                if true == debugEnabled {
                    logger.Debug(
                        "event listener started",
                        loggingcontract.Context{
                            "eventName":        eventName,
                            "listenerName":     entryNameOf(entry),
                            "listenerPriority": entry.priority,
                            "afterFailure":     true,
                        },
                    )
                }

                afterFailureErr := func() error {
                    if true == guards && false == exception.IsNil(afterFailureGuard) {
                        leave := afterFailureGuard.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{
                            EventName:        eventName,
                            ListenerName:     entryNameOf(entry),
                            ReplacesResponse: entry.replacesResponseAfterFailure,
                        })
                        defer leave()
                    }

                    return instance.callListenerSafely(runtimeWithPriorFailure(runtimeInstance, joinListenerErrors(failureErrs)), eventName, eventValue, entry, time.Now(), logger)
                }()
                if nil != afterFailureErr {
                    failureErrs = append(failureErrs, afterFailureErr)
                }
            }
        }()

        failureErr := joinListenerErrors(failureErrs)

        if true == debugEnabled {
            logger.Debug(
                "event dispatch ended by a listener failure",
                loggingcontract.Context{
                    "eventName":            eventName,
                    "failedListenerName":   entryNameOf(failedEntry),
                    "ranAfterFailureCount": ranAfterFailureCount,
                    "skippedCount":         len(skippedListenerList),
                },
            )
        }

        /* a failure ends the dispatch as a stop does, and the opt-out is never read for it */
        requiredErr := refuseSkippedRequiredListeners(eventName, skippedListenerList, entryNameOf(failedEntry), false, failureErr)
        if nil != requiredErr {
            return eventValue, requiredErr
        }

        return eventValue, failureErr
    }

    if true == isEventPropagationStopped(eventValue) {
        /* no listener ran: the caller handed the event in already stopped */
        stoppedByListenerName := StoppedBeforeDispatch
        if 0 < listenerIndex {
            stoppedByListenerName = entryNameOf(lastRanEntry)
        }

        requiredErr := refuseSkippedRequiredListeners(
            eventName,
            listenerList[listenerIndex:],
            stoppedByListenerName,
            stoppedByListenerMaySkip,
            nil,
        )
        if nil != requiredErr {
            return eventValue, requiredErr
        }

        if true == debugEnabled {
            logger.Debug(
                "event dispatch propagation stopped",
                loggingcontract.Context{
                    "eventName": eventName,
                },
            )
        }
    }

    if true == debugEnabled {
        logger.Debug(
            "event dispatch finished",
            loggingcontract.Context{
                "eventName":  eventName,
                "durationMs": time.Since(dispatchStartedAt).Milliseconds(),
            },
        )
    }

    return eventValue, nil
}

/* joinListenerErrors answers nil for no failure, the failure itself for one, so its type reaches the caller unchanged, and a listenerFailures joining every failure in run order for several. */
func joinListenerErrors(listenerErrs []error) error {
    if 0 == len(listenerErrs) {
        return nil
    }

    if 1 == len(listenerErrs) {
        return listenerErrs[0]
    }

    return &listenerFailures{failures: append([]error(nil), listenerErrs...)}
}

/* listenerFailures joins several listener failures as errors.Join does and reads already logged only when every failure does, so a logged panic beside an unlogged error does not silence the caller's record of the second one. */
type listenerFailures struct {
    failures []error
}

func (instance *listenerFailures) Error() string {
    return errors.Join(instance.failures...).Error()
}

func (instance *listenerFailures) Unwrap() []error {
    return instance.failures
}

func (instance *listenerFailures) AlreadyLogged() bool {
    for _, failure := range instance.failures {
        if false == exception.IsAlreadyLogged(failure) {
            return false
        }
    }

    return true
}

func (instance *listenerFailures) MarkAsLogged() {
    for _, failure := range instance.failures {
        _ = exception.MarkLogged(failure)
    }
}

func isEventPropagationStopped(eventValue eventcontract.Event) bool {
    if true == eventValue.IsPropagationStopped() {
        return true
    }

    stopper, isStopper := eventValue.Payload().(eventcontract.PropagationStopper)

    return true == isStopper && false == exception.IsNil(stopper) && true == stopper.IsPropagationStopped()
}

/* listenerNameOf answers the qualified function name of a listener, and the dash for one the runtime cannot name or for nil. It is called only where the name is used, since the reflection behind it runs per listener per dispatch. */
func listenerNameOf(listener eventcontract.EventListener) string {
    if nil == listener {
        return "-"
    }

    function := runtime.FuncForPC(reflect.ValueOf(listener).Pointer())
    if nil == function {
        return "-"
    }

    return function.Name()
}

/* entryNameOf answers the name a registration declared, and the listener's qualified function name when it declared none. */
func entryNameOf(entry listenerWithPriority) string {
    if "" != entry.name {
        return entry.name
    }

    return listenerNameOf(entry.listener)
}

/* the listener that ended the dispatch may be explicitly allowed to skip them */
func refuseSkippedRequiredListeners(
    eventName string,
    skippedListenerList []listenerWithPriority,
    stoppedByListenerName string,
    stoppedByListenerMaySkip bool,
    cause error,
) error {
    if true == stoppedByListenerMaySkip {
        return nil
    }

    for _, skippedEntry := range skippedListenerList {
        if true == skippedEntry.required {
            return newRequiredListenerSkippedError(
                eventName,
                stoppedByListenerName,
                cause,
            )
        }
    }

    return nil
}

func (instance *EventDispatcher) callListenerSafely(
    runtimeInstance containercontract.Runtime,
    eventName string,
    eventValue eventcontract.Event,
    entry listenerWithPriority,
    listenerStartedAt time.Time,
    logger loggingcontract.Logger,
) (returnedErr error) {
    listener := entry.listener
    priority := entry.priority
    eventType := reflect.TypeOf(eventValue).String()
    listenerType := internal.StringifyType(listener)

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        /* the exit code lives on the wrapper, so an exit is not folded into a listener error */
        if exitValue, isExit := internal.RecoveredExitError(recoveredValue); true == isExit {
            exception.Exit(exitValue)
        }

        if nethttp.ErrAbortHandler == recoveredValue {
            panic(recoveredValue)
        }

        durationMs := time.Since(listenerStartedAt).Milliseconds()

        baseContext := internal.NewEventListenerContext(
            eventName,
            eventType,
            entryNameOf(entry),
            listenerType,
            priority,
            durationMs,
        )

        exceptionContext := internal.NewEventListenerPanicContext(
            baseContext,
            recoveredValue,
            fmt.Sprintf("%T", recoveredValue),
            string(debug.Stack()),
        )

        /* an error-shaped panic value travels as the cause, so its context and chain reach the record; a typed nil reads as no cause */
        var panicCause error
        recoveredErr, isRecoveredError := recoveredValue.(error)
        if true == isRecoveredError && false == exception.IsNil(recoveredErr) {
            panicCause = recoveredErr
        }

        exceptionErr := exception.NewError(
            "event listener panicked",
            exceptionContext,
            panicCause,
        )

        /* a panic value already logged by whoever raised it is not logged twice; the record goes through LogError, and the wrapper is marked only after it is written */
        if false == recoveredValueIsAlreadyLogged(recoveredValue) {
            logging.LogError(logger, exceptionErr)
        }
        _ = exception.MarkLogged(exceptionErr)

        returnedErr = exceptionErr
    }()

    listenerErr := listener(runtimeInstance, eventValue)

    /* the test reads through the interface, since a typed-nil error from a listener reports success, and reading it as a failure would fail the request closed */
    if true == exception.IsNil(listenerErr) {
        return nil
    }

    durationMs := time.Since(listenerStartedAt).Milliseconds()

    exceptionContext := internal.NewEventListenerContext(
        eventName,
        eventType,
        entryNameOf(entry),
        listenerType,
        priority,
        durationMs,
    )

    /* left unlogged so the caller's single record names it */
    wrapperErr := exception.NewError(
        "event listener returned error",
        exceptionContext,
        listenerErr,
    )

    if true == exception.IsAlreadyLogged(listenerErr) {
        _ = exception.MarkLogged(wrapperErr)
    }

    return wrapperErr
}

/* recoveredValueIsAlreadyLogged reads the mark at the depth MarkLogged writes it, as the returned-error path and the logging package's recover helpers do. */
func recoveredValueIsAlreadyLogged(recoveredValue any) bool {
    recoveredErr, isError := recoveredValue.(error)
    if true == isError && false == exception.IsNil(recoveredErr) {
        return exception.IsAlreadyLogged(recoveredErr)
    }

    alreadyLogged, ok := recoveredValue.(exceptioncontract.AlreadyLogged)
    if false == ok || true == exception.IsNil(alreadyLogged) {
        return false
    }

    return alreadyLogged.AlreadyLogged()
}

func (instance *EventDispatcher) removeListenerById(eventName string, listenerId uint64) int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    listenerList, exists := instance.listeners[eventName]
    if false == exists {
        return 0
    }

    filtered := make([]listenerWithPriority, 0, len(listenerList))
    removedCount := 0

    /* the floor goes with its listener, so the event takes registrations and another floor again */
    if floor, reserved := instance.priorityFloors[eventName]; true == reserved && listenerId == floor.listenerId {
        delete(instance.priorityFloors, eventName)
    }

    for _, entry := range listenerList {
        if listenerId == entry.listenerId {
            removedCount++
            continue
        }

        filtered = append(filtered, entry)
    }

    if 0 == len(filtered) {
        delete(instance.listeners, eventName)
        return removedCount
    }

    instance.listeners[eventName] = filtered

    return removedCount
}

type listenerWithPriority struct {
    listener                     eventcontract.EventListener
    listenerId                   uint64
    priority                     int
    name                         string
    required                     bool
    maySkipRequiredListeners     bool
    tags                         []string
    replacesResponseAfterFailure bool
}

type eventConfigEntry struct {
    tagsToRunAfterFailure []string
}

type subscriberRegistration struct {
    eventName      string
    listenerId     uint64
    subscriberType string
}

var _ eventcontract.EventDispatcher = (*EventDispatcher)(nil)

/* the nil test reads through the interface, since SubscribedEvents would dereference a typed nil */
func requireEventSubscriber(
    subscriber eventcontract.EventSubscriber,
    action string,
) string {
    if true == exception.IsNil(subscriber) {
        exception.Panic(
            exception.NewError(
                "event subscriber may not be nil",
                exceptioncontract.Context{
                    "action": action,
                },
                nil,
            ),
        )
    }

    return reflect.TypeOf(subscriber).String()
}

/* planSubscriberRegistrations validates every subscribed event and answers the registrations to install, so that a malformed entry is refused before any listener of the same subscriber is live. */
func planSubscriberRegistrations(subscriber eventcontract.EventSubscriber) []plannedSubscriberRegistration {
    subscriberType := reflect.TypeOf(subscriber).String()

    subscribedEvents := subscriber.SubscribedEvents()
    if nil == subscribedEvents {
        exception.Panic(
            exception.NewError("subscribed events may not be nil", exceptioncontract.Context{"subscriberType": subscriberType}, nil),
        )
    }

    if 0 == len(subscribedEvents) {
        exception.Panic(
            exception.NewError(
                "event subscriber declares no subscribed events",
                exceptioncontract.Context{
                    "subscriberType": subscriberType,
                },
                nil,
            ),
        )
    }

    eventNameList := make([]string, 0, len(subscribedEvents))
    for eventName := range subscribedEvents {
        if "" == eventName {
            exception.Panic(
                exception.NewError("event name may not be empty", exceptioncontract.Context{"subscriberType": subscriberType}, nil),
            )
        }

        eventNameList = append(eventNameList, eventName)
    }

    sort.Strings(eventNameList)

    plannedList := make([]plannedSubscriberRegistration, 0, len(eventNameList))

    for _, eventName := range eventNameList {
        subscribedEventList := subscribedEvents[eventName]
        if nil == subscribedEventList {
            exception.Panic(
                exception.NewError(
                    "subscribed event list may not be nil",
                    exceptioncontract.Context{"eventName": eventName, "subscriberType": subscriberType},
                    nil,
                ),
            )
        }

        /* an event name mapped to no subscribed events would register nothing while reporting success */
        if 0 == len(subscribedEventList) {
            exception.Panic(
                exception.NewError(
                    "subscribed event list may not be empty",
                    exceptioncontract.Context{
                        "eventName":      eventName,
                        "subscriberType": subscriberType,
                    },
                    nil,
                ),
            )
        }

        for index, subscribedEvent := range subscribedEventList {
            if true == exception.IsNil(subscribedEvent) {
                exception.Panic(
                    exception.NewError(
                        "subscribed event may not be nil",
                        exceptioncontract.Context{
                            "eventName": eventName,
                            "index":     index,
                        },
                        nil,
                    ),
                )
            }

            listener := subscribedEvent.Listener()
            if nil == listener {
                exception.Panic(
                    exception.NewError(
                        "subscribed event listener is required",
                        exceptioncontract.Context{
                            "eventName": eventName,
                            "index":     index,
                        },
                        nil,
                    ),
                )
            }

            config := subscribedEvent.Config()

            requireTags("ListenerConfig.Tags", eventName, config.Tags)

            plannedList = append(
                plannedList,
                plannedSubscriberRegistration{
                    eventName: eventName,
                    listener:  listener,
                    config:    config,
                },
            )
        }
    }

    return plannedList
}

type plannedSubscriberRegistration struct {
    eventName string
    listener  eventcontract.EventListener
    config    eventcontract.ListenerConfig
}
