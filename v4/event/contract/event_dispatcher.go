package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type ListenerRegistration struct {
    EventName  string
    ListenerId uint64
}

/* SubscriberRegistration identifies one installation of a subscriber: a zero-size subscriber cannot identify itself, since every zero-size value shares one address. */
type SubscriberRegistration struct {
    SubscriberId uint64
}

/* ListenerConfig is what a registration declares about its listener; the zero value is priority 0, unnamed, untagged, with the zero ListenerFailureConfig. */
type ListenerConfig struct {
    /* Priority orders the listeners of one event, the highest first; on InstallFloorListener it is the reserved floor. */
    Priority int `json:"priority"`

    /* Name is what inspection and the journal call the listener; empty takes the function's qualified name. */
    Name string `json:"name"`

    /* Tags name what the listener is, in its event owner's vocabulary. An event that declares one of them in EventConfig.TagsToRunAfterFailure runs this listener after a listener ahead of it failed; on an event that declares none, tags change nothing. A tag is non-empty, carries no whitespace or control character and appears once. */
    Tags []string `json:"tags"`

    /* Failure is what the listener declares about a dispatch that ends early. */
    Failure ListenerFailureConfig `json:"failure"`
}

/* ListenerFailureConfig is a listener's part in a dispatch that ends before its last listener, by a stop or by a failure; the zero value is neither required nor allowed to skip, replacing nothing after a failure. */
type ListenerFailureConfig struct {
    /* Required makes a dispatch that ends before this listener ran, by a stop or by a listener's failure, answer a RequiredListenerSkippedError, so a caller such as the http kernel fails closed. */
    Required bool `json:"required"`

    /* MaySkipRequiredListeners lets this listener stop the dispatch ahead of required listeners without the refusal, by StopPropagation or by answering a payload that stops on its answer, the http kernel's kernel.request, kernel.controller and kernel.exception payloads among them; it is not read when the listener failed. */
    MaySkipRequiredListeners bool `json:"maySkipRequiredListeners"`

    /* ReplacesResponseAfterFailure lets this listener, run after a failure through its tags, replace the response of a payload that guards it; without it the write is ignored; either way the kernel warns naming the listener. */
    ReplacesResponseAfterFailure bool `json:"replacesResponseAfterFailure"`
}

/* EventConfig is what the owner of an event name declares about its dispatch; the zero value declares nothing: the first failure ends the dispatch and no listener behind it runs. */
type EventConfig struct {
    /* TagsToRunAfterFailure are the listener tags that still run once a listener failed: every listener behind the failed one carrying at least one of them runs, in priority order, reads the failure through event.PriorFailureOf and has its own failure joined to it. A deliberate stop runs none of them. */
    TagsToRunAfterFailure []string `json:"tagsToRunAfterFailure"`
}

type EventDispatcher interface {
    AddListener(eventName string, listener EventListener, config ListenerConfig) ListenerRegistration

    /* InstallFloorListener reserves the bottom of one event's order for the listener that answers last, so a later registration at or below config.Priority is refused by name; a second installation answers false and adds nothing. */
    InstallFloorListener(eventName string, listener EventListener, config ListenerConfig) (ListenerRegistration, bool)

    RemoveListener(registration ListenerRegistration) bool

    /* DeclareEvent records what the owner of the event name declares. An event is declared once: a second declaration of the name is refused by name, whatever it carries, so two owners cannot disagree in silence. Listeners may be registered before or after it; a dispatch reads the declaration standing when it starts. */
    DeclareEvent(eventName string, config EventConfig)

    /* AddSubscriber installs every listener the subscriber declares and answers the registration that owns them; hold it to remove them. A value subscriber is installable, and one subscriber installed twice is two installations. */
    AddSubscriber(subscriber EventSubscriber) SubscriberRegistration

    /* RemoveSubscriber removes the listeners installed by one AddSubscriber call and answers how many were removed. An unknown registration removes nothing and answers zero. */
    RemoveSubscriber(registration SubscriberRegistration) int

    /* Dispatch runs the event's listeners in descending priority; the first failure ends it and only listeners carrying a tag of EventConfig.TagsToRunAfterFailure still run; the failures are joined in run order, and a required listener that did not run answers RequiredListenerSkippedError. */
    Dispatch(runtimeInstance containercontract.Runtime, event Event) (Event, error)

    /* DispatchName behaves like Dispatch for an event of the name and payload, stamped with the dispatcher's clock. */
    DispatchName(runtimeInstance containercontract.Runtime, eventName string, payload any) (Event, error)

    /* RegisteredEvents reports a point-in-time view of the registered listeners and what each declared; dispatch never depends on it. */
    RegisteredEvents() []RegisteredEvent
}
