package static

import (
    "fmt"
    "io"
    "io/fs"
    "mime"
    nethttp "net/http"
    "path"
    "path/filepath"
    "strings"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type FileServer struct {
    config     *fileServerConfig
    fileSystem fs.FS
    /* contentTags keeps the content tag of each file that carries no modification time, see entityTag */
    contentTags *sync.Map
}

/* NewFileServer builds a file server from its configuration, see Config. A configuration it cannot serve panics at construction, naming what is wrong: a cache max age below 0, unlimited or set beside CacheDisabled, the embedded mode without a filesystem, or a public directory the embedded filesystem does not hold as a directory. */
func NewFileServer(config Config) *FileServer {
    resolvedConfig := resolveFileServerConfig(config)

    mode := resolvedConfig.mode

    fileSystem := config.FileSystem

    if ModeFilesystem == mode {
        publicDirectory := strings.TrimSpace(config.PublicDirectory)
        if "" == publicDirectory {
            publicDirectory = "public"
        }

        if true == filepath.IsAbs(publicDirectory) {
            fileSystem = osDirFileSystem(publicDirectory)
        } else {
            root := strings.TrimSpace(config.Root)
            if "" == root {
                root = "."
            }

            absolutePublicDirectory := filepath.Join(root, publicDirectory)

            fileSystem = osDirFileSystem(absolutePublicDirectory)
        }
    }

    if nil == fileSystem {
        exception.Panic(exception.NewError("file system may not be nil for the file server", exceptioncontract.Context{"field": "Config.FileSystem"}, nil))
    }

    /* in the embedded mode the public directory must exist inside the embedded filesystem, so a directory the build did not embed is refused at construction rather than answering 404 for every asset */
    if ModeEmbedded == mode {
        embeddedPublicDirectory := strings.TrimSpace(config.PublicDirectory)
        if "" != embeddedPublicDirectory {
            publicDirectoryInfo, publicDirectoryErr := fs.Stat(fileSystem, embeddedPublicDirectory)
            if nil != publicDirectoryErr {
                exception.Panic(
                    exception.NewError(
                        "the public directory is not present in the embedded file system",
                        exceptioncontract.Context{
                            "publicDirectory": embeddedPublicDirectory,
                        },
                        publicDirectoryErr,
                    ),
                )
            }

            /* a name the build embedded as a file is refused apart from one it did not embed: the two are different mistakes in the build */
            if false == publicDirectoryInfo.IsDir() {
                exception.Panic(
                    exception.NewError(
                        "the public directory is a file in the embedded file system",
                        exceptioncontract.Context{
                            "publicDirectory": embeddedPublicDirectory,
                        },
                        nil,
                    ),
                )
            }
        }
    }

    return &FileServer{
        config:      resolvedConfig,
        fileSystem:  fileSystem,
        contentTags: &sync.Map{},
    }
}

/* ServeOptions is what one serve declares beside its request. */
type ServeOptions struct {
    /* Logger receives the serve's read failures and refusals: the emergency logger when left out; a typed nil is a wiring defect and panics naming the field. */
    Logger loggingcontract.Logger
}

const serveLoggerField = "ServeOptions.Logger"

func (instance *FileServer) ServeReader(
    request httpcontract.Request,
    options ServeOptions,
) (int, nethttp.Header, io.ReadCloser, bool) {
    logger := resolveServeLogger(options.Logger)

    if true == internal.IsNilInterface(request) {
        logger.Warning("static serve reader skipped because request is nil", nil)

        return 0, nil, nil, false
    }

    statusCode, headers, file, fileInfo, ok := instance.serveForStreaming(request, logger)
    if false == ok {
        return 0, nil, nil, false
    }

    if nethttp.StatusNotModified == statusCode {
        return statusCode, headers, nil, true
    }

    if nethttp.MethodHead == request.HttpRequest().Method {
        if nil == headers {
            headers = nethttp.Header{}
        }

        headers.Set("Content-Length", formatContentLength(fileInfo.Size()))

        _ = file.Close()
        return nethttp.StatusOK, headers, nil, true
    }

    readCloser, ok := file.(io.ReadCloser)
    if false == ok {
        _ = file.Close()

        logger.Error(
            "static serve reader file is not a read closer",
            loggingcontract.Context{
                "type": fmt.Sprintf("%T", file),
            },
        )

        return 0, nil, nil, false
    }

    if nil == headers {
        headers = nethttp.Header{}
    }

    if 0 < fileInfo.Size() {
        headers.Set("Content-Length", formatContentLength(fileInfo.Size()))
    }

    return nethttp.StatusOK, headers, readCloser, true
}

type resolvedFile struct {
    relativePath string
    file         fs.File
    fileInfo     fs.FileInfo
    headers      nethttp.Header
    notModified  bool
}

func (instance *FileServer) Serve(
    request httpcontract.Request,
    options ServeOptions,
) (int, nethttp.Header, []byte, bool) {
    logger := resolveServeLogger(options.Logger)

    if true == internal.IsNilInterface(request) {
        logger.Warning("static serve skipped because request is nil", nil)

        return 0, nil, nil, false
    }

    resolved, ok := instance.resolveAndOpen(request, logger)
    if false == ok {
        return 0, nil, nil, false
    }

    if true == resolved.notModified {
        return nethttp.StatusNotModified, resolved.headers, nil, true
    }

    defer func() {
        if nil != resolved.file {
            _ = resolved.file.Close()
        }
    }()

    if nethttp.MethodHead == request.HttpRequest().Method {
        resolved.headers.Set("Content-Length", formatContentLength(resolved.fileInfo.Size()))

        logger.Debug(
            "static serve head success",
            loggingcontract.Context{
                "relativePath": resolved.relativePath,
                "size":         resolved.fileInfo.Size(),
                "contentType":  resolved.headers.Get("Content-Type"),
            },
        )

        return nethttp.StatusOK, resolved.headers, nil, true
    }

    content, readErr := io.ReadAll(resolved.file)
    if nil != readErr {
        logger.Error(
            "static serve read failed",
            exception.LogContext(
                readErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "relativePath": resolved.relativePath,
                    },
                },
            ),
        )

        return nethttp.StatusInternalServerError, nil, nil, true
    }

    if 0 < resolved.fileInfo.Size() {
        resolved.headers.Set("Content-Length", formatContentLength(resolved.fileInfo.Size()))
    }

    logger.Debug(
        "static serve success",
        loggingcontract.Context{
            "relativePath": resolved.relativePath,
            "size":         len(content),
            "contentType":  resolved.headers.Get("Content-Type"),
        },
    )

    return nethttp.StatusOK, resolved.headers, content, true
}

