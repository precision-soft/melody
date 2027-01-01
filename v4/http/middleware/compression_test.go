package middleware

import (
    "bytes"
    "compress/gzip"
    "context"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "path/filepath"
    "runtime"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "testing/iotest"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/http/static"
    "github.com/precision-soft/melody/v4/internal/compression"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/session"
)

type failingReader struct {
    data      []byte
    readIndex int
    failAfter int
}

func acceptsGzip(acceptEncoding string) bool {
    return compression.AcceptsCoding(acceptEncoding, compression.CodingGzip)
}

func newFailingReader(data string, failAfter int) *failingReader {
    return &failingReader{
        data:      []byte(data),
        readIndex: 0,
        failAfter: failAfter,
    }
}

func (instance *failingReader) Read(p []byte) (int, error) {
    if instance.readIndex >= instance.failAfter {
        return 0, errors.New("simulated read error")
    }

    remaining := instance.data[instance.readIndex:]
    n := copy(p, remaining)
    instance.readIndex += n

    if instance.readIndex >= instance.failAfter {
        return n, errors.New("simulated read error")
    }

    if instance.readIndex >= len(instance.data) {
        return n, io.EOF
    }

    return n, nil
}

type closeSignalReader struct {
    reader     io.Reader
    closeOnce  sync.Once
    closedFlag chan struct{}
}

func newCloseSignalReader(data string) *closeSignalReader {
    return &closeSignalReader{
        reader:     bytes.NewReader([]byte(data)),
        closedFlag: make(chan struct{}),
    }
}

func (instance *closeSignalReader) Read(p []byte) (int, error) {
    return instance.reader.Read(p)
}

func (instance *closeSignalReader) Close() error {
    instance.closeOnce.Do(func() { close(instance.closedFlag) })
    return nil
}

func TestCompressionMiddleware_ReleasesGzipGoroutineWhenRequestUnwinds(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(16)}
    middleware := CompressionMiddleware(config)

    originalReader := newCloseSignalReader(strings.Repeat("a", 64))

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(originalReader)

            return response, nil
        },
    )

    requestContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil).WithContext(requestContext)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }
    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the response to be compressed, got encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    cancel()

    select {
    case <-originalReader.closedFlag:
    case <-time.After(2 * time.Second):
        t.Fatalf("original body reader was never closed after the request unwound; the gzip goroutine leaked and pinned its descriptor")
    }
}

func TestCompressionMiddleware_ReadAllError_ReturnsError(t *testing.T) {
    config := CompressionConfig{
        Level: 6,
    }

    middleware := CompressionMiddleware(config)

    partialBody := strings.Repeat("a", 100)
    reader := newFailingReader(partialBody, 50)

    response := &http.Response{}
    response.SetStatusCode(200)
    responseHeaders := make(nethttp.Header)
    responseHeaders.Set("Content-Type", "text/plain")
    response.SetHeaders(responseHeaders)
    response.SetBodyReader(reader)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    _, err := handler(nil, httptest.NewRecorder(), melodyRequest)

    if nil == err {
        t.Fatalf("expected non-nil error when body read fails, got nil")
    }
}

func TestCompressionMiddleware_SuccessfulCompression(t *testing.T) {
    config := CompressionConfig{
        Level:   6,
        MinSize: bound.Of(10),
    }

    middleware := CompressionMiddleware(config)

    body := strings.Repeat("hello world ", 200)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)

    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }

    if nil == resultResponse {
        t.Fatalf("expected non-nil response")
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected gzip content-encoding, got: %s", resultResponse.Headers().Get("Content-Encoding"))
    }
}

func TestCompressionMiddleware_AResponseWhoseHeadersAnswersACopyCarriesTheCodingHeaders(t *testing.T) {
    middleware := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})

    body := strings.Repeat("hello world ", 200)
    response := &copyingHeadersResponse{
        headers: nethttp.Header{"Content-Length": []string{"2400"}, "Accept-Ranges": []string{"bytes"}, "Etag": []string{`"strong"`}},
        body:    strings.NewReader(body),
    }

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    if _, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request)); nil != handlerErr {
        t.Fatalf("unexpected error: %v", handlerErr)
    }

    if "gzip" != response.headers.Get("Content-Encoding") || "" != response.headers.Get("Content-Length") || "" != response.headers.Get("Accept-Ranges") || `W/"strong"` != response.headers.Get("ETag") || "" == response.headers.Get("Content-Type") || "" == response.headers.Get("Vary") {
        t.Fatalf("expected the coding headers written through SetHeaders, got %v", response.headers)
    }

    reader, readerErr := gzip.NewReader(response.body)
    if nil != readerErr {
        t.Fatalf("expected a gzip body, got %v", readerErr)
    }
    decoded, _ := io.ReadAll(reader)
    if body != string(decoded) {
        t.Fatalf("expected the body decoded back, got %d bytes", len(decoded))
    }
}

func TestCompressionMiddleware_SkipsWhenBelowMinSize(t *testing.T) {
    config := CompressionConfig{
        Level:   6,
        MinSize: bound.Of(10000),
    }

    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte("small")))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)

    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }

    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected no content-encoding for small body")
    }
}

func TestCompressionMiddleware_LevelAcceptsGzipsRangeAndReadsZeroAsTheDefault(t *testing.T) {
    for _, level := range []int{gzip.HuffmanOnly, gzip.BestCompression, gzip.NoCompression, gzip.DefaultCompression, 1} {
        resultResponse := serveCompressibleBodyThrough(t, CompressionConfig{Level: level, MinSize: bound.Of(10)})

        if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
            t.Fatalf("expected level %d to serve gzip, got %q", level, resultResponse.Headers().Get("Content-Encoding"))
        }
    }

    if gzip.DefaultCompression != resolveCompressionConfig(CompressionConfig{}).level {
        t.Fatalf("expected the zero level to read as the default level")
    }

    if gzip.HuffmanOnly != resolveCompressionConfig(CompressionConfig{Level: gzip.HuffmanOnly}).level {
        t.Fatalf("expected HuffmanOnly to be kept")
    }
}

func TestCompressionMiddleware_ALevelOutsideGzipsRangeIsRefused(t *testing.T) {
    for _, level := range []int{gzip.HuffmanOnly - 1, gzip.BestCompression + 1} {
        assertPanicsNamingField(
            t,
            func() { CompressionMiddleware(CompressionConfig{Level: level}) },
            "the compression level is outside gzip's range",
            "CompressionConfig.Level",
        )
    }
}

