# UPGRADE

This document records every change that can require an action from an application already running Melody: what changed, the symptom an upgrader sees, and the remedy. It keeps one section per major release, newest first; the minor and patch releases since the last one are gathered under `Unreleased` until the next major promotes them.

It is a companion to [`CHANGELOG.md`](../CHANGELOG.md), not a replacement: the changelog is the exhaustive record of what moved, this document is the short list of what an upgrader has to do about it.

## Versioning policy for breaking changes

Melody releases a behavioural break as a **MINOR**, with the entry marked `**Behavioural change**` in the changelog and listed here with its symptom and remedy. It does not open a new major for one. A defect repair whose fix an application can observe, with no exported API added or changed, ships as a **PATCH**, marked and listed the same way: `v3.14.1` and `integrations/outbox/v3` `v3.2.1` are two.

The same decision covers a **method added to an exported contract**, which breaks an out-of-tree implementation of that interface at compile time: it ships as a MINOR with a `**Breaking**` note. A new major would put `/v4` into the import path of every file of every consumer — the cost is paid by everyone, including the majority that implements no framework contract — to spare the one consumer that implements it the addition of a single method. That is the same cost already rejected for behavioural breaks, so it is rejected here too. What a break of either kind does instead is accumulate: the API it supersedes is marked with a `/* Deprecated: ... */` doc comment and kept working, and the deprecations are removed together at the v4 cut, slated for Q1 2027. An application that adopts the replacement while still on v3 carries no change across that cut.

The third major's last feature release, `v3.14.0`, ships every reshaped signature of the stabilisation sweep in its released form, beside a compatible twin where an application still needs the reshaped one, and the reshaped forms live on the fourth major; the changelog entries marked `**C→v4**` name each one and the form v4 carries. The 30 incompatibilities `apidiff` still reports against `v3.13.0`, 24 in the core module and 6 in the integrations' third-major modules, are kept on purpose. Five are compile breaks that repair what the released contract already called wrong: the two `application` timeout types the released process never read, and `Transport.Close` dropping the parameter the container's teardown could not pass, with its in-memory and amqp implementations. The other 25 are type identities behind aliases and struct comparability, which no released spelling or caller can notice.

An upgrader who needs the old behaviour of any entry below pins the previous patch release; the remedies here are the supported path forward.

## Unreleased

This section covers the changes that shipped in the `[v3.14.0]` block of [`CHANGELOG.md`](../CHANGELOG.md), a MINOR release, those of the patch releases after it (`[v3.14.1]` to `[v3.14.13]`), and those that land in its `[Unreleased]` block. Each entry the changelog marks **Behavioural change** or **Breaking** has its section here, and the sections that answer no marked entry are notes beside them — an opt-in API, a contract repair the changelog already describes, an addition worth knowing before an upgrade — which ask nothing of an application that does not use what they name. The integration sections apply to an application that upgrades that integration module too; each module's own `CHANGELOG.md` records its entries and its release.

Every entry below is the consequence of fixing a defect, not a preference: each one describes behaviour that was wrong, and the changelog entry for it names the failure it produced. Two of them lost data — both in the `awss3` object storage integration, where a wrongly declared size could replace a stored object with a truncated one and then delete what was left.

### Http: a HEAD is answered by the route a GET would take

**What changed.** The [kernel](../http/kernel.go) answers a `HEAD` by the route a `GET` of the same path would take, unless the route the `HEAD` matches names `HEAD` itself. A catch-all open to every method answered it in place of a `GET` route of a higher priority. Shipped in `v3.14.13`.

**Symptom.** A `HEAD` that a route open to every method used to answer now runs the handler of the `GET` route, with its status and headers.

**Remedy.** None where the `HEAD` is meant to describe the `GET`. A route that answers `HEAD` in its own way names it in its methods.

### Http: a 4xx a handler panics with is logged at warning

**What changed.** An `HttpException` below `500` that a handler or a middleware panics with is logged by the [kernel](../http/kernel.go) as `unhandled http error` at the warning level, without a `panicStack`, as one a handler returns is. It was logged at the error level with the stack. A validation failure caused by a wrong rule stays at the error level. Shipped in `v3.14.13`.

**Symptom.** An alert that counts the error level no longer counts such answers, and their records carry no `panicStack`.

**Remedy.** Count them at the warning level, or panic with an error that is not an `HttpException` where the failure is the application's own.

### Mailer: a line break in a subject, a custom header or a name is stripped

**What changed.** The [message builder](../mailer/message.go) strips `CR` and `LF` from `Subject`, from the value of a custom header and from the `Name` of an address before it writes them. They were kept inside an encoded word. Shipped in `v3.14.13`.

**Symptom.** A subject or a header built with a line break arrives without it, the text on both sides joined, and an ascii value that ended in a newline is written as plain text.

**Remedy.** Put a space where the two lines must stay apart.

### Integrations: a config written as JSON keeps its secrets out

**What changed.** The `Config` of [`integrations/awss3/v3`](../../integrations/awss3/v3/provider.go) writes `AccessKey` and `SecretKey` as `"[redacted set=true]"` when it is marshalled as JSON, and the `Config` of [`integrations/opentelemetry/v3/otlp`](../../integrations/opentelemetry/v3/otlp/tracer_provider.go) writes `Headers` as `"[redacted N]"`. Both wrote the secrets in clear. Shipped in `integrations/awss3/v3` `v3.1.5` and `integrations/opentelemetry/v3` `v3.2.5`.

**Symptom.** An application that stores such a config as JSON and decodes it back gets, for awss3, a config whose two keys are the redacted text, decoded without an error and refused only by the store, and, for otlp, an error from the decoder.

**Remedy.** Store the fields in a type of the application's own, or read the secrets from the environment.

### Bunorm: a typed nil error of an audit storage is an entry stored

**What changed.** The recorder of [`integrations/bunorm/v3/audit`](../../integrations/bunorm/v3/audit/recorder.go) reads a typed nil error answered by its `Storage` as success, as the asynchronous storage does. The entry was dead-lettered and the tracker rolled the audited write back. Shipped in `integrations/bunorm/v3` `v3.6.11`.

**Symptom.** An audited write whose storage answers a typed nil pointer commits, where it failed.

**Remedy.** None. A storage that means a failure answers an error that is not nil.

### OpenTelemetry: a panicked request carries the status the client gets

**What changed.** The [metrics](../../integrations/opentelemetry/v3/metrics_middleware.go) and [tracing](../../integrations/opentelemetry/v3/tracing_middleware.go) middlewares record a panic raised before any header was written under the status the kernel answers it with: an `HttpException`'s own, else `500`. The span is in error from `500` up. The metric always said `500`, and the span carried no status and was always in error. Shipped in `integrations/opentelemetry/v3` `v3.2.5`.

**Symptom.** A dashboard or an alert built on `500` counts or on spans in error no longer counts a handler that panics with a `404`.

**Remedy.** Read the status label. An alert on server failures needs no change.

### Security: a bearer token that names no user is anonymous

**What changed.** [`BearerTokenSource`](../security/bearer_token_source.go) answers the anonymous token when the final claims, the validator's or the enricher's, carry an empty `UserIdentifier`. The token was authenticated, with its roles, and every such caller shared the one empty identity. Shipped in `v3.14.12`.

**Symptom.** An application whose own [`TokenValidator`](../security/contract/token_validator.go) or [`TokenEnricher`](../security/contract/token_enricher.go) leaves `UserIdentifier` empty sees its bearer requests refused as anonymous, with `bearer token rejected: the validator or the enricher answered no user identifier` in the log at info. The opaque and the JWT validators of the package already refused such a token, so only an enricher that drops the user meets it there.

**Remedy.** Name the user, or the machine the token stands for, in `UserIdentifier`; an enricher that builds its claims anew copies it from the claims it was handed.

### Session: a session held past the tombstone retention is not written back once its entry is gone

**What changed.** [`Manager`](../session/manager.go) looks up in the storage a session held longer than the tombstone retention, 5 minutes by default, before it saves or rotates it, and refuses it with `ErrSessionDeleted` when its entry is gone. A live stream wrote the session back when it closed, and a user who had signed out meanwhile was signed in again by the old cookie. Shipped in `v3.14.11`.

**Symptom.** A request that runs longer than the retention and ends after its session was deleted, expired or was evicted does not save it, and the response path expires the browser cookie: the user signs in again.

**Remedy.** None is needed for a session that was signed out. Where a long request must outlive the session's own lifetime, give the session a longer one, or save it during the request; `MELODY_HTTP_SESSION_TOMBSTONE_RETENTION` sizes the window.

### Cli: a line whose argument hides the flags after it is refused

**What changed.** `Root.Run` and `DispatchCommand` [refuse](../cli/argument_order.go) a line in which an empty argument, a lone `-`, or an argument such as `-5` is followed by what the engine then does not read. The engine dropped the rest and reported nothing, so `--dry-run` after an empty quoted variable was lost and the command ran for real. Shipped in `v3.14.11`.

**Symptom.** A script that passes an unset variable in quotes before other arguments fails with `a command line argument that is empty, a lone dash or a dash before something other than a letter hides the arguments after it`.

**Remedy.** Put the flags first, then `--`, then such an argument; leave an empty variable out of the line. An empty, `-` or negative value written after the flag that takes it is read as before.

### Http: an error answer drops the headers of the answer that failed

**What changed.** The [kernel](../http/kernel.go) removes from the writer, before it writes an error answer, the headers the failed handler had set for its own body: its length, encoding, range, disposition, validators, digests, `Content-Location`, an `Expires` still ahead and any lifetime above zero in the cache headers. A `416` keeps its `Content-Range` and a `412` its `ETag`. A length cut the error short, and a shared cache could keep the error under the good answer's tag. A response's `Vary` is merged with the writer's instead of replacing it. Shipped in `v3.14.11`, which dropped an `Expires` of `0` or already past too; `v3.14.12` keeps it.

**Symptom.** An error answer no longer carries an `ETag`, a `Content-Disposition` or a cache lifetime the handler set on the writer before it failed, and a `Vary` set by a middleware stays on the answer beside the response's own.

**Remedy.** Set the headers meant for the error on the error's own response, where they are kept.

### Container: a scope no longer closes a value it did not build

**What changed.** A scope closes only what its providers built. A scoped service whose provider answers a service the container holds by then, or a value installed on the scope with an override, leaves it to its holder, where the end of the scope closed it. A provider's value the container discards, because an override won or the scope or the container closed meanwhile, is left open too when another service holds it. Shipped in `v3.14.10`.

**Symptom.** A scoped provider that installs a value of its own on the scope and answers that value finds it still open after the scope ends. So does a service held by value, not by pointer, whose scoped value equals one the container holds: the two cannot be told apart, so register a service with a `Close` by its pointer.

**Remedy.** Answer the value from the provider without installing it, or assert the scope to [`OverrideServiceWithOptions`](../container/contract/override.go) and install the value with [`ClosedWithScope()`](../container/override_option.go).

### Session: the file storage refuses a value it could not read back

**What changed.** [`FileStorage.Save`](../session/file_storage.go) refuses a value its file could not be read back with: one nested past 9,997 levels, or a `json.Number` outside the range of a `float64`, such as `1e999` from a body decoded with `UseNumber`. The save was accepted, and the next construction of the storage failed on the whole file, every other session included. Shipped in `v3.14.10`.

**Symptom.** A request that stores such a value answers 500, and the journal names `session value is nested too deep to be read back` or `session value holds a number too large to be read back`.

**Remedy.** Keep a deeply nested document outside the session, or store it as an encoded string; store such a number as a string.

### Http: a url generation refusal names its parameters without their values

**What changed.** The refusals of [`UrlGenerator.GeneratePath`](../http/url_generator.go) for a missing route or wildcard parameter (`route parameter missing`, `wildcard parameter missing`) carry `availableParameters` as the sorted list of the supplied parameter names, where it was the map of names to values, so a parameter value, a reset token for one, no longer reaches the error's context and the log that records it. A refused `value` is kept to 512 bytes and marked as truncated. Shipped in `v3.14.9`.

**Symptom.** An error handler or a log processor that reads `availableParameters` from the refusal's context as a `map[string]string` finds a `[]string` and its type assertion fails; a reader of the log sees the names without the values.

**Remedy.** Read `availableParameters` as a list of names. A caller that needs a value reads it from the parameter map it passed to `GeneratePath`, never from the refusal.

### Httpclient: a hop back to the origin after a redirect chain left it carries no credential

**What changed.** The client's [redirect policy](../httpclient/http_client.go) strips the credentials it attaches from every hop once the chain has left the original origin, a hop that comes back to the origin included: the configured headers, the request's headers, the bearer or basic `Authorization`, `Cookie` and `Proxy-Authorization`. It compared each hop with the first request alone, and net/http builds every hop from the first request's headers, so a foreign host that redirected back to the origin had them sent again to a path it chose. Measured on Go 1.26.11: when the other origin was the origin's hostname on another port, every one of them came back, the configured headers, the request's headers, `Authorization`, `Cookie` and `Proxy-Authorization`; when it was another hostname, only the configured headers and the request's headers came back, because net/http withheld `Authorization`, `Cookie` and `Proxy-Authorization` itself. What net/http withholds on its own depends on the Go
release the application is built with. A chain that never leaves the origin keeps them, as before. Shipped in `v3.14.8`.

**Symptom.** A request whose redirects pass through another origin and come back, a sign-in bounce through an identity provider for one, reaches every hop after the other origin without the headers the client attaches: without the credentials, so the origin answers as to an anonymous caller, and without every other configured or per-request header as well, an `Accept`, a `User-Agent` or a correlation id among them, so the hop can also negotiate another representation.

**Remedy.** A caller that means a credential to follow such a chain follows it by hand: build the client with `WithoutRedirects()`, read the `Location` of the 3xx it answers, judge the target, and send the next request with the credential it chose for that origin. A client built with a base url refuses a request whose url leaves that base url's origin, so the hop to another origin goes through a client built without one.

### Bunorm: a bulk migration on MySQL refuses a connection whose character sets differ

**What changed.** `MigrateDecrypt` of [`integrations/bunorm/v3/encrypt`](../../integrations/bunorm/v3/encrypt/README.md) refuses, before the first row, a connection whose `character_set_client` the server converts to another `character_set_connection`, and one whose `character_set_connection` is `binary` over a text column that is not `utf8mb4` or `utf8mb3`. `MigrateEncrypt` refuses the first kind over a text column. A rune the second set cannot hold was stored as `?` over the only copy of the plaintext, under any `sql_mode`. Shipped in `integrations/bunorm/v3` `v3.6.10`.

**Symptom.** A migration that ran before stops with `migrate decrypt would write through a connection whose character_set_client`, or `migrate encrypt would read through` one, and names both sets.

**Remedy.** Align the two in the DSN; `charset=utf8mb4` sets both.

### OpenTelemetry: the integration builds with go 1.26

**What changed.** [`integrations/opentelemetry/v3`](../../integrations/opentelemetry/v3/go.mod) declares `go 1.26.0`, raised from `go 1.25.0`: the otel modules at v1.47.0, past GO-2026-6974, and `golang.org/x/net` at v0.64.0, past four HTTP/2 advisories, GO-2026-7051 and GO-2026-7052, declare that floor. The framework and the other v3 integrations keep `go 1.25.0`, awss3 aside (next section). Shipped in `integrations/opentelemetry/v3` `v3.2.4`.

**Symptom.** An application built with a go 1.25 toolchain and `GOTOOLCHAIN=local` that raises the integration stops at `go mod tidy` or `go build` with "requires go >= 1.26.0"; with the default `GOTOOLCHAIN=auto` the go command downloads a 1.26 toolchain and builds with it, and `go get` or `go mod tidy` raises the application's own `go` line to `1.26.0`, the floor every build of it then needs.

**Remedy.** Build with go 1.26 or later, or keep the integration at `v3.2.3` and its advisories with it.

### Awss3: the integration builds with go 1.26

**What changed.** [`integrations/awss3/v3`](../../integrations/awss3/v3/go.mod) declares `go 1.26.0`, raised from `go 1.25.0`: `golang.org/x/net` at v0.64.0, past GO-2026-7051 and GO-2026-7052, declares that floor. The framework and the other v3 integrations except opentelemetry keep `go 1.25.0`. Shipped in `integrations/awss3/v3` `v3.1.4`.

**Symptom.** As for opentelemetry above: a go 1.25 toolchain with `GOTOOLCHAIN=local` stops at "requires go >= 1.26.0"; with `GOTOOLCHAIN=auto` the go command builds with a downloaded 1.26 toolchain and raises the application's `go` line to `1.26.0`.

**Remedy.** Build with go 1.26 or later, or keep the integration at `v3.1.3` and its advisories with it.

### Http: a static file on a protected path is answered private

**What changed.** The [file server](../http/static/file_server.go) writes `Cache-Control: private` with its max age, where it wrote `public`, for a request the security listeners marked through the new [`http.MarkResponsePrivate`](../http/response_private_mark.go): one a rule of the firewall's own rules admitted, one whose path an access rule whose attributes are not `PUBLIC_ACCESS` claims, or one a firewall covers with no access rule claiming it; with `MELODY_STATIC_ENABLE_CACHE=false` such a file carries a bare `private`, where it carried no `Cache-Control`. A shared cache in front of the application kept a file one admitted client fetched and handed it to the next, signed in or not. A `PUBLIC_ACCESS` path no firewall rule gates and a path outside every firewall that no rule claims stay `public`. See [Cache-Control on protected paths](package/HTTP.md#cache-control-on-protected-paths). Shipped in `v3.14.7`.

**Symptom.** A CDN or a proxy stops caching static files served under a role rule or under a firewall no rule claims, and the browser keeps its own copy only.

**Remedy.** Give the files that are the same for every client a `PUBLIC_ACCESS` rule, as the example does for `/assets` and `/favicon`, or serve them through a file server of your own whose `FileServerConfig` calls `SetPrivateMarkIgnored(true)`.

### OpenTelemetry: the lifecycle span carries the route pattern, not the raw path

**What changed.** The span [`NewHandlerDecorator`](../../integrations/opentelemetry/v3/handler_decorator.go) opens carries `http.route`, the pattern of the route the kernel matched, read through the new [`http.WithMatchedRouteRecorder`](../http/matched_route_recorder.go), and is named `{method} {route}`, where it carried `url.path`, the raw path, and was named by the method alone. A path segment can be a secret, a password reset token or a signed link, that the tracing backend stored. A path no route claims, a method its route does not answer (`405`), an automatically answered `OPTIONS` and a refused path keep the method alone as the name and carry no `http.route`: no single route answered them. A request a `kernel.request` listener answers carries the pattern too, since the kernel matches the route before that event. Every decorator of one request reads the same recorder. The integration needs the framework release that carries the recorder.

**Symptom.** A trace query or a dashboard filtering the lifecycle span on `url.path` finds nothing, and one grouping by its name sees `GET /users/:id` where it saw `GET`. A head sampler that chose by `url.path` sees only the method when the span starts, since the route is known only once the kernel matched it.

**Remedy.** Query `http.route`, and sample on it at the tail (in the collector) where a head sampler read the path. To keep the raw path, set `HandlerDecoratorConfig.RawPathRecorded`, knowing that a secret segment reaches the backend with it.

### Wiring: the generated source is written in gofmt's form

**What changed.** `melody:wiring:generate` and `wiring.Generate` pass the rendered source through `go/format`, so the generated file is indented with tabs and is a fixed point of gofmt; it was indented with four spaces. The file written, the source printed to stdout and the source a staleness check regenerates in memory are the same bytes, and a source that does not format is refused with the rendered text in the error's context and no file written. Shipped in `v3.14.1`.

**Symptom.** A staleness check that compares the committed file with `wiring.Generate` reports the file stale until it is regenerated, and the regeneration rewrites the whole file.

**Remedy.** Regenerate the file once with `melody:wiring:generate`, and drop any exclusion of the generated file from `gofmt -l`.

### Security: an HMAC envelope's issue time is read with its one-second resolution

**What changed.** `HmacTokenSource` tolerates one second on top of `Leeway` when it checks that an envelope is not issued in its future. `IssuedAt` carries whole seconds, the signer's instant truncated down, so a receiver whose clock trailed the sender's by a millisecond across a second boundary refused the envelope as not yet valid. The expiry and the nonce ttl are not widened. Shipped in `v3.14.2`.

**Symptom.** A service-to-service call that was answered anonymous now and then (about one envelope in five hundred at a 2ms skew with the default zero `Leeway`) authenticates; an envelope stamped up to a second ahead of the receiver's clock is accepted where it was refused.

**Remedy.** None. A deployment that set `Leeway` only to absorb this effect can lower it back.

### Security: a JSON web token's `nbf` and `iat` are read with their one-second resolution

**What changed.** `JwtTokenValidator` reads `nbf` and `iat` rounded down and tolerates one second on top of `Leeway` when it checks that a token is not yet valid or issued in its future. Both were read rounded up and compared with the clock as they were, so a validator whose clock trailed the issuer's by a millisecond across a second boundary refused a fresh token, and a fractional claim was refused during its whole first second. The expiry is not widened, and the revocation boundary compares `iat` rounded down as before. Shipped in `v3.14.2`.

**Symptom.** A fresh token that was refused now and then as "jwt is not yet valid" or "jwt is issued in the future" (the latter with `RejectFutureIssuedAt`, which `NewJwtTokenValidatorWithRevocationEpoch` forces) is accepted; a token whose `nbf` or `iat`, read rounded down to the second, is up to a second ahead of the validator's clock is accepted where it was refused, so a fractional claim may be up to just under two seconds ahead.

**Remedy.** None. A deployment that set `Leeway` only to absorb this effect can lower it back.

### Application: a command journals to standard error when no log path is configured

**What changed.** With an empty `MELODY_LOG_PATH` the container logger of a command writes to standard error; the http process still writes to standard output. A command's standard output carries what it prints, so a document redirected to a file no longer holds the boot records. Shipped in `v3.14.2`.

**Symptom.** A process supervisor or a log shipper that read a worker's or a command's journal from standard output finds it on standard error.

**Remedy.** Collect standard error too, or set `MELODY_LOG_PATH` to a file.

### Mailer: a custom header key is emitted trimmed, and one that is not a field name is refused

**What changed.** `RenderMessage`, and so every transport, emits a key of `Message.Headers` trimmed, as the reserved and Message-ID checks already judged it, and refuses a key that is empty or carries a byte outside the printable characters other than the colon. Shipped in `v3.14.2`.

**Symptom.** A message whose custom header key was padded goes out with the trimmed name; a message whose key was empty or carried a space, a colon or a non-ASCII byte fails to render with "mailer header name …" where it went out with a malformed header.

**Remedy.** Write each custom header key as a field name, `X-Campaign`.

### Http: the compression middleware types an untyped body before compressing it

**What changed.** A response that carries a body and no `Content-Type` is given the type net/http would sniff from its first bytes before the compression middleware compresses it, and a sniffed type the configuration excludes goes out uncompressed. net/http sniffs an identity body but never an encoded one, so the gzip representation went out with no type. Shipped in `v3.14.2`.

**Symptom.** A client that negotiates gzip receives the `Content-Type` a client that does not receives; a `FileResponse` of an extensionless image is no longer compressed.

**Remedy.** None. Set `Content-Type` on the response to choose the type rather than have it sniffed.

### Storage: locally a key names an object only by a regular file

**What changed.** [`LocalStorage`](../storage/local.go) treats a key that resolves to a directory, a named pipe or a device as no object, and a key that runs through a regular file (`object.bin/child`) as absent. Shipped in `v3.14.2`.

**Symptom.** `Delete` of a key naming an empty directory leaves the directory in place, where it removed it. `Exists` and `Delete` of a key under a regular file answer `false` and `nil`, where they answered a "not a directory" error. `Get` of a named pipe answers an error at once, where it blocked, and `Exists` answers `false` for it.

**Remedy.** None for an application that stores objects through `Put`. One that removed directories through `Delete` removes them itself.

### Mailer: an address's Email is a bare addr-spec

**What changed.** `Manager.Send` refuses an `Address.Email` that is not a bare addr-spec (`bob@example.com`): a display name, angle brackets, a comment or surrounding spaces, which the address parser accepted and the renderer and the SMTP envelope then wrote verbatim, as `RCPT TO:<Bob <bob@x.com>>`. Shipped in `v3.14.2`.

**Symptom.** `Send` answers `mailer message address is not a bare addr-spec; put a display name in Name` for such an address, and nothing is sent.

**Remedy.** Put the display name in `Address.Name` and the bare address in `Address.Email`; trim user input before it reaches the mailer.

### Config: a separatorless last line of a .env file is refused

**What changed.** A `.env` line without `=` or `:` is refused on the last line of a file, with or without a final newline, as it already was on every other line; it used to be dropped without a word. Shipped in `v3.14.2`.

**Symptom.** A boot that read such a file now fails naming the file, where it booted without the line — a `MELODY_ENV` written last without its value booted the default environment.

**Remedy.** Give the line its value, or remove it.

### Storage: a key that carries a `..` segment is refused

**What changed.** `LocalStorage` and the awss3 `Storage` refuse, at every door, a key that holds a `..` segment once its backslashes are read as separators, with an error that names the segment. They used to fold it: `tenant-b/../tenant-a/secret.txt` addressed `tenant-a/secret.txt` on both backends.

**Symptom.** `Put`, `Get`, `Delete`, `Exists` (and `PresignedUrl` on awss3) answer `storage key carries a ".." segment` or `object storage key carries a ".." segment` for a key they used to fold.

**Remedy.** Address the object by the key it folds to: `b` for `a/../b`. A key built from a client-chosen name should refuse a separator in that name before it reaches the storage.

### HTTP: the rate limiters key an IPv6 client on its /64

**What changed.** The default key of the rate limiters (`RateLimitMiddleware`, `RegisterRateLimitRequestListener`, `SimpleRateLimit`, `IpRateLimit` and the address fallback of `UserRateLimit`, with or without a `ClientIpResolver`) aggregates an IPv6 client address to its /64. An IPv4 address, written bare or mapped into IPv6 (`::ffff:203.0.113.7`), keys on itself as before. One host is routinely handed a /64, so keyed on the /128 it could rotate its source address and receive a fresh budget for every request: 100 requests from 100 addresses of one /64 all passed a budget of 5. With a key ceiling set, the same host also filled the key table, after which every new client was refused.

**Symptom.** IPv6 clients that share a /64 now share one budget, so a deployment whose clients sit behind one IPv6 network may see them refused sooner. `DefaultClientIp` and a `ClientIpResolver` still answer the address itself; only the key the limiter counts under changes.

**Remedy.** Size the budget for the clients of one /64, or key the limiter on something else with `SetKeyExtractor` (an authenticated identity through `UserRateLimit`). There is no opt-out to the /128: it is the defect the change closes.

### Security: an access control rule path begins with a slash and is canonical, and a raw prefix declares its reach

**What changed.** Every access control rule path that does not begin with a slash, or that carries an empty, `.` or `..` segment, is refused at declaration, by the `accesscontrol` constructors, the builder's `Require` and `AllowAnonymous` and the deprecated `security` constructors; a raw prefix rule that ends with a slash is refused as well, and `accesscontrol.NewControl` refuses the zero `Rule`. The empty raw prefix, the declared fallback, and `/` are unchanged.

**Symptom.** The application panics at boot with `access control rule path must begin with a slash`, `access control rule path must be canonical`, `access control raw prefix rule may not end with a slash` or `access control rule carries no attribute`. The rule it names never did what it said: a path without a slash or spelled `//admin` or `/x/../admin` matched nothing, since the request path is matched cleaned, so its paths reached their handlers without a decision; a raw `/api/` claimed `/api-internal` and outranked a regex rule written for that tree; a zero `Rule` denied every path no other rule claimed.

**Remedy.** Write the path with its leading slash, cleaned: `/admin` for `//admin` or `/x/../admin`. For a raw rule written with a trailing slash, declare the reach it meant: `accesscontrol.NewSegmentPrefixRule("/api", …)` for the segment, or the raw prefix without the slash when `/api-internal` belongs to it. Build every `Rule` with a constructor.

### Security: a firewall's name is declared once, and its rules are never nil

**What changed.** The builder and `Compile` refuse a second firewall of a name already declared, and a nil or typed-nil rule in a firewall's rule list; `NewCompiledFirewall` refuses the nil rule too.

**Symptom.** The application panics at boot with `security firewall name is already declared` or `security firewall rule is nil`. Two firewalls of one name were answered as the first by the registry and as the last by the manager; a nil rule answered every request behind its firewall with a 500.

**Remedy.** Give each firewall its own name, and remove the nil entry from its rule list.

### Security: rejected credentials dispatch `security.login.failure`

**What changed.** When the authenticator that supported the request answers no user, `AuthenticatorTokenSource` dispatches `security.login.failure`, carrying `security credentials rejected`, before the request goes on anonymous. A wrong `X-Api-Key` is the common case. A second factor supplied and refused, a wrong or replayed TOTP code or a recovery code the store did not redeem, dispatches it too, carrying `security second factor rejected`; a pending second factor the request has not answered yet dispatches nothing.

**Symptom.** A listener on `security.login.failure` is called for a guessed or stale api key, where it was called only when an authenticator answered an error; a failing listener now fails that request, as it already failed a successful one.

**Remedy.** None for a listener that audits or counts failures. One that assumed the event always carries an authenticator's error reads `LoginFailureEvent.Error()` as a description only.

### Application: the error handler is consulted, and the shutdown drain runs whatever failed before it

**What changed.** An error handler installed after `Application.Boot` returned now takes the framework exception listener's place, as one installed before boot-end already did. The framework listener answers every `kernel.exception` dispatch and the kernel consults the handler only when the dispatch produced no response, so a registered listener takes the handler's place entirely — and the decision was frozen at the end of Boot. The decision is now taken at each dispatch: the kernel marks the `kernel.exception` event with whether a handler is installed at that moment, and the framework listener, registered at boot-end in every process shape, stands aside for it. An application that serves `Boot`'s kernel with its own `net/http.Server` without calling `Run` keeps the framework rendering. The handler renders the errors the kernel raises; a refusal of the security firewall or of access control is rendered by the framework listener, where an application with a handler installed used to
receive it as a 500. Separately, the http wind-down no longer returns on its first failing phase: the serve result, the server shutdown and the request-scope drain each run, and each failing one contributes its cause.

**Symptom.** An error handler wired between `Boot` and `Run` starts rendering, where it used to be accepted and never called. A shutdown whose serve or server-shutdown phase failed starts reporting the open request scopes as well, joined with the earlier cause; a run that failed for one reason alone reads exactly as it did.

**Remedy.** None. An application that installed its handler before boot-end is unaffected; one that installed it later gets the behaviour its own wiring asked for. Code matching on the run error by string should read it with `errors.Is`, which traverses the join.

### Http: the session-cookie cache guard keeps the rest of `Cache-Control`

**What changed.** The guard that keeps a session-cookie response out of a shared cache reads every `Cache-Control` field line rather than the first, and splits the directive list outside quoted sections rather than on a bare comma.

**Symptom.** A response that carried `Cache-Control` on more than one field line keeps the directives on the lines behind the first, which used to be deleted; a directive carrying a quoted field-name list keeps every name in it, where a name spelled like a directive used to be dropped out of the middle of the list.

**Remedy.** None.

A `Cache-Control` line that ends inside a quoted string is the one exception: no directive of it can be read safely, and an appended `private` would land inside the quote, so the guard replaces the whole header with `Cache-Control: no-store, private`, keeping nothing of what the application wrote. **Remedy** for that case: close the quote; a response whose `Cache-Control` the guard cannot read is not cached at all.

### Container: a collection refuses a closed scope, and a live-scope registration's options are honoured or refused

**What changed.** `AllImplementing` gathered through the resolver a provider was handed refuses a closed scope, the way collecting through the scope itself already did — the refusal was keyed on a method the resolution context did not implement. `RegisterScoped` on a live scope honours `WithCollectionPriority` instead of accepting and dropping it, and refuses `WithTeardownDependency` with `ErrScopedTeardownDependencyUnsupported`, the way the container's scoped door already refuses it.

**Symptom.** A request-outliving goroutine collecting through a captured resolver receives `ErrScopeClosed` where it used to receive an empty set and dispatch to nobody. A scoped registration that declared a collection priority starts being ordered by it. A scoped registration that declared a teardown dependency on a live scope now fails at the registration call instead of installing nothing.

**Remedy.** Handle `ErrScopeClosed` from a collection made after the request ended — it is the same refusal `Get` already answers there. Drop the `WithTeardownDependency` from a live-scope registration: a scope keeps its own teardown graph, recorded from the resolutions it actually made, so there was never anywhere for the declaration to be written.

### Http: a catch-all keeps an encoded separator inside its segment

**What changed.** The request path is split on the separators the client actually sent and each segment is unescaped on its own, so a parameter may carry a slash; the catch-all rebuilt its value by joining the decoded segments back on `/`, which put the separator back where a segment boundary is. Only the separator is now re-escaped when the tail is rebuilt.

