# EVENT

The [`event`](../../event) package provides Melody’s deterministic event system: event objects, listener/subscriber registration, and event dispatch with stable ordering and propagation control.

## Scope

The event dispatcher is used by framework components (for example, the HTTP kernel emits lifecycle events). Dispatch requires a runtime instance to provide execution context.

## Subpackages

- [`event/contract`](../../event/contract)\
  Public contracts for events, listeners, subscribers, dispatcher, and inspector types.

## Responsibilities

- Provide event objects:
    - [`Event`](../../event/event.go)
    - [`NewEvent`](../../event/event.go)
    - [`NewEventFromEvent`](../../event/event.go)
- Provide a deterministic dispatcher with listener/subscriber management and an inspector:
    - [`EventDispatcher`](../../event/event_dispatcher.go)
    - [`NewEventDispatcher`](../../event/event_dispatcher.go)
    - [`AddListener` / `RemoveListener`](../../event/event_dispatcher.go)
    - [`AddSubscriber` / `RemoveSubscriber`](../../event/event_dispatcher.go), by a registration — `AddSubscriber` installs every listener the subscriber declares and answers the registration that owns them, the only handle on that installation; installing one subscriber twice makes two independent installations, a value subscriber is installable, and a nil one is refused
    - [`RegisteredEvents`](../../event/event_dispatcher.go), a method of [`eventcontract.EventDispatcher`](../../event/contract/event_dispatcher.go)
- Provide a dispatcher adapter that wraps an [`eventcontract.EventDispatcher`](../../event/contract/event_dispatcher.go):
    - [`EventDispatcherAdapter`](../../event/event_dispatcher_adapter.go)
    - [`NewEventDispatcherAdapter`](../../event/event_dispatcher_adapter.go)
- Provide container resolver helpers:
    - [`ServiceEventDispatcher`](../../event/service_resolver.go)
    - [`EventDispatcherMustFromResolver`](../../event/service_resolver.go)

## Container integration

The package defines the service name:

- [`ServiceEventDispatcher`](../../event/service_resolver.go) (`"service.event.dispatcher"`)

In the default application wiring, this service is registered by the application container setup to resolve to the kernel’s dispatcher (see [`application/application_container.go`](../../application/application_container.go)).

## Usage

The example below demonstrates dispatching a named event with an arbitrary payload from code that holds the runtime.

```go
package main

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    "github.com/precision-soft/melody/v4/exception"
)

type ProductCreatedPayload struct {
    ProductId string
}

func dispatchProductCreated(
    runtimeInstance containercontract.Runtime,
    productId string,
) {
    dispatcher := event.EventDispatcherMustFromRuntime(runtimeInstance)

    _, dispatchErr := dispatcher.DispatchName(
        runtimeInstance,
        "product.created",
        ProductCreatedPayload{
            ProductId: productId,
        },
    )
    if nil != dispatchErr {
        exception.Panic(
            exception.NewError("failed to dispatch product.created event", nil, dispatchErr),
        )
    }
}
```

## The first failure ends the dispatch

A dispatch runs the listeners of the event in priority order until one of them fails or stops propagation. A listener that fails — a returned error or a recovered panic alike — ends the dispatch: no listener behind it runs, unless it carries a tag the event declared to run after a failure (below), and the answer is that failure itself, so its type reaches the caller unchanged, reachable through `errors.Is` and `errors.As`. A listener that stops propagation ends it too, and the answer is nil. Either way a required listener behind the end is refused (below). Order is the protection: a listener below a gate that failed — the rate limit listener, the security resolution listener, the access control listener on `kernel.request` — never acts on a request the gate did not judge.

## Registering a listener

