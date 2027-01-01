package static

import (
    "bytes"
    "errors"
    "fmt"
    "io"
    "io/fs"
    "mime"
    "mime/multipart"
    "net/http"
    "os"
    "path"
    "path/filepath"
    "strconv"
    "strings"
    "syscall"
    "testing"
    "testing/fstest"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestFileServer_Filesystem_ServesFile(t *testing.T) {
    directory := t.TempDir()

    filePath := directory + "/index.html"
    err := osWriteFile(filePath, []byte("hello"))
    if nil != err {
        t.Fatalf("write file error: %v", err)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    statusCode, headers, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/index.html"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if 200 != statusCode {
        t.Fatalf("unexpected status")
    }

    if "" == string(body) {
        t.Fatalf("expected body")
    }

    if nil == headers {
        t.Fatalf("expected headers")
    }
}

func TestFileServer_Embedded_ServesFile(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if 200 != statusCode {
        t.Fatalf("unexpected status")
    }

    if "a" != string(body) {
        t.Fatalf("unexpected body")
    }
}

func TestFileServer_ExplicitZeroCacheMaxAge_IsHonouredAsAlwaysRevalidate(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: time.Now(),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        true,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    statusCode, headers, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("unexpected status")
    }

    if nil == headers {
        t.Fatalf("expected headers")
    }

    if "public, max-age=0" != headers.Get("Cache-Control") {
        t.Fatalf("expected the explicit zero to be honoured as max-age=0, got %q", headers.Get("Cache-Control"))
    }
}

func TestFileServer_AbsentCacheMaxAge_TakesTheDefault(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: time.Now(),
        },
    }

    server := NewFileServer(Config{Mode: ModeEmbedded, FileSystem: fs})

    _, headers, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if "public, max-age=3600" != headers.Get("Cache-Control") {
        t.Fatalf("expected the absent max age to take the 3600 default, got %q", headers.Get("Cache-Control"))
    }
}

func TestFileServer_CacheDisabledSendsNoValidator(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: time.Now(),
        },
    }

    server := NewFileServer(Config{Mode: ModeEmbedded, FileSystem: fs, CacheDisabled: true})

    _, headers, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    for _, header := range []string{"Cache-Control", "ETag", "Last-Modified"} {
        if "" != headers.Get(header) {
            t.Fatalf("expected no %s while the cache is disabled, got %q", header, headers.Get(header))
        }
    }
}

func newPrivateMarkTestFileServer(t *testing.T, config Config) (*FileServer, time.Time) {
    t.Helper()

    modifiedAt := time.Unix(1700000000, 0)
    config.Mode = ModeEmbedded
    config.FileSystem = fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    return NewFileServer(config), modifiedAt
}

func newMarkedPrivateTestRequest(t *testing.T) httpcontract.Request {
    t.Helper()

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    if markErr := melodyhttp.MarkResponsePrivate(request); nil != markErr {
        t.Fatalf("unexpected mark error: %v", markErr)
    }

    return request
}

func TestFileServer_AMarkedRequestIsAnsweredPrivate(t *testing.T) {
    server, _ := newPrivateMarkTestFileServer(t, Config{})

    _, headers, _, served := serveTuple(server, newMarkedPrivateTestRequest(t), ServeOptions{Logger: logging.NewNopLogger()})
    if false == served {
        t.Fatalf("expected served")
    }

    if "private, max-age=3600" != headers.Get("Cache-Control") {
        t.Fatalf("expected the marked request answered private, got %q", headers.Get("Cache-Control"))
    }

    _, readerHeaders, bodyReader, readerServed := serveReaderTuple(server, newMarkedPrivateTestRequest(t), ServeOptions{Logger: logging.NewNopLogger()})
    if false == readerServed {
        t.Fatalf("expected the reader served")
    }
    if nil != bodyReader {
        _ = bodyReader.Close()
    }

    if "private, max-age=3600" != readerHeaders.Get("Cache-Control") {
        t.Fatalf("expected the marked streamed request answered private, got %q", readerHeaders.Get("Cache-Control"))
    }
}

func TestFileServer_AnUnmarkedRequestStaysPublic(t *testing.T) {
    server, _ := newPrivateMarkTestFileServer(t, Config{})

    _, headers, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )
    if false == served {
        t.Fatalf("expected served")
    }

    if "public, max-age=3600" != headers.Get("Cache-Control") {
        t.Fatalf("expected the unmarked request answered public, got %q", headers.Get("Cache-Control"))
    }
}

func TestFileServer_AMarkedNotModifiedAnswerIsPrivate(t *testing.T) {
    server, modifiedAt := newPrivateMarkTestFileServer(t, Config{})

    request := newMarkedPrivateTestRequest(t)
    request.HttpRequest().Header.Set("If-None-Match", generateEtag(&staticEtagFileInfo{size: 1, modTime: modifiedAt}, false))

    for _, serve := range []func() (int, http.Header){
        func() (int, http.Header) {
            statusCode, headers, _, _ := serveTuple(server, request, ServeOptions{Logger: logging.NewNopLogger()})

            return statusCode, headers
        },
        func() (int, http.Header) {
            statusCode, headers, _, _ := serveReaderTuple(server, request, ServeOptions{Logger: logging.NewNopLogger()})

            return statusCode, headers
        },
    } {
        statusCode, headers := serve()
        if http.StatusNotModified != statusCode {
            t.Fatalf("expected 304, got %d", statusCode)
        }

        if "private, max-age=3600" != headers.Get("Cache-Control") {
            t.Fatalf("expected the marked 304 answered private, got %q", headers.Get("Cache-Control"))
        }
    }
}

func TestFileServer_AMarkedRequestWithTheCacheDisabledIsStillAnsweredPrivate(t *testing.T) {
    server, _ := newPrivateMarkTestFileServer(t, Config{CacheDisabled: true})

    _, headers, _, served := serveTuple(server, newMarkedPrivateTestRequest(t), ServeOptions{Logger: logging.NewNopLogger()})
    if false == served {
        t.Fatalf("expected served")
    }

    if "private" != headers.Get("Cache-Control") || "" != headers.Get("ETag") {
        t.Fatalf("expected a bare private and no validator while the cache is disabled, got %q and %q", headers.Get("Cache-Control"), headers.Get("ETag"))
    }

    doorServer, _ := newPrivateMarkTestFileServer(t, Config{CacheDisabled: true, PrivateMarkIgnored: true})

    _, doorHeaders, _, doorServed := serveTuple(doorServer, newMarkedPrivateTestRequest(t), ServeOptions{Logger: logging.NewNopLogger()})
    if false == doorServed {
        t.Fatalf("expected served")
    }

    if "" != doorHeaders.Get("Cache-Control") {
        t.Fatalf("expected the door to send no Cache-Control while the cache is disabled, got %q", doorHeaders.Get("Cache-Control"))
    }
}

func TestFileServer_PrivateMarkIgnoredAnswersAMarkedRequestPublic(t *testing.T) {
    server, _ := newPrivateMarkTestFileServer(t, Config{PrivateMarkIgnored: true})

    _, headers, _, served := serveTuple(server, newMarkedPrivateTestRequest(t), ServeOptions{Logger: logging.NewNopLogger()})
    if false == served {
        t.Fatalf("expected served")
    }

    if "public, max-age=3600" != headers.Get("Cache-Control") {
        t.Fatalf("expected the door to answer the marked request public, got %q", headers.Get("Cache-Control"))
    }
}

func TestNewFileServer_RefusesANegativeCacheMaxAge(t *testing.T) {
    assertRefusedNamingField(
        t,
        Config{Mode: ModeEmbedded, FileSystem: fstest.MapFS{}, CacheMaxAge: bound.Of(-1)},
        "the limit is below its minimum",
        "Config.CacheMaxAge",
    )
}

func TestNewFileServer_RefusesAnUnknownMode(t *testing.T) {
    assertRefusedNamingField(
        t,
        Config{Mode: Mode("embed"), FileSystem: fstest.MapFS{}, PublicDirectory: "public"},
        "the static mode is unknown",
        "Config.Mode",
    )
}

func TestNewFileServer_RefusesAnUnlimitedCacheMaxAge(t *testing.T) {
    assertRefusedNamingField(
        t,
        Config{Mode: ModeEmbedded, FileSystem: fstest.MapFS{}, CacheMaxAge: bound.UnlimitedCount()},
        "the limit does not admit unlimited",
        "Config.CacheMaxAge",
    )
}

func TestNewFileServer_RefusesACacheMaxAgeBesideCacheDisabled(t *testing.T) {
    assertRefusedNamingField(
        t,
        Config{Mode: ModeEmbedded, FileSystem: fstest.MapFS{}, CacheDisabled: true, CacheMaxAge: bound.Of(60)},
        "the cache max age is refused while the cache is disabled",
        "Config.CacheMaxAge",
    )
}

func TestFileServer_Head_ReturnsNoBodyAndSetsContentLength(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    statusCode, headers, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodHead, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if 200 != statusCode {
        t.Fatalf("unexpected status")
    }

    if 0 != len(body) {
        t.Fatalf("expected no body for HEAD")
    }

    if "" == headers.Get("Content-Length") {
        t.Fatalf("expected content-length")
    }
}

func TestFileServer_IfModifiedSince_SubSecondModTime_ReturnsNotModified(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 123000000, time.UTC)

    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-Modified-Since", modifiedAt.Truncate(time.Second).Format(http.TimeFormat))

    statusCode, _, _, served := serveTuple(server,
        request,
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if http.StatusNotModified != statusCode {
        t.Fatalf("expected 304")
    }
}

func TestFileServer_IfNoneMatch_ReturnsNotModified(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    firstStatusCode, firstHeaders, _, firstServed := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == firstServed {
        t.Fatalf("expected served")
    }

    if http.StatusOK != firstStatusCode {
        t.Fatalf("unexpected status")
    }

    etag := firstHeaders.Get("ETag")
    if "" == etag {
        t.Fatalf("expected etag")
    }

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-None-Match", etag)

    statusCode, _, _, served := serveTuple(server,
        request,
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if http.StatusNotModified != statusCode {
        t.Fatalf("expected 304")
    }
}

func TestFileServer_StripPrefix_ServesFileWhenPrefixMatches(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "/static/",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if 200 != statusCode {
        t.Fatalf("unexpected status: %d", statusCode)
    }

    if "a" != string(body) {
        t.Fatalf("unexpected body: %s", string(body))
    }
}

func TestFileServer_StripPrefix_RejectsWhenPrefixMismatch(t *testing.T) {
    fs := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "/other/",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected not served when strip prefix mismatches")
    }
}

func TestFileServer_ServesIndexFileForRootPath(t *testing.T) {
    fs := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("hello"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served for root path")
    }

    if 200 != statusCode {
        t.Fatalf("unexpected status: %d", statusCode)
    }

    if "hello" != string(body) {
        t.Fatalf("expected index file content, got: %s", string(body))
    }
}

func TestFileServer_ReturnsNotServedForMissingFile(t *testing.T) {
    fs := fstest.MapFS{}

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fs,
        ),
    )

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/nonexistent.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected not served for missing file")
    }
}

func osWriteFile(path string, data []byte) error {
    return os.WriteFile(path, data, 0o644)
}

func TestFileServer_Embedded_StripPrefixCannotEscapeThePublicDirectory(t *testing.T) {
    fileSystem := fstest.MapFS{
        "public/index.html": &fstest.MapFile{
            Data: []byte("public-index"),
        },
        "secret.txt": &fstest.MapFile{
            Data: []byte("top-secret"),
        },
        "templates/admin.html": &fstest.MapFile{
            Data: []byte("admin-template"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "public",
        "index.html",
        "/static/",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, requestPath := range []string{
        "http://example.com/static/../secret.txt",
        "http://example.com/static/../templates/admin.html",
        "http://example.com/static/./../secret.txt",
    } {
        _, _, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %q not to be served, got body %q", requestPath, string(body))
        }
    }

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/index.html"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || 200 != statusCode || "public-index" != string(body) {
        t.Fatalf("expected the public file to stay reachable, got served=%v status=%d body=%q", served, statusCode, string(body))
    }
}

func TestFileServer_Filesystem_DoesNotResolveAWhitespacePaddedPath(t *testing.T) {
    directory := t.TempDir()

    if writeErr := osWriteFile(directory+"/app.css", []byte("body{}")); nil != writeErr {
        t.Fatalf("write file error: %v", writeErr)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/%20app.css"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected the padded spelling not to be served, got status=%d body=%q", statusCode, string(body))
    }

    _, _, controlBody, controlServed := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/app.css"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == controlServed || "body{}" != string(controlBody) {
        t.Fatalf("expected the exact spelling to stay reachable, got served=%v body=%q", controlServed, string(controlBody))
    }
}