func serveCompressibleBodyThrough(t *testing.T, config CompressionConfig) httpcontract.Response {
    t.Helper()

    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("hello world ", 200))))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }
    if nil == resultResponse {
        t.Fatalf("expected non-nil response")
    }

    return resultResponse
}

func TestCompressionMiddleware_AddsVaryAcceptEncodingWhenCompressing(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10)}
    middleware := CompressionMiddleware(config)

    body := strings.Repeat("melody ", 200)
    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "Accept-Encoding" != resultResponse.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Accept-Encoding, got: %q", resultResponse.Headers().Get("Vary"))
    }
}

func TestCompressionMiddleware_AddsVaryEvenWhenClientRefusesGzip(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10)}
    middleware := CompressionMiddleware(config)

    body := strings.Repeat("melody ", 200)
    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip;q=0, deflate")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "Accept-Encoding" != resultResponse.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Accept-Encoding when skipping due to client refusal, got: %q", resultResponse.Headers().Get("Vary"))
    }

    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected no Content-Encoding when client refuses gzip, got: %q", resultResponse.Headers().Get("Content-Encoding"))
    }
}

func TestCompressionMiddleware_DoesNotDuplicateVary(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10)}
    middleware := CompressionMiddleware(config)

    body := strings.Repeat("melody ", 200)
    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            responseHeaders.Add("Vary", "Accept-Encoding")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    varyValues := resultResponse.Headers().Values("Vary")
    if 1 != len(varyValues) {
        t.Fatalf("expected exactly one Vary entry, got: %v", varyValues)
    }
}

func TestCompressionMiddleware_StreamingGzipProducesValidOutput(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(64)}
    middleware := CompressionMiddleware(config)

    original := strings.Repeat("melody streaming ", 5000)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(original)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    gzipReader, readerErr := gzip.NewReader(resultResponse.BodyReader())
    if nil != readerErr {
        t.Fatalf("gzip.NewReader failed: %v", readerErr)
    }
    defer gzipReader.Close()

    decompressed, readAllErr := io.ReadAll(gzipReader)
    if nil != readAllErr {
        t.Fatalf("decompress failed: %v", readAllErr)
    }

    if original != string(decompressed) {
        t.Fatalf("round-trip mismatch: decompressed length=%d original length=%d", len(decompressed), len(original))
    }
}

func TestAcceptsGzip_Cases(t *testing.T) {
    cases := map[string]bool{
        "":                      false,
        "gzip":                  true,
        "GZIP":                  true,
        "gzip;q=1":              true,
        "gzip;q=0":              false,
        "gzip;Q=0":              false,
        "gzip;Q=1":              true,
        "*;Q=0":                 false,
        "gzip;q=0.0":            false,
        "deflate":               false,
        "*":                     true,
        "*;q=0":                 false,
        "gzip;q=0, *;q=1":       false,
        "*;q=0, gzip;q=0.5":     true,
        "deflate, gzip;q=0.001": true,
        "identity":              false,
    }

    for input, expected := range cases {
        got := acceptsGzip(input)
        if expected != got {
            t.Fatalf("acceptsGzip(%q) = %v, want %v", input, got, expected)
        }
    }
}

func TestAcceptsGzip_DropsAnEntryWhoseQualityFallsOutsideTheGrammar(t *testing.T) {
    cases := map[string]bool{
        "gzip;q=Inf":         false,
        "gzip;q=NaN":         false,
        "gzip;q=5":           false,
        "gzip;q=-1":          false,
        "gzip;q=abc":         false,
        "gzip;q=Inf, *":      true,
        "*;q=NaN, gzip":      true,
        "gzip;q=Inf, *;q=0":  false,
        "gzip;q=0.5, br;q=x": true,
    }

    for input, expected := range cases {
        got := acceptsGzip(input)
        if expected != got {
            t.Fatalf("acceptsGzip(%q) = %v, want %v", input, got, expected)
        }
    }
}

func TestCompressionMiddleware_AMinSizeTheRuleRefusesIsRefused(t *testing.T) {
    assertPanicsNamingField(t, func() { CompressionMiddleware(CompressionConfig{MinSize: bound.Of(0)}) }, "the limit is below its minimum", "CompressionConfig.MinSize")
    assertPanicsNamingField(t, func() { CompressionMiddleware(CompressionConfig{MinSize: bound.Of(-1)}) }, "the limit is below its minimum", "CompressionConfig.MinSize")
    assertPanicsNamingField(t, func() { CompressionMiddleware(CompressionConfig{MinSize: bound.UnlimitedCount()}) }, "the limit does not admit unlimited", "CompressionConfig.MinSize")
}

func TestCompressionMiddleware_AddsVaryWhenResponseIsAlreadyEncoded(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10)}
    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            responseHeaders.Set("Content-Encoding", "br")
            responseHeaders.Set("Cache-Control", "public, max-age=3600")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("melody ", 200))))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "br, gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "Accept-Encoding" != resultResponse.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Accept-Encoding on an already-encoded response, got: %q", resultResponse.Headers().Get("Vary"))
    }
    if "br" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the existing encoding to be left alone, got: %q", resultResponse.Headers().Get("Content-Encoding"))
    }
}

func TestCompressionMiddleware_AddsVaryOnExcludedPath(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10), ExcludedPaths: []string{"/assets"}}
    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("melody ", 200))))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/assets/app.js", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "Accept-Encoding" != resultResponse.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Accept-Encoding on an excluded path, got: %q", resultResponse.Headers().Get("Vary"))
    }
    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected an excluded path to stay uncompressed, got: %q", resultResponse.Headers().Get("Content-Encoding"))
    }
}

func TestCompressionMiddleware_ReadsTheExclusionListAgainstTheSpellingTheRouterRoutes(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10), ExcludedPaths: []string{"/assets/app"}}
    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("melody ", 200))))

            return response, nil
        },
    )

    for _, rawPath := range []string{"/assets%2Fapp.js", "/assets%2Fapp.js{"} {
        request := httptest.NewRequest(nethttp.MethodGet, rawPath, nil)
        request.Header.Set("Accept-Encoding", "gzip")
        melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

        resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
        if nil != err {
            t.Fatalf("unexpected error for %q: %v", rawPath, err)
        }

        if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
            t.Fatalf("expected the one-segment resource %q outside the excluded prefix to be compressed, got: %q", rawPath, resultResponse.Headers().Get("Content-Encoding"))
        }
    }
}