[`eventcontract.ListenerConfig`](../../event/contract/event_dispatcher.go) is what a registration declares, handed to `AddListener`, `InstallFloorListener` and a subscriber's `SubscribedEvent.Config()`: `Priority` (the highest first), `Name` (what inspection and the journal call the listener, the function's qualified name when empty), `Tags` and `Failure`, an [`eventcontract.ListenerFailureConfig`](../../event/contract/event_dispatcher.go) of `Required`, `MaySkipRequiredListeners` and `ReplacesResponseAfterFailure`, what the listener declares about a dispatch that ends early. The zero value is priority 0 with nothing declared. `RegisteredEvents` reports what each listener declared: `RegisteredListener.Config` is the `ListenerConfig` registered, its tags a copy, beside the resolved `ListenerName` and `RunsAfterFailure`, and `RegisteredEvent.Config` the `EventConfig` declared. `EventDispatcherAdapter.RegisteredEvents` is a point-in-time view, which a concurrent registration or removal is
observed mid-step in, and dispatch never depends on it; it lists what was registered or declared through the adapter, a listener added directly on the wrapped dispatcher being live but absent, and reads a declaration from the wrapped dispatcher, so an event declared there directly is reported too.

## Tags, and what still runs after a failure

A listener carries tags, `ListenerConfig.Tags`, naming what it is in its event owner's vocabulary (`cache`, `release`, `audit`). The owner of an event name — whoever defines its constant — declares once, through [`EventDispatcher.DeclareEvent(eventName, eventcontract.EventConfig{TagsToRunAfterFailure})`](../../event/contract/event_dispatcher.go), which tags still run after a failure. Once a listener failed, every listener behind it carrying at least one declared tag runs, in priority order; the others do not. Among those listeners the dispatch runs every one: a tagged listener's failure is joined to the first, and the next tagged listener still runs. The answer is the first failure itself when no tagged listener failed, otherwise the failures joined in run order, the first at index 0, each reachable through `errors.Is` and `errors.As` and through `Unwrap() []error`, the join reading already logged (`exception.IsAlreadyLogged`) only when every failure does, so the caller's record names
a failure no one logged beside one that was.

An event whose listeners are independent of each other, the work of several modules on `user.deleted` for example, declares the framework's one tag for it, [`event.TagRunsAfterFailure`](../../event/tags.go) (`melody.runs_after_failure`), and each of its listeners carries it: `EventConfig{TagsToRunAfterFailure: []string{event.TagRunsAfterFailure}}` beside `ListenerConfig{Tags: []string{event.TagRunsAfterFailure}}`. The dispatch is the tag form above and nothing else: every listener behind a failure carrying the tag runs in priority order, reads the failure through `event.PriorFailureOf` and has its own failure joined; a listener without it does not run; a deliberate stop still ends the dispatch; a `Required` listener carrying it runs behind the failure and is not reported skipped; and an event that declares nothing still ends at the first failure. One mechanism serves both a narrow vocabulary of the event's owner and the whole event, so there is no second switch for "every
listener": an event's owner opts in once, and a listener of another module opts in by carrying the constant, never a plain string.

A tagged listener reads what failed through [`event.PriorFailureOf(runtime)`](../../event/prior_failure.go), on the runtime the dispatcher hands it: the first failure, joined with the failures of the tagged listeners that ran before it; nil for every listener of a dispatch nothing failed in, the failed listener included, and for a runtime no dispatch handed. The listener receives the caller's event itself, so it type-asserts `*event.Event` or an event type of its own as any listener does, every write reaches the caller's event and `Dispatch` answers the caller's own value. The failure belongs to the dispatch that selected the listener: a dispatch started from inside a listener, over the runtime it was handed, reads no prior failure of the enclosing one, and its own failures never reach the enclosing listener's runtime. The failure `PriorFailureOf` answers is the very one the dispatch answers its caller, not a copy: a tagged listener that logs it through
`logging.LogError` or marks it with `exception.MarkLogged` has filed the caller's single record, and the caller writes none.

