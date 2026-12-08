package http

import (
    "bytes"
    "encoding/json"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    neturl "net/url"
    "os"
    "path/filepath"
    "reflect"
    "strings"
    "testing"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
)

func TestTextResponse_WritesBodyAndStatus(t *testing.T) {
    response := TextResponse(201, "created")

    recorder := httptest.NewRecorder()

    err := WriteToHttpResponseWriter(nil, nil, recorder, response)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 201 != recorder.Code {
        t.Fatalf("unexpected status")
    }

    if "created" != recorder.Body.String() {
        t.Fatalf("unexpected body")
    }
}

func TestJsonResponse_WritesJson(t *testing.T) {
    response, err := JsonResponse(
        200,
        map[string]any{
            "a": "b",
        },
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    recorder := httptest.NewRecorder()

    err = WriteToHttpResponseWriter(nil, nil, recorder, response)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 200 != recorder.Code {
        t.Fatalf("unexpected status")
    }

    if "" == recorder.Body.String() {
        t.Fatalf("expected body")
    }

    contentType := recorder.Header().Get("Content-Type")
    if "" == contentType {
        t.Fatalf("expected content-type header")
    }
}

func TestClose_NilBodyReader(t *testing.T) {
    response := EmptyResponse(200)

    err := response.Close()
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }
}

func TestClose_WithCloserReader(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-close-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    defer os.Remove(tmpFile.Name())

    response := &Response{
        statusCode: 200,
        headers:    nil,
        bodyReader: tmpFile,
    }

    err := response.Close()
    if nil != err {
        t.Fatalf("expected nil error from Close, got: %v", err)
    }

    secondErr := tmpFile.Close()
    if nil == secondErr {
        t.Fatalf("expected error on second close of already-closed file")
    }
}

func TestClose_WithNonCloserReader(t *testing.T) {
    reader := bytes.NewReader([]byte("hello"))

    response := &Response{
        statusCode: 200,
        headers:    nil,
        bodyReader: reader,
    }

    err := response.Close()
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }
}

type failingCloser struct {
    io.Reader
}

func (instance *failingCloser) Close() error {
    return errors.New("close failed")
}

func TestClose_ReturnsErrorFromCloser(t *testing.T) {
    response := &Response{
        statusCode: 200,
        headers:    nil,
        bodyReader: &failingCloser{Reader: bytes.NewReader([]byte("data"))},
    }

    err := response.Close()
    if nil == err {
        t.Fatalf("expected error from Close")
    }
    if "close failed" != err.Error() {
        t.Fatalf("unexpected error message: %s", err.Error())
    }
}

func TestAttachmentResponse_SanitizesQuotesInFilename(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-attach-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    tmpFile.Close()
    defer os.Remove(tmpFile.Name())

    response, err := AttachmentResponse(200, tmpFile.Name(), `file"name.txt`)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    disposition := response.Headers().Get("Content-Disposition")
    if true == strings.Contains(disposition, `name"`) {
        t.Fatalf("raw quote must not appear inside filename, got: %s", disposition)
    }
    if false == strings.Contains(disposition, "attachment") {
        t.Fatalf("expected attachment in Content-Disposition, got: %s", disposition)
    }
}

func TestAttachmentResponse_SanitizesNewlinesInFilename(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-attach-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    tmpFile.Close()
    defer os.Remove(tmpFile.Name())

    response, err := AttachmentResponse(200, tmpFile.Name(), "file\nname\r.txt")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    disposition := response.Headers().Get("Content-Disposition")
    if true == strings.Contains(disposition, "\n") {
        t.Fatalf("newline should have been stripped from filename, got: %s", disposition)
    }
    if true == strings.Contains(disposition, "\r") {
        t.Fatalf("carriage return should have been stripped from filename, got: %s", disposition)
    }
}