**Symptom.** A catch-all value may now contain `%2F` where the request spelled the separator that way — `/files/a%2Fb/c` binds `a%2Fb/c` and is finally distinguishable from `/files/a/b/c`, which still binds `a/b/c` unchanged. A requirement regex applied to a catch-all sees that spelling.

**Remedy.** A handler that reassembles a storage key or a proxy target from the catch-all replaces the re-escaped separator (`strings.ReplaceAll(value, "%2F", "/")`) if it wants the literal slash — not `url.PathUnescape`, which would decode a second time every other escape the segments already decoded; one whose paths never carry an encoded separator sees no change. A requirement that must admit the encoded spelling names it.

The access-control matcher, the firewall path matcher, the kernel's canonical-path guard, the static file server and its exclusion list, the compression exclusion list and the internal-auth endpoint binding read that same spelling (`http.RequestPathAsRouted`), not the decoded `URL.Path`: `/public%2F` is the resource `public/`, distinct from `/public`, so an exact rule written for `/public` does not claim it — measured, read decoded it was folded onto the public rule of `/public` while the router served it through a protected catch-all handler, to an anonymous client — and a firewall or rule written for `/admin/` does not claim `/admin%2Fusers`, a one-segment resource the router never routes under `/admin`. A rule that means to claim a resource whose name carries a separator names it with `%2F`, and so does an internal-auth caller signing the path of such a request (`HmacEnvelopeSigner.Sign` is handed the path in the routed spelling — each segment decoded, a separator encoded inside a
segment kept as `%2F`: `/files/a%2Fb` for that resource, `/files/café` for one whose segment carries no separator, never the escaped request line). The static file server resolves a file from the routed spelling, so `/static/private%2Fsecret.txt` names a file whose name carries `%2F` and no longer reaches `private/secret.txt` beneath the mount.

The internal-auth binding goes one step further and refuses a request whose path carries a segment that decodes to the literal text `%2F` (sent as `%252F`): its routed spelling is the one a separator encoded inside a segment has, so an envelope signed for `/files/a%2Fb` authenticated `/files/a%252Fb`, which the router binds to another parameter value. Signing again does not help, since no signed path can tell the two apart: an internal-auth caller that addresses a resource whose name carries the text `%2F` renames it, or carries the name in the query or the body instead of the path. The signed spelling of every other path is unchanged.

### Validation: the string-form constraints operate on strings

**What changed.** `regex`, `email`, `alpha`, `alphanumeric` and `numeric` refuse a value that is not a string instead of silently passing it, and `min`, `max` and `notBlank` no longer measure the fmt rendering of a non-string — all three refuse the type. A nil pointer and the empty string still pass the five format constraints, so optional-field composition is unchanged.

**Symptom.** A string-form rule on a non-string field — `regex` on `[]byte`, `max=10` on an `int`, `notBlank` on a `bool` — now rejects every value with `value must be a string`. It previously either passed everything (the format five, and `notBlank` on `false`/`0`/empty collections) or measured the Go rendering: an empty slice passed `min=1` as the two runes of `[]`, and a five-byte `[]byte` failed `max=5` at a rendered width of twenty-one.

**Remedy.** Move the rule to a string field, or use the constraint built for the type: [`greaterThan`/`lessThan`](../validation/constraint_greater_than.go) for numeric ranges, [`notEmpty`](../validation/constraint_not_empty.go) for collections. A rule that must inspect a non-string type is a custom [`contract.Constraint`](../validation/contract/constraint.go).

### Validation: a parameterized rule needs its parameters, whole and non-negative

**What changed.** Three related refusals in how rule parameters are read. A parameterized rule named without parameters (`regex`, `regex()`, `max()`, `lessThan`) fails closed instead of validating with the registered singleton — the bare `regex` validated with the match-everything `.*` default, the bare `lessThan` meant "less than 0", the bare `max` meant the constructor's 100. A numeric bound must be an integer in its entirety: the parse previously accepted a valid leading integer and dropped the rest, so `lessThan=-0.5` became a bound of 0 and accepted `-0.2`, which the tag as written refuses. And [`Regex.WithParams`](../validation/constraint_regex.go) refuses an empty pattern, while [`MinLength`](../validation/constraint_min_length.go) and [`MaxLength`](../validation/constraint_max_length.go) refuse a negative bound.

**Symptom.** A tag of any of these shapes now reports `invalidRuleSyntax` on every value it reaches, where it previously enforced a configuration nobody wrote — or nothing at all. The refusal reason travels in the error context under `cause`, and because `invalidRuleSyntax` is one of the rule-wiring codes the kernel already classifies, the 400 is recorded at error level and that context stays out of the response body.

**Remedy.** Write the parameter the rule needs: `regex(pattern=^[a-z]+$)`, `max=100`, `lessThan=0`. A pattern genuinely meant to match everything says so explicitly. The contract on [`ParameterizedConstraint`](../validation/contract/constraint.go) now states that the registered instance is a template for `WithParams` and never a fallback configuration.

### Validation: an answer holds at most 1,000 errors, and a truncated list or map is reported once

**What changed.** One `Validate` call stops at the first error past 1,000, or at the first past 512 KiB spelled in the paths and messages of its answer, and closes its answer with one entry under the root field `""` whose code is `errorLimitExceeded` and whose context holds `maxErrors` and `maxAnswerBytes`, so an answer exhausted by count holds 1,001 entries. The depth cut (`nestingDepthExceeded`) of the members of a list or a map is reported once under the path of the list or the map (`items`), no longer once per element (`items[0]`, `items[1]`, …); a truncated struct field keeps its own entry.

**Symptom.** A client enumerating `validationErrors` may meet the `errorLimitExceeded` entry at the end of a long answer, and a depth-cut entry of a list or a map names the container instead of its elements.

**Remedy.** Treat `errorLimitExceeded` as "more errors exist": show the entries received and ask for the request to be corrected and resent. A client that mapped a depth-cut entry to an element should map it to the container it names.

Two spellings inside an entry are bounded too. A map key past 128 bytes is spelled as its first 128 bytes, cut on a rune, followed by `...(truncated)`, and a path past 256 bytes keeps its tail behind a leading `...(truncated)`. A truncated key or path no longer names its value exactly, and two long keys sharing a 128-byte head spell alike: a client that addresses form fields by the entry's `field` shows an entry carrying `...(truncated)` as an error of the request as a whole. `NewValidatorWithLimits` (`ValidatorLimits.MaxRenderedPathLength`, beside `MaxErrors` and `MaxAnswerBytes`) moves the path, count and answer limits; the 128-byte key cut is fixed.

### Validation: a negative length bound is refused at construction

**What changed.** [`validation.NewMinLength`](../validation/constraint_min_length.go) and [`validation.NewMaxLength`](../validation/constraint_max_length.go) panic on a negative bound, naming it. The tag door (`validate:"min=-1"`) refuses the same value with a parse error rather than a panic, because a tag is data a request path reads while a constructor argument is a declaration.

**Symptom.** A call passing a negative bound — almost always a computed value that came out wrong — now fails at construction instead of returning a constraint.

**Remedy.** Clamp the value at the call site if it can legitimately be negative: `max(0, bound)`. What the refusal replaces is worse than a panic in both directions — `NewMinLength(-1)` built a rule that accepted every value in silence, reading as enforced while validating nothing and leaving no record anywhere, and `NewMaxLength(-1)` built one that refused every value including the empty string with `this field must not exceed -1 characters`, which the client was handed.

### Validation: a non-numeric value under `lessThan`/`greaterThan` answers `notNumeric`

**What changed.** `LessThan` and `GreaterThan` (the `lessThan` and `greaterThan` rules) answer a non-nil value whose kind, behind its pointers, is not numeric — a string, a slice, a struct — with the code `notNumeric` (`ConstraintLessThanErrorNotNumeric`, `ConstraintGreaterThanErrorNotNumeric`), where they answered it with the bound's own code, `greaterThanMax` or `smallerThan`. A nil value still passes, and a nil pointer and a NaN keep the bound's code.

**Symptom.** A validation answer for a non-numeric value under a bound carries `notNumeric` where it carried `greaterThanMax` or `smallerThan`; a numeric value past the bound keeps its code.

**Remedy.** A client, a translation catalogue or a test keyed on the code maps `notNumeric` for these rules, the code the `numeric` rule already answers. `greaterThanMax` and `smallerThan` still cover a numeric value past the bound, a nil pointer and a NaN.

### Validation: a tag that parses to no rule at all is a syntax error

**What changed.** A `validate` tag that survives the empty and skip-marker guards and then yields no rule — `validate:","` is the plain case — reports `invalidRuleSyntax` instead of being accepted as a request to validate nothing. The empty tag and the explicit skip marker `-` are unchanged and still skip the field.

**Symptom.** A field whose tag is malformed in this particular way now rejects every value, where it previously declared validation and enforced none.

**Remedy.** Write the rules the field needs, or write the skip marker `-` if the field is deliberately unvalidated.

### OpenAPI: the generated document follows the repaired validator, in the restrictive direction

**What changed.** The schema mirror in [`openapi/schema.go`](../openapi/schema.go) advertises what the repaired validator actually enforces, so the document generated by `melody:openapi:generate` and served by `SpecHandler` changes for every tag class the validation sections above describe. A bare parameterized constraint, an empty `regex` pattern, a malformed or negative `min`/`max` bound and a tag that parses to no rule are advertised as unsatisfiable fields — an impossible facet window, or `not: {}` beside a `$ref` — and such a field is now also listed `required`, because the validator rejects the absent zero value through the same refused rule. The string constraints on a non-string shape are advertised as the refusal they now are: a nullable field accepts exactly `null`, a non-nullable one nothing, and `notBlank` makes any non-string field unconditionally unsatisfiable. The stringified-length reading of `max` on numeric and boolean fields, the `[]byte`/`time.Time` exemptions and
the value-embed brace floor are gone with the behaviour they mirrored. The lockstep is held by an executable proof, [`openapi/schema_test.go`](../openapi/schema_test.go) — the only place `openapi` imports `validation`, test-only — documented in [`OPENAPI.md`](package/OPENAPI.md).

**Symptom.** A published spec regenerated under this release shrinks or contradicts fields whose tags the validator refuses — and a spec-driven client, a contract test or a generated SDK starts failing on those fields at generation or validation time, where the previous document advertised satisfiable bounds the server never honoured and the failures arrived as production 400s instead.

**Remedy.** Treat every newly unsatisfiable field in the regenerated document as the misconfiguration report it is, and fix the tag: give the bare constraint its parameter, move a string rule onto a string field, replace `min`/`max` on numerics with `greaterThan`/`lessThan`. A document with no unsatisfiable fields means every declared rule is one the server can actually enforce.

### Logging: `LogError` anchors the record on the error it was handed

**What changed.** [`LogError`](../logging/logger.go) reads the level, message and context of the error the caller passed in, and reads the already-logged mark at the depth [`exception.MarkLogged`](../exception/utility.go) writes it — the nearest `AlreadyLogged` implementer in the chain. It used to search the chain for the nearest `*exception.Error` for both, which disagreed with the writer on every chain whose markable link is a different type, and anchored the record on whatever exception sat deepest. An error that is not a top-level `*exception.Error` now carries the context of the nearest context provider in its chain plus the cause chain walked from its own wrap link, where it used to be logged with no context at all.

**Symptom.** Records change level and content. An `HttpException` at 500 wrapping an info-level cause used to be filed at info and dropped whole by a production threshold; it is now filed at error with the wrapper's own message. A wrapped-then-marked error stops producing two records. Records for foreign errors gain `cause`, `causeChain` and `causeContextChain`.

**Remedy.** None; tooling that parses log records should expect the richer shape. An alert tuned to the volume of info-level records from wrapped http exceptions will see that volume move to error, which is where those failures always belonged.

### Logging: a record whose level is not one of the five weighs as an error

**What changed.** The JSON logger gives a record with an unrecognised level the priority of `error` instead of the default lowest priority. The label still carries the raw level, so the record says what it was handed.

**Symptom.** Records that used to vanish under any threshold at or above info now appear at error. The case that produced them is the zero-value `&exception.Error{}` a recovery handler can carry: its level is the empty string, it was filed as debug, and its fatal record was dropped by every production configuration.

**Remedy.** None. A deployment that was unknowingly discarding these records will see them; each one names a value constructed without a level, which is worth finding.

### Logging: the JSON timestamp carries nanosecond precision in UTC, and its order is the write order

**What changed.** The `time` field is RFC 3339 with the nanosecond field written to its full width and the instant rendered in UTC, rather than `RFC3339`, and the stamp is taken inside the write mutex, so the order of the stamps is the order of the writes. Taken above the lock, the stamp said when the record was FORMED, and the two orders diverged by however long the work between took.

**Symptom.** The `time` field gains a fractional part of exactly nine digits and always ends in `Z`. Whole-second stamps made every record of a busy second indistinguishable; the fraction parses under the RFC 3339 layouts a consumer already uses, so a parser reading `time.RFC3339` is unaffected. A record written in a process whose local zone is not UTC now carries the same instant with the UTC offset rather than the local one.

The full width is what makes the stamps sortable as text, which is the whole of what taking them under the lock buys: `time.RFC3339Nano` trims trailing zeros, so a record landing on a whole second rendered without a fraction at all and sorted after every fractional record of that same second. Rendering in UTC closes the same hole for a zone whose offset moves.

**Remedy.** None for a consumer that parses RFC 3339. A test asserting a whole-second stamp by string equality compares a prefix instead, and one asserting a local-zone offset reads UTC.

### Logging: the JSON logger reports its own failed write, once, on stderr

**What changed.** When a write to the logger's output fails, the first such failure of that logger's life is echoed to stderr. It is echoed directly rather than through the emergency logger, which is itself a JSON logger and would re-enter the write that just failed, and it stays silent when this logger's own output already is stderr.

**Symptom.** A new line on stderr — `melody: the json logger failed to write a record to its output: ...` — from a process whose log destination is full, read-only, or on a vanished mount. Previously the entire journal went silent with no signal on any channel and the operator read a healthy-looking empty file.

**Remedy.** None; the echo is once per logger, so a destination that fails on every record does not move the flood from one channel to the other.

### Logging: label maps are copied at every door that takes one

**What changed.** [`NewJsonLoggerWithLabels`](../logging/json_logger.go), [`NewDefaultLoggerWithLabels`](../logging/default_logger.go), [`NewLoggingConfiguration`](../logging/logging_config.go) and `LoggingConfiguration.LevelLabels` copy the label map instead of sharing it by reference.

**Symptom.** A caller that built a logger and then mutated the map it still holds no longer changes that logger's labels.

**Remedy.** Build the map before handing it over. What the copy replaces is a fatal concurrent map access no recover reaches: the map is read lock-free on every `Log` call, so a write after construction raced every record being written.

### Logging: a plain-text record is one line, whatever the payload says

**What changed.** The default logger and `LogError`'s process-logger fallback escape the control characters of the message and of the rendered context before writing them.

**Symptom.** A message or a context value containing a line break, a carriage return or an escape sequence renders escaped rather than being obeyed. Text of unknown origin — a header, a form field, a url — regularly reaches these lines.

**Remedy.** None. What the escaping replaces is a record that could be ended early by its own payload, with a fully-formed fake record started after it at whatever level the payload named; the JSON sibling has the same guarantee from its encoder for the C0 block and the two Unicode line separators, and spells the C1 block, which the encoder leaves raw, as `\u00NN` escapes itself.

### Logging: an exit code outside 1..255 is refused

**What changed.** `LogOnRecoverAndExit` and `LogOnRecoverAndExitAfter` refuse an exit code outside 1..255 with a panic naming the rule, the rule `exception.NewExitError` enforces, applied to the code the handler itself would exit with.

**Symptom.** A program that passed `0` or a code above 255 to the exit handler panics at the call, where the process exited with a code the operating system truncated, or with the success a supervisor read as a clean stop.

**Remedy.** Pass a code in 1..255; a clean stop returns instead of going through the exit handler.

### Logging: `LogOnRecover` only logs

**What changed.** [`LogOnRecover`](../logging/recover.go) no longer terminates the process. A recovered `*exception.ExitError` used to be logged and answered with `os.Exit`, skipping every teardown above the defer; it is now re-panicked unchanged when `panicAgain` is set, so its code reaches the process boundary, and logged and swallowed like any other panic when it is not.

**Symptom.** A goroutine or a command wrapped in `defer logging.LogOnRecover(logger, false)` that panicked with an exit error used to end the process with that code; it now logs the error and returns, and the wrapper carries on as if it had succeeded.

**Remedy.** Where the recovery was meant to be the process boundary, call `LogOnRecoverAndExit` or `LogOnRecoverAndExitAfter` from a deferred function that recovers itself — `defer func() { logging.LogOnRecoverAndExit(logger, recover(), 1) }()` — since both take the recovered value and `defer logging.LogOnRecoverAndExit(logger, recover(), 1)` would evaluate `recover()` when the defer is declared, as nil. Where the panic should keep travelling to the boundary that owns the exit and the teardown, pass `panicAgain` as `true`. Leave `LogOnRecover(logger, false)` where a panic is meant to be logged and absorbed.

### Config and bag: the float string grammar is decimal

**What changed.** The shared parser behind `Parameter.Float` and `bag.Float64` narrows its **string** grammar to plain decimal: an optional sign, digits and at most one decimal point. It used to read `strconv.ParseFloat` in full — underscore spellings (`"1_000.5"`), hexadecimal floats (`"0x1p10"` is `1024`) and exponents (`"1e3"`) all parsed, which is wider than the strict base-10 grammar `Int` reads.

**Symptom.** A configuration or bag value written in one of those spellings now fails the accessor with a refusal naming the decimal grammar, where it previously converted silently. Typed values (`float64`, `float32`, integers) are untouched, and `NaN`/`Inf` remain refused as before.

**Remedy.** Write the value in decimal: `1000.5`, `1024`, `1000`. A value that genuinely needs scientific notation is a computed value, not a configuration literal — compute it, or store the decimal expansion.

### Bag: `Get` answers a copy of the aliasing shapes

**What changed.** [`ParameterBag.Get`](../bag/parameter_bag.go) copies a stored `[]string` or `map[string]string` before answering, at exactly the depth `All` already copied. Every other type is returned as stored.

**Symptom.** A caller that mutated the value `Get` answered — and relied on the mutation reaching the bag — no longer writes through: the bag keeps its own value. That reliance was a data race with any concurrent reader and is exactly what the copy exists to prevent. Callers that treat the answer as read-only, which is what the documentation prescribed, see one allocation per slice- or map-valued `Get` and nothing else.

**Remedy.** Mutate through the writing doors: `Set` replaces a value, `AppendString` appends under one critical section.

### Cache: the manager no longer closes a backend it was handed

**What changed.** [`NewManager`](../cache/manager.go) builds a manager that does not own its backend: `Close` leaves the backend open, because on the container path both are registered services and the container closes each one itself — the cascade closed the backend twice, which a backend wrapping a connection typically reports as a failure on the second call. `NewManagerOwningBackend` keeps the cascade for the caller that builds both by hand.

**Symptom.** A manager built directly with `NewManager` over a hand-built backend no longer stops that backend's cleanup goroutine on `Close`; the backend outlives the manager until its own `Close`.

**Remedy.** A caller that builds both by hand and wants one `Close` to end both switches to `NewManagerOwningBackend`. The container path needs no action.

### Cache: a closed in-memory backend refuses every operation

**What changed.** [`InMemoryBackend`](../cache/in_memory.go) carries a closed flag: after `Close`, every operation answers `cache backend is closed` instead of silently succeeding against a map whose cleanup goroutine is gone — an entry written after `Close` was never reclaimed by anything and grew the map for the rest of the process. `Close` itself stays idempotent.

**Symptom.** A write or read that races a shutdown past the backend's `Close` receives an error instead of a silent success that nothing would ever sweep.

**Remedy.** None for the ordinary lifecycle. Code that deliberately used a closed backend as a plain map keeps a backend it does not close, or its own map.

### Cache: the in-memory backend refuses what it silently accepted

**What changed.** Four degenerate inputs that used to be absorbed are refused. The empty key answers `cache key is empty` on every operation — it used to be a real key, which the `rueidis` backend refuses, so every caller whose key came up empty silently shared one entry until the deployment switched backends. A negative ttl on `Set`/`SetMultiple` answers `cache ttl is negative` — it used to store an immortal entry, the exact opposite of a ttl computed from an already-passed deadline; zero keeps meaning no expiry. `Increment`/`Decrement` on an existing empty or blank payload answer `cache value is not a valid int64` the way any textual payload does — it used to be adopted as a zero counter and overwritten, destroying the entry, where redis `INCRBY` errors. A negative `maxItems` panics at construction — it used to silently mean unbounded, disarming eviction the operator believed was armed.

**Symptom.** Each refused input surfaces as an error (or, for `maxItems`, a boot-time panic) at the call that produced it, instead of a silently wrong cache.

**Remedy.** Fix the calling code: supply a non-empty key; when a ttl computed from a deadline comes out negative, the deadline has passed, so skip the write (or `Delete` the key) rather than clamping it at zero, which stores an entry that never expires; keep counter keys away from non-counter writes; and pass `0` for an explicitly unbounded backend.

### Cache: a counter payload is read on the redis integer grammar

**What changed.** `Increment` and `Decrement` on the in-memory backend parse an existing payload on the grammar redis `INCRBY` accepts, not Go's lenient one: an optional minus, then a first digit of 1-9 unless the whole number is the single digit `0`, and nothing else.

**Symptom.** A counter whose stored payload is `+1`, `01`, `-0` or digits with surrounding whitespace answers `cache value is not a valid int64` where it used to be read as a number and overwritten.

**Remedy.** Write counters through `Increment`/`Decrement` only. A payload written by other code, or migrated from elsewhere, is rewritten in the canonical decimal form (`strconv.FormatInt`) — no sign but a leading minus, no leading zero, no `-0`, no whitespace — which both backends read alike.

### Cache: the key grammar is the contract's, on both backends

**What changed.** `cachecontract.Backend` now states the key grammar — non-empty, no spaces, no newlines, at most 1024 bytes — and the in-memory backend enforces it with the same refusals the redis backend always answered. The two implementations of one promise refused different keys.

**Symptom.** A key carrying a space or a newline — typically built from user input — now fails every operation against the in-memory backend with `cache key contains spaces`/`cache key contains newlines`, where it silently worked in development and failed only in production.

**Remedy.** Sanitize the key at the call site (hash it, or strip the whitespace). The refusal names the key.

### Cache: a payload the serializer cannot decode is a typed miss

**What changed.** [`Manager.Get`](../cache/manager.go) wraps a deserialization failure in the new [`DeserializationError`](../cache/deserialization_error.go), and [`Remember`](../cache/remember.go) treats that type as a miss: the callback recomputes and its `Set` overwrites the corrupt payload, so the key heals instead of staying poisoned until an expiry a ttl of zero postpones forever. [`Manager.Many`](../cache/manager.go) no longer discards the whole answer over one corrupt entry: the entry is left out the way an absent key is, and the error returned beside the good values is a `DeserializationError` naming the culprit keys deterministically. Every other error keeps meaning the cache itself failed.

**Symptom.** A key whose payload was corrupted out-of-band recovers on the next `Remember` instead of erroring forever; `Many` over a corrupt entry returns the good values plus a typed error naming the bad keys, where it used to return nothing and an anonymous encoding error.

**Remedy.** None for most callers. A caller of `Many` that treated any error as "no values" now also has the partial map available; a custom `Cache` implementation that wants the same self-healing under `Remember` wraps its own deserialization failures with `NewDeserializationError`.

### Cache: `Remember` answers one shape on the miss and on every hit

**What changed.** The computing call of [`Remember`](../cache/remember.go) returns the value passed through the manager's serializer round-trip — one local encode and decode, no backend involved — which is the exact shape every cached call answers. Until now one key had two shapes: the callback's own value on the miss, the decoded generic form on every hit, so a type assertion worked on the cold path and failed on the warm one, from the second call on. A `Cache` implementation that does not expose its stored shape answers the callback's value unchanged.

**Symptom.** A callback returning `int` is answered as `float64` on the FIRST call too, and a struct as `map[string]any`, where the miss used to answer the callback's own types. The cost is uniform rather than deferred: an integer beyond 2^53 comes back changed on the computing call as well.

**Remedy.** Type-assert against the decoded shape, or decode into a typed target. Where a cached value carries an integer that large, carry a version inside it or key it so it never decodes through JSON.

### Cache: the zero-value RememberOption reads as the defaults

**What changed.** A `&RememberOption{}` built as a literal used to silently disarm the stampede protection it never asked to configure, and its zero `waitTimeout` made every miss answer an instant timeout; [`Remember`](../cache/remember.go) now reads the exact zero-value option as `NewDefaultRememberOption()` — protection on, wait unbounded. Separately, a `waitTimeout` of zero set through the constructor now means no waiting rather than no answer: a result the in-flight call has already memoized is taken without blocking, and only a flight still in the air answers with the timeout.

**Symptom.** Callers passing a literal option regain the single-flight callback the default promises; callers polling with a zero timeout receive a completed result instead of a guaranteed error.

**Remedy.** None. A caller that genuinely wants protection off builds the option through `NewDefaultRememberOption().WithStampedeProtectionEnabled(false)`, which carries a non-zero shape and stays what it says.

### Cache: `WithContext` answers a copy of the option

**What changed.** [`RememberOption.WithContext`](../cache/remember.go) answers a copy of the option carrying the context and leaves the receiver as it was. On the frozen majors every setter, `WithContext` included, writes the receiver.

**Symptom.** A service that keeps one option and calls `WithContext` on it per request no longer hands the context of one request to the wait of every concurrent request on that option, and no longer races on the field when two requests derive at once; the chained spelling `NewDefaultRememberOption().WithContext(ctx)` behaves as it did. A caller that called `shared.WithContext(ctx)` for its side effect and then passed `shared` keeps an option without a context — an unbounded wait, the default.

**Remedy.** Pass the value `WithContext` answers: `option := shared.WithContext(request.HttpRequest().Context())`, then `Remember(cache, key, ttl, callback, option)`.

### Cache: a value-kind Cache no longer coalesces in Remember

**What changed.** [`Remember`](../cache/remember.go) coalesces concurrent callers under one in-flight computation only for pointer-kind `Cache` implementations, whose address tells instances apart. A value-kind implementation used to share one flight per type: two different instances with different backends collapsed onto one leader, and the second caller received — and cached nothing from — the value computed for somebody else's cache. A value-kind instance now runs every callback itself.

**Symptom.** A struct- or map-kind `Cache` implementation loses stampede deduplication and never a correct answer.

**Remedy.** Implement `Cache` on a pointer receiver to regain coalescing.

### Cache: a recovered panic carries its cause

**What changed.** The recovery boundaries of [`cache.Remember`](../cache/remember.go) hand the panic value on as the CAUSE of the error they fabricate, and capture the stack of the goroutine that raised it. The `panic` context key they already wrote is unchanged; `panicStack` is added beside it. A panic raised by the cache itself — the backend or the serializer, on the leader's own reads and writes — is now reported as `cache remember cache access panicked` rather than being blamed on the callback, which the wrapper recovers separately.

**Symptom.** `errors.Is` and `errors.As` on the returned error now reach the failure underneath, where before they stopped at the fabricated wrapper. A diagnosis that followed `cache remember callback panicked` into a callback that never panicked now names the cache access instead.

**Remedy.** None for a reader that only renders the error. A caller that branches on `errors.Is` against a sentinel it also uses for non-panic failures should check whether it means to treat a panicked callback the same way.

### Serializer: a refusal of one type is not a refusal of the negotiation

**What changed.** `Accept: application/json;q=0` against a manager that also holds `text/plain` is answered with plain text rather than `406 Not Acceptable`. A type covered by a `q=0` range is recorded as refused and can never be served — by the negotiation or by the fallback, which steps past JSON when JSON is what was refused — and `ErrNotAcceptable` is answered only when every registered type is refused.

**Symptom.** A request whose accept header names one type it does not want, against an application with more than one serializer registered, receives a representation where it used to receive a 406.

**Remedy.** None: this is what the manager's own comment and `SERIALIZER.md` promised. A client that wants nothing at all still gets its 406 by refusing everything — `*/*;q=0`.

### Serializer: a manager without JSON answers with its own first serializer

**What changed.** A manager deliberately configured without `application/json` answers an empty or unmatched accept header with its first configured serializer in lexical MIME order. It used to refuse with `no default serializer configured` while a serializer sat beside the refusal, and the http result handler, finding no `service.serializer` registered, answered that refusal with hardcoded JSON — the representation the configuration had excluded.

**Symptom.** A controller result requested without an accept header, or with one naming no configured type, is served by the first configured serializer, under its content type, where it was served as `application/json`.

**Remedy.** None when JSON was excluded on purpose. An application that relied on JSON being served anyway registers `application/json` in its manager's map; JSON is then the default again.

### Serializer: the accept header is read on the one strict grammar

**What changed.** The manager's own header parser reads `q` through [`internal.ParseQualityValue`](../internal/quality_value.go) and splits members and parameters through [`internal.SplitOutsideQuotes`](../internal/split_outside_quotes.go), the grammar the http readers already shared. A `q` outside the RFC 7231 qvalue grammar — digits past the third decimal are tolerated when they are zeros — drops its whole member instead of being scored as full acceptance, clamped into a fabricated refusal, or carried through as a `NaN` weight no comparison could select or refuse; and a comma or semicolon inside a quoted parameter value stays inside its member, so the `q=0` in `text/plain;version="1,2";q=0` keeps covering the type it names instead of being detached from it.

**Symptom.** `q=1e-1` and `q=1.5`, which used to be accepted, now drop their member. A header whose every member is malformed matches no candidate and is answered with the default representation by the manager itself, no refusal raised; only a header holding more members than the negotiation reads is refused whole and answered `406`.

**Remedy.** Spell `q` within the RFC grammar — a zero with up to three decimal digits, or a one with up to three zero decimals.

### Serializer: two mime keys that normalize to one are refused at construction

**What changed.** `NewSerializerManager` refuses a map in which two spellings collapse onto one normalized key — `application/json` and `Application/JSON; charset=x` — naming the normalized key and both spellings in sorted order. The overwrite used to be silent, with map iteration order deciding which serializer survived, so the winner could change from one boot to the next and the loser vanished. A typed-nil serializer instance is refused exactly like the untyped nil, at construction rather than on the first request the negotiation routes to it.

**Symptom.** An application whose serializer map carries two spellings of one media type fails to build its manager instead of booting with an arbitrary winner.

**Remedy.** Register each media type once, under any spelling.

### Serializer: a plain-text payload is never aliased into the caller's buffer

**What changed.** `PlainTextSerializer.Serialize([]byte)` returns a copy rather than the caller's backing array, and `Deserialize` into a `*[]byte` stores a copy rather than the payload slice itself. A typed-nil pointer target is refused with the same error the untyped nil gets, where it used to pass the plain comparison, match its case and dereference nil on the assignment.

**Symptom.** None for a caller that did not rely on the aliasing. A caller returning a pooled buffer after `Serialize` no longer overwrites the bytes it believed it had snapshotted.

**Remedy.** None.

### Clock: `FrozenClock.Advance` refuses a negative duration

**What changed.** `Advance` accepted a negative duration and silently moved the frozen clock backwards, breaking the monotonic invariants the code under test relies on. It now panics with `invalid advance duration`; zero remains a no-op.

**Symptom.** A test advancing by a negative duration panics at the call site.

**Remedy.** Use `TravelTo`, the deliberate door for backwards motion.

### Clock and runtime: the nil refusals read through the interface

**What changed.** `ClockMustFromContainer`, `ClockMustFromResolver`, `runtime.New` and the `runtime` resolvers judge their arguments through the interface rather than with a plain `nil ==` comparison, so a typed nil is refused by name at the door it was handed to. `selectRuntimeResolver` reads the same way: a custom `Runtime` whose `Scope()` yields a typed nil no longer has its healthy container bypassed.

**Symptom.** A wiring mistake that used to surface as a nil dereference inside the container package — on the request path, with the panic blaming the container — is now refused where it was made, naming the argument.

**Remedy.** None.

### Event: a subscriber installation can be held as a registration, and one pointer is installed once through `AddSubscriber`

**What changed.** `event/contract.EventDispatcher` keeps the released `AddSubscriber(subscriber)` and `RemoveSubscriber(subscriber) int`, filed under the subscriber's pointer. Both framework dispatchers also implement `event/contract.SubscriberRegistrar`: `AddSubscriberWithRegistration(subscriber)` answers an `event/contract.SubscriberRegistration`, and `RemoveSubscriberRegistration(registration)` removes that one installation. **Behavioural change**: `AddSubscriber` refuses a second installation of one pointer through itself with "event subscriber is already registered", as v2.13.0 does.

**Symptom.** None at compile time. An application that installed one subscriber pointer twice through `AddSubscriber` now panics at that call; one that installs a value subscriber through it panics as v3.13.0 did, with "event subscriber pointer is required to add a subscriber".

