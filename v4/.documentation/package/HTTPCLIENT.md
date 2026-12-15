# HTTPCLIENT

The [`httpclient`](../../httpclient) package provides a small outbound HTTP client abstraction with typed request options and typed response helpers.

## Scope

This package is intended for simple outbound HTTP calls from userland and framework modules. It wraps Go’s `net/http` client with:

- one configuration struct for the base URL, the default headers, the timeout, the transport and the redirect policy,
- one request options struct (headers, query params, body, JSON, timeout, credential, body cap),
- response helpers for decoding JSON and inspecting status classes,
- optional streaming responses.

## Subpackages

- [`httpclient/contract`](../../httpclient/contract)\
  Public contracts for the client, request options, and response types.

## Responsibilities

- Client construction and configuration:
    - [`HttpClient`](../../httpclient/http_client.go)
    - [`NewDefaultHttpClient`](../../httpclient/http_client.go)
    - [`NewHttpClient`](../../httpclient/http_client.go)
    - [`HttpClientConfig`](../../httpclient/http_client_config.go)
    - [`TransportConfig`](../../httpclient/transport_config.go)
    - [`RoundTripperDecorator`](../../httpclient/http_client_config.go)
- Request options:
    - [`RequestOptions`](../../httpclient/request_option.go) and [`BasicAuth`](../../httpclient/request_option.go), the contract's structs named in this package
- Response types and helpers:
    - [`Response`](../../httpclient/response.go) / [`NewResponse`](../../httpclient/response.go)
    - [`StreamResponse`](../../httpclient/stream_response.go) / [`NewStreamResponse`](../../httpclient/stream_response.go)

Every limit and timeout is a [`bound`](BOUND.md) field: left out it takes its default, `bound.Of` sets a value, and a value below the field's minimum, or unlimited on a field that does not admit it, is refused by `NewHttpClient` or by the request, naming the field.

## Usage

The example below builds one client for the service, holds it, and closes it when the application is done with the service — the client owns an idle connection pool, so building one per call leaks parked connections and building it inside the called function was exactly that.

```go
package main

import (
    "context"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/httpclient"
)

type HealthResponse struct {
    Status string `json:"status"`
}

func newApiClient() (*httpclient.HttpClient, error) {
    return httpclient.NewHttpClient(
        httpclient.HttpClientConfig{
            BaseUrl: "https://api.example.com",
            Timeout: bound.Of(5 * time.Second),
            Headers: map[string]string{
                "accept": "application/json",
            },
        },
    )
}

func callHealthEndpoint(runtimeInstance containercontract.Runtime, client *httpclient.HttpClient) (string, error) {
    response, requestErr := httpclient.For(runtimeInstance, client).Get(
        "/health",
        httpclient.RequestOptions{},
    )
    if nil != requestErr {
        return "", requestErr
    }

    var payload HealthResponse
    decodeErr := response.Json(&payload)
    if nil != decodeErr {
        return "", decodeErr
    }

    return payload.Status, nil
}

func main() {
    client, clientErr := newApiClient()
    if nil != clientErr {
        panic(clientErr)
    }
    defer func() {
        _ = client.CloseWithContext(context.Background())
    }()

    runtimeInstance := runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())

    _, _ = callHealthEndpoint(runtimeInstance, client)
}
```

## Signing a request

