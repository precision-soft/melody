package static

import (
    "bytes"
    "compress/gzip"
    "errors"
    "io"
    "io/fs"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "path/filepath"
    "strings"
    "sync"
    "testing"
    "testing/fstest"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* a server that does not cache takes no max age, as Config refuses one beside CacheDisabled */
func newTestConfig(
    mode Mode,
    publicDirectory string,
    indexFile string,
    stripPrefix string,
    enableCache bool,
    cacheMaxAge int,
    weakEtag bool,
) Config {
    config := Config{
        Mode:            mode,
        PublicDirectory: publicDirectory,
        IndexFile:       indexFile,
        StripPrefix:     stripPrefix,
        CacheDisabled:   false == enableCache,
        WeakEtag:        weakEtag,
    }

    if true == enableCache {
        config.CacheMaxAge = bound.Of(cacheMaxAge)
    }

    return config
}

func newTestSource(config Config, root string, fileSystem fs.FS) Config {
    config.Root = root
    config.FileSystem = fileSystem

    return config
}

func assertRefusedNamingField(t *testing.T, config Config, expectedMessage string, field string) {
    t.Helper()

    defer func() {
        recovered := recover()

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected a refusal %q, got %v", expectedMessage, recovered)
        }

        var refusal *exception.Error
        if false == errors.As(recoveredErr, &refusal) {
            t.Fatalf("expected an exception error, got %T", recoveredErr)
        }

        if expectedMessage != refusal.Message() {
            t.Fatalf("expected the message %q, got %q", expectedMessage, refusal.Message())
        }

        if field != refusal.Context()["field"] {
            t.Fatalf("expected the refusal to name %q, got %v", field, refusal.Context()["field"])
        }
    }()

    NewFileServer(config)
}

func newFilesystemTestServer(t *testing.T, files map[string][]byte, configure func(config *Config)) (*FileServer, string) {
    t.Helper()

    directory := t.TempDir()
    for name, content := range files {
        filePath := filepath.Join(directory, filepath.FromSlash(name))
        if mkdirErr := os.MkdirAll(filepath.Dir(filePath), 0o755); nil != mkdirErr {
            t.Fatalf("mkdir: %v", mkdirErr)
        }

        if writeErr := os.WriteFile(filePath, content, 0o644); nil != writeErr {
            t.Fatalf("write: %v", writeErr)
        }
    }

    config := Config{Mode: ModeFilesystem, PublicDirectory: directory}
    if nil != configure {
        configure(&config)
    }

    return NewFileServer(config), directory
}

func serveReaderTest(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, nethttp.Header, []byte) {
    t.Helper()

    statusCode, headers, body, _ := serveReaderTestOpen(t, server, method, target, headerPairs...)
    if nil == body {
        return statusCode, headers, nil
    }

    defer func() {
        _ = body.Close()
    }()

    content, readErr := io.ReadAll(body)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    return statusCode, headers, content
}

func serveReaderTestOpen(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, nethttp.Header, io.ReadCloser, bool) {
    t.Helper()

    statusCode, headers, body, served := serveReaderTuple(server, newHeaderTestRequest(method, target, headerPairs...), ServeOptions{Logger: logging.NewNopLogger()})
    if false == served {
        t.Fatalf("expected %s %s served", method, target)
    }

    return statusCode, headers, body, served
}

func serveTest(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, nethttp.Header, []byte) {
    t.Helper()

    statusCode, headers, content, served := serveTuple(server, newHeaderTestRequest(method, target, headerPairs...), ServeOptions{Logger: logging.NewNopLogger()})
    if false == served {
        t.Fatalf("expected %s %s served", method, target)
    }

    return statusCode, headers, content
}

func newHeaderTestRequest(method string, target string, headerPairs ...string) httpcontract.Request {
    request := httptest.NewRequest(method, "http://example.com"+target, nil)
    for index := 0; index+1 < len(headerPairs); index = index + 2 {
        request.Header.Add(headerPairs[index], headerPairs[index+1])
    }

    return testhelper.NewHttpTestRequestFromHttpRequest(request)
}