func TestCompressionMiddleware_AddsVaryOnExcludedContentType(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10), ExcludedContentTypes: []string{"image/"}}
    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "image/png")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("melody ", 200))))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/logo.png", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "Accept-Encoding" != resultResponse.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Accept-Encoding on an excluded content type, got: %q", resultResponse.Headers().Get("Vary"))
    }
}

type stalledBodyReader struct {
    readCount int
}

func (instance *stalledBodyReader) Read(p []byte) (int, error) {
    instance.readCount++

    return 0, nil
}

func TestCompressionMiddleware_StalledBodyReaderDoesNotSpin(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(1024)}
    middleware := CompressionMiddleware(config)

    reader := &stalledBodyReader{}

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(reader)

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    handlerReturned := make(chan error, 1)
    go func() {
        _, err := handler(nil, httptest.NewRecorder(), melodyRequest)
        handlerReturned <- err
    }()

    select {
    case err := <-handlerReturned:
        if nil == err {
            t.Fatalf("expected a stuck body reader to fail the request, got a nil error")
        }
        if false == errors.Is(err, io.ErrNoProgress) {
            t.Fatalf("expected io.ErrNoProgress from a reader making no progress, got: %v", err)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("the peek loop never returned after %d reads; a body reader answering (0, nil) spins a request goroutine at full processor forever", reader.readCount)
    }
}

func TestCompressionMiddleware_CopiesTheExclusionListsWhenBuilt(t *testing.T) {
    excludedContentTypes := []string{"application/pdf"}
    excludedPaths := []string{"/download"}

    settings := resolveCompressionConfig(CompressionConfig{ExcludedContentTypes: excludedContentTypes, ExcludedPaths: excludedPaths})

    excludedContentTypes[0] = "text/plain"
    excludedPaths[0] = "/"

    if "application/pdf" != settings.rules.ExcludedContentTypes[0] || "/download" != settings.excludedPaths[0] {
        t.Fatalf("expected the middleware to keep its own copies, got %v and %v", settings.rules.ExcludedContentTypes, settings.excludedPaths)
    }

    if 0 != len(resolveCompressionConfig(CompressionConfig{ExcludedContentTypes: []string{}}).rules.ExcludedContentTypes) {
        t.Fatalf("expected an empty content type list to exclude none")
    }
}

func TestCompressionConfig_TheZeroValueExcludesTheAlreadyCompressedMediaTypes(t *testing.T) {
    settings := resolveCompressionConfig(CompressionConfig{})

    if 1024 != settings.rules.MinimumSize {
        t.Fatalf("unexpected default minimum size: %d", settings.rules.MinimumSize)
    }

    excluded := settings.rules.ExcludedContentTypes

    for _, required := range []string{"image/", "video/", "audio/", "application/zip", "application/gzip", "application/x-gzip"} {
        found := false

        for _, candidate := range excluded {
            if required == candidate {
                found = true

                break
            }
        }

        if false == found {
            t.Fatalf("expected %q to be excluded by default, got: %v", required, excluded)
        }
    }
}

func TestCompressionMiddleware_ANilContentTypeListIsTheDefaultFamilyAndAnEmptyOneExcludesNone(t *testing.T) {
    for _, testCase := range []struct {
        excludedContentTypes []string
        expectedEncoding     string
    }{
        {nil, ""},
        {[]string{}, "gzip"},
    } {
        next := func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := http.NewResponse(nethttp.StatusOK, []byte(strings.Repeat("melody ", 500)))
            response.Headers().Set("Content-Type", "image/png")

            return response, nil
        }

        request := httptest.NewRequest(nethttp.MethodGet, "/logo.png", nil)
        request.Header.Set("Accept-Encoding", "gzip")

        middleware := CompressionMiddleware(CompressionConfig{ExcludedContentTypes: testCase.excludedContentTypes})
        response, err := middleware(next)(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != err {
            t.Fatalf("unexpected error: %v", err)
        }

        if testCase.expectedEncoding != response.Headers().Get("Content-Encoding") {
            t.Fatalf("expected the encoding %q for %v, got %q", testCase.expectedEncoding, testCase.excludedContentTypes, response.Headers().Get("Content-Encoding"))
        }
    }
}

func TestCompressionMiddleware_TheZeroConfigCompressesAboveTheDefaultMinimumSize(t *testing.T) {
    middleware := CompressionMiddleware(CompressionConfig{})

    body := strings.Repeat("melody ", 500)

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        response := http.NewResponse(nethttp.StatusOK, []byte(body))
        response.Headers().Set("Content-Type", "text/plain")

        return response, nil
    }

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    response, err := middleware(next)(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "gzip" != response.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the default middleware to compress, got encoding: %q", response.Headers().Get("Content-Encoding"))
    }
}

func TestCompressionMiddleware_TheZeroConfigSkipsBelowTheDefaultMinimumSize(t *testing.T) {
    middleware := CompressionMiddleware(CompressionConfig{})

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        response := http.NewResponse(nethttp.StatusOK, []byte("small"))
        response.Headers().Set("Content-Type", "text/plain")

        return response, nil
    }

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    response, err := middleware(next)(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != response.Headers().Get("Content-Encoding") {
        t.Fatalf("expected a body under the default minimum size to be left alone")
    }
}

func TestCompressionMiddleware_JoinsEveryLineOfARepeatedAcceptEncodingField(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(16)}
    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(strings.NewReader(strings.Repeat("a", 64)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Add("Accept-Encoding", "br")
    request.Header.Add("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the gzip named on the second field line to be honoured, got encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }
}

func TestAcceptsGzip_ARepeatedCodingResolvesToItsHigherQuality(t *testing.T) {
    if false == acceptsGzip("gzip;q=0.5, gzip;q=0") {
        t.Fatalf("expected the higher q to win regardless of order")
    }

    if false == acceptsGzip("gzip;q=0, gzip;q=0.5") {
        t.Fatalf("expected the reversed spelling to answer the same")
    }

    if true == acceptsGzip("gzip;q=0, gzip;q=0") {
        t.Fatalf("expected a repeated refusal to stay a refusal")
    }
}

func TestAcceptsGzip_QuotedSeparatorsStayInsideTheirParameter(t *testing.T) {
    if false == acceptsGzip(`gzip;note="a,b";q=0.5`) {
        t.Fatalf("expected the quoted comma to stay inside the parameter")
    }
}

func TestCompressionMiddleware_AnOversizedMinSizeDoesNotAllocateItUpfront(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(1 << 30)}
    middleware := CompressionMiddleware(config)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(strings.NewReader("small"))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    var before runtime.MemStats
    runtime.ReadMemStats(&before)

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }

    body, readErr := io.ReadAll(resultResponse.BodyReader())
    if nil != readErr || "small" != string(body) {
        t.Fatalf("expected the under-threshold body unchanged, got %q err=%v", body, readErr)
    }

    var after runtime.MemStats
    runtime.ReadMemStats(&after)

    if allocatedDelta := after.TotalAlloc - before.TotalAlloc; 100*1024*1024 < allocatedDelta {
        t.Fatalf("expected the oversized threshold not to be allocated upfront, allocated %d bytes", allocatedDelta)
    }
}

