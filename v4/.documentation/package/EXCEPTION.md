# EXCEPTION

The [`exception`](../../exception) package provides Melody’s fail-fast and structured error primitives. It standardizes error construction with contextual metadata, supports HTTP-aware exceptions, and provides a single place to convert fatal conditions into panics or process exits.

## Scope

Melody uses this package to:

- construct errors with structured context (`exception.NewError`, `exception.NewWarning`, …),
- attach and extract loggable context from arbitrary errors,
- mark errors as already logged to avoid duplicate logging,
- represent HTTP errors (`HttpException`) in the HTTP stack,
- enforce fail-fast behavior (`exception.Panic`) instead of raw `panic`.

## Subpackages

- [`exception/contract`](../../exception/contract)\
  Shared contracts (`Context`, `ContextProvider`, `AlreadyLogged`).

## Responsibilities

- Provide the structured error type itself:
    - [`Error`](../../exception/error.go) — message + loggable context + wrapped cause + log level
- Error constructors and error utilities:
    - [`NewError`](../../exception/error_new.go)
    - [`NewWarning`](../../exception/error_new.go)
    - [`NewInfo`](../../exception/error_new.go)
    - [`NewEmergency`](../../exception/error_new.go)
    - [`FromError`](../../exception/utility.go)
    - [`FromErrorAs`](../../exception/utility.go)
    - [`LogContext`](../../exception/utility.go)
    - [`MarkLogged`](../../exception/utility.go)
    - [`IsAlreadyLogged`](../../exception/utility.go)
    - [`ChainAs`](../../exception/chain.go) — what `errors.As` answers, returning on a chain whose `Unwrap` reaches itself: a link met twice is read once and a search stops after 65,536 links, answering false; a link that panics while it is read ends the search answering false
    - [`ChainIs`](../../exception/chain.go) — the same search for what `errors.Is` answers
    - [`PanicCause`](../../exception/utility.go)
- Fail-fast helpers:
    - [`Panic`](../../exception/panic.go)
    - [`Exit`](../../exception/panic.go)
    - [`ExitError`](../../exception/exit.go)
    - [`NewExitError`](../../exception/exit.go)
- HTTP exception helpers:
    - [`HttpException`](../../exception/http_exception.go)
    - [`IsHttpException`](../../exception/http_exception.go)
    - [`AsHttpException`](../../exception/http_exception.go)
    - [`ValidationFailed`](../../exception/http_exception.go)
    - [`NewHttpError`](../../exception/http_exception_new.go), the constructor that declares a client-facing code, translation key and parameters, the cause, and the `Retry-After` delay
    - HTTP exception constructors (status helpers) in [`http_exception_new.go`](../../exception/http_exception_new.go)
- The infrastructure mark:
    - [`MarkInfrastructureFailure`](../../exception/infrastructure_failure.go)
    - [`IsInfrastructureFailure`](../../exception/infrastructure_failure.go)
    - [`AnswersUnavailable`](../../exception/infrastructure_failure.go)

## Usage

### Fail-fast on missing configuration

```go
package main

import (
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func requireHttpAddress(configuration configcontract.Configuration) string {
    address := configuration.Http().Address()
    if "" == address {
        exception.Panic(
            exception.NewError(
                "missing http address",
                map[string]any{
                    "parameter": "http.address",
                },
                nil,
            ),
        )
    }

    return address
}
```

### Wrap an underlying error with context

```go
package main

import (
    "os"

    "github.com/precision-soft/melody/v4/exception"
)

func readFile(path string) []byte {
    data, readErr := os.ReadFile(path)
    if nil != readErr {
        exception.Panic(
            exception.NewError(
                "failed to read file",
                map[string]any{
                    "path": path,
                },
                readErr,
            ),
        )
    }

    return data
}
```

## Footguns & caveats