func TestAttachmentResponse_SanitizesBackslashInFilename(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-attach-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    tmpFile.Close()
    defer os.Remove(tmpFile.Name())

    response, err := AttachmentResponse(200, tmpFile.Name(), `file\name.txt`)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    disposition := response.Headers().Get("Content-Disposition")
    if true == strings.Contains(disposition, `\`) {
        t.Fatalf("backslash should have been removed from filename, got: %s", disposition)
    }
}

func TestAttachmentResponse_EmptyFilename(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-attach-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    tmpFile.Close()
    defer os.Remove(tmpFile.Name())

    response, err := AttachmentResponse(200, tmpFile.Name(), "")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    disposition := response.Headers().Get("Content-Disposition")
    if "attachment" != disposition {
        t.Fatalf("expected plain attachment disposition, got: %s", disposition)
    }
}

func TestAttachmentResponse_EmitsRfc5987ForNonAsciiFilename(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-attach-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    tmpFile.Close()
    defer os.Remove(tmpFile.Name())

    response, err := AttachmentResponse(200, tmpFile.Name(), "raport-mărți.txt")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    disposition := response.Headers().Get("Content-Disposition")
    if false == strings.Contains(disposition, `filename="`) {
        t.Fatalf("expected ASCII fallback filename, got: %s", disposition)
    }
    if false == strings.Contains(disposition, `filename*=UTF-8''`) {
        t.Fatalf("expected RFC 5987 filename* extension, got: %s", disposition)
    }
    if false == strings.Contains(disposition, "%C4%83") && false == strings.Contains(disposition, "%c4%83") {
        t.Fatalf("expected percent-encoded UTF-8 bytes for ă, got: %s", disposition)
    }
}

func TestAttachmentResponse_AsciiOnlyFilenameOmitsRfcExtension(t *testing.T) {
    tmpFile, tmpErr := os.CreateTemp("", "melody-test-attach-*.txt")
    if nil != tmpErr {
        t.Fatalf("failed to create temp file: %v", tmpErr)
    }
    tmpFile.Close()
    defer os.Remove(tmpFile.Name())

    response, err := AttachmentResponse(200, tmpFile.Name(), "report.txt")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    defer response.Close()

    disposition := response.Headers().Get("Content-Disposition")
    if true == strings.Contains(disposition, "filename*=") {
        t.Fatalf("ASCII-only filename must not emit filename*, got: %s", disposition)
    }
    if `attachment; filename="report.txt"` != disposition {
        t.Fatalf("unexpected disposition: %s", disposition)
    }
}

func TestHtmlResponse_ContentType(t *testing.T) {
    response := HtmlResponse(200, "<h1>Hello</h1>")

    recorder := httptest.NewRecorder()
    err := WriteToHttpResponseWriter(nil, nil, recorder, response)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 200 != recorder.Code {
        t.Fatalf("unexpected status code: %d", recorder.Code)
    }

    contentType := recorder.Header().Get("Content-Type")
    if ContentTypeTextHtml != contentType {
        t.Fatalf("unexpected content-type: %s", contentType)
    }

    if "<h1>Hello</h1>" != recorder.Body.String() {
        t.Fatalf("unexpected body: %s", recorder.Body.String())
    }
}

func TestJsonErrorResponse_ContainsErrorField(t *testing.T) {
    response := JsonErrorResponse(500, "something went wrong")

    recorder := httptest.NewRecorder()
    err := WriteToHttpResponseWriter(nil, nil, recorder, response)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 500 != recorder.Code {
        t.Fatalf("unexpected status code: %d", recorder.Code)
    }

    body := recorder.Body.String()
    if false == strings.Contains(body, "something went wrong") {
        t.Fatalf("expected error message in body, got: %s", body)
    }
}

