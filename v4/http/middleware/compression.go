package middleware

import (
    "bytes"
    "compress/gzip"
    "context"
    "io"
    nethttp "net/http"
    "strconv"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/compression"
)

/* the (0, nil) reads tolerated before the reader counts as stuck, as bufio */
const maxConsecutiveEmptyPeekReads = 100

const peekChunkSize = 32 * 1024

/* CompressionConfig is what the compression middleware declares; the zero value is the default: gzip's default level, a 1 KiB threshold, the media and archive content types excluded, no path excluded. CompressionMiddleware copies it, lists included. */
type CompressionConfig struct {
    /* Level is gzip's level, -2 (HuffmanOnly) to 9 (BestCompression); 0 and -1 read as the default level, since 0 would label a stored body gzip and grow it; any other value is refused. */
    Level int

    /* MinSize is the body length in bytes below which a response is sent as it is, 1024 by default. */
    MinSize bound.Count

    /* ExcludedContentTypes are the content type prefixes never compressed; nil is the default family, image/, video/, audio/, application/zip, application/gzip and application/x-gzip, and an empty list excludes none. */
    ExcludedContentTypes []string

    /* ExcludedPaths are the request path prefixes never compressed; nil or empty excludes none. */
    ExcludedPaths []string

    /* CompressAuthenticatedResponses compresses the answer to a request carrying the session cookie or an Authorization header, off by default against BREACH; a token source reading another cookie or header excludes its paths through ExcludedPaths. */
    CompressAuthenticatedResponses bool
}

var compressionMinSizeRule = bound.Rule[int]{
    Name:    "CompressionConfig.MinSize",
    Default: 1024,
    Minimum: 1,
}

type compressionSettings struct {
    level         int
    rules         compression.Rules
    excludedPaths []string
}

func resolveCompressionConfig(config CompressionConfig) compressionSettings {
    level, levelErr := compression.ResolveLevel(config.Level, "CompressionConfig.Level")
    if nil != levelErr {
        exception.Panic(exception.FromError(levelErr))
    }

    minSize, minSizeErr := bound.Resolve(config.MinSize, compressionMinSizeRule)
    if nil != minSizeErr {
        exception.Panic(exception.FromError(minSizeErr))
    }

    return compressionSettings{
        level: level,
        rules: compression.Rules{
            ExcludedContentTypes: compression.ResolveExcludedContentTypes(config.ExcludedContentTypes),
            CredentialsAdmitted:  config.CompressAuthenticatedResponses,
            MinimumSize:          minSize.Value,
        },
        excludedPaths: append([]string{}, config.ExcludedPaths...),
    }
}

func requestCarriesCredentials(request httpcontract.Request, httpRequest *nethttp.Request) bool {
    if "" != httpRequest.Header.Get("Authorization") {
        return true
    }

    return http.RequestCarriesSessionCookie(request)
}