A [`RequestSigner`](../../httpclient/contract/request_signer.go) signs each request over the exact bytes it sends: `HttpClientConfig.Signer` is the client's, `RequestOptions.Signer` replaces it for one call, absent signs nothing. The client signs last, after the query is merged and the json body encoded, handing a [`SignableRequest`](../../httpclient/contract/request_signer.go) `{Method, Host, Path, Headers, Body}` whose `Host` is the authority the request goes to, its port included when the url names one, whose `Path` is the target the request line carries, the escaped path followed by `?` and the raw query when there is one, `/` for a url without a path and `/p?` for a url ending in an empty query, and whose `Headers` is a copy of the headers set before signing, and writes every header of the [`SignedRequest`](../../httpclient/contract/request_signer.go) answered, each of its values, after every one passed the checks below. Everything is decided before the dial, each refusal naming
the signer's field, `HttpClientConfig.Signer` or `RequestOptions.Signer`: a signer's error fails the call; an answer with no header, one header under two spellings, an empty header name, a name that is not a token, a header the transport writes or a hop consumes (`Host`, `Content-Length`, `Transfer-Encoding`,
`Connection`, `Keep-Alive`, `Proxy-Connection`, `Proxy-Authorization`, `Te`, `Trailer`, `Upgrade`) and a header with no value, an empty value or one holding a control character are refused, since the request would leave unsigned; a header of one of the signer's names already on the request is refused rather than overwritten, its `conflictsWith` naming where it came from (`RequestOptions.Headers`, `HttpClientConfig.Headers`, `RequestOptions.BearerToken`, `RequestOptions.BasicAuth`, the json body's `Content-Type` as `RequestOptions.Json`); a typed nil signer is refused naming its field. **A redirect hop is signed again only while the chain has stayed on the original origin.** Such a hop is signed over its own method, target and body, a `307` or `308` with the body again and a `301`, `302` or `303` turned into a `GET` with none, so the first hop's signature never travels on a later one; a signer refusing a hop fails the call before that hop is sent. Once a hop has left the origin, that
hop and every later one carry no
signature, stripped as the other credentials are, and none is signed again, a hop that comes back to the origin included, since its target was chosen by the other origin. The service-to-service pair is [`security.NewHmacRequestSigner`](../../security/hmac_request_signer.go) here and `security.HmacTokenSource` at the callee (see `SECURITY.md`); the client imports nothing of `security`.

```go
signer := security.NewHmacRequestSigner(envelopeSigner, security.HmacRequestSignerConfig{})

client, clientErr := httpclient.NewHttpClient(httpclient.HttpClientConfig{
    BaseUrl: "https://billing.internal/",
    Signer:  signer,
})
```

## The bound view

Every door of `httpclientcontract.Client` takes the runtime it runs under first, the request built over the runtime's context, so cancelling it ends the request; a nil runtime, a typed nil and one carrying no context are refused with `the runtime is nil or carries no context` before anything reaches `net/http`. Userland calls the client through `httpclient.Bound`, bound once to its request, run or delivery, whose methods take no runtime:

- `httpclient.For(runtimeInstance, clientInstance)` binds a client the caller holds; it allocates nothing and never panics, a nil client refused by the first door with `http client instance is nil`.
- `httpclient.FromRuntime(runtimeInstance, serviceName)` resolves the client the application registered under its own name through the runtime's scope and binds it; the framework registers none, so an application registers each client it needs, `registrar.RegisterService(name, func(resolver containercontract.Resolver) (*httpclient.HttpClient, error) { return httpclient.NewHttpClient(config) }, containercontract.RegisterOptions{})`, and a name nothing registered is answered as the error beside the zero view. `httpclient.MustFromRuntime(runtimeInstance, serviceName)` panics there instead, as `runtime.MustFromRuntime` does.
- A view is a value of one runtime: never kept in a service, a field or a goroutine that outlives it; the wiring generator refuses a constructor that asks for an `httpclient.Bound`. A call that needs another deadline binds again over `runtime.WithContext(runtimeInstance, deadlineContext)`.

## Footguns & caveats

