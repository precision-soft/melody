package static

import (
    "bytes"
    "compress/gzip"
    "context"
    "errors"
    "io"
    "net/http"
    "os"
    "path/filepath"
    "runtime"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "testing/fstest"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/bootseam"
    "github.com/precision-soft/melody/v4/logging"
)

var compressedCacheTestContent = []byte(strings.Repeat("function melody() { return 1; }\n", 100))

func newCompressedCacheTestServer(t *testing.T, files map[string][]byte, configure func(config *CompressedCacheConfig)) (*FileServer, string, string) {
    t.Helper()

    cacheDirectory := t.TempDir()

    server, publicDirectory := newFilesystemTestServer(t, files, func(config *Config) {
        config.CompressedCache = CompressedCacheConfig{Enabled: true, Directory: cacheDirectory}
        if nil != configure {
            configure(&config.CompressedCache)
        }
    })

    return server, publicDirectory, cacheDirectory
}

func countCompressedCacheWrites(cache *compressedCache) *atomic.Int64 {
    writes := &atomic.Int64{}
    createTemporary := cache.createTemporary
    cache.createTemporary = func(directory string, pattern string) (*os.File, error) {
        writes.Add(1)

        return createTemporary(directory, pattern)
    }

    return writes
}

func compressedCacheEntries(t *testing.T, cacheDirectory string) []string {
    t.Helper()

    entries, readErr := os.ReadDir(cacheDirectory)
    if nil != readErr {
        t.Fatalf("read dir: %v", readErr)
    }

    names := make([]string, 0, len(entries))
    for _, entry := range entries {
        names = append(names, entry.Name())
    }

    return names
}

func gunzipTestBytes(t *testing.T, content []byte) ([]byte, *gzip.Reader) {
    t.Helper()

    reader, readerErr := gzip.NewReader(bytes.NewReader(content))
    if nil != readerErr {
        t.Fatalf("gzip reader: %v", readerErr)
    }

    decoded, decodeErr := io.ReadAll(reader)
    if nil != decodeErr {
        t.Fatalf("gunzip: %v", decodeErr)
    }

    return decoded, reader
}

func TestCompressedCache_IsOffByDefault(t *testing.T) {
    server, _ := newFilesystemTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if nil != server.compressedCache || "" != headers.Get("Content-Encoding") || false == bytes.Equal(compressedCacheTestContent, body) {
        t.Fatalf("expected identity with no cache, got %v", headers)
    }
}

func TestCompressedCache_AFirstRequestWritesTheEntryAndASecondServesItWithoutCompressing(t *testing.T) {
    server, _, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    writes := countCompressedCacheWrites(server.compressedCache)

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if http.StatusOK != statusCode || "gzip" != headers.Get("Content-Encoding") || "Accept-Encoding" != headers.Get("Vary") || "bytes" != headers.Get("Accept-Ranges") {
        t.Fatalf("expected a gzip 200 advertising ranges, got %d %v", statusCode, headers)
    }

    decoded, reader := gunzipTestBytes(t, body)
    if false == bytes.Equal(compressedCacheTestContent, decoded) || "" != reader.Name || false == reader.ModTime.IsZero() {
        t.Fatalf("expected the source's bytes under a header with no name and no time")
    }

    if false == strings.HasSuffix(headers.Get("ETag"), `-gzip"`) || true == strings.HasPrefix(headers.Get("ETag"), "W/") {
        t.Fatalf("expected a strong gzip tag, got %s", headers.Get("ETag"))
    }

    names := compressedCacheEntries(t, cacheDirectory)
    if 1 != len(names) || false == compressedCacheEntryName.MatchString(names[0]) {
        t.Fatalf("expected one entry, got %v", names)
    }

    _, secondHeaders, secondBody := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if 1 != writes.Load() || false == bytes.Equal(body, secondBody) || headers.Get("ETag") != secondHeaders.Get("ETag") {
        t.Fatalf("expected the second request served from the entry, %d compressions", writes.Load())
    }

    if statusCode, _, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip", "If-None-Match", headers.Get("ETag")); http.StatusNotModified != statusCode {
        t.Fatalf("expected the entry's tag to answer 304, got %d", statusCode)
    }
}