func (instance *FileServer) resolveAndOpen(
    request httpcontract.Request,
    logger loggingcontract.Logger,
) (*resolvedFile, bool) {
    method := request.HttpRequest().Method

    if false == isRetrievalMethod(method) {
        /* debug, since with the middleware registered globally this fires for every POST and PUT */
        logger.Debug(
            "static serve method not eligible",
            loggingcontract.Context{
                "method": method,
            },
        )

        return nil, false
    }

    /* the spelling the router matched, not the decoded URL.Path, so an encoded separator names a file whose name carries "%2F" rather than a file under another prefix the access-control matcher never weighed */
    routedPath := melodyhttp.RequestPathAsRouted(internal.RequestPathAsSent(request.HttpRequest().URL))
    requestPath := routedPath

    if true == hasExcludedPathPrefix(requestPath, instance.config.excludedPathList) {
        logger.Debug(
            "static serve excluded path",
            loggingcontract.Context{
                "path": requestPath,
            },
        )

        return nil, false
    }

    if "" != instance.config.stripPrefix {
        if true == strings.HasPrefix(requestPath, instance.config.stripPrefix) {
            logger.Debug(
                "static serve strip prefix match",
                loggingcontract.Context{
                    "path":        requestPath,
                    "stripPrefix": instance.config.stripPrefix,
                },
            )

            requestPath = strings.TrimPrefix(requestPath, instance.config.stripPrefix)
            if "" == requestPath {
                requestPath = "/"
            }
        } else {
            /* debug, since every request outside the mounted prefix takes this exit */
            logger.Debug(
                "static serve strip prefix mismatch",
                loggingcontract.Context{
                    "path":        requestPath,
                    "stripPrefix": instance.config.stripPrefix,
                },
            )

            return nil, false
        }
    } else {
        logger.Debug(
            "static serve without strip prefix",
            loggingcontract.Context{
                "path": requestPath,
            },
        )
    }

    receivedPath := requestPath
    if false == strings.HasPrefix(receivedPath, "/") {
        receivedPath = "/" + receivedPath
    }

    cleanedPath := path.Clean(receivedPath)

    if "." == cleanedPath || "" == cleanedPath {
        cleanedPath = "/"
    }

    if "/" == cleanedPath {
        /* a spelling that folds into the root is refused, since the matchers in front compare the raw path and "/open/.." would serve the mount's index page from behind another prefix's rule; the mount root itself, with or without its trailing slash, is canonical */
        canonicalRoot := strings.TrimSuffix(instance.config.stripPrefix, "/")

        if canonicalRoot != routedPath && canonicalRoot+"/" != routedPath {
            logger.Warning(
                "static serve non canonical path",
                loggingcontract.Context{
                    "path":          routedPath,
                    "canonicalPath": canonicalRoot + "/",
                },
            )

            return nil, false
        }

        /* the mount root answers with the configured index file */
        cleanedPath = "/" + instance.config.indexFile

        /* the exclusion list is consulted again for the resolved index file, so an exclusion naming it fires for "/" too */
        if true == hasExcludedPathPrefix(strings.TrimSuffix(instance.config.stripPrefix, "/")+cleanedPath, instance.config.excludedPathList) {
            logger.Debug(
                "static serve excluded path",
                loggingcontract.Context{
                    "path": requestPath,
                },
            )

            return nil, false
        }
    } else {
        /* the matchers in front compare the raw path, so a folded target would serve a file behind a url access control never saw */
        canonicalPath := strings.TrimSuffix(instance.config.stripPrefix, "/") + cleanedPath

        if canonicalPath != routedPath {
            logger.Warning(
                "static serve non canonical path",
                loggingcontract.Context{
                    "path":          routedPath,
                    "canonicalPath": canonicalPath,
                },
            )

            return nil, false
        }

        if true == hasDotPrefixedPathElement(cleanedPath, instance.config.allowedDotPrefixList) {
            logger.Warning(
                "static serve dot prefixed path element",
                loggingcontract.Context{
                    "cleanedPath": cleanedPath,
                },
            )

            return nil, false
        }
    }

    relativePath := strings.TrimPrefix(cleanedPath, "/")

    if ModeEmbedded == instance.config.mode && "" != instance.config.publicDirectory {
        relativePath = path.Join(instance.config.publicDirectory, relativePath)
    }

    logger.Debug(
        "static serve path resolved",
        loggingcontract.Context{
            "mode":            instance.config.mode,
            "cleanedPath":     cleanedPath,
            "relativePath":    relativePath,
            "publicDirectory": instance.config.publicDirectory,
        },
    )

    if false == fs.ValidPath(relativePath) {
        logger.Warning(
            "static serve invalid relative path",
            loggingcontract.Context{
                "relativePath": relativePath,
            },
        )

        return nil, false
    }

    file, openErr := instance.fileSystem.Open(relativePath)
    if nil != openErr {
        logOpenFailure(logger, relativePath, openErr)

        return nil, false
    }

    fileInfo, statErr := file.Stat()
    if nil != statErr {
        _ = file.Close()

        logger.Debug(
            "static serve stat failed",
            exception.LogContext(
                statErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "relativePath": relativePath,
                    },
                },
            ),
        )

        return nil, false
    }

    if true == fileInfo.IsDir() {
        _ = file.Close()

        logger.Info(
            "static serve target is directory",
            loggingcontract.Context{
                "relativePath": relativePath,
            },
        )

        return nil, false
    }

    /* only a regular file is served, read off the opened handle: a FIFO would park the goroutine and a device or socket is not a file's bytes */
    if false == fileInfo.Mode().IsRegular() {
        _ = file.Close()

        logger.Info(
            "static serve target is not a regular file",
            loggingcontract.Context{
                "relativePath": relativePath,
                "mode":         fileInfo.Mode().String(),
            },
        )

        return nil, false
    }

    headers := nethttp.Header{}

    /* a file whose type no table knows is announced as bytes, never left to a caller's preset or a sniff */
    contentType := ""
    extension := path.Ext(relativePath)
    if "" != extension {
        contentType = contentTypeByExtension(extension)
    }
    if "" == contentType {
        contentType = contentTypeOctetStream
    }
    headers.Set("Content-Type", contentType)

    notModified := false

    private := false == instance.config.privateMarkIgnored && true == melodyhttp.ResponseMarkedPrivate(request)

    /* with the cache off a marked file still says private: a shared cache that stores an unlabelled response would hand it on */
    if false == instance.config.enableCache && true == private {
        headers.Set("Cache-Control", "private")
    }

    if true == instance.config.enableCache {
        etag := instance.entityTag(relativePath, fileInfo)
        if "" != etag {
            headers.Set("ETag", etag)
        }

        /* a filesystem with no modification time reports the zero instant, so no Last-Modified is sent and the entity tag is the only validator */
        if false == fileInfo.ModTime().IsZero() {
            lastModified := fileInfo.ModTime().UTC().Format(nethttp.TimeFormat)
            headers.Set("Last-Modified", lastModified)
        }

        cacheControl := buildCacheControlValue(instance.config.cacheMaxAge, private)
        if "" != cacheControl {
            headers.Set("Cache-Control", cacheControl)
        }

        ifNoneMatch := request.Header("If-None-Match")
        if true == EtagMatchesIfNoneMatch(ifNoneMatch, etag) {
            logger.Debug(
                "static serve 304 by etag",
                loggingcontract.Context{
                    "relativePath": relativePath,
                    "etag":         etag,
                },
            )

            _ = file.Close()

            return &resolvedFile{
                relativePath: relativePath,
                file:         nil,
                fileInfo:     fileInfo,
                headers:      headers,
                notModified:  true,
            }, true
        }

        /* the modification date is consulted only when no entity tag was offered: a client that sent one stated which bytes it holds, and a deploy may keep modification times while changing content */
        if "" == strings.TrimSpace(ifNoneMatch) && false == fileInfo.ModTime().IsZero() {
            ifModifiedSince := request.Header("If-Modified-Since")
            if "" != ifModifiedSince {
                /* an HTTP date may take any of three formats */
                if clientTime, parseErr := nethttp.ParseTime(ifModifiedSince); nil == parseErr {
                    modifiedAt := fileInfo.ModTime().UTC().Truncate(time.Second)

                    if false == modifiedAt.After(clientTime) {
                        logger.Debug(
                            "static serve 304 by last-modified",
                            loggingcontract.Context{
                                "relativePath":    relativePath,
                                "ifModifiedSince": ifModifiedSince,
                            },
                        )

                        _ = file.Close()

                        return &resolvedFile{
                            relativePath: relativePath,
                            file:         nil,
                            fileInfo:     fileInfo,
                            headers:      headers,
                            notModified:  true,
                        }, true
                    }
                }
            }
        }
    }

    return &resolvedFile{
        relativePath: relativePath,
        file:         file,
        fileInfo:     fileInfo,
        headers:      headers,
        notModified:  notModified,
    }, true
}