func TestCompressionMiddleware_TheGrowingPeekStillCompressesABodyAtTheThreshold(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(100000)}
    middleware := CompressionMiddleware(config)

    payload := strings.Repeat("a", 100000)

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(iotest.OneByteReader(strings.NewReader(payload)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the threshold body to be compressed, got encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    gzipReader, gzipErr := gzip.NewReader(resultResponse.BodyReader())
    if nil != gzipErr {
        t.Fatalf("gzip reader: %v", gzipErr)
    }

    decompressed, readErr := io.ReadAll(gzipReader)
    if nil != readErr || payload != string(decompressed) {
        t.Fatalf("expected the grown peek to preserve every byte, len=%d err=%v", len(decompressed), readErr)
    }
}

func compressThroughStream(t *testing.T, payload string, level int) string {
    t.Helper()

    pipeReader, pipeWriter := io.Pipe()
    compressionDone := make(chan struct{})

    source := strings.NewReader(payload)

    go streamGzipCompressInto(pipeWriter, source, source, level, compressionDone)

    gzipReader, gzipErr := gzip.NewReader(pipeReader)
    if nil != gzipErr {
        t.Fatalf("expected a readable gzip stream, got: %v", gzipErr)
    }

    decompressed, readErr := io.ReadAll(gzipReader)
    if nil != readErr {
        t.Fatalf("expected the whole body back, got: %v", readErr)
    }

    _ = gzipReader.Close()
    _ = pipeReader.Close()

    <-compressionDone

    return string(decompressed)
}

func TestCompressionMiddleware_APooledGzipWriterServesTheNextResponseFromItsOwnBody(t *testing.T) {
    first := strings.Repeat("first-response-payload ", 64)
    second := strings.Repeat("second-response-payload ", 64)

    if decompressed := compressThroughStream(t, first, gzip.DefaultCompression); first != decompressed {
        t.Fatalf("expected the first response to decompress to its own body")
    }

    if decompressed := compressThroughStream(t, second, gzip.DefaultCompression); second != decompressed {
        t.Fatalf("expected the second response to decompress to its own body, not the first one's writer state")
    }
}

func TestCompressionMiddleware_ConcurrentResponsesDoNotShareAPooledWriter(t *testing.T) {
    var waitGroup sync.WaitGroup

    for index := 0; index < 16; index++ {
        waitGroup.Add(1)

        go func(index int) {
            defer waitGroup.Done()

            payload := strings.Repeat("payload-"+strconv.Itoa(index)+" ", 128)

            if decompressed := compressThroughStream(t, payload, gzip.DefaultCompression); payload != decompressed {
                t.Errorf("response %d decompressed to another response's body", index)
            }
        }(index)
    }

    waitGroup.Wait()
}

func TestCompressionMiddleware_DropsTheContentLengthTheUncompressedBodyDeclared(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10)}
    middleware := CompressionMiddleware(config)

    body := strings.Repeat("melody ", 200)
    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            responseHeaders.Set("Content-Length", strconv.Itoa(len(body)))
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the body to be compressed, got Content-Encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    if "" != resultResponse.Headers().Get("Content-Length") {
        t.Fatalf(
            "a compressed body must not carry the plain body's length, got Content-Length %q over %d plain bytes",
            resultResponse.Headers().Get("Content-Length"),
            len(body),
        )
    }

    gzipReader, gzipErr := gzip.NewReader(resultResponse.BodyReader())
    if nil != gzipErr {
        t.Fatalf("gzip reader: %v", gzipErr)
    }

    decompressed, readErr := io.ReadAll(gzipReader)
    if nil != readErr {
        t.Fatalf("read decompressed: %v", readErr)
    }

    if body != string(decompressed) {
        t.Fatalf("expected the original body to survive compression, got %d bytes", len(decompressed))
    }
}

func TestCompressionMiddleware_HonoursCacheControlNoTransform(t *testing.T) {
    body := strings.Repeat("melody ", 200)
    handler := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := http.TextResponse(200, body)
            response.Headers().Set("Cache-Control", "public, No-Transform, max-age=60")

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected a no-transform response left identity, got Content-Encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    plain, readErr := io.ReadAll(resultResponse.BodyReader())
    if nil != readErr || body != string(plain) {
        t.Fatalf("expected the body untouched, got %d bytes and %v", len(plain), readErr)
    }
}

func TestCompressionMiddleware_ADeclaredLengthBelowTheMinimumIsTakenWithoutReadingTheBody(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(4096)}
    middleware := CompressionMiddleware(config)

    body := strings.Repeat("melody ", 2000)
    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            responseHeaders.Set("Content-Length", "12")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    resultResponse, err := handler(nil, httptest.NewRecorder(), melodyRequest)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf(
            "expected the declared length to be taken at its word and the body left alone, got Content-Encoding %q",
            resultResponse.Headers().Get("Content-Encoding"),
        )
    }

    if "12" != resultResponse.Headers().Get("Content-Length") {
        t.Fatalf("expected the declared length to survive untouched, got %q", resultResponse.Headers().Get("Content-Length"))
    }

    passedThrough, readErr := io.ReadAll(resultResponse.BodyReader())
    if nil != readErr {
        t.Fatalf("read passed-through body: %v", readErr)
    }

    if body != string(passedThrough) {
        t.Fatalf("expected the body to pass through verbatim, got %d of %d bytes", len(passedThrough), len(body))
    }
}