func TestFileServer_Embedded_RefusesANonCanonicalPath(t *testing.T) {
    fileSystem := fstest.MapFS{
        "open/note.txt": &fstest.MapFile{
            Data: []byte("open"),
        },
        "internal/secret.json": &fstest.MapFile{
            Data: []byte("secret"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, requestPath := range []string{
        "http://example.com/open/../internal/secret.json",
        "http://example.com/internal//secret.json",
        "http://example.com/./internal/secret.json",
        "http://example.com/internal/./secret.json",
        "http://example.com/internal/secret.json/",
        "http://example.com//internal/secret.json",
    } {
        _, _, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %q not to be served, got body %q", requestPath, string(body))
        }
    }

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/internal/secret.json"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "secret" != string(body) {
        t.Fatalf("expected the canonical spelling to stay reachable, got served=%v status=%d body=%q", served, statusCode, string(body))
    }
}

func TestFileServer_Filesystem_RefusesANonCanonicalPath(t *testing.T) {
    directory := t.TempDir()

    if makeErr := os.MkdirAll(directory+"/internal", 0o755); nil != makeErr {
        t.Fatalf("make directory error: %v", makeErr)
    }

    if writeErr := osWriteFile(directory+"/internal/secret.json", []byte("secret")); nil != writeErr {
        t.Fatalf("write file error: %v", writeErr)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    for _, requestPath := range []string{
        "http://example.com/open/../internal/secret.json",
        "http://example.com/internal//secret.json",
        "http://example.com/./internal/secret.json",
        "http://example.com/internal/secret.json/",
    } {
        _, _, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %q not to be served, got body %q", requestPath, string(body))
        }
    }

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/internal/secret.json"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "secret" != string(body) {
        t.Fatalf("expected the canonical spelling to stay reachable, got served=%v status=%d body=%q", served, statusCode, string(body))
    }
}

func TestFileServer_StripPrefix_ResolvesTheFileFromTheSpellingTheRouterRoutes(t *testing.T) {
    fileSystem := fstest.MapFS{
        "private/secret.txt":  &fstest.MapFile{Data: []byte("TOP SECRET")},
        "private/secret.txt{": &fstest.MapFile{Data: []byte("TOP SECRET")},
        "caf\u00e9.txt":       &fstest.MapFile{Data: []byte("café")},
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "/static/",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/private%2Fsecret.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected the encoded separator not to reach the file beneath it, got body %q", string(body))
    }

    _, _, body, served = serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/private%2Fsecret.txt{"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected the encoded separator beside a byte the escaped path does not keep not to reach the file beneath it, got body %q", string(body))
    }

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/private/secret.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "TOP SECRET" != string(body) {
        t.Fatalf("expected the plain spelling to stay reachable, got served=%v status=%d body=%q", served, statusCode, string(body))
    }

    statusCode, _, body, served = serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/caf%C3%A9.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "café" != string(body) {
        t.Fatalf("expected a segment that decodes to no separator to resolve by its decoded spelling, got served=%v status=%d body=%q", served, statusCode, string(body))
    }
}

func TestFileServer_StripPrefix_RefusesANonCanonicalPath(t *testing.T) {
    fileSystem := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("index"),
        },
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
        "secret.txt": &fstest.MapFile{
            Data: []byte("secret"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "/static/",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, requestPath := range []string{
        "http://example.com/static//a.txt",
        "http://example.com/static/../secret.txt",
        "http://example.com/static/./a.txt",
        "http://example.com/static/a.txt/",
    } {
        _, _, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %q not to be served, got body %q", requestPath, string(body))
        }
    }

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "a" != string(body) {
        t.Fatalf("expected the canonical spelling to stay reachable, got served=%v status=%d body=%q", served, statusCode, string(body))
    }

    rootStatusCode, _, rootBody, rootServed := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == rootServed || http.StatusOK != rootStatusCode || "index" != string(rootBody) {
        t.Fatalf("expected the mount root to keep answering the index file, got served=%v status=%d body=%q", rootServed, rootStatusCode, string(rootBody))
    }
}

func TestFileServer_ServesTheIndexFileForTheMountRoot(t *testing.T) {
    server := newFoldingRootTestFileServer()

    for _, requestPath := range []string{
        "http://example.com/",
    } {
        statusCode, _, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if false == served || http.StatusOK != statusCode || "index" != string(body) {
            t.Fatalf("expected %q to answer the index file, got served=%v status=%d body=%q", requestPath, served, statusCode, string(body))
        }
    }
}

func TestFileServer_RefusesTheSpellingsThatFoldIntoTheRoot(t *testing.T) {
    server := newFoldingRootTestFileServer()

    for _, requestPath := range []string{
        "http://example.com/.",
        "http://example.com/..",
        "http://example.com//",
        "http://example.com/open/..",
    } {
        _, _, _, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %q to be refused as a non canonical spelling of the mount root", requestPath)
        }
    }
}

func TestFileServer_ServeReaderRefusesTheSpellingsThatFoldIntoTheRoot(t *testing.T) {
    server := newFoldingRootTestFileServer()

    statusCode, _, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/open/.."),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served || 0 != statusCode || nil != bodyReader {
        t.Fatalf("expected the streaming half to refuse the folded spelling, got served=%v status=%d", served, statusCode)
    }
}

func newFoldingRootTestFileServer() *FileServer {
    fileSystem := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("index"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )

    return NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )
}

func TestFileServer_Embedded_RefusesADotPrefixedPathElement(t *testing.T) {
    fileSystem := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("index"),
        },
        ".env": &fstest.MapFile{
            Data: []byte("APP_SECRET=1"),
        },
        ".git/config": &fstest.MapFile{
            Data: []byte("[core]"),
        },
        "assets/.htpasswd": &fstest.MapFile{
            Data: []byte("user:hash"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, requestPath := range []string{
        "http://example.com/.env",
        "http://example.com/.git/config",
        "http://example.com/assets/.htpasswd",
    } {
        _, headers, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %q not to be served, got body %q and cache-control %q", requestPath, string(body), headers.Get("Cache-Control"))
        }
    }

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/index.html"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "index" != string(body) {
        t.Fatalf("expected the published file to stay reachable, got served=%v status=%d body=%q", served, statusCode, string(body))
    }
}

func TestFileServer_Filesystem_RefusesADotPrefixedPathElement(t *testing.T) {
    directory := t.TempDir()

    if writeErr := osWriteFile(directory+"/.env", []byte("APP_SECRET=1")); nil != writeErr {
        t.Fatalf("write file error: %v", writeErr)
    }

    if writeErr := osWriteFile(directory+"/index.html", []byte("index")); nil != writeErr {
        t.Fatalf("write file error: %v", writeErr)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    _, headers, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/.env"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected the dotfile not to be served, got body %q and cache-control %q", string(body), headers.Get("Cache-Control"))
    }

    statusCode, _, controlBody, controlServed := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/index.html"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == controlServed || http.StatusOK != statusCode || "index" != string(controlBody) {
        t.Fatalf("expected the published file to stay reachable, got served=%v status=%d body=%q", controlServed, statusCode, string(controlBody))
    }
}

func TestFileServer_AnswersOnlyRetrievalMethods(t *testing.T) {
    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, method := range []string{
        http.MethodPost,
        http.MethodPut,
        http.MethodPatch,
        http.MethodDelete,
        http.MethodOptions,
    } {
        _, _, body, served := serveTuple(server,
            testhelper.NewHttpTestRequest(method, "http://example.com/a.txt"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == served {
            t.Fatalf("expected %s not to be answered from the public directory, got body %q", method, string(body))
        }

        _, _, bodyReader, readerServed := serveReaderTuple(server,
            testhelper.NewHttpTestRequest(method, "http://example.com/a.txt"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == readerServed {
            if nil != bodyReader {
                _ = bodyReader.Close()
            }

            t.Fatalf("expected %s not to be answered from the public directory by the streaming path", method)
        }
    }

    for _, method := range []string{
        http.MethodGet,
        http.MethodHead,
    } {
        statusCode, _, _, served := serveTuple(server,
            testhelper.NewHttpTestRequest(method, "http://example.com/a.txt"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if false == served || http.StatusOK != statusCode {
            t.Fatalf("expected %s to be answered, got served=%v status=%d", method, served, statusCode)
        }
    }
}

func TestFileServer_IgnoresIfModifiedSinceWhenIfNoneMatchIsPresent(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-None-Match", "\"0-0\"")
    request.HttpRequest().Header.Set("If-Modified-Since", modifiedAt.Format(http.TimeFormat))

    statusCode, _, body, served := serveTuple(server,
        request,
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected served")
    }

    if http.StatusOK != statusCode || "a" != string(body) {
        t.Fatalf("expected the body to be re-sent when the offered entity tag does not match, got status=%d body=%q", statusCode, string(body))
    }
}

func TestFileServer_AcceptsEveryHttpDateFormatForIfModifiedSince(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, layout := range []string{
        http.TimeFormat,
        time.RFC850,
        time.ANSIC,
    } {
        request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
        request.HttpRequest().Header.Set("If-Modified-Since", modifiedAt.Format(layout))

        statusCode, _, _, served := serveTuple(server,
            request,
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if false == served {
            t.Fatalf("expected served")
        }

        if http.StatusNotModified != statusCode {
            t.Fatalf("expected 304 for the date written as %q, got %d", modifiedAt.Format(layout), statusCode)
        }
    }
}

func TestFileServer_ServeReader_LogsTheRefusedResolution(t *testing.T) {
    fileSystem := fstest.MapFS{
        "internal/secret.json": &fstest.MapFile{
            Data: []byte("secret"),
        },
        ".env": &fstest.MapFile{
            Data: []byte("APP_SECRET=1"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    for _, expectation := range []struct {
        requestPath string
        message     string
    }{
        {
            requestPath: "http://example.com/missing.txt",
            message:     "static serve open failed",
        },
        {
            requestPath: "http://example.com/open/../internal/secret.json",
            message:     "static serve non canonical path",
        },
        {
            requestPath: "http://example.com/.env",
            message:     "static serve dot prefixed path element",
        },
    } {
        output := &bytes.Buffer{}

        _, _, bodyReader, served := serveReaderTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, expectation.requestPath),
            ServeOptions{Logger: logging.NewJsonLogger(output, logging.JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug})},
        )

        if true == served {
            if nil != bodyReader {
                _ = bodyReader.Close()
            }

            t.Fatalf("expected %q not to be served", expectation.requestPath)
        }

        if false == strings.Contains(output.String(), expectation.message) {
            t.Fatalf("expected the streaming resolution to log %q for %q, got: %s", expectation.message, expectation.requestPath, output.String())
        }
    }
}
func TestFileServer_ServeReader_CutsTheRequestPathInTheRefusedResolutionRecords(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "index.html", "", false, 0, false),
            "",
            fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("index")}},
        ),
    )

    longSegment := strings.Repeat("a", 4*internal.DiagnosticTextMaxLength)
    for _, requestPath := range []string{
        "http://example.com/open/../" + longSegment,
        "http://example.com/.env" + longSegment,
    } {
        output := &bytes.Buffer{}

        _, _, bodyReader, served := serveReaderTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewJsonLogger(output, logging.JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug})},
        )
        if true == served && nil != bodyReader {
            _ = bodyReader.Close()
        }

        if true == strings.Contains(output.String(), longSegment) {
            t.Fatalf("expected the request path cut in every record for %q, got: %s", requestPath[:40], output.String()[:200])
        }
    }
}

func TestFileServer_ADirectoryUrlTheRouterServesIsAMissLoggedAtDebug(t *testing.T) {
    fileSystem := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("index"),
        },
        "blog/post.html": &fstest.MapFile{
            Data: []byte("post"),
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    for _, minimumLevel := range []loggingcontract.Level{loggingcontract.LevelInfo, loggingcontract.LevelDebug} {
        output := &bytes.Buffer{}

        _, _, bodyReader, served := serveReaderTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/blog/"),
            ServeOptions{Logger: logging.NewJsonLogger(output, logging.JsonLoggerConfig{MinLevel: minimumLevel})},
        )
        if true == served {
            if nil != bodyReader {
                _ = bodyReader.Close()
            }

            t.Fatalf("expected the directory url not to be served")
        }

        if loggingcontract.LevelInfo == minimumLevel && "" != output.String() {
            t.Fatalf("expected no record above Debug for a directory url, got: %s", output.String())
        }

        if loggingcontract.LevelDebug == minimumLevel && false == strings.Contains(output.String(), "static serve directory path") {
            t.Fatalf("expected the directory url logged at Debug, got: %s", output.String())
        }
    }
}

func TestFileServer_Embedded_RetrievesTheAllowedDotPrefixOnly(t *testing.T) {
    fileSystem := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("index"),
        },
        ".well-known/acme-challenge/token": &fstest.MapFile{
            Data: []byte("challenge"),
        },
        ".well-known/.env": &fstest.MapFile{
            Data: []byte("APP_SECRET=1"),
        },
        ".env": &fstest.MapFile{
            Data: []byte("APP_SECRET=1"),
        },
        "assets/.well-known/token": &fstest.MapFile{
            Data: []byte("nested"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        true,
        3600,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/.well-known/acme-challenge/token"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the well-known challenge to be retrievable so certificate renewal keeps working")
    }

    if "challenge" != string(body) {
        t.Fatalf("expected the challenge body, got %q", string(body))
    }

    for _, requestPath := range []string{
        "http://example.com/.env",
        "http://example.com/.well-known/.env",
        "http://example.com/assets/.well-known/token",
    } {
        _, _, refusedBody, refusedServed := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if true == refusedServed {
            t.Fatalf("expected %q not to be served, got body %q", requestPath, string(refusedBody))
        }
    }

    config.AllowedDotPrefixes = []string{}

    clearedServer := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    _, _, _, servedAfterClearing := serveTuple(clearedServer,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/.well-known/acme-challenge/token"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == servedAfterClearing {
        t.Fatalf("expected an empty allowance to refuse every dot-prefixed path")
    }
}

