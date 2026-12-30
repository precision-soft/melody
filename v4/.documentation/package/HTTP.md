# HTTP

The [`http`](../../http) package provides Melody’s HTTP stack: routing and route registry, request/response primitives, middleware execution, URL generation, static file serving, and HTTP kernel orchestration.

## Scope

This package covers the HTTP runtime behavior inside Melody:

- route registration, grouping, and matching via [`Router`](../../http/contract/router.go), [`RouteGroup`](../../http/contract/router_group.go), and [`RouteRegistry`](../../http/contract/route_registry.go)
- route configuration via [`RouteOptions`](../../http/contract/route_option.go)
- request/response conversion and helpers via [`Request`](../../http/contract/request.go) and [`Response`](../../http/contract/response.go)
- middleware composition via [`http/middleware`](../../http/middleware)
- URL generation by route name via [`UrlGenerator`](../../http/contract/url_generator.go)
- static file serving via [`http/static`](../../http/static)
- kernel orchestration via [`Kernel`](../../http/kernel.go) and kernel lifecycle events in [`kernel_event.go`](../../http/kernel_event.go)

## Subpackages

- [`http/contract`](../../http/contract) Public contracts for handler, request, response, router, kernel, URL generator, route groups, and route options.
- [`http/cors`](../../http/cors) CORS policy service, preflight middleware, and `kernel.response` listener that applies CORS headers to error responses.
- [`http/middleware`](../../http/middleware) Built-in middlewares (CORS, compression, static, rate limiting) and middleware utilities.
- [`http/middleware/pipeline`](../../http/middleware/pipeline) Middleware pipeline builder and build reports.
- [`http/static`](../../http/static) Static file server implementation with filesystem/embedded modes and HTTP cache helpers.

## Responsibilities

- Router and route registry:
    - [`Router`](../../http/router.go) / [`NewRouter`](../../http/router.go)
    - [`RouteRegistry`](../../http/route_registry.go) / [`NewRouteRegistry`](../../http/route_registry.go)
    - [`RouteGroup`](../../http/router_group.go), built by `Router.Group`
    - [`RouteOptions`](../../http/contract/route_option.go), the struct a route declares beyond its pattern and its handler

- Request and response primitives:
    - [`Request`](../../http/request.go) / [`NewRequest(httpRequest, runtimeInstance, config RequestConfig)`](../../http/request.go) — [`RequestConfig`](../../http/request.go) holds `RouteParameters`, no parameter when left out, `RequestContext`, `Request.RequestContext()` answering nil when left out, and `MaxBodyBytes`, a [`bound.Count`](../../bound/limit.go), the configuration's cap read from the runtime when left out, unlimited and a value below 1 a panic naming `RequestConfig.MaxBodyBytes`; `Post() (ParameterBag, error)` reads the [form](#form-parsing) on first use and `Input(key) (string, error)` the route parameters, the query and then the form, and `MaxBodyBytes()` answers the [cap](#request-body-limits)
    - [`Response`](../../http/response.go) / [`NewResponse`](../../http/response.go)
    - Response helpers (`JsonResponse`, `HtmlResponse`, `RedirectFound`, `FileResponse`, `AttachmentResponse`, …) in [`response.go`](../../http/response.go)
    - RFC 6266 Content-Disposition helper [`BuildContentDisposition`](../../http/response.go)

- URL generation:
    - [`UrlGenerator`](../../http/url_generator.go) / [`NewUrlGenerator`](../../http/url_generator.go)