**Remedy.** Install a subscriber once through `AddSubscriber`, or hold the dispatcher as `SubscriberRegistrar` and keep the registration when it has to be installed twice or is a value:

```go
registrar, isRegistrar := eventDispatcher.(eventcontract.SubscriberRegistrar)
if true == isRegistrar {
    registration := registrar.AddSubscriberWithRegistration(subscriber)
    // later
    removedCount := registrar.RemoveSubscriberRegistration(registration)
}
```

**Why the registration door exists.** A subscriber filed under its own pointer is not always identifiable: a subscriber struct that carries no fields occupies no memory, and every zero-size allocation in Go answers one address, so two instances of such a type are one identity under the pointer. `AddSubscriber` refuses the second of them, as v2.13.0 does, rather than let `RemoveSubscriber(a)` take down `b`'s listeners as well. The registration is an id the dispatcher issues, so through `SubscriberRegistrar` two installations of one subscriber are removed independently and a value subscriber installs like any other. `RemoveSubscriber` removes only what `AddSubscriber` installed; an installation made through the registration door is removed through its registration.

### Event: a dispatch that skipped a required listener fails closed, with a type you can assert

**What changed.** When a listener ends a dispatch early — by stopping propagation or by failing — and a listener marked required through `RequiredListenerRegistrar` sits behind it, the dispatch returns an `*event.RequiredListenerSkippedError` instead of completing, or instead of returning only the ending listener's own failure. The http kernel refuses such a dispatch on `kernel.request` and `kernel.controller` even when a listener produced a response, dropping that response for the error page.

**Symptom.** A listener that stops propagation and answers the request at a priority ahead of a required listener — an http cache above the access-control listener is the shape this was found in — now yields a 500 error page where it used to deliver its own response. A dispatch that used to complete quietly now returns an error.

**Remedy.** This is the guarantee working; the previous behaviour served pages with access control never consulted. If the listener is legitimately entitled to short-circuit past required listeners, mark it: `MarkListenerMaySkipRequiredListeners(registration)`. Both marks default off, so a dispatcher with no marked listeners behaves exactly as before. Assert the type on the error a dispatch returns DIRECTLY rather than through `errors.As`: a listener may dispatch further events, and a nested dispatch skipping a required listener of its own travels up as the cause of an ordinary listener error, which is a different and wider policy.

### Event: marking an unknown registration panics, and the adapter refuses a dispatcher that cannot mark

**What changed.** `MarkListenerRequired` and `MarkListenerMaySkipRequiredListeners` panic when the registration is not one the dispatcher holds, where an unknown registration used to be a documented silent no-op. `EventDispatcherAdapter` panics when the dispatcher it wraps does not implement `RequiredListenerRegistrar`, where it used to absorb the mark.

**Symptom.** A boot that marked a stale or hand-built registration now panics with `event listener registration is not registered`. An adapter over a custom dispatcher panics with `the wrapped event dispatcher cannot mark required listeners`.

**Remedy.** Mark the registration `AddListener` returned, not one assembled by hand. If you wrap a dispatcher of your own and want the required-listener guarantee, implement `RequiredListenerRegistrar` on it — the silent absorption was the defect: callers probe for that interface precisely to learn whether the guarantee is available, and the adapter satisfies the probe on its own behalf, so swallowing the mark answered the probe yes and left the guarantee unarmed.

### Event: a panic the dispatcher recovers carries its value as the cause

**What changed.** The dispatcher's outer recovery, the one that describes a panic as `event dispatch panicked`, carries an error-shaped panic value as the error's cause through `exception.PanicCause`, as a listener's recovery already did; a typed-nil error value is not taken as a cause.

**Symptom.** An `*exception.HttpException` panicked from an event's own method answers its own status, where the request was answered 500; `errors.Is` and `errors.As` on the dispatch error reach the panicked error; its context and cause chain reach the journal record.

**Remedy.** None for an application that only logs the failure. One that classified a failed dispatch as a 500 whatever was panicked, or matched on the error alone, expects the panicked value's own status and chain.

### Event and debug: subscriber declarations are validated whole, and `debug:events --verbose` changes its JSON shape

**What changed.** `AddSubscriber` validates every subscribed event before registering a single listener, and refuses a subscriber that declares no events as well as an event name mapped to an empty list. Under `--verbose`, the JSON document of `debug:events` carries `data.{events, listeners}` where it carried the event list alone; without `--verbose` the shape is unchanged.

**Symptom.** A subscriber whose declaration is partly malformed now panics before anything is installed, where it used to install the valid part and then panic. A subscriber assembled from configuration that produced an empty declaration now fails the boot instead of registering nothing and reporting success. A machine consumer reading `data.items` from `debug:events --format=json --verbose` finds it under `data.events.items`.

**Remedy.** Fix the declaration — the half-installed subscriber was the defect: its first event's listeners were live and firing under a subscriber the caller had been told was refused. For the JSON consumer, read `data.events.items` under `--verbose`, or drop the flag; the listener detail, including the marks that say whether the fail-closed guarantee is armed, is now reachable from JSON at all, which it was not before.

### Cli: `NewCommandContext` no longer exits inside `Run`

**What changed.** [`cli.NewCommandContext`](../cli/command.go) installs an inert `ExitErrHandler`: the engine's default called `os.Exit` from inside `Run` on any error a command returned, skipping the application's teardown, and an error now returns from `Run` to its caller, an exit-coded one included.

**Symptom.** Code that drives the root command itself — a test, or a binary calling `Run` without `Application` — sees `Run` return the error where the process used to end inside it with the error's code.

**Remedy.** Check the error `Run` returns and choose the exit code after the cleanup, which is what `Application` does. A caller that wants the engine's own exit sets `ExitErrHandler` back on the context it was handed.

### Cli: a failing command's `[error]` line goes to the error stream, in every format

**What changed.** The `[error]` line of a failing command is written to the command's `ErrWriter`, standard error by default, whatever the format, where it ended the document on the output stream and `--format=json` wrote none.

**Symptom.** A redirected or piped standard output no longer ends with the `[error]` line; under `--format=json` a failing command now prints the line, on standard error.

**Remedy.** A script that read the failure off standard output reads standard error, or the exit code, and keeps the two streams apart so the line never lands inside a JSON document. A test or an application that captures the error stream sets it through `Root.SetErrorWriter`, or `ErrWriter` on the command.

### Debug: `NewMiddlewareCommandWithProviders` describes the pipeline, and `NewMiddlewareCommand` refuses a nil provider

**What changed.** `debug.NewMiddlewareCommand` keeps its released one-provider form over `MiddlewareProvider`, listing the provided middlewares in order, each named by its function, and refuses a nil provider by panic. `debug.NewMiddlewareCommandWithProviders` takes two channels: `MiddlewareDescriptionProvider`, which reports the pipeline as the selection and the ordering see it with no factory run, and `MiddlewareBuildProvider`, which produces the built chain; the framework's own wiring uses it. A zero-value command answers a named refusal instead of calling a nil function.

**Symptom.** A command constructed by hand with a nil provider panics at construction. An application that lets `Application.bootCli` register the debug family — which is every application that does not wire the command by hand — sees the inactive entries and their reasons in the listing.

**Remedy.** None for the released form. To have a hand-wired command describe without building, hand in the two providers the application already has:

```go
debug.NewMiddlewareCommandWithProviders(
    func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
        return myPipeline.Describe(kernelInstance.Environment(), group)
    },
    func() ([]httpcontract.Middleware, error) {
        middlewares, _, buildErr := myPipeline.Build(kernelInstance, group)

        return middlewares, buildErr
    },
)
```

**Why the two channels.** One provider returns the built chain, so listing the pipeline means building it — every factory run and every dependency resolved as the price of a table — and the entries the selection dropped cannot be reported at all, because a built chain does not carry them. The two channels are what let the default listing describe and `--build` build.

### Debug: `debug:container` and `debug:middleware` describe by default and build under `--build`

**What changed.** The bare `debug:container` listing runs no provider: it reports names, lifetimes, built state and the provider's declared return type out of the registration records. The resolve sweep that builds services sits behind a new `--build` flag; naming a single service still resolves that one. The bare `debug:middleware` listing describes the pipeline, with the inactive entries carrying their reasons, and `--build` runs the real factories under a recover. The `--build` sweep reports its failures on the envelope, with `error.code = "debug.buildFailed"`, the failure count and the failed names in the details, and the first failure as the cause.

**Symptom.** A script that ran `app debug:container` as a smoke test — relying on the listing to construct every service and exit non-zero when one did not — now sees it pass, because the listing no longer builds anything. The listing itself is faster and no longer opens connections.

**Remedy.** Add the flag where the building was the point: `app debug:container --build --format=json || exit 1`. Note that the `debug:*` family is registered on the development environment alone, `debug:router` excepted, so on a deployed application the invocation falls to the unknown-command path and exits `2` with `cli command not found` — a `|| exit 1` gate fires there for the wrong reason. A gate that must exercise the container has to run against a process booted in the development environment.

**Why the default could not stay.** `Get` was called on every name in the container, so listing a production wiring dialled every pool, opened every connection and built every singleton as the price of a table — the introspection door exists precisely so that listing a container does not mean building it.

### Debug: `debug:router` reports the two discriminators the dispatch breaks ties on

**What changed.** Every `debug:router` row carries `priority` and `order`, in the table and in the JSON document, and under `--verbose` also `requirements`, `defaults` and `attributes`. The listing's comparator is total: equal pattern and methods are broken by registration order.

**Symptom.** A machine consumer reading `data.items` finds four new fields per item, and two more under `--verbose`. A table consumer parsing by column position sees `priority` and `order` inserted after `name`. Rows that used to flip between runs now hold still.

**Remedy.** Read the fields by name. The additions are what makes the command answerable: priority and registration order are the two discriminators the dispatch itself uses, so two routes overlapping on pattern and methods rendered identically and the command that exists to say which one answers could not say it.

### Debug: `debug:version` reads the version rows off the envelope meta

**What changed.** The application row reads `envelope.Meta.Version.Application`, where `NewMeta` has already applied the fallback chain — the command's explicit `ApplicationVersion`, then the process-wide declaration made through `output.SetApplicationVersion`, then nothing.

**Symptom.** An application that declared its version through `output.SetApplicationVersion` — which is where a composition root's `main` declares it — now sees that version in the `application` row and in the JSON document, where it used to see an empty value.

**Remedy.** None; the row now reports what the process declared. An application that sets `ApplicationVersion` on the command itself is unaffected: the explicit value still wins.

### Container: a scoped registration under the protected `service.` prefix is refused at boot

**What changed.** Both scoped registration doors — `Container.RegisterScoped` and `Scope.RegisterScoped`, and the generic helpers over them — refuse a service name beginning with `service.`, with or without `Replacing()`.

**Symptom.** A boot that used to succeed now panics with `service is protected and cannot be registered as a scoped service`, naming the service. The wiring generator produces the same refusal for a constructor carrying `//melody:scoped` under such a name.

**Remedy.** Rename the scoped service out of the reserved namespace. The prefix is the framework's own, and the override path has always refused to substitute a `service.` name for a reason: a scoped registration of that name performs exactly that substitution, inside every scope the kernel resolves through, for the whole life of the process — the protected singleton is replaced once per request with nothing refused anywhere. A CONTAINER-lifetime registration of a `service.`-prefixed name is unaffected, so only the scoped ones have to move.

### Container: `Has` and `HasType` answer under the same suspension `Get` enforces

**What changed.** On the resolver a provider is handed, `Has` and `HasType` consult the request scope only when the resolution may read it. A provider the CONTAINER owns runs with the scope suspended, so it now hears `false` for a name only the scope carries — the same answer its `Get` gives.

**Symptom.** A container-lifetime provider that branches on `resolver.Has(name)` for a scope-only service takes the other branch. Where it previously went on to `MustGet` the name it had just been told existed, it no longer panics.

**Remedy.** Usually nothing: the previous answer was wrong in the dangerous direction. A container provider that genuinely needs a per-request value must not read it at construction — a process-lifetime singleton assembled out of one request's values holds that request for the life of the process. Take the value per call through the runtime or the request's own resolver instead, or make the service scoped.

### Container: `Scope.RegisterScoped` refuses a closed container, and a scope override must fit the types its name is registered under

**What changed.** Three refusals move earlier. `Scope.RegisterScoped` refuses once the container has begun closing, the answer `Container.Register` and `Container.RegisterScoped` already gave. A scope override propagates to every type its name is registered under — the container's registrations, the plan's and the scope's own — and is refused before anything is written when the value does not fit one of them, the rule the container-level door already applied.

**Symptom.** A registration made during shutdown fails where it used to report success. `Scope.OverrideInstance` / `OverrideProtectedInstance` returns `override value is not assignable to the registered service type` for a value that used to install; a test that substituted an unrelated implementation under a name registered under a concrete type is the usual case.

**Remedy.** For the override, register the name under the interface the substitute also satisfies — the guard admits raw assignability for an interface registration — or opt the registration out of the type with `WithoutTypeRegistration()`, which leaves the name with no registered type to fit. The refusal is what stops the name and the type maps from learning two different answers, which is what a type-keyed resolution then served.

### Container: a lazy handle over a request scope becomes terminal when that scope closes

**What changed.** `container.Lazy` and `container.LazyByType` ask the resolver they captured whether it has closed. The first closed answer makes the handle terminal: the scope-is-closed error on that call and on every later one, with the memoized value, the closure and the resolver dropped. The resolver's `Closed()` or `IsClosed()` is the door the question is asked through; a resolver that carries neither is read as open.

**Symptom.** A handle built over a request scope and used after the request stops answering the memoized value and returns `lazy service scope is closed`. `LazyService.Get` panics with that error rather than handing back a dead request's state.

**Remedy.** Build the handle over the container where it is meant to outlive the request — every container resolution mints a fresh resolver context, so that is also the form safe for concurrent first uses. Code shared across requests resolves per call through `FromResolver` with the current request's resolver; the value is then keyed to the right scope by the scope's own instance map. A handle built over the container, or over the resolver a container provider was handed, follows the container instead: it keeps serving through the teardown and turns terminal once the teardown finished, answering `ErrContainerClosed` rather than the scope's sentinel, so a caller classifying the refusal tells an application shutting down from a request that ended.

### Http: `RedirectResponse` is relative-only

**What changed.** [`RedirectResponse`](../http/response.go) — and `RedirectFound`/`RedirectMovedPermanently` through it — refuses by panic a location that leaves the application: one carrying a scheme (`https:`, `mailto:`, `javascript:`), a scheme-relative `//host`, or a backslash, which several browsers fold to a slash while `net/url` does not. [`RedirectExternalResponse`](../http/response.go) is the new unguarded form.

**Symptom.** A handler that redirected to an absolute url through `RedirectResponse` now panics — caught by the kernel's recovery into a 500 — naming the door to use. A handler passing relative locations sees no change.

**Remedy.** A redirect to a fixed or allowlisted external target moves to `RedirectExternalResponse`, whose name is the assertion that the target is the caller's own. A redirect whose target arrives from client input must not become external by remedy: validate it against an allowlist first, or keep it relative.

### Http: the kernel and router configuration doors are boot-only and refuse after serving starts

**What changed.** `Kernel.Use`, `SetNotFoundHandler`, `SetErrorHandler`, `SetForwardedHeadersPolicy`, `SetSessionCookiePolicy`, `SetMethodPolicy` and every route registration door refuse by name once `Kernel.ServeHttp` has built the handler. The contract sentence is written on `httpcontract.Kernel`, `httpcontract.Router` and `httpcontract.RouteHandler`.

**Symptom.** An application that registers a route or installs a middleware lazily — from inside a handler, from a goroutine started after boot, from a hot-reload path — panics with `may not register a route after the http kernel started serving` or `may not configure the http kernel after it started serving`, naming the door.

**Remedy.** Move the call into the composition root or a module's registration hook, which run before the handler is built. There is no opt-out, and that is deliberate: every one of those doors writes state each request goroutine reads without synchronization, so what used to happen instead was a data race — and for the route tree's maps a concurrent write is an unrecoverable fatal error the process cannot recover from. The READING doors are untouched: `RouteDefinitions`, `RouteDefinition`, `RouteRegistry` and the introspection surface stay open for the life of the process, because the openapi document and the route manifest are served from handlers.

### Http: the kernel's request attributes are published after the route's

**What changed.** The kernel publishes the request attributes it owns — the session object and the resolved scheme, `_scheme` — after the route attributes, so a route attribute of the same name no longer replaces them. `RequestAttributeSession` keeps its released value, `session`.

**Symptom.** A route declared with an attribute named `session` or `_scheme` no longer reaches the handler under that name: the handler reads the kernel's session and scheme there.

**Remedy.** Rename the route attribute. A handler that rotates the session publishes the rotated one through `http.RegenerateRequestSession`, and the scheme follows the request and the kernel's `SetForwardedHeadersPolicy`, not a route.

### Http: `SetCookie` refuses a cookie name that is not a token

**What changed.** `SetCookie` panics on a cookie name that is not a valid HTTP token, as it did on an empty one, where the standard library serialized it as the empty string and an empty `Set-Cookie` header went out.

**Symptom.** A call with a name carrying a space, a separator or a control character panics with `the cookie name is invalid and can not be set` where the response silently carried no cookie.

**Remedy.** Use a token name: letters, digits and ``!#$%&'*+-.^_`|~``. A name built from client input is validated before it reaches `SetCookie`.

### Http: the compression middleware reads level 0 as the default

**What changed.** `CompressionMiddleware` reads level 0, gzip's `NoCompression`, as `gzip.DefaultCompression`, as it reads a level out of range: level 0 labelled a stored body gzip and grew it by the framing. The caller's configuration object is copied, not rewritten.

**Symptom.** A deployment that configured level 0 to turn compression off now compresses at the default level.

**Remedy.** To serve uncompressed, do not install the middleware, or exclude the paths or content types through `CompressionConfig`. To choose a level, pass one from `gzip.HuffmanOnly` (-2) to `gzip.BestCompression` (9), other than 0.

### Http: routes match the path as the client spelled it, and hosts fold case

**What changed.** Matching reads the path as the client spelled it — `URL.RawPath` while it still unescapes to `URL.Path`, `URL.EscapedPath` when no `RawPath` was kept, and a `RawPath` that no longer unescapes to `URL.Path` refused with `400` before any match — and unescapes each segment after the split, so `%2F` stays inside a segment instead of separating two. `matchesHost` folds case and ignores the port unless the route declared one.

**Symptom.** A request to `/admin%2Fusers` no longer reaches the `/admin/users` handler; it reaches a single-segment route, binding `admin/users`. A route bound to `example.com` now also matches `Example.com` and `example.com:8443` — which is what makes it reachable in local development at all.

**Remedy.** Usually nothing. If an application relied on the decoded spelling reaching a deeper route, register the route the client actually addresses. A route that must discriminate on a port declares it: `example.com:8443` still matches only that port. Note that the url generator already refused a `/` inside a parameter value for exactly this reason, so no generated url changes.

### Http: a route declaration that contradicts itself is refused at registration

**What changed.** Four registration refusals join the ones already there: a pattern segment written as `{id}` rather than `:id`; a route declaring `Locales` whose pattern and defaults supply no `_locale`; a route whose pattern carries `:_locale` while declaring no `Locales` list; and route defaults now merge before the locale gate reads them.

**Symptom.** A boot that used to succeed panics by name. Each refused shape produced a route that was silently unreachable or silently unvalidated: the brace pattern matched only the literal url `/users/%7Bid%7D` and bound nothing; `Locales` without a locale parameter could never match anything; and `:_locale` without a list bound whatever the client sent and the kernel published it verbatim as the request locale.

**Remedy.** Write `:id` instead of `{id}`. Give a localized route either a `:_locale` segment or a `_locale` default, and declare the `Locales` list beside it — a route whose locale comes from a default is now reachable, which it was not before.

### Http: a `RouteOptions` value reused across two grouped routes is refused

**What changed.** A `RouteGroup` no longer writes its name prefix and its merged requirements and defaults back into the caller's `RouteOptions`, so one options value reused for two routes in the same group registers the second under the documented duplicate-name refusal instead of under a doubled prefix.

**Symptom.** A boot that reused one named options value across two grouped registrations is refused: the boot report `duplicate registrations detected at boot` lists the second route as `httpRouteName "<name>"` (a router driven outside the boot answers `route name already exists`), where it used to register the second route under a name nothing could generate. A reused value that carries no name registers both routes, as before.

**Remedy.** Give each grouped route its own `RouteOptions` value, or a distinct name.

### Http: the access log redacts query values

**What changed.** The access-log record and the kernel's 405 and no-route records keep the query parameter names and replace every value with `xxxxx`.

**Symptom.** Log lines that used to read `"query": "token=abc123"` now read `"query": "token=xxxxx"`. A query that does not parse is redacted whole.

**Remedy.** Nothing to change. Any log pipeline matching on a query VALUE has to stop; matching on parameter names still works. This is also a patch-level fix on v1 and v2, because a credential in a url was being copied into the journal on every request. The `Referer` field is redacted the same way — its parameter names kept, every value `xxxxx`, its fragment and user information dropped — so a pipeline matching on a Referer value has to stop too.

### Example: the event routes are behind the firewall

**What changed.** In the reference application, `/events/publish` is a POST behind `RoleEditor` and `/events/stream` is behind `RoleUser`, with the subscribed topic authorized against the caller.

**Symptom.** `GET /events/publish?topic=…&text=…` no longer works; it is a POST and it requires an editor. `GET /events/stream` requires an authenticated caller, and the catalog topic requires `RoleEditor`.

**Remedy.** This is a change to the reference application, not to the framework, and it is here because the shape it replaced is one an integrator may have copied: a public `^/events` rule let an unauthenticated GET inject a frame into every stream open across the cluster — reachable cross-site from an `<img>` tag — and let an anonymous reader watch the product and user writes made behind `RoleEditor` and `RoleAdmin` go by in real time.

### Example: the object storage reads `S3_INSECURE`

**What changed.** The reference application dials its object storage over https unless `S3_INSECURE` is exactly `true`, in place of `S3_SECURE`; the meaning of the boolean is inverted, so an omitted key never downgrades the transport.

**Symptom.** A `.env` that carried `S3_SECURE=false` for a plain-http endpoint is read as secure until the key is renamed, and the storage tries https.

**Remedy.** Replace `S3_SECURE=false` with `S3_INSECURE=true`; against an https endpoint drop the key.

### Example: the message bus and the outbox relay need `AMQP_DSN`

**What changed.** Without `AMQP_DSN`, `/messagebus/dispatch` and `/outbox/relay` answer 503 naming the key and `melody:outbox:relay` refuses naming it, where they published into a process-local queue nothing read.

**Symptom.** A deployment without a broker that called those doors gets the 503 or the refusal; the outbox keeps its rows until a broker is configured.

**Remedy.** Set `AMQP_DSN` before using them. `messagebus:dispatch` keeps its in-process round trip, which needs no broker.

### Example: the history door answers the current reading beside the archive

**What changed.** The history door answers, beside `readings` and `limit`, a `current` object — `taken_at`, `headline`, `payload`, `from_cache` — holding the reading the scheduled refresh cached, or one taken on a cold cache. A reading is cached for the refresh interval, at least the schedule's hour and five minutes, where it lapsed unread after five minutes.

**Symptom.** The payload carries one more key, and a request on a cold cache takes a reading.

**Remedy.** A client reads the archive under `readings` and the latest reading under `current`; `from_cache` says whether it was taken for this request.

### Example: the catalogue database is opened at its first use

**What changed.** The catalogue database is opened at its first use rather than at boot, as the archive is: a process that never reads it, one serving only `/health` included, opens no connection, and a declared catalogue that cannot be opened is refused, named with its location, by the first request or command reading it, where the boot refused it.

**Symptom.** A deployment whose catalogue cannot be reached boots and passes `/health`; the first catalogue request or command fails.

**Remedy.** A readiness check that must prove the catalogue reads through it — a catalogue request, or a command that reads it — rather than relying on the boot or `/health`.

### Example: the schema migration is amended, and an earlier volume is rebuilt

**What changed.** The example's one schema migration is amended: the currency code is unique, a product's currency and category are foreign keys `ON DELETE RESTRICT`, the username is folded in Go into a `username_normalized` column with its unique key (in place of `LOWER(username)`), and it adds an identifier sequence and a per-account session index.

**Symptom.** A database volume built by an earlier checkout is refused by the migration's fingerprint at the first use that goes through the example's migration funnel — the first resolution of a repository, or the two-factor store's first request — not at boot: a process serving only `/health` does not notice it, and a `db:migrate` with no pending migration answers success without reading the fingerprint.

**Remedy.** The example's data is demonstration data: rebuild it with `example:db:reset --force`, which drops it and recreates the schema. Data worth keeping is backed up first and carried over by a migration of your own.

### Example: the catalogue refuses a taken currency code and a dangling reference

**What changed.** A currency's code is its identity: a second currency under a taken code, a rename onto one and the delete of a currency a product is priced in are refused with 409, and a product write naming a missing category or currency is refused with 400, where they stored a wrong `?currency=` conversion or answered 500. `CategoryService.DeleteById` refuses a category a product sits in with `ErrCategoryInUse`.

**Symptom.** Those writes answer 409 or 400 instead of succeeding or failing with 500.

**Remedy.** A client treats the 409 as a conflict it resolves — another code, or the products moved off the currency or the category first — and the 400 as a request to correct, not to retry.

### Example: the sign-in door reads a JSON body alone

**What changed.** The sign-in door reads an `application/json` body and answers any other content type with 415, before the credentials are read and without a login failure: a urlencoded form, which a page on another site can post, needed an anti-forgery token the door never had.

**Symptom.** A client posting the form encoding gets 415.

**Remedy.** Send `Content-Type: application/json` with `{"username": …, "password": …}`.

### Example: outside development the boot refuses the committed credentials

**What changed.** The example's credentials are configuration — `APP_JWT_SECRET`, `APP_INTERNAL_AUTH_SECRET` beside `APP_INTERNAL_AUTH_KEY_ID` and `APP_INTERNAL_AUTH_APP`, and `APP_ENCRYPT_KEYS` — with the development values committed so a checkout boots. With `MELODY_ENV` other than `dev`, a blank or committed value refuses the boot by name. An `APP_ENCRYPT_KEYS` entry without its `id:` is named by its position.

**Symptom.** A deployment that kept the committed values, or left one blank, no longer boots outside development.

**Remedy.** Set each of them to a value of your own before deploying, `APP_ENCRYPT_KEYS` as `id:key` entries; the example's README, "Before production", lists them.

### Example: the development accounts are seeded in development only

**What changed.** The accounts `user`, `editor` and `admin`, whose passwords are their names, are seeded into an empty directory in development only.

**Symptom.** Outside development a fresh directory holds no account, and nobody can sign in.

**Remedy.** Configure the catalogue database (`MYSQL_*`), which holds the account directory, then create the first account with `example:user:create <username> --role ROLE_ADMIN`, the password on standard input; the command refuses a password given as an argument, and refuses to run without the catalogue database, since a directory held in memory belongs to one process.

### Example: enrolling a second factor again needs the current one

**What changed.** Enrolling a second factor again replaces it only for a request presenting a current factor of the enrollment it replaces — a TOTP code on `X-2FA-Code` or a recovery code on `X-2FA-Recovery-Code`, spent as the verification door spends them; on a session alone it answers 401 with the challenge, where a stolen session became a durable second factor of the thief's.

**Symptom.** A re-enrollment carrying only the session cookie is answered 401.

**Remedy.** Send the current TOTP code or a recovery code with the re-enrollment. An account that lost both is reset by an operator with `example:twofactor:reset`.

### Example: an account holds at most five live sessions

**What changed.** An account holds at most five live sessions: a sign-in past the cap ends the oldest, at the sign-in door and at the firewall's login handler, through the session index the schema migration holds. A sign-out frees its place, and a session that ended elsewhere stops counting at the next sign-in.

**Symptom.** A sixth sign-in signs out the account's oldest live session, on whatever client holds it.

**Remedy.** A client handles being signed out by signing in again; one that opens sessions it does not use signs out of them. Without a database the index restarts from zero with the process.

### Example: event streams are capped per account and per process

**What changed.** An account holds at most four event streams open at once and the process 256, counted together across `/events/stream/` and the `/ws` websocket route; a stream past either cap is refused with 429 before anything is committed, and a closed stream frees its place.

**Symptom.** A fifth stream of one account, or any stream past the process cap, is answered 429.

**Remedy.** Close abandoned streams, share one stream per client where you can, and reconnect after a 429 with a delay rather than at once.

### Http: `NewRequirements` refuses an incomplete or duplicated declaration

**What changed.** `http.NewRequirements` keeps its released `...Requirement` signature and refuses three declarations it used to drop in silence: an empty parameter name, an empty pattern, and one parameter named twice.

**Symptom.** A boot that used to succeed now panics by name if any declared requirement is incomplete or duplicated.

**Remedy.** If the boot refuses, the refusal names the parameter and the index — an empty pattern is almost always a constant that was never filled in or a configured pattern that resolved to `""`, and until now it left that route parameter with **no constraint at all**, so a segment declared numeric matched anything.

### Http: `JsonHandler` refuses through the door `BindJson` uses, and `JsonHandlerFailureResponder` receives the failure

**What changed.** `JsonHandler` binds through the same door `Request.BindJson` uses, so its refusals now carry the decoder's diagnosis as a cause, answer 413 for an oversized body instead of 400, and serve validation detail under the `validationErrors` key. `JsonHandlerErrorResponder` keeps its released four-parameter form; `WithJsonHandlerFailureResponder` sets a `JsonHandlerFailureResponder`, handed the failure itself beside the status and the message. A nil responder is refused at both doors.

**Symptom.** Clients of a `JsonHandler` route see a 413 where they saw a 400 for an oversized upload, and the error body for a validation failure changes: `error` becomes `"validation failed"` and the per-field detail arrives in the `validationErrors` array, exactly as it already did for `BindJsonAndValidate` routes. A responder returning `(nil, nil)` no longer suppresses the refusal: previously that answered the client an empty **204** for a rejected request.

**Remedy.** A client parsing the flattened message reads `validationErrors` instead; that array carries `field`, `message` and `code` per entry rather than a joined sentence. A responder that needs the decoder's diagnosis moves to `WithJsonHandlerFailureResponder`.

### Http: a route pattern, a route zone and a trusted-proxy entry are refused when they are wrong

**What changed.** Four boot-time refusals replace four silent drops. A pattern naming one parameter twice (`/orgs/:id/members/:id`) or carrying a nameless `:` is refused at registration. A zone that is not one of the `RouteZone*` values is refused, at `ExposedRouteAttributes` and at registration, as are an exposed route with no name, an expose attribute that is not a bool and a zone attribute that is not a string. A trusted-proxy entry that parses as neither a CIDR prefix nor an address is refused by `Kernel.SetForwardedHeadersPolicy` and by `NewForwardedClientIpResolver`.

**Symptom.** A boot that used to succeed now panics, naming the pattern, the zone or the offending entry.

**Remedy.** Each refusal names what to fix. The duplicate parameter was unreadable by the handler anyway — only one of the two values survived extraction, and which one was not the handler's to choose. The misspelled zone produced an artifact no filter could select: `melody:routes:manifest --zone <typo>` wrote an empty manifest over the good one and exited zero. The malformed proxy entry narrowed the trusted list, so `X-Forwarded-For` from that hop stopped being believed and every client behind it shared one rate-limit bucket. An unnamed catch-all (`*...`) is untouched, and an empty trusted-proxy entry is still skipped so a list split from an environment variable keeps working.

### Http: the route manifest carries the host, schemes, locales and priority

**What changed.** `RouteManifestEntry` gains `host`, `schemes`, `locales` and `priority`, all `omitempty`. Requirements are now published as the caller DECLARED them rather than as the anchored, non-capturing form the router compiles. Entries with equal names are ordered by pattern, so the document is stable. `FilterRouteManifestByZone` is exported so an in-process projection can apply the zone gate the cli command applies.

**Symptom.** A consumer that parsed the manifest sees new fields and a changed `requirements` spelling: `en|de` where it previously read `^(?:en|de)$`.

**Remedy.** A consumer applying the requirement as a regular expression should keep anchoring it itself; the published form is the developer's declaration, which is what a browser regular-expression engine can actually compile — the wrapped form leaked RE2-only syntax into ECMA-262 contexts. The three new fields are what a generated url needs to match on the way back in: a route bound to a host, restricted to a scheme, or restricted to a locale set was advertised with nothing saying so, and the url the consumer built was refused by the router that advertised it.

### Http: the server-sent-event writer refuses what it used to emit, and the hub closes what it owns