func TestFileServer_Embedded_TheAllowAllEntryServesANestedDotPrefixedPath(t *testing.T) {
    fileSystem := fstest.MapFS{
        "index.html": &fstest.MapFile{
            Data: []byte("index"),
        },
        "assets/.well-known/token": &fstest.MapFile{
            Data: []byte("nested"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        true,
        3600,
        false,
    )
    config.AllowedDotPrefixes = []string{AllowedDotPrefixAll}

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/assets/.well-known/token"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || "nested" != string(body) {
        t.Fatalf("expected the allow-all entry to serve the nested dot-prefixed path, served %v body %q", served, string(body))
    }
}

func TestFileServer_ExcludedPathPrefixIsDeclinedWithoutReadingTheDisk(t *testing.T) {
    directory := t.TempDir()

    if err := osWriteFile(directory+"/index.html", []byte("public")); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    if err := os.MkdirAll(directory+"/private", 0o750); nil != err {
        t.Fatalf("make directory error: %v", err)
    }

    if err := osWriteFile(directory+"/private/report.json", []byte(`{"secret":true}`)); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        false,
        0,
        false,
    )

    config.ExcludedPaths = []string{"/private"}

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/private/report.json"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected the excluded prefix to be declined so the rest of the chain answers, got body %q", string(body))
    }

    statusCode, _, publicBody, publicServed := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/index.html"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == publicServed {
        t.Fatalf("expected a path outside the exclusion to keep being served")
    }

    if 200 != statusCode {
        t.Fatalf("expected status 200, got %d", statusCode)
    }

    if "public" != string(publicBody) {
        t.Fatalf("expected the public body, got %q", string(publicBody))
    }
}

func TestFileServer_ExcludedPathPrefixIsDeclinedByTheStreamingResolution(t *testing.T) {
    directory := t.TempDir()

    if err := os.MkdirAll(directory+"/private", 0o750); nil != err {
        t.Fatalf("make directory error: %v", err)
    }

    if err := osWriteFile(directory+"/private/report.json", []byte(`{"secret":true}`)); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    if err := osWriteFile(directory+"/open.json", []byte(`{"secret":false}`)); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        false,
        0,
        false,
    )

    config.ExcludedPaths = []string{"/private"}

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    _, _, reader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/private/report.json"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        _ = reader.Close()

        t.Fatalf("expected the streaming resolution to decline the excluded prefix as well")
    }

    _, _, openReader, openServed := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/open.json"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == openServed {
        t.Fatalf("expected a path outside the exclusion to keep being streamed")
    }

    _ = openReader.Close()
}

func TestFileServer_ExcludedPathPrefixIsComparedBeforeTheStripPrefixIsRemoved(t *testing.T) {
    directory := t.TempDir()

    if err := os.MkdirAll(directory+"/private", 0o750); nil != err {
        t.Fatalf("make directory error: %v", err)
    }

    if err := osWriteFile(directory+"/private/report.json", []byte(`{"secret":true}`)); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "/static",
        false,
        0,
        false,
    )

    config.ExcludedPaths = []string{"/static/private"}

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/private/report.json"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected the mounted exclusion to be declined, got body %q", string(body))
    }
}

func TestFileServer_ExcludedPathListDefaultsToExcludingNothing(t *testing.T) {
    directory := t.TempDir()

    if err := osWriteFile(directory+"/index.html", []byte("public")); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeFilesystem,
                directory,
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            nil,
        ),
    )

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/index.html"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the default configuration to exclude nothing")
    }
}

type refusingFileSystem struct {
    openErr error
}

func (instance *refusingFileSystem) Open(name string) (fs.File, error) {
    return nil, instance.openErr
}

type levelRecordingLogger struct {
    loggingcontract.Logger
    warningMessages []string
    warningContexts []exceptioncontract.Context
    debugMessages   []string
    infoMessages    []string
}

func (instance *levelRecordingLogger) Warning(message string, context exceptioncontract.Context) {
    instance.warningMessages = append(instance.warningMessages, message)
    instance.warningContexts = append(instance.warningContexts, context)
}

func (instance *levelRecordingLogger) Debug(message string, context exceptioncontract.Context) {
    instance.debugMessages = append(instance.debugMessages, message)
}

func newRefusingFileServer(openErr error) *FileServer {
    return &FileServer{
        config: resolveFileServerConfig(
            newTestConfig(
                ModeFilesystem,
                "/does-not-matter",
                "index.html",
                "",
                false,
                0,
                false,
            ),
        ),
        fileSystem: &refusingFileSystem{openErr: openErr},
    }
}

func TestFileServer_ARefusalRecordBoundsTheRequestPath(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := newRefusingFileServer(fs.ErrPermission)
    longName := strings.Repeat("a", 8000)

    _, _, _, _, _ = server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"+longName+".css"),
        logger,
    )

    if 0 == len(logger.warningContexts) {
        t.Fatal("expected the refusal recorded")
    }

    for _, context := range logger.warningContexts {
        for _, field := range []string{"path", "relativePath"} {
            if value, present := context[field].(string); true == present && 1024 < len(value) {
                t.Fatalf("expected %s bounded, got %d bytes", field, len(value))
            }
        }
    }
}

func TestFileServer_AnEscapeRefusalIsRecordedAtWarningRatherThanDebug(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := newRefusingFileServer(fs.ErrPermission)

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/app.css"),
        logger,
    )

    if true == served {
        t.Fatal("expected the refused path not to be served")
    }

    if 1 != len(logger.warningMessages) {
        t.Fatalf("expected the escape refusal to be recorded at warning, got warnings=%v debug=%v", logger.warningMessages, logger.debugMessages)
    }

    if false == strings.Contains(logger.warningMessages[0], "outside the served directory") {
        t.Fatalf("expected the warning to name what was refused, got %q", logger.warningMessages[0])
    }
}

func TestFileServer_AnOrdinaryMissStaysAtDebug(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := newRefusingFileServer(fs.ErrNotExist)

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/app.css"),
        logger,
    )

    if true == served {
        t.Fatal("expected the missing path not to be served")
    }

    if 0 != len(logger.warningMessages) {
        t.Fatalf("expected no warning for an ordinary miss, got %v", logger.warningMessages)
    }

    missRecorded := false
    for _, message := range logger.debugMessages {
        if true == strings.Contains(message, "static serve open failed") {
            missRecorded = true
        }
    }

    if false == missRecorded {
        t.Fatalf("expected the miss to be recorded at debug, got %v", logger.debugMessages)
    }
}

func TestFileServer_RootDoesNotServeAnExcludedIndexFile(t *testing.T) {
    fs := fstest.MapFS{
        "index.html": &fstest.MapFile{Data: []byte("index")},
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )
    config.ExcludedPaths = []string{"/index.html"}

    server := NewFileServer(newTestSource(config, "", fs))

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )
    if true == served {
        t.Fatalf("expected the root not to serve an index file the exclusion list names")
    }

    _, _, _, _, servedStreaming := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"),
        logging.NewNopLogger(),
    )
    if true == servedStreaming {
        t.Fatalf("expected the streaming root not to serve an index file the exclusion list names")
    }
}

func TestFileServer_RootStillServesTheIndexFileWhenNotExcluded(t *testing.T) {
    fs := fstest.MapFS{
        "index.html": &fstest.MapFile{Data: []byte("index")},
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )
    config.ExcludedPaths = []string{"/admin/"}

    server := NewFileServer(newTestSource(config, "", fs))

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )
    if false == served {
        t.Fatalf("expected the root to keep serving an index file the exclusion list does not name")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200 for the root index, got %d", statusCode)
    }

    if "index" != string(body) {
        t.Fatalf("expected the index body, got %q", string(body))
    }
}

type trackingFileSystem struct {
    inner       fs.FS
    closedCount int
}

func (instance *trackingFileSystem) Open(name string) (fs.File, error) {
    file, err := instance.inner.Open(name)
    if nil != err {
        return nil, err
    }

    return &trackingFile{File: file, fileSystem: instance}, nil
}

type trackingFile struct {
    fs.File
    fileSystem *trackingFileSystem
}

func (instance *trackingFile) Close() error {
    instance.fileSystem.closedCount++

    return instance.File.Close()
}

type statFailingFileSystem struct {
    statErr     error
    closedCount int
}

func (instance *statFailingFileSystem) Open(name string) (fs.File, error) {
    return &statFailingFile{fileSystem: instance}, nil
}

type statFailingFile struct {
    fileSystem *statFailingFileSystem
}

func (instance *statFailingFile) Stat() (fs.FileInfo, error) {
    return nil, instance.fileSystem.statErr
}

func (instance *statFailingFile) Read(buffer []byte) (int, error) {
    return 0, io.EOF
}

func (instance *statFailingFile) Close() error {
    instance.fileSystem.closedCount++

    return nil
}

type readFailingFileSystem struct {
    readErr error
}

func (instance *readFailingFileSystem) Open(name string) (fs.File, error) {
    return &readFailingFile{readErr: instance.readErr}, nil
}

type readFailingFile struct {
    readErr error
}

func (instance *readFailingFile) Stat() (fs.FileInfo, error) {
    return &readFailingFileInfo{}, nil
}

func (instance *readFailingFile) Read(buffer []byte) (int, error) {
    return 0, instance.readErr
}

func (instance *readFailingFile) Close() error {
    return nil
}

type readFailingFileInfo struct{}

func (instance *readFailingFileInfo) Name() string { return "a.txt" }

func (instance *readFailingFileInfo) Size() int64 { return 5 }

func (instance *readFailingFileInfo) Mode() fs.FileMode { return 0o644 }

func (instance *readFailingFileInfo) ModTime() time.Time { return time.Unix(0, 0).UTC() }

func (instance *readFailingFileInfo) IsDir() bool { return false }

func (instance *readFailingFileInfo) Sys() any { return nil }

func TestNewFileServer_AnUnnamedPublicDirectoryDefaultsToPublic(t *testing.T) {
    directory := t.TempDir()

    makeDirErr := os.MkdirAll(filepath.Join(directory, "public"), 0o755)
    if nil != makeDirErr {
        t.Fatalf("make directory error: %v", makeDirErr)
    }

    writeErr := osWriteFile(filepath.Join(directory, "public", "a.txt"), []byte("a"))
    if nil != writeErr {
        t.Fatalf("write file error: %v", writeErr)
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeFilesystem,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            directory,
            nil,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected an unnamed public directory to resolve to \"public\"")
    }

    if "a" != string(body) {
        t.Fatalf("expected the body out of the default public directory, got %q", string(body))
    }
}

func TestNewFileServer_AnUnnamedRootAnchorsARelativePublicDirectoryWhereTheProcessRuns(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeFilesystem,
                "assets",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            nil,
        ),
    )

    directoryFileSystem, ok := server.fileSystem.(*dirFileSystem)
    if false == ok {
        t.Fatalf("expected the filesystem mode to build a directory filesystem, got %T", server.fileSystem)
    }

    if "assets" != directoryFileSystem.basePath {
        t.Fatalf("expected an unnamed root to anchor the relative public directory where the process runs, got %q", directoryFileSystem.basePath)
    }

    anchored := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeFilesystem,
                "assets",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "/srv/application",
            nil,
        ),
    )

    anchoredFileSystem, ok := anchored.fileSystem.(*dirFileSystem)
    if false == ok {
        t.Fatalf("expected the filesystem mode to build a directory filesystem, got %T", anchored.fileSystem)
    }

    if filepath.Join("/srv/application", "assets") != anchoredFileSystem.basePath {
        t.Fatalf("expected a named root to anchor the relative public directory, got %q", anchoredFileSystem.basePath)
    }
}

func TestNewFileServer_ANilFileSystemIsRefused(t *testing.T) {
    assertRefusedNamingField(
        t,
        Config{Mode: ModeEmbedded, IndexFile: "index.html"},
        "file system may not be nil for the file server",
        "Config.FileSystem",
    )
}

func TestFileServer_ServeReader_ANilRequestIsRefusedAndRecorded(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{},
        ),
    )

    statusCode, headers, bodyReader, served := serveReaderTuple(server, nil, ServeOptions{Logger: logger})

    if true == served {
        t.Fatalf("expected a nil request not to be served")
    }

    if 0 != statusCode || nil != headers || nil != bodyReader {
        t.Fatalf("expected an empty refusal, got status=%d headers=%v reader=%v", statusCode, headers, bodyReader)
    }

    if 1 != len(logger.warningMessages) || false == strings.Contains(logger.warningMessages[0], "static serve reader skipped because request is nil") {
        t.Fatalf("expected the streaming door to record the nil request, got %v", logger.warningMessages)
    }
}