func TestCompressedCache_TheTagIsADigestOfTheCompressedBytesAfterARestart(t *testing.T) {
    server, publicDirectory, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")

    restarted := NewFileServer(Config{Mode: ModeFilesystem, PublicDirectory: publicDirectory, CompressedCache: CompressedCacheConfig{Enabled: true, Directory: cacheDirectory}})
    restartedWrites := countCompressedCacheWrites(restarted.compressedCache)
    _, restartedHeaders, _ := serveReaderTest(t, restarted, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")

    if headers.Get("ETag") != restartedHeaders.Get("ETag") || 0 != restartedWrites.Load() {
        t.Fatalf("expected the swept entry served under the same tag without compressing, got %s and %s", headers.Get("ETag"), restartedHeaders.Get("ETag"))
    }
}

func TestCompressedCache_AChangedSourceGivesANewEntry(t *testing.T) {
    server, publicDirectory, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    _, first, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")

    changed := bytes.ToUpper(compressedCacheTestContent)
    sourcePath := filepath.Join(publicDirectory, "app.js")
    if writeErr := os.WriteFile(sourcePath, changed, 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
    _ = os.Chtimes(sourcePath, time.Now().Add(time.Minute), time.Now().Add(time.Minute))

    _, second, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    decoded, _ := gunzipTestBytes(t, body)

    if first.Get("ETag") == second.Get("ETag") || false == bytes.Equal(changed, decoded) || 2 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected a new entry for the changed source")
    }
}

func TestCompressedCache_ARangeOverTheCachedGzip(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    _, _, whole := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip", "Range", "bytes=0-15")
    if http.StatusPartialContent != statusCode || "gzip" != headers.Get("Content-Encoding") || false == bytes.Equal(whole[:16], body) {
        t.Fatalf("expected the first 16 cached bytes, got %d %v", statusCode, headers)
    }

    if "bytes 0-15/"+formatContentLength(int64(len(whole))) != headers.Get("Content-Range") {
        t.Fatalf("unexpected range %q", headers.Get("Content-Range"))
    }
}

func TestCompressedCache_AFileAboveMaxFileBytesIsServedIdentity(t *testing.T) {
    server, _, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, func(config *CompressedCacheConfig) {
        config.MaxFileBytes = bound.Of(len(compressedCacheTestContent) - 1)
    })

    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if "" != headers.Get("Content-Encoding") || 0 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected identity and no entry above the cap, got %v", headers)
    }

    atCap, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, func(config *CompressedCacheConfig) {
        config.MaxFileBytes = bound.Of(len(compressedCacheTestContent))
    })
    if _, atCapHeaders, _ := serveReaderTest(t, atCap, http.MethodGet, "/app.js", "Accept-Encoding", "gzip"); "gzip" != atCapHeaders.Get("Content-Encoding") {
        t.Fatalf("expected a file at the cap compressed")
    }
}

func TestCompressedCache_TheSharedRulesDecideWhatIsCompressed(t *testing.T) {
    files := map[string][]byte{
        "app.js":    compressedCacheTestContent,
        "small.js":  []byte("tiny"),
        "photo.png": compressedCacheTestContent,
    }
    server, _, cacheDirectory := newCompressedCacheTestServer(t, files, nil)

    for _, testCase := range []struct {
        target         string
        acceptEncoding string
        expected       string
    }{
        {"/small.js", "gzip", ""},
        {"/photo.png", "gzip", ""},
        {"/app.js", "gzip;q=0", ""},
        {"/app.js", "br", ""},
        {"/app.js", "*", "gzip"},
    } {
        _, headers, _ := serveReaderTest(t, server, http.MethodGet, testCase.target, "Accept-Encoding", testCase.acceptEncoding, "Authorization", "Bearer token")
        if testCase.expected != headers.Get("Content-Encoding") {
            t.Fatalf("%s %q: expected %q, got %q", testCase.target, testCase.acceptEncoding, testCase.expected, headers.Get("Content-Encoding"))
        }
    }

    if 1 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected one entry, got %v", compressedCacheEntries(t, cacheDirectory))
    }
}

func TestCompressedCache_ASiblingKeepsPriority(t *testing.T) {
    sibling := gzipTestBytes(t, compressedCacheTestContent)
    server, _, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent, "app.js.gz": sibling}, nil)

    _, _, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if false == bytes.Equal(sibling, body) || 0 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected the sibling served and no entry written")
    }
}

func TestCompressedCache_EvictsTheLeastRecentlyServedPastTheTotal(t *testing.T) {
    files := map[string][]byte{
        "a.js": compressedCacheTestContent,
        "b.js": append([]byte("b"), compressedCacheTestContent...),
        "c.js": append([]byte("c"), compressedCacheTestContent...),
    }

    probe, _, probeDirectory := newCompressedCacheTestServer(t, map[string][]byte{"a.js": compressedCacheTestContent}, nil)
    serveReaderTest(t, probe, http.MethodGet, "/a.js", "Accept-Encoding", "gzip")
    entryInfo, _ := os.Stat(filepath.Join(probeDirectory, compressedCacheEntries(t, probeDirectory)[0]))

    server, _, cacheDirectory := newCompressedCacheTestServer(t, files, func(config *CompressedCacheConfig) {
        config.MaxTotalBytes = bound.Of(int(entryInfo.Size())*2 + 4)
    })
    writes := countCompressedCacheWrites(server.compressedCache)

    serveReaderTest(t, server, http.MethodGet, "/a.js", "Accept-Encoding", "gzip")
    serveReaderTest(t, server, http.MethodGet, "/b.js", "Accept-Encoding", "gzip")
    serveReaderTest(t, server, http.MethodGet, "/a.js", "Accept-Encoding", "gzip")
    serveReaderTest(t, server, http.MethodGet, "/c.js", "Accept-Encoding", "gzip")

    if 2 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected two entries past the total, got %v", compressedCacheEntries(t, cacheDirectory))
    }

    compressions := writes.Load()
    serveReaderTest(t, server, http.MethodGet, "/a.js", "Accept-Encoding", "gzip")
    if compressions != writes.Load() {
        t.Fatalf("expected the recently served entry kept")
    }

    serveReaderTest(t, server, http.MethodGet, "/b.js", "Accept-Encoding", "gzip")
    if compressions+1 != writes.Load() {
        t.Fatalf("expected the least recently served entry evicted")
    }
}

