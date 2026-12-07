package static

import (
    "context"
    "io"
    "io/fs"
    "path"
    "sort"
    "strings"
    "time"

    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/compression"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* representation is the bytes a request is answered with: the file, a precompressed sibling or a compressed cache entry */
type representation struct {
    /* tagPath is the path the entity tag of a file without modification time is read from */
    tagPath  string
    file     fs.File
    fileInfo fs.FileInfo
    /* coding is the Content-Encoding sent, "" for identity */
    coding string
    /* entityTagValue is the unquoted tag of a cache entry, the digest of its compressed bytes; "" derives it from tagPath */
    entityTagValue string
}

func isSiblingExtension(extension string) bool {
    for _, siblingExtension := range siblingExtensionByEncoding {
        if true == strings.EqualFold(siblingExtension, extension) {
            return true
        }
    }

    return false
}

/* negotiatesEncoding reports a server whose answers depend on Accept-Encoding, so every one of them carries Vary */
func (instance *FileServer) negotiatesEncoding() bool {
    return nil != instance.config.encodingList || nil != instance.compressedCache
}

/* selectRepresentation answers what the request is served: the precompressed sibling of the coding the client weighs highest, ties going to the configured order, then a compressed cache entry, then the file itself. A sibling is opened through the served filesystem, so its containment and regular-file checks are the file's; a miss or a refusal falls through to the next coding. A path whose own extension is a sibling's looks for none. The handle of a representation not chosen is closed. */
func (instance *FileServer) selectRepresentation(
    request httpcontract.Request,
    relativePath string,
    file fs.File,
    fileInfo fs.FileInfo,
    contentType string,
    logger loggingcontract.Logger,
) representation {
    identity := representation{tagPath: relativePath, file: file, fileInfo: fileInfo}

    if false == instance.negotiatesEncoding() || true == isSiblingExtension(path.Ext(relativePath)) {
        return identity
    }

    acceptEncoding := strings.Join(request.HttpRequest().Header.Values("Accept-Encoding"), ",")
    if "" == strings.TrimSpace(acceptEncoding) {
        return identity
    }

    for _, encoding := range orderEncodingsByQuality(instance.config.encodingList, acceptEncoding) {
        siblingPath := relativePath + siblingExtensionByEncoding[encoding]

        sibling, openErr := instance.fileSystem.Open(siblingPath)
        if nil != openErr {
            logOpenFailure(logger, siblingPath, openErr)

            continue
        }

        siblingInfo, statErr := sibling.Stat()
        if nil != statErr || false == siblingInfo.Mode().IsRegular() {
            _ = sibling.Close()

            continue
        }

        _ = file.Close()

        return representation{tagPath: siblingPath, file: sibling, fileInfo: siblingInfo, coding: string(encoding)}
    }

    if nil != instance.compressedCache && nil == instance.compressedCache.unavailableErr {
        if cached, found := instance.openCompressedCacheEntry(request.HttpRequest().Context(), relativePath, fileInfo, contentType, acceptEncoding, logger); true == found {
            _ = file.Close()

            return cached
        }
    }

    return identity
}

/* sourceTimedFileInfo is a cache entry's information under its source's modification time, so Last-Modified and a date If-Range read the source on every replica, whenever each wrote its entry */
type sourceTimedFileInfo struct {
    fs.FileInfo
    modified time.Time
}

func (instance sourceTimedFileInfo) ModTime() time.Time {
    return instance.modified
}

func (instance *FileServer) openCompressedCacheEntry(
    requestContext context.Context,
    relativePath string,
    fileInfo fs.FileInfo,
    contentType string,
    acceptEncoding string,
    logger loggingcontract.Logger,
) (representation, bool) {
    cache := instance.compressedCache

    if refusal := cache.admits(fileInfo, contentType, acceptEncoding); compression.RefusalNone != refusal {
        logger.Debug(
            "static compressed cache skipped",
            loggingcontract.Context{
                "relativePath": relativePath,
                "reason":       string(refusal),
            },
        )

        return representation{}, false
    }

    name, named := cache.entryName(relativePath, fileInfo, func() ([]byte, error) {
        return fs.ReadFile(instance.fileSystem, relativePath)
    })
    if false == named {
        return representation{}, false
    }

    openSource := func() (io.ReadCloser, error) {
        source, openErr := instance.fileSystem.Open(relativePath)
        if nil != openErr {
            return nil, openErr
        }

        return source, nil
    }

    entry, entryInfo, entityTagValue, found := cache.open(requestContext, name, openSource, logger)
    if false == found {
        return representation{}, false
    }

    return representation{
        tagPath:        relativePath,
        file:           entry,
        fileInfo:       sourceTimedFileInfo{FileInfo: entryInfo, modified: fileInfo.ModTime()},
        coding:         compression.CodingGzip,
        entityTagValue: entityTagValue,
    }, true
}

/* orderEncodingsByQuality keeps the codings the client weighs above 0, the highest first, ties in the configured order */
func orderEncodingsByQuality(encodingList []Encoding, acceptEncoding string) []Encoding {
    accepted := make([]Encoding, 0, len(encodingList))
    qualities := make(map[Encoding]float64, len(encodingList))

    for _, encoding := range encodingList {
        quality := compression.AcceptedCodingQuality(acceptEncoding, string(encoding))
        if 0 < quality {
            accepted = append(accepted, encoding)
            qualities[encoding] = quality
        }
    }

    sort.SliceStable(accepted, func(left int, right int) bool {
        return qualities[accepted[left]] > qualities[accepted[right]]
    })

    return accepted
}