/* the streaming resolution logs as the buffered one does, since every static byte served is resolved here */
func (instance *FileServer) serveForStreaming(
    request httpcontract.Request,
    logger loggingcontract.Logger,
) (int, nethttp.Header, fs.File, fs.FileInfo, bool) {
    if true == internal.IsNilInterface(request) {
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

const contentTypeOctetStream = "application/octet-stream"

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

/* logOpenFailure records an ordinary miss at debug, since the static server is consulted for every unrouted request, and a refusal at warning, worded by its cause: a containment guard of dirFileSystem.Open, the operating system, or a path that is not a regular file. */
func logOpenFailure(logger loggingcontract.Logger, relativePath string, openErr error) {
    logContext := exception.LogContext(
        openErr,
        exception.LogContextOptions{
            Extra: exceptioncontract.Context{
                "relativePath": relativePath,
            },
        },
    )

    var notRegularFile *notRegularFileError
    if true == exception.ChainAs(openErr, &notRegularFile) {
        logContext["mode"] = notRegularFile.mode.String()
        logger.Warning("static serve refused a path that is not a regular file", logContext)

        return
    }

    /* the containment guards answer the bare fs.ErrPermission, the operating system a *fs.PathError carrying it */
    var pathErr *fs.PathError
    if true == exception.ChainAs(openErr, &pathErr) && true == exception.ChainIs(openErr, fs.ErrPermission) {
        logger.Warning("static serve could not open a path the operating system refused", logContext)

        return
    }

    if true == exception.ChainIs(openErr, fs.ErrPermission) {
        logger.Warning("static serve refused a path that resolves outside the served directory", logContext)

        return
    }

    logger.Debug("static serve open failed", logContext)
}

/* resolveServeLogger answers the logger a serve reports its read failures and refusals in: the emergency logger when none is handed; a typed nil is a wiring defect and panics, naming the options field. */
func resolveServeLogger(logger loggingcontract.Logger) loggingcontract.Logger {
    resolved, resolveErr := logging.ResolveOptionalLogger(logger, "static file server", serveLoggerField)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return resolved
}