func TestCompressedCache_TheBootSweepRemovesLeftoversAndEvictsPastTheTotal(t *testing.T) {
    cacheDirectory := t.TempDir()
    entryA := strings.Repeat("a", 64) + "-10-1.gz"
    entryB := strings.Repeat("b", 64) + "-10-2.gz"
    for name, age := range map[string]time.Duration{entryA: 2 * time.Hour, entryB: time.Hour, compressedCacheTemporaryPrefix + "x": 0, "unrelated.txt": 0} {
        entryPath := filepath.Join(cacheDirectory, name)
        _ = os.WriteFile(entryPath, bytes.Repeat([]byte("z"), 100), 0o644)
        _ = os.Chtimes(entryPath, time.Now().Add(-age), time.Now().Add(-age))
    }

    NewFileServer(Config{
        Mode:            ModeEmbedded,
        FileSystem:      fstest.MapFS{},
        CompressedCache: CompressedCacheConfig{Enabled: true, Directory: cacheDirectory, MaxTotalBytes: bound.Of(150)},
    })

    names := compressedCacheEntries(t, cacheDirectory)
    if 2 != len(names) || false == strings.Contains(strings.Join(names, ","), entryB) || false == strings.Contains(strings.Join(names, ","), "unrelated.txt") {
        t.Fatalf("expected the oldest entry and the leftover removed, the foreign file kept, got %v", names)
    }
}

func TestCompressedCache_SimultaneousRequestsCompressOnce(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": bytes.Repeat(compressedCacheTestContent, 200)}, nil)
    writes := countCompressedCacheWrites(server.compressedCache)

    var waitGroup sync.WaitGroup
    start := make(chan struct{})
    encodings := make(chan string, 16)

    for index := 0; index < 16; index = index + 1 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            <-start

            _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
            encodings <- headers.Get("Content-Encoding")
        }()
    }

    close(start)
    waitGroup.Wait()
    close(encodings)

    for encoding := range encodings {
        if "gzip" != encoding {
            t.Fatalf("expected every request served gzip, got %q", encoding)
        }
    }

    if 1 != writes.Load() {
        t.Fatalf("expected one compression, got %d", writes.Load())
    }
}

func TestCompressedCache_ARequestFindingEverySlotTakenIsServedIdentity(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, func(config *CompressedCacheConfig) {
        config.MaxConcurrentCompressions = bound.Of(1)
    })
    writes := countCompressedCacheWrites(server.compressedCache)

    server.compressedCache.slots <- struct{}{}

    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if "" != headers.Get("Content-Encoding") || 0 != writes.Load() {
        t.Fatalf("expected identity while every slot is taken, got %v", headers)
    }

    <-server.compressedCache.slots
}

func TestCompressedCache_AnUnwritableDirectoryServesIdentityAndIsReported(t *testing.T) {
    missing := filepath.Join(t.TempDir(), "missing")
    config := Config{
        Mode:            ModeEmbedded,
        FileSystem:      fstest.MapFS{"app.js": &fstest.MapFile{Data: compressedCacheTestContent}},
        CompressedCache: CompressedCacheConfig{Enabled: true, Directory: missing},
    }

    if nil == CompressedCacheUnavailable(bootseam.NewToken(), config) {
        t.Fatalf("expected the missing directory reported")
    }

    server := NewFileServer(config)
    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if "" != headers.Get("Content-Encoding") || "Accept-Encoding" != headers.Get("Vary") {
        t.Fatalf("expected identity, got %v", headers)
    }

    readOnly := t.TempDir()
    _ = os.Chmod(readOnly, 0o500)
    defer func() {
        _ = os.Chmod(readOnly, 0o700)
    }()

    config.CompressedCache.Directory = readOnly
    if nil == CompressedCacheUnavailable(bootseam.NewToken(), config) && 0 != os.Geteuid() {
        t.Fatalf("expected the unwritable directory reported")
    }

    config.CompressedCache.Directory = t.TempDir()
    if nil != CompressedCacheUnavailable(bootseam.NewToken(), config) || nil != CompressedCacheUnavailable(bootseam.NewToken(), Config{}) {
        t.Fatalf("expected a usable directory and a disabled cache to report nothing")
    }
}

