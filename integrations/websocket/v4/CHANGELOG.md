# Changelog

All notable changes to `precision-soft/melody/integrations/websocket/v4` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v4.0.0-rc.2] - 2027-01-06 - Second Release Candidate of the Fourth Major

The second release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.2`. Its API stays frozen: until `v4.0.0` a change to it is a defect repair or a listed freeze exception.

### Fixed

- `handler.go`: a typed nil error answered by `OnMessage` is a message handled, where it closed the connection, and a logger that panics in the read loop no longer ends the process. A broadcast event with a name and no data, which the hub now refuses, no longer reaches a client as an empty frame.

### Documentation

- `README.md`: the usage example takes the topic from the signed-in account. It took it from a header the client writes, so whoever copied it let any caller read the events of any other.
- `README.md`: the hub is closed from `OnHttpShutdown`, without which a stop waits the whole shutdown timeout while a client is connected.
- `README.md`: an open connection outlives the sign-out and the role it was opened under, and how an application ends it.

## [v4.0.0-rc.1] - 2026-12-15 - First Release Candidate of the Fourth Major

The first release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.1`. Its API is frozen from this release: until `v4.0.0` a change to it is a defect repair.

### Added

- `StreamHandlerConfig.ConnectionOptions` and `StreamConnectionOptions{WriteTimeout}`: one connection's own write timeout, absent the handler's, judged by its rule and refused before the upgrade naming `StreamConnectionOptions.WriteTimeout`; the ping's write grace follows it.
- This major includes every change of the third major up to v3.2.0; that history is in the third major's changelog.
- `handler.go`: `StreamHandlerConfig.CloseHandshakeGrace` bounds the closing handshake on the teardown path, 1s when left out as the constant was, at least 1ms, unlimited refused.
- `module.go`: `DefaultStreamRouteName` exports the route name of a module declaring a single stream.
- `module.go`: the module's name is the exported constant `ModuleName`, so an application names it as a constant.
- `handler.go`: `DefaultTopic` (`default`), the hub topic a connection subscribes to when the handler has no `TopicResolver`, is an exported constant.

### Changed