**What changed.** `NewServerSentEventWriter` refuses an already-committed response and a connection that cannot really flush (the probe now reads through the kernel's response-writer wrapper instead of at it). `Send` refuses an event carrying a name and no data, an id or name that would collapse to empty once its control bytes are removed, and a negative retry; a frame that failed partway poisons the writer, so every later frame is refused rather than appended onto torn bytes. The writer serializes its own frames, so a handler and a keepalive ticker may share it. `ServerSentEventHub` closes the backplane it owns on `Shutdown`, refuses to install a different one over a live one or any into a hub that has already shut down, reads a typed nil as nothing, gains `Close() error` so the container's teardown can see it, and takes a logger through `SetLogger`.

**Symptom.** A `Send` call that used to return nil may now return an error — most often `ServerSentEvent{Event: "x"}` with no `Data`, which the event-stream grammar discards without dispatching anything, so the listener that named `x` never fired. A composition root that installed a second backplane over a live hub now gets a refusal naming the situation, where the first one used to be orphaned in silence. An application that resolved the hub from the container will now have it closed by the ordered teardown.

**Remedy.** Clear the hub and close what you took out before installing a replacement. Give every named event a `Data` payload, or send a comment instead. Handle the error `Send` returns — a stream whose write failed is finished, and the writer says so. If a hub was being kept alive past the container teardown deliberately, do not register it as a service.

### Http: a request path that folds to a different spelling is refused with a 400 before the handler

**What changed.** The kernel refuses any request path that `path.Clean` would fold to another spelling — `//admin/panel`, `/open/../admin/panel`, `/a/./b` — before the security dispatch and before the handler, with a 400 and a warning naming the method and path. A trailing slash is not a fold and is served as before; a target that does not begin with `/` (the asterisk-form of OPTIONS, an authority-form CONNECT) is left to the router.

**Symptom.** A client that spelled a working url with a doubled slash or a dot segment — some crawlers, hand-built paths concatenated with a stray `/` — starts receiving 400 where the route used to answer. Every such request was previously routed under its sent spelling but authorized against the folded spelling's rule, which is the authorization bypass the refusal closes.

**Remedy.** Fix the client to emit the canonical spelling; the refusal is deliberately not a redirect, so nothing teaches the client the working spelling while sidestepping a firewall rule. There is no opt-out.

### Http: a request path padded with whitespace is refused with a 400 before the handler

**What changed.** The kernel refuses, with `400`, a request path that leading or trailing whitespace would be trimmed from — the decoded form of `/public%20`, `/public%09` or `/public%C2%A0` — after the route is matched and before it is authorized or handled, the way it refuses a path carrying `..`, `.` or `//`. The router keeps the whitespace, so `/public%20` reached a catch-all handler as its own spelling, while the access-control matcher trims it and authorized the request under the rule of `/public`: an exact `PUBLIC_ACCESS` rule beside a protected catch-all handler served the protected handler to an anonymous client. Whitespace inside the path (`/a%20b`) is read alike by every consumer and still routes.

**Symptom.** A client that sends a path ending, or beginning after a stripped prefix, in an encoded space, tab or no-break space is answered `400 bad request` where the request was previously routed to a handler, or answered `404`.

**Remedy.** Send the path without the padding; nothing legitimate names a resource by a trailing space. There is no opt-out: the previous behaviour let a request reach a handler under an authorization decision made for a different path, which is the defect the refusal closes.

### Http: a urlencoded body that failed to read or parse is refused, and a session save outage answers 500

**What changed.** A `application/x-www-form-urlencoded` body whose read failed answers 413 when the size limit stopped it and 400 when the client broke it, before the handler — it used to be a warning beside an empty form, with the handler running and often answering 200. A multipart upload past `MaxRequestBodyBytes` surfacing from `ParseMultipartForm` is answered 413 instead of a 500 at error level. Separately, a session-storage outage on the save path replaces the handler's response with an empty 500 and suppresses the session cookie; the handler's success used to be delivered with the session write silently lost.

**Symptom.** Endpoints that previously "accepted" oversized or truncated form submissions as empty forms now refuse them; a login or counter endpoint in front of a down session backend answers 500 instead of a success whose session never landed.

**Remedy.** None for the refusals — they surface failures that were being mis-answered. A handler that must serve degraded responses during a session-backend outage stops writing to the session on that path.

### Http: repeated request parameters are typed, and reading one as a single string answers its first value

**What changed.** A request parameter that appeared once is stored in the bags as a string; a genuinely repeated key (`?tag=a&tag=b`) stays a `[]string`, and `bag.String`/`bag.StringOrDefault`/`bag.HasNonEmptyString` on it answer its first value, as `Request.Input` and `url.Values.Get` do; the whole list is read with `StringSlice`/`StringAt`.

**Symptom.** Handlers that read single-occurrence query or post parameters through `Input`, `bag.String` or `StringOrDefault` start seeing the real values — they used to receive the empty string for every present parameter. Code that read a repeated key through `bag.String` receives its first value, where it used to receive `("", true)`.

**Remedy.** Read repeated keys whole with `bag.StringSlice` or `bag.StringAt`; nothing else changes for well-typed readers.

### Http: the method policy is set through `MethodPolicySetter`, and duplicate routes are refused at registration

**What changed.** `http/contract.MethodPolicy` decides whether HEAD falls back to the GET route and whether an unrouted OPTIONS is answered; the framework kernel takes it through `SetMethodPolicy`, declared on the optional `http/contract.MethodPolicySetter`, so `http/contract.Kernel` is the interface v3.13.0 released. The route registry refuses a second route identical on everything the matcher discriminates (pattern, methods, host, schemes, locales, requirements, priority), because the later one could never be dispatched and was silently shadowed.

**Symptom.** A boot that registered the same route twice — usually a module wired twice, or a copy-pasted registration — now panics naming the pattern, the methods and the route name.

**Remedy.** Remove the duplicate registration; a route that must coexist differs in at least one discriminator. An application aggregating boot collisions arms `RouteRegistry.SetBootCollisionRecorder` for the boot window. To change the method policy on a kernel held as `http/contract.Kernel`, assert `http/contract.MethodPolicySetter`.

### Http: every framework error the kernel renders goes through one renderer, and the validation detail is under `validationErrors`

**What changed.** Every error the framework renders for a request — the exception listener and the kernel's own fallback paths, the `404` and `405` among them — goes through one renderer. `JsonErrorResponse`, which the security entry points and the examples answer through, takes no request: it keeps the released `{"error": …, "time": …}` body unnegotiated, the request id travelling on the `X-Request-Id` header. The JSON body keeps the released `{"error": "<message>", "time": ...}` shape, with `requestId` beside them where the request is known and the debug-only `context` and `cause` at the top level, as they were. The body is also negotiated: a client that prefers html gets the html error page with the status and the request id, a `text/plain` client gets the body as lines, anything else goes through the serializer manager against the joined Accept lines, and an Accept header that refuses every available type keeps the error's own status with the JSON body — an error status is the
signal itself, and masking a refusal behind 406 would hide it. The per-field validation detail reaches the body under the `validationErrors` key, projected so an entry blaming the rule DECLARATION keeps its field, message and code but loses the context naming the developer's own typo. v1/v2 spell that key `errors`; v3 diverges deliberately, because the key names what the detail is.

**Symptom.** A reader of the debug-only exception context keyed on `errors` finds `validationErrors`; a client of a failed validation starts receiving the per-field detail it never received; a client that negotiated html, `text/plain` or another serializer's type for an error starts receiving that type instead of JSON.

**Remedy.** Read the validation detail at `validationErrors`. The structured body — the status inside it beside an error object carrying the message — is the fourth major's, so nothing about the shape of `error` changes here.

### Http static: the folded root spellings are refused, the excluded index stays excluded, and embedded assets get real validators

**What changed.** The file server refuses the spellings `path.Clean` folds into the mount root — `/..`, `/.`, `//`, `/open/..` — the same refusal every other path already earned, because the matchers in front of the application compare the raw path and those spellings reach the index page from behind whatever rule the other prefix carries. The exclusion list is also consulted against the index file the root resolves to, so excluding `/index.html` excludes it for `/` too. On an embedded filesystem — where files carry no modification time — `Last-Modified` is no longer emitted as the year-one instant and `If-Modified-Since` is not consulted, the entity tag carries the build version instead of the zero timestamp, and the tag reads the modification time at nanosecond resolution. `NewFileServer` copies its configuration, refuses nil options by name, proves an embedded public directory at construction, and honours an explicit `cacheMaxAge` of zero as always-revalidate instead of coercing it
to an hour.

**Symptom.** Requests for the folded spellings fall through to the application (usually a 404) instead of answering the index page; clients that conditionally revalidated embedded assets stop being answered 304 forever; a deployment that set `MELODY_STATIC_CACHE_MAX_AGE=0` with cache enabled starts serving `max-age=0`; a boot with `MELODY_PUBLIC_DIR` naming a directory the build did not embed panics instead of serving 404s.

**Remedy.** None for the refusals. A deployment that relied on the hour of freshness sets `MELODY_STATIC_CACHE_MAX_AGE=3600` explicitly; a setter called after `NewFileServer` now configures the next server, so configuration lands before construction.

### Http cors: an empty origin list denies, entries are port-significant, and the preflight can be answered ahead of security

**What changed.** An explicitly empty (non-nil) `AllowOrigins` list denies every origin instead of silently becoming the wildcard, and credentials beside it are refused at boot under their own name. A schemeless allow entry is port-significant: `app.example.com` no longer matches every port of that host. `NewService` reads a nil method or header list as the default `DefaultService` grants — Authorization included — and an explicitly empty method or header list, which v3.13 replaced with its default, denies as the empty origin list does. `cors.RegisterRequestListener` and the `RegisterListeners` façade arrive, answering a preflight at priority 100, ahead of token resolution — a preflight carries neither cookie nor Authorization by spec, so aimed at an access-controlled path through the middleware form it was refused opaquely. `CorsMiddleware(nil)` reads as the default service instead of panicking.

**Symptom.** A configuration whose origins variable arrives empty stops allowing everybody, and one whose methods or headers variable arrives empty stops granting any; an entry that relied on matching any port of its host stops matching the other ports; a SPA calling an access-controlled endpoint cross-origin starts working once the listeners are registered.

**Remedy.** Leave a list nil, not empty, where the default is meant; name the ports (or the scheme) in the allow entries; register `cors.RegisterListeners(eventDispatcher, service)` for applications with access-controlled cross-origin endpoints; keep the middleware form for applications without them.

### Http: the negotiation readers share one strict grammar

**What changed.** `PrefersHtml`, the compression middleware's `acceptsGzip` and the error-body negotiation read their headers under the serializer's rules: every line of a repeated field joined, members and parameters split outside quoted sections, the `q` parameter compared case-insensitively, and a member whose q falls outside the RFC 7231 qvalue grammar, zeros past the third decimal aside, dropped whole. A repeated Accept-Encoding coding resolves to its higher quality.

**Symptom.** `gzip;Q=0` stops being compressed; `q=Inf`, `q=NaN`, `q=5` and `q=-1` stop being honoured as weights and drop their member; a refusal carried in a quoted parameter (`text/html;p="a,b";q=0`) or on a second header line starts being honoured.

**Remedy.** None; clients emitting grammar-conforming headers see no change.

### Exception: an out-of-range status is refused at construction

**What changed.** `NewHttpException` and `NewHttpExceptionWithCause` panic on a status outside `[200, 599]`. A 1xx is no final answer, so an exception raised with 103 was served as a 200 carrying the error body; net/http's `WriteHeader` panics on a status above 999 deep in the response path, and a status the writer clamps serves an exception as success.

**Symptom.** A constructor call with a mistyped status (a `4004`, a `0`) or an informational one (a `103`) panics where it is made instead of one response write away from it.

**Remedy.** Fix the status at the call site.

### Security: a global access control without a firewall now enforces, and a zero-value override inherits it

**What changed.** A `SetGlobal` access control declared without any firewall was silently dropped — `BuildAndCompile` returned nil the moment no firewall was registered — so the global rules enforced nothing. They now enforce: the compiled configuration carries the global control and the listeners fall back to it. Separately, a zero-value `FirewallOverrideConfiguration{}` now inherits the global access control the way `NewFirewallOverrideConfiguration()` does; it previously carried `inheritGlobalAccessControl=false` and compiled an empty control that opened every route behind the firewall.

**Symptom.** A deployment that declared global rules while every firewall sat behind a turned-off feature flag now has those rules apply — requests that used to reach handlers unauthenticated are refused. A firewall built with a bare `FirewallOverrideConfiguration{}` (rather than the constructor) now inherits and applies the global policy instead of leaving its routes open. `WithMergeStrategy` refuses an unrecognised strategy by name where it used to fall back to `localFirst` silently.

**Remedy.** None if the enforcement is what you meant; this closes a fail-open. A firewall that genuinely wants no global inheritance calls `WithInheritGlobalAccessControl(false)` paired with `WithAccessControl`. Correct any merge strategy string the boot now rejects.

### Security: the role voters and `DecideAll` refuse where they used to grant

**What changed.** `RoleVoter` and `RoleHierarchyVoter` granted a token that carried the role even when it answered `IsAuthenticated()` false; they now deny it, matching the access control listener, which had always checked authentication first. `AccessDecisionManager.DecideAll` over an empty attribute list now refuses instead of granting vacuously, matching `DecideAny`. `SecurityContext.IsGranted` asks the same question before it reads roles, which is what makes the sentence below true: until it did, the voters denied while `IsGranted` still granted, so the firewall refused the route and a handler branching on `IsGranted` rendered the privileged content behind it.

**Symptom.** A handler-level `IsGranted` check on an unauthenticated token that carries roles — a "remembered" or half-logged-in token — now returns false where it used to return true. A direct `DecideAll(token, nil, subject)` caller now receives a refusal.

**Remedy.** None if you relied on authentication being required, which is the safe reading. A caller that intentionally passed an empty attribute list to `DecideAll` expecting a grant must pass the attributes it means to check.

### Security: the internal-auth envelope carries its own `typ`, and the JWT validator refuses it

**What changed.** The internal-auth envelope and the JSON web token were both HS256 over the same signing primitive in a byte-identical three-part shape, with nothing but secret disjointness — which nothing enforces — telling them apart. The envelope now signs under `typ: "melody-internal"`, the decoder REQUIRES that type, and the JWT validator refuses any `typ` that is not absent or `JWT` (case-insensitive). `HmacTokenSourceConfig.AcceptUntypedEnvelopes` opens a migration window in which an envelope carrying NO `typ` is accepted; it defaults to false, and a `typ` that is present and wrong is refused whether or not it is set.

**Symptom.** An envelope minted by an earlier build of the signer is rejected by an upgraded verifier ("internal-auth type is not accepted" in the journal at Info). With the default thirty-second envelope ttl, the exposure is one rolling-deploy window in a fleet where signers and verifiers upgrade at different moments. A JWT minted with an exotic `typ` (anything other than absent or `JWT`) is now refused.

**Remedy.** For a fleet that cannot upgrade verifiers and signers within the envelope ttl of one another, set `AcceptUntypedEnvelopes: true` on the verifiers FIRST, roll the signers, then clear it — that ordering is what makes the upgrade continuous, and it is the only shape that avoids the rejections entirely. Without it, upgrade both sides within the ttl or tolerate the one-window rejections; they fail closed to anonymous, exactly as an expired envelope does. What the window costs while it is open is the structural half of the domain separation — a JSON web token carries no `typ`, so one presented on this header is no longer refused on its type alone; it is still refused on its signature, which must verify under the internal-auth secret for the key id it names, so the exposure is a deployment that signs JSON web tokens with the very secret it uses for internal auth. The window is removed in v4. A JWT issuer that stamps a non-standard `typ` must mint with `JWT` or drop the field.

### Security: both token stores refuse a non-positive ttl on `PutWithTtl`

**What changed.** `InMemoryTokenStore.PutWithTtl` and `RedisTokenStore.PutWithTtl` stored the token with NO expiry when the ttl was zero or negative. Both now panic on `ttl <= 0`, naming the value; the contract sentence on `RevocableTokenStore` says so.

**Symptom.** A caller computing a token's remaining lifetime that has already elapsed — the likeliest source of a non-positive ttl — used to leave a permanent entry; it now fails loudly at the call site.

**Remedy.** A caller that genuinely means "no expiry" calls `Put`, which is that contract's name. A caller passing a computed remainder guards the sign and treats an elapsed lifetime as the expired token it is.

### Security: the in-memory store keeps revocation boundaries until their retention passes

**What changed.** `InMemoryTokenStore.PurgeExpired` dropped every revocation boundary of a user who held no stored tokens; stateless JWTs are never stored, so a JWT-only deployment lost its boundaries on the first purge. Boundaries are now kept forever by default, and the new `WithRevocationEpochRetention` bounds their life the way the rueidis store's option of the same name does. Separately, a negative `JwtConfig.RevocationEpochSkew` and negative values passed to the rueidis `WithTokenStoreMaximumClockSkew`/`WithRevocationEpochRetention` options are refused at construction instead of narrowing a revocation or being silently ignored.

**Symptom.** A long-lived process using the in-memory store as its epoch store retains one entry per revoked user indefinitely unless a retention is configured. A boot passing a negative skew or retention now fails at construction where it used to run a different policy in silence.

**Remedy.** Configure `WithRevocationEpochRetention` to at least the longest token lifetime you mint — a boundary outliving every token it can refuse changes nothing thereafter. Fix any negative duration the boot now rejects; the sign was never doing what its author meant.

### Bunorm audit: a field whose tag names no column is ignored by its Go name and its derived column

**What changed.** An `IgnoredFields` entry, on the registry or on an entity, also matches the Go name of a field whose bun tag names no column (untagged, `bun:",nullzero"`, or starting with an option such as `bun:"type:jsonb"`), and the column bun derives from that Go name (`LastLogin` → `last_login`); such a field is still recorded under its Go name or that leading token, and a tagged column is still ignored only by its column name. Shipped in `integrations/bunorm/v3` `v3.6.9`.

**Symptom.** A field ignored by its Go name or its column was written to the trail in clear, because the trail recorded it under another name and the entry matched nothing; the readme's own `last_login` and `updated_at` example was one such case.

**Remedy.** None needed; an entry naming the recorded name keeps working. A trail written before the upgrade may hold the values of such fields and is cleaned by the application.

### Bunorm: the registry refuses new callers while a pool is still closing

**What changed.** `ManagerRegistry.Close` marked the registry closed and then held the registry lock for the whole teardown, closing every manager and every migration database inside the critical section. It now publishes the flag under the lock, takes a snapshot of the two maps, releases the lock, and closes the pools outside it.

**Symptom.** A call to `Manager`, `Database` or `MigrationDatabase` arriving while `Close` is running no longer waits for the teardown to finish; it is refused at once with `ErrManagerRegistryClosed`. Previously such a call parked on the registry lock, and against a peer that had stopped answering — a network partition at shutdown, where the migration connection's write deadlines are deliberately lifted — it could park for as long as the driver waited, so a graceful-shutdown drain expired with goroutines wedged in the registry. Code that relied on that blocking to serialise its last queries behind the teardown now sees the refusal instead.

**Remedy.** None for the ordinary case: the refusal is what the flag has always meant, and every caller already had to handle `ErrManagerRegistryClosed`, which is what the same call answered a moment later anyway. A caller that genuinely needs its work to finish before the pools close must order that itself — run it before `Close`, or gate `Close` behind it — rather than relying on the lock to do the ordering.

### Bunorm mysql and pgsql: a transient marker inside a word is no longer transient

**What changed.** The providers decide whether to retry a failed open by scanning the lowercased error message for a list of markers. The scan matched them as bare substrings, so the short spellings fired inside ordinary identifiers. The markers are now matched as words: a match counts only where the characters on either side are not letters, digits or underscores.

**Symptom.** A permanent failure whose message happens to contain a marker inside a word now fails on the first attempt instead of being retried for the whole budget. The two measured cases are a missing table whose name contains `eof` — `Table 'app.geofences' doesn't exist` — and an unknown column named `session_timeout`; both were retried to exhaustion and then reported as "database connection failed after max retry attempts" rather than as a non-transient failure. Such a boot now fails faster and under the correct classification.

**Remedy.** None is required, and the change is in the safe direction: the failure was permanent in both cases and the retries only delayed the report. The `io.EOF` and `net.Error` checks that run ahead of the message scan are untouched, so a genuine end-of-file or timeout is classified by type as before, and every marker that appears as its own word — `i/o timeout`, `connection refused`, `bad connection`, a bare `EOF` — matches exactly as it did. An operator who wants a permanent failure retried anyway raises the retry budget rather than relying on a substring collision.

### Bunorm: `ReadWriteSplitter.Reader` falls back to the primary on an unreachable replica only

**What changed.** [`ReadWriteSplitter.Reader`](../../integrations/bunorm/v3/split.go) serves the primary in place of a replica only when the replica's provider filed its open failure under [`ErrDatabaseUnreachable`](../../integrations/bunorm/v3/errors.go) — an outage the transient classifier admitted and the retry budget could not get past. Every other failure of the replica is handed back. It used to refuse a denylist of four registry sentinels and absorb everything else.

**Symptom.** A replica whose user was left unset, whose password the server refused or which points at a database that does not exist used to be served from the primary on every read, silently and for the life of the process; the read now fails with the replica's own refusal. An unreachable replica — a host that is down, a closed port, the retry budget spent — still falls back to the primary as before.

**Remedy.** Repair the replica's configuration; the refusal names what the server refused. A provider of your own takes part in the fallback by filing an outage through [`DatabaseUnreachable`](../../integrations/bunorm/v3/errors.go) under its exception's cause — a provider that files nothing has every failure read as a refusal, the direction that surfaces a misconfiguration.

### Bunorm mysql and pgsql: a refusal the server gave by name is never an outage

**What changed.** The transient classifier of the [`mysql`](../../integrations/bunorm/mysql/v3/provider.go) and [`pgsql`](../../integrations/bunorm/pgsql/v3/provider.go) providers reads the identity a server refusal carries — the SQLSTATE on PostgreSQL, the error number on MySQL — before it scans the message for markers, and the caller's own context before it classifies at all. A refusal with an identity is transient only for the classes that mean the server cannot take the connection now (PostgreSQL `08`, `53`, `57`; MySQL 1040, 1053, 1159, 1203, 1226, and ProxySQL's 9001 and 9002 for the backend it fronts) and terminal for every other; a context the caller had already cancelled or let expire is the caller's stop, whichever class its refusal wears.

**Symptom.** A database named `timeout` or a user named `eof` — any operand the server quotes into its message that happens to carry a transient marker — used to be retried for the whole budget, reported as "failed after max retry attempts", and, behind a read/write splitter, served from the primary in silence; such a refusal now fails on the first attempt under its own name. An outage whose message carried no marker — a `57P03` "cannot connect now", MySQL's 1203 — used to be terminal and is now retried. A caller's expired deadline used to be filed as an unreachable database on the retry-less door and, on the retrying one, cost one retry and two warnings; it is now one warning and no attempt.

**Remedy.** None is required. An operator who wants a permanent refusal retried anyway cannot get that by naming the database after a marker; the retry budget applies to outages only.

### Bunorm mysql and pgsql: an empty host is refused

**What changed.** The six providers of the [`mysql`](../../integrations/bunorm/mysql/v3/provider.go) and [`pgsql`](../../integrations/bunorm/pgsql/v3/provider.go) families refuse an empty host by name before the driver configuration is built, beside the empty database and user the pgsql provider already refused.

**Symptom.** A configuration whose host was left unset used to connect: the dial address the drivers made from an empty host, `:port`, is the local system, so the application connected to whatever listened on that port on its own machine — with the configured credentials, the dialect handshake included — instead of failing. The open now fails, naming the empty host.

**Remedy.** Set the host — `MYSQL_HOST`, `PGSQL_HOST` in the example's spelling — on every environment that boots the application. A deployment that relied on the local dial by accident names `127.0.0.1` explicitly.

### Bunorm mysql and pgsql: a zero pool or timeout field takes the default, and `Unlimited` lifts a bound

**What changed.** Every zero field of `PoolConfig` and `TimeoutConfig` in the [`mysql`](../../integrations/bunorm/mysql/v3/provider.go) and [`pgsql`](../../integrations/bunorm/pgsql/v3/provider.go) providers falls back to the constructor default, and every negative one lifts the bound, which the new [`Unlimited`](../../integrations/bunorm/mysql/v3/unlimited.go) names: no deadline for a timeout, no cap on the open or idle connections, no recycling for a lifetime or an idle time. A zero used to reach `database/sql` and the driver as it was, where it means an unlimited pool, connections never recycled and, on the mysql driver, no read or write deadline; and a negative connect timeout failed every mysql dial at once.

**Symptom.** A configuration that set a field to zero to mean "no limit", as the released changelogs of mysql v3.1.0 and pgsql v3.1.1 described for `ConnectTimeout`, now runs under the default: a connect timeout of 10 seconds on mysql and 5 on pgsql, a pool of the default size, connections recycled on the default lifetime. The same happens to a zero that came from an environment key nobody set, which is the case the change is for.

**Remedy.** Set the field to `Unlimited` (or any negative value, such as `-1s` read from configuration) where no bound is wanted, and leave the rest at zero for the defaults. The migration connection keeps its lifted read and write deadlines and its disabled recycling whatever the configuration says.

### Bunorm mysql: the provider negotiates verified TLS by default

**What changed.** The mysql provider set no TLS on its connector, so it connected in plaintext and offered no option to enable TLS. It now builds a verifying `tls.Config` by default — the system roots, the configured host as the name to verify against, `MinVersion` TLS 1.2 — the same posture its pgsql sibling already carried, and refuses the driver spellings that would downgrade silently.

**Symptom.** A mysql server that speaks no TLS fails the dial where it previously connected in plaintext. The example's development mysql is such a server.

**Remedy.** A database reached over a trusted network, or one that speaks no TLS, arms `mysql.WithInsecure(true)` on the provider — the deliberate opt-out spelled the same way as pgsql's. A database with a certificate needs no change; one needing a pinned or client certificate passes `mysql.WithTlsConfig`. The example arms the opt-out through a new `MYSQL_INSECURE` switch in its `.env`.

### Bunorm: bun's own diagnostics go to the journal

**What changed.** Opening a connection through the mysql or pgsql provider routes bun's package-level logger into the application's journal, once per process, through the new `bunorm.RouteDiagnostics`. Bun's reports of a declaration mistake — an unknown struct tag option, an unknown `on_update` or `on_delete` rule, a query carrying arguments and no placeholders — arrive as warning records under the message `bun diagnostic` with the line in the context.

**Symptom.** Those lines stop appearing on standard error and start appearing in the journal. An operator or a test grepping standard error for `WARN: bun:` finds nothing.

**Remedy.** Read them from the journal, filtering on the `bun diagnostic` message. One line is deliberately unaffected and stays on standard error: the mysql dialect writes `can't discover MySQL version` through the **standard library's** default logger rather than bun's, so routing it would mean taking `log.SetOutput` for the whole process — every dependency and your own `log` calls with it. That is the application's decision; take it in your composition root if you want it, as the mysql readme shows.

### Bunorm pgsql: every driver deadline is named, configured and lifted for migrations

**What changed.** `pgsql.TimeoutConfig` carries `ReadTimeout` and `WriteTimeout` beside `ConnectTimeout`, the connector receives all three (the dial included), and the provider implements `bunorm.MigrationProvider`. Until now the dial ran under pgdriver's internal 5s default whatever `ConnectTimeout` said, every query ran under invisible 10s read / 5s write deadlines, and `db:migrate` ran on the request pool — an 11-second DDL statement died at 10.004s, measured.

**Symptom.** The effective read/write deadlines move from 10s/5s to the documented 30s/30s.

**Remedy.** `NewTimeoutConfig(connect)` keeps the connect timeout and takes the 30s/30s defaults; name tighter deadlines through `NewTimeoutConfigWithDeadlines(connect, read, write)` where request traffic needs them. Migrations need nothing: `db:migrate` now prefers the dedicated lifted connection automatically.

### Bunorm: the `bun` requirement moves to v1.2.17, dialects and drivers in lockstep

**What changed.** Every module of the `bunorm` family — the manager, `mysql`, `pgsql` and the three `migrate` modules — requires `github.com/uptrace/bun v1.2.17` and, where they carry one, `dialect/mysqldialect`, `dialect/pgdialect` or `driver/pgdriver` at the same version. v1.2.16 swallowed the failure of a migration read from a `.sql` file: the deferred `conn.Close()` / `tx.Rollback()` overwrote the exec error with its own nil return, so `db:migrate` printed `[success]`, exited 0 and marked a migration applied that never ran.

**Symptom.** If your application pins a bun dialect or driver of its own, the build now selects `bun v1.2.17` through this dependency while your dialect stays where it was, and the process **panics at init**: `mysqldialect and Bun must have the same version: v1.2.16 != v1.2.17`. The dialect packages check this themselves; it is not a melody rule.

**Remedy.** Move your own `github.com/uptrace/bun/...` requirements to `v1.2.17` in the same change — `go get github.com/uptrace/bun@v1.2.17 github.com/uptrace/bun/dialect/mysqldialect@v1.2.17` and the equivalent for `pgdialect` / `pgdriver`. Applications that declare no bun dependency of their own need no action.

### Bunorm encrypt: a stored value under an unknown seal format is refused

**What changed.** A stored value that begins with the encryption marker and its glue, `<ENC>\0`, under a format this build does not read is an error on the package's [`Cipher.Decrypt`](../../integrations/bunorm/v3/encrypt/cipher.go), on the `Scan` of the four column types over it and in every mode of the [`Migrator`](../../integrations/bunorm/v3/encrypt/migrate.go) whatever its cipher, the width check before the rows leaving such a value out; the format is named only when it is a lower-case token of at most 16 characters, never the key id or the body. Such a value was read as plaintext and passed through, and the next write or `encrypt` run sealed it again as data, so a seal of a newer build, the fourth major's column-bound `gcm2` seal included, or a damaged marker lost its content without an error. Through the package cipher the write side is unchanged: a value an application writes in that shape is sealed as data and reads back byte for byte. Through a cipher implemented outside the
package, a column's `Value` and the `Migrator`'s re-seal refuse a value of the family, as they refused a `gcm1` one. Shipped in `integrations/bunorm/v3` `v3.6.6`.

**Symptom.** `encrypted value is sealed under a format this build does not read` on a read of a column or a bulk run, the run stopping at the row it names and leaving it as it is, while the rows before it in key order are already converted (`processedRows` in the failure counts them): a value written by a newer build, typically a binary of this major rolled back over a column the fourth major re-sealed, or damage behind the marker. Through a wrapped or foreign cipher, a column's `Value` of such a value is refused as carrying the encryption marker, and a `reencrypt` run or a deterministic `encrypt` re-run stops on a seal whose plaintext is one, as `cannot re-seal as data`. An equality lookup through `CiphertextCandidates` finds no row of another format, with no error.

**Remedy.** Read and migrate such a column with the build that wrote it, or restore the damaged rows; the rows are those whose bytes begin with `<ENC>\0` and not with `<ENC>\0gcm1\0`. A value that begins with `<ENC>` without the NUL glue, as bun's formatter leaves one inlined as a `string`, is still plaintext.

### Container: a closer reaches an instance a second name also holds

**What changed.** An instance a name registered `WithCloser` built, which a second name registered without a closer also holds, is closed once through that closer whichever name sorts first, and so is one an override evicted from that name: at the second name's place in the dependency order, before what the instance depends on, and after the graph only when no live name holds it any more. It was closed through its own `Close`, or not at all when it carried none, when the second name sorted after the first or the instance was evicted. Shipped in `v3.14.6`.

**Symptom.** None for an application without such a second name. With one, the instance's own `Close` is no longer called at the teardown, and the closer is; an evicted instance held under the second name closes before the override that replaced it.

**Remedy.** Nothing to do.

### Bunorm encrypt: a bulk run judges its spec against the schema

**What changed.** [`MigrateEncrypt`, `MigrateReencrypt` and `MigrateDecrypt`](../../integrations/bunorm/v3/encrypt/migrate.go) read the table's columns and indexes before the capacity check and the first row. A column and the key are matched letter case aside, as MySQL matches them, and the run uses the spelling the table stores; a table the database lacks, a column the table lacks and two names for one column are refused. Over a base table the key must be the only column of the primary key or of a unique index: the run pages by `key > ?`, which skips one of two rows sharing a key. A nullable key under a unique index is admitted, as before, and a row whose key is NULL still stops the run where the rows are read, with `migrate read a NULL primary key value`. A view lists no index, so the key of a run through a view is not judged, as before; its spelling and its columns are. `EnsureColumnCapacity` and `EnsureColumnCapacityForReencrypt` read the columns in the table's spelling too. A
write the server refuses is reported with its number and SQLSTATE, the server's message withheld, since it quotes the written or the guarded plaintext; the cause in the chain is still a `*mysql.MySQLError` of that number. The message is withheld for every number, the ones whose text names only a column or a constraint included: one rule, with no list of safe numbers that could be wrong. Shipped in `integrations/bunorm/v3` `v3.6.8`.

