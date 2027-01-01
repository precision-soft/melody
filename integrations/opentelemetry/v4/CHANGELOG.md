# Changelog

All notable changes to `precision-soft/melody/integrations/opentelemetry/v4` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v4.0.0-rc.2] - 2027-01-06 - Second Release Candidate of the Fourth Major

The second release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.2`. Its API stays frozen: until `v4.0.0` a change to it is a defect repair or a listed freeze exception.

### Changed

- `tracing_middleware.go`: a span is in error when the handler answered an error after it wrote a status below 400 itself, since the kernel now cuts that connection; the error of a client that left the stream is recorded and leaves the span's status unset.

### Fixed

- `tracing_middleware.go`, `metrics_middleware.go`: a typed nil error beside an answer is no error, as the kernel reads it: the span and the metric said `500` over a `200`.
- `tracing_middleware.go`: the span of a handler that answers nothing carries the status `204` the client receives, as the metric does.
- `metrics_middleware.go`: a handler that answers neither a response nor an error and writes nothing is recorded as `204`, the status the client receives, where the metric said `200`.
- `metrics_middleware.go`, `tracing_middleware.go`: **Behavioural change**: a panic before any header was written carries the status the kernel answers it with, an `HttpException`'s own, `503` for a marked outage, else `500`, on the metric and on the span, which is in error from `500` up, where the metric said `500`, and the span, always in error, no status, over a `404`.
- `otlp/tracer_provider.go`: **Behavioural change**: `Config` writes `Headers` as `"[redacted N]"` when marshalled as JSON, where the framework's JSON logger wrote the collector's token in clear; a document of it no longer decodes back into a `Config`.

### Security

- `go.mod`: `go.opentelemetry.io/otel`, its `sdk`, `sdk/metric`, `metric`, `trace` and the three `otlptrace` exporters at v1.48.0, raised from v1.47.0, past GHSA-49pp-h3pg-v763, a span attribute that is not valid UTF-8 losing the whole export batch, GHSA-fjhj-hvgg-j937, a `Retry-After` past the retry budget blocking the export, and GHSA-g3pw-h497-xqr9, a malformed exporter header written to the log; the first is reached by a request path that is not UTF-8 under `HandlerDecoratorConfig.RawPathRecorded`; `google.golang.org/grpc` at v1.85.0.

### Documentation

- `README.md`: the status a `kernel.exception` listener answers is not the one the metric and the span carry; and a collector that is down loses spans with no line in the journal.

## [v4.0.0-rc.1] - 2026-12-15 - First Release Candidate of the Fourth Major

The first release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.1`. Its API is frozen from this release: until `v4.0.0` a change to it is a defect repair.

### Added

- `module.go`: the module declares the boot warning `opentelemetry.metricsRouteUncovered` (`BootWarningNameMetricsRouteUncovered`) and adds it, through the framework's `HttpRouteBootWarningModule`, when it registers the metrics route on a path no access rule names, the claiming firewall's control or the global one deciding, a `PUBLIC_ACCESS` rule naming the path counting as a cover and the public fallback over every path or the firewall's whole prefix not, naming `path`, `route` and the `firewall`, with `reach: unknown` when a matcher that is no prefix may select the path first; `MELODY_BOOT_WARNINGS_IGNORED` silences it.
- `otlp/insecure_collector.go`, `otlp/module.go`, `otlp/tracer_provider.go`: the module declares the boot warning `opentelemetry.otlp.insecureCollector` (`BootWarningNameInsecureCollector`) and adds it, naming the endpoint, when `Config.Insecure` exports to a collector off this machine, anything but `localhost` or a loopback address, and `otlp.NewTracerProvider` called outside the module writes it in the runtime's journal; `MELODY_BOOT_WARNINGS_IGNORED` may list the code.
- This major includes every change of the third major up to v3.2.0; that history is in the third major's changelog.
- `otlp/sampling.go`, `otlp/module.go`: `otlp.Sampling`, built by `SampleRatio` and `SampleNone`, its zero value sampling every trace, `SampleNone` sampling no trace that starts here for the first time, a sampled inbound parent still deciding for its trace; `ModuleConfig.ShutdownTimeout` bounds the provider's shutdown when its close carries no deadline, 5s when left out as the constant was, at least 1ms, unlimited refused, a refusal failing `RegisterServices`.
- `module.go`, `metrics_middleware.go`, `handler_decorator.go`: `DefaultMetricsRouteName`, `RequestDurationMetricName` and `LifecycleDurationMetricName` export the default route name and the two histogram names.
- `otlp/module.go`: `ServiceTracerProvider` resolves to the exported `*TracerProviderHandle`, whose `TracerProvider()` answers the provider for instrumentation outside the http middleware.
- `module.go`: the module's name is the exported constant `ModuleName`, so an application names it as a constant.