func TestFileServer_Serve_ANilRequestIsRefusedAndRecorded(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{},
        ),
    )

    statusCode, headers, body, served := serveTuple(server, nil, ServeOptions{Logger: logger})

    if true == served {
        t.Fatalf("expected a nil request not to be served")
    }

    if 0 != statusCode || nil != headers || nil != body {
        t.Fatalf("expected an empty refusal, got status=%d headers=%v body=%v", statusCode, headers, body)
    }

    if 1 != len(logger.warningMessages) || false == strings.Contains(logger.warningMessages[0], "static serve skipped because request is nil") {
        t.Fatalf("expected the buffered door to record the nil request, got %v", logger.warningMessages)
    }
}

func TestFileServer_TheResolutionRefusesANilRequestWithoutRecordingItTwice(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{},
        ),
    )

    statusCode, headers, file, fileInfo, served := server.serveForStreaming(nil, logger)

    if true == served {
        t.Fatalf("expected a nil request not to be resolved")
    }

    if 0 != statusCode || nil != headers || nil != file || nil != fileInfo {
        t.Fatalf("expected an empty refusal, got status=%d headers=%v file=%v info=%v", statusCode, headers, file, fileInfo)
    }

    if 0 != len(logger.warningMessages) || 0 != len(logger.debugMessages) {
        t.Fatalf("expected the resolution to leave the record to the door above it, got warnings=%v debug=%v", logger.warningMessages, logger.debugMessages)
    }
}

func TestFileServer_ServeReader_HeadAnswersTheLengthWithoutABodyAndClosesTheFile(t *testing.T) {
    fileSystem := &trackingFileSystem{
        inner: fstest.MapFS{
            "a.txt": &fstest.MapFile{
                Data: []byte("hello"),
            },
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    statusCode, headers, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodHead, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the head request to be answered")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200 for a head request, got %d", statusCode)
    }

    if nil != bodyReader {
        t.Fatalf("expected no body for a head request")
    }

    if "5" != headers.Get("Content-Length") {
        t.Fatalf("expected the length of the file it did not send, got %q", headers.Get("Content-Length"))
    }

    if 1 != fileSystem.closedCount {
        t.Fatalf("expected the head answer to close the file it opened, closed %d", fileSystem.closedCount)
    }
}

func TestFileServer_ServeReader_ANotModifiedAnswerCarriesNoBody(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := &trackingFileSystem{
        inner: fstest.MapFS{
            "a.txt": &fstest.MapFile{
                Data:    []byte("a"),
                ModTime: modifiedAt,
            },
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                true,
                3600,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    etag := generateEtag(&staticEtagFileInfo{size: 1, modTime: modifiedAt}, false)

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-None-Match", etag)

    statusCode, headers, bodyReader, served := serveReaderTuple(server, request, ServeOptions{Logger: logging.NewNopLogger()})

    if false == served {
        t.Fatalf("expected the conditional request to be answered")
    }

    if http.StatusNotModified != statusCode {
        t.Fatalf("expected 304, got %d", statusCode)
    }

    if nil != bodyReader {
        t.Fatalf("expected no body with a 304")
    }

    if etag != headers.Get("ETag") {
        t.Fatalf("expected the 304 to carry the tag it matched, got %q", headers.Get("ETag"))
    }

    if 1 != fileSystem.closedCount {
        t.Fatalf("expected the 304 to close the file it opened, closed %d", fileSystem.closedCount)
    }
}

func TestFileServer_TheResolutionAlwaysHandsBackAHeaderMap(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                true,
                3600,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    etag := generateEtag(&staticEtagFileInfo{size: 1, modTime: modifiedAt}, false)

    conditional := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    conditional.HttpRequest().Header.Set("If-None-Match", etag)

    for _, probe := range []struct {
        name    string
        request httpcontract.Request
    }{
        {name: "retrieval", request: testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")},
        {name: "conditional", request: conditional},
    } {
        statusCode, headers, file, _, served := server.serveForStreaming(probe.request, logging.NewNopLogger())

        if false == served {
            t.Fatalf("expected the %s probe to resolve", probe.name)
        }

        if nil != file {
            _ = file.Close()
        }

        if nil == headers {
            t.Fatalf("expected the %s probe to carry a header map, status %d", probe.name, statusCode)
        }
    }
}

var _ io.ReadCloser = fs.File(nil)

func TestFileServer_ServeReader_EveryResolvedFileIsAReadCloser(t *testing.T) {
    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    _, _, file, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        logging.NewNopLogger(),
    )

    if false == served {
        t.Fatalf("expected the file to resolve")
    }

    readCloser, ok := file.(io.ReadCloser)
    if false == ok {
        t.Fatalf("expected every resolved file to be a read closer, got %T", file)
    }

    _ = readCloser.Close()
}

func TestFileServer_TheFoldingSpellingsCleanToTheRootRatherThanARelativeName(t *testing.T) {
    for _, spelling := range []string{"/", "//", "/.", "/..", "/./", "/../..", "/a/..", "///.//.."} {
        cleaned := path.Clean(spelling)

        if "." == cleaned || "" == cleaned {
            t.Fatalf("expected %q to fold onto an absolute path, got %q", spelling, cleaned)
        }

        if false == strings.HasPrefix(cleaned, "/") {
            t.Fatalf("expected %q to stay absolute, got %q", spelling, cleaned)
        }
    }
}

func TestFileServer_Serve_AnIndexFileThatLeavesThePublicDirectoryIsRefused(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "../secret",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{},
        ),
    )

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"),
        ServeOptions{Logger: logger},
    )

    if true == served {
        t.Fatalf("expected an index file that leaves the public directory to be refused")
    }

    if false == recordedContains(logger.warningMessages, "static serve invalid relative path") {
        t.Fatalf("expected the refusal to be recorded, got %v", logger.warningMessages)
    }
}

func TestFileServer_ServeReader_AnIndexFileThatLeavesThePublicDirectoryIsRefused(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "../secret",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{},
        ),
    )

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/"),
        logger,
    )

    if true == served {
        t.Fatalf("expected an index file that leaves the public directory to be refused")
    }

    if false == recordedContains(logger.warningMessages, "static serve invalid relative path") {
        t.Fatalf("expected the refusal to be recorded, got %v", logger.warningMessages)
    }
}

func TestFileServer_Serve_AFileThatCannotBeDescribedIsNotServed(t *testing.T) {
    fileSystem := &statFailingFileSystem{statErr: errors.New("stat refused")}

    server := &FileServer{
        config: resolveFileServerConfig(newTestConfig(
            ModeEmbedded,
            "",
            "index.html",
            "",
            false,
            0,
            false,
        )),
        fileSystem: fileSystem,
    }

    statusCode, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected a file that cannot be described not to be served, got status %d", statusCode)
    }
}

func TestFileServer_ServeReader_AFileThatCannotBeDescribedIsNotServedAndIsClosed(t *testing.T) {
    fileSystem := &statFailingFileSystem{statErr: errors.New("stat refused")}

    server := &FileServer{
        config: resolveFileServerConfig(newTestConfig(
            ModeEmbedded,
            "",
            "index.html",
            "",
            false,
            0,
            false,
        )),
        fileSystem: fileSystem,
    }

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        logging.NewNopLogger(),
    )

    if true == served {
        t.Fatalf("expected a file that cannot be described not to be served")
    }

    if 1 != fileSystem.closedCount {
        t.Fatalf("expected the refusal to close the file it opened, closed %d", fileSystem.closedCount)
    }
}

func TestFileServer_Serve_ADirectoryIsNotServed(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{
                "assets/a.txt": &fstest.MapFile{
                    Data: []byte("a"),
                },
            },
        ),
    )

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/assets"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatalf("expected a directory not to be served")
    }
}

func TestFileServer_ServeReader_ADirectoryIsNotServedAndIsClosed(t *testing.T) {
    fileSystem := &trackingFileSystem{
        inner: fstest.MapFS{
            "assets/a.txt": &fstest.MapFile{
                Data: []byte("a"),
            },
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/assets"),
        logging.NewNopLogger(),
    )

    if true == served {
        t.Fatalf("expected a directory not to be served")
    }

    if 1 != fileSystem.closedCount {
        t.Fatalf("expected the refusal to close the directory it opened, closed %d", fileSystem.closedCount)
    }
}

func TestFileServer_Serve_AFileThatCannotBeReadAnswersInternalServerError(t *testing.T) {
    server := &FileServer{
        config: resolveFileServerConfig(newTestConfig(
            ModeEmbedded,
            "",
            "index.html",
            "",
            false,
            0,
            false,
        )),
        fileSystem: &readFailingFileSystem{readErr: errors.New("read refused")},
    }

    statusCode, headers, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected a read failure to be claimed rather than declined")
    }

    if http.StatusInternalServerError != statusCode {
        t.Fatalf("expected 500 for a file that cannot be read, got %d", statusCode)
    }

    if nil != headers || nil != body {
        t.Fatalf("expected the failed read to carry neither headers nor body, got headers=%v body=%v", headers, body)
    }
}

func TestFileServer_ServeReader_StripPrefixServesTheFileBeneathTheMount(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "/static/",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{
                "a.txt": &fstest.MapFile{
                    Data: []byte("a"),
                },
            },
        ),
    )

    statusCode, _, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the file beneath the mount to be served")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200, got %d", statusCode)
    }

    content, readErr := io.ReadAll(bodyReader)
    if nil != readErr {
        t.Fatalf("read error: %v", readErr)
    }

    _ = bodyReader.Close()

    if "a" != string(content) {
        t.Fatalf("expected the body beneath the mount, got %q", string(content))
    }
}

func TestFileServer_ServeReader_TheMountPointAloneResolvesToTheIndexFile(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "/static/",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{
                "index.html": &fstest.MapFile{
                    Data: []byte("index"),
                },
            },
        ),
    )

    statusCode, _, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the mount point alone to answer the index file")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200, got %d", statusCode)
    }

    content, readErr := io.ReadAll(bodyReader)
    if nil != readErr {
        t.Fatalf("read error: %v", readErr)
    }

    _ = bodyReader.Close()

    if "index" != string(content) {
        t.Fatalf("expected the index body, got %q", string(content))
    }
}

func TestFileServer_ServeReader_APathOutsideTheMountIsDeclined(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "/static/",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{
                "a.txt": &fstest.MapFile{
                    Data: []byte("a"),
                },
            },
        ),
    )

    _, _, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/elsewhere/a.txt"),
        ServeOptions{Logger: logger},
    )

    if true == served {
        if nil != bodyReader {
            _ = bodyReader.Close()
        }

        t.Fatalf("expected a path outside the mount to be declined")
    }

    if 0 != len(logger.warningMessages) {
        t.Fatalf("expected the mount to decline the path before the canonical check refused it, got %v", logger.warningMessages)
    }
}

func TestFileServer_ServeReader_AMountWithoutATrailingSlashDoesNotMatchALongerSegment(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "/static",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{
                "ky/a.txt": &fstest.MapFile{
                    Data: []byte("a"),
                },
            },
        ),
    )

    _, _, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/staticky/a.txt"),
        ServeOptions{Logger: logger},
    )

    if true == served {
        if nil != bodyReader {
            _ = bodyReader.Close()
        }

        t.Fatalf("expected a longer segment not to be absorbed by the mount")
    }

    if 0 != len(logger.warningMessages) || false == recordedContains(logger.debugMessages, "static serve strip prefix mismatch") {
        t.Fatalf("expected the longer segment recorded as a strip prefix mismatch at debug, got %v and %v", logger.debugMessages, logger.warningMessages)
    }
}

func TestFileServer_ServeReader_TheEmbeddedPublicDirectoryIsJoinedOntoThePath(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "public",
                "index.html",
                "",
                false,
                0,
                false,
            ),
            "",
            fstest.MapFS{
                "public/a.txt": &fstest.MapFile{
                    Data: []byte("a"),
                },
            },
        ),
    )

    statusCode, _, bodyReader, served := serveReaderTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the embedded public directory to be joined onto the path")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200, got %d", statusCode)
    }

    content, readErr := io.ReadAll(bodyReader)
    if nil != readErr {
        t.Fatalf("read error: %v", readErr)
    }

    _ = bodyReader.Close()

    if "a" != string(content) {
        t.Fatalf("expected the body out of the embedded public directory, got %q", string(content))
    }
}

func TestFileServer_ServeReader_ACachedAnswerCarriesTheTagTheDateAndTheCacheControl(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                true,
                600,
                false,
            ),
            "",
            fstest.MapFS{
                "a.txt": &fstest.MapFile{
                    Data:    []byte("a"),
                    ModTime: modifiedAt,
                },
            },
        ),
    )

    statusCode, headers, file, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        logging.NewNopLogger(),
    )

    if false == served {
        t.Fatalf("expected the file to resolve")
    }

    if nil != file {
        _ = file.Close()
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200, got %d", statusCode)
    }

    expectedEtag := generateEtag(&staticEtagFileInfo{size: 1, modTime: modifiedAt}, false)
    if expectedEtag != headers.Get("ETag") {
        t.Fatalf("expected the entity tag %q, got %q", expectedEtag, headers.Get("ETag"))
    }

    if modifiedAt.Format(http.TimeFormat) != headers.Get("Last-Modified") {
        t.Fatalf("expected the modification date, got %q", headers.Get("Last-Modified"))
    }

    if "public, max-age=600" != headers.Get("Cache-Control") {
        t.Fatalf("expected the configured cache control, got %q", headers.Get("Cache-Control"))
    }
}