- **Declared once, by the owner.** A second `DeclareEvent` of a name is refused by name, an identical one included, so two owners cannot disagree in silence. Listeners register before or after it; a dispatch reads the declaration standing when it starts. The application declares the framework's own twelve events itself (see below), so on a framework event `DeclareEvent` is refused as already declared.
- **A tag** is non-empty, carries no whitespace or control character, appears once in its list and is in the `melody.` namespace only when the framework defines it, `melody.access_log`, `melody.cors`, `melody.security_headers` and `melody.runs_after_failure`, which userland binds through their constants; a refused one is refused at `AddListener`, `InstallFloorListener`, `DeclareEvent` and `AddSubscriber`, naming `ListenerConfig.Tags` or `EventConfig.TagsToRunAfterFailure`, a subscriber installing none of its listeners. Tags match exactly, case-sensitive; the slices are copied.
- **A tag no event declares, and a declared tag no listener carries, are nothing**: the two sides are written by different owners at different times. `RegisteredEvents` reports `Declared`, `Config.TagsToRunAfterFailure`, each listener's `Config.Tags` and `RunsAfterFailure`, and a declared event with no listener is listed; `debug:events --verbose` renders them.
- **A deliberate stop runs no tagged listener.** The stop flag is not read once a listener failed: a listener that failed and stopped counts as failed, and a tagged listener's stop does not cancel the tagged listener behind it.
- **An exit ends the cleanup pass too.** An `*exception.ExitError` or `ErrAbortHandler` raised by a tagged listener passes through at once, the tagged listeners behind it not running; since no caller receives the failures collected so far, the dispatcher files them itself, unless every one already reads logged. A panicking tagged listener is one more failure in the join, and the pass goes on.

### The framework's events

The framework owns twelve events: `kernel.request`, `kernel.controller`, `kernel.response`, `kernel.terminate`, `kernel.exception`, the six `security.*` events and `http.request.profile`. The application declares all twelve through `DeclareEvent` when `NewApplication` builds it, before any module or userland code holds the dispatcher, each with the framework's own tags followed by what `ApplicationConfig.Events` gives for that name and under the dispatcher's rules, so `DeclareEvent` on one of them is refused as already declared. The framework declares four tags of its own, `kernelcontract.ListenerTagKernelCors` (`melody.cors`) and `kernelcontract.ListenerTagKernelSecurityHeaders` (`melody.security_headers`) on `kernel.response` and `kernelcontract.ListenerTagKernelAccessLog` (`melody.access_log`) with `event.TagRunsAfterFailure` on `kernel.terminate`, so an application's own post-response listener carrying `event.TagRunsAfterFailure` runs there behind a failure without a declaration of
its own, the first three carried by the cors response listener, the security headers listener and the access log listener, so each still runs after a listener ahead of it failed: the cors and the security headers listeners only add headers, never the status or the body, and the access log only logs; the cors preflight listener on `kernel.request` is untagged and answers no preflight after a failure. `ApplicationConfig.Events` refuses a name that is not a framework event, and a tag the dispatcher refuses is answered naming `ApplicationConfig.Events["<name>"].TagsToRunAfterFailure`, the dispatcher's refusal as the cause; a framework tag on another framework event is declared. A kernel built on a dispatcher of its own declares nothing, and there the first failure ends the dispatch on every framework event.

### Writing a response after a failure

A listener running after a failure writes the response of `kernel.request`, `kernel.controller`, `kernel.response` and `kernel.exception`, or refuses on `kernel.request`, only through `ListenerConfig.Failure.ReplacesResponseAfterFailure`. Without it the write is ignored, the kernel answers as it would have and writes the warning `a listener's response replacement after a failure is refused` (`eventName`, `listenerName`, `write`, `refusedResponseStatus`, `servedResponseStatus` on `kernel.response`, where the standing response is served, `standingResponseStatus` elsewhere, `refusal`, `door`, `refusedBy: door`), closing the refused response. With it the write is served and the kernel writes `a listener replaced the response after a failure` (`eventName`, `listenerName`, `write`, `servedResponseStatus`, `replacedResponseStatus`, `refusal`), unless a required listener did not run, a second decision was attempted or no response is left, where the kernel fails closed and writes the refused
warning with `refusedBy` `requiredListenerSkipped`, `secondDecision` or `noResponse`; on `kernel.response` a skipped required listener leaves the response the failure left served. A listener's exit raised in the pass refuses every write recorded so far, `refusedBy: exit`, on `kernel.request`, `kernel.controller` and `kernel.exception`. Each response that lost is closed once, an exit raised in the pass included. Setting the standing response again is no write; changing the standing response in place (`SetStatusCode`, `SetBodyReader`) is not seen by the door. In a dispatch nothing failed in the door changes nothing. `debug:events --verbose` renders `yes (may replace)`.