**Symptom.** `migrate names a table the database does not have: <table>`, `migrate names a column the table <table> does not have: <column>`, `migrate names the column <column> twice` or `the paging key is not unique: <key> of <table>, <found>`, `<found>` being `no unique index` or `part of the composite unique index <name>`, before any row is read. A log reader that matched the server's text of a refused write now reads `the server's message is withheld: it may quote the value` beside the number.

**Remedy.** Name a key that is the only column of the primary key or of a unique index; a base table without one gets such a column before the run. A run through a view names the view's own unique key. Name each column once and only columns the table has. Match a refused write on its number, which `errors.As` still finds as a `*mysql.MySQLError`.

### Bunorm encrypt: a decrypt into a narrower character set needs a strict session

**What changed.** [`MigrateDecrypt`](../../integrations/bunorm/v3/encrypt/migrate.go) reads the session's `sql_mode` and `character_set_client` before the first row, and under a mode that holds neither `STRICT_TRANS_TABLES` nor `STRICT_ALL_TABLES` refuses the run when the connection's character set is not `utf8mb4` or a column's character set cannot hold every rune (`utf8mb4`, `utf16`, `utf16le`, `utf32`, `gb18030` and binary columns can): a relaxed session stores `?` for every rune it cannot carry, over the only copy of the plaintext. Every bulk run holds one connection of the pool from the judge to its last row, so the session read is the one the writes run under. Shipped in `integrations/bunorm/v3` `v3.6.8`.

**Symptom.** `migrate decrypt would write into the column <column> of character set <charset>, which is not utf8mb4, under a non-strict sql_mode (<mode>)` or `migrate decrypt would write through a connection of character set <charset>, which is not utf8mb4, under a non-strict sql_mode (<mode>)` before any row is read. A run that took a connection only per query now holds one for its whole length: a pool capped at one connection, with a `KeyProvider` or a `Cipher` that queries the same database, waits for ever on the first row.

**Remedy.** Set a strict mode for the session, in the DSN (`sql_mode='STRICT_TRANS_TABLES,…'`) or on the server, whose default is strict; or connect with `charset=utf8mb4` and convert the column to `utf8mb4` before the decrypt. Give the pool at least two connections when the key provider or the cipher reads the same database.

### Bunorm audit: a change set leaves out scan-only fields, relations and the embedded fields bun drops

**What changed.** [`ChangeSet`](../../integrations/bunorm/v3/audit/change.go) leaves out a field whose `bun` tag carries the `scanonly` option, a relation whose `rel` or `m2m` option follows the column name, and a field of an embedded struct bun leaves out of the row it writes: one whose column a field nearer the root holds, or one whose column another embedded field of the same level holds, unless it is the only tagged field of that column. The [`Tracker`](../../integrations/bunorm/v3/audit/track.go) reads the before image of an update, and of a delete under `CaptureDeleteBeforeImage`, into a model holding the primary key alone, where it read it into a copy of the passed model; a `BeforeSelect`, `BeforeScanRow` or `AfterScanRow` hook of the model that reads a field other than the key sees its zero value during that read. Shipped in `integrations/bunorm/v3` `v3.6.7`.

**Symptom.** A direct `ChangeSet(before, after)` caller comparing two loaded models gets no entry for such a field where it got one when the field differed. On the `Tracker` path, an update that only added a key to a JSON map column is recorded with that key, where it was recorded with an empty change set.

**Remedy.** None needed for the change set: none of these fields is a column of the row. Read a scan-only value from the query that selects it, not from the audit trail. A model hook that scopes or checks the select by a field other than the primary key takes that value from the context instead.

### Object storage: `awss3` `Put` of unknown size goes up in parts of 16 MiB and is refused past ten thousand of them

**What changed.** [`Storage.Put`](../../integrations/awss3/v3/storage.go) with a negative `size` names a part size of 16 MiB, where the client sized the part for a 5 TiB object and allocated about 528 MiB for every such put. Ten thousand parts of 16 MiB bound the object at 156.25 GiB, and a longer body fails the put. Shipped in `integrations/awss3/v3` `v3.1.3`.

**Symptom.** A put of unknown size longer than 156.25 GiB fails with `object storage put of unknown size is longer than the limit`, and the multipart upload is aborted, where it went up whole to 5 TiB.

**Remedy.** Pass the body's size when it is known: a put of known size is bounded by s3 alone.

### Bunorm migrate: the held-lock refusal names the resource and the remedy

**What changed.** `<prefix>:migrate` and `<prefix>:rollback` wrap bun's lock error in a melody error naming the manager label and, but on a cancelled context, the lock table — and, when the lock is held by another run, the `<prefix>:unlock` command —, with bun's error kept as the cause; the wrap is one of four, for a cancelled context, a locks table missing or unreachable, a held lock and a lock that could not be taken. It previously travelled as bun's own error, carrying no melody context at all.

**Symptom.** Code matching the refusal on the text `already locked` no longer matches at the top of the chain: `Error()` answers `migrate: the migration lock is held; another migration is running, or a crashed one left it behind`.

**Remedy.** Match through the chain — `errors.Is` and `errors.As` reach bun's error exactly as before — or read the `manager` key of the context, `locksTable` on every refusal but the cancelled context's, and `unlockCommand` on the held-lock refusal, which is what the wrap exists to provide.

### Bunorm migrate: a failed lock release fails the command

**What changed.** A `db:migrate` or `db:rollback` whose unlock fails now returns that failure instead of printing it and exiting 0. A migration that itself failed keeps its own error as the verdict, with the unlock failure printed beside it. The release also runs on a context detached from the command's own, so an interrupted migration no longer leaves the lock row behind.

**Symptom.** A deploy step that read exit 0 over a surviving lock row — and then found every later migration refused on every replica — now fails at the step that caused it.

**Remedy.** None for a healthy run. For the failure, `<prefix>:unlock` clears a lock a crashed process left behind, and the refusal above names it.

### Bunorm migrate: the JSON document is not shaped by `--verbose`, and its keys are stable

**What changed.** Under `--format=json`, `db:migrate`, `db:rollback`, `db:status`, `db:init` and `db:unlock` render one machine-readable envelope where they used to print the plain-text blocks, and they collect every block at any verbosity: verbosity remains a rendering decision about the plain text alone, which is what the readme always said. The document keys are stable names rather than display headings — `data.migrations.applied`, `.pending`, `.rolledBack` — and `data.database.database` is JSON `null` when the connection reports no current database, where the text block renders `<null>`. `--format=json-pretty` is the same document indented for reading by hand.

**Symptom.** `db:status --format=json | jq` used to fail on the first byte of a plain-text table; it now decodes. A JSON run performs the database-identity query that a text run performs only under `--verbose`.

**Remedy.** Read `data.migrations.applied`, `data.migrations.pending` and `data.migrations.rolledBack`; test `data.database.database` for null rather than for the string `"<null>"`. Anything that parsed the plain text under `--format=json` must decode the document instead — which is what the flag always promised.

### Bunorm migrate: a nil migration set and an empty module configuration are refused

**What changed.** `RegisterCommands(nil, ...)` panics at registration instead of answering no commands, and `NewModule(ModuleConfig{})` — neither `Migrations` nor `Contexts` — is refused by name when the kernel asks it for its commands. Both used to be silent.

**Symptom.** A binary whose wiring passed a nil set, or registered the module with an empty configuration, fails at boot with a named refusal where it used to boot and answer `unknown command` at the first `db:migrate`.

**Remedy.** Pass the migration set, or the contexts, that the registration was meant to carry. A binary that registers only `Contexts` is unaffected: the module gates its own optional set before calling `RegisterCommands`.

### Bunorm migrate: the plain text escapes control characters, and the commands stop pre-printing their failure

**What changed.** Every string the commands did not write themselves — the error text off the wire, the failed statement, the query names, the identity block the server answers and the migration names — is escaped visibly (the named C0 characters as `\n`, `\r`, `\t`, every other C0 one, DEL and the C1 block as `\xNN`, and the Unicode line and paragraph separators as `\uNNNN`) before the terminal sees it, and before the table cells are measured, so the alignment counts the escaped spelling. The failed statement alone keeps its real line breaks. Separately, the commands no longer pre-print the failure they return: the cli runner's `[error]` line and the log record already report it. The JSON rendering is the framework printer's, which spells the C1 block the encoder leaves raw as `\u00NN` escapes and decodes to the same values.

**Symptom.** A test asserting an exact rendered line that contained a raw control byte sees its escaped spelling. A console that showed the same failure three times shows it twice.

**Remedy.** Assert on the escaped spelling, which is what an operator's terminal now receives. The deliberate exception stays: an unlock failure beside a failed migration is still printed, because the return keeps the migration's error and would otherwise lose it.

### Bunorm migrate: the verbose DATABASE block answers for PostgreSQL, and cells are cut by runes

**What changed.** The `--verbose` DATABASE block was MySQL-only, so on a pgsql-backed manager the operator's confirmation of which database a migration was about to touch was silently absent rather than reported as unavailable; it is answered now through `current_database()`, `inet_server_addr()`, `inet_server_port()`, `current_user` and `version()`. Table cells are truncated by rune count rather than by bytes, matching the format widths that pad by runes.

**Symptom.** `db:migrate --verbose` against postgres prints a DATABASE block where it printed none. Over a unix socket — the connection a local migration is most likely to take — the host reads `<local socket>`, because `inet_server_addr()` is NULL there. A multi-byte value that fit its column is no longer truncated, and no cut lands mid-rune.

**Remedy.** None. Read the block; it reports the same five fields on both dialects.

### Bunorm migrate: the output posture of a migration is the running command's

**What changed.** `db:migrate` and `db:rollback` hand their `--no-color` and `--format` posture to the migrations through the context, and install it as the process-wide fallback only for the length of the run, putting back what was there on the way out.

**Symptom.** Code that called `RunQueries` without the command's context after a `db:migrate --format=json` finished printed under that command's posture for the life of the process, and now prints under the default.

**Remedy.** Pass the migration's context on to `RunQueries`, as the generated skeleton does, or install the posture you want with `SetDefaultRunnerOption`.

### Rueidis: the token store refuses a device identifier that is not valid UTF-8

**What changed.** `RedisTokenStore.Put`, `PutWithTtl` and `RevokeBefore` panic on a device identifier that is not valid UTF-8 with `redis token store device identifier must be valid UTF-8`, the context carrying `deviceLength` and never the bytes, the rule the user identifier already followed. The claims are stored as JSON, which writes an invalid byte as the replacement character, so `Lookup` compared the token against the boundary of the rewritten device while `RevokeBefore` raised the boundary of the raw one. The in-memory store keeps the raw bytes on both sides and is unchanged.

**Symptom.** A revocation scoped to such a device answered success and the device's tokens kept resolving until a user-wide revocation, their expiry or a `Delete`. A caller that stores or revokes one now fails at the call site.

**Remedy.** Hand the store a device identifier that is valid UTF-8 — an identifier read from raw client bytes is encoded first, hex or base64, the same way at issuance and at revocation. A token already stored under such a device is ended for that device alone by `RevokeBefore` with the identifier as JSON stored it, each invalid byte replaced by U+FFFD, or for the whole user by `RevokeBefore(user, "", instant)`.

### Rueidis: the boot ping is bounded even when the connect timeout is left at zero

**What changed.** `Provider.Open` runs its boot ping under the connect timeout resolved through the same rule the rest of this package reads its zeros by: a non-positive `TimeoutConfig.ConnectTimeout` takes the default (3s) rather than meaning "no bound". It previously built the ping context only for a positive value and ran the ping on `context.Background()` otherwise — with no deadline at all.

**Symptom.** A `TimeoutConfig` naming only the command timeout, the ordinary shape of a partial literal, put the boot ping on an unbounded context. A store that accepted the connection and then stopped answering hung the boot forever, holding a client no one could close yet. That boot now fails after the default bound with `redis connection failed`.

**Remedy.** None for a wiring that meant the ping to be bounded — this is the bound it always documented. A wiring that genuinely wanted an unbounded ping must now say so by turning the ping off (`ClientConfig.PingOnStart = false`) and pinging itself; a value large enough to stand in for "unbounded" also works, and reads as the deadline it is.

### Rueidis cache: `Backend.Close` ends the backend, and `ClearByPrefix` refuses the empty prefix

**What changed.** Two refusals the in-memory backend behind the same contract already gave. `Backend.Close` marks the backend closed and every later operation answers `cache backend is closed`; a handle minted by `BackendService.WithContext` reads its owner's flag, so the service's `Close` reaches the per-request handles the runtime door mints. And `ClearByPrefix("")` is refused as an empty key instead of being read as the whole namespace. The shared `rueidis.Client` is still not closed by the backend: it belongs to whoever built it.

**Symptom.** Code that used a backend after closing it — a teardown-ordering bug — used to keep serving through the client and now fails immediately with a named refusal. Code that passed an empty prefix to `ClearByPrefix`, deliberately or because a prefix assembled at run time came out empty, used to wipe every entry under the backend's own prefix and now gets `cache key is empty`.

**Remedy.** Fix the teardown order so nothing reads through a closed backend, which is what the refusal is for. Where the whole namespace really is meant, call `Clear`, which says so. `WithCommandTimeout` is available for the other half of the same problem: it bounds the operations that carry no caller context, which is the whole ctx-less half of `cache/contract.Backend`.

### Rueidis: a rate limiter store failure is recorded when no observer is wired

**What changed.** With no `WithRateLimiterOnError` observer, a store failure is now recorded by the limiter itself — at error for an outage, at warning for the caller's own cancellation — and the error is marked already-logged so the http sites do not file it a second time. An observer given by the application still replaces that record rather than adding to it, and receives the error untouched and unmarked. The limiter also names the caller's cancellation apart from a store failure, and re-arms the window on a key that reached the store carrying no expiry.

**Symptom.** New records appear in the journal from applications that wire no observer, where a redis outage previously refused every call and reported nowhere at all: `Allow` answers a bool and `Reset` answers nothing, so there was no channel for it to reach. A counter on a key that had lost its ttl — a `PERSIST`, an eviction, a hand-written key — used to climb past the limit and stay there, refusing every request keyed on it permanently under the fail-closed default; it now lapses.

**Remedy.** None required. An application that wants the failures on its own channel and nowhere else wires `WithRateLimiterOnError`, which is what it was always for.

### Rueidis cache: a negative ttl is refused, and a batch failure names one key deterministically

**What changed.** `Set` and `SetMultiple` refuse a negative ttl instead of falling into the branch that writes no expiry at all, and `SetMultiple` judges the ttl before its empty-batch early return. A batch that fails part-way collects every failing key and names the sorted first, with the failed and requested counts beside it, rather than returning whichever failure the map iteration reached first. `Clear` and `ClearByPrefix` scan every node of the client rather than the one connection a single command reaches.

**Symptom.** A negative ttl used to store the entry **forever** — the one value the caller meant to be short-lived was the one value stored without end. A batch that failed named a different key on every call for the same wrong batch, and hid that the entries after it failed too. Against a redis cluster, a wipe deleted one node's share of the matching keys and reported success.

**Remedy.** Zero still means no expiry, as both backends document, so only a genuinely negative duration is affected — usually a subtraction that went past the present. Anything that parsed the batch failure message should read `key`, `failedKeyCount` and `requestedCount` from the error context instead.

### Cron: a module with runner commands and no configuration refuses the boot

**What changed.** `cron.NewModule`'s `RegisterCliCommands` panics when `RunnerCommands` are supplied without a `Configuration`/`ConfigurationFactory`, and when a factory returns nil. Until now the module silently registered nothing and the wiring error surfaced as "unknown command" at invocation.

**Symptom.** A wiring that carried runner commands but never set the configuration now fails at boot naming the missing configuration.

**Remedy.** Set `Configuration` (or a factory that returns one); a parameters-only module — no runner commands, no generator — keeps working without one.

### Cron: the runner accepts a command answering the same flag instances, and refuses a nil flag at construction

**What changed.** `NewRunnerCommand` no longer refuses a command whose `Flags()` answers the same instances on every call: the cli dispatch hands the engine fresh instances of a command's flags, so such a command reads fresh parse state on every tick. `ErrSharedRunnerCommandFlags` is deprecated and answered by nothing. A command answering a nil flag, typed or untyped, is refused at construction with `ErrNilRunnerCommandFlag`, where the typed nil was reported as shared flags and the untyped one was refused at the first tick.

**Symptom.** A memoizing command that refused the boot now runs; a command answering a nil flag refuses the boot instead of failing its first tick. A check on `ErrSharedRunnerCommandFlags` no longer matches anything.

**Remedy.** Drop any workaround that rebuilt the flags on every `Flags()` call, if you added one only for the runner; match `ErrNilRunnerCommandFlag` where you matched `ErrSharedRunnerCommandFlags`, and drop the nil entry from what `Flags()` answers.

### Cron: an entry routed to another crontab file refuses the in-process runner

**What changed.** `EntryConfig.DestinationFile` joins `Command` and `Instances` in `NewRunnerCommand`'s construction refusal: an entry routed to another crontab addresses an external scheduler, and accepted by the runner as well it executed twice whenever the generated manifests were live.

**Symptom.** A boot that used to succeed panics with a message that opens with `cron: the in-process runner supports only name-scheduled single-instance entries; the entry routes to another crontab file`.

**Remedy.** Keep the routed entry out of the runner's `Configuration` (schedule it only for the generator), or drop its `DestinationFile` if in-process execution is the intent.

### Cron: a clean shutdown is not a job failure

**What changed.** A run the runner's own shutdown cancelled is recorded at warning as `cron: scheduled command cancelled by shutdown` and excluded from the failure aggregate; the runner's failure and abandon records carry the run's `cronRunId`.

**Symptom.** `melody:cron:run --once` interrupted by SIGTERM exits 0 with a warning instead of non-zero with an error record; alerting keyed on `cron runner command failed` stops firing on deploys.

**Remedy.** Key deploy-time alerting on the new warning if the old signal was load-bearing; genuine failures keep the error record, now attributable by `cronRunId`.

### Cron: `Configuration` hands out copies

**What changed.** `Schedule` copies the entry configuration it is handed, and `Entries` copies all the way down — the list, each `*ScheduledCommand` and each `*EntryConfig` behind it, schedule included.

**Symptom.** Code that reconfigured a registration by writing through its own struct after `Schedule(...)`, or through what `Entries` returned — `configuration.Entries()[0].Config.Schedule.Hour = "23"` — no longer changes anything.

**Remedy.** Register the entry with the configuration it should have. `Entries` is an inspector; the registry is written through `Schedule`.

### Cron: the runner writes the machine document, and a job's output goes to the journal

**What changed.** `melody:cron:run` accepts the standard flag set every melody command accepts — the framework rewrites `-v`/`-vv` into `--verbosity` for every command, which used to kill the runner at parse — and under `--format=json` renders one envelope per dispatched minute (`--once` writes exactly one and exits). A scheduled command's own output no longer reaches the process stdout: it is captured and filed as one record per run that printed anything, naming the command and the run id, capped at 64 KiB.

**Symptom.** `melody:cron:run --once --format=json` answers a document instead of an empty stream, and `-v` no longer fails with "flag provided but not defined". Anything tailing the stdout of `melody:cron:run` for a job's own printed output finds it in the log instead, under `cron: scheduled command output`.

**Remedy.** Read the document rather than inferring the outcome from an empty stream. For a job's own output, read the journal; a job that must write to a stream of its own should open it itself rather than relying on the command writer.

### Cron: a recovered panic carries its cause

**What changed.** The cron runner's recovery boundary hands the panic value on as the CAUSE of the error it fabricates, and captures the stack of the goroutine that raised it. The `panicValue` context key it already wrote is unchanged; `panicStack` is added beside it.

**Symptom.** `errors.Is` and `errors.As` on the run's error now reach the failure underneath, where before they stopped at the fabricated wrapper. Code that relied on those calls answering false for a panicked job will now see them answer true.

**Remedy.** None for a reader that only renders the error. A caller that branches on `errors.Is` against a sentinel it also uses for non-panic failures should check whether it means to treat a panicked job the same way; the message still says the boundary was a panic.

### Cron: the ownership line names the application

**What changed.** The ownership line every generated destination opens with — the two crontab dialects in their header block, the `k8s` dialect as a leading YAML comment — reads `# owned by melody:cron:generate for <cli name>`, the name the application runs under after the command, instead of the bare `# owned by melody:cron:generate`. `melody:cron:generate --prune` matches the whole line, so it empties only the destinations this application wrote: the bare line was a package constant, identical in every melody binary, and two applications sharing an output directory had each other's crontabs emptied by the other's sweep. `CrontabOwnershipMarker` keeps its value as the line's prefix. A run whose configuration carries no application name writes the bare prefix and refuses to sweep; a name spanning lines is refused before anything is written. The name is `MELODY_CLI_NAME`, which the framework defaults to `melody`: two applications that both leave the default render one identical line and
still empty each other's destinations, so applications sharing a directory run under distinct names.

**Symptom.** Generated files gain the application's name on their ownership line; a byte-exact comparison against previously generated files sees the difference. A destination written by an earlier release carries the bare line and is no longer swept by `--prune`: an entry retired before the upgrade keeps running until its file is removed.

**Remedy.** Regenerate — every destination the current configuration names receives the line with the name and is swept by later runs as before. Remove once, by hand, the destinations a version before the upgrade retired. A custom dialect that two applications may share carries the application's name in its own ownership line from construction; the umbrella readme's example shows the shape. `--prune` sweeps only on a line that ends in ` for ` and this application's cli name, whichever template answered it: a dialect of yours that embeds a builtin and is registered under its name answers the bare prefix and is written but not swept — the run is refused at the sweep, naming the line.

### Cron: the generated k8s manifests open with the ownership marker

**What changed.** Every file the builtin `k8s` template renders starts with three comment lines carrying the ownership line — `# owned by melody:cron:generate for <cli name>`, the application's name after the command since the section above —, the same line the crontab dialects carry in their header block, and the template renders the marker header alone — demanding no container image — when it has no entries. That is what lets `--prune` reconcile a k8s output directory: the sweep empties only a file whose leading line, matched whole, proves this application's generator wrote it.

**Symptom.** Manifests gain three leading YAML comment lines; a byte-exact comparison against previously generated files sees the difference. `kubectl apply` reads comments as comments — the documents are unchanged.

**Remedy.** Regenerate; anything diffing manifests byte-for-byte should regenerate its baseline. Nothing to do for the cluster.

### Cron: a malformed heartbeat opt-in fails the generation

**What changed.** A `melody.cron.heartbeat.enabled` value that does not hold a boolean fails `melody:cron:generate` with an error naming the parameter, under every template. It used to be read as "not enabled".

**Symptom.** A generation that silently produced a crontab without the liveness line the operator asked for — a misspelling indistinguishable from never having asked — now exits non-zero naming `melody.cron.heartbeat.enabled`.

**Remedy.** Fix the value; `true`/`false` in any spelling the parameter conversion accepts. Removing the parameter keeps the opt-in unset, which stays legal.

### Cron: a relative parameter path anchors at the project directory

**What changed.** A relative path read from a parameter — `melody.cron.destination_file`, `melody.cron.logs_dir`, `melody.cron.heartbeat_path`, `melody.cron.binary` — is anchored at the project directory, the way melody resolves `kernel.logs_dir` and its siblings. A relative path typed as a cli flag stays relative to the working directory, as a shell path should.

**Symptom.** `melody.cron.logs_dir = var/log/cron` used to mean a different directory depending on where the binary was invoked from — under a supervisor starting from `/`, the generated crontab baked `/var/log/cron` into itself. The shipped defaults carry `%kernel.project_dir%` and never moved.

**Remedy.** None for parameters using the shipped `%kernel.project_dir%`-anchored defaults or absolute paths. A deployment that relied on a relative parameter path following the working directory should either make the path absolute or pass it as the command's flag, which stays relative to the working directory; running the generator from another directory no longer changes where a parameter path points.

### Cron: the generator writes the machine document and names what a failed run left on disk

**What changed.** `melody:cron:generate` accepts the standard flag set every melody command accepts — the framework rewrites `-v`/`-vv` into `--verbosity`, which used to kill the generator at parse — and under `--format=json` renders one closed envelope: `data.writes` and `data.pruned` as lists on every run, the failure inside the envelope's error with its context and cause chain. In text mode a failed run prints the writes and sweeps that had already happened before returning the failure.

**Symptom.** `melody:cron:generate --format=json | jq` answers a document instead of an empty stream, and `-v` no longer fails with "flag provided but not defined". The heartbeat-only text line now says `wrote heartbeat-only crontab to …`, as the frozen majors' does.

**Remedy.** Read the document rather than inferring the outcome from the exit code alone; anything matching the old `heartbeat-only file` text updates the one word.

### CLI: `--format=json` writes one document per line

**What changed.** The JSON printer no longer indents. Every melody command's `--format=json` envelope — the framework's `debug:*` family and the core commands it contributes — is now one compact line terminated by a newline, where it used to be a block of indented lines. `--format=json-pretty` is the same document with the indentation back.

**Symptom.** Output that was read by eye, or a test asserting the rendered text with the spacing `encoding/json` puts after a colon (`"error": null`), sees the compact spelling instead (`"error":null`). Nothing that decodes the document is affected: it is the same document.

**Remedy.** For reading by hand, use `--format=json-pretty`, or pipe through `| jq`, which the documentation already recommended. For an assertion on rendered output, decode the document and assert the value rather than the text — the format the printer chooses is not part of what the command reports. Consumers that read the stream a document at a time, and every `jq` pipeline, need no change at all; the reason for the change is the consumers that could not work before, since a long-running command that renders a document per unit of work promised a stream of closed documents and emitted fragments.

### Cli: a duplicated flag name and a mismatched table row fail fast

**What changed.** `output.MergeFlags` panics on a flag name declared twice, and on a nil flag — the parser resolves a name to the first declaration, so a command-specific flag reusing a standard name was silently inert. `TableBlockBuilder.AddRow` panics on a row whose cell count disagrees with the block's declared columns — a surplus cell silently never rendered; the single-token separator row stays admitted.

**Symptom.** A command whose flags redeclare a standard name, or whose table rows disagree with their block's columns, panics at registration or at the row instead of silently misbehaving.

**Remedy.** Rename the colliding flag (the standard names are the `FlagName*` constants), or make the row's cell count match the columns.

### Cli: a flag spelling declared twice, an empty alias, a help spelling and a nil flag are refused at registration

**What changed.** `cli.Register`, `Root.Register` and every `cli.DispatchCommand` refuse, by name, a spelling a command's flags declare twice — a name or an alias, across all of its flags —, an empty alias, a flag spelled like the engine's own help flag (`help`, `h`) and a nil flag. The parser resolved a repeated spelling to the first flag declaring it in silence, and a command flag spelled `h` ran the command where `-h` should print its usage.

**Symptom.** The boot panics at the registration with `cli flag spelling declared twice` (the context names the spelling, the flag and the flag that declared it first), `cli flag alias is empty` or `cli flag may not be nil`; a command run through `DispatchCommand` fails the same way on every dispatch.

**Remedy.** Rename the colliding alias or flag, drop the empty alias, and drop the nil entry from what `Flags()` answers.

### Cli: negative values for the standard integer flags are refused

**What changed.** `--verbosity`, `--limit`, `--offset` and `--table-width` carry validators refusing a negative value, the way `--format` and `--order` refuse an unsupported one. A negative was clamped to zero, and zero means unlimited for the limit — an argument asking for less than nothing silently delivered everything.

**Symptom.** `--limit=-5` fails at argument parsing, naming the flag, instead of listing everything with exit 0.

**Remedy.** Pass a non-negative value; `0` keeps meaning unlimited/default.

### Cli: the standard integer flags and the framework's own integer flags parse in base ten

**What changed.** `--verbosity`, `--limit`, `--offset` and `--table-width` of `output.StandardFlags()`, and the framework's own integer flags — `melody:messagebus:consume --limit` and `--concurrency`, the outbox relay's `--limit`, the bunorm encrypt command's `--batch` — declare `output.DecimalIntegerConfig`, so they parse in base ten. They used the engine's inferred base, which reads a leading `0` as octal and `0x` as hexadecimal.

**Symptom.** `--limit=010` reads ten where it read eight, `--limit=08` reads eight where it was refused, and `--limit=0x10` is refused at argument parsing where it read sixteen.

**Remedy.** Write the value in decimal. A command's own integer flag is not changed: it declares its base through its `Config`, `output.DecimalIntegerConfig` or another, and left unset keeps the engine's inferred base.

### Cli: a default its own validator refuses is refused at registration when the flag sets `ValidateDefaults`

**What changed.** `cli.Register`, `Root.Register` and every `cli.DispatchCommand` run the validator of a flag that sets `ValidateDefaults` over the value the engine builds from its declared default — the declared value itself for the string, int and bool flags, a copy of the declared slice, empty rather than nil when none is declared, for the string-slice flag — and refuse a refused default by name. The engine refused such a flag at every run of the command, without naming it. A flag that leaves `ValidateDefaults` false is not checked, as before: the engine validates only the values it parses.

**Symptom.** The boot panics at the registration with `cli flag default value is refused by the flag's own validator`, the context naming the flag and the refusal, where every run of the command failed; a command run through `DispatchCommand` fails the same way on every dispatch.

**Remedy.** Declare a default the validator accepts, or drop `ValidateDefaults` when the validator is meant for given values only.

### Cli: the table format stops hiding warnings and errors, and printing failures fail the command

**What changed.** Three output changes in the table format. The `WARNINGS` block renders under `--quiet` too — with `StandardFlags` defaulting quiet to true, an application command's warning was invisible at every verbosity; the warning details stay behind `--verbose`. The envelope error now renders whole (message, code, details, cause) — it previously rendered nowhere in the table format. And the first write failure is returned instead of discarded, so a report truncated by a full disk no longer ends in a success banner and exit zero.

**Symptom.** Quiet table runs may print new `WARNINGS:`/`ERROR:` lines; a run whose output stream fails now exits non-zero.

**Remedy.** None for correct runs; output parsers that assumed quiet suppressed warnings read the JSON format instead, which has always carried both.

### Cli: a failed run reaches the application log

**What changed.** The exit-coded errors built from a rendered envelope and from the command-suggestion refusal travel unmarked, so the exit path logs them through the application logger before the teardown. They were pre-marked as logged while the rendered report lived only on stdout/stderr — a failed run was invisible to anything reading the log file.

**Symptom.** The log file gains one record per failed command run and per mistyped command name. Exit codes are unchanged.

**Remedy.** None; log-volume alerts keyed on error records may need the new entries accounted for.

### Cli: the command action leaves the container to the process-exit owner

**What changed.** A registered command's action closes the request scope and reports its teardown failure beside the command's own error, and no longer closes the service container. The handler that owns the process exit closes it, after it resolved the logger the final record is written through.

**Symptom.** A container close failure is now reported by the exit handler rather than folded into the command's aggregate, and a failed command's final record is written through the live application logger instead of the stderr fallback. A command that closes the container itself is unaffected.

**Remedy.** None. A command that relied on the container being closed by the time its action returned should close what it owns itself, or use the scope.

### Application: a teardown failure on Run's normal return exits non-zero

**What changed.** When `Run` returns without a panic, the teardown it performs turns a failure it discovered itself — a container close that errored, a flush that failed — into exit code 1. Previously the failure was logged at emergency and the process exited 0.

**Symptom.** A supervisor that restarts on non-zero now sees a shutdown that lost something, where it used to record a clean stop whose only trace was one log line. A close somebody else already performed keeps reporting through its own channel and its own exit code, so nothing is reported twice.

**Remedy.** None for a healthy teardown — exit 0 is unchanged. A deployment that alerted on the emergency record alone can keep doing so; the exit code is an additional signal, not a replacement.

### Application: a teardown that hangs is abandoned and exits non-zero

**What changed.** The normal return of `Run` closes the container through the shield the panic path uses, under the teardown budget `MELODY_TEARDOWN_TIMEOUT` declares (`kernel.teardown_timeout`, ten seconds when it says nothing, zero for no deadline), and takes exit code 1 when the budget runs out. Previously the clean path had no budget at all: one `Close` that never returned parked every service behind it and the process with them, so the healthy shutdown was the one without an emergency exit while the dying one had a way out.

**Symptom.** A process whose teardown blocks for longer than the budget now prints one line to stderr naming the abandoned step and exits 1, where it used to hang until the supervisor killed it.

**Remedy.** None required — the exit is the intended outcome. A deployment whose teardown legitimately takes longer raises `MELODY_TEARDOWN_TIMEOUT`; a service should still bound its own work, since the shield abandons the step, it does not shorten it.

### Logging: every fatal exit writes a certificate record at emergency level

**What changed.** The process-boundary exit handler writes one record at emergency level — "process exiting after unrecovered error", with the exit code and the error in its context — through whatever logger it resolved, always. The detailed record of the failure is still written at the error's own level, which an operator threshold can silently discard; the certificate is the one record no threshold drops.

**Symptom.** A log pipeline sees one new emergency record per fatal exit, beside the detailed record it may or may not have been keeping. A pipeline alerting on emergency level now fires on every fatal exit, which is what the level exists for.