func TestFileServer_ServeReader_AMatchingTagAnswersNotModifiedAndClosesTheFile(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := &trackingFileSystem{
        inner: fstest.MapFS{
            "a.txt": &fstest.MapFile{
                Data:    []byte("a"),
                ModTime: modifiedAt,
            },
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                true,
                600,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-None-Match", generateEtag(&staticEtagFileInfo{size: 1, modTime: modifiedAt}, false))

    statusCode, _, file, _, served := server.serveForStreaming(request, logging.NewNopLogger())

    if false == served {
        t.Fatalf("expected the conditional request to be answered")
    }

    if http.StatusNotModified != statusCode {
        t.Fatalf("expected 304, got %d", statusCode)
    }

    if nil != file {
        _ = file.Close()

        t.Fatalf("expected a 304 to hand back no file")
    }

    if 1 != fileSystem.closedCount {
        t.Fatalf("expected the 304 to close the file it opened, closed %d", fileSystem.closedCount)
    }
}

func TestFileServer_ServeReader_AnUnchangedDateAnswersNotModifiedAndClosesTheFile(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := &trackingFileSystem{
        inner: fstest.MapFS{
            "a.txt": &fstest.MapFile{
                Data:    []byte("a"),
                ModTime: modifiedAt,
            },
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                true,
                600,
                false,
            ),
            "",
            fileSystem,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-Modified-Since", modifiedAt.Format(http.TimeFormat))

    statusCode, _, file, _, served := server.serveForStreaming(request, logging.NewNopLogger())

    if false == served {
        t.Fatalf("expected the conditional request to be answered")
    }

    if http.StatusNotModified != statusCode {
        t.Fatalf("expected 304, got %d", statusCode)
    }

    if nil != file {
        _ = file.Close()

        t.Fatalf("expected a 304 to hand back no file")
    }

    if 1 != fileSystem.closedCount {
        t.Fatalf("expected the 304 to close the file it opened, closed %d", fileSystem.closedCount)
    }
}

func TestFileServer_ServeReader_TheDateIsIgnoredWhenATagWasOffered(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    server := NewFileServer(
        newTestSource(
            newTestConfig(
                ModeEmbedded,
                "",
                "index.html",
                "",
                true,
                600,
                false,
            ),
            "",
            fstest.MapFS{
                "a.txt": &fstest.MapFile{
                    Data:    []byte("a"),
                    ModTime: modifiedAt,
                },
            },
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-None-Match", "\"an-older-deployment\"")
    request.HttpRequest().Header.Set("If-Modified-Since", modifiedAt.Format(http.TimeFormat))

    statusCode, _, file, _, served := server.serveForStreaming(request, logging.NewNopLogger())

    if false == served {
        t.Fatalf("expected the request to be answered")
    }

    if nil != file {
        _ = file.Close()
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected the whole body for a tag that does not match, got %d", statusCode)
    }
}

func TestFileServer_TheBufferedAndStreamingResolutionsAgreeOnEveryRefusal(t *testing.T) {
    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
        "internal/secret.json": &fstest.MapFile{
            Data: []byte("secret"),
        },
        ".env": &fstest.MapFile{
            Data: []byte("APP_SECRET=1"),
        },
        "excluded/a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
        "assets/a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "",
        false,
        0,
        false,
    )
    config.ExcludedPaths = []string{"/excluded/"}

    server := NewFileServer(newTestSource(config, "", fileSystem))

    for _, probe := range []struct {
        name        string
        method      string
        requestPath string
        served      bool
    }{
        {name: "an ordinary asset", method: http.MethodGet, requestPath: "/a.txt", served: true},
        {name: "a path that is not canonical", method: http.MethodGet, requestPath: "/open/../internal/secret.json", served: false},
        {name: "a dot prefixed element", method: http.MethodGet, requestPath: "/.env", served: false},
        {name: "an excluded prefix", method: http.MethodGet, requestPath: "/excluded/a.txt", served: false},
        {name: "a method that is not a retrieval", method: http.MethodPost, requestPath: "/a.txt", served: false},
        {name: "a directory", method: http.MethodGet, requestPath: "/assets", served: false},
        {name: "a name that is not there", method: http.MethodGet, requestPath: "/absent.txt", served: false},
    } {
        _, _, _, bufferedServed := serveTuple(server,
            testhelper.NewHttpTestRequest(probe.method, "http://example.com"+probe.requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        _, _, file, _, streamingServed := server.serveForStreaming(
            testhelper.NewHttpTestRequest(probe.method, "http://example.com"+probe.requestPath),
            logging.NewNopLogger(),
        )

        if nil != file {
            _ = file.Close()
        }

        if probe.served != bufferedServed {
            t.Fatalf("expected the buffered resolution to answer served=%v for %s, got %v", probe.served, probe.name, bufferedServed)
        }

        if bufferedServed != streamingServed {
            t.Fatalf("the two resolutions disagree on %s: buffered=%v streaming=%v", probe.name, bufferedServed, streamingServed)
        }
    }
}

func recordedContains(messages []string, expected string) bool {
    for _, message := range messages {
        if true == strings.Contains(message, expected) {
            return true
        }
    }

    return false
}

func TestNewFileServer_CopiesBothListsOfTheConfiguration(t *testing.T) {
    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
        ".well-known/b.txt": &fstest.MapFile{
            Data: []byte("b"),
        },
    }

    allowedDotPrefixList := []string{".well-known"}
    excludedPathList := []string{"/internal"}

    server := NewFileServer(
        Config{
            Mode:               ModeEmbedded,
            FileSystem:         fileSystem,
            AllowedDotPrefixes: allowedDotPrefixList,
            ExcludedPaths:      excludedPathList,
        },
    )

    allowedDotPrefixList[0] = ".env"
    excludedPathList[0] = "/"

    for _, requestPath := range []string{"/a.txt", "/.well-known/b.txt"} {
        _, _, _, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com"+requestPath),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        if false == served {
            t.Fatalf("expected %s served under the construction-time lists, a mutation of the caller's slices reached the server", requestPath)
        }
    }
}

func (instance *levelRecordingLogger) Info(message string, context exceptioncontract.Context) {
    instance.infoMessages = append(instance.infoMessages, message)
}

func TestFileServer_ANonRetrievalMethodIsRecordedAtDebugOnTheStreamingHalf(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := newRefusingFileServer(fs.ErrNotExist)

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodPost, "http://example.com/app.css"),
        logger,
    )

    if true == served {
        t.Fatal("expected the non-retrieval method not to be served")
    }

    if 0 != len(logger.infoMessages) {
        t.Fatalf("expected no info record for the ordinary exit, got %v", logger.infoMessages)
    }

    if 1 != len(logger.debugMessages) || "static serve method not eligible" != logger.debugMessages[0] {
        t.Fatalf("expected the debug record naming the exit, got %v", logger.debugMessages)
    }
}

func TestFileServer_ANonRetrievalMethodIsRecordedAtDebugOnTheBufferedHalf(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := newRefusingFileServer(fs.ErrNotExist)

    _, _, _, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodPost, "http://example.com/app.css"),
        ServeOptions{Logger: logger},
    )

    if true == served {
        t.Fatal("expected the non-retrieval method not to be served")
    }

    if 0 != len(logger.infoMessages) {
        t.Fatalf("expected no info record for the ordinary exit, got %v", logger.infoMessages)
    }

    if 1 != len(logger.debugMessages) || "static serve method not eligible" != logger.debugMessages[0] {
        t.Fatalf("expected the debug record naming the exit, got %v", logger.debugMessages)
    }
}

func TestFileServer_AStripPrefixMismatchIsRecordedAtDebug(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := &FileServer{
        config: resolveFileServerConfig(newTestConfig(
            ModeFilesystem,
            "/does-not-matter",
            "index.html",
            "/assets",
            false,
            0,
            false,
        )),
        fileSystem: &refusingFileSystem{openErr: fs.ErrNotExist},
    }

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/api/orders"),
        logger,
    )

    if true == served {
        t.Fatal("expected the out-of-prefix path not to be served")
    }

    if 0 != len(logger.infoMessages) {
        t.Fatalf("expected no info record for the ordinary exit, got %v", logger.infoMessages)
    }

    if 1 != len(logger.debugMessages) || "static serve strip prefix mismatch" != logger.debugMessages[0] {
        t.Fatalf("expected the debug record naming the exit, got %v", logger.debugMessages)
    }
}

func TestNewFileServer_TheZeroConfigServesPublicUnderTheWorkingDirectory(t *testing.T) {
    server := NewFileServer(Config{})

    if ModeFilesystem != server.config.mode || "index.html" != server.config.indexFile || true != server.config.enableCache || 3600 != server.config.cacheMaxAge {
        t.Fatalf("unexpected zero-value reading: %+v", *server.config)
    }

    if 1 != len(server.config.allowedDotPrefixList) || DefaultAllowedDotPrefix != server.config.allowedDotPrefixList[0] || 0 != len(server.config.excludedPathList) {
        t.Fatalf("unexpected zero-value lists: %v %v", server.config.allowedDotPrefixList, server.config.excludedPathList)
    }

    directoryFileSystem, isDirectory := server.fileSystem.(*dirFileSystem)
    if false == isDirectory || filepath.Join(".", "public") != directoryFileSystem.basePath {
        t.Fatalf("expected the filesystem to be ./public, got %#v", server.fileSystem)
    }
}

func TestFileServer_AnUndatedFileEmitsNoLastModifiedAndAnswersNoConditional304(t *testing.T) {
    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "", "", true, 3600, false),
            "",
            fileSystem,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT")

    statusCode, headers, body, served := serveTuple(server, request, ServeOptions{Logger: logging.NewNopLogger()})

    if false == served {
        t.Fatalf("expected the asset to be served")
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200 for a client holding nothing, got %d", statusCode)
    }

    if "a" != string(body) {
        t.Fatalf("expected the body to be served, got %q", body)
    }

    if "" != headers.Get("Last-Modified") {
        t.Fatalf("expected no Last-Modified for an undated file, got %q", headers.Get("Last-Modified"))
    }

    if "" == headers.Get("ETag") {
        t.Fatalf("expected the entity tag to remain the validator for an undated file")
    }
}

func TestFileServer_ServeReader_AnUndatedFileEmitsNoLastModifiedAndAnswersNoConditional304(t *testing.T) {
    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data: []byte("a"),
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "", "", true, 3600, false),
            "",
            fileSystem,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT")

    statusCode, headers, bodyReader, served := serveReaderTuple(server, request, ServeOptions{Logger: logging.NewNopLogger()})

    if false == served {
        t.Fatalf("expected the asset to be served")
    }

    if nil != bodyReader {
        defer bodyReader.Close()
    }

    if http.StatusOK != statusCode {
        t.Fatalf("expected 200 for a client holding nothing, got %d", statusCode)
    }

    if "" != headers.Get("Last-Modified") {
        t.Fatalf("expected no Last-Modified for an undated file, got %q", headers.Get("Last-Modified"))
    }
}

func TestFileServer_ADatedFileKeepsItsLastModifiedAndItsConditional304(t *testing.T) {
    modifiedAt := time.Date(2026, 1, 3, 12, 34, 56, 0, time.UTC)

    fileSystem := fstest.MapFS{
        "a.txt": &fstest.MapFile{
            Data:    []byte("a"),
            ModTime: modifiedAt,
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "", "", true, 3600, false),
            "",
            fileSystem,
        ),
    )

    request := testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt")
    request.HttpRequest().Header.Set("If-Modified-Since", modifiedAt.Format(http.TimeFormat))

    statusCode, headers, _, served := serveTuple(server, request, ServeOptions{Logger: logging.NewNopLogger()})

    if false == served {
        t.Fatalf("expected the asset to be served")
    }

    if http.StatusNotModified != statusCode {
        t.Fatalf("expected 304 for a dated file the client already holds, got %d", statusCode)
    }

    if "" == headers.Get("Last-Modified") {
        t.Fatalf("expected a dated file to keep its Last-Modified")
    }
}

func TestNewFileServer_RefusesAPublicDirectoryTheEmbeddedFileSystemDoesNotHold(t *testing.T) {
    fileSystem := fstest.MapFS{
        "public/app.css": &fstest.MapFile{
            Data: []byte("body{}"),
        },
    }

    testhelper.AssertPanicsWithError(
        t,
        func() {
            NewFileServer(
                newTestSource(
                    newTestConfig(ModeEmbedded, "web", "", "", false, 0, false),
                    "",
                    fileSystem,
                ),
            )
        },
        "the public directory is not present in the embedded file system",
    )
}

