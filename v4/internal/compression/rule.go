package compression

import (
    "compress/gzip"
    nethttp "net/http"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* CodingGzip is the one coding melody encodes itself */
const CodingGzip = "gzip"

/* Refusal names why a response is sent as it is; RefusalNone is a response to encode */
type Refusal string

const (
    RefusalNone                Refusal = ""
    RefusalCredentials         Refusal = "credentials"
    RefusalAlreadyEncoded      Refusal = "alreadyEncoded"
    RefusalPartialContent      Refusal = "partialContent"
    RefusalNoTransform         Refusal = "noTransform"
    RefusalExcludedContentType Refusal = "excludedContentType"
    RefusalNotAccepted         Refusal = "notAccepted"
    RefusalBelowMinimumSize    Refusal = "belowMinimumSize"
    RefusalBodilessStatus      Refusal = "bodilessStatus"
)

/* Rules is what decides whether a response is gzipped, shared by the compression middleware and the static file server's compressed cache. */
type Rules struct {
    /* ExcludedContentTypes are the content type prefixes never encoded, compared without case */
    ExcludedContentTypes []string
    /* CredentialsAdmitted encodes the answer to a request carrying credentials, which BREACH reads a secret through when the body reflects input */
    CredentialsAdmitted bool
    /* MinimumSize is the declared length below which a response is sent as it is */
    MinimumSize int
}

/* Candidate is what one response presents to the rules */
type Candidate struct {
    StatusCode                int
    Headers                   nethttp.Header
    RequestCarriesCredentials bool
    AcceptEncoding            string
}

/* DefaultExcludedContentTypes answers the media and archive families, already compressed */
func DefaultExcludedContentTypes() []string {
    return []string{
        "image/",
        "video/",
        "audio/",
        "application/zip",
        "application/gzip",
        "application/x-gzip",
    }
}

/* ResolveExcludedContentTypes answers a copy of the list, nil reading as DefaultExcludedContentTypes and an empty list excluding none */
func ResolveExcludedContentTypes(excludedContentTypes []string) []string {
    if nil == excludedContentTypes {
        return DefaultExcludedContentTypes()
    }

    return append([]string{}, excludedContentTypes...)
}

/* ResolveLevel answers gzip's level, 0 and -1 reading as the default level, since 0 would label a stored body gzip and grow it by the framing; a level outside -2 to 9 is refused naming the field. */
func ResolveLevel(level int, field string) (int, error) {
    if gzip.NoCompression == level {
        return gzip.DefaultCompression, nil
    }

    if gzip.HuffmanOnly > level || gzip.BestCompression < level {
        return 0, exception.NewError(
            "the compression level is outside gzip's range",
            exceptioncontract.Context{
                "field":   field,
                "value":   strconv.Itoa(level),
                "minimum": strconv.Itoa(gzip.HuffmanOnly),
                "maximum": strconv.Itoa(gzip.BestCompression),
            },
            nil,
        )
    }

    return level, nil
}

/* Decide answers why the candidate is sent as it is, or RefusalNone for one to gzip. */
func (instance Rules) Decide(candidate Candidate) Refusal {
    if false == internal.StatusAllowsBody(candidate.StatusCode) {
        return RefusalBodilessStatus
    }

    if false == instance.CredentialsAdmitted && true == candidate.RequestCarriesCredentials {
        return RefusalCredentials
    }

    if "" != candidate.Headers.Get("Content-Encoding") {
        return RefusalAlreadyEncoded
    }

    if nethttp.StatusPartialContent == candidate.StatusCode || "" != candidate.Headers.Get("Content-Range") {
        return RefusalPartialContent
    }

    if true == CacheControlForbidsTransform(candidate.Headers.Values("Cache-Control")) {
        return RefusalNoTransform
    }

    if true == instance.ExcludesContentType(candidate.Headers.Get("Content-Type")) {
        return RefusalExcludedContentType
    }

    if false == AcceptsCoding(candidate.AcceptEncoding, CodingGzip) {
        return RefusalNotAccepted
    }

    contentLength := candidate.Headers.Get("Content-Length")
    if "" != contentLength {
        value, parseErr := strconv.Atoi(contentLength)
        if nil == parseErr && instance.MinimumSize > value {
            return RefusalBelowMinimumSize
        }
    }

    return RefusalNone
}

/* ExcludesContentType compares without case, since a media type's type and subtype are case-insensitive */
func (instance Rules) ExcludesContentType(contentType string) bool {
    for _, excludedContentType := range instance.ExcludedContentTypes {
        if "" != excludedContentType && true == strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), strings.ToLower(excludedContentType)) {
            return true
        }
    }

    return false
}

func CacheControlForbidsTransform(cacheControlLines []string) bool {
    for _, cacheControlLine := range cacheControlLines {
        for _, directive := range strings.Split(cacheControlLine, ",") {
            directiveName, _, _ := strings.Cut(directive, "=")
            if true == strings.EqualFold("no-transform", strings.TrimSpace(directiveName)) {
                return true
            }
        }
    }

    return false
}

/* AddVaryAcceptEncoding adds Accept-Encoding to Vary unless a line already names it, keeping every other token */
func AddVaryAcceptEncoding(headers nethttp.Header) {
    for _, existing := range headers.Values("Vary") {
        for _, token := range strings.Split(existing, ",") {
            if "accept-encoding" == strings.ToLower(strings.TrimSpace(token)) {
                return
            }
        }
    }

    headers.Add("Vary", "Accept-Encoding")
}