- `Response.Json` unmarshals the response body as-is; it does not validate content-type headers.
- **The target is resolved against the base url by RFC 3986, and a base url with a path wants its trailing slash.** An absolute-path target (`/users`) replaces the base path entirely, a relative one (`users`) merges over the last segment of the base path, and an empty target names the base resource itself, with its trailing slash. Because the merge cuts the last segment of a base spelled without a trailing slash, `NewHttpClient` refuses such a base, a base that does not parse or is not absolute with a scheme and a host, and one whose scheme is neither `http` nor `https`, each naming `HttpClientConfig.BaseUrl`; a base with an empty path (`https://host`) is legal.
- **A based client refuses a target whose RESOLVED url leaves the base origin** — the configured headers and authorization would otherwise travel to a host the target string chose. The judgment on the resolved url covers the network-path form (`//other.example/x`) and any spelling of the scheme. A caller that talks to more than one origin builds a client without a base url; a relative target on such a client is refused by name, because the request it would build can name no host at all.
- `NewHttpClient` and every request copy the maps they are given; a write into a map after the call is not observed. **Header maps are canonicalized at every door**: `NewHttpClient` refuses a configuration whose `Headers` carry two spellings that collapse onto one header, and a request whose `RequestOptions.Headers` do fails before anything is dialled; both refuse `Host`, `Content-Length`, `Transfer-Encoding` and `Trailer`, which net/http writes from the request itself and drops from `Header`; `SetHeader` stores the canonical spelling so a rotation overwrites the entry it means to, and answers the same refusal for those four headers, storing nothing.
- **A query option replaces the url's pair of the same name and leaves every other pair as written.** `RequestOptions.Query` is appended to the url's own query, a pair the url already names under an option key replaced; every other pair, one net/url would refuse included, reaches the server byte for byte.
- **A secret belongs in a header, not in the url — but an error will not spill it.** Every url this package puts into a message or an error context is sanitized: the userinfo and the query values are replaced, while the scheme, host, path and parameter names survive for diagnosis. A url net/url refuses keeps only its scheme when an "@" sits past the first "/", "?" or "#" of its authority, since a password holding one of them leaves no trustworthy end to the userinfo, and the parse error it is reported with has every quoted span redacted. A url that parses with a userinfo, or with a host and port, and an "@" in its path, in a query name or in its fragment keeps only its scheme for the same reason, since a password holding "/", "?" or "#" is read past its authority; an "@" in a query value is the value's own and is redacted with it. The `*url.Error` net/http answers a failed exchange with stays in the error chain — `errors.As(err, &urlErr)` is the form retry and breaker code is written
  in, and `net.Error`, `errors.Is(err, context.DeadlineExceeded)` and the refused-connection cause all read through it — carrying the sanitized url in place of the one it quoted. On a cross-origin redirect the client also strips `Referer`, which net/http would otherwise populate with the full previous url.
- **The credentials the client attached are stripped on every redirect hop once the chain has left the original origin, a scheme downgrade included, a hop that comes back to the origin included; no door, by design.** The configured headers, the request's headers, `Authorization`, `Cookie`, `Proxy-Authorization` and `Referer` are the caller's to one origin, and the `Location` that would carry them elsewhere is chosen by the server, which is the party a credential must not be handed to on its say-so. A caller that means a credential to follow a redirect follows it by hand: build the client with `RedirectsDisabled`, read the `Location` of the 3xx it answers, judge the target, and send the next request with the credential it chose for that origin.
- **A 307 or 308 to another origin that would send the request body again is refused** with `httpclient.ErrCrossOriginBodyRedirect` in the chain, the other origin never reached: the headers stripped above say nothing of what the body carries. A hop net/http turns into a bodiless `GET` (301, 302, 303) and a hop on the request's own origin are followed as before. `HttpClientConfig.CrossOriginBodyRedirectAdmitted` is the Go-only door that follows it, the body sent again.
- **A `TransportConfig` field left out takes its default; no set value borrows a meaning from net/http.** The defaults, minimums and unlimited:

| Field                       | Default                         | Minimum                         | Unlimited                                         |
|-----------------------------|---------------------------------|---------------------------------|---------------------------------------------------|
| `DialTimeout`               | 10s                             | 1ms                             | refused                                           |
| `KeepAlive`                 | 30s                             | 1s                              | refused; `KeepAliveDisabled` turns the probes off |
| `MaxIdleConnections`        | 100                             | 1                               | admitted                                          |
| `MaxIdleConnectionsPerHost` | 100                             | 1                               | admitted                                          |
| `IdleConnectionTimeout`     | 90s                             | 1s                              | admitted                                          |
| `TlsHandshakeTimeout`       | 10s                             | 1ms                             | refused                                           |
| `ExpectContinueTimeout`     | 1s                              | 0, which sends the body at once | refused                                           |
| `ResponseHeaderTimeout`     | 15s                             | 1ms                             | refused                                           |
| `TlsConfig`                 | nil, Go's own TLS configuration | —                               | —                                                 |
| `Proxy`                     | nil, the environment            | —                               | —                                                 |
| `ProxyDisabled`             | false                           | —                               | —                                                 |

