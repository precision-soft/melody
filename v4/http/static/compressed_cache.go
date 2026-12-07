package static

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "io"
    "io/fs"
    nethttp "net/http"
    "os"
    "path/filepath"
    "regexp"
    "sort"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/compression"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* CompressedCacheConfig is the on-disk gzip cache of a file that has no precompressed sibling: the first request accepting gzip writes <Directory>/<sha256 of the path and level>-<size>-<sha256 of the source's bytes>.gz atomically, and every later one is served that entry as a sibling, ranges and sendfile included, under the tag of its compressed bytes and the source's modification time. The source's digest is read once per path, size and modification time a process sees, so an entry kept across a deploy, a directory on a volume, is never served for a source whose bytes changed under the same size and time, and two file servers sharing one directory share an entry only for the same bytes. One directory serves one process best: another process's live write is never swept, and an entry it wrote is adopted, but each evicts by what it counts. A sibling keeps priority over the cache. The rules of the compression middleware decide what is compressed, credentials aside: bytes at rest reflect no input. */
type CompressedCacheConfig struct {
    /* Enabled keeps the cache; off by default. */
    Enabled bool

    /* Directory holds the entries, relative to Root in either mode; "" is refused while the cache is enabled, as one inside the public directory. A directory missing or unwritable at construction serves identity and writes the boot warning http.static.compressedCacheUnavailable. */
    Directory string

    /* MaxFileBytes is the size above which a file is served identity rather than compressed: 16 MiB by default, at least 1, unlimited refused. */
    MaxFileBytes bound.Count

    /* MaxTotalBytes is the bytes the entries may hold together, the least recently served evicted past it and at construction: 256 MiB by default, at least 1, unlimited admitted. */
    MaxTotalBytes bound.Count

    /* MaxConcurrentCompressions is the compressions running at once across every path, one per entry however many requests wait on it; a request finding every slot taken is served identity: 4 by default, at least 1, unlimited refused. */
    MaxConcurrentCompressions bound.Count

    /* MinSize is the file size below which a file is served identity: 1024 by default, at least 1, unlimited refused. */
    MinSize bound.Count

    /* Level is gzip's level as CompressionConfig.Level reads it, the default level for 0 and -1; it is part of the entry's name. */
    Level int

    /* ExcludedContentTypes are the content type prefixes never compressed, as CompressionConfig.ExcludedContentTypes reads them: nil is the media and archive family, an empty list excludes none. */
    ExcludedContentTypes []string
}

const compressedCacheDirectoryField = "Config.CompressedCache.Directory"

var compressedCacheMaxFileBytesRule = bound.Rule[int]{
    Name:    "CompressedCacheConfig.MaxFileBytes",
    Default: 16 * 1024 * 1024,
    Minimum: 1,
}

