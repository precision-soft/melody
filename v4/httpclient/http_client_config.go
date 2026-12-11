package httpclient

import (
    "errors"
    nethttp "net/http"
    "net/url"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpclientcontract "github.com/precision-soft/melody/v4/httpclient/contract"
)

/* ErrCrossOriginBodyRedirect is in the chain of the refusal of a 307 or 308 to another origin that would send the request body again. */
var ErrCrossOriginBodyRedirect = errors.New("cross-origin redirect would send the request body again")

/* HttpClientConfig is the configuration of one client. A field left out takes its default: no base url, a 30s timeout, no header, the default transport, a 10 MiB response body cap, no decorator, and redirects followed up to net/http's cap of ten requests. */
type HttpClientConfig struct {
    /* BaseUrl is the url a relative target resolves against: absolute, with a scheme and a host, its path ending with a slash, or the client is refused at construction. A client with a base refuses a target that leaves its origin, and one without refuses a relative target. */
    BaseUrl string

    /* Timeout bounds one whole exchange: 30s by default, at least 1ms, unlimited admitted. */
    Timeout bound.Duration

    /* Headers are sent on every request under their canonical spelling; two spellings that collapse onto one header are refused. */
    Headers map[string]string

    Transport TransportConfig

    /* RedirectsDisabled makes the client answer a redirect as the response it is: the 3xx status and its Location reach the caller. A following client keeps net/http's rules, one of which turns a POST answered 301, 302 or 303 into a GET without its body. */
    RedirectsDisabled bool

    /* CrossOriginBodyRedirectAdmitted follows a 307 or 308 to another origin that sends the request body again, which is refused with ErrCrossOriginBodyRedirect by default; Go only. A hop turned into a GET, and a hop on the request's own origin, are followed either way. */
    CrossOriginBodyRedirectAdmitted bool

    /* MaxRedirects bounds the requests one exchange makes while it follows redirects, the first included, as net/http counts its own cap: 10 by default, at least 1, so a cap of n follows n-1 redirects and refuses the next. It is refused beside RedirectsDisabled. */
    MaxRedirects bound.Count

    /* MaxResponseBodyBytes is the response body cap of every request that sets none of its own: 10 MiB by default, at least one byte, unlimited refused, since a buffered body is held whole in memory; RequestOptions.MaxResponseBodyBytes wins over it, and RequestStream alone admits unlimited there. */
    MaxResponseBodyBytes bound.Count

    /* RoundTripperDecorators wrap the client's transport, the first outermost, every redirect hop included; a header a decorator adds crosses a redirect to another origin, the client stripping only its own. */
    RoundTripperDecorators []RoundTripperDecorator

    /* Signer signs every request over the exact bytes it sends, after the query is merged and the body encoded; RequestOptions.Signer wins over it. Absent signs nothing. */
    Signer httpclientcontract.RequestSigner
}

/* RoundTripperDecorator wraps the next round tripper of a client's chain and answers the one the client sends through. */
type RoundTripperDecorator func(next nethttp.RoundTripper) nethttp.RoundTripper

var (
    timeoutRule = bound.Rule[time.Duration]{
        Name:              "HttpClientConfig.Timeout",
        Default:           30 * time.Second,
        Minimum:           bound.TimeoutMinimum,
        UnlimitedAdmitted: true,
    }

    maxRedirectsRule = bound.Rule[int]{
        Name:    "HttpClientConfig.MaxRedirects",
        Default: 10,
        Minimum: 1,
    }

    clientMaxResponseBodyBytesRule = bound.Rule[int]{
        Name:    "HttpClientConfig.MaxResponseBodyBytes",
        Default: defaultMaxResponseBodyBytes,
        Minimum: 1,
    }
)

/* RFC 3986 merges a relative target over the base path's last segment, so "https://host/v1" + "users" names "https://host/users" */
func refuseMalformedBaseUrl(baseUrl string) error {
    if "" == baseUrl {
        return nil
    }

    parsedBase, err := url.Parse(baseUrl)
    if nil != err {
        return exception.NewError(
            "the base url does not parse",
            exceptioncontract.Context{
                "field":   "HttpClientConfig.BaseUrl",
                "baseUrl": sanitizeUrlForDiagnostics(baseUrl),
            },
            exception.NewError(sanitizeUrlParseError(err), nil, nil),
        )
    }

    if false == parsedBase.IsAbs() || "" == parsedBase.Host {
        return exception.NewError(
            "the base url must be absolute, with a scheme and a host",
            exceptioncontract.Context{
                "field":   "HttpClientConfig.BaseUrl",
                "baseUrl": sanitizeUrlForDiagnostics(baseUrl),
            },
            nil,
        )
    }

    /* the transport speaks http alone: another scheme would fail at every request rather than at the build */
    if "http" != strings.ToLower(parsedBase.Scheme) && "https" != strings.ToLower(parsedBase.Scheme) {
        return exception.NewError(
            "the base url scheme must be http or https",
            exceptioncontract.Context{
                "field":   "HttpClientConfig.BaseUrl",
                "baseUrl": sanitizeUrlForDiagnostics(baseUrl),
            },
            nil,
        )
    }

    path := parsedBase.EscapedPath()
    if "" == path || true == strings.HasSuffix(path, "/") {
        return nil
    }

    return exception.NewError(
        "the base url path must end with a slash",
        exceptioncontract.Context{
            "field":   "HttpClientConfig.BaseUrl",
            "baseUrl": sanitizeUrlForDiagnostics(baseUrl),
        },
        nil,
    )
}