| The listener                           | Listeners behind it | Tagged listeners behind it                  | Required listener behind it                                                                           | Answer                                |
|----------------------------------------|---------------------|---------------------------------------------|-------------------------------------------------------------------------------------------------------|---------------------------------------|
| returns nil                            | run                 | run (normal pass)                           | runs                                                                                                  | nil                                   |
| stops, returns nil                     | do not run          | do not run                                  | `RequiredListenerSkippedError` unless the stopper declared `MaySkipRequiredListeners`                 | nil or the refusal                    |
| fails (error or panic), stopped or not | do not run          | run, read `PriorFailureOf`, failures joined | `RequiredListenerSkippedError` (cause: the join) unless it ran as a tagged listener; opt-out not read | the failure, the join, or the refusal |

## Required listeners and failing closed

A listener may stop propagation, and the listeners behind it then do not run. That is the point of the mechanism, and it is also a way to skip a listener that was never optional — the security firewall's access-control listener, for instance, which sits on `kernel.request` at priority 20. `ListenerConfig.Failure.Required` closes that hole:

- A listener registered with `Failure.Required` must not be skipped. If another listener stops propagation or fails while a required listener behind it has not run, the dispatch returns an [`event.RequiredListenerSkippedError`](../../event/required_listener_skipped_error.go) instead of completing quietly; the failures travel as that refusal's cause. Its context names the listener that ended the dispatch under `stoppedByListener`, and [`event.StoppedBeforeDispatch`](../../event/required_listener_skipped_error.go) when the caller handed the event in already stopped, so no listener ran. A required listener that ran after the failure as a tagged one was not skipped.
- The explicit opt-out, `Failure.MaySkipRequiredListeners`, is for a listener that knowingly short-circuits past required listeners, by a stop or by answering a payload that stops on its answer. It licenses a stop, never a failure: a listener that fails and stops is refused as any other.

Both default off, so a dispatcher whose listeners declare nothing behaves exactly as it would without the mechanism. The security firewall registers its own access-control listener required, so an application using it is covered with no code change.

The http kernel is the consumer that acts on the error. On `kernel.request` and `kernel.controller` an answer or a refusal ends the dispatch, so a decision ahead of a required listener skips it unless its listener declares `Failure.MaySkipRequiredListeners`, as the framework's deciders do; the kernel answers `500` and does **not** serve a response a listener produced when the dispatch failed or skipped a required listener — a listener stopping propagation is entitled to answer the request, but not to answer it with access control never consulted, and a response set beside a failure is half made. A refusal a `kernel.request` listener made through `KernelRequestEvent.Refuse` before a later listener failed keeps its rendered status, unless a required listener was skipped or a second decision was attempted, which answer `500`: a failure ahead of the access control listener skips it, so a refusal made above that failure answers `500` too. It type-asserts the returned error itself rather
than reaching through the cause chain, so an application event dispatched *by* a listener, skipping a required listener of its own, stays an ordinary listener failure.

A listener that means to serve the request without authorization running should be registered below the access-control listener's priority. One that truly must answer above it says so with `Failure.MaySkipRequiredListeners`; a listener that must see every request sits above the deciders, or on `kernel.response` or `kernel.terminate`.

`debug:events --verbose` renders a `required` column, beside the `tags` and `after failure` columns, so whether the guarantee is armed can be read off the running application rather than inferred from the wiring code.

## A payload that ends the dispatch

A listener receives the event and writes to its payload, and the payload has no reference back to the event wrapping it. A payload that implements [`PropagationStopper`](../../event/contract/event.go) reports its own stop: the dispatcher reads it before each listener and after the last, beside the event's own stop, so a required listener behind it is refused the same way. The http kernel's `KernelRequestEvent` (an answer or a refusal), `KernelControllerEvent` and `KernelExceptionEvent` are such payloads: the first responder ends the dispatch. `KernelResponseEvent` is not, its chain replacing the response in turn.

## The floor of an event