- `exception.Panic` is the framework-standard fail-fast mechanism; it intentionally does not attempt to recover.
- Context keys should use camelCase (for example, `"serviceName"`, `"httpStatusCode"`), consistent with framework conventions.
- `MarkLogged` enables suppressing duplicate logs when errors cross layers. It marks the nearest markable error in the chain — the same depth at which `IsAlreadyLogged` reads the mark back — so marking a wrapped error is not a no-op.
- The mark belongs to one occurrence of a failure, not to the error value. `MarkLogged` writes into the value itself, so they suit an error the writer created for this one failure; a value returned from more than one request — a package-level sentinel, a remember flight's error handed to every waiter — carries a mark into every request that meets it afterwards, and those requests file no record. The http kernel and the built-in exception listener therefore never mark the error a handler returns or a panic carries: they hand the exception event a marked carrier of the request's own occurrence, which `IsAlreadyLogged` reads at the outermost link and `errors.Is`/`errors.As` read through, and the listener attaches the request coordinates to that carrier — the debug payload shows them beside the error's context — instead of writing them into the error. The one exception is an error a lower layer already logged: the kernel builds no carrier for it, and the listener writes the coordinates
  into its nearest `*exception.Error`. A reader of the event's error sees it marked; the value the handler returned stays unmarked, so the next request that returns it files its own record.
- `MarkLogged` has nowhere to write on an error whose chain carries no markable link: `errors.New`, `fmt.Errorf` and every runtime error implement neither exception type, so the call is a silent no-op and the next reader files the same failure again. A writer that filed its record for such an error returns `MarkLogged(FromError(err))` when `IsAlreadyLogged(MarkLogged(err))` still answers false: a marked melody error keeping the original as its cause. The wrap cannot change a resolved status: it is needed exactly when no `HttpException` is in the chain, which is exactly when the status was already the generic one.
- A recovery boundary that fabricates an error in place of a panic passes the recovered value through [`PanicCause`](../../exception/utility.go) into the CAUSE slot, and captures `debug.Stack()` into the context under `panicStack`. An error-shaped panic value kept only in a context slot collapses to its bare message — the JSON logger stringifies an error it finds in a context — so the context map and the cause chain of the very error that was raised reach no record at all, and the reason a write failed is gone while the stack that says where survives. `PanicCause` answers nothing for a typed nil, whose `Error()` would dereference a nil receiver at the first render of the record the boundary exists to write, and nothing for a panic value that is not an error, which the boundary still renders into its context.
- Every utility treats a typed nil — a non-nil `error` interface holding a nil concrete pointer — as the nil it means: `LogContext`, `FromError` and `FromErrorAs`, `MarkLogged` and both cause-chain builders neither panic on one nor hand one onward. The `Unwrap` of `Error` and of `HttpException` answers nil on a nil receiver, because `errors.Is` and `errors.As` call it on every link of a chain and a typed-nil link — `FromError(nil)` stored as another error's cause — is reached before any caller's guard; and the `From*` constructors render the message under the same recover `LogContext` uses, because they run inside the kernel's recovery defers, where an `Error()` that panics would raise a second panic through the defer reporting the first. `LogContext` assembles the message under `error`, the context of the nearest `ContextProvider`, the cause chain to the configured depth and the configured extra merged on top, a nil or typed-nil error answering a copy of the extra; a negative depth
  panics naming the field, before the error is read.