var compressedCacheMaxTotalBytesRule = bound.Rule[int]{
    Name:              "CompressedCacheConfig.MaxTotalBytes",
    Default:           256 * 1024 * 1024,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var compressedCacheMaxConcurrentCompressionsRule = bound.Rule[int]{
    Name:    "CompressedCacheConfig.MaxConcurrentCompressions",
    Default: 4,
    Minimum: 1,
}

var compressedCacheMinSizeRule = bound.Rule[int]{
    Name:    "CompressedCacheConfig.MinSize",
    Default: 1024,
    Minimum: 1,
}

/* compressedCacheEntryName is the shape of an entry's name; anything else in the directory is not the cache's */
var compressedCacheEntryName = regexp.MustCompile(`^[0-9a-f]{64}-[0-9]+-[0-9a-f]+\.gz$`)

const compressedCacheTemporaryPrefix = ".melody-compressing-"

const compressedCacheRefusalAboveMaxFileBytes compression.Refusal = "aboveMaxFileBytes"

type compressedCacheEntry struct {
    size      int64
    lastUse   uint64
    entityTag string
}

type compressedCacheCall struct {
    done chan struct{}
}

type compressedCache struct {
    directory     string
    level         int
    maxFileBytes  int64
    maxTotalBytes int64
    rules         compression.Rules
    slots         chan struct{}

    unavailableErr error

    mutex      sync.Mutex
    entries    map[string]*compressedCacheEntry
    totalBytes int64
    useCounter uint64
    inFlight   map[string]*compressedCacheCall

    /* the source digest last read for each path, read again once its size or modification time moves */
    sourceDigests map[string]compressedCacheSourceDigest

    compressions atomic.Int64
}

type compressedCacheSourceDigest struct {
    size     int64
    modified int64
    digest   string
}

/* resolveCompressedCacheDirectory answers the directory as the server reads it, relative to the root, "." when the root is empty */
func resolveCompressedCacheDirectory(config Config) string {
    directory := strings.TrimSpace(config.CompressedCache.Directory)
    if true == filepath.IsAbs(directory) {
        return filepath.Clean(directory)
    }

    root := strings.TrimSpace(config.Root)
    if "" == root {
        root = "."
    }

    return filepath.Join(root, directory)
}

/* newCompressedCache resolves the configuration, refusing it naming the field, and touches no directory; nil when the cache is off. */
func newCompressedCache(config Config, publicDirectory string) *compressedCache {
    cacheConfig := config.CompressedCache
    if false == cacheConfig.Enabled {
        return nil
    }

    if "" == strings.TrimSpace(cacheConfig.Directory) {
        exception.Panic(
            exception.NewError(
                "the compressed cache directory is empty",
                exceptioncontract.Context{
                    "field": compressedCacheDirectoryField,
                },
                nil,
            ),
        )
    }

    directory := resolveCompressedCacheDirectory(config)

    if "" != publicDirectory && true == pathIsWithin(directory, publicDirectory) {
        exception.Panic(
            exception.NewError(
                "the compressed cache directory is inside the public directory",
                exceptioncontract.Context{
                    "field":           compressedCacheDirectoryField,
                    "directory":       directory,
                    "publicDirectory": publicDirectory,
                },
                nil,
            ),
        )
    }

    level, levelErr := compression.ResolveLevel(cacheConfig.Level, "CompressedCacheConfig.Level")
    if nil != levelErr {
        exception.Panic(exception.FromError(levelErr))
    }

    resolved := make([]bound.Resolved[int], 0, 4)
    for _, pair := range []struct {
        limit bound.Count
        rule  bound.Rule[int]
    }{
        {cacheConfig.MaxFileBytes, compressedCacheMaxFileBytesRule},
        {cacheConfig.MaxTotalBytes, compressedCacheMaxTotalBytesRule},
        {cacheConfig.MaxConcurrentCompressions, compressedCacheMaxConcurrentCompressionsRule},
        {cacheConfig.MinSize, compressedCacheMinSizeRule},
    } {
        value, resolveErr := bound.Resolve(pair.limit, pair.rule)
        if nil != resolveErr {
            exception.Panic(exception.FromError(resolveErr))
        }

        resolved = append(resolved, value)
    }

    maxTotalBytes := int64(-1)
    if false == resolved[1].Unlimited {
        maxTotalBytes = int64(resolved[1].Value)
    }

    cache := &compressedCache{
        directory:     directory,
        level:         level,
        maxFileBytes:  int64(resolved[0].Value),
        maxTotalBytes: maxTotalBytes,
        rules: compression.Rules{
            ExcludedContentTypes: compression.ResolveExcludedContentTypes(cacheConfig.ExcludedContentTypes),
            CredentialsAdmitted:  true,
            MinimumSize:          resolved[3].Value,
        },
        slots:         make(chan struct{}, resolved[2].Value),
        entries:       map[string]*compressedCacheEntry{},
        inFlight:      map[string]*compressedCacheCall{},
        sourceDigests: map[string]compressedCacheSourceDigest{},
    }

    return cache
}

/* openCompressedCache builds the cache as newCompressedCache resolves it, then probes the directory and sweeps it */
func openCompressedCache(config Config, publicDirectory string) *compressedCache {
    cache := newCompressedCache(config, publicDirectory)
    if nil == cache {
        return nil
    }

    cache.unavailableErr = probeCompressedCacheDirectory(cache.directory)
    if nil == cache.unavailableErr {
        cache.sweep()
    }

    return cache
}

/* CompressedCacheUnavailable answers why the configured compressed cache serves identity, its directory missing or unwritable, or nil when the cache is off or usable; the application writes it as the boot warning http.static.compressedCacheUnavailable. */
func CompressedCacheUnavailable(config Config) error {
    if false == config.CompressedCache.Enabled || "" == strings.TrimSpace(config.CompressedCache.Directory) {
        return nil
    }

    return probeCompressedCacheDirectory(resolveCompressedCacheDirectory(config))
}

func probeCompressedCacheDirectory(directory string) error {
    directoryInfo, statErr := os.Stat(directory)
    if nil != statErr {
        return statErr
    }

    if false == directoryInfo.IsDir() {
        return &fs.PathError{Op: "stat", Path: directory, Err: errors.New("not a directory")}
    }

    probe, createErr := os.CreateTemp(directory, compressedCacheTemporaryPrefix+"probe-*")
    if nil != createErr {
        return createErr
    }

    _ = probe.Close()

    return os.Remove(probe.Name())
}

func pathIsWithin(candidate string, parent string) bool {
    absoluteCandidate, candidateErr := filepath.Abs(candidate)
    absoluteParent, parentErr := filepath.Abs(parent)
    if nil != candidateErr || nil != parentErr {
        return false
    }

    relativePath, relativeErr := filepath.Rel(absoluteParent, absoluteCandidate)
    if nil != relativeErr {
        return false
    }

    return "." == relativePath || (".." != relativePath && false == strings.HasPrefix(relativePath, ".."+string(os.PathSeparator)))
}

/* sweep removes what an interrupted write left, takes every entry in by its modification time, oldest first, and evicts past the total */
func (instance *compressedCache) sweep() {
    directoryEntries, readErr := os.ReadDir(instance.directory)
    if nil != readErr {
        return
    }

    type sweptEntry struct {
        name     string
        size     int64
        modified int64
    }

    swept := make([]sweptEntry, 0, len(directoryEntries))
    for _, directoryEntry := range directoryEntries {
        name := directoryEntry.Name()

        if true == strings.HasPrefix(name, compressedCacheTemporaryPrefix) {
            removeAbandonedCompressedCacheTemporary(filepath.Join(instance.directory, name))

            continue
        }

        if false == compressedCacheEntryName.MatchString(name) || false == directoryEntry.Type().IsRegular() {
            continue
        }

        entryInfo, infoErr := directoryEntry.Info()
        if nil != infoErr {
            continue
        }

        swept = append(swept, sweptEntry{name: name, size: entryInfo.Size(), modified: entryInfo.ModTime().UnixNano()})
    }

    sort.SliceStable(swept, func(left int, right int) bool {
        return swept[left].modified < swept[right].modified
    })

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, entry := range swept {
        instance.useCounter = instance.useCounter + 1
        instance.entries[entry.name] = &compressedCacheEntry{size: entry.size, lastUse: instance.useCounter}
        instance.totalBytes = instance.totalBytes + entry.size
    }

    instance.evictLocked("")
}

/* a temporary a live write holds is locked by its writer, in this process or another sharing the directory, and is left to it */
func removeAbandonedCompressedCacheTemporary(temporaryPath string) {
    lockFile, lockErr := internal.TryExclusiveFileLock(temporaryPath, 0o600)
    if true == errors.Is(lockErr, internal.ErrExclusiveFileLockBusy) {
        return
    }

    _ = os.Remove(temporaryPath)

    if nil != lockFile {
        _ = lockFile.Close()
    }
}

/* evictLocked removes the least recently served entries until the total fits, never the one just written */
func (instance *compressedCache) evictLocked(keptName string) {
    if 0 > instance.maxTotalBytes {
        return
    }

    for instance.totalBytes > instance.maxTotalBytes {
        victimName := ""
        var victim *compressedCacheEntry
        for name, entry := range instance.entries {
            if name == keptName {
                continue
            }

            if nil == victim || entry.lastUse < victim.lastUse {
                victimName = name
                victim = entry
            }
        }

        if nil == victim {
            return
        }

        _ = os.Remove(filepath.Join(instance.directory, victimName))
        delete(instance.entries, victimName)
        instance.totalBytes = instance.totalBytes - victim.size
    }
}

/* entryName keys an entry on the path and level, then the source's size and the digest of its bytes, read through readSource once per path, size and modification time */
func (instance *compressedCache) entryName(relativePath string, fileInfo fs.FileInfo, readSource func() ([]byte, error)) (string, bool) {
    modified := fileInfo.ModTime().UnixNano()

    instance.mutex.Lock()
    known, found := instance.sourceDigests[relativePath]
    instance.mutex.Unlock()

    digest := known.digest
    if false == found || known.size != fileInfo.Size() || known.modified != modified {
        content, readErr := readSource()
        if nil != readErr {
            return "", false
        }

        contentDigest := sha256.Sum256(content)
        digest = hex.EncodeToString(contentDigest[:16])

        instance.mutex.Lock()
        instance.sourceDigests[relativePath] = compressedCacheSourceDigest{size: fileInfo.Size(), modified: modified, digest: digest}
        instance.mutex.Unlock()
    }

    pathDigest := sha256.Sum256([]byte(relativePath + "\x00" + strconv.Itoa(instance.level)))

    return hex.EncodeToString(pathDigest[:]) + "-" + strconv.FormatInt(fileInfo.Size(), 10) + "-" + digest + ".gz", true
}

/* admits applies the shared compression rules to the file as the server would answer it */
func (instance *compressedCache) admits(fileInfo fs.FileInfo, contentType string, acceptEncoding string) compression.Refusal {
    if fileInfo.Size() > instance.maxFileBytes {
        return compressedCacheRefusalAboveMaxFileBytes
    }

    headers := nethttp.Header{}
    headers.Set("Content-Type", contentType)
    headers.Set("Content-Length", strconv.FormatInt(fileInfo.Size(), 10))

    return instance.rules.Decide(compression.Candidate{
        StatusCode:     nethttp.StatusOK,
        Headers:        headers,
        AcceptEncoding: acceptEncoding,
    })
}

/* open answers the entry's handle, its information and its tag value, writing the entry first when it is missing; false serves identity */
func (instance *compressedCache) open(
    requestContext context.Context,
    name string,
    openSource func() (io.ReadCloser, error),
    logger loggingcontract.Logger,
) (*os.File, fs.FileInfo, string, bool) {
    if file, fileInfo, entityTag, found := instance.openExisting(name); true == found {
        return file, fileInfo, entityTag, true
    }

    instance.mutex.Lock()
    if _, written := instance.entries[name]; true == written {
        instance.mutex.Unlock()

        if file, fileInfo, entityTag, found := instance.openExisting(name); true == found {
            return file, fileInfo, entityTag, true
        }

        instance.mutex.Lock()
    }

    if call, running := instance.inFlight[name]; true == running {
        instance.mutex.Unlock()

        /* a client gone while another request compresses stops waiting; the compression goes on for the next one */
        select {
        case <-call.done:
        case <-requestContext.Done():
            return nil, nil, "", false
        }

        file, fileInfo, entityTag, found := instance.openExisting(name)

        return file, fileInfo, entityTag, found
    }

    select {
    case instance.slots <- struct{}{}:
    default:
        instance.mutex.Unlock()
        logger.Debug("static compressed cache busy", loggingcontract.Context{"entry": name})

        return nil, nil, "", false
    }

    call := &compressedCacheCall{done: make(chan struct{})}
    instance.inFlight[name] = call
    instance.mutex.Unlock()

    writeErr := instance.writeReleasing(name, call, openSource)
    if nil != writeErr {
        logger.Warning(
            "static compressed cache write failed",
            exception.LogContext(
                writeErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "entry":     name,
                        "directory": instance.directory,
                    },
                },
            ),
        )

        return nil, nil, "", false
    }

    file, fileInfo, entityTag, found := instance.openExisting(name)

    return file, fileInfo, entityTag, found
}

