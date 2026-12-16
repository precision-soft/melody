package static

import (
    "io/fs"
    "net/http"
    "strings"
    "testing"

    exceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
    "github.com/precision-soft/melody/v3/internal"
    "github.com/precision-soft/melody/v3/internal/testhelper"
    "github.com/precision-soft/melody/v3/logging"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
)

func TestStripPrefixClaims_ClaimsOnlyWholeSegments(t *testing.T) {
    cases := []struct {
        requestPath string
        stripPrefix string
        expected    bool
    }{
        {"/static", "/static", true},
        {"/static/app.js", "/static", true},
        {"/static/app.js", "/static/", true},
        {"/staticfiles/app.js", "/static", false},
        {"/static.css", "/static", false},
        {"/other/app.js", "/static", false},
    }

    for _, testCase := range cases {
        if testCase.expected != stripPrefixClaims(testCase.requestPath, testCase.stripPrefix) {
            t.Fatalf("expected stripPrefixClaims(%q, %q) to answer %v", testCase.requestPath, testCase.stripPrefix, testCase.expected)
        }
    }
}

func newStripPrefixFileServer() *FileServer {
    return &FileServer{
        config: NewFileServerConfig(
            ModeFilesystem,
            "/does-not-matter",
            "index.html",
            "/static",
            false,
            0,
            false,
        ),
        fileSystem: &refusingFileSystem{openErr: fs.ErrNotExist},
    }
}

func TestFileServer_AStripPrefixClaimsOnlyWholeSegments(t *testing.T) {
    streamingLogger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    _, _, _, _, streamed := newStripPrefixFileServer().serveForStreaming(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/staticfiles/app.js"),
        streamingLogger,
    )

    if true == streamed || 0 != len(streamingLogger.warningMessages) || 1 != len(streamingLogger.debugMessages) || "static serve strip prefix mismatch" != streamingLogger.debugMessages[0] {
        t.Fatalf("expected the streaming path to record a strip prefix mismatch at debug and no warning, got %v and %v", streamingLogger.debugMessages, streamingLogger.warningMessages)
    }

    servingLogger := &levelRecordingLogger{Logger: logging.NewNopLogger()}

    _, _, _, served := newStripPrefixFileServer().Serve(
        testhelper.NewHttpTestRequest(http.MethodGet, "http://example.com/staticfiles/app.js"),
        servingLogger,
    )

    if true == served || 0 != len(servingLogger.warningMessages) || 1 != len(servingLogger.debugMessages) || "static serve strip prefix mismatch" != servingLogger.debugMessages[0] {
        t.Fatalf("expected Serve to record a strip prefix mismatch at debug and no warning, got %v and %v", servingLogger.debugMessages, servingLogger.warningMessages)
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
    method := strings.Repeat("M", 100000)

    newRequest := func() *http.Request {
        request := testhelper.NewHttpTestRequest(http.MethodPost, "http://example.com/app.css").HttpRequest()
        request.Method = method

        return request
    }

    streamingLogger := &debugContextRecordingLogger{Logger: logging.NewNopLogger()}
    newRefusingFileServer(fs.ErrNotExist).serveForStreaming(testhelper.NewHttpTestRequestFromHttpRequest(newRequest()), streamingLogger)

    servingLogger := &debugContextRecordingLogger{Logger: logging.NewNopLogger()}
    newRefusingFileServer(fs.ErrNotExist).Serve(testhelper.NewHttpTestRequestFromHttpRequest(newRequest()), servingLogger)

    for _, logger := range []*debugContextRecordingLogger{streamingLogger, servingLogger} {
        if 1 != len(logger.debugContexts) {
            t.Fatalf("expected one debug record, got %d", len(logger.debugContexts))
        }

        if recorded, _ := logger.debugContexts[0]["method"].(string); internal.BoundDiagnosticText(method) != recorded {
            t.Fatalf("expected the method bounded, got %d bytes", len(recorded))
        }
    }
}
