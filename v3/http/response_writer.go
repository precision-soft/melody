package http

import (
    "bufio"
    "io"
    "net"
    nethttp "net/http"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v3/exception"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    "github.com/precision-soft/melody/v3/internal"
    "github.com/precision-soft/melody/v3/logging"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
)

func WriteToHttpResponseWriter(
    runtimeInstance runtimecontract.Runtime,
    request httpcontract.Request,
    responseWriter nethttp.ResponseWriter,
    response httpcontract.Response,
) error {
    if true == internal.IsNilInterface(response) {
        return nil
    }

    statusCode := response.StatusCode()
    if 0 == statusCode {
        statusCode = nethttp.StatusOK
    }

    /* refused before anything is written: WriteHeader would panic and a later response must not inherit this Set-Cookie */
    if 100 > statusCode || 999 < statusCode {
        return exception.NewError(
            "response status code is out of range",
            map[string]any{
                "statusCode": statusCode,
            },
            nil,
        )
    }

    headers := response.Headers()
    if nil != headers {
        /* a named key replaces the writer's values; Set-Cookie is appended, each line being a cookie, and Vary merged, each field being true of the answer */
        for key, values := range headers {
            canonicalKey := nethttp.CanonicalHeaderKey(key)
            if "Vary" == canonicalKey {
                mergeVary(responseWriter.Header(), values)

                continue
            }

            if "Set-Cookie" != canonicalKey {
                responseWriter.Header().Del(key)
            }

            for _, value := range values {
                responseWriter.Header().Add(key, value)
            }
        }
    }

    responseWriter.WriteHeader(statusCode)

    bodyReader := response.BodyReader()
    if nil == bodyReader {
        return nil
    }

    if closer, ok := bodyReader.(io.Closer); true == ok {
        defer func(closer io.Closer) {
            err := closer.Close()
            if nil != err {
                logger := logging.LoggerFromRuntime(runtimeInstance)
                if nil != logger {
                    logger.Error(
                        "failed to close response body reader",
                        exception.LogContext(err),
                    )
                }
            }
        }(closer)
    }

    if false == internal.IsNilInterface(request) && nil != request.HttpRequest() && nethttp.MethodHead == request.HttpRequest().Method {
        return nil
    }

    /* net/http hands a reader to the connection without holding it to the declared length, so a file that grew meanwhile, wrapped or not, would run into the next answer. A body in memory cannot grow: a length declared below it is a mistake, which net/http answers with an error */
    if _, isInMemory := bodyReader.(interface{ Len() int }); false == isInMemory {
        if declaredLength, parseErr := strconv.ParseInt(responseWriter.Header().Get("Content-Length"), 10, 64); nil == parseErr && 0 <= declaredLength {
            bodyReader = io.LimitReader(bodyReader, declaredLength)
        }
    }

    _, err := io.Copy(responseWriter, bodyReader)
    if nil != err {
        return err
    }

    return nil
}

func mergeVary(headers nethttp.Header, values []string) {
    for _, value := range values {
        for _, field := range strings.Split(value, ",") {
            if trimmedField := strings.TrimSpace(field); "" != trimmedField {
                addVaryField(headers, trimmedField)
            }
        }
    }
}

/* the headers a handler set for the answer it failed to give describe a body the error answer does not have */
func dropHeadersOfTheFailedAnswer(writer nethttp.ResponseWriter, failure error) {
    /* two statuses describe the resource in a header of their own */
    kept := ""
    if httpException := exception.AsHttpException(failure); nil != httpException {
        switch httpException.StatusCode() {
        case nethttp.StatusRequestedRangeNotSatisfiable:
            kept = "Content-Range"
        case nethttp.StatusPreconditionFailed:
            kept = "Etag"
        }
    }

    headers := writer.Header()
    for _, name := range []string{"Content-Length", "Content-Encoding", "Content-Range", "Content-Disposition", "Accept-Ranges", "Etag", "Last-Modified", "Digest", "Content-Digest", "Repr-Digest", "Content-Location"} {
        if kept != name {
            headers.Del(name)
        }
    }

    /* a value that is no date, 0 for one, reads as already expired */
    expiredValues := make([]string, 0)
    for _, expires := range headers.Values("Expires") {
        if expiresAt, parseErr := nethttp.ParseTime(strings.TrimSpace(expires)); nil != parseErr || false == expiresAt.After(time.Now()) {
            expiredValues = append(expiredValues, expires)
        }
    }

    headers.Del("Expires")
    for _, expires := range expiredValues {
        headers.Add("Expires", expires)
    }

    if "0" != strings.TrimSpace(headers.Get("X-Accel-Expires")) {
        headers.Del("X-Accel-Expires")
    }

    for _, name := range []string{"Cache-Control", "Cdn-Cache-Control", "Cloudflare-Cdn-Cache-Control", "Surrogate-Control"} {
        keepCacheRestrictions(headers, name)
    }
}

