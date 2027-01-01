package static

import (
    "errors"
    "io"
    "io/fs"
    nethttp "net/http"
    "os"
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
    "github.com/precision-soft/melody/v4/internal/bootseam"
    "github.com/precision-soft/melody/v4/internal/compression"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type FileServer struct {
    config     *fileServerConfig
    fileSystem fs.FS
    /* contentTags keeps the content digest of each file that carries no modification time, see contentDigest */
    contentTags     *sync.Map
    compressedCache *compressedCache
}

func refuseAPublicDirectoryThatIsNotADirectory(publicDirectory string) {
    /* an absent directory is an application with no assets, every request answered 404; the application's boot refuses one its environment names */
    publicDirectoryInfo, publicDirectoryErr := os.Stat(publicDirectory)
    if true == errors.Is(publicDirectoryErr, fs.ErrNotExist) {
        return
    }

    if nil != publicDirectoryErr {
        exception.Panic(exception.NewError("the public directory cannot be read", exceptioncontract.Context{"field": "Config.PublicDirectory", "publicDirectory": publicDirectory}, publicDirectoryErr))
    }

    if false == publicDirectoryInfo.IsDir() {
        exception.Panic(exception.NewError("the public directory is not a directory", exceptioncontract.Context{"field": "Config.PublicDirectory", "publicDirectory": publicDirectory}, nil))
    }
}

/* NewFileServer panics at construction, naming what is wrong, on a configuration it cannot serve. */
func NewFileServer(config Config) *FileServer {
    resolvedConfig := resolveFileServerConfig(config)

    mode := resolvedConfig.mode

    fileSystem := config.FileSystem
    servedDirectory := ""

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

            publicDirectory = filepath.Join(root, publicDirectory)

            fileSystem = osDirFileSystem(publicDirectory)
        }

        refuseAPublicDirectoryThatIsNotADirectory(publicDirectory)

        servedDirectory = publicDirectory
    }

    if nil == fileSystem {
        exception.Panic(exception.NewError("file system may not be nil for the file server", exceptioncontract.Context{"field": "Config.FileSystem"}, nil))
    }

    /* in the embedded mode the public directory must exist inside the embedded filesystem, so a directory the build did not embed is refused at construction rather than answering 404 for every asset */
    if ModeEmbedded == mode {
        embeddedPublicDirectory := strings.TrimSpace(config.PublicDirectory)
        if "" != embeddedPublicDirectory {
            embeddedPublicDirectory = path.Clean(embeddedPublicDirectory)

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
        config:          resolvedConfig,
        fileSystem:      fileSystem,
        contentTags:     &sync.Map{},
        compressedCache: openCompressedCache(config, servedDirectory),
    }
}

/* VerifyConfig judges at boot what NewFileServer would refuse of the doors that touch no file. */
func VerifyConfig(token bootseam.Token, config Config) (verifyErr error) {
    token.MustBeValid("static.VerifyConfig")

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        verifyErr = exception.PanicCause(recoveredValue)
        if nil == verifyErr {
            panic(recoveredValue)
        }
    }()

    resolvedConfig := resolveFileServerConfig(config)

    servedDirectory := ""
    if ModeFilesystem == resolvedConfig.mode {
        servedDirectory = strings.TrimSpace(config.PublicDirectory)
        if "" == servedDirectory {
            servedDirectory = "public"
        }

        if false == filepath.IsAbs(servedDirectory) {
            root := strings.TrimSpace(config.Root)
            if "" == root {
                root = "."
            }

            servedDirectory = filepath.Join(root, servedDirectory)
        }
    }

    newCompressedCache(config, servedDirectory)

    return nil
}

/* ServeOptions is what one serve declares beside its request. */
type ServeOptions struct {
    /* Logger receives the serve's read failures and refusals: the emergency logger when left out; a typed nil is a wiring defect and panics naming the field. */
    Logger loggingcontract.Logger
}

const serveLoggerField = "ServeOptions.Logger"

/* ServeResult is what Serve answers: Served false leaves the request to the next handler, and the rest is then zero. */
type ServeResult struct {
    StatusCode int
    Headers    nethttp.Header
    Body       []byte
    Served     bool
}

/* ServeReaderResult is what ServeReader answers; the caller closes a non-nil Body. */
type ServeReaderResult struct {
    StatusCode int
    Headers    nethttp.Header
    Body       io.ReadCloser
    Served     bool
}

