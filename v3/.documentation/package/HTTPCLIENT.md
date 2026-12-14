# HTTPCLIENT

The [`httpclient`](../../httpclient) package provides a small outbound HTTP client abstraction with a typed request options builder and typed response helpers.

## Scope

This package is intended for simple outbound HTTP calls from userland and framework modules. It wraps Go’s `net/http` client with:

- a reusable base URL + default headers configuration,
- composable request options (headers, query params, body, JSON),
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
    - [`NewHttpClientConfig`](../../httpclient/http_client_config.go)
- Request option builders:
    - [`RequestOptions`](../../httpclient/request_option.go)
    - [`NewRequestOptions`](../../httpclient/request_option.go)
    - `WithHeader`, `WithQuery`, `WithJson`, `WithTimeout`, … in [`request_option.go`](../../httpclient/request_option.go)
- Response types and helpers:
    - [`Response`](../../httpclient/response.go) / [`NewResponse`](../../httpclient/response.go)
    - [`StreamResponse`](../../httpclient/stream_response.go) / [`NewStreamResponse`](../../httpclient/stream_response.go)
- Authorization option helpers:
    - [`AuthorizationOptions`](../../httpclient/authorization_options.go)
    - [`BasicAuthorizationOptions`](../../httpclient/authorization_options.go)

## Usage

The example below builds one client for the service, holds it, and closes it when the application is done with the service — the client owns an idle connection pool, so building one per call leaks parked connections and building it inside the called function was exactly that.

```go
package main

import (
    "time"

    "github.com/precision-soft/melody/v3/httpclient"
)

type HealthResponse struct {
    Status string `json:"status"`
}

func newApiClient() *httpclient.HttpClient {
    return httpclient.NewHttpClient(
        httpclient.NewHttpClientConfig(
            "https://api.example.com",
            5*time.Second,
            map[string]string{
                "accept": "application/json",
            },
        ),
    )
}

func callHealthEndpoint(client *httpclient.HttpClient) (string, error) {
    response, requestErr := client.Get(
        "/health",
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
    client := newApiClient()
    defer client.Close()

    _, _ = callHealthEndpoint(client)
}
```

## Footguns & caveats

- `Response.Json` unmarshals the response body as-is; it does not validate content-type headers.
- **The target is resolved against the base url by RFC 3986, and a base url with a path wants its trailing slash.** An absolute-path target (`/users`) replaces the base path entirely, a relative one (`users`) merges over the last segment of the base path, and an empty target names the base resource itself, with its trailing slash. Because the merge cuts the last segment of a base spelled without a trailing slash, `NewHttpClientConfig` and `SetBaseUrl` refuse such a base by panic; a base with an empty path (`https://host`) is legal.
- **A based client refuses a target whose RESOLVED url leaves the base origin** — the configured headers and authorization would otherwise travel to a host the target string chose. The judgment on the resolved url covers the network-path form (`//other.example/x`) and any spelling of the scheme. A caller that talks to more than one origin builds a client without a base url; a relative target on such a client is refused by name, because the request it would build can name no host at all.
- `NewHttpClientConfig` copies headers defensively; modifications to the input map after construction are not observed. **Header maps are canonicalized at every door**: the constructor refuses a map whose two spellings collapse onto one header by panic, at the wiring; `SetHeaders`, a request-time door with no error to return, writes nothing from such a map and keeps the refusal for the request, which fails with `request option refused` naming the index of the option; `SetHeader` stores the canonical spelling so a rotation overwrites the entry it means to; and `RequestOptions.Headers()`/`Query()` hand out copies — the setters are the one door that writes, so a write into a getter's map reaches nothing.
- **A query option replaces the url's pair of the same name and leaves every other pair as written.** `WithQuery` and `WithQueryParams` are appended to the url's own query, a pair the url already names under an option key replaced; every other pair, one net/url would refuse included, reaches the server byte for byte.
- **A secret belongs in a header, not in the url — but an error will not spill it.** Every url this package puts into a message or an error context is sanitized: the userinfo and the query values are replaced, while the scheme, host, path and parameter names survive for diagnosis. A url net/url refuses keeps only its scheme when an "@" sits past the first "/", "?" or "#" of its authority, since a password holding one of them leaves no trustworthy end to the userinfo, and the parse error it is reported with has every quoted span redacted. A url that parses with a userinfo, or with a host and port, and an "@" in its path, in a query name or in its fragment keeps only its scheme for the same reason, since a password holding "/", "?" or "#" is read past its authority; an "@" in a query value is the value's own and is redacted with it. The `*url.Error` net/http answers a failed exchange with stays in the error chain — `errors.As(err, &urlErr)` is the form retry and breaker code is written
  in, and `net.Error`, `errors.Is(err, context.DeadlineExceeded)` and the refused-connection cause all read through it — carrying the sanitized url in place of the one it quoted. On a cross-origin redirect the client also strips `Referer`, which net/http would otherwise populate with the full previous url.