`InstallFloorListener(eventName, listener, config)` gives the bottom of one event's order to the listener that answers last: it registers it and reserves `config.Priority` in one step, and from then on `AddListener` refuses by name, on that event, a listener at or below that priority, which could never run; a subscriber's listener goes through the same door. A listener registered before the floor stands and keeps its place, and a second installation adds nothing and answers false. The http kernel installs its built-in `kernel.exception` listener this way; it answers after every other listener, and not at all when an application listener before it failed, the kernel then rendering the error itself.

## Footguns & caveats

- Event names are validated for the empty string only. Whitespace-only names are not normalized by design.
- Dispatching requires a runtime instance (`Dispatch` / `DispatchName`), because listeners execute in a runtime context.
- Listener ordering is deterministic: listeners are sorted by priority, and dispatch uses a snapshot of listeners for the duration of the dispatch. A listener registered during a dispatch therefore does not run in that dispatch.
- **A failing listener ends the dispatch.** The listeners behind it do not run, and the caller receives the failure beside the dispatched event. A listener that only observes — reporting, metrics, an audit trail — journals its own failure and returns nil, so the listeners behind it still run. A release that must happen belongs in the store the entity lives in (a cascade, a transaction), or carries a tag its event declares to run after a failure.
- **A listener panic becomes an error.** It is recovered, logged with the panic value, its type and the stack — unless the panic value already reports itself logged —, and answered as the dispatch's failure, ending it as any failure does, so one misbehaving listener does not take the process down. An `*exception.ExitError` is the exception: it is re-raised unchanged, because the exit code belongs to whoever owns the process boundary; so is `net/http`'s `ErrAbortHandler`, matched by identity, re-raised for the http kernel to abort the connection silently.
- **An event is not reusable.** `Dispatch` returns the event object it was given, and propagation, once stopped, stays stopped: dispatching that same object again runs no listener at all. Build a fresh event per dispatch — `DispatchName` does.
- **`Event` is not safe for concurrent use.** The listeners of one dispatch run in sequence, so each sees the writes of the ones before it; dispatching one event value from two goroutines, or writing to it from a goroutine a listener started, races on the propagation flag.
- **A subscriber is installed by a registration.** `AddSubscriber` files an installation under a [`SubscriberRegistration`](../../event/contract/event_dispatcher.go) the dispatcher issues and answers it, and `RemoveSubscriber` takes it and removes that one installation. A subscriber's pointer is not an identity: a subscriber that carries no fields occupies no memory, and every zero-size allocation in Go answers one address, so two instances of such a type are one pointer. Filed under a registration, one subscriber installs any number of times, a value subscriber installs like any other, and the dispatcher keeps no reference to the subscriber of its own, only the listeners it installed, which keep it reachable when they are its methods.
- A listener running after a failure does not write the response of `kernel.request`, `kernel.controller`, `kernel.response` or `kernel.exception`, nor refuse on `kernel.request`, unless it declares `ListenerConfig.Failure.ReplacesResponseAfterFailure`; either way the kernel writes a warning naming it.
- A subscriber that declares no subscribed events, or an event name mapped to an empty list, is refused rather than registered as nothing.
- The dispatcher adapter hands each listener **the dispatched event itself**, or its view after a failure (above), exactly as the plain dispatcher does, so a custom event type stays type-assertable through the adapter and a field a listener writes is seen by the caller. `RegisteredEvents` on the adapter lists only the events whose listeners were registered or which were declared through the adapter; for those it reports the declaration the wrapped dispatcher holds, one made directly on the wrapped dispatcher included, since that is the one the dispatch reads.

## Userland API

### Contracts (`event/contract`)