func (instance *compressedCache) openExisting(name string) (*os.File, fs.FileInfo, string, bool) {
    entryPath := filepath.Join(instance.directory, name)

    file, openErr := os.Open(entryPath)
    if nil != openErr {
        return nil, nil, "", false
    }

    fileInfo, statErr := file.Stat()
    if nil != statErr || false == fileInfo.Mode().IsRegular() {
        _ = file.Close()

        return nil, nil, "", false
    }

    instance.mutex.Lock()
    entry, known := instance.entries[name]
    if false == known {
        /* an entry another process wrote is adopted only while the path still names the file opened: one an eviction unlinked meanwhile is served from its handle and not counted */
        entry = &compressedCacheEntry{size: fileInfo.Size()}

        pathInfo, pathErr := os.Stat(entryPath)
        if nil == pathErr && true == os.SameFile(fileInfo, pathInfo) {
            instance.entries[name] = entry
            instance.totalBytes = instance.totalBytes + entry.size
            instance.evictLocked(name)
        }
    }
    instance.useCounter = instance.useCounter + 1
    entry.lastUse = instance.useCounter
    entityTag := entry.entityTag
    instance.mutex.Unlock()

    if "" == entityTag {
        digest := sha256.New()
        if _, copyErr := io.Copy(digest, file); nil != copyErr {
            _ = file.Close()

            return nil, nil, "", false
        }

        if _, seekErr := file.Seek(0, io.SeekStart); nil != seekErr {
            _ = file.Close()

            return nil, nil, "", false
        }

        entityTag = hex.EncodeToString(digest.Sum(nil)[:8])

        instance.mutex.Lock()
        entry.entityTag = entityTag
        instance.mutex.Unlock()
    }

    return file, fileInfo, entityTag, true
}