**Remedy.** None for most deployments — the record is the signal that was missing. A pipeline that must not see it filters on the record's message, which is stable.

### Logging: the correlation id wins the context key

**What changed.** The correlation decorator — `NewRequestLogger` on the request path, the new `NewProcessLogger` on the console path — writes the real id under the context key unconditionally. A non-empty string already sitting under the key used to make the decorator keep it and drop the real id. On the request path a different non-empty string claim now survives under the key suffixed `Claimed`; on the console path the caller's value survives verbatim, whatever its type, under the key suffixed `Provided`.

**Symptom.** A record whose context carried its own `requestId`/`processId` value now shows the generated id under that key and the caller's value under the suffixed one. Anything grepping the log by the id melody generated now finds every record of the run, including the ones that used to escape the chain.

**Remedy.** A consumer that deliberately overrode the key should read its value back from the suffixed key; everything else needs no change — the correlation is simply no longer forgeable from a context value.

### Config: a late secret marking travels to the parameters assembled from the key

**What changed.** `MarkSecret` called after the boot resolution now propagates to every parameter whose template reads the marked key, and follows the marking to a fixpoint through derivation chains — exactly what a marking arriving before the resolution has always done. The scan reads the raw templates; a match inside doubled-percent escaped text over-marks, which errs toward redacting more, never less.

**Symptom.** `debug:parameters` redacts values it used to print: the dsn assembled from a password marked late now shows as secret beside the key itself. No stored value changes — the marking governs display, not storage.

**Remedy.** None. A parameter that must stay visible should not read a marked credential in its template.

### Httpclient: a basic credential travels whenever it was asked for

**What changed.** `WithBasicAuth("", password)` now sends the credential. The username guard used to drop the whole authorization silently, so an api key spelled as the password of an empty user — the shape of curl's `-u :key`, legal under RFC 7617 — produced an unauthenticated request presented as a success. A typed-nil authorization or basic half now leaves the header unwritten instead of panicking on the request path.

**Symptom.** A request built with an empty username and a non-empty password reaches the server with an `Authorization` header it never carried before.

**Remedy.** None for a correct caller. A caller that relied on the empty username to mean "no credential" passes no basic authorization at all.

### Httpclient: the response body cap binds the stream, the default included

**What changed.** `RequestStream` enforces `MaxResponseBodyBytes` — the cap was completely inert on the streaming path — and the inherited default of ten mebibytes now binds a stream whose caller never named a cap. Reading past the cap answers "response body exceeded max size" with the cap, the method and the sanitized url in the record. An invalid cap is also refused before anything is dialled, on both paths, so a POST no longer commits its side effect before being told its options were invalid.

**Symptom.** A stream that delivers more than ten mebibytes — a large download, a long-lived server-sent-event feed — errors mid-read where it used to run unbounded.

**Remedy.** Name the cap the stream actually needs through `WithMaxResponseBodyBytes`; a genuinely unbounded consumer sets one sized far above its expected traffic. Callers of the buffered `Request` are unaffected — the default has always bounded them.

### Opaque tokens: a stored token with no issue instant is refused once its user is revoked

**What changed.** A revocation is no longer an enumeration. [`security/contract.RevocationEpochStore`](../security/contract/token_store.go) publishes a boundary per user, and per device of a user, and [`Lookup`](../security/in_memory_token_store.go) refuses a token issued before the boundary that governs it. This closes the window [`DeleteByUser`](../../integrations/rueidis/v3/token_store.go) could never close: it walks an index with `SSCAN`, which does not promise to return a member added while the walk is in progress, so a token issued during a revocation survived it. The comparison needs an issue instant, so [`security/contract.Claims`](../security/contract/token_validator.go) carries `IssuedAt`, stamped by the store on every write.

Nothing breaks at compile time. The new methods live on their own interface, composed into `EpochRevocableTokenStore` rather than added to `RevocableTokenStore`, so an out-of-tree token store still satisfies the interface it was written against — it simply cannot publish boundaries, and a caller that needs one is told so by the rueidis integration's `EpochRevocableTokenStoreMustFromResolver` at the moment the service is asked for.

**Symptom.** A token stored by an earlier release carries no issue instant. The zero instant precedes every boundary, so the first time `RevokeBefore` is called for a user, that user's pre-upgrade tokens stop resolving — including ones an operator did not mean to end. Users nobody revokes are unaffected: with no boundary there is nothing to compare against and the token resolves exactly as before.

**Remedy.** None is needed in the ordinary case, and the behaviour is the safe direction: the tokens that stop resolving belong to an account somebody deliberately revoked. If an upgrade must not end any pre-upgrade session, do not call `RevokeBefore` until the longest token lifetime has passed since the deploy; every token written after it carries an instant and is compared normally.

Two consequences worth knowing before wiring it up. A token whose issue was in flight across a revocation is refused — the instant is stamped before the write reaches the store, so a token stamped just before the boundary and written just after it is treated as predating it. That is over-strict rather than under-strict, and deliberate. And the instants come from application clocks, so a node whose clock runs ahead of the node a revocation is issued from stamps tokens that read as later than the boundary and survive it: the window is exactly the skew between the two, and a single node whose clock steps backwards — an NTP correction, a restored snapshot, a resumed virtual machine — produces the same thing without any second node. `WithTokenStoreMaximumClockSkew` on the redis store, and `JwtConfig.RevocationEpochSkew` on the JSON web token path, bound that window: they widen the boundary by the stated amount and, on the store, additionally refuse a stamp further ahead of the verifying
node than the same amount. Both default to zero, which leaves the behaviour of this release unchanged; set them to the worst skew the fleet can carry. The cost is symmetrical and deliberate: a token issued within that window AFTER a revocation is refused too. `WithRevocationEpochRetention` is unrelated to any of this — it floors how long a boundary is kept when there is no index deadline to adopt, and does not affect the comparison.

### Security: `Claims` carries `IssuedAt` and `DeviceIdentifier`

**What changed.** [`security/contract.Claims`](../security/contract/token_validator.go) gains two fields: `IssuedAt`, the instant a revocation boundary is compared with, and `DeviceIdentifier`, which the jwt validator fills from its configured device claim and which a per-device boundary is looked up by.

**Symptom.** A `Claims` literal written positionally, without field names, stops compiling; keyed literals and every reader keep working. A token validator of your own that leaves both fields empty is answered by a revocation boundary as a token with no issue instant and no device.

**Remedy.** Write `Claims` literals with field names. A validator or token store of your own that takes part in revocation fills `IssuedAt` from the token's issue time and `DeviceIdentifier` from the device the token was issued to, so a per-device revocation reaches it.

### Messagebus: an unhandled consumed message fails the dispatch

**What changed.** A message whose type has no registered handler used to pass through the handle middleware with a warning and nil error; the consume command then Acked it. The default now refuses the dispatch, and the opt-in is `HandleOptions.AllowMissingHandler`, so the zero value is the safe cell. `RequireHandler` stays, deprecated: `true` keeps refusing and wins over `AllowMissingHandler`.

**Symptom.** On the consume path, a forgotten `RegisterHandler` line — or a handler registered for `T` while the transport decodes `*T` — used to drain the queue one warning at a time: every message Acked and destroyed, the retry, dead-letter and failure-transport machinery never engaging because the pipeline was told the message was handled. The same mistake now nacks into exactly that machinery and is impossible to miss.

**Remedy.** Code that set `RequireHandler: true` may keep it; it is deprecated and reads as the default. A bus that genuinely wants pass-through (a tap that observes some types and forwards the rest) sets `AllowMissingHandler: true` and keeps the old behaviour, warning included.

### Mailer: configured smtp credentials fail closed when the server does not advertise AUTH

**What changed.** With a username configured, a server whose EHLO response does not advertise `AUTH` is refused — whatever `RequireAuth` says. `RequireAuth` keeps its other half: it still refuses the configuration in which authentication is required but no username is set.

**Symptom.** The old default skipped the whole auth branch and delivered the message as anonymous submission while reporting success, so the configured identity went quietly unused — most commonly against a relay that only advertises `AUTH` after `STARTTLS`, on a session where tls was not negotiated. Deployments in that shape now get an error naming the unapplied credentials instead of silent unauthenticated delivery.

**Remedy.** For a relay that genuinely takes unauthenticated submission, remove the credentials from the configuration — they were doing nothing. For a relay that advertises `AUTH` only after `STARTTLS`, set `RequireTls` so the session upgrade is guaranteed before the auth branch is reached.

### Translation: an absent parameter stays visible, and a misnamed catalog file refuses the load

**What changed.** A plain placeholder whose parameter is absent renders as the visible placeholder itself (`Hello, {name}!`) instead of as an empty string; a parameter present with an explicit nil still renders empty. And `JsonDirectoryLoader.Load` answers a hard error naming any `.json` file that does not parse as `<domain>.<locale>.json`, instead of skipping it.

**Symptom.** Rendered empty, a renamed parameter key shipped every message quietly missing its amount, name or count, with nothing anywhere to learn it from; a golden test that asserted the empty rendering sees the placeholder now. A translations directory in the natural-but-unsupported `en.json` layout used to load zero catalogs successfully, with the runtime symptom — raw message ids in production — pointing nowhere near the mis-named files; that directory now fails the boot with the file named.

**Remedy.** Fix the parameter key, or pass the parameter with an explicit nil where the empty rendering was genuinely wanted. Rename catalog files to `<domain>.<locale>.json` — `messages.en.json` for the default domain — and delete stray `.json` files from the translations directory.

### Compile-level: `messagebus/contract.Transport`'s `Close` lost its runtime parameter

**What changed.** The contract method is `Close() error`; the former `Close(runtimeInstance runtimecontract.Runtime) error` is gone, and `RegisterTransports` now registers a `TransportsCloser` the container's ordered teardown reaches — built at boot wherever the transports were registered, so a process that never resolves the transports map closes them too.

**Symptom.** A userland transport fails to compile against the interface until the parameter is deleted. The old signature was structurally dead: the teardown recognizes `Close() error` and nothing else, nothing in the framework or any production wiring ever called a transport's `Close`, so every broker connection lived exactly as long as the process and every deploy tore it down abruptly.

**Remedy.** Delete the parameter from the implementation. A transport that used the runtime for a deadline owns its bound now — the builtin amqp transport already carried its own join timeout and ignored the runtime entirely, which is what made the removal free.

### Container: scoped registration is the sibling interface `ScopedRegistrar`

**What changed.** A scope is a registrar of its own. [`container/contract.ScopedRegistrar`](../container/contract/scoped_registrar.go) declares `RegisterScoped(serviceName string, provider any, options ...RegisterOption) error` and `MustRegisterScoped(...)`, which declare a service whose lifetime is one scope — one http request, one command run — built lazily on the first resolution through a scope and closed when that scope closes. The framework's container and every scope it makes implement it: on the container a registration reaches every scope created afterwards, on a scope it adds a service to that one live scope. [`container/contract.ScopeManager`](../container/contract/scope.go), `Scope` and `Container` are the interfaces v3.13.0 released and do not declare it, so it is asserted on the value. `Application.RegisterScoped` asserts it on the kernel's service container and refuses one without it with "the kernel's service container does not register scoped services".

**Symptom.** None for an out-of-tree `Scope`, `ScopeManager` or `Container`: it keeps compiling. An application whose kernel answers a service container of its own that does not implement `ScopedRegistrar` gets the error, or the panic through `RegisterScopedService`, when it declares a scoped service.

**Remedy.** Hold the container or the scope as `containercontract.ScopedRegistrar` where a scoped service is declared; the package generics `container.RegisterScoped` and `container.MustRegisterScoped` take it as their first argument:

```go
scopedRegistrar, isScopedRegistrar := serviceContainer.(containercontract.ScopedRegistrar)
if true == isScopedRegistrar {
    container.MustRegisterScoped(scopedRegistrar, "app.request.report", newRequestReport)
}
```

An implementation that means to carry real scoped registrations implements `ScopedRegistrar`: it holds the providers apart from the instances it already keeps, builds one instance per scope on first resolution, and closes what it built when the scope closes. The framework's own implementation is the reference; see [`package/CONTAINER.md`](./package/CONTAINER.md) for what the two lifetimes may read from each other.

### Session: id rotation is the sibling interface `SessionRegenerator`

**What changed.** [`session/contract.SessionRegenerator`](../session/contract/session_regenerator.go) declares `RegenerateSession(session Session) (Session, error)`, the session-fixation defence: it mints a fresh id, carries the values over, removes the entry the previous id pointed at, and latches the session passed in out of use. The framework's own [`session.Manager`](../session/manager.go) implements it, and [`http.RegenerateRequestSession`](../http/session.go) asserts it on the registered manager and rotates and republishes in one call. [`session/contract.Manager`](../session/contract/manager.go) is the interface v3.13.0 released.

**Symptom.** None at compile time: an out-of-tree `session/contract.Manager` — a Redis-backed or database-backed session manager, say — keeps compiling. `http.RegenerateRequestSession` over such a manager answers "the session manager does not regenerate sessions in regenerate request session", and the request keeps its session.

**Remedy.** Implement `SessionRegenerator` beside the manager. It has to refuse an id a logout or an earlier rotation already ended, mint an id the storage does not already hold, carry the values over, delete the previous entry and put the session it was given out of use, so that a caller who forgets to republish the rotated session is logged out cleanly instead of being left presenting a deleted id. The refusal is the defence itself: without it, a copy of the session loaded before a logout is rotated into a fresh id carrying the identity the logout ended, and two concurrent rotations of one id fork it into two live sessions. The check, the delete and the record that the id is now ended have to be one critical section per id, the way the framework's [`session.Manager`](../session/manager.go) holds its per-id lock across them and answers `ErrSessionDeleted`, with `ErrSessionRotated` beside it for an id a rotation ended. The excerpt below leaves that to the manager's own `DeleteSession`;
it is a sufficient implementation only where that call refuses an ended id atomically, and otherwise the framework's `RegenerateSession` is the reference to follow:

```go
type CustomSessionManager struct {
    /* the embed stands for the rest of the implementation this excerpt does not repeat */
    sessioncontract.Manager
}

func (instance *CustomSessionManager) RegenerateSession(
    sessionInstance sessioncontract.Session,
) (sessioncontract.Session, error) {
    rotatedSession := instance.NewSession()

    for key, value := range sessionInstance.All() {
        rotatedSession.Set(key, value)
    }

    deleteErr := instance.DeleteSession(sessionInstance.Id())
    if nil != deleteErr {
        return nil, deleteErr
    }

    sessionInstance.Clear()

    return rotatedSession, nil
}
```

The rotated-away `Session` is cleared, and the framework's own `Clear` latches: a caller that rotated and then kept writing to the original object cannot make it live again, so the response path cannot re-create the just-deleted id and re-issue it as the cookie. An out-of-tree `Session` implementation is cleared through its own `Clear()`, which latches only if that implementation makes it; an application whose `Session` does not latch must therefore not write to the object it rotated away.

See [`package/SESSION.md`](./package/SESSION.md) for what a rotation has to guarantee.

### Session: `RegenerateSession` returns a failed id probe instead of panicking

**What changed.** [`Manager.RegenerateSession`](../session/manager.go) returns a storage failure met while probing the fresh id as an error naming the door, with `sessionRef` and the failure as its cause, where it panicked with the raw failure. The fresh id is minted before the previous entry is removed, so the session in use stays intact. `NewSession`, which has no error return, still panics on the same failure.

**Symptom.** A storage outage during a rotation surfaces as the error `RegenerateSession` (and `http.RegenerateRequestSession`) returns, not as a panic a recovery caught.

**Remedy.** Check the error before publishing the rotated session, and keep the request on its current session when it fails; a `recover` around the call no longer sees this failure.

### Configuration: the four http settings added after v3.13.0 sit on `ExtendedHttpConfiguration`

**What changed.** [`config/contract.ExtendedHttpConfiguration`](../config/contract/http_extended.go) declares the four http settings this major added, and the framework's own configuration implements it, reading each from its key:

- `StaticExcludedPaths() []string` — `MELODY_STATIC_EXCLUDED_PATHS` (`kernel.static.excluded_paths`), the path prefixes the built-in file server declines before it looks at the disk, a comma-separated list empty by default. Since the built-in file server sits outermost in the pipeline, excluding a prefix is how an application takes a part of the url back — to put authentication in front of a directory, or to serve it from a root of its own.
- `SessionTtl() time.Duration` — `MELODY_HTTP_SESSION_TTL` (`kernel.http.session_ttl`), how long a stored session stays valid; zero, the default, means no expiry, and a positive value below one second fails the boot.
- `SessionTombstoneRetention() time.Duration` — `MELODY_HTTP_SESSION_TOMBSTONE_RETENTION` (`kernel.http.session_tombstone_retention`), how long a deleted session id keeps refusing a write-back, five minutes by default; zero and negative fail the boot, because a window that refuses nothing is not a shorter window but a disarmed logout defence.
- `ShutdownTimeout() time.Duration` — `MELODY_HTTP_SHUTDOWN_TIMEOUT` (`kernel.http.shutdown_timeout`), see the shutdown section below.

[`config/contract.HttpConfiguration`](../config/contract/http.go) is the interface v3.13.0 released.

**Symptom.** None at compile time: a type of your own implementing `config/contract.HttpConfiguration` — a test double, or a configuration assembled in code rather than from `.env` artifacts — keeps compiling, and the application reads it with the defaults: no excluded path, `config.DefaultSessionTtl`, `config.DefaultSessionTombstoneRetention` and `config.DefaultHttpShutdownTimeout`.

**Remedy.** To set any of the four from such a configuration, implement `ExtendedHttpConfiguration` as well. Return a copy of the excluded paths rather than the field itself: the configuration is read on every request while the caller is free to keep the slice it was handed.

```go
func (instance *CustomHttpConfiguration) StaticExcludedPaths() []string {
    return append([]string{}, instance.staticExcludedPaths...)
}
```

### Routing: a non-final optional parameter without a default is refused at registration

**What changed.** An omitted optional parameter is dropped wherever it sits in the pattern, while a match only ever ends early at the tail. A pattern such as `/blog/:locale?/posts` therefore let [`UrlGenerator.GeneratePath`](../http/url_generator.go) mint `/blog/posts`, a path this very router answered with `404`. Such a pattern is now refused at the definition site by [`rejectNonTrailingOptionalParameter`](../http/router.go). A mid-pattern optional that carries a **non-empty default** is still accepted, because the default is always substituted and the segment is therefore never dropped.

**Symptom.** The application no longer boots. Registration panics with `optional route parameter must be the last pattern segment unless it has a default`, and the exception context names the offending `pattern` and `parameterName`.

**Remedy.** One of three, depending on what the route meant:

```go
/* refused at registration: the optional parameter is not the last segment and carries no default */
router.Handle(nethttp.MethodGet, "/blog/:locale?/posts", blogHandler)

/* accepted: the optional parameter is the last segment */
router.Handle(nethttp.MethodGet, "/blog/posts/:locale?", blogHandler)

/* accepted: a mid-pattern optional whose non-empty default is always substituted */
router.HandleWithOptions(
    "/blog/:locale?/posts",
    blogHandler,
    http.NewRouteOptions(
        "blog.posts.localized",
        []string{nethttp.MethodGet},
        "",
        nil,
        nil,
        map[string]string{"locale": "en"},
        nil,
        0,
        nil,
    ),
)

/* accepted: the long and the short pattern registered as two routes */
router.HandleNamed("blog.posts", nethttp.MethodGet, "/blog/posts", blogHandler)
router.HandleNamed("blog.posts.locale", nethttp.MethodGet, "/blog/:locale/posts", blogHandler)
```

An empty default does not lift the refusal: it would emit an empty segment, which no longer satisfies a parameter.

### Routing: a non-empty route default fills in for a parameter supplied empty

**What changed.** [`UrlGenerator.GeneratePath`](../http/url_generator.go) substitutes a non-empty route default for a parameter supplied with an **empty** value, not only for an absent one. A non-trailing optional segment is admitted at registration precisely because its default keeps the segment present, but generating `/:locale?/list/:page` with `{"locale": "", "page": "2"}` dropped it and produced `/list/2` — which this router answers with a `404`, the generator and the matcher disagreeing on the one class of pattern the registration guard newly admits.

**Symptom.** A call that passed an empty string for a parameter that has a non-empty default now gets the default in the path instead of an omitted segment: `/en/list/2` where it used to be `/list/2`. A **required** parameter supplied empty is likewise filled from a non-empty default instead of failing with `route parameter may not be empty`.

**Remedy.** Nothing, in the normal case — the natural caller passes the current locale, which is sometimes `""`, and now gets a path the router actually serves. A caller that relied on an empty value dropping the segment cannot get it back by omitting the parameter: an absent parameter takes the route default as well. For a **trailing** optional, give the route no default (or an empty one), which leaves the old behaviour — the segment is dropped whether the value is empty or absent, and a required parameter supplied empty is still refused. A **non-trailing** optional is admitted at registration only with a non-empty default, so it always generates its segment; declare the path without that segment as a route of its own and generate from it.

### Routing: an empty single-segment wildcard takes its default or fails

**What changed.** `UrlGenerator.GeneratePath` treats a single-segment `*name` wildcard as it treats a `:name` parameter: a value supplied empty takes a non-empty route default, and with none left the generation fails with `wildcard parameter may not be empty`, where the empty value was emitted as an empty segment, a `//` url the kernel refuses before it routes.

**Symptom.** Generating a path for a `*name` route with an empty value returns that error, or the default in the path, where it returned a url the router never served.

**Remedy.** Supply a non-empty segment for the wildcard, give the route a non-empty default for it, or handle the generation error.

### Middleware: equal-priority middlewares run in registration order

**What changed.** [`orderDefinitions`](../http/middleware/pipeline/builder.go) breaks a priority tie on the registration rank instead of on the definition's generated name. The generated name carries the registration counter as decimal text, so a lexicographic tie-break read it as `1, 10, 11, 2` and sorted every factory-provided middleware ahead of every directly registered one. Explicit priorities and `before`/`after` edges decide the order exactly as before.

**Symptom.** The pipeline nests differently. A middleware that used to run outside another may now run inside it, and the reverse. The visible case is a cors middleware registered before an authentication factory at the same priority: it used to end up **inside** the factory, so a preflight was answered `401` with no `Access-Control-Allow-Origin`; it now runs outside it, as the registration order asked.

**Remedy.** If the old nesting was load-bearing, say so explicitly rather than leaning on registration order. A lower priority runs further out:

```go
func (instance *ExampleHttpMiddlewareModule) RegisterHttpMiddlewares(
    kernelInstance kernelcontract.Kernel,
    registrar applicationcontract.HttpMiddlewareRegistrar,
) {
    /* a lower priority runs further out, so cors wraps authentication whatever order the two are registered in */
    registrar.UseWithPriority(-100, cors.DefaultMiddleware())
    registrar.UseWithPriority(0, authenticationMiddleware())
}
```

`before`/`after` edges live on [`pipeline.NewHttpMiddlewareDefinition`](../http/middleware/pipeline/definition.go) for a pipeline assembled directly through [`pipeline.NewBuilder`](../http/middleware/pipeline/builder.go); the module registrar exposes priority. [`(*HttpMiddleware).LastBuildReport`](../application/http_middleware.go) reports the order a serving process actually built; `debug:middleware` lists the pipeline through its own description pass, leaving that report alone.

### Object storage: `awss3` `Put` enforces the declared size

**What changed.** [`Storage.Put`](../../integrations/awss3/v3/storage.go) proves the body against the `size` it was given *before* anything can be committed at the key, and never holds more than 16 MiB in memory doing it. It previously uploaded first and probed the caller's reader afterwards.

**Symptom.** A call that declared a size **shorter** than the body used to report success and leave a truncated object at the key; it now fails with `storage object size does not match the declared size`, naming the key and the declared size, and nothing reaches the key.

Which byte the failure happens at depends on the body:

- A seekable body (`*bytes.Reader`, `*strings.Reader`, `multipart.File`, `*os.File`) is measured in place, so the call fails before a single request is issued.
- A body that cannot seek and is declared at or below 16 MiB is drained and validated in full first, so it also fails before the bucket is touched.
- A body that cannot seek and is declared **above** 16 MiB is checked as MinIO consumes it, so the failure lands partway through the upload: the reader stops one byte short of the declared length, MinIO's multipart upload is aborted, and nothing is visible at the key.

**Remedy.** Declare the real size, or pass `-1` for a stream of unknown length, which is uploaded unchecked:

```go
/* the declared size is enforced, so declare what the body really holds */
putErr := objectStorage.Put(
    runtimeInstance,
    "invoice/2026-07.pdf",
    bytes.NewReader(document),
    int64(len(document)),
    storagecontract.PutOptions{ContentType: "application/pdf"},
)
if nil != putErr {
    return putErr
}

/* a stream of unknown length declares -1 and is uploaded unchecked */
return objectStorage.Put(
    runtimeInstance,
    "upload/report.csv",
    body.Body,
    -1,
    storagecontract.PutOptions{ContentType: "text/csv"},
)
```

A correct size, a zero declared size, and a body **shorter** than its declared size all behave exactly as before. The same pass also stopped reading a legal `(0, nil)` read as the end of the body — which let an over-read go undetected and stored a silently truncated object — and bounds consecutive empty reads while honouring the runtime context, so a stalled body or a client that walked away fails the put instead of pinning a core and an upload.

### Validation: a nil pointer embed is validated as "nothing was supplied"

**What changed.** [`dereferencedValidationStructValue`](../validation/validator.go) yields the zero embed for a nil pointer embed, so the constraints its promoted fields declare run against their zero values exactly as a value embed's already did.

**Symptom.** A request that mentioned no field of a `*T` embed is now rejected with the constraint errors the embed's tags declare. It used to pass: naming any sibling field made `encoding/json` allocate the embed and re-arm the constraints, so a body of `{"status":"open"}` on a request whose `*Audit` embed declares `ActorId` as `notBlank` was accepted and then dereferenced nil in the handler.

**Remedy.** Supply the fields, or stop declaring constraints on an embed the payload is allowed to omit. A promoted field shadowed by an outer field of the same JSON name stays unvalidated, so the `encoding/json` dominance rules are unchanged.

### Validation: nesting past the depth cap is a validation error when the subtree could carry a tag

**What changed.** Exceeding the nesting-depth cap is reported as [`ErrorNestingDepthExceeded`](../validation/const.go) (`nestingDepthExceeded`) when the truncated subtree could actually carry a `validate` tag, and passes silently when it could not. The walk previously returned an empty error list past the cap, which `Validate` converted to `nil`, so nesting a payload one level deeper than the cap bypassed every constraint in it. The reachability check follows pointers, slices, arrays and map elements and is memoized per type; the cap value is unchanged.

**Symptom.** A deeply nested payload that used to validate now fails with a `nestingDepthExceeded` error naming the field. Tag-free free-form client JSON — a `map[string]any` metadata field, for example — is still accepted at any depth.

**Remedy.** Flatten the request type, or keep the deep part of the payload tag-free so nothing below the cap declares a constraint.

### Validation: a parameterized constraint is constructed once and shared

**What changed.** The parsed `validate` tag and the constraint a parameterized rule resolves to are memoized instead of being rebuilt for every value the validator reaches — a `regex` tag recompiled its pattern once per element. The parse cache is keyed on the tag string, the constraint cache on the rule name and its parameters, and the constraint cache is per-validator, so custom constraints registered under the same name in different validators stay separate.

**Symptom.** A custom [`contract.ParameterizedConstraint`](../validation/contract/constraint.go) whose `WithParams` result carried per-value state, or was not safe for concurrent use, now leaks that state between unrelated values and unrelated requests.

**Remedy.** Make the constraint `WithParams` returns immutable and safe for concurrent use; do not retain the params map it was handed, and do not accumulate state in `Validate`. One instance is shared for the process lifetime across every request and goroutine that reaches the rule.

### HTTP kernel: `SetSessionCookiePolicy` keeps the `SameSite=Lax` default

**What changed.** [`resolveSessionCookieSameSite`](../http/router_utility.go) treats the zero `SameSite` as unset and falls back to `Lax`, the same way an empty `Path` falls back to `/`.

**Symptom.** A policy that named only `Path` or `Domain` used to emit no `SameSite` attribute at all; it now emits `SameSite=Lax`.

**Remedy.** None, unless the omission was deliberate — `nethttp.SameSiteDefaultMode` remains the way to ask for no attribute on purpose.

A policy that asks for `SameSite=None` gets a `Secure` session cookie under `SessionCookieSecureFromScheme` whatever the request's scheme, since every current browser drops a `None` cookie that is not `Secure`. Over plain http the browser refuses that cookie, so a development setup served without TLS uses `SameSite=Lax`, the default, or `Strict`, and keeps `None` for https. `SessionCookieSecureNever` is still written as asked, and browsers drop a `None` cookie it leaves unsecured.

### HTTP kernel: the session saved is the one published on the request

**What changed.** [`republishedSession`](../http/router_utility.go) reads `RequestAttributeSession` at the moment the response is written, preferring the session a handler published over the one the kernel captured before routing.

**Symptom.** Replacing that attribute in a handler now takes effect: the published session is what gets stored and what the `Set-Cookie` advertises. It used to be discarded.

**Remedy.** None for a handler that wanted that. A handler that put something else under `RequestAttributeSession` as scratch space must stop — the constant is framework-owned and the response path acts on it.

### HTTP: `JsonHandler` rejects a literal `null` body

**What changed.** [`JsonHandler`](../http/typed_handler.go) answers `400` for a literal `null` request body when its request type is a kind a JSON `null` leaves nil — a pointer, a map, a slice, an interface, a channel or a function. The four-byte body decoded without error and left the value nil, the validator took its nil-pointer early return and reported every constraint satisfied, and the handler then dereferenced nil.

**Symptom.** That request is now a client error instead of a `500`.

**Remedy.** None. A struct value instantiation and a `{}` body were never affected, and a caller-supplied [`WithJsonHandlerErrorResponder`](../http/typed_handler.go) still shapes the response.

### HTTP client: `MaxIdleConnsPerHost` is set on the transport

**What changed.** [`TransportConfig.MaxIdleConnsPerHost`](../httpclient/transport_config.go) is exposed and defaults to `MaxIdleConns` (100); a positive `MaxIdleConns` is copied to the host unless the host is set itself, and a non-positive value of either is not set, as for every `TransportConfig` field. It was never set, so `net/http` fell back to `DefaultMaxIdleConnsPerHost` (2) and the configured `MaxIdleConns: 100` was inert.

**Symptom.** Connection reuse against a single host now scales with `MaxIdleConns` instead of stopping at two. Idle sockets to one upstream are held rather than closed, so the process keeps more open file descriptors and the upstream sees more long-lived connections. The old behaviour exhausted the ephemeral port range under a burst — every connection past the second closed straight into `TIME_WAIT` — and reported `connect: cannot assign requested address` as `"request failed"`.

**Remedy.** Nothing, in the normal case. A caller who relied on the two-connection ceiling, or whose upstream caps connections per client, sets `MaxIdleConnsPerHost` explicitly.

### CLI: JSON mode writes the document and nothing else

**What changed.** In JSON mode the ansi start/finish banner that [`cli.Register`](../cli/command.go) wraps around every registered command is suppressed, and `--format=json` implies `--no-color` through [`NormalizeOption`](../cli/output/option_parser.go).

**Symptom.** `jq` and `json.Unmarshal` now consume `debug:*` output directly instead of failing on the first byte. A consumer that scraped the banner off stdout finds it gone.

**Remedy.** Read the envelope. `meta` already reports the command, its arguments, the start time and the duration, and `error` reports the final status.

### CLI: a command whose envelope reports an error exits non-zero

**What changed.** [`output.Render`](../cli/output/renderer.go) returns an exit-coded error after writing the envelope. A registered service that errors or panics while being constructed is reported as `debug.buildFailed` rather than `debug.notFound`.

**Symptom.** A command that reported an error in its payload while exiting `0` now exits `1`. `debug:container <name>` fails when the service cannot be resolved instead of printing `[success]`.

**Remedy.** Nothing to change in the framework. A wrapper script that treated a zero exit as success was reading a status that was never true; a deployment gate such as `app debug:container app.repository.order || exit 1` now works as written. A command of your own that renders a non-nil `Envelope.Error` deliberately and still wants a zero exit must not put the failure in the envelope.

### CLI: `--format` and `--order` reject an unrecognised value

**What changed.** Both flags carry a validator ([`StandardFlags`](../cli/output/standard_flag.go)), so `--format=JSON`, `--format=yaml` and `--order=ascending` fail during flag parsing with a message naming the accepted values, matching how `--limit=abc` already behaved.

**Symptom.** A script passing an unsupported value now fails with a non-zero exit instead of quietly receiving the human table.

**Remedy.** Pass `table`, `json` or `json-pretty`, and `asc` or `desc`. Omitting either flag still defaults to `table` and `asc`.

### CLI: `--limit`, `--offset` and `--order` are applied to the rendered items