func TestCompressedCache_Embedded_TheEntryIsKeyedOnTheContentDigest(t *testing.T) {
    cacheDirectory := t.TempDir()
    serve := func(content []byte) {
        server := NewFileServer(Config{
            Mode:            ModeEmbedded,
            FileSystem:      fstest.MapFS{"app.js": &fstest.MapFile{Data: content}},
            CompressedCache: CompressedCacheConfig{Enabled: true, Directory: cacheDirectory},
        })

        serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    }

    serve(compressedCacheTestContent)
    serve(bytes.ToUpper(compressedCacheTestContent))
    serve(compressedCacheTestContent)

    if 2 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected one entry per content, got %v", compressedCacheEntries(t, cacheDirectory))
    }
}

func TestCompressedCache_TheRefusalsNameTheirField(t *testing.T) {
    publicDirectory := t.TempDir()
    filesystem := func(configure func(cache *CompressedCacheConfig)) Config {
        config := Config{Mode: ModeFilesystem, PublicDirectory: publicDirectory, CompressedCache: CompressedCacheConfig{Enabled: true, Directory: t.TempDir()}}
        configure(&config.CompressedCache)

        return config
    }

    cases := []struct {
        configure func(cache *CompressedCacheConfig)
        message   string
        field     string
    }{
        {func(cache *CompressedCacheConfig) { cache.Directory = " " }, "the compressed cache directory is empty", "Config.CompressedCache.Directory"},
        {func(cache *CompressedCacheConfig) { cache.Directory = filepath.Join(publicDirectory, "cache") }, "the compressed cache directory is inside the public directory", "Config.CompressedCache.Directory"},
        {func(cache *CompressedCacheConfig) { cache.MaxFileBytes = bound.UnlimitedCount() }, "the limit does not admit unlimited", "CompressedCacheConfig.MaxFileBytes"},
        {func(cache *CompressedCacheConfig) { cache.MaxTotalBytes = bound.Of(0) }, "the limit is below its minimum", "CompressedCacheConfig.MaxTotalBytes"},
        {func(cache *CompressedCacheConfig) { cache.MaxConcurrentCompressions = bound.UnlimitedCount() }, "the limit does not admit unlimited", "CompressedCacheConfig.MaxConcurrentCompressions"},
        {func(cache *CompressedCacheConfig) { cache.MinSize = bound.Of(0) }, "the limit is below its minimum", "CompressedCacheConfig.MinSize"},
        {func(cache *CompressedCacheConfig) { cache.Level = 10 }, "the compression level is outside gzip's range", "CompressedCacheConfig.Level"},
        {func(cache *CompressedCacheConfig) { cache.WriteFailureBackoff = bound.Of(time.Millisecond) }, "the limit is below its minimum", "CompressedCacheConfig.WriteFailureBackoff"},
    }

    for _, testCase := range cases {
        assertRefusedNamingField(t, filesystem(testCase.configure), testCase.message, testCase.field)
    }
}

func TestCompressedCache_TheDefaults(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, nil, nil)
    cache := server.compressedCache

    if time.Minute != cache.writeFailureBackoff.Value || true == cache.writeFailureBackoff.Unlimited || 16*1024*1024 != cache.maxFileBytes || 256*1024*1024 != cache.maxTotalBytes || 4 != cap(cache.slots) || 1024 != cache.rules.MinimumSize || gzip.DefaultCompression != cache.level || 6 != len(cache.rules.ExcludedContentTypes) || false == cache.rules.CredentialsAdmitted {
        t.Fatalf("unexpected defaults: %+v", cache)
    }

    unlimited, _, _ := newCompressedCacheTestServer(t, nil, func(config *CompressedCacheConfig) { config.MaxTotalBytes = bound.UnlimitedCount() })
    if 0 <= unlimited.compressedCache.maxTotalBytes {
        t.Fatalf("expected an unlimited total admitted")
    }
}

func TestCompressedCache_AnEntryRemovedFromDiskIsWrittenAgain(t *testing.T) {
    server, _, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    writes := countCompressedCacheWrites(server.compressedCache)

    serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    for _, name := range compressedCacheEntries(t, cacheDirectory) {
        _ = os.Remove(filepath.Join(cacheDirectory, name))
    }

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    decoded, _ := gunzipTestBytes(t, body)

    if "gzip" != headers.Get("Content-Encoding") || false == bytes.Equal(compressedCacheTestContent, decoded) || 2 != writes.Load() || 1 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected the removed entry written again, got %v after %d compressions", headers, writes.Load())
    }
}

