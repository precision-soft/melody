package httpclient

import (
    "bytes"
    "context"
    "encoding/json"
    "io"
    "math"
    "net"
    nethttp "net/http"
    "net/url"
    "strings"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpclientcontract "github.com/precision-soft/melody/v4/httpclient/contract"
    "github.com/precision-soft/melody/v4/internal"
)

/* NewDefaultHttpClient builds a client with every default: no base url, a 30s timeout, no header, the default transport, redirects followed up to net/http's cap of ten requests. */
func NewDefaultHttpClient() *HttpClient {
    instance, err := NewHttpClient(HttpClientConfig{})
    if nil != err {
        exception.Panic(exception.NewError("the default http client configuration was refused", nil, err))
    }

    return instance
}

type HttpClient struct {
    client       *nethttp.Client
    transport    *nethttp.Transport
    mutex        sync.RWMutex
    baseUrl      string
    headers      map[string]string
    maxRedirects int
    signer       httpclientcontract.RequestSigner

    maxResponseBodyBytes int
}

/* NewHttpClient builds a client over its own net/http transport and idle connection pool: hold the client while the application calls the service, and close it when done, rather than building one per call. A configuration the client cannot honour is refused, naming the field: a limit below its minimum, an unlimited the field does not admit, a base url that does not parse, is not absolute or has a path without its trailing slash, two spellings of one header, MaxRedirects beside RedirectsDisabled, or a round tripper decorator that is nil or answers nil. */
func NewHttpClient(config HttpClientConfig) (*HttpClient, error) {
    if baseUrlErr := refuseMalformedBaseUrl(config.BaseUrl); nil != baseUrlErr {
        return nil, baseUrlErr
    }

    timeout, err := bound.Resolve(config.Timeout, timeoutRule)
    if nil != err {
        return nil, err
    }

    if true == config.RedirectsDisabled && false == config.MaxRedirects.IsAbsent() {
        return nil, exception.NewError(
            "the redirect cap is set on a client that follows no redirect",
            exceptioncontract.Context{
                "field": "HttpClientConfig.MaxRedirects",
            },
            nil,
        )
    }

    maxRedirects, err := bound.Resolve(config.MaxRedirects, maxRedirectsRule)
    if nil != err {
        return nil, err
    }

    maxResponseBodyBytes, err := bound.Resolve(config.MaxResponseBodyBytes, clientMaxResponseBodyBytesRule)
    if nil != err {
        return nil, err
    }

    headers, headersErr := canonicalizeHeaderMap(config.Headers)
    if nil != headersErr {
        return nil, headersErr
    }

    transportConfig, err := resolveTransportConfig(config.Transport)
    if nil != err {
        return nil, err
    }

    transportRouting, err := resolveTransportRouting(config.Transport)
    if nil != err {
        return nil, err
    }

    transport := &nethttp.Transport{
        Proxy:                 transportRouting.Proxy,
        TLSClientConfig:       transportRouting.TlsConfig,
        DialContext:           (&net.Dialer{Timeout: transportConfig.DialTimeout, KeepAlive: transportConfig.KeepAlive}).DialContext,
        ForceAttemptHTTP2:     true,
        MaxIdleConns:          transportConfig.MaxIdleConnections,
        MaxIdleConnsPerHost:   transportConfig.MaxIdleConnectionsPerHost,
        IdleConnTimeout:       transportConfig.IdleConnectionTimeout,
        TLSHandshakeTimeout:   transportConfig.TlsHandshakeTimeout,
        ExpectContinueTimeout: transportConfig.ExpectContinueTimeout,
        ResponseHeaderTimeout: transportConfig.ResponseHeaderTimeout,
        DisableKeepAlives:     transportConfig.DisableKeepAlives,
    }

    if nil != config.Signer && true == internal.IsNilInterface(config.Signer) {
        return nil, exception.NewError(
            "the request signer is a typed nil",
            exceptioncontract.Context{
                "field": "HttpClientConfig.Signer",
            },
            nil,
        )
    }

    roundTripper, decoratorErr := decorateRoundTripper(transport, config.RoundTripperDecorators)
    if nil != decoratorErr {
        return nil, decoratorErr
    }

    instance := &HttpClient{
        client: &nethttp.Client{
            /* an unlimited timeout resolves to zero, which net/http reads as no deadline */
            Timeout:   timeout.Value,
            Transport: roundTripper,
        },
        transport:    transport,
        baseUrl:      config.BaseUrl,
        headers:      headers,
        maxRedirects: maxRedirects.Value,
        signer:       config.Signer,

        maxResponseBodyBytes: maxResponseBodyBytes.Value,
    }

    instance.client.CheckRedirect = instance.credentialStrippingRedirectPolicy
    if true == config.RedirectsDisabled {
        instance.client.CheckRedirect = answerRedirectAsTheResponse
    }

    return instance, nil
}