/* CompressionMiddleware gzips a response the client accepts, past the threshold and outside the exclusions; the configuration is resolved when the middleware is built. */
func CompressionMiddleware(config CompressionConfig) httpcontract.Middleware {
    settings := resolveCompressionConfig(config)

    return func(next httpcontract.Handler) httpcontract.Handler {
        return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            response, nextMiddlewareErr := next(runtimeInstance, writer, request)
            if false == exception.IsNil(nextMiddlewareErr) {
                return response, nextMiddlewareErr
            }

            /* a typed nil is handed on as nil, so the kernel answers its empty 204 */
            if true == exception.IsNil(response) {
                return nil, nil
            }

            /* written back through SetHeaders after every change, since a response of the application's own may answer a copy from Headers */
            headers := response.Headers()
            if nil == headers {
                headers = make(nethttp.Header)
            }

            /* emitted on every path, the skipped ones included, so a shared cache cannot serve one encoding to a client that asked for another */
            compression.AddVaryAcceptEncoding(headers)
            response.SetHeaders(headers)

            httpRequest := request.HttpRequest()
            if nil == httpRequest {
                return response, nil
            }

            /* the excluded prefixes are read against the spelling the router matched */
            requestPath := http.RequestPathAsRouted(internal.RequestPathAsSent(httpRequest.URL))

            for _, excludedPath := range settings.excludedPaths {
                if "" != excludedPath && true == strings.HasPrefix(requestPath, excludedPath) {
                    return response, nil
                }
            }

            if nil == response.BodyReader() {
                weakenEntityTagOfAnUnwrittenCodedBody(settings, request, httpRequest, response, headers)

                return response, nil
            }

            /* every line of a repeated Accept-Encoding field is joined before parsing, as the Accept readers do */
            refusal := settings.rules.Decide(compression.Candidate{
                StatusCode:                response.StatusCode(),
                Headers:                   headers,
                RequestCarriesCredentials: requestCarriesCredentials(request, httpRequest),
                AcceptEncoding:            strings.Join(httpRequest.Header.Values("Accept-Encoding"), ","),
            })
            if compression.RefusalNone != refusal {
                return response, nil
            }

            contentType := headers.Get("Content-Type")

            originalReader := response.BodyReader()

            /* the peek buffer grows with the bytes read, since MinSize has no upper bound */
            peekSize := settings.rules.MinimumSize
            /* an untyped body is sniffed below from the bytes net/http would read for an identity body, its first 512 */
            if "" == contentType && sniffLength > peekSize {
                peekSize = sniffLength
            }
            initialLength := peekSize
            if peekChunkSize < initialLength {
                initialLength = peekChunkSize
            }
            peekBuffer := make([]byte, initialLength)
            peeked := 0
            emptyReads := 0
            var peekErr error
            for peeked < peekSize {
                if peeked == len(peekBuffer) {
                    nextLength := len(peekBuffer) * 2
                    if peekSize < nextLength {
                        nextLength = peekSize
                    }

                    grown := make([]byte, nextLength)
                    copy(grown, peekBuffer)
                    peekBuffer = grown
                }

                readCount, readErr := originalReader.Read(peekBuffer[peeked:])
                peeked += readCount
                if nil != readErr {
                    peekErr = readErr
                    break
                }

                if 0 == readCount {
                    /* a (0, nil) read is tolerated, not looped on forever */
                    emptyReads++
                    if maxConsecutiveEmptyPeekReads <= emptyReads {
                        peekErr = io.ErrNoProgress
                        break
                    }

                    continue
                }

                emptyReads = 0
            }

            if nil != peekErr && io.EOF != peekErr {
                closeBodyReader(originalReader)
                return response, peekErr
            }

            if peeked < settings.rules.MinimumSize {
                closeBodyReader(originalReader)
                response.SetBodyReader(bytes.NewReader(peekBuffer[:peeked]))
                return response, nil
            }

            source := io.MultiReader(bytes.NewReader(peekBuffer[:peeked]), originalReader)

            /* net/http never sniffs an encoded body, so both representations carry the type sniffed here */
            if "" == contentType {
                contentType = nethttp.DetectContentType(peekBuffer[:peeked])
                headers.Set("Content-Type", contentType)
                response.SetHeaders(headers)

                if true == settings.rules.ExcludesContentType(contentType) {
                    response.SetBodyReader(&peekedBodyReader{reader: source, original: originalReader})
                    return response, nil
                }
            }

            pipeReader, pipeWriter := io.Pipe()
            compressionDone := make(chan struct{})
            /* gzip consumes megabytes before writing a byte the closed pipe could refuse, so a leaving client closes the source */
            sourceCloser := &onceClosingReader{reader: originalReader}
            go streamGzipCompressInto(pipeWriter, source, sourceCloser, settings.level, compressionDone)
            /* a panic outside next() cannot leave the gzip goroutine blocked in pipe.Write */
            go closePipeReaderOnRequestUnwind(httpRequest.Context(), pipeReader, compressionDone, sourceCloser)

            response.SetBodyReader(pipeReader)
            headers.Set("Content-Encoding", compression.CodingGzip)
            headers.Del("Content-Length")
            /* a coded stream made on the fly is not byte-stable, so no range of it can be answered */
            headers.Del("Accept-Ranges")
            /* the gzip representation is not byte-equal to the identity one a strong validator names */
            if entityTag := headers.Get("ETag"); "" != entityTag && false == strings.HasPrefix(entityTag, "W/") {
                headers.Set("ETag", "W/"+entityTag)
            }
            response.SetHeaders(headers)

            return response, nil
        }
    }
}