func TestJsonErrorResponse_WritesTheEnvelope(t *testing.T) {
    response := JsonErrorResponse(429, "too many requests")

    body := readResponseBody(t, response)
    payload := map[string]any{}
    if unmarshalErr := json.Unmarshal([]byte(body), &payload); nil != unmarshalErr {
        t.Fatalf("expected a json body, got %s (%v)", body, unmarshalErr)
    }

    errorObject, isMap := payload["error"].(map[string]any)
    if false == isMap || "too many requests" != errorObject["message"] || 1 != len(errorObject) {
        t.Fatalf("expected an error object carrying the message alone, got %v in %s", payload["error"], body)
    }

    if float64(429) != payload["status"] {
        t.Fatalf("expected the body to carry the status, got %v in %s", payload["status"], body)
    }

    if time, isString := payload["time"].(string); false == isString || "" == time {
        t.Fatalf("expected the body to date the answer, got %s", body)
    }

    if 3 != len(payload) {
        t.Fatalf("expected status, error and time only, got %s", body)
    }
}

func TestRedirectResponse_RefusesTheLocationsThatLeaveTheApplication(t *testing.T) {
    for _, location := range []string{
        "https://evil.example.com/",
        "http://evil.example.com",
        "mailto:someone@example.com",
        "javascript:alert(1)",
        "//evil.example.com/path",
        "/\\evil.example.com",
        "\\/evil.example.com",
        "http://evil.example.com\\@good.example.com",
    } {
        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("expected the location %q to be refused", location)
                }
            }()

            _ = RedirectResponse(location, 0)
        }()
    }
}

func TestRedirectResponse_RefusedLocation_ContextIsRedactedAndBounded(t *testing.T) {
    defer func() {
        refusal, _ := recover().(*exception.Error)
        if nil == refusal {
            t.Fatal("expected the external location refused")
        }

        location, _ := refusal.Context()["location"].(string)
        if true == strings.Contains(location, "secret") || true == strings.Contains(location, "token-value") || internal.DiagnosticTextMaxLength+64 < len(location) {
            t.Fatalf("expected the location without user info or query values and bounded, got %d bytes: %q", len(location), location)
        }
    }()

    _ = RedirectResponse("https://user:secret@evil.example.com/"+strings.Repeat("a", 4*internal.DiagnosticTextMaxLength)+"?token=token-value", 0)
}

func TestConfinedFileResponse_RefusedName_ContextIsBounded(t *testing.T) {
    rootDirectory := t.TempDir()
    outsideDirectory := t.TempDir()

    if writeErr := os.WriteFile(filepath.Join(outsideDirectory, "secret.txt"), []byte("secret"), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if symlinkErr := os.Symlink(outsideDirectory, filepath.Join(rootDirectory, "outside")); nil != symlinkErr {
        t.Fatalf("symlink: %v", symlinkErr)
    }

    if mkdirErr := os.Mkdir(filepath.Join(rootDirectory, "archive"), 0o700); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    padding := strings.Repeat("./", 2*internal.DiagnosticTextMaxLength)

    for refusal, name := range map[string]string{
        "absolute":    "/" + strings.Repeat("a", 4*internal.DiagnosticTextMaxLength),
        "climbing":    "../" + strings.Repeat("a", 4*internal.DiagnosticTextMaxLength),
        "outside":     "outside/" + padding + "secret.txt",
        "not regular": "archive/" + padding,
    } {
        _, refuseErr := ConfinedFileResponse(200, rootDirectory, name)

        found := false
        for current := refuseErr; nil != current; current = errors.Unwrap(current) {
            if refusalErr, isError := current.(*exception.Error); true == isError {
                if quotedName, hasName := refusalErr.Context()["name"].(string); true == hasName {
                    found = true

                    if internal.DiagnosticTextMaxLength+64 < len(quotedName) {
                        t.Fatalf("%s: expected the refused name bounded, got %d bytes", refusal, len(quotedName))
                    }
                }
            }
        }

        if false == found {
            t.Fatalf("%s: expected a refusal naming the file, got %v", refusal, refuseErr)
        }
    }
}

func TestRedirectResponse_RefusesALocationThePaddingWouldHideFromTheGuard(t *testing.T) {
    for _, testCase := range []struct {
        location string
        emitted  string
    }{
        {" //evil.example.com", "//evil.example.com"},
        {"  //evil.example.com", "//evil.example.com"},
        {"\t//evil.example.com", "//evil.example.com"},
        {" ///evil.example.com", "///evil.example.com"},
        {" //evil.example.com/path?q=1", "//evil.example.com/path?q=1"},
        {" https://evil.example.com", "https://evil.example.com"},
        {"//evil.example.com ", "//evil.example.com"},
    } {
        headers := make(nethttp.Header)
        headers.Set("Location", testCase.location)

        buffer := &bytes.Buffer{}
        if writeErr := headers.Write(buffer); nil != writeErr {
            t.Fatalf("expected the header to write for %q, got %v", testCase.location, writeErr)
        }

        expectedField := "Location: " + testCase.emitted + "\r\n"
        if expectedField != buffer.String() {
            t.Fatalf("expected net/http to emit %q for %q, got %q", expectedField, testCase.location, buffer.String())
        }

        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("expected the location %q to be refused, since it reaches the browser as %q", testCase.location, testCase.emitted)
                }
            }()

            _ = RedirectResponse(testCase.location, 0)
        }()
    }
}

