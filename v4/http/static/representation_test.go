package static

import (
    "bytes"
    "net/http"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "testing/fstest"

    "github.com/precision-soft/melody/v4/bound"
)

var representationTestContent = []byte(strings.Repeat("body{color:red}\n", 200))

func newSiblingTestServer(t *testing.T, configure func(config *Config)) (*FileServer, map[string][]byte) {
    t.Helper()

    files := map[string][]byte{
        "app.css":    representationTestContent,
        "app.css.gz": gzipTestBytes(t, representationTestContent),
        "app.css.br": []byte("brotli-bytes-at-rest"),
        "plain.css":  representationTestContent,
    }

    server, _ := newFilesystemTestServer(t, files, configure)

    return server, files
}

func TestFileServer_ServesThePrecompressedSiblingTheClientAccepts(t *testing.T) {
    server, files := newSiblingTestServer(t, nil)

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip")
    if http.StatusOK != statusCode || false == bytes.Equal(files["app.css.gz"], body) {
        t.Fatalf("expected the gzip sibling's bytes, got %d", statusCode)
    }

    if "gzip" != headers.Get("Content-Encoding") || false == strings.HasPrefix(headers.Get("Content-Type"), "text/css") || "Accept-Encoding" != headers.Get("Vary") {
        t.Fatalf("unexpected sibling headers: %v", headers)
    }

    if formatContentLength(int64(len(files["app.css.gz"]))) != headers.Get("Content-Length") {
        t.Fatalf("expected the sibling's length, got %q", headers.Get("Content-Length"))
    }

    _, identityHeaders, identityBody := serveReaderTest(t, server, http.MethodGet, "/app.css")
    if "" != identityHeaders.Get("Content-Encoding") || false == bytes.Equal(representationTestContent, identityBody) || "Accept-Encoding" != identityHeaders.Get("Vary") {
        t.Fatalf("expected identity with Vary without Accept-Encoding, got %v", identityHeaders)
    }
}

func TestFileServer_PrefersBrotliAndHonoursTheClientsQuality(t *testing.T) {
    server, _ := newSiblingTestServer(t, nil)

    for _, testCase := range []struct {
        acceptEncoding string
        expected       string
    }{
        {"gzip, br", "br"},
        {"br;q=0.1, gzip", "gzip"},
        {"gzip;q=0", ""},
        {"*", "br"},
        {"identity", ""},
    } {
        _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", testCase.acceptEncoding)
        if testCase.expected != headers.Get("Content-Encoding") {
            t.Fatalf("%q: expected %q, got %q", testCase.acceptEncoding, testCase.expected, headers.Get("Content-Encoding"))
        }
    }
}

func TestFileServer_TheEntityTagIsPerEncoding(t *testing.T) {
    server, _ := newSiblingTestServer(t, nil)

    _, identity, _ := serveReaderTest(t, server, http.MethodHead, "/app.css")
    _, gzipHeaders, _ := serveReaderTest(t, server, http.MethodHead, "/app.css", "Accept-Encoding", "gzip")
    _, brotliHeaders, _ := serveReaderTest(t, server, http.MethodHead, "/app.css", "Accept-Encoding", "br")

    identityTag, gzipTag, brotliTag := identity.Get("ETag"), gzipHeaders.Get("ETag"), brotliHeaders.Get("ETag")
    if identityTag == gzipTag || gzipTag == brotliTag || identityTag == brotliTag {
        t.Fatalf("expected three distinct tags, got %s %s %s", identityTag, gzipTag, brotliTag)
    }

    if false == strings.HasSuffix(gzipTag, `-gzip"`) || false == strings.HasSuffix(brotliTag, `-br"`) || true == strings.HasPrefix(gzipTag, "W/") {
        t.Fatalf("expected strong tags carrying their coding, got %s %s", gzipTag, brotliTag)
    }

    statusCode, _, _ := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip", "If-None-Match", identityTag)
    if http.StatusOK != statusCode {
        t.Fatalf("expected the identity tag not to validate the gzip answer, got %d", statusCode)
    }

    statusCode, notModifiedHeaders, _ := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip", "If-None-Match", gzipTag)
    if http.StatusNotModified != statusCode || "Accept-Encoding" != notModifiedHeaders.Get("Vary") || "" != notModifiedHeaders.Get("Content-Encoding") {
        t.Fatalf("expected the gzip tag to answer 304 with Vary, got %d %v", statusCode, notModifiedHeaders)
    }
}

func TestFileServer_ARangeOverGzipIsARangeOfTheGzipBytes(t *testing.T) {
    server, files := newSiblingTestServer(t, nil)

    for _, testCase := range []struct {
        coding  string
        sibling string
    }{
        {"gzip", "app.css.gz"},
        {"br", "app.css.br"},
    } {
        sibling := files[testCase.sibling]

        statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", testCase.coding, "Range", "bytes=2-9")
        if http.StatusPartialContent != statusCode || testCase.coding != headers.Get("Content-Encoding") || false == bytes.Equal(sibling[2:10], body) {
            t.Fatalf("%s: expected the sibling's slice, got %d %v", testCase.coding, statusCode, headers)
        }

        if "bytes 2-9/"+formatContentLength(int64(len(sibling))) != headers.Get("Content-Range") {
            t.Fatalf("%s: expected the range over the sibling's size, got %q", testCase.coding, headers.Get("Content-Range"))
        }
    }
}