Every timeout but `IdleConnectionTimeout` refuses unlimited: the dial, handshake, response-header and 100-continue waits each guard against a peer that never answers, and `KeepAlive` has `KeepAliveDisabled`. `KeepAlive` set beside `KeepAliveDisabled` is refused.

The two idle pools are decided each on its own: `MaxIdleConnections` bounds the idle connections across every host, `MaxIdleConnectionsPerHost` those kept for one host, and net/http applies both, so the smaller one wins. Raising the total alone leaves each host at 100; a client that talks to many hosts sets both. `IdleConnectionsDisabled` keeps no connection idle, so every request dials its own over HTTP/1 and HTTP/2 alike, an HTTP/1 request carrying `Connection: close`, and refuses `MaxIdleConnections`, `MaxIdleConnectionsPerHost` or `IdleConnectionTimeout` set beside it.

- **`TransportConfig.TlsConfig`, `Proxy` and `ProxyDisabled` decide how the transport reaches a server.** `TlsConfig` is the TLS configuration of every connection the client dials — a private certificate authority, a client certificate, a minimum version — cloned by `NewHttpClient`, so a later change to the caller's value is not observed; nil is Go's own. HTTP/2 is still negotiated beside it. `InsecureSkipVerify` and a lowered `MinVersion` are admitted: they are the application's explicit Go, the one off door of certificate verification. `Proxy` picks the proxy of each request; nil reads `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`, which never proxy a loopback target. `ProxyDisabled` dials every request directly whatever the environment says, and `Proxy` set beside it is refused naming `TransportConfig.Proxy`. A redirect still strips `Proxy-Authorization`, and a proxy url is never written into an error, since it may carry a credential.

```go
pool := x509.NewCertPool()
pool.AppendCertsFromPEM(authorityPem)

certificate, _ := tls.X509KeyPair(clientCertificatePem, clientKeyPem)

client, clientErr := httpclient.NewHttpClient(httpclient.HttpClientConfig{
    BaseUrl: "https://ledger.internal/v1/",
    Transport: httpclient.TransportConfig{
        TlsConfig: &tls.Config{
            RootCAs:      pool,
            Certificates: []tls.Certificate{certificate},
            MinVersion:   tls.VersionTLS12,
        },
        ProxyDisabled: true,
    },
})
```