### Changed

- **Breaking** — `handler_decorator.go`, `tracing_middleware.go`, `otlp/module.go`: the decorator and the tracing middleware extract the inbound trace context only from a direct peer the serving kernel's `ForwardedHeadersPolicy` trusts, read through `http.RequestFromTrustedProxy`; any other request starts a new trace the sampler decides, so a client neither picks its trace id nor forces its request sampled once the trusted edge strips or overwrites its `traceparent`, `tracestate` and `baggage`. `InboundTraceContextTrusted`, on `HandlerDecoratorConfig`, `TracingMiddlewareConfig` and `otlp.ModuleConfig`, Go only, believes every peer, on the decorator too when one is installed. See the fourth major's `UPGRADE.md`.
- **Behavioural change** — `handler_decorator.go`: the lifecycle span carries `http.route`, the pattern of the route the kernel matched, and is named `{method} {route}`, where it carried the raw `url.path` and was named by the method alone, so a secret path segment, a reset token or a signed link, no longer reaches the tracing backend; a path no route claims, a `405`, an automatically answered `OPTIONS` and a refused path keep the method alone and no `http.route`, a head sampler sees the method alone, and the new `HandlerDecoratorConfig.RawPathRecorded` puts `url.path` back. See the framework's `UPGRADE.md`.
- **Breaking** — `metrics_middleware.go`, `handler_decorator.go`: the request metrics follow the HTTP semantic conventions: `http.server.request.duration` in seconds on `DefaultDurationBoundaries()`, a function answering a fresh copy, `MetricsMiddlewareConfig.DurationBoundaries` the door, an empty list refused, with `url.scheme`, the scheme the kernel resolved under its forwarded-headers policy, the connection's when none was resolved, and an integer `http.response.status_code`; the lifecycle seam records `melody.http.server.lifecycle.duration` the same way, its `url.scheme` the connection's, `HandlerDecoratorConfig.DurationBoundaries` its door, an empty list or one without a `Meter` refused; the counters `http.server.request.count` and `http.server.lifecycle.request.count` are removed, dashboards reading them or the millisecond histograms go empty. See `UPGRADE.md`.
- **Breaking** — `prometheus.go`, `tracing_middleware.go`, `metrics_middleware.go`, `handler_decorator.go`, `module.go`, `otlp/module.go`: `NewPrometheusMetrics(PrometheusConfig{MeterName})` answers a handle with `Meter()`, `Handler()` and `CloseWithContext`, closed once its shutdown was entered, so a second close answers nil even after a failed one, `ModuleConfig.Prometheus` registering it for the teardown, where `NewPrometheusMeter`, `MetricsHandler` and `ModuleConfig.MetricsHandler` are removed; `NewTracingMiddleware(tracer, TracingMiddlewareConfig{Propagator})`, `NewMetricsMiddleware(meter, MetricsMiddlewareConfig)` and `NewHandlerDecorator(tracer, HandlerDecoratorConfig)` take the mandatory argument first and answer an error, a nil tracer no longer a panic. See `UPGRADE.md`.
- **Breaking** — `otlp/module.go`: `ServiceTracerProvider` is `service.opentelemetry.otlp.tracer_provider`, where it was `opentelemetry.otlp.tracer_provider`, the container's one service-name grammar; a name typed as a string re-keys.
- **Breaking** with the framework: the fourth major's runtime is read from `v4/container/contract` and built through `v4/container/runtime`, a runtime resolving through its scope only; `runtime.New` and `Runtime.Container()` are gone. See the framework's `UPGRADE.md`.
- **Behavioural change** — `metrics_middleware.go`: a handler error carrying `exception.MarkInfrastructureFailure` is labelled `503`, the status the fourth major's error renderer answers it with, where it was labelled `500`, or the store's own status beneath the mark; an http status around the marked cause keeps its own label.
- **Behavioural change** — `module.go`: `RegisterHttpRoutes` refuses a half-declared metrics route, naming the field: a `MetricsPath` with no `Prometheus`, a `Prometheus` with no `MetricsPath`, and a `MetricsRouteName` with neither, where it registered no route; leaving all three out still registers none.
- `otlp/module.go`: `RegisterHttpMiddlewares` resolves the tracer provider through `Kernel.BootRuntime()`, so the provider reads `KindBoot` and dials its exporter under the boot runtime.
- **Breaking** — `otlp/tracer_provider.go`: `NewTracerProvider(runtimeInstance, config)` takes the runtime in place of a context: a nil runtime is refused, and a runtime whose context is already done is refused before the exporter is dialled; the module's provider hands it `resolver.Runtime()`.
- `tracing_middleware.go`: the log records are built through `exception.LogContext(err, exception.LogContextOptions{...})`, the fourth major's form, which takes the extra context in a struct; nothing of this module's own surface changes.
- **Breaking** — `otlp/tracer_provider.go`, `otlp/module.go`: the collector's endpoint is `NewTracerProvider(runtimeInstance, endpoint, config)`'s argument, an empty one refused naming `argument: endpoint`, and `ModuleConfig.Endpoint`, where it was `Config.Endpoint`, which is removed and no longer printed by `Config`'s rendering.
- **Breaking** — `otlp/tracer_provider.go`: `Config.SampleRatio` is replaced by `Config.Sampling`; a ratio of 0 is refused where it sampled every trace, one above 1 is refused where it was read as 1, and NaN stays refused, each naming `Config.Sampling`. `Config.BatchTimeout` is a `bound.Duration`, 5s when left out, at least 1ms, a zero or unlimited one refused where a non-positive one took 5s; an empty endpoint names `Config.Endpoint`.
- `otlp/insecure_collector.go`: the warning's code is written under `applicationcontract.BootWarningContextKey`, the framework's key, in place of a private copy of it.
- **Breaking** — `module.go`, `otlp/ignored_environment.go`, `otlp/insecure_collector.go`, `otlp/module.go`: the boot warning name constants are `BootWarningNameMetricsRouteUncovered`, `otlp.BootWarningNameIgnoredEnvironment` and `otlp.BootWarningNameInsecureCollector`; `otlp.ModuleName` is `opentelemetry.otlp`, where it was `opentelemetry-otlp`, the dotted form of every other sub-module and of its own boot warnings and service names. See the core `UPGRADE.md`.
- **Breaking** — `module.go`: `Module.RegisterHttpHandlerDecorators(kernelInstance, registrar)` adds each `ModuleConfig.HandlerDecorators` entry through the `applicationcontract.HttpHandlerDecoratorRegistrar` it is handed and answers nothing, after refusing a nil entry, following the fourth major's `HttpHandlerDecoratorModule`.