func (instance *FileServer) ServeReader(
    request httpcontract.Request,
    options ServeOptions,
) ServeReaderResult {
    statusCode, headers, body, served := instance.serveReader(request, options)

    return ServeReaderResult{StatusCode: statusCode, Headers: headers, Body: body, Served: served}
}

func (instance *FileServer) serveReader(
    request httpcontract.Request,
    options ServeOptions,
) (int, nethttp.Header, io.ReadCloser, bool) {
    logger := resolveServeLogger(options.Logger)

    if true == exception.IsNil(request) {
        logger.Warning("static serve reader skipped because request is nil", nil)

        return 0, nil, nil, false
    }

    resolved, ok := instance.resolveAndOpen(request, logger)
    if false == ok {
        return 0, nil, nil, false
    }

    return instance.answer(request, resolved, logger)
}

type resolvedFile struct {
    relativePath string
    file         fs.File
    fileInfo     fs.FileInfo
    coding       string
    headers      nethttp.Header
    notModified  bool
    /* an If-Match or If-Unmodified-Since the representation does not meet: 412, the method not performed */
    preconditionFailed bool
}

func (instance *FileServer) Serve(
    request httpcontract.Request,
    options ServeOptions,
) ServeResult {
    statusCode, headers, body, served := instance.serve(request, options)

    return ServeResult{StatusCode: statusCode, Headers: headers, Body: body, Served: served}
}

func (instance *FileServer) serve(
    request httpcontract.Request,
    options ServeOptions,
) (int, nethttp.Header, []byte, bool) {
    logger := resolveServeLogger(options.Logger)

    if true == exception.IsNil(request) {
        logger.Warning("static serve skipped because request is nil", nil)

        return 0, nil, nil, false
    }

    resolved, ok := instance.resolveAndOpen(request, logger)
    if false == ok {
        return 0, nil, nil, false
    }

    statusCode, headers, body, answered := instance.answer(request, resolved, logger)
    if false == answered {
        return 0, nil, nil, false
    }

    if nil == body {
        if nethttp.MethodHead == request.HttpRequest().Method {
            logger.Debug(
                "static serve head success",
                loggingcontract.Context{
                    "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
                    "size":         resolved.fileInfo.Size(),
                    "contentType":  headers.Get("Content-Type"),
                },
            )
        }

        return statusCode, headers, nil, true
    }

    defer func() {
        _ = body.Close()
    }()

    content, readErr := io.ReadAll(body)
    if nil != readErr {
        logger.Error(
            "static serve read failed",
            exception.LogContext(
                readErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
                    },
                },
            ),
        )

        return nethttp.StatusInternalServerError, nil, nil, true
    }

    logger.Debug(
        "static serve success",
        loggingcontract.Context{
            "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
            "size":         len(content),
            "contentType":  headers.Get("Content-Type"),
        },
    )

    return statusCode, headers, content, true
}

