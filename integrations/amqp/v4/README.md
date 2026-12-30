# Melody AMQP integration (v4)

A durable, transport-agnostic [`messagebus`](https://github.com/precision-soft/melody) transport backed by RabbitMQ (AMQP 0-9-1), built on [`rabbitmq/amqp091-go`](https://github.com/rabbitmq/amqp091-go).

It implements `messagebus/contract.Transport`, so a Melody message bus can route messages to RabbitMQ for asynchronous, cross-process handling, and the `melody:messagebus:consume` worker can drain them.

## Version lines

This integration ships for the third and the fourth major (`github.com/precision-soft/melody/integrations/amqp/v4`); no v1 or v2 bindings are currently planned.

## Installation

```bash
go get github.com/precision-soft/melody/integrations/amqp/v4
```

```go
import amqp "github.com/precision-soft/melody/integrations/amqp/v4"
```

## Parameters

The module registers no parameter and declares no key: the application declares its own key for the dsn, `Secret` since the dsn carries the credentials, and builds the connection and the transports from that key's parameter before it registers the module. A transport whose `Prefetch` is left out takes 10.

## Usage

### Open a connection

```go
provider := amqp.NewProvider(configuration.Kernel().Namespace(), amqp.ProviderConfig{})

/* AMQP_DSN is declared in ApplicationConfig.EnvironmentKeys, feeding app.amqp.dsn, Secret */
connection, openErr := provider.Open(runtimeInstance, configuration.MustGet("app.amqp.dsn").MustString())
if nil != openErr {
    return openErr
}
defer func() {
    _ = connection.CloseWithContext(closeContext)
}()
```

`Open` dials under the runtime's context and answers the connection's owner, `*amqp.Connection`: `connection.Raw()` reaches the client's `*amqp091.Connection`, and `connection.CloseWithContext(closeContext)` is its one close, idempotent, arming a deadline on the socket and returning within the close timeout the owner carries, within the caller's deadline, plus a 250 ms grace, even behind a shutdown the client already began, since the client's plain `Close` is an RPC over the send locks and never returns over a wedged socket. A connection dialled outside a provider is wrapped with `amqp.NewConnection(raw, amqp.ConnectionConfig{CloseTimeout: …})`, 30s when left out. Every later call answers the first one's error, and a connection the client already closed, a broker that dropped it among them, closes as nil.

`NewProvider(namespace, ProviderConfig)` takes the application namespace first, `MELODY_NAMESPACE` read as `configuration.Kernel().Namespace()`, a namespace outside `config.ValidateNamespace` panicking naming the argument: a backplane built through the provider derives its default exchange from it, `<namespace>.sse`. A transport's queue, exchange and routing key are the application's own and never take the namespace, since renaming them is a broker migration.

`ProviderConfig` takes six fields, each left out its default:

| Field            | Default             | Rule                                                                                                                                                                                                                                                                                       |
|------------------|---------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `Heartbeat`      | 10s                 | the interval the client and the broker prove the connection alive at; at least 1s since the client reads a shorter one as the server's choice, unlimited refused; a `heartbeat` in the dsn wins over it, in seconds, and `heartbeat=0` leaves the broker's own, so leave it out of the dsn |
| `Reconnect`      | the package backoff | the backoff every transport and backplane built through the provider starts from (see [Auto-reconnect](#auto-reconnect))                                                                                                                                                                   |
| `CloseTimeout`   | 30s                 | each stretch of a close that cannot observe its signal; at least 1ms, unlimited refused; carried by every connection the provider opens and inherited by the transports and backplanes it builds                                                                                           |
| `DialTimeout`    | 30s                 | one dial and its handshake, within the caller's context; at least 1ms, unlimited refused; it replaces the dsn's `connection_timeout`, which only the client's own dial reads                                                                                                               |
| `TlsConfig`      | the client's        | the TLS session of an `amqps` dsn, copied at `NewProvider` and cloned for every dial; a dsn that is not `amqps` beside it is refused naming the field                                                                                                                                      |
| `ConnectionName` | the client's        | what the broker's management view shows, beside the client's own properties; at most 255 bytes with no control character                                                                                                                                                                   |

A value outside its rule panics at `NewProvider` naming the field. A plain `amqp://` dsn whose host is not `localhost` or a loopback address is named once per host of the provider by the warning `amqp.plaintextDsn` (`BootWarningNamePlaintextDsn`), naming the host and never the dsn: the credentials and every message cross the network in clear. `Open` writes it in the runtime's journal; a `Dialer` writes it at a dial, in the journal of the first runtime the transport served (its first `Send` or `Receive`), and for a server-sent-event backplane, whose listener dials before any runtime reaches it, through `ServerSentEventBackplaneConfig.Logger`. The once is the provider's, so two applications in one process each write their own line. An `amqps` dsn is the remedy; the module declares the code, so `MELODY_BOOT_WARNINGS_IGNORED` may name it for a broker reached over a network the deployment trusts; the backplane's line does not read that key, having no configuration, and is left out only by
an `amqps` dsn. A context already done refuses before the dial; one that ends during the dial or the handshake closes the socket, and the refusal carries the context's cause beside the redacted dial error.

### Register message types

The transport serializes the message body as JSON and stores the message type name in the `x-message-type` header so the consumer can reconstruct the concrete Go type.

```go
registry := amqp.NewMessageRegistry()
amqp.RegisterMessage[WelcomeEmail](registry, "welcome_email")
```

Register the same value type your handlers are registered for (the message bus locates handlers by exact Go type); a nil registry, an empty name and an interface type, which no dispatched message carries and no decode can build, are refused by panic naming them. `registry.Names()` answers the registered names, sorted, for a topology declared from the same list.

### Build a transport

```go
provider := amqp.NewProvider(configuration.Kernel().Namespace(), amqp.ProviderConfig{})

transport := provider.NewTransport("welcome_email", registry, amqp.FromConnection(connection), amqp.TransportConfig{
    Prefetch: bound.Of(10),
})
```

A transport and a backplane are built through the provider, `provider.NewTransport` and `provider.NewServerSentEventBackplane`, so they take the provider's namespace, reconnect backoff and close timeout.

The queue, the registry and the connection source are the constructor's arguments, an empty queue, a nil registry or the zero `ConnectionSource` refused naming the argument. A source is built by exactly one of three doors: `amqp.FromConnection(connection)` lends the transport a connection it never closes, whose loss is terminal, and `amqp.FromDialer(dialer)` hands it a dialer it runs on first use and after every loss, owning and closing each connection it dials (see [Auto-reconnect](#auto-reconnect)), and `amqp.FromShared(shared)` has it ride a connection beside other transports and backplanes (see [One connection for several queues](#one-connection-for-several-queues)); a nil connection, dialer or shared connection is refused at the door. `Prefetch` is the unacknowledged deliveries the broker hands the consumer at once: 10 when left out, at least 1 and at most 65535, the wire's limit, refused above it since `channel.Qos` would wrap 65536 onto 0, which RabbitMQ reads as unlimited. `PublishReturnBuffer` buffers the broker's returns, 16 when left out, at least 1. A limit outside its rule panics at construction naming the field.

`TransportConfig.ExchangeKind` is the kind `Exchange` is declared with, `amqp.DefaultExchangeKind`, direct, when left out, one of direct, fanout, topic and headers, refused beside no `Exchange`; `TransportConfig.QueueSuffixes` names the queues declared beside the queue, `<queue>.dlx`, `<queue>.dlq` and `<queue>.delay` (`DefaultDeadLetterExchangeSuffix`, `DefaultDeadLetterQueueSuffix`, `DefaultDelaySuffix`) when left out, a dead-letter queue suffix equal to the delay suffix or to a delay bucket's, `.delay.5000ms` beside the default buckets, refused; `TransportConfig.RepublishAttempts` bounds the publishes of one requeue, 3 by default, at least 1. Changing a suffix or the kind of an existing exchange is a migration of the broker's topology: the broker refuses to redeclare an exchange under another kind.

A `Receive` ended by its runtime's context cancels its broker consumer, tagged `amqp.ConsumerTagPrefix` and a number, and requeues every delivery it pulled and never handed out, so the next `Receive` of a long-lived process (`melody:messagebus:consume --limit` under the cron runner) receives them; the envelopes it did hand out are still acknowledged on the same channel.

### Configure a publisher

Wire the transport into a dispatch bus by routing your message types to it, then dispatch:

```go
locator := messagebus.NewHandlerLocator()
messagebus.RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, welcome WelcomeEmail, envelope messagebuscontract.Envelope) error {
    return nil
})

routing := messagebus.NewRouting()
messagebus.RouteType[WelcomeEmail](routing, "async", transport)

dispatchBus := messagebus.NewManager(
    "default",
    []messagebuscontract.Middleware{
        messagebus.NewSendMessageMiddleware(routing),
        messagebus.NewHandleMessageMiddleware(locator, messagebus.HandleMiddlewareConfig{}),
    },
    messagebus.ManagerConfig{},
)

dispatchBus.Dispatch(runtimeInstance, WelcomeEmail{UserId: 1, Address: "user@example.com"}, messagebuscontract.DispatchOptions{})
```

A routed type is published to RabbitMQ and the dispatch returns immediately; an unrouted type falls through to the handle middleware and runs inline.

### Configure a consumer

The framework registers `melody:messagebus:consume` itself. It resolves at run time the bus registered as `messagebus.ServiceConsumeBus` (the shared `messagebus.ServiceBus` when there is none) and the transport map registered through `messagebus.RegisterTransports`. The retry policy is `ApplicationConfig.MessageBus.Retry`. Register a handle-only consume bus and the transports in your `RegisterServices`:

```go
registrar.RegisterService(
    messagebus.ServiceConsumeBus,
    func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
        return messagebus.NewManager(
            "default.consume",
            []messagebuscontract.Middleware{
                messagebus.NewHandleMessageMiddleware(locator, messagebus.HandleMiddlewareConfig{}),
            },
            messagebus.ManagerConfig{},
        ), nil
    },
    container.RegisterOptions{},
)

messagebus.RegisterTransports(registrar, map[string]messagebuscontract.Transport{"async": transport})
```

Set the retry policy on the application:

```go
application.NewApplication(ctx, application.ApplicationConfig{
    MessageBus: application.MessageBusConfig{Retry: messagebus.RetryPolicy{MaxRetries: bound.Of(3)}},
})
```

Then run it as a long-lived worker:

```bash
app melody:messagebus:consume --transport=async
app melody:messagebus:consume --transport=async --concurrency=8
```

`--transport` selects which entry of the transports map to drain; `--concurrency` runs that many worker goroutines reading the same queue.

### Routing keys

The transport binds one queue and uses a single, static routing key — there is no per-message routing key. Message types are routed to transports in the bus layer (the `Routing` built above), not by an AMQP routing key.

- **No `Exchange` (default):** the transport publishes to the default exchange using the queue name as the routing key — a direct delivery to the queue. The `RoutingKey` field is ignored.
- **With `Exchange` set:** the transport declares it with `ExchangeKind`, `direct` when left out, binds its queue to the exchange with `RoutingKey`, and publishes to `(Exchange, RoutingKey)`. A requeue (`Nack` with `Requeue`) goes through the default exchange to the queue itself, delayed or not, so another queue bound to the exchange never receives a retry. To deliver different message types to different queues, build one transport per destination (each with its own `Queue`/`RoutingKey`) and map the types to them.

### Plug-and-play registration

Register the connection and the transports through the module, and resolve them from many services:

```go
ctx := resolver.Runtime().Context()

connection := amqp.ConnectionMustFromResolver(ctx, resolver)
transport := amqp.TransportMustFromResolver(ctx, resolver, "async")
```

Code that holds a runtime reads the connection with `amqp.ConnectionMustFromRuntime(runtimeInstance)`; the transports are read by the provider that builds the bus.

One `RegisterModule` call wires the connection service and the named transport services, each a factory run at first resolution, so a transport over the shared connection resolves it:

```go
app.RegisterModule(amqp.NewModule(amqp.ModuleConfig{
    Connection: func(resolver containercontract.Resolver) (*amqp.Connection, error) {
        return provider.Open(resolver.Runtime(), dsn)
    },
    ConnectionBuiltAtBoot: true,
    ConnectionBootFailure: container.BootFailureFailsBoot,
    Transports: map[string]func(resolver containercontract.Resolver) (*amqp.Transport, error){
        "async": func(resolver containercontract.Resolver) (*amqp.Transport, error) {
            connection := amqp.ConnectionMustFromResolver(resolver.Runtime().Context(), resolver)

            return provider.NewTransport("welcome_email", registry, amqp.FromConnection(connection), amqp.TransportConfig{}), nil
        },
    },
}))
```

The container closes the connection through its owner's close, under the teardown's budget and the close timeout the owner carries, every transport first; the module has no close timeout of its own. A nil entry of `Transports`, the trace of a discarded constructor error, fails the boot naming the transport, and a factory answering no transport and no error fails its resolution; an empty `ModuleConfig{}` registers nothing. `ConnectionBuiltAtBoot` builds the connection inside `Boot`, under the boot runtime, so an unreachable broker is known before the first request, `ConnectionBootFailure` being the registrar's boot failure mode of that build, `BootFailureWarns` when left out; `ConnectionBuiltAtBoot` with no `Connection`, and a `ConnectionBootFailure` with no connection built at boot, are refused at boot naming the field. In the warning mode a cli process builds the connection at its first use; `BootFailureFailsBoot` dials in every process, a command included, and fails its boot when the
broker does not answer. A broker that does not answer at all holds the boot for the provider's `ProviderConfig.DialTimeout`, 30s when left out, before the warning or the refusal.

### Auto-reconnect

A transport handed `FromConnection` stops its consumer when that connection drops (run it under a process supervisor). To let the transport recover on its own, hand it a dialer instead — `Provider.Dialer(dsn)` builds one from the DSN, refusing an empty dsn, or a TLS configuration beside a plain one, when it is built:

```go
provider := amqp.NewProvider(configuration.Kernel().Namespace(), amqp.ProviderConfig{})

transport := provider.NewTransport("welcome_email", registry, amqp.FromDialer(provider.Dialer(dsn)), amqp.TransportConfig{
    Prefetch: bound.Of(10),
})
```

The transport dials on first use. When the consume channel is lost, the delivery loop re-dials and re-subscribes with bounded exponential backoff and resumes on the **same** output channel, so the `melody:messagebus:consume` worker keeps running across a broker restart. The publish path drops a dead channel and retries once. A `Dialer` is `func(dialContext context.Context) (*amqp.Connection, error)`: the transport runs it on a goroutine of its own and cancels its context when `CloseWithContext` stops waiting for it, so a dialer of your own dials under that context; one answering neither a connection nor an error is refused as a failed dial. One dial runs at a time: a send, a consume or a backplane publish arriving while it runs waits for its outcome, under its own context (a send's `CallTimeout`; a backplane publish's caller context and `ServerSentEventBackplaneConfig.CallTimeout`, the earlier ending the wait as the publish's own refusal, not retried), and then uses the connection it
installed; after a failure a send dials again, while a backplane publish or listener is answered the failure of the dial it waited for. The backplane runs every dial, the one a publish starts included, on a goroutine of its own, so the publish that starts it waits for it as a joining one does. `CloseWithContext` stops the reconnect loop and closes only connections the transport itself dialed — never one handed through `FromConnection`.

### One connection for several queues

Transports built over `FromDialer` open a connection each. `Provider.NewSharedConnection` gives them one, dialled on first use and dialled again after a loss, once for all of them:

```go
publishing := provider.NewSharedConnection(provider.Dialer(dsn), amqp.SharedConnectionConfig{})
consuming := provider.NewSharedConnection(provider.Dialer(dsn), amqp.SharedConnectionConfig{})

orders := provider.NewTransport("orders", registry, amqp.FromShared(publishing), amqp.TransportConfig{})
ordersWorker := provider.NewTransport("orders", registry, amqp.FromShared(consuming), amqp.TransportConfig{})
invoicesWorker := provider.NewTransport("invoices", registry, amqp.FromShared(consuming), amqp.TransportConfig{})
```

- Each transport keeps its own channels, backoff and `CloseTimeout`; its `CloseWithContext` closes its channels and leaves the connection to the others.
- The shared connection is yours: call its `CloseWithContext` after the components that ride it. Registered as a container service the transports resolve, it is closed after them. Once closed, a send is refused with `messagebus.ErrTransportClosing` and a consumer ends with an error naming the shared connection.
- A publish write the broker does not read within the `CallTimeout` cuts the connection for every component on it, since the blocked write already holds the socket they all write to; the refusal carries `connection: shared`, and each of them comes back over the next dial.
- Publish on one shared connection and consume on another: RabbitMQ stops reading a connection that publishes too fast, and the acknowledgements of a consumer on that connection wait with it.
- `SharedConnectionConfig.DialTimeout` bounds one dial, 30s when left out; `CloseTimeout` is the provider's when left out. A component waits for a dial under its own `DialTimeout` too, and the dial goes on for the others when one leaves.

### Reconnect backoff

The backoff window is tunable through a [`ReconnectConfig`](./reconnect_config.go), whose one field `Backoff` is a `bound.Backoff`: `Initial` 1s and `Max` 30s, at least 1ms, unlimited refused, and `Factor` 2, exactly 1 a constant backoff; the wait after attempt n is `Initial × Factor^(n-1)`, capped at `Max`. Set it once for every transport and backplane the provider builds with `ProviderConfig.Reconnect` — and override it for a single transport through `TransportConfig.Reconnect`:

```go
provider := amqp.NewProvider(configuration.Kernel().Namespace(), amqp.ProviderConfig{
    Reconnect: amqp.ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second), Max: bound.Of(time.Minute), Factor: 1.5}},
})

transport := provider.NewTransport("welcome_email", registry, amqp.FromDialer(provider.Dialer(dsn)), amqp.TransportConfig{
    Reconnect: amqp.ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(500 * time.Millisecond), Max: bound.Of(10 * time.Second)}},
})
```

A field left out keeps what the layer under it resolved — the provider's for a component it built, the default for the provider's own. The merged backoff is judged whole: an initial backoff above the cap is refused naming both fields, including a cap a transport lowers under an inherited initial, and a `Backoff.Factor` below 1 or NaN is refused, since it would decay the wait toward zero and turn an outage into a reconnect storm. The backoff only resets once a subscription has lived at least the initial backoff. `CloseTimeout` is inherited the same way: a transport or a backplane built through the provider takes the provider's when its own is left out.

The **write** of a `Send` is bounded by `TransportConfig.CallTimeout` (30s when left out, sized like the close join to a full amqp handshake, at least 1ms, unlimited refused). The amqp client discards the context it is handed for the write and holds its send locks across the blocking socket write, so a broker that stops reading its socket — a resource alarm, a half-dead peer — would otherwise hold that send, every later send and `CloseWithContext` for good; the confirmation wait that follows the write is bounded by `TransportConfig.ConfirmationTimeout`, the resolved `CallTimeout` when left out and at most it, and a confirmation cut short by it is ambiguous — the message is on the wire — and is not retried; it fails the send marked by `exception.MarkInfrastructureFailure`, as an unreachable broker does. A write that outlives the timeout fails as a channel fault: on a connection the transport dialed itself (a `Dialer`) the connection is cut with a socket deadline — the one door the
client leaves open once its locks are held — and the send's one retry redials; on a connection you passed in, which the transport must not cut, sends are refused at once until that write returns, by your hand or never, and `CloseWithContext` reports the write it could not end. The same applies to a shared connection you close yourself: close it through `connection.CloseWithContext(ctx)`, which arms a deadline on the socket and returns within the bound (the close timeout the owner carries, the provider's `CloseTimeout`, 30s by default, within your deadline) plus a 250 ms grace even behind a shutdown the client already began, because the client's plain `Close` is an RPC over the same locks and never returns over a wedged socket. The connection the module registers is closed by the container the same way, under the teardown's budget. A write the cut of a dialed connection did not free is left to end with that connection: its channel is not closed, and sends are refused at once until the
write returns. When the transport's or the backplane's `CloseWithContext` finds a publish write still in flight on a connection it dialed itself, it cuts that connection at once and always answers an error naming the cut, `amqp connection close cut a publish write in flight; the publish was abandoned`, wrapping the client's own answer, an i/o timeout or `amqp091.ErrClosed`, whichever the client gave; an `ErrClosed` from a close that cut nothing is not reported.

`CallTimeout` bounds the write of a send. The dial a send's first use of a connection starts runs on the transport's own goroutine under `DialTimeout` and the dialer's own `DialTimeout`: a caller whose context ends first stops waiting and is answered at once, and the dial goes on to install the connection the next send finds, a dial landing after the close began being closed instead. The channel open that follows, with the topology declare and the confirm-mode switch (the qos for a receive), takes no context in the client, so it ends at `CallTimeout` or with the caller's context, and a channel the broker answers later is closed within `CallTimeout` off the caller's path. A receive's `basic.consume` and the `basic.cancel` of a subscription its runtime ended are bounded by `CallTimeout` too: an unanswered one resets the consume channel, so the broker requeues what it held, and the receive retries as after any failed subscribe. One channel open runs at a time on a connection, a second
waiting for the first; an open whose caller's context ended keeps its turn until it answers or `CallTimeout` from its start runs out, so a healthy open a cancelled caller left refuses nobody, and an open abandoned unanswered at `CallTimeout` stays pending until the broker answers it or the connection closes: meanwhile every further open on that connection, a send's, a receive's and both backplane halves', is refused at once with `amqp.ErrChannelOpenPending`, no goroutine started, so a broker that stopped answering holds one abandoned open per connection of each transport or backplane and not one per send; a call that needs a channel while an open of the same owner is in flight waits for it under its context alone before its own budget starts. A send refused so is marked by `exception.MarkInfrastructureFailure`, an outage, so the outbox relay hands its message back uncharged; a connection that replaces the closed one starts with nothing pending. In `CloseWithContext` `CallTimeout`
bounds only the wait for the publishes in flight; every other stretch of the close — the consume join, the channel closes, the close of a connection the transport dialed itself and of a dial that lands after the close began — is bounded by `CloseTimeout`, so a short `CallTimeout` does not shorten a teardown and `CloseTimeout` is the one knob of how long a connection's close may take. The backplane splits its close the same way.

| Field                 | Bounds                                                                                       | Left out          |
|-----------------------|----------------------------------------------------------------------------------------------|-------------------|
| `CallTimeout`         | a send's wait for its turn on the publish channel and its write; the publish join of a close | `30s`             |
| `ConfirmationTimeout` | the wait for the broker's confirmation once the write returned, at most `CallTimeout`        | the `CallTimeout` |
| `DialTimeout`         | a dial the transport runs on its own, past the caller that started it                        | `30s`             |
| `CloseTimeout`        | every close stretch that cannot observe its signal, an owned connection's close included     | `30s`             |

Each is at least 1ms, unlimited refused. The confirmation wait holds the publish channel's turn, since a returned unroutable message carries no delivery tag and is matched to its publish by that order, so a send queued behind it waits under `CallTimeout`; a `ConfirmationTimeout` above `CallTimeout` is refused naming the field. A broker that confirms slowly under load, a quorum queue waiting for its majority, takes a larger `CallTimeout`, and a shorter `ConfirmationTimeout` fails an unconfirmed send sooner without shortening the write's bound.

The publish channel runs in **publisher-confirm mode**: `Send` (and the retry re-publish) reports success only after the broker acknowledged the message, and a mandatory publish that comes back as unroutable (for example the queue was deleted) or is nacked by the broker (for example a `max-length` policy with `reject-publish`) surfaces as an error instead of being silently discarded. A nack is not retried in line on its healthy channel, but the retry re-publish keeps trying through it under the reconnect backoff, up to its attempt count, instead of giving the delivery up at the first nack. This also protects the retry path — a re-published message is confirmed before the original delivery is acked, so a broker-side discard can never drop a message between requeues. Confirm mode and the mandatory flag have no door, by design: a publish that may vanish in silence is the loss the transport exists to prevent, and an application that accepts it publishes through a channel of its own.

A failed `Send` is marked with `exception.MarkInfrastructureFailure` — an outage, answered 503 with Retry-After by the http kernel and handed back uncharged by the outbox relay — unless it is the broker's verdict on the message (an unroutable return, a channel the broker closed over a live connection), a failure the caller's own context explains, or a send on a transport that is closing. A nack (a `reject-publish` overflow, an internal queue error, a quorum queue without a majority) says the broker could not take the message now and nothing about the message, so it is an outage like an unreachable broker and is marked; the outbox relay's probe still charges the nacked row when the same transport delivers the next row, so one transport fanning out to several queues, one of them full, still charges the full queue's head row. A nack does not mean no queue took the message: a publish an exchange routes to several queues is nacked when one of them, full under `reject-publish`, refuses it,
and is still enqueued in every other, so each further attempt on a nack — the retry re-publish's, the outbox relay's outage passes — delivers one more copy to those queues.

## Dead-lettering and retries

By default the transport declares a dead-letter exchange (`<queue>.dlx`) and queue (`<queue>.dlq`), and points the main queue at it via `x-dead-letter-exchange`; `DeadLetterDisabled: true` declares neither. A queue declared earlier without that argument makes the default declare fail with `PRECONDITION_FAILED` (406), the error's context naming `TransportConfig.DeadLetterDisabled`: drain and delete the queue so it is declared again, or keep its arguments with the door, deleting the `<queue>.dlx` exchange and the `<queue>.dlq` queue the refused default declare left behind. With the door already set, a 406 names no door: the queue differs in another argument.

The `<queue>.dlq` queue grows without end by default. `TransportConfig.DeadLetterMaxLength` (a `bound.Count`, at least 1) declares it with `x-max-length`, the broker dropping the oldest dead letter past it, and `TransportConfig.DeadLetterTtl` (a `bound.Duration`, 1ms to the 32-bit millisecond limit, whole milliseconds) with `x-message-ttl`; each left out declares no argument, so a transport that sets neither declares the queue exactly as before, and the main queue never carries them. Either one beside `DeadLetterDisabled` is refused naming the field. Setting, changing or dropping a cap on a `.dlq` the broker already holds is a migration of that queue: the declare fails with `PRECONDITION_FAILED` (406), the error's context naming both fields under `fields`, until the operator applies the cap through a broker policy and leaves the fields out, which needs no stop, or drains and deletes `<queue>.dlq` with every consumer of the queue stopped and starts only the new version afterwards: a
consumer that still runs declares nothing until it opens a channel again, and the broker discards each message it dead-letters meanwhile.

- A handler success acknowledges the delivery (`Ack`).
- The budget counts the failures the worker survives. A message whose handler ends the process, a panic in a goroutine it started, the system's memory limit or `os.Exit`, is delivered again with the count it had, so it never reaches `<queue>.dlq` and stops each worker that takes it. A worker that restarts again and again on one message is the sign: stop the workers, take the message off the head of the queue with the RabbitMQ management page, then start them. Recover inside a goroutine a handler starts.
- A delivery waits unacknowledged while the ones before it are handled, and RabbitMQ takes back what is unacknowledged past its `consumer_timeout`, 30 minutes by default on the versions and queue types that enforce it, so the message runs again. Keep `Prefetch` times the handler's time, divided by `--concurrency`, well under it: `bound.Of(1)` for work of minutes. A `--concurrency` above `Prefetch` gains nothing.
- A handler failure is retried under the consumer's `RetryPolicy` (max retries, base delay, optional dead-letter transport). The transport re-publishes the message carrying an incremented `x-redelivery-count` header, so the retry count survives across deliveries instead of relying on the broker's one-shot `redelivered` flag; a `DelayStamp` parks the message in a delay queue that dead-letters back to the main queue, so retries are spaced out by the configured backoff (see [Delay buckets](#delay-buckets) below). Once the retries are exhausted the message is `Nack`ed without requeue so the broker routes it to the dead-letter exchange.
- A message moved from `<queue>.dlq` into the main queue by hand keeps the counters the transport wrote on it: `x-redelivery-count`, the retries it spent, and `x-dead-letter-attempt-count`, the hand-overs to the failure transport that failed. Republished as it is, it arrives with its retry budget spent and is dead-lettered again at its first failure. The three names are fixed in this major and exported as `amqp.HeaderRedeliveryCount`, `amqp.HeaderDeadLetterAttemptCount` and `amqp.HeaderMessageType`; the replay below resets the first two. A message whose handling failed on an infrastructure outage carries two more, `x-outage-retry-count` and `x-outage-retry-since` (`amqp.HeaderOutageRetryCount`, `amqp.HeaderOutageRetrySince`, the latter in Unix milliseconds), which the replay removes: remove them too when you move such a message by hand, or its first outage failure past the window dead-letters it again.

### Replaying dead letters

`Transport.ReplayDeadLetters(runtimeInstance, ReplayDeadLettersOptions{Limit, HoldLimit, MessageTypes, DryRun})` takes the dead letters of `<queue>.dlq` one `basic.get` at a time and republishes each through the default exchange with the queue's name as its routing key, so it reaches the transport's own queue and no other queue bound to the transport's exchange, through the confirmed publish path: the body, the message id, the content type, the correlation id, the reply-to, the priority, the app id, the timestamp, `x-message-type` and the application headers intact, the user id left out, since the broker refuses one that is not the replaying connection's user, and the broker removes the expiration on dead-lettering, `x-redelivery-count` and `x-dead-letter-attempt-count` reset to 0, and the broker's `x-death`, `x-first-death-*` and `x-last-death-*` (`HeaderDeath`, `HeaderFirstDeathPrefix`, `HeaderLastDeathPrefix`) removed. A dead letter is acknowledged only after the broker confirmed
its republish, and a republish once begun runs to its confirmation and its acknowledgement through a cancellation of the run, bounded by `CallTimeout` and `ConfirmationTimeout`, so a confirmed message is never left in both queues; a confirmation that times out stays ambiguous, as for `Send`, and the dead letter stays in its queue. Every call of the replay's own channel (its opening, the topology declare, the depth read, each `basic.get`, the acknowledgement and the final requeue) is bounded by `CallTimeout`: a call the broker leaves unanswered ends the run with "amqp dead-letter replay call was not answered within the call timeout", naming the call and marked by `exception.MarkInfrastructureFailure`, and abandons the channel, which the broker closes or the connection's heartbeat ends, requeueing what the run held; an acknowledgement left unanswered after a confirmed republish leaves the message ambiguous, as a timed-out confirmation does. A failed republish leaves it in the queue and
ends the run with the error, marked by `exception.MarkInfrastructureFailure` as a failed `Send` is, and so is a broker the replay cannot reach, unless the caller's context or a closing transport explains it. The answer, `ReplayDeadLettersResult`, counts `Replayed`, `Skipped` and `Remaining`, the dead letters ready in the queue after the run; a dead letter whose republish was confirmed and whose ack then failed is counted in both `Replayed` and `Remaining`, since it is in the queue and goes back to the dead-letter queue with the channel.

- **The loop bound.** The depth of `<queue>.dlq` is read once at the start and bounds the run, so a message that dies again while the replay runs is not taken a second time. `Limit` bounds the dead letters replayed, skipped ones not counted: 100 when left out, at least 1, `bound.UnlimitedCount()` admitted, the depth bounding the run still.
- **Types.** `MessageTypes` replays only the dead letters whose `x-message-type` is one of them; the others are skipped and stay. A filtered run reads the queue past every dead letter of another type ahead of the ones it replays, up to `HoldLimit`.
- **The hold bound.** `HoldLimit` bounds the dead letters one run takes without replaying them, skipped by type or counted under `DryRun`, which it holds unacknowledged until it ends: 1000 when left out, at least 1, `bound.UnlimitedCount()` admitted; reached, the run ends without an error and `Remaining` counts what is left.
- **Dry run.** `DryRun` counts what a replay would take and publishes nothing.
- A skipped dead letter, and every one under `DryRun`, is held unacknowledged on the replay's own channel until the run ends and then requeued with the others, so none is fetched twice and the queue keeps its order. On RabbitMQ 4.0 to 4.2 a quorum queue counts each such requeue against its delivery limit, 20 by default (4.3.7 and 4.4.2 do not, and keep the dead letter), so every dead letter a filtered or dry run takes and holds is charged one delivery, and `<queue>.dlq` has no dead-letter exchange of its own, so a dead letter skipped or dry-run that many times on a quorum `.dlq` is dropped by the broker; a filtered run charges every dead letter of another type it takes, up to `HoldLimit`. Refused before the broker is touched: a transport declared with `DeadLetterDisabled`, naming the field, a `Limit` or a `HoldLimit` outside its rule and a nil runtime.

The module registers the command that runs it, its first:

```bash
melody:amqp:dead-letter:replay <transport> [--limit 100|unlimited] [--hold-limit 1000|unlimited] [--message-type order.placed]... [--dry-run]
```

Its one argument is the transport's container service name or its name in `messagebus.RegisterTransports`, the name `melody:messagebus:consume` takes; it is resolved at run time, so registering the command dials nothing. A name of both a container service, whatever its type, and a message bus transport is refused naming both; a name of neither, or of a message bus transport that is not an amqp one, is refused naming it. It prints `replayed N, skipped N, remaining N dead letters of <transport>`; a SIGINT or SIGTERM ends it after the dead letter in hand, prints the same line behind `interrupted: ` and fails the command; a run that fails otherwise prints `failed: replayed N, skipped N dead letters of <transport>`, with no remaining count, since it read none, and fails with the error. `DeadLetterReplayCommandName`, `DeadLetterReplayLimitFlagName`, `DeadLetterReplayHoldLimitFlagName`, `DeadLetterReplayMessageTypeFlagName` and `DeadLetterReplayDryRunFlagName` name it for a script;
`ModuleConfig.DeadLetterReplayCommand` configures it, and its `Disabled` keeps the module from registering it.

### Delay buckets

RabbitMQ expires only the **head** of a queue, so a single delay queue holding heterogeneous per-message TTLs stalls short delays behind long ones. The transport therefore declares one queue per delay tier — `<queue>.delay.<milliseconds>ms` — each with a uniform **queue-level** `x-message-ttl` and `x-dead-letter-routing-key` back to the main queue; several transports can [share one set](#one-set-of-delay-queues-for-several-transports). A delayed message is parked in the largest bucket that does not exceed its requested delay, so every message in a bucket shares one TTL and no head-of-queue expiry can block another.

The consequence to plan for: **an effective delay quantizes DOWN to its bucket.** With the default tiers a requested 45s delay fires at 5s, and 55m fires at 10m. [`TransportConfig.DelayBuckets`](./transport.go) overrides the tiers (ascending, whole milliseconds between 1ms and the 32-bit millisecond wire limit, at most 8; a violation panics at construction — an over-limit bucket's queue name would promise a delay its clamped TTL cannot honour, a sub-millisecond one collapses tiers onto a `0ms` queue, and a fractional one shares its whole millisecond's queue) — add tiers wherever your retry policy needs the delay honoured more closely. The cap of 8 is fixed: each tier is a queue the transport declares and binds on the broker, so the tier list is topology a deployment migrates, and eight tiers ten times apart already span a millisecond to about three hours.

| Requested delay | Default bucket | Queue                     |
|-----------------|----------------|---------------------------|
| `< 5s`          | none           | `<queue>.delay`           |
| `5s` – `< 1m`   | `5s`           | `<queue>.delay.5000ms`    |
| `1m` – `< 10m`  | `1m`           | `<queue>.delay.60000ms`   |
| `10m` – `< 1h`  | `10m`          | `<queue>.delay.600000ms`  |
| `>= 1h`         | `1h`           | `<queue>.delay.3600000ms` |

The [outage retry](../../../v4/.documentation/package/MESSAGEBUS.md#usage) asks for 5s, 10s, 20s, 40s and then 1m, so on the default tiers a message is retried four times 5s apart and once a minute after that. With `DelayBuckets` of your own, set `RetryPolicy.Outage.Backoff` on your tiers.

A delay **below the smallest bucket** keeps the legacy `<queue>.delay` queue with a precise per-message `expiration`, where head-of-line waiting is bounded by that smallest bucket. That queue is always declared, so messages parked by an older deployment still drain. A per-message expiration is clamped to ~49.7 days, the range RabbitMQ's 32-bit millisecond parse allows.

#### One set of delay queues for several transports

A transport declares its own delay queues, five on the default buckets, so fifty queues hold two hundred and fifty of them. Transports of one virtual host that set the same `TransportConfig.SharedDelayQueues` use one set instead:

```go
orders := provider.NewTransport("orders", registry, source, amqp.TransportConfig{SharedDelayQueues: "shop.delay"})
invoices := provider.NewTransport("invoices", registry, source, amqp.TransportConfig{SharedDelayQueues: "shop.delay"})
```

| Requested delay            | Queue and fanout exchange |
|----------------------------|---------------------------|
| below the smallest bucket  | `shop.delay.below-5000ms` |
| from a bucket up, say `5s` | `shop.delay.5000ms`       |

A delayed message is published to the tier's exchange with its transport's queue as the routing key. The tier's queue dead-letters to the default exchange and sets no `x-dead-letter-routing-key`, so the broker keeps that key and the message returns to the queue it left. The delays, the counters and the confirmed, mandatory publish are those of a transport's own delay queues.

- **Different buckets.** Every name carries the TTL its queue is declared with, so transports with different `DelayBuckets` may share a name: each uses the tiers of its own list, and the set is the union of the lists. The queue for delays below the smallest bucket carries that bucket in its name, so a transport whose smallest bucket is an hour does not stall the one whose smallest is 5s.
- **Refused names.** At construction, naming the field: `QueueSuffixes.Delay` beside `SharedDelayQueues`, the name of the transport's own delay queues (`orders.delay` for the queue `orders`), and a name whose queues or exchanges are the transport's queue, its dead-letter queue or exchange, or its `Exchange`. A name another transport or application holds with other arguments is refused by the broker with `PRECONDITION_FAILED` (406) at the first publish or `Receive`, the error's context naming the field.
- **A deleted work queue.** A message whose queue does not exist when its delay ends is dropped by the broker, with no error and no log line, as it is from a transport's own delay queues. Before you delete a queue for good, stop its consumers and wait for the longest bucket.
- **Shared by all.** Purging or deleting a tier's queue loses the delayed messages of every transport in the set. The broker user of each transport needs the configure, write and read permissions on the set's names.
- **Queue type.** The transport names no `x-queue-type`, for these queues as for its others, so the virtual host's default decides; classic and quorum queues both take these arguments.
- **Moving from own delay queues.** Set the field and deploy. The new version neither declares nor deletes the old `<queue>.delay` queues, and the messages waiting in them still return to the work queue when their delay ends, with no consumer needed. Old and new versions may run together. Once no old version runs and the longest bucket has passed, delete the old queues when they are empty. Going back works the same way.

- `Receive` answers a subscription; when the consume loop ends for good — the connection gone with no dialer, a channel it could not reopen — its `Err()` names why, and the consume command reports it. A stop through the runtime or `CloseWithContext` ends it with no reason.
- A delivery that cannot be decoded (missing or unknown `x-message-type`, bad body) is `Nack`ed without requeue. It is dead-lettered by default; with `DeadLetterDisabled` the broker discards it.
- A `Nack` with `Requeue` republishes the delivery with its advanced counts. When that republish fails, the delivery is dead-lettered by default and the `Nack` answers an error saying the requeue was not performed; with `DeadLetterDisabled` a failed publish returns it to the queue with the counts it arrived with, and a failed build of the republished message, which every redelivery would meet again, discards it with an error line naming the cause, so it does not redeliver without end.

## Server-Sent Events backplane

`provider.NewServerSentEventBackplane(hub, source, ServerSentEventBackplaneConfig{...})` makes the core `http.ServerSentEventHub` fan its broadcasts out across every application instance behind a load balancer over a fanout exchange — without it, a `Broadcast` reaches only the clients connected to the instance that emitted it. Each instance binds its own exclusive, auto-deleted queue to the exchange (default `<namespace>.sse` through `Provider.NewServerSentEventBackplane`, `melody.sse` through the package's own constructor, an `Exchange` set used verbatim), so a published broadcast reaches every instance; the events of other instances are forwarded into the hub via `DeliverLocal`, and a tagged per-instance origin makes each instance skip the echo of its own broadcasts. Replication is best-effort in BOTH directions by design: the consumer runs auto-ack over a transient queue, and `Publish` runs no confirm mode — an event the broker discards after accepting the frame is gone with no
error, so the hub's backplane-failure counter counts local publish refusals, not broker-side outcomes (the redis backplane behaves identically over pub/sub). A server-sent event is ephemeral fan-out state; the next event or a client refresh corrects a missed one. Over `FromDialer` the subscription and publisher re-establish after a broker restart, each dial and its handshake bounded by `ServerSentEventBackplaneConfig.DialTimeout` (30s when left out, at least 1ms, unlimited refused), which ends the context the dialer is handed, so a dialer of your own that honours only its context and a broker that accepts the connection without answering the handshake do not hold every later publish; a dial past it is answered naming the field, a connection the dialer answers as it ends is kept, and one answered later is closed off the caller under `CloseTimeout`; over `FromConnection`, a lost connection stops the receive half permanently, and that terminal stop is reported through the configured
`Logger` — or on the emergency stderr channel when none was configured. Each of the two stretches a publish spends time in — the wait for its turn behind the broadcasts ahead of it, and the write — is bounded by `ServerSentEventBackplaneConfig.CallTimeout` (1s when left out, the same budget the redis backplane gives one round trip, at least 1ms, unlimited refused), so one attempt over an open channel costs at most two of these budgets — a `Publish` that opens or reopens its channel first waits for the open, and for a dial when the connection is gone, at most `CallTimeout` each and never past its caller's context, the dial, its own or one already running, going on off the publish's path under the dialer's `DialTimeout` and installing the connection the next publish finds; a publish refused by a failed dial is not retried, a retry only dialing again, and one that retries once after a channel fault pays these waits again: the amqp client discards the context a publish is handed and a
broker that stops reading its socket would otherwise hold the write — and with it every later broadcast and the hub's shutdown, which waits for the publishes in flight — for good. `Publish` runs under the context of the runtime the broadcast was handed: a done context is refused before the event is encoded, with `sse backplane publish refused: the caller's context is done` and the context's cause, and a nil runtime is refused naming `door` `amqp.ServerSentEventBackplane.Publish`; the wait for the turn ends at the earlier of `CallTimeout` and that context, while a write once begun is waited for under `CallTimeout` alone, since giving it up on the caller's word would cut the connection it rides. A broadcast that runs out of budget, or whose caller's context ends, while waiting for its turn is told so and marks nothing; a write that outlives the timeout fails and is not retried; on a connection the backplane dialed itself the connection is cut and redialed on the next publish, on a
connection you passed in publishes are refused until that write returns. The backplane carries `CloseWithContext(context.Context) error` and no module registration door, and needs none: the hub owns it — the hub's `CloseWithContext`, which the container reaches when the hub is registered, closes the backplane it carries — so register the hub, or call `hub.CloseWithContext(closeContext)` at shutdown; closing the backplane directly is allowed and idempotent.

The wire is `http.ServerSentEventBackplaneMessage`, marked with the format version and read by its exact keys. `ServerSentEventBackplaneConfig.SupportedFormatVersions` is the application's `Kernel().SupportedFormatVersions()`: a message an instance of the third major published, its event under the Go field names, is translated when `FormatVersion3` is listed, nil being the current version and `FormatVersion3`, and dropped as undecodable otherwise; a version without a translator or listed twice panics at `NewServerSentEventBackplane` naming the field.

```go
hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
backplane := provider.NewServerSentEventBackplane(hub, amqp.FromDialer(provider.Dialer(dsn)), amqp.ServerSentEventBackplaneConfig{
    CallTimeout: bound.Of(2 * time.Second),
})
defer func() {
    _ = backplane.CloseWithContext(ctx)
}()
```

`NewServerSentEventBackplane` calls `hub.SetBackplane` itself, a nil hub or the zero `ConnectionSource` refused naming the argument, so after construction `hub.Broadcast(runtimeInstance, topic, event)` replicates automatically; a limit outside its rule panics naming the field before the backplane is installed on the hub, so a refused config leaves the hub without one. Its `Reconnect` and `CloseTimeout` are inherited from the provider as a transport's are; `ServerSentEventBackplaneConfig.CloseTimeout` bounds each stretch of `CloseWithContext` that cannot observe its signal, the provider's when built through one and 30s otherwise, at least 1ms, unlimited refused. A nil `Logger` is the emergency logger, standard error, and a typed nil is refused naming `ServerSentEventBackplaneConfig.Logger`. `CloseWithContext` tears the subscription down and closes only a connection the backplane itself dialed (never one handed through `FromConnection`), and cancels a dial in flight. The same hub backs
the WebSocket integration, so both transports fan out cluster-wide.

## Footguns & caveats

- The transport uses one channel for publishing and one for consuming, created lazily. `Ack`/`Nack` operate on the consume channel, so they must be called from the process that received the message.
- With auto-reconnect, a message received just before a reconnect carries a delivery tag from the old channel. Each delivery is stamped with the consume-channel generation it arrived on; once the channel rotates, an `Ack`/`Nack` for an older generation is skipped as a no-op rather than acking the stale tag against the new channel — which would otherwise ack an unrelated delivery (silent loss) or trip a 406 channel close. The broker redelivers the still-unacked message. Combined with the at-least-once requeue, this means **handlers must be idempotent**.
- Behind a load balancer the consumer runs on several instances as competing consumers on the same queue; this is the normal AMQP fan-out and is safe. Because redelivery can land a message on a different instance than first processed it, idempotency must be keyed on the message, not on local state.
- Queue/exchange topology is declared on first use and assumed stable. Redeclaring with conflicting arguments will fail at the broker.
- Most stamps are process-local and are not serialized over the wire; beyond the message body and its type name, exactly four pieces of stamp data cross the broker. The envelope's headers, every `messagebus.HeadersStamp` merged, cross as AMQP long-string headers named `ApplicationHeaderPrefix` + the name, `x-melody-header-<name>`, and are rebuilt as one `HeadersStamp` on receive from every prefixed string header the header rule admits; a prefixed header of another AMQP type is skipped with one warning naming the header and its Go type, and one whose name or value fails the rule with one warning naming the header, never its value. `TransportConfig.Headers` bounds what one publish writes (32 headers and 8 KiB by default, unlimited refused); its `MaxNameLength` is refused at `NewTransport` above `amqp.HeaderNameMaximumLength`, 239, what a 255-byte header key holds behind the prefix, naming `TransportConfig.Headers.MaxNameLength`: headers outside `messagebus.ValidateHeaders` are refused
  before any dial or write, caused by `messagebus.ErrHeadersRefused`, never truncated and never marked as an outage, so a relay's or a consumer's outage backoff is not armed by them; what a delivery carries is never bounded on receive. Every republish the transport makes, a redelivery or a delay, rebuilds the publishing from the received envelope, bounded by the larger of `TransportConfig.Headers` and the count and bytes the delivery arrived with, so a message is always requeued with the headers it was received with, whatever limits its producer had, and a handler cannot grow it past both; a header the handler added that fails the name and value rule is dropped with one warning naming the header, never its value, so the requeue still carries its counts; the dead letter and the delay's expiry are the broker's and keep what was sent. A producer-assigned `messagebus.MessageIdStamp` is carried as the AMQP `MessageId` property and round-tripped back into a `MessageIdStamp` on receive, so a
  consumer can deduplicate redeliveries from an at-least-once producer (for example the outbox row id) and an application-driven requeue re-publishes under the same id. The redelivery count crosses in the `x-redelivery-count` header (surfaced as a `messagebus.RedeliveryStamp`) and the dead-letter attempt count in the `x-dead-letter-attempt-count` header (surfaced as a `messagebus.DeadLetterAttemptStamp`). All other stamps stay process-local. The transport also adds a `DeliveryStamp` and a `messagebus.ReceivedStamp` on receive.
- The integration test (`transport_test.go`) is skipped unless `AMQP_DSN` is set. A RabbitMQ service is available in `.dev/docker/docker-compose.yml`.
