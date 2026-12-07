package http

import (
    "bytes"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "io/fs"
    "mime"
    nethttp "net/http"
    "net/textproto"
    neturl "net/url"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
)

const (
    ContentTypeTextPlain   = "text/plain; charset=utf-8"
    ContentTypeTextHtml    = "text/html; charset=utf-8"
    ContentTypeJson        = "application/json; charset=utf-8"
    ContentTypeOctetStream = "application/octet-stream"
)

type Response struct {
    statusCode int
    headers    nethttp.Header
    bodyReader io.Reader
}

func (instance *Response) StatusCode() int { return instance.statusCode }

func (instance *Response) SetStatusCode(statusCode int) { instance.statusCode = statusCode }

func (instance *Response) Headers() nethttp.Header { return instance.headers }

/* SetHeaders stores a copy of the map, or nil when handed nil, so Headers may answer nil; every writer of a response asks before it writes. */
func (instance *Response) SetHeaders(headers nethttp.Header) {
    if nil == headers {
        instance.headers = nil
        return
    }

    copied := make(nethttp.Header, len(headers))
    for key, values := range headers {
        if nil == values {
            copied[key] = nil
            continue
        }

        copied[key] = append([]string{}, values...)
    }

    instance.headers = copied
}

func (instance *Response) BodyReader() io.Reader { return instance.bodyReader }

func (instance *Response) SetBodyReader(reader io.Reader) { instance.bodyReader = reader }

func (instance *Response) Close() error {
    if nil == instance.bodyReader {
        return nil
    }
    if closer, ok := instance.bodyReader.(io.Closer); true == ok {
        return closer.Close()
    }
    return nil
}

var _ httpcontract.Response = (*Response)(nil)

/* the keys of the error envelope, as ErrorResponsePayload's tags spell them, for the renderer that builds the negotiated body as a map and the plain-text printer that leads with them */
const (
    errorResponseKeyStatus     = "status"
    errorResponseKeyError      = "error"
    errorResponseKeyTime       = "time"
    errorResponseKeyRequestId  = "requestId"
    errorResponseKeyMessage    = "message"
    errorResponseKeyCode       = "code"
    errorResponseKeyKey        = "key"
    errorResponseKeyParameters = "parameters"
    errorResponseKeyContext    = "context"
    errorResponseKeyCause      = "cause"
)

/* ErrorResponsePayloadDetail is the error object of the envelope: the message, and the client-facing identity of an http exception that declares one, an empty code, key or parameters left out. The renderer adds the debug-only context and cause beside them. */
type ErrorResponsePayloadDetail struct {
    Message    string         `json:"message"`
    Code       string         `json:"code,omitempty"`
    Key        string         `json:"key,omitempty"`
    Parameters map[string]any `json:"parameters,omitempty"`
}

/* ErrorResponsePayload is the envelope of every framework error body: the status, the moment and the error object. The renderer adds requestId and the validation detail where it knows them. */
type ErrorResponsePayload struct {
    Status int                        `json:"status"`
    Time   string                     `json:"time"`
    Error  ErrorResponsePayloadDetail `json:"error"`
}

func newErrorResponsePayload(statusCode int, message string, timeString string) *ErrorResponsePayload {
    return &ErrorResponsePayload{
        Status: statusCode,
        Time:   timeString,
        Error: ErrorResponsePayloadDetail{
            Message: message,
        },
    }
}

/* SetRetryAfter writes the Retry-After header as whole seconds, rounded up; a delay of zero or below, or a nil response, writes nothing. The header is written through SetHeaders, so a response whose Headers answers a copy still carries it. */
func SetRetryAfter(response httpcontract.Response, delay time.Duration) {
    if 0 >= delay || true == exception.IsNil(response) {
        return
    }

    seconds := int64(delay / time.Second)
    if 0 != delay%time.Second {
        seconds++
    }

    headers := response.Headers().Clone()
    if nil == headers {
        headers = make(nethttp.Header)
    }

    headers.Set("Retry-After", strconv.FormatInt(seconds, 10))
    response.SetHeaders(headers)
}