### Removed

- **Breaking** — `otlp/module.go`: `ModuleConfig.ShutdownTimeout` is removed; the provider's shutdown runs under the teardown's context, deadline or none, so `MELODY_TEARDOWN_TIMEOUT` is the one bound and a declared unlimited teardown stays unlimited.
- **Breaking** — `prometheus.go`: `NewMetricsMiddlewareWithPrometheus` is removed; `NewPrometheusMetrics`, its `Meter()` handed to `NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})` and its `Handler()` compose the same three parts.

### Fixed

- `otlp/ignored_environment.go`: an ignored key set empty or to spaces, `OTEL_EXPORTER_OTLP_ENDPOINT=`, is left out of the `opentelemetry.otlp.ignoredEnvironment` warning, the sdk reading it as unset, where the warning named it.
- `otlp/insecure_collector.go`: a provider built by hand under a configuration naming no kernel journals its warning, where reading the ignored codes panicked.
- `otlp/tracer_provider.go`: an endpoint the url parse refuses, `user:token@collector:43x18`, hands on only the parse's reason as the cause, where the `*url.Error` it carried spelled the whole url, its credentials included, in the chain the journal writes.
- `otlp/module.go`, `prometheus.go`: `CloseWithContext(nil)` closes as under a context without a deadline, where it panicked.
- `otlp`: an endpoint carrying user information, `user:token@collector:4318`, is named with it written as `xxxxx` in the insecure collector boot warning and the two endpoint refusals, where the whole endpoint reached the journal.
- `otlp/ignored_environment.go`: `OTEL_EXPORTER_OTLP_PROTOCOL` and `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` are named by the `opentelemetry.otlp.ignoredEnvironment` warning, since the transport is `Config.Protocol` alone.
- `otlp`: the `opentelemetry.otlp.ignoredEnvironment` warning names `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` and `OTEL_BSP_SCHEDULE_DELAY`, which `Config.Sampling` and `Config.BatchTimeout` override, defaults included, where they were overridden unnamed.
- `otlp`: a `Config` without a `ServiceVersion` exports no `service.version` resource attribute, where it exported an empty one.
- the metrics and tracing middlewares record the committed status of a response a handler cut with `net/http`'s `ErrAbortHandler` after its header, the span marked `handler aborted the response`, as the handler decorator does, where they recorded a 500 and `handler panicked`.
- `handler_decorator.go`: the decorator's response writer answers `FlushError`, so a `ResponseController` above it, a server-sent event writer's, reads the connection's flush error, where the writer's `Flush` answered nothing and a frame that never left was answered sent.
- `handler_decorator.go`: a handler that panics with `net/http`'s `ErrAbortHandler` after its header was committed has the committed status recorded on its span and in the request histogram, the span marked `Error` as an aborted response, where the status was overwritten with 500.
- `otlp/ignored_environment.go`: the boot warning `opentelemetry.otlp.ignoredEnvironment` names `OTEL_SERVICE_NAME`, and `OTEL_RESOURCE_ATTRIBUTES` when it sets `service.name` or `service.version`, which `Config.ServiceName` and `Config.ServiceVersion` override, where the environment's service name and version were replaced silently.
- `tracing_middleware.go`: a span already in the request's context, the lifecycle span of `NewHandlerDecorator`, stays the parent of the middleware's span, where a request carrying `traceparent` had the remote span extracted over it and the two spans became siblings.
- metrics: a handler's error whose `Unwrap` chain reaches itself no longer holds the request in the status classification, and a writer's flush or hijack failure of that shape no longer holds the response writer.
- `otlp/tracer_provider.go`: an endpoint with a scheme (`http://collector:4318`) is refused at construction, where it was accepted and every export failed on a doubled scheme, and so is an endpoint the url parse refuses (`collector:43a7`), where the exporter kept the endpoint and the insecure flag the environment set.
- `handler_decorator.go`: the lifecycle histogram records under the decorator's span, so its exemplars name that span, where they named the inbound parent or none.
- `otlp/tracer_provider.go`: the grpc exporter's dial options are handed in one `WithDialOption`, so the plain-text credentials of `Insecure` stay beside the disabled service config lookup, where the second call replaced the first and, with `OTEL_EXPORTER_OTLP_CERTIFICATE` set, the exporter dialed TLS to a plain-text collector and exported no span, with no warning.
- the module's refusal of a nil `ModuleConfig.Middlewares` or `ModuleConfig.HandlerDecorators` entry names the field and the entry's index in its context.

