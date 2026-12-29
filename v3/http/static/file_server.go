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

    "github.com/precision-soft/melody/v3/exception"
    exceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v3/http"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    "github.com/precision-soft/melody/v3/internal"
    "github.com/precision-soft/melody/v3/logging"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
)

type FileServer struct {
    config      *FileServerConfig
    fileSystem  fs.FS
    contentTags *sync.Map
}

func NewFileServer(options *Options) *FileServer {
    /* nil options are refused, since the default would be a live file server over the "public" directory */
    if nil == options {
        exception.Panic(
            exception.NewError("options are required for the static file server", nil, nil),
        )
    }

    fileSystem := options.fileSystem

    if ModeFilesystem == options.fileServerConfig.mode {
        publicDir := strings.TrimSpace(options.fileServerConfig.publicDir)
        if "" == publicDir {
            publicDir = "public"
        }

        if true == filepath.IsAbs(publicDir) {
            fileSystem = osDirFileSystem(publicDir)
        } else {
            root := strings.TrimSpace(options.root)
            if "" == root {
                root = "."
            }

            absolutePublicDir := filepath.Join(root, publicDir)

            fileSystem = osDirFileSystem(absolutePublicDir)
        }
    }

    if nil == fileSystem {
        exception.Panic(exception.NewError("file system may not be nil for the file server", nil, nil))
    }

    if ModeEmbedded == options.fileServerConfig.mode {
        embeddedPublicDir := strings.TrimSpace(options.fileServerConfig.publicDir)
        if "" != embeddedPublicDir {
            embeddedPublicDir = path.Clean(embeddedPublicDir)

            publicDirInfo, publicDirErr := fs.Stat(fileSystem, embeddedPublicDir)
            if nil != publicDirErr {
                exception.Panic(
                    exception.NewError(
                        "the public directory is not present in the embedded file system",
                        exceptioncontract.Context{
                            "publicDir": embeddedPublicDir,
                        },
                        publicDirErr,
                    ),
                )
            }

            if false == publicDirInfo.IsDir() {
                exception.Panic(
                    exception.NewError(
                        "the public directory is a file in the embedded file system",
                        exceptioncontract.Context{
                            "publicDir": embeddedPublicDir,
                        },
                        nil,
                    ),
                )
            }
        }
    }

    /* the configuration is copied, struct and both lists: requests read these fields with no lock */
    configCopy := *options.fileServerConfig
    configCopy.allowedDotPrefixList = append([]string{}, options.fileServerConfig.allowedDotPrefixList...)
    configCopy.excludedPathList = append([]string{}, options.fileServerConfig.excludedPathList...)
    config := &configCopy

    if "" == config.indexFile {
        config.indexFile = "index.html"
    }

    /* an explicit zero is honoured as max-age=0; only a negative value takes the default */
    if true == config.enableCache && 0 > config.cacheMaxAge {
        config.cacheMaxAge = 3600
    }

    return &FileServer{
        config:      config,
        fileSystem:  fileSystem,
        contentTags: &sync.Map{},
    }
}

