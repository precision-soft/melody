package http

import (
    "bufio"
    "io"
    "net"
    nethttp "net/http"
    "strconv"
    "strings"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func writeToHttpResponseWriter(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    responseWriter nethttp.ResponseWriter,
    response httpcontract.Response,
) error {
    /* read through, not compared, so a typed-nil response is refused */
    if true == exception.IsNil(response) {
        return nil
    }

    statusCode := response.StatusCode()
    if 0 == statusCode {
        statusCode = nethttp.StatusOK
    }

    /* refused before any header is written: outside [200, 999] panics, and an informational status is not final */
    if false == isFinalStatusCode(statusCode) {
        var logger loggingcontract.Logger
        if false == exception.IsNil(runtimeInstance) {
            logger = logging.LoggerFromRuntime(runtimeInstance)
        }
        closeDiscardedResponseBody(response, logger)

        return exception.NewError(
            "response status code is not a final status",
            map[string]any{
                "statusCode": statusCode,
                "admitted":   "200-999",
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
            err := closeResponseBodySafely(closer)
            if nil != err {
                logger := logging.LoggerFromRuntime(runtimeInstance)
                logger.Error(
                    "failed to close response body reader",
                    exception.LogContext(err, exception.LogContextOptions{}),
                )
            }
        }(closer)
    }

    if false == exception.IsNil(request) && nil != request.HttpRequest() && nethttp.MethodHead == request.HttpRequest().Method {
        return nil
    }

    /* net/http refuses any body byte of a 204 or a 304, so the answer is complete without it */
    if false == internal.StatusAllowsBody(statusCode) {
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
                internal.AddVaryField(headers, trimmedField)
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

/* zero means nothing was committed through the recorder, a hijack included */
type committedStatusRecorder interface {
    CommittedStatusCode() int
}

/* recordingResponseWriter carries no lock: it is used on the serving goroutine only. */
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

/* WriteHeader records the commit after the delegate returns; an informational status other than 101 commits nothing. */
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

/* Write records the commit even on error: a failed write still committed the implicit header. */
func (instance *recordingResponseWriter) Write(data []byte) (int, error) {
    written, writeErr := instance.ResponseWriter.Write(data)
    instance.recordImplicitCommit()

    return written, writeErr
}

/* Flush goes through a ResponseController, so it reaches the connection past any Unwrap wrapper. */
func (instance *recordingResponseWriter) Flush() {
    _ = instance.FlushError()
}

/* FlushError answers the connection's flush error, which a ResponseController reads ahead of Flush, so a caller above the recorder still learns a frame never left. */
func (instance *recordingResponseWriter) FlushError() error {
    /* a failed flush still committed the header; only ErrNotSupported flushed nothing */
    flushErr := nethttp.NewResponseController(instance.ResponseWriter).Flush()
    if false == exception.ChainIs(flushErr, nethttp.ErrNotSupported) {
        instance.recordImplicitCommit()
    }

    return flushErr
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

/* CommittedStatusCode is the status on the connection; zero means none was committed through this recorder. */
func (instance *recordingResponseWriter) CommittedStatusCode() int {
    return instance.statusCode
}

func (instance *recordingResponseWriter) SessionPersisted() bool {
    return instance.sessionPersisted
}

func (instance *recordingResponseWriter) MarkSessionPersisted() {
    instance.sessionPersisted = true
}

/* Hijack goes through a ResponseController, as Flush does; it counts as a commit only when it succeeds, and under HTTP/2 it fails. */
func (instance *recordingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    if _, chainErr := innermostResponseWriter(instance.ResponseWriter); nil != chainErr {
        return nil, nil, chainErr
    }

    connection, readWriter, hijackErr := nethttp.NewResponseController(instance.ResponseWriter).Hijack()
    if true == exception.ChainIs(hijackErr, nethttp.ErrNotSupported) {
        return nil, nil, exception.NewError("response writer does not support hijacking", nil, hijackErr)
    }

    if nil == hijackErr {
        instance.wroteHeader = true
    }

    return connection, readWriter, hijackErr
}

/* ReadFrom keeps the sendfile path, recording the commit in a defer only when a byte reached the delegate. */
func (instance *recordingResponseWriter) ReadFrom(reader io.Reader) (written int64, copyErr error) {
    defer func() {
        if 0 < written {
            instance.recordImplicitCommit()
        }
    }()

    written, copyErr = io.Copy(instance.ResponseWriter, reader)

    return written, copyErr
}

/* Unwrap exposes the delegate to http.ResponseController; http.Pusher is not forwarded. */
func (instance *recordingResponseWriter) Unwrap() nethttp.ResponseWriter {
    return instance.ResponseWriter
}

var _ headerCommitRecorder = (*recordingResponseWriter)(nil)
var _ sessionPersistenceRecorder = (*recordingResponseWriter)(nil)
var _ committedStatusRecorder = (*recordingResponseWriter)(nil)

/* 101 is not final here: an upgrade writes it on the writer and hijacks */
func isFinalStatusCode(statusCode int) bool {
    return nethttp.StatusOK <= statusCode && 999 >= statusCode
}