### Security

- `otlp/insecure_collector.go`, `otlp/tracer_provider.go`: the endpoint a warning or a refusal names is written `xxxxx` from after the scheme to its last `@`, where the user information ended at the first `/`, `?` or `#`, so a token holding one of them, base64 among them, was written whole in the `opentelemetry.otlp.insecureCollector` warning and the endpoint refusals; an `@` in a path over-redacts. The url parse's reason, which quotes a piece of the authority, is withheld for an endpoint carrying user information.
- `golang.org/x/net`, which the otlp exporters and grpc require, is raised to `v0.60.0`, the version that fixes GO-2026-6603, GO-2026-6611, GO-2026-6612 and GO-2026-6617, and the module's go directive to `1.26.0`, which that version requires; the third major keeps `v0.58.0` and the go 1.25 floor.
- `go.mod`: `google.golang.org/grpc` v1.83.2, past the version the advisory names, which concerns the xDS server this module does not run.
- `go.mod`: every `go.opentelemetry.io/otel` module is raised in lockstep to v1.47.0, the exporters' `otlptrace` family included, the first with no reachable advisory when the module is built alone (GO-2026-6974, fixed in v1.47.0, reached through `otel/sdk` and `otel/trace`); `otel/exporters/prometheus` stays at v0.66.0 and `prometheus/client_golang` at v1.23.2, the lowest that build and test beside it with no reachable advisory.
- `go.mod`: `golang.org/x/net` is raised from `v0.60.0` to `v0.62.0`, the version that fixes GO-2026-6860 and GO-2026-6866, with `golang.org/x/sys` `v0.49.0` and `golang.org/x/text` `v0.43.0`, which it requires.
- `go.mod`: `golang.org/x/net` is raised from `v0.62.0` to `v0.64.0`, the version that fixes GO-2026-7051 (excessive CPU in IDNA processing) and GO-2026-7052 (excessive CPU in `httputil.ReverseProxy` forwarding many trailers), reached through the otlp exporters and grpc, with `golang.org/x/sys` `v0.50.0` and `golang.org/x/text` `v0.44.0`.
- **Behavioural change** — `otlp/tracer_provider.go`, `otlp/ignored_environment.go`, `otlp/module.go`: the exporter takes its transport from `Config.Insecure` and its headers from `Config.Headers` alone, through an explicit endpoint url and, insecure over grpc, explicit plain-text credentials, where the vendor's `OTEL_EXPORTER_OTLP_INSECURE` or an `http://` endpoint in the environment turned a secure export to plain text, sending `Config.Headers` in clear past the insecure warning, and `OTEL_EXPORTER_OTLP_HEADERS` was sent silently; a process setting any of the overridden `OTEL_EXPORTER_OTLP_*` endpoint, insecure or headers keys gets the boot warning `opentelemetry.otlp.ignoredEnvironment` (`BootWarningNameIgnoredEnvironment`), naming the keys, never their values.

### Documentation

- `README.md`: the version lines name the third major's own module, `integrations/opentelemetry/v3`; the teardown applies no reserve of its own when the teardown has no deadline, where the caveat promised five seconds; an `Insecure` export ignores the vendor's certificate keys.
- README: the metrics route is registered with no access rule, so the application covers `MetricsPath` with a firewall or an access-control rule, or serves it on a listener only scrapers reach; the tests of `otlp/sampling.go` move to its own test file.
- the long GoDoc of `Config`, `NewTracerProvider` and the module's `CloseWithContext` keeps one short line, the contract staying in `README.md`. So does the GoDoc of `Sampling`, `SampleNone`, the propagators, the handler decorators and the prometheus close.

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/opentelemetry/v4.0.0-rc.2...HEAD

[v4.0.0-rc.2]: https://github.com/precision-soft/melody/compare/integrations/opentelemetry/v4.0.0-rc.1...integrations/opentelemetry/v4.0.0-rc.2

[v4.0.0-rc.1]: https://github.com/precision-soft/melody/releases/tag/integrations/opentelemetry/v4.0.0-rc.1