func TestRedirectResponse_AnswersTheRelativeLocations(t *testing.T) {
    for _, location := range []string{"/login", "/products?page=2", "login", "../up", "/a/b#frag"} {
        response := RedirectResponse(location, 0)

        if 302 != response.StatusCode() {
            t.Fatalf("expected the zero status to read as 302 for %q, got %d", location, response.StatusCode())
        }
        if location != response.Headers().Get("Location") {
            t.Fatalf("expected the location %q, got %q", location, response.Headers().Get("Location"))
        }
    }
}

func TestRedirectExternalResponse_AnswersAnAbsoluteLocation(t *testing.T) {
    response := RedirectExternalResponse("https://partner.example.com/checkout", 0)

    if "https://partner.example.com/checkout" != response.Headers().Get("Location") {
        t.Fatalf("expected the absolute location, got %q", response.Headers().Get("Location"))
    }
}

func TestFileResponse_ADirectoryIsRefusedBeforeAnyStatusIsCommitted(t *testing.T) {
    response, fileErr := FileResponse(nethttp.StatusOK, t.TempDir())
    if nil == fileErr || nil != response {
        t.Fatalf("expected a directory refused as no regular file, got %v and %v", response, fileErr)
    }

    if "the file is not a regular file" != fileErr.Error() {
        t.Fatalf("expected the refusal to name the cause, got %q", fileErr.Error())
    }
}

func TestConfinedFileResponse_ServesANameUnderTheRootAndNothingOutsideIt(t *testing.T) {
    rootDirectory := t.TempDir()
    outsideDirectory := t.TempDir()

    writeErr := os.WriteFile(rootDirectory+"/invoice.txt", []byte("the invoice"), 0o644)
    if nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }
    writeErr = os.WriteFile(outsideDirectory+"/secret.txt", []byte("the secret"), 0o644)
    if nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    response, serveErr := ConfinedFileResponse(200, rootDirectory, "invoice.txt")
    if nil != serveErr {
        t.Fatalf("expected the contained name to be served, got %v", serveErr)
    }
    body, _ := io.ReadAll(response.BodyReader())
    if "the invoice" != string(body) {
        t.Fatalf("expected the invoice body, got %q", string(body))
    }

    refused := []string{
        "../" + filepath.Base(outsideDirectory) + "/secret.txt",
        "..",
        "/etc/passwd",
        "",
        "  ",
    }
    for _, name := range refused {
        _, refuseErr := ConfinedFileResponse(200, rootDirectory, name)
        if nil == refuseErr {
            t.Fatalf("expected the name %q to be refused", name)
        }
    }

    if mkdirErr := os.Mkdir(rootDirectory+"/archive", 0o755); nil != mkdirErr {
        t.Fatalf("mkdir error: %v", mkdirErr)
    }

    _, directoryErr := ConfinedFileResponse(200, rootDirectory, "archive")
    if nil == directoryErr {
        t.Fatalf("expected a contained name that is not a regular file to be refused")
    }

    if false == strings.Contains(directoryErr.Error(), "the confined file is not a regular file") {
        t.Fatalf("expected the mode refusal rather than an earlier guard, got %v", directoryErr)
    }
}