func TestNewFileServer_RefusesAnEmbeddedPublicDirectoryThatIsAFile(t *testing.T) {
    fileSystem := fstest.MapFS{
        "public": &fstest.MapFile{
            Data: []byte("not a directory"),
        },
    }

    testhelper.AssertPanicsWithError(
        t,
        func() {
            NewFileServer(
                newTestSource(
                    newTestConfig(ModeEmbedded, "public", "", "", false, 0, false),
                    "",
                    fileSystem,
                ),
            )
        },
        "the public directory is a file in the embedded file system",
    )

    defer func() {
        refusal, isRefusal := recover().(*exception.Error)
        if false == isRefusal || "public" != refusal.Context()["publicDirectory"] {
            t.Fatalf("expected the refusal to name the directory under publicDirectory, got %v", refusal)
        }
    }()

    NewFileServer(newTestSource(newTestConfig(ModeEmbedded, "public", "", "", false, 0, false), "", fileSystem))
}

func TestNewFileServer_AcceptsAnEmptyEmbeddedPublicDirectory(t *testing.T) {
    fileSystem := fstest.MapFS{
        "app.css": &fstest.MapFile{
            Data: []byte("body{}"),
        },
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "", "", false, 0, false),
            "",
            fileSystem,
        ),
    )

    _, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/app.css"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served {
        t.Fatalf("expected the asset to be served from the root of the embedded file system")
    }

    if "body{}" != string(body) {
        t.Fatalf("unexpected body %q", body)
    }
}

func TestFileServer_RefusesAFifoInThePublicDirectory(t *testing.T) {
    directory := t.TempDir()

    fifoPath := directory + "/pipe.html"
    mkfifoErr := syscall.Mkfifo(fifoPath, 0o644)
    if nil != mkfifoErr {
        t.Fatalf("mkfifo error: %v", mkfifoErr)
    }

    config := newTestConfig(
        ModeFilesystem,
        directory,
        "index.html",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(
        newTestSource(
            config,
            "",
            nil,
        ),
    )

    done := make(chan bool, 1)
    go func() {
        _, _, _, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/pipe.html"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )
        done <- served
    }()

    select {
    case served := <-done:
        if true == served {
            t.Fatalf("expected the fifo not to be served")
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("the request goroutine parked inside the open — the mode check did not run before it")
    }
}

func TestFileServer_ATypedNilRequestIsSkippedByBothDoors(t *testing.T) {
    directory := t.TempDir()

    if err := osWriteFile(directory+"/index.html", []byte("hello")); nil != err {
        t.Fatalf("write file error: %v", err)
    }

    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeFilesystem, directory, "index.html", "", false, 0, false),
            "",
            nil,
        ),
    )

    var unassignedRequest *testhelper.HttpTestRequest

    serveLogger := &levelRecordingLogger{Logger: logging.NewNopLogger()}
    if _, _, _, served := serveTuple(server, unassignedRequest, ServeOptions{Logger: serveLogger}); true == served {
        t.Fatalf("expected Serve to skip a typed nil request")
    }
    if 1 != len(serveLogger.warningMessages) || "static serve skipped because request is nil" != serveLogger.warningMessages[0] {
        t.Fatalf("expected Serve's own refusal to be the one that answered, got %v", serveLogger.warningMessages)
    }

    readerLogger := &levelRecordingLogger{Logger: logging.NewNopLogger()}
    if _, _, _, served := serveReaderTuple(server, unassignedRequest, ServeOptions{Logger: readerLogger}); true == served {
        t.Fatalf("expected ServeReader to skip a typed nil request")
    }
    if 1 != len(readerLogger.warningMessages) || "static serve reader skipped because request is nil" != readerLogger.warningMessages[0] {
        t.Fatalf("expected ServeReader's own refusal to be the one that answered, got %v", readerLogger.warningMessages)
    }
}

func TestFileServer_Embedded_RefusesAnEntryThatIsNotARegularFile(t *testing.T) {
    fileSystem := fstest.MapFS{
        "pipe.txt": &fstest.MapFile{
            Data: []byte("would be served"),
            Mode: fs.ModeNamedPipe,
        },
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "",
        "",
        false,
        0,
        false,
    )

    server := NewFileServer(newTestSource(config, "", fileSystem))
    logger := &levelRecordingLogger{}

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/pipe.txt"),
        ServeOptions{Logger: logger},
    )

    if true == served {
        t.Fatalf("expected a named pipe to be refused, got status %d and %d bytes", statusCode, len(body))
    }

    found := false
    for _, message := range logger.infoMessages {
        if "static serve target is not a regular file" == message {
            found = true
        }
    }

    if false == found {
        t.Fatalf("expected the mode refusal to be recorded, got info %v", logger.infoMessages)
    }
}

func TestFileServer_ExclusionListReadsTheSpellingTheRouterRoutes(t *testing.T) {
    fileSystem := fstest.MapFS{
        "assets%2Fx.txt": &fstest.MapFile{Data: []byte("ONE SEGMENT")},
        "assets/y.txt":   &fstest.MapFile{Data: []byte("UNDER THE DIRECTORY")},
    }

    config := newTestConfig(
        ModeEmbedded,
        "",
        "index.html",
        "/static/",
        false,
        0,
        false,
    )

    config.ExcludedPaths = []string{"/static/assets/"}

    server := NewFileServer(
        newTestSource(
            config,
            "",
            fileSystem,
        ),
    )

    statusCode, _, body, served := serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/assets%2Fx.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || http.StatusOK != statusCode || "ONE SEGMENT" != string(body) {
        t.Fatalf("expected the one-segment resource outside the excluded directory to be served, got served=%v status=%d body=%q", served, statusCode, string(body))
    }

    _, _, _, served = serveTuple(server,
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/static/assets/y.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if true == served {
        t.Fatal("expected the file under the excluded directory to be declined")
    }
}

func TestFileServer_Embedded_ServesANewTagForAChangedAssetOfTheSameSize(t *testing.T) {
    newEmbeddedServer := func(content string) *FileServer {
        return NewFileServer(
            newTestSource(
                newTestConfig(ModeEmbedded, "", "", "", true, 60, false),
                "",
                fstest.MapFS{"app.css": &fstest.MapFile{Data: []byte(content)}},
            ),
        )
    }

    servedTag := func(server *FileServer) string {
        _, headers, _, served := serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/app.css"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )
        if false == served {
            t.Fatalf("expected the asset served")
        }

        return headers.Get("ETag")
    }

    streamedTag := func(server *FileServer) string {
        _, headers, reader, served := serveReaderTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/app.css"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )
        if false == served {
            t.Fatalf("expected the asset streamed")
        }
        if nil != reader {
            _ = reader.Close()
        }

        return headers.Get("ETag")
    }

    before := newEmbeddedServer("body{color:red}")
    after := newEmbeddedServer("body{color:tan}")

    if "" == servedTag(before) || servedTag(before) == servedTag(after) {
        t.Fatalf("expected Serve to tag a changed asset of the same size anew, got %q and %q", servedTag(before), servedTag(after))
    }

    if "" == streamedTag(before) || streamedTag(before) == streamedTag(after) {
        t.Fatalf("expected ServeReader to tag a changed asset of the same size anew, got %q and %q", streamedTag(before), streamedTag(after))
    }
}

func TestLogOpenFailure_AnOperatingSystemRefusalIsWordedAsOne(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    logOpenFailure(logger, "app.css", &fs.PathError{Op: "open", Path: "app.css", Err: fs.ErrPermission})

    if 1 != len(logger.warningMessages) || false == strings.Contains(logger.warningMessages[0], "the operating system refused") {
        t.Fatalf("expected the operating system's refusal named, got warnings=%v", logger.warningMessages)
    }
}

func TestLogOpenFailure_AContainmentRefusalAndAMissKeepTheirWording(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    logOpenFailure(logger, "app.css", fs.ErrPermission)
    logOpenFailure(logger, "app.css", fs.ErrNotExist)

    if 1 != len(logger.warningMessages) || false == strings.Contains(logger.warningMessages[0], "outside the served directory") || 1 != len(logger.debugMessages) {
        t.Fatalf("unexpected records: warnings=%v debug=%v", logger.warningMessages, logger.debugMessages)
    }
}

func TestFileServer_AFifoInThePublicDirectoryIsRefusedAndNamedByItsMode(t *testing.T) {
    directory := t.TempDir()

    if mkfifoErr := syscall.Mkfifo(directory+"/pipe.html", 0o644); nil != mkfifoErr {
        t.Skipf("mkfifo: %v", mkfifoErr)
    }

    server := NewFileServer(newTestSource(newTestConfig(ModeFilesystem, directory, "index.html", "", false, 0, false), "", nil))

    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    _, _, _, served := serveTuple(server, testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/pipe.html"), ServeOptions{Logger: logger})
    if true == served {
        t.Fatalf("expected the fifo not to be served")
    }

    if 1 != len(logger.warningMessages) || false == strings.Contains(logger.warningMessages[0], "not a regular file") {
        t.Fatalf("expected the fifo named as not a regular file, got warnings=%v", logger.warningMessages)
    }
}

func TestNotRegularFileError_ReadsAsAPermissionRefusalAndCarriesTheMode(t *testing.T) {
    refusal := error(&notRegularFileError{mode: fs.ModeNamedPipe | 0o644})

    if false == errors.Is(refusal, fs.ErrPermission) || false == strings.HasSuffix(refusal.Error(), "prw-r--r--") {
        t.Fatalf("expected a permission refusal carrying the fifo mode, got %v", refusal)
    }
}

func TestFileServer_Embedded_RefusesAMissingAndAFilePublicDirectoryApart(t *testing.T) {
    cases := map[string]struct {
        fileSystem fstest.MapFS
        message    string
    }{
        "missing": {fstest.MapFS{"a.txt": &fstest.MapFile{Data: []byte("a")}}, "the public directory is not present in the embedded file system"},
        "a file":  {fstest.MapFS{"public": &fstest.MapFile{Data: []byte("a")}}, "the public directory is a file in the embedded file system"},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            defer func() {
                panicErr, isPanicErr := recover().(*exception.Error)
                if false == isPanicErr || testCase.message != panicErr.Message() {
                    t.Fatalf("expected %q, got %v", testCase.message, panicErr)
                }
            }()

            _ = NewFileServer(newTestSource(newTestConfig(ModeEmbedded, "public", "", "", false, 0, false), "", testCase.fileSystem))
        })
    }
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

type cyclicOpenFileSystem struct{}

func (instance *cyclicOpenFileSystem) Open(name string) (fs.File, error) {
    return nil, newCyclicChainError()
}

type cyclicPathErrorFileSystem struct{}

func (instance *cyclicPathErrorFileSystem) Open(name string) (fs.File, error) {
    pathErr := &fs.PathError{Op: "open", Path: name}
    pathErr.Err = &cyclicChainError{next: pathErr}

    return nil, pathErr
}

func TestFileServer_ReturnsOnACyclicChainFromTheFileSystem(t *testing.T) {
    server := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "index.html", "", false, 0, false),
            "",
            &cyclicOpenFileSystem{},
        ),
    )
    pathErrorServer := NewFileServer(
        newTestSource(
            newTestConfig(ModeEmbedded, "", "index.html", "", false, 0, false),
            "",
            &cyclicPathErrorFileSystem{},
        ),
    )

    assertReturnsOnACyclicChain(t, func() {
        logOpenFailure(logging.NewNopLogger(), "a.txt", newCyclicChainError())

        serveTuple(server,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )

        serveTuple(pathErrorServer,
            testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
            ServeOptions{Logger: logging.NewNopLogger()},
        )
    })
}

func TestNewFileServer_AFilesystemPublicDirectoryThatIsAFileIsRefusedAndAnAbsentOneAdmitted(t *testing.T) {
    root := t.TempDir()
    if writeErr := os.WriteFile(filepath.Join(root, "public"), []byte("not a directory"), 0o600); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    var recovered any
    func() {
        defer func() {
            recovered = recover()
        }()

        NewFileServer(Config{Root: root, PublicDirectory: "public"})
    }()

    refusal, isRefusal := recovered.(*exception.Error)
    if false == isRefusal || "the public directory is not a directory" != refusal.Message() {
        t.Fatalf("expected a public directory that is a file refused, got %v", recovered)
    }

    NewFileServer(Config{Root: root, PublicDirectory: "absent"})
}

func newTenByteTestServer(t *testing.T, configure func(config *Config)) *FileServer {
    t.Helper()

    server, _ := newFilesystemTestServer(t, map[string][]byte{"data.txt": []byte("0123456789")}, configure)

    return server
}

func TestFileServer_ASingleRangeIsAnsweredPartial(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    for _, serve := range []func(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, http.Header, []byte){serveReaderTest, serveTest} {
        statusCode, headers, body := serve(t, server, http.MethodGet, "/data.txt", "Range", "bytes=2-5")

        if http.StatusPartialContent != statusCode || "2345" != string(body) {
            t.Fatalf("expected 206 with 2345, got %d %q", statusCode, body)
        }

        if "bytes 2-5/10" != headers.Get("Content-Range") || "4" != headers.Get("Content-Length") {
            t.Fatalf("unexpected range headers: %v", headers)
        }

        if "" == headers.Get("ETag") || "" == headers.Get("Last-Modified") || "" == headers.Get("Cache-Control") || "bytes" != headers.Get("Accept-Ranges") {
            t.Fatalf("expected the validators, Cache-Control and Accept-Ranges kept, got %v", headers)
        }

        if false == strings.HasPrefix(headers.Get("Content-Type"), "text/plain") {
            t.Fatalf("expected the file's type, got %q", headers.Get("Content-Type"))
        }
    }
}

