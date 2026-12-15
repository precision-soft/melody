package httpclient

import (
    "maps"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpclientcontract "github.com/precision-soft/melody/v4/httpclient/contract"
)

/* RequestOptions is the contract's options struct, named here so a caller of the client needs no second import. */
type RequestOptions = httpclientcontract.RequestOptions

/* BasicAuth is the contract's basic credential, named here for the same reason. */
type BasicAuth = httpclientcontract.BasicAuth

const defaultMaxResponseBodyBytes = 10 * 1024 * 1024

var (
    requestTimeoutRule = bound.Rule[time.Duration]{
        Name:              "RequestOptions.Timeout",
        Minimum:           bound.TimeoutMinimum,
        UnlimitedAdmitted: true,
    }

    /* the request's cap: absent takes the client's MaxResponseBodyBytes, which replaces Default per client, and RequestStream alone admits unlimited */
    maxResponseBodyBytesRule = bound.Rule[int]{
        Name:    "RequestOptions.MaxResponseBodyBytes",
        Default: defaultMaxResponseBodyBytes,
        Minimum: 1,
    }
)

/* responseBodyCap is what a request's cap is resolved against: the client's cap an absent one inherits, and whether the body is streamed, the one shape that admits unlimited. */
type responseBodyCap struct {
    inherited int
    streamed  bool
}

/* resolvedRequestOptions is one request's options with every field decided and every map copied, so a caller writing its maps after the call reaches nothing. */
type resolvedRequestOptions struct {
    headers              map[string]string
    query                map[string]string
    body                 any
    json                 bool
    timeout              bound.Duration
    bearerToken          string
    basicAuth            *BasicAuth
    maxResponseBodyBytes int
    signer               httpclientcontract.RequestSigner

    /* signerField names where the signer in force was set, so a refusal of what it answered names it */
    signerField string

    maxResponseBodyUnlimited bool
}

/* resolveRequestOptions decides the options before anything is dialled, so a refused option never follows a committed side effect a caller would retry. A verb that takes its body positionally hands it as positionalJson, which refuses a Body or a Json beside it. */
func resolveRequestOptions(options RequestOptions, positionalJson any, hasPositionalJson bool, bodyCap responseBodyCap, clientSigner httpclientcontract.RequestSigner) (resolvedRequestOptions, error) {
    headers, headersErr := canonicalizeHeaderMap(options.Headers)
    if nil != headersErr {
        return resolvedRequestOptions{}, headersErr
    }

    if nil != options.Body && nil != options.Json {
        return resolvedRequestOptions{}, exception.NewError(
            "the request body is given twice",
            exceptioncontract.Context{
                "field": "RequestOptions.Json",
            },
            nil,
        )
    }

    if true == hasPositionalJson && (nil != options.Body || nil != options.Json) {
        field := "RequestOptions.Body"
        if nil != options.Json {
            field = "RequestOptions.Json"
        }

        return resolvedRequestOptions{}, exception.NewError(
            "the request body is given twice",
            exceptioncontract.Context{
                "field": field,
            },
            nil,
        )
    }

    if "" != options.BearerToken && nil != options.BasicAuth {
        return resolvedRequestOptions{}, exception.NewError(
            "the request names two credentials",
            exceptioncontract.Context{
                "field": "RequestOptions.BasicAuth",
            },
            nil,
        )
    }

    /* a typed credential beside the request's own Authorization entry names one header twice, as the pair does; the client's headers stay under the request's */
    if "" != options.BearerToken || nil != options.BasicAuth {
        for key := range options.Headers {
            if true == strings.EqualFold("Authorization", strings.TrimSpace(key)) {
                return resolvedRequestOptions{}, exception.NewError(
                    "the request names two credentials",
                    exceptioncontract.Context{
                        "field":      "RequestOptions.Headers",
                        "otherField": credentialFieldOf(options),
                        "headerName": key,
                    },
                    nil,
                )
            }
        }
    }

    if nil != options.Signer && true == exception.IsNil(options.Signer) {
        return resolvedRequestOptions{}, exception.NewError(
            "the request signer is a typed nil",
            exceptioncontract.Context{
                "field": "RequestOptions.Signer",
            },
            nil,
        )
    }

    signer := clientSigner
    signerField := "HttpClientConfig.Signer"
    if nil != options.Signer {
        signer = options.Signer
        signerField = "RequestOptions.Signer"
    }

    if _, timeoutErr := bound.Resolve(options.Timeout, requestTimeoutRule); nil != timeoutErr {
        return resolvedRequestOptions{}, timeoutErr
    }

    capRule := maxResponseBodyBytesRule
    capRule.Default = bodyCap.inherited
    capRule.UnlimitedAdmitted = bodyCap.streamed

    maxResponseBodyBytes, capErr := bound.Resolve(options.MaxResponseBodyBytes, capRule)
    if nil != capErr {
        return resolvedRequestOptions{}, capErr
    }

    resolved := resolvedRequestOptions{
        headers:              headers,
        query:                maps.Clone(options.Query),
        body:                 options.Body,
        timeout:              options.Timeout,
        bearerToken:          options.BearerToken,
        maxResponseBodyBytes: maxResponseBodyBytes.Value,
        signer:               signer,
        signerField:          signerField,

        maxResponseBodyUnlimited: maxResponseBodyBytes.Unlimited,
    }

    if nil != options.Json {
        resolved.body = options.Json
        resolved.json = true
    }

    /* an untyped nil is no body, so no json type is written over zero bytes */
    if true == hasPositionalJson && nil != positionalJson {
        resolved.body = positionalJson
        resolved.json = true
    }

    if nil != options.BasicAuth {
        basicAuth := *options.BasicAuth
        resolved.basicAuth = &basicAuth
    }

    return resolved, nil
}

func credentialFieldOf(options RequestOptions) string {
    if "" != options.BearerToken {
        return "RequestOptions.BearerToken"
    }

    return "RequestOptions.BasicAuth"
}