/* an untyped or unmeasured 200 may be sniffed or peeked into identity, so only a proven gzip weakens the validator */
func weakenEntityTagOfAnUnwrittenCodedBody(settings compressionSettings, request httpcontract.Request, httpRequest *nethttp.Request, response httpcontract.Response, headers nethttp.Header) {
    statusCode := response.StatusCode()
    if nethttp.StatusNotModified != statusCode && (nethttp.MethodHead != httpRequest.Method || nethttp.StatusOK != statusCode) {
        return
    }

    entityTag := headers.Get("ETag")
    if "" == entityTag || true == strings.HasPrefix(entityTag, "W/") {
        return
    }

    refusal := settings.rules.Decide(compression.Candidate{
        StatusCode:                nethttp.StatusOK,
        Headers:                   headers,
        RequestCarriesCredentials: requestCarriesCredentials(request, httpRequest),
        AcceptEncoding:            strings.Join(httpRequest.Header.Values("Accept-Encoding"), ","),
    })
    if compression.RefusalNone != refusal {
        return
    }

    if "" == headers.Get("Content-Type") {
        return
    }

    /* Decide already refused a length under the threshold; an absent or unreadable one proves nothing */
    if _, parseErr := strconv.Atoi(headers.Get("Content-Length")); nil != parseErr {
        return
    }

    headers.Set("ETag", "W/"+entityTag)
    response.SetHeaders(headers)
}

/* a panic in Close reaches the kernel's recovery; the error is dropped */
func closeBodyReader(reader io.Reader) {
    closer, ok := reader.(io.Closer)
    if false == ok {
        return
    }

    _ = closer.Close()
}

/* no recovery stands over these goroutines, so a panic is contained here */
func closeBodyReaderQuiet(reader io.Reader) {
    defer func() {
        _ = recover()
    }()

    closeBodyReader(reader)
}

func closePipeReaderOnRequestUnwind(requestContext context.Context, pipeReader *io.PipeReader, compressionDone <-chan struct{}, sourceCloser io.Closer) {
    select {
    case <-compressionDone:
        return
    case <-requestContext.Done():
        _ = pipeReader.CloseWithError(requestContext.Err())
        _ = sourceCloser.Close()
    }
}

const sniffLength = 512

/* closes the application's reader, as it would have been without the peek */
type peekedBodyReader struct {
    reader   io.Reader
    original io.Reader
}

func (instance *peekedBodyReader) Read(buffer []byte) (int, error) {
    return instance.reader.Read(buffer)
}

func (instance *peekedBodyReader) Close() error {
    closer, ok := instance.original.(io.Closer)
    if false == ok {
        return nil
    }

    return closer.Close()
}

type onceClosingReader struct {
    reader io.Reader
    once   sync.Once
}

func (instance *onceClosingReader) Read(buffer []byte) (int, error) {
    return instance.reader.Read(buffer)
}

func (instance *onceClosingReader) Close() error {
    instance.once.Do(func() {
        closeBodyReaderQuiet(instance.reader)
    })

    return nil
}

/* the copy runs on a goroutine no recovery stands over */
func copyIntoGzipWriterSafely(gzipWriter *gzip.Writer, source io.Reader) (copyErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        copyErr = exception.NewError(
            "the response body reader panicked while the response was being compressed",
            nil,
            internal.RecoverToError(recoveredValue),
        )
    }()

    _, copyErr = io.Copy(gzipWriter, source)

    return copyErr
}

func streamGzipCompressInto(pipeWriter *io.PipeWriter, source io.Reader, sourceCloser io.Reader, level int, compressionDone chan<- struct{}) {
    defer close(compressionDone)
    defer closeBodyReaderQuiet(sourceCloser)

    gzipWriter, gzipErr := compression.AcquireGzipWriter(pipeWriter, level)
    if nil != gzipErr {
        _ = pipeWriter.CloseWithError(
            exception.NewError("failed to initialize gzip writer", nil, gzipErr),
        )
        return
    }

    /* reached only after gzipWriter.Close returned, the condition the pool depends on */
    defer compression.ReleaseGzipWriter(gzipWriter, level)

    copyErr := copyIntoGzipWriterSafely(gzipWriter, source)
    if nil != copyErr {
        _ = gzipWriter.Close()
        _ = pipeWriter.CloseWithError(copyErr)
        return
    }

    closeErr := gzipWriter.Close()
    if nil != closeErr {
        _ = pipeWriter.CloseWithError(closeErr)
        return
    }

    _ = pipeWriter.Close()
}
