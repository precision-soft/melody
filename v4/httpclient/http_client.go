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
    "regexp"
    "strconv"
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

    crossOriginBodyRedirectAdmitted bool
}

/* NewHttpClient builds a client over its own transport and idle pool, to hold and close rather than build per call; a configuration it cannot honour is refused naming the field. */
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

    if nil != config.Signer && true == exception.IsNil(config.Signer) {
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

        crossOriginBodyRedirectAdmitted: config.CrossOriginBodyRedirectAdmitted,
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
        if true == exception.IsNil(decorated) {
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

/* net/http builds each hop from the first request's headers and strips only across domains; a method, since net/http runs it while SetHeader may write the map */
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

    /* a 307 or 308 sends the body again, and the credential headers stripped below say nothing of what the body carries */
    if false == instance.crossOriginBodyRedirectAdmitted && nil != request.Body && nethttp.NoBody != request.Body {
        return exception.NewError(
            "a redirect to another origin would send the request body again",
            exceptioncontract.Context{
                "url":  sanitizeUrlForDiagnostics(request.URL.String()),
                "door": "HttpClientConfig.CrossOriginBodyRedirectAdmitted",
            },
            ErrCrossOriginBodyRedirect,
        )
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
    headerNames     []string
}

/* signRedirectHop signs a same-origin hop over its own method, target and body, since each hop is built from the first request's headers and the first signature binds the first target: a 307 or a 308 sends the body again, a hop turned into a GET sends none. */
func (instance *HttpClient) signRedirectHop(request *nethttp.Request) error {
    signing, isSigned := request.Context().Value(requestSigningKey).(*requestSigning)
    if false == isSigned {
        return nil
    }

    for _, headerName := range signing.headerNames {
        request.Header.Del(headerName)
    }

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

/* a round trip through url.Values would drop a pair net/url refuses and re-encode the rest */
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

/* a password holding "/", "?" or "#" leaves its tail past the split; failing closed costs such a url its diagnostics */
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

/* an "@" past the authority's first "/", "?" or "#" leaves no trustworthy end, so only what precedes the authority is kept */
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

/* the separator is the one ending a scheme, so a "://" in a relative reference's query or path opens no authority */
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

/* Post sends the body as json, an untyped nil sending no body and no Content-Type; a Body or a Json in the options beside it is refused. */
func (instance *HttpClient) Post(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error) {
    return instance.requestWithJson(runtimeInstance, nethttp.MethodPost, urlString, body, options, "httpclient.HttpClient.Post")
}

/* Put sends the body as json, an untyped nil sending no body and no Content-Type; a Body or a Json in the options beside it is refused. */
func (instance *HttpClient) Put(runtimeInstance containercontract.Runtime, urlString string, body any, options RequestOptions) (httpclientcontract.Response, error) {
    return instance.requestWithJson(runtimeInstance, nethttp.MethodPut, urlString, body, options, "httpclient.HttpClient.Put")
}

/* Patch sends the body as json, an untyped nil sending no body and no Content-Type; a Body or a Json in the options beside it is refused. */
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

/* RequestStream hands the caller a response whose body is still on the wire, bound to the context; the caller closes it on every path. An absent Timeout takes the client's, bound.UnlimitedDuration() the door of a long-lived stream. */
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

    clientInstance := instance.clientForRequest(requestOptions.timeout)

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

/* net/http embeds the url, with its query and userinfo, in its error */
func newRequestFailedError(method string, requestUrl *url.URL, err error) error {
    urlForDiagnostics := ""
    if nil != requestUrl {
        urlForDiagnostics = sanitizeUrlForDiagnostics(requestUrl.String())
    }

    /* the link is rebuilt whatever its Err holds, so no shape of *url.Error reaches the record unsanitized */
    cause := err
    if urlErr, ok := err.(*url.Error); true == ok {
        cause = &url.Error{Op: urlErr.Op, URL: sanitizeUrlForDiagnostics(urlErr.URL), Err: withoutQuotedUrl(urlErr.Err)}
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

/* a relative url may carry an absolute one in its query, so the scheme is looked for at the start alone */
var absoluteUrlPrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

/* redactedLinksLimit bounds the links one failure is copied from; the rest of a longer chain is left out of the record */
const redactedLinksLimit = 64

/* absoluteUrlPattern stops at a space or a quote, neither of which net/url leaves in a url it writes */
var absoluteUrlPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"]+`)

/* redactedError is a link whose text, or a link's below it, holds a url, said again without the url's secret; Is and As answer for the error itself */
type redactedError struct {
    text     string
    original error
    causes   []error
}

func (instance *redactedError) Error() string {
    return instance.text
}

func (instance *redactedError) Unwrap() []error {
    return instance.causes
}

func (instance *redactedError) Is(target error) bool {
    return exception.ChainIs(instance.original, target)
}

func (instance *redactedError) As(target any) bool {
    return exception.ChainAs(instance.original, target)
}

func (instance *redactedError) Context() exceptioncontract.Context {
    provider, isProvider := instance.original.(exceptioncontract.ContextProvider)
    if false == isProvider {
        return nil
    }

    return provider.Context()
}

/* url.Error reads both off its Err by type assertion */
func (instance *redactedError) Timeout() bool {
    timing, isTiming := instance.original.(interface{ Timeout() bool })

    return true == isTiming && true == timing.Timeout()
}

func (instance *redactedError) Temporary() bool {
    temporary, isTemporary := instance.original.(interface{ Temporary() bool })

    return true == isTemporary && true == temporary.Temporary()
}

/* withoutQuotedUrl answers the error itself when no link of it holds a url, and otherwise its links said again without the secrets: a transport's own request leaves its *url.Error inside, and net/http quotes the Location it could not parse */
func withoutQuotedUrl(err error) error {
    remaining := redactedLinksLimit
    quotedUrls := quotedRelativeUrls(err, &remaining)

    remaining = redactedLinksLimit

    return redactLinks(err, &remaining, quotedUrls)
}

/* a relative url carries no scheme to be found by in the text of the errors around it, so it is read from the link that holds it */
func quotedRelativeUrls(err error, remaining *int) []string {
    if true == exception.IsNil(err) || 0 >= *remaining {
        return nil
    }
    *remaining--

    quotedUrls := []string{}
    if urlErr, isUrlErr := err.(*url.Error); true == isUrlErr && "" != urlErr.URL && false == absoluteUrlPrefix.MatchString(urlErr.URL) {
        quotedUrls = append(quotedUrls, strconv.Quote(urlErr.URL))
    }

    for _, link := range linksOf(err) {
        quotedUrls = append(quotedUrls, quotedRelativeUrls(link, remaining)...)
    }

    return quotedUrls
}

func redactLinks(err error, remaining *int, quotedUrls []string) error {
    if nil == err {
        return nil
    }
    *remaining--

    /* asked for no depth, the chain is the error's own text, read under a recover: a cancellation cause is the application's */
    text := strings.Join(exception.BuildCauseChain(err, 0), "")
    redactedText := text
    for _, quotedUrl := range quotedUrls {
        redactedText = strings.ReplaceAll(redactedText, quotedUrl, strconv.Quote(internal.RedactedQueryValue))
    }
    redactedText = redactUrlsOf(err, redactedText)
    changed := text != redactedText

    links := linksOf(err)
    causes := make([]error, 0, len(links))
    for _, link := range links {
        if true == exception.IsNil(link) {
            continue
        }

        if 0 >= *remaining {
            changed = true

            break
        }

        cause := redactLinks(link, remaining, quotedUrls)
        if redacted, isRedacted := cause.(*redactedError); true == isRedacted && redacted != link {
            changed = true
        }
        causes = append(causes, cause)
    }

    if false == changed {
        return err
    }

    return &redactedError{text: redactedText, original: err, causes: causes}
}

/* linksOf reads the causes under a recover, answering none for an error whose Unwrap panics */
func linksOf(err error) (links []error) {
    defer func() {
        if recovered := recover(); nil != recovered {
            links = nil
        }
    }()

    switch wrapper := err.(type) {
    case interface{ Unwrap() error }:
        return []error{wrapper.Unwrap()}
    case interface{ Unwrap() []error }:
        return wrapper.Unwrap()
    }

    return nil
}

/* a relative url carries no scheme to be found by, so a text quoting one has every quoted span redacted */
func redactUrlsOf(err error, text string) string {
    urlErr, isUrlErr := err.(*url.Error)
    if (true == isUrlErr && nil != urlErr && false == absoluteUrlPrefix.MatchString(urlErr.URL)) || true == strings.Contains(text, "failed to parse Location header") {
        return redactQuotedSpans(text)
    }

    return absoluteUrlPattern.ReplaceAllStringFunc(text, func(match string) string {
        absoluteUrl := strings.TrimRight(match, ".,:;)]}'")

        return sanitizeUrlForDiagnostics(absoluteUrl) + match[len(absoluteUrl):]
    })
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

    signedHeaderNames, signErr := instance.signRequest(runtimeInstance, request, sentBody, requestOptions)
    if nil != signErr {
        return nil, signErr
    }

    credentialHeaderNames = append(credentialHeaderNames, signedHeaderNames...)
    request = withRequestCredentialHeaders(request, credentialHeaderNames)

    return request.WithContext(
        context.WithValue(request.Context(), requestSigningKey, &requestSigning{
            runtimeInstance: runtimeInstance,
            requestOptions:  requestOptions,
            sentBody:        sentBody,
            headerNames:     signedHeaderNames,
        }),
    ), nil
}

/* a header the transport drops, rewrites or consumes would send the request unsigned, so it is refused naming the signer; every answered header is checked before any is written */
func (instance *HttpClient) signRequest(runtimeInstance containercontract.Runtime, request *nethttp.Request, sentBody []byte, requestOptions resolvedRequestOptions) ([]string, error) {
    signedRequest, signErr := requestOptions.signer.SignRequest(
        runtimeInstance,
        httpclientcontract.SignableRequest{
            Method:  request.Method,
            Host:    request.URL.Host,
            Path:    request.URL.RequestURI(),
            Headers: request.Header.Clone(),
            Body:    bytes.Clone(sentBody),
        },
    )
    if false == exception.IsNil(signErr) {
        return nil, exception.NewError(
            "the request signer refused the request",
            exceptioncontract.Context{
                "method": request.Method,
                "url":    sanitizeUrlForDiagnostics(request.URL.String()),
                "field":  requestOptions.signerField,
            },
            signErr,
        )
    }

    if 0 == len(signedRequest.Headers) {
        return nil, exception.NewError("the request signer answered no header", exceptioncontract.Context{"field": requestOptions.signerField}, nil)
    }

    signedHeaders := make(nethttp.Header, len(signedRequest.Headers))
    for name, values := range signedRequest.Headers {
        headerName, headerErr := instance.checkSignedHeader(request, name, values, requestOptions)
        if nil != headerErr {
            return nil, headerErr
        }

        if _, repeated := signedHeaders[headerName]; true == repeated {
            return nil, exception.NewError(
                "the request signer answered one header under two spellings",
                exceptioncontract.Context{"field": requestOptions.signerField, "headerName": headerName},
                nil,
            )
        }

        signedHeaders[headerName] = values
    }

    headerNames := make([]string, 0, len(signedHeaders))
    for headerName, values := range signedHeaders {
        for _, value := range values {
            request.Header.Add(headerName, value)
        }

        headerNames = append(headerNames, headerName)
    }

    return headerNames, nil
}

func (instance *HttpClient) checkSignedHeader(request *nethttp.Request, name string, values []string, requestOptions resolvedRequestOptions) (string, error) {
    trimmedName := strings.TrimSpace(name)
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

    if 0 == len(values) {
        return "", exception.NewError(
            "the request signer answered an empty header value or one holding a control character",
            exceptioncontract.Context{"field": requestOptions.signerField, "headerName": headerName},
            nil,
        )
    }

    for _, value := range values {
        if "" == strings.TrimSpace(value) || false == isHeaderFieldValue(value) {
            return "", exception.NewError(
                "the request signer answered an empty header value or one holding a control character",
                exceptioncontract.Context{"field": requestOptions.signerField, "headerName": headerName},
                nil,
            )
        }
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

    return headerName, nil
}

/* transportOwnedHeaderNames are the headers net/http writes itself or a hop consumes, so a signature under one never reaches the callee */
var transportOwnedHeaderNames = withHeaderNames(
    transportWrittenHeaderNames,
    []string{"Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authorization", "Te", "Upgrade"},
)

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

/* runs after every header door, so a typed credential wins over the client's own Authorization header */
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

/* SetHeader stores the header under its canonical spelling, the one setting a built client still takes. */
func (instance *HttpClient) SetHeader(key string, value string) error {
    canonicalKey := canonicalHeaderKey(key)
    if true == transportWrittenHeaderNames[canonicalKey] {
        return refuseTransportWrittenHeader(canonicalKey)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.headers[canonicalKey] = value

    return nil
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

/* a target resolving off the base origin is refused, so the configured credentials never travel to a host the target chose */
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

/* the quoted span may be the head of a password net/url read as a port, so every quoted span is redacted */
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
        quoteEnd := closingQuoteIndex(rest)
        if 0 > quoteEnd {
            return redacted.String()
        }

        redacted.WriteString("\"")
        text = rest[quoteEnd+1:]
    }
}

/* closingQuoteIndex passes over a quote the text escapes, as %q writes one */
func closingQuoteIndex(text string) int {
    for index := 0; index < len(text); index = index + 1 {
        if '\\' == text[index] {
            index = index + 1

            continue
        }

        if '"' == text[index] {
            return index
        }
    }

    return -1
}

/* clientForRequest answers the client for one exchange, buffered or streamed: the client's own timeout when the request leaves it out, no deadline when it is unlimited, and the request's value otherwise. */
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