func TestCompressedCache_TwoFilesOfOneSizeAndTimeKeepTheirOwnEntries(t *testing.T) {
    files := map[string][]byte{
        "a.js": compressedCacheTestContent,
        "b.js": bytes.ToUpper(compressedCacheTestContent),
    }
    server, publicDirectory, cacheDirectory := newCompressedCacheTestServer(t, files, nil)

    instant := time.Unix(1700000000, 0)
    for name := range files {
        _ = os.Chtimes(filepath.Join(publicDirectory, name), instant, instant)
    }

    for name, content := range files {
        _, _, body := serveReaderTest(t, server, http.MethodGet, "/"+name, "Accept-Encoding", "gzip")
        if decoded, _ := gunzipTestBytes(t, body); false == bytes.Equal(content, decoded) {
            t.Fatalf("expected %s served its own bytes", name)
        }
    }

    if 2 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected one entry per path, got %v", compressedCacheEntries(t, cacheDirectory))
    }
}

func TestCompressedCache_ASourceChangedUnderTheSameSizeAndTimeIsNotServedTheOldEntryAfterARestart(t *testing.T) {
    server, publicDirectory, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    sourcePath := filepath.Join(publicDirectory, "app.js")
    normalised := time.Unix(1_600_000_000, 0)
    _ = os.Chtimes(sourcePath, normalised, normalised)

    serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")

    deployed := bytes.ToUpper(compressedCacheTestContent)
    if writeErr := os.WriteFile(sourcePath, deployed, 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
    _ = os.Chtimes(sourcePath, normalised, normalised)

    restarted := NewFileServer(Config{Mode: ModeFilesystem, PublicDirectory: publicDirectory, CompressedCache: CompressedCacheConfig{Enabled: true, Directory: cacheDirectory}})
    _, headers, body := serveReaderTest(t, restarted, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    decoded, _ := gunzipTestBytes(t, body)

    if "gzip" != headers.Get("Content-Encoding") || false == bytes.Equal(deployed, decoded) {
        t.Fatalf("expected the deployed bytes compressed, got the entry of the previous source")
    }
}

func TestCompressedCache_ASourceRewrittenUnderTheSameSizeAndTimeIsNotServedTheOldEntryWhileRunning(t *testing.T) {
    server, publicDirectory, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    sourcePath := filepath.Join(publicDirectory, "app.js")
    normalised := time.Unix(1_600_000_000, 0)
    _ = os.Chtimes(sourcePath, normalised, normalised)

    sourceInfo, statErr := os.Stat(sourcePath)
    if nil != statErr {
        t.Fatalf("stat: %v", statErr)
    }
    if _, reported := sourceChangeTime(sourceInfo); false == reported {
        t.Skip("the platform reports no inode change time")
    }

    serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")

    deployed := bytes.ToUpper(compressedCacheTestContent)
    if writeErr := os.WriteFile(sourcePath, deployed, 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
    _ = os.Chtimes(sourcePath, normalised, normalised)

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    decoded, _ := gunzipTestBytes(t, body)

    if "gzip" != headers.Get("Content-Encoding") || false == bytes.Equal(deployed, decoded) {
        t.Fatalf("expected the rewritten bytes compressed, got the entry of the previous source")
    }
}

func TestCompressedCache_AnEntryIsServedUnderTheSourcesModificationTime(t *testing.T) {
    server, publicDirectory, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    sourceTime := time.Unix(1_600_000_000, 0)
    _ = os.Chtimes(filepath.Join(publicDirectory, "app.js"), sourceTime, sourceTime)

    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if "gzip" != headers.Get("Content-Encoding") || sourceTime.UTC().Format(http.TimeFormat) != headers.Get("Last-Modified") {
        t.Fatalf("expected the entry served under the source's Last-Modified, got %q", headers.Get("Last-Modified"))
    }
}

func TestCompressedCache_AWaiterWhoseRequestEndedStopsWaiting(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache

    call := &compressedCacheCall{done: make(chan struct{})}
    cache.inFlight["entry.gz"] = call
    defer close(call.done)

    endedContext, cancel := context.WithCancel(context.Background())
    cancel()

    answered := make(chan bool, 1)
    go func() {
        _, _, _, found := cache.open(endedContext, "entry.gz", nil, logging.NewNopLogger())
        answered <- found
    }()

    select {
    case found := <-answered:
        if true == found {
            t.Fatalf("expected the ended request served identity")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("the waiter kept waiting on another request's compression after its own request ended")
    }
}

func TestCompressedCache_TheBootSweepLeavesATemporaryAnotherWriterHolds(t *testing.T) {
    if false == internal.ExclusiveFileLockSupported {
        t.Skip("no advisory lock on this platform")
    }

    cacheDirectory := t.TempDir()
    temporaryPath := filepath.Join(cacheDirectory, compressedCacheTemporaryPrefix+"live")
    _ = os.WriteFile(temporaryPath, []byte("partial"), 0o600)

    held, lockErr := internal.TryExclusiveFileLock(temporaryPath, 0o600)
    if nil != lockErr {
        t.Fatalf("lock: %v", lockErr)
    }
    defer func() {
        _ = held.Close()
    }()

    NewFileServer(Config{Mode: ModeEmbedded, FileSystem: fstest.MapFS{}, CompressedCache: CompressedCacheConfig{Enabled: true, Directory: cacheDirectory}})

    if _, statErr := os.Stat(temporaryPath); nil != statErr {
        t.Fatalf("expected the live temporary kept, got %v", statErr)
    }
}

func TestCompressedCache_AnEntryAnotherProcessWroteIsAdoptedWithinTheTotal(t *testing.T) {
    large := bytes.Repeat([]byte("melody static compressed cache adoption "), 200)
    server, publicDirectory, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"first.js": compressedCacheTestContent, "second.js": large}, func(config *CompressedCacheConfig) {
        config.MaxTotalBytes = bound.Of(120)
    })
    cache := server.compressedCache

    serveReaderTest(t, server, http.MethodGet, "/first.js", "Accept-Encoding", "gzip")

    secondInfo, _ := os.Stat(filepath.Join(publicDirectory, "second.js"))
    secondName, _ := cache.entryName(context.Background(), "second.js", secondInfo, func() (io.ReadCloser, error) {
        return io.NopCloser(bytes.NewReader(large)), nil
    })
    compressed := bytes.Buffer{}
    writer := gzip.NewWriter(&compressed)
    _, _ = writer.Write(large)
    _ = writer.Close()
    _ = os.WriteFile(filepath.Join(cacheDirectory, secondName), compressed.Bytes(), 0o644)

    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/second.js", "Accept-Encoding", "gzip")
    if "gzip" != headers.Get("Content-Encoding") {
        t.Fatalf("expected the adopted entry served gzip")
    }

    cache.mutex.Lock()
    totalBytes := cache.totalBytes
    cache.mutex.Unlock()

    if totalBytes > 120 || 1 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected the adoption to evict past the total, %d bytes counted over %v", totalBytes, compressedCacheEntries(t, cacheDirectory))
    }
}

func TestCompressedCache_ASweepBetweenTheTemporarysCreationAndItsLockLeavesNoEmptyEntry(t *testing.T) {
    if false == internal.ExclusiveFileLockSupported {
        t.Skip("no advisory lock on this platform")
    }

    server, _, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    server.compressedCache.createTemporary = func(directory string, pattern string) (*os.File, error) {
        temporary, createErr := os.CreateTemp(directory, pattern)
        if nil == createErr {
            removeAbandonedCompressedCacheTemporary(temporary.Name())
        }

        return temporary, createErr
    }

    _, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if "gzip" == headers.Get("Content-Encoding") {
        decoded, _ := gunzipTestBytes(t, body)
        if false == bytes.Equal(compressedCacheTestContent, decoded) {
            t.Fatalf("expected the source's bytes, got %d bytes", len(decoded))
        }
    } else if false == bytes.Equal(compressedCacheTestContent, body) {
        t.Fatalf("expected identity, got %d bytes", len(body))
    }

    for _, name := range compressedCacheEntries(t, cacheDirectory) {
        entryInfo, _ := os.Stat(filepath.Join(cacheDirectory, name))
        if nil != entryInfo && 0 == entryInfo.Size() {
            t.Fatalf("expected no empty entry, got %s", name)
        }
    }
}

func TestCompressedCache_TheSourceIsDigestedWithoutHoldingItWhole(t *testing.T) {
    content := bytes.Repeat([]byte("melody compressed cache source "), 8<<20/31)
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": content}, nil)

    var before runtime.MemStats
    runtime.ReadMemStats(&before)
    _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    var after runtime.MemStats
    runtime.ReadMemStats(&after)

    if "gzip" != headers.Get("Content-Encoding") || after.TotalAlloc-before.TotalAlloc > 4<<20 {
        t.Fatalf("expected a gzip entry written in under 4 MiB of allocation, got %v after %d bytes", headers, after.TotalAlloc-before.TotalAlloc)
    }
}

func TestCompressedCache_ASourceRewrittenAfterItsDigestIsNotStoredUnderIt(t *testing.T) {
    server, publicDirectory, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache

    sourceInfo, _ := os.Stat(filepath.Join(publicDirectory, "app.js"))
    name, named := cache.entryName(context.Background(), "app.js", sourceInfo, func() (io.ReadCloser, error) {
        return io.NopCloser(bytes.NewReader(compressedCacheTestContent)), nil
    })
    if false == named {
        t.Fatalf("expected a name")
    }

    rewritten := bytes.ToUpper(compressedCacheTestContent)
    _, _, _, found := cache.open(context.Background(), name, func() (io.ReadCloser, error) {
        return io.NopCloser(bytes.NewReader(rewritten)), nil
    }, logging.NewNopLogger())

    if true == found || 0 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected no entry under the digest of the bytes read first, got %v", compressedCacheEntries(t, cacheDirectory))
    }
}