/* decorateRoundTripper wraps the base transport last decorator first, so the first one is outermost. */
func decorateRoundTripper(transport *nethttp.Transport, decorators []RoundTripperDecorator) (nethttp.RoundTripper, error) {
    var roundTripper nethttp.RoundTripper = transport

    for index := len(decorators) - 1; index >= 0; index-- {
        decorator := decorators[index]
        if nil == decorator {
            return nil, exception.NewError(
                "http client round tripper decorator is nil",
                exceptioncontract.Context{
                    "field": "HttpClientConfig.RoundTripperDecorators",
                    "index": index,
                },
                nil,
            )
        }

        decorated := decorator(roundTripper)
        if true == internal.IsNilInterface(decorated) {
            return nil, exception.NewError(
                "http client round tripper decorator answered nil",
                exceptioncontract.Context{
                    "field": "HttpClientConfig.RoundTripperDecorators",
                    "index": index,
                },
                nil,
            )
        }

        roundTripper = decorated
    }

    return roundTripper, nil
}

/* answerRedirectAsTheResponse is the policy of a client built with RedirectsDisabled: net/http hands the redirect back unfollowed, body open, so the caller receives the 3xx. */
func answerRedirectAsTheResponse(request *nethttp.Request, via []*nethttp.Request) error {
    return nethttp.ErrUseLastResponse
}

/* requestCredentialHeadersKeyType keys the per-request credential header names on the request context, the only channel that reaches a redirect the client itself creates. */
type requestCredentialHeadersKeyType struct{}

var requestCredentialHeadersKey = requestCredentialHeadersKeyType{}

/* credentialStrippingRedirectPolicy keeps the client's redirect cap, ten by default as net/http's own, and removes every credential the client attaches from every hop once the chain has left the original origin, a scheme downgrade included, even a hop that comes back to it, since net/http builds each hop from the first request's headers; net/http strips only Authorization, WWW-Authenticate and Cookie, and only across domains. It is a method, not a closure over the header map, since net/http runs it on the request goroutine while SetHeader may be writing that map. */
func (instance *HttpClient) credentialStrippingRedirectPolicy(request *nethttp.Request, via []*nethttp.Request) error {
    if instance.maxRedirects <= len(via) {
        return exception.NewError(
            "stopped after too many redirects",
            exceptioncontract.Context{
                "redirects": len(via),
                "url":       sanitizeUrlForDiagnostics(request.URL.String()),
            },
            nil,
        )
    }

    if true == chainStayedOnOrigin(request, via) {
        return instance.signRedirectHop(request)
    }

    instance.mutex.RLock()
    for headerName := range instance.headers {
        request.Header.Del(headerName)
    }
    instance.mutex.RUnlock()

    if requestHeaderNames, ok := request.Context().Value(requestCredentialHeadersKey).([]string); true == ok {
        for _, headerName := range requestHeaderNames {
            request.Header.Del(headerName)
        }
    }

    request.Header.Del("Authorization")
    request.Header.Del("Cookie")
    request.Header.Del("Proxy-Authorization")

    /* net/http fills Referer with the full previous url, query included, and keeps it on a cross-origin hop, so a secret passed through the request's Query would reach the redirect target */
    request.Header.Del("Referer")

    return nil
}

/* requestSigningKeyType keys what a redirect hop is signed with on the request context, which net/http hands every hop it derives from the request. */
type requestSigningKeyType struct{}

var requestSigningKey = requestSigningKeyType{}

/* requestSigning is the runtime, the options and the encoded body of a signed request, read again for each hop of a redirect. */
type requestSigning struct {
    runtimeInstance containercontract.Runtime
    requestOptions  resolvedRequestOptions
    sentBody        []byte
    headerName      string
}

/* signRedirectHop signs a same-origin hop over its own method, target and body, since each hop is built from the first request's headers and the first signature binds the first target: a 307 or a 308 sends the body again, a hop turned into a GET sends none. */
func (instance *HttpClient) signRedirectHop(request *nethttp.Request) error {
    signing, isSigned := request.Context().Value(requestSigningKey).(*requestSigning)
    if false == isSigned {
        return nil
    }

    request.Header.Del(signing.headerName)

    var hopBody []byte
    if nil != request.GetBody {
        hopBody = signing.sentBody
    }

    _, signErr := instance.signRequest(signing.runtimeInstance, request, hopBody, signing.requestOptions)

    return signErr
}

/* withRequestCredentialHeaders carries the caller's per-request header names and the signer's to the redirect policy, which net/http hands a request derived from this one. */
func withRequestCredentialHeaders(request *nethttp.Request, headerNames []string) *nethttp.Request {
    if 0 == len(headerNames) {
        return request
    }

    return request.WithContext(
        context.WithValue(request.Context(), requestCredentialHeadersKey, headerNames),
    )
}