func TestConfinedFileResponse_ServesANameUnderTheCurrentDirectoryAndUnderTheFilesystemRoot(t *testing.T) {
    directory := t.TempDir()

    workingDirectory, getwdErr := os.Getwd()
    if nil != getwdErr {
        t.Fatalf("getwd error: %v", getwdErr)
    }
    if chdirErr := os.Chdir(directory); nil != chdirErr {
        t.Fatalf("chdir error: %v", chdirErr)
    }
    t.Cleanup(func() {
        _ = os.Chdir(workingDirectory)
    })

    if writeErr := os.WriteFile("invoice.txt", []byte("the invoice"), 0o644); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    realDirectory, evalErr := filepath.EvalSymlinks(directory)
    if nil != evalErr {
        t.Fatalf("eval error: %v", evalErr)
    }

    filesystemRoot := filepath.VolumeName(realDirectory) + string(os.PathSeparator)
    nameUnderFilesystemRoot, relativeErr := filepath.Rel(filesystemRoot, filepath.Join(realDirectory, "invoice.txt"))
    if nil != relativeErr {
        t.Fatalf("rel error: %v", relativeErr)
    }

    cases := []struct {
        root string
        name string
    }{
        {".", "invoice.txt"},
        {filesystemRoot, nameUnderFilesystemRoot},
    }
    for _, testCase := range cases {
        response, serveErr := ConfinedFileResponse(200, testCase.root, testCase.name)
        if nil != serveErr {
            t.Fatalf("expected %q under the root %q to be served, got %v", testCase.name, testCase.root, serveErr)
        }

        body, _ := io.ReadAll(response.BodyReader())
        if closer, isCloser := response.BodyReader().(io.Closer); true == isCloser {
            _ = closer.Close()
        }
        if "the invoice" != string(body) {
            t.Fatalf("expected the invoice body under the root %q, got %q", testCase.root, string(body))
        }
    }

    outsideDirectory := t.TempDir()
    if writeErr := os.WriteFile(outsideDirectory+"/secret.txt", []byte("the secret"), 0o644); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }
    if symlinkErr := os.Symlink(outsideDirectory+"/secret.txt", "innocent.txt"); nil != symlinkErr {
        t.Fatalf("symlink error: %v", symlinkErr)
    }

    _, refuseErr := ConfinedFileResponse(200, ".", "innocent.txt")
    if nil == refuseErr || false == strings.Contains(refuseErr.Error(), "outside the root directory") {
        t.Fatalf("expected a symlink escaping the current directory to be refused by the containment, got %v", refuseErr)
    }
}

func TestConfinedFileResponse_ASymlinkPointingOutsideTheRootIsRefused(t *testing.T) {
    rootDirectory := t.TempDir()
    outsideDirectory := t.TempDir()

    writeErr := os.WriteFile(outsideDirectory+"/secret.txt", []byte("the secret"), 0o644)
    if nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    symlinkErr := os.Symlink(outsideDirectory+"/secret.txt", rootDirectory+"/innocent.txt")
    if nil != symlinkErr {
        t.Fatalf("symlink error: %v", symlinkErr)
    }

    _, refuseErr := ConfinedFileResponse(200, rootDirectory, "innocent.txt")
    if nil == refuseErr {
        t.Fatalf("expected the escaping symlink to be refused")
    }
    if false == strings.Contains(refuseErr.Error(), "outside the root directory") {
        t.Fatalf("expected the refusal to name the confinement, got %v", refuseErr)
    }
}