func TestCompressedCache_AFailedWriteIsNotTriedAgainBeforeTheBackoff(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent, "other.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache

    clock := time.Unix(1_800_000_000, 0)
    cache.now = func() time.Time {
        return clock
    }

    attempts := 0
    failing := true
    cache.createTemporary = func(directory string, pattern string) (*os.File, error) {
        attempts = attempts + 1
        if true == failing {
            return nil, os.ErrPermission
        }

        return os.CreateTemp(directory, pattern)
    }

    for _, target := range []string{"/app.js", "/app.js", "/other.js"} {
        if _, headers, _ := serveReaderTest(t, server, http.MethodGet, target, "Accept-Encoding", "gzip"); "" != headers.Get("Content-Encoding") {
            t.Fatalf("expected identity while the directory refuses, got %v", headers)
        }
    }

    if 1 != attempts {
        t.Fatalf("expected one write tried within the backoff, got %d", attempts)
    }

    failing = false
    clock = clock.Add(time.Minute)

    if _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip"); "gzip" != headers.Get("Content-Encoding") || 2 != attempts {
        t.Fatalf("expected a write tried again once the backoff ran, got %v after %d attempts", headers, attempts)
    }
}

func TestCompressedCache_ARefusalOfOneFileArmsNoBackoff(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent, "other.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache
    writes := countCompressedCacheWrites(cache)

    cache.maxTotalBytes = 1
    if _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip"); "" != headers.Get("Content-Encoding") || 1 != writes.Load() {
        t.Fatalf("expected an entry larger than the cache served identity after one write, got %v after %d writes", headers, writes.Load())
    }

    cache.maxTotalBytes = -1
    if _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/other.js", "Accept-Encoding", "gzip"); "gzip" != headers.Get("Content-Encoding") || 2 != writes.Load() {
        t.Fatalf("expected another file written at once, got %v after %d writes", headers, writes.Load())
    }
}