/* writeReleasing writes the entry, then frees the slot and wakes the requests waiting on it, a panic included */
func (instance *compressedCache) writeReleasing(name string, call *compressedCacheCall, openSource func() (io.ReadCloser, error)) error {
    defer func() {
        instance.mutex.Lock()
        delete(instance.inFlight, name)
        instance.mutex.Unlock()

        <-instance.slots
        close(call.done)
    }()

    return instance.write(name, openSource)
}

/* write compresses the source into a temporary file of the directory and renames it into place, so a reader never sees a part of an entry */
func (instance *compressedCache) write(name string, openSource func() (io.ReadCloser, error)) error {
    instance.compressions.Add(1)

    source, sourceErr := openSource()
    if nil != sourceErr {
        return sourceErr
    }
    defer func() {
        _ = source.Close()
    }()

    temporary, createErr := os.CreateTemp(instance.directory, compressedCacheTemporaryPrefix+"*")
    if nil != createErr {
        return createErr
    }

    temporaryPath := temporary.Name()

    /* the lock tells a sweep of another process sharing the directory that this temporary is live */
    temporaryLock, _ := internal.TryExclusiveFileLock(temporaryPath, 0o600)
    defer func() {
        if nil != temporaryLock {
            _ = temporaryLock.Close()
        }
    }()

    renamed := false
    defer func() {
        if false == renamed {
            _ = temporary.Close()
            _ = os.Remove(temporaryPath)
        }
    }()

    digest := sha256.New()
    size, encodeErr := instance.encode(io.MultiWriter(temporary, digest), source)
    if nil != encodeErr {
        return encodeErr
    }

    if 0 <= instance.maxTotalBytes && size > instance.maxTotalBytes {
        return exception.NewError(
            "the compressed entry is larger than the cache",
            exceptioncontract.Context{
                "size":          size,
                "maxTotalBytes": instance.maxTotalBytes,
            },
            nil,
        )
    }

    if syncErr := temporary.Sync(); nil != syncErr {
        return syncErr
    }

    if closeErr := temporary.Close(); nil != closeErr {
        return closeErr
    }

    if renameErr := os.Rename(temporaryPath, filepath.Join(instance.directory, name)); nil != renameErr {
        return renameErr
    }

    renamed = true

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if previous, known := instance.entries[name]; true == known {
        instance.totalBytes = instance.totalBytes - previous.size
    }

    instance.useCounter = instance.useCounter + 1
    instance.entries[name] = &compressedCacheEntry{size: size, lastUse: instance.useCounter, entityTag: hex.EncodeToString(digest.Sum(nil)[:8])}
    instance.totalBytes = instance.totalBytes + size
    instance.evictLocked(name)

    return nil
}

func (instance *compressedCache) encode(destination io.Writer, source io.Reader) (int64, error) {
    counter := &countingWriter{writer: destination}

    gzipWriter, acquireErr := compression.AcquireGzipWriter(counter, instance.level)
    if nil != acquireErr {
        return 0, acquireErr
    }

    _, copyErr := io.Copy(gzipWriter, source)
    closeErr := gzipWriter.Close()
    compression.ReleaseGzipWriter(gzipWriter, instance.level)

    if nil != copyErr {
        return 0, copyErr
    }

    if nil != closeErr {
        return 0, closeErr
    }

    return counter.count, nil
}

type countingWriter struct {
    writer io.Writer
    count  int64
}

func (instance *countingWriter) Write(buffer []byte) (int, error) {
    written, writeErr := instance.writer.Write(buffer)
    instance.count = instance.count + int64(written)

    return written, writeErr
}