func TestAddVaryAcceptEncoding_ReadsAnExistingFieldTokenByToken(t *testing.T) {
    headers := nethttp.Header{}
    headers.Set("Vary", "Origin, Accept-Encoding")

    compression.AddVaryAcceptEncoding(headers)

    if 1 != len(headers.Values("Vary")) {
        t.Fatalf("expected the token already in the list to be found, got: %v", headers.Values("Vary"))
    }

    if "Origin, Accept-Encoding" != headers.Get("Vary") {
        t.Fatalf("expected the existing list to be left as it was, got: %q", headers.Get("Vary"))
    }
}

func TestAddVaryAcceptEncoding_ReadsAnExistingTokenInAnyCase(t *testing.T) {
    headers := nethttp.Header{}
    headers.Set("Vary", "ACCEPT-ENCODING")

    compression.AddVaryAcceptEncoding(headers)

    if 1 != len(headers.Values("Vary")) {
        t.Fatalf("expected the upper-case spelling to be recognised, got: %v", headers.Values("Vary"))
    }

    if "ACCEPT-ENCODING" != headers.Get("Vary") {
        t.Fatalf("expected the existing spelling to be left as it was, got: %q", headers.Get("Vary"))
    }
}

type panickingResponseBodyReader struct {
    servedOnce bool
}

func (instance *panickingResponseBodyReader) Read(destination []byte) (int, error) {
    if false == instance.servedOnce {
        instance.servedOnce = true

        served := len(destination)
        if 2048 < served {
            served = 2048
        }

        for index := 0; index < served; index++ {
            destination[index] = 'a'
        }

        return served, nil
    }

    panic("the application's body reader panicked")
}

func TestStreamGzipCompressInto_ContainsAPanicFromTheResponseBodyReader(t *testing.T) {
    pipeReader, pipeWriter := io.Pipe()
    compressionDone := make(chan struct{})

    go streamGzipCompressInto(pipeWriter, &panickingResponseBodyReader{}, nethttp.NoBody, 5, compressionDone)

    _, readErr := io.Copy(io.Discard, pipeReader)
    if nil == readErr {
        t.Fatal("expected the reader of the compressed body to see the failure")
    }

    if false == strings.Contains(readErr.Error(), "panicked while the response was being compressed") {
        t.Fatalf("expected the contained panic to be reported through the pipe, got %v", readErr)
    }

    select {
    case <-compressionDone:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the compression goroutine to finish")
    }
}

func listWithTailPast(head string, fillers int, tail string) string {
    members := []string{head}
    for index := 0; index < fillers; index++ {
        members = append(members, "x"+strconv.Itoa(index))
    }

    return strings.Join(append(members, tail), ", ")
}

func TestAcceptsGzip_AHeaderCutAtTheCapIsReadAsUnparsable(t *testing.T) {
    if true == acceptsGzip(listWithTailPast("*;q=1", 63, "gzip;q=0")) {
        t.Fatalf("expected a header cut at the member cap to switch compression off")
    }

    if true == acceptsGzip(listWithTailPast("*;q=1", 62, "gzip;q=0")) {
        t.Fatalf("expected the refusal within the cap to be honoured")
    }

    if false == acceptsGzip(listWithTailPast("*;q=1", 62, "gzip;q=1")) {
        t.Fatalf("expected a list within the cap to negotiate normally")
    }
}

func TestCompressionMiddleware_LevelZeroReadsAsTheDefaultLevel(t *testing.T) {
    resultResponse := serveCompressibleBodyThrough(t, CompressionConfig{Level: gzip.NoCompression, MinSize: bound.Of(10)})

    body, readErr := io.ReadAll(resultResponse.BodyReader())
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") || len(body) >= len(strings.Repeat("hello world ", 200)) {
        t.Fatalf("expected a compressed body shorter than its input, got %d bytes encoded %q", len(body), resultResponse.Headers().Get("Content-Encoding"))
    }
}

type stallingSourceReader struct {
    head        []byte
    offset      atomic.Int64
    stalledFlag chan struct{}
    stallOnce   sync.Once
    closedFlag  chan struct{}
    closeOnce   sync.Once
}

func newStallingSourceReader(head string) *stallingSourceReader {
    return &stallingSourceReader{head: []byte(head), stalledFlag: make(chan struct{}), closedFlag: make(chan struct{})}
}

func (instance *stallingSourceReader) Read(buffer []byte) (int, error) {
    offset := instance.offset.Load()
    if offset < int64(len(instance.head)) {
        count := copy(buffer, instance.head[offset:])
        instance.offset.Add(int64(count))

        return count, nil
    }

    instance.stallOnce.Do(func() { close(instance.stalledFlag) })
    <-instance.closedFlag

    return 0, io.ErrClosedPipe
}

func (instance *stallingSourceReader) Close() error {
    instance.closeOnce.Do(func() { close(instance.closedFlag) })

    return nil
}

func TestCompressionMiddleware_ClosesAStalledSourceOnceTheClientLeaves(t *testing.T) {
    middleware := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(16)})

    source := newStallingSourceReader(strings.Repeat("a", 4096))

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(source)

            return response, nil
        },
    )

    requestContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil).WithContext(requestContext)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }
    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the response to be compressed, got encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    go func() {
        _, _ = io.Copy(io.Discard, resultResponse.BodyReader())
    }()

    select {
    case <-source.stalledFlag:
    case <-time.After(2 * time.Second):
        t.Fatalf("the gzip goroutine never reached the stalled source")
    }

    cancel()

    select {
    case <-source.closedFlag:
    case <-time.After(2 * time.Second):
        t.Fatalf("the stalled source was never closed after the client left; the gzip goroutine stays blocked reading it")
    }
}

type closePanickingBodyReader struct {
    io.Reader
}

func (instance *closePanickingBodyReader) Close() error {
    panic("the application's body reader panicked in Close")
}

func TestCompressionMiddleware_AnApplicationCloseThatPanicsOnTheRequestGoroutineReachesTheKernel(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(8192)}
    middleware := CompressionMiddleware(config)

    response := &http.Response{}
    response.SetStatusCode(200)
    responseHeaders := make(nethttp.Header)
    responseHeaders.Set("Content-Type", "text/plain")
    response.SetHeaders(responseHeaders)
    response.SetBodyReader(&closePanickingBodyReader{Reader: strings.NewReader(strings.Repeat("a", 16))})

    handler := middleware(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    defer func() {
        if nil == recover() {
            t.Fatalf("expected the Close panic to reach the caller of the middleware")
        }
    }()

    _, _ = handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
}