- [`type Event`](../../event/contract/event.go)
- [`type EventListener`](../../event/contract/event_listener.go)
- [`type EventSubscriber`](../../event/contract/event_subscriber.go)
- [`type SubscribedEvent`](../../event/contract/event_subscriber.go)
- [`type ListenerRegistration`](../../event/contract/event_dispatcher.go)
- [`type SubscriberRegistration`](../../event/contract/event_dispatcher.go)
- [`type EventDispatcher`](../../event/contract/event_dispatcher.go)
- [`type ListenerConfig`](../../event/contract/event_dispatcher.go)
- [`type ListenerFailureConfig`](../../event/contract/event_dispatcher.go) (`Required`, `MaySkipRequiredListeners`, `ReplacesResponseAfterFailure`) — `ListenerConfig.Failure`
- [`type EventConfig`](../../event/contract/event_dispatcher.go)
- [`type PropagationStopper`](../../event/contract/event.go)
- [`type RegisteredEvent`](../../event/contract/event_dispatcher_inspector.go)
- [`type RegisteredListener`](../../event/contract/event_dispatcher_inspector.go)
- [`const RegisteredListenerSourceListener`](../../event/contract/event_dispatcher_inspector.go) (`"listener"`)
- [`const RegisteredListenerSourceSubscriber`](../../event/contract/event_dispatcher_inspector.go) (`"subscriber"`)

### Implementations (`event`)

- [`type Event`](../../event/event.go)
    - [`NewEvent(name string, payload any, timestamp time.Time) *Event`](../../event/event.go)
    - [`NewEventFromEvent(eventcontract.Event) *Event`](../../event/event.go)
- [`type EventDispatcher`](../../event/event_dispatcher.go)
    - [`NewEventDispatcher(EventDispatcherConfig) *EventDispatcher`](../../event/event_dispatcher.go) — `EventDispatcherConfig{Clock}`, the system clock when nil, a typed nil refused
    - [`(*EventDispatcher).AddListener(eventName string, listener eventcontract.EventListener, config eventcontract.ListenerConfig) eventcontract.ListenerRegistration`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).RemoveListener(registration eventcontract.ListenerRegistration) bool`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).AddSubscriber(subscriber eventcontract.EventSubscriber) eventcontract.SubscriberRegistration`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).RemoveSubscriber(registration eventcontract.SubscriberRegistration) int`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).Dispatch(runtimeInstance containercontract.Runtime, event eventcontract.Event) (eventcontract.Event, error)`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).DispatchName(runtimeInstance containercontract.Runtime, eventName string, payload any) (eventcontract.Event, error)`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).RegisteredEvents() []eventcontract.RegisteredEvent`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).InstallFloorListener(eventName string, listener eventcontract.EventListener, config eventcontract.ListenerConfig) (eventcontract.ListenerRegistration, bool)`](../../event/event_dispatcher.go)
    - [`(*EventDispatcher).DeclareEvent(eventName string, config eventcontract.EventConfig)`](../../event/event_dispatcher.go)
- [`type EventDispatcherAdapter`](../../event/event_dispatcher_adapter.go)
    - [`NewEventDispatcherAdapter(eventcontract.EventDispatcher) *EventDispatcherAdapter`](../../event/event_dispatcher_adapter.go) — a nil dispatcher is refused
- [`PriorFailureOf(containercontract.Runtime) error`](../../event/prior_failure.go) — the failure a tagged listener runs behind, nil in a dispatch nothing failed in
- [`TagRunsAfterFailure`](../../event/tags.go) — `melody.runs_after_failure`, the tag of a listener that does not depend on the listeners ahead of it; it runs behind a failure on an event that lists it in `EventConfig.TagsToRunAfterFailure`, `kernel.terminate` among them
- [`type RequiredListenerSkippedError`](../../event/required_listener_skipped_error.go) — built by the dispatcher alone; the cause joins the dispatch's failures, nil when none failed
- [`const StoppedBeforeDispatch`](../../event/required_listener_skipped_error.go) (`"stoppedBeforeDispatch"`) — the `stoppedByListener` of that refusal for an event dispatched already stopped

### Container helpers (`event`)

- [`const ServiceEventDispatcher`](../../event/service_resolver.go)
- [`EventDispatcherMustFromRuntime(containercontract.Runtime) eventcontract.EventDispatcher`](../../event/service_resolver.go)
- [`EventDispatcherFromRuntime(containercontract.Runtime) (eventcontract.EventDispatcher, error)`](../../event/service_resolver.go) and [`EventDispatcherFromResolver`](../../event/service_resolver.go) — the resolution's error where the `Must…` twin panics
- [`EventDispatcherMustFromResolver(context.Context, containercontract.Resolver) eventcontract.EventDispatcher`](../../event/service_resolver.go)