- Kernel orchestration:
    - [`Kernel`](../../http/kernel.go) / [`NewKernel`](../../http/kernel.go); [`(*Kernel).ServeHttp(serviceContainer)`](../../http/kernel.go) builds a bare kernel's handler, for a unit test of the kernel, and an application's handler is asked of the application through [`Application.HttpHandler`](APPLICATION.md#serving-under-another-server), the supported way: it carries the decorators, the serving marks and the exclusivity with `Run`
    - The kernel's configuration via [`KernelConfig`](../../http/kernel.go), `MethodPolicy`, `ForwardedHeadersPolicy` (see [Forwarded headers and trusted proxies](#forwarded-headers-and-trusted-proxies)), `SessionCookiePolicy`, `SessionPolicy`, `JsonMediaTypeUnchecked` (see [JSON body media type](#json-body-media-type)), `Middlewares`, `NotFoundHandler` and `UnavailableRetryAfter`; its zero value is the default, and `NewKernel` is the one way to configure a kernel: the kernel has no setter, a field outside its rule panics naming the field, and an application builds its kernel from `ApplicationConfig.HttpKernel` (see [APPLICATION](APPLICATION.md#http-kernel))
    - The method policy — whether `HEAD` falls back to the `GET` route, whether an unrouted `OPTIONS` is answered with the computed `Allow` header — is `KernelConfig.MethodPolicy`, the [`MethodPolicy`](../../http/contract/kernel.go) of the contract; the zero policy keeps both halves on, which is what the framework has always done. An api that must answer `405` to `OPTIONS` sets `AutomaticOptionsDisabled`, and one that must not serve `HEAD` from the `GET` route sets `HeadFallbackDisabled`.
    - Kernel lifecycle events in [`kernel_event.go`](../../http/kernel_event.go)

- Container resolver helpers:
    - [`ServiceRouteRegistry`](../../http/service_resolver.go)
    - [`ServiceUrlGenerator`](../../http/service_resolver.go)
    - [`ServiceRouter`](../../http/service_resolver.go)
    - [`RouteRegistryMustFromResolver`](../../http/service_resolver.go)
    - [`UrlGeneratorMustFromResolver`](../../http/service_resolver.go)
    - [`RouterMustFromResolver`](../../http/service_resolver.go)

## Container integration

The package defines service names for common HTTP services (see [`service_resolver.go`](../../http/service_resolver.go)) which are resolved from a [`container/contract.Container`](../../container/contract) at runtime.

- `ServiceRouteRegistry` (`"service.http.route_registry"`)
- `ServiceUrlGenerator` (`"service.http.url_generator"`)
- `ServiceRouter` (`"service.http.router"`)
- `ServiceRequestContext` (`"service.http.request_context"`)

These services are typically registered by the application/kernel wiring. Userland code may resolve them from the runtime container when needed.

### Runtime parameter injection

When a controller function declares a parameter of type [`containercontract.Runtime`](../../container/contract), Melody injects the current `runtimeInstance` directly (it is **not** resolved from the scope/container by type).

This allows controllers to access request-scoped state via `runtimeInstance.Scope()` without registering `containercontract.Runtime` as a service.

A controller is registered as the handler [`ControllerHandler`](../../http/router_utility.go) builds from it: `router.Handle("/articles", http.ControllerHandler(showArticles), http.RouteOptions{Methods: []string{nethttp.MethodGet}})`.

## Request body limits

A request body has one cap, resolved after the match: the matched route's `RouteOptions.Protection.MaxBodyBytes` when it sets one, else the application's `Http().MaxRequestBodyBytes()` (`MELODY_HTTP_MAX_REQUEST_BODY_BYTES`, 1 MiB by default). Neither is ever unlimited and neither goes below one byte: a route refuses either at registration naming `RouteOptions.Protection.MaxBodyBytes` and its pattern, and the large value is the door. A route's cap is larger or smaller than the application's and changes that route alone, so an upload route raises its own cap and no other door's; an unmatched path and a firewall door take the application's. The kernel wraps the body in `http.MaxBytesReader` at that cap (see [`kernel.go`](../../http/kernel.go)) and hands it to the request, whose `MaxBodyBytes()` is the one reader of the value: a read past it fails with `*http.MaxBytesError` and net/http closes the connection.

The `413 Request Entity Too Large` with `payload too large` is Melody's answer on the three paths an overrun surfaces through: the first form read (`Request.Post`, or `Request.Input` for a key that reaches the form), [`BindJson`](../../http/request_body.go), and the handler's own return of a `*http.MaxBytesError` — a handler that streams a multipart body through `HttpRequest().MultipartReader()` and returns its error unhandled — mapped at the chain's exit and filed at warning rather than rendered as a `500`. On every one the cause chain is headed by `http.ErrRequestBodyTooLarge`, with the `*http.MaxBytesError` behind it when one was raised, so a listener matches one error whatever read raised it (`exception.ChainIs`), and the context carries `maxBodyBytes`. The status is the same in development and production. A controller that reads the raw body itself and answers for the error on its own keeps whatever answer it chose.

## Access log

Every request the kernel completes leaves one `request completed` record at `INFO`, written by the `kernel.terminate` listener [`RegisterKernelTerminateAccessLogListener`](../../http/terminate_access_log_listener.go) registers, tagged `ListenerTagKernelAccessLog` so it still runs after a `kernel.terminate` listener ahead of it failed. The record carries `requestId`, `method`, `path`, `query`, `scheme`, `host`, `remoteAddr`, `userAgent`, `referer`, `routeName`, `routePattern`, `statusCode` and `durationMs`.

- **Redaction.** The query keeps its parameter names and replaces every value, since a query string routinely carries a credential; the `Referer` keeps its query names with every value replaced and loses its user info and its fragment, a `Referer` that does not parse included, since it is the address of the page the client came from. The redaction has no door ([LOGGING](LOGGING.md#redaction-and-escaping)).
- **The cut.** Each request-supplied field, the method, path, query, host, user agent and referer, is cut after its redaction at [`AccessLogConfig.MaxFieldBytes`](../../http/terminate_access_log_listener.go), on a rune boundary, the dropped bytes named as `...(truncated N bytes)`: 512 when left out, at least 1, unlimited admitted for a journal that bounds its lines itself, a value below one refused naming `AccessLogConfig.MaxFieldBytes`. The kernel's, the security's and the exception's own diagnostic records cut the fields they carry at the same 512, fixed.
- **The switch.** `AccessLogConfig.Disabled` registers no listener, for a deployment whose proxy or mesh writes the request line; `MELODY_LOG_LEVEL` above `info` hides the record as well, with every other info line. Both are Go fields, no key.

The application hands its [`ApplicationConfig.AccessLog`](../../application/application_new.go) to the listener at the end of `Boot`, and refuses an out-of-rule `MaxFieldBytes` at `NewApplication`, disabled or not.

## Form parsing

[`NewRequest`](../../http/request.go) reads nothing of the body. The urlencoded form of a request of any method that is not safe, every method but `GET`, `HEAD`, `OPTIONS` and `TRACE` (the set the csrf check guards, [`IsSafeMethod`](../../http/csrf.go)), whose `Content-Type` media type is `application/x-www-form-urlencoded` is parsed by its first reader, `Request.Post()` or `Request.Input(key)` for a key neither the route nor the query carries, once for the request whatever the number of readers or goroutines, under the request's cap, and both answer the read's error beside the value: `413` past the cap, `400 bad request` for a body that does not parse (the cause `failed to parse form data` naming the method and the path) or a read that failed otherwise (the cause is the read's own error). Every later read answers the same error. A handler returns that error, and the kernel renders it negotiated between html and JSON like every other refusal. The read never hands back half a form: a
real submission is never processed as a blank one. A handler that drops the error and answers 2xx keeps its response, and the kernel files the warning `a handler answered over a request form that failed to parse`.

A route that never reads its form never pays for its body: a request the firewall, the rate limiter or the access control refuses, and an unmatched path, are answered without the body being read, and a malformed or oversized urlencoded body reaches a handler that does not ask for the form.

The read buffers the body and restores it, so a later reader — the HMAC body-hash check above all — still sees the raw bytes, and publishes the form as `PostForm` and in `Form` as `ParseForm` does, so a reader of `HttpRequest()` after `Post` finds it; before the first read `PostForm` is nil. net/http's `ParseForm` refuses a urlencoded body past its own 10 MiB whatever the cap; the framework parses such a body itself under the cap.

A `multipart/form-data` body is never parsed by the framework, on any door: `Post` and `Input` answer the empty form and no error for it and leave the body untouched, and so they do for JSON, XML and every other content type. A handler streams a multipart body through `request.HttpRequest().MultipartReader()` under the route's cap, and an upload route sets its own `Protection.MaxBodyBytes`. One that calls `ParseMultipartForm` or `FormFile` instead has the files it spooled removed when the request ends, so work that goes on after the answer copies the file first; a middleware that hands on its own copy of the `*http.Request` removes the files of the form parsed on it.

`Request.Input` reads the route parameters, a route's `Defaults` included, then the query, then the form, and delivers the single value a key carries, so a query or form key never shadows the value the router matched and access control judged; the form is read only for a key neither the route nor the query carries, and a failed form read answers its error. On a genuinely repeated key it answers the **first** value, because the caller asked by name and cannot act on a panic. A query pair a url cannot hold, `?q=50%` or one with a `;`, is left out of the bag with no error and no record, where the same pair in a form body is a 400: a handler that must tell it from an absent one reads `HttpRequest().URL.RawQuery`. The request bags keep the single and the repeated key apart by type: a key that appeared once is the string it is, while a repeated key (`?a=1&a=2`) is a slice, and reading the bag with `bag.String` answers the first value, as `Input` does — read the whole list through
`bag.StringSlice` over `Request.Query()` or the bag `Request.Post()` answers.

## JSON body media type

[`Request.BindJson`](../../http/request_body.go), `BindJsonAndValidate` and [`JsonHandler`](../../http/typed_handler.go) read a body only when its `Content-Type` is `application/json` or an `application/<name>+json` type such as `application/problem+json`, in any case and with any well-formed parameters, `charset` included, on exactly one `Content-Type` line. A body whose type is missing, malformed, stated twice or anything else is refused `415 Unsupported Media Type` with `unsupported media type` before a byte of it is read; the cause chain is headed by `http.ErrUnsupportedMediaType` and the context carries the stated `contentType`, bounded. A call without a body and without the header is answered `415` too, before the `400` of an empty body. The check is what keeps a cross-site page out of a JSON route whose forgery check is off: an html form posts `text/plain` and a no-cors `fetch` posts an untyped body, both without a preflight, and neither is read. The status is the same in
development and production, and `JsonHandler` hands it to its `ErrorResponder` like every other refusal.

The check is turned off in Go, never by a key: `KernelConfig.JsonMediaTypeUnchecked` (`ApplicationConfig.HttpKernel`) reads any body on every request the kernel serves, a firewall door's included, for an api whose clients never set the header; `RouteOptions.Protection.JsonMediaTypeUnchecked` reads any body on that matched route's `BindJson` and `JsonHandler`, and `JsonHandlerConfig.MediaTypeUnchecked` on one JSON handler, for a client that cannot set the header. A firewall door carries no route protection, so a door that must read such a body uses a `JsonHandler` with that field or decodes it by hand; so does a `Request` built with `NewRequest` outside the kernel.

## Security headers

Every response carries the security headers [`middleware.SecurityHeaders`](../../http/middleware/security_headers.go) resolves from `ApplicationConfig.SecurityHeaders` ([`SecurityHeadersConfig`](../../http/middleware/security_headers.go)). The zero value sends:

| Header                      | Value                             | When                            |
|-----------------------------|-----------------------------------|---------------------------------|
| `X-Content-Type-Options`    | `nosniff`                         | always                          |
| `X-Frame-Options`           | `DENY`                            | always                          |
| `Referrer-Policy`           | `strict-origin-when-cross-origin` | always                          |
| `Strict-Transport-Security` | `max-age=31536000`                | the request resolved to `https` |

`Content-Security-Policy`, `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy` and `Permissions-Policy` are not sent until their field holds a value. The names are constants of `http` (`HeaderContentTypeOptions` … `HeaderPermissionsPolicy`, listed by `SecurityHeaderNames()`).

Two doors carry them. The `security_headers` middleware ([`MiddlewareNameSecurityHeaders`](../../application/http_middleware.go), priority `MiddlewarePrioritySecurityHeaders`, `2000`) sits outside the static file server, so a served file carries them; it writes them to the writer before the handler runs, which reaches a stream that commits its own headers, and to the response the chain returns. A [`kernel.response` listener](../../http/middleware/security_headers_listener.go) at `SecurityHeadersResponseListenerPriority` (`-200`, after the CORS listener) decorates what never enters the chain: a firewall refusal, a preflight answer, a rate-limit `429`, an error page, a not found. It carries the `melody.security_headers` tag, which the application declares on `kernel.response`, so it still runs after a listener ahead of it failed. A header the response already carries is kept: the handler's own value wins. The `500` the write step substitutes after `kernel.response` (a status outside
`[200, 999]`, a lost session write) goes out without them.

Doors, all in Go:

- every header off: `SecurityHeaders: middleware.SecurityHeadersConfig{Disabled: true}`; neither the middleware nor the listener is installed;
- one header off: its field set to `middleware.SecurityHeaderDisabled` (`off`);
- one header's value: its field;
- one header off on one route: `RouteOptions.Protection.SecurityHeadersDisabled: []string{http.HeaderFrameOptions}`, names in any case;
- one response: the handler sets the header itself.

A value holding a control character or blank, an `X-Content-Type-Options` other than `nosniff`, an `X-Frame-Options` other than `DENY` or `SAMEORIGIN` (`ALLOW-FROM` protects nothing in a current browser) and a `Strict-Transport-Security` without a `max-age` directive refuse the application at construction, naming `SecurityHeadersConfig.<Field>`, `Disabled` set or not. A route naming a header the framework does not send, or one header twice, is refused at registration naming `RouteOptions.Protection.SecurityHeadersDisabled`.

`Strict-Transport-Security` follows the resolved scheme: behind a proxy that terminates TLS it is sent when the [forwarded-headers policy](#forwarded-headers-and-trusted-proxies) trusts the peer stating `https`. An edge that already sends it gets a second line unless the field is `off`. `Cross-Origin-Resource-Policy: same-origin` refuses a cross-origin read the CORS layer would grant; set it only on an application no other origin reads.

## CORS

The [`http/cors`](../../http/cors) subpackage provides a dedicated CORS layer:

- [`Service`](../../http/cors/service.go) — policy holder built from a [`Config`](../../http/cors/service.go). A **nil** or **empty** `AllowOrigins` grants no origin: a request from another origin gets no `Access-Control-Allow-Origin` and a preflight is handed on unanswered, so a list built from an environment variable that failed to arrive denies rather than widening into the wildcard. "Allow everything" is written out, `[]string{cors.AllowOriginAll}` (`"*"`) alone, the door for public, credential-less answers. A credentialed configuration holding the wildcard panics, and so does one holding no origin, since credentials with nothing to grant them to can only come from a list that failed to load — unless `Config.AllowOrigin` decides origins. The list is never consulted once a function is set, so a non-empty list beside one is refused, as are a blank entry and `"*"` beside other entries, which it leaves dead. `Config.MaxAge`, a [`bound.Count`](../../bound/limit.go), is written as
  `Access-Control-Max-Age` on every preflight answer: 86400 left out, at least 0, which tells the browser to cache nothing, unlimited refused. `NewService(Config{})` grants no origin; [`RestrictiveService`](../../http/cors/service.go) is the credentialed preset for a named list of origins. The middleware and the three listener doors refuse a nil service by name.
- [`Middleware`](../../http/cors/middleware.go) — takes the service, a nil one refused, and answers a preflight with `204` and applies CORS headers on the happy path. A preflight is an `OPTIONS` carrying an `Access-Control-Request-Method` ([`Service.IsPreflight`](../../http/cors/service.go)), and the middleware answers it only for an allowed `Origin`; a plain `OPTIONS`, or a preflight from an origin that is not allowed, reaches the router instead. `Vary: Origin` is added to every response the chain produces, including one produced for a rejected origin or for a request carrying no `Origin` at all, so a shared cache cannot hand an origin-less body to an allowed cross-origin requester.
- [`RegisterRequestListener`](../../http/cors/listener.go) — subscribes to `kernel.request` with [`RequestListenerPriority`](../../http/cors/listener.go) (`100`), ahead of the security resolution listener ([`security.KernelFirewallListenerPriority`](../../security/listener_priority.go), `50`) and access control ([`security.KernelAccessControlListenerPriority`](../../security/listener_priority.go), `20`), and answers a well-formed preflight from an allowed origin there — which is what makes a preflight to a protected path answerable, since a preflight carries no credential. Its answer ends the dispatch, and it may skip the required listeners behind it, since a preflight runs no handler. A disallowed origin and a bare `OPTIONS` fall through to the security chain untouched. A preflight a listener ahead of it already answered or refused — a `429` from the rate limiter at priority `200` is the case — never reaches it; the response listener decorates that answer with the preflight headers,
  its status untouched: a browser reads a preflight refusal only if it carries them, and an opaque one reaches the page as a bare network failure it cannot tell apart from a rate limit.
- [`RegisterResponseListener`](../../http/cors/listener.go) — subscribes to `kernel.response` with [`ResponseListenerPriority`](../../http/cors/listener.go) (`-100`) so CORS headers reach browsers even when an exception listener replaces the controller response. It carries the `melody.cors` tag, which the application declares on `kernel.response`, so a `kernel.response` listener above it that fails does not stop the decoration: it still adds the cross-origin headers, never the status or the body; on a dispatcher of its own, which declares nothing, that response is served undecorated. It writes into the response and nothing else, so a handler that commits its own headers to the writer before returning — a Server-Sent Events stream, a long poll — is past its reach: a streaming route needs the `Middleware`, which writes the headers to the writer before the handler runs.
- [`RegisterListeners`](../../http/cors/listener.go) — wires both doors, the preflight answer and the response headers, in one call. The middleware decorates the handler path only. The `500` the write step substitutes after the `kernel.response` publish, for a non-zero status outside [200, 999] or a lost session write, and the `500` the outermost guard writes for a panic past the recovery go out undecorated.

An allowlist entry is matched by [`OriginAllowed`](../../http/cors/service.go) in this order: `*` allows every origin; an entry that spells a scheme is compared whole, port included (`https://app.example.com`, or the subdomain form `https://*.example.com`, which matches only that scheme); an entry that spells **no** scheme — `example.com`, `*.example.com` — is compared against the request origin's **host with its port**. A scheme-less entry therefore allows that host under **any** scheme, `http://example.com` included, but only on the port it names: `example.com` matches the portless origin alone, and an entry meaning to admit a port writes it (`example.com:8443`). The port is significant because two ports of one host are two origins to a browser, and a grant that spanned them would extend to anything an attacker can get served from another port of an allowed host — with the credentials [`RestrictiveService`](../../http/cors/service.go) pairs with its list. The scheme-agnosticism
withholds exactly the downgrade protection an allowlist usually exists for, so [`NewService`](../../http/cors/service.go) refuses a scheme-less entry by default, naming `Config.AllowOrigins`, its index and the entry (see [Refused at boot](SECURITY.md#refused-at-boot)). Write the scheme out (`https://example.com`). An entry that writes its scheme and can match no `Origin` a browser sends is refused whatever the other fields, naming the field, its index and the entry: a scheme that is not one (`*://example.com`), a path, query, fragment or user information (`https://example.com/app`), an empty, non-numeric or default port (`https://example.com:443`, which a browser leaves out), or a host that is empty or carries a `*` other than a leading `*.`. `Config.SchemelessOriginsAdmitted` is the door for a service without credentials that means to admit a development origin served over plaintext under its any-scheme reading; a service with `AllowCredentials` and no `AllowOrigin` refuses such an
entry all the same, since its credential would travel over `http://`.

## Route matching

### Precedence

Two routes can both match one path, and which one runs is decided by [`match`](../../http/router.go) on two things only: the candidate with the **higher** `Priority` ([`RouteOptions`](../../http/contract/route_option.go)) wins, and among equal priorities the one **registered first** wins. Specificity plays no part — a static segment does not outrank a parameter, a short pattern does not outrank a catch-all, and the shape of the pattern is never compared. Only routes that match the request in full compete: host, scheme, `locales` and method are filtered before the tie-break, so a sibling registered for a different method is still reached.

Registration order is therefore load-bearing, and getting it wrong produces a route that is unreachable rather than an error:

- `/products/:id?` registered **before** `/products/create` answers `/products/create` itself, with `id` bound to `"create"`. The static sibling is dead code — nothing ever reaches it, and the parameterised handler is handed a path segment it will read as an identifier.
- `/files/*rest...` registered **before** `/files/readme.txt` swallows `/files/readme.txt` the same way: a catch-all is a candidate for every path under its prefix, and being registered earlier is all it takes to win. A catch-all written before the last segment (`/files/*rest.../edit`) is refused at registration, since it swallows the segments after it.
- `priority` overrides both directions: a higher value wins wherever it was registered, and a lower one loses even from the front of the list.

A route that must not be shadowed therefore either goes in first, or says so explicitly:

```go
router.Handle(
    "/products/create",
    createProductHandler,
    http.RouteOptions{
        Name:     "product.create",
        Methods:  []string{nethttp.MethodGet},
        Priority: 100,
    },
)

router.Handle("/products/:id?", showProductHandler, http.RouteOptions{Name: "product.show", Methods: []string{nethttp.MethodGet}})
```

Two routes may share one **pattern** as long as the matcher can tell them apart. Collisions are checked twice at registration ([`registerRoute`](../../http/route_registry.go)): a duplicate name, and a route identical to a registered one in everything the matcher discriminates on — pattern, methods, host, schemes, locales, requirements and priority — because the later one could never be dispatched and would be shadowed silently. A parameter's name takes no part in matching, so the pattern and the requirements are compared with each parameter read by its position: `/users/:id` and `/users/:name`, or `*path...` and `*rest...`, are one route, while an optional parameter, a wildcard segment and a catch-all stay apart. Either collision panics at the registration site, with `route name already exists` or with the refusal naming the identical discriminators; the application aggregates them into one boot report instead of dying at the first duplicate, arming [
`RouteRegistry.InstallBootCollisionRecorder`](../../http/route_registry.go) for its boot window behind a token only the framework can build, any other refused, under which the first registration wins — and on a name collision the route itself stays registered and dispatchable, only the name keeps pointing at the first claimant. The name and the defaults are not part of the dispatch identity: neither participates in matching, so two differently named but otherwise identical routes are still refused. Routes sharing a pattern under different methods, hosts, requirements or priorities are legitimately distinct and stay accepted; when two of them match, the higher priority wins and, at equal priority, the first registered.

### Locale-restricted routes

`Locales` on [`RouteOptions`](../../http/contract/route_option.go) is a whitelist checked against the route parameter named exactly `_locale` — the [`RouteAttributeLocale`](../../http/route.go) constant. A route whose `locales` list and whose pattern contradict each other is **refused at registration**, in both directions, because each shape used to fail in silence:

- declaring `locales` while neither the pattern nor the `defaults` supply `_locale` made the route match **nothing at all** — the whitelist read an empty value and rejected every request, with no panic at registration, no log line at match time, and a `404` indistinguishable from a path that was never registered;
- a `defaults` `_locale` that is not one of the `locales` stands in for an omitted locale and is matched against the list like a client's, so the route never matched without one; it is refused naming the default and the list;
- carrying `:_locale` in the pattern while declaring **no** `locales` list was the inverse: the whitelist returned early, the segment bound whatever the client sent, and the kernel published that unvalidated, client-chosen value as the request's locale to the translator and to every other consumer.

```go
/* works: the pattern binds _locale, so the whitelist has a value to check */
router.Handle("/:_locale/list", listHandler, localizedOptions)

/* refused at registration: "locale" is not "_locale", so nothing supplies the whitelist */
router.Handle("/:locale/list", listHandler, localizedOptions)
```

A wildcard named `*_locale` (single-segment or catch-all) binds it too. A route `defaults` entry now **does** supply it: defaults are merged before the whitelist reads them in [`match`](../../http/router.go), so a route that declares its locale through `Defaults{"_locale": "en"}` is reachable. It was not before — the gate rejected it sixteen lines before the value meant to satisfy it was filled in, while the kernel read the same map *after* the merge, so the router and the kernel disagreed about whether a default counted. Read the matched value back through [`Request.Locale`](../../http/request.go), which the kernel publishes from that same parameter ahead of `kernel.request`, falling back to the configured default locale. A `kernel.request` listener that sets the attribute chooses the locale of a route that names none; the route's own always stands.

### The spelling a route is matched on

The router matches on the escaped path as the client sent it — `URL.RawPath` while it still unescapes to `URL.Path`, else `URL.EscapedPath()`, which alone would re-spell the decoded path whenever the raw spelling carries a byte it does not keep, such as `{` or raw UTF-8 — and unescapes each segment **after** splitting on the separators the client actually sent. An encoded slash therefore stays inside the segment where the client put it: `/admin%2Fusers` is one segment, not two segments reaching the `/admin/users` handler, and a `:param` or a single-segment `*name` never binds it, since a value holding a `/` is one [`GeneratePath`](../../http/url_generator.go) refuses to mint, so `/admin%2Fusers` matches no single-segment route and answers 404; only a catch-all keeps it, as `%2F`. Every other consumer of the path that takes a decision on it reads the same spelling through [`RequestPathAsRouted`](../../http/router_utility.go) — the canonical-path guard in the kernel, the access-control
matcher, the firewall path matcher, the static file server and its exclusion list, the compression exclusion list and the internal-auth endpoint binding — so a rule and a route cannot disagree about which resource an encoded separator names; the kernel's journals still print the decoded `URL.Path`, while the static file server's warnings name the spelling it resolved from. The spelling is not the router's identity to the letter: a segment that unescapes to a literal `%2F` (`%252F`) and one carrying an encoded separator (`%2F`) both read `%2F` here while the router keeps them apart, so a rule spelled with `%2F` names both — a limit written on `RequestPathAsRouted`, kept until a major may change the spelling of rules. Matching the decoded path made `%2F` a segment separator, so one url reached a handler that a proxy or WAF rule written against the raw request line had never seen — which is also why [`GeneratePath`](../../http/url_generator.go) refuses a `/` inside a parameter value.

**A handler mounted in front of the kernel that rewrites the path must rewrite both fields.** `URL.Path` is the decoded path and `URL.RawPath` the spelling the client sent; a rewrite of `Path` alone leaves a `RawPath` that no longer unescapes to it, and the kernel refuses such a request with a 400, unmatched, before it is authorized or handled — the spelling the client sent can no longer be read, and the decoded path would read an encoded separator as a separator. `nethttp.StripPrefix` rewrites both. A handler of its own applies the same edit to `RawPath` whenever it is set, and never clears it: the kernel cannot tell a cleared `RawPath` from a request that carried no escape, so `/api/admin%2Fusers` would reach the `/admin/users` handler:

```go
request.URL.Path = strings.TrimPrefix(request.URL.Path, "/api")
request.URL.RawPath = strings.TrimPrefix(request.URL.RawPath, "/api")
```

A host is compared the way the header is defined: case-insensitively, and with the port significant **only when the route declared one**. A route bound to `example.com` matches `Example.com` and `example.com:8443`; a route bound to `example.com:8443` matches only that port.

A request target that is not a path is not path-routed at all. net/http hands the asterisk-form of `OPTIONS` through as the path `*`, which used to be read as a single segment and offered to every `/:param` route in the application. An empty path is read as the root, so a route registered as `/` answers it.

### Registration is boot-only

The registration door — `Handle(pattern, handler, RouteOptions)`, on a router and on a [`RouteGroup`](../../http/router_group.go) — is **boot-only**, and refuses by name once [`Kernel.ServeHttp`](../../http/kernel.go) has built the handler. The kernel itself has no configuration door after `NewKernel`: its one late door, the framework's `InstallMiddlewares`, which installs the application's pipeline at Boot, is refused once the kernel serves, naming the door.

The route table is a tree of plain maps that every request goroutine reads, so writing to it while requests are in flight is an unrecoverable fatal error rather than a torn read; the kernel's fields are an unsynchronized read on every request. Configuration is compiled once and then served. The **reading** doors are untouched and stay open for the life of the process — [`RouteDefinitions`](../../http/router_introspection.go), `RouteDefinition`, `RouteRegistry` and the introspection surface are read from inside handlers, which is how the openapi document and the route manifest are served.

## Url generation

[`UrlGenerator.GeneratePath`](../../http/url_generator.go) builds a path from a route name and a [`PathOptions`](../../http/contract/url_generator.go)`{Parameters, Query, Fragment}`, and a route's `Defaults` ([`RouteOptions`](../../http/contract/route_option.go)) fill the gaps. A path the kernel would refuse as non-canonical, a parameter of `.` or `..` or a last value ending in a space, or a `_locale`, emitted or the route's default, outside the route's `Locales` (`route locale is not one the route serves`), is answered as an error rather than minted; a failure names the supplied parameters without their values and cuts a failing value at the diagnostic bound:

- A parameter the caller **omits** — a `:name`, a single-segment `*name` wildcard or a catch-all — takes the route default, whatever that default is.
- A `:name` or single-segment `*name` parameter the caller supplies **empty** takes the route default when that default is non-empty; a catch-all supplied empty is emitted empty. This is what keeps a non-trailing optional segment — the shape [`rejectNonTrailingOptionalParameter`](../../http/router.go) admits precisely because its default keeps the segment present — generating a path the matcher answers: `/:locale?/list/:page` with `{"locale": "", "page": "2"}` yields `/en/list/2` under a `locale` default of `en`, not the `/list/2` the router replies to with a `404`.
- With no usable value left, an **optional** segment is dropped and a **required** one fails with `route parameter missing` (`wildcard parameter missing` for a wildcard) or `route parameter may not be empty` (`wildcard parameter may not be empty` for a wildcard) — [`matchPath`](../../http/router_utility.go) refuses an empty segment for a named parameter, and the kernel refuses the `//` an empty wildcard would leave, so emitting one would mint a url this router does not serve.

A requirement declared on a parameter is validated against the value that is actually emitted, catch-all remainders included, so generation and matching agree. A catch-all remainder keeps an encoded separator inside the segment the client put it in: the request path is split on the separators actually sent and each segment unescaped on its own, so `/files/a%2Fb/c` binds `a%2Fb/c` and stays distinguishable from `/files/a/b/c`, which binds `a/b/c`. A percent sign decoded inside a segment is re-escaped as `%25` beside it, so `/files/a%252Fb`, a segment that decodes to the literal text `a%2Fb`, binds `a%252Fb`, apart from the encoded separator's `a%2Fb`, and each bound remainder generates the path it was bound from; a catch-all value a caller builds is read in that bound spelling, each segment written through `url.PathEscape`, so a `%` is `%25` and a slash inside a segment `%2F`. A handler that reassembles a storage key or a proxy target from the remainder unescapes it once,
`url.PathUnescape(value)`, when it wants the literal slash and percent sign: the remainder carries no other escape.

### Absolute urls

`GeneratePath` answers a relative reference: the route's path written by `url.URL`, with every byte a url escapes percent-encoded in a static segment (`/über/:id` answers `/%C3%BCber/…`, `/sale/50%off` answers `/sale/50%25off`; a static carrying a `%XX` escape, `/a%20b`, is refused at registration, statics being matched against the decoded segment, and so is a pattern with an empty, `.` or `..` segment, which no served path carries), then `?` and the query when `PathOptions.Query` carries a key, then `#` and the fragment. [`UrlGenerator.GenerateUrl`](../../http/url_generator.go) answers the same reference behind the application's public base, `MELODY_HTTP_PUBLIC_URL`, whose default is `ApplicationConfig.HttpPublicUrl`; the base is configuration, so a request's `Host` header, which a client chooses, is never read. A base is an `http` or `https` url with a host name, a port from 1 to 65535 if it names one, and no user info, query, fragment or empty, `.` or `..` path segment, judged at boot and refused naming the key or the field, and read back through
`Http().PublicUrl()`, the key, then the field; its trailing `/` is trimmed, an IPv6 zone keeps its `%25` escape and a path it carries (`https://example.com/app`) is joined before every route's path with one `/`, so `/products` answers `https://example.com/app/products`. `GeneratePath` does not carry that prefix. A route whose `Host` or `Schemes` the base does not match, by the router's own rule, is an error naming both, since the base's address would not reach it; `GeneratePath` answers its path whatever the base. With no base set, `GenerateUrl` answers an error naming `MELODY_HTTP_PUBLIC_URL` and the route: nothing at boot knows that a handler will ask for an absolute url.

## HTTP method semantics

- [`HEAD`](../../http) requests are matched against explicit `HEAD` routes and also against `GET` routes: unless the route it matches names `HEAD` itself, the route a `GET` would take answers it, so a catch-all open to every method does not hide a `GET` route of a higher priority. When a `GET` route handles a `HEAD` request, Melody keeps the same status code and headers as the `GET` handler while suppressing the response body when the kernel writes the response ([`response_writer.go`](../../http/response_writer.go)).
- [`OPTIONS`](../../http) responses may be generated automatically by the HTTP kernel when a path matches but the incoming method does not map to a userland handler.
- The `Allow` header is derived from the methods registered for the matched path. When `GET` is registered, `HEAD` is also advertised in `Allow`.

## Middleware ordering

The chain is ordered by [`orderDefinitions`](../../http/middleware/pipeline/builder.go) and applied by [`wrapWithMiddlewaresRecording`](../../http/router_utility.go), which wraps from the last element inwards — so the **first** element of the built chain is the **outermost** one. The contract that follows:

- A **higher** priority value sits **further out**: it wraps everything after it, so it runs earlier on the way in and sees the response last on the way out. This is the one direction of every priority of the framework, `RouteOptions.Priority` and `ListenerConfig.Priority` included. [`Use`](../../application/http_middleware.go) registers at the `Priority` of its `MiddlewareRegistration`, whose zero value is `MiddlewarePriorityDefault` (`0`).
- The kernel calls every `Middleware(next)` again on **every request** to build that request's chain, so state kept in the closure between `func(next Handler) Handler` and the returned `Handler` lives for one request only. State shared across requests (a counter, a cache, a client) is built outside that closure: in the `MiddlewareFactory`, which runs once per build, or in the value the middleware is a method of, as the built-in ones do.
- Middlewares registered at **equal priority** run in **registration order**, the first registered being the outer one. The tie-break is the registration rank, not the definition's name.
- `before` / `after` edges declared on a [`pipeline.HttpMiddlewareDefinition`](../../http/middleware/pipeline/definition.go) **override both**: they are topological constraints, and a definition is only ordered against its equals once everything it must follow has been placed. An edge naming a definition that is not in the pipeline fails the build with `middleware pipeline has missing references`, and a cycle fails it with `middleware pipeline has a cycle`; both panic when Run builds the serving chain, before the server listens, rather than shipping a silently reordered chain; `Boot` alone does not build it. `Builder.Add` appends the definitions in order, copying each one's lists, and panics naming the position of a definition with an empty `Name` or an `EnabledEnvironments` entry no configuration admits, which would leave the middleware off everywhere.
- Definitions sharing a name and admitted by the same environment and group must **agree** on `AllowDuplicates`, whatever their order: all allowing duplicates run side by side, all single keep the earliest and report the later ones inactive (`skipped: duplicate definition`), a definition a `ReplaceExisting` one takes the place of reported inactive as `replaced: by a later definition`, and a disagreement fails the build and the description with `middleware definitions of one name disagree on AllowDuplicates`, naming the name and the two positions, so no registrar can duplicate a middleware its owner declared single. Definitions that allow duplicates must agree on `Priority` too, refused with `middleware definitions of one name disagree on Priority`. Definitions a different environment or group admits are not compared. A `ReplaceExisting` definition takes the place of the one earlier definition of its name; it is refused over a name admitted more than once (`middleware definition
  replaces a name admitted more than once`), and a definition setting both `ReplaceExisting` and `AllowDuplicates` is refused whatever the environment and group (`middleware definition both replaces an existing one and allows duplicates`).
- The chain decorates the handler path only: a response a `kernel.request` listener produced is written without it, so a decoration that must reach every response belongs to a `kernel.response` listener.
- The default pipeline is `security_headers` (`2000`), then `static` (`1000`), then what the application registers; `ApplicationConfig.SecurityHeaders.Disabled` leaves `static` alone (see [Security headers](#security-headers)).
- The first `kernel.response` or `kernel.terminate` listener that fails ends that dispatch, which the kernel journals: the published response is still written, and of the listeners behind the failure only the tagged ones run. Behind an application the CORS decoration (`melody.cors`), the security headers (`melody.security_headers`) and the access log (`melody.access_log`) are among them, the decorations adding headers only; a listener of the application's own runs there when it carries a tag `ApplicationConfig.Events` declares, and replaces the response only through `ListenerConfig.Failure.ReplacesResponseAfterFailure`, the kernel writing a warning either way (see [EVENT](EVENT.md#writing-a-response-after-a-failure)). A listener of either event journals its own failure and returns nil.
- An answer or a refusal on `kernel.request`, and an answer on `kernel.controller` or `kernel.exception`, ends that dispatch: the first responder wins, while `kernel.response` replaces in turn. A decision ahead of a required listener answers 500 unless its listener declares `Failure.MaySkipRequiredListeners`, which the rate limit request listener, the cors preflight listener, the firewall listener and access control declare.
- The same door guards a write after a failure on `kernel.request`, `kernel.controller`, `kernel.response` and `kernel.exception`: a tagged listener's answer or refusal is ignored with the refused warning unless it declares `Failure.ReplacesResponseAfterFailure`, and a required listener that did not run, a second decision or an answer that leaves no response answers 500 in every case (see [EVENT](EVENT.md#writing-a-response-after-a-failure)).
- A refusal standing on `kernel.request` when the dispatch failed ahead of a required listener answers 500 in every environment; in development the message names the refusal first, then the failure (`refused: 403 not you; then: …`).

Position is not cosmetic, because a middleware that answers a request itself — returning a response without calling `next` — **short-circuits everything inside it**. Nothing ordered further in observes that request at all: no rate-limit accounting, no compression, no header the inner middleware would have added. The framework's own static middleware is one of those: [`StaticMiddleware`](../../http/middleware/static.go) returns the file it resolved and never calls `next`, so any middleware that must also apply to static assets has to sit **outside** it.

That static middleware is contributed as a default definition ([`defaultDefinitions`](../../application/http_middleware.go)) at a priority **above** the one `Use` registers at, which puts it **outside everything `Use` registers**, inside only `security_headers` (`2000`): a request for a file that exists is answered there and nothing registered through the application observes it, so a rate limiter does not spend a client's budget on the forty assets of one page and an authentication middleware does not guard the stylesheet of its own login page. The cost is the other side of that: a static response is not compressed and does not reach an access log written as a middleware. A middleware that must also apply to static assets is registered through [`Use`](../../application/http_middleware.go) with a `MiddlewareRegistration.Priority` above the static one; an application that wants a directory served *behind* its own middleware registers a file server of its own, which sits inside the
built-in one and receives only what that one declines — and names that directory in [ `MELODY_STATIC_EXCLUDED_PATHS`](#excluded-path-prefixes) so the built-in one does decline it. `debug:middleware` describes what the chain would be without building it, and under `--build` runs an inspection build of its own; a console process never builds the serving chain. Read the order from the command's own listing rather than inferring it from the registration sites.

## Controller return contract

Controller functions wired through [`ControllerHandler`](../../http/router_utility.go) must return a first result that implements [`httpcontract.Response`](../../http/contract/response.go). The first result is not restricted to the concrete [`Response`](../../http/response.go) type; any implementation of the response contract is accepted.

The response's status must be a final one, within 200 to 999: an informational status, 101 included, is refused before anything is written and answered as the rendered 500, since a response object cannot hand the connection over. A handler that upgrades the connection writes 101 on the `ResponseWriter` and hijacks it.

For JSON-body endpoints, [`JsonHandler[RequestBody](handle, JsonHandlerConfig)`](../../http/typed_handler.go) wraps a handler so the framework decodes the request body into `Req` and runs the container validator before calling `handle(runtime, request, body)`; a decode/validation failure returns an error, or a caller-supplied response shape via `JsonHandlerConfig.ErrorResponder`, whose responder is handed a `JsonHandlerRefusal{Status, Message, Cause}`, the failure itself its cause and the status the one the framework would answer: the http exception's, 503 for a failure answered unavailable, 500 for any other error (a validator that could not run), and a server failure the responder answers is still logged at Error. This removes the per-handler decode-and-validate block. The body is read through the same door `Request.BindJson` is, so a body that is not [JSON](#json-body-media-type) answers 415, the configured body limit answers 413, the decoder's own diagnosis travels as the refusal's
cause, and a nil or empty body carrying the JSON type is refused by name. A body read whole is restored, `Body` and `GetBody` both, as the form read restores it, so a second `BindJson` or a later reader sees the same bytes. Validation travels the error body: the per-field detail reaches the client under `validationErrors` and a rule-wiring fault is recorded at error rather than at warning.

[`HandleJson[RequestBody](routeHandler, pattern, handle, RouteOptions, JsonHandlerConfig)`](../../http/typed_handler.go) is `JsonHandler` and `Handle` in one call, on a router or a group, and declares `RequestBody` as the route's `RouteOptions.RequestType`; options already declaring another type are refused with `the route options declare another request type than the handler binds`, naming the pattern and both types. A route whose handler wraps `JsonHandler` behind a check of its own declares the type itself: `RouteOptions{RequestType: reflect.TypeFor[CreateRequest]()}`. A declared type is read at boot against the application's validator, in every mode, and a `validate` tag no value can pass refuses the boot naming the route (see [rule-declaration faults](VALIDATION.md#constants)); an undeclared type is found by its first request, as before. `RequestType` protects nothing and has no off value, so it is a field of `RouteOptions`, not of `Protection`. The responder runs under the
kernel's containment discipline, and cannot turn a refusal into a success — a responder that answers no response leaves the original refusal standing, where returning `(nil, nil)` used to be read by the kernel as a handler that answered nothing and served an empty 204. A nil handle is refused at construction, a nil `ErrorResponder` leaves the refusals to the framework, and a body that is only a JSON `null` is refused as empty, by every JSON binding and whatever the target, a struct included. A refusal the framework would answer 5xx is logged at Error when the responder answers it, and also when the responder fails with an error of its own, which the kernel then answers and logs beside it.

## The error body

Every error the framework renders answers with one body, whichever path rendered it — the built-in `kernel.exception` listener, the kernel's final step, and [`JsonErrorResponse`](../../http/response.go), which the security entry points answer through. The JSON body is the error envelope: the status, the moment under `time` and an `error` object carrying the message ([`ErrorResponsePayload`](../../http/response.go)):

```json
{
    "status": 422,
    "time": "2026-08-21T12:00:00Z",
    "requestId": "b2f6…",
    "error": {
        "message": "validation failed",
        "code": "order.invalid",
        "key": "error.order.invalid",
        "parameters": { "orderId": 7 }
    },
    "validationErrors": [ { "field": "email", "message": "…", "code": "…" } ]
}
```

`requestId` appears where the request is known, and the same value travels on the `X-Request-Id` header. The `error` object carries the message, and the client-facing identity of an http exception built through [`exception.NewHttpError`](../../exception/http_exception_new.go): `code`, a stable value a client branches on, `key`, a translation key, and `parameters`, the values it is rendered with, each left out when empty and passed as given — the framework translates nothing, so a client reads the code and translates the key without parsing the message. An http exception built with `HttpErrorConfig.RetryAfter` is served with the `Retry-After` header, in whole seconds rounded up, on the JSON, html and plain-text bodies alike, the kernel's final step included; an application's own `kernel.exception` listener that builds its own response copies it with [`SetRetryAfter(response, httpException.RetryAfter())`](../../http/response.go). A 401 built with `HttpErrorConfig.Challenge` is served
with the `WWW-Authenticate` header the same way, copied by an application's own listener with [`SetChallenge(response, httpException.Challenge())`](../../http/response.go). An error carrying [`exception.MarkInfrastructureFailure`](../../exception/infrastructure_failure.go), returned or panicked by an application's storage, cache or handler, is answered `503 service unavailable` with `Retry-After` where an unmarked one is a `500`, unless an http status answers outside what the mark wraps, which is kept; a store's own status beneath the mark is not served. Its delay is the kernel's, [`ApplicationConfig.HttpKernel.UnavailableRetryAfter`](../../application/application_new.go) or `MELODY_HTTP_UNAVAILABLE_RETRY_AFTER`, 5s when left out, 1s to 1h in whole seconds, carried on the event as `KernelExceptionEvent.UnavailableRetryAfter()`; a listener that answers through `RenderExceptionResponse` passes it in `ExceptionRenderOptions.UnavailableRetryAfter`, one that builds its own response asks
`exception.AnswersUnavailable` and sets the header with `SetRetryAfter`, and a firewall answers its own refusal with its own delay. A panic whose value carries the mark is answered and recorded the same way, at Error, as is a store's 4xx beneath the mark. A browser client on another origin reads the header only when the cors policy lists it in `ExposeHeaders`, empty by default. In debug mode `context` and `cause` join the `error` object. The per-field validation detail appears under `validationErrors`, beside the `error` object — the public half of an http exception's context, the one key the listener copies into the body — projected so an entry blaming the rule DECLARATION keeps its field, message and code and loses the internal context naming the developer's own typo (see the validation document's rule-declaration faults). v1/v2 spell that key `errors`; the v3 and v4 name is deliberate. The JSON, text/plain and html bodies carry it: the html page writes the status, the message and
the request id, then the other entries escaped in a `<pre>` block, `code`, `key`, `parameters` and `validationErrors`, and `context` and `cause` in debug mode. [`JsonErrorResponseFor`](../../http/response.go) writes the same envelope, unnegotiated, with the status, the time, the message and the id of the request it is given; `JsonErrorResponse` is the same without the request.

The body is negotiated the way the success path negotiates: a client that prefers html receives the html error page carrying the status, the message, the request id and the same details, all escaped; anything else goes through the serializer manager resolved against the joined `Accept` lines, serialized under a recover so an application serializer dying on the error payload cannot raise a second panic out of the kernel's recovery defer. The one deliberate asymmetry is fail-closed: an `Accept` header that refuses every available media type keeps the error's **own** status with the default JSON body, where the success path answers `406` — an error status is the signal itself, and masking a security refusal behind not-acceptable would hide it from the client that has to react to it. A runtime without a serializer manager, a failing serializer and an unmarshalable payload all fall back to the default JSON body under the same rule: an error response always exists. Every error response
carries `Vary: Accept`, as does every success body the serializer manager chose, its `406` and the default it fell back to included, merged with the `Vary` values already present, so a shared cache never serves one client's representation to another; [`http.AddVary(response, field)`](../../http/vary.go) is the same door for a handler or an entry point of the application's own that negotiates, with `http.HeaderAccept` the field. A client that negotiated `text/plain` is not handed the envelope as the serializer would write it: the renderer writes the status and the message first, on one line, then the request id where the body carries one, the time and the remaining entries in key order, the error object's own entries among them, each written as the plain-text serializer writes a value, a struct by its JSON names, a `json.Marshaler` by its JSON, a map indented beneath its key, a list one item per line, under the serializer's default bounds, with every key spelled as words. A control
character in the message, a key or a value is spelled as its escape: the C0 ones, DEL, the C1 block and the Unicode line and paragraph separators U+2028 and U+2029; an invisible rune that belongs to the text, a zero-width joiner of an emoji sequence or a script, a bidirectional mark of Arabic or Hebrew, is kept as written, unlike in the journal and the other diagnostics, which escape the zero-width U+200B–200F, the bidirectional controls U+202A–202E and the isolates U+2066–2069 too. The success path reads the same, since the plain-text serializer writes a structured result as lines. Any serializer whose content type has the `text/plain` media type takes that door. The kernel's own refusals take the same renderer: the `405` of a method the matched path does not declare, which keeps its `Allow` header, and the `404` answered when no not-found handler is set.

The success half of the standardization — a data envelope over handler results — deliberately ships with the feature train; nothing about successful responses is enveloped today.

## HTTP/2 and the write timeout

An application that serves `HttpHandler()` through its own HTTP/2 server sees one difference: at the `WriteTimeout` of that server, `net/http` cancels the request context exactly as when the client leaves. A slow handler that returns the error of its context is then logged as `request cancelled by client`. Compare the duration with the timeout before blaming the client.

## The error decision

One mechanism decides what an error answers: `kernel.exception` listeners, in priority order. The kernel raises an error it meets, a handler's, the not-found handler's or a recovered panic's, through that one path:

- **The first responder wins.** `KernelExceptionEvent.SetResponse` ends the dispatch, so a listener below the one that answered never runs. A listener that must see every error sits at a higher priority, and one that only observes there — reporting, metrics — journals its own failure and returns nil, since the first listener that fails ends the dispatch and the renderer behind it would not run; one that needs the final response listens on `kernel.response`, which every error response passes through. A listener that does not call `SetResponse` declines, and the next one decides.
- **The built-in listener answers last.** The kernel installs it when `ServeHttp` builds the handler, at [`BuiltInExceptionListenerPriority`](../../http/exception_listener.go), the lowest priority there is, and it journals an error no producer filed and answers with [`RenderExceptionResponse`](../../http/exception_listener.go), reading debug mode from the runtime's configuration on each dispatch. An application listener that wants the framework body for some errors calls that renderer, and leaves the others alone. Kernels sharing one dispatcher install one listener. A console builds no handler, so the listener is not on its dispatcher, and `debug:events` names it among the serving-process listeners; nothing on the cli path raises `kernel.exception`.
- **The floor is reserved.** A `kernel.exception` listener registered at that priority once the built-in is installed could never run, so `AddListener` refuses it by name; one registered before keeps running first.
- **A `kernel.request` listener refuses.** [`KernelRequestEvent.Refuse`](../../http/kernel_event.go) ends the request before its handler and raises the error on this same path, with the record filed before the dispatch, so it does not depend on who answers; the first refusal is the decision, and `Refusal` reads it. A listener answers or refuses: doing both panics by name, in either order, and the request gets the kernel's fail-closed 500, as `Refuse` with a nil error does. A listener that answers stands aside on `nil != Refusal()`. The security listeners and the rate limiter refuse this way. A later refusal is ignored; a listener running after a failure refuses only through `ListenerConfig.Failure.ReplacesResponseAfterFailure`, its refusal replacing the decision standing. A typed-nil error is refused by name like a nil one, since reading it as no refusal would serve a request the caller meant to refuse.
- **A firewall door answers or refuses.** A firewall's [sign-in and sign-out doors](SECURITY.md#sign-in-and-sign-out-doors) are served on `kernel.request`, with no route: [`Router.DeclareRouteDefinition`](../../http/router.go) publishes a definition no handler answers, `Match` names it on its own path and methods, so the request carries the route name and leaves no `no route matched` record, a record the kernel writes only when it answers its own 404, never for a path a middleware such as the static one served, and [`Router.RoutesClaimingPath`](../../http/router.go) is what the boot refusal of a route on that path asks.
- **The final step covers the rest.** When the dispatch failed, a listener returned an error or panicked, which ends the dispatch before the built-in listener, or propagation stopped with no response, the kernel renders the error itself with the built-in listener's renderer, so it keeps its own status: a panicking observer does not turn a 404 into a 500. An application answer is served only when no listener failed. A response a listener set before it failed is half made: it is closed and not served, and the record names its status and `Content-Type`, never its body. Only a renderer that panics too answers the static 500.

## Usage

The example below demonstrates:

- implementing an `applicationcontract.HttpModule`,
- registering routes on a group using [`Router.Group`](../../http/contract/router.go),
- returning a JSON response,
- returning a redirect response using the URL generator.

```go
package main

import (
    nethttp "net/http"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

const pingRouteName = "example.api.ping"

type ExampleHttpModule struct{}

func (instance *ExampleHttpModule) Name() string {
    return "example.http"
}

func (instance *ExampleHttpModule) Description() string {
    return "example http routes"
}

func (instance *ExampleHttpModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    router := kernelInstance.HttpRouter()

    api := router.Group(
        httpcontract.GroupConfig{
            PathPrefix: "/api",
            NamePrefix: "example.api.",
        },
    )

    api.Handle(
        "/ping",
        handlePing(),
        http.RouteOptions{Name: "ping", Methods: []string{"GET"}},
    )

    api.Handle(
        "/go-to-ping",
        handleRedirectToPing(),
        http.RouteOptions{Name: "redirect_to_ping", Methods: []string{"GET"}},
    )
}

func handlePing() httpcontract.Handler {
    return func(
        _ containercontract.Runtime,
        _ nethttp.ResponseWriter,
        _ httpcontract.Request,
    ) (httpcontract.Response, error) {
        response, jsonResponseErr := http.JsonResponse(
            200,
            map[string]any{
                "pong": true,
            },
        )
        if nil != jsonResponseErr {
            return nil, jsonResponseErr
        }

        return response, nil
    }
}

func handleRedirectToPing() httpcontract.Handler {
    return func(
        runtimeInstance containercontract.Runtime,
        _ nethttp.ResponseWriter,
        _ httpcontract.Request,
    ) (httpcontract.Response, error) {
        urlGenerator := http.UrlGeneratorMustFromRuntime(runtimeInstance)

        path, generateErr := urlGenerator.GeneratePath(
            pingRouteName,
            httpcontract.PathOptions{},
        )
        if nil != generateErr {
            return nil, generateErr
        }

        return http.RedirectFound(path), nil
    }
}

var _ applicationcontract.HttpModule = (*ExampleHttpModule)(nil)
```

## Server-Sent Events

A `GET` route answers `HEAD` too, unless `MethodPolicy.HeadFallbackDisabled` is set, and a stream opened by a `HEAD` may outlive its client: the answer is complete at its header, so the client reuses the connection and `net/http` no longer sees it leave. A stream handler answers `HEAD` before it subscribes, as the sample below does.

Who may open a stream is decided once, when the request arrives. A sign-out, a changed password or a role taken away later does not end a stream that is already open. Where that matters, read the authority again on a timer inside the handler and return when it no longer holds, as [the example application](../../.example/README.md) does.

Handlers receive the raw `nethttp.ResponseWriter`, so they can stream a long-lived response instead of returning a buffered one. A returned response is not flushed while its body is read, so a slow body, an upstream's event stream relayed through `SetBodyReader`, reaches the client late: write such a stream yourself. [`NewServerSentEventWriter`](../../http/server_sent_event.go) sets the `text/event-stream` headers and flushes after every [`Send`](../../http/server_sent_event.go). It refuses three things before it commits the response, because after the commit nothing can be answered any more: a response whose headers were already written, a connection that cannot really flush, and a writer chain whose `Unwrap` reaches itself or runs past 65,536 writers, which `ResponseController` would walk without end. The capability probe reads THROUGH the kernel's response-writer wrapper rather than at it — that wrapper always carries a `Flush` method and forwards it only when its own delegate can
flush, so an assertion made at the wrapper always succeeded. The returned writer is **safe for concurrent use**: the natural shape of a stream is a handler emitting events beside a ticker emitting keepalives, and a `net/http` ResponseWriter is not. It must not outlive the handler — that is what the hub exists to make unnecessary. A frame that failed partway poisons the writer, and every later call is refused rather than appended onto torn bytes.

The server's `WriteTimeout` is armed by `net/http` ONCE, absolute from the moment the request line was read, so a stream that lives longer than it loses the first event published after it: every write fails from then on, the handler learns it only when that event arrives, and the connection is cut under a client that still believes it open. [`ServerSentEventWriterConfig.WriteBudget`](../../http/server_sent_event.go) makes the writer re-arm the deadline before every frame, the budget from the moment the frame is written, through a `ResponseController` that reaches the connection through whatever wrapped the writer — the kernel's recording writer included. A stream that keeps writing keeps living; a client that stops reading is cut one budget after the first frame the socket can no longer buffer — which is not the first frame it did not read: small frames at a slow cadence sit in the kernel buffers for a long time, so a stalled client holds its connection until they fill, and an absolute
bound on a stream's life is the handler's to declare, not the deadline's. The budget is 30s when left out, at least 1ms, and is resolved before the headers are committed, so a refused one is answered as the door's error; the budget to hand in is usually the server's own `WriteTimeout`, read off `request.Context().Value(nethttp.ServerContextKey)`, and an idle stream needs a keepalive ticker beside the events so it re-arms too. `bound.UnlimitedDuration()` leaves the deadline as the server armed it, the fail-open state the budget exists to close, and a writer the controller cannot reach the connection through takes every frame as it did without a budget.

`Send` refuses the shapes the grammar reads as something other than what the caller wrote: an event carrying a **name and no data** (the grammar discards such a frame without dispatching anything, so the listener the caller named never fires), an id or a name that would collapse to empty once its control bytes are removed, and a negative `Retry`. A zero `Retry` is the field's own zero value and means unset; a caller asking for an immediate reconnect names one millisecond. `Comment` deliberately ends the **frame** rather than the line: the blank line is what makes a comment-only keepalive observable to a client reading frame by frame, which is the point of the preamble a stream flushes at subscription time. The hazard a single newline would avoid — a keepalive landing between the fields of a half-built event — cannot arise, because `Send` composes every frame whole and writes it under the lock. A streaming handler returns `(nil, nil)` when the client disconnects (detected via
`request.HttpRequest().Context().Done()`); the kernel writes nothing further because it only writes a response when one is returned.

A hub refuses the same shapes: `Broadcast` and `DeliverLocal` answer 0, log an error, and hand the event to no subscriber, a websocket client among them, and to no backplane.

[`ServerSentEventHub`](../../http/server_sent_event_hub.go) is an optional topic-keyed fan-out registry: [`Subscribe`](../../http/server_sent_event_hub.go) returns a buffered subscriber, its buffer the hub's `SubscriberBuffer` unless its [`SubscribeOptions`](../../http/server_sent_event_hub.go)`.Buffer` declares its own (at least 1, unlimited refused, a refusal answered as `Subscribe`'s error naming `SubscribeOptions.Buffer`; a closed hub answers a closed subscriber and no error), [`Broadcast`](../../http/server_sent_event_hub.go) delivers an [`ServerSentEvent`](../../http/server_sent_event.go) to every subscriber of a topic (non-blocking — a full subscriber buffer drops the event), and [`Unsubscribe`](../../http/server_sent_event_hub.go) removes and closes it. This pairs naturally with the message bus: a message handler can `hub.Broadcast(runtimeInstance, topic, event)` so domain events become real-time pushes. `Broadcast` takes the runtime of the request, the command or the delivery
it runs in, a nil runtime panicking with `door` `http.ServerSentEventHub.Broadcast`, and hands it to the backplane's `Publish(runtimeInstance, topic, event)`: the replication runs under that runtime's context, so a broadcast whose context is done still delivers to this instance's subscribers and is not replicated, the backplane's refusal counted in `BackplaneFailures`. A broadcast that must outlive its request is handed `runtime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context()))`.

Two framework-internal doors sit under this package's boundary refusals. [`internal.ValidateTrustedProxyList`](../../internal/trusted_proxy.go) is the one reader of a trusted-proxy list's shape, consulted by `NewKernel` over `KernelConfig.ForwardedHeadersPolicy` and by `NewForwardedClientIpResolver` so the same typo is refused wherever the list is ingested; an empty entry is skipped, because a list split from an environment variable carries a trailing empty field. [`internal.RefuseNonJsonOutputTarget`](../../internal/atomic_file.go) and [`internal.WriteFileAtomically`](../../internal/atomic_file.go) are the one way a generated JSON artifact lands — the refusal that stops a mistyped `--out` from destroying someone's source, and the temp-file-and-rename that leaves the previous artifact intact when a write dies partway. `melody:routes:manifest` and `melody:openapi:generate` both write through them.

Give the hub a journal through [`ServerSentEventHubConfig.Logger`](../../http/server_sent_event_hub.go), fixed at construction: a hub built before the application's logger exists is built in a service provider that resolves it. Without one it reports them on the emergency logger, standard error, outside the application's journal: a backplane outage that stops cross-node delivery is never silent. A publish failure is recorded at error and a subscriber's **first** drop at warning — the later ones are not, because a consumer that stopped reading drops every event from then on. [`CloseWithContext`](../../http/server_sent_event_hub.go) is the hub's one close, the door the container's ordered teardown recognises, so a hub registered as a service is released with everything else; a nil context is refused (`the close context is nil`, `door` `ServerSentEventHub.CloseWithContext`). [`IsClosed`](../../http/server_sent_event_hub.go) answers the difference between a closed hub and an ordinary end
of stream, which a caller's `range` over `Events()` cannot see. `CloseWithContext` closes the backplane it owns, waits under its context for the publishes already past its closed check, and refuses to take a new backplane afterwards; `SetBackplane` refuses to install a different backplane over a live one, and re-installing the one it holds changes nothing when that backplane carries an identity (a pointer, as the shipped ones are; a value of a non-comparable type is never the same and is refused as another) — the hub is the only holder of that reference, so an overwrite would orphan the previous one, and closing it from this door cannot be the remedy because the shipped backplanes clear themselves from the hub as the first step of their own `CloseWithContext` and would re-enter it to clear the one just installed. A nil or typed-nil backplane is refused by panic (`the server-sent event hub is handed a nil backplane`, `door` `ServerSentEventHub.SetBackplane`, `clearDoor`
`ServerSentEventHub.ClearBackplane`): clearing is [`ClearBackplane`](../../http/server_sent_event_hub.go)'s, always allowed, on a live hub and on a closed one, since that re-entry is exactly what a backplane's `CloseWithContext` performs. A shipped backplane clears itself through [`ClearBackplaneIfCurrent`](../../http/server_sent_event_hub.go), which clears only while the backplane handed is still the one installed and otherwise answers nil and leaves the hub as it is, so closing a backplane that was cleared and replaced never uninstalls its successor. The hub is built with a [`ServerSentEventHubConfig`](../../http/server_sent_event_hub.go): `SubscriberBuffer`, the capacity of every subscriber's channel, 16 when left out and at least 1, unlimited refused, a refusal panicking naming the field; and `Logger`, nil the emergency logger, a typed nil refused naming `ServerSentEventHubConfig.Logger` (the [optional dependency](./CONTAINER.md#optional-dependencies) rule).

### Slow consumers

A subscriber that does not drain its channel never holds the broadcaster: `Broadcast` and the backplane's delivery hand each subscriber the event without waiting, and what happens to a full one is the overflow policy, [`ServerSentEventOverflow`](../../http/server_sent_event_hub.go), set on `ServerSentEventHubConfig.Overflow` and overridden per subscription through `SubscribeOptions.Overflow` (absent: the hub's; an unknown value refused naming the field).

| policy                                     | a full subscriber                                                                                                                                | its client                                                  |
|--------------------------------------------|--------------------------------------------------------------------------------------------------------------------------------------------------|-------------------------------------------------------------|
| `ServerSentEventOverflowDrop`, the default | misses that event, counted in `DroppedCount`, one warning per subscriber                                                                         | keeps its stream, with a gap it cannot see                  |
| `ServerSentEventOverflowDisconnect`        | is removed from the hub and its channel closed, the event counted as dropped, one warning; `ServerSentEventSubscriber.Overflowed()` answers true | sees the stream end and reconnects from its `Last-Event-ID` |

The hub counts its subscribers when asked to: `ServerSentEventHubConfig.MaxSubscribers` caps the process, `MaxSubscribersPerTopic` each topic, both unlimited when left out and at least 1; `Subscribe` past a cap answers an error naming the field and the limit whose chain holds [`ErrServerSentEventHubFull`](../../http/server_sent_event_hub.go), which a handler answers `429`, and an `Unsubscribe` or a disconnect frees the place. The cap that protects a process from one client is per account and is the application's: the hub's caps bound the process whatever the accounts. The message bus's in-memory queue has its own door for a slow consumer, [`InMemoryTransportConfig.SendTimeout`](./MESSAGEBUS.md), and a websocket stream its per-connection write timeout ([the websocket readme](../../../integrations/websocket/v4/README.md)).

```go
func StreamHandler(hub *http.ServerSentEventHub) httpcontract.Handler {
    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        if nethttp.MethodHead == request.HttpRequest().Method {
            return http.EmptyResponse(nethttp.StatusNoContent), nil
        }

        /* before the writer, which commits the 200: a refusal after it no longer reaches the client */
        subscriber, subscribeErr := hub.Subscribe("demo", http.SubscribeOptions{})
        if true == errors.Is(subscribeErr, http.ErrServerSentEventHubFull) {
            return http.JsonErrorResponse(nethttp.StatusTooManyRequests, "too many open event streams"), nil
        }
        if nil != subscribeErr {
            return http.JsonErrorResponse(nethttp.StatusInternalServerError, "the event stream is unavailable"), nil
        }
        defer hub.Unsubscribe(subscriber)

        serverSentEventWriter, serverSentEventErr := http.NewServerSentEventWriter(writer, http.ServerSentEventWriterConfig{})
        if nil != serverSentEventErr {
            return http.JsonErrorResponse(nethttp.StatusInternalServerError, "streaming is not supported"), nil
        }

        /* below the server's write timeout, 30s by default, past which HTTP/2 resets an idle stream */
        keepalive := time.NewTicker(15 * time.Second)
        defer keepalive.Stop()

        requestContext := request.HttpRequest().Context()
        for {
            select {
            case <-requestContext.Done():
                return nil, nil
            case <-keepalive.C:
                if commentErr := serverSentEventWriter.Comment("keepalive"); nil != commentErr {
                    return nil, nil
                }
            case event, open := <-subscriber.Events():
                if false == open {
                    return nil, nil
                }
                if sendErr := serverSentEventWriter.Send(event); nil != sendErr {
                    return nil, nil
                }
            }
        }
    }
}
```

The example application wires an `ServerSentEventHub`, an `/events/stream` Server-Sent Events endpoint (`handler/event/stream_handler.go`), and an `/events/publish` endpoint (`handler/event/publish_handler.go`) that dispatches a message through the bus to a handler which broadcasts to the hub.

### Behind a load balancer

`ServerSentEventHub` keeps its subscribers in process, so a plain `Broadcast` only reaches clients connected to **this** instance. When the application runs on several instances behind a load balancer, attach an [`ServerSentEventBackplane`](../../http/server_sent_event_hub.go) with [`SetBackplane`](../../http/server_sent_event_hub.go): `Broadcast` then also replicates the event to the other instances, each of which delivers it to its own subscribers via [`DeliverLocal`](../../http/server_sent_event_hub.go). A backplane's `Publish(runtimeInstance, topic, event)` refuses a done context before it encodes the event, and its own call timeout caps the round trip within that context. The backplane tags every event with a per-instance origin and ignores the echo of its own broadcasts, so nothing is delivered twice. A shipped backplane carries one wire, [`ServerSentEventBackplaneMessage`](../../http/server_sent_event_backplane_message.go), the origin, the topic and the event under its JSON
names `id`, `event`, `data` and `retry`, marked with the format version: [`EncodeServerSentEventBackplaneMessage`](../../http/server_sent_event_backplane_message.go) writes it and [`DecodeServerSentEventBackplaneMessage`](../../http/server_sent_event_backplane_message.go) reads it by its exact keys, a message an instance of the third major published translated when the supported versions list `FormatVersion3`. Clearing the backplane — [`ClearBackplane`](../../http/server_sent_event_hub.go), under the deadline of its caller, a shipped backplane's `CloseWithContext` handing its own — waits for the broadcasts still inside it, so it can be closed with nothing inside, and answers the context's error when the deadline ended the wait; a nil context is refused (`the clear context is nil`, `door` `ServerSentEventHub.ClearBackplane`). Concrete backplanes ship in [`integrations/rueidis`](../../../integrations/rueidis) (Redis pub/sub) and [`integrations/amqp`](../../../integrations/amqp) (fanout
exchange); the WebSocket integration shares the same hub, so it fans out the same way. Without a backplane, pin clients to an instance with sticky sessions and accept that an event only reaches that instance. Replication is best-effort like local delivery; [`BackplaneFailures`](../../http/server_sent_event_hub.go) counts broadcasts that could not be replicated. After [`CloseWithContext`](../../http/server_sent_event_hub.go) the hub stops replicating — a `Broadcast` during or after a graceful stop delivers to nobody locally and is not pushed to the backplane.

## Route manifest

Routes can be exported to a frontend-facing JSON manifest, so a TypeScript/JavaScript client generates URLs by route name instead of hardcoding paths. A route opts in by setting the [`RouteAttributeExpose`](../../http/route.go) attribute to `true` in its route-options attributes — the helper [`ExposedRouteAttributes(zone)`](../../http/route.go) builds that map, optionally tagging the route with a [`RouteAttributeZone`](../../http/route.go) (`RouteZonePublic`, `RouteZoneInternal`, `RouteZoneFrontend`, `RouteZoneClient`). [`BuildRouteManifest`](../../http/route_manifest.go) projects the exposed **named** routes (an unnamed route cannot be referenced by the frontend) into a stable [`RouteManifest`](../../http/route_manifest.go) DTO, sorted by name — and by pattern under an equal name, because `sort.Slice` is not stable and the duplicate-name case is exactly the one in which the order decides which entry a consumer keyed by name keeps. It carries every field a generated url has to satisfy
on the way back in: name, pattern, methods, **host**, **schemes**, **locales**, requirements, defaults, **priority**, zone; handlers and internal attributes are never leaked. The three emphasised fields used to be absent, and each absence produced the same outcome — the frontend minted a relative path against the current origin, the current scheme and no locale, and the router refused what it had just advertised. Requirements are published as the caller **declared** them, not as the anchored non-capturing form the registration compiles: the wrapped spelling is not the developer's, it re-wraps on every round trip, and it hands RE2-only syntax to a browser engine that cannot parse it. They are therefore **unanchored**, while the router compiles each one as `^(?:...)$` and matches the whole segment — a consumer validating with them must anchor them itself, because `new RegExp(requirement).test(value)` answers true for a value that merely contains a match and the router then answers 404
for the url it minted. [`FilterRouteManifestByZone`](../../http/route_manifest.go) applies the zone gate in process, so a page or a bundle can narrow the document the way the command's `--zone` flag does — the gate lived only in the command, and the manifest injected into a page therefore carried every zone to every viewer. It reads the zone the way the command reads its flag: an empty zone is no gate and answers the manifest whole, and a zone that is not one of the declared values is refused with an error naming the declared ones, where it used to answer an empty manifest in silence. A zone that is not one of the declared values is refused, at `ExposedRouteAttributes`, at registration and at that in-process gate; so are an exposed route with no name, an expose attribute that is not a bool and a zone attribute that is not a string, each of which used to make the route silently absent from the artifact it was deliberately opted into. The [
`RouteManifestCommand`](../../http/command_route_manifest.go) CLI command ( `melody:routes:manifest [--out <path>] [--zone <zone>]`, its name [`RouteManifestCommandName`](../../http/command_route_manifest.go)) writes the manifest as JSON to a file or stdout, mirroring the OpenAPI generate command.

```go
router.Handle(
    "/users/:id",
    showUserHandler,
    http.RouteOptions{
        Name:         "user_show",
        Methods:      []string{nethttp.MethodGet},
        Requirements: map[string]string{"id": `\d+`},
        Attributes:   http.ExposedRouteAttributes(http.RouteZoneFrontend),
    },
)
```

On the frontend, the reference helper [`melody-routes.ts`](../../.example/assets/melody-routes.ts) (bundled into the example's frontend and available to vendor into your project; the example's [`app.ts`](../../.example/assets/app.ts) builds its paths through it) loads the manifest and builds URLs from a route name and parameters with the same placeholder grammar the server-side router and Go `UrlGenerator` use, matched per path segment: required `:param`, optional `:param?` (dropped when no value is given and no default fills it; the router admits it before the last segment only with a non-empty default, which the helper then substitutes), single wildcard `*name`, and catch-all `*name...` (or a trailing `*name`, which may span multiple slash-separated segments). Parameters not consumed by a placeholder fall back to the route's defaults and any leftovers are appended as query-string parameters.

```ts
import { RouteGenerator, RouteManifest } from "./melody-routes";
import manifestJson from "./routes.json"; // melody:routes:manifest --out ./web/routes.json

const routes = new RouteGenerator(manifestJson as RouteManifest);

const userPath = routes.path("user_show", { id: 42 });                   // /users/42
const ordersPath = routes.path("user_show", { id: 42, tab: "orders" }); // /users/42?tab=orders
```

## Forwarded headers and trusted proxies

[`ForwardedHeadersPolicy`](../../http/contract/kernel.go) decides whether the kernel believes the forwarded headers a request carries. It is `KernelConfig.ForwardedHeadersPolicy`, `ApplicationConfig.HttpKernel.ForwardedHeadersPolicy` in an application, where `MELODY_HTTP_TRUSTED_PROXIES` replaces its list for a deployment (see [CONFIG](CONFIG.md#trusted-proxies)); `TrustForwardedHeaders` is decided in Go alone, and the key set on a kernel that leaves it off refuses the boot naming the key.

- **Default.** The zero value ignores every forwarded header: the scheme is `https` only when the direct connection is TLS, and the client address is the direct peer.
- **Both fields are needed.** `TrustForwardedHeaders: true` and a non-empty `TrustedProxies`. An empty list trusts nobody, whatever the flag says.
- **The list.** An entry is a CIDR prefix (`10.0.0.0/8`) or a bare address (`10.0.0.7`), surrounding whitespace trimmed; an empty entry is skipped, and anything else refuses the boot naming the entry and its position. Trust-all is spelled by hand, `0.0.0.0/0` and `::/0`. The kernel copies the list.
- **Who is believed.** Only a request whose direct peer is in the list. `X-Forwarded-Proto` is read by its leftmost entry, case ignored, so the trusted edge must overwrite the header rather than append to it; a trusted request without the header, or with a scheme other than `http` or `https`, is `http`.
- **The client address.** The kernel publishes its policy on every request it serves as a read-only view, read through [`RequestForwardedHeadersPolicy`](../../http/request.go). The login door's limiter keys on the client the policy attests through [`KernelAttestedClientIp`](../../http/middleware/client_ip.go) unless its `LimiterConfig` names a key or a resolver: `X-Forwarded-For` walked right to left past the trusted hops to the first untrusted address, the direct peer whenever the chain cannot be trusted. Every address in the list can therefore name the client of the login throttle: keep the list to the real proxies. A limiter the application builds keys on the direct peer unless it passes a resolver: `KernelAttestedClientIp` to follow the kernel's list, or [`NewForwardedClientIpResolver`](../../http/middleware/client_ip.go) under a narrower one.
- **The trace context.** The kernel also carries its policy in every request's context, and the application puts it there ahead of its handler decorators, through [`(*Kernel).PublishForwardedHeadersPolicy`](../../http/kernel.go); [`RequestFromTrustedProxy`](../../http/request.go) reads it from a plain `*net/http.Request` and answers whether the direct peer is a proxy the policy believes. The opentelemetry module extracts an inbound `traceparent` only when it answers true.
- **What reads the scheme.** The session cookie's `Secure` attribute under `SessionCookieSecureFromScheme` (see [`Secure`](#secure); `SessionCookieSecureAlways` is the setting for a TLS-terminating proxy that is not trusted for the header), the sign-in door's cross-site check in [SECURITY.md](SECURITY.md), and [`RequestAttributeScheme`](../../http/request.go), which the kernel publishes on the request.

```go
application.NewApplication(ctx, application.ApplicationConfig{
    HttpKernel: http.KernelConfig{
        ForwardedHeadersPolicy: httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: true,
            TrustedProxies:      []string{"10.0.0.0/8", "fd00::/8"},
        },
    },
})
```

The example's list is static, in [`config/trusted_proxy.go`](../../.example/config/trusted_proxy.go), handed to the kernel by [`config/http_kernel.go`](../../.example/config/http_kernel.go).

## Session cookie

A session write the storage could not take is an infrastructure failure and answers **503** with the kernel's `Retry-After` when the storage could not answer, `500` otherwise, rather than the response the handler produced, unless the handler already committed the headers: on a streamed response whose request names the session the save still runs, and its failure is logged while the client keeps the status already sent. The handler wrote to the session and returned success on the assumption the write would land — a login answering `302 /dashboard` with the identity never stored — and the client cannot otherwise tell the difference from a line in the server log. The session cookie is suppressed either way, so the browser is never pointed at an id nothing persisted. A failed **delete** does not serve the handler's response either: a storage that could not answer, or that the storage timeout cut, answers `503` with `Retry-After` and keeps the cookie, so the client's retry ends the session
still stored; any other failure answers `500` and expires the cookie. A response already committed keeps its status. A save refused because another request deleted the session is a third case — the session ending, not a failure — and it expires the cookie and serves the handler's response unchanged. A save refused because another request rotated the id away ([`session.ErrSessionRotated`](../../session/manager.go)) serves the handler's response too, but leaves the cookie alone, since the rotating request hands the client the new id. A save refused at the session's absolute lifetime ([`session.ErrSessionAbsoluteLifetimeReached`](../../session/manager.go)) serves the handler's response and leaves the cookie alone as well, for every copy saved past the end, a second one on the same replica included: a re-login on another replica may have handed the client a new id, and the ended id reads as no session at the next request; a copy saved after a sign-out and before the end is refused as
deleted and expires the cookie. See [`writeResponse`](../../http/router_utility.go) and [`session.ErrSessionDeleted`](../../session/manager.go). The save or the delete runs under the request's values without its cancellation, so a client that hung up still has its logout recorded, bounded by the manager's `StorageTimeout`, 5s by default, `MELODY_HTTP_SESSION_STORAGE_TIMEOUT` for the framework-wired manager (see [SESSION.md](SESSION.md#runtimes-contexts-and-deadlines)); a save is answered `503` with `Retry-After` only when its failure answers unavailable or the bound cut it, and `500` with no `Retry-After` otherwise, no cookie either way; a failed delete is answered `503` with `Retry-After` keeping the cookie on the same terms, so the client's retry of the logout names the session still stored, and `500` with the cookie expired otherwise, a committed response keeping its status. A response that carries the session cookie is also marked `Cache-Control: private` unless it already says
`private` or `no-store`, so a shared cache cannot replay one client's session id to the next, and the session-persistence records in the log carry a one-way SHA-256 reference to the session id rather than the credential itself.

A handler reads the request's session through [`http.RequestSession(request)`](../../http/request_session.go), which loads it from the incoming cookie at the first read, on the request's context, or mints one when the cookie names none, and answers the same session, or the same error, to every later read of that request; on the way out the response path saves a modified session and emits its `Set-Cookie`. A request that never reads the session costs the storage nothing: no load, no mint, no save and no cookie. A load or a mint the session manager answers with an error is answered to the reader and filed once, by the read: an error carrying [`exception.MarkInfrastructureFailure`](../../exception/infrastructure_failure.go), the framework manager's answer for a storage that could not answer, is `503` with the kernel's `Retry-After` when a handler returns it, any other `500`, and no session is saved or written as a cookie. A route that does not read the session is served during the outage.
With [`SessionPolicy.EmptyOnOutage`](../../http/contract/kernel.go), installed through `KernelConfig.SessionPolicy` — under an application `ApplicationConfig.HttpKernel.SessionPolicy.EmptyOnOutage`, the key `MELODY_HTTP_SESSION_EMPTY_ON_OUTAGE` only able to turn it off — a reader is answered an empty session marked unavailable instead of the marked error, nothing of it saved and no cookie written (see [SESSION.md](SESSION.md)). Every response that carries the session cookie — a live id, or the expiring cookie of a cleared or deleted session — is kept out of a shared cache: a `public` token in its `Cache-Control` is replaced by `private`, because a `Set-Cookie` of the session names one client, and replayed from a shared cache it would hand the next client the first one's session, or log that client out. The public [`SetCookie`](../../http/cookie.go) door does not touch `Cache-Control`; that decision is the caller's for any other cookie.
[`KernelConfig.SessionCookiePolicy`](../../http/kernel.go) shapes that cookie through a [`SessionCookiePolicy`](../../http/contract/kernel.go):

| Field      | Type                                                         | Default when unset                                                                                                                                                           |
|------------|--------------------------------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `Name`     | `string`                                                     | `MELODYSESSID` ([`session.DefaultSessionCookieName`](../../session/const.go)); a name that is not a cookie token is refused at `NewKernel` naming `SessionCookiePolicy.Name` |
| `Path`     | `string`                                                     | `/`                                                                                                                                                                          |
| `Domain`   | `string`                                                     | omitted (host-only cookie)                                                                                                                                                   |
| `SameSite` | `nethttp.SameSite`                                           | `SameSiteLaxMode`                                                                                                                                                            |
| `Secure`   | [`SessionCookieSecurePolicy`](../../http/contract/kernel.go) | derived from the resolved scheme                                                                                                                                             |

`HttpOnly` is always set; no door, by design. The cookie is the session's credential and nothing on the page has a use for it: a script that can read it is a cross-site scripting flaw that walks away with the session, while a script that needs to know who signed in asks a route. The `Cache-Control: private` the response path writes beside it has no door either, for the reason above: a shared cache holding a `Set-Cookie` of the session hands one client's session to the next, and a route that wants to be cached by a shared cache is one that does not touch the session.

### `Secure`

[`SessionCookieSecurePolicy`](../../http/contract/kernel.go) has three values ([`resolveSessionCookieSecure`](../../http/router_utility.go)):

- [`SessionCookieSecureFromScheme`](../../http/contract/kernel.go) — the **zero value and the default**. `Secure` is set when the scheme the forwarded-headers policy resolved is `https`, so a policy that does not mention `Secure` behaves as the framework always has.
- [`SessionCookieSecureAlways`](../../http/contract/kernel.go) — forces `Secure` on regardless of the resolved scheme. This is the setting for a deployment whose proxy terminates TLS and forwards plaintext, but which is **not** trusted for `X-Forwarded-Proto`: scheme detection reports `http` there, so the derived policy would ship the session cookie without `Secure` even though every browser hop is HTTPS.
- [`SessionCookieSecureNever`](../../http/contract/kernel.go) — forces `Secure` off. **Discouraged**: it is the only one of the three that can weaken the cookie relative to the deployment, and it does so unconditionally — a session cookie without `Secure` is sent over plaintext HTTP and can be captured. Reach for it only for a local development origin that genuinely has no TLS; beside `SameSite=None` it is refused.

### `SameSite`

A policy that leaves `SameSite` at its zero value gets `SameSiteLaxMode`. `net/http` has no name for the zero `SameSite` and emits **no attribute** for it, which is what an operator who set only `Path` or `Domain` would otherwise silently get; treating it as unset and applying the framework default keeps the partial policy safe. Use `nethttp.SameSiteDefaultMode` to omit the attribute deliberately. See [`resolveSessionCookieSameSite`](../../http/router_utility.go).

`SameSite=None` is written `Secure` under `SessionCookieSecureFromScheme` whatever the scheme, since every current browser drops a `None` cookie without it. `SessionCookieSecureNever` with `None` would be written as asked and dropped, so no session would stick: [`NewKernel`](../../http/kernel.go) refuses the pair naming `SessionCookiePolicy.Secure`, which an application meets at `NewApplication`. Either half alone is admitted. A cookie named `__Host-…` or `__Secure-…` follows the browsers' rule for the prefix in the same way: it is written `Secure` whatever the scheme, `SessionCookieSecureNever` beside it is refused, and so are a `Domain` or a `Path` other than `/` beside `__Host-`, each naming its field.

In an application `MELODY_HTTP_SESSION_COOKIE_SECURE=always` marks the cookie `Secure` on every response over `HttpKernel.SessionCookiePolicy.Secure`; the key only hardens, so any other value, `from-scheme` and `never` included, refuses the boot naming the key, and only the Go field lowers the policy.

`Lax` keeps the cookie off a cross-site subrequest, but a page on a sibling subdomain is the same site, and its write carries the cookie: the firewall's [forgery check](SECURITY.md#cross-site-request-forgery) refuses it through `Sec-Fetch-Site`.

### Rotating the session id

The response path saves and advertises the session published with [`http.SetRequestSession`](../../http/request_session.go) at the moment the response is written, else the one a read loaded, so a handler can replace it. [`RegenerateRequestSession`](../../http/session.go) is that operation done whole: it rotates the id of the session the request carries — the defence against **session fixation** — and republishes the rotated session on the request, so one call is all a login handler needs.

```go
rotated, rotateErr := melodyhttp.RegenerateRequestSession(request)
if nil != rotateErr {
    return nil, rotateErr
}

rotated.Set(sessionKeyUserId, user.Id())
```

A request that read its session without changing it is touched instead of saved when sliding expiry is on: the response path calls `Manager.TouchSession`, a failed touch a warning record that leaves the response and the cookie as they were (see [SESSION.md](SESSION.md#sliding-expiry)).

Call it **before** writing the authenticated identity, and write that identity to the session it returns. It reports an error rather than panicking when the request carries no session, has no runtime, or the session manager is not registered. [`session.Manager.RegenerateSession`](../../session/manager.go) is the storage-level primitive underneath, for code that holds no request; rotating through it means republishing the result yourself, and the session that went in is latched out of use so that forgetting to logs the client out rather than stranding it on a deleted id. `Session.Clear` is what makes a rotated-away session unresurrectable: clearing latches, so a later write puts a value back and marks the session modified without making it look live again. A `Session` implementation from outside this package is cleared through its own `Clear`, which may or may not latch.

### Streamed responses

No session row is written for a response the kernel discards because the handler already committed the headers — a streaming handler such as Server-Sent Events — **unless the request already names that session id** in its cookie.

A discarded response carries no `Set-Cookie`, so saving a session the client does not already hold would write a row nothing can ever reference: a first-time visitor on a streamed endpoint would leave one unreachable session behind per reconnect. A session the request already names needs no cookie to be reachable and is saved as before. See [`requestNamesSession`](../../http/router_utility.go).

Clearing is only half unaffected. The delete still happens — a cleared session is destroyed whatever the response does — but the expiring cookie never leaves the process: [`SetCookie`](../../http/cookie.go) adds it to the `Response` object, and the kernel's response writer ([`response_writer.go`](../../http/response_writer.go)) is the only place a response's headers are copied onto the writer, which [`writeResponse`](../../http/router_utility.go) returns before reaching on the discard path. **No `Set-Cookie` the framework adds to the `Response` reaches the client on a discarded response**, the `MaxAge: -1` clearing cookie included; only a cookie the streaming handler wrote onto the writer itself, before it committed, does. The client keeps a cookie naming a row that is gone; its next request presents that id, [`Manager.Session`](../../session/manager.go) finds nothing under it, and the kernel hands out a fresh session instead. The values are unreachable either way, so this is not a
session that stays authenticated — but the stale cookie is only replaced when some later ordinary response emits one, so put a logout on an ordinary response rather than on a streamed one.

## Static file serving

### Excluded path prefixes

`MELODY_STATIC_EXCLUDED_PATHS` — parameter `kernel.static.excluded_paths`, read through [`HttpConfiguration.StaticExcludedPaths()`](../../config/contract/http.go) — names the path prefixes the built-in file server declines without looking at the disk. The value is a **comma-separated** list whose entries are trimmed of surrounding whitespace, and it is empty by default: `MELODY_STATIC_EXCLUDED_PATHS=/admin, /api/internal` excludes two prefixes.

A declined request is not an error. [`StaticMiddleware`](../../http/middleware/static.go) calls `next`, so the request continues down the rest of the chain exactly as a request for a file that does not exist would. Because the built-in file server sits outside every middleware registered through `Use` (see [Middleware ordering](#middleware-ordering)), what it declines is precisely what the chain an application registers through `Use` gets to see — which makes this list the lever inside the file server for taking a part of the url space back from it; the other is a middleware registered through `Use` with a `MiddlewareRegistration.Priority` above `MiddlewarePriorityStatic`, which sits outside the file server and sees every request first. Name a prefix here and it reaches your authentication middleware, a file server of your own with a narrower dot-prefix policy, or a handler serving it from a root of its own.

The comparison is a plain prefix test against the request path **as it arrived** — before the strip prefix is removed and before the path is folded — and it is the same test [`NewPathPrefixMatcher`](../../security/matcher.go) makes, so one spelling written in a firewall rule and here selects the same requests. Two consequences follow from that. An entry must begin with `/`, because a request path always does, and an empty entry would prefix-match every path and switch the file server off wholesale; validation rejects both at boot (`static excluded path must begin with a slash`, `static excluded path may not be empty`), so a stray comma fails the boot instead of silently taking static serving out of service. And since an entry is a prefix rather than a path element, `/admin` excludes `/administration` too. An entry written with a trailing slash additionally claims the bare spelling of its route — `/admin/` excludes `/admin` as well, and nothing wider — because the router reads the two
spellings as the same route, and the firewall matcher reads its prefixes the same way.

### Canonical request paths

The kernel already refuses, with **400** and before the middleware chain runs, a path that folds to another spelling — a `..` or `.` element or a doubled slash anywhere but at the end ([`requestPathIsCanonical`](../../http/router_utility.go)); what reaches the file server folded is a trailing-slash spelling, the root `//` among them, and the rule below declines it. Outside the mount root, the file server answers only a path that is **already canonical**. It folds the received path with `path.Clean`, rebuilds the whole url around the configured strip prefix, and compares the result against the path as the router reads it — the path as sent, decoded, with an encoded separator kept as `%2F`, the spelling the excluded-path list reads too; anything that differs is declined and the request falls through to the rest of the chain. `path.Clean` folds away `..`, a doubled slash, a `/./` element and a trailing slash, so a trailing-slash spelling such as `/css/app.css/` is declined here, and
`//css/app.css`, `/css//app.css`, `/./css/app.css` and `/open/../internal/secret.json` would be if the kernel's refusal had not answered them first. See [`FileServer.Serve`](../../http/static/file_server.go).

The reason is that two parties read one request differently. A rule written on `/internal/` — a firewall entry, a reverse-proxy location, an [access-control matcher](SECURITY.md) — compares the raw path, and `//internal/secret.json` does not carry that prefix; the file server, folding the path before resolving it, would have found the file anyway. Refusing is what keeps the two views of the request in agreement. A redirect would not, because it teaches the client a spelling that reaches the file while sidestepping the rule. The comparison rebuilds the full path around the strip prefix rather than comparing only the remainder, so a doubled slash sitting exactly on the prefix boundary cannot be absorbed by the strip and pass unnoticed.

The mount **root** is the one path the rule reads generously, and only in the sense that both of its canonical spellings answer with the configured index file: the strip prefix with a trailing slash and without it. Every folded spelling of the root — `//`, `/.` and `/./` — is declined exactly like a folded spelling of any other path, because the two views of the request have to agree there as well.

The kernel enforces the same rule for the application's own routes: a request path that folds to a different spelling is refused with a `400` before it is authorized, handled or served by any route, so the router, the firewall matchers and the access control never disagree about which resource a request names. A trailing slash is not a fold and is served; a target that does not begin with `/` — the asterisk-form of `OPTIONS`, an authority-form `CONNECT` — is left to the router. The refusal has no door, by design, and no redirect option: admitting the folded spelling is the disagreement it exists to prevent, and a redirect teaches the client the spelling that sidesteps a rule written on the other one.

### Dot-prefixed paths

The file server refuses every request path carrying an element that begins with a dot. `.env`, `.git` and `.htpasswd` are what a deployment keeps beside its files and never means to publish, and the embedded mode packs them into the binary on purpose, because the embed directive spells `all:public` to keep the packed tree faithful to the directory — so both modes need the refusal. One allowance stands: the **first** element below the strip prefix, which itself is never inspected, may name a dot-prefixed directory that appears in the file server's allowed-prefix list, which carries [`DefaultAllowedDotPrefix`](../../http/static/option.go) (`.well-known`) alone out of the box. RFC 8615 publishes the ACME http-01 challenge, `security.txt` and `assetlinks.json` there, and a deployment that renews its certificate through the application would otherwise lose the renewal to the refusal. The allowance never reaches past that first element, so `.well-known/.env` is refused exactly like `/.env`.
See [ `hasDotPrefixedPathElement`](../../http/static/utility.go).

[`Config.AllowedDotPrefixes`](../../http/static/option.go) replaces the list whole. An entry is compared against the complete first element; `nil` keeps the default, and an empty list refuses every dot-prefixed path, `.well-known` included. The entry [`AllowedDotPrefixAll`](../../http/static/option.go) (`"*"`) is the door that turns the refusal off: it admits every dot-prefixed element at any depth, for a file server whose served tree carries dot directories it means to publish, and leaves `.env` and `.git` to the deployment to keep out of that tree.

### Cache-Control on protected paths

A file server writes `Cache-Control: public` with its max age, so a shared cache, a CDN or a proxy in front of the application may keep the file and hand it to any client. On a path the security layer protects that would hand one admitted client's copy to the next client, signed in or not: the firewall and the access control run on `kernel.request`, ahead of every middleware, so they admit the request before the file server answers it, but the shared cache never asks them again. A public `Cache-Control` also lifts the protection RFC 9111 gives a request carrying `Authorization`, which a shared cache otherwise does not store.

So the security listeners mark the request with [`MarkResponsePrivate`](../../http/response_private_mark.go): the [resolution listener](SECURITY.md#security-context-resolution) when a rule of the firewall's own `Rules`, such as an api key rule, applied to the request and admitted it, and the [access control listener](SECURITY.md#access-control-matching) when an access rule whose attributes are not `PUBLIC_ACCESS` claims its path, or when a firewall covers it and no access rule claims it. The file server writes `Cache-Control: private` with the same max age for a marked request, on a `304` as on a `200`, and a bare `private` with `CacheDisabled`, which sends no validator either way. A path a `PUBLIC_ACCESS` rule claims under no firewall rule, and a path outside every firewall that no rule claims, stays `public`: the file is the same for every client there, and a firewall on `/` whose assets carry a public rule, as the example's, keeps them in a shared cache. A mark the listener cannot
write, on a custom request with no attributes, fails the request rather than serving the file `public`.

The door is [`Config.PrivateMarkIgnored`](../../http/static/option.go): a file server built with it answers a marked request as an unmarked one, `public` while the cache is on, for files that are the same for every client and meant for a shared cache behind a protected path; the built-in server never sets it, so such a directory is served by [a file server of your own](#registering-a-file-server-of-your-own). An application that authenticates in a middleware of its own, outside the security layer, marks what it admits with `MarkResponsePrivate` from a middleware registered with a `MiddlewareRegistration.Priority` above `MiddlewarePriorityStatic`, which sits outside the built-in file server, or serves its protected directory through a file server of its own placed behind that middleware: a middleware at the default priority never sees a file the built-in server answers (see [Middleware ordering](#middleware-ordering)). [`ResponseMarkedPrivate`](../../http/response_private_mark.go)
answers whether a request is marked.

### Range requests

A `GET` with a `Range` header is answered after the validators, as RFC 9110 orders the preconditions: `If-Match`, compared strongly with `*` met by any file, else `If-Unmodified-Since`, an unparsable date ignored, is checked first, and one the file does not meet is answered `412 Precondition Failed` with no body, `Content-Type` or `Cache-Control`, its validators kept, so no cache stores it; under `Config.CacheDisabled`, which sends no validator, the preconditions are not read, as `If-None-Match` is not; a request the `If-None-Match` or `If-Modified-Since` check answers `304` stays `304`, and only what would be a whole `200` reads its ranges. A `HEAD` ignores `Range` and answers the whole length with `Accept-Ranges: bytes`, since RFC 9110 defines range handling for `GET` alone. The forms are `first-last`, `first-` and the suffix `-length`; the last byte is cut at the end of the file and a suffix longer than the file is the whole file. A range starting past the end, or `-0`, is dropped,
and a set left with none is answered `416` with `Content-Range: bytes */<size>`, `Accept-Ranges` and `Vary`, and no body, entity tag, `Last-Modified` or `Cache-Control`, so no cache stores it.

What is not one byte range set is **ignored**, never refused: a malformed header, a sign, an overflow, a first byte past the last, an empty set, a unit other than `bytes` (compared without case), the header sent twice, an empty file, a file whose handle cannot seek (no `Accept-Ranges` is sent for it), and a set naming more ranges than [`RangeConfig.MaxRanges`](../../http/static/option.go), counted before merging: 64 left out, at least 1, where a multi-range request is answered whole, unlimited refused. RFC 9110 lets a server ignore `Range`, and the whole `200` is always a correct answer.

Ranges that overlap or touch are always merged, and two ranges at most [`RangeConfig.CoalesceGap`](../../http/static/option.go) bytes apart too (128 left out, at least 0, unlimited refused), since a part header costs more than the gap; the merge repeats until no two ranges are left to merge, and the parts keep the order the request first named them in. After the merge the parts are disjoint, so one answer carries at most the file's bytes, however many times a request names them. A set that merges to one range is answered as a single-part `206`; several are a `multipart/byteranges; boundary=<60 hex characters>` body with an exact `Content-Length`, read part by part off the file.

`If-Range` uses the strong comparison: a tag admits the range only when both it and the tag sent are strong and byte-equal, a date only when it equals the `Last-Modified` sent, to the second, and never over a coded representation, a sibling or a cache entry, whose time does not tell it from the identity file; anything else drops the `Range` and answers the whole file. A date is not checked for the strength RFC 9110 §8.8.2.2 describes, since the server cannot know it; the nanosecond entity tag sent beside it is what tells two changes within one second apart. Under `Config.WeakEtag`, or `Config.CacheDisabled`, which sends no validator, an `If-Range` never admits a range, while a `Range` without one is still answered `206`.

The whole `200` still hands on the open file itself as the body, so the kernel sends it with `sendfile`. `RangeConfig.Disabled` answers as the server did before ranges: no `Accept-Ranges`, `Range` ignored. The built-in file server takes the three fields through [`ApplicationConfig.StaticRange`](../../application/application_new.go); no environment key turns ranges off.

### Precompressed files

A file with a sibling `<file>.br` or `<file>.gz` in the served directory is answered with the sibling's bytes to a client whose `Accept-Encoding` accepts that coding, under `Content-Encoding` and the original file's `Content-Type`. Among the codings of [`PrecompressedConfig.Encodings`](../../http/static/option.go) the client weighs above 0, the highest weight wins and a tie goes to the list's order, `nil` reading as `[EncodingBrotli, EncodingGzip]`; [`EncodingZstandard`](../../http/static/option.go) (`.zst`) is listed on demand. A sibling is opened through the served filesystem, so the containment and regular-file checks of the file apply to it; a missing or refused sibling falls through to the next coding and then to the file. Everything else runs on the selected representation's bytes: the `200`, the `206` and the `416`, the `304`, `If-Range`, `Content-Length` and the validators. A sibling's entity tag is derived from the sibling as a file's is, the coding written inside the quotes,
`"<tag>-gzip"` or `"<tag>-br"`, and its `Last-Modified` is the sibling's, so the identity tag never validates a coded range and a resumed gzip download resumes on gzip bytes.

Every answer of a server that serves siblings, the `304` and the `416` included, carries `Vary: Accept-Encoding`, added to a `Vary` already present. A request naming a sibling itself (`/app.js.gz`) looks for no sibling of it. A multi-range request over a coded representation is answered with the whole coded `200`, since a `Content-Encoding` over a `multipart/byteranges` body would be decoded as if the multipart itself were coded; a single range over coded bytes, the resume case, is answered `206`. No freshness check runs between a sibling and its file, since modification times are not kept across a checkout, a copy or an embed: the sibling is the deployment's statement, and a stale `.gz` is served until it is rebuilt. Siblings are served to a request carrying credentials too, since bytes at rest reflect no input (BREACH needs reflected input).

The built-in file server sits outside the compression middleware (see [Middleware ordering](#middleware-ordering)), so siblings and the compressed cache below are the only way its answers are compressed. A server that serves siblings opens up to two more files per request that accepts a coding; [`PrecompressedConfig.Disabled`](../../http/static/option.go) is the door, reaching the built-in server through [`ApplicationConfig.StaticPrecompressed`](../../application/application_new.go). An empty `Encodings`, an unknown coding and one listed twice are refused at construction naming `Config.Precompressed.Encodings`.

### Compressed cache

[`CompressedCacheConfig`](../../http/static/compressed_cache.go), off by default and switched on by its `Enabled` field, gzips a file that has no sibling on the first request accepting gzip and keeps the result on disk: `<Directory>/<sha256 of the path and level>-<size>-<sha256 of the source's bytes>.gz`, the digest read once per path, size, modification time and, where the platform reports one (Linux, the BSDs, macOS), inode change time, so a rewrite that restores the size and the modification time is still read again, the requests arriving while it is read waiting on that one read, written to a temporary file of the directory and renamed into place, with a gzip header carrying no name and time 0. Every later request is served the entry as a sibling, ranges, `sendfile` and `304` included, under a strong entity tag that is a digest of the compressed bytes plus `-gzip`, so a Go upgrade that encodes differently never lets an old tag validate new bytes. A changed source gets a new name; a
sibling built ahead of time keeps priority over the cache. The rules that decide what is compressed are the compression middleware's, shared in one internal package: the client's `Accept-Encoding`, `ExcludedContentTypes` (the media and archive family when `nil`) and `MinSize` (1024 bytes), credentials admitted for the reason siblings are.

The cache is bounded three ways, each a [`bound.Count`](../../bound/limit.go): `MaxFileBytes` (16 MiB, at least 1, unlimited refused), past which a file is served identity; `MaxTotalBytes` (256 MiB, at least 1, unlimited admitted), past which the least recently served entries are removed, the directory swept at construction, leftovers of an interrupted write removed and the existing entries taken in by modification time; and `MaxConcurrentCompressions` (4, at least 1, unlimited refused), the compressions running at once, one per entry however many requests wait on it, a request finding every slot taken served identity at once. `Level` is gzip's level as `CompressionConfig.Level` reads it and is part of the entry's name. A relative `Directory` is read under `Config.Root`, and the built-in server's under the project directory; an empty one, or one inside the public directory, is refused at construction naming `Config.CompressedCache.Directory`. A directory missing or unwritable at
construction serves identity for the server's life, and the application writes the boot warning `http.static.compressedCacheUnavailable` ([`BootWarningNameStaticCompressedCacheUnavailable`](../../application/contract/boot_warning_module.go)); a write that fails later serves identity and is logged at warning; a write into the directory that fails stops every write for `WriteFailureBackoff`, a [`bound.Duration`](../../bound/limit.go) (1 minute, at least 1 second, unlimited admitted as no write tried again in the process), so a full or removed directory is not tried by every request, while a refusal of one file (its source gone, changed or unreadable, an entry larger than the cache, a temporary a sweep took) stops that file's writes alone for the same backoff, the other files' going on, so a refusal that stays true does not compress the file on every request. A lock the directory's file system refuses, rather than one a sweep holds, is a failure of the directory, and the directory probe
at construction takes the lock, so such a directory is refused there. A source whose `Read` keeps answering `(0, nil)` is stopped with `io.ErrNoProgress` after 100 empty reads, in a range, a whole body read from a file that is not an `*os.File`, the content digest and the cache's compression. The source is streamed into its digest, never read whole, and an entry is stored only when the bytes compressed are the bytes its name's digest was taken from. Several processes may share the directory, each keeping its own account of the total. The built-in server takes the configuration through [`ApplicationConfig.StaticCompressedCache`](../../application/application_new.go).

### Registering a file server of your own

The framework's built-in static middleware builds its [`static.Config`](../../http/static/option.go) inside `newStaticFileServerConfig` — [`static_local.go`](../../application/static_local.go), or [`static_embedded.go`](../../application/static_embedded.go) under the `melody_static_embedded` build tag — out of `Configuration.Http()`, and that function is unexported, so that instance always serves the default dot-prefix list. No configuration key names those prefixes — `MELODY_STATIC_EXCLUDED_PATHS` decides which paths the built-in server declines outright, not which dot-prefixed elements it allows through. An application that needs a different list registers a static middleware of its own, the same way it would change anything else about static serving: [`static.Config`](../../http/static/option.go) and [`middleware.StaticMiddleware`](../../http/middleware/static.go) are both exported.

```go
func (instance *ExampleMiddlewareModule) RegisterHttpMiddlewares(
    kernelInstance kernelcontract.Kernel,
    registrar applicationcontract.HttpMiddlewareRegistrar,
) {
    httpConfiguration := kernelInstance.Config().Http()

    staticConfig := static.Config{
        PublicDirectory:      httpConfiguration.PublicDirectory(),
        IndexFile:            httpConfiguration.StaticIndexFile(),
        CacheDisabled:        httpConfiguration.StaticCacheDisabled(),
        AllowedDotPrefixes: []string{static.DefaultAllowedDotPrefix, ".artifacts"},
        Root:                 kernelInstance.Config().Kernel().ProjectDirectory(),
    }

    /* the max age is refused beside CacheDisabled */
    if false == staticConfig.CacheDisabled {
        staticConfig.CacheMaxAge = bound.Of(httpConfiguration.StaticCacheMaxAge().Value)
    }

    registrar.Use(applicationcontract.MiddlewareRegistration{
        Middlewares: []httpcontract.Middleware{middleware.StaticMiddleware(staticConfig)},
    })
}
```

Where the list itself comes from is the application's business — a constant as above, an environment variable it reads itself, its own module configuration — because the application owns this construction. The `FileSystem` field is consulted only in `static.ModeEmbedded`; under `static.ModeFilesystem`, the mode a `Config` left without one reads as, the server builds its own from `Root` and `PublicDirectory`, which is why the sample leaves it out.

`Use` registers at `MiddlewarePriorityDefault` (`0`) when the registration leaves `Priority` out, and the built-in static middleware sits further out, so of the two the registered one is the **inner** (see [Middleware ordering](#middleware-ordering)). Each answers what it resolves and never calls `next`, so a registered file server receives only what the built-in one declines. Widening the list therefore lands as written — a dot-prefixed path the built-in refuses falls through and is answered by the file server that allows it — while narrowing it below the default does not land at all: a `.well-known` file that exists under the served directory is answered by the built-in server first, which is applying the default allowance, and the request never reaches the narrower one. Serving a directory *behind* the application's own middleware is the case this composition does fit: put the file server after an authentication middleware and keep its root out of the built-in server's reach —
naming that root in [ `MELODY_STATIC_EXCLUDED_PATHS`](#excluded-path-prefixes) is how the second half is done, since otherwise the built-in server answers the file first and the middleware guarding it never runs.

## Footguns & caveats

- A `kernel.exception` listener answering 200 to a refusal lets the client read a security decision as a success; the handler still does not run, but a listener that means to handle only some errors inspects the status and declines the others.
- A `kernel.exception` listener marked required behind a listener that answers makes the dispatch fail, which drops the answer for the final step's rendering. Nothing in the framework marks one; a listener that must see every error belongs above the responders instead.
- Server-Sent Events handlers must return `(nil, nil)` after streaming; returning a non-nil response would make the kernel write a second header/body.
- [`ServerSentEventHub.Broadcast`](../../http/server_sent_event_hub.go) is non-blocking and drops events for subscribers whose buffer is full; delivery is **at-most-once**. Size the subscribe buffer for the expected burst, or treat the stream as best-effort. [`ServerSentEventHub.DroppedEventCount`](../../http/server_sent_event_hub.go) returns the cumulative number of dropped events so the loss can be surfaced as a metric.
- Route names must be unique. URL generation relies on a [`RouteRegistry`](../../http/contract/route_registry.go) entry for the route name.
- An optional route parameter (`:param?`) is only legal as the **last** segment of a pattern, unless it carries a **non-empty default** — the default is always substituted, so the segment never drops. An omitted optional without one is dropped wherever it sits, while a match only ever ends early at the tail, so `/blog/:locale?/posts` would let [`UrlGenerator`](../../http/url_generator.go) mint `/blog/posts` — a path this router answers with a `404`. Registering the defaultless shape panics at the definition site; move the optional to the end, give it a non-empty default, or register the two patterns separately.
- [`UrlGeneratorMustFromResolver`](../../http/service_resolver.go) is a fail-fast helper and will panic if `ServiceUrlGenerator` is missing or has an invalid type.
- [`RateLimitMiddleware`](../../http/middleware/rate_limit.go) keys on the client IP alone when [`RateLimitConfig`](../../http/middleware/rate_limit.go) leaves `KeyExtractor` out, so `IpFixedWindowRateLimit(n, QuickLimitConfig{})` is a budget of `n` requests per window, one minute unless `Window` says otherwise, per client address (an IPv6 address aggregated to its /64) **across the whole service**, not per route. Set an explicit key extractor for a per-route or per-user budget. The IP is the direct peer unless the limiter names a `ClientIpResolver`, so behind a proxy every client shares the proxy's budget: a deployment behind its trusted proxy passes [`KernelAttestedClientIp`](../../http/middleware/client_ip.go), the client the serving kernel's `KernelConfig.ForwardedHeadersPolicy` attests, or [`NewForwardedClientIpResolver`](../../http/middleware/client_ip.go) under a narrower list. The three quick doors take the resolver in one struct,
  [`QuickLimitConfig`](../../http/middleware/rate_limit.go), which under `UserRateLimit` decides the anonymous fallback key alone, since a request carrying a user id is keyed on that id; a `limit` below 1 and a nil `userId` are refused naming the argument. It carries `Window`, the span the budget is counted over, 1m when left out, at least 1ms, unlimited refused, and `Limiter`, the [`LimiterConfig`](../../http/middleware/rate_limit.go) handing the built limiter its `MaxKeys`, `CleanupInterval` and `Clock`.
- Both doors take the limiter positionally, before the configuration, a nil or typed-nil one refused naming the argument and the door, and read their `RateLimitConfig` once, when they are built: a field written into the caller's value afterwards reaches neither, so a second middleware with another key extractor is a second struct literal. The zero `RateLimitConfig{}` is the default.
- [`RegisterRateLimitRequestListener`](../../http/middleware/rate_limit_listener.go) subscribes to `kernel.request` with [`RateLimitRequestListenerPriority`](../../http/middleware/rate_limit_listener.go) (`200`), metering before the security chain: the middleware meters only what reaches the handler path, so a burst of wrong credentials consumes no budget there, while this door charges the burst and refuses it once the budget is gone. The default key is the client address, which exists before any token is resolved; an IPv6 address is aggregated to its /64, the block one host is routinely handed, and an IPv4 address, bare or mapped into IPv6, keys on itself. Registering both doors meters a request once per door — use distinct budgets or one door. [`NewRateLimitGate(limiter, config)`](../../http/middleware/rate_limit_listener.go) is that listener's decision for a door of the application's own that meters only its own requests on `kernel.request`, a nil or typed-nil limiter refused: its
  `Apply` answers or refuses, which ends the dispatch, so the listener calling it declares `Failure.MaySkipRequiredListeners`, else a decision ahead of a required listener answers 500.
- A [`RateLimiter`](../../http/contract/middleware.go) answers a [`RateLimitDecision`](../../http/contract/middleware.go) for each charged call, `Allowed`, `RetryAfter`, `Remaining`, `Limit` and `Window`, the opaque name of the window an admitted call was counted in, from `Allow(runtimeInstance, key, options)`, its `httpcontract.AllowOptions` empty on purpose so a per-call value can be added after the tag as a field, `Reset(runtimeInstance, key)` answers its failure, and `Refund(runtimeInstance, key, units, httpcontract.RefundOptions{Window: decision.Window})` takes back up to `units` calls the caller charged and did not spend, never below zero and never into another window: a key not held, or whose current window is not the one the options name, is left as it is, so a refund that arrives after the window turned never gives a unit of the newer window back, a `units` below 1 is refused with `httpcontract.ErrRefundUnitsBelowOne` and an empty window with
  `httpcontract.ErrRefundWindowMissing`: a sign-in whose password check failed for an outage refunds its unit, leaving the refused passwords counted beside it, where `Reset` would drop them too; all three take the request's runtime, and the framework asks every limiter through them, with no optional widening probed. A refund naming a call made before a `Reset` of its key takes back nothing, so it never drops a later call's charge. A denial answers `429` with the decision's `Retry-After` in whole seconds rounded up: the default answer carries it, `OnLimitExceeded` receives the decision, and a response the handler answers without a `Retry-After` header of its own gets the decision's, as does an http exception it returns without a delay of its own; a decision with no `RetryAfter`, a limiter that cannot time its denial, serves none. The in-memory limiters answer the remainder of the window, never more than one window when the clock steps back, the Redis limiter its counter's ttl. A
  limiter's failure is recorded once by the door, at warning when the request's own context ended it, unless the limiter marked it logged. A limiter that denies a request because its store could not answer returns an error carrying [`exception.MarkInfrastructureFailure`](../../exception/infrastructure_failure.go) beside the denial, read through [`exception.AnswersUnavailable`](../../exception/infrastructure_failure.go): both doors then refuse with that error, `503` with the kernel's `Retry-After`, filed once, and do not call `OnLimitExceeded`. An unmarked error beside a denial keeps the `429`, and an allowance beside an error serves the request, the failure filed. The Redis limiter of [`integrations/rueidis`](../../../integrations/rueidis) marks its store failures under both failure modes.
- Both in-memory limiters take a name, a limit and a window positionally and a [`LimiterConfig`](../../http/middleware/rate_limit.go): the name is 1 to 64 bytes of `[A-Za-z0-9._-]`, the identity the Redis limiter keys its counters by and the in-memory ones answer through `Name()`, a malformed name, a limit below 1 or a window below 1ms refused naming the argument, and `Clock` nil reads the system clock; the quick doors name theirs `simple`, `ip` and `user`. They bound how many distinct keys they track (`MaxKeys`, a [`bound.Count`](../../bound/limit.go), 1,000,000 left out, at least 1, unlimited refused), because the key is attacker-influenced and the map would otherwise grow without bound. Once the map is full, what an unseen key gets is `LimiterConfig.FullTable`'s. The default, `LimiterFullTableEvictOldest`, keeps the limiter available: the key whose last request is the oldest, a denied request counting, gives up its slot whatever its budget, with no walk, and comes back with a full
  budget, so a full map never refuses a newcomer. `LimiterFullTableKeepSpent` is the opt-in for a limiter keyed on a value the client chooses, a username or an account, where an eviction would hand a spent budget back: it never gives up a key whose budget is spent, the least recently used key whose budget is not spent gives up its slot, each spent key passed on the way moved to the front so a later walk meets the unspent ones first, and a map every key of which is spent refuses the unseen key as over its budget, its `RetryAfter` the instant the first spent key lapses, without another walk until then. So a caller who mints keys cannot flush the spent budget of another key by sending requests under other keys, at the price of newcomers refused while every key is spent. Another value is refused naming the field. Size the ceiling above the distinct-client count you expect. The periodic sweep forgets the keys idle past twice the window once every `CleanupInterval` (a [
  `bound.Duration`](../../bound/limit.go), 5m left out, at least 1ms, unlimited refused).

- An `OPTIONS` request carrying an `Origin` but no `Access-Control-Request-Method` is **not** a preflight: it reaches the router, so a route registered for `OPTIONS` is served and every middleware inner to cors sees it. A browser sends that header on every real preflight, so no genuine one is lost. See [`Service.IsPreflight`](../../http/cors/service.go).
- `Vary: Origin` is emitted on **every** response the cors middleware and listener touch, including one produced for a rejected origin or for a request carrying no `Origin` at all, so a shared cache keyed on the url alone cannot hand an origin-less body to an allowed cross-origin requester. The header is added at most once. See [`addVaryOrigin`](../../http/cors/service.go).
- A credentialed configuration that decides origins through `AllowOrigin` is accepted, and the function is the grant: every origin it answers true for receives the credentialed answer, so a function answering true for every origin beside `AllowCredentials` echoes any origin with its cookies; one with neither an origin list nor a function panics at construction, since the credentials would have no origin to be granted to. See [`NewService`](../../http/cors/service.go).
- **A request path that is not already canonical is not served.** The kernel answers `//css/app.css`, `/css//app.css` and `/./css/app.css` with `400` before any middleware runs, and the static file server declines `/css/app.css/`, which falls through the chain and typically ends as a `404` (the mount root answers the index file under its two canonical spellings, with and without the trailing slash, and under no folded one). The rule closes an access-control bypass — see [Canonical request paths](#canonical-request-paths) — and it has teeth, because **a browser does not normalise a doubled slash: it sends the path verbatim.** A template that concatenates a base path ending in `/` with an asset path beginning with `/` emits `/static//app.css`, that is what goes out on the wire, and the page renders with no stylesheet on a deployment where the same markup worked before. Fix the concatenation; that is the whole remedy, since the kernel refuses a doubled slash before the file server or any
  handler is asked, so no exclusion takes it back.
- **Only a regular file is served.** A FIFO in the public directory would park the reading goroutine for as long as nobody writes the other end — and os.Open on a FIFO blocks by itself, which is why the mode is refused **before** the open and re-checked on the opened handle after it; a device node or a socket is refused the same way. Directories keep their own dispatch (the index file at the mount root, a refusal elsewhere). See [`dirFileSystem.Open`](../../http/static/utility.go).
- **The symlink containment check leaves one narrow window, deliberately.** The disk path is resolved with `EvalSymlinks`, checked against the base, and the resolved path is what is opened — so a component swapped between the check and the open cannot re-route the open through a symlink that was already resolved away. What remains is a component of the resolved path itself being replaced inside that window; closing it entirely needs `openat2`/`RESOLVE_BENEATH`, which is Linux-only, and the framework serves from a directory the deployment owns, so the residual window is documented rather than paid for with platform-specific code. The containment itself has no door, by design: a file linking outside the served directory publishes whatever the link names, and a deployment that means to serve another tree serves it with a file server of its own rooted there; a symlinked base directory is resolved and served.
- The static file server honours `Range` on a `GET` (see [Range requests](#range-requests)): one range is answered `206 Partial Content` with `Content-Range`, several with a `multipart/byteranges` `206` whose parts carry the file's type, a set none of whose ranges reaches the file `416` with `Content-Range: bytes */<size>`, and every answer of a seekable file carries `Accept-Ranges: bytes`. `If-Range` is compared strongly, so `Config.WeakEtag` and `Config.CacheDisabled` give up resumption under `If-Range`, the whole file answered; a `HEAD` ignores `Range`. A header that is not one byte range set, a unit other than `bytes`, a repeated header, an empty file, or a set naming more ranges than `RangeConfig.MaxRanges` (64) is ignored and the whole file answered. `RangeConfig.Disabled` is the door, reaching the built-in server through `ApplicationConfig.StaticRange`.
- A conditional request for a static file is answered `304 Not Modified` when `If-None-Match` carries the entity tag anywhere in its comma-separated list, or carries it in the weak `W/` form a proxy may have rewritten it into. The wildcard `*` is deliberately **not** honoured — it would turn an attacker-supplied header into an unconditional 304. See [`etag.go`](../../http/static/etag.go).
- The entity tag a static response carries is a **truncated sha256 digest** of the file's size and modification time at nanosecond resolution ([`etag.go`](../../http/static/etag.go)), and, on a filesystem that reports no modification time, which is every embedded one, of the size and a sha256 of the file's **bytes**, kept per path and size for the life of the process (so the bytes of such a filesystem must not change while it serves); a file that cannot be read keeps the size-and-build-version tag. The digest keeps every cache property of the derivation while disclosing none of it: spelled out, the tag told every anonymous client the file's modification instant to the nanosecond. A rewrite that preserves both halves — a build step that restores timestamps to the nanosecond while keeping the length — still carries the previous tag, so a revalidating cache is answered `304 Not Modified` and goes on serving the stale bytes; where a deployment can rewrite a file in place, put a content
  hash in the url instead of trusting the tag. The tag, `Last-Modified` and `Cache-Control` are only emitted at all when static caching is enabled.
- The kernel publishes the scheme it resolved through the configured forwarded-headers policy on the request as [`RequestAttributeScheme`](../../http/request.go), and the policy itself as a read-only view, read through [`RequestForwardedHeadersPolicy`](../../http/request.go); a listener reads the resolved scheme rather than detecting it again, since a detection without the policy reports `http` for every request a trusted proxy terminated as `https`.
- `RouteOptions.Attributes` refuses a key beginning with `_` at registration, naming it.
- `RouteOptions.Protection` ([`RouteProtectionConfig`](../../http/contract/route_option.go)) changes a framework protection for one route; its zero value keeps every one. `CsrfDisabled` exempts the route from its firewall's [forgery check](SECURITY.md#cross-site-request-forgery) and is refused on a route that serves only safe methods. `SecurityHeadersDisabled` names the [security headers](#security-headers) the route's responses go without, refused when it names a header the framework does not send or one twice. `MaxBodyBytes` is the route's own [body cap](#request-body-limits), larger or smaller than the application's, unlimited and a value below 1 refused. `JsonMediaTypeUnchecked` lets the route's `BindJson` and `JsonHandler` read a body whatever its [media type](#json-body-media-type). `HmacCheckOrder` is the order the route's [HMAC firewall](SECURITY.md#internal-service-to-service-authentication-hmac) checks the body and the nonce in, `HmacCheckOrderNonceFirst` or
  `HmacCheckOrderBodyFirst` over the source's own, `HmacCheckOrderInherited` keeping it; any other value is refused, and the retired attribute `security.hmac.verifyBodyBeforeNonce` written in `Attributes` is refused naming its successor. The router keeps a protection that changes something under `RouteAttributeProtection` (`_protection`), header names in their canonical spelling; read it through [`RouteProtection(request)`](../../http/route.go), which answers a copy.
- The request attributes the kernel owns are the scheme, reserved under the framework's underscore prefix as `_scheme`, the forwarded-headers policy, as `_forwardedHeadersPolicy` ([`RequestAttributeForwardedHeadersPolicy`](../../http/request.go), read through `RequestForwardedHeadersPolicy`), the session, under the private `_session` (the third major keeps its released name `session`), and, on every request when `KernelConfig.JsonMediaTypeUnchecked` is set, an unmatched path's included, the route protection `_protection`; all are set **after** the route attributes, so a route attribute cannot replace them. Read the scheme through [`RequestAttributeScheme`](../../http/request.go), never through the literal key, and the session through [`RequestSession`](../../http/request_session.go), published with [`SetRequestSession`](../../http/request_session.go). The session is the one place the kernel reads back what a handler wrote: the response path saves and advertises whatever session is
  published when the response is written, which is what makes [`RegenerateRequestSession`](../../http/session.go) work.
- A `204` or `304` response carrying a body is written without it, as a `HEAD` answer is, since net/http refuses any body byte of those statuses; the body is closed, and the compression middleware leaves such a response uncoded.
- A response is told apart from another by identity, so its type must be comparable, a pointer for instance: a non-comparable response, a struct value holding its header map, is refused at every kernel event door and at the handler's answer with `a response must be of a comparable type, a pointer for instance`, naming the type, and answered `500`.
- A response body whose source fails after the status is written, a file read error, an upstream reader error or a broken gzip pipe, is logged as `failed to write response` and then aborts the connection with `ErrAbortHandler`, so the client sees a cut connection rather than a clean, truncated `200`; `kernel.terminate` is still dispatched.
- A handler that wrote to the writer itself is cut the same way when it, or a middleware around it, then panics or returns an error and the status sent is below 400: the failure is journaled as any other, and the client sees a broken connection, not a short file that reads as whole. An answer still in the server's buffer is lost whole, and a client may send a `GET` again. An HTTP/1.0 client, a proxy included, cannot see the cut unless the handler set `Content-Length`. A middleware that turns the error into a response keeps the connection. A handler that sent a 4xx or a 5xx keeps its response, and the error of a stream whose client left is no failure. After a success is written, a step that may fail without spoiling the answer journals its error and returns nil.
- A handler, or a listener of an event the kernel dispatches (the event dispatcher re-raises the sentinel rather than folding it into a listener failure), that panics with `net/http`'s `ErrAbortHandler` aborts the connection silently, as that sentinel documents, instead of being turned into a `500` plus an error log line. The check is on identity, so an application error merely wrapping the sentinel is unaffected.

## Userland API

### Contracts (`http/contract`)

- [`type Handler`](../../http/contract/handler.go)
- [`type Request`](../../http/contract/request.go) — `Post() (bagcontract.ParameterBag, error)`, the form read on first use, and `MaxBodyBytes() int`, the request's cap
- [`type Response`](../../http/contract/response.go)
- [`type Router`](../../http/contract/router.go)
- [`type RouteHandler`](../../http/contract/router.go)
- [`type RouteGroup`](../../http/contract/router_group.go)
- [`type RouteOptions`](../../http/contract/route_option.go)
- [`type RouteDefinition`](../../http/contract/route_definition.go) — the accessors of a registered route, `RequestType()` the type its options declared, nil when none
- [`type RouteRegistry`](../../http/contract/route_registry.go)
- [`type UrlGenerator`](../../http/contract/url_generator.go) — `GeneratePath(routeName, PathOptions) (string, error)` and `GenerateUrl(routeName, PathOptions) (string, error)`
- [`type PathOptions`](../../http/contract/url_generator.go) — `Parameters`, `Query` (`url.Values`, an empty key skipped, the keys sorted, a repeated key's values in order) and `Fragment`, written after the query
- [`type SessionCookiePolicy`](../../http/contract/kernel.go)
- [`type SessionCookieSecurePolicy`](../../http/contract/kernel.go) — `SessionCookieSecureFromScheme` (zero value), `SessionCookieSecureAlways`, `SessionCookieSecureNever`
- [`type ForwardedHeadersPolicy`](../../http/contract/kernel.go) — `TrustForwardedHeaders` and `TrustedProxies`, both needed; see [Forwarded headers and trusted proxies](#forwarded-headers-and-trusted-proxies)
- [`type MethodPolicy`](../../http/contract/kernel.go) — the policy the section above calls "the `MethodPolicy` of the contract", declared beside the two policies listed here
- [`type SessionPolicy`](../../http/contract/kernel.go) — `EmptyOnOutage`, the opt-in empty session for a session storage outage, installed through `KernelConfig.SessionPolicy`
- [`type Middleware`](../../http/contract/middleware.go)
- [`type RateLimiter`](../../http/contract/middleware.go) — what a userland limiter implements, `Allow(runtimeInstance, key, AllowOptions) (RateLimitDecision, error)`, `Reset(runtimeInstance, key) error` and `Refund(runtimeInstance, key, units, RefundOptions) error`; a limiter that wraps another hands the options on
- [`type RateLimitDecision`](../../http/contract/middleware.go) — `Allowed`, honoured even beside an error, `RetryAfter`, `Remaining` and `Limit`
- [`type MatchResult`](../../http/contract/router.go) — what the router answers a match with
- [`type RequestContext`](../../http/contract/request_context.go) — the per-request identity resolved under `ServiceRequestContext`
- [`type UrlGenerationRouteDefinition`](../../http/contract/url_generation_route_definition.go) — the narrower view of a route the url generator reads

### Core types and helpers (`http`)

- [`RenderExceptionResponse(runtimeInstance, request, err, ExceptionRenderOptions) httpcontract.Response`](../../http/exception_listener.go)
- [`type ExceptionRenderOptions`](../../http/exception_listener.go) — `DebugMode`, and `UnavailableRetryAfter`, the delay of the 503 a marked infrastructure failure earns, 5s when left out, a value outside 1s to 1h in whole seconds a panic naming the field
- [`const BuiltInExceptionListenerPriority`](../../http/exception_listener.go)
- [`NewKernelExceptionEvent(runtimeInstance, request, err, KernelExceptionEventConfig)`](../../http/kernel_event.go) — [`KernelExceptionEventConfig`](../../http/kernel_event.go) holds `UnavailableRetryAfter`, 5s when left out, a refused value a panic naming the field
- [`(*KernelExceptionEvent).UnavailableRetryAfter() time.Duration`](../../http/kernel_event.go) — the delay a marked infrastructure failure is answered with, the kernel's
- [`(*KernelExceptionEvent).IsPropagationStopped() bool`](../../http/kernel_event.go)
- [`CloseDiscardedResponseBody(response, DiscardedBodyOptions)`](../../http/router_utility.go) — [`DiscardedBodyOptions`](../../http/router_utility.go) holds `Logger`, which receives a failed close, the emergency logger when left out, a typed nil panicking naming `DiscardedBodyOptions.Logger` once the body is closed
- [`(*KernelRequestEvent).Refuse(err error)`](../../http/kernel_event.go)
- [`(*KernelRequestEvent).Refusal() error`](../../http/kernel_event.go)
- Cross-site request forgery ([`csrf.go`](../../http/csrf.go)): `CsrfToken(request) (string, error)`, a masked token of the session's secret, issued under `SessionKeyCsrf` (`_csrf`) on the first call; `VerifyCsrfToken(request, presented) (bool, error)`; `RotateCsrfToken(request) error`; `IsSafeMethod(method) bool`, exactly `GET`, `HEAD`, `OPTIONS` and `TRACE`; `DefaultCsrfHeaderName` (`X-CSRF-Token`), `DefaultCsrfFieldName` (`_csrf_token`); [`RequestCarriesSessionCookie(request) bool`](../../http/request_session.go); [`RouteProtection(request)`](../../http/route.go) and `RouteAttributeProtection`
- [`ErrRequestBodyTooLarge`](../../http/request_body.go) — the head of the cause chain of every `413` the framework answers for a body past its cap
- [`ErrUnsupportedMediaType`](../../http/request_body.go) — the head of the cause chain of the `415` a JSON binding answers for a body that is not [JSON](#json-body-media-type)
- Security header names ([`header.go`](../../http/header.go)): `HeaderContentTypeOptions`, `HeaderFrameOptions`, `HeaderReferrerPolicy`, `HeaderStrictTransportSecurity`, `HeaderContentSecurityPolicy`, `HeaderCrossOriginOpenerPolicy`, `HeaderCrossOriginResourcePolicy`, `HeaderPermissionsPolicy`; `SecurityHeaderNames() []string`, a copy of the eight
- Router and registry:
    - [`NewRouter()`](../../http/router.go)
    - [`NewRouterWithRouteRegistry(routeRegistry *RouteRegistry)`](../../http/router.go)
    - [`HandleJson[RequestBody](routeHandler httpcontract.RouteHandler, pattern string, handle, options httpcontract.RouteOptions, config JsonHandlerConfig)`](../../http/typed_handler.go) — registers `JsonHandler(handle, config)` and declares `RequestBody` as the route's request type; another declared type is refused with a panic
    - [`ControllerHandler(controller any) httpcontract.Handler`](../../http/router_utility.go) — a controller function as a handler, its first argument `httpcontract.Request` itself, a concrete request type refused since a middleware may hand it another implementation, every later one resolved by its type from the runtime scope at each request; a function of another shape is refused with a panic where it is built
    - [`NewRouteRegistry()`](../../http/route_registry.go)
    - `Router.Group(groupConfig httpcontract.GroupConfig) httpcontract.RouteGroup` ([`router_group.go`](../../http/router_group.go)) — `PathPrefix`, `NamePrefix`, `Requirements` and `Defaults`, the maps copied, and the group takes no setting once built
    - [`type RouteOptions`](../../http/contract/route_option.go) — `Name`, `Methods`, `Host`, `Schemes`, `Requirements`, `Defaults`, `Locales`, `Priority`, `Attributes`, `Protection` and `RequestType`, the zero value a route under no name for every method, host and scheme; `Handle` takes it by value and copies its lists and maps; a method that is not one token, a scheme other than `http` or `https`, and a requirement with an empty name or pattern or on a parameter the pattern does not carry are refused at registration, a group's requirement reaching only the routes that carry its parameter

- URL generator:
    - [`NewUrlGenerator(httpcontract.RouteRegistry, UrlGeneratorConfig)`](../../http/url_generator.go) — `UrlGeneratorConfig{PublicUrl}`, the base `GenerateUrl` answers behind, a base that is no clean http or https url refused with a panic naming the field

- Route parameter requirements:
    - [`type Requirement`](../../http/constraint.go)
    - [`NewRequirement(parameterName string, pattern string) *Requirement`](../../http/constraint.go)
    - [`RouteZones() []string`](../../http/route.go), [`IsRouteZone(zone string) bool`](../../http/route.go) — the declared zones and the membership test the refusals name them by
    - [`FilterRouteManifestByZone(RouteManifest, zone string) (RouteManifest, error)`](../../http/route_manifest.go)
    - [`NewRequirements(requirements []*Requirement) map[string]string`](../../http/constraint.go) — nil declares none; takes what `NewRequirement` and the `Require*` helpers return; refuses a nil requirement, an empty parameter name, an empty pattern and one parameter declared twice, each of which it used to drop in silence and each of which failed OPEN
    - [`RequireAlphaLowercase`](../../http/constraint.go) / [`RequireAlpha`](../../http/constraint.go) / [`RequireNumeric`](../../http/constraint.go) / [`RequireAlphaNumeric`](../../http/constraint.go)
    - Constants: [`ConstraintAlphaLowercase`, `ConstraintAlpha`, `ConstraintNumeric`, `ConstraintAlphaNumeric`](../../http/constraint.go)

- Server-Sent Events:
    - [`type ServerSentEvent`](../../http/server_sent_event.go), encoded under `id`, `event`, `data` and `retry`; `Retry` is a `time.Duration` the stream and the JSON carry in whole milliseconds, a positive value below 1ms refused at `Send`
    - [`type ServerSentEventBackplaneMessage`](../../http/server_sent_event_backplane_message.go) with [`EncodeServerSentEventBackplaneMessage(ServerSentEventBackplaneMessage) ([]byte, error)`](../../http/server_sent_event_backplane_message.go) and [`DecodeServerSentEventBackplaneMessage(payload []byte, supported []serializercontract.FormatVersion, logger loggingcontract.Logger) (ServerSentEventBackplaneMessage, error)`](../../http/server_sent_event_backplane_message.go), the marked wire a backplane carries between instances; the decode reads it by its exact keys, and a message without the marker, its event under the Go field names, is translated when `supported` lists `serializercontract.FormatVersion3`, the legacy read warning written on `logger`, and refused with `serializercontract.ErrFormatVersionRefused` otherwise; a nil `supported` is the current version alone, a declared list resolved through `serializer.ResolveSupportedFormatVersions`
    - [`type ServerSentEventWriter`](../../http/server_sent_event.go) with [`NewServerSentEventWriter(nethttp.ResponseWriter, ServerSentEventWriterConfig) (*ServerSentEventWriter, error)`](../../http/server_sent_event.go), [`(*ServerSentEventWriter).Send(ServerSentEvent) error`](../../http/server_sent_event.go), [`(*ServerSentEventWriter).Comment(string) error`](../../http/server_sent_event.go), [`(*ServerSentEventWriter).Ping() error`](../../http/server_sent_event.go). Both `Send` (`Id`/`Event`/`Data`) and `Comment` strip `CR`/`LF` from caller-supplied text so a dynamic value cannot inject extra Server-Sent Events fields or events; `Send` additionally treats a bare `CR`, `LF`, or `CRLF` inside `Data` as a data-line boundary per the EventSource specification.
    - [`type ServerSentEventHub`](../../http/server_sent_event_hub.go) with [`NewServerSentEventHub(ServerSentEventHubConfig)`](../../http/server_sent_event_hub.go), [`Subscribe(topic string, options SubscribeOptions) (*ServerSentEventSubscriber, error)`](../../http/server_sent_event_hub.go), [`type SubscribeOptions`](../../http/server_sent_event_hub.go) (`Buffer bound.Count`), [`Unsubscribe(*ServerSentEventSubscriber)`](../../http/server_sent_event_hub.go), [`Broadcast(runtimeInstance containercontract.Runtime, topic string, event ServerSentEvent) int`](../../http/server_sent_event_hub.go), [`DeliverLocal(topic string, event ServerSentEvent) int`](../../http/server_sent_event_hub.go), [`SubscriberCount(topic string) int`](../../http/server_sent_event_hub.go), [`DroppedEventCount() uint64`](../../http/server_sent_event_hub.go), and the cross-instance backplane/shutdown surface [`SetBackplane(ServerSentEventBackplane)`](../../http/server_sent_event_hub.go),
      [`ClearBackplane(context.Context) error`](../../http/server_sent_event_hub.go), [`BackplaneFailures() uint64`](../../http/server_sent_event_hub.go), [`CloseWithContext(context.Context) error`](../../http/server_sent_event_hub.go), [`IsClosed() bool`](../../http/server_sent_event_hub.go)
    - [`type ServerSentEventSubscriber`](../../http/server_sent_event_hub.go) with [`(*ServerSentEventSubscriber).Events() <-chan ServerSentEvent`](../../http/server_sent_event_hub.go), [`(*ServerSentEventSubscriber).DroppedCount() uint64`](../../http/server_sent_event_hub.go), [`(*ServerSentEventSubscriber).Topic() string`](../../http/server_sent_event_hub.go)

- Response helpers:
    - [`JsonResponse`](../../http/response.go)
    - [`JsonErrorResponse`](../../http/response.go)
    - [`HtmlResponse`](../../http/response.go)
    - [`TextResponse`](../../http/response.go)
    - [`EmptyResponse`](../../http/response.go) — sets no `Content-Type`; a handler's `[]byte` result goes out as `application/octet-stream`
    - [`FileResponse`](../../http/response.go) — opens the path as given, with no containment check, and answers a regular file only, anything else refused as an error; never hand it a path built from client input without confining the name to a known directory first (see the GoDoc); the `Content-Type` comes from Go's extension table, then the framework's, which covers the common web, media, document and archive types; the file's size is declared as `Content-Length`, so a body cut short is detectable
    - [`AttachmentResponse`](../../http/response.go) — `FileResponse` plus a `Content-Disposition`; the same path-safety caveat applies
    - [`ConfinedFileResponse`](../../http/response.go) / [`ConfinedAttachmentResponse`](../../http/response.go) — the doors built for a client-steered name: the name is refused when absolute or climbing, the joined path is resolved through every symlink and checked against the resolved root, and only a regular file is answered; every refusal the name causes is one 404 `HttpException` with no server path in its body, while a blank or unresolvable root stays the application's 500; what remains open is the narrow swap window between the resolution and the open
    - [`BuildContentDisposition`](../../http/response.go)
    - [`RedirectResponse(statusCode, location)`](../../http/response.go) — 302 for a zero status; refuses by panic a location that leaves the application (a scheme, a scheme-relative `//`, a backslash), because a location built from client input is how an open redirect is minted; `RedirectFound` and `RedirectMovedPermanently` inherit the guard
    - [`RedirectExternalResponse(statusCode, location)`](../../http/response.go) — the unguarded form, whose name is the caller's assertion that the target is trusted
    - [`RedirectFound`](../../http/response.go)
    - [`RedirectMovedPermanently`](../../http/response.go)
    - [`SetRetryAfter(response httpcontract.Response, delay time.Duration)`](../../http/response.go) — writes `Retry-After` as whole seconds, rounded up, replacing one already set; a delay of zero or below, or a nil response, writes nothing
    - [`SetChallenge(response httpcontract.Response, challenge string)`](../../http/response.go) — writes `WWW-Authenticate`, replacing one already set; an empty challenge, or a nil response, writes nothing

- Shared caches:
    - [`MarkResponsePrivate(request httpcontract.Request) error`](../../http/response_private_mark.go) — marks the request's answer as addressed to the admitted client, so a static file server writes `Cache-Control: private` for it; the security listeners mark a request a firewall rule admitted, an access rule other than `PUBLIC_ACCESS` claims, or a firewall covers with no access rule claiming it, and a nil request is refused
    - [`ResponseMarkedPrivate(request httpcontract.Request) bool`](../../http/response_private_mark.go) — answers whether the request is marked; a nil request is not

- Observability:
    - [`WithMatchedRouteRecorder(parent context.Context) (context.Context, *MatchedRouteRecorder)`](../../http/matched_route_recorder.go) — a context carrying a fresh recorder for a wrapper around the kernel's `nethttp.Handler`; the kernel writes the matched route's pattern into it before the `kernel.request` listeners run, so a request they answer early carries it too, and `MatchedRouteRecorder.Pattern()` reads it, safe from any goroutine, empty for a path no route claims, a `405`, an automatically answered `OPTIONS` and a refused path; a parent that already carries a recorder is answered as it is, so every wrapper of one request reads the same one, and the first route the kernel matches wins; the OpenTelemetry handler decorator names its span by it instead of the raw path

- Cookies:
    - [`SetCookie(response httpcontract.Response, cookie *nethttp.Cookie)`](../../http/cookie.go) — appends one `Set-Cookie`, refusing a nil cookie, an empty name, and a name that is not a valid token, which the standard library would serialize as an empty header, with a panic and creating the header map when the response carries none
    - [`DeleteCookie(response httpcontract.Response, cookie *nethttp.Cookie)`](../../http/cookie.go) — the expiring counterpart of the cookie its `Name`, `Path` and `Domain` name, the value `SetCookie` takes; an empty path is read as `/`, a cookie set with a `Domain` must name it, since the browser matches a deletion on that domain alone, and a nil cookie or an empty name is refused. A `__Secure-` name is deleted with `Secure`, and a `__Host-` name with `Secure`, path `/` and no domain whatever was passed — the browser rejects a prefixed Set-Cookie that breaks its prefix contract, the deleting one included, so a deletion written without them silently never happened; a `Partitioned` cookie is deleted `Partitioned`, `Secure` and `SameSite=None`, since the browser keeps it in its partition otherwise and ignores a cross-site deletion that is not `SameSite=None`, and a `Secure` one keeps `Secure`; the deletion carries no value, `MaxAge` -1 and `HttpOnly`, and reads no other field of the
      cookie

- Session:
    - [`RegenerateRequestSession(request httpcontract.Request) (sessioncontract.Session, error)`](../../http/session.go)
    - [`AdmitRequestSession(request httpcontract.Request, account string) error`](../../http/session.go) — admits the request's session under the account through `Manager.AdmitSession`, under the manager's storage timeout, past the cap ending the account's oldest sessions; the door a firewall's sign-in door uses, and a hand-written sign-in's, which passes `security.SessionAccount(firewallName, userIdentifier)` to share the door's account
    - [`OnSessionPersisted(request httpcontract.Request, callback SessionPersistedCallback) error`](../../http/session_persisted_callback.go) — registers a callback the response path runs once, in registration order, after it persisted the request's session and before it writes the response; a nil request or callback is refused
    - [`type SessionPersistedCallback`](../../http/session_persisted_callback.go) (`func(persistErr error) error`) — handed the storage call's error, nil when it landed or none was made; its error is raised as a handler's error, the session cookie kept, and logged when the response was already committed

- Container helpers:
    - [`const ServiceRouteRegistry`](../../http/service_resolver.go)
    - [`const ServiceUrlGenerator`](../../http/service_resolver.go)
    - [`const ServiceRouter`](../../http/service_resolver.go)
    - [`const ServiceRequestContext`](../../http/service_resolver.go)
    - [`RouteRegistryMustFromRuntime(containercontract.Runtime)`](../../http/service_resolver.go)
    - [`RouteRegistryMustFromResolver(context.Context, containercontract.Resolver)`](../../http/service_resolver.go)
    - [`UrlGeneratorMustFromRuntime(containercontract.Runtime)`](../../http/service_resolver.go)
    - [`UrlGeneratorMustFromResolver(context.Context, containercontract.Resolver)`](../../http/service_resolver.go)
    - [`RouterMustFromRuntime(containercontract.Runtime)`](../../http/service_resolver.go)
    - [`RouterMustFromResolver(context.Context, containercontract.Resolver)`](../../http/service_resolver.go)
    - [`RequestContextFromRuntime(runtimeInstance)`](../../http/service_resolver.go) / [`RequestContextMustFromRuntime(runtimeInstance)`](../../http/service_resolver.go) — the only accessors of `ServiceRequestContext`, which lives on the request scope; a runtime that is not a request's answers an error under `containercontract.ErrRuntimeKindRefused` naming both kinds, where the second panics

### CORS (`http/cors`)

- Policy:
    - [`type Service`](../../http/cors/service.go)
    - [`type Config`](../../http/cors/service.go)
    - [`NewService`](../../http/cors/service.go)
    - [`RestrictiveService`](../../http/cors/service.go)

- Middleware:
    - [`Middleware`](../../http/cors/middleware.go)

- Listener:
    - [`RegisterListeners`](../../http/cors/listener.go)
    - [`RegisterRequestListener`](../../http/cors/listener.go)
    - [`RegisterResponseListener`](../../http/cors/listener.go)

### Middleware (`http/middleware`)

- Security headers:
    - [`type SecurityHeadersConfig`](../../http/middleware/security_headers.go) — `Disabled` and one field per header, empty its default, `SecurityHeaderDisabled` (`off`) none; `DefaultContentTypeOptions`, `DefaultFrameOptions`, `DefaultReferrerPolicy`, `DefaultStrictTransportSecurity`
    - [`NewSecurityHeaders(config)`](../../http/middleware/security_headers.go) — resolves the set, panicking naming the field it refuses; `Apply(headers, request)` sets each header the target lacks, leaving out the route's `Protection.SecurityHeadersDisabled` and HSTS off `https`; `Middleware()`
    - [`RegisterSecurityHeadersResponseListener(token, eventDispatcher, securityHeaders)`](../../http/middleware/security_headers_listener.go) — the application's boot door, guarded by a framework token no application can build, registering the `kernel.response` listener at `SecurityHeadersResponseListenerPriority` (`-200`), tagged `melody.security_headers`, a nil value refused naming the argument; the application registers it itself, and the middleware is the application's door

- Compression:
    - [`type CompressionConfig`](../../http/middleware/compression.go) — `CompressAuthenticatedResponses`, off by default; `Level`, gzip's level, 0 and -1 the default, -2 to 9 kept, any other value refused; `MinSize`, a [`bound.Count`](../../bound/limit.go), 1024 left out, at least 1, unlimited refused, held in memory per response of unknown length before the middleware decides; `ExcludedContentTypes`, prefixes compared without case, nil the media and archive family (`image/`, `video/`, `audio/`, `application/zip`, `application/gzip`, `application/x-gzip`), an empty list none; `ExcludedPaths`. The zero value is the default configuration
    - [`CompressionMiddleware(config CompressionConfig)`](../../http/middleware/compression.go) — resolves and copies the configuration when it is built, panicking naming a field it refuses; the answer to a request carrying the session cookie or an `Authorization` header stays uncompressed unless `CompressAuthenticatedResponses` is set, because of the BREACH class; the session cookie means any session holder, logged in or not; a token source reading another cookie or header, `HmacTokenSource` and `ImpersonationTokenSource` among them, is not seen, and excludes its paths through `ExcludedPaths`; a `206` and any response carrying `Content-Range` stay uncompressed, since their ranges name bytes of their own body, a `multipart/byteranges` `206` included, and so does one whose `Cache-Control` carries `no-transform` or that already carries a `Content-Encoding`, a precompressed static answer passing through untouched; a compressed response drops `Accept-Ranges` and its strong `ETag` is made
      weak, so a stream coded on the fly is never resumed by range; these rules and the `Accept-Encoding` reader are the ones the static file server's compressed cache applies; `Vary` still names `Accept-Encoding` alone, so a shared cache must not store an authenticated response
    - Honors `Accept-Encoding` q-values (RFC 7231) — a header of more than sixty-four members is read as unparsable and the response is not compressed, since the members past the cap can carry the refusal the members before it do not, and a legitimate header never reaches the cap —, emits `Vary: Accept-Encoding`, and streams the gzip output through [`io.Pipe`](https://pkg.go.dev/io#Pipe) so response bodies never fully land in memory.

- Rate limiting:
    - [`RateLimitMiddleware`](../../http/middleware/rate_limit.go)
    - [`RegisterRateLimitRequestListener`](../../http/middleware/rate_limit_listener.go) — the `kernel.request` door at [`RateLimitRequestListenerPriority`](../../http/middleware/rate_limit_listener.go) (`200`), metering before the security chain; the default key is the client address
    - [`type RateLimitConfig`](../../http/middleware/rate_limit.go) — the configuration beside the positional limiter, the zero value the default: `KeyExtractor`, nil the client address; `OnLimitExceeded`, nil a `429` carrying the decision's `Retry-After`; `ClientIpResolver`, nil the direct peer; read once when the door is built
    - [`type KeyExtractor`](../../http/middleware/rate_limit.go) (`func(httpcontract.Request) string`)
    - [`type OnLimitExceeded`](../../http/middleware/rate_limit.go) (`func(request httpcontract.Request, decision httpcontract.RateLimitDecision) (httpcontract.Response, error)`) — a response without its own `Retry-After`, and an `*exception.HttpException` returned without a delay, is served with the decision's
    - [`type ClientIpResolver`](../../http/middleware/rate_limit.go) (`func(httpcontract.Request) string`) — optional: nil reads the direct peer
    - [`DefaultClientIp`](../../http/middleware/rate_limit.go)
    - [`KernelAttestedClientIp`](../../http/middleware/client_ip.go) — a `ClientIpResolver` reading the client the serving kernel's `ForwardedHeadersPolicy` attests, the direct peer for a request no kernel served; the login door's default
    - [`NewForwardedClientIpResolver`](../../http/middleware/client_ip.go) — a `ClientIpResolver` that reads the client from `X-Forwarded-For` against a trusted-proxy policy of its own; pass it as the `ClientIpResolver` of a `RateLimitConfig` or a `QuickLimitConfig` whose key must trust another list than the kernel's
    - [`IpFixedWindowRateLimit(limit int, config QuickLimitConfig)`](../../http/middleware/rate_limit.go) / [`IpSlidingWindowRateLimit(limit int, config QuickLimitConfig)`](../../http/middleware/rate_limit.go) — a fixed and a sliding window of `limit` requests per `QuickLimitConfig.Window` per client address, at least 1, read through `ClientIpResolver`, nil the direct peer
    - [`UserRateLimit(limit int, userId KeyExtractor, config QuickLimitConfig)`](../../http/middleware/rate_limit.go) — a sliding window of `limit` requests per `QuickLimitConfig.Window` per user `userId` reads, a nil `userId` refused, an anonymous request charged to its address
    - Limiters:
        - [`type FixedWindowLimiter`](../../http/middleware/rate_limit.go) — restores the whole allowance at the window edge rather than proportionally to elapsed time, so an instant straddling that edge can admit up to twice the rate; `SlidingWindowLimiter` holds the rate over every trailing window
        - [`NewFixedWindowLimiter(name string, limit int, window time.Duration, config LimiterConfig)`](../../http/middleware/rate_limit.go)
        - [`type SlidingWindowLimiter`](../../http/middleware/rate_limit.go)
        - [`NewSlidingWindowLimiter(name string, limit int, window time.Duration, config LimiterConfig)`](../../http/middleware/rate_limit.go)
        - [`type LimiterConfig`](../../http/middleware/rate_limit.go) — `MaxKeys` 1,000,000 and `CleanupInterval` 5m left out, unlimited refused on both; `FullTable`, `LimiterFullTableEvictOldest` left out, a full table evicting its least recently seen key, `LimiterFullTableKeepSpent` the opt-in never evicting a spent key and refusing a newcomer while every key is spent; `Clock`, nil the system clock

- Static:
    - [`StaticMiddleware`](../../http/middleware/static.go)

### Static file server (`http/static`)

- [`type FileServer`](../../http/static/file_server.go)
    - [`NewFileServer(config Config)`](../../http/static/file_server.go) — panics at construction on what it cannot serve: a `CacheMaxAge` below 0, unlimited or set beside `CacheDisabled`, the embedded mode without a filesystem, a public directory the embedded filesystem does not hold as a directory. It copies its `Config`, lists included, so the server is immutable once built. In the embedded mode, `Config.FileSystem` (nil refused there, ignored in the filesystem mode), the content tag of a file with no modification time, every file of an embedded filesystem, is kept per path and size for the life of the server: such bytes must not change while it serves, or a same-length change is answered `304` over stale bytes, so a mutable filesystem must report modification times. [`static.VerifyConfig(token, config)`](../../http/static/file_server.go), the application's boot door guarded by a framework token, judges what `NewFileServer` would refuse of the doors that touch no file, the range,
      the precompressed and the compressed cache configuration, a cache directory inside the public directory included, and answers the refusal it would panic with, so the application refuses them at boot rather than when its static middleware is built.
    - [`ServeReader`](../../http/static/file_server.go) — the path every request actually takes: it answers a [`ServeReaderResult`](../../http/static/file_server.go), the `StatusCode`, the `Headers`, the `Body` as a reader the caller closes and `Served`, false when the request falls through to the next handler
    - [`Serve`](../../http/static/file_server.go) — the whole-response form, a [`ServeResult`](../../http/static/file_server.go) whose `Body` is the bytes; both take a [`ServeOptions`](../../http/static/file_server.go) beside the request, whose `Logger` receives the serve's read failures and refusals, the emergency logger when left out, a typed nil panicking naming `ServeOptions.Logger`

- [`type Config`](../../http/static/option.go) — the zero value serves `public` under `.` with `index.html`, `Cache-Control` with a 3600s max age, `private` on a marked request, and strong entity tags
    - `Mode`, `PublicDirectory`, `IndexFile`, `StripPrefix`, `WeakEtag`, `Root` and `FileSystem`, the filesystem consulted only in the embedded mode; `IndexFile` answers the mount root alone, `StripPrefix` must start with a slash, refused otherwise naming the field, and claims a path only at a segment boundary, `/static` claiming `/static/app.js` and never `/staticfiles/app.js`, which passes on at debug, and `PublicDirectory` is read trimmed; a file whose extension no table knows is served `application/octet-stream`
    - `CacheDisabled` sends no validator and no `Cache-Control` but on a marked request; `CacheMaxAge`, a [`bound.Count`](../../bound/limit.go), is 3600 left out, at least 0, unlimited refused, and refused beside `CacheDisabled`
    - `Cache-Control` is `public`, and `private` on a request [`MarkResponsePrivate`](../../http/response_private_mark.go) marked, a bare `private` with `CacheDisabled`; `PrivateMarkIgnored` answers a marked request as an unmarked one (see [Cache-Control on protected paths](#cache-control-on-protected-paths))
    - `AllowedDotPrefixes` names the dot-prefixed **first** path elements the server may retrieve; `nil` reads as [`DefaultAllowedDotPrefix`](../../http/static/option.go) (`.well-known`) alone, an empty list refuses every dot-prefixed path, and an [`AllowedDotPrefixAll`](../../http/static/option.go) (`"*"`) entry admits every dot-prefixed element at any depth
    - `ExcludedPaths` names the path prefixes the server declines without touching the disk, compared against the request path as it arrived; the built-in server is given [`HttpConfiguration.StaticExcludedPaths()`](../../config/contract/http.go); an entry is a prefix as `security.NewPathPrefixMatcher` reads the path, before the strip prefix and any fold, so a firewall rule and this list select the same requests, a request for the mount root is compared a second time with the index file the root resolves to, an empty entry switches the server off, an entry without its leading slash gets one, and the default excludes nothing

    - `Range`, a [`RangeConfig`](../../http/static/option.go): `Disabled`, `MaxRanges` (64, at least 1, unlimited refused) and `CoalesceGap` (128 bytes, at least 0, unlimited refused), see [Range requests](#range-requests)
    - `Precompressed`, a [`PrecompressedConfig`](../../http/static/option.go): `Disabled` and `Encodings` of [`Encoding`](../../http/static/option.go) — `EncodingBrotli` (`.br`), `EncodingGzip` (`.gz`), `EncodingZstandard` (`.zst`) — `nil` reading as brotli then gzip, see [Precompressed files](#precompressed-files)
    - `CompressedCache`, a [`CompressedCacheConfig`](../../http/static/compressed_cache.go), off by default, see [Compressed cache](#compressed-cache); [`CompressedCacheUnavailable(token, config Config)`](../../http/static/compressed_cache.go), the application's boot door guarded by a framework token, answers why an enabled cache serves identity, `nil` when it is off or usable

- [`type Mode`](../../http/static/option.go) — `ModeFilesystem` / `ModeEmbedded`; the zero value is `ModeFilesystem`, any other value is refused at construction naming `Config.Mode`