func TestCompressionMiddleware_AnApplicationCloseThatPanicsOnTheGzipGoroutineIsContained(t *testing.T) {
    config := CompressionConfig{Level: 6, MinSize: bound.Of(10)}
    middleware := CompressionMiddleware(config)

    response := &http.Response{}
    response.SetStatusCode(200)
    responseHeaders := make(nethttp.Header)
    responseHeaders.Set("Content-Type", "text/plain")
    response.SetHeaders(responseHeaders)
    response.SetBodyReader(&closePanickingBodyReader{Reader: strings.NewReader(strings.Repeat("a", 4096))})

    handler := middleware(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    compressed, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != handlerErr {
        t.Fatalf("unexpected error: %v", handlerErr)
    }

    if _, readErr := io.ReadAll(compressed.BodyReader()); nil != readErr {
        t.Fatalf("expected the compressed body read to its end, got %v", readErr)
    }
}

func TestCompressionMiddleware_HandsATypedNilResponseOnAsNil(t *testing.T) {
    middleware := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})

    handler := middleware(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            var response *http.Response

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil != resultResponse {
        t.Fatalf("expected the typed nil handed on as an untyped nil, got %#v", resultResponse)
    }
}

func TestCompressionMiddleware_SniffsTheTypeOfAnUntypedBodyBeforeCompressing(t *testing.T) {
    body := "<html><body>" + strings.Repeat("melody ", 200) + "</body></html>"

    handler := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            response.SetHeaders(make(nethttp.Header))
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the body compressed, got Content-Encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    if nethttp.DetectContentType([]byte(body)) != resultResponse.Headers().Get("Content-Type") {
        t.Fatalf("expected the sniffed type %q, got %q", nethttp.DetectContentType([]byte(body)), resultResponse.Headers().Get("Content-Type"))
    }
}

func TestCompressionMiddleware_ASniffedExcludedTypeGoesOutUncompressedAndWhole(t *testing.T) {
    body := "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 2048)
    source := newCloseSignalReader(body)

    handler := CompressionMiddleware(CompressionConfig{})(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            response.SetHeaders(make(nethttp.Header))
            response.SetBodyReader(source)

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected a sniffed image left uncompressed, got Content-Encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }

    if "image/png" != resultResponse.Headers().Get("Content-Type") {
        t.Fatalf("expected the sniffed image/png, got %q", resultResponse.Headers().Get("Content-Type"))
    }

    sent, readErr := io.ReadAll(resultResponse.BodyReader())
    if nil != readErr || body != string(sent) {
        t.Fatalf("expected the whole body, the peeked bytes included, got %d bytes (%v)", len(sent), readErr)
    }

    closer, ok := resultResponse.BodyReader().(io.Closer)
    if false == ok {
        t.Fatalf("expected the handed-back body to close the application's reader")
    }

    _ = closer.Close()

    select {
    case <-source.closedFlag:
    default:
        t.Fatalf("expected the application's reader closed through the handed-back body")
    }
}

func TestCompressionMiddleware_SniffsFromTheBytesNetHttpReadsUnderASmallMinSize(t *testing.T) {
    body := "<!DOCTYPE html>" + strings.Repeat("melody ", 100)

    handler := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            response.SetHeaders(make(nethttp.Header))
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nethttp.DetectContentType([]byte(body)) != resultResponse.Headers().Get("Content-Type") {
        t.Fatalf("expected %q, got %q", nethttp.DetectContentType([]byte(body)), resultResponse.Headers().Get("Content-Type"))
    }

    gzipReader, gzipErr := gzip.NewReader(resultResponse.BodyReader())
    if nil != gzipErr {
        t.Fatalf("unexpected gzip error: %v", gzipErr)
    }

    decoded, readErr := io.ReadAll(io.LimitReader(gzipReader, 1<<20))
    if nil != readErr || body != string(decoded) {
        t.Fatalf("expected the whole body after decoding, got %d bytes (%v)", len(decoded), readErr)
    }
}

func TestCompressionMiddleware_TheSniffReadKeepsTheMinSizeThreshold(t *testing.T) {
    body := strings.Repeat("melody ", 20)

    handler := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            response.SetHeaders(make(nethttp.Header))
            response.SetBodyReader(bytes.NewReader([]byte(body)))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected a %d-byte body over MinSize compressed, got Content-Encoding %q", len(body), resultResponse.Headers().Get("Content-Encoding"))
    }
}

func compressedForRequest(t *testing.T, config CompressionConfig, prepare func(request *nethttp.Request)) bool {
    t.Helper()

    config.MinSize = bound.Of(10)

    handler := CompressionMiddleware(config)(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            response := &http.Response{}
            response.SetStatusCode(200)
            responseHeaders := make(nethttp.Header)
            responseHeaders.Set("Content-Type", "text/plain")
            response.SetHeaders(responseHeaders)
            response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("hello world ", 200))))

            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    prepare(request)

    response, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != handlerErr {
        t.Fatalf("unexpected handler error: %v", handlerErr)
    }

    return "gzip" == response.Headers().Get("Content-Encoding")
}

func TestCompressionMiddleware_LeavesAnAuthenticatedResponseUncompressedUnlessAskedTo(t *testing.T) {
    credentials := map[string]func(request *nethttp.Request){
        "the session cookie": func(request *nethttp.Request) {
            request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "abc"})
        },
        "an authorization header": func(request *nethttp.Request) {
            request.Header.Set("Authorization", "Bearer abc")
        },
    }

    for name, prepare := range credentials {
        if true == compressedForRequest(t, CompressionConfig{}, prepare) {
            t.Fatalf("%s: expected the response left uncompressed by default", name)
        }

        if false == compressedForRequest(t, CompressionConfig{CompressAuthenticatedResponses: true}, prepare) {
            t.Fatalf("%s: expected the response compressed when asked to", name)
        }
    }
}

func TestCompressionMiddleware_CompressesAnAnonymousResponse(t *testing.T) {
    anonymous := func(request *nethttp.Request) {
        request.AddCookie(&nethttp.Cookie{Name: "analytics", Value: "abc"})
    }

    if false == compressedForRequest(t, CompressionConfig{}, anonymous) {
        t.Fatalf("expected an anonymous response compressed, another cookie beside it")
    }
}