func chainStayedOnOrigin(request *nethttp.Request, via []*nethttp.Request) bool {
    for _, previousRequest := range via[1:] {
        if false == isSameOrigin(via[0].URL, previousRequest.URL) {
            return false
        }
    }

    return isSameOrigin(via[0].URL, request.URL)
}

/* isSameOrigin compares the scheme, the case-insensitive host and the effective port, so "https://host" and "https://host:443" are one origin. */
func isSameOrigin(origin *url.URL, target *url.URL) bool {
    if nil == origin || nil == target {
        return false
    }

    if false == strings.EqualFold(origin.Scheme, target.Scheme) {
        return false
    }

    if false == strings.EqualFold(origin.Hostname(), target.Hostname()) {
        return false
    }

    return effectivePort(origin) == effectivePort(target)
}

func effectivePort(value *url.URL) string {
    if port := value.Port(); "" != port {
        return port
    }

    switch strings.ToLower(value.Scheme) {
    case "https":
        return "443"
    case "http":
        return "80"
    }

    return ""
}

/* sanitizeUrlForDiagnostics strips the userinfo and the query values, where a url carries a secret, and keeps the scheme, host, path and parameter names. A url that does not parse is cut textually. */
func sanitizeUrlForDiagnostics(urlString string) string {
    parsed, err := url.Parse(urlString)
    if nil != err {
        return sanitizeUrlTextually(urlString)
    }

    /* a password holding "/" or "?" ends the authority inside it, so net/url reads its head as the userinfo, or as a host and port when no "@" precedes the cut, and its tail as the path or a query name: such a url keeps only its scheme */
    if true == misreadCredentialTail(parsed) {
        return parsed.Scheme + "://" + internal.RedactedQueryValue
    }

    if nil != parsed.User {
        parsed.User = url.UserPassword(internal.RedactedQueryValue, internal.RedactedQueryValue)
    }

    if "" != parsed.Opaque {
        /* an opaque url keeps its reference in one unparsed span, so net/url finds no userinfo in "http:user:secret@host/path" and only a textual cut reaches the credential */
        parsed.Opaque = redactAuthorityUserinfo(parsed.Opaque, 0)
    }

    if "" != parsed.RawQuery {
        parsed.RawQuery = internal.RedactQueryValuesForDiagnostics(parsed.RawQuery)
    }

    parsed.Fragment = ""
    parsed.RawFragment = ""

    return parsed.String()
}

/* mergeQueryOptions sets the option pairs on a raw query: a pair of the url naming an option key is replaced, every other pair is kept byte for byte, since a round trip through url.Values drops a pair net/url refuses, a bare ";" or a bad escape, and re-encodes the rest */
func mergeQueryOptions(rawQuery string, query map[string]string) string {
    options := url.Values{}
    for key, value := range query {
        options.Set(key, value)
    }

    pairs := make([]string, 0)
    for _, pair := range strings.Split(rawQuery, "&") {
        if "" == pair {
            continue
        }

        name, _, _ := strings.Cut(pair, "=")
        if decodedName, decodeErr := url.QueryUnescape(name); nil == decodeErr {
            if _, replaced := options[decodedName]; true == replaced {
                continue
            }
        }

        pairs = append(pairs, pair)
    }

    pairs = append(pairs, options.Encode())

    return strings.Join(pairs, "&")
}

/* misreadCredentialTail reports an "@" in the path, in a query name or in the fragment of a url whose authority net/url split at a ":", a userinfo or a host and port, a password holding "/", "?" or "#" leaving its tail there. A query value may carry an "@" of its own; a url with a port and an "@" in its path or its fragment loses its diagnostics with the rest, the price of failing closed. */
func misreadCredentialTail(parsed *url.URL) bool {
    if nil == parsed.User && false == strings.Contains(parsed.Host, ":") {
        return false
    }

    if true == strings.Contains(parsed.Path, "@") || true == strings.Contains(parsed.Fragment, "@") {
        return true
    }

    for _, pair := range strings.Split(parsed.RawQuery, "&") {
        name, _, _ := strings.Cut(pair, "=")
        if true == strings.Contains(name, "@") {
            return true
        }
    }

    return false
}

/* sanitizeUrlTextually removes the userinfo, the whole query and the fragment from a url net/url refused to parse. The userinfo is cut wherever the reference can carry one, since "//user:secret@host:notaport/path" reaches here with no "://". An "@" past the first "/", "?" or "#" of the authority leaves no trustworthy end to it, a password holding one of the three being the usual cause, so such a url keeps only what precedes its authority. */
func sanitizeUrlTextually(urlString string) string {
    authorityStart, hasAuthority := authorityStartIndex(urlString)
    if true == hasAuthority {
        authorityEnd := strings.IndexAny(urlString[authorityStart:], "/?#")
        if 0 <= authorityEnd && true == strings.Contains(urlString[authorityStart+authorityEnd:], "@") {
            return urlString[:authorityStart] + internal.RedactedQueryValue
        }
    }

    sanitized := urlString

    if referenceEnd := strings.IndexAny(sanitized, "?#"); 0 <= referenceEnd {
        if '?' == sanitized[referenceEnd] {
            sanitized = sanitized[:referenceEnd] + "?" + internal.RedactedQueryValue
        } else {
            sanitized = sanitized[:referenceEnd]
        }
    }

    if false == hasAuthority {
        return sanitized
    }

    return redactAuthorityUserinfo(sanitized, authorityStart)
}

