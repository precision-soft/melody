package static

import (
    "net/http"
    "testing"
    "testing/fstest"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
)

func newTestEmbeddedServer(config Config) *FileServer {
    config.Mode = ModeEmbedded
    config.FileSystem = fstest.MapFS{}

    return NewFileServer(config)
}

func TestConfig_AnEmptyAllowedDotPrefixListRefusesEveryDotPrefix(t *testing.T) {
    server := newTestEmbeddedServer(Config{AllowedDotPrefixList: []string{}})

    if 0 != len(server.config.allowedDotPrefixList) {
        t.Fatalf("expected an empty list to allow nothing, got: %v", server.config.allowedDotPrefixList)
    }

    if false == hasDotPrefixedPathElement("/.well-known/acme-challenge/token", server.config.allowedDotPrefixList) {
        t.Fatalf("expected an empty allowance to refuse even the well-known directory")
    }
}

func TestConfig_ANilExcludedPathListExcludesNothing(t *testing.T) {
    server := newTestEmbeddedServer(Config{})

    if 0 != len(server.config.excludedPathList) {
        t.Fatalf("expected a nil list to exclude nothing, got: %v", server.config.excludedPathList)
    }

    if true == hasExcludedPathPrefix("/internal/secret.json", server.config.excludedPathList) {
        t.Fatalf("expected a nil exclusion list to exclude nothing")
    }
}

func TestConfig_AnExcludedPathWithoutItsLeadingSlashIsNormalized(t *testing.T) {
    server := newTestEmbeddedServer(Config{ExcludedPathList: []string{"admin", "/api"}})

    if 2 != len(server.config.excludedPathList) || "/admin" != server.config.excludedPathList[0] || "/api" != server.config.excludedPathList[1] {
        t.Fatalf("expected the missing leading slash normalized and the slashed entry kept, got: %v", server.config.excludedPathList)
    }

    if false == hasExcludedPathPrefix("/admin/panel", server.config.excludedPathList) {
        t.Fatalf("expected the normalized entry to exclude the path it names")
    }
}

func TestConfig_ANilAllowedDotPrefixListAllowsTheWellKnownDirectoryAndNothingElse(t *testing.T) {
    server := newTestEmbeddedServer(Config{})

    if 1 != len(server.config.allowedDotPrefixList) || DefaultAllowedDotPrefix != server.config.allowedDotPrefixList[0] {
        t.Fatalf("unexpected default allowance: %v", server.config.allowedDotPrefixList)
    }

    if true == hasDotPrefixedPathElement("/.well-known/acme-challenge/token", server.config.allowedDotPrefixList) {
        t.Fatalf("expected the well-known directory to be retrievable by default")
    }

    if false == hasDotPrefixedPathElement("/.env", server.config.allowedDotPrefixList) {
        t.Fatalf("expected a dot-prefixed file to stay refused by default")
    }

    if false == hasDotPrefixedPathElement("/.well-known/.env", server.config.allowedDotPrefixList) {
        t.Fatalf("expected the allowance not to reach past the first path element")
    }
}

func TestConfig_TheAllowAllEntryAdmitsEveryDotPrefixedElementAtAnyDepth(t *testing.T) {
    server := newTestEmbeddedServer(Config{AllowedDotPrefixList: []string{AllowedDotPrefixAll}})

    for _, requestPath := range []string{"/.env", "/.well-known/.env", "/assets/.github/workflow.yml"} {
        if true == hasDotPrefixedPathElement(requestPath, server.config.allowedDotPrefixList) {
            t.Fatalf("expected the allow-all entry to admit %q", requestPath)
        }
    }

    narrowServer := newTestEmbeddedServer(Config{AllowedDotPrefixList: []string{".github"}})
    if false == hasDotPrefixedPathElement("/assets/.github/workflow.yml", narrowServer.config.allowedDotPrefixList) {
        t.Fatalf("expected a named entry to stay a first-element allowance")
    }
}