func compressionTestResponse(headers map[string]string) httpcontract.Handler {
    return func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        response := &http.Response{}
        response.SetStatusCode(nethttp.StatusOK)
        responseHeaders := make(nethttp.Header)
        responseHeaders.Set("Content-Type", "text/plain")
        for name, value := range headers {
            responseHeaders.Set(name, value)
        }
        response.SetHeaders(responseHeaders)
        response.SetBodyReader(bytes.NewReader([]byte(strings.Repeat("melody ", 200))))

        return response, nil
    }
}

func TestCompressionMiddleware_LeavesAPartialResponseUncompressed(t *testing.T) {
    handler := CompressionMiddleware(CompressionConfig{MinSize: bound.Of(10)})(compressionTestResponse(map[string]string{"Content-Range": "bytes 0-1399/5000"}))

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    request.Header.Set("Accept-Encoding", "gzip")

    resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != resultResponse.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the ranged body left as identity, got Content-Encoding %q", resultResponse.Headers().Get("Content-Encoding"))
    }
}

func TestCompressionMiddleware_WeakensAStrongEntityTagOfACompressedResponse(t *testing.T) {
    for declared, expected := range map[string]string{
        `"v1"`:   `W/"v1"`,
        `W/"v1"`: `W/"v1"`,
    } {
        handler := CompressionMiddleware(CompressionConfig{MinSize: bound.Of(10)})(compressionTestResponse(map[string]string{"ETag": declared}))

        request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
        request.Header.Set("Accept-Encoding", "gzip")

        resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != err {
            t.Fatalf("unexpected error: %v", err)
        }

        if "gzip" != resultResponse.Headers().Get("Content-Encoding") {
            t.Fatalf("expected the response compressed, got %q", resultResponse.Headers().Get("Content-Encoding"))
        }

        if expected != resultResponse.Headers().Get("ETag") {
            t.Fatalf("expected ETag %s for %s, got %s", expected, declared, resultResponse.Headers().Get("ETag"))
        }

        _, _ = io.Copy(io.Discard, resultResponse.BodyReader())
    }
}

func TestCompressionSettings_ExcludesAContentTypeWhateverItsCase(t *testing.T) {
    configured := resolveCompressionConfig(CompressionConfig{ExcludedContentTypes: []string{"Application/Vnd.Archive"}})

    for _, contentType := range []string{"application/vnd.archive; charset=binary", "APPLICATION/VND.ARCHIVE"} {
        if false == configured.rules.ExcludesContentType(contentType) {
            t.Fatalf("expected %q excluded", contentType)
        }
    }

    if false == resolveCompressionConfig(CompressionConfig{}).rules.ExcludesContentType("IMAGE/PNG") {
        t.Fatal("expected the default family to exclude IMAGE/PNG")
    }

    if true == configured.rules.ExcludesContentType("text/html") {
        t.Fatal("expected text/html compressed")
    }
}