/* authorityStartIndex reports where the region that can hold a userinfo begins: after the "://" of an absolute url, the leading "//" of a scheme-relative reference, or the ":" of an opaque one. The separator is the one that ends a scheme, so a "://" in a relative reference's query or path opens no authority. A relative path has no authority, and an "@" in it belongs to the path. */
func authorityStartIndex(value string) (int, bool) {
    if true == strings.HasPrefix(value, "//") {
        return len("//"), true
    }

    schemeEnd := schemeSeparatorIndex(value)
    if 0 > schemeEnd {
        return 0, false
    }

    if true == strings.HasPrefix(value[schemeEnd:], "://") {
        return schemeEnd + len("://"), true
    }

    return schemeEnd + len(":"), true
}

/* schemeSeparatorIndex reports the index of the ":" closing a scheme at the head of the value, or -1, under net/url's grammar: a letter, then letters, digits, "+", "-" and ".". */
func schemeSeparatorIndex(value string) int {
    for index := 0; index < len(value); index++ {
        currentByte := value[index]

        switch {
        case ':' == currentByte:
            if 0 == index {
                return -1
            }

            return index
        case ('a' <= currentByte && 'z' >= currentByte) || ('A' <= currentByte && 'Z' >= currentByte):
            continue
        case 0 == index:
            return -1
        case ('0' <= currentByte && '9' >= currentByte) || '+' == currentByte || '-' == currentByte || '.' == currentByte:
            continue
        default:
            return -1
        }
    }

    return -1
}

/* redactAuthorityUserinfo replaces the userinfo of the authority at authorityStart with the redacted pair. The authority ends at the first path separator, so an "@" in the path is left alone. */
func redactAuthorityUserinfo(value string, authorityStart int) string {
    authorityEnd := strings.Index(value[authorityStart:], "/")
    if 0 > authorityEnd {
        authorityEnd = len(value)
    } else {
        authorityEnd += authorityStart
    }

    userinfoEnd := strings.LastIndex(value[authorityStart:authorityEnd], "@")
    if 0 > userinfoEnd {
        return value
    }

    return value[:authorityStart] +
        internal.RedactedQueryValue + ":" + internal.RedactedQueryValue +
        value[authorityStart+userinfoEnd:]
}

/* Get, like every request door, is bound to the runtime's context and refuses an absent runtime. */
func (instance *HttpClient) Get(runtimeInstance containercontract.Runtime, urlString string, options RequestOptions) (httpclientcontract.Response, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "httpclient.HttpClient.Get"); nil != refuseErr {
        return nil, refuseErr
    }

    return instance.Request(runtimeInstance, nethttp.MethodGet, urlString, options)
}

/* Post sends the body as json; a Body or a Json in the options beside it is refused. */
func (instance *HttpClient) Post(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error) {
    return instance.requestWithJson(runtimeInstance, nethttp.MethodPost, urlString, body, options, "httpclient.HttpClient.Post")
}

/* Put sends the body as json; a Body or a Json in the options beside it is refused. */
func (instance *HttpClient) Put(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error) {
    return instance.requestWithJson(runtimeInstance, nethttp.MethodPut, urlString, body, options, "httpclient.HttpClient.Put")
}

/* Patch sends the body as json; a Body or a Json in the options beside it is refused. */
func (instance *HttpClient) Patch(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error) {
    return instance.requestWithJson(runtimeInstance, nethttp.MethodPatch, urlString, body, options, "httpclient.HttpClient.Patch")
}

func (instance *HttpClient) Delete(runtimeInstance containercontract.Runtime, urlString string, options RequestOptions) (httpclientcontract.Response, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "httpclient.HttpClient.Delete"); nil != refuseErr {
        return nil, refuseErr
    }

    return instance.Request(runtimeInstance, nethttp.MethodDelete, urlString, options)
}

func (instance *HttpClient) Request(runtimeInstance containercontract.Runtime, method string, urlString string, options RequestOptions) (httpclientcontract.Response, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "httpclient.HttpClient.Request"); nil != nilErr {
        return nil, nilErr
    }

    requestOptions, err := resolveRequestOptions(options, nil, false, responseBodyCap{inherited: instance.maxResponseBodyBytes}, instance.signer)
    if nil != err {
        return nil, err
    }

    return instance.exchange(runtimeInstance, method, urlString, requestOptions)
}

