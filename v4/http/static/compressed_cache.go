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
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/bootseam"
    "github.com/precision-soft/melody/v4/internal/compression"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* CompressedCacheConfig is the on-disk gzip cache of a file with no precompressed sibling; see .documentation/package/HTTP.md. */
type CompressedCacheConfig struct {
    /* Enabled keeps the cache; off by default. */
    Enabled bool

    /* Directory holds the entries, relative to Root in either mode. */
    Directory string

    /* MaxFileBytes is the size above which a file is served identity rather than compressed: 16 MiB by default, at least 1, unlimited refused. */
    MaxFileBytes bound.Count

    /* MaxTotalBytes is the bytes the entries may hold together, the least recently served evicted past it and at construction: 256 MiB by default, at least 1, unlimited admitted. */
    MaxTotalBytes bound.Count

    /* MaxConcurrentCompressions is the compressions running at once across every path, one per entry however many requests wait on it; a request finding every slot taken is served identity: 4 by default, at least 1, unlimited refused. */
    MaxConcurrentCompressions bound.Count

    /* MinSize is the file size below which a file is served identity: 1024 by default, at least 1, unlimited refused. */
    MinSize bound.Count

    /* WriteFailureBackoff is how long every file is served identity after a write into the directory failed: 1 minute by default, at least 1 second, unlimited never trying again. */
    WriteFailureBackoff bound.Duration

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

var compressedCacheWriteFailureBackoffRule = bound.Rule[time.Duration]{
    Name:              "CompressedCacheConfig.WriteFailureBackoff",
    Default:           time.Minute,
    Minimum:           time.Second,
    UnlimitedAdmitted: true,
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

/* compressedCacheDigestCall is one read of a source's digest the requests for the same path, size and times wait on */
type compressedCacheDigestCall struct {
    done   chan struct{}
    source compressedCacheSourceDigest
    digest string
    read   bool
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

    /* the source digest last read for each path, read again once its size, modification time or inode change time moves */
    sourceDigests   map[string]compressedCacheSourceDigest
    digestsInFlight map[string]*compressedCacheDigestCall

    createTemporary func(directory string, pattern string) (*os.File, error)

    writeFailureBackoff bound.Resolved[time.Duration]
    now                 func() time.Time
    /* no write is tried before it, after a write failed */
    writeRetryAt time.Time
    writeFailed  bool
    /* no write of an entry is tried before its time, after a refusal of that entry alone */
    entryRetryAt map[string]time.Time
}

/* compressedCacheEntryRefusalMemoLimit bounds the refused entries remembered; past it the expired ones are dropped, then all */
const compressedCacheEntryRefusalMemoLimit = 4096

type compressedCacheSourceDigest struct {
    size     int64
    modified int64
    changed  int64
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

    writeFailureBackoff, backoffErr := bound.Resolve(cacheConfig.WriteFailureBackoff, compressedCacheWriteFailureBackoffRule)
    if nil != backoffErr {
        exception.Panic(exception.FromError(backoffErr))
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
        slots:           make(chan struct{}, resolved[2].Value),
        entries:         map[string]*compressedCacheEntry{},
        inFlight:        map[string]*compressedCacheCall{},
        entryRetryAt:    map[string]time.Time{},
        digestsInFlight: map[string]*compressedCacheDigestCall{},
        sourceDigests:   map[string]compressedCacheSourceDigest{},

        createTemporary: os.CreateTemp,

        writeFailureBackoff: writeFailureBackoff,
        now:                 time.Now,
    }

    return cache
}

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

/* CompressedCacheUnavailable answers why the configured compressed cache serves identity, or nil when it is off or usable. */
func CompressedCacheUnavailable(token bootseam.Token, config Config) error {
    token.MustBeValid("static.CompressedCacheUnavailable")

    if false == config.CompressedCache.Enabled || "" == strings.TrimSpace(config.CompressedCache.Directory) {
        return nil
    }

    return probeCompressedCacheDirectory(resolveCompressedCacheDirectory(config))
}

func probeCompressedCacheDirectory(directory string) error {
    return probeCompressedCacheDirectoryCreating(directory, os.CreateTemp)
}

func probeCompressedCacheDirectoryCreating(directory string, createTemporary func(directory string, pattern string) (*os.File, error)) error {
    directoryInfo, statErr := os.Stat(directory)
    if nil != statErr {
        return statErr
    }

    if false == directoryInfo.IsDir() {
        return &fs.PathError{Op: "stat", Path: directory, Err: errors.New("not a directory")}
    }

    probe, createErr := createTemporary(directory, compressedCacheTemporaryPrefix+"probe-*")
    if nil != createErr {
        return createErr
    }

    /* every write locks its temporary, so a file system refusing the lock refuses the directory; a holder (a sweep) does not */
    lockErr := internal.TryExclusiveLockOfOpenFile(probe)
    _ = probe.Close()
    if nil != lockErr && false == errors.Is(lockErr, internal.ErrExclusiveFileLockBusy) {
        _ = os.Remove(probe.Name())

        return lockErr
    }

    /* another process's boot sweep may remove the probe first: the directory was writable all the same */
    if removeErr := os.Remove(probe.Name()); nil != removeErr && false == errors.Is(removeErr, fs.ErrNotExist) {
        return removeErr
    }

    return nil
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
/* lockCompressedCacheTemporary is the sweep's lock, a seam for the tests */
var lockCompressedCacheTemporary = internal.TryExclusiveLockOfOpenFile

func removeAbandonedCompressedCacheTemporary(temporaryPath string) {
    /* opened for writing, as an emulated exclusive lock (NFS) requires, and without O_CREATE: a temporary renamed away meanwhile is not recreated */
    lockFile, openErr := os.OpenFile(temporaryPath, os.O_RDWR, 0)
    if nil != openErr {
        return
    }
    defer func() {
        _ = lockFile.Close()
    }()

    /* any refusal leaves the file: only a lock taken proves no writer holds it */
    if lockErr := lockCompressedCacheTemporary(lockFile); nil != lockErr {
        return
    }

    _ = os.Remove(temporaryPath)
}

/* temporaryStillNamed answers an error when the path names another file than the open temporary, or none, a sweep having removed it before the lock */
func temporaryStillNamed(temporary *os.File, temporaryPath string) error {
    openInfo, openStatErr := temporary.Stat()
    if nil != openStatErr {
        return openStatErr
    }

    pathInfo, pathStatErr := os.Stat(temporaryPath)
    if nil != pathStatErr {
        return pathStatErr
    }

    if false == os.SameFile(openInfo, pathInfo) {
        return &fs.PathError{Op: "lock", Path: temporaryPath, Err: errors.New("the temporary was replaced before its lock")}
    }

    return nil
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

/* the digest is read once per path, size, modification time and inode change time */
func (instance *compressedCache) entryName(requestContext context.Context, relativePath string, fileInfo fs.FileInfo, openSource func() (io.ReadCloser, error)) (string, bool) {
    changed, _ := sourceChangeTime(fileInfo)
    source := compressedCacheSourceDigest{size: fileInfo.Size(), modified: fileInfo.ModTime().UnixNano(), changed: changed}

    instance.mutex.Lock()
    known, found := instance.sourceDigests[relativePath]
    if true == found && known.size == source.size && known.modified == source.modified && known.changed == source.changed {
        instance.mutex.Unlock()

        return instance.entryNameOf(relativePath, source.size, known.digest), true
    }

    call, running := instance.digestsInFlight[relativePath]
    if true == running && call.source.size == source.size && call.source.modified == source.modified && call.source.changed == source.changed {
        instance.mutex.Unlock()

        select {
        case <-call.done:
        case <-requestContext.Done():
            return "", false
        }

        if false == call.read {
            return "", false
        }

        return instance.entryNameOf(relativePath, source.size, call.digest), true
    }

    call = &compressedCacheDigestCall{done: make(chan struct{}), source: source}
    instance.digestsInFlight[relativePath] = call
    instance.mutex.Unlock()

    defer func() {
        instance.mutex.Lock()
        if call == instance.digestsInFlight[relativePath] {
            delete(instance.digestsInFlight, relativePath)
        }
        if true == call.read {
            source.digest = call.digest
            instance.sourceDigests[relativePath] = source
        }
        instance.mutex.Unlock()

        close(call.done)
    }()

    sourceDigest, digestErr := compressedCacheSourceDigestOf(openSource)
    if nil != digestErr {
        return "", false
    }

    call.digest = sourceDigest
    call.read = true

    return instance.entryNameOf(relativePath, source.size, sourceDigest), true
}

func (instance *compressedCache) entryNameOf(relativePath string, size int64, digest string) string {
    pathDigest := sha256.Sum256([]byte(relativePath + "\x00" + strconv.Itoa(instance.level)))

    return hex.EncodeToString(pathDigest[:]) + "-" + strconv.FormatInt(size, 10) + "-" + digest + ".gz"
}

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

    if true == instance.writeFailed && (true == instance.writeFailureBackoff.Unlimited || instance.now().Before(instance.writeRetryAt)) {
        instance.mutex.Unlock()

        return nil, nil, "", false
    }

    if retryAt, refused := instance.entryRetryAt[name]; true == refused {
        if true == instance.writeFailureBackoff.Unlimited || instance.now().Before(retryAt) {
            instance.mutex.Unlock()

            return nil, nil, "", false
        }

        delete(instance.entryRetryAt, name)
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
        /* a refusal of one file says nothing of the directory, so it does not stop the other files' writes */
        var entryRefusal *compressedCacheEntryRefusal
        instance.mutex.Lock()
        if false == errors.As(writeErr, &entryRefusal) {
            instance.writeFailed = true
            instance.writeRetryAt = instance.now().Add(instance.writeFailureBackoff.Value)
        } else {
            /* a refusal that stays true, an entry larger than the cache or an unreadable source, would otherwise compress the file on every request */
            instance.rememberEntryRefusalLocked(name)
        }
        instance.mutex.Unlock()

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

    instance.mutex.Lock()
    instance.writeFailed = false
    instance.mutex.Unlock()

    file, fileInfo, entityTag, found := instance.openExisting(name)

    return file, fileInfo, entityTag, found
}

func (instance *compressedCache) rememberEntryRefusalLocked(name string) {
    now := instance.now()

    if compressedCacheEntryRefusalMemoLimit <= len(instance.entryRetryAt) {
        for refusedName, retryAt := range instance.entryRetryAt {
            if false == instance.writeFailureBackoff.Unlimited && false == now.Before(retryAt) {
                delete(instance.entryRetryAt, refusedName)
            }
        }

        if compressedCacheEntryRefusalMemoLimit <= len(instance.entryRetryAt) {
            clear(instance.entryRetryAt)
        }
    }

    instance.entryRetryAt[name] = now.Add(instance.writeFailureBackoff.Value)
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

/* compressedCacheEntryRefusal is a write failure of one file, its source gone, changed or unreadable, its entry larger than the cache or its temporary taken by a sweep, which arms no backoff */
type compressedCacheEntryRefusal struct {
    cause error
}

func (instance *compressedCacheEntryRefusal) Error() string {
    return instance.cause.Error()
}

func (instance *compressedCacheEntryRefusal) Unwrap() error {
    return instance.cause
}

/* compressedCacheSourceReader keeps the source's read error, so an encode failure tells the source from the directory */
type compressedCacheSourceReader struct {
    reader io.Reader
    err    error
}

func (instance *compressedCacheSourceReader) Read(buffer []byte) (int, error) {
    read, readErr := instance.reader.Read(buffer)
    if nil != readErr && io.EOF != readErr {
        instance.err = readErr
    }

    return read, readErr
}

/* compressedCacheBeforeRename is a test seam: it runs between the temporary's sync and its rename */
var compressedCacheBeforeRename = func(temporaryPath string) {}

/* write compresses the source into a temporary file of the directory and renames it into place, so a reader never sees a part of an entry */
func (instance *compressedCache) write(name string, openSource func() (io.ReadCloser, error)) error {
    opened, sourceErr := openSource()
    if nil != sourceErr {
        return &compressedCacheEntryRefusal{cause: sourceErr}
    }
    defer func() {
        _ = opened.Close()
    }()

    source := &compressedCacheSourceReader{reader: opened}

    temporary, createErr := instance.createTemporary(instance.directory, compressedCacheTemporaryPrefix+"*")
    if nil != createErr {
        return createErr
    }

    temporaryPath := temporary.Name()

    renamed := false
    defer func() {
        if false == renamed {
            _ = temporary.Close()
            _ = os.Remove(temporaryPath)
        }
    }()

    /* the lock on the created descriptor tells a sweep of another process sharing the directory that this temporary is live; a sweep that took the path first leaves this write nothing to rename */
    if lockErr := internal.TryExclusiveLockOfOpenFile(temporary); nil != lockErr {
        /* only a holder means a sweep took it; any other failure is the directory's file system refusing the lock */
        if true == errors.Is(lockErr, internal.ErrExclusiveFileLockBusy) {
            return &compressedCacheEntryRefusal{cause: lockErr}
        }

        return lockErr
    }

    if sweptErr := temporaryStillNamed(temporary, temporaryPath); nil != sweptErr {
        renamed = true
        _ = temporary.Close()

        return &compressedCacheEntryRefusal{cause: sweptErr}
    }

    digest := sha256.New()
    sourceDigest := sha256.New()
    size, encodeErr := instance.encode(io.MultiWriter(temporary, digest), io.TeeReader(source, sourceDigest))
    if nil != encodeErr {
        if nil != source.err {
            return &compressedCacheEntryRefusal{cause: encodeErr}
        }

        return encodeErr
    }

    /* the name carries the digest of the bytes read when it was taken: a source rewritten since is not stored under it */
    if hex.EncodeToString(sourceDigest.Sum(nil)[:16])+".gz" != name[strings.LastIndex(name, "-")+1:] {
        return &compressedCacheEntryRefusal{cause: exception.NewError("the source changed while it was compressed", exceptioncontract.Context{"entry": name}, nil)}
    }

    if 0 <= instance.maxTotalBytes && size > instance.maxTotalBytes {
        return &compressedCacheEntryRefusal{cause: exception.NewError(
            "the compressed entry is larger than the cache",
            exceptioncontract.Context{
                "size":          size,
                "maxTotalBytes": instance.maxTotalBytes,
            },
            nil,
        )}
    }

    if syncErr := temporary.Sync(); nil != syncErr {
        return syncErr
    }

    entryPath := filepath.Join(instance.directory, name)

    /* where the lock marks the temporary live, it is renamed before its descriptor closes, so a sweep of another process cannot take it between the two; elsewhere no lock is held and an open file may not be renamed */
    if false == internal.ExclusiveFileLockSupported {
        if closeErr := temporary.Close(); nil != closeErr {
            return closeErr
        }
    }

    compressedCacheBeforeRename(temporaryPath)

    if renameErr := os.Rename(temporaryPath, entryPath); nil != renameErr {
        return renameErr
    }

    renamed = true

    if true == internal.ExclusiveFileLockSupported {
        if closeErr := temporary.Close(); nil != closeErr {
            _ = os.Remove(entryPath)

            return closeErr
        }
    }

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

/* compressedCacheSourceDigestOf streams the source into its digest, so no source is held whole in memory */
func compressedCacheSourceDigestOf(openSource func() (io.ReadCloser, error)) (string, error) {
    source, sourceErr := openSource()
    if nil != sourceErr {
        return "", sourceErr
    }
    defer func() {
        _ = source.Close()
    }()

    digest := sha256.New()
    if _, copyErr := io.Copy(digest, &progressBoundedReader{reader: source}); nil != copyErr {
        return "", copyErr
    }

    return hex.EncodeToString(digest.Sum(nil)[:16]), nil
}

func (instance *compressedCache) encode(destination io.Writer, source io.Reader) (int64, error) {
    counter := &countingWriter{writer: destination}

    gzipWriter, acquireErr := compression.AcquireGzipWriter(counter, instance.level)
    if nil != acquireErr {
        return 0, acquireErr
    }

    _, copyErr := io.Copy(gzipWriter, &progressBoundedReader{reader: source})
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