/* SetChallenge writes the WWW-Authenticate header; an empty challenge, or a nil response, writes nothing. The header is written through SetHeaders, as SetRetryAfter writes its own. */
func SetChallenge(response httpcontract.Response, challenge string) {
    if "" == challenge || true == exception.IsNil(response) {
        return
    }

    headers := response.Headers().Clone()
    if nil == headers {
        headers = make(nethttp.Header)
    }

    headers.Set("WWW-Authenticate", challenge)
    response.SetHeaders(headers)
}

func NewResponse(statusCode int, body []byte) *Response {
    headers := make(nethttp.Header)
    headers.Set("Content-Type", ContentTypeTextPlain)

    var copiedBody []byte
    if nil != body {
        copiedBody = append([]byte{}, body...)
    }

    return &Response{
        statusCode: statusCode,
        headers:    headers,
        bodyReader: bytes.NewReader(copiedBody),
    }
}

func EmptyResponse(statusCode int) *Response {
    return &Response{
        statusCode: statusCode,
        headers:    make(nethttp.Header),
        bodyReader: nil,
    }
}

func TextResponse(statusCode int, message string) *Response {
    headers := make(nethttp.Header)
    headers.Set("Content-Type", ContentTypeTextPlain)

    data := []byte(message)

    return &Response{
        statusCode: statusCode,
        headers:    headers,
        bodyReader: bytes.NewReader(data),
    }
}

func HtmlResponse(statusCode int, html string) *Response {
    headers := make(nethttp.Header)
    headers.Set("Content-Type", ContentTypeTextHtml)

    data := []byte(html)

    return &Response{
        statusCode: statusCode,
        headers:    headers,
        bodyReader: bytes.NewReader(data),
    }
}

func JsonResponse(statusCode int, payload any) (*Response, error) {
    data, err := json.Marshal(payload)
    if nil != err {
        return nil, err
    }

    headers := make(nethttp.Header)
    headers.Set("Content-Type", ContentTypeJson)

    return &Response{
        statusCode: statusCode,
        headers:    headers,
        bodyReader: bytes.NewReader(data),
    }, nil
}

/* JsonErrorResponse answers the error envelope under the status, unnegotiated; a status and two strings always marshal, so the text answer is the one a failure of the encoder would get. */
func JsonErrorResponse(statusCode int, message string) *Response {
    response, jsonResponseErr := JsonResponse(statusCode, newErrorResponsePayload(statusCode, message, time.Now().Format(time.RFC3339)))
    if nil != jsonResponseErr {
        return TextResponse(statusCode, "internal server error")
    }

    return response
}

/* FileResponse opens path exactly as given and streams it as the body, with no folding, no root and no containment check, so a path built from client input must be confined first; ConfinedFileResponse is the door for that. Only a regular file is answered, anything else refused as an error. The body is the open file, which the kernel closes after the response is written. */
func FileResponse(statusCode int, path string) (*Response, error) {
    file, err := os.Open(path)
    if nil != err {
        return nil, err
    }

    /* read off the opened handle: a directory would commit the status and then fail its body, a FIFO would park the writer */
    fileInfo, statErr := file.Stat()
    if nil != statErr {
        _ = file.Close()

        return nil, statErr
    }

    if false == fileInfo.Mode().IsRegular() {
        _ = file.Close()

        return nil, exception.NewError(
            "the file is not a regular file",
            map[string]any{
                "path": path,
                "mode": fileInfo.Mode().String(),
            },
            nil,
        )
    }

    headers := make(nethttp.Header)

    extension := filepath.Ext(path)
    if "" != extension {
        contentType := contentTypeByExtension(extension)
        if "" != contentType {
            headers.Set("Content-Type", contentType)
        }
    }

    return &Response{
        statusCode: statusCode,
        headers:    headers,
        bodyReader: file,
    }, nil
}

/* AttachmentResponse is FileResponse with a Content-Disposition and inherits its contract: never a path built from client input without confining it first. */
func AttachmentResponse(statusCode int, path string, filename string) (*Response, error) {
    response, err := FileResponse(statusCode, path)
    if nil != err {
        return nil, err
    }

    response.headers.Set("Content-Disposition", BuildContentDisposition("attachment", filename))

    return response, nil
}