func runCompressionOver(t *testing.T, response httpcontract.Response, headerPairs ...string) httpcontract.Response {
    t.Helper()

    handler := CompressionMiddleware(CompressionConfig{MinSize: bound.Of(10)})(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
    for index := 0; index+1 < len(headerPairs); index = index + 2 {
        request.Header.Add(headerPairs[index], headerPairs[index+1])
    }

    result, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != handlerErr {
        t.Fatalf("unexpected error: %v", handlerErr)
    }

    return result
}

func TestCompressionMiddleware_APartialResponseIsNeverCompressed(t *testing.T) {
    response := &http.Response{}
    response.SetStatusCode(nethttp.StatusPartialContent)
    responseHeaders := make(nethttp.Header)
    responseHeaders.Set("Content-Type", "multipart/byteranges; boundary=b")
    response.SetHeaders(responseHeaders)
    response.SetBodyReader(strings.NewReader(strings.Repeat("--b\r\nContent-Range: bytes 0-1/9\r\n\r\nab\r\n", 50)))

    result := runCompressionOver(t, response, "Accept-Encoding", "gzip")
    if "" != result.Headers().Get("Content-Encoding") {
        t.Fatalf("expected a multipart 206 without a top-level Content-Range left uncompressed")
    }
}

func TestCompressionMiddleware_ACompressedResponseStopsAdvertisingRanges(t *testing.T) {
    response := &http.Response{}
    response.SetStatusCode(nethttp.StatusOK)
    responseHeaders := make(nethttp.Header)
    responseHeaders.Set("Content-Type", "text/plain")
    responseHeaders.Set("Accept-Ranges", "bytes")
    responseHeaders.Set("ETag", `"tag"`)
    response.SetHeaders(responseHeaders)
    response.SetBodyReader(strings.NewReader(strings.Repeat("melody ", 200)))

    result := runCompressionOver(t, response, "Accept-Encoding", "gzip")
    if "gzip" != result.Headers().Get("Content-Encoding") || "" != result.Headers().Get("Accept-Ranges") || `W/"tag"` != result.Headers().Get("ETag") {
        t.Fatalf("expected gzip, no Accept-Ranges and a weak tag, got %v", result.Headers())
    }
}

func TestCompressionMiddleware_APrecompressedStaticAnswerIsNotCompressedAgain(t *testing.T) {
    directory := t.TempDir()
    content := []byte(strings.Repeat("body{color:red}\n", 200))

    var siblingBuffer bytes.Buffer
    siblingWriter := gzip.NewWriter(&siblingBuffer)
    _, _ = siblingWriter.Write(content)
    _ = siblingWriter.Close()

    _ = os.WriteFile(filepath.Join(directory, "app.css"), content, 0o644)
    _ = os.WriteFile(filepath.Join(directory, "app.css.gz"), siblingBuffer.Bytes(), 0o644)
    _ = os.WriteFile(filepath.Join(directory, "plain.css"), content, 0o644)

    chain := CompressionMiddleware(CompressionConfig{})(
        StaticMiddleware(static.Config{PublicDirectory: directory})(
            func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                t.Fatalf("expected the static middleware to answer")

                return nil, nil
            },
        ),
    )

    serve := func(target string, headerPairs ...string) (httpcontract.Response, []byte) {
        request := httptest.NewRequest(nethttp.MethodGet, target, nil)
        for index := 0; index+1 < len(headerPairs); index = index + 2 {
            request.Header.Add(headerPairs[index], headerPairs[index+1])
        }

        response, serveErr := chain(newStaticTestRuntime(), httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != serveErr {
            t.Fatalf("serve: %v", serveErr)
        }

        body, _ := io.ReadAll(response.BodyReader())

        return response, body
    }

    response, body := serve("/app.css", "Accept-Encoding", "gzip")
    if "gzip" != response.Headers().Get("Content-Encoding") || false == bytes.Equal(siblingBuffer.Bytes(), body) || true == strings.HasPrefix(response.Headers().Get("ETag"), "W/") || 1 != len(response.Headers().Values("Vary")) {
        t.Fatalf("expected the sibling's bytes untouched under its strong tag, got %v", response.Headers())
    }

    response, body = serve("/plain.css", "Accept-Encoding", "gzip", "Range", "bytes=0-3")
    if nethttp.StatusPartialContent != response.StatusCode() || "" != response.Headers().Get("Content-Encoding") || "body" != string(body) {
        t.Fatalf("expected an identity 206 untouched, got %d %v", response.StatusCode(), response.Headers())
    }

    response, _ = serve("/plain.css", "Accept-Encoding", "gzip")
    if "gzip" != response.Headers().Get("Content-Encoding") || false == strings.HasPrefix(response.Headers().Get("ETag"), "W/") || "" != response.Headers().Get("Accept-Ranges") {
        t.Fatalf("expected a compressed stream with a weak tag and no Accept-Ranges, got %v", response.Headers())
    }
}

func TestCompressionMiddleware_ANotModifiedOrHeadAnswerCarriesTheValidatorItsGzippedOkWouldCarry(t *testing.T) {
    middleware := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(1024)})

    for _, testCase := range []struct {
        name           string
        method         string
        statusCode     int
        contentLength  string
        contentType    string
        acceptEncoding string
        initialTag     string
        expectedTag    string
    }{
        {name: "304 of a compressible 200", method: nethttp.MethodGet, statusCode: nethttp.StatusNotModified, contentLength: "5000", acceptEncoding: "gzip", expectedTag: `W/"tag"`},
        {name: "304 without a length", method: nethttp.MethodGet, statusCode: nethttp.StatusNotModified, acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "304 of a small body", method: nethttp.MethodGet, statusCode: nethttp.StatusNotModified, contentLength: "10", acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "304 without a type", method: nethttp.MethodGet, statusCode: nethttp.StatusNotModified, contentLength: "5000", contentType: "-", acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "HEAD of an excluded type", method: nethttp.MethodHead, statusCode: nethttp.StatusOK, contentLength: "5000", contentType: "image/png", acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "HEAD without a length", method: nethttp.MethodHead, statusCode: nethttp.StatusOK, acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "HEAD over the threshold", method: nethttp.MethodHead, statusCode: nethttp.StatusOK, contentLength: "5000", acceptEncoding: "gzip", expectedTag: `W/"tag"`},
        {name: "HEAD under the threshold", method: nethttp.MethodHead, statusCode: nethttp.StatusOK, contentLength: "10", acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "304 for a client refusing gzip", method: nethttp.MethodGet, statusCode: nethttp.StatusNotModified, acceptEncoding: "identity", expectedTag: `"tag"`},
        {name: "GET without a body", method: nethttp.MethodGet, statusCode: nethttp.StatusOK, acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "HEAD of another status", method: nethttp.MethodHead, statusCode: nethttp.StatusNotFound, contentLength: "5000", acceptEncoding: "gzip", expectedTag: `"tag"`},
        {name: "304 already weak", method: nethttp.MethodGet, statusCode: nethttp.StatusNotModified, contentLength: "5000", acceptEncoding: "gzip", initialTag: `W/"tag"`, expectedTag: `W/"tag"`},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            response := http.EmptyResponse(testCase.statusCode)
            switch testCase.contentType {
            case "":
                response.Headers().Set("Content-Type", "text/html")
            case "-":
            default:
                response.Headers().Set("Content-Type", testCase.contentType)
            }
            initialTag := `"tag"`
            if "" != testCase.initialTag {
                initialTag = testCase.initialTag
            }
            response.Headers().Set("ETag", initialTag)
            if "" != testCase.contentLength {
                response.Headers().Set("Content-Length", testCase.contentLength)
            }

            handler := middleware(
                func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                    return response, nil
                },
            )

            request := httptest.NewRequest(testCase.method, "/page", nil)
            request.Header.Set("Accept-Encoding", testCase.acceptEncoding)

            returned, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
            if nil != handlerErr {
                t.Fatalf("unexpected error: %v", handlerErr)
            }

            if entityTag := returned.Headers().Get("ETag"); testCase.expectedTag != entityTag {
                t.Fatalf("expected ETag %s, got %s", testCase.expectedTag, entityTag)
            }
        })
    }
}

func TestCompressionMiddleware_LeavesABodilessStatusUncodedEvenWithABody(t *testing.T) {
    for _, statusCode := range []int{nethttp.StatusNoContent, nethttp.StatusNotModified} {
        handler := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})(
            func(
                runtimeInstance containercontract.Runtime,
                writer nethttp.ResponseWriter,
                request httpcontract.Request,
            ) (httpcontract.Response, error) {
                response := http.TextResponse(statusCode, strings.Repeat("melody ", 200))
                response.Headers().Set("ETag", `"v1"`)
                response.Headers().Set("Content-Length", "1400")

                return response, nil
            },
        )

        request := httptest.NewRequest(nethttp.MethodGet, "/", nil)
        request.Header.Set("Accept-Encoding", "gzip")

        resultResponse, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != err {
            t.Fatalf("%d: unexpected error: %v", statusCode, err)
        }

        if "" != resultResponse.Headers().Get("Content-Encoding") {
            t.Fatalf("%d: expected no Content-Encoding on a bodiless status, got %q", statusCode, resultResponse.Headers().Get("Content-Encoding"))
        }
    }
}

type typedNilHandlerError struct{ text string }

func (instance *typedNilHandlerError) Error() string { return instance.text }

func TestCompressionMiddleware_ATypedNilErrorIsCompressedAsASuccess(t *testing.T) {
    handler := CompressionMiddleware(CompressionConfig{Level: 6, MinSize: bound.Of(10)})(
        func(containercontract.Runtime, nethttp.ResponseWriter, httpcontract.Request) (httpcontract.Response, error) {
            var typedNil *typedNilHandlerError

            return http.TextResponse(nethttp.StatusOK, strings.Repeat("hello world ", 200)), typedNil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/test", nil)
    request.Header.Set("Accept-Encoding", "gzip")
    response, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != handlerErr || "gzip" != response.Headers().Get("Content-Encoding") {
        t.Fatalf("expected the answer compressed, got %v", handlerErr)
    }
}