func TestFileServer_AMultiRangeIsAnsweredAsByteranges(t *testing.T) {
    server := newTenByteTestServer(t, func(config *Config) { config.Range.CoalesceGap = bound.Of(0) })

    for _, serve := range []func(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, http.Header, []byte){serveReaderTest, serveTest} {
        statusCode, headers, body := serve(t, server, http.MethodGet, "/data.txt", "Range", "bytes=7-8, 0-1")
        if http.StatusPartialContent != statusCode {
            t.Fatalf("expected 206, got %d", statusCode)
        }

        mediaType, parameters, parseErr := mime.ParseMediaType(headers.Get("Content-Type"))
        if nil != parseErr || "multipart/byteranges" != mediaType || 60 != len(parameters["boundary"]) {
            t.Fatalf("expected multipart/byteranges with a boundary, got %q", headers.Get("Content-Type"))
        }

        if strconv.Itoa(len(body)) != headers.Get("Content-Length") || "" != headers.Get("Content-Range") {
            t.Fatalf("expected the exact length and no top-level range, got %v for %d bytes", headers, len(body))
        }

        reader := multipart.NewReader(bytes.NewReader(body), parameters["boundary"])
        for _, expected := range []struct{ contentRange, content string }{{"bytes 7-8/10", "78"}, {"bytes 0-1/10", "01"}} {
            part, partErr := reader.NextPart()
            if nil != partErr {
                t.Fatalf("part: %v", partErr)
            }

            partBytes, _ := io.ReadAll(part)
            if expected.contentRange != part.Header.Get("Content-Range") || expected.content != string(partBytes) || false == strings.HasPrefix(part.Header.Get("Content-Type"), "text/plain") {
                t.Fatalf("unexpected part %v %q", part.Header, partBytes)
            }
        }
    }
}

func TestFileServer_AMultiRangeThatMergesToOneIsAnsweredAsOnePart(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1,3-4")
    if http.StatusPartialContent != statusCode || "bytes 0-4/10" != headers.Get("Content-Range") || "01234" != string(body) {
        t.Fatalf("expected one part merged over the default gap, got %d %v %q", statusCode, headers, body)
    }
}

type closeRecordingFileSystem struct {
    fs.FS
    closed *int
}

type closeRecordingFile struct {
    fs.File
    closed *int
}

func (instance closeRecordingFileSystem) Open(name string) (fs.File, error) {
    file, openErr := instance.FS.Open(name)
    if nil != openErr {
        return nil, openErr
    }

    return &closeRecordingFile{File: file, closed: instance.closed}, nil
}

func (instance *closeRecordingFile) Close() error {
    *instance.closed = *instance.closed + 1

    return instance.File.Close()
}

func (instance *closeRecordingFile) Seek(offset int64, whence int) (int64, error) {
    return instance.File.(io.Seeker).Seek(offset, whence)
}

func TestFileServer_AnUnsatisfiableRangeIsAnswered416(t *testing.T) {
    closed := 0
    server := NewFileServer(Config{
        Mode:       ModeEmbedded,
        FileSystem: closeRecordingFileSystem{FS: fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("0123456789"), ModTime: time.Unix(1700000000, 0)}}, closed: &closed},
    })

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=10-")
    if http.StatusRequestedRangeNotSatisfiable != statusCode || nil != body {
        t.Fatalf("expected 416 without a body, got %d %q", statusCode, body)
    }

    if "bytes */10" != headers.Get("Content-Range") || "bytes" != headers.Get("Accept-Ranges") {
        t.Fatalf("unexpected 416 headers: %v", headers)
    }

    for _, absent := range []string{"ETag", "Last-Modified", "Cache-Control", "Content-Type", "Content-Length"} {
        if "" != headers.Get(absent) {
            t.Fatalf("expected no %s on a 416, got %v", absent, headers)
        }
    }

    if 1 != closed {
        t.Fatalf("expected the file closed once, got %d", closed)
    }
}

func TestFileServer_AStaleIfRangeAnswersTheWholeFile(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    statusCode, _, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1", "If-Range", `"stale"`)
    if http.StatusOK != statusCode || "0123456789" != string(body) {
        t.Fatalf("expected the whole 200, got %d %q", statusCode, body)
    }
}

func TestFileServer_AWeakIfRangeAnswersTheWholeFile(t *testing.T) {
    server := newTenByteTestServer(t, nil)
    _, headers, _ := serveReaderTest(t, server, http.MethodHead, "/data.txt")

    statusCode, _, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1", "If-Range", "W/"+headers.Get("ETag"))
    if http.StatusOK != statusCode || 10 != len(body) {
        t.Fatalf("expected a weak client tag to answer whole, got %d", statusCode)
    }

    weakServer := newTenByteTestServer(t, func(config *Config) { config.WeakEtag = true })
    _, weakHeaders, _ := serveReaderTest(t, weakServer, http.MethodHead, "/data.txt")

    statusCode, _, body = serveReaderTest(t, weakServer, http.MethodGet, "/data.txt", "Range", "bytes=0-1", "If-Range", weakHeaders.Get("ETag"))
    if false == strings.HasPrefix(weakHeaders.Get("ETag"), "W/") || http.StatusOK != statusCode || 10 != len(body) {
        t.Fatalf("expected the echoed weak server tag to answer whole, got %d", statusCode)
    }
}

func TestFileServer_AMatchingIfRangeIsAnsweredPartial(t *testing.T) {
    server := newTenByteTestServer(t, nil)
    _, headers, _ := serveReaderTest(t, server, http.MethodHead, "/data.txt")

    for _, validator := range []string{headers.Get("ETag"), headers.Get("Last-Modified")} {
        statusCode, _, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1", "If-Range", validator)
        if http.StatusPartialContent != statusCode || "01" != string(body) {
            t.Fatalf("expected %q to admit the range, got %d %q", validator, statusCode, body)
        }
    }
}

func TestFileServer_IfRangeWithTheCacheDisabledAnswersTheWholeFile(t *testing.T) {
    server := newTenByteTestServer(t, func(config *Config) { config.CacheDisabled = true })

    statusCode, _, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1", "If-Range", `"anything"`)
    if http.StatusOK != statusCode || 10 != len(body) {
        t.Fatalf("expected the whole 200 with no validator to match, got %d", statusCode)
    }

    statusCode, _, body = serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1")
    if http.StatusPartialContent != statusCode || "01" != string(body) {
        t.Fatalf("expected a plain Range still answered partial, got %d", statusCode)
    }
}

func TestFileServer_HeadIgnoresRange(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    for _, serve := range []func(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, http.Header, []byte){serveReaderTest, serveTest} {
        statusCode, headers, body := serve(t, server, http.MethodHead, "/data.txt", "Range", "bytes=0-1")
        if http.StatusOK != statusCode || nil != body || "10" != headers.Get("Content-Length") || "bytes" != headers.Get("Accept-Ranges") || "" != headers.Get("Content-Range") {
            t.Fatalf("expected a whole 200 HEAD, got %d %v", statusCode, headers)
        }
    }
}

func TestFileServer_ANotModifiedAnswerWinsOverRange(t *testing.T) {
    server := newTenByteTestServer(t, nil)
    _, headers, _ := serveReaderTest(t, server, http.MethodHead, "/data.txt")

    statusCode, _, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1", "If-None-Match", headers.Get("ETag"))
    if http.StatusNotModified != statusCode || nil != body {
        t.Fatalf("expected 304, got %d", statusCode)
    }
}

func TestFileServer_TheWholeAnswerAdvertisesRangesAndKeepsTheFileAsItsBody(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    statusCode, headers, body, _ := serveReaderTestOpen(t, server, http.MethodGet, "/data.txt")
    defer func() {
        _ = body.Close()
    }()

    if http.StatusOK != statusCode || "bytes" != headers.Get("Accept-Ranges") {
        t.Fatalf("expected a 200 advertising ranges, got %d %v", statusCode, headers)
    }

    if _, isFile := body.(*os.File); false == isFile {
        t.Fatalf("expected the open file itself as the body, got %T", body)
    }
}

func TestFileServer_RangeDisabledAnswersAsBefore(t *testing.T) {
    server := newTenByteTestServer(t, func(config *Config) { config.Range.Disabled = true })

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1")
    if http.StatusOK != statusCode || 10 != len(body) || "" != headers.Get("Accept-Ranges") {
        t.Fatalf("expected the whole 200 without Accept-Ranges, got %d %v", statusCode, headers)
    }
}

func TestFileServer_ARangeSetPastMaxRangesIsAnsweredWhole(t *testing.T) {
    server := newTenByteTestServer(t, func(config *Config) { config.Range.MaxRanges = bound.Of(2) })

    statusCode, _, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-0,2-2,4-4")
    if http.StatusOK != statusCode || 10 != len(body) {
        t.Fatalf("expected the whole 200 past the cap, got %d", statusCode)
    }

    singleServer := newTenByteTestServer(t, func(config *Config) { config.Range.MaxRanges = bound.Of(1) })

    statusCode, _, body = serveReaderTest(t, singleServer, http.MethodGet, "/data.txt", "Range", "bytes=0-0,8-8")
    if http.StatusOK != statusCode || 10 != len(body) {
        t.Fatalf("expected a two-range request answered whole at a cap of 1, got %d", statusCode)
    }

    statusCode, _, _ = serveReaderTest(t, singleServer, http.MethodGet, "/data.txt", "Range", "bytes=0-0")
    if http.StatusPartialContent != statusCode {
        t.Fatalf("expected one range still partial at a cap of 1, got %d", statusCode)
    }
}

func TestFileServer_Embedded_ARangeIsAnsweredPartial(t *testing.T) {
    server := NewFileServer(Config{
        Mode:       ModeEmbedded,
        FileSystem: fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("0123456789")}},
    })

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=-3")
    if http.StatusPartialContent != statusCode || "789" != string(body) || "bytes 7-9/10" != headers.Get("Content-Range") {
        t.Fatalf("expected the suffix range, got %d %q %v", statusCode, body, headers)
    }
}

type unseekableFileSystem struct {
    fs.FS
}

type unseekableFile struct {
    file fs.File
}

func (instance unseekableFileSystem) Open(name string) (fs.File, error) {
    file, openErr := instance.FS.Open(name)
    if nil != openErr {
        return nil, openErr
    }

    return &unseekableFile{file: file}, nil
}

func (instance *unseekableFile) Stat() (fs.FileInfo, error) { return instance.file.Stat() }

func (instance *unseekableFile) Read(buffer []byte) (int, error) { return instance.file.Read(buffer) }

func (instance *unseekableFile) Close() error { return instance.file.Close() }

func TestFileServer_AFileThatCannotSeekIsNotRangeable(t *testing.T) {
    server := NewFileServer(Config{
        Mode:       ModeEmbedded,
        FileSystem: unseekableFileSystem{FS: fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("0123456789")}}},
    })

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/data.txt", "Range", "bytes=0-1")
    if http.StatusOK != statusCode || 10 != len(body) || "" != headers.Get("Accept-Ranges") {
        t.Fatalf("expected the whole 200 without Accept-Ranges, got %d %v", statusCode, headers)
    }
}

func TestFileServer_AFailedIfMatchOrIfUnmodifiedSinceIsAnswered412(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    for _, serve := range []func(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, http.Header, []byte){serveReaderTest, serveTest} {
        _, current, _ := serve(t, server, http.MethodGet, "/data.txt")
        etag := current.Get("ETag")

        cases := []struct {
            headerPairs []string
            expected    int
        }{
            {[]string{"Range", "bytes=2-5", "If-Match", `"stale"`}, http.StatusPreconditionFailed},
            {[]string{"If-Match", `"stale"`}, http.StatusPreconditionFailed},
            {[]string{"Range", "bytes=2-5", "If-Match", "W/" + etag}, http.StatusPreconditionFailed},
            {[]string{"Range", "bytes=2-5", "If-Unmodified-Since", "Mon, 01 Jan 2001 00:00:00 GMT"}, http.StatusPreconditionFailed},
            {[]string{"Range", "bytes=2-5", "If-Match", `"other", ` + etag}, http.StatusPartialContent},
            {[]string{"Range", "bytes=2-5", "If-Match", "*", "If-Unmodified-Since", "Mon, 01 Jan 2001 00:00:00 GMT"}, http.StatusPartialContent},
            {[]string{"Range", "bytes=2-5", "If-Unmodified-Since", "not a date"}, http.StatusPartialContent},
            {[]string{"If-Unmodified-Since", current.Get("Last-Modified")}, http.StatusOK},
        }

        for _, testCase := range cases {
            statusCode, headers, body := serve(t, server, http.MethodGet, "/data.txt", testCase.headerPairs...)
            if testCase.expected != statusCode {
                t.Fatalf("expected %d for %v, got %d", testCase.expected, testCase.headerPairs, statusCode)
            }

            if http.StatusPreconditionFailed == statusCode && (0 != len(body) || etag != headers.Get("ETag") || "" != headers.Get("Cache-Control")) {
                t.Fatalf("expected an empty 412 carrying the current tag and no Cache-Control, got %q %v", body, headers)
            }
        }
    }
}