- `NewDefaultHttpClient` is `NewHttpClient(HttpClientConfig{})`: no base url, a 30s timeout, no header, the default transport, a 10 MiB response body cap and redirects followed up to net/http's cap of ten requests. The base url and the timeout are fixed at construction; a caller that needs another builds another client.
- **`HttpClientConfig.Timeout` bounds one whole exchange**: 30s by default, at least 1ms, and unlimited admitted for a client that must never cut an exchange. A request's `RequestOptions.Timeout` replaces it for that request, unlimited included. `MaxRedirects` bounds the requests an exchange makes while it follows redirects, the first included, ten by default as net/http counts its own cap, and is refused beside `RedirectsDisabled`.
- **`HttpClientConfig.RoundTripperDecorators` wrap the client's transport.** Each is a `func(next nethttp.RoundTripper) nethttp.RoundTripper`; the first is outermost, the chain is built once by `NewHttpClient` and a later change to the slice is not observed, and a nil entry or a decorator answering nil, a typed nil included, is refused naming the field and its `index`. A decorator sees every request the client puts on the wire, each redirect hop and every `RequestStream` and per-request timeout included, after the client attached its headers and credential. To add a header it clones the request first (`request.Clone(request.Context())`), as net/http asks of a `RoundTripper`. **A header a decorator adds crosses a redirect to another origin**: the redirect policy strips only the headers the client attached itself, so a decorator that adds a credential checks the request's host itself. The base transport stays the client's: `CloseWithContext` releases its idle pool whatever wraps it.
- **Every request takes the runtime first**, as `RequestStream` does: cancelling the runtime's context ends the exchange, the body read included, and a nil runtime, a typed nil and one carrying no context are refused with `the runtime is nil or carries no context`. The client timeout and `RequestOptions.Timeout` still bound the exchange from inside.
- **Hold the client, close it when done.** Every client builds its own transport with an idle connection pool — a hundred connections per host, kept for ninety seconds — and dropping the last reference releases none of them. `CloseWithContext` releases the idle pool; it does not abort requests in flight, and the client stays usable afterwards.
- **A `StreamResponse` belongs to the caller, on every path.** `RequestStream` hands back a body that is still on the wire, bounded like a buffered exchange: a `RequestOptions.Timeout` left out takes the client's `Timeout` (30s by default) and a value bounds the whole exchange, body read included. A long-lived stream sets `Timeout: bound.UnlimitedDuration()`, the door of a stream with no whole-exchange deadline, its header phase still bounded by `ResponseHeaderTimeout` and its body by the context `RequestStream` takes; such a stream that is not closed pins its connection and its descriptor for the life of the process. Close it even when the status is one you do not like and you never read the body.
- **`Body()` after `Close()` reads as a failure, not as nil.** A watchdog goroutine closing an indefinite stream is the ordinary shape, so the accessor never hands back a nil reader; the first read reports that the stream is closed, and the reader's own `Close` succeeds.
- **The response body cap bounds the stream too, the inherited default included.** `HttpClientConfig.MaxResponseBodyBytes` is the client's cap, ten mebibytes by default, at least one byte, unlimited refused at `NewHttpClient` naming the field, and every request that sets no `RequestOptions.MaxResponseBodyBytes` inherits it; a request's own cap wins over it for that request. `Request` caps the body it reads whole into memory, and `RequestStream` enforces the same cap on the body as it is read. A cap below one byte is refused before anything is dialled, on both paths; unlimited is refused where the body is held whole in memory, and admitted on `RequestStream` alone, where the caller reads the body as it arrives and owns how much of it it keeps.
- **A request names one credential**: `BearerToken` and `BasicAuth` set together are refused, because the two cannot share one `Authorization` header. A basic credential travels whenever it was asked for, empty halves included — `&httpclient.BasicAuth{Password: key}` is the ordinary shape of an api key spelled as a password, and `&httpclient.BasicAuth{}` sends `Basic` with two empty halves because that is what was asked for. **The typed credential is applied last**: it wins over an `Authorization` header written through the client's configuration, the credential being the caller's statement about the request's identity, and one beside an `Authorization` entry of the request's own `RequestOptions.Headers` is refused as the pair is, naming `RequestOptions.Headers`.
- **A request carries one body.** `Body` (a string or a `[]byte`, sent as it is) and `Json` (marshalled, sent as `application/json`) set together are refused, and so is either beside the body `Post`, `Put` and `Patch` take positionally, which they send as JSON; an untyped `nil` there sends no body and no `Content-Type`, while a typed nil (a nil slice, map or pointer) is marshalled to `null` and sent as JSON.

## Userland API

### Contracts (`httpclient/contract`)

- [`type Client`](../../httpclient/contract/http_client.go)
- [`type RequestOptions`](../../httpclient/contract/request_option.go) — `Headers`, `Query`, `Body`, `Json`, `Timeout bound.Duration`, `BearerToken`, `BasicAuth`, `MaxResponseBodyBytes bound.Count`, `Signer RequestSigner`
- [`type BasicAuth`](../../httpclient/contract/request_option.go) — `Username`, `Password`
- [`type RequestSigner`](../../httpclient/contract/request_signer.go) — `SignRequest(runtimeInstance, SignableRequest) (SignedRequest, error)`
- [`type SignableRequest`](../../httpclient/contract/request_signer.go) — `Method`, `Host` (the authority, its port included when named), `Path` (the request target as sent, `/` for none), `Headers` (a copy of the headers set before signing), `Body` (as sent)
- [`type SignedRequest`](../../httpclient/contract/request_signer.go) — `Headers nethttp.Header`, at least one, every value written
- [`type Response`](../../httpclient/contract/response.go)
- [`type StreamResponse`](../../httpclient/contract/stream_response.go)