func TestConfinedAttachmentResponse_CarriesTheDispositionOverTheConfinedFile(t *testing.T) {
    rootDirectory := t.TempDir()

    writeErr := os.WriteFile(rootDirectory+"/report.csv", []byte("a,b"), 0o644)
    if nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    response, serveErr := ConfinedAttachmentResponse(200, rootDirectory, "report.csv", "report.csv")
    if nil != serveErr {
        t.Fatalf("expected the attachment, got %v", serveErr)
    }

    if "" == response.Headers().Get("Content-Disposition") {
        t.Fatalf("expected the content disposition header")
    }
}

func TestConfinedFileResponse_ServesASymlinkWithAnAbsoluteTargetInsideARelativeRoot(t *testing.T) {
    directory := t.TempDir()

    workingDirectory, getwdErr := os.Getwd()
    if nil != getwdErr {
        t.Fatalf("getwd error: %v", getwdErr)
    }
    if chdirErr := os.Chdir(directory); nil != chdirErr {
        t.Fatalf("chdir error: %v", chdirErr)
    }
    t.Cleanup(func() {
        _ = os.Chdir(workingDirectory)
    })

    if mkdirErr := os.Mkdir("sub", 0o755); nil != mkdirErr {
        t.Fatalf("mkdir error: %v", mkdirErr)
    }
    if writeErr := os.WriteFile(filepath.Join("sub", "file.txt"), []byte("hello"), 0o644); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }
    absoluteTarget, absoluteErr := filepath.Abs(filepath.Join("sub", "file.txt"))
    if nil != absoluteErr {
        t.Fatalf("abs error: %v", absoluteErr)
    }
    if symlinkErr := os.Symlink(absoluteTarget, filepath.Join("sub", "link.txt")); nil != symlinkErr {
        t.Fatalf("symlink error: %v", symlinkErr)
    }

    for _, testCase := range []struct {
        root string
        name string
    }{
        {"sub", "link.txt"},
        {".", filepath.Join("sub", "link.txt")},
    } {
        response, serveErr := ConfinedFileResponse(200, testCase.root, testCase.name)
        if nil != serveErr {
            t.Fatalf("expected %q under the relative root %q to be served, got %v", testCase.name, testCase.root, serveErr)
        }
        if closer, isCloser := response.BodyReader().(io.Closer); true == isCloser {
            _ = closer.Close()
        }
    }
}

func TestConfinedFileResponse_EveryRefusalTheNameCausesIsANotFound(t *testing.T) {
    rootDirectory := t.TempDir()
    outsideDirectory := t.TempDir()

    if writeErr := os.WriteFile(outsideDirectory+"/secret.txt", []byte("the secret"), 0o644); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }
    if writeErr := os.WriteFile(rootDirectory+"/invoice.txt", []byte("the invoice"), 0o644); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }
    if mkdirErr := os.Mkdir(rootDirectory+"/archive", 0o755); nil != mkdirErr {
        t.Fatalf("mkdir error: %v", mkdirErr)
    }
    if symlinkErr := os.Symlink(outsideDirectory+"/secret.txt", rootDirectory+"/escape.txt"); nil != symlinkErr {
        t.Fatalf("symlink error: %v", symlinkErr)
    }

    for _, name := range []string{
        "",
        "  ",
        "/etc/passwd",
        "..",
        "../" + filepath.Base(outsideDirectory) + "/secret.txt",
        "escape.txt",
        "missing.txt",
        "invoice.txt/inner",
        "archive",
    } {
        _, refuseErr := ConfinedFileResponse(200, rootDirectory, name)

        httpException := exception.AsHttpException(refuseErr)
        if nil == httpException || nethttp.StatusNotFound != httpException.StatusCode() {
            t.Fatalf("expected the name %q to be refused with 404, got %v", name, refuseErr)
        }

        if "not found" != httpException.Message() {
            t.Fatalf("expected the refusal of %q to carry the one client message, got %q", name, httpException.Message())
        }
    }

    _, blankRootErr := ConfinedFileResponse(200, " ", "invoice.txt")
    if nil == blankRootErr || nil != exception.AsHttpException(blankRootErr) {
        t.Fatalf("expected a blank root to stay the application's error, got %v", blankRootErr)
    }

    _, missingRootErr := ConfinedFileResponse(200, rootDirectory+"/no-such-root", "invoice.txt")
    if nil == missingRootErr || nil != exception.AsHttpException(missingRootErr) {
        t.Fatalf("expected a root that does not resolve to stay the application's error, got %v", missingRootErr)
    }
}