func TestFileServer_IfRangeOverGzipTakesTheGzipTagOnly(t *testing.T) {
    server, files := newSiblingTestServer(t, nil)

    _, identity, _ := serveReaderTest(t, server, http.MethodHead, "/app.css")
    _, gzipHeaders, _ := serveReaderTest(t, server, http.MethodHead, "/app.css", "Accept-Encoding", "gzip")

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip", "Range", "bytes=0-3", "If-Range", identity.Get("ETag"))
    if http.StatusOK != statusCode || "gzip" != headers.Get("Content-Encoding") || false == bytes.Equal(files["app.css.gz"], body) {
        t.Fatalf("expected the identity tag to answer the whole coded 200, got %d", statusCode)
    }

    statusCode, _, _ = serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip", "Range", "bytes=0-3", "If-Range", gzipHeaders.Get("ETag"))
    if http.StatusPartialContent != statusCode {
        t.Fatalf("expected the gzip tag to admit the range, got %d", statusCode)
    }
}

func TestFileServer_AMultiRangeOverACodedFileIsAnsweredWhole(t *testing.T) {
    server, files := newSiblingTestServer(t, func(config *Config) { config.Range.CoalesceGap = bound.Of(0) })

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip", "Range", "bytes=0-1,20-21")
    if http.StatusOK != statusCode || "gzip" != headers.Get("Content-Encoding") || false == bytes.Equal(files["app.css.gz"], body) || "" != headers.Get("Content-Range") {
        t.Fatalf("expected the whole coded 200, got %d %v", statusCode, headers)
    }
}

func TestFileServer_WithoutASiblingTheRangeIsOfTheIdentityBytes(t *testing.T) {
    server, _ := newSiblingTestServer(t, nil)

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/plain.css", "Accept-Encoding", "gzip, br", "Range", "bytes=0-3")
    if http.StatusPartialContent != statusCode || "" != headers.Get("Content-Encoding") || "body" != string(body) {
        t.Fatalf("expected an identity 206, got %d %v %q", statusCode, headers, body)
    }
}

func TestFileServer_PrecompressedDisabledServesIdentityAndNoVary(t *testing.T) {
    server, _ := newSiblingTestServer(t, func(config *Config) { config.Precompressed.Disabled = true })

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip, br")
    if "" != headers.Get("Content-Encoding") || "" != headers.Get("Vary") || false == bytes.Equal(representationTestContent, body) {
        t.Fatalf("expected identity with no Vary, got %v", headers)
    }
}

func TestFileServer_AnEncodingListLimitsTheSiblingsLookedFor(t *testing.T) {
    server, _ := newSiblingTestServer(t, func(config *Config) { config.Precompressed.EncodingList = []Encoding{EncodingGzip} })

    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "br, gzip")
    if "gzip" != headers.Get("Content-Encoding") {
        t.Fatalf("expected the listed coding alone, got %q", headers.Get("Content-Encoding"))
    }
}

func TestFileServer_ASiblingRequestedByNameLooksForNoSibling(t *testing.T) {
    files := map[string][]byte{
        "app.css.gz":    gzipTestBytes(t, representationTestContent),
        "app.css.gz.gz": []byte("never"),
    }
    server, _ := newFilesystemTestServer(t, files, nil)

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css.gz", "Accept-Encoding", "gzip")
    if "" != headers.Get("Content-Encoding") || false == bytes.Equal(files["app.css.gz"], body) {
        t.Fatalf("expected the named file served as it is, got %v", headers)
    }
}

func TestFileServer_ASiblingThatIsADirectoryIsNotServed(t *testing.T) {
    server, _ := newFilesystemTestServer(t, map[string][]byte{"app.css": representationTestContent, "app.css.gz/inner.txt": []byte("x")}, nil)

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip")
    if "" != headers.Get("Content-Encoding") || false == bytes.Equal(representationTestContent, body) {
        t.Fatalf("expected identity, the directory sibling skipped, got %v", headers)
    }
}

func TestFileServer_ASiblingOutsideTheServedDirectoryIsNotServed(t *testing.T) {
    server, directory := newFilesystemTestServer(t, map[string][]byte{"app.css": representationTestContent}, nil)

    outside := filepath.Join(t.TempDir(), "secret.gz")
    if writeErr := os.WriteFile(outside, []byte("outside"), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if linkErr := os.Symlink(outside, filepath.Join(directory, "app.css.gz")); nil != linkErr {
        t.Fatalf("symlink: %v", linkErr)
    }

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.css", "Accept-Encoding", "gzip")
    if "" != headers.Get("Content-Encoding") || false == bytes.Equal(representationTestContent, body) {
        t.Fatalf("expected identity, the sibling resolving outside refused, got %v", headers)
    }
}

func TestFileServer_Embedded_TheSiblingTagIsADigestOfItsBytes(t *testing.T) {
    tagOf := func(siblingBytes []byte) string {
        server := NewFileServer(Config{
            Mode: ModeEmbedded,
            FileSystem: fstest.MapFS{
                "app.css":    &fstest.MapFile{Data: representationTestContent},
                "app.css.gz": &fstest.MapFile{Data: siblingBytes},
            },
        })

        _, headers, _ := serveReaderTest(t, server, http.MethodHead, "/app.css", "Accept-Encoding", "gzip")

        return headers.Get("ETag")
    }

    first := tagOf([]byte("gzip-one"))
    second := tagOf([]byte("gzip-two"))

    if first == second || false == strings.HasSuffix(first, `-gzip"`) || false == strings.HasPrefix(first, `"8-`) {
        t.Fatalf("expected a size and digest tag per sibling's bytes, got %s and %s", first, second)
    }
}