func TestRemoveAbandonedCompressedCacheTemporary_ALockRefusedForAnyReasonLeavesTheFile(t *testing.T) {
    temporaryPath := filepath.Join(t.TempDir(), compressedCacheTemporaryPrefix+"live")
    if writeErr := os.WriteFile(temporaryPath, []byte("partial"), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    lock := lockCompressedCacheTemporary
    t.Cleanup(func() {
        lockCompressedCacheTemporary = lock
    })
    lockCompressedCacheTemporary = func(file *os.File) error {
        return errors.New("bad file descriptor")
    }

    removeAbandonedCompressedCacheTemporary(temporaryPath)
    if _, statErr := os.Stat(temporaryPath); nil != statErr {
        t.Fatalf("expected a temporary whose lock was refused left in place, got %v", statErr)
    }

    lockCompressedCacheTemporary = lock
    removeAbandonedCompressedCacheTemporary(temporaryPath)
    if _, statErr := os.Stat(temporaryPath); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected an abandoned temporary removed once locked, got %v", statErr)
    }
}

func TestCompressedCache_ADateIfRangeNeverAdmitsARangeOverTheGzipEntry(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    server.config.weakEtag = true

    _, identityHeaders, _ := serveReaderTest(t, server, http.MethodGet, "/app.js")

    statusCode, headers, body := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip", "Range", "bytes=10-19", "If-Range", identityHeaders.Get("Last-Modified"))
    if http.StatusOK != statusCode || "gzip" != headers.Get("Content-Encoding") {
        t.Fatalf("expected the whole gzip entry, got %d %v", statusCode, headers)
    }

    if decoded, _ := gunzipTestBytes(t, body); false == bytes.Equal(compressedCacheTestContent, decoded) {
        t.Fatalf("expected the whole source")
    }

    if statusCode, _, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Range", "bytes=10-19", "If-Range", identityHeaders.Get("Last-Modified")); http.StatusPartialContent != statusCode {
        t.Fatalf("expected the identity range admitted by its date, got %d", statusCode)
    }
}

func TestCompressedCache_AProbeAnotherSweepRemovedStillFindsTheDirectoryWritable(t *testing.T) {
    probeErr := probeCompressedCacheDirectoryCreating(t.TempDir(), func(directory string, pattern string) (*os.File, error) {
        probe, createErr := os.CreateTemp(directory, pattern)
        if nil == createErr {
            _ = os.Remove(probe.Name())
        }

        return probe, createErr
    })

    if nil != probeErr {
        t.Fatalf("expected the directory found writable, got %v", probeErr)
    }
}