func TestConfinedFileResponse_AServedRefusalAnswers404WithNoServerPathInTheBody(t *testing.T) {
    rootDirectory := t.TempDir()

    router := NewRouter()
    router.Handle("/download", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return ConfinedFileResponse(200, rootDirectory, request.HttpRequest().URL.Query().Get("name"))
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    serviceContainer := newHttpTestContainer()
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), containercontract.OverrideOptions{})
    for _, name := range []string{"missing.txt", "../etc/passwd", "/etc/passwd"} {
        recorder := httptest.NewRecorder()
        NewKernel(router, KernelConfig{}).
            ServeHttp(serviceContainer).
            ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/download?name="+neturl.QueryEscape(name), nil))

        if nethttp.StatusNotFound != recorder.Code {
            t.Fatalf("expected the name %q to answer 404, got %d", name, recorder.Code)
        }

        if true == strings.Contains(recorder.Body.String(), rootDirectory) {
            t.Fatalf("expected no server path in the body for %q, got %s", name, recorder.Body.String())
        }
    }
}

func TestErrorResponseKeys_AreThePayloadsTags(t *testing.T) {
    payloadType := reflect.TypeOf(ErrorResponsePayload{})
    detailType := reflect.TypeOf(ErrorResponsePayloadDetail{})

    for constant, field := range map[string]reflect.Type{
        errorResponseKeyStatus:     payloadType,
        errorResponseKeyTime:       payloadType,
        errorResponseKeyError:      payloadType,
        errorResponseKeyMessage:    detailType,
        errorResponseKeyCode:       detailType,
        errorResponseKeyKey:        detailType,
        errorResponseKeyParameters: detailType,
    } {
        found := false
        for index := 0; index < field.NumField(); index++ {
            if constant == strings.Split(field.Field(index).Tag.Get("json"), ",")[0] {
                found = true
            }
        }

        if false == found {
            t.Fatalf("expected the key constant %q to spell a tag of %s", constant, field.Name())
        }
    }

    if "requestId" != errorResponseKeyRequestId {
        t.Fatalf("expected the released request id key, got %q", errorResponseKeyRequestId)
    }
}

func TestSetRetryAfter_RoundsUpToWholeSecondsAndWritesNothingForZero(t *testing.T) {
    for delay, expected := range map[time.Duration]string{
        time.Millisecond:        "1",
        time.Second:             "1",
        1001 * time.Millisecond: "2",
        90 * time.Second:        "90",
    } {
        response := TextResponse(nethttp.StatusServiceUnavailable, "down")
        SetRetryAfter(response, delay)

        if expected != response.Headers().Get("Retry-After") {
            t.Fatalf("expected Retry-After %q for %s, got %q", expected, delay, response.Headers().Get("Retry-After"))
        }

        if ContentTypeTextPlain != response.Headers().Get("Content-Type") {
            t.Fatalf("expected the other headers kept for %s", delay)
        }
    }

    for _, delay := range []time.Duration{0, -time.Second} {
        response := TextResponse(nethttp.StatusServiceUnavailable, "down")
        SetRetryAfter(response, delay)

        if _, exists := response.Headers()["Retry-After"]; true == exists {
            t.Fatalf("expected no Retry-After for %s", delay)
        }
    }
}