func gzipTestBytes(t *testing.T, content []byte) []byte {
    t.Helper()

    var buffer bytes.Buffer
    gzipWriter := gzip.NewWriter(&buffer)
    _, _ = gzipWriter.Write(content)
    _ = gzipWriter.Close()

    return buffer.Bytes()
}

func (instance *FileServer) serveForStreaming(
    request httpcontract.Request,
    logger loggingcontract.Logger,
) (int, nethttp.Header, fs.File, fs.FileInfo, bool) {
    if true == exception.IsNil(request) {
        return 0, nil, nil, nil, false
    }

    resolved, ok := instance.resolveAndOpen(request, logger)
    if false == ok {
        return 0, nil, nil, nil, false
    }

    if true == resolved.notModified {
        return nethttp.StatusNotModified, resolved.headers, nil, nil, true
    }

    return nethttp.StatusOK, resolved.headers, resolved.file, resolved.fileInfo, true
}

/* stallingFileSystem answers files whose Read keeps answering (0, nil) */
type stallingFileSystem struct {
    fs.FS
}

type stallingFile struct {
    fs.File
}

func (instance stallingFileSystem) Open(name string) (fs.File, error) {
    file, openErr := instance.FS.Open(name)
    if nil != openErr {
        return nil, openErr
    }

    return &stallingFile{File: file}, nil
}

func (instance *stallingFile) Read(buffer []byte) (int, error) { return 0, nil }

func (instance *stallingFile) Seek(offset int64, whence int) (int64, error) { return offset, nil }

func readStallingBody(t *testing.T, body io.Reader) error {
    t.Helper()

    readErrs := make(chan error, 1)
    go func() {
        _, copyErr := io.Copy(io.Discard, body)
        readErrs <- copyErr
    }()

    select {
    case readErr := <-readErrs:
        return readErr
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the stalled body to stop reading")
        return nil
    }
}

type staticEtagFileInfo struct {
    size    int64
    modTime time.Time
}

func (instance *staticEtagFileInfo) Name() string { return "app.css" }

func (instance *staticEtagFileInfo) Size() int64 { return instance.size }

func (instance *staticEtagFileInfo) Mode() fs.FileMode { return 0o644 }

func (instance *staticEtagFileInfo) ModTime() time.Time { return instance.modTime }

func (instance *staticEtagFileInfo) IsDir() bool { return false }

func (instance *staticEtagFileInfo) Sys() any { return nil }

func TestFileServer_AnEmbeddedAssetTagIsWeakUnderTheWeakOption(t *testing.T) {
    tagOf := func(weak bool) string {
        server := &FileServer{
            config:      &fileServerConfig{weakEtag: weak},
            fileSystem:  fstest.MapFS{"app.css": &fstest.MapFile{Data: []byte("body{color:red}")}},
            contentTags: &sync.Map{},
        }

        info, statErr := fs.Stat(server.fileSystem, "app.css")
        if nil != statErr {
            t.Fatalf("stat: %v", statErr)
        }

        return server.entityTag("app.css", info, "")
    }

    strong := tagOf(false)
    weak := tagOf(true)

    if true == strings.HasPrefix(strong, "W/") || "W/"+strong != weak {
        t.Fatalf("expected the weak tag to be the strong one behind W/, got %s and %s", strong, weak)
    }
}

/* serveTuple spreads a ServeResult so a test reads its four values in one line */
func serveTuple(server *FileServer, request httpcontract.Request, options ServeOptions) (int, nethttp.Header, []byte, bool) {
    result := server.Serve(request, options)

    return result.StatusCode, result.Headers, result.Body, result.Served
}

/* serveReaderTuple spreads a ServeReaderResult so a test reads its four values in one line */
func serveReaderTuple(server *FileServer, request httpcontract.Request, options ServeOptions) (int, nethttp.Header, io.ReadCloser, bool) {
    result := server.ServeReader(request, options)

    return result.StatusCode, result.Headers, result.Body, result.Served
}