func (instance *HttpClient) requestWithJson(runtimeInstance containercontract.Runtime, method string, urlString string, body any, options RequestOptions, door string) (httpclientcontract.Response, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, door); nil != nilErr {
        return nil, nilErr
    }

    requestOptions, err := resolveRequestOptions(options, body, true, responseBodyCap{inherited: instance.maxResponseBodyBytes}, instance.signer)
    if nil != err {
        return nil, err
    }

    return instance.exchange(runtimeInstance, method, urlString, requestOptions)
}

func (instance *HttpClient) exchange(runtimeInstance containercontract.Runtime, method string, urlString string, requestOptions resolvedRequestOptions) (httpclientcontract.Response, error) {
    maxResponseBodyBytes := requestOptions.maxResponseBodyBytes

    request, err := instance.buildRequest(runtimeInstance, method, urlString, requestOptions)
    if nil != err {
        return nil, err
    }

    client := instance.clientForRequest(requestOptions.timeout)

    response, err := client.Do(request)
    if nil != err {
        return nil, newRequestFailedError(method, request.URL, err)
    }
    defer response.Body.Close()

    /* the +1 lets ReadAll see one byte past the cap; it saturates, since int64(math.MaxInt)+1 is negative and LimitReader would then read nothing */
    readLimit := int64(maxResponseBodyBytes)
    if math.MaxInt64 > readLimit {
        readLimit++
    }

    limitedReader := io.LimitReader(response.Body, readLimit)

    body, err := io.ReadAll(limitedReader)
    if nil != err {
        return nil, exception.NewError(
            "failed to read response body",
            exceptioncontract.Context{
                "method":     method,
                "url":        sanitizeUrlForDiagnostics(request.URL.String()),
                "statusCode": response.StatusCode,
            },
            err,
        )
    }

    if maxResponseBodyBytes < len(body) {
        return nil, exception.NewError(
            "response body exceeded max size",
            exceptioncontract.Context{
                "maxResponseBodyBytes": maxResponseBodyBytes,
                "method":               method,
                "url":                  sanitizeUrlForDiagnostics(request.URL.String()),
                "statusCode":           response.StatusCode,
            },
            nil,
        )
    }

    return NewResponse(
        response.StatusCode,
        ResponseConfig{
            Status:  response.Status,
            Headers: response.Header,
            Body:    body,
            Request: request,
        },
    ), nil
}

/* RequestStream hands the caller a response whose body is still on the wire, bound to the context: cancelling it ends the request and the body read. The caller owns the response and closes it on every path, since the stream carries no whole-stream deadline unless the request sets its Timeout to a value; absent and unlimited both leave it unbounded. The response body cap bounds the stream as it bounds a buffered body, the client's cap included; a stream alone admits an unlimited cap, which reads the body to its end. */
func (instance *HttpClient) RequestStream(
    runtimeInstance containercontract.Runtime,
    method string,
    urlString string,
    options RequestOptions,
) (httpclientcontract.StreamResponse, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "httpclient.HttpClient.RequestStream"); nil != nilErr {
        return nil, nilErr
    }

    requestOptions, err := resolveRequestOptions(options, nil, false, responseBodyCap{inherited: instance.maxResponseBodyBytes, streamed: true}, instance.signer)
    if nil != err {
        return nil, err
    }

    requestInstance, err := instance.buildRequest(runtimeInstance, method, urlString, requestOptions)
    if nil != err {
        return nil, err
    }

    clientInstance := instance.streamClientForRequest(requestOptions.timeout)

    response, err := clientInstance.Do(requestInstance)
    if nil != err {
        return nil, newRequestFailedError(method, requestInstance.URL, err)
    }

    var body io.ReadCloser = response.Body
    if false == requestOptions.maxResponseBodyUnlimited {
        body = newLimitedStreamBody(
            response.Body,
            requestOptions.maxResponseBodyBytes,
            method,
            sanitizeUrlForDiagnostics(requestInstance.URL.String()),
        )
    }

    return NewStreamResponse(
        response.StatusCode,
        body,
        StreamResponseConfig{Headers: response.Header.Clone()},
    ), nil
}

/* newRequestFailedError reports a failed exchange without the url net/http embeds in its error, which carries the query and userinfo into the logged cause chain. The *url.Error stays in the chain for errors.As, carrying the sanitized url, and the sanitized url sits in the context too. */
func newRequestFailedError(method string, requestUrl *url.URL, err error) error {
    urlForDiagnostics := ""
    if nil != requestUrl {
        urlForDiagnostics = sanitizeUrlForDiagnostics(requestUrl.String())
    }

    /* the link is rebuilt whatever its Err holds, so no shape of *url.Error reaches the record unsanitized */
    cause := err
    if urlErr, ok := err.(*url.Error); true == ok {
        cause = &url.Error{Op: urlErr.Op, URL: sanitizeUrlForDiagnostics(urlErr.URL), Err: urlErr.Err}
    }

    return exception.NewError(
        "request failed",
        exceptioncontract.Context{
            "method": method,
            "url":    urlForDiagnostics,
        },
        cause,
    )
}