func (instance *FileServer) ServeReader(
    request httpcontract.Request,
    logger loggingcontract.Logger,
) (int, nethttp.Header, io.ReadCloser, bool) {
    logger = logging.EnsureLogger(logger)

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
    logger loggingcontract.Logger,
) (int, nethttp.Header, []byte, bool) {
    logger = logging.EnsureLogger(logger)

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
                "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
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
                exceptioncontract.Context{
                    "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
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
            "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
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
        logger.Debug(
            "static serve method not eligible",
            loggingcontract.Context{
                "method": internal.BoundDiagnosticText(method),
            },
        )

        return nil, false
    }

    /* the spelling the router matched, not the decoded URL.Path, so an encoded separator names no file under another prefix */
    routedPath := melodyhttp.RequestPathAsRouted(internal.RequestPathAsSent(request.HttpRequest().URL))
    requestPath := routedPath

    if true == hasExcludedPathPrefix(requestPath, instance.config.excludedPathList) {
        logger.Debug(
            "static serve excluded path",
            loggingcontract.Context{
                "path": internal.BoundDiagnosticText(requestPath),
            },
        )

        return nil, false
    }

    if "" != instance.config.stripPrefix {
        if true == stripPrefixClaims(requestPath, instance.config.stripPrefix) {
            logger.Debug(
                "static serve strip prefix match",
                loggingcontract.Context{
                    "path":        internal.BoundDiagnosticText(requestPath),
                    "stripPrefix": instance.config.stripPrefix,
                },
            )

            requestPath = strings.TrimPrefix(requestPath, instance.config.stripPrefix)
            if "" == requestPath {
                requestPath = "/"
            }
        } else {
            logger.Debug(
                "static serve strip prefix mismatch",
                loggingcontract.Context{
                    "path":        internal.BoundDiagnosticText(requestPath),
                    "stripPrefix": instance.config.stripPrefix,
                },
            )

            return nil, false
        }
    } else {
        logger.Debug(
            "static serve without strip prefix",
            loggingcontract.Context{
                "path": internal.BoundDiagnosticText(requestPath),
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
        /* a spelling that folds into the root is refused, since the matchers in front compare the raw path */
        canonicalRoot := strings.TrimSuffix(instance.config.stripPrefix, "/")

        if canonicalRoot != routedPath && canonicalRoot+"/" != routedPath {
            logger.Warning(
                "static serve non canonical path",
                loggingcontract.Context{
                    "path":          internal.BoundDiagnosticText(routedPath),
                    "canonicalPath": canonicalRoot + "/",
                },
            )

            return nil, false
        }

        cleanedPath = "/" + instance.config.indexFile

        /* the exclusion list is consulted again for the resolved index file, so an exclusion naming it fires for "/" too */
        if true == hasExcludedPathPrefix(strings.TrimSuffix(instance.config.stripPrefix, "/")+cleanedPath, instance.config.excludedPathList) {
            logger.Debug(
                "static serve excluded path",
                loggingcontract.Context{
                    "path": internal.BoundDiagnosticText(requestPath),
                },
            )

            return nil, false
        }
    } else {
        /* the file must sit at exactly the path received, since the matchers in front compare the raw path */
        canonicalPath := strings.TrimSuffix(instance.config.stripPrefix, "/") + cleanedPath

        if canonicalPath != routedPath {
            logger.Warning(
                "static serve non canonical path",
                loggingcontract.Context{
                    "path":          internal.BoundDiagnosticText(routedPath),
                    "canonicalPath": internal.BoundDiagnosticText(canonicalPath),
                },
            )

            return nil, false
        }

        if true == hasDotPrefixedPathElement(cleanedPath, instance.config.allowedDotPrefixList) {
            logger.Warning(
                "static serve dot prefixed path element",
                loggingcontract.Context{
                    "cleanedPath": internal.BoundDiagnosticText(cleanedPath),
                },
            )

            return nil, false
        }
    }

    relativePath := strings.TrimPrefix(cleanedPath, "/")

    if ModeEmbedded == instance.config.mode && "" != instance.config.publicDir {
        relativePath = path.Join(instance.config.publicDir, relativePath)
    }

    logger.Debug(
        "static serve path resolved",
        loggingcontract.Context{
            "mode":         instance.config.mode,
            "cleanedPath":  internal.BoundDiagnosticText(cleanedPath),
            "relativePath": internal.BoundDiagnosticText(relativePath),
            "publicDir":    instance.config.publicDir,
        },
    )

    if false == fs.ValidPath(relativePath) {
        logger.Warning(
            "static serve invalid relative path",
            loggingcontract.Context{
                "relativePath": internal.BoundDiagnosticText(relativePath),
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
                exceptioncontract.Context{
                    "relativePath": internal.BoundDiagnosticText(relativePath),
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
                "relativePath": internal.BoundDiagnosticText(relativePath),
            },
        )

        return nil, false
    }

    /* only a regular file is served, read off the opened handle: a FIFO would park the goroutine */
    if false == fileInfo.Mode().IsRegular() {
        _ = file.Close()

        logger.Info(
            "static serve target is not a regular file",
            loggingcontract.Context{
                "relativePath": internal.BoundDiagnosticText(relativePath),
                "mode":         fileInfo.Mode().String(),
            },
        )

        return nil, false
    }

    headers := nethttp.Header{}

    extension := path.Ext(relativePath)
    if "" != extension {
        contentType := contentTypeByExtension(extension)
        if "" != contentType {
            headers.Set("Content-Type", contentType)
        }
    }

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
                    "relativePath": internal.BoundDiagnosticText(relativePath),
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

        /* the modification date is read only without an entity tag: a deploy may keep modification times while changing content */
        if "" == strings.TrimSpace(ifNoneMatch) && false == fileInfo.ModTime().IsZero() {
            ifModifiedSince := request.Header("If-Modified-Since")
            if "" != ifModifiedSince {
                if clientTime, parseErr := nethttp.ParseTime(ifModifiedSince); nil == parseErr {
                    modifiedAt := fileInfo.ModTime().UTC().Truncate(time.Second)

                    if false == modifiedAt.After(clientTime) {
                        logger.Debug(
                            "static serve 304 by last-modified",
                            loggingcontract.Context{
                                "relativePath":    internal.BoundDiagnosticText(relativePath),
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

func (instance *FileServer) serveForStreaming(
    request httpcontract.Request,
    logger loggingcontract.Logger,
) (int, nethttp.Header, fs.File, fs.FileInfo, bool) {
    logger = logging.EnsureLogger(logger)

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

func contentTypeByExtension(extension string) string {
    contentType := mime.TypeByExtension(extension)
    if "" != contentType {
        return contentType
    }

    return fallbackContentTypeByExtension[strings.ToLower(extension)]
}

var fallbackContentTypeByExtension = map[string]string{
    ".css":   "text/css; charset=utf-8",
    ".ico":   "image/x-icon",
    ".js":    "text/javascript; charset=utf-8",
    ".json":  "application/json",
    ".map":   "application/json",
    ".mjs":   "text/javascript; charset=utf-8",
    ".otf":   "font/otf",
    ".svg":   "image/svg+xml",
    ".ttf":   "font/ttf",
    ".wasm":  "application/wasm",
    ".webp":  "image/webp",
    ".woff":  "font/woff",
    ".woff2": "font/woff2",
}

func logOpenFailure(logger loggingcontract.Logger, relativePath string, openErr error) {
    logContext := exception.LogContext(
        openErr,
        exceptioncontract.Context{
            "relativePath": internal.BoundDiagnosticText(relativePath),
        },
    )

    /* the open error spells the path it was given, so its text and the causes copied from it are bounded like the field */
    for _, key := range []string{"error", "cause"} {
        if text, isString := logContext[key].(string); true == isString {
            logContext[key] = internal.BoundDiagnosticText(text)
        }
    }

    if causeChain, isList := logContext["causeChain"].([]string); true == isList {
        boundedCauseChain := make([]string, 0, len(causeChain))
        for _, cause := range causeChain {
            boundedCauseChain = append(boundedCauseChain, internal.BoundDiagnosticText(cause))
        }

        logContext["causeChain"] = boundedCauseChain
    }

    var notRegularFile *notRegularFileError
    if true == exception.ChainAs(openErr, &notRegularFile) {
        logContext["mode"] = notRegularFile.mode.String()
        logger.Warning("static serve refused a path that is not a regular file", logContext)

        return
    }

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