func TestCompressedCache_SimultaneousColdRequestsDigestTheSourceOnce(t *testing.T) {
    server, publicDirectory, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache

    sourceInfo, _ := os.Stat(filepath.Join(publicDirectory, "app.js"))

    reads := atomic.Int64{}
    firstOpened := make(chan struct{})
    release := make(chan struct{})
    openSource := func() (io.ReadCloser, error) {
        if 1 == reads.Add(1) {
            close(firstOpened)
        }
        <-release

        return io.NopCloser(bytes.NewReader(compressedCacheTestContent)), nil
    }

    names := make([]string, 8)
    group := sync.WaitGroup{}
    group.Add(1)
    go func() {
        defer group.Done()
        names[0], _ = cache.entryName(context.Background(), "app.js", sourceInfo, openSource)
    }()
    <-firstOpened

    for index := 1; index < len(names); index++ {
        group.Add(1)
        go func() {
            defer group.Done()
            names[index], _ = cache.entryName(context.Background(), "app.js", sourceInfo, openSource)
        }()
    }

    time.Sleep(50 * time.Millisecond)
    close(release)
    group.Wait()

    if 1 != reads.Load() {
        t.Fatalf("expected one read of the source for simultaneous cold requests, got %d", reads.Load())
    }

    for _, name := range names {
        if "" == name || names[0] != name {
            t.Fatalf("expected every request named the one entry, got %v", names)
        }
    }
}

func TestCompressedCache_AnEntryLargerThanTheCacheIsNotCompressedAgainBeforeTheBackoff(t *testing.T) {
    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache
    writes := countCompressedCacheWrites(cache)

    clock := time.Unix(1_800_000_000, 0)
    cache.now = func() time.Time {
        return clock
    }

    cache.maxTotalBytes = 1
    for range 3 {
        if _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip"); "" != headers.Get("Content-Encoding") {
            t.Fatalf("expected identity for an entry larger than the cache, got %v", headers)
        }
    }

    if 1 != writes.Load() {
        t.Fatalf("expected one compression within the backoff, got %d", writes.Load())
    }

    clock = clock.Add(time.Minute)
    cache.maxTotalBytes = -1
    if _, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip"); "gzip" != headers.Get("Content-Encoding") || 2 != writes.Load() {
        t.Fatalf("expected the entry written again once the backoff ran, got %v after %d writes", headers, writes.Load())
    }
}

func closedCompressedCacheTemporary(directory string, pattern string) (*os.File, error) {
    temporary, createErr := os.CreateTemp(directory, pattern)
    if nil == createErr {
        _ = temporary.Close()
    }

    return temporary, createErr
}

func TestCompressedCache_ALockTheFileSystemRefusesArmsTheDirectoryBackoff(t *testing.T) {
    if false == internal.ExclusiveFileLockSupported {
        t.Skip("no advisory lock on this platform")
    }

    server, _, _ := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent, "other.js": compressedCacheTestContent}, nil)
    cache := server.compressedCache

    attempts := 0
    cache.createTemporary = func(directory string, pattern string) (*os.File, error) {
        attempts = attempts + 1

        return closedCompressedCacheTemporary(directory, pattern)
    }

    for _, target := range []string{"/app.js", "/other.js"} {
        if _, headers, _ := serveReaderTest(t, server, http.MethodGet, target, "Accept-Encoding", "gzip"); "" != headers.Get("Content-Encoding") {
            t.Fatalf("expected identity while the lock is refused, got %v", headers)
        }
    }

    if 1 != attempts {
        t.Fatalf("expected the directory backoff armed after one refused lock, got %d attempts", attempts)
    }
}

func TestProbeCompressedCacheDirectory_RefusesADirectoryWhoseFileSystemRefusesTheLock(t *testing.T) {
    if false == internal.ExclusiveFileLockSupported {
        t.Skip("no advisory lock on this platform")
    }

    directory := t.TempDir()
    if probeErr := probeCompressedCacheDirectoryCreating(directory, closedCompressedCacheTemporary); nil == probeErr {
        t.Fatalf("expected the refused lock to refuse the directory")
    }

    if 0 != len(compressedCacheEntries(t, directory)) {
        t.Fatalf("expected the probe removed, got %v", compressedCacheEntries(t, directory))
    }
}

func TestCompressedCache_ASweepBetweenTheSyncAndTheRenameLeavesTheWriteItsTemporary(t *testing.T) {
    if false == internal.ExclusiveFileLockSupported {
        t.Skip("no advisory lock marks a temporary live on this platform")
    }

    server, _, cacheDirectory := newCompressedCacheTestServer(t, map[string][]byte{"app.js": compressedCacheTestContent}, nil)

    beforeRename := compressedCacheBeforeRename
    t.Cleanup(func() {
        compressedCacheBeforeRename = beforeRename
    })
    compressedCacheBeforeRename = func(temporaryPath string) {
        removeAbandonedCompressedCacheTemporary(temporaryPath)
    }

    statusCode, headers, _ := serveReaderTest(t, server, http.MethodGet, "/app.js", "Accept-Encoding", "gzip")
    if http.StatusOK != statusCode || "gzip" != headers.Get("Content-Encoding") {
        t.Fatalf("expected a gzip answer, got %d %v", statusCode, headers)
    }

    if 1 != len(compressedCacheEntries(t, cacheDirectory)) {
        t.Fatalf("expected the entry stored despite the sweep, got %v", compressedCacheEntries(t, cacheDirectory))
    }
}