/* ConfinedFileResponse serves a file selected by a name a client may steer, confined to root: an absolute or climbing name is refused, the joined path is resolved through every symlink and must stay under the resolved root, and only a regular file is answered. What remains is the narrow swap window between the resolution and the open. Every refusal the name causes, an empty, absolute, climbing or escaping name, a missing file or one that is not regular, is answered as a 404 HttpException, alike so the answer tells a client nothing about what lies outside the root and no server path reaches its body; the refusal it carries as its cause is shown in debug mode alone. A root that is blank or does not resolve is the application's fault and stays an error, answered 500. */
func ConfinedFileResponse(statusCode int, rootDirectory string, name string) (*Response, error) {
    resolvedPath, confineErr := confineFileToRoot(rootDirectory, name)
    if nil != confineErr {
        return nil, confineErr
    }

    response, fileErr := FileResponse(statusCode, resolvedPath)
    if nil != fileErr {
        /* the file removed between the resolution and the open is still a name the client asked for that is not there */
        if true == errors.Is(fileErr, fs.ErrNotExist) {
            return nil, confinedFileNotFound(fileErr)
        }

        return nil, fileErr
    }

    return response, nil
}

/* confinedFileNotFound answers a refusal the client's name caused as the one 404 every such refusal shares; the refusal is kept as the cause, for the record and for debug mode */
func confinedFileNotFound(causeErr error) error {
    return exception.NewHttpError(nethttp.StatusNotFound, exception.HttpErrorConfig{Message: "not found", Cause: causeErr})
}

/* ConfinedAttachmentResponse is ConfinedFileResponse with a Content-Disposition. */
func ConfinedAttachmentResponse(statusCode int, rootDirectory string, name string, filename string) (*Response, error) {
    response, err := ConfinedFileResponse(statusCode, rootDirectory, name)
    if nil != err {
        return nil, err
    }

    response.headers.Set("Content-Disposition", BuildContentDisposition("attachment", filename))

    return response, nil
}

/* confineFileToRoot resolves a name under a root and refuses an absolute name, a climb, a symlink resolving outside and anything not a regular file. dirFileSystem.Open in the static package keeps its own containment under a different contract; a change to what "outside the root" means is made in both. */
func confineFileToRoot(rootDirectory string, name string) (string, error) {
    if "" == strings.TrimSpace(rootDirectory) {
        return "", exception.NewError("the file root directory may not be empty", nil, nil)
    }

    /* the root is resolved first, so a root that does not resolve stays the application's error and is never answered as a name the client got wrong */
    realRoot, evalRootErr := filepath.EvalSymlinks(rootDirectory)
    if nil != evalRootErr {
        return "", evalRootErr
    }

    /* both sides are made absolute: under a relative root a symlink with an absolute target resolves to an absolute path, which filepath.Rel cannot relate to a relative root */
    absoluteRoot, absoluteRootErr := filepath.Abs(realRoot)
    if nil != absoluteRootErr {
        return "", absoluteRootErr
    }

    trimmedName := strings.TrimSpace(name)
    if "" == trimmedName {
        return "", confinedFileNotFound(exception.NewError("the file name may not be empty", nil, nil))
    }

    if true == filepath.IsAbs(trimmedName) {
        return "", confinedFileNotFound(
            exception.NewError(
                "the file name may not be absolute",
                map[string]any{
                    "name": internal.BoundDiagnosticText(name),
                },
                nil,
            ),
        )
    }

    /* the climb is refused rather than folded away */
    cleanedName := filepath.Clean(trimmedName)
    if ".." == cleanedName || true == strings.HasPrefix(cleanedName, ".."+string(os.PathSeparator)) {
        return "", confinedFileNotFound(
            exception.NewError(
                "the file name may not climb out of the root directory",
                map[string]any{
                    "name": internal.BoundDiagnosticText(name),
                },
                nil,
            ),
        )
    }

    fullPath := filepath.Join(rootDirectory, cleanedName)

    /* a name that does not resolve, missing or passing through a file or a directory the process may not read, is a name the client got wrong */
    realPath, evalErr := filepath.EvalSymlinks(fullPath)
    if nil != evalErr {
        return "", confinedFileNotFound(evalErr)
    }

    absolutePath, absolutePathErr := filepath.Abs(realPath)
    if nil != absolutePathErr {
        return "", absolutePathErr
    }

    /* the containment is read on the relative path rather than as a textual prefix, since "." resolves names without a "./" and "/" would demand "//" */
    relativePath, relativeErr := filepath.Rel(absoluteRoot, absolutePath)
    if nil != relativeErr || ".." == relativePath || true == strings.HasPrefix(relativePath, ".."+string(os.PathSeparator)) {
        return "", confinedFileNotFound(
            exception.NewError(
                "the file resolves outside the root directory",
                map[string]any{
                    "name": internal.BoundDiagnosticText(name),
                },
                nil,
            ),
        )
    }

    pathInfo, statErr := os.Stat(realPath)
    if nil != statErr {
        return "", confinedFileNotFound(statErr)
    }

    if false == pathInfo.Mode().IsRegular() {
        return "", confinedFileNotFound(
            exception.NewError(
                "the confined file is not a regular file",
                map[string]any{
                    "name": internal.BoundDiagnosticText(name),
                    "mode": pathInfo.Mode().String(),
                },
                nil,
            ),
        )
    }

    return realPath, nil
}