func TestConfig_AnEmbeddedPublicDirectoryWithSpacesServesTheTrimmedDirectory(t *testing.T) {
    server := NewFileServer(Config{
        Mode:            ModeEmbedded,
        PublicDirectory: " public ",
        FileSystem: fstest.MapFS{
            "public/a.txt": &fstest.MapFile{Data: []byte("a")},
        },
    })

    statusCode, _, body, served := server.Serve(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/a.txt"),
        ServeOptions{Logger: logging.NewNopLogger()},
    )

    if false == served || 200 != statusCode || "a" != string(body) {
        t.Fatalf("expected the file under the trimmed directory served, got %v %d %q", served, statusCode, body)
    }
}

func TestConfig_AStripPrefixWithoutItsLeadingSlashIsRefused(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        newTestEmbeddedServer(Config{StripPrefix: "static"})
    }, "the static strip prefix must start with a slash")
}

func TestConfig_TheRangeAndPrecompressedRefusalsNameTheirField(t *testing.T) {
    embedded := func(configure func(config *Config)) Config {
        config := Config{Mode: ModeEmbedded, FileSystem: fstest.MapFS{"a.txt": &fstest.MapFile{Data: []byte("a")}}}
        configure(&config)

        return config
    }

    cases := []struct {
        configure func(config *Config)
        message   string
        field     string
    }{
        {func(config *Config) { config.Range.MaxRanges = bound.Of(0) }, "the limit is below its minimum", "RangeConfig.MaxRanges"},
        {func(config *Config) { config.Range.MaxRanges = bound.UnlimitedCount() }, "the limit does not admit unlimited", "RangeConfig.MaxRanges"},
        {func(config *Config) { config.Range.CoalesceGap = bound.Of(-1) }, "the limit is below its minimum", "RangeConfig.CoalesceGap"},
        {func(config *Config) { config.Range.CoalesceGap = bound.UnlimitedCount() }, "the limit does not admit unlimited", "RangeConfig.CoalesceGap"},
        {func(config *Config) { config.Precompressed.EncodingList = []Encoding{"deflate"} }, "the precompressed encoding is unknown", "Config.Precompressed.EncodingList"},
        {func(config *Config) { config.Precompressed.EncodingList = []Encoding{EncodingGzip, EncodingGzip} }, "the precompressed encoding is listed twice", "Config.Precompressed.EncodingList"},
        {func(config *Config) { config.Precompressed.EncodingList = []Encoding{} }, "the precompressed encoding list is empty", "Config.Precompressed.EncodingList"},
    }

    for _, testCase := range cases {
        assertRefusedNamingField(t, embedded(testCase.configure), testCase.message, testCase.field)
    }
}

func TestConfig_TheRangeAndPrecompressedDefaults(t *testing.T) {
    server := newTestEmbeddedServer(Config{})

    if 64 != server.config.maxRanges || 128 != server.config.coalesceGap || false == server.config.rangeEnabled {
        t.Fatalf("expected 64 ranges, a 128-byte gap and ranges on, got %+v", server.config)
    }

    if 2 != len(server.config.encodingList) || EncodingBrotli != server.config.encodingList[0] || EncodingGzip != server.config.encodingList[1] {
        t.Fatalf("expected [br gzip], got %v", server.config.encodingList)
    }

    if nil != newTestEmbeddedServer(Config{Precompressed: PrecompressedConfig{Disabled: true}}).config.encodingList || nil != server.compressedCache {
        t.Fatalf("expected no coding looked for under the door and no cache by default")
    }
}

func TestConfig_TheEncodingListIsCopied(t *testing.T) {
    encodingList := []Encoding{EncodingGzip, EncodingZstandard}
    server := newTestEmbeddedServer(Config{Precompressed: PrecompressedConfig{EncodingList: encodingList}})

    encodingList[0] = EncodingBrotli

    if EncodingGzip != server.config.encodingList[0] {
        t.Fatalf("expected the server to keep its own copy, got %v", server.config.encodingList)
    }
}