### Implementations (`httpclient`)

- [`type HttpClient`](../../httpclient/http_client.go)
    - [`NewDefaultHttpClient()`](../../httpclient/http_client.go)
    - [`NewHttpClient(HttpClientConfig) (*HttpClient, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Get(runtimeInstance containercontract.Runtime, urlString string, options RequestOptions) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Post(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Put(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Patch(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Delete(runtimeInstance containercontract.Runtime, urlString string, options RequestOptions) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Request(runtimeInstance containercontract.Runtime, method string, urlString string, options RequestOptions) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).RequestStream(runtimeInstance containercontract.Runtime, method string, urlString string, options RequestOptions) (httpclientcontract.StreamResponse, error)`](../../httpclient/http_client.go) — cancelling the runtime's context ends the request and the body read
    - [`(*HttpClient).SetHeader(key string, value string) error`](../../httpclient/http_client.go) — stores the canonical spelling and refuses a transport-written header; the one setting a built client still takes, so a credential rotates without rebuilding the connection pool
    - [`(*HttpClient).CloseWithContext(closeContext context.Context) error`](../../httpclient/http_client.go) — releases the idle connections the client's own transport holds, whatever decorators wrap it
- [`type Bound`](../../httpclient/bound.go) — the client bound to one runtime: `Get`, `Post`, `Put`, `Patch`, `Delete`, `Request` and `RequestStream` without the runtime, `Runtime()` and `Client()`
    - [`For(runtimeInstance, clientInstance) Bound`](../../httpclient/bound.go)
    - [`FromRuntime(runtimeInstance, serviceName) (Bound, error)`](../../httpclient/bound.go)
    - [`MustFromRuntime(runtimeInstance, serviceName) Bound`](../../httpclient/bound.go)
- [`type HttpClientConfig`](../../httpclient/http_client_config.go) — `BaseUrl`, `Timeout bound.Duration`, `Headers`, `Transport TransportConfig`, `RedirectsDisabled`, `MaxRedirects bound.Count`, `MaxResponseBodyBytes bound.Count`, `RoundTripperDecorators []RoundTripperDecorator`, `CrossOriginBodyRedirectAdmitted`; `RedirectsDisabled` hands a redirect back as the response it is, status and `Location` included, instead of following it, where a `POST` answered 301, 302 or 303 is otherwise re-sent by `net/http` as a `GET` without its body, `Signer httpclientcontract.RequestSigner` (signs every request, a call's `RequestOptions.Signer` winning)
- [`type RoundTripperDecorator`](../../httpclient/http_client_config.go) — `func(next nethttp.RoundTripper) nethttp.RoundTripper`, the first of `HttpClientConfig.RoundTripperDecorators` outermost
- [`type TransportConfig`](../../httpclient/transport_config.go) — `bound` fields, `KeepAliveDisabled` and `IdleConnectionsDisabled`, `TlsConfig *tls.Config`, `Proxy func(request *nethttp.Request) (*url.URL, error)` and `ProxyDisabled`
- [`type RequestOptions`](../../httpclient/request_option.go) and [`type BasicAuth`](../../httpclient/request_option.go) — the contract's structs
- Responses:
    - [`type Response`](../../httpclient/response.go)
        - [`NewResponse(statusCode int, config ResponseConfig) *Response`](../../httpclient/response.go) — `Status`, `Headers`, `Body` and `Request`, for a `Client` of the application's own
        - `StatusCode`, `Status`, `Headers`, `Body`, `Request`, `Json`, `String`, `IsSuccess`, `IsClientError`, `IsServerError`
    - [`type StreamResponse`](../../httpclient/stream_response.go)
        - [`NewStreamResponse(statusCode int, body io.ReadCloser, config StreamResponseConfig) *StreamResponse`](../../httpclient/stream_response.go) — `Headers`