- The value ranges are enforced at construction: `NewExitError` refuses an exit code outside `[1, 255]` (`os.Exit` keeps only the low 8 bits, so 256 reports success from a dying process), and `NewHttpException`/`NewHttpError` refuse a status code outside `[400, 599]`, naming the status, the minimum and the maximum: an exception answers a client or a server error, and a success or a redirect raised as one would serve the error body as a success (`net/http`'s `WriteHeader` panics outside `[100, 999]` besides). A success and a redirect are written as responses, not raised as exceptions (a 1xx is no final answer: the http kernel refuses every one, 101 included, as a response's status and answers 500; a handler that upgrades writes the 101 on the connection it hijacked, and a handler can still send 103 on the writer before its response), and a status computed from a remote answer, as a proxying handler forwards it, is checked by its caller before it is raised. Both refusals are panics.
- `ValidationFailed` stores its detail under the `validationErrors` context key, the exported constant `exception.ContextKeyValidationErrors`, the one the built-in exception listener renders, through `RenderExceptionResponse`, into the JSON and the text/plain error bodies, through `ValidationErrors.WithoutRuleWiringContext()`, which leaves the rule-wiring detail out, with status 422; the html error page carries them too, escaped in a `<pre>` block.
- The log record built by `LogContext` takes `cause`/`causeChain`/`causeContextChain` from the top error's own wrap links — links, plural, because a joined error has several, and each branch contributes side by side — one entry per link; any link implementing `ContextProvider` contributes its context. Both chains hold at most `LogContextOptions.CauseChainDepth` links, 8 when left out, and the `Extra` map of the config is merged on top, its keys winning.
- The renderings `LogContext` and the `FromError*` constructors perform on a FOREIGN error are contained: the message is produced under a recover, and a provider's `Context()` is read under one, so an error whose own methods panic — often on the very nil field that made it panic-worthy — costs its text or its context and never the record reporting it; the panic value is kept in the lost half's place.
- The infrastructure mark tells a store or a remote that could not answer from a request that failed its checks, for every layer: an error returned through `MarkInfrastructureFailure`, from an application's storage, cache or handler or from a security component, is rendered `503 service unavailable` with `Retry-After` where an unmarked one is a `500`. The delay is the kernel's, `ApplicationConfig.HttpKernel.UnavailableRetryAfter` or `MELODY_HTTP_UNAVAILABLE_RETRY_AFTER`, 5s when left out; a firewall answers its own refusal with its own delay. `AnswersUnavailable` is the rule the renderer and the security machinery read: the mark counts unless an http status answers outside what it wraps, so `NewHttpError(400, {Cause: marked})` keeps its `400`, while a store's own status beneath the mark, `MarkInfrastructureFailure(NotFound(...))`, is answered `503` and its message, code and parameters are not served. The mark is a link in the chain, so wrapping a marked error further keeps it. In
  security, a `TokenValidator`, `TokenEnricher`, `ImpersonatedUserResolver`, token source or `Authenticator` returning a marked error answers the unavailable token, `503` with the firewall's `Retry-After` on a protected route and anonymous on a public one, where an unmarked error is the anonymous token; a sign-in handler returning one is answered `503` with the firewall's `Retry-After`, and a `Voter` or an `AccessDecisionManager` returning one answers `503` with reason `authorization_unavailable` instead of a denial. The outbox relay reads it on a transport's `Send`: a marked failure is an outage, charged no attempt unless the next row of the batch is delivered, which proves the transport reachable. A nil error, a typed nil included, stays nil. The message consumer reads the same rule: a handler failure it answers true for is retried outside `RetryPolicy.MaxRetries` (see [MESSAGEBUS.md](MESSAGEBUS.md#usage)).
- Both exception types guard their context map and already-logged mark internally, because a memoized failure (a container creation error, a container close error) is reachable from several request goroutines at once. Error handling otherwise stays single-threaded per request by design.

## Userland API

### Contracts (`exception/contract`)

- [`type Context`](../../exception/contract/context.go)
- [`type ContextProvider`](../../exception/contract/context.go)
- [`type AlreadyLogged`](../../exception/contract/already_logged.go)

### The error type (`exception`)

- [`type Error`](../../exception/error.go) — the structured error every constructor below returns. It carries a message, a loggable context, a wrapped cause and a log level, and it satisfies both [`exceptioncontract.ContextProvider`](../../exception/contract/context.go) and [`exceptioncontract.AlreadyLogged`](../../exception/contract/already_logged.go). All fields are unexported; the method set is the whole surface:
    - `Error() string` / `Message() string` — the message. Both return the same value, so `Error` reads the message alone and never the cause chain.
    - `Unwrap() error` / `CauseErr() error` — the wrapped cause, so `errors.Is` and `errors.As` traverse it.
    - `Context() exceptioncontract.Context` — a **copy** of the context, so a caller cannot mutate the error's own map.
    - `SetContext(context exceptioncontract.Context)` — replaces the context with a copy of the argument.
    - `SetContextValue(key string, value any)` — sets one key in place, for enriching an error as it crosses a layer.
    - `Level() loggingcontract.Level` — the level chosen by the constructor, which is what the logger records the error at.
    - `AlreadyLogged() bool` / `MarkAsLogged()` — the duplicate-log guard; [`MarkLogged`](../../exception/utility.go) is the free-function form that also handles a non-`*Error`.

  `Panic` takes an `*Error` rather than a plain `error`, so a foreign error is converted with [`FromError`](../../exception/utility.go) first.

### Constructors and utilities (`exception`)

- Error constructors — all four share the signature `(message string, context exceptioncontract.Context, causeErr error) *Error` and differ only in the level they stamp:
    - [`NewEmergency`](../../exception/error_new.go) — `LevelEmergency`
    - [`NewError`](../../exception/error_new.go) — `LevelError`
    - [`NewWarning`](../../exception/error_new.go) — `LevelWarning`
    - [`NewInfo`](../../exception/error_new.go) — `LevelInfo`