/* the context is bound here: a later WithContext would drop the credential header names the redirect policy reads from it */
func (instance *HttpClient) buildRequest(
    runtimeInstance containercontract.Runtime,
    method string,
    urlString string,
    requestOptions resolvedRequestOptions,
) (*nethttp.Request, error) {
    fullUrl, err := instance.buildUrl(urlString, requestOptions.query)
    if nil != err {
        return nil, err
    }

    bodyReader, err := buildRequestBodyReader(requestOptions)
    if nil != err {
        return nil, err
    }

    var sentBody []byte
    if nil != requestOptions.signer && nil != bodyReader {
        /* every body the client admits is held in memory, so reading it here cannot fail and the signer sees the bytes sent */
        sentBody, _ = io.ReadAll(bodyReader)
        bodyReader = bytes.NewReader(sentBody)
    }

    request, err := nethttp.NewRequestWithContext(runtimeInstance.Context(), method, fullUrl, bodyReader)
    if nil != err {
        return nil, exception.NewError(
            "failed to create request",
            exceptioncontract.Context{
                "method": method,
                "url":    sanitizeUrlForDiagnostics(fullUrl),
            },
            /* net/url's parse error quotes the url, userinfo included, so it cannot travel as the cause */
            exception.NewError(sanitizeUrlParseError(err), nil, nil),
        )
    }

    instance.mutex.RLock()
    for key, value := range instance.headers {
        request.Header.Set(key, value)
    }
    instance.mutex.RUnlock()

    for key, value := range requestOptions.headers {
        request.Header.Set(key, value)
    }

    if true == requestOptions.json {
        request.Header.Set("Content-Type", "application/json")
    }

    applyAuthorization(request, requestOptions)

    credentialHeaderNames := make([]string, 0, len(requestOptions.headers)+1)
    for headerName := range requestOptions.headers {
        credentialHeaderNames = append(credentialHeaderNames, headerName)
    }

    if nil == requestOptions.signer {
        return withRequestCredentialHeaders(request, credentialHeaderNames), nil
    }

    signedHeaderName, signErr := instance.signRequest(runtimeInstance, request, sentBody, requestOptions)
    if nil != signErr {
        return nil, signErr
    }

    credentialHeaderNames = append(credentialHeaderNames, signedHeaderName)
    request = withRequestCredentialHeaders(request, credentialHeaderNames)

    return request.WithContext(
        context.WithValue(request.Context(), requestSigningKey, &requestSigning{
            runtimeInstance: runtimeInstance,
            requestOptions:  requestOptions,
            sentBody:        sentBody,
            headerName:      signedHeaderName,
        }),
    ), nil
}

/* signRequest writes the signer's header over the request as it is sent: the target the request line carries, the escaped path with its query, "/" for none, and the encoded body. A header the transport drops, rewrites or consumes on the way, an empty value and a name already on the request are refused naming the signer, since each would send the request unsigned. */
func (instance *HttpClient) signRequest(runtimeInstance containercontract.Runtime, request *nethttp.Request, sentBody []byte, requestOptions resolvedRequestOptions) (string, error) {
    signedHeader, signErr := requestOptions.signer.SignRequest(
        runtimeInstance,
        httpclientcontract.SignableRequest{
            Method: request.Method,
            Path:   request.URL.RequestURI(),
            Body:   bytes.Clone(sentBody),
        },
    )
    if nil != signErr {
        return "", exception.NewError(
            "the request signer refused the request",
            exceptioncontract.Context{
                "method": request.Method,
                "url":    sanitizeUrlForDiagnostics(request.URL.String()),
                "field":  requestOptions.signerField,
            },
            signErr,
        )
    }

    trimmedName := strings.TrimSpace(signedHeader.Name)
    if "" == trimmedName {
        return "", exception.NewError("the request signer answered no header name", exceptioncontract.Context{"field": requestOptions.signerField}, nil)
    }

    if false == isHeaderFieldToken(trimmedName) {
        return "", exception.NewError(
            "the request signer answered a header name that is not a token",
            exceptioncontract.Context{"field": requestOptions.signerField, "headerName": internal.BoundDiagnosticText(trimmedName)},
            nil,
        )
    }

    headerName := nethttp.CanonicalHeaderKey(trimmedName)
    if true == transportOwnedHeaderNames[headerName] {
        return "", exception.NewError(
            "the request signer answered a header the transport owns or does not forward",
            exceptioncontract.Context{"field": requestOptions.signerField, "headerName": headerName},
            nil,
        )
    }

    if "" == strings.TrimSpace(signedHeader.Value) || false == isHeaderFieldValue(signedHeader.Value) {
        return "", exception.NewError(
            "the request signer answered an empty header value or one holding a control character",
            exceptioncontract.Context{"field": requestOptions.signerField, "headerName": headerName},
            nil,
        )
    }

    if _, exists := request.Header[headerName]; true == exists {
        return "", exception.NewError(
            "the request already carries the signer's header",
            exceptioncontract.Context{
                "field":         requestOptions.signerField,
                "headerName":    headerName,
                "conflictsWith": instance.headerSourceOf(headerName, requestOptions),
            },
            nil,
        )
    }

    request.Header.Set(headerName, signedHeader.Value)

    return headerName, nil
}