/* stripPrefixClaims answers whether the prefix ends at a segment boundary of the path, so "/static" claims "/static/app.js" and never "/staticfiles/app.js" */
func stripPrefixClaims(requestPath string, stripPrefix string) bool {
    if false == strings.HasPrefix(requestPath, stripPrefix) {
        return false
    }

    return len(requestPath) == len(stripPrefix) || true == strings.HasSuffix(stripPrefix, "/") || '/' == requestPath[len(stripPrefix)]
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
                "method": internal.BoundDiagnosticText(method),
            },
        )

        return nil, false
    }

    /* the raw spelling, so an encoded separator never names a file under a prefix access control did not weigh */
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
            /* debug, since every request outside the mounted prefix takes this exit */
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
        /* the matchers compare the raw path, so "/open/.." would serve the index from behind another rule */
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

        /* the mount root answers with the configured index file */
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
        /* the matchers in front compare the raw path, so a folded target would serve a file behind a url access control never saw */
        canonicalPath := strings.TrimSuffix(instance.config.stripPrefix, "/") + cleanedPath

        /* a directory url is an ordinary miss the router serves, not a folded path */
        if canonicalPath+"/" == routedPath {
            logger.Debug(
                "static serve directory path",
                loggingcontract.Context{
                    "path": internal.BoundDiagnosticText(routedPath),
                },
            )

            return nil, false
        }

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

    if ModeEmbedded == instance.config.mode && "" != instance.config.publicDirectory {
        relativePath = path.Join(instance.config.publicDirectory, relativePath)
    }

    logger.Debug(
        "static serve path resolved",
        loggingcontract.Context{
            "mode":            instance.config.mode,
            "cleanedPath":     internal.BoundDiagnosticText(cleanedPath),
            "relativePath":    internal.BoundDiagnosticText(relativePath),
            "publicDirectory": instance.config.publicDirectory,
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
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "relativePath": internal.BoundDiagnosticText(relativePath),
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
                "relativePath": internal.BoundDiagnosticText(relativePath),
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
                "relativePath": internal.BoundDiagnosticText(relativePath),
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
        contentType = internal.ContentTypeByExtension(extension)
    }
    if "" == contentType {
        contentType = contentTypeOctetStream
    }
    headers.Set("Content-Type", contentType)

    selected := instance.selectRepresentation(request, relativePath, file, fileInfo, contentType, logger)
    file = selected.file
    fileInfo = selected.fileInfo

    /* every answer of a negotiating server, the 304 included, so a shared cache keeps one entry per coding */
    if true == instance.negotiatesEncoding() {
        compression.AddVaryAcceptEncoding(headers)
    }

    notModified := false

    private := false == instance.config.privateMarkIgnored && true == melodyhttp.ResponseMarkedPrivate(request)

    /* with the cache off a marked file still says private: a shared cache that stores an unlabelled response would hand it on */
    if false == instance.config.enableCache && true == private {
        headers.Set("Cache-Control", "private")
    }

    if true == instance.config.enableCache {
        etag := instance.representationEntityTag(selected)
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

        /* a list header may arrive over several lines, each a part of one comma-separated list */
        if false == preconditionsHold(strings.Join(request.HttpRequest().Header.Values("If-Match"), ","), request.Header("If-Unmodified-Since"), etag, fileInfo.ModTime()) {
            logger.Debug(
                "static serve 412 by precondition",
                loggingcontract.Context{
                    "relativePath": internal.BoundDiagnosticText(relativePath),
                    "etag":         etag,
                },
            )

            _ = file.Close()

            return &resolvedFile{
                relativePath:       relativePath,
                file:               nil,
                fileInfo:           fileInfo,
                coding:             selected.coding,
                headers:            headers,
                preconditionFailed: true,
            }, true
        }

        ifNoneMatch := strings.Join(request.HttpRequest().Header.Values("If-None-Match"), ",")
        if true == etagMatchesIfNoneMatch(ifNoneMatch, etag) {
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
                coding:       selected.coding,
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
                                "relativePath":    internal.BoundDiagnosticText(relativePath),
                                "ifModifiedSince": ifModifiedSince,
                            },
                        )

                        _ = file.Close()

                        return &resolvedFile{
                            relativePath: relativePath,
                            file:         nil,
                            fileInfo:     fileInfo,
                            coding:       selected.coding,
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
        coding:       selected.coding,
        headers:      headers,
        notModified:  notModified,
    }, true
}

func (instance *FileServer) representationEntityTag(selected representation) string {
    if "" != selected.entityTagValue {
        return formatEtag(selected.entityTagValue+"-"+selected.coding, instance.config.weakEtag)
    }

    return instance.entityTag(selected.tagPath, selected.fileInfo, selected.coding)
}

const contentTypeOctetStream = "application/octet-stream"