**What changed.** `debug:router`, `debug:events`, `debug:parameters`, `debug:middleware` and `debug:container` apply the window through [`output.WindowItems`](../cli/output/list_payload.go) and the order through [`output.ApplySortOrder`](../cli/output/list_payload.go), reversal running before the window so a descending window returns the end of the list. `total` continues to report the unwindowed count.

**Symptom.** An invocation already passing `--limit` or `--offset` received the full list and now receives a window; with `--verbose`, `debug:events` also narrows its listeners block to the windowed events. `--order=desc` was accepted and ignored before, so an invocation that passed it now gets different output.

**Remedy.** Nothing for a client that paged with `offset += limit` — it now walks each item exactly once instead of re-reading the whole list on every page. A consumer that passed `--limit` while expecting everything must drop the flag.

### Distributed lock: the callback is told to stop a quarter of the ttl before the lease lapses

**What changed.** [`RunExclusive`](../lock/run_exclusive.go) and [`LeaderGate`](../lock/leader_gate.go) demote on the lease's demotion instant, half a renewal cadence — a quarter of the ttl at the default cadence — before the lease last written lapses, if no renewal has landed by then. A timer arms it whatever the store is doing — each renewal runs on a goroutine of its own, so one that ignores its context cannot hold it back — every renewal is bounded to it, and a failed renewal is retried once, halfway to it. A renewal that hung until its whole-cadence deadline or a store that failed at once used to demote at the lapse itself — the instant a contender could acquire — so the callback and the new holder overlapped.

**Symptom.** A renewal that answers after the demotion instant no longer saves the lease: the callback's runtime is cancelled and `RunExclusive` returns `exclusive run lost the lock lease while running`, where a renewal landing anywhere inside the lease used to keep it. With a 30-second ttl the renewal issued at 15 seconds has until 22.5 seconds to land.

**Remedy.** None where the store answers renewals within a quarter of the ttl. A store that is regularly slower needs a longer ttl, which widens every window proportionally; for a `LeaderGate`, a denser `RefreshInterval` also narrows the demotion margin, since the margin is half the cadence. Session mode (a non-positive ttl) is unchanged.

### Distributed lock: `LeaderGate.OnElected` receives a term-scoped runtime

**What changed.** [`LeaderGate`](../lock/leader_gate.go) starts renewing its lease **before** `OnElected` runs, and hands the hook a runtime whose context is cancelled when the lease is lost. Nothing renewed the lease while the hook ran, so a hook slower than the ttl let the lease lapse: another replica acquired it, both reported leadership, and the incumbent never demoted, because demotion only follows a failed renewal — which could not happen while the hook held the campaign loop.

**Symptom.** Leader-only work started inside `OnElected` that respects its context now stops when the lease is lost, instead of running alongside the new holder. The runtime the hook receives is no longer the run runtime, so its context ends at the end of the term rather than at the end of the process.

**Remedy.** If the hook needs a context that outlives the term — a cleanup that must finish whatever happens to the leadership — derive it from the run runtime captured outside the hook rather than from the one the hook is handed. Work that is only correct while this replica is leader should keep using the hook's runtime, which is the point of the change.

### Message bus: `melody:messagebus:consume` separates the signal from the handler lifetime

**What changed.** [`ConsumeCommand`](../messagebus/consume_command.go) runs the delivery pull and the handlers on two contexts. The shutdown signal stops the pull; in-flight handlers and their `Ack`/`Nack` keep a live context for the whole [`WithShutdownGrace`](../messagebus/consume_command.go) window (30 seconds by default), and the grace expiring is what cancels them.

**Symptom.** A handler that respects its context is no longer cancelled the instant the signal arrives; it is cancelled when the grace expires. One shared context meant the grace protected nothing, and the acknowledgement ran on the cancelled context too — so any transport honouring the runtime context on publish failed the `Ack` of a message whose side effects had already committed, the broker redelivered it on every deploy, and a failed `Nack` dropped the `RedeliveryStamp` increment so `MaxRetries` never converged.

**Remedy.** Size the grace to the slowest handler with `WithShutdownGrace`, and make sure a handler that must not be interrupted mid-write finishes inside it. A handler that relied on being killed at the signal now runs to completion or to the grace deadline.

### Websocket: a zero `IdleTimeout` is refused at construction

**What changed.** [`websocket.NewStreamHandler`](../../integrations/websocket/v3/handler.go) panics when `Options.IdleTimeout` is not positive, rather than treating the zero value as "no keepalive". Nothing else in the stack can reap a peer that goes away without a fin: `coderwebsocket.Accept` hijacks the connection, so `http.Server`'s read and write timeouts stop applying to it; the read loop then blocks in `Read` with no deadline of its own; and a write into a half-open socket keeps succeeding for as long as the send buffer has room, so a broadcast is no liveness signal either. The keepalive ping is the only remaining evidence, which makes its interval a required decision rather than a tunable with an off position. Left at zero, connections opened and abandoned each cost a descriptor, a hub subscription and three goroutines for the life of the process.

**Symptom.** An application whose websocket options never named an `IdleTimeout` no longer starts. The construction panics with `websocket options require a positive IdleTimeout: ...`, and the exception context carries the `idleTimeout` it was given. Through [`websocket.NewModule`](../../integrations/websocket/v3/module.go) the handler is built while routes are registered, so the failure surfaces at boot rather than on the first upgrade request — deliberately, the way the framework reports every other unusable configuration.

**Remedy.** Name the interval at which a silent peer should be pinged. `30s` suits a browser client, which answers the ping inside its protocol stack where the page's JavaScript never sees it, so a receive-only client stays connected:

```go
websocket.NewModule(websocket.ModuleConfig{
    Hub:  hub,
    Path: "/ws",
    Options: websocket.Options{
        TopicResolver: topicResolver,
        WriteTimeout:  10 * time.Second,
        IdleTimeout:   30 * time.Second,
    },
})
```

The module supplies no default of its own on purpose: the only thing that reaps a vanished peer should be chosen by the application rather than inherited silently.

### Other integration modules