/* transportOwnedHeaderNames are the headers net/http writes itself or a hop consumes, so a signature under one never reaches the callee */
var transportOwnedHeaderNames = map[string]bool{
    "Host":                true,
    "Content-Length":      true,
    "Transfer-Encoding":   true,
    "Connection":          true,
    "Keep-Alive":          true,
    "Proxy-Connection":    true,
    "Proxy-Authorization": true,
    "Te":                  true,
    "Trailer":             true,
    "Upgrade":             true,
}

/* headerSourceOf names the option a header already on the request came from */
func (instance *HttpClient) headerSourceOf(headerName string, requestOptions resolvedRequestOptions) string {
    if _, exists := requestOptions.headers[headerName]; true == exists {
        return "RequestOptions.Headers"
    }

    if "Authorization" == headerName && "" != requestOptions.bearerToken {
        return "RequestOptions.BearerToken"
    }

    if "Authorization" == headerName && nil != requestOptions.basicAuth {
        return "RequestOptions.BasicAuth"
    }

    if "Content-Type" == headerName && true == requestOptions.json {
        return "RequestOptions.Json"
    }

    instance.mutex.RLock()
    _, clientHeader := instance.headers[headerName]
    instance.mutex.RUnlock()

    if true == clientHeader {
        return "HttpClientConfig.Headers"
    }

    return "the request"
}

/* isHeaderFieldToken reports whether the name is an RFC 9110 token, the only spelling a field name may take */
func isHeaderFieldToken(name string) bool {
    for index := 0; index < len(name); index++ {
        character := name[index]
        if ('a' <= character && 'z' >= character) || ('A' <= character && 'Z' >= character) || ('0' <= character && '9' >= character) {
            continue
        }

        if false == strings.ContainsRune("!#$%&'*+-.^_`|~", rune(character)) {
            return false
        }
    }

    return true
}

/* isHeaderFieldValue reports whether the value holds no control character but the horizontal tab, which net/http would refuse or a callee read as a second header */
func isHeaderFieldValue(value string) bool {
    for index := 0; index < len(value); index++ {
        character := value[index]
        if ('\t' != character && 0x20 > character) || 0x7f == character {
            return false
        }
    }

    return true
}

/* applyAuthorization writes the credential the caller asked for, a bearer token or basic, which travels whenever asked for, empty halves included. It runs after every header door, so a typed credential wins over the client's own Authorization header; one beside the request's own is refused when the options are resolved. */
func applyAuthorization(request *nethttp.Request, requestOptions resolvedRequestOptions) {
    if "" != requestOptions.bearerToken {
        request.Header.Set("Authorization", "Bearer "+requestOptions.bearerToken)

        return
    }

    if nil == requestOptions.basicAuth {
        return
    }

    request.SetBasicAuth(
        requestOptions.basicAuth.Username,
        requestOptions.basicAuth.Password,
    )
}

/* buildRequestBodyReader wraps the caller's body. A []byte is copied, since net/http may still read the body on its own goroutine after Client.Do returns, and a pooled buffer reused then would be a data race. */
func buildRequestBodyReader(requestOptions resolvedRequestOptions) (io.Reader, error) {
    body := requestOptions.body
    if nil == body {
        return nil, nil
    }

    if true == requestOptions.json {
        jsonData, err := json.Marshal(body)
        if nil != err {
            return nil, exception.NewError("failed to marshal json body", nil, err)
        }

        return bytes.NewReader(jsonData), nil
    }

    if stringValue, ok := body.(string); true == ok {
        return strings.NewReader(stringValue), nil
    }

    if data, ok := body.([]byte); true == ok {
        copied := make([]byte, len(data))
        copy(copied, data)

        return bytes.NewReader(copied), nil
    }

    return nil, exception.NewError(
        "unsupported body type",
        exceptioncontract.Context{
            "type": internal.StringifyType(body),
        },
        nil,
    )
}

/* SetHeader stores the header under its canonical spelling, as the constructor does, so a rotated credential overwrites the entry it means to. It is the one setting a built client still takes, so a credential rotates without rebuilding the pool. */
func (instance *HttpClient) SetHeader(key string, value string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.headers[canonicalHeaderKey(key)] = value
}

/* CloseWithContext releases the idle connections of the client's own transport, whatever decorators wrap it, which dropping the last reference does not; it does not wait, so the deadline has nothing to bound. It does not abort requests in flight, and the client stays usable afterwards. */
func (instance *HttpClient) CloseWithContext(closeContext context.Context) error {
    /* a client not built by NewHttpClient owns no transport to release */
    if nil == instance.transport {
        return nil
    }

    instance.transport.CloseIdleConnections()

    return nil
}