- Error utilities:
    - [`LogContext(err error, options LogContextOptions) Context`](../../exception/utility.go) — the loggable context of an error; [`LogContextOptions`](../../exception/utility.go) holds `Extra`, merged on top with its keys winning and nil adding nothing, and `CauseChainDepth`, the links of the cause chain and of the cause context chain written, 8 when left out, at least 1, a negative one refused with a panic naming it before the error is read; a nil or typed-nil error answers a copy of `Extra`
    - [`BuildCauseChain(causeErr error, maxDepth int) []string`](../../exception/utility.go) — the `causeChain` value a log record carries: every wrap link rendered as text, a pointer link once, breadth-first and bounded by `maxDepth` links visited in total (not by the tree's depth), with a joined error contributing each of its branches
    - [`BuildCauseContextChain(causeErr error, maxDepth int) []map[string]any`](../../exception/utility.go) — the `causeContextChain` counterpart, one context map per link that implements `ContextProvider`
    - [`FromError`](../../exception/utility.go)
    - [`FromErrorAs(err error, options FromErrorOptions) *Error`](../../exception/utility.go) — `FromError` at [`FromErrorOptions`](../../exception/utility.go)'s `Level`, error when left out, with its `Context` merged over the context of the nearest `ContextProvider`, its keys winning; the zero options answer exactly what `FromError` answers
    - [`MarkLogged`](../../exception/utility.go)
    - [`IsAlreadyLogged(err error) bool`](../../exception/utility.go)
- [`IsNil(value any) bool`](../../exception/nil.go) — whether a value is nil or an interface holding a nil channel, func, interface, map, pointer or slice, the typed nil a `nil ==` comparison misses; the one reader of that shape for the framework and every integration of the line, which refuse a typed-nil dependency through it ([the rule](./CONTAINER.md#optional-dependencies))
- Fail-fast and exit:
    - [`Panic(err *Error)`](../../exception/panic.go)
    - [`Exit(err *ExitError)`](../../exception/panic.go)
    - [`type ExitError`](../../exception/exit.go)
    - [`NewExitError(exitCode int, err *Error) *ExitError`](../../exception/exit.go)

### HTTP exceptions (`exception`)

- [`type HttpException`](../../exception/http_exception.go)
- [`IsHttpException(error) bool`](../../exception/http_exception.go)
- [`AsHttpException(error) *HttpException`](../../exception/http_exception.go)
- [`ValidationFailed(validationErrors any) *HttpException`](../../exception/http_exception.go)
- [`NewHttpError(statusCode int, config HttpErrorConfig) *HttpException`](../../exception/http_exception_new.go) — [`HttpErrorConfig`](../../exception/http_exception_new.go) holds `Code`, `Key`, `Message`, `Parameters`, `Cause`, `RetryAfter` and `Challenge`, every one optional, the zero value a bare exception of its status; the client-facing identity, read back through [`Code() string`](../../exception/http_exception.go), [`Key() string`](../../exception/http_exception.go) and [`Parameters() map[string]any`](../../exception/http_exception.go), which the kernel's error renderer serves inside the error object of the body, each left out when empty; the parameters are copied in and out, and the framework translates nothing; `RetryAfter`, read back through [`RetryAfter() time.Duration`](../../exception/http_exception.go), is served by the error renderer as the `Retry-After` header in whole seconds rounded up, zero serving none and a negative value refused by panic at construction;
  `Challenge`, read back through [`Challenge() string`](../../exception/http_exception.go), is served as the `WWW-Authenticate` header, empty serving none, refused by panic at construction on a status other than 401 or holding a control character or a line break
- Status constructors (for example, `BadRequest`, `NotFound`, `InternalServerError`) in [`http_exception_new.go`](../../exception/http_exception_new.go)

### The infrastructure mark (`exception`)

- [`MarkInfrastructureFailure(err error) error`](../../exception/infrastructure_failure.go) — marks err as a failure of the platform a layer stands on; a nil error stays nil, and the mark's text is the cause's
- [`IsInfrastructureFailure(err error) bool`](../../exception/infrastructure_failure.go) — a link of the chain carries the mark
- [`AnswersUnavailable(err error) bool`](../../exception/infrastructure_failure.go) — the mark, and no http status answering outside what it wraps