- **`bunorm` deterministic encryption.** `melody:encrypt:database --mode=encrypt --deterministic` ([`encrypt_database_command.go`](../../integrations/bunorm/v3/encrypt/encrypt_database_command.go)) now rewrites a column that was already bulk-encrypted with random nonces into its deterministic form, keeping the key each value already carries ([`migrate.go`](../../integrations/bunorm/v3/encrypt/migrate.go)). Every such value previously authenticated under a live key and was passed through untouched, so the command reported success while converting nothing and every [`CiphertextCandidates`](../../integrations/bunorm/v3/encrypt/cipher.go) equality lookup on that column returned zero rows. *Symptom:* a deterministic run over an already-encrypted column now writes rows where it used to write none. *Remedy:* none — it remains idempotent and never rotates keys, so `--mode=reencrypt --target-key=...` is still the only way to change a key.
- **`bunorm` audit change-sets.** [`audit.ChangeSet`](../../integrations/bunorm/v3/audit/change.go) always serialises an empty change-set as `[]` rather than the JSON literal `null`. *Symptom:* a trail consumer that special-cased `null` in the `changes` column sees `[]` instead. *Remedy:* drop the special case; `jsonb_array_length(changes::jsonb)` now reads `0` where it errored or read `1`.
- **`bunorm` encrypted columns and JSON.** The four encrypted column types ([`encrypted_string.go`](../../integrations/bunorm/v3/encrypt/encrypted_string.go)) gain an `UnmarshalJSON` that refuses the redaction placeholder `<redacted>`. Until now a JSON document rendered from a model — where `MarshalJSON` redacts — and decoded back into the model stored the placeholder as the column value, and the next write sealed `<redacted>` in place of the secret, silently. *Symptom:* decoding such a document now fails with a message that opens with `a redacted encrypted value cannot be decoded back into an encrypted column`, naming the column type in the context; a plaintext string still decodes as itself and a `null` leaves the value untouched. *Remedy:* do not post a redacted rendering back into the model — carry the secret separately, or read the stored value through the column and leave the field out of the document.
- **`bunorm` encrypted columns and numeric verbs.** The four encrypted column types ([`encrypted_string.go`](../../integrations/bunorm/v3/encrypt/encrypted_string.go)) implement `fmt.Formatter`, so the numeric verbs (`%d`, `%o`, `%b`, `%c`, `%U`) can no longer bypass the redaction and print the plaintext. `String`, `GoString`, `LogValue` and `MarshalJSON` already redacted, but a numeric verb reaches none of them and printed the underlying string through fmt's badverb form. *Symptom:* `fmt.Sprintf("%d", someEncryptedColumn)` now renders `<redacted>` instead of the plaintext. *Remedy:* none.
- **`bunorm` deterministic columns.** `EncryptDeterministic` and `EncryptDeterministicWithKeyId` ([`cipher.go`](../../integrations/bunorm/v3/encrypt/cipher.go)), and through them `EncryptedDeterministicString` and `EncryptedDeterministicStringFor[R]`, no longer pass a random-nonce seal through: it is re-sealed deterministically under the key id it already carries. *Symptom:* a deterministic column handed a value sealed by `Encrypt` (a value copied from a random column, or sealed before the column type changed) now stores a ciphertext `CiphertextCandidates` finds, where it used to store one the equality lookup could never match. *Remedy:* none; a deterministic seal, under any key still in the set, passes through as before and the random doors are unchanged.
- **`bunorm` all-zero encryption key.** `NewStaticKeyProvider` ([`key_provider.go`](../../integrations/bunorm/v3/encrypt/key_provider.go)) panics at construction on a key of 32 zero bytes, naming the key id, as it already did on a key of the wrong length. *Symptom:* a process whose key material was never generated — a zeroed buffer, an unset variable decoded and padded — refuses to boot instead of sealing every column under a key any reader can guess. *Remedy:* generate the key from `crypto/rand`; a key of any other content, however weak, is not judged.
- **`bunorm` async audit storage.** [`audit.AsyncStorage.Save`](../../integrations/bunorm/v3/audit/async_storage.go) returns an error wrapping `ErrAsyncStorageQueueFull` or `ErrAsyncStorageClosed` for an entry its queue could not take, where it answered `nil`; the entry is still dead-lettered, and the error names every refused entry under `refused` with its position in the call. *Symptom:* a request path that propagates the audit write's error fails when the queue is full or the storage is closing. *Remedy:* match the two sentinels with `errors.Is` and decide per call whether a lost audit record fails the request or is only journalled.
- **`bunorm` audit change presence.** A [`audit.Change`](../../integrations/bunorm/v3/audit/change.go) the tracker builds marshals each side by presence: a transition to a zero value renders it (`"new":false`, `"new":0`, `"new":""`), where `omitempty` left that side out and made it read like an insert or a delete. A `Change` built by hand keeps the old reading. *Symptom:* a consumer of the `changes` column that took an absent side for "no new value" now sees the zero. *Remedy:* read a present key as the value it carries and an absent key as no value recorded.
- **`bunorm` audit table name.** [`audit.BunStorage.Save`](../../integrations/bunorm/v3/audit/storage.go) refuses, as an error, a table name that is not a plain identifier, the empty name included, since the name reaches the insert as raw SQL; it used to substitute the default table for `""`. *Symptom:* a direct caller that passed `""` gets `audit table name is not a valid identifier` instead of a write to the default table. *Remedy:* pass `audit.DefaultTable`, or the name the registry hands out.
- **`bunorm` audited delete.** [`Tracker.Delete`](../../integrations/bunorm/v3/audit/track.go) records the identifier, the actor and the time, and no field values, unless the entity opts in with [`EntityOptions.CaptureDeleteBeforeImage`](../../integrations/bunorm/v3/audit/config.go), which loads and locks the row before removing it; a delete that matched no row is not recorded. *Symptom:* a delete entry carries no old values where it carried the fields of the model handed in, and a delete of an absent row leaves no entry. *Remedy:* set `CaptureDeleteBeforeImage: true` on every entity whose deleted contents must be recoverable from the trail; with it, deleting a row that is already gone is an error.
- **`bunorm` pgsql duplicate key.** [`pgsql.IsDuplicateKey`](../../integrations/bunorm/pgsql/v3/pgsql_error.go) answers on the typed SQLSTATE `23505` a PostgreSQL protocol error carries, read through the wrapping, instead of searching the error's text. *Symptom:* an error that carries no protocol error — a hand-written message containing "duplicate key", an error stringified across a process boundary — no longer matches. *Remedy:* keep the driver's error in the chain (`%w`, or an exception's cause) where the check has to see it.
- **`cron` busybox day fields.** The user-less crontab dialect ([`template_crontab.go`](../../integrations/cron/v3/template_crontab.go)) refuses, with `ErrBusyboxDivergentDaySchedule`, a day-of-month and day-of-week pair that busybox crond runs as a different schedule than vixie crond and the in-process runner. *Symptom:* `melody:cron:generate` fails under that dialect for an entry it used to render. *Remedy:* restate the pair so both daemons read it the same, usually by leaving one of the two day fields at `*`.
- **`cron` shutdown of a running job.** The runner's shutdown gives a running command the entry's `GracefulTimeout` (the runner default is five minutes) to unwind after cancelling its context, then abandons it with its scope closed and reports it at warning ([`runner_command.go`](../../integrations/cron/v3/runner_command.go)); it used to wait for it without a bound when the entry set no `Timeout`. *Symptom:* a job that ignores its cancelled context no longer holds `melody:cron:run` or `--once` open past that window. *Remedy:* have the command return when its context is cancelled, or set a `GracefulTimeout` sized for its unwinding.
- **`rueidis` call timeout.** Every round trip of the [`Locker`](../../integrations/rueidis/v3/lock.go), the [`NonceGuard`](../../integrations/rueidis/v3/nonce_guard.go), the [`RedisTokenStore`](../../integrations/rueidis/v3/token_store.go) and the server-sent event backplane is bounded by a call timeout of one second by default, capping the caller's context; reads used to run unbounded and writes until the connection's write timeout. *Symptom:* a call a slow store used to answer in more than a second is refused with the deadline in the error's chain, and the context-less token store doors panic with it. *Remedy:* size the bound with `WithLockerCallTimeout`, `WithNonceGuardCallTimeout`, `WithTokenStoreCallTimeout` or `WithServerSentEventBackplaneCallTimeout`.
- **`amqp` backplane call timeout.** Each stretch of a server-sent event `Publish` over amqp, the wait for its turn and the write, is bounded by [`ServerSentEventBackplaneConfig.CallTimeout`](../../integrations/amqp/v3/server_sent_event_backplane.go), one second by default. *Symptom:* a broadcast a slow broker used to take in more than a second fails, and a write that outlives the timeout cuts an owned connection, which is redialed on the next publish. *Remedy:* set `CallTimeout` to the budget a broadcast may take.
- **`amqp` delay buckets.** The transport refuses at construction a delay bucket below one millisecond or beyond the 32-bit millisecond wire limit ([`transport.go`](../../integrations/amqp/v3/transport.go)), as it already refused a descending pair. *Symptom:* a boot declaring such a bucket panics with `amqp transport delay buckets must be between 1ms and the 32-bit millisecond wire limit`. *Remedy:* keep every bucket inside that range; a longer delay is not one the broker can hold.
- **`opentelemetry` nil middleware.** [`module.go`](../../integrations/opentelemetry/v3/module.go) refuses at boot a nil entry in `ModuleConfig.Middlewares` or `ModuleConfig.HandlerDecorators`, which it used to skip. *Symptom:* the boot panics with `opentelemetry module received a nil middleware` or `… a nil handler decorator`, typically over a constructor whose error was discarded. *Remedy:* check the constructor's error and pass only what it built.
- **`awss3` empty credential.** [`NewClient`](../../integrations/awss3/v3/provider.go) refuses an empty access key or secret key, which minio read as a request for anonymous access. *Symptom:* a boot whose credential variable is unset fails with `object storage credentials are incomplete`, where it used to start anonymously, serve reads off a public bucket and fail every write. *Remedy:* set both credentials; an application that means anonymous access builds the minio client itself.
- **`websocket` module configuration.** The [`websocket`](../../integrations/websocket/v3/module.go) module refuses, when it registers its route at boot, an empty `Path`, and `NewStreamHandler` refuses a nil `Hub` at the same moment; both used to register no route. *Symptom:* the boot panics naming the missing value, where it used to start with the stream endpoint answering 404. *Remedy:* configure the hub and the path, or do not register the module.
- **`websocket` empty topic.** A `TopicResolver` that answers an empty topic has the connection refused before the upgrade ([`handler.go`](../../integrations/websocket/v3/handler.go)); it used to be subscribed to a topic every such connection shared. *Symptom:* a client whose topic could not be extracted is refused instead of receiving the broadcasts of every other such client. *Remedy:* have the resolver answer a topic for every connection it accepts.
- **`websocket` keepalive.** A received pong refreshes the connection's liveness mark, and a keepalive ping that could not be written because a data frame was in flight is no longer read as a dead peer ([`handler.go`](../../integrations/websocket/v3/handler.go)). *Symptom:* a configuration with `IdleTimeout` below `WriteTimeout` no longer turns transient write contention into a disconnect — a frame in flight excuses a timed-out ping until one interval past the configured write timeout. *Remedy:* none; a receive-only client bridged onto a broadcast hub stops being disconnected for never sending a data frame.
- **`outbox` relay lease.** The distributed lease is released on a context detached from the run and bounded by five seconds, and a release failure is logged rather than discarded ([`relay.go`](../../integrations/outbox/v3/relay.go)). *Symptom:* a graceful restart no longer stalls outbox delivery for a whole `LockTtl`. *Remedy:* none.
- **`outbox` lease lost mid-batch.** A lease refresh that fails no longer ends `Relay.RunOnce` at that row ([`relay.go`](../../integrations/outbox/v3/relay.go)): the claimed rows are fenced by their claim token and invisible to the new holder, so the batch is drained to its end under its claim tokens, the refresh is not tried again, and the failure is reported once the batch is done. *Symptom:* a relay that lost its lease used to leave every unreached row of the batch claimed and invisible to every replica for the whole `VisibilityTimeout`; it now finishes the batch, and the `melody:outbox:relay` loop logs the refresh failure and backs off after it. *Remedy:* none; a caller of `RunOnce` that matched the refresh error by identity reads it through `errors.Is` now, since it is wrapped with the lock name.
- **`outbox` panics in the codec or the transport.** A panic raised by `MessageCodec.Decode` or `Transport.Send` is contained per row ([`relay.go`](../../integrations/outbox/v3/relay.go)) and charged as the failure the collaborator would have returned — a decode panic dead-letters the row, a send panic takes the retry path — with the panic in `last_error` under a `panic: ` prefix and an `outbox delivery panicked` record in the log naming the row and the phase. *Symptom:* a relay process that died at one row on every claim, until the crash-poison cap dead-lettered it, now resolves that row and goes on. *Remedy:* none; a supervisor that relied on the crash to notice a poison row reads the log record or the `dead` rows instead.
- **`outbox` a failed send ends the batch.** [`Relay.RunOnce`](../../integrations/outbox/v3/relay.go) stops at the first failed send: that row alone is charged an attempt, and the rows the batch had not reached go back to pending uncharged, available again when the failed row is tried again, with a `last_error` naming the row that held them; a failed send the transport returned as an error writes an `outbox message send failed` ERROR record once the row's resolution is written, a contained send panic keeping its own record. *Symptom:* a broker outage no longer dead-letters every claimed message after about 66 minutes at the default settings; it charges the first row of each claimed batch alone, one dead-letter per batch per ~66 minutes, and every poll that finds rows enqueued during the outage claims a batch of its own; once the broker is back the held rows wait out that row's current backoff, at most `MaxBackoff`, and a message the broker refuses holds the rows behind it for its own
  backoff each time it is due. A dashboard of `last_error` sees the `held behind outbox row N` text on rows that were never tried. *Remedy:* none; a broker that refuses a message for good dead-letters it at `MaxAttempts`, as before.
- **`outbox` store claim limit.** `Store.ClaimDueMessages` ([`store.go`](../../integrations/outbox/v3/store.go)) refuses a non-positive limit by name and caps a limit above 100000 to it. *Symptom:* a direct caller of the store that passed zero, a negative or a value past the int32 range used to claim the whole table in one transaction — bun writes no `LIMIT` clause for such a value; it now gets an error carrying the limit, or a capped claim. *Remedy:* pass a positive limit.
- **`opentelemetry` metrics status.** [`metrics_middleware.go`](../../integrations/opentelemetry/v3/metrics_middleware.go) records a handler error at the client-facing status the kernel derives from it — a `404`/`403` carried as an `HttpException` graphs at its own status — instead of always `500`, and [`tracing_middleware.go`](../../integrations/opentelemetry/v3/tracing_middleware.go) sets that status on the span rather than omitting it on an errored request. *Symptom:* a route whose normal contract is a 4xx no longer reads as 100% 5xx under `http.server.request.*`, and spans for handled 4xx now carry `http.response.status_code`. *Remedy:* a dashboard or alert that treated every errored request as a server error is now more precise; only a non-http error or a 5xx exception counts as `500`.
- **`bunorm` provider logger.** [`manager_registry.go`](../../integrations/bunorm/v3/manager_registry.go) hands `Provider.Open` the registry's own logger, which carries the application's logger and forwards its level threshold, instead of the application's logger itself. *Symptom:* a custom provider that type-asserted the logger it receives to the application's concrete logger type no longer matches. *Remedy:* use the logger through `loggingcontract.Logger`; a provider that needs its own logger takes it at construction rather than asserting it out of `Open`.
- **`opentelemetry` committed status.** [`metrics_middleware.go`](../../integrations/opentelemetry/v3/metrics_middleware.go) and [`tracing_middleware.go`](../../integrations/opentelemetry/v3/tracing_middleware.go) record a status the handler already committed to the writer over a response or an error it returns afterwards, and the span reads the status a handler writes directly. *Symptom:* a handler that wrote `202` and then returned a `500` response or an error graphs and traces as `202`, not `500`; the span of such a request is no longer marked in error, while the error stays recorded as its exception event; a streaming, proxy or upgrade handler's span now carries `http.response.status_code`; and a handler returning both a response and an error is traced at the error's status. *Remedy:* none needed for dashboards that read the client's status; an alert that counted a failure after a committed success as a `5xx` reads the span's exception events instead.
- **`opentelemetry` and `awss3` credential redaction.** `otlp.Config` ([`tracer_provider.go`](../../integrations/opentelemetry/v3/otlp/tracer_provider.go)) and `awss3.Config` ([`provider.go`](../../integrations/awss3/v3/provider.go)) gain `String` and `Format` methods that redact their credential-bearing fields — `Headers`, and `AccessKey`/`SecretKey` — on every `fmt` verb, mirroring the `encrypt` key provider. *Symptom:* a log or error context that formatted one of these configs printed the collector token or the storage keys in the clear and now prints a redacted rendering with the safe fields intact. *Remedy:* none; if a tool parsed the old raw `%v` of these structs, read the fields directly instead.
- **`websocket` shut-down hub.** [`handler.go`](../../integrations/websocket/v3/handler.go) refuses a connection against a hub that has already shut down before the upgrade, reading the new `ServerSentEventHub.IsClosed`, instead of upgrading it to a `101` and closing it instantly with only a generic "read loop ended" debug line. *Symptom:* a client connecting during the shutdown drain gets a refusal rather than an established-then-vanished stream, and the refusal is recorded. *Remedy:* none.
- **`messagebus` in-memory transport close.** `InMemoryTransport.Close` ([`transport_in_memory.go`](../messagebus/transport_in_memory.go)) now closes the delivery channel `Receive` handed out, so a consumer ranging over it sees the end of stream; it previously closed only its internal signal and left the channel open forever. *Symptom:* a userland consumer that ranged `Receive()` without its own context cancellation, and so blocked on `Close`, now ends cleanly. *Remedy:* none; sends are serialised against the close, so no send lands on a closed channel.
- **`messagebus` route transport.** `RouteType` ([`routing.go`](../messagebus/routing.go)) refuses a nil or typed-nil transport at registration instead of dereferencing it on the dispatch path. *Symptom:* a mis-wired route now fails at registration, in the framed form `RegisterTransports` uses, rather than panicking on the first message its type routes. *Remedy:* register a non-nil transport for every routed type.

### Wiring: the generator refuses what it used to drop silently

**What changed.** `melody:wiring:generate` fails, naming the site, on the inputs it used to read as "nothing": an unknown `//melody:` directive (a mistyped `scoped` demoted a request-lifetime service to a never-closed singleton; a mistyped `ignore` registered the constructor it acknowledged), a `//melody:bind` assignment without the equals sign or with an empty half (the override beside the constructor silently fell back to a broader bind), a malformed exclude pattern (`path.Match`'s `ErrBadPattern` was read as "does not match", so the exclusion excluded nothing), an empty import path or directory on a package binding (an empty directory scanned the whole project tree as one package), and two constructors that would register the same container key (the generated file panicked at first boot while the generation had reported success). `//melody:ignore` now accepts a trailing reason, which is the spelling the refusal of unknown directives makes mandatory to honour, and a directive written
with a blank after its slashes, `// melody:ignore`, is refused naming the line and the spelling it expected, where it was read as a plain comment and the constructor it meant to acknowledge was registered. An exclude that matched no constructor is reported like an unused bind, `--strict` fails on it, and a strict refusal carries every violation — binds, excludes, skipped constructors — in one error instead of the first found.

**Symptom.** A generation that used to succeed over a tree carrying any of these now fails with an error naming the file and line, and a `--strict` pipeline with a dead exclude goes red. `wiring.Scan` keeps its released signature; `wiring.ScanWithBuildTags` takes the build tags `--tags` names.

**Remedy.** Correct the named site: fix the directive spelling or drop the blank after its slashes, add the equals sign, terminate the character class, split the two constructors or route one through `//melody:ignore`. Every refusal is a defect the generated file would otherwise carry into boot — none of them is a new rule about correct input.

### Wiring and openapi: the `--out` contract hardens, and the openapi anchor moves

**What changed.** Both generate commands write through a temp file and a rename, so an interrupted write leaves the previous artifact intact instead of a torn one; both refuse to replace a file that is not theirs — wiring by the `DO NOT EDIT` marker, openapi by the target not holding a JSON document; wiring refuses an `--out` inside a scanned package directory, which its own documentation always forbade; and a relative `--out` on `melody:openapi:generate` and `melody:routes:manifest` is now anchored at the project directory, exactly as the wiring command has always anchored its own — the manifest command also writes through a temp file and a rename and refuses a target that is not one valid JSON document, a file that merely opens with a brace included — with the parent directories created on the way.

**Symptom.** `melody:openapi:generate --out openapi.json` run from a working directory other than the project root — a systemd unit, a Makefile in a subdirectory — now writes into the project instead of into that directory; a pipeline that relied on the old CWD anchoring reads the file from the wrong place. A mistyped `--out` pointing at a hand-written file fails instead of destroying it.

**Remedy.** Pass an absolute `--out` to pin any other destination; delete a foreign file deliberately if its path really is the intended output. Nothing changes for the documented invocations run from the project root.

### Openapi: the document's shape becomes faithful to the router, and stable

**What changed.** A route registered with no method list — which the router answers on every verb — is documented on all eight path item verbs instead of as an operation-less `{}`; a verb the format cannot model (`PURGE`) is named in the path item's new `description` instead of vanishing; a catch-all pattern stops the documented path at the catch-all segment, because the router discards everything after it; converging routes no longer overwrite each other's operations (the route the router would serve wins: the higher priority first, then the earlier registration); and response types are visited in status order, so component names and every `$ref` to them stop depending on map iteration and the generated file is byte-stable across runs.

**Symptom.** A committed `openapi.json` regenerated after this change may differ once — method-less routes gain operations, catch-all paths shorten, colliding component names settle onto the lower status — and then stays byte-identical run over run, which is the property the diff-based pipelines were missing.

**Remedy.** Regenerate the committed document once and review the diff; it is the document moving onto what the router actually serves. Declare explicit method lists on routes that should not advertise all eight verbs.

### Configuration: the shared parsers refuse the values that used to disarm a guard

**What changed.** Three shapes that used to pass through the typed accessors are now refused. A bare integer read as a duration — `RegisterRuntime("ttl", 30)` followed by `Parameter.Duration()` — was interpreted as nanoseconds and produced a timeout that expires instantly with no error anywhere, while the same value spelled `"30"` was already refused for its missing unit; it is now refused the same way. `Float64` refuses NaN and the infinities, which `strconv.ParseFloat` parses from `"NaN"`, `"Inf"` and `"Infinity"` without complaint and which silently disarm every threshold written the normal way, since each ordered comparison against NaN is false. And a typed-nil `map[string]string` reads as absent rather than as an empty present map, so a caller branching on the presence flag to apply a default gets the default.

**Symptom.** A parameter or bag entry carrying one of the three shapes now produces an error where it used to produce a value. In every case the value it used to produce was wrong: an instant timeout, a threshold that stopped guarding, a default that never applied.

**Remedy.** Spell a duration with its unit — `"30s"` or a `time.Duration` — and give a ratio a finite value. A caller that genuinely wants an empty map for a nil one applies that default itself, which is now possible because the absence is reported.

### Configuration: `IntWithDefault` panics on a parameter that exists but does not parse

**What changed.** The helper answers the default only for a parameter that is ABSENT. A parameter that exists and does not parse as an int now panics, naming the failure, instead of silently becoming the default.

**Symptom.** A boot that used to run with a default now fails, naming the parameter whose value could not be read.

**Remedy.** Correct the value, or remove the parameter to fall back to the default deliberately. A mistyped value that quietly turns into a number nobody wrote is a misconfiguration running in disguise, and the panic is what makes it visible at boot rather than in production behaviour nobody can explain.

### Configuration: the `.env` grammar matches godotenv's, and a malformed reference fails the boot

**What changed.** A `.env` line is preprocessed byte by byte rather than through runes, so a file saved as anything other than UTF-8 keeps its bytes — a rune round-trip re-encoded them, rewriting values, a password among them, where godotenv alone passes a quoted value through untouched. The comment cut now matches godotenv's own: a `#` opening before the key separator comments the whole line out, while a `#` after it stays in the produced line once the value has begun and godotenv's countback decides where the value ends, which stops the double cut that read `hello # world # x` as `hello` where godotenv reads `hello # world`. The one comment the countback cannot reach — the `#` that opens before any value byte, `APP_SECRET= # fill this in`, which sits at index zero of the trimmed value — is cut by the preprocessor under the same space-before rule, so the value reads as empty; `KEY=#glued` stays data. And a `${...}` reference whose closing brace arrived over a name outside the key
grammar is refused rather than surviving as literal text — nobody types `${...}` into a password by accident — while an unclosed brace stays data, like the bare dollar it is.

**Symptom.** A non-empty value carrying a hash after the separator keeps more of itself than it used to, and an empty one followed by a comment reads as empty rather than as the comment; a non-UTF-8 file stops being rewritten for its quoted values, while an unquoted value is still re-encoded to U+FFFD by godotenv itself; a `.env` holding a malformed `${...}` fails the boot naming the enclosing key, where it used to load the braces as text, and so does an undefined, self- or mutually-referencing `${X}`, which used to expand to an empty string.

**Remedy.** Correct the malformed reference, or escape a literal dollar as `\$`. For the comment cut and the encoding there is nothing to do: both moves take the reading onto what godotenv itself does, which is what the surrounding contract always promised.

### Configuration: an unterminated `%env(` and an unclosed `%name%` fail the boot

**What changed.** A `%env(` that never closes with `)%`, and a name-shaped run opened by a percent that nothing closes, are both refused at boot instead of surviving as literal template text. The contract already demanded that a literal percent be written doubled, so a `%app-name%` that reaches a service verbatim is a typo, not data. A percent standing in front of a character no name may start with — `growth of 50% overall` — is still data and still resolves untouched. `RegisterRuntime` additionally refuses a blank name and one carrying leading or trailing whitespace, which used to register a parameter nobody could look up under the name they wrote.

**Symptom.** A boot that used to succeed over a template holding one of these now fails, naming the parameter and the byte offset of the percent — never the name-shaped run or the unterminated tail, which are slices of the value (`Pa%SSword1` would have put `%SSword1` in the boot record); a registration with a padded name fails where it used to be accepted.

**Remedy.** Close the placeholder, double the literal percent, or trim the name. Every refusal replaces a template fragment that was being handed to a consuming service as though it were the value.

### Container: registration refuses a typed-nil provider and a colliding identity key

**What changed.** The one gate all three registration paths go through refuses a typed-nil provider function — `var f containercontract.Provider[T]` handed in uninitialized — instead of registering a signature-valid function that panics on its first call. And two DIFFERENT types whose identity keys coincide (pointer-to-unnamed-composite types drop the package path, so `*[]alpha.Bus` and `*[]beta.Bus` of same-short-named packages read identically) refuse to coexist, at the container door and the scoped one alike.

**Symptom.** A boot that used to report success and fail at the first resolution now fails at the registration line, naming the service; a wiring whose two same-keyed types used to produce false circular-dependency reports at resolution and merged nodes at teardown now refuses the second declaration at boot.

**Remedy.** Initialize the provider before registering it. For a genuine identity-key collision, name one of the composite types — a defined type alias (`type buses []contract.Bus`) carries its package path and keys uniquely.

### Container: a closed container refuses writes, and a finished teardown refuses resolutions

**What changed.** `Register` and `OverrideProtectedInstance` on a closed container refuse the way the scoped registrar always has, and a resolution after the teardown finished is refused instead of answered out of the maps. Between the two closing states the memoized instances are still served, so a service's own `Close` keeps resolving what it reports through.

**Symptom.** A late registration that used to report success for a service no resolution could ever build now returns the closed-container error; a resolver kept across shutdown that used to receive a closed service with a nil error now receives the same error.

**Remedy.** Usually nothing — both were silent failure modes. A shutdown path that legitimately resolves during the teardown (a drain reporting through the logger) is unaffected: the refusal starts only after the last `Close` returned.

### Container: an override must fit every registered type of its name, and an override installed mid-creation wins

**What changed.** `OverrideProtectedInstance` refuses, before anything is written, a value that cannot sit under a type its name is registered under — judged the way the readers will judge it, raw assignability for an interface registration and canonical identity for a value-typed one. And an override installed while a provider was still building the same service wins the slot: the creation that lost closes the value it built and the resolution answers the override.

**Symptom.** An override of the wrong type used to be accepted and then served through `GetByType` — a poisoned type cache — and now returns an error naming the registered type and the value's. A test that installed an override during a warm-up race and sometimes had it overwritten now keeps it deterministically.

**Remedy.** Fix the override's type where the refusal points. Nothing else: the race half had no correct outcome before.

### Container: the teardown closes replaced built instances and breaks ties on creation order

**What changed.** An override replacing an instance the container itself built moves the replaced instance to a graveyard the teardown closes — under the same identity marks that keep a pointer shared by several names from closing twice — instead of leaking it; the scope's `ClosedWithScope` filings evict into the same kind of graveyard. And where the dependency graph says nothing, both teardowns now close in **creation order, latest first**, instead of by the node key descending.

**Symptom.** A process whose overrides used to strand container-built values no longer leaks them at shutdown. A teardown whose order between unrelated services was decided by spelling — `app.worker` closed before the logger, `zz.worker` after — now closes what was built later first, so a service built during another's construction closes before it.

**Remedy.** Nothing for the graveyard. If a test pinned the exact close order of services with no declared dependency edge, it was pinning a string comparison; declare the edge or accept the creation order.

### Configuration: the http shutdown wait becomes a parameter, and two dead interfaces are gone

**What changed.** `MELODY_HTTP_SHUTDOWN_TIMEOUT` (`kernel.http.shutdown_timeout`) sets how long a stopping http server waits for the requests it has already admitted, defaulting to five seconds — the value the framework used to hardcode. It reaches the server through `config/contract.ExtendedHttpConfiguration.ShutdownTimeout()`, a configuration that does not implement that sibling waiting the default, and the same budget bounds the join of the `OnHttpShutdown` hooks and the drain of the request scopes. `HttpTimeoutConfiguration` and `HttpShutdownConfiguration` are deleted from the application package: nothing implemented either, nothing could inject one, and the branch that read them would have applied their zero values verbatim to the server had it ever become reachable.

**Symptom.** A boot with `MELODY_HTTP_SHUTDOWN_TIMEOUT=0` or a negative value now fails with `http shutdown timeout must be positive`, where before the key did not exist. A type written against either deleted interface no longer compiles.

**Remedy.** Set the key to whatever your supervisor's termination grace allows, or leave it unset for the previous five seconds. There is no replacement for the deleted interfaces: the per-request limits are fixed in this major and the shutdown wait is the parameter.

### Application: three boot doors close, and one refuses a name nothing consumes

**What changed.** An **http** process whose `.env` artifacts contributed no keys at all refuses to boot rather than serve on development defaults; a cli process stays permissive. A module registered from inside a module boot hook is refused, and so is a route queued from inside one. `RegisterConfiguration` refuses any name but `logging`.

**Symptom.** A production binary started from a directory without its `.env` files, which used to serve on `dev` with the profiler and the debug commands enabled behind a single warning, now fails the boot naming the project directory. A composition root that registered a module or a route from inside `RegisterServices` or any other hook — where it never took effect — now sees a refusal. A configuration registered under a misspelled name, which used to be stored and never read, now fails the boot.

**Remedy.** Give the http process its environment files, or set any `MELODY_*` key in one of them explicitly (a key set in the process environment is ignored, since configuration is read from the artifacts alone, and named in a boot warning when it matches a resolved parameter and its value differs from the resolved one). Move module registrations to `ModuleProvider` and route registrations to `RegisterHttpRoutes`, the hooks made for them. Correct the configuration name to `logging`.

### Application: the framework's default services can be substituted, and a middleware factory may not yield nil

**What changed.** The logger, the url generator, the serializer manager, the default serializer and the validator are registered only when the container does not already hold them, the way the cache, the session and the firewall manager already were; `service.serializer`, which two documented resolvers named and nothing registered, is now registered. The logger is additionally resolved once eagerly at boot, so a provider that cannot build fails the boot instead of the first request. A middleware factory returning nil, or a typed nil, fails the pipeline build naming the definition. The firewall manager is registered whatever the process mode.

**Symptom.** An application that used to hit the duplicate-registration exit when bringing its own serializer manager now substitutes it. A logging configuration that cannot build now fails at the boot step that owns it rather than at an arbitrary later resolution. A middleware factory that returned nil to disable itself conditionally now fails the boot.

**Remedy.** A factory that wants to disable itself returns a pass-through middleware instead of nil. Everything else needs no action.

### Application: the boot order puts the application's routes first and the kernel listeners last

**What changed.** `bootHttp` runs before the module phases, so the application's own routes register before any module's and win the router's registration-order tie-break; the duplicate-route refusals are collected into the aggregated boot report rather than panicking one at a time. The kernel's default listeners are wired at the end of `Boot` in every process shape, so a console process's dispatcher answers with the same set the serving process runs, and the framework exception listener steps aside when the application installed its own error handler.

**Symptom.** Where an application route and a module route shared a pattern, the application's now wins where the module's used to. A boot with several duplicate routes reports them together instead of stopping at the first. An error handler installed at boot, which could never run, now runs. `debug:events` in a console process no longer reports an empty dispatcher.

**Remedy.** Nothing, unless a deployment relied on a module route shadowing an application route on the same pattern — declare the intended one and remove the other.

### Httpclient: `buildUrl` is RFC 3986 reference resolution, and a base url wants its trailing slash

**What changed.** The target is resolved against the base url by RFC 3986 reference resolution — the rule Symfony and Guzzle implement — instead of being appended to the base as a prefix: an absolute-path target (`/users`) replaces the base path entirely, a relative one (`users`) merges over the last segment of the base path, and an empty target names the base resource itself, with its trailing slash. Because the merge cuts the last segment of a base spelled without a trailing slash, `NewHttpClientConfig` and `SetBaseUrl` refuse such a base by panic; a base with an empty path (`https://host`) stays legal.

**Symptom.** A client built with `NewHttpClientConfig("https://host/v1", ...)` panics at construction with `the base url path must end with a slash`. A client rebuilt with `"https://host/v1/"` and calling `Get("/users")` reaches `https://host/users` where the old join reached `https://host/v1/users`.

**Remedy.** Spell the base with its trailing slash and the targets relative: `"https://host/v1/"` + `"users"` names `https://host/v1/users` under both rules. Targets that begin with `/` are the ones whose meaning changed — drop the leading slash to keep them under the base path. The panic at construction is deliberate: without it the changed meaning would surface as a 404 in production.

### Httpclient: the foreign-origin refusal reads the resolved url, and a relative target needs a base url

**What changed.** On a client WITH a base url, the refusal of a target leaving the base origin is judged on the RESOLVED url rather than on the target's spelling, so the network-path form (`//other.example/x`) and any case of the scheme are covered. On a client WITHOUT a base url, a relative target is refused by name instead of failing inside `net/http` with the cause unnamed.

**Symptom.** `Get("//other.example/x")` on a based client answers `the request url leaves the origin of the configured base url` where it used to hang the reference under the base path. `Get("/users")` on a base-less client answers `the request url is relative and the client has no base url` instead of `failed to create request`.

**Remedy.** A caller that talks to more than one origin builds a client without a base url, as before. A caller that hit the second refusal was already failing — the error now names the missing half.

### Httpclient: header maps are canonicalized at every door, the getters hand out copies, and a nil option is refused

**What changed.** `NewHttpClientConfig` refuses a map carrying two spellings that collapse onto one header by panic, at the wiring; `RequestOptions.SetHeaders` refuses the same map on the request path by writing nothing and keeping the refusal, so the request fails with `request option refused` naming the index of the option. `HttpClient.SetHeader` and `RequestOptions.SetHeader` store the canonical spelling. `RequestOptions.Headers()` and `Query()` hand out copies. A nil `RequestOption` in a call's option list is refused with its index instead of being called.

**Symptom.** A configuration map holding both `x-api-key` and `X-Api-Key` panics naming the collision; a request built with such a map through `WithHeaders` fails with `request option refused` instead of being sent. A header rotation through `SetHeader("x-api-key", ...)` on a client configured with `X-Api-Key` overwrites the entry it means to instead of leaving two. Code that wrote into the map returned by `Headers()` no longer reaches the option set.

**Remedy.** Keep one spelling per header in each map. Code that mutated the getters' maps moves to `SetHeader`/`SetQuery`, the doors that write.

### Session: an injected file handle opened for appending is refused

**What changed.** `session.NewFileStorageFromFile` refuses a handle opened with `O_APPEND`, naming it, and the write itself now names offset zero instead of seeking to it.

**Symptom.** A construction that used to succeed now fails at boot with `session storage file is opened for appending` — or, for a handle opened read-only, with `session storage file is opened read-only`.

**Remedy.** Open the handle without `os.O_APPEND` — `os.O_RDWR|os.O_CREATE` is what this storage needs — or hand the path to `session.NewFileStorageFromPath` and let it own the file. The refusal replaces a silent corruption: an appending write ignores the offset, so every snapshot landed after the document it was replacing and the truncation then cut the pair to the new length. Measured, a growing snapshot left the file readable and lost every save with no error on any path, and a shrinking one left a document the next boot refused to decode, losing every persisted session.

### Session: a userland `Storage` may now be called concurrently for different sessions

**What changed.** `Manager.SaveSession` and `Manager.DeleteSession` hold a lock striped by the session id (256 stripes, so two ids that hash to one stripe still serialise) across the storage call instead of one lock for the whole manager. The tombstone check and the write are still one critical section for the SAME session, which is the invariant that stops a logout being undone by a request that loaded the session before it; two requests acting on different sessions no longer wait on each other. Sixteen concurrent saves of distinct sessions against a storage with a 2 ms round trip took 35.5 ms and now take 2.8 ms.

**Symptom.** An implementation of `session/contract.Storage` written against the previous behaviour — one that assumed the manager serialised every call and therefore keeps unsynchronised state of its own — can now be entered concurrently for different session ids. Both storages melody ships took a mutex of their own all along and are unaffected; so is any storage that delegates to a client which is already safe for concurrent use, which redis and database clients are.

**Remedy.** Make the implementation safe for concurrent calls naming different session ids — for most storages this is already true and needs no change. Calls naming the same id are still serialised by the manager, so per-session state needs nothing added.

### Http: the end of a session is a warning, not a storage outage

**What changed.** When another request ends a session while this one is running, the response path records it at **warning** under its own name. The two genuine failures on that path — a save that could not land and a delete that could not land — keep the error level. All of them now carry a one-way reference to the session id (`sessionRef`, never the id itself), the request method and the path.

**Symptom.** `session was deleted while the request was in flight` moves from `error` to `warning`. An alert counting session errors will see its volume drop, by exactly the traffic that was never a failure: a user logging out in one tab produced one of these per concurrent request in the others.

**Remedy.** If an alert was tuned around that volume, retune it; the records it was counting were the session ending, which `SESSION.md` and `HTTP.md` both describe as the normal outcome.

### Http: a handler failure is one record, at the level it deserves

**What changed.** A failure a handler returns is filed once — a deliberate 4xx and a client's own cancellation at warning, everything else at error — and the record is marked, so the exception listener attaches its request coordinates to it instead of filing the same failure again.

**Symptom.** A journal consumer that counted two error records per handler failure counts one, and alerting keyed on error-level records no longer fires for a routine 404 or a 429 the rate limiter refused.

**Remedy.** Re-base incident counts on the single record and route the warning level to whatever used to read the error one for refusals; nothing in the application changes.

### Session: an atomic Snapshot is the sibling interface `SnapshotSession`

**What changed.** `session/contract.SnapshotSession` declares `Snapshot() (values map[string]any, modified bool, cleared bool)` — the three answers read under one lock acquisition — and the framework's session implements it. The response path and `SaveSession` read a session through `session.Snapshot`, which uses the door when the session implements it. Reading the flags and the values through the individual accessors let a `Clear` racing the response land between the reads and write the pre-logout state back under a live id.

**Symptom.** None at compile time: an out-of-tree implementation of the `Session` contract keeps compiling, and is read through `All`, `IsModified` and `IsCleared`, three reads a concurrent `Clear` can interleave.

**Remedy.** Implement `SnapshotSession` as one critical section over the same three answers the accessors give; a single-threaded implementation can simply return `instance.All(), instance.IsModified(), instance.IsCleared()`.

### Session: the manager no longer closes a storage it was handed

**What changed.** `session.NewManager` builds a manager that does not own its storage: `Close` leaves the storage open, because a storage handed in was built by someone else and is closed by whoever built it — on the container path both are registered services and the container closes each one itself, so the cascade closed the storage twice, which a storage wrapping a connection typically reports as a failure on the second call and turns a clean shutdown into a reported one. `NewManagerOwningStorage` keeps the cascade for the caller that builds both by hand. This is the same ownership rule the cache manager took, and it is stated here because the session manager took it too.

**Symptom.** A hand-wired `NewManager` caller that relied on `manager.Close()` to close its storage finds the storage still open: a file handle is not released, and a storage that runs a goroutine keeps running it for the life of the process.

**Remedy.** Build with `NewManagerOwningStorage` if the manager is meant to own the storage, or close the storage where it was built. On the container path there is nothing to do — the container already closes both.

### Session: a sub-second positive ttl is refused by the manual constructor too

**What changed.** `session.NewManager` and its siblings refuse a positive ttl below one second, the refusal `MELODY_HTTP_SESSION_TTL` validation gives too: such a lifetime stores no usable session — `SaveSession` reports success and the entry lapses before the client returns.

**Symptom.** A hand-wired manager built with, say, `500*time.Millisecond` now panics at construction naming the rule; zero keeps meaning no expiry.

**Remedy.** Use a lifetime of at least one second, or zero for no expiry.

### Behavioural: `Session.Clear` latches, and a deleted session cannot be saved again

**What changed.** Two related refusals. [`Session.Clear`](../session/session.go) now latches: a later `Set` puts the value back and marks the session modified, but the session stays cleared, so the response path still deletes it. And [`Manager.DeleteSession`](../session/manager.go) remembers the id for [`TombstoneRetention`](../session/manager.go), so [`SaveSession`](../session/manager.go) refuses a write under an id another request deleted, returning an error whose cause is [`ErrSessionDeleted`](../session/manager.go). [`RegenerateSession`](../session/manager.go) refuses such an id the same way, before anything is stored, with `ErrSessionDeleted` and, for an id an earlier rotation buried, [`ErrSessionRotated`](../session/manager.go) beside it. The unexported `abandon`, which applied the latch for rotation alone, is gone.

**Symptom.** A handler that clears a session and then writes to the same object no longer keeps the session alive: previously the write lifted the cleared flag and the response path saved the session back under the pre-logout id and re-issued its cookie. And a request holding a session that another request deleted mid-flight now gets an error from `SaveSession` instead of silently re-creating the entry; the response path answers that by expiring the browser cookie and serving the handler's response unchanged.

**Remedy.** A handler that wants a usable session after ending one asks the manager for a new session rather than writing to the cleared one:

```go
sessionInstance.Clear()

replacement := manager.NewSession()
replacement.Set(sessionKeyFlash, "you have been signed out")

request.Attributes().Set(melodyhttp.RequestAttributeSession, replacement)
```

Code that calls `SaveSession` directly should treat `ErrSessionDeleted` as the session having ended rather than as a failure:

```go
if err := manager.SaveSession(sessionInstance); nil != err {
    if true == errors.Is(err, session.ErrSessionDeleted) {
        /* another request signed this session out; nothing to persist */
        return nil
    }

    return err
}
```

### Behavioural: a negative session ttl fails at construction

**What changed.** [`session.NewManager`](../session/manager.go) panics on a negative `ttl`, as the configuration path already did.

**Symptom.** Code that computed a ttl dynamically and could produce a negative value — `time.Until(expiry)` on an instant already past — now fails at construction instead of building a manager. It previously produced sessions with **no expiry at all**, because both storages test `0 < ttl` and treat anything else as "never expires": the value that reads as "already lapsed" produced the immortal session.

**Remedy.** Clamp before constructing, and use zero when no expiry is what you mean:

```go
ttl := time.Until(expiry)
if config.MinimumSessionTtl > ttl {
    ttl = config.MinimumSessionTtl
}
```

### Behavioural: `Session.Get` hands out a copy

**What changed.** [`session.Session.Get`](../session/session.go) returns a copy at the depth `All` copies at. The live nested value it used to hand out, mutated in place, changed the session without passing through `Set`: `modified` stayed false, `SaveSession` skipped the write and reported success, and the mutation silently never persisted.

**Symptom.** Code that mutated the map or slice returned by `Get` and relied on the live session object changing underneath — within the same request only, since the mutation never reached the storage — now works on its own copy.

**Remedy.** Read, mutate the copy, `Set` it back — the pattern that was always the correct one is unaffected:

```go
profile := sessionInstance.Get("profile").(map[string]any)
profile["role"] = "admin"
sessionInstance.Set("profile", profile)
```

### Behavioural: `ManagerRegistry.Close` waits for the opens still in flight

**What changed.** [`ManagerRegistry.Close`](../../integrations/bunorm/v3/manager_registry.go) publishes its refusal and tears the memoized pools down as before, and then WAITS for the opens — ordinary and migration alike — that were in flight when the refusal was published.

**Symptom.** `Close` can now block for as long as a dial started before it takes to finish. It never leaked before either: such an open ends its own freshly opened database against the closed flag. What changes is the answer's meaning — `Close` returning now means the teardown is over, where it used to mean the teardown of everything already memoized was over while a dial was still in the air, and a process exiting on that answer left the connection outstanding for a server-side timeout to reap.

**Remedy.** Build the registry with [`NewManagerRegistryWithContext`](../../integrations/bunorm/v3/manager_registry.go) and cancel that context as part of the shutdown: the cancellation reaches the open in flight — its refusal before the attempt, its configuration hook, its boot ping, its retry sleep — so the wait is as short as the provider can make it. Registered as a service, the registry is closed through `CloseWithContext`, so the teardown budget bounds the wait; a direct `Close` is `CloseWithContext` under `context.Background()`, and it cancels the open in flight as well; what it lacks is a deadline on the wait that follows, which is the case the teardown budget exists for.

### Behavioural: the retry backoff has a floor, and a constant multiplier no longer costs the square

**What changed.** Both dialect providers ([`mysql`](../../integrations/bunorm/mysql/v3/provider.go), [`pgsql`](../../integrations/bunorm/pgsql/v3/provider.go)) floor the initial delay AND the ceiling at one millisecond, and compute the growth in closed form instead of walking it once per attempt already made.

**Symptom.** A `RetryConfig` asking for a sub-millisecond `InitialDelay` or `MaxDelay` now waits a millisecond. The guards only ever refused a non-positive value, so one nanosecond was the smallest thing that could be configured — a wait shorter than the dial it separates, which is the re-dial storm those guards exist to prevent, reached through the door they left open. Separately, a `BackoffMultiplier` of exactly 1 — a valid constant backoff — never left the growth walk early, so a large `MaxAttempts` paid O (attempt²) for a delay that never moved.

**Remedy.** None for any configuration that was backing off at all: the delays a sane configuration produces are unchanged, and the closed form answers the same values the walk did. A configuration that deliberately wanted sub-millisecond re-dials has to say so some other way — this package will not produce one.

### Translation: the catalogs of one locale are asked in order

**What changed.** [`NewManager`](../translation/manager.go) keeps every catalog of a locale, in the order given, and a lookup asks them in that order until one answers. It used to key the locale on one catalog, so a second catalog of the same locale replaced the first. A catalog whose `Locale()` is empty is refused at construction, as a nil catalog is: the locale chain never asks for the empty locale, so it could never be found.

**Symptom.** An application that handed `NewManager` two catalogs of one locale — one built by the JSON loader and one by hand, say — gets the messages of both, the earlier catalog answering a message both hold; it used to get the later catalog alone, every message that lived only in the earlier one answering its raw id. An application that passed a catalog with an empty locale panics at construction where it used to boot with a catalog nothing could reach.

**Remedy.** None for the common wiring. An application that relied on the later catalog overriding the earlier one passes the overriding catalog first.

### Security: `NewAccessControlRule` refuses `PUBLIC_ACCESS`

**What changed.** `security.NewAccessControlRule` builds its rule through `accesscontrol.NewRawPrefixRule`, which refuses `PUBLIC_ACCESS` with a panic at construction. A raw public prefix opens every path that merely starts with it (`/public` opens `/publicadmin`) and, being the longest match, shadows a bounded denial beneath it.

**Symptom.** A boot that declares `NewAccessControlRule("/public", "PUBLIC_ACCESS")` panics with `access control PUBLIC_ACCESS may not be declared on a raw prefix rule; use a segment prefix, exact, or regex rule`. A rule without `PUBLIC_ACCESS` is unchanged by this section; the path refusals of the raw prefix rule (a relative, a non-canonical or a slash-terminated path) are those of the access-control section above.

**Remedy.** Declare the public area with `AccessControlBuilder.AllowAnonymous("/public")`, `NewAccessControlRuleWithSegmentPrefix("/public", "PUBLIC_ACCESS")` or `accesscontrol.NewSegmentPrefixRule`. Each governs `/public` and `/public/...` and nothing else.

### Security: a regex rule carrying `PUBLIC_ACCESS` must anchor every branch

**What changed.** The guard asks the parsed pattern whether every branch is anchored to the path start, instead of testing the text for a leading `^`.

**Symptom.** `^/public|/status` now panics at boot, because its second branch matched anywhere. `(?m)^/public` is refused as well. `(?i)^/public(/|$)` and `\A/public`, which the textual test refused, are accepted.

**Remedy.** Anchor each branch, as in `^(/public|/status)(/|$)`.

### Security: `NewHmacTokenSource` refuses a negative `MaxFutureExpiry`

**What changed.** A negative `MaxFutureExpiry` is refused at construction. It used to behave like zero, which means unbounded.

**Symptom.** A configuration carrying a negative value fails when the token source is built.

**Remedy.** Use zero for no cap, or the positive bound you meant.

### Security: `totp.Config.Period` above one day takes the default

**What changed.** A period past 24 hours falls back to the default of 30 seconds, as an out-of-range skew already did. A period of `1<<63` or more used to freeze the counter.

**Symptom.** An authenticator configured with a period longer than a day verifies 30-second codes.

**Remedy.** Keep the period at or below 86,400 seconds. Authenticator apps use 30.

### Security: a firewall prefix with a trailing slash claims the bare path

**What changed.** `PathPrefixMatcher` registered on `/admin/` also matches `/admin`, which the router serves as the same route.

**Symptom.** A request for `/admin` reaches the firewall registered on `/admin/`, where it used to pass unguarded.

**Remedy.** None, unless `/admin` was meant to be public. In that case, give it its own exact rule.

### Http: the static file server refuses dot-prefixed paths

**What changed.** A path element beginning with a dot is refused, so a `.env` or `.git/config` left in the public directory is no longer served. `http/static.DefaultAllowedDotPrefix` (`.well-known`) is admitted, and `FileServerConfig.SetAllowedDotPrefixList` names the others.

**Symptom.** The file server no longer serves a dot-prefixed file outside `.well-known/`. The request passes on as if the file were missing, and a warning `static serve dot prefixed path element` is logged.

**Remedy.** Add each prefix that is meant to be public to `SetAllowedDotPrefixList`.

### Http: a request whose `RawPath` no longer matches `Path` is refused

**What changed.** The kernel refuses with a 400, before authorization, a request whose `URL.RawPath` no longer unescapes to `URL.Path`. This is the state a handler mounted in front of the kernel leaves when it rewrites `Path` alone.

**Symptom.** Behind a front handler that strips a prefix from `URL.Path` only, every request carrying an escape answers 400, and a warning carries `rawPath` beside `path`.

**Remedy.** Rewrite both fields in the front handler, as `nethttp.StripPrefix` does, and never clear `RawPath`.

### Http: a session-cookie response is kept out of shared caches

**What changed.** A response carrying the session cookie drops `public` from `Cache-Control` and adds `private`, unless it already says `private` or `no-store`. The expiring cookie of a cleared or deleted session is handled the same way.

**Symptom.** A shared cache or CDN that stored such responses stops storing them.

**Remedy.** None. A response meant for a shared cache carries no session cookie.

### Http: the default rate-limit key is the client IP alone, and the key map is bounded

**What changed.** The default key extractor keys on the client IP instead of `ip:path`. Both limiters track at most `SetMaxKeys` distinct keys, 1,000,000 by default. Once the map is full and an idle-entry prune frees nothing, a request under an unseen key is denied — or, with `SetEvictOldestKeyAtCeiling(true)`, the key least recently seen is evicted and the request admitted.

**Symptom.** A client that stayed under the limit on each path separately is now limited across all of them.

**Remedy.** Raise the limit to the per-client budget you meant, or, if the per-path allowance was intended, set `RateLimitConfig.SetKeyExtractor` to one that returns the client IP joined with the path.

### Security: an access-control rule whose attributes normalize to empty is refused

**What changed.** A rule whose attribute list is empty after trimming is refused at construction. It used to be accepted as a rule that granted every authenticated principal and shadowed any denial with a longer prefix.

**Symptom.** A boot declaring such a rule panics with `access control rule requires at least one attribute`.

**Remedy.** Give the rule its attributes, or drop it.

### Security: a refusal without a response is answered fail-closed

**What changed.** When the access-control or resolution path refuses a request and no `kernel.exception` listener produced a response, a generic fail-closed response is written. The kernel used to read the nil response as "no decision" and serve the handler.

**Symptom.** A request that used to reach its handler despite a refusal now answers with the refusal.

**Remedy.** None. If a custom entry point produced no response, it now falls through to the fail-closed 401. Have it return the response it means.

### Http: a middleware may reference only a middleware active wherever it is

**What changed.** A `before` or `after` reference is refused when the referenced middleware is not enabled in every environment the referring one is enabled in. The declared environment sets are compared, not the booted environment.

**Symptom.** A pipeline that booted in the environment at hand now fails at boot. It would have failed in another environment.

**Remedy.** Enable the referenced middleware in every environment of the referrer, or narrow the referrer's environments.

### Cache: a zero `waitTimeout` takes a memoized result without waiting

**What changed.** A `waitTimeout` of zero means no waiting, not no answer. A result the in-flight call has already memoized is taken without blocking, and only a flight still in the air answers with the timeout.

**Symptom.** A `Remember` with a zero wait that always answered the timeout now answers the value when one is ready.

**Remedy.** None.

### Bag: a key present with a nil value reads as unset from the string readers

**What changed.** `String`, `StringSlice`, `StringStrict` and `StringSliceStrict` answer `exists == false` for a key present with a nil value. `v3.13.0`'s `BAG.md` documented `("", true)` for it. The typed readers already answered `false`.

**Symptom.** Code that treated `exists == true` with an empty string as "sent empty" now takes its missing-key branch for a nil value.

**Remedy.** Test `Has` for the presence of the key.

### Configuration: `Resolve()` is refused once the application serves

**What changed.** `Configuration.Resolve()` answers an error after `Run` has begun serving. It used to re-resolve under readers that had already settled.

**Symptom.** A call to `Resolve()` from a handler or a background goroutine returns `cannot resolve the configuration once the application has begun serving`.

**Remedy.** Register and resolve parameters during boot.

### Openapi: `Describe` is refused once the application serves

**What changed.** `Application.Run` marks the openapi registry serving at the moment it marks the configuration, and a `Describe` issued after it is refused, naming the route.

**Symptom.** A route described from a handler or a goroutine started after boot now panics.

**Remedy.** Describe routes during boot, beside their registration.

### Application: a relative `MELODY_LOG_PATH` is anchored at the project directory

**What changed.** A relative `MELODY_LOG_PATH` is anchored at the project directory, the rule the logs and cache directories already follow, and the file's parent directory is created before the open.

**Symptom.** A process started from a working directory other than the project root writes its journal into the project, not into that directory.

**Remedy.** Use an absolute `MELODY_LOG_PATH` to pin another location.

### Logging: every process reopens its journal on `SIGHUP`

**What changed.** The container-built logger opens its file journal through `NewReopenableFileWriter` and reopens it on `SIGHUP`, the signal logrotate sends, in every process: the http process and the console commands, a long-running worker included.

**Symptom.** `SIGHUP` no longer terminates the process; it reopens the journal. A console worker that relied on `SIGHUP` to stop, or a command whose terminal hung up, keeps running.

**Remedy.** Stop the process with `SIGTERM` or `SIGINT`. Point logrotate's `postrotate` at `SIGHUP` instead of `copytruncate`.

## v3.0.0

v3 is a separate import path, so an application moves onto it by rewriting its imports rather than by resolving a new version. The entry below is the one rewrite that does not compile afterwards: v1 and v2 keep the identifiers, v3 has never carried them.

### Compile-level: `validation` does not carry the twelve deprecated constants

**What changed.** [`validation/const.go`](../validation/const.go) declares `ServiceValidator`, `ErrorInvalidRuleSyntax`, `ErrorUnknownRule` and `ErrorNestingDepthExceeded` and nothing else. The twelve deprecated aliases that v1 and v2 still declare are absent. Each one was defined as the constant that replaces it, so every replacement carries the identical string and the rewrite is a rename:

| Absent in v3           | Replacement                                                                              | Value                |
|------------------------|------------------------------------------------------------------------------------------|----------------------|
| `ErrorNotAlpha`        | [`ConstraintAlphaErrorNotAlpha`](../validation/constraint_alpha.go)                      | `notAlpha`           |
| `ErrorNotAlphanumeric` | [`ConstraintAlphanumericErrorNotAlphanumeric`](../validation/constraint_alphanumeric.go) | `notAlphanumeric`    |
| `ErrorInvalidEmail`    | [`ConstraintEmailErrorInvalidEmail`](../validation/constraint_email.go)                  | `invalidEmail`       |
| `ConstraintMax`        | [`ConstraintMaxLength`](../validation/constraint_max_length.go)                          | `max`                |
| `ErrorMaxLength`       | [`ConstraintMaxLengthErrorTooLong`](../validation/constraint_max_length.go)              | `tooLong`            |
| `ConstraintMin`        | [`ConstraintMinLength`](../validation/constraint_min_length.go)                          | `min`                |
| `ErrorMinLength`       | [`ConstraintMinLengthErrorInsufficientLength`](../validation/constraint_min_length.go)   | `insufficientLength` |
| `ErrorNotBlank`        | [`ConstraintNotBlankErrorIsBlank`](../validation/constraint_not_blank.go)                | `isBlank`            |
| `ErrorEmpty`           | [`ConstraintNotEmptyErrorEmpty`](../validation/constraint_not_empty.go)                  | `empty`              |
| `ErrorNotNumeric`      | [`ConstraintNumericErrorNotNumeric`](../validation/constraint_numeric.go)                | `notNumeric`         |
| `ErrorRegexMismatch`   | [`ConstraintRegexErrorMismatch`](../validation/constraint_regex.go)                      | `regexMismatch`      |
| `ErrorInvalidPattern`  | [`ConstraintRegexErrorInvalidPattern`](../validation/constraint_regex.go)                | `invalidPattern`     |

`ConstraintMax` and `ConstraintMin` are rule names — the token a `validate` tag spells — and the other ten are error codes a client reads off a validation failure.

**Symptom.** Code that named any of them stops compiling with `undefined: validation.ErrorNotAlpha` and the like. The failure is per identifier, so a package that used several reports several.

**Remedy.** Rename each reference to the replacement column above:

```go
/* v1 / v2 */
if validation.ErrorNotBlank == validationError.Code() {

/* v3 */
if validation.ConstraintNotBlankErrorIsBlank == validationError.Code() {
```

Nothing outside the Go source changes: the strings are identical, so a `validate` tag, an api client matching on the error code, and a translation catalogue keyed on it all keep working untouched.