/* buildUrl resolves the target against the base url by RFC 3986 reference resolution: an absolute-path target replaces the base path, a relative one merges over its last segment, an empty one names the base itself, and "//host/x" takes the base scheme. With a base url, a target whose resolved url leaves the base origin is refused, so the configured credentials never travel to a host the target chose; without one, a relative target is refused. */
func (instance *HttpClient) buildUrl(urlString string, query map[string]string) (string, error) {
    baseUrl := instance.baseUrl

    parsedTarget, err := url.Parse(urlString)
    if nil != err {
        return "", exception.NewError(
            "failed to parse request url",
            exceptioncontract.Context{
                "url": sanitizeUrlForDiagnostics(urlString),
            },
            exception.NewError(sanitizeUrlParseError(err), nil, nil),
        )
    }

    resolvedUrl := parsedTarget

    if "" != baseUrl {
        parsedBase, baseErr := url.Parse(baseUrl)
        if nil != baseErr {
            return "", exception.NewError(
                "failed to parse the base url",
                exceptioncontract.Context{
                    "baseUrl": sanitizeUrlForDiagnostics(baseUrl),
                },
                exception.NewError(sanitizeUrlParseError(baseErr), nil, nil),
            )
        }

        resolvedUrl = parsedBase.ResolveReference(parsedTarget)

        if false == isSameOrigin(parsedBase, resolvedUrl) {
            return "", exception.NewError(
                "the request url leaves the origin of the configured base url",
                exceptioncontract.Context{
                    "baseUrl": sanitizeUrlForDiagnostics(baseUrl),
                    "url":     sanitizeUrlForDiagnostics(urlString),
                },
                nil,
            )
        }
    } else if false == resolvedUrl.IsAbs() {
        return "", exception.NewError(
            "the request url is relative and the client has no base url",
            exceptioncontract.Context{
                "url": sanitizeUrlForDiagnostics(urlString),
            },
            nil,
        )
    }

    if 0 < len(query) {
        resolvedUrl.RawQuery = mergeQueryOptions(resolvedUrl.RawQuery, query)
    }

    return resolvedUrl.String(), nil
}

/* sanitizeUrlParseError keeps what net/url says about a refused url and drops the url itself, which its message quotes with userinfo and query. The message also quotes the span it refused, a port or an escape, which can be the head of a password net/url read as a port, an "@" written "%40" included, so every quoted span is redacted. */
func sanitizeUrlParseError(err error) string {
    if urlErr, ok := err.(*url.Error); true == ok && nil != urlErr.Err {
        return redactQuotedSpans(urlErr.Err.Error())
    }

    return err.Error()
}

/* redactQuotedSpans replaces the text between each pair of double quotes, and an unclosed quote's tail, with the redaction */
func redactQuotedSpans(text string) string {
    var redacted strings.Builder

    for {
        quoteStart := strings.Index(text, "\"")
        if 0 > quoteStart {
            redacted.WriteString(text)

            return redacted.String()
        }

        redacted.WriteString(text[:quoteStart+1])
        redacted.WriteString(internal.RedactedQueryValue)

        rest := text[quoteStart+1:]
        quoteEnd := strings.Index(rest, "\"")
        if 0 > quoteEnd {
            return redacted.String()
        }

        redacted.WriteString("\"")
        text = rest[quoteEnd+1:]
    }
}

/* streamClientForRequest drops the whole-request Timeout for the streaming path, since it would force-close a long-lived body mid-read. The header phase stays bounded by the transport, the body belongs to the caller or its context, and a per-request timeout set to a value still bounds the whole stream. */
func (instance *HttpClient) streamClientForRequest(timeout bound.Duration) *nethttp.Client {
    if _, set := timeout.Value(); true == set {
        return instance.clientForRequest(timeout)
    }

    return instance.clientWithTimeout(0)
}

/* clientForRequest answers the client for one buffered exchange: the client's own timeout when the request leaves it out, no deadline when it is unlimited, and the request's value otherwise. */
func (instance *HttpClient) clientForRequest(timeout bound.Duration) *nethttp.Client {
    if true == timeout.IsAbsent() {
        return instance.client
    }

    /* an unlimited timeout answers zero, which net/http reads as no deadline */
    value, _ := timeout.Value()

    return instance.clientWithTimeout(value)
}

func (instance *HttpClient) clientWithTimeout(timeout time.Duration) *nethttp.Client {
    if instance.client.Timeout == timeout {
        return instance.client
    }

    return &nethttp.Client{
        Transport:     instance.client.Transport,
        CheckRedirect: instance.client.CheckRedirect,
        Jar:           instance.client.Jar,
        Timeout:       timeout,
    }
}

var _ httpclientcontract.Client = (*HttpClient)(nil)