func TestFileServer_AnIfMatchOrIfNoneMatchListSentOverSeveralLinesIsReadWhole(t *testing.T) {
    server := newTenByteTestServer(t, nil)

    for _, serve := range []func(t *testing.T, server *FileServer, method string, target string, headerPairs ...string) (int, http.Header, []byte){serveReaderTest, serveTest} {
        _, current, _ := serve(t, server, http.MethodGet, "/data.txt")
        etag := current.Get("ETag")

        if statusCode, _, _ := serve(t, server, http.MethodGet, "/data.txt", "If-Match", `"other"`, "If-Match", etag); http.StatusOK != statusCode {
            t.Fatalf("expected the tag on the second If-Match line met, got %d", statusCode)
        }

        if statusCode, _, _ := serve(t, server, http.MethodGet, "/data.txt", "If-None-Match", `"other"`, "If-None-Match", etag); http.StatusNotModified != statusCode {
            t.Fatalf("expected the tag on the second If-None-Match line answered 304, got %d", statusCode)
        }
    }
}

func TestFileServer_AWholeBodyOverASourceThatMakesNoProgressAnswersErrNoProgress(t *testing.T) {
    server := NewFileServer(Config{
        Mode:       ModeEmbedded,
        FileSystem: stallingFileSystem{FS: fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("0123456789")}}},
    })

    statusCode, _, body, _ := serveReaderTestOpen(t, server, http.MethodGet, "/data.txt")
    if http.StatusOK != statusCode {
        t.Fatalf("expected 200, got %d", statusCode)
    }

    if readErr := readStallingBody(t, body); false == errors.Is(readErr, io.ErrNoProgress) {
        t.Fatalf("expected io.ErrNoProgress, got %v", readErr)
    }

    _ = body.Close()
}

func TestFileServer_AStripPrefixClaimsOnlyWholeSegments(t *testing.T) {
    logger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    server := &FileServer{
        config: resolveFileServerConfig(newTestConfig(
            ModeFilesystem,
            "/does-not-matter",
            "index.html",
            "/static",
            false,
            0,
            false,
        )),
        fileSystem: &refusingFileSystem{openErr: fs.ErrNotExist},
    }

    _, _, _, _, served := server.serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/staticfiles/app.js"),
        logger,
    )

    if true == served {
        t.Fatal("expected a path merely sharing the prefix's bytes not to be served")
    }

    if 0 != len(logger.warningMessages) || 1 != len(logger.debugMessages) || "static serve strip prefix mismatch" != logger.debugMessages[0] {
        t.Fatalf("expected the strip prefix mismatch at debug and no warning, got %v and %v", logger.debugMessages, logger.warningMessages)
    }
}

type debugContextRecordingLogger struct {
    loggingcontract.Logger
    debugContexts []exceptioncontract.Context
}

func (instance *debugContextRecordingLogger) Debug(message string, context exceptioncontract.Context) {
    instance.debugContexts = append(instance.debugContexts, context)
}

func TestFileServer_ANonRetrievalMethodIsRecordedBounded(t *testing.T) {
    logger := &debugContextRecordingLogger{Logger: logging.NewNopLogger()}
    method := strings.Repeat("M", 100000)

    request := testhelper.NewHttpTestRequest(http.MethodPost, "http://example.com/app.css")
    request.HttpRequest().Method = method

    newRefusingFileServer(fs.ErrNotExist).serveForStreaming(request, logger)

    if 1 != len(logger.debugContexts) {
        t.Fatalf("expected one debug record, got %d", len(logger.debugContexts))
    }

    if recorded, _ := logger.debugContexts[0]["method"].(string); internal.BoundDiagnosticText(method) != recorded {
        t.Fatalf("expected the method cut at %d bytes with its count, got %d bytes", internal.DiagnosticTextMaxLength, len(recorded))
    }
}

type contextRecordingLogger struct {
    loggingcontract.Logger
    messages []string
    contexts []exceptioncontract.Context
}

func (instance *contextRecordingLogger) record(message string, context exceptioncontract.Context) {
    instance.messages = append(instance.messages, message)
    instance.contexts = append(instance.contexts, context)
}

func (instance *contextRecordingLogger) Debug(message string, context exceptioncontract.Context) {
    instance.record(message, context)
}

func (instance *contextRecordingLogger) Info(message string, context exceptioncontract.Context) {
    instance.record(message, context)
}

func (instance *contextRecordingLogger) Warning(message string, context exceptioncontract.Context) {
    instance.record(message, context)
}

func (instance *contextRecordingLogger) Error(message string, context exceptioncontract.Context) {
    instance.record(message, context)
}

func TestFileServer_AnOpenedPathIsRecordedBounded(t *testing.T) {
    longName := strings.Repeat("a", 100000) + ".css"
    boundedLength := len(internal.BoundDiagnosticText(strings.Repeat("a", 1000000)))
    modifiedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

    mapFileSystem := fstest.MapFS{
        longName:                          &fstest.MapFile{Data: []byte("body"), ModTime: modifiedAt},
        "directory" + longName + "/a.css": &fstest.MapFile{Data: []byte("body"), ModTime: modifiedAt},
        "device" + longName:               &fstest.MapFile{Data: []byte("body"), ModTime: modifiedAt, Mode: fs.ModeDevice},
    }

    fileInfo, statErr := fs.Stat(mapFileSystem, longName)
    if nil != statErr {
        t.Fatalf("stat error: %v", statErr)
    }

    cases := []struct {
        fileSystem      fs.FS
        method          string
        name            string
        header          string
        headerValue     string
        expectedMessage string
    }{
        {&statFailingFileSystem{statErr: errors.New("stat failed")}, http.MethodGet, longName, "", "", "static serve stat failed"},
        {&readFailingFileSystem{readErr: errors.New("read failed")}, http.MethodGet, longName, "", "", "static serve read failed"},
        {mapFileSystem, http.MethodGet, longName, "", "", "static serve success"},
        {mapFileSystem, http.MethodHead, longName, "", "", "static serve head success"},
        {mapFileSystem, http.MethodGet, "directory" + longName, "", "", "static serve target is directory"},
        {mapFileSystem, http.MethodGet, "device" + longName, "", "", "static serve target is not a regular file"},
        {mapFileSystem, http.MethodGet, longName, "If-None-Match", generateEtag(fileInfo, false), "static serve 304 by etag"},
        {mapFileSystem, http.MethodGet, longName, "If-Modified-Since", modifiedAt.Add(time.Hour).Format(http.TimeFormat), "static serve 304 by last-modified"},
        {mapFileSystem, http.MethodGet, longName, "If-Match", `"other"`, "static serve 412 by precondition"},
        {mapFileSystem, http.MethodGet, longName, "Range", "bytes=0-1", "static serve partial content"},
        {mapFileSystem, http.MethodGet, longName, "Range", "bytes=100-", "static serve range not satisfiable"},
    }

    for _, testCase := range cases {
        newRequest := func() httpcontract.Request {
            request := testhelper.NewHttpTestRequest(testCase.method, "http://example.com/"+testCase.name).HttpRequest()
            if "" != testCase.header {
                request.Header.Set(testCase.header, testCase.headerValue)
            }

            return testhelper.NewHttpTestRequestFromHttpRequest(request)
        }

        newServer := func() *FileServer {
            return &FileServer{
                config:     resolveFileServerConfig(newTestConfig(ModeFilesystem, "/does-not-matter", "index.html", "", true, 0, false)),
                fileSystem: testCase.fileSystem,
            }
        }

        streamingLogger := &contextRecordingLogger{Logger: logging.NewNopLogger()}
        _, _, file, _, _ := newServer().serveForStreaming(newRequest(), streamingLogger)
        if nil != file {
            _ = file.Close()
        }

        servingLogger := &contextRecordingLogger{Logger: logging.NewNopLogger()}
        newServer().Serve(newRequest(), ServeOptions{Logger: servingLogger})

        if false == recordedContains(servingLogger.messages, testCase.expectedMessage) {
            t.Fatalf("expected the record %q, got %v", testCase.expectedMessage, servingLogger.messages)
        }

        for _, logger := range []*contextRecordingLogger{streamingLogger, servingLogger} {
            for _, context := range logger.contexts {
                for key, value := range context {
                    if renderedLength := len(fmt.Sprint(value)); boundedLength < renderedLength {
                        t.Fatalf("expected %q bounded in %v, got %d bytes", key, logger.messages, renderedLength)
                    }
                }
            }
        }
    }
}

type pathNamingFileSystem struct{}

func (instance *pathNamingFileSystem) Open(name string) (fs.File, error) {
    return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func TestFileServer_ARequestPathIsRecordedBounded(t *testing.T) {
    longSegment := strings.Repeat("a", 100000)
    boundedLength := len(internal.BoundDiagnosticText(strings.Repeat("a", 1000000)))

    newServer := func(stripPrefix string) *FileServer {
        config := newTestConfig(ModeFilesystem, "/does-not-matter", "index.html", stripPrefix, false, 0, false)
        config.ExcludedPaths = []string{"/excluded"}

        return &FileServer{config: resolveFileServerConfig(config), fileSystem: &pathNamingFileSystem{}}
    }

    cases := []struct {
        stripPrefix     string
        requestPath     string
        expectedMessage string
    }{
        {"/static", "/excluded/" + longSegment, "static serve excluded path"},
        {"/static", "/static/" + longSegment + ".css", "static serve strip prefix match"},
        {"/static", "/static/" + longSegment + ".css", "static serve path resolved"},
        {"/static", "/static/" + longSegment + ".css", "static serve open failed"},
        {"/static", "/other/" + longSegment, "static serve strip prefix mismatch"},
        {"/static", "/static/" + longSegment + "//app.css", "static serve non canonical path"},
        {"/static", "/static/" + longSegment + "/..", "static serve non canonical path"},
        {"/static", "/static/." + longSegment, "static serve dot prefixed path element"},
        {"", "/" + longSegment + ".css", "static serve without strip prefix"},
    }

    for _, testCase := range cases {
        t.Run(testCase.expectedMessage, func(t *testing.T) {
            streamingLogger := &contextRecordingLogger{Logger: logging.NewNopLogger()}
            newServer(testCase.stripPrefix).serveForStreaming(testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com"+testCase.requestPath), streamingLogger)

            servingLogger := &contextRecordingLogger{Logger: logging.NewNopLogger()}
            newServer(testCase.stripPrefix).Serve(testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com"+testCase.requestPath), ServeOptions{Logger: servingLogger})

            for _, logger := range []*contextRecordingLogger{streamingLogger, servingLogger} {
                if false == recordedContains(logger.messages, testCase.expectedMessage) {
                    t.Fatalf("expected the record %q, got %v", testCase.expectedMessage, logger.messages)
                }

                for _, context := range logger.contexts {
                    for key, value := range context {
                        if renderedLength := len(fmt.Sprint(value)); boundedLength < renderedLength {
                            t.Fatalf("expected %q bounded in %v, got %d bytes", key, logger.messages, renderedLength)
                        }
                    }
                }
            }
        })
    }
}

func TestFileServer_AWrappedOpenErrorIsRecordedBounded(t *testing.T) {
    longName := strings.Repeat("a", 100000) + ".css"
    boundedLength := len(internal.BoundDiagnosticText(strings.Repeat("a", 1000000)))

    logger := &contextRecordingLogger{Logger: logging.NewNopLogger()}
    logOpenFailure(logger, longName, fmt.Errorf("lookup: %w", &fs.PathError{Op: "open", Path: longName, Err: fs.ErrPermission}))

    if false == recordedContains(logger.messages, "static serve could not open a path the operating system refused") {
        t.Fatalf("expected the refusal record, got %v", logger.messages)
    }

    for _, context := range logger.contexts {
        for key, value := range context {
            values := []string{fmt.Sprint(value)}
            if list, isList := value.([]string); true == isList {
                values = list
            }

            for _, rendered := range values {
                if boundedLength < len(rendered) {
                    t.Fatalf("expected %q bounded, got %d bytes", key, len(rendered))
                }
            }
        }
    }
}

func TestNewFileServer_EmbeddedAdmitsAPublicDirectoryAsTheFilesystemModeWritesIt(t *testing.T) {
    for _, publicDirectory := range []string{"public", "./public", "public/"} {
        server := NewFileServer(Config{Mode: ModeEmbedded, PublicDirectory: publicDirectory, FileSystem: fstest.MapFS{"public/a.txt": &fstest.MapFile{Data: []byte("a")}}})

        statusCode, _, _, served := serveTuple(server, testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"), ServeOptions{Logger: logging.NewNopLogger()})
        if false == served || http.StatusOK != statusCode {
            t.Fatalf("%s: expected the file served, got %v and %d", publicDirectory, served, statusCode)
        }
    }
}