/* what restricts a cache stays true of the error, a lifetime above zero does not */
func keepCacheRestrictions(headers nethttp.Header, headerName string) {
    restrictions := make([]string, 0)
    for _, directive := range strings.Split(strings.ToLower(strings.Join(headers.Values(headerName), ",")), ",") {
        /* one limited to a header, private="Set-Cookie", is kept whole-answer, the stricter reading */
        name, value, _ := strings.Cut(strings.TrimSpace(directive), "=")
        switch name {
        case "no-store", "no-cache", "private", "must-revalidate", "proxy-revalidate", "no-transform":
            restrictions = append(restrictions, name)
        case "max-age", "s-maxage":
            if "0" == strings.Trim(value, "\" ") {
                restrictions = append(restrictions, name+"=0")
            }
        }
    }

    headers.Del(headerName)
    if 0 < len(restrictions) {
        headers.Set(headerName, strings.Join(restrictions, ", "))
    }
}

type headerCommitRecorder interface {
    HeadersWritten() bool
}

type sessionPersistenceRecorder interface {
    SessionPersisted() bool
    MarkSessionPersisted()
}

type committedStatusRecorder interface {
    CommittedStatusCode() int
}

type recordingResponseWriter struct {
    nethttp.ResponseWriter
    wroteHeader      bool
    statusCode       int
    sessionPersisted bool
}

func newRecordingResponseWriter(responseWriter nethttp.ResponseWriter) *recordingResponseWriter {
    return &recordingResponseWriter{
        ResponseWriter: responseWriter,
    }
}

/* WriteHeader raises the commit flag only after the delegate returns, since the delegate panics on an invalid status */
func (instance *recordingResponseWriter) WriteHeader(statusCode int) {
    instance.ResponseWriter.WriteHeader(statusCode)
    if true == instance.wroteHeader {
        return
    }

    if nethttp.StatusOK > statusCode && nethttp.StatusSwitchingProtocols != statusCode {
        return
    }

    instance.wroteHeader = true
    instance.statusCode = statusCode
}

/* Write raises the flag after the delegate returns, error or not: a failed write has still committed the implicit header. */
func (instance *recordingResponseWriter) Write(data []byte) (int, error) {
    written, writeErr := instance.ResponseWriter.Write(data)
    instance.recordImplicitCommit()

    return written, writeErr
}

func (instance *recordingResponseWriter) Flush() {
    /* a flush that reached a flusher committed the header even when its write failed; only ErrNotSupported flushed nothing */
    flushErr := nethttp.NewResponseController(instance.ResponseWriter).Flush()
    if false == exception.ChainIs(flushErr, nethttp.ErrNotSupported) {
        instance.recordImplicitCommit()
    }
}

func (instance *recordingResponseWriter) recordImplicitCommit() {
    instance.wroteHeader = true
    if 0 == instance.statusCode {
        instance.statusCode = nethttp.StatusOK
    }
}

func (instance *recordingResponseWriter) HeadersWritten() bool {
    return instance.wroteHeader
}

func (instance *recordingResponseWriter) CommittedStatusCode() int {
    return instance.statusCode
}

func (instance *recordingResponseWriter) SessionPersisted() bool {
    return instance.sessionPersisted
}

func (instance *recordingResponseWriter) MarkSessionPersisted() {
    instance.sessionPersisted = true
}

func (instance *recordingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    hijacker, isHijacker := instance.ResponseWriter.(nethttp.Hijacker)
    if false == isHijacker {
        return nil, nil, exception.NewError("response writer does not support hijacking", nil, nil)
    }

    connection, readWriter, hijackErr := hijacker.Hijack()
    if nil == hijackErr {
        instance.wroteHeader = true
    }

    return connection, readWriter, hijackErr
}

func (instance *recordingResponseWriter) ReadFrom(reader io.Reader) (written int64, copyErr error) {
    defer func() {
        if 0 < written {
            instance.recordImplicitCommit()
        }
    }()

    written, copyErr = io.Copy(instance.ResponseWriter, reader)

    return written, copyErr
}

/* Unwrap exposes the writer to http.ResponseController; http.Pusher is deliberately not forwarded */
func (instance *recordingResponseWriter) Unwrap() nethttp.ResponseWriter {
    return instance.ResponseWriter
}

var _ headerCommitRecorder = (*recordingResponseWriter)(nil)
var _ sessionPersistenceRecorder = (*recordingResponseWriter)(nil)
var _ committedStatusRecorder = (*recordingResponseWriter)(nil)