- **The credentials the client attaches are stripped on every redirect hop once the chain has left the original origin, a scheme downgrade included, a hop that comes back to the origin included.** The configured headers, the request's headers, `Authorization`, `Cookie`, `Proxy-Authorization` and `Referer` are the caller's to one origin, and the `Location` that would carry them elsewhere is chosen by the server; a chain that never leaves the origin keeps them.
- **`TransportConfig` reads every non-positive value as "not set".** A zero or negative field takes the default beside it, as on the first two majors; the meanings net/http gives to zero — an unbounded idle pool, no idle or response-header deadline — and the meaning `net.Dialer` gives to a negative keep-alive cannot be reached through this type; a deployment that needs one asks for a duration large enough to be the same thing in practice. `MaxIdleConnsPerHost` follows a positive `MaxIdleConns` unless set itself. `DefaultTransportConfig()` is the fully populated statement of the defaults. The pointer fields that reach those meanings belong to v4.
- `NewDefaultHttpClient` uses an empty base URL and a default timeout. Set a base URL via `HttpClientConfig` or `SetBaseUrl`.
- **Hold the client, close it when done.** Every client builds its own transport with an idle connection pool — a hundred connections per host, kept for ninety seconds — and dropping the last reference releases none of them. `Close` releases the idle pool; it does not abort requests in flight, and the client stays usable afterwards.
- **A `StreamResponse` belongs to the caller, on every path.** `RequestStream` hands back a body that is still on the wire, and by default the streaming client carries no whole-request deadline, so a stream that is not closed pins its connection and its descriptor for the life of the process. The default is what is dropped, not the option: a **positive** `WithTimeout` is honoured on this path too and bounds the whole exchange, body read included, which is exactly what a long-lived stream usually must not have. A negative one folds into the configured timeout rather than unbounding the stream. Close it even when the status is one you do not like and you never read the body.
- **`Body()` after `Close()` reads as a failure, not as nil.** A watchdog goroutine closing an indefinite stream is the ordinary shape, so the accessor never hands back a nil reader; the first read reports that the stream is closed, and the reader's own `Close` succeeds.
- **The response body cap bounds the stream too, the inherited default included.** `Request` caps the body it reads whole into memory, at ten mebibytes by default, and `RequestStream` enforces the same cap on the body as it is read: a stream that legitimately carries more names its own cap through `WithMaxResponseBodyBytes`. A non-positive cap is refused before anything is dialled, on both paths.
- **A bearer token wins over a basic credential** when both are set, because the two cannot share one `Authorization` header. A basic credential travels whenever it was asked for, empty halves included — `WithBasicAuth("", key)` is the ordinary shape of an api key spelled as a password, and `WithBasicAuth("", "")` sends `Basic` with two empty halves because that is what was asked for. **The typed credential is applied last**: it wins over an `Authorization` header written through the client's configuration or `WithHeader`, the credential being the caller's statement about the request's identity.

## Userland API

### Contracts (`httpclient/contract`)