/* a miss is logged at debug, since the static server is consulted for every unrouted request */
func logOpenFailure(logger loggingcontract.Logger, relativePath string, openErr error) {
    logContext := exception.LogContext(
        openErr,
        exception.LogContextOptions{
            Extra: exceptioncontract.Context{
                "relativePath": internal.BoundDiagnosticText(relativePath),
            },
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

/* the whole 200 hands on the open file itself, so a writer sending a file by sendfile still does */
func (instance *FileServer) answer(
    request httpcontract.Request,
    resolved *resolvedFile,
    logger loggingcontract.Logger,
) (int, nethttp.Header, io.ReadCloser, bool) {
    if true == resolved.preconditionFailed {
        /* no freshness either, so no cache stores the refusal */
        resolved.headers.Del("Content-Type")
        resolved.headers.Del("Cache-Control")

        return nethttp.StatusPreconditionFailed, resolved.headers, nil, true
    }

    if true == resolved.notModified {
        return nethttp.StatusNotModified, resolved.headers, nil, true
    }

    headers := resolved.headers
    file := resolved.file
    size := resolved.fileInfo.Size()

    if "" != resolved.coding {
        headers.Set("Content-Encoding", resolved.coding)
    }

    seeker, seekable := file.(io.ReadSeeker)
    rangeable := true == instance.config.rangeEnabled && true == seekable
    if true == rangeable {
        headers.Set("Accept-Ranges", "bytes")
    }

    httpRequest := request.HttpRequest()

    if nethttp.MethodHead == httpRequest.Method {
        headers.Set("Content-Length", formatContentLength(size))
        _ = file.Close()

        return nethttp.StatusOK, headers, nil, true
    }

    if true == rangeable {
        ranges, outcome, reason := parseRangeHeader(httpRequest.Header.Values("Range"), size, instance.config.maxRanges)

        /* a coded representation shares its modification time with the identity one, so a date names neither apart: only its tag admits a range */
        ifRangeLastModified := headers.Get("Last-Modified")
        if "" != resolved.coding {
            ifRangeLastModified = ""
        }

        if rangeAbsent != outcome && false == ifRangeAdmits(httpRequest.Header.Get("If-Range"), headers.Get("ETag"), ifRangeLastModified) {
            logger.Debug(
                "static serve range dropped by if-range",
                loggingcontract.Context{
                    "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
                },
            )

            outcome = rangeAbsent
        }

        switch outcome {
        case rangeIgnored:
            logger.Info(
                "static serve range ignored",
                loggingcontract.Context{
                    "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
                    "reason":       reason,
                },
            )
        case rangeUnsatisfiable:
            _ = file.Close()

            logger.Info(
                "static serve range not satisfiable",
                loggingcontract.Context{
                    "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
                    "size":         size,
                },
            )

            return nethttp.StatusRequestedRangeNotSatisfiable, unsatisfiableHeaders(headers, size), nil, true
        case rangeSatisfiable:
            ranges = coalesceRanges(ranges, instance.config.coalesceGap)

            if 1 == len(ranges) {
                body := newSingleRangeBody(seeker, file, ranges[0])
                headers.Set("Content-Range", formatContentRange(ranges[0], size))
                headers.Set("Content-Length", formatContentLength(body.length()))

                logPartialContent(logger, resolved, ranges, size)

                return nethttp.StatusPartialContent, headers, body, true
            }

            /* a Content-Encoding over a multipart body would be decoded as if the multipart itself were coded */
            if "" == resolved.coding {
                boundary, boundaryErr := newMultipartBoundary()
                if nil == boundaryErr {
                    body := newMultipartRangeBody(seeker, file, ranges, size, headers.Get("Content-Type"), boundary)
                    headers.Set("Content-Type", "multipart/byteranges; boundary="+boundary)
                    headers.Set("Content-Length", formatContentLength(body.length()))

                    logPartialContent(logger, resolved, ranges, size)

                    return nethttp.StatusPartialContent, headers, body, true
                }
            }
        }
    }

    if 0 < size {
        headers.Set("Content-Length", formatContentLength(size))
    }

    /* an *os.File keeps its sendfile path and never answers (0, nil) */
    if _, isOsFile := file.(*os.File); true == isOsFile {
        return nethttp.StatusOK, headers, file, true
    }

    return nethttp.StatusOK, headers, newProgressBoundedFile(file), true
}

/* unsatisfiableHeaders keep what a 416 states, so no cache stores it as the representation: no type, coding, validator or Cache-Control */
func unsatisfiableHeaders(headers nethttp.Header, size int64) nethttp.Header {
    answer := nethttp.Header{}
    answer.Set("Content-Range", formatUnsatisfiedContentRange(size))
    answer.Set("Accept-Ranges", "bytes")

    for _, vary := range headers.Values("Vary") {
        answer.Add("Vary", vary)
    }

    return answer
}

func logPartialContent(logger loggingcontract.Logger, resolved *resolvedFile, ranges []byteRange, size int64) {
    logger.Debug(
        "static serve partial content",
        loggingcontract.Context{
            "relativePath": internal.BoundDiagnosticText(resolved.relativePath),
            "ranges":       len(ranges),
            "size":         size,
            "coding":       resolved.coding,
        },
    )
}