- `handler.go`: **Behavioural change**: a handshake the coder/websocket library's `Accept` would refuse, a request below HTTP/1.1 (`426`), a version other than 13, a missing or malformed key (`400`) or an `Origin` outside `OriginPatterns` (`403`), is answered before the hub is read, takes no slot and writes no journal line, where each took a hub slot and wrote a warning, so a client repeating one on a public route filled the journal and briefly the hub; the library stays the judge of what passes.
- **Breaking** — `go.mod`: the module requires go 1.26, its go directive raised from `1.25.0` to `1.26.0`, the floor the whole fourth major declares; a consumer builds it with Go 1.26 or later.
- the stream handler subscribes before the upgrade: a hub at its subscriber cap (`http.ErrServerSentEventHubFull`) is refused with a 429 and no 101, journalled at warning, a hub closed meanwhile with a 503, any other subscribe failure is the request's error, and the slot is released on every later failure.
- a subscriber the hub disconnects on overflow is closed with 1008 (policy violation) and `StreamOverflowCloseReason`, in place of 1000.
- **Breaking** — `module.go`: `StreamConfig.Hub` is the hub's provider, `func(runtimeInstance) (*http.ServerSentEventHub, error)`, called on every connection with the connection's runtime, so a hub a container provider builds at boot is served by the module; a nil provider is refused at boot naming `ModuleConfig.Streams[<index>].Hub`, the provider's error is the request's and a nil hub it answers refuses the request before the upgrade; the handler configuration is resolved once at the route registration.
- **Breaking** with the framework: the fourth major's runtime is read from `v4/container/contract` and built through `v4/container/runtime`, a runtime resolving through its scope only; `runtime.New` and `Runtime.Container()` are gone. See the framework's `UPGRADE.md`.
- **Breaking** — `handler.go`: the third major's `Options.SubscribeBuffer` is removed; the stream handler subscribes with the hub's `ServerSentEventHubConfig.SubscriberBuffer`, handing `ServerSentEventHub.Subscribe` the zero `SubscribeOptions`.
- `handler.go`: the stream handler subscribes through the fourth major's `Subscribe(topic, SubscribeOptions{})`.
- `handler.go`: the log records are built through `exception.LogContext(err, exception.LogContextOptions{...})`, the fourth major's form, which takes the extra context in a struct; nothing of this module's own surface changes.
- **Breaking** — `module.go`: `ModuleConfig` declares its routes as `Streams []StreamConfig`, each `StreamConfig` carrying the `Hub`, `Handler`, `RouteName` and `Path` the module carried, since the framework refuses a second module of one name and two endpoints were two modules; a module with no stream, a stream with a nil hub or an empty path and, on a module of more than one stream, an empty `RouteName` are refused at boot naming the field and the index, every stream judged and its handler built before the first route registers.
- **Breaking** — `handler.go`: `StreamHandlerConfig.WriteTimeout` and `StreamHandlerConfig.IdleTimeout` are `bound.Duration` and `StreamHandlerConfig.ReadLimit` a `bound.Count`, resolved once at `NewStreamHandler`, a value outside its rule panicking naming the field. An absent `IdleTimeout` pings every 30s where it was refused, and one below 1s or unlimited is refused; an absent `WriteTimeout` is 10s as before, a zero or unlimited one refused where a non-positive one took 10s; an absent `ReadLimit` writes 32 KiB on every connection, the library's own figure, an unlimited one disables the limit, and a negative one is refused where it meant no limit.
- **Breaking** — `handler.go`, `module.go`: `Options` is `StreamHandlerConfig` and `StreamConfig.Options` is `StreamConfig.Handler`, the four limits refused naming `StreamHandlerConfig.<field>`; `OnMessage` is `func(runtimeInstance, connection StreamConnection, message InboundMessage) error`, carrying no `coder/websocket` type: `InboundMessage{Binary, Payload}` is the frame, a nil error keeps the connection, a non-nil error is logged once at error and closes the connection with status 1011, and a panicking callback closes with 1011 where it closed with 1000.
- `handler.go`: `StreamConnection.Send(runtimeInstance, OutboundMessage{Binary, Payload})` writes a frame to the connection a message arrived on, from the callback or any goroutine keeping it, under the one writer lock every data frame takes, bounded by `StreamHandlerConfig.WriteTimeout` and the runtime's context; a nil runtime is refused and a closing or closed connection answers `ErrStreamConnectionClosed`, joined with the library's error when the close meets the write; a runtime context ending mid-write closes the connection, as the library does.
- `handler.go`: a failing or panicking `OnMessage` leaves the connection context alive and the 1011 close is sent once a broadcast frame in flight has left, so the peer reads the status rather than an abnormal closure; a peer that never echoes the 1011 close does not hold the handler past `StreamHandlerConfig.CloseHandshakeGrace`.
- **Behavioural change** — `handler.go`: a request carrying no `Connection: Upgrade` and `Upgrade: websocket` is answered `426 Upgrade Required`, naming the websocket upgrade, before the hub provider runs or a subscriber slot is taken, and is not journalled, where every plain GET took a slot and wrote a warning, so a scanner drove the journal and could answer 429 at a full hub.
- **Behavioural change** — `handler.go`: a refused upgrade is recorded at warning as `websocket upgrade refused`, where it was recorded at error as `websocket upgrade failed`: the library has already answered the client, and the refusal is the client's request.

### Fixed

- `handler.go`: a malformed `StreamHandlerConfig.OriginPatterns` glob, an unclosed `[`, is refused at `NewStreamHandler` and at the module's registration naming `StreamHandlerConfig.OriginPatterns[<index>]`, with `filepath.ErrBadPattern` in its chain, where it was read at every cross-origin handshake as no refusal, the handshake taking a hub slot before the library refused it with a warning per request.
- `handler.go`: a handshake whose method is not GET, a HEAD upgrade the kernel's HEAD fallback routes to the stream handler, is answered 405 before the hub, as the other refusals `Accept` would give are, where it took a hub slot and wrote a `websocket upgrade refused` warning per request.

### Security

- `go.mod`: `golang.org/x/sys` is raised from `v0.24.0` to `v0.44.0`, the version that fixes GO-2026-5024, with the framework's requirement.

### Documentation

- `README.md`: the refusals answered before the hub name the `405` of a method other than `GET`.
- the long GoDoc of `StreamHandlerConfig.IdleTimeout` keeps one short line, the contract staying in `README.md`. So does the GoDoc of `Send` and the module's `RegisterHttpRoutes`.

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/websocket/v4.0.0-rc.2...HEAD

[v4.0.0-rc.2]: https://github.com/precision-soft/melody/compare/integrations/websocket/v4.0.0-rc.1...integrations/websocket/v4.0.0-rc.2

[v4.0.0-rc.1]: https://github.com/precision-soft/melody/releases/tag/integrations/websocket/v4.0.0-rc.1