func BuildContentDisposition(disposition string, filename string) string {
    if "" == filename {
        return disposition
    }

    asciiFallback := asciiFallbackFilename(filename)
    encoded := rfc5987EncodeFilename(filename)

    if encoded == asciiFallback {
        return fmt.Sprintf(`%s; filename="%s"`, disposition, asciiFallback)
    }

    return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disposition, asciiFallback, encoded)
}

func asciiFallbackFilename(filename string) string {
    builder := strings.Builder{}
    builder.Grow(len(filename))

    for _, runeChar := range filename {
        switch {
        case '\\' == runeChar, '"' == runeChar, '\r' == runeChar, '\n' == runeChar:
            continue
        case 0x20 > runeChar, 0x7E < runeChar:
            builder.WriteByte('_')
        default:
            builder.WriteRune(runeChar)
        }
    }

    result := builder.String()
    if "" == result {
        return "file"
    }

    return result
}

func rfc5987EncodeFilename(filename string) string {
    builder := strings.Builder{}
    builder.Grow(len(filename))

    for _, byteChar := range []byte(filename) {
        if true == isRfc5987AttrChar(byteChar) {
            builder.WriteByte(byteChar)
            continue
        }

        builder.WriteString(fmt.Sprintf("%%%02X", byteChar))
    }

    return builder.String()
}

func isRfc5987AttrChar(byteChar byte) bool {
    switch {
    case 'A' <= byteChar && 'Z' >= byteChar:
        return true
    case 'a' <= byteChar && 'z' >= byteChar:
        return true
    case '0' <= byteChar && '9' >= byteChar:
        return true
    case '!' == byteChar, '#' == byteChar, '$' == byteChar, '&' == byteChar, '+' == byteChar, '-' == byteChar, '.' == byteChar, '^' == byteChar, '_' == byteChar, '`' == byteChar, '|' == byteChar, '~' == byteChar:
        return true
    }

    return false
}

/* RedirectResponse answers a redirect to a location within this application: an absolute target, a scheme-relative one and one carrying a backslash are refused by panic, since a location built from client input is how an open redirect is minted. A zero status reads as 302. RedirectExternalResponse states a redirect that leaves the application. */
func RedirectResponse(location string, statusCode int) *Response {
    if true == isExternalRedirectLocation(location) {
        exception.Panic(
            exception.NewError(
                "the redirect location must be relative; an external target goes through RedirectExternalResponse",
                map[string]any{
                    "location": internal.BoundDiagnosticText(internal.RedactRefererForDiagnostics(location)),
                },
                nil,
            ),
        )
    }

    return RedirectExternalResponse(location, statusCode)
}