func TestSetRetryAfter_WritesOnAResponseWithoutHeadersAndIgnoresANilOne(t *testing.T) {
    response := &Response{statusCode: nethttp.StatusServiceUnavailable}
    SetRetryAfter(response, 3*time.Second)

    if "3" != response.Headers().Get("Retry-After") {
        t.Fatalf("expected Retry-After 3, got %q", response.Headers().Get("Retry-After"))
    }

    var nilResponse *Response
    SetRetryAfter(nilResponse, 3*time.Second)
    SetRetryAfter(nil, 3*time.Second)
}

type sharedHeadersResponse struct {
    shared    nethttp.Header
    published nethttp.Header
}

func (instance *sharedHeadersResponse) StatusCode() int { return nethttp.StatusServiceUnavailable }

func (instance *sharedHeadersResponse) SetStatusCode(statusCode int) {}

func (instance *sharedHeadersResponse) Headers() nethttp.Header { return instance.shared }

func (instance *sharedHeadersResponse) SetHeaders(headers nethttp.Header) { instance.published = headers }

func (instance *sharedHeadersResponse) BodyReader() io.Reader { return nil }

func (instance *sharedHeadersResponse) SetBodyReader(reader io.Reader) {}

func TestSetRetryAfter_PublishesThroughSetHeadersAndLeavesTheAnsweredMapUntouched(t *testing.T) {
    shared := nethttp.Header{"Content-Type": []string{ContentTypeTextPlain}}
    response := &sharedHeadersResponse{shared: shared}

    SetRetryAfter(response, 2*time.Second)

    if "2" != response.published.Get("Retry-After") || ContentTypeTextPlain != response.published.Get("Content-Type") {
        t.Fatalf("expected SetHeaders handed the headers with Retry-After 2, got %v", response.published)
    }

    if _, exists := shared["Retry-After"]; true == exists {
        t.Fatalf("expected the map Headers answered left untouched, got %v", shared)
    }
}

func TestSetRetryAfter_ReplacesADelayAlreadySet(t *testing.T) {
    response := TextResponse(nethttp.StatusServiceUnavailable, "down")
    SetRetryAfter(response, 9*time.Second)
    SetRetryAfter(response, 2*time.Second)

    if values := response.Headers().Values("Retry-After"); 1 != len(values) || "2" != values[0] {
        t.Fatalf("expected one Retry-After 2, got %v", values)
    }
}

func TestSetChallenge_ReplacesAChallengeAlreadySetAndWritesNothingForAnEmptyOne(t *testing.T) {
    response := TextResponse(nethttp.StatusUnauthorized, "sign in")
    SetChallenge(response, `Basic realm="old"`)
    SetChallenge(response, "Bearer")
    SetChallenge(response, "")

    if values := response.Headers().Values("WWW-Authenticate"); 1 != len(values) || "Bearer" != values[0] {
        t.Fatalf("expected one WWW-Authenticate Bearer, got %v", values)
    }
}

func TestFileResponseAndAttachmentResponse_DeclareTheFileSizeAsContentLength(t *testing.T) {
    filePath := filepath.Join(t.TempDir(), "report.csv")
    writeErr := os.WriteFile(filePath, []byte(strings.Repeat("a", 5000)), 0o600)
    if nil != writeErr {
        t.Fatalf("failed to write the file: %v", writeErr)
    }

    fileResponse, fileErr := FileResponse(nethttp.StatusOK, filePath)
    if nil != fileErr {
        t.Fatalf("unexpected error: %v", fileErr)
    }
    defer fileResponse.Close()

    attachmentResponse, attachmentErr := AttachmentResponse(nethttp.StatusOK, filePath, "report.csv")
    if nil != attachmentErr {
        t.Fatalf("unexpected error: %v", attachmentErr)
    }
    defer attachmentResponse.Close()

    for _, response := range []*Response{fileResponse, attachmentResponse} {
        if contentLength := response.Headers().Get("Content-Length"); "5000" != contentLength {
            t.Fatalf("expected Content-Length 5000, got %q", contentLength)
        }
    }
}