- [`type Client`](../../httpclient/contract/http_client.go)
- [`type RequestOption`](../../httpclient/contract/request_option.go)
- [`type RequestOptions`](../../httpclient/contract/request_option.go)
- [`type AuthorizationOptions`](../../httpclient/contract/request_option.go)
- [`type BasicAuthorizationOptions`](../../httpclient/contract/request_option.go)
- [`type Response`](../../httpclient/contract/response.go)
- [`type StreamResponse`](../../httpclient/contract/stream_response.go)

### Implementations (`httpclient`)

- [`type HttpClient`](../../httpclient/http_client.go)
    - [`NewDefaultHttpClient()`](../../httpclient/http_client.go)
    - [`NewHttpClient(*HttpClientConfig)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Get(urlString string, options ...httpclientcontract.RequestOption) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Post(urlString string, body any, options ...httpclientcontract.RequestOption) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Put(urlString string, body any, options ...httpclientcontract.RequestOption) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Patch(urlString string, body any, options ...httpclientcontract.RequestOption) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Delete(urlString string, options ...httpclientcontract.RequestOption) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Request(method string, urlString string, options ...httpclientcontract.RequestOption) (httpclientcontract.Response, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).RequestStream(method string, urlString string, options ...httpclientcontract.RequestOption) (httpclientcontract.StreamResponse, error)`](../../httpclient/http_client.go)
    - [`(*HttpClient).RequestStreamWithContext(contextInstance context.Context, method string, urlString string, options ...httpclientcontract.RequestOption) (httpclientcontract.StreamResponse, error)`](../../httpclient/http_client.go) — `RequestStream` bounded from the outside; cancelling the context ends the request and the body read
    - [`(*HttpClient).SetBaseUrl(baseUrl string)`](../../httpclient/http_client.go) — refuses a base whose path lacks its trailing slash, the constructor's rule
    - [`(*HttpClient).SetHeader(key string, value string)`](../../httpclient/http_client.go) — stores the canonical spelling
    - [`(*HttpClient).SetTimeout(timeout time.Duration)`](../../httpclient/http_client.go)
    - [`(*HttpClient).Close() error`](../../httpclient/http_client.go) — releases the idle connections the client's transport holds
- [`type HttpClientConfig`](../../httpclient/http_client_config.go)
    - [`NewHttpClientConfig(baseUrl string, timeout time.Duration, headers map[string]string) *HttpClientConfig`](../../httpclient/http_client_config.go)
    - [`WithTransport(transport *TransportConfig) *HttpClientConfig`](../../httpclient/http_client_config.go) — the door a transport comes through
    - [`WithoutRedirects() *HttpClientConfig`](../../httpclient/http_client_config.go) — the client hands a redirect back as the response it is, status and `Location` included, instead of following it; a `POST` answered 301, 302 or 303 is otherwise re-sent by `net/http` as a `GET` without its body
    - [`FollowsRedirects() bool`](../../httpclient/http_client_config.go) — reads the policy back
- [`type TransportConfig`](../../httpclient/transport_config.go) — value fields: a non-positive value takes the default
    - [`DefaultTransportConfig() *TransportConfig`](../../httpclient/transport_config.go)
- Request options:
    - [`NewRequestOptions()`](../../httpclient/request_option.go)
    - `WithHeader`, `WithHeaders`, `WithQuery`, `WithQueryParams`, `WithBody`, `WithJson`, `WithTimeout`, `WithBearerToken`, `WithBasicAuth`, `WithMaxResponseBodyBytes`
- Responses:
    - [`type Response`](../../httpclient/response.go)
        - [`NewResponse(...)`](../../httpclient/response.go)
        - `StatusCode`, `Status`, `Headers`, `Body`, `Request`, `Json`, `String`, `IsSuccess`, `IsClientError`, `IsServerError`
    - [`type StreamResponse`](../../httpclient/stream_response.go)
        - [`NewStreamResponse(...)`](../../httpclient/stream_response.go)