/* RedirectExternalResponse answers a redirect to any location, unguarded: calling it asserts the target is trusted, never raw client input. */
func RedirectExternalResponse(location string, statusCode int) *Response {
    if 0 == statusCode {
        statusCode = nethttp.StatusFound
    }

    headers := make(nethttp.Header)
    headers.Set("Location", location)

    return &Response{
        statusCode: statusCode,
        headers:    headers,
        bodyReader: nil,
    }
}

/* IsExternalRedirectLocation reports a location RedirectResponse refuses, for a declaration to refuse it at boot rather than the response panicking at request time. */
func IsExternalRedirectLocation(location string) bool {
    return isExternalRedirectLocation(location)
}

/* isExternalRedirectLocation reads the location as a browser will, trimmed as net/textproto writes it: a backslash leaves the origin, since several browsers fold it to "/" */
func isExternalRedirectLocation(location string) bool {
    emittedLocation := textproto.TrimString(location)

    if true == strings.Contains(emittedLocation, "\\") {
        return true
    }

    if true == strings.HasPrefix(emittedLocation, "//") {
        return true
    }

    parsedLocation, parseErr := neturl.Parse(emittedLocation)
    if nil != parseErr {
        return true
    }

    return "" != parsedLocation.Scheme
}

func RedirectFound(location string) *Response { return RedirectResponse(location, nethttp.StatusFound) }

func RedirectMovedPermanently(location string) *Response {
    return RedirectResponse(location, nethttp.StatusMovedPermanently)
}

func contentTypeByExtension(extension string) string {
    contentType := mime.TypeByExtension(extension)
    if "" != contentType {
        return contentType
    }

    return fallbackContentTypeByExtension[strings.ToLower(extension)]
}

var fallbackContentTypeByExtension = map[string]string{
    ".7z":          "application/x-7z-compressed",
    ".aac":         "audio/aac",
    ".avif":        "image/avif",
    ".bmp":         "image/bmp",
    ".css":         "text/css; charset=utf-8",
    ".csv":         "text/csv; charset=utf-8",
    ".doc":         "application/msword",
    ".docx":        "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    ".flac":        "audio/flac",
    ".gif":         "image/gif",
    ".gz":          "application/gzip",
    ".htm":         "text/html; charset=utf-8",
    ".html":        "text/html; charset=utf-8",
    ".ico":         "image/x-icon",
    ".jpeg":        "image/jpeg",
    ".jpg":         "image/jpeg",
    ".js":          "text/javascript; charset=utf-8",
    ".json":        "application/json",
    ".m4a":         "audio/mp4",
    ".map":         "application/json",
    ".md":          "text/markdown; charset=utf-8",
    ".mjs":         "text/javascript; charset=utf-8",
    ".mov":         "video/quicktime",
    ".mp3":         "audio/mpeg",
    ".mp4":         "video/mp4",
    ".mpeg":        "video/mpeg",
    ".oga":         "audio/ogg",
    ".ogg":         "audio/ogg",
    ".ogv":         "video/ogg",
    ".odp":         "application/vnd.oasis.opendocument.presentation",
    ".ods":         "application/vnd.oasis.opendocument.spreadsheet",
    ".odt":         "application/vnd.oasis.opendocument.text",
    ".otf":         "font/otf",
    ".pdf":         "application/pdf",
    ".png":         "image/png",
    ".ppt":         "application/vnd.ms-powerpoint",
    ".pptx":        "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    ".rar":         "application/vnd.rar",
    ".rtf":         "application/rtf",
    ".svg":         "image/svg+xml",
    ".tar":         "application/x-tar",
    ".tif":         "image/tiff",
    ".tiff":        "image/tiff",
    ".ttf":         "font/ttf",
    ".txt":         "text/plain; charset=utf-8",
    ".wasm":        "application/wasm",
    ".wav":         "audio/wav",
    ".weba":        "audio/webm",
    ".webm":        "video/webm",
    ".webmanifest": "application/manifest+json",
    ".webp":        "image/webp",
    ".woff":        "font/woff",
    ".woff2":       "font/woff2",
    ".xls":         "application/vnd.ms-excel",
    ".xlsx":        "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    ".xml":         "text/xml; charset=utf-8",
    ".zip":         "application/zip",
}
